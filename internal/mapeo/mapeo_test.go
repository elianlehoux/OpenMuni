package mapeo_test

import (
	"context"
	"errors"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"openmuni/internal/adaptador"
	"openmuni/internal/legado"
	"openmuni/internal/mapeo"
	"openmuni/internal/perfil"
)

// El generador mira el sistema simulado de Villa Ejemplo (su OpenAPI, su
// base de expedientes y su portal), propone un conector y ese conector, sin
// retoques, tiene que funcionar con el adaptador.
func TestGeneraConectorQueFunciona(t *testing.T) {
	db := filepath.Join(t.TempDir(), "legado.db")
	sis, err := legado.Abrir(db)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(sis.Handler())
	defer srv.Close()
	defer sis.Cerrar()
	ctx := context.Background()

	rel, err := mapeo.Relevar(ctx, mapeo.Origenes{
		OpenAPI: srv.URL + "/openapi.json",
		SQLite:  db,
		HTML:    []string{srv.URL + "/portal/municipio"},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	c, inf := mapeo.Generar(mapeo.Entrada{
		Organismo: perfil.Municipio{ID: "villa-ejemplo", Nombre: "Villa Ejemplo", Provincia: "Entre Ríos"},
		API:       rel.API, BaseAPI: srv.URL,
		Tablas: rel.Tablas, DSN: "file:" + db + "?mode=ro",
		Paginas: rel.Paginas,
	})
	t.Log("\n" + inf.Resumen())

	esperadas := []string{"info_municipio", "buscar_tramites", "ver_tramite", "consultar_expediente",
		"listar_categorias_reclamo", "crear_reclamo", "consultar_reclamo"}
	for _, n := range esperadas {
		if _, ok := c.Operaciones[n]; !ok {
			t.Errorf("no generó %s", n)
		}
	}
	// El YAML tiene que poder releerse y validarse.
	y, err := mapeo.YAML(c, inf, "prueba")
	if err != nil {
		t.Fatal(err)
	}
	c2, err := adaptador.Parsear(y)
	if err != nil {
		t.Fatalf("%v\n%s", err, y)
	}

	b, err := adaptador.Nuevo(c2, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Cerrar()

	info, err := b.Info(ctx)
	if err != nil || !strings.Contains(info.Telefono, "555-0100") || info.Horario == "" {
		t.Errorf("info: %+v %v", info, err)
	}
	ts, err := b.BuscarTramites(ctx, "poda")
	if err != nil || len(ts) != 1 || ts[0].ID != "T-045" || !ts[0].Online {
		t.Fatalf("buscar poda: %+v %v", ts, err)
	}
	tr, err := b.VerTramite(ctx, "T-022")
	if err != nil || len(tr.Requisitos) != 4 {
		t.Errorf("ver T-022: %+v %v", tr, err)
	}
	ex, err := b.ConsultarExpediente(ctx, "2026-0815", "28111222")
	if err != nil || ex.Estado != "en_curso" || len(ex.Movimientos) != 3 {
		t.Errorf("expediente: %+v %v", ex, err)
	}
	if _, err := b.ConsultarExpediente(ctx, "2026-0815", "1"); !errors.Is(err, perfil.ErrNoEncontrado) {
		t.Errorf("con DNI equivocado debería no encontrarlo: %v", err)
	}
	cats, err := b.CategoriasReclamo(ctx)
	if err != nil || len(cats) != 3 {
		t.Errorf("categorías: %+v %v", cats, err)
	}
	r, err := b.CrearReclamo(ctx, perfil.NuevoReclamo{Categoria: "LUM", Descripcion: "Luz apagada", Direccion: "Belgrano 120",
		Vecino: perfil.Vecino{Nombre: "Ana Pérez", DNI: "30111222"}})
	if err != nil || r.Numero == "" || r.Estado != "recibido" {
		t.Fatalf("crear reclamo: %+v %v", r, err)
	}
	r2, err := b.ConsultarReclamo(ctx, r.Numero)
	if err != nil || r2.Direccion != "Belgrano 120" {
		t.Errorf("consultar reclamo: %+v %v", r2, err)
	}
}

func TestOpenAPIInvalido(t *testing.T) {
	if _, err := mapeo.LeerOpenAPI([]byte("no es json")); err == nil {
		t.Fatal("esperaba error")
	}
}

func TestExtraerYAML(t *testing.T) {
	y, notas, err := mapeo.ExtraerYAML("Acá va:\n```yaml\nversion: \"0.1\"\n```\n- cambié la ruta\n")
	if err != nil || y != "version: \"0.1\"\n" || notas != "- cambié la ruta" {
		t.Fatalf("%q %q %v", y, notas, err)
	}
	if _, _, err := mapeo.ExtraerYAML("sin bloque"); err == nil {
		t.Fatal("esperaba error")
	}
}
