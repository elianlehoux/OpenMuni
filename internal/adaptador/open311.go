package adaptador

// Fuente Open311 (pasada 4): muchos municipios ya tienen un sistema de
// reclamos que habla Open311 GeoReport v2. Una fuente de tipo "open311"
// implementa sola listar_categorias_reclamo, crear_reclamo y
// consultar_reclamo, sin escribir operaciones:
//
//	fuentes:
//	  reclamos:
//	    tipo: open311
//	    base: https://reclamos.municipio.gob.ar/open311/v2
//	    api_key: ${OPENMUNI_CONECTOR_OPEN311_API_KEY}
//	    jurisdiccion: municipio.gob.ar   # solo si el servidor lo pide
//
// La api_key va siempre por variable de entorno, nunca escrita en el YAML.

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"regexp"
	"strings"
	"time"

	"openmuni/internal/dominio"
	"openmuni/internal/open311"
	"openmuni/internal/perfil"
)

// TipoOpen311 es el tipo de fuente Open311 GeoReport v2.
const TipoOpen311 = "open311"

// VariableAPIKeyOpen311 es la variable que usa ConectorOpen311.
const VariableAPIKeyOpen311 = PrefijoEntorno + "OPEN311_API_KEY"

// prefijoToken marca un reclamo que el sistema Open311 aceptó pero todavía
// no numeró (devolvió solo un token): se sigue con ese número provisorio.
const prefijoToken = "O311T-"

var soloVariable = regexp.MustCompile(`^\$\{[A-Za-z_][A-Za-z0-9_]*\}$`)

// operacionesOpen311 son las herramientas que resuelve una fuente open311.
var operacionesOpen311 = []string{perfil.HCategorias, perfil.HCrearReclamo, perfil.HConsultarReclamo}

// ConectorOpen311 arma un conector que solo tiene una fuente Open311: así
// un municipio se conecta sin escribir YAML (openmuni-adaptador -open311).
// La api_key se lee de VariableAPIKeyOpen311 si está definida (sin ella,
// se puede consultar pero el sistema va a rechazar las altas).
func ConectorOpen311(org perfil.Municipio, base, jurisdiccion string) *Conector {
	f := Fuente{Tipo: TipoOpen311, Base: base, Jurisdiccion: jurisdiccion}
	if v, ok := os.LookupEnv(VariableAPIKeyOpen311); ok && v != "" {
		f.APIKey = "${" + VariableAPIKeyOpen311 + "}"
	}
	return &Conector{Version: VersionConector, Organismo: org, Fuentes: map[string]Fuente{"reclamos": f}}
}

// erroresOpen311 valida una fuente open311 (lo llama Validar).
func (c *Conector) erroresOpen311(donde string, f Fuente) []string {
	var errs []string
	add := func(s string, a ...any) { errs = append(errs, fmt.Sprintf(s, a...)) }
	if f.Base == "" {
		add("%s: falta base (la dirección de la API Open311, termina en /v2)", donde)
	}
	errs = append(errs, c.revisarEntorno(donde+": base", f.Base, true)...)
	if len(VariablesDe(f.Base)) == 0 && f.Base != "" {
		if err := baseValida(f.Base); err != nil {
			add("%s: base: %v", donde, err)
		}
	}
	if f.APIKey != "" {
		if !soloVariable.MatchString(strings.TrimSpace(f.APIKey)) {
			add("%s: api_key tiene que ser una variable de entorno (${VARIABLE}), nunca la clave escrita en el conector", donde)
		} else {
			errs = append(errs, c.revisarEntorno(donde+": api_key", f.APIKey, true)...)
		}
	}
	if strings.ContainsAny(f.Jurisdiccion, "\r\n&=?#") || len(f.Jurisdiccion) > 100 {
		add("%s: jurisdiccion inválida", donde)
	}
	if f.DSN != "" || f.Driver != "" || len(f.Cabeceras) > 0 {
		add("%s: dsn, driver y cabeceras no van en una fuente open311", donde)
	}
	for _, op := range operacionesOpen311 {
		if _, ok := c.Operaciones[op]; ok {
			add("%s: la fuente open311 ya resuelve %s; sacá esa operación del conector", donde, op)
		}
	}
	return errs
}

// fuenteOpen311 devuelve la fuente open311 del conector, si hay.
func (c *Conector) fuenteOpen311() (string, Fuente, bool) {
	for _, n := range ordenadas(c.Fuentes) {
		if f := c.Fuentes[n]; f.Tipo == TipoOpen311 {
			return n, f, true
		}
	}
	return "", Fuente{}, false
}

// clienteOpen311 arma el cliente de una fuente open311 ya validada. No
// sigue redirecciones a otro servidor: la api_key va en el cuerpo del POST
// y una redirección 307 la reenviaría.
func (m *Motor) clienteOpen311(f Fuente) (*open311.Cliente, error) {
	base, err := m.c.expandir(f.Base)
	if err != nil {
		return nil, err
	}
	if err := baseValida(base); err != nil {
		return nil, err
	}
	clave := ""
	if f.APIKey != "" {
		if clave, err = m.c.expandir(f.APIKey); err != nil {
			return nil, err
		}
	}
	hc := *m.http
	if f.Timeout > 0 {
		hc.Timeout = f.Timeout
	}
	previa := hc.CheckRedirect
	hc.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if !strings.EqualFold(req.URL.Host, via[0].URL.Host) || req.URL.Scheme != via[0].URL.Scheme {
			return errors.New("el sistema Open311 redirigió a otro servidor")
		}
		if previa != nil {
			return previa(req, via)
		}
		return nil
	}
	return &open311.Cliente{Base: strings.TrimRight(base, "/"), APIKey: clave, Jurisdiccion: f.Jurisdiccion, HTTP: &hc}, nil
}

// conOpen311 corre f con el limitador de la fuente.
func (m *Motor) conOpen311(ctx context.Context, f func(*open311.Cliente) error) error {
	if m.o311 == nil {
		return perfil.ErrNoSoportado
	}
	liberar, err := m.lim311.tomar(ctx)
	if err != nil {
		return err
	}
	defer liberar()
	return f(m.o311)
}

// estadoOpen311 traduce open/closed a los estados del perfil.
func estadoOpen311(s string) string {
	if s == open311.Cerrado {
		return "resuelto"
	}
	return "en_curso"
}

func (b *Backend) categoriasOpen311(ctx context.Context) ([]perfil.Categoria, error) {
	var ss []open311.Servicio
	err := b.m.conOpen311(ctx, func(c *open311.Cliente) (err error) {
		ss, err = c.Servicios(ctx)
		return err
	})
	if err != nil {
		return nil, err
	}
	out := make([]perfil.Categoria, 0, len(ss))
	for _, s := range ss {
		if s.Codigo == "" || s.Nombre == "" {
			continue
		}
		out = append(out, perfil.Categoria{ID: limpiar(s.Codigo, 60), Nombre: limpiar(s.Nombre, 120), Area: limpiar(s.Grupo, 120)})
	}
	return out, nil
}

func (b *Backend) crearOpen311(ctx context.Context, in perfil.NuevoReclamo) (perfil.Reclamo, error) {
	alta := open311.Alta{Codigo: in.Categoria, Descripcion: in.Descripcion, Direccion: in.Direccion, Lat: in.Lat, Long: in.Lon,
		Email: in.Vecino.Email, Telefono: in.Vecino.Telefono, Nombre: in.Vecino.Nombre}
	if len(in.Fotos) > 0 {
		alta.MediaURL = in.Fotos[0]
	}
	var r open311.RespuestaAlta
	err := b.m.conOpen311(ctx, func(c *open311.Cliente) (err error) {
		r, err = c.Crear(ctx, alta, in.ClaveIdempotencia)
		return err
	})
	if err != nil {
		var de *dominio.Error
		if errors.As(err, &de) {
			return perfil.Reclamo{}, err
		}
		// Falla de red o respuesta rara después de mandar el alta: puede
		// haberse cargado igual.
		return perfil.Reclamo{}, errSinConfirmar
	}
	num := r.ID
	if num == "" && r.Token != "" {
		num = prefijoToken + r.Token
	}
	if num == "" {
		return perfil.Reclamo{}, errSinConfirmar
	}
	return perfil.Reclamo{Numero: limpiar(num, 80), Categoria: in.Categoria, Descripcion: in.Descripcion, Direccion: in.Direccion,
		Lat: in.Lat, Lon: in.Lon, Estado: "recibido", Creado: time.Now().Format(time.RFC3339), Vista: perfil.VistaTitular}, nil
}

func (b *Backend) consultarOpen311(ctx context.Context, numero string) (perfil.Reclamo, error) {
	numero = strings.TrimSpace(numero)
	if tok, ok := strings.CutPrefix(numero, prefijoToken); ok {
		var rt open311.RespuestaToken
		err := b.m.conOpen311(ctx, func(c *open311.Cliente) (err error) {
			rt, err = c.Token(ctx, tok)
			return err
		})
		if err != nil || rt.ID == "" {
			if err != nil && !errors.Is(err, perfil.ErrNoEncontrado) {
				return perfil.Reclamo{}, err
			}
			// Todavía sin número: está recibido.
			return perfil.Reclamo{Numero: numero, Estado: "recibido", Vista: perfil.VistaPublica}, nil
		}
		numero = rt.ID
	}
	var p open311.Pedido
	err := b.m.conOpen311(ctx, func(c *open311.Cliente) (err error) {
		p, err = c.Pedido(ctx, numero)
		return err
	})
	if err != nil {
		return perfil.Reclamo{}, err
	}
	r := perfil.Reclamo{Numero: limpiar(p.ID, 80), Categoria: limpiar(siVacio(p.NombreServ, p.Codigo), 120), Estado: estadoOpen311(p.Estado),
		Area: limpiar(p.Agencia, 120), Creado: p.Pedido, Actualizado: p.Actualizado}
	if len(p.Esperado) >= 10 && p.Estado != open311.Cerrado {
		r.FechaEstimada = p.Esperado[:10]
	}
	// Vista pública: lo que devuelva el sistema externo (descripción,
	// dirección, fotos) puede tener datos personales.
	return perfil.Publico(r), nil
}

// limpiar recorta y saca caracteres de control de un texto que viene de
// un sistema externo.
func limpiar(s string, max int) string {
	s = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return ' '
		}
		return r
	}, strings.TrimSpace(s))
	if len([]rune(s)) > max {
		s = string([]rune(s)[:max])
	}
	return s
}

func siVacio(s, def string) string {
	if s == "" {
		return def
	}
	return s
}
