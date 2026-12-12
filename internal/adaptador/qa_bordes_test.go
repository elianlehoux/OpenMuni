package adaptador

// Pruebas de bordes del adaptador traídas de la revisión de QA. Las que eran
// TestBug_* (fallaban mientras el bug existía) quedan como TestRegresion_*.

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"openmuni/internal/perfil"
)

var ctxb = context.Background()

// sistema levanta un "sistema viejo" que contesta lo que le digamos y anota lo que recibe.
type sistema struct {
	mu    sync.Mutex
	rutas []string
	srv   *httptest.Server
}

func nuevoSistema(t *testing.T, h http.HandlerFunc) *sistema {
	s := &sistema{}
	s.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		s.rutas = append(s.rutas, r.URL.RawPath+"|"+r.URL.Path+"|"+r.URL.RawQuery)
		s.mu.Unlock()
		h(w, r)
	}))
	t.Cleanup(s.srv.Close)
	return s
}

func backendYAML(t *testing.T, base, ops string) *Backend {
	t.Helper()
	y := "organismo: {id: x, nombre: X}\nfuentes:\n  api: {tipo: rest, base: " + base + "}\noperaciones:\n" + ops
	c, err := Parsear([]byte(y))
	if err != nil {
		t.Fatal(err)
	}
	b, err := Nuevo(c, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(b.Cerrar)
	return b
}

func json200(cuerpo string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(cuerpo))
	}
}

// Si la ruta a la lista ("lista: items") no existe en la respuesta, o el sistema
// devuelve un objeto de error con 200, el adaptador inventa UN trámite vacío.
func TestRegresion_ListaMalApuntadaDevuelveUnElementoVacio(t *testing.T) {
	for _, cuerpo := range []string{`{"resultados":[{"codigo":"a"}]}`, `{"error":"sesión vencida"}`, ``, `null`} {
		s := nuevoSistema(t, json200(cuerpo))
		b := backendYAML(t, s.srv.URL, "  buscar_tramites: {fuente: api, ruta: /cat, lista: items, campos: {id: codigo, nombre: titulo}}\n")
		l, err := b.BuscarTramites(ctxb, "x")
		if err == nil && len(l) == 1 && l[0].ID == "" {
			t.Errorf("respuesta %q → un trámite fantasma vacío: %+v", cuerpo, l)
		}
	}
}

// Un id numérico (muy común en sistemas viejos) rompe toda la lista con un
// error crudo de encoding/json, en vez de convertirse a texto.
func TestRegresion_TiposDistintosRompenLaRespuesta(t *testing.T) {
	s := nuevoSistema(t, json200(`{"items":[{"codigo":123,"titulo":"Poda","web":"S"}]}`))
	b := backendYAML(t, s.srv.URL, "  buscar_tramites: {fuente: api, ruta: /cat, lista: items, campos: {id: codigo, nombre: titulo, online: web}}\n")
	l, err := b.BuscarTramites(ctxb, "poda")
	if err != nil {
		t.Fatalf("un id numérico y un booleano 'S' rompen la búsqueda: %v", err)
	}
	if len(l) != 1 || l[0].ID != "123" {
		t.Fatalf("%+v", l)
	}
}

// crear_reclamo: si el sistema contesta 201 sin cuerpo (o un 204), el reclamo
// SE CREÓ pero el vecino recibe "no se encontró lo que buscás".
func TestRegresion_AltaSinCuerpoSeInformaComoNoEncontrado(t *testing.T) {
	s := nuevoSistema(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(201) })
	b := backendYAML(t, s.srv.URL, "  crear_reclamo: {fuente: api, metodo: POST, ruta: /inc, cuerpo: {tipo: '{{categoria}}'}, campos: {numero: nro}}\n")
	_, err := b.CrearReclamo(ctxb, perfil.NuevoReclamo{Categoria: "bache", Descripcion: "x", Direccion: "y"})
	if errors.Is(err, perfil.ErrNoEncontrado) {
		t.Fatal("un alta exitosa (201 sin cuerpo) se le informa al vecino como 'no se encontró'")
	}
}

// interpolar usa url.PathEscape: "/" queda escapada pero ".." no, y el sistema
// viejo (o su proxy) decodifica %2F. Un id "../../admin" llega como ruta de
// otra cosa.
func TestRegresion_RecorridoDeRutaEnSistemaViejo(t *testing.T) {
	s := nuevoSistema(t, json200(`{"codigo":"a","titulo":"A"}`))
	b := backendYAML(t, s.srv.URL, "  ver_tramite: {fuente: api, ruta: '/api/v2/catalogo/{{id}}', campos: {id: codigo, nombre: titulo}}\n")
	b.VerTramite(ctxb, "../../admin/usuarios")
	b.VerTramite(ctxb, "..")
	for _, r := range s.rutas {
		path := strings.Split(r, "|")[1]
		if strings.Contains(path, "..") || !strings.HasPrefix(path, "/api/v2/catalogo/") {
			t.Errorf("el sistema viejo recibió la ruta %q", path)
		}
	}
}

func TestBorde_ErroresDelSistema(t *testing.T) {
	casos := map[string]http.HandlerFunc{
		"500":        func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(500) },
		"html":       func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte("<html>login</html>")) },
		"json-roto":  json200(`{"items":[`),
		"redirect":   func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/login", 302) },
		"404":        func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(404) },
		"gigante-ok": json200(`{"codigo":"a","titulo":"` + strings.Repeat("x", 5<<20) + `"}`),
	}
	for nombre, h := range casos {
		s := nuevoSistema(t, h)
		b := backendYAML(t, s.srv.URL, "  ver_tramite: {fuente: api, ruta: '/t/{{id}}', campos: {id: codigo, nombre: titulo}}\n")
		_, err := b.VerTramite(ctxb, "a")
		if err == nil {
			t.Errorf("%s: sin error", nombre)
		}
	}
}

// Validar acepta un "WITH ... DELETE" como solo lectura. La conexión
// query_only lo frena en ejecución (segunda barrera), pero la validación
// debería rechazarlo antes.
func TestRegresion_ValidarAceptaWITHQueEscribe(t *testing.T) {
	db := filepath.Join(t.TempDir(), "x.db")
	raw, _ := sql.Open("sqlite", db)
	raw.Exec(`CREATE TABLE expte(nro TEXT, dni TEXT); INSERT INTO expte VALUES('1','2')`)
	raw.Close()
	y := `organismo: {id: x, nombre: X}
fuentes:
  db: {tipo: sql, driver: sqlite, dsn: ` + db + `}
operaciones:
  consultar_expediente:
    fuente: db
    sql: WITH t AS (SELECT 1) DELETE FROM expte WHERE nro = :numero
`
	c, err := Parsear([]byte(y))
	if err == nil {
		b, _ := Nuevo(c, nil)
		defer b.Cerrar()
		b.m.Ejecutar(ctxb, "consultar_expediente", map[string]any{"numero": "1"})
		raw, _ := sql.Open("sqlite", db)
		var n int
		raw.QueryRow(`SELECT COUNT(*) FROM expte`).Scan(&n)
		raw.Close()
		if n == 0 {
			t.Fatal("¡el adaptador borró datos del sistema del municipio!")
		}
		t.Fatal("Validar aceptó un WITH ... DELETE (lo frenó query_only en ejecución)")
	}
}

// La forma corta de timeout en YAML ("timeout: 5") no puede significar 5 ns.
func TestBorde_TimeoutEnteroEnYAML(t *testing.T) {
	c, err := Parsear([]byte("organismo: {id: x, nombre: X}\nfuentes:\n  api: {tipo: rest, base: http://x, timeout: 5}\n"))
	if err == nil && c.Fuentes["api"].Timeout < 1e9 {
		t.Fatalf("timeout: 5 se interpretó como %s", c.Fuentes["api"].Timeout)
	}
}

// Hueco: el conector acepta consultar_expediente sin el parámetro :dni, que es
// lo único que protege los datos del titular.
func TestRegresion_ExpedienteSinControlDeDNI(t *testing.T) {
	y := `organismo: {id: x, nombre: X}
fuentes:
  db: {tipo: sql, driver: sqlite, dsn: /tmp/x.db}
operaciones:
  consultar_expediente: {fuente: db, sql: "SELECT * FROM expte WHERE nro = :numero"}
`
	if _, err := Parsear([]byte(y)); err == nil {
		t.Fatal("se aceptó consultar_expediente sin :dni")
	}
}

func TestBorde_HTMLSinCoincidencias(t *testing.T) {
	s := nuevoSistema(t, func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte("<html><body>rediseñado</body></html>")) })
	y := "organismo: {id: x, nombre: X}\nfuentes:\n  p: {tipo: html, base: " + s.srv.URL + "}\noperaciones:\n  info_municipio: {fuente: p, pagina: /m, campos: {telefono: '#tel'}}\n"
	c, _ := Parsear([]byte(y))
	b, _ := Nuevo(c, nil)
	defer b.Cerrar()
	m, err := b.Info(ctxb)
	if err != nil || m.Telefono != "" {
		t.Fatal(err, m.Telefono)
	}
}
