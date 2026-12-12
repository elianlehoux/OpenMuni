package demo_test

import (
	"bytes"
	"context"
	"testing"

	"openmuni/internal/demo"
)

// Prueba de punta a punta: el mismo recorrido que muestra openmuni-demo.
func TestRecorridoCompleto(t *testing.T) {
	ctx := context.Background()
	e, err := demo.Levantar(ctx, "../..")
	if err != nil {
		t.Fatal(err)
	}
	defer e.Cerrar()
	cs, err := e.Cliente(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	var out bytes.Buffer
	if err := demo.Guion(ctx, cs, &out); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if err := e.GuionEmpleado(ctx, &out); err != nil {
		t.Fatalf("lado del municipio: %v\n%s", err, out.String())
	}
	t.Log(out.String())
}
