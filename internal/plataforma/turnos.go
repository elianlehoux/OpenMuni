package plataforma

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"openmuni/internal/dominio"
	"openmuni/internal/perfil"
)

// Turnos. Las horas de las agendas son hora local del organismo; cada cupo se
// arma con time.Date (y no sumando duraciones a la medianoche) para que la
// grilla no se corra en zonas con horario de verano.

const (
	formatoCupo  = "2006-01-02T15:04"
	formatoDia   = time.DateOnly
	rangoMaximo  = 62 // días que abarca turnos_disponibles como máximo
	rangoDefecto = 14
)

// Estados de un turno.
const (
	TurnoReservado = "reservado"
	TurnoCancelado = "cancelado"
)

// ServiciosTurnos lista las agendas.
func (s *Store) ServiciosTurnos(ctx context.Context) ([]perfil.ServicioTurno, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id,nombre,COALESCE(area,''),COALESCE(direccion,''),duracion_min FROM servicios_turno ORDER BY nombre`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []perfil.ServicioTurno{}
	for rows.Next() {
		var v perfil.ServicioTurno
		if err := rows.Scan(&v.ID, &v.Nombre, &v.Area, &v.Direccion, &v.DuracionMin); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	for i := range out {
		if _, err := extenderServicio(ctx, s.db, &out[i]); err != nil {
			return nil, err
		}
	}
	return out, nil
}

type agenda struct {
	perfil.ServicioTurno
	dias       map[time.Weekday]bool
	desde, fin int // minutos desde la medianoche
	capacidad  int
	castracion bool
}

func (s *Store) agenda(ctx context.Context, c consultor, id string) (agenda, error) {
	var a agenda
	var dias, hi, hf string
	var area, dir sql.NullString
	err := c.QueryRowContext(ctx, `SELECT id,nombre,area,direccion,duracion_min,dias,hora_inicio,hora_fin,capacidad
		FROM servicios_turno WHERE id=?`, id).Scan(&a.ID, &a.Nombre, &area, &dir, &a.DuracionMin, &dias, &hi, &hf, &a.capacidad)
	if errors.Is(err, sql.ErrNoRows) {
		e := dominio.ErrFaltante("servicio_inexistente", fmt.Sprintf("el servicio %q no existe en este organismo", id),
			"Usá listar_servicios_turnos y elegí el id del servicio.")
		e.Campo = "servicio_id"
		return a, e.Con(perfil.HServicios)
	}
	if err != nil {
		return a, err
	}
	a.Area, a.Direccion = area.String, dir.String
	if a.castracion, err = extenderServicio(ctx, c, &a.ServicioTurno); err != nil {
		return a, err
	}
	var ds []int
	if err := json.Unmarshal([]byte(dias), &ds); err != nil {
		return a, fmt.Errorf("días del servicio %q: %w", id, err)
	}
	a.dias = map[time.Weekday]bool{}
	for _, d := range ds {
		a.dias[time.Weekday(d%7)] = true
	}
	a.desde, a.fin = minutos(hi), minutos(hf)
	if a.desde < 0 || a.fin <= a.desde || a.DuracionMin <= 0 {
		return a, fmt.Errorf("agenda del servicio %q mal configurada", id)
	}
	return a, nil
}

// cupos de un día en la agenda, en orden.
func (a agenda) cupos(dia time.Time) []time.Time {
	if !a.dias[dia.Weekday()] {
		return nil
	}
	var out []time.Time
	for m := a.desde; m+a.DuracionMin <= a.fin; m += a.DuracionMin {
		out = append(out, time.Date(dia.Year(), dia.Month(), dia.Day(), m/60, m%60, 0, 0, dia.Location()))
	}
	return out
}

// feriados devuelve los feriados y asuetos entre dos fechas (AAAA-MM-DD).
func feriados(ctx context.Context, c consultor, desde, hasta string) (map[string]string, error) {
	rows, err := c.QueryContext(ctx, `SELECT fecha, nombre FROM feriados WHERE fecha >= ? AND fecha <= ?`, desde, hasta)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	m := map[string]string{}
	for rows.Next() {
		var f, n string
		if err := rows.Scan(&f, &n); err != nil {
			return nil, err
		}
		m[f] = n
	}
	return m, rows.Err()
}

// Feriados lista los feriados y asuetos cargados desde una fecha.
func (s *Store) Feriados(ctx context.Context, desde, hasta string) ([]Feriado, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT fecha,nombre,tipo FROM feriados WHERE fecha >= ? AND fecha <= ? ORDER BY fecha`, desde, hasta)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Feriado{}
	for rows.Next() {
		var f Feriado
		if err := rows.Scan(&f.Fecha, &f.Nombre, &f.Tipo); err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

func errFecha(campo string) error {
	return dominio.ErrInvalido("fecha_invalida", campo, fmt.Sprintf("%s tiene que ser una fecha AAAA-MM-DD", campo),
		"Mandá la fecha con el formato AAAA-MM-DD, por ejemplo 2026-12-15, o dejala vacía.")
}

// TurnosDisponibles calcula los cupos libres a partir de la agenda, los
// feriados y las reservas. Por defecto, desde hoy y por 14 días.
func (s *Store) TurnosDisponibles(ctx context.Context, servicioID, desde, hasta string) ([]perfil.Cupo, error) {
	id, err := dominio.ID("servicio_id", servicioID, perfil.HServicios)
	if err != nil {
		return nil, err
	}
	a, err := s.agenda(ctx, s.db, id)
	if err != nil {
		return nil, err
	}
	ahora := s.ahora()
	hoy := time.Date(ahora.Year(), ahora.Month(), ahora.Day(), 0, 0, 0, 0, s.loc)
	d0 := hoy
	if desde != "" {
		if d0, err = time.ParseInLocation(formatoDia, desde, s.loc); err != nil {
			return nil, errFecha("desde")
		}
	}
	d1 := d0.AddDate(0, 0, rangoDefecto-1)
	if hasta != "" {
		if d1, err = time.ParseInLocation(formatoDia, hasta, s.loc); err != nil {
			return nil, errFecha("hasta")
		}
	}
	if d1.Before(d0) {
		return nil, dominio.ErrInvalido("rango_invertido", "hasta", "la fecha hasta es anterior a la fecha desde",
			"Mandá desde y hasta en orden (desde primero), o dejá hasta vacío para ver dos semanas.")
	}
	if d1.Sub(d0) > rangoMaximo*24*time.Hour {
		return nil, dominio.ErrInvalido("rango_largo", "hasta", "el rango puede ser de hasta dos meses",
			"Pedí un rango más corto, por ejemplo dos semanas.")
	}
	if d0.Before(hoy) {
		d0 = hoy
	}
	cupos := []perfil.Cupo{}
	if d1.Before(d0) {
		return cupos, nil // todo el rango ya pasó
	}
	fer, err := feriados(ctx, s.db, d0.Format(formatoDia), d1.Format(formatoDia))
	if err != nil {
		return nil, err
	}
	ocupados, err := s.ocupados(ctx, a.ID, d0, d1.AddDate(0, 0, 1))
	if err != nil {
		return nil, err
	}
	bloq, err := bloqueosAgenda(ctx, s.db, a.ID, d0, d1.AddDate(0, 0, 1))
	if err != nil {
		return nil, err
	}
	for dia := d0; !dia.After(d1); dia = time.Date(dia.Year(), dia.Month(), dia.Day()+1, 0, 0, 0, 0, s.loc) {
		if _, f := fer[dia.Format(formatoDia)]; f {
			continue
		}
		for _, t := range a.cupos(dia) {
			if !t.After(ahora) || bloq.cubre(t, a.DuracionMin) != "" {
				continue
			}
			k := t.Format(formatoCupo)
			if libres := a.capacidad - ocupados[k]; libres > 0 {
				cupos = append(cupos, perfil.Cupo{ServicioID: a.ID, Inicio: k, Libres: libres, Texto: dominio.FechaEnPalabras(t)})
			}
		}
	}
	return cupos, nil
}

func (s *Store) ocupados(ctx context.Context, servicioID string, d0, d1 time.Time) (map[string]int, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT inicio, COUNT(*) FROM turnos WHERE servicio_id=? AND estado='reservado'
		AND inicio >= ? AND inicio < ? GROUP BY inicio`, servicioID, d0.Format(formatoCupo), d1.Format(formatoCupo))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	m := map[string]int{}
	for rows.Next() {
		var k string
		var n int
		if err := rows.Scan(&k, &n); err != nil {
			return nil, err
		}
		m[k] = n
	}
	return m, rows.Err()
}

// reservaValida es lo que deja validarReserva para escribir el turno.
type reservaValida struct {
	agenda agenda
	inicio time.Time
	plaza  int
}

func errCupo(mensaje string) error {
	e := dominio.ErrConflicto("cupo_no_disponible", mensaje,
		"Pedí turnos_disponibles de nuevo y ofrecele al vecino otro horario; copiá el valor de inicio tal cual.")
	e.Campo = "inicio"
	return e.Con(perfil.HTurnosDisponibles)
}

// validarReserva aplica todas las reglas de un turno: servicio, horario de la
// grilla, día hábil (sin feriados), en el futuro, cupo libre y un turno
// pendiente por DNI y servicio. Se usa en la vista previa (con la base) y
// dentro de la transacción que reserva (con tx), así nada cambia entre el
// resumen y el "sí" sin que se note.
func (s *Store) validarReserva(ctx context.Context, c consultor, in perfil.NuevaReserva) (reservaValida, error) {
	return s.validarReservaExcluyendo(ctx, c, in, "")
}

// validarReservaExcluyendo es validarReserva sin contar el turno excluir
// (el que se está reprogramando).
func (s *Store) validarReservaExcluyendo(ctx context.Context, c consultor, in perfil.NuevaReserva, excluir string) (reservaValida, error) {
	var r reservaValida
	a, err := s.agenda(ctx, c, in.ServicioID)
	if err != nil {
		return r, err
	}
	t, err := time.ParseInLocation(formatoCupo, in.Inicio, s.loc)
	if err != nil || t.Format(formatoCupo) != in.Inicio {
		e := dominio.ErrInvalido("inicio_invalido", "inicio", "el horario tiene que tener el formato AAAA-MM-DDTHH:MM",
			"Usá turnos_disponibles y copiá el valor de inicio del cupo que eligió el vecino, sin cambiarlo.")
		return r, e.Con(perfil.HTurnosDisponibles)
	}
	if !t.After(s.ahora()) {
		return r, errCupo("ese horario ya pasó")
	}
	dia := t.Format(formatoDia)
	fer, err := feriados(ctx, c, dia, dia)
	if err != nil {
		return r, err
	}
	if nombre, ok := fer[dia]; ok {
		e := dominio.ErrRegla("dia_no_habil", "inicio", fmt.Sprintf("el %s es feriado o asueto (%s) y no se atiende", dominio.DiaEnPalabras(t), nombre),
			"Ofrecele al vecino un horario de turnos_disponibles, que ya saltea feriados.")
		return r, e.Con(perfil.HTurnosDisponibles)
	}
	enGrilla := false
	for _, x := range a.cupos(t) {
		enGrilla = enGrilla || x.Equal(t)
	}
	if !enGrilla {
		return r, errCupo("ese horario no es un turno de la agenda de " + a.Nombre)
	}
	if err := s.validarExtrasReserva(ctx, c, a, t, in, excluir); err != nil {
		return r, err
	}
	var ocupados int
	plazas := map[int]bool{}
	rows, err := c.QueryContext(ctx, `SELECT plaza FROM turnos WHERE servicio_id=? AND inicio=? AND estado='reservado' AND codigo<>?`, a.ID, in.Inicio, excluir)
	if err != nil {
		return r, err
	}
	for rows.Next() {
		var p int
		if err := rows.Scan(&p); err != nil {
			rows.Close()
			return r, err
		}
		plazas[p] = true
		ocupados++
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return r, err
	}
	if ocupados >= a.capacidad {
		return r, errCupo("ese horario ya está completo")
	}
	if err := s.turnoPendiente(ctx, c, a, in, excluir); err != nil {
		return r, err
	}
	for r.plaza = 0; plazas[r.plaza]; r.plaza++ {
	}
	r.agenda, r.inicio = a, t
	return r, nil
}

func textoInicio(inicio string, loc *time.Location) string {
	if t, err := time.ParseInLocation(formatoCupo, inicio, loc); err == nil {
		return dominio.FechaEnPalabras(t)
	}
	return inicio
}

// ReservarTurno valida y reserva un cupo dentro de una transacción
// inmediata: aunque haya varias réplicas sobre la misma base, no hay
// sobreventa (además, un índice único por plaza lo garantiza en la base).
func (s *Store) ReservarTurno(ctx context.Context, in perfil.NuevaReserva) (perfil.Turno, error) {
	n, err := in.Normalizar()
	if err != nil {
		return perfil.Turno{}, err
	}
	clave := n.ClaveIdempotencia
	n.ClaveIdempotencia = ""
	huella := dominio.Huella(n)

	var out perfil.Turno
	err = s.escribir(ctx, func(tx *sql.Tx) error {
		if hecho, err := s.idemBuscar(ctx, tx, perfil.HReservarTurno, clave, huella, &out); err != nil || hecho {
			return err
		}
		r, err := s.validarReserva(ctx, tx, n)
		if err != nil {
			return err
		}
		cod, err := numeroLibre(ctx, tx, prefijoTurno, "turnos", "codigo")
		if err != nil {
			return err
		}
		secreto := dominio.NuevaClave()
		if _, err := tx.ExecContext(ctx, `INSERT INTO turnos(codigo,servicio_id,inicio,nombre,dni,email,telefono,estado,creado,clave_hash,plaza)
			VALUES(?,?,?,?,?,?,?,?,?,?,?)`, cod, r.agenda.ID, n.Inicio, n.Vecino.Nombre, n.Vecino.DNI, n.Vecino.Email, n.Vecino.Telefono,
			TurnoReservado, s.marcaTiempo(), dominio.HuellaClave(secreto), r.plaza); err != nil {
			return err
		}
		if err := completarTurno(ctx, tx, cod, n); err != nil {
			return err
		}
		out = perfil.Turno{Codigo: cod, ServicioID: r.agenda.ID, Servicio: r.agenda.Nombre, Inicio: n.Inicio, Nombre: n.Vecino.Nombre,
			Estado: TurnoReservado, Direccion: r.agenda.Direccion, Texto: dominio.FechaEnPalabras(r.inicio), ClaveSeguimiento: secreto}
		if err := s.extenderTurno(ctx, tx, &out); err != nil {
			return err
		}
		if err := s.purgar(ctx, tx); err != nil {
			return err
		}
		return s.idemGuardar(ctx, tx, perfil.HReservarTurno, clave, huella, out)
	})
	return out, err
}

type filaTurno struct {
	turno     perfil.Turno
	dni       string
	claveHash string
}

func (s *Store) leerTurno(ctx context.Context, c consultor, codigo string) (filaTurno, error) {
	var f filaTurno
	var dir sql.NullString
	err := c.QueryRowContext(ctx, `SELECT t.codigo, t.servicio_id, v.nombre, t.inicio, t.nombre, t.estado, v.direccion, t.dni, t.clave_hash
		FROM turnos t JOIN servicios_turno v ON v.id=t.servicio_id WHERE t.codigo=?`, codigo).
		Scan(&f.turno.Codigo, &f.turno.ServicioID, &f.turno.Servicio, &f.turno.Inicio, &f.turno.Nombre, &f.turno.Estado, &dir, &f.dni, &f.claveHash)
	if errors.Is(err, sql.ErrNoRows) {
		return f, errNoEncontrado("el turno")
	}
	if err != nil {
		return f, err
	}
	f.turno.Direccion = dir.String
	f.turno.Texto = textoInicio(f.turno.Inicio, s.loc)
	return f, s.extenderTurno(ctx, c, &f.turno)
}

// ConsultarTurnoTitular muestra el turno a quien acredita la clave de
// seguimiento o el DNI con el que se sacó.
func (s *Store) ConsultarTurnoTitular(ctx context.Context, codigo string, c perfil.Credencial) (perfil.Turno, error) {
	cod, ok := canonico(prefijoTurno, codigo)
	if !ok {
		return perfil.Turno{}, errNoEncontrado("el turno")
	}
	var t perfil.Turno
	err := s.acceder(ctx, "turno:"+cod, func() error {
		f, err := s.leerTurno(ctx, s.db, cod)
		if err == nil && !credencialValida(f.claveHash, f.dni, c) {
			err = errNoEncontrado("el turno")
		}
		t = f.turno
		return err
	})
	return t, err
}

// CancelarTurno (perfil 0.1) cancela si el DNI coincide.
func (s *Store) CancelarTurno(ctx context.Context, codigo, dni string) (perfil.Turno, error) {
	var c perfil.Credencial
	if dni != "" {
		d, err := dominio.NormalizarDNI("dni", dni)
		if err != nil {
			return perfil.Turno{}, err
		}
		c.DNI = d
	}
	return s.CancelarTurnoTitular(ctx, codigo, c)
}

// CancelarTurnoTitular cancela un turno vigente y futuro, con guarda de
// estado dentro de la transacción: cancelar dos veces da conflicto.
func (s *Store) CancelarTurnoTitular(ctx context.Context, codigo string, c perfil.Credencial) (perfil.Turno, error) {
	cod, ok := canonico(prefijoTurno, codigo)
	if !ok {
		return perfil.Turno{}, errNoEncontrado("el turno")
	}
	var t perfil.Turno
	err := s.acceder(ctx, "turno:"+cod, func() error {
		return s.escribir(ctx, func(tx *sql.Tx) error {
			f, err := s.leerTurno(ctx, tx, cod)
			if err == nil && !credencialValida(f.claveHash, f.dni, c) {
				err = errNoEncontrado("el turno")
			}
			if err != nil {
				return err
			}
			t = f.turno
			if t.Estado != TurnoReservado {
				return dominio.ErrConflicto("turno_no_vigente", "ese turno ya está "+t.Estado,
					"Contale al vecino que ese turno ya no está vigente; si quiere otro, usá turnos_disponibles.")
			}
			if ini, err := time.ParseInLocation(formatoCupo, t.Inicio, s.loc); err == nil && !ini.After(s.ahora()) {
				return dominio.ErrRegla("turno_pasado", "codigo", "ese turno ya pasó y no se puede cancelar",
					"Contale al vecino que el turno ya pasó; si necesita otro, usá turnos_disponibles.")
			}
			if err := s.dentroDelPlazoDeCambio(ctx, tx, t, "cancelar"); err != nil {
				return err
			}
			res, err := tx.ExecContext(ctx, `UPDATE turnos SET estado=?, cancelado=? WHERE codigo=? AND estado=?`,
				TurnoCancelado, s.marcaTiempo(), cod, TurnoReservado)
			if err != nil {
				return err
			}
			if n, _ := res.RowsAffected(); n != 1 {
				return dominio.ErrConflicto("turno_no_vigente", "ese turno ya no está vigente", "Consultá el turno de nuevo.")
			}
			t.Estado = TurnoCancelado
			t.CancelableHasta, t.Calendario = "", ""
			return nil
		})
	})
	return t, err
}
