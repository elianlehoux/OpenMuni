package plataforma

import (
	"slices"
	"testing"
)

// Una migración de número menor que llega después (otro frente de trabajo
// que se mergea más tarde) se aplica igual, sin bajar user_version.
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
	nums := map[int]bool{}
	for _, m := range ms {
		nums[m.numero] = true
	}
	hueco := 0
	for i := 1; i < VersionEsquema(); i++ {
		if !nums[i] {
			hueco = i
			break
		}
	}
	if hueco == 0 {
		t.Skip("no quedan huecos en la numeración")
	}
	tardia := append(ms, migracion{numero: hueco, nombre: "tardia.sql", sql: `CREATE TABLE prueba_hueco (x INTEGER)`})
	for range 2 { // la segunda vez no hace nada
		if err := s.aplicarMigraciones(ctxb, ordenar(tardia)); err != nil {
			t.Fatal(err)
		}
	}
	if contarFilas(t, s, "prueba_hueco") != 0 {
		t.Fatal("la tabla de la migración tardía no está")
	}
	var v int
	s.db.QueryRow(`PRAGMA user_version`).Scan(&v)
	if v != VersionEsquema() {
		t.Fatalf("user_version = %d, esperaba %d", v, VersionEsquema())
	}
	var n int
	s.db.QueryRow(`SELECT count(*) FROM migraciones_aplicadas WHERE numero=?`, hueco).Scan(&n)
	if n != 1 {
		t.Fatalf("la migración tardía quedó anotada %d veces", n)
	}
}

func ordenar(ms []migracion) []migracion {
	out := slices.Clone(ms)
	slices.SortFunc(out, func(a, b migracion) int { return a.numero - b.numero })
	return out
}
