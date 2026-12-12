package router_test

// Pruebas de bordes del router, traídas de la revisión de QA. Las que eran
// TestRegresion_* (fallaban mientras el bug existía) quedan como TestRegresion_*.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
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
	"openmuni/internal/plataforma"
	"openmuni/internal/router"
)

// plataformaConStore levanta una plataforma y devuelve el store para mirar la base.
func plataformaConStore(t *testing.T, envolver func(http.Handler) http.Handler) (*plataforma.Store, string) {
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
	var h http.Handler = plataforma.API(s, "")
	if envolver != nil {
		h = envolver(h)
	}
	srv := httptest.NewServer(h)
	t.Cleanup(func() { srv.Close(); s.Cerrar() })
	return s, srv.URL + "/mcp"
}

func clienteRouter(t *testing.T, opts router.Opciones, orgs ...router.Organismo) *mcp.ClientSession {
	t.Helper()
	reg, err := router.NuevoRegistro(orgs...)
	if err != nil {
		t.Fatal(err)
	}
	r := router.Nuevo(reg, opts)
	t.Cleanup(r.Cerrar)
	ctx := context.Background()
	srv, err := r.Servidor(ctx)
	if err != nil {
		t.Fatal(err)
	}
	ts, tc := mcp.NewInMemoryTransports()
	if _, err := srv.Connect(ctx, ts, nil); err != nil {
		t.Fatal(err)
	}
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "qa"}, nil).Connect(ctx, tc, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cs.Close() })
	return cs
}

func muni(id, url string, locs ...string) router.Organismo {
	return router.Organismo{ID: id, Nombre: id, Nivel: router.Municipal, Provincia: "Entre Ríos", Localidades: locs, MCP: url}
}

// Bug grave: Llamar reintenta cualquier herramienta si falla el transporte,
// también las que escriben. Si el organismo procesó el pedido pero la conexión
// se cortó antes de la respuesta, el reclamo se carga DOS veces.
func TestRegresion_ReintentoDuplicaEscrituras(t *testing.T) {
	var cortado atomic.Bool
	cortarDespues := func(h http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			b, _ := io.ReadAll(r.Body)
			r.Body = io.NopCloser(bytes.NewReader(b))
			// Se corta la confirmación (la llamada con token), no la vista previa.
			if bytes.Contains(b, []byte(`"crear_reclamo"`)) && bytes.Contains(b, []byte(`"token_confirmacion"`)) && cortado.CompareAndSwap(false, true) {
				h.ServeHTTP(httptest.NewRecorder(), r) // el organismo lo procesa...
				conn, _, _ := w.(http.Hijacker).Hijack()
				conn.Close() // ...pero la respuesta se pierde
				return
			}
			h.ServeHTTP(w, r)
		})
	}
	s, url := plataformaConStore(t, cortarDespues)
	cs := clienteRouter(t, router.Opciones{}, muni("lsm", url, "LSM"))
	args := map[string]any{"organismo": "lsm", "categoria": "bache", "descripcion": "Pozo", "direccion": "San Martín 300",
		"vecino": map[string]any{"nombre": "Ana", "dni": "30123456"}}
	vista, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "crear_reclamo", Arguments: args})
	if err != nil {
		t.Fatal(err)
	}
	args["token_confirmacion"] = tokenDe(t, vista)
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "crear_reclamo", Arguments: args})
	if err != nil {
		t.Fatal(err)
	}
	l, _ := s.ListarReclamos(context.Background(), "", "")
	if len(l) != 1 {
		t.Fatalf("un solo pedido del vecino generó %d reclamos (IsError=%v)", len(l), res.IsError)
	}
}

// Un organismo lento en una búsqueda en paralelo no frena a los demás.
func TestBorde_OrganismoLentoEnBusqueda(t *testing.T) {
	lento := func(h http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			b, _ := io.ReadAll(r.Body)
			r.Body = io.NopCloser(bytes.NewReader(b))
			if bytes.Contains(b, []byte("tools/call")) {
				select {
				case <-time.After(5 * time.Second):
				case <-r.Context().Done():
					return
				}
			}
			h.ServeHTTP(w, r)
		})
	}
	_, rapido := plataformaConStore(t, nil)
	_, despacio := plataformaConStore(t, lento)
	cs := clienteRouter(t, router.Opciones{TimeoutOrganismo: 300 * time.Millisecond},
		muni("rapido", rapido), muni("lento", despacio))
	t0 := time.Now()
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "buscar_tramites", Arguments: map[string]any{"texto": "licencia"}})
	if err != nil {
		t.Fatal(err)
	}
	if d := time.Since(t0); d > 2*time.Second {
		t.Fatalf("la búsqueda tardó %s", d)
	}
	if !strings.Contains(fmt.Sprint(res.StructuredContent), "lento") {
		t.Fatalf("el lento no figura en sin_respuesta: %v", res.StructuredContent)
	}
}

// Hueco: fuera de la búsqueda en paralelo no hay timeout por organismo; una
// herramienta común contra un organismo colgado espera el timeout del cliente
// HTTP (30 s por defecto) y después REINTENTA: hasta ~60 s.
func TestRegresion_SinTimeoutEnHerramientasComunes(t *testing.T) {
	colgado := func(h http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			b, _ := io.ReadAll(r.Body)
			r.Body = io.NopCloser(bytes.NewReader(b))
			if bytes.Contains(b, []byte("tools/call")) {
				select {
				case <-time.After(3 * time.Second):
				case <-r.Context().Done():
					return
				}
			}
			h.ServeHTTP(w, r)
		})
	}
	_, url := plataformaConStore(t, colgado)
	cs := clienteRouter(t, router.Opciones{TimeoutOrganismo: 300 * time.Millisecond}, muni("colgado", url))
	t0 := time.Now()
	cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "ver_tramite", Arguments: map[string]any{"organismo": "colgado", "id": "poda"}})
	if d := time.Since(t0); d > time.Second {
		t.Fatalf("ver_tramite esperó %s a un organismo colgado (TimeoutOrganismo=300ms no aplica)", d.Round(time.Millisecond))
	}
}

// Hueco: ids repetidos se consultan dos veces y los ids desconocidos se
// descartan en silencio (no figuran en sin_respuesta).
func TestRegresion_BusquedaConOrganismosRepetidosODesconocidos(t *testing.T) {
	_, url := plataformaConStore(t, nil)
	cs := clienteRouter(t, router.Opciones{}, muni("lsm", url))
	res, _ := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "buscar_tramites", Arguments: map[string]any{
		"texto": "poda", "organismos": []string{"lsm", "lsm", "no-existe"}}})
	txt := fmt.Sprint(res.StructuredContent)
	var out struct {
		Resultados []struct{ Organismo string } `json:"resultados"`
	}
	b, _ := json.Marshal(res.StructuredContent)
	json.Unmarshal(b, &out)
	if len(out.Resultados) != 1 {
		t.Errorf("el mismo organismo se consultó %d veces: %s", len(out.Resultados), txt)
	}
	if !strings.Contains(txt, "no-existe") {
		t.Errorf("el organismo desconocido no se informa: %s", txt)
	}
}

// Localidad con el mismo nombre en dos provincias y sin provincia: se elige la
// primera en silencio, sin avisar que hay ambigüedad.
func TestRegresion_LocalidadAmbigua(t *testing.T) {
	reg, _ := router.NuevoRegistro(
		router.Organismo{ID: "sm-er", Nombre: "San Martín (ER)", Nivel: router.Municipal, Provincia: "Entre Ríos", Localidades: []string{"San Martín"}, MCP: "http://x"},
		router.Organismo{ID: "sm-mza", Nombre: "San Martín (Mendoza)", Nivel: router.Municipal, Provincia: "Mendoza", Localidades: []string{"San Martín"}, MCP: "http://y"},
	)
	l := reg.ParaLocalidad("san martin", "")
	if len(l) == 1 {
		t.Fatalf("'San Martín' sin provincia resolvió solo a %s; hay dos municipios con ese nombre", l[0].ID)
	}
}

func TestBorde_RegistroInvalido(t *testing.T) {
	casos := [][]router.Organismo{
		{{ID: "a", Nivel: router.Municipal}},           // sin mcp
		{{ID: "a", Nivel: "comunal", MCP: "http://x"}}, // nivel
		{{ID: "a", Nivel: router.Nacional, MCP: "http://x"}, {ID: "a", Nivel: router.Nacional, MCP: "http://y"}}, // repetido
	}
	for i, c := range casos {
		if _, err := router.NuevoRegistro(c...); err == nil {
			t.Errorf("caso %d aceptado", i)
		}
	}
}

// Hueco: el registro acepta una URL MCP que no es URL.
func TestRegresion_RegistroAceptaURLInvalida(t *testing.T) {
	if _, err := router.NuevoRegistro(router.Organismo{ID: "a", Nivel: router.Nacional, MCP: "esto no es una url"}); err == nil {
		t.Fatal("se aceptó mcp: 'esto no es una url'")
	}
}

// Las herramientas bloqueadas no se pueden usar por ninguno de los dos caminos.
func TestBorde_BloqueadaPorTodosLosCaminos(t *testing.T) {
	_, url := plataformaConStore(t, nil)
	o := muni("lsm", url)
	o.Bloqueadas = []string{perfil.HCrearReclamo}
	cs := clienteRouter(t, router.Opciones{}, o)
	args := map[string]any{"categoria": "bache", "descripcion": "x", "direccion": "y",
		"vecino": map[string]any{"nombre": "A", "dni": "30123456"}, "confirmado": true}
	a1 := map[string]any{"organismo": "lsm"}
	for k, v := range args {
		a1[k] = v
	}
	r1, _ := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "crear_reclamo", Arguments: a1})
	r2, _ := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "usar_herramienta", Arguments: map[string]any{
		"organismo": "lsm", "herramienta": "crear_reclamo", "argumentos": args}})
	r3, _ := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "usar_herramienta", Arguments: map[string]any{
		"organismo": "lsm", "herramienta": " crear_reclamo", "argumentos": args}})
	if !r1.IsError || !r2.IsError || !r3.IsError {
		t.Fatalf("una herramienta bloqueada se ejecutó: %v %v %v", r1.IsError, r2.IsError, r3.IsError)
	}
}

// Un organismo que contesta HTML o 500 no rompe la búsqueda.
func TestBorde_OrganismoQueContestaBasura(t *testing.T) {
	basura := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`<html>mantenimiento</html>`))
	}))
	defer basura.Close()
	_, url := plataformaConStore(t, nil)
	cs := clienteRouter(t, router.Opciones{TimeoutOrganismo: time.Second}, muni("ok", url), muni("basura", basura.URL))
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "buscar_tramites", Arguments: map[string]any{"texto": "poda"}})
	if err != nil || res.IsError {
		t.Fatal(err, res)
	}
	if !strings.Contains(fmt.Sprint(res.StructuredContent), "basura") {
		t.Fatal("el organismo roto no figura en sin_respuesta")
	}
}

// Carga: muchas búsquedas en paralelo por el mismo router (correr con -race).
func TestBorde_CargaConcurrente(t *testing.T) {
	_, u1 := plataformaConStore(t, nil)
	_, u2 := plataformaConStore(t, nil)
	cs := clienteRouter(t, router.Opciones{TimeoutOrganismo: 3 * time.Second}, muni("a", u1, "A"), muni("b", u2, "B"))
	var wg sync.WaitGroup
	var fallas atomic.Int32
	for range 50 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "buscar_tramites", Arguments: map[string]any{"texto": "licencia"}})
			if err != nil || res.IsError || strings.Contains(fmt.Sprint(res.StructuredContent), "sin_respuesta") {
				fallas.Add(1)
			}
		}()
	}
	wg.Wait()
	if fallas.Load() > 0 {
		t.Fatalf("%d de 50 búsquedas fallaron o perdieron organismos", fallas.Load())
	}
}

// Benchmark de carga del router: go test ./internal/router -bench Router -benchtime 5s
func BenchmarkRouterBuscarEnParalelo(b *testing.B) {
	var urls []string
	for range 5 {
		sem, _ := plataforma.LeerSemilla("../../semillas/libertador-san-martin.json")
		s, _ := plataforma.Abrir(":memory:", sem.Municipio, "")
		s.Cargar(context.Background(), sem)
		srv := httptest.NewServer(plataforma.API(s, ""))
		defer srv.Close()
		defer s.Cerrar()
		urls = append(urls, srv.URL+"/mcp")
	}
	var orgs []router.Organismo
	for i, u := range urls {
		orgs = append(orgs, muni(fmt.Sprintf("m%d", i), u))
	}
	reg, _ := router.NuevoRegistro(orgs...)
	r := router.Nuevo(reg, router.Opciones{})
	defer r.Cerrar()
	ctx := context.Background()
	srv, _ := r.Servidor(ctx)
	ts, tc := mcp.NewInMemoryTransports()
	srv.Connect(ctx, ts, nil)
	cs, _ := mcp.NewClient(&mcp.Implementation{Name: "bench"}, nil).Connect(ctx, tc, nil)
	defer cs.Close()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			cs.CallTool(ctx, &mcp.CallToolParams{Name: "buscar_tramites", Arguments: map[string]any{"texto": "licencia"}})
		}
	})
}
