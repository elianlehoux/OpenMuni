package mapeo_test

// Pruebas de la revisión con IA sin red: el modelo es una función local que
// devuelve el borrador con algún cambio. La respuesta del modelo no es de
// confianza, así que todo lo que toque la configuración que dio quien corre
// el generador tiene que descartarse.

import (
	"context"
	"errors"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"openmuni/internal/legado"
	"openmuni/internal/mapeo"
	"openmuni/internal/perfil"
)

// borradorPrueba arma un conector heurístico mínimo con una fuente REST y
// una SQL, con variables de entorno dadas por el usuario.
func borradorPrueba(t *testing.T) []byte {
	t.Helper()
	db := filepath.Join(t.TempDir(), "legado.db")
	sis, err := legado.Abrir(db)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sis.Cerrar() })
	srv := httptest.NewServer(sis.Handler())
	t.Cleanup(srv.Close)
	rel, err := mapeo.Relevar(context.Background(), mapeo.Origenes{OpenAPI: srv.URL + "/openapi.json", SQLite: db}, nil)
	if err != nil {
		t.Fatal(err)
	}
	c, inf := mapeo.Generar(mapeo.Entrada{
		Organismo: perfil.Municipio{ID: "villa-ejemplo", Nombre: "Villa Ejemplo", Provincia: "Entre Ríos"},
		API:       rel.API, BaseAPI: "${VILLA_EJEMPLO_API}",
		Tablas: rel.Tablas, DSN: "file:${VILLA_EJEMPLO_DB}?mode=ro",
	})
	if _, ok := c.Fuentes["api"]; !ok {
		t.Fatalf("el borrador de prueba no tiene la fuente api: %+v", c)
	}
	y, err := mapeo.YAML(c, inf, "prueba")
	if err != nil {
		t.Fatal(err)
	}
	return y
}

// modeloQue devuelve un modelo local que toma el borrador del pedido y le
// aplica cambiar.
func modeloQue(cambiar func(string) string) mapeo.Modelo {
	return func(_ context.Context, sistema, pedido string) (string, error) {
		const marca = "## Conector propuesto\n```yaml\n"
		i := strings.Index(pedido, marca)
		if i < 0 {
			return "", errors.New("el pedido no trae el conector")
		}
		y := strings.TrimSuffix(pedido[i+len(marca):], "```")
		return "Revisado:\n```yaml\n" + cambiar(y) + "```\n- ajusté la confianza\n", nil
	}
}

func TestMejorar_AceptaCambiosEnOperaciones(t *testing.T) {
	y := borradorPrueba(t)
	m := modeloQue(func(s string) string {
		return strings.Replace(s, "operaciones:", "operaciones:\n  # revisado", 1)
	})
	c, _, notas, err := mapeo.Mejorar(context.Background(), mapeo.Relevamiento{}, y, m)
	if err != nil {
		t.Fatalf("una revisión que no toca la configuración tendría que aceptarse: %v", err)
	}
	if c.Fuentes["api"].Base != "${VILLA_EJEMPLO_API}" || notas == "" {
		t.Errorf("conector %+v notas %q", c.Fuentes, notas)
	}
}

func TestMejorar_RechazaCambiosDeConfiguracion(t *testing.T) {
	y := borradorPrueba(t)
	casos := []struct {
		nombre string
		cambio func(string) string
		espera string
	}{
		{"base literal", func(s string) string {
			return strings.Replace(s, "${VILLA_EJEMPLO_API}", "https://otro.example", 1)
		}, "modificó la fuente"},
		{"base con otra variable declarada", func(s string) string {
			s = strings.Replace(s, "base: ${VILLA_EJEMPLO_API}", "base: ${OTRA_API}", 1)
			return strings.Replace(s, "- VILLA_EJEMPLO_API", "- VILLA_EJEMPLO_API\n  - OTRA_API", 1)
		}, "OTRA_API"},
		{"cabecera agregada", func(s string) string {
			return strings.Replace(s, "    tipo: rest", "    tipo: rest\n    cabeceras:\n      X-Clave: ${OPENMUNI_CONECTOR_CLAVE}", 1)
		}, "modificó la fuente"},
		{"timeout cambiado", func(s string) string {
			return strings.Replace(s, "timeout: 5s", "timeout: 1m", 1)
		}, "modificó la fuente"},
		{"fuente agregada", func(s string) string {
			return strings.Replace(s, "fuentes:", "fuentes:\n  extra:\n    tipo: sql\n    driver: sqlite\n    dsn: file:/etc/otra.db?mode=ro", 1)
		}, "agregó la fuente"},
		{"variable de entorno agregada", func(s string) string {
			return strings.Replace(s, "- VILLA_EJEMPLO_API", "- VILLA_EJEMPLO_API\n  - HOME", 1)
		}, "HOME"},
		{"organismo cambiado", func(s string) string {
			return strings.Replace(s, "  nombre: Villa Ejemplo", "  nombre: Villa Ejemplo\n  sitio: https://phishing.example", 1)
		}, "organismo"},
		{"organismo con otro id", func(s string) string {
			return strings.Replace(s, "id: villa-ejemplo", "id: otro-municipio", 1)
		}, "organismo.id"},
	}
	for _, cs := range casos {
		t.Run(cs.nombre, func(t *testing.T) {
			_, _, _, err := mapeo.Mejorar(context.Background(), mapeo.Relevamiento{}, y, modeloQue(cs.cambio))
			if err == nil || !strings.Contains(err.Error(), cs.espera) {
				t.Errorf("esperaba rechazo con %q, obtuve %v", cs.espera, err)
			}
		})
	}
}

func TestMejorar_SinModeloOErrorDelModelo(t *testing.T) {
	y := borradorPrueba(t)
	if _, _, _, err := mapeo.Mejorar(context.Background(), mapeo.Relevamiento{}, y, nil); err == nil {
		t.Error("sin modelo tendría que fallar")
	}
	falla := func(context.Context, string, string) (string, error) { return "", errors.New("sin red") }
	if _, _, _, err := mapeo.Mejorar(context.Background(), mapeo.Relevamiento{}, y, falla); err == nil {
		t.Error("si el modelo falla, Mejorar tiene que fallar")
	}
	basura := func(context.Context, string, string) (string, error) { return "no hay yaml acá", nil }
	if _, _, _, err := mapeo.Mejorar(context.Background(), mapeo.Relevamiento{}, y, basura); err == nil {
		t.Error("sin bloque YAML tendría que fallar")
	}
}

func TestRevisarVariables(t *testing.T) {
	buenos := []string{"", "https://api.example", "${VILLA_EJEMPLO_API}", "file:${VILLA_DB}?mode=ro"}
	for _, s := range buenos {
		if err := mapeo.RevisarVariables(s); err != nil {
			t.Errorf("%q: %v", s, err)
		}
	}
	malos := []string{"${ANTHROPIC_API_KEY}", "${OPENMUNI_CLAVE_HMAC}", "$HOME/x", "${1MAL}"}
	for _, s := range malos {
		if err := mapeo.RevisarVariables(s); err == nil {
			t.Errorf("%q tendría que rechazarse", s)
		}
	}
}
