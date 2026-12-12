package router_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"openmuni/internal/perfil"
	"openmuni/internal/plataforma"
	"openmuni/internal/router"
)

// plataformaConDescriptor levanta una plataforma y devuelve su dirección base.
func plataformaConDescriptor(t *testing.T) string {
	t.Helper()
	sem, err := plataforma.LeerSemilla("../../semillas/libertador-san-martin.json")
	if err != nil {
		t.Fatal(err)
	}
	s, err := plataforma.Abrir(":memory:", sem.Municipio, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Cargar(context.Background(), sem); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(plataforma.APICon(s, plataforma.Config{Interop: plataforma.Interop{Contacto: "sistemas@muni.example"}}))
	t.Cleanup(func() { srv.Close(); s.Cerrar() })
	return srv.URL
}

func TestFederado_ImportarDescriptores(t *testing.T) {
	base := plataformaConDescriptor(t)
	ctx := context.Background()
	c := router.ClienteDescubrimiento()
	d, err := router.DescubrirOrganismo(ctx, c, base)
	if err != nil {
		t.Fatal(err)
	}
	if d.ID != "libertador-san-martin" || d.MCP != base+"/mcp" || d.Perfil.Capacidades[perfil.CapOpen311] == "" ||
		!slices.Contains(d.Localidades, "Libertador San Martín") || d.Contacto.Email != "sistemas@muni.example" {
		t.Fatalf("descriptor: %+v", d)
	}

	// Un registro anterior con decisiones del operador que se conservan.
	viejo, err := router.NuevoRegistro(router.Organismo{ID: "libertador-san-martin", Nombre: "Viejo nombre", Nivel: router.Municipal,
		Provincia: "Entre Ríos", Localidades: []string{"Libertador San Martín"}, MCP: "http://viejo:8080/mcp", Bloqueadas: []string{"iniciar_tramite"}},
		router.Organismo{ID: "nacional", Nombre: "Nacional", Nivel: router.Nacional, MCP: "http://nacional:8080/mcp"})
	if err != nil {
		t.Fatal(err)
	}
	malo := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(perfil.DescriptorPublico{Formato: perfil.FormatoDescubrimiento, ID: "intruso", Nombre: "Intruso",
			Nivel: router.Municipal, Provincia: "Entre Ríos", Localidades: []string{"Libertador San Martín"},
			MCP: "https://otro-sitio.example/mcp", Perfil: perfil.Descriptor{Version: "0.3"}})
	}))
	defer malo.Close()
	reg, res := router.Importar(ctx, c, viejo, []string{base, malo.URL, "ftp://x"})
	if len(res) != 3 || res[0].Error != nil || res[0].Nuevo || !slices.Contains(res[0].Cambio, "mcp") {
		t.Fatalf("resultado: %+v", res)
	}
	if res[1].Error == nil || !strings.Contains(res[1].Error.Error(), "otro servidor") || res[2].Error == nil {
		t.Errorf("tenían que fallar: %v / %v", res[1].Error, res[2].Error)
	}
	o, ok := reg.Buscar("libertador-san-martin")
	if !ok || o.MCP != base+"/mcp" || !slices.Equal(o.Bloqueadas, []string{"iniciar_tramite"}) || o.Contacto != "sistemas@muni.example" {
		t.Fatalf("organismo importado: %+v", o)
	}
	if _, ok := reg.Buscar("nacional"); !ok {
		t.Error("se perdió un organismo que no estaba en la importación")
	}
	var b bytes.Buffer
	if err := router.EscribirRegistro(&b, reg, "prueba"); err != nil {
		t.Fatal(err)
	}
	ruta := filepath.Join(t.TempDir(), "registro.yaml")
	if err := os.WriteFile(ruta, b.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	leido, err := router.LeerRegistro(ruta)
	if err != nil {
		t.Fatalf("%v\n%s", err, b.String())
	}
	if o, _ := leido.Buscar("libertador-san-martin"); o.MCP != base+"/mcp" || len(o.Bloqueadas) != 1 {
		t.Errorf("registro releído: %+v", o)
	}
}

func TestFederado_DescriptoresInvalidos(t *testing.T) {
	ctx := context.Background()
	casos := map[string]http.HandlerFunc{
		"redirección": func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "https://otro.example/", http.StatusFound)
		},
		"enorme": func(w http.ResponseWriter, r *http.Request) {
			w.Write([]byte(`{"formato":"` + strings.Repeat("x", 70<<10) + `"}`))
		},
		"no json": func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("<html>")) },
		"incompleto": func(w http.ResponseWriter, r *http.Request) {
			w.Write([]byte(`{"formato":"openmuni-descubrimiento/1","id":"Mal Id","nivel":"barrial","mcp":"http://ejemplo.com/mcp"}`))
		},
	}
	for nombre, h := range casos {
		srv := httptest.NewServer(h)
		_, err := router.DescubrirOrganismo(ctx, router.ClienteDescubrimiento(), srv.URL)
		srv.Close()
		if err == nil {
			t.Errorf("%s: tenía que fallar", nombre)
		}
	}
	if _, err := router.DescubrirOrganismo(ctx, router.ClienteDescubrimiento(), "http://muni.example.com"); err == nil ||
		!strings.Contains(err.Error(), "https") {
		t.Errorf("http por internet: %v", err)
	}
}

func TestCache_LecturasNoPersonales(t *testing.T) {
	mcpURL := levantar(t, "libertador-san-martin.json")
	reg, err := router.NuevoRegistro(router.Organismo{ID: "lsm", Nombre: "LSM", Nivel: router.Municipal, Provincia: "Entre Ríos",
		Localidades: []string{"Libertador San Martín"}, MCP: mcpURL})
	if err != nil {
		t.Fatal(err)
	}
	ahora := time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)
	r := router.Nuevo(reg, router.Opciones{Reloj: func() time.Time { return ahora }})
	defer r.Cerrar()
	ctx := context.Background()
	llamarLSM := func(h string, args map[string]any) {
		t.Helper()
		if _, err := r.Llamar(ctx, "lsm", h, args); err != nil {
			t.Fatalf("%s: %v", h, err)
		}
	}
	llamarLSM("buscar_tramites", map[string]any{"texto": "licencia"})
	llamarLSM("buscar_tramites", map[string]any{"texto": "licencia"})
	if a, f := r.EstadisticasCache(); a != 1 || f != 1 {
		t.Errorf("aciertos %d, fallos %d; quería 1 y 1", a, f)
	}
	// Con la dirección del vecino no se recuerda; por barrio sí.
	llamarLSM("que_dia_pasa_la_basura", map[string]any{"direccion": "Calle Principal 250"})
	llamarLSM("que_dia_pasa_la_basura", map[string]any{"direccion": "Calle Principal 250"})
	llamarLSM("consultar_reclamo", map[string]any{"numero": "REC-AAAA-BBBB"})
	if a, f := r.EstadisticasCache(); a != 1 || f != 1 {
		t.Errorf("se recordó una lectura personal: aciertos %d, fallos %d", a, f)
	}
	// Vence.
	ahora = ahora.Add(3 * time.Minute)
	llamarLSM("buscar_tramites", map[string]any{"texto": "licencia"})
	if a, f := r.EstadisticasCache(); a != 1 || f != 2 {
		t.Errorf("después de vencer: aciertos %d, fallos %d", a, f)
	}

	sin := router.Nuevo(reg, router.Opciones{VidaCache: -1})
	defer sin.Cerrar()
	for range 2 {
		if _, err := sin.Llamar(ctx, "lsm", "buscar_tramites", map[string]any{"texto": "licencia"}); err != nil {
			t.Fatal(err)
		}
	}
	if a, f := sin.EstadisticasCache(); a != 0 || f != 0 {
		t.Errorf("caché desactivada: %d %d", a, f)
	}
}
