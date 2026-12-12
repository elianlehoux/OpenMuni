package plataforma

import (
	"slices"
	"strings"
	"testing"
)

// Una migración de número menor que llega después (otro frente de trabajo
// que se mergea más tarde) se aplica igual, sin bajar user_version; una
// base con una migración que el programa no conoce no se toca.
func TestMigraciones_ToleranHuecos(t *testing.T) {
	sem, _ := LeerSemilla("../../semillas/libertador-san-martin.json")
	ruta := t.TempDir() + "/huecos.db"
	s, err := Abrir(ruta, sem.Municipio, "")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Cerrar()
	ms, err := migraciones()
	if err != nil {
		t.Fatal(err)
	}
	for i := 1; i < len(ms); i++ {
		if ms[i].numero <= ms[i-1].numero {
			t.Fatalf("migraciones fuera de orden: %s antes de %s", ms[i-1].nombre, ms[i].nombre)
		}
	}
	v := VersionEsquema()
	alta := migracion{numero: v + 10, nombre: "alta.sql", sql: `CREATE TABLE prueba_alta (x INTEGER)`}
	tardia := migracion{numero: v + 5, nombre: "tardia.sql", sql: `CREATE TABLE prueba_hueco (x INTEGER)`}

	// Primero llega la de número alto (deja un hueco)...
	if err := s.aplicarMigraciones(ctxb, ordenar(append(slices.Clone(ms), alta))); err != nil {
		t.Fatal(err)
	}
	// ...después la del hueco. La segunda vez no hace nada.
	for range 2 {
		if err := s.aplicarMigraciones(ctxb, ordenar(append(slices.Clone(ms), alta, tardia))); err != nil {
			t.Fatal(err)
		}
	}
	if contarFilas(t, s, "prueba_hueco") != 0 {
		t.Fatal("la tabla de la migración tardía no está")
	}
	var uv int
	s.db.QueryRow(`PRAGMA user_version`).Scan(&uv)
	if uv != alta.numero {
		t.Fatalf("user_version = %d, esperaba %d (no tiene que bajar)", uv, alta.numero)
	}
	var n int
	s.db.QueryRow(`SELECT count(*) FROM migraciones_aplicadas WHERE numero=?`, tardia.numero).Scan(&n)
	if n != 1 {
		t.Fatalf("la migración tardía quedó anotada %d veces", n)
	}

	// Un programa que no conoce una migración aplicada no sigue.
	err = s.aplicarMigraciones(ctxb, ordenar(append(slices.Clone(ms), alta)))
	if err == nil || !strings.Contains(err.Error(), "no conoce") {
		t.Fatalf("esperaba error por migración desconocida, salió %v", err)
	}
}

func ordenar(ms []migracion) []migracion {
	out := slices.Clone(ms)
	slices.SortFunc(out, func(a, b migracion) int { return a.numero - b.numero })
	return out
}
