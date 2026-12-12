package plataforma

import (
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"openmuni/internal/perfil"
)

type salidaTurno struct {
	Token string        `json:"token_confirmacion"`
	Turno *perfil.Turno `json:"turno"`
}

func turnoMCP(t *testing.T, cs *mcp.ClientSession, args map[string]any) perfil.Turno {
	t.Helper()
	var out salidaTurno
	if res := confirmarMCP(t, cs, perfil.HReservarTurno, args, &out); res.IsError || out.Turno == nil {
		t.Fatalf("reservar_turno: %s", texto(res))
	}
	return *out.Turno
}

func reservaLicencia(inicio, dni string) map[string]any {
	return map[string]any{"servicio_id": "licencias", "inicio": inicio, "vecino": map[string]any{"nombre": "Vecino " + dni, "dni": dni}}
}

func libres(t *testing.T, s *Store, servicio, inicio string) int {
	t.Helper()
	l, err := s.TurnosDisponibles(ctxb, servicio, inicio[:10], inicio[:10])
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range l {
		if c.Inicio == inicio {
			return c.Libres
		}
	}
	return 0
}

func TestTurnos_ReprogramacionAtomica(t *testing.T) {
	s := nuevaPrueba(t)
	cs := clienteMCP(t, s)
	tu := turnoMCP(t, cs, reservaLicencia("2026-12-15T08:00", "30123456"))
	if len(tu.QueLlevar) == 0 || !strings.Contains(tu.CancelableHasta, "14 de diciembre") {
		t.Fatalf("el turno dice qué llevar y hasta cuándo se cancela: %+v", tu.TurnoExtendido)
	}
	cred := map[string]any{"codigo": tu.Codigo, "clave_seguimiento": tu.ClaveSeguimiento}
	// Se llena el cupo de las 9.
	turnoMCP(t, cs, reservaLicencia("2026-12-15T09:00", "28000001"))
	turnoMCP(t, cs, reservaLicencia("2026-12-15T09:00", "28000002"))

	// Al cupo lleno no se mueve, y el turno queda donde estaba.
	if e := errorMCP(t, llamarMCP(t, cs, perfil.HReprogramarTurno, con(cred, "nuevo_inicio", "2026-12-15T09:00"), nil)); e.Codigo == "" {
		t.Fatal("tendría que fallar")
	}
	var visto perfil.Turno
	llamarMCP(t, cs, perfil.HConsultarTurno, cred, &visto)
	if visto.Inicio != "2026-12-15T08:00" || visto.Estado != TurnoReservado {
		t.Fatalf("un intento fallido no puede mover el turno: %+v", visto)
	}
	// Al mismo horario, tampoco.
	if e := errorMCP(t, llamarMCP(t, cs, perfil.HReprogramarTurno, con(cred, "nuevo_inicio", "2026-12-15T08:00"), nil)); e.Codigo != "mismo_horario" {
		t.Fatalf("mismo horario: %+v", e)
	}
	// La vista previa no mueve; con el token, sí, con el mismo código.
	var vista salidaTurno
	llamarMCP(t, cs, perfil.HReprogramarTurno, con(cred, "nuevo_inicio", "2026-12-15T10:00"), &vista)
	if vista.Token == "" || libres(t, s, "licencias", "2026-12-15T08:00") != 1 {
		t.Fatalf("la vista previa no mueve nada: %+v", vista)
	}
	var movido salidaTurno
	if res := confirmarMCP(t, cs, perfil.HReprogramarTurno, con(cred, "nuevo_inicio", "2026-12-15T10:00"), &movido); res.IsError || movido.Turno == nil {
		t.Fatalf("reprogramar: %s", texto(res))
	}
	if movido.Turno.Codigo != tu.Codigo || movido.Turno.Inicio != "2026-12-15T10:00" {
		t.Fatalf("reprogramado: %+v", movido.Turno)
	}
	if libres(t, s, "licencias", "2026-12-15T08:00") != 2 || libres(t, s, "licencias", "2026-12-15T10:00") != 1 {
		t.Fatal("el cupo viejo se libera y el nuevo se ocupa")
	}
	// Sin la clave no se mueve; y dentro de las 24 horas previas, tampoco.
	if e := errorMCP(t, llamarMCP(t, cs, perfil.HReprogramarTurno, map[string]any{"codigo": tu.Codigo, "dni": "99999999",
		"nuevo_inicio": "2026-12-15T11:00"}, nil)); e.Codigo != "no_encontrado" {
		t.Fatalf("con otro DNI: %+v", e)
	}
	s.FijarReloj(func() time.Time { return time.Date(2026, 12, 14, 14, 0, 0, 0, time.UTC) }) // 11 h locales: faltan 23 h
	if e := errorMCP(t, llamarMCP(t, cs, perfil.HReprogramarTurno, con(cred, "nuevo_inicio", "2026-12-15T11:00"), nil)); e.Codigo != "fuera_de_plazo" {
		t.Fatalf("fuera de plazo: %+v", e)
	}
	if e := errorMCP(t, llamarMCP(t, cs, perfil.HCancelarTurno, cred, nil)); e.Codigo != "fuera_de_plazo" {
		t.Fatalf("cancelar fuera de plazo: %+v", e)
	}
}

func TestTurnos_PenalidadPorAusencias(t *testing.T) {
	s := nuevaPrueba(t)
	cs := clienteMCP(t, s)
	reloj := func(dia int) {
		s.FijarReloj(func() time.Time { return time.Date(2026, 12, dia, 15, 0, 0, 0, time.UTC) }) // 12 h locales
	}
	// Tres ausencias seguidas (un turno pendiente por vez).
	for _, dia := range []int{15, 16, 17} {
		inicio := time.Date(2026, 12, dia, 8, 0, 0, 0, time.UTC).Format(formatoCupo)
		tu := turnoMCP(t, cs, reservaLicencia(inicio, "30123456"))
		if _, err := s.MarcarAsistencia(ctxb, tu.Codigo, AsistenciaAusente); codigo(err) != "turno_futuro" {
			t.Fatalf("no se marca un turno que no empezó: %v", err)
		}
		reloj(dia)
		if _, err := s.MarcarAsistencia(ctxb, tu.Codigo, AsistenciaAusente); err != nil {
			t.Fatal(err)
		}
		var visto perfil.Turno
		llamarMCP(t, cs, perfil.HConsultarTurno, map[string]any{"codigo": tu.Codigo, "dni": "30123456"}, &visto)
		if visto.Asistencia != AsistenciaAusente {
			t.Fatalf("asistencia: %+v", visto.TurnoExtendido)
		}
	}
	// La cuarta reserva (de cualquier servicio) se rechaza en la vista previa.
	e := errorMCP(t, llamarMCP(t, cs, perfil.HReservarTurno, reservaLicencia("2026-12-21T08:00", "30.123.456"), nil))
	if e.Codigo != "reservas_suspendidas" || !strings.Contains(e.Error, "2027") {
		t.Fatalf("penalidad: %+v", e)
	}
	// Otro vecino reserva sin problema.
	turnoMCP(t, cs, reservaLicencia("2026-12-21T08:00", "28111222"))
	// Pasados los 30 días, vuelve a poder.
	s.FijarReloj(func() time.Time { return time.Date(2027, 1, 18, 12, 0, 0, 0, time.UTC) })
	turnoMCP(t, cs, reservaLicencia("2027-01-20T08:00", "30123456"))
}

func TestTurnos_MascotasBloqueosYBusqueda(t *testing.T) {
	s := nuevaPrueba(t)
	cs := clienteMCP(t, s)
	ana := map[string]any{"nombre": "Ana Pérez", "dni": "30123456", "email": "ana@example.com", "acepta_avisos": true}

	// Castraciones es para mascotas: sin para, se pide; para una persona, no.
	base := map[string]any{"servicio_id": "castraciones", "inicio": "2026-12-15T08:00", "vecino": ana}
	if e := errorMCP(t, llamarMCP(t, cs, perfil.HReservarTurno, base, nil)); e.Codigo != "para_faltante" {
		t.Fatalf("sin para: %+v", e)
	}
	if e := errorMCP(t, llamarMCP(t, cs, perfil.HReservarTurno, con(base, "para", map[string]any{"tipo": "persona", "nombre": "Ana", "dni": "30123456"}), nil)); e.Codigo != "para_no_admitido" {
		t.Fatalf("para persona: %+v", e)
	}
	// Con una mascota registrada a su nombre.
	var reg struct {
		Mascota *perfil.Mascota `json:"mascota"`
	}
	confirmarMCP(t, cs, perfil.HRegistrarMascota, map[string]any{"nombre": "Toby", "especie": "perro", "vecino": ana}, &reg)
	if reg.Mascota == nil || len(reg.Mascota.Sugerencias) == 0 {
		t.Fatalf("registro con sugerencia de castración: %+v", reg.Mascota)
	}
	if e := errorMCP(t, llamarMCP(t, cs, perfil.HReservarTurno, con(con(base, "vecino", map[string]any{"nombre": "Otro", "dni": "28111222"}),
		"para", map[string]any{"tipo": "mascota", "mascota_id": reg.Mascota.ID}), nil)); e.Codigo != "mascota_inexistente" {
		t.Fatalf("la mascota de otro: %+v", e)
	}
	tu := turnoMCP(t, cs, con(con(base, "para", map[string]any{"tipo": "mascota", "mascota_id": reg.Mascota.ID}),
		"accesibilidad", "Voy en silla de ruedas"))
	if tu.Para == nil || tu.Para.Tipo != "mascota" || tu.Accesibilidad == "" {
		t.Fatalf("para y accesibilidad: %+v", tu.TurnoExtendido)
	}
	// Atendido: la mascota queda castrada y no se le saca otro turno.
	s.FijarReloj(func() time.Time { return time.Date(2026, 12, 15, 13, 0, 0, 0, time.UTC) })
	if _, err := s.MarcarAsistencia(ctxb, tu.Codigo, AsistenciaAtendido); err != nil {
		t.Fatal(err)
	}
	if e := errorMCP(t, llamarMCP(t, cs, perfil.HReservarTurno, con(con(base, "inicio", "2026-12-17T08:00"),
		"para", map[string]any{"tipo": "mascota", "mascota_id": reg.Mascota.ID}), nil)); e.Codigo != "mascota_castrada" {
		t.Fatalf("ya castrada: %+v", e)
	}

	// buscar_turnos con preferencias: solo jueves a la tarde no hay (de 8 a 12).
	var b struct {
		Cupos []perfil.Cupo `json:"cupos"`
	}
	llamarMCP(t, cs, perfil.HBuscarTurnos, map[string]any{"servicio_id": "castraciones", "franja": "tarde"}, &b)
	if len(b.Cupos) != 0 {
		t.Fatalf("castraciones a la tarde: %+v", b.Cupos)
	}
	llamarMCP(t, cs, perfil.HBuscarTurnos, map[string]any{"servicio_id": "licencias", "dias": []string{"miércoles"}, "limite": 3}, &b)
	if len(b.Cupos) != 3 {
		t.Fatalf("licencias los miércoles: %+v", b.Cupos)
	}
	for _, c := range b.Cupos {
		if d, _ := time.Parse(formatoCupo, c.Inicio); d.Weekday() != time.Wednesday || c.Texto == "" {
			t.Fatalf("cupo fuera de preferencia: %+v", c)
		}
	}

	// Gestión bloquea una franja y reprograma con aviso a quien lo pidió.
	a := turnoMCP(t, cs, map[string]any{"servicio_id": "licencias", "inicio": "2026-12-16T08:00", "vecino": ana})
	z := turnoMCP(t, cs, reservaLicencia("2026-12-16T08:30", "28111222"))
	res, err := s.BloquearFranja(ctxb, "licencias", "2026-12-16T08:00", "2026-12-16T09:00", "Corte de luz en la oficina", true)
	if err != nil || len(res.Reprogramados) != 2 || len(res.Cancelados) != 0 {
		t.Fatalf("bloqueo: %v %+v", err, res)
	}
	for _, r := range res.Reprogramados {
		if r.Ahora >= "2026-12-16T08:00" && r.Ahora < "2026-12-16T09:00" {
			t.Fatalf("reprogramado dentro de la franja bloqueada: %+v", r)
		}
	}
	if libres(t, s, "licencias", "2026-12-16T08:00") != 0 {
		t.Fatal("la franja bloqueada no ofrece cupos")
	}
	if av, _ := s.AvisosDe(ctxb, a.Codigo); len(av) != 1 || !strings.Contains(av[0].Cuerpo, "Corte de luz") || strings.Contains(av[0].Cuerpo, a.ClaveSeguimiento) {
		t.Fatalf("a quien aceptó avisos se le avisa: %+v", av)
	}
	if av, _ := s.AvisosDe(ctxb, z.Codigo); len(av) != 0 {
		t.Fatalf("sin contacto ni consentimiento no hay aviso: %+v", av)
	}
	// Reservar en la franja bloqueada falla ya en la vista previa.
	errorMCP(t, llamarMCP(t, cs, perfil.HReservarTurno, reservaLicencia("2026-12-16T08:30", "27000000"), nil))
}
