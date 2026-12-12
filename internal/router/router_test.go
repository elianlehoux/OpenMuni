package router_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"openmuni/internal/plataforma"
	"openmuni/internal/router"
)

// levantar arranca una plataforma OpenMuni en memoria y devuelve la URL de su MCP.
func levantar(t *testing.T, semilla string) string {
	t.Helper()
	sem, err := plataforma.LeerSemilla("../../semillas/" + semilla)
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
	srv := httptest.NewServer(plataforma.API(s, ""))
	t.Cleanup(func() { srv.Close(); s.Cerrar() })
	return srv.URL + "/mcp"
}

func conectar(t *testing.T) *mcp.ClientSession {
	t.Helper()
	caido := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { http.Error(w, "caído", 503) }))
	t.Cleanup(caido.Close)
	reg, err := router.NuevoRegistro(
		router.Organismo{ID: "libertador-san-martin", Nombre: "Libertador San Martín", Nivel: router.Municipal, Provincia: "Entre Ríos", Localidades: []string{"Libertador San Martín"}, MCP: levantar(t, "libertador-san-martin.json")},
		router.Organismo{ID: "pueblo-caido", Nombre: "Pueblo Caído", Nivel: router.Municipal, Provincia: "Entre Ríos", Localidades: []string{"Pueblo Caído"}, MCP: caido.URL},
		router.Organismo{ID: "provincia-entre-rios", Nombre: "Entre Ríos", Nivel: router.Provincial, Provincia: "Entre Ríos", MCP: levantar(t, "provincia-entre-rios.json")},
		router.Organismo{ID: "nacional", Nombre: "Nacional", Nivel: router.Nacional, MCP: levantar(t, "nacional.json"), Bloqueadas: []string{"iniciar_tramite"}},
	)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	r := router.Nuevo(reg, router.Opciones{TimeoutOrganismo: 2 * time.Second})
	t.Cleanup(r.Cerrar)
	srv, err := r.Servidor(ctx)
	if err != nil {
		t.Fatal(err)
	}
	ts, tc := mcp.NewInMemoryTransports()
	if _, err := srv.Connect(ctx, ts, nil); err != nil {
		t.Fatal(err)
	}
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "prueba"}, nil).Connect(ctx, tc, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cs.Close() })
	return cs
}

func llamar(t *testing.T, cs *mcp.ClientSession, nombre string, args map[string]any, out any) *mcp.CallToolResult {
	t.Helper()
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: nombre, Arguments: args})
	if err != nil {
		t.Fatalf("%s: %v", nombre, err)
	}
	if out != nil && !res.IsError {
		b, _ := json.Marshal(res.StructuredContent)
		if err := json.Unmarshal(b, out); err != nil {
			t.Fatal(err)
		}
	}
	return res
}

func TestCascadaPorLocalidad(t *testing.T) {
	cs := conectar(t)
	var out struct {
		Organismos []struct{ ID, Nivel string } `json:"organismos"`
	}
	llamar(t, cs, "ubicar_vecino", map[string]any{"localidad": "libertador san martin"}, &out)
	var ids []string
	for _, o := range out.Organismos {
		ids = append(ids, o.ID)
	}
	if got := strings.Join(ids, ","); got != "libertador-san-martin,provincia-entre-rios,nacional" {
		t.Fatalf("cascada = %s", got)
	}
}

func TestBusquedaEnParaleloToleraCaidas(t *testing.T) {
	cs := conectar(t)
	var out struct {
		Resultados []struct {
			Organismo string
			Datos     struct {
				Tramites []struct{ ID, Organismo string }
			} `json:"datos_del_organismo"`
		} `json:"resultados"`
		SinRespuesta []string `json:"sin_respuesta"`
	}
	llamar(t, cs, "buscar_tramites", map[string]any{"texto": "licencia"}, &out)
	if len(out.Resultados) != 2 || out.Resultados[0].Organismo != "libertador-san-martin" || out.Resultados[1].Organismo != "provincia-entre-rios" {
		t.Fatalf("resultados = %+v", out.Resultados)
	}
	if out.Resultados[0].Datos.Tramites[0].Organismo != "libertador-san-martin" {
		t.Fatal("cada trámite tiene que decir de qué organismo es")
	}
	if len(out.SinRespuesta) != 1 || out.SinRespuesta[0] != "Pueblo Caído" {
		t.Fatalf("sin_respuesta = %v", out.SinRespuesta)
	}
}

func TestReclamoRuteadoConConfirmacion(t *testing.T) {
	cs := conectar(t)
	args := map[string]any{
		"organismo": "libertador-san-martin", "categoria": "bache", "descripcion": "Pozo grande en la calle",
		"direccion": "San Martín 300", "vecino": map[string]any{"nombre": "Ana Pérez", "dni": "30123456"},
	}
	var env struct {
		Datos struct {
			RequiereConfirmacion bool                     `json:"requiere_confirmacion"`
			Reclamo              *struct{ Numero string } `json:"reclamo"`
		} `json:"datos_del_organismo"`
	}
	llamar(t, cs, "crear_reclamo", args, &env)
	out := &env.Datos
	if !out.RequiereConfirmacion || out.Reclamo != nil {
		t.Fatal("sin confirmar no tiene que cargar nada")
	}
	args["confirmado"] = true
	llamar(t, cs, "crear_reclamo", args, &env)
	if out.Reclamo == nil || !strings.HasPrefix(out.Reclamo.Numero, "REC-") {
		t.Fatalf("no se cargó: %+v", out)
	}
	var seg struct {
		Datos struct{ Estado string } `json:"datos_del_organismo"`
	}
	llamar(t, cs, "consultar_reclamo", map[string]any{"organismo": "libertador-san-martin", "numero": out.Reclamo.Numero}, &seg)
	if seg.Datos.Estado != "recibido" {
		t.Fatalf("estado = %q", seg.Datos.Estado)
	}
}

func TestPermisosYOrganismoDesconocido(t *testing.T) {
	cs := conectar(t)
	res := llamar(t, cs, "iniciar_tramite", map[string]any{"organismo": "nacional", "tramite_id": "pasaporte"}, nil)
	if !res.IsError {
		t.Fatal("iniciar_tramite está bloqueado para nacional")
	}
	res = llamar(t, cs, "ver_tramite", map[string]any{"organismo": "no-existe", "id": "x"}, nil)
	if !res.IsError {
		t.Fatal("organismo desconocido tiene que dar error")
	}
	var hs struct{ Herramientas []struct{ Nombre string } }
	llamar(t, cs, "herramientas_de_organismo", map[string]any{"organismo": "nacional"}, &hs)
	for _, h := range hs.Herramientas {
		if h.Nombre == "iniciar_tramite" {
			t.Fatal("una herramienta bloqueada no se lista")
		}
	}
}
