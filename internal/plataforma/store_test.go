package plataforma

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"openmuni/internal/dominio"
	"openmuni/internal/perfil"
)

func nuevaPrueba(t *testing.T) *Store {
	t.Helper()
	sem, err := LeerSemilla("../../semillas/libertador-san-martin.json")
	if err != nil {
		t.Fatal(err)
	}
	s, err := Abrir(":memory:", sem.Municipio, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Cerrar() })
	// Lunes 14 de diciembre de 2026, 06:00 en Argentina.
	s.FijarReloj(func() time.Time { return time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC) })
	if err := s.Cargar(context.Background(), sem); err != nil {
		t.Fatal(err)
	}
	return s
}

var vecina = perfil.Vecino{Nombre: "Ana Pérez", DNI: "30123456", Email: "ana@example.com"}

// toby: los turnos de castración son para una mascota.
var toby = &perfil.Destinatario{Tipo: perfil.ParaMascota, Nombre: "Toby", Especie: "perro"}

func TestBuscarTramitesSinAcentosYPlurales(t *testing.T) {
	s := nuevaPrueba(t)
	ctx := context.Background()
	for q, want := range map[string]string{
		"licencia conducir": "licencia-conducir-original",
		"perros":            "castracion",
		"árbol":             "poda",
		"BROMATOLOGÍA":      "carnet-manipulador",
	} {
		l, err := s.BuscarTramites(ctx, q)
		if err != nil {
			t.Fatal(err)
		}
		ok := false
		for _, x := range l {
			ok = ok || x.ID == want
		}
		if !ok {
			t.Errorf("buscar %q: no aparece %s en %v", q, want, l)
		}
	}
	sem, _ := LeerSemilla("../../semillas/libertador-san-martin.json")
	todos, _ := s.BuscarTramites(ctx, "")
	if len(todos) != len(sem.Tramites) {
		t.Errorf("esperaba %d trámites, hay %d", len(sem.Tramites), len(todos))
	}
}

func TestReclamoConOrdenDeTrabajo(t *testing.T) {
	s := nuevaPrueba(t)
	ctx := context.Background()
	r, err := s.CrearReclamo(ctx, perfil.NuevoReclamo{Categoria: "luminaria", Descripcion: "Poste sin luz", Direccion: "San Martín 300", Vecino: vecina})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := dominio.NormalizarNumero("REC", r.Numero); !ok || r.ClaveSeguimiento == "" || r.Estado != ReclamoRecibido || r.Area != "Alumbrado" {
		t.Fatalf("reclamo inesperado: %+v", r)
	}
	if _, err := s.CambiarEstadoReclamo(ctx, r.Numero, ReclamoResuelto, "", ""); err == nil {
		t.Fatal("no debería poder pasar de recibido a resuelto")
	}
	o, err := s.CrearOrden(ctx, r.Numero, "alumbrado-1", "llevar escalera")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CerrarOrden(ctx, o.ID, ResultadoRealizada, "lámpara cambiada"); err != nil {
		t.Fatal(err)
	}
	r, _ = s.ReclamoInterno(ctx, r.Numero)
	if r.Estado != ReclamoResuelto || len(r.Historial) != 3 {
		t.Fatalf("esperaba resuelto con 3 movimientos: %+v", r)
	}
	tab, _ := s.ArmarTablero(ctx)
	if tab.ReclamosPorEstado[ReclamoResuelto] != 1 || tab.OrdenesAbiertas != 0 {
		t.Fatalf("tablero inesperado: %+v", tab)
	}
}

func TestTurnosSinSobreventa(t *testing.T) {
	s := nuevaPrueba(t)
	ctx := context.Background()
	cupos, err := s.TurnosDisponibles(ctx, "castraciones", "2026-12-14", "2026-12-20")
	if err != nil {
		t.Fatal(err)
	}
	// Martes y jueves, de 8 a 12, cada 60 min: 4 por día, 2 días.
	if len(cupos) != 8 || cupos[0].Inicio != "2026-12-15T08:00" || cupos[0].Libres != 3 {
		t.Fatalf("cupos inesperados: %v", cupos)
	}
	// 10 vecinos distintos intentan el mismo cupo a la vez; entran solo 3.
	var wg sync.WaitGroup
	var mu sync.Mutex
	ok := 0
	for i := range 10 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			v := perfil.Vecino{Nombre: "Vecino", DNI: "3000000" + string(rune('0'+i))}
			if _, err := s.ReservarTurno(ctx, perfil.NuevaReserva{ServicioID: "castraciones", Inicio: "2026-12-15T08:00", Vecino: v, Para: toby}); err == nil {
				mu.Lock()
				ok++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if ok != 3 {
		t.Fatalf("se reservaron %d turnos en un cupo de 3", ok)
	}
	tu, err := s.ReservarTurno(ctx, perfil.NuevaReserva{ServicioID: "castraciones", Inicio: "2026-12-15T09:00", Vecino: vecina, Para: toby})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.ReservarTurno(ctx, perfil.NuevaReserva{ServicioID: "castraciones", Inicio: "2026-12-17T09:00", Vecino: vecina, Para: toby}); err == nil {
		t.Fatal("el mismo DNI no debería tener dos turnos pendientes")
	}
	if _, err := s.CancelarTurno(ctx, tu.Codigo, "99999999"); !errors.Is(err, perfil.ErrNoEncontrado) {
		t.Fatalf("cancelar con otro DNI debería fallar: %v", err)
	}
	if c, err := s.CancelarTurno(ctx, tu.Codigo, vecina.DNI); err != nil || c.Estado != "cancelado" {
		t.Fatalf("cancelar: %v %+v", err, c)
	}
}

func TestExpedienteProtegidoPorDNI(t *testing.T) {
	s := nuevaPrueba(t)
	ctx := context.Background()
	e, err := s.IniciarTramite(ctx, perfil.NuevoTramite{TramiteID: "registro-mascota", Vecino: vecina,
		Datos: map[string]string{"nombre_mascota": "Toby", "especie": "perro", "domicilio": "Belgrano 12"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.ConsultarExpediente(ctx, e.Numero, "11111111"); !errors.Is(err, perfil.ErrNoEncontrado) {
		t.Fatal("otro DNI no debería ver el expediente")
	}
	// El flujo es cerrado: de iniciado no se salta a aprobado.
	if err := s.MoverExpediente(ctx, e.Numero, "Zoonosis", "aprobado", "Mascota registrada"); codigo(err) != "transicion_invalida" {
		t.Fatalf("iniciado → aprobado debería ser inválido: %v", err)
	}
	if err := s.MoverExpediente(ctx, e.Numero, "Zoonosis", "en_revision", "En revisión"); err != nil {
		t.Fatal(err)
	}
	if err := s.MoverExpediente(ctx, e.Numero, "Zoonosis", "aprobado", "Mascota registrada"); err != nil {
		t.Fatal(err)
	}
	e, _ = s.ConsultarExpediente(ctx, e.Numero, vecina.DNI)
	if e.Estado != "aprobado" || len(e.Movimientos) != 3 {
		t.Fatalf("expediente inesperado: %+v", e)
	}
}
