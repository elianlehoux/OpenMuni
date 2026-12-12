package conformidad_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"openmuni/internal/conformidad"
	"openmuni/internal/demo"
	"openmuni/internal/perfil"
	"openmuni/internal/plataforma"
)

// plataformaDePrueba levanta la plataforma propia con la semilla de
// Libertador San Martín, con el reloj fijo en un lunes hábil.
func plataformaDePrueba(t *testing.T) string {
	t.Helper()
	sem, err := plataforma.LeerSemilla("../../semillas/libertador-san-martin.json")
	if err != nil {
		t.Fatal(err)
	}
	s, err := plataforma.Abrir(":memory:", sem.Municipio, "America/Argentina/Cordoba")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Cerrar() })
	s.FijarReloj(func() time.Time { return time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC) })
	if err := s.Cargar(context.Background(), sem); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(plataforma.API(s, ""))
	t.Cleanup(srv.Close)
	return srv.URL + "/mcp"
}

func TestContrato_Plataforma(t *testing.T) {
	url := plataformaDePrueba(t)
	conformidad.ProbarContrato(t, url)

	// La plataforma ofrece todo: ningún punto puede quedar omitido.
	res, err := conformidad.Correr(context.Background(), url, conformidad.Opciones{Escribir: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range res {
		if r.Estado != conformidad.OK {
			t.Errorf("%s: %s %v", r.Punto, r.Estado, r.Detalles)
		}
	}
}

func TestContrato_AdaptadorVillaEjemplo(t *testing.T) {
	v, err := demo.LevantarVillaEjemplo(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(v.Cerrar)
	conformidad.ProbarContratoCon(t, v.URLMCP, conformidad.Opciones{Escribir: true,
		Expediente: demo.ExpedienteVilla, DNIExpediente: demo.DNIExpedienteVilla})

	res, err := conformidad.Correr(context.Background(), v.URLMCP, conformidad.Opciones{Escribir: true,
		Expediente: demo.ExpedienteVilla, DNIExpediente: demo.DNIExpedienteVilla})
	if err != nil {
		t.Fatal(err)
	}
	// El sistema viejo no tiene turnos ni inicio de trámites online.
	quiere := map[string]conformidad.Estado{"herramientas": conformidad.OK, "info_municipio": conformidad.OK,
		"expedientes": conformidad.OK, "reclamos_vista_previa": conformidad.OK, "reclamos_escritura": conformidad.OK,
		"iniciar_tramite": conformidad.Omitido, "turnos": conformidad.Omitido}
	for _, r := range res {
		if q, ok := quiere[r.Punto]; ok && r.Estado != q {
			t.Errorf("%s: %s, se esperaba %s %v", r.Punto, r.Estado, q, r.Detalles)
		}
	}
}

func TestContrato_SinEscrituras(t *testing.T) {
	url := plataformaDePrueba(t)
	res, err := conformidad.Correr(context.Background(), url, conformidad.Opciones{})
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range res {
		switch {
		case r.Estado == conformidad.Falla:
			t.Errorf("%s: %v", r.Punto, r.Detalles)
		case r.Punto == "reclamos_escritura" && r.Estado != conformidad.Omitido:
			t.Errorf("sin escrituras, reclamos_escritura tendría que omitirse: %s", r.Estado)
		}
	}
}

// Un servidor que no cumple el perfil tiene que dar FALLA, no OK.
func TestContrato_DetectaUnServidorQueNoCumple(t *testing.T) {
	srv := mcp.NewServer(&mcp.Implementation{Name: "trucho"}, nil)
	type vacio struct{}
	mcp.AddTool(srv, &mcp.Tool{Name: perfil.HInfo}, func(context.Context, *mcp.CallToolRequest, vacio) (*mcp.CallToolResult, perfil.Municipio, error) {
		return nil, perfil.Municipio{ID: "trucho", Nombre: "Municipio trucho"}, nil
	})
	mcp.AddTool(srv, &mcp.Tool{Name: perfil.HCategorias, Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true}},
		func(context.Context, *mcp.CallToolRequest, vacio) (*mcp.CallToolResult, map[string]any, error) {
			return nil, map[string]any{"categorias": []any{}}, nil
		})
	h := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv }, &mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true})
	ts := httptest.NewServer(h)
	defer ts.Close()

	f := &tbFalso{}
	conformidad.ProbarContrato(f, ts.URL)
	if len(f.errores) == 0 {
		t.Fatal("la suite no detectó nada en un servidor que no cumple el perfil")
	}
	todo := strings.Join(f.errores, "\n")
	for _, esperado := range []string{"herramientas", "grupo reclamos incompleto", "info_municipio", "descriptor"} {
		if !strings.Contains(todo, esperado) {
			t.Errorf("falta una falla sobre %q en:\n%s", esperado, todo)
		}
	}
}

func TestContrato_URLInalcanzable(t *testing.T) {
	ts := httptest.NewServer(http.NotFoundHandler())
	ts.Close()
	if _, err := conformidad.Correr(context.Background(), ts.URL+"/mcp", conformidad.Opciones{}); err == nil {
		t.Error("tendría que fallar al conectar")
	}
}

// tbFalso junta los errores en lugar de fallar la prueba.
type tbFalso struct {
	testing.TB
	mu      sync.Mutex
	errores []string
}

func (f *tbFalso) Helper() {}
func (f *tbFalso) Errorf(formato string, a ...any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.errores = append(f.errores, fmt.Sprintf(formato, a...))
}
func (f *tbFalso) Fatalf(formato string, a ...any) { f.Errorf(formato, a...) }
func (f *tbFalso) Logf(string, ...any)             {}
