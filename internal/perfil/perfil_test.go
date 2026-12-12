package perfil

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type datosPrueba struct{ A, B string }

func TestConfirmador_FirmaVencimientoYClave(t *testing.T) {
	ahora := time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)
	c := &confirmador{clave: []byte("clave-de-prueba"), ahora: func() time.Time { return ahora }}
	tok, vence := c.emitir(HCrearReclamo, datosPrueba{"x", "y"})
	if !vence.Equal(ahora.Add(VigenciaConfirmacion)) {
		t.Fatalf("vence = %v", vence)
	}
	id, _, err := c.verificar(HCrearReclamo, datosPrueba{"x", "y"}, tok)
	if err != nil || id == "" {
		t.Fatal(err)
	}
	if _, _, err := c.verificar(HCrearReclamo, datosPrueba{"x", "z"}, tok); !errors.Is(err, errTokenInvalido) {
		t.Fatalf("otros datos: %v", err)
	}
	if _, _, err := c.verificar(HReservarTurno, datosPrueba{"x", "y"}, tok); !errors.Is(err, errTokenInvalido) {
		t.Fatalf("otra herramienta: %v", err)
	}
	otra := &confirmador{clave: []byte("otra-clave"), ahora: c.ahora}
	if _, _, err := otra.verificar(HCrearReclamo, datosPrueba{"x", "y"}, tok); !errors.Is(err, errTokenInvalido) {
		t.Fatalf("otra clave: %v", err)
	}
	for _, malo := range []string{"", "a.b", "...", tok + "x", strings.Replace(tok, ".", "", 1)} {
		if _, _, err := c.verificar(HCrearReclamo, datosPrueba{"x", "y"}, malo); err == nil {
			t.Errorf("token %q aceptado", malo)
		}
	}
	ahora = ahora.Add(VigenciaConfirmacion)
	if _, _, err := c.verificar(HCrearReclamo, datosPrueba{"x", "y"}, tok); !errors.Is(err, errTokenVencido) {
		t.Fatalf("vencido: %v", err)
	}
}

func TestConfirmacionesEnMemoria_UnSoloUso(t *testing.T) {
	ahora := time.Now()
	m := &confirmacionesMemoria{usos: map[string]usoToken{}, ahora: func() time.Time { return ahora }}
	ctx := context.Background()
	vence := ahora.Add(time.Minute)
	if err := m.UsarConfirmacion(ctx, "t1", "idem", vence); err != nil {
		t.Fatal(err)
	}
	if err := m.UsarConfirmacion(ctx, "t1", "idem", vence); err != nil {
		t.Fatalf("reintento con la misma clave de idempotencia: %v", err)
	}
	if err := m.UsarConfirmacion(ctx, "t1", "", vence); !errors.Is(err, ErrConfirmacionUsada) {
		t.Fatalf("segundo uso: %v", err)
	}
}

func TestServidor_InstruccionesYRecetas(t *testing.T) {
	ctx := context.Background()
	ts, tc := mcp.NewInMemoryTransports()
	if _, err := NuevoServidor(stub{}, "prueba").Connect(ctx, ts, nil); err != nil {
		t.Fatal(err)
	}
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "prueba"}, nil).Connect(ctx, tc, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	ins := cs.InitializeResult().Instructions
	for _, frase := range []string{"token_confirmacion", "pag", "invent"} {
		if !strings.Contains(strings.ToLower(ins), frase) {
			t.Errorf("las instrucciones no hablan de %q", frase)
		}
	}
	ps, err := cs.ListPrompts(ctx, nil)
	if err != nil || len(ps.Prompts) < 3 || len(ps.Prompts) > 5 {
		t.Fatalf("recetas: %v %d", err, len(ps.Prompts))
	}
	r, err := cs.GetPrompt(ctx, &mcp.GetPromptParams{Name: "que_necesito_para", Arguments: map[string]string{"tramite": "renovar el carnet"}})
	if err != nil || len(r.Messages) == 0 {
		t.Fatalf("receta: %v", err)
	}
	herr, err := Herramientas(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, h := range herr {
		if h.Name == HCrearReclamo && !strings.Contains(string(mustJSON(h.InputSchema)), "token_confirmacion") {
			t.Fatal("crear_reclamo no declara token_confirmacion")
		}
	}
}

func TestDescriptor_BackendV01(t *testing.T) {
	// Solo la interfaz Backend: el stub implementa también los módulos opcionales.
	d := DescriptorDe(struct{ Backend }{stub{}})
	if d.Nombre != NombrePerfil || d.Capacidades["reclamos"] != "1.0" || d.Capacidades["tramites"] == "" {
		t.Fatalf("descriptor: %+v", d)
	}
}

func mustJSON(v any) []byte {
	b, _ := json.Marshal(v)
	return b
}
