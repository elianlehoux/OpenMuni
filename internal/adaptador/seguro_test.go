package adaptador

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"openmuni/internal/perfil"
)

// ---- Variables de entorno ----

func TestEntornoSoloDeLaListaDeclarada(t *testing.T) {
	t.Setenv("MUNI_API", "http://127.0.0.1:1")
	t.Setenv("OPENMUNI_CONECTOR_CLAVE", "abc")
	t.Setenv("SECRETO_AJENO", "no-se-tiene-que-leer")
	t.Setenv("ANTHROPIC_API_KEY", "sk-prueba")

	ok := `organismo: {id: x, nombre: X}
entorno: [MUNI_API]
fuentes:
  api: {tipo: rest, base: "${MUNI_API}", cabeceras: {X-Api-Key: "${OPENMUNI_CONECTOR_CLAVE}"}}
`
	c, err := Parsear([]byte(ok))
	if err != nil {
		t.Fatal(err)
	}
	m, err := NuevoMotor(c, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Cerrar()
	if f := m.fuentes["api"]; f.base != "http://127.0.0.1:1" || f.cabeceras["X-Api-Key"] != "abc" {
		t.Fatalf("expansión: %+v", f)
	}

	casos := map[string]string{
		"no declarada": `fuentes: {api: {tipo: rest, base: "http://x", cabeceras: {X: "${SECRETO_AJENO}"}}}`,
		"prohibida aunque se declare": `entorno: [ANTHROPIC_API_KEY]
fuentes: {api: {tipo: rest, base: "http://x", cabeceras: {X: "${ANTHROPIC_API_KEY}"}}}`,
		"clave de OpenMuni": `entorno: [OPENMUNI_CLAVE_GESTION]
fuentes: {api: {tipo: rest, base: "http://x"}}`,
		"sin llaves en la base": `entorno: [MUNI_API]
fuentes: {api: {tipo: rest, base: "$MUNI_API"}}`,
		"nombre inválido": `fuentes: {api: {tipo: rest, base: "${MUNI API}"}}`,
	}
	for nombre, y := range casos {
		if _, err := Parsear([]byte("organismo: {id: x, nombre: X}\n" + y + "\n")); err == nil {
			t.Errorf("%s: se aceptó", nombre)
		}
	}
}

func TestEntornoNoDefinidoFallaAlArrancar(t *testing.T) {
	os.Unsetenv("MUNI_QUE_NO_EXISTE")
	c, err := Parsear([]byte("organismo: {id: x, nombre: X}\nentorno: [MUNI_QUE_NO_EXISTE]\nfuentes: {api: {tipo: rest, base: '${MUNI_QUE_NO_EXISTE}'}}\n"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Nuevo(c, nil); err == nil || !strings.Contains(err.Error(), "MUNI_QUE_NO_EXISTE") {
		t.Fatalf("err = %v", err)
	}
}

func TestVariablesUsadas(t *testing.T) {
	c := &Conector{Fuentes: map[string]Fuente{
		"a": {Tipo: "rest", Base: "${B}", Cabeceras: map[string]string{"X": "Bearer ${A}"}},
		"d": {Tipo: "sql", DSN: "file:${C}?mode=ro"},
	}}
	if got := strings.Join(c.VariablesUsadas(), ","); got != "A,B,C" {
		t.Fatalf("variables = %s", got)
	}
}

// ---- Rutas ----

func TestSegmentoSeguro(t *testing.T) {
	malos := []string{"", ".", "..", "a/b", `a\b`, "..%2f", "%2e%2e", "a\x00b", "a\nb", "x..y", "a‮b"}
	for _, v := range malos {
		if _, err := segmentoSeguro("id", v); err == nil {
			t.Errorf("%q aceptado", v)
		}
	}
	for _, v := range []string{"T-045", "2026-0815", "INC 1", "ñandú", "a:b"} {
		if _, err := segmentoSeguro("id", v); err != nil {
			t.Errorf("%q rechazado: %v", v, err)
		}
	}
}

func TestValidarRutas(t *testing.T) {
	for _, ruta := range []string{"api/x", "//otro.host/x", "/a/../b", "@evil.com/x", "/x#frag", "http://evil/x", "/a/${SECRETO}"} {
		y := "organismo: {id: x, nombre: X}\nfuentes: {api: {tipo: rest, base: 'http://x'}}\noperaciones:\n  ver_tramite: {fuente: api, ruta: '" + ruta + "'}\n"
		if _, err := Parsear([]byte(y)); err == nil {
			t.Errorf("ruta %q aceptada", ruta)
		}
	}
}

func TestUnirURLNoCambiaDeServidor(t *testing.T) {
	if _, err := unirURL("http://muni.gob.ar", "@evil.com/x"); err == nil {
		t.Fatal("se pudo cambiar de servidor")
	}
	u, err := unirURL("http://muni.gob.ar/base/", "/api/x?q=1")
	if err != nil || u.String() != "http://muni.gob.ar/base/api/x?q=1" {
		t.Fatal(u, err)
	}
}

// ---- SQL ----

func TestAnalizarSQL(t *testing.T) {
	buenos := map[string]string{
		"SELECT a FROM t WHERE n = :numero AND d = :dni":                 "SELECT a FROM t WHERE n = ? AND d = ?",
		"select replace(a, 'x', 'y') from t where n=:numero;":            "select replace(a, 'x', 'y') from t where n=?",
		"WITH u AS (SELECT 1 AS x) SELECT x FROM u WHERE x = :v -- nota": "WITH u AS (SELECT 1 AS x) SELECT x FROM u WHERE x = ?",
		"SELECT ':no_es' AS t, \"delete\" FROM t WHERE a = :a":           "SELECT ':no_es' AS t, \"delete\" FROM t WHERE a = ?",
		"SELECT 'it''s; DROP' FROM t":                                    "SELECT 'it''s; DROP' FROM t",
		"SELECT x::text FROM t WHERE y = :y":                             "SELECT x::text FROM t WHERE y = ?",
		"SELECT a FROM t WHERE v = :vecino.dni":                          "SELECT a FROM t WHERE v = ?",
	}
	for q, quiere := range buenos {
		a, err := analizarSQL(q)
		if err != nil {
			t.Errorf("%q: %v", q, err)
			continue
		}
		if a.texto != quiere {
			t.Errorf("%q → %q, quería %q", q, a.texto, quiere)
		}
	}
	if a, _ := analizarSQL("SELECT a FROM t WHERE n = :numero AND d = :dni"); strings.Join(a.parametros, ",") != "numero,dni" {
		t.Errorf("parámetros = %v", a.parametros)
	}
	malos := []string{
		"WITH t AS (SELECT 1) DELETE FROM expte WHERE nro = :numero",
		"SELECT 1; DELETE FROM t",
		"SELECT 1; SELECT 2",
		"DELETE FROM t",
		"UPDATE t SET a = 1",
		"INSERT INTO t VALUES (1)",
		"REPLACE INTO t VALUES (1)",
		"PRAGMA writable_schema = 1",
		"ATTACH DATABASE 'x.db' AS x",
		"SELECT load_extension('x')",
		"SELECT a FROM t WHERE b = ?",
		"SELECT a FROM t WHERE b = $1",
		"SELECT 'sin cerrar",
		"SELECT a /* sin cerrar",
		"  ",
		"VALUES (1)",
		"WITH t AS (SELECT 1) INSERT INTO x SELECT * FROM t",
		"SELECT 1 /* ; */; /* */ DROP TABLE t",
	}
	for _, q := range malos {
		if _, err := analizarSQL(q); err == nil {
			t.Errorf("%q aceptada", q)
		}
	}
}

// El parámetro dentro de un texto no se reemplaza (antes la regex lo hacía).
func TestSQLNoReescribeLiterales(t *testing.T) {
	db := filepath.Join(t.TempDir(), "x.db")
	y := `organismo: {id: x, nombre: X}
fuentes: {db: {tipo: sql, driver: sqlite, dsn: "` + db + `"}}
operaciones:
  consultar_expediente: {fuente: db, sql: "SELECT ':numero' AS numero, :dni AS tramite WHERE :numero = :numero"}
`
	c, err := Parsear([]byte(y))
	if err != nil {
		t.Fatal(err)
	}
	b, err := Nuevo(c, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Cerrar()
	e, err := b.ConsultarExpediente(context.Background(), "1", "30123456")
	if err != nil || e.Numero != ":numero" || e.Tramite != "30123456" {
		t.Fatalf("%+v %v", e, err)
	}
}

func TestConectorExigeDNIYEscriturasPorREST(t *testing.T) {
	casos := map[string]string{
		"expediente rest sin dni": `
fuentes: {api: {tipo: rest, base: 'http://x'}}
operaciones: {consultar_expediente: {fuente: api, ruta: '/exp/{{numero}}'}}`,
		"cancelar sin dni": `
fuentes: {api: {tipo: rest, base: 'http://x'}}
operaciones: {cancelar_turno: {fuente: api, metodo: DELETE, ruta: '/turnos/{{codigo}}'}}`,
		"escritura por sql": `
fuentes: {db: {tipo: sql, driver: sqlite, dsn: x.db}}
operaciones: {crear_reclamo: {fuente: db, sql: 'SELECT 1'}}`,
		"método raro": `
fuentes: {api: {tipo: rest, base: 'http://x'}}
operaciones: {ver_tramite: {fuente: api, metodo: TRACE, ruta: '/t/{{id}}'}}`,
		"versión desconocida": `
version: "9"
fuentes: {}`,
		"base sin http": `
fuentes: {api: {tipo: rest, base: 'file:///etc/passwd'}}`,
		"base con usuario": `
fuentes: {api: {tipo: rest, base: 'http://u:p@x'}}`,
		"tipo de campo desconocido": `
fuentes: {api: {tipo: rest, base: 'http://x'}}
operaciones: {ver_tramite: {fuente: api, ruta: '/t/{{id}}', campos: {id: {ruta: a, tipo: fecha_rara}}}}`,
	}
	for nombre, y := range casos {
		if _, err := Parsear([]byte("organismo: {id: x, nombre: X}\n" + y + "\n")); err == nil {
			t.Errorf("%s: se aceptó", nombre)
		}
	}
	ok := `organismo: {id: x, nombre: X}
fuentes: {api: {tipo: rest, base: 'http://x'}}
operaciones:
  consultar_expediente: {fuente: api, ruta: '/exp/{{numero}}', consulta: {doc: '{{dni}}'}}
  cancelar_turno: {fuente: api, metodo: POST, ruta: '/turnos/{{codigo}}/baja', cuerpo: {documento: '{{dni}}'}}
`
	if _, err := Parsear([]byte(ok)); err != nil {
		t.Fatal(err)
	}
}

// Los dos conectores de ejemplo del repositorio pasan Validar.
func TestConectoresDelRepositorioValidan(t *testing.T) {
	for _, r := range []string{"../../conectores/villa-ejemplo.yaml", "../../conectores/villa-ejemplo.propuesto.yaml"} {
		if _, err := Leer(r); err != nil {
			t.Errorf("%s: %v", r, err)
		}
	}
}

// ---- Redirecciones ----

func TestRedireccionAOtroHostNoLlevaLaClave(t *testing.T) {
	var recibidas sync.Map
	otro := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		recibidas.Store("otro", r.Header.Clone())
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"codigo":"a","titulo":"A"}`))
	}))
	defer otro.Close()
	muni := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/t/mismo" {
			http.Redirect(w, r, "/t/final", http.StatusFound)
			return
		}
		if r.URL.Path == "/t/final" {
			recibidas.Store("mismo", r.Header.Clone())
			w.Write([]byte(`{"codigo":"a","titulo":"A"}`))
			return
		}
		http.Redirect(w, r, otro.URL+"/robar", http.StatusFound)
	}))
	defer muni.Close()
	t.Setenv("OPENMUNI_CONECTOR_CLAVE", "secreta")
	y := "organismo: {id: x, nombre: X}\nfuentes:\n  api: {tipo: rest, base: " + muni.URL +
		", cabeceras: {X-Api-Key: '${OPENMUNI_CONECTOR_CLAVE}', Authorization: 'Bearer ${OPENMUNI_CONECTOR_CLAVE}', X-Municipio: '${OPENMUNI_CONECTOR_CLAVE}'}}\n" +
		"operaciones:\n  ver_tramite: {fuente: api, ruta: '/t/{{id}}', campos: {id: codigo, nombre: titulo}}\n"
	c, err := Parsear([]byte(y))
	if err != nil {
		t.Fatal(err)
	}
	b, err := Nuevo(c, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Cerrar()
	if _, err := b.VerTramite(context.Background(), "afuera"); err != nil {
		t.Fatal(err)
	}
	h, _ := recibidas.Load("otro")
	for _, k := range []string{"X-Api-Key", "Authorization", "X-Municipio"} {
		if v := h.(http.Header).Get(k); v != "" {
			t.Errorf("la redirección a otro servidor se llevó %s=%q", k, v)
		}
	}
	// En el mismo servidor la clave sigue.
	if _, err := b.VerTramite(context.Background(), "mismo"); err != nil {
		t.Fatal(err)
	}
	h, _ = recibidas.Load("mismo")
	if h.(http.Header).Get("X-Api-Key") != "secreta" {
		t.Error("en el mismo servidor la clave se tiene que mandar")
	}
}

// ---- Tipos ----

func TestConversionDeTipos(t *testing.T) {
	s := nuevoSistema(t, json200(`{"items":[
		{"codigo":123,"titulo":"Poda","web":"S","area":null},
		{"codigo":"T-2","titulo":"Otro","web":"N"},
		{"nada":"x"}
	]}`))
	b := backendYAML(t, s.srv.URL, "  buscar_tramites: {fuente: api, ruta: /cat, lista: items, campos: {id: codigo, nombre: titulo, online: web, area: area}}\n")
	l, err := b.BuscarTramites(ctxb, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(l) != 2 || l[0].ID != "123" || !l[0].Online || l[1].Online {
		t.Fatalf("%+v", l)
	}

	s2 := nuevoSistema(t, json200(`{"nro":4521,"tipo":"BAC","estado":"PENDIENTE","alta":"03/02/2026 14:30","lat":"-32,1"}`))
	b2 := backendYAML(t, s2.srv.URL, "  consultar_reclamo: {fuente: api, ruta: '/r/{{numero}}', campos: {numero: nro, categoria: tipo, estado: estado, creado: alta, lat: {ruta: lat, tipo: numero}}}\n")
	r, err := b2.ConsultarReclamo(ctxb, "4521")
	if err != nil {
		t.Fatal(err)
	}
	if r.Numero != "4521" || r.Creado != "2026-02-03T14:30" || r.Lat == nil || *r.Lat != -32.1 {
		t.Fatalf("%+v", r)
	}
}

func TestTransformarFechaYEntero(t *testing.T) {
	if v := transformar("31/12/2026", Campo{Tipo: "fecha"}); v != "2026-12-31" {
		t.Errorf("fecha = %v", v)
	}
	if v := transformar("2026-12-31 08:15:30", Campo{Tipo: "fecha"}); v != "2026-12-31T08:15:30" {
		t.Errorf("fecha = %v", v)
	}
	if v := transformar("no es fecha", Campo{Tipo: "fecha"}); v != "no es fecha" {
		t.Errorf("fecha inválida = %v", v)
	}
	if v := transformar("30,7", Campo{Tipo: "entero"}); v != 30.0 {
		t.Errorf("entero = %v", v)
	}
}

// Un objeto donde se esperaba una lista no produce un fantasma.
func TestObjetoVacioDondeVaUnaLista(t *testing.T) {
	s := nuevoSistema(t, json200(`{}`))
	b := backendYAML(t, s.srv.URL, "  listar_categorias_reclamo: {fuente: api, ruta: /cat}\n")
	l, err := b.CategoriasReclamo(ctxb)
	if err == nil && len(l) > 0 {
		t.Fatalf("fantasma: %+v", l)
	}
}

// ---- Límite de tasa ----

func TestLimiteDeTasaHaciaElSistemaViejo(t *testing.T) {
	var enVuelo, maximo atomic.Int32
	var pedidos atomic.Int32
	s := nuevoSistema(t, func(w http.ResponseWriter, _ *http.Request) {
		n := enVuelo.Add(1)
		defer enVuelo.Add(-1)
		for {
			m := maximo.Load()
			if n <= m || maximo.CompareAndSwap(m, n) {
				break
			}
		}
		pedidos.Add(1)
		time.Sleep(20 * time.Millisecond)
		json200(`{"items":[{"cod":"A","desc":"a"}]}`)(w, nil)
	})
	y := "organismo: {id: x, nombre: X}\nfuentes:\n  api: {tipo: rest, base: " + s.srv.URL + ", max_por_segundo: 20, concurrencia: 2}\n" +
		"operaciones:\n  listar_categorias_reclamo: {fuente: api, ruta: /cat, lista: items, campos: {id: cod, nombre: desc}}\n"
	c, err := Parsear([]byte(y))
	if err != nil {
		t.Fatal(err)
	}
	b, err := Nuevo(c, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Cerrar()
	t0 := time.Now()
	var wg sync.WaitGroup
	for range 30 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := b.CategoriasReclamo(ctxb); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if maximo.Load() > 2 {
		t.Errorf("hubo %d pedidos a la vez (tope 2)", maximo.Load())
	}
	// 30 pedidos a 20 por segundo con ráfaga de 20: al menos ~0,5 s.
	if d := time.Since(t0); d < 400*time.Millisecond {
		t.Errorf("30 pedidos en %s: no se respetó la tasa", d)
	}
	if pedidos.Load() != 30 {
		t.Errorf("pedidos = %d", pedidos.Load())
	}
}

func TestLimitadorRespetaElContexto(t *testing.T) {
	l := nuevoLimitador(1, 1)
	liberar, err := l.tomar(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer liberar()
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, err := l.tomar(ctx); err == nil {
		t.Fatal("tendría que haber esperado y cortado por el contexto")
	}
}

// El adaptador cumple el contrato del perfil: la categoría inexistente se
// rechaza en la vista previa y la escritura exige token (lo hace el servidor
// del perfil para cualquier backend).
func TestAdaptadorDeclaraSuDescriptor(t *testing.T) {
	c, err := Parsear([]byte("organismo: {id: x, nombre: X}\nfuentes: {}\n"))
	if err != nil {
		t.Fatal(err)
	}
	b, err := Nuevo(c, nil)
	if err != nil {
		t.Fatal(err)
	}
	d := perfil.DescriptorDe(b)
	if d.Nombre != perfil.NombrePerfil {
		t.Fatalf("%+v", d)
	}
}
