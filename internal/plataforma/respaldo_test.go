package plataforma

import (
	"context"
	"path/filepath"
	"testing"
)

func TestRespaldar(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	origen := filepath.Join(dir, "muni.db")
	sem, err := LeerSemilla("../../semillas/libertador-san-martin.json")
	if err != nil {
		t.Fatal(err)
	}
	s, err := Abrir(origen, sem.Municipio, "")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Cerrar()
	if err := s.Cargar(ctx, sem); err != nil {
		t.Fatal(err)
	}
	// Con la plataforma abierta (WAL), el respaldo ve lo ya confirmado.
	destino := filepath.Join(dir, "respaldo.db")
	if err := Respaldar(ctx, origen, destino); err != nil {
		t.Fatal(err)
	}
	c, err := Abrir(destino, sem.Municipio, "")
	if err != nil {
		t.Fatal(err)
	}
	defer c.Cerrar()
	contar := func(st *Store) (n int) {
		if err := st.db.QueryRowContext(ctx, `SELECT count(*) FROM oficinas`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if a, b := contar(s), contar(c); a == 0 || a != b {
		t.Fatalf("oficinas: origen %d, respaldo %d", a, b)
	}
	if err := Respaldar(ctx, origen, destino); err == nil {
		t.Fatal("pisó un respaldo existente")
	}
	if err := Respaldar(ctx, filepath.Join(dir, "no-existe.db"), filepath.Join(dir, "x.db")); err == nil {
		t.Fatal("respaldó una base inexistente")
	}
	if err := Respaldar(ctx, ":memory:", filepath.Join(dir, "y.db")); err == nil {
		t.Fatal("respaldó una base en memoria")
	}
}
