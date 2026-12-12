package observabilidad

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestFormatoPrometheus(t *testing.T) {
	r := NuevoRegistro()
	c := r.Contador("prueba_total", "Una ayuda\ncon salto.", "ruta", "codigo")
	c.Inc("GET /a", "200")
	c.Sumar(2, "GET /a", "200")
	c.Inc(`GET /b"x`, "500")
	h := r.Histograma("prueba_segundos", "Latencia.", []float64{0.1, 1}, "ruta")
	h.Observar(0.05, "x")
	h.Observar(0.5, "x")
	h.Observar(3, "x")
	r.Medidor("prueba_medidor", "Medidor.", func() []Medida { return []Medida{{Valor: 7}} })

	var b bytes.Buffer
	if err := r.Escribir(&b); err != nil {
		t.Fatal(err)
	}
	want := `# HELP prueba_medidor Medidor.
# TYPE prueba_medidor gauge
prueba_medidor 7
# HELP prueba_segundos Latencia.
# TYPE prueba_segundos histogram
prueba_segundos_bucket{ruta="x",le="0.1"} 1
prueba_segundos_bucket{ruta="x",le="1"} 2
prueba_segundos_bucket{ruta="x",le="+Inf"} 3
prueba_segundos_sum{ruta="x"} 3.55
prueba_segundos_count{ruta="x"} 3
# HELP prueba_total Una ayuda\ncon salto.
# TYPE prueba_total counter
prueba_total{ruta="GET /a",codigo="200"} 3
prueba_total{ruta="GET /b\"x",codigo="500"} 1
`
	if b.String() != want {
		t.Errorf("salida:\n%s\nesperada:\n%s", b.String(), want)
	}
}

func TestCardinalidadAcotada(t *testing.T) {
	r := NuevoRegistro()
	c := r.Contador("c_total", "c", "herramienta")
	for i := range maxSeries + 100 {
		c.Inc(fmt.Sprintf("h%d", i))
	}
	if n := len(c.series); n > maxSeries+1 {
		t.Fatalf("%d series, el tope es %d (+1 de desborde)", n, maxSeries)
	}
	if c.Valor(valorDesborde) != 100 {
		t.Errorf("desborde = %v, quería 100", c.Valor(valorDesborde))
	}
}

func TestNombresInvalidosEntranEnPanico(t *testing.T) {
	for _, f := range []func(){
		func() { NuevoRegistro().Contador("con espacio", "x") },
		func() { NuevoRegistro().Contador("ok", "x", "le") },
		func() { NuevoRegistro().Histograma("h", "x", []float64{2, 1}) },
		func() { r := NuevoRegistro(); r.Contador("a", "x"); r.Contador("a", "x") },
	} {
		func() {
			defer func() {
				if recover() == nil {
					t.Error("esperaba pánico")
				}
			}()
			f()
		}()
	}
}

func TestEnmascarar(t *testing.T) {
	casos := map[string]string{
		"vecina con DNI 30.123.456 reclamó":            "vecina con DNI [dni] reclamó",
		"dni 30123456 y 5.123.456":                     "dni [dni] y [dni]",
		"escribió a ana.perez@correo.com.ar":           "escribió a [email]",
		"cuit 20-30123456-3 y 27301234563":             "cuit [cuit] y [cuit]",
		"llamar al +54 9 343 412-3456 o 3434123456":    "llamar al [telefono] o [numero]",
		"(0343) 412 3456":                              "[telefono]",
		"reclamo REC-7KQ4-M2X9 en 120 ms, puerto 8080": "reclamo REC-7KQ4-M2X9 en 120 ms, puerto 8080",
		"fecha 2026-12-12T10:00:00Z, vence 12-12-2026": "fecha 2026-12-12T10:00:00Z, vence 12-12-2026",
	}
	for in, want := range casos {
		if got := Enmascarar(in); got != want {
			t.Errorf("Enmascarar(%q) = %q, quería %q", in, got, want)
		}
	}
}

func TestLoggerEnmascaraYAgregaPedido(t *testing.T) {
	var b bytes.Buffer
	log := NuevoLogger(&b, "plataforma", "0.4", slog.LevelDebug)
	ctx := ConPedido(context.Background(), "abcdef0123456789")
	log.With("token", "secreto123").InfoContext(ctx, "alta de 30.123.456", "dni", "30123456", "Email_Vecino", "x@y.com",
		"detalle", "tel 343-4123456", "error", errors.New("falló para ana@x.com"),
		slog.Group("datos", "telefono", "1234", "estado", "ok"), "organismo", "Libertador")
	var linea map[string]any
	if err := json.Unmarshal(b.Bytes(), &linea); err != nil {
		t.Fatalf("no es JSON: %v\n%s", err, b.String())
	}
	todo := b.String()
	for _, prohibido := range []string{"30123456", "30.123.456", "x@y.com", "4123456", "ana@x.com", "secreto123"} {
		if strings.Contains(todo, prohibido) {
			t.Errorf("el log tiene %q: %s", prohibido, todo)
		}
	}
	if linea["pedido"] != "abcdef0123456789" || linea["servicio"] != "plataforma" || linea["organismo"] != "Libertador" {
		t.Errorf("faltan atributos: %v", linea)
	}
	if linea["dni"] != Oculto || linea["token"] != Oculto {
		t.Errorf("dni/token sin ocultar: %v", linea)
	}
	if g, _ := linea["datos"].(map[string]any); g["telefono"] != Oculto || g["estado"] != "ok" {
		t.Errorf("grupo mal enmascarado: %v", linea["datos"])
	}
}

func TestMiddlewareHTTP(t *testing.T) {
	var b bytes.Buffer
	o := Nuevo("prueba", "1", NuevoLogger(&b, "prueba", "1", slog.LevelDebug))
	m := http.NewServeMux()
	m.HandleFunc("GET /reclamos/{numero}", func(w http.ResponseWriter, r *http.Request) {
		if PedidoDe(r.Context()) == "" {
			t.Error("sin id de pedido en el contexto")
		}
		w.WriteHeader(http.StatusNotFound)
	})
	m.HandleFunc("GET /explota", func(http.ResponseWriter, *http.Request) { panic("ups") })
	h := o.Middleware(m)

	req := httptest.NewRequest("GET", "/reclamos/REC-AAAA-BBBB?clave=SECRETA", nil)
	req.Header.Set(CabeceraPedido, "id-del-router-123")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Header().Get(CabeceraPedido) != "id-del-router-123" {
		t.Errorf("no respetó el id de pedido entrante: %q", rec.Header().Get(CabeceraPedido))
	}
	if o.Pedidos().Valor("GET /reclamos/{numero}", "GET", "404") != 1 {
		t.Errorf("no contó por patrón de ruta")
	}
	req = httptest.NewRequest("GET", "/explota", nil)
	req.Header.Set(CabeceraPedido, "mal id con espacios")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 500 || !idPedidoValido(rec.Header().Get(CabeceraPedido)) || strings.Contains(rec.Header().Get(CabeceraPedido), " ") {
		t.Errorf("pánico: código %d, id %q", rec.Code, rec.Header().Get(CabeceraPedido))
	}
	if o.Errores().Valor("panico") != 1 || o.Errores().Valor("http_5xx") != 1 {
		t.Errorf("errores mal contados")
	}
	if strings.Contains(b.String(), "SECRETA") || strings.Contains(b.String(), "REC-AAAA-BBBB") {
		t.Errorf("el log de acceso tiene la URL real: %s", b.String())
	}
	var met bytes.Buffer
	_ = o.Metricas.Escribir(&met)
	for _, s := range []string{`openmuni_http_pedidos_total{ruta="GET /reclamos/{numero}",metodo="GET",codigo="404"} 1`,
		`openmuni_info{servicio="prueba",version="1"} 1`, `openmuni_http_duracion_segundos_count{ruta="GET /explota"} 1`} {
		if !strings.Contains(met.String(), s) {
			t.Errorf("métricas sin %q:\n%s", s, met.String())
		}
	}
}

func TestMetricasConClave(t *testing.T) {
	o := Nuevo("p", "1", slog.New(slog.DiscardHandler))
	h := o.HandlerMetricas("clave-larga")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/metricas", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("sin clave: %d", rec.Code)
	}
	req := httptest.NewRequest("GET", "/metricas", nil)
	req.Header.Set("Authorization", "Bearer clave-larga")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 || !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/plain; version=0.0.4") {
		t.Errorf("con clave: %d %q", rec.Code, rec.Header().Get("Content-Type"))
	}
}

func TestListo(t *testing.T) {
	o := Nuevo("p", "1", slog.New(slog.DiscardHandler))
	m := http.NewServeMux()
	falla := false
	o.Montar(m, "", Chequeo{"base", func(context.Context) error {
		if falla {
			return errors.New("sin base")
		}
		return nil
	}})
	for _, c := range []struct {
		falla  bool
		codigo int
		estado string
	}{{false, 200, "ok"}, {true, 503, "falla"}} {
		falla = c.falla
		rec := httptest.NewRecorder()
		m.ServeHTTP(rec, httptest.NewRequest("GET", "/listo", nil))
		var e EstadoListo
		_ = json.Unmarshal(rec.Body.Bytes(), &e)
		if rec.Code != c.codigo || e.Chequeos["base"] != c.estado || strings.Contains(rec.Body.String(), "sin base") {
			t.Errorf("falla=%v: %d %s", c.falla, rec.Code, rec.Body.String())
		}
	}
	rec := httptest.NewRecorder()
	m.ServeHTTP(rec, httptest.NewRequest("GET", "/salud", nil))
	if rec.Code != 200 {
		t.Errorf("salud: %d", rec.Code)
	}
}

func TestMiddlewareMCP(t *testing.T) {
	o := Nuevo("p", "1", slog.New(slog.DiscardHandler))
	srv := mcp.NewServer(&mcp.Implementation{Name: "x", Version: "1"}, nil)
	type vacio struct{}
	mcp.AddTool(srv, &mcp.Tool{Name: "anda"}, func(context.Context, *mcp.CallToolRequest, vacio) (*mcp.CallToolResult, any, error) {
		return nil, map[string]any{"ok": true}, nil
	})
	mcp.AddTool(srv, &mcp.Tool{Name: "falla"}, func(context.Context, *mcp.CallToolRequest, vacio) (*mcp.CallToolResult, any, error) {
		return nil, nil, errors.New("dni 30123456 no encontrado")
	})
	srv.AddReceivingMiddleware(o.MiddlewareMCP())
	ct, st := mcp.NewInMemoryTransports()
	ctx := context.Background()
	ss, err := srv.Connect(ctx, st, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ss.Close()
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "c", Version: "1"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	for _, n := range []string{"anda", "anda", "falla"} {
		if _, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: n, Arguments: map[string]any{}}); err != nil {
			t.Fatal(err)
		}
	}
	_, _ = cs.CallTool(ctx, &mcp.CallToolParams{Name: "no existe", Arguments: map[string]any{}})
	if o.Llamadas().Valor("anda", "ok") != 2 || o.Llamadas().Valor("falla", "error_herramienta") != 1 {
		t.Errorf("llamadas mal contadas")
	}
	if o.Llamadas().Valor("invalida", "error") != 1 {
		t.Errorf("la herramienta inexistente no se contó como invalida/error")
	}
}
