package main

import (
	"bytes"
	"context"
	"net/http/httptest"
	"strings"
	"testing"

	"openmuni/internal/demo"
)

func TestConformidad_VillaEjemplo(t *testing.T) {
	v, err := demo.LevantarVillaEjemplo(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer v.Cerrar()
	var out, errs bytes.Buffer
	code := ejecutar(context.Background(), []string{"-url", v.URLMCP, "-escribir",
		"-expediente", demo.ExpedienteVilla, "-dni", demo.DNIExpedienteVilla}, &out, &errs)
	if code != 0 {
		t.Fatalf("código %d\n%s\n%s", code, out.String(), errs.String())
	}
	for _, esperado := range []string{"OK       reclamos_escritura", "OMITIDO  turnos", "0 FALLA"} {
		if !strings.Contains(out.String(), esperado) {
			t.Errorf("falta %q en:\n%s", esperado, out.String())
		}
	}
	t.Log("\n" + out.String())
}

func TestConformidad_SinEscriturasPorDefecto(t *testing.T) {
	v, err := demo.LevantarVillaEjemplo(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer v.Cerrar()
	var out, errs bytes.Buffer
	if code := ejecutar(context.Background(), []string{v.URLMCP}, &out, &errs); code != 0 {
		t.Fatalf("código %d\n%s\n%s", code, out.String(), errs.String())
	}
	if !strings.Contains(out.String(), "OMITIDO  reclamos_escritura") || !strings.Contains(out.String(), "Sin escrituras") {
		t.Errorf("sin -escribir no tendría que crear reclamos:\n%s", out.String())
	}
}

func TestConformidad_Errores(t *testing.T) {
	var out, errs bytes.Buffer
	if code := ejecutar(context.Background(), nil, &out, &errs); code != 2 {
		t.Errorf("sin URL: código %d", code)
	}
	if code := ejecutar(context.Background(), []string{"-url", "http://x/mcp", "-expediente", "1"}, &out, &errs); code != 2 {
		t.Errorf("-expediente sin -dni: código %d", code)
	}
	ts := httptest.NewServer(nil)
	ts.Close()
	if code := ejecutar(context.Background(), []string{"-url", ts.URL + "/mcp"}, &out, &errs); code != 2 {
		t.Errorf("URL caída: código %d", code)
	}
}
