package conformidad_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"openmuni/internal/conformidad"
	"openmuni/internal/plataforma"
)

// Un organismo que declara Open311 pero publica la descripción del vecino
// y acepta altas sin api_key no pasa el punto de interoperabilidad.
func TestContrato_InteropDetectaDatosPersonales(t *testing.T) {
	sem, err := plataforma.LeerSemilla("../../semillas/libertador-san-martin.json")
	if err != nil {
		t.Fatal(err)
	}
	s, err := plataforma.Abrir(":memory:", sem.Municipio, "")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Cerrar()
	s.FijarReloj(func() time.Time { return time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC) })
	if err := s.Cargar(context.Background(), sem); err != nil {
		t.Fatal(err)
	}
	h := plataforma.API(s, "")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/open311/v2/requests.json":
			if r.Method == http.MethodPost {
				w.WriteHeader(http.StatusCreated)
				io.WriteString(w, `[{"service_request_id":"1"}]`)
				return
			}
			io.WriteString(w, `[{"service_request_id":"1","status":"open","description":"Lo reclamó Ana Pérez, DNI 30123456"}]`)
			return
		}
		h.ServeHTTP(w, r)
	}))
	defer srv.Close()
	res, err := conformidad.Correr(context.Background(), srv.URL+"/mcp", conformidad.Opciones{})
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range res {
		if r.Punto != "interoperabilidad" {
			continue
		}
		d := strings.Join(r.Detalles, "\n")
		if r.Estado != conformidad.Falla || !strings.Contains(d, "publica description") || !strings.Contains(d, "sin api_key respondió 201") {
			t.Errorf("%s: %s", r.Estado, d)
		}
		return
	}
	t.Fatal("no corrió el punto interoperabilidad")
}
