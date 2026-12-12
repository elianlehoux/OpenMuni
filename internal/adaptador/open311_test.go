package adaptador

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"openmuni/internal/dominio"
	"openmuni/internal/open311"
	"openmuni/internal/perfil"
	"openmuni/internal/plataforma"
)

var orgPrueba = perfil.Municipio{ID: "villa-311", Nombre: "Villa Open311", Provincia: "Entre Ríos"}

// plataformaOpen311 levanta una plataforma OpenMuni que hace de "sistema de
// reclamos existente" con Open311.
func plataformaOpen311(t *testing.T) string {
	t.Helper()
	sem, err := plataforma.LeerSemilla("../../semillas/libertador-san-martin.json")
	if err != nil {
		t.Fatal(err)
	}
	s, err := plataforma.Abrir(":memory:", sem.Municipio, "")
	if err != nil {
		t.Fatal(err)
	}
	s.FijarReloj(func() time.Time { return time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC) })
	if err := s.Cargar(context.Background(), sem); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(plataforma.APICon(s, plataforma.Config{Registro: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Interop: plataforma.Interop{Open311: []open311.Integracion{{Nombre: "adaptador", Clave: "clave-larga-del-adaptador"}}}}))
	t.Cleanup(func() { srv.Close(); s.Cerrar() })
	return srv.URL + "/open311/v2"
}

func TestOpen311_ValidacionDelConector(t *testing.T) {
	casos := map[string]string{
		"clave escrita": `version: "0.2"
organismo: {id: v, nombre: V}
fuentes:
  r: {tipo: open311, base: "https://reclamos.example/v2", api_key: "clave-en-texto"}`,
		"operación de más": `version: "0.2"
organismo: {id: v, nombre: V}
fuentes:
  r: {tipo: open311, base: "https://reclamos.example/v2"}
  api: {tipo: rest, base: "https://api.example"}
operaciones:
  crear_reclamo: {fuente: api, metodo: POST, ruta: /reclamos}`,
		"operación contra open311": `version: "0.2"
organismo: {id: v, nombre: V}
fuentes:
  r: {tipo: open311, base: "https://reclamos.example/v2"}
operaciones:
  buscar_tramites: {fuente: r}`,
		"dos fuentes": `version: "0.2"
organismo: {id: v, nombre: V}
fuentes:
  a: {tipo: open311, base: "https://a.example/v2"}
  b: {tipo: open311, base: "https://b.example/v2"}`,
		"api_key en rest": `version: "0.2"
organismo: {id: v, nombre: V}
fuentes:
  api: {tipo: rest, base: "https://api.example", api_key: "${OPENMUNI_CONECTOR_X}"}`,
		"variable no permitida": `version: "0.2"
organismo: {id: v, nombre: V}
fuentes:
  r: {tipo: open311, base: "https://reclamos.example/v2", api_key: "${HOME}"}`,
	}
	for nombre, y := range casos {
		if _, err := Parsear([]byte(y)); err == nil {
			t.Errorf("%s: tenía que fallar", nombre)
		}
	}
	bien := `version: "0.2"
organismo: {id: v, nombre: V}
fuentes:
  r: {tipo: open311, base: "https://reclamos.example/v2", api_key: "${OPENMUNI_CONECTOR_OPEN311_API_KEY}", jurisdiccion: "villa.gob.ar"}`
	if _, err := Parsear([]byte(bien)); err != nil {
		t.Fatal(err)
	}
}

func TestOpen311_ReclamosContraUnSistemaExistente(t *testing.T) {
	base := plataformaOpen311(t)
	t.Setenv(VariableAPIKeyOpen311, "clave-larga-del-adaptador")
	c := ConectorOpen311(orgPrueba, base, "")
	if err := c.Validar(); err != nil {
		t.Fatal(err)
	}
	b, err := Nuevo(c, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Cerrar()
	if cp := b.Capacidades(); !cp.Reclamos || cp.Tramites || cp.Turnos {
		t.Errorf("capacidades: %+v", cp)
	}
	ctx := context.Background()
	if err := b.Listo(ctx); err != nil {
		t.Errorf("listo: %v", err)
	}
	cats, err := b.CategoriasReclamo(ctx)
	if err != nil || len(cats) == 0 {
		t.Fatalf("categorías: %v %v", cats, err)
	}
	for _, x := range cats {
		if x.ID == "luz-domiciliaria" {
			t.Error("la plataforma no tenía que ofrecer la categoría derivada")
		}
	}
	r, err := b.CrearReclamo(ctx, perfil.NuevoReclamo{Categoria: "bache", Descripcion: "Pozo grande en la esquina",
		Direccion: "Calle Principal 250", Vecino: perfil.Vecino{Nombre: "Ana Pérez", Email: "ana@example.com"}, ClaveIdempotencia: "uno"})
	if err != nil || !strings.HasPrefix(r.Numero, "REC-") || r.Estado != "recibido" {
		t.Fatalf("alta: %+v %v", r, err)
	}
	// Reintento con la misma clave: el sistema no duplica.
	r2, err := b.CrearReclamo(ctx, perfil.NuevoReclamo{Categoria: "bache", Descripcion: "Pozo grande en la esquina",
		Direccion: "Calle Principal 250", Vecino: perfil.Vecino{Nombre: "Ana Pérez", Email: "ana@example.com"}, ClaveIdempotencia: "uno"})
	if err != nil || r2.Numero != r.Numero {
		t.Errorf("idempotencia: %s vs %s (%v)", r.Numero, r2.Numero, err)
	}
	v, err := b.ConsultarReclamo(ctx, r.Numero)
	if err != nil || v.Numero != r.Numero || v.Estado != "en_curso" || v.Vista != perfil.VistaPublica || v.Descripcion != "" || v.FechaEstimada == "" {
		t.Errorf("consulta: %+v %v", v, err)
	}
	// Errores del sistema con el formato del perfil.
	if _, err := b.CrearReclamo(ctx, perfil.NuevoReclamo{Categoria: "no-existe", Descripcion: "x", Direccion: "Calle Principal 1"}); err == nil {
		t.Error("categoría inexistente")
	} else if de := dominio.Como(err); de == nil || de.Tipo != dominio.Invalido {
		t.Errorf("error: %#v", err)
	}
	if _, err := b.ConsultarReclamo(ctx, "REC-ZZZZ-ZZZZ"); !dominio.Como(err).Is(perfil.ErrNoEncontrado) {
		t.Errorf("inexistente: %v", err)
	}

	// Sin api_key se puede consultar, pero el sistema rechaza el alta.
	t.Setenv(VariableAPIKeyOpen311, "")
	sin, err := Nuevo(ConectorOpen311(orgPrueba, base, ""), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer sin.Cerrar()
	if _, err := sin.CategoriasReclamo(ctx); err != nil {
		t.Error(err)
	}
	if _, err := sin.CrearReclamo(ctx, perfil.NuevoReclamo{Categoria: "bache", Descripcion: "x", Direccion: "Calle Principal 1"}); err == nil {
		t.Error("sin api_key el alta tenía que rechazarse")
	}
}

// Un sistema que numera más tarde: devuelve token y después el número.
func TestOpen311_AltaConTokenYRedirecciones(t *testing.T) {
	var numerado atomic.Bool
	var otroHost atomic.Int32
	otro := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { otroHost.Add(1) }))
	defer otro.Close()
	m := http.NewServeMux()
	m.HandleFunc("POST /v2/requests.json", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(201)
		io.WriteString(w, `[{"token":"abc123","service_notice":"Se numera en unos minutos"}]`)
	})
	m.HandleFunc("GET /v2/tokens/abc123.json", func(w http.ResponseWriter, r *http.Request) {
		if !numerado.Load() {
			w.WriteHeader(404)
			io.WriteString(w, `[{"code":404,"description":"todavía no"}]`)
			return
		}
		io.WriteString(w, `[{"service_request_id":638344,"token":"abc123"}]`)
	})
	m.HandleFunc("GET /v2/requests/638344.json", func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `[{"service_request_id":638344,"status":"closed","service_name":"Bache","service_code":"bache","description":"Lo reportó Juan Gómez","requested_datetime":"2026-12-14T06:37:38-03:00","address":"Mitre 123"}]`)
	})
	m.HandleFunc("POST /redirige/v2/requests.json", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, otro.URL+"/v2/requests.json", http.StatusTemporaryRedirect)
	})
	srv := httptest.NewServer(m)
	defer srv.Close()
	t.Setenv(VariableAPIKeyOpen311, "clave-secreta-del-adaptador")
	ctx := context.Background()
	b, err := Nuevo(ConectorOpen311(orgPrueba, srv.URL+"/v2", ""), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Cerrar()
	r, err := b.CrearReclamo(ctx, perfil.NuevoReclamo{Categoria: "bache", Descripcion: "Pozo", Direccion: "Mitre 123"})
	if err != nil || r.Numero != "O311T-abc123" {
		t.Fatalf("alta con token: %+v %v", r, err)
	}
	v, err := b.ConsultarReclamo(ctx, r.Numero)
	if err != nil || v.Estado != "recibido" {
		t.Errorf("sin número todavía: %+v %v", v, err)
	}
	numerado.Store(true)
	v, err = b.ConsultarReclamo(ctx, r.Numero)
	if err != nil || v.Numero != "638344" || v.Estado != "resuelto" || v.Descripcion != "" || v.Direccion != "" {
		t.Errorf("numerado: %+v %v", v, err)
	}

	red, err := Nuevo(ConectorOpen311(orgPrueba, srv.URL+"/redirige/v2", ""), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer red.Cerrar()
	if _, err := red.CrearReclamo(ctx, perfil.NuevoReclamo{Categoria: "bache", Descripcion: "Pozo", Direccion: "Mitre 123"}); err == nil {
		t.Error("una redirección a otro servidor tenía que fallar")
	}
	if otroHost.Load() != 0 {
		t.Error("la api_key llegó a otro servidor")
	}
}
