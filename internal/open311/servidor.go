package open311

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"openmuni/internal/dominio"
)

// Fuente es lo que necesita la fachada Open311: la implementa la
// plataforma con sus reclamos. Los errores de dominio (dominio.Error) se
// traducen a los códigos de Open311; cualquier otro es un 500 genérico.
type Fuente interface {
	// Jurisdiccion es el jurisdiction_id (el código INDEC del organismo o,
	// si no lo tiene, su id).
	Jurisdiccion() string
	Servicios(ctx context.Context) ([]Servicio, error)
	Definicion(ctx context.Context, codigo string) (DefinicionServicio, error)
	Crear(ctx context.Context, a Alta) (RespuestaAlta, error)
	// Buscar devuelve los pedidos que cumplen el filtro, del más nuevo al
	// más viejo, sin datos personales.
	Buscar(ctx context.Context, f Filtro) ([]Pedido, error)
	// Token devuelve el número de reclamo de un token de alta.
	Token(ctx context.Context, token string) (RespuestaToken, error)
}

// Integracion es un sistema autorizado a cargar reclamos por Open311.
type Integracion struct {
	Nombre string
	Clave  string
}

// LargoMinimoClave de una api_key de integración.
const LargoMinimoClave = 24

var nombreIntegracion = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,39}$`)

// LeerIntegraciones interpreta "nombre:clave,nombre2:clave2" (la variable
// OPENMUNI_OPEN311_CLAVES). Las claves tienen que ser largas y únicas.
func LeerIntegraciones(v string) ([]Integracion, error) {
	var out []Integracion
	vistas := map[string]bool{}
	for _, par := range strings.Split(v, ",") {
		par = strings.TrimSpace(par)
		if par == "" {
			continue
		}
		n, c, ok := strings.Cut(par, ":")
		if !ok || !nombreIntegracion.MatchString(n) {
			return nil, fmt.Errorf("integración Open311 %q: se espera nombre:clave, con el nombre en minúsculas", n)
		}
		if len(c) < LargoMinimoClave {
			return nil, fmt.Errorf("integración Open311 %q: la clave tiene que tener al menos %d caracteres", n, LargoMinimoClave)
		}
		if vistas[n] || vistas["\x00"+c] {
			return nil, fmt.Errorf("integración Open311 %q: nombre o clave repetidos", n)
		}
		vistas[n], vistas["\x00"+c] = true, true
		out = append(out, Integracion{Nombre: n, Clave: c})
	}
	return out, nil
}

// Opciones de la fachada.
type Opciones struct {
	// Integraciones con api_key. Sin ninguna, POST requests responde 403.
	Integraciones []Integracion
	// URLBase es la dirección pública de la API (https://.../open311/v2),
	// para discovery. Vacía: se arma con el Host del pedido.
	URLBase string
	// Contacto y ClavesInfo se publican en discovery (contact, key_service).
	Contacto   string
	ClavesInfo string
	// Ahora, para pruebas.
	Ahora func() time.Time
	// Zona horaria de las fechas sin zona en start_date y end_date.
	Zona *time.Location
	Log  *slog.Logger
	// MaxCuerpo del POST (por defecto 64 KiB).
	MaxCuerpo int64
	// PublicarDescripcion deja la descripción en los GET (por defecto se
	// borra: es texto libre del vecino y puede tener datos personales).
	PublicarDescripcion bool
}

// Prefijo de todas las rutas.
const Prefijo = "/open311/v2"

type fachada struct {
	f      Fuente
	o      Opciones
	claves map[[32]byte]string // huella de la api_key → integración
}

// Handler arma la API Open311 GeoReport v2 bajo /open311/v2/.
func Handler(f Fuente, o Opciones) http.Handler {
	if o.Ahora == nil {
		o.Ahora = time.Now
	}
	if o.Zona == nil {
		o.Zona = time.UTC
	}
	if o.Log == nil {
		o.Log = slog.Default()
	}
	if o.MaxCuerpo <= 0 {
		o.MaxCuerpo = 64 << 10
	}
	fa := &fachada{f: f, o: o, claves: map[[32]byte]string{}}
	for _, i := range o.Integraciones {
		if i.Clave != "" {
			fa.claves[sha256.Sum256([]byte(i.Clave))] = i.Nombre
		}
	}
	m := http.NewServeMux()
	m.HandleFunc("GET "+Prefijo+"/{archivo}", fa.raiz)
	m.HandleFunc("POST "+Prefijo+"/{archivo}", fa.alta)
	m.HandleFunc("GET "+Prefijo+"/services/{archivo}", fa.definicion)
	m.HandleFunc("GET "+Prefijo+"/requests/{archivo}", fa.pedido)
	m.HandleFunc("GET "+Prefijo+"/tokens/{archivo}", fa.token)
	m.HandleFunc(Prefijo+"/", func(w http.ResponseWriter, r *http.Request) {
		fa.errores(w, r, formatoDe(r), Error{http.StatusNotFound, "no existe ese recurso de Open311 GeoReport v2"})
	})
	return m
}

// formatoDe toma el formato del nombre de archivo de la ruta (json por
// defecto, para los errores).
func formatoDe(r *http.Request) string {
	if _, f, ok := separarArchivo(r.PathValue("archivo")); ok {
		return f
	}
	return formatoJSON
}

// archivo valida "{nombre}.{json|xml}" y que nombre sea el esperado (si
// esperado no está vacío).
func (fa *fachada) archivo(w http.ResponseWriter, r *http.Request) (nombre, formato string, ok bool) {
	nombre, formato, ok = separarArchivo(r.PathValue("archivo"))
	if !ok {
		fa.errores(w, r, formatoJSON, Error{http.StatusNotFound, "el recurso tiene que terminar en .json o .xml"})
		return "", "", false
	}
	// En un POST el formulario ya está leído: FormValue mira el cuerpo y la query.
	if j := strings.TrimSpace(r.FormValue("jurisdiction_id")); j != "" && j != fa.f.Jurisdiccion() {
		fa.errores(w, r, formato, Error{http.StatusNotFound, "jurisdiction_id desconocido: este servidor atiende " + fa.f.Jurisdiccion()})
		return "", "", false
	}
	return nombre, formato, true
}

func (fa *fachada) raiz(w http.ResponseWriter, r *http.Request) {
	nombre, formato, ok := fa.archivo(w, r)
	if !ok {
		return
	}
	switch nombre {
	case "discovery":
		fa.discovery(w, r, formato)
	case "services":
		l, err := fa.f.Servicios(r.Context())
		if err != nil {
			fa.fallo(w, r, formato, err)
			return
		}
		fa.escribir(w, formato, http.StatusOK, nn(l), xmlServicios{Servicios: l})
	case "requests":
		fa.buscar(w, r, formato)
	default:
		fa.errores(w, r, formato, Error{http.StatusNotFound, "no existe " + nombre})
	}
}

func (fa *fachada) discovery(w http.ResponseWriter, r *http.Request, formato string) {
	base := fa.o.URLBase
	if base == "" {
		esquema := "http"
		if r.TLS != nil {
			esquema = "https"
		}
		base = esquema + "://" + r.Host + Prefijo
	}
	d := Discovery{
		Changeset: "2026-12-12T00:00:00Z",
		Contacto:  fa.o.Contacto,
		Claves:    siVacio(fa.o.ClavesInfo, "Las altas piden api_key: la entrega el municipio a cada integración, a pedido."),
		Endpoints: []Endpoint{{Especificacion: Especificacion, URL: base, Changeset: "2026-12-12T00:00:00Z", Tipo: "production",
			Formatos: []string{"application/json", "text/xml"}}},
	}
	fa.escribir(w, formato, http.StatusOK, d, d)
}

func (fa *fachada) definicion(w http.ResponseWriter, r *http.Request) {
	codigo, formato, ok := fa.archivo(w, r)
	if !ok {
		return
	}
	d, err := fa.f.Definicion(r.Context(), codigo)
	if err != nil {
		fa.fallo(w, r, formato, err)
		return
	}
	d.Atributos = nn(d.Atributos)
	fa.escribir(w, formato, http.StatusOK, d, d)
}

func (fa *fachada) pedido(w http.ResponseWriter, r *http.Request) {
	id, formato, ok := fa.archivo(w, r)
	if !ok {
		return
	}
	l, err := fa.f.Buscar(r.Context(), Filtro{IDs: []string{id}, Limite: 1})
	if err == nil && len(l) == 0 {
		err = dominio.ErrNoEncontrado
	}
	if err != nil {
		fa.fallo(w, r, formato, err)
		return
	}
	l = fa.publicos(l)
	fa.escribir(w, formato, http.StatusOK, l, xmlPedidos{Pedidos: l})
}

func (fa *fachada) token(w http.ResponseWriter, r *http.Request) {
	tok, formato, ok := fa.archivo(w, r)
	if !ok {
		return
	}
	t, err := fa.f.Token(r.Context(), tok)
	if err != nil {
		fa.fallo(w, r, formato, err)
		return
	}
	fa.escribir(w, formato, http.StatusOK, []RespuestaToken{t}, xmlTokens{Tokens: []RespuestaToken{t}})
}

// idValido acota lo que se acepta como service_request_id en la consulta.
var idValido = regexp.MustCompile(`^[A-Za-z0-9\-]{1,40}$`)

func (fa *fachada) buscar(w http.ResponseWriter, r *http.Request, formato string) {
	q := r.URL.Query()
	var f Filtro
	if ids := q.Get("service_request_id"); ids != "" {
		for _, id := range strings.Split(ids, ",") {
			id = strings.TrimSpace(id)
			if !idValido.MatchString(id) {
				fa.errores(w, r, formato, Error{http.StatusBadRequest, "service_request_id inválido: " + recortar(id, 40)})
				return
			}
			f.IDs = append(f.IDs, id)
		}
		if len(f.IDs) > maxResultados {
			fa.errores(w, r, formato, Error{http.StatusBadRequest, "como mucho 1000 service_request_id por consulta"})
			return
		}
		f.Limite = len(f.IDs)
	} else {
		for _, c := range strings.Split(q.Get("service_code"), ",") {
			if c = strings.TrimSpace(c); c != "" {
				f.Codigos = append(f.Codigos, c)
			}
		}
		switch st := strings.ToLower(strings.TrimSpace(q.Get("status"))); st {
		case "", Abierto, Cerrado:
			f.Estado = st
		default:
			fa.errores(w, r, formato, Error{http.StatusBadRequest, "status tiene que ser open o closed"})
			return
		}
		hasta, err := fa.fecha(q.Get("end_date"), true)
		if err != nil {
			fa.errores(w, r, formato, Error{http.StatusBadRequest, "end_date: " + err.Error()})
			return
		}
		desde, err := fa.fecha(q.Get("start_date"), false)
		if err != nil {
			fa.errores(w, r, formato, Error{http.StatusBadRequest, "start_date: " + err.Error()})
			return
		}
		switch {
		case hasta.IsZero() && desde.IsZero():
			hasta = fa.o.Ahora()
			desde = hasta.AddDate(0, 0, -ventanaDiasGET)
		case hasta.IsZero():
			hasta = desde.AddDate(0, 0, ventanaDiasGET)
		case desde.IsZero():
			desde = hasta.AddDate(0, 0, -ventanaDiasGET)
		}
		if hasta.Before(desde) {
			fa.errores(w, r, formato, Error{http.StatusBadRequest, "end_date es anterior a start_date"})
			return
		}
		if hasta.Sub(desde) > ventanaDiasGET*24*time.Hour {
			fa.errores(w, r, formato, Error{http.StatusBadRequest, "entre start_date y end_date puede haber como mucho 90 días"})
			return
		}
		f.Desde, f.Hasta = desde.UTC().Format(time.RFC3339), hasta.UTC().Format(time.RFC3339)
		f.Limite = maxResultados
	}
	l, err := fa.f.Buscar(r.Context(), f)
	if err != nil {
		fa.fallo(w, r, formato, err)
		return
	}
	if len(l) > f.Limite {
		l = l[:f.Limite]
	}
	l = fa.publicos(l)
	fa.escribir(w, formato, http.StatusOK, l, xmlPedidos{Pedidos: l})
}

// fecha interpreta una fecha W3C (RFC 3339) o un día AAAA-MM-DD (en la zona
// del organismo; el fin de un día incluye todo el día).
func (fa *fachada) fecha(v string, fin bool) (time.Time, error) {
	v = strings.TrimSpace(v)
	if v == "" {
		return time.Time{}, nil
	}
	if t, err := time.Parse(time.RFC3339, v); err == nil {
		return t, nil
	}
	if t, err := time.ParseInLocation(time.DateOnly, v, fa.o.Zona); err == nil {
		if fin {
			t = t.AddDate(0, 0, 1).Add(-time.Second)
		}
		return t, nil
	}
	return time.Time{}, errors.New("formato inválido (usá 2026-12-01T00:00:00Z o 2026-12-01)")
}

// publicos borra lo que no se publica nunca y asegura listas no nulas.
func (fa *fachada) publicos(l []Pedido) []Pedido {
	out := make([]Pedido, len(l))
	for i, p := range l {
		if !fa.o.PublicarDescripcion {
			p.Descripcion, p.MediaURL = "", ""
		}
		out[i] = p
	}
	return out
}

// ---- alta ----

var atributoForm = regexp.MustCompile(`^attribute\[([A-Za-z0-9_\-]{1,60})\](\[\])?$`)

func (fa *fachada) alta(w http.ResponseWriter, r *http.Request) {
	nombre, formato, ok := separarArchivo(r.PathValue("archivo"))
	if !ok || nombre != "requests" {
		fa.errores(w, r, formatoJSON, Error{http.StatusNotFound, "solo se puede hacer POST a requests.json o requests.xml"})
		return
	}
	mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if mt != "application/x-www-form-urlencoded" {
		fa.errores(w, r, formato, Error{http.StatusBadRequest, "el cuerpo tiene que ser application/x-www-form-urlencoded"})
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, fa.o.MaxCuerpo)
	if err := r.ParseForm(); err != nil {
		fa.errores(w, r, formato, Error{http.StatusBadRequest, "no se pudo leer el formulario"})
		return
	}
	if _, _, ok := fa.archivo(w, r); !ok { // jurisdiction_id
		return
	}
	integ, ok := fa.integracion(r.PostForm.Get("api_key"))
	if !ok {
		fa.errores(w, r, formato, Error{http.StatusForbidden, "api_key inválida o faltante: pedile una al municipio"})
		return
	}
	v := r.PostForm
	a := Alta{
		Codigo: v.Get("service_code"), Descripcion: v.Get("description"), Direccion: v.Get("address_string"),
		IDDireccion: v.Get("address_id"), Email: v.Get("email"), Telefono: v.Get("phone"),
		Nombre: v.Get("first_name"), Apellido: v.Get("last_name"), IDDisp: v.Get("device_id"), Cuenta: v.Get("account_id"),
		MediaURL: v.Get("media_url"), Atributos: map[string][]string{}, Integracion: integ,
		ClaveIdempotencia: r.Header.Get("Idempotency-Key"),
	}
	if strings.TrimSpace(a.Codigo) == "" {
		fa.errores(w, r, formato, Error{http.StatusBadRequest, "service_code es obligatorio"})
		return
	}
	var err error
	if a.Lat, err = coordenada(v.Get("lat"), 90); err == nil {
		a.Long, err = coordenada(v.Get("long"), 180)
	}
	if err != nil || (a.Lat == nil) != (a.Long == nil) {
		fa.errores(w, r, formato, Error{http.StatusBadRequest, "lat y long tienen que venir juntas y ser números válidos"})
		return
	}
	if a.Lat == nil && strings.TrimSpace(a.Direccion) == "" && strings.TrimSpace(a.IDDireccion) == "" {
		fa.errores(w, r, formato, Error{http.StatusBadRequest, "hace falta la ubicación: lat y long, address_string o address_id"})
		return
	}
	for k, vs := range v {
		if m := atributoForm.FindStringSubmatch(k); m != nil {
			a.Atributos[m[1]] = append(a.Atributos[m[1]], vs...)
		}
	}
	res, err := fa.f.Crear(r.Context(), a)
	if err != nil {
		fa.fallo(w, r, formato, err)
		return
	}
	res.Cuenta = siVacio(res.Cuenta, a.Cuenta)
	fa.escribir(w, formato, http.StatusCreated, []RespuestaAlta{res}, xmlAltas{Altas: []RespuestaAlta{res}})
}

func (fa *fachada) integracion(clave string) (string, bool) {
	if clave == "" || len(fa.claves) == 0 {
		return "", false
	}
	h := sha256.Sum256([]byte(clave))
	for k, n := range fa.claves {
		if subtle.ConstantTimeCompare(k[:], h[:]) == 1 {
			return n, true
		}
	}
	return "", false
}

func coordenada(v string, limite float64) (*float64, error) {
	v = strings.TrimSpace(v)
	if v == "" {
		return nil, nil
	}
	f, err := strconv.ParseFloat(v, 64)
	if err != nil || f < -limite || f > limite || f != f {
		return nil, errors.New("coordenada inválida")
	}
	return &f, nil
}

// ---- respuestas ----

func (fa *fachada) escribir(w http.ResponseWriter, formato string, codigo int, js, xm any) {
	if formato == formatoXML {
		b, err := xml.Marshal(xm)
		if err != nil {
			fa.o.Log.Error("open311: no se pudo armar el XML", "error", err)
			http.Error(w, "error interno", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", tipoContenidoXML)
		w.WriteHeader(codigo)
		_, _ = io.WriteString(w, xml.Header)
		_, _ = w.Write(b)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(codigo)
	_ = json.NewEncoder(w).Encode(js)
}

func (fa *fachada) errores(w http.ResponseWriter, _ *http.Request, formato string, es ...Error) {
	codigo := http.StatusBadRequest
	if len(es) > 0 {
		codigo = es[0].Codigo
	}
	fa.escribir(w, formato, codigo, es, xmlErrores{Errores: es})
}

// fallo traduce un error de la Fuente.
func (fa *fachada) fallo(w http.ResponseWriter, r *http.Request, formato string, err error) {
	if e := dominio.Como(err); e != nil {
		codigo := http.StatusBadRequest
		switch e.Tipo {
		case dominio.NoEncontrado, dominio.NoSoportado:
			codigo = http.StatusNotFound
		case dominio.Limite:
			codigo = http.StatusTooManyRequests
		case dominio.Conflicto:
			codigo = http.StatusConflict
		}
		desc := e.Mensaje
		if e.Campo != "" {
			desc = campoOpen311(e.Campo) + ": " + desc
		}
		if e.QueHacer != "" {
			desc += ". " + e.QueHacer
		}
		fa.errores(w, r, formato, Error{codigo, desc})
		return
	}
	fa.o.Log.ErrorContext(r.Context(), "open311: error interno", "error", err)
	fa.errores(w, r, formato, Error{http.StatusInternalServerError, "error interno del servidor; reintentá en unos minutos"})
}

// campoOpen311 nombra un campo del dominio como lo conoce el cliente Open311.
func campoOpen311(c string) string {
	switch c {
	case "categoria":
		return "service_code"
	case "descripcion":
		return "description"
	case "direccion":
		return "address_string"
	case "vecino.email", "email":
		return "email"
	case "vecino.telefono", "telefono":
		return "phone"
	case "vecino.nombre", "nombre":
		return "first_name"
	case "fotos", "fotos[0]":
		return "media_url"
	case "lat":
		return "lat"
	case "lon":
		return "long"
	}
	return c
}

func recortar(s string, n int) string {
	r := []rune(s)
	if len(r) > n {
		return string(r[:n])
	}
	return s
}

func siVacio(s, def string) string {
	if strings.TrimSpace(s) == "" {
		return def
	}
	return s
}

func nn[T any](l []T) []T {
	if l == nil {
		return []T{}
	}
	return l
}

// Estado traduce un estado de reclamo de OpenMuni a open o closed.
func Estado(estado string) string {
	if slices.Contains([]string{"resuelto", "rechazado", "cerrado", "finalizado"}, estado) {
		return Cerrado
	}
	return Abierto
}

// valoresDe es un atajo para pruebas y el cliente.
func valoresDe(a Alta, apiKey, jurisdiccion string) url.Values {
	v := url.Values{}
	set := func(k, x string) {
		if strings.TrimSpace(x) != "" {
			v.Set(k, x)
		}
	}
	set("api_key", apiKey)
	set("jurisdiction_id", jurisdiccion)
	set("service_code", a.Codigo)
	set("description", a.Descripcion)
	set("address_string", a.Direccion)
	set("address_id", a.IDDireccion)
	set("email", a.Email)
	set("phone", a.Telefono)
	set("first_name", a.Nombre)
	set("last_name", a.Apellido)
	set("device_id", a.IDDisp)
	set("account_id", a.Cuenta)
	set("media_url", a.MediaURL)
	if a.Lat != nil && a.Long != nil {
		v.Set("lat", strconv.FormatFloat(*a.Lat, 'f', -1, 64))
		v.Set("long", strconv.FormatFloat(*a.Long, 'f', -1, 64))
	}
	for k, vs := range a.Atributos {
		for _, x := range vs {
			v.Add("attribute["+k+"]", x)
		}
	}
	return v
}
