package plataforma

import (
	"testing"
	"time"

	"openmuni/internal/perfil"
)

// Fuzzing de las entradas que llegan del vecino (o del modelo) sin validar.
// go test ./internal/plataforma -run '^$' -fuzz FuzzBuscarTramites -fuzztime 30s

func FuzzBuscarTramites(f *testing.F) {
	for _, s := range []string{"", "licencia", "%", "_", "'", "ÁRBOL", "a b c d e f", "\x00", "😀"} {
		f.Add(s)
	}
	s := nuevaPruebaF(f)
	todos, _ := s.BuscarTramites(ctxb, "")
	f.Fuzz(func(t *testing.T, q string) {
		l, err := s.BuscarTramites(ctxb, q)
		if err != nil {
			t.Fatalf("%q: %v", q, err)
		}
		if len(l) > len(todos) {
			t.Fatalf("%q devolvió más que el catálogo", q)
		}
	})
}

func FuzzTurnosDisponibles(f *testing.F) {
	f.Add("2026-12-15", "2026-12-20")
	f.Add("", "")
	f.Add("2026-02-30", "2026-03-01")
	f.Add("0000-01-01", "9999-12-31")
	s := nuevaPruebaF(f)
	f.Fuzz(func(t *testing.T, desde, hasta string) {
		l, err := s.TurnosDisponibles(ctxb, "licencias", desde, hasta)
		if err != nil {
			return
		}
		if len(l) > 63*10 { // 2 meses x 10 cupos por día
			t.Fatalf("%q-%q: %d cupos", desde, hasta, len(l))
		}
		for _, c := range l {
			if _, err := time.Parse(formatoCupo, c.Inicio); err != nil {
				t.Fatalf("cupo con formato inválido %q", c.Inicio)
			}
		}
	})
}

func FuzzReservarTurno(f *testing.F) {
	f.Add("2026-12-15T08:00", "30123456")
	f.Add("2026-12-15T08:00:00", "30.123.456")
	f.Add("2026-12-15T07:59", "")
	s := nuevaPruebaF(f)
	f.Fuzz(func(t *testing.T, inicio, dni string) {
		tur, err := s.ReservarTurno(ctxb, perfil.NuevaReserva{ServicioID: "licencias", Inicio: inicio, Vecino: perfil.Vecino{Nombre: "F", DNI: dni}})
		if err != nil {
			return
		}
		if tur.Inicio != inicio {
			t.Fatalf("reservó %q pidiendo %q", tur.Inicio, inicio)
		}
		s.CancelarTurno(ctxb, tur.Codigo, dni)
	})
}

func nuevaPruebaF(f *testing.F) *Store {
	sem, err := LeerSemilla("../../semillas/libertador-san-martin.json")
	if err != nil {
		f.Fatal(err)
	}
	s, err := Abrir(":memory:", sem.Municipio, "")
	if err != nil {
		f.Fatal(err)
	}
	f.Cleanup(func() { s.Cerrar() })
	s.FijarReloj(func() time.Time { return time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC) })
	if err := s.Cargar(ctxb, sem); err != nil {
		f.Fatal(err)
	}
	return s
}
