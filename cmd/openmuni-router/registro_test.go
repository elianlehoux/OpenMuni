package main

import (
	"bytes"
	"context"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"openmuni/internal/plataforma"
	"openmuni/internal/router"
)

func TestComandoRegistro(t *testing.T) {
	sem, err := plataforma.LeerSemilla("../../semillas/libertador-san-martin.json")
	if err != nil {
		t.Fatal(err)
	}
	s, err := plataforma.Abrir(":memory:", sem.Municipio, "")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Cerrar()
	if err := s.Cargar(context.Background(), sem); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(plataforma.API(s, ""))
	defer srv.Close()

	dir := t.TempDir()
	lista := filepath.Join(dir, "organismos.txt")
	os.WriteFile(lista, []byte("# municipios de prueba\n"+srv.URL+"\n"), 0o600)
	salida := filepath.Join(dir, "registro.yaml")
	var out, errw bytes.Buffer
	if c := comandoRegistro([]string{"importar", "-lista", lista, "-salida", salida}, &out, &errw); c != 0 {
		t.Fatalf("importar: %d %s", c, errw.String())
	}
	if !strings.Contains(errw.String(), "nuevo  libertador-san-martin") {
		t.Errorf("salida: %s", errw.String())
	}
	reg, err := router.LeerRegistro(salida)
	if err != nil || len(reg.Organismos) != 1 || reg.Organismos[0].MCP != srv.URL+"/mcp" {
		t.Fatalf("registro: %+v %v", reg, err)
	}
	out.Reset()
	if c := comandoRegistro([]string{"validar", "-registro", salida, "-en-linea"}, &out, &errw); c != 0 ||
		!strings.Contains(out.String(), "libertador-san-martin: al día") {
		t.Errorf("validar: %d %s", c, out.String())
	}
	if c := comandoRegistro([]string{"importar", "http://muni.example.com"}, &out, &errw); c != 1 {
		t.Errorf("http por internet tenía que fallar: %d", c)
	}
	if c := comandoRegistro([]string{"otro"}, &out, &errw); c != 2 {
		t.Errorf("subcomando desconocido: %d", c)
	}
	if c := comandoRegistro([]string{"validar", "-registro", "../../config/registro.yaml"}, &out, &errw); c != 0 {
		t.Errorf("el registro del repositorio no valida: %s", errw.String())
	}
}
