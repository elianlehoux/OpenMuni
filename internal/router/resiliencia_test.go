package router_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"openmuni/internal/perfil"
	"openmuni/internal/router"
)

// herramientaFalsa es una herramienta de un organismo de prueba.
type herramientaFalsa struct {
	esquema     map[string]any // de entrada; nil = objeto abierto
	descripcion string
	responder   func(args map[string]any) (*mcp.CallToolResult, error)
}

// organismoFalso levanta un servidor MCP mínimo con las herramientas dadas.
func organismoFalso(t *testing.T, hs map[string]herramientaFalsa, envolver func(http.Handler) http.Handler) string {
	t.Helper()
	s := mcp.NewServer(&mcp.Implementation{Name: "falso", Version: "0"}, nil)
	for nombre, h := range hs {
		esq := h.esquema
		if esq == nil {
			esq = map[string]any{"type": "object"}
		}
		s.AddTool(&mcp.Tool{Name: nombre, Description: h.descripcion, InputSchema: esq},
			func(_ context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
				args := map[string]any{}
				if len(req.Params.Arguments) > 0 {
					json.Unmarshal(req.Params.Arguments, &args)
				}
				return h.responder(args)
			})
	}
	var hd http.Handler = mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return s },
		&mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true})
	if envolver != nil {
		hd = envolver(hd)
	}
	srv := httptest.NewServer(hd)
	t.Cleanup(srv.Close)
	return srv.URL
}

func estructurado(v any) *mcp.CallToolResult {
	b, _ := json.Marshal(v)
	return &mcp.CallToolResult{StructuredContent: json.RawMessage(b), Content: []mcp.Content{&mcp.TextContent{Text: string(b)}}}
}

var infoFalsa = herramientaFalsa{responder: func(map[string]any) (*mcp.CallToolResult, error) {
	return estructurado(perfil.Municipio{ID: "f", Nombre: "Falso", Provincia: "Entre Ríos", Funciones: []string{}}), nil
}}

// errorDe lee el Fallo que devuelve el router en un resultado con error.
func errorDe(t *testing.T, res *mcp.CallToolResult) router.Fallo {
	t.Helper()
	if !res.IsError {
		t.Fatalf("se esperaba error y vino: %v", res.StructuredContent)
	}
	var v struct{ Error router.Fallo }
	b := []byte(res.Content[0].(*mcp.TextContent).Text)
	if err := json.Unmarshal(b, &v); err != nil {
		t.Fatalf("el error no es JSON: %s", b)
	}
	return v.Error
}

func llamarHerr(t *testing.T, cs *mcp.ClientSession, nombre string, args map[string]any) *mcp.CallToolResult {
	t.Helper()
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: nombre, Arguments: args})
	if err != nil {
		t.Fatalf("%s: %v", nombre, err)
	}
	return res
}

// cortarPrimera hace que la primera llamada a una herramienta pierda la
// conexión sin llegar al organismo.
func cortarPrimera(herramienta string, llamadas *atomic.Int32) func(http.Handler) http.Handler {
	return func(h http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			b, _ := io.ReadAll(r.Body)
			r.Body = io.NopCloser(bytes.NewReader(b))
			if bytes.Contains(b, []byte(`"`+herramienta+`"`)) && bytes.Contains(b, []byte("tools/call")) {
				if llamadas.Add(1) == 1 {
					conn, _, _ := w.(http.Hijacker).Hijack()
					conn.Close()
					return
				}
			}
			h.ServeHTTP(w, r)
		})
	}
}

func TestLecturaSeReintentaAnteCorte(t *testing.T) {
	var n atomic.Int32
	_, url := plataformaConStore(t, cortarPrimera(perfil.HVerTramite, &n))
	cs := clienteRouter(t, router.Opciones{}, muni("lsm", url, "LSM"))
	res := llamarHerr(t, cs, perfil.HVerTramite, map[string]any{"organismo": "lsm", "id": "poda"})
	if res.IsError || n.Load() != 2 {
		t.Fatalf("una lectura cortada tiene que reintentarse una vez: llamadas=%d error=%v", n.Load(), res.IsError)
	}
}

func TestEscrituraCortadaEsIncierta(t *testing.T) {
	var n atomic.Int32
	_, url := plataformaConStore(t, cortarPrimera(perfil.HCrearReclamo, &n))
	cs := clienteRouter(t, router.Opciones{}, muni("lsm", url, "LSM"))
	res := llamarHerr(t, cs, perfil.HCrearReclamo, map[string]any{"organismo": "lsm", "categoria": "bache", "descripcion": "Pozo",
		"direccion": "San Martín 300", "vecino": map[string]any{"nombre": "Ana", "dni": "30123456"}, "confirmado": true})
	f := errorDe(t, res)
	if n.Load() != 1 || f.Codigo != router.FalloIncierto || f.SePuedeReintentar {
		t.Fatalf("escritura: llamadas=%d fallo=%+v", n.Load(), f)
	}
	if !strings.Contains(f.QueHacer, "NO lo repitas") {
		t.Fatalf("que_hacer no avisa que no hay que repetir: %q", f.QueHacer)
	}
}

func TestEscrituraLentaEsIncierta(t *testing.T) {
	url := organismoFalso(t, map[string]herramientaFalsa{
		perfil.HInfo: infoFalsa,
		perfil.HCrearReclamo: {responder: func(map[string]any) (*mcp.CallToolResult, error) {
			time.Sleep(time.Second)
			return estructurado(map[string]any{"requiere_confirmacion": false, "resumen": "ok"}), nil
		}},
	}, nil)
	cs := clienteRouter(t, router.Opciones{TimeoutEscritura: 200 * time.Millisecond}, muni("f", url))
	t0 := time.Now()
	f := errorDe(t, llamarHerr(t, cs, perfil.HCrearReclamo, map[string]any{"organismo": "f", "confirmado": true}))
	if f.Codigo != router.FalloIncierto || time.Since(t0) > 900*time.Millisecond {
		t.Fatalf("fallo=%+v demora=%s", f, time.Since(t0))
	}
}

func TestClaveDeIdempotenciaYCamposNuevos(t *testing.T) {
	var mu sync.Mutex
	var recibidos []map[string]any
	esq := map[string]any{"type": "object", "properties": map[string]any{
		"categoria": map[string]any{"type": "string"}, "confirmado": map[string]any{"type": "boolean"},
		"token_confirmacion": map[string]any{"type": "string"}, "clave_idempotencia": map[string]any{"type": "string"},
	}}
	url := organismoFalso(t, map[string]herramientaFalsa{
		perfil.HInfo: infoFalsa,
		perfil.HCrearReclamo: {esquema: esq, responder: func(a map[string]any) (*mcp.CallToolResult, error) {
			mu.Lock()
			recibidos = append(recibidos, a)
			mu.Unlock()
			return estructurado(map[string]any{"requiere_confirmacion": true, "resumen": "vista previa", "token_confirmacion": "tok-1"}), nil
		}},
	}, nil)
	cs := clienteRouter(t, router.Opciones{}, muni("f", url))
	res := llamarHerr(t, cs, perfil.HCrearReclamo, map[string]any{"organismo": "f", "categoria": "bache"})
	if res.IsError {
		t.Fatalf("un campo nuevo en la respuesta no la hace inválida: %s", textoRes(res))
	}
	llamarHerr(t, cs, perfil.HCrearReclamo, map[string]any{"organismo": "f", "categoria": "bache", "confirmado": true,
		"token_confirmacion": "tok-1", "clave_idempotencia": "mia", "campo_futuro": 7})
	if len(recibidos) != 2 {
		t.Fatalf("llamadas = %d", len(recibidos))
	}
	if c, _ := recibidos[0]["clave_idempotencia"].(string); !strings.HasPrefix(c, "om-") || len(c) < 20 {
		t.Fatalf("el router tiene que generar una clave si no viene: %v", recibidos[0])
	}
	if _, ok := recibidos[0]["organismo"]; ok {
		t.Fatal("el parámetro organismo no se reenvía")
	}
	r := recibidos[1]
	if r["clave_idempotencia"] != "mia" || r["token_confirmacion"] != "tok-1" || r["campo_futuro"] != float64(7) {
		t.Fatalf("los campos del modelo se reenvían tal cual: %v", r)
	}
}

// La plataforma (perfil 1.1) acepta la clave_idempotencia del modelo junto
// con el token de confirmación, y el reclamo se carga una sola vez.
func TestClaveDelModeloLlegaALaPlataforma(t *testing.T) {
	s, url := plataformaConStore(t, nil)
	cs := clienteRouter(t, router.Opciones{}, muni("lsm", url))
	args := map[string]any{"organismo": "lsm", "categoria": "bache", "descripcion": "Pozo",
		"direccion": "San Martín 300", "vecino": map[string]any{"nombre": "Ana", "dni": "30123456"}, "clave_idempotencia": "abc"}
	args["token_confirmacion"] = tokenDe(t, llamarHerr(t, cs, perfil.HCrearReclamo, args))
	res := llamarHerr(t, cs, perfil.HCrearReclamo, args)
	if res.IsError {
		t.Fatalf("error: %s", textoRes(res))
	}
	if l, _ := s.ListarReclamos(context.Background(), "", ""); len(l) != 1 {
		t.Fatalf("reclamos = %d", len(l))
	}
}

func TestNoSoportadoDiceQueHacer(t *testing.T) {
	_, lsm := plataformaConStore(t, nil)
	url := organismoFalso(t, map[string]herramientaFalsa{perfil.HInfo: infoFalsa}, nil)
	cs := clienteRouter(t, router.Opciones{}, muni("chico", url),
		router.Organismo{ID: "prov", Nombre: "Provincia", Nivel: router.Provincial, Provincia: "Entre Ríos", MCP: lsm})
	llamarHerr(t, cs, "ubicar_vecino", map[string]any{"localidad": "x", "provincia": "Entre Ríos"}) // carga catálogos
	f := errorDe(t, llamarHerr(t, cs, perfil.HVerTramite, map[string]any{"organismo": "chico", "id": "poda"}))
	if f.Codigo != router.FalloNoSoportado || !strings.Contains(f.Mensaje, "no ofrece") || f.QueHacer == "" || f.HerramientaSugerida != perfil.HInfo {
		t.Fatalf("fallo = %+v", f)
	}
	if len(f.Alternativas) != 1 || f.Alternativas[0].Organismo != "prov" {
		t.Fatalf("alternativas = %+v", f.Alternativas)
	}
	if strings.Contains(strings.ToLower(f.Mensaje), "unknown") {
		t.Fatal("el mensaje no puede ser el error crudo del SDK")
	}
}

func TestQuePuedoHacer(t *testing.T) {
	url := organismoFalso(t, map[string]herramientaFalsa{perfil.HInfo: infoFalsa,
		perfil.HCategorias: {responder: func(map[string]any) (*mcp.CallToolResult, error) {
			return estructurado(map[string]any{"categorias": []any{}}), nil
		}},
		perfil.HCrearReclamo: {responder: func(map[string]any) (*mcp.CallToolResult, error) { return estructurado(map[string]any{}), nil }},
	}, nil)
	cs := clienteRouter(t, router.Opciones{}, muni("f", url))
	res := llamarHerr(t, cs, "que_puedo_hacer", map[string]any{"organismo": "f"})
	var out struct {
		Puede    []struct{ Herramienta, Efecto string }
		NoOfrece []struct{ Funcion, QueHacer string } `json:"no_ofrece"`
		Datos    map[string]any                       `json:"datos_del_organismo"`
	}
	b, _ := json.Marshal(res.StructuredContent)
	json.Unmarshal(b, &out)
	if len(out.Puede) != 3 || out.Datos["info_municipio"] == nil {
		t.Fatalf("puede = %+v datos = %v", out.Puede, out.Datos)
	}
	txt := string(b)
	if strings.Contains(txt, `"funcion":"recibir reclamos en línea"`) || !strings.Contains(txt, "dar turnos en línea") {
		t.Fatalf("no_ofrece mal armado: %s", txt)
	}
}

func TestCorteDeCircuito(t *testing.T) {
	var golpes atomic.Int32
	caido := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		golpes.Add(1)
		http.Error(w, "caído", 503)
	}))
	defer caido.Close()
	ahora := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)
	var mu sync.Mutex
	reloj := func() time.Time { mu.Lock(); defer mu.Unlock(); return ahora }
	reg, _ := router.NuevoRegistro(muni("caido", caido.URL))
	r := router.Nuevo(reg, router.Opciones{FallasParaCortar: 2, PausaCorte: time.Minute, Reintentos: -1, Reloj: reloj})
	defer r.Cerrar()
	ctx := context.Background()
	for range 2 {
		r.Llamar(ctx, "caido", perfil.HVerTramite, nil)
	}
	antes := golpes.Load()
	_, err := r.Llamar(ctx, "caido", perfil.HVerTramite, nil)
	var f *router.Fallo
	if !errors.As(err, &f) || f.Codigo != router.FalloNoDisponible || golpes.Load() != antes {
		t.Fatalf("con el corte abierto no se consulta al organismo: err=%v golpes %d→%d", err, antes, golpes.Load())
	}
	mu.Lock()
	ahora = ahora.Add(2 * time.Minute)
	mu.Unlock()
	r.Llamar(ctx, "caido", perfil.HVerTramite, nil)
	if golpes.Load() == antes {
		t.Fatal("pasada la pausa tiene que dejar pasar un pedido de prueba")
	}
}

func TestLimitePorHost(t *testing.T) {
	var enVuelo, maximo atomic.Int32
	contar := func(h http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			n := enVuelo.Add(1)
			defer enVuelo.Add(-1)
			for {
				m := maximo.Load()
				if n <= m || maximo.CompareAndSwap(m, n) {
					break
				}
			}
			time.Sleep(20 * time.Millisecond)
			h.ServeHTTP(w, r)
		})
	}
	url := organismoFalso(t, map[string]herramientaFalsa{perfil.HBuscarTramites: {responder: func(map[string]any) (*mcp.CallToolResult, error) {
		return estructurado(map[string]any{"tramites": []any{}}), nil
	}}}, contar)
	// Tres organismos en el mismo servidor: comparten el límite por host.
	cs := clienteRouter(t, router.Opciones{MaxPorHost: 2}, muni("a", url), muni("b", url), muni("c", url))
	var wg sync.WaitGroup
	for range 10 {
		wg.Go(func() {
			cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "buscar_tramites", Arguments: map[string]any{"texto": "x"}})
		})
	}
	wg.Wait()
	if maximo.Load() > 2 {
		t.Fatalf("hubo %d pedidos simultáneos al mismo host (máximo 2)", maximo.Load())
	}
}

func TestSesionesAcotadas(t *testing.T) {
	var urls []string
	for range 3 {
		_, u := plataformaConStore(t, nil)
		urls = append(urls, u)
	}
	reg, _ := router.NuevoRegistro(muni("a", urls[0]), muni("b", urls[1]), muni("c", urls[2]))
	ahora := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)
	var mu sync.Mutex
	r := router.Nuevo(reg, router.Opciones{MaxSesiones: 2, VidaSesion: time.Minute,
		Reloj: func() time.Time { mu.Lock(); defer mu.Unlock(); return ahora }})
	defer r.Cerrar()
	ctx := context.Background()
	for _, id := range []string{"a", "b", "c", "a"} {
		if _, err := r.Llamar(ctx, id, perfil.HInfo, nil); err != nil {
			t.Fatal(err)
		}
		if n := r.Sesiones(); n > 2 {
			t.Fatalf("hay %d sesiones abiertas (máximo 2)", n)
		}
	}
	mu.Lock()
	ahora = ahora.Add(2 * time.Minute) // vencidas: se renuevan sin error
	mu.Unlock()
	if _, err := r.Llamar(ctx, "a", perfil.HInfo, nil); err != nil {
		t.Fatal(err)
	}
}

func TestEsquemasYAnotaciones(t *testing.T) {
	_, url := plataformaConStore(t, nil)
	cs := clienteRouter(t, router.Opciones{}, muni("lsm", url))
	res, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	hs := map[string]*mcp.Tool{}
	for _, h := range res.Tools {
		hs[h.Name] = h
	}
	for _, n := range []string{"ubicar_vecino", "que_puedo_hacer", "buscar_tramites", perfil.HVerTramite, perfil.HCrearReclamo} {
		if hs[n] == nil {
			t.Fatalf("falta %s", n)
		}
	}
	if hs["donde_hago_mi_tramite"] != nil {
		t.Fatal("donde_hago_mi_tramite fue reemplazada por ubicar_vecino")
	}
	ver := hs[perfil.HVerTramite]
	if !ver.Annotations.ReadOnlyHint || ver.OutputSchema == nil || !strings.Contains(mustJSON(ver.OutputSchema), "datos_del_organismo") {
		t.Fatalf("ver_tramite: anotaciones %+v salida %v", ver.Annotations, ver.OutputSchema)
	}
	if !strings.Contains(mustJSON(ver.OutputSchema), "requisitos") {
		t.Fatal("el esquema de salida del perfil se conserva dentro de datos_del_organismo")
	}
	cr := hs[perfil.HCrearReclamo]
	if cr.Annotations.ReadOnlyHint || cr.Annotations.DestructiveHint == nil || *cr.Annotations.DestructiveHint || cr.Annotations.IdempotentHint {
		t.Fatalf("crear_reclamo: %+v", cr.Annotations)
	}
	if !strings.Contains(mustJSON(cr.InputSchema), "token_confirmacion") {
		t.Fatal("crear_reclamo acepta token_confirmacion")
	}
	ct := hs[perfil.HCancelarTurno]
	if ct.Annotations.DestructiveHint == nil || !*ct.Annotations.DestructiveHint {
		t.Fatalf("cancelar_turno es destructiva: %+v", ct.Annotations)
	}
	// La respuesta real cumple el esquema publicado.
	r := llamarHerr(t, cs, perfil.HVerTramite, map[string]any{"organismo": "lsm", "id": "poda"})
	var v struct {
		Organismo struct{ ID string }
		Datos     struct{ Requisitos []string } `json:"datos_del_organismo"`
	}
	json.Unmarshal([]byte(mustJSON(r.StructuredContent)), &v)
	if v.Organismo.ID != "lsm" || len(v.Datos.Requisitos) == 0 {
		t.Fatalf("respuesta: %s", mustJSON(r.StructuredContent))
	}
}

func mustJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func textoRes(res *mcp.CallToolResult) string {
	var b strings.Builder
	for _, c := range res.Content {
		if t, ok := c.(*mcp.TextContent); ok {
			b.WriteString(t.Text)
		}
	}
	return b.String()
}

// Un organismo con el perfil 0.1 (esquema cerrado, sin clave_idempotencia)
// sigue funcionando aunque el modelo mande la clave: el router la saca.
func TestClaveNoSeMandaAOrganismoQueNoLaAcepta(t *testing.T) {
	var recibido map[string]any
	esq := map[string]any{"type": "object", "additionalProperties": false, "properties": map[string]any{
		"categoria": map[string]any{"type": "string"}, "confirmado": map[string]any{"type": "boolean"},
	}}
	url := organismoFalso(t, map[string]herramientaFalsa{
		perfil.HInfo: infoFalsa,
		perfil.HCrearReclamo: {esquema: esq, responder: func(a map[string]any) (*mcp.CallToolResult, error) {
			recibido = a
			return estructurado(map[string]any{"requiere_confirmacion": false, "resumen": "ok"}), nil
		}},
	}, nil)
	cs := clienteRouter(t, router.Opciones{}, muni("viejo", url))
	res := llamarHerr(t, cs, perfil.HCrearReclamo, map[string]any{"organismo": "viejo", "categoria": "bache",
		"confirmado": true, "clave_idempotencia": "abc"})
	if res.IsError {
		t.Fatalf("error: %s", textoRes(res))
	}
	if _, ok := recibido["clave_idempotencia"]; ok {
		t.Fatalf("a un organismo que no la acepta no se le manda la clave: %v", recibido)
	}
}

// El router reenvía tal cual las credenciales y el token del contrato 1.1, y
// sin clave del modelo deriva una estable del token.
func TestReenvioDeTokenClaveYSeguimiento(t *testing.T) {
	var mu sync.Mutex
	var recibidos []map[string]any
	guardar := func(a map[string]any) {
		mu.Lock()
		recibidos = append(recibidos, a)
		mu.Unlock()
	}
	esqEscritura := map[string]any{"type": "object", "properties": map[string]any{
		"codigo": map[string]any{"type": "string"}, "token_confirmacion": map[string]any{"type": "string"},
		"clave_idempotencia": map[string]any{"type": "string"}, "clave_seguimiento": map[string]any{"type": "string"},
	}}
	url := organismoFalso(t, map[string]herramientaFalsa{
		perfil.HInfo: infoFalsa,
		perfil.HCancelarTurno: {esquema: esqEscritura, responder: func(a map[string]any) (*mcp.CallToolResult, error) {
			guardar(a)
			return estructurado(map[string]any{"requiere_confirmacion": false, "resumen": "cancelado"}), nil
		}},
		perfil.HConsultarReclamo: {responder: func(a map[string]any) (*mcp.CallToolResult, error) {
			guardar(a)
			return estructurado(map[string]any{"numero": a["numero"], "estado": "recibido"}), nil
		}},
	}, nil)
	cs := clienteRouter(t, router.Opciones{}, muni("f", url))
	base := map[string]any{"organismo": "f", "codigo": "TUR-1", "clave_seguimiento": "ABCD-EFGH-JKMN", "token_confirmacion": "tok-9"}
	llamarHerr(t, cs, perfil.HCancelarTurno, base)
	llamarHerr(t, cs, perfil.HCancelarTurno, base)
	otro := map[string]any{"organismo": "f", "codigo": "TUR-1", "token_confirmacion": "tok-10"}
	llamarHerr(t, cs, perfil.HCancelarTurno, otro)
	llamarHerr(t, cs, perfil.HConsultarReclamo, map[string]any{"organismo": "f", "numero": "REC-1", "clave_seguimiento": "ABCD-EFGH-JKMN", "dni": "30.123.456"})
	if len(recibidos) != 4 {
		t.Fatalf("llamadas = %d", len(recibidos))
	}
	a, b, c, d := recibidos[0], recibidos[1], recibidos[2], recibidos[3]
	if a["token_confirmacion"] != "tok-9" || a["clave_seguimiento"] != "ABCD-EFGH-JKMN" {
		t.Fatalf("token y clave de seguimiento se reenvían tal cual: %v", a)
	}
	ka, _ := a["clave_idempotencia"].(string)
	if !strings.HasPrefix(ka, "om-t-") || ka != b["clave_idempotencia"] {
		t.Fatalf("con el mismo token la clave derivada tiene que ser la misma: %v / %v", a, b)
	}
	if strings.Contains(ka, "tok-9") || c["clave_idempotencia"] == ka {
		t.Fatalf("la clave no expone el token y cambia con otro token: %v / %v", ka, c["clave_idempotencia"])
	}
	if d["clave_seguimiento"] != "ABCD-EFGH-JKMN" || d["dni"] != "30.123.456" {
		t.Fatalf("las credenciales de consulta se reenvían tal cual: %v", d)
	}
	if _, ok := d["clave_idempotencia"]; ok {
		t.Fatal("a una lectura no se le agrega clave_idempotencia")
	}
}

// La descripción de las escrituras explica el flujo en dos pasos con token.
func TestDescripcionExplicaConfirmacionConToken(t *testing.T) {
	_, url := plataformaConStore(t, nil)
	cs := clienteRouter(t, router.Opciones{}, muni("lsm", url))
	ts, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	vistas := 0
	for _, h := range ts.Tools {
		switch h.Name {
		case perfil.HCrearReclamo, perfil.HReservarTurno, perfil.HCancelarTurno, perfil.HIniciarTramite:
			vistas++
			for _, frase := range []string{"dos pasos", "token_confirmacion", "sin token no ejecuta", "clave_seguimiento"} {
				if !strings.Contains(h.Description, frase) {
					t.Errorf("%s: la descripción no dice %q", h.Name, frase)
				}
			}
			props, _ := h.InputSchema.(map[string]any)["properties"].(map[string]any)
			if _, ok := props["token_confirmacion"]; !ok {
				t.Errorf("%s: el esquema no tiene token_confirmacion", h.Name)
			}
		case perfil.HConsultarReclamo:
			if !strings.Contains(h.Description, "vista pública") || !strings.Contains(h.Description, "clave_seguimiento") {
				t.Errorf("consultar_reclamo no explica la vista pública: %q", h.Description)
			}
		}
	}
	if vistas != 4 {
		t.Fatalf("herramientas de escritura vistas = %d", vistas)
	}
}
