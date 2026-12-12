package adaptador_test

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"openmuni/internal/adaptador"
	"openmuni/internal/legado"
	"openmuni/internal/perfil"
)

// sesion levanta el sistema legado simulado, el adaptador con el conector de
// Villa Ejemplo y un cliente MCP conectado en memoria.
func sesion(t *testing.T, conector string) *mcp.ClientSession {
	t.Helper()
	db := filepath.Join(t.TempDir(), "legado.db")
	sis, err := legado.Abrir(db)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(sis.Handler())
	t.Cleanup(func() { srv.Close(); sis.Cerrar() })
	t.Setenv("VILLA_EJEMPLO_API", srv.URL)
	t.Setenv("VILLA_EJEMPLO_DB", db)

	c, err := adaptador.Leer(conector)
	if err != nil {
		t.Fatal(err)
	}
	b, err := adaptador.Nuevo(c, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(b.Cerrar)
	ctx := context.Background()
	ts, tc := mcp.NewInMemoryTransports()
	if _, err := perfil.NuevoServidor(b, c.Organismo.ID).Connect(ctx, ts, nil); err != nil {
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
	if res.IsError {
		return res
	}
	b, _ := json.Marshal(res.StructuredContent)
	if out != nil {
		if err := json.Unmarshal(b, out); err != nil {
			t.Fatal(err)
		}
	}
	return res
}

func TestSistemaLegadoHablaElPerfil(t *testing.T) {
	cs := sesion(t, "../../conectores/villa-ejemplo.yaml")

	// Sin turnos en el sistema viejo: la herramienta ni aparece.
	ts, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var nombres []string
	for _, x := range ts.Tools {
		nombres = append(nombres, x.Name)
	}
	if slices.Contains(nombres, "reservar_turno") || !slices.Contains(nombres, "consultar_expediente") {
		t.Fatalf("herramientas = %v", nombres)
	}

	var info perfil.Municipio
	llamar(t, cs, "info_municipio", nil, &info)
	if !strings.Contains(info.Telefono, "555-0100") || info.Horario == "" {
		t.Fatalf("info del portal: %+v", info)
	}

	var bus struct{ Tramites []perfil.TramiteResumen }
	llamar(t, cs, "buscar_tramites", map[string]any{"texto": "poda"}, &bus)
	if len(bus.Tramites) != 1 || bus.Tramites[0].ID != "T-045" || !bus.Tramites[0].Online {
		t.Fatalf("búsqueda: %+v", bus)
	}

	var tr perfil.Tramite
	llamar(t, cs, "ver_tramite", map[string]any{"id": "T-022"}, &tr)
	if len(tr.Requisitos) != 4 || tr.Area != "Secretaría de Producción" {
		t.Fatalf("trámite: %+v", tr)
	}
}

func TestExpedienteDesdeLaBaseVieja(t *testing.T) {
	cs := sesion(t, "../../conectores/villa-ejemplo.yaml")
	var e perfil.Expediente
	llamar(t, cs, "consultar_expediente", map[string]any{"numero": "2026-0815", "dni": "28111222"}, &e)
	if e.Estado != "en_curso" || e.AreaActual != "Bromatología" || len(e.Movimientos) != 3 {
		t.Fatalf("expediente: %+v", e)
	}
	res := llamar(t, cs, "consultar_expediente", map[string]any{"numero": "2026-0815", "dni": "99999999"}, nil)
	if !res.IsError {
		t.Fatal("con otro DNI no se tiene que ver el expediente")
	}
}

func TestReclamoEnElSistemaViejo(t *testing.T) {
	cs := sesion(t, "../../conectores/villa-ejemplo.yaml")
	var cats struct{ Categorias []perfil.Categoria }
	llamar(t, cs, "listar_categorias_reclamo", nil, &cats)
	if len(cats.Categorias) != 3 || cats.Categorias[0].ID != "BAC" {
		t.Fatalf("categorías: %+v", cats)
	}
	args := map[string]any{"categoria": "LUM", "descripcion": "Luz apagada hace una semana", "direccion": "Belgrano 120",
		"vecino": map[string]any{"nombre": "Ana Pérez", "dni": "30123456"}}

	// Primer paso: vista previa con token; todavía no se cargó nada.
	var vista struct {
		RequiereConfirmacion bool   `json:"requiere_confirmacion"`
		Token                string `json:"token_confirmacion"`
		Reclamo              *perfil.Reclamo
	}
	llamar(t, cs, "crear_reclamo", args, &vista)
	if !vista.RequiereConfirmacion || vista.Token == "" || vista.Reclamo != nil {
		t.Fatalf("vista previa: %+v", vista)
	}
	// confirmado=true sin token no alcanza.
	args["confirmado"] = true
	var otra struct{ Reclamo *perfil.Reclamo }
	llamar(t, cs, "crear_reclamo", args, &otra)
	if otra.Reclamo != nil {
		t.Fatal("confirmado=true sin token no tiene que cargar el reclamo")
	}

	// Segundo paso: con el token.
	args["token_confirmacion"] = vista.Token
	var out struct{ Reclamo *perfil.Reclamo }
	llamar(t, cs, "crear_reclamo", args, &out)
	if out.Reclamo == nil || out.Reclamo.Numero != "INC-00001" || out.Reclamo.Estado != "recibido" {
		t.Fatalf("reclamo: %+v", out.Reclamo)
	}
	// El token sirve una sola vez.
	if res := llamar(t, cs, "crear_reclamo", args, nil); !res.IsError {
		t.Fatal("el mismo token no puede cargar otro reclamo")
	}

	// El sistema viejo no entrega clave de seguimiento: con el número se ve la
	// vista pública (estado, categoría y fechas), sin dirección ni descripción.
	var r perfil.Reclamo
	llamar(t, cs, "consultar_reclamo", map[string]any{"numero": "INC-00001"}, &r)
	if r.Categoria != "LUM" || r.Estado != "recibido" || r.Direccion != "" || r.Descripcion != "" {
		t.Fatalf("seguimiento: %+v", r)
	}
}

func TestCategoriaInexistenteSeRechazaEnLaVistaPrevia(t *testing.T) {
	cs := sesion(t, "../../conectores/villa-ejemplo.yaml")
	res := llamar(t, cs, "crear_reclamo", map[string]any{"categoria": "XYZ", "descripcion": "algo", "direccion": "Belgrano 120"}, nil)
	if !res.IsError {
		t.Fatal("una categoría que no existe tiene que rechazarse antes del resumen")
	}
	b, _ := json.Marshal(res.StructuredContent)
	if !strings.Contains(string(b), "categoria_inexistente") || !strings.Contains(string(b), "que_hacer") {
		t.Fatalf("error: %s", b)
	}
}

func TestConectorInvalido(t *testing.T) {
	_, err := adaptador.Parsear([]byte(`
organismo: {id: x, nombre: X}
fuentes: {db: {tipo: sql, driver: sqlite, dsn: "file:x.db"}}
operaciones:
  consultar_expediente: {fuente: db, sql: "DELETE FROM EXPTE"}
  borrar_todo: {fuente: db}
`))
	if err == nil || !strings.Contains(err.Error(), "SELECT") || !strings.Contains(err.Error(), "borrar_todo") {
		t.Fatalf("err = %v", err)
	}
}
