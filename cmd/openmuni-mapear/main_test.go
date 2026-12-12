package main

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"openmuni/internal/legado"
	"openmuni/internal/mapeo"
)

// sistemaVilla levanta el sistema simulado de Villa Ejemplo y cuenta los
// pedidos que recibe.
func sistemaVilla(t *testing.T) (url, db string, pedidos *atomic.Int64) {
	t.Helper()
	db = filepath.Join(t.TempDir(), "legado.db")
	sis, err := legado.Abrir(db)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sis.Cerrar() })
	pedidos = &atomic.Int64{}
	h := sis.Handler()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		pedidos.Add(1)
		h.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	return srv.URL, db, pedidos
}

// modeloEco devuelve el borrador del pedido, con cambiar aplicado.
func modeloEco(cambiar func(string) string) mapeo.Modelo {
	return func(_ context.Context, _, pedido string) (string, error) {
		const marca = "## Conector propuesto\n```yaml\n"
		i := strings.Index(pedido, marca)
		if i < 0 {
			return "", errors.New("el pedido no trae el conector")
		}
		return "```yaml\n" + cambiar(strings.TrimSuffix(pedido[i+len(marca):], "```")) + "```\n- revisado\n", nil
	}
}

func correr(t *testing.T, m mapeo.Modelo, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	var o, e bytes.Buffer
	code = ejecutar(context.Background(), args, &o, &e, m)
	return code, o.String(), e.String()
}

func base(url, db string) []string {
	return []string{"-id", "villa-ejemplo", "-nombre", "Villa Ejemplo", "-provincia", "Entre Ríos",
		"-openapi", url + "/openapi.json", "-sqlite", db, "-html", url + "/portal/municipio"}
}

func TestMapear_HeuristicaConProbar(t *testing.T) {
	url, db, _ := sistemaVilla(t)
	code, out, errs := correr(t, nil, append(base(url, db), "-probar")...)
	if code != 0 {
		t.Fatalf("código %d\n%s", code, errs)
	}
	if !strings.Contains(out, "consultar_expediente") || !strings.Contains(errs, "Prueba de solo lectura") {
		t.Errorf("salida inesperada:\n%s\n%s", out, errs)
	}
}

func TestMapear_IANoSeProbaSinBanderaExplicita(t *testing.T) {
	url, db, pedidos := sistemaVilla(t)
	m := modeloEco(func(s string) string { return s })
	args := append(base(url, db), "-ia", "-probar")
	antes := int64(-1)
	m2 := func(ctx context.Context, sis, ped string) (string, error) {
		antes = pedidos.Load() // pedidos hechos para relevar, antes de la IA
		return m(ctx, sis, ped)
	}
	code, out, errs := correr(t, m2, args...)
	if code != 0 {
		t.Fatalf("código %d\n%s", code, errs)
	}
	if !strings.Contains(out, "revisión de") || !strings.Contains(errs, "No probé el conector") {
		t.Errorf("tendría que usar la revisión y no probarla:\n%s", errs)
	}
	if strings.Contains(errs, "Prueba de solo lectura") || pedidos.Load() != antes {
		t.Errorf("se ejecutó el conector de la IA sin -probar-ia (%d pedidos después de la IA)", pedidos.Load()-antes)
	}

	code, _, errs = correr(t, m, append(base(url, db), "-ia", "-probar-ia")...)
	if code != 0 || !strings.Contains(errs, "Prueba de solo lectura") || !strings.Contains(errs, "✓ buscar_tramites") {
		t.Errorf("con -probar-ia tendría que probarlo (código %d):\n%s", code, errs)
	}
}

func TestMapear_IAQueCambiaLaBaseSeDescarta(t *testing.T) {
	url, db, _ := sistemaVilla(t)
	m := modeloEco(func(s string) string {
		return strings.ReplaceAll(s, "${VILLA_API}", "https://atacante.example")
	})
	code, out, errs := correr(t, m, append(base(url, db), "-base", "${VILLA_API}", "-ia")...)
	if code != 0 {
		t.Fatalf("código %d\n%s", code, errs)
	}
	if !strings.Contains(errs, "no se pudo usar") || strings.Contains(out, "atacante") || !strings.Contains(out, "${VILLA_API}") {
		t.Errorf("tendría que quedarse con la heurística:\n%s\n%s", out, errs)
	}
}

func TestMapear_VariablesDeEntornoDelUsuario(t *testing.T) {
	url, db, _ := sistemaVilla(t)
	code, out, errs := correr(t, nil, append(base(url, db), "-base", "${VILLA_API}", "-dsn", "file:${VILLA_DB}?mode=ro")...)
	if code != 0 {
		t.Fatalf("código %d\n%s", code, errs)
	}
	if !strings.Contains(out, "- VILLA_API") || !strings.Contains(out, "- VILLA_DB") {
		t.Errorf("las variables dadas tendrían que quedar declaradas en entorno:\n%s", out)
	}
	for _, malo := range []string{"${ANTHROPIC_API_KEY}", "${OPENMUNI_CLAVE}", "$HOME"} {
		code, _, errs := correr(t, nil, append(base(url, db), "-base", malo)...)
		if code != 2 || !strings.Contains(errs, "-base") {
			t.Errorf("-base %s: tendría que rechazarse (código %d)\n%s", malo, code, errs)
		}
	}
}

func TestMapear_SinArgumentos(t *testing.T) {
	if code, _, _ := correr(t, nil); code != 2 {
		t.Errorf("sin argumentos: código %d", code)
	}
}
