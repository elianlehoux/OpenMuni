package plataforma

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"openmuni/internal/dominio"
	"openmuni/internal/perfil"
)

// Turnos a fondo (perfil 0.3, turnos_avanzados): qué llevar, plazo mínimo
// de cancelación, penalidad por ausencias, turnos para otra persona, una
// mascota o un vehículo, accesibilidad, reprogramación atómica y, en
// gestión, asistencia, bloqueo de franjas y reprogramación masiva con aviso.

var _ perfil.ConTurnosAvanzados = (*Store)(nil)

// Asistencia a un turno (la carga la oficina).
const (
	AsistenciaPresente = "presente"
	AsistenciaAusente  = "ausente"
	AsistenciaAtendido = "atendido"
)

// Reglas de la penalidad por ausencias y de la reprogramación.
const (
	ausenciasParaPenalidad = 3
	mesesPenalidad         = 6
	diasSuspension         = 30
	maxReprogramaciones    = 3
)

// extenderServicio completa lo que hay que saber antes de sacar el turno.
// Devuelve si es la agenda de castraciones.
func extenderServicio(ctx context.Context, c consultor, v *perfil.ServicioTurno) (bool, error) {
	var ql, para string
	var castracion bool
	err := c.QueryRowContext(ctx, `SELECT que_llevar, cancelar_hasta_horas, accesibilidad, para, castracion FROM servicios_turno WHERE id=?`, v.ID).
		Scan(&ql, &v.CancelarHastaHoras, &v.Accesibilidad, &para, &castracion)
	if err != nil {
		return false, err
	}
	v.QueLlevar, v.Para = nil, nil
	_ = json.Unmarshal([]byte(ql), &v.QueLlevar)
	_ = json.Unmarshal([]byte(para), &v.Para)
	return castracion, nil
}

// completarTurno guarda dentro de tx lo de turnos_avanzados de un turno
// recién reservado.
func completarTurno(ctx context.Context, tx *sql.Tx, codigo string, n perfil.NuevaReserva) error {
	var para, mascota any
	if n.Para != nil {
		b, _ := json.Marshal(n.Para)
		para = string(b)
		if n.Para.MascotaID != "" {
			if id, ok := canonico(prefijoMascota, n.Para.MascotaID); ok {
				mascota = id
			}
		}
	}
	acepta := n.Vecino.AceptaAvisos && (n.Vecino.Email != "" || n.Vecino.Telefono != "")
	_, err := tx.ExecContext(ctx, `UPDATE turnos SET para=?, accesibilidad=?, acepta_avisos=?, mascota_id=? WHERE codigo=?`,
		para, n.Accesibilidad, acepta, mascota, codigo)
	return err
}

// extenderTurno lee los datos de turnos_avanzados de un turno.
func (s *Store) extenderTurno(ctx context.Context, c consultor, t *perfil.Turno) error {
	var para, asistencia sql.NullString
	var ql string
	var horas int
	err := c.QueryRowContext(ctx, `SELECT t.para, t.accesibilidad, t.asistencia, v.que_llevar, v.cancelar_hasta_horas
		FROM turnos t JOIN servicios_turno v ON v.id=t.servicio_id WHERE t.codigo=?`, t.Codigo).
		Scan(&para, &t.Accesibilidad, &asistencia, &ql, &horas)
	if err != nil {
		return err
	}
	t.Para = nil
	if para.Valid && para.String != "" {
		var d perfil.Destinatario
		if json.Unmarshal([]byte(para.String), &d) == nil {
			t.Para = &d
		}
	}
	t.Asistencia = asistencia.String
	t.QueLlevar = nil
	_ = json.Unmarshal([]byte(ql), &t.QueLlevar)
	t.CancelableHasta = ""
	if t.Estado == TurnoReservado {
		if ini, err := time.ParseInLocation(formatoCupo, t.Inicio, s.loc); err == nil {
			t.CancelableHasta = "hasta el " + dominio.FechaEnPalabras(ini.Add(-time.Duration(horas)*time.Hour))
		}
	}
	return s.calendarioTurno(ctx, c, t) // interop.go
}

var _ perfil.ConPlazoCancelacion = (*Store)(nil)

// ValidarCancelacion: la vista previa de cancelar_turno avisa si ya pasó el
// plazo, antes de pedirle la confirmación al vecino.
func (s *Store) ValidarCancelacion(ctx context.Context, t perfil.Turno) error {
	return s.dentroDelPlazoDeCambio(ctx, s.db, t, "cancelar")
}

// dentroDelPlazoDeCambio controla el plazo mínimo para cancelar o
// reprogramar (cancelar_hasta_horas antes del turno).
func (s *Store) dentroDelPlazoDeCambio(ctx context.Context, c consultor, t perfil.Turno, que string) error {
	var horas int
	if err := c.QueryRowContext(ctx, `SELECT cancelar_hasta_horas FROM servicios_turno WHERE id=?`, t.ServicioID).Scan(&horas); err != nil {
		return err
	}
	ini, err := time.ParseInLocation(formatoCupo, t.Inicio, s.loc)
	if err != nil || horas <= 0 {
		return nil
	}
	if s.ahora().After(ini.Add(-time.Duration(horas) * time.Hour)) {
		return dominio.ErrRegla("fuera_de_plazo", "codigo",
			fmt.Sprintf("los turnos de %s se pueden %s hasta %d horas antes, y ese plazo ya pasó", t.Servicio, que, horas),
			"Contale al vecino que ya no se puede "+que+" online; si no puede ir, que avise a la oficina por teléfono para no quedar como ausente.")
	}
	return nil
}

// bloqueo de una franja de agenda.
type bloqueo struct {
	desde, hasta time.Time
	motivo       string
}

type bloqueos []bloqueo

// cubre devuelve el motivo si el cupo [t, t+dur) se superpone con un
// bloqueo, o "".
func (bs bloqueos) cubre(t time.Time, durMin int) string {
	fin := t.Add(time.Duration(durMin) * time.Minute)
	for _, b := range bs {
		if t.Before(b.hasta) && fin.After(b.desde) {
			return b.motivo
		}
	}
	return ""
}

func bloqueosAgenda(ctx context.Context, c consultor, servicioID string, d0, d1 time.Time) (bloqueos, error) {
	rows, err := c.QueryContext(ctx, `SELECT desde, hasta, motivo FROM bloqueos_agenda WHERE servicio_id=? AND hasta > ? AND desde < ?`,
		servicioID, d0.Format(formatoCupo), d1.Format(formatoCupo))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out bloqueos
	loc := d0.Location()
	for rows.Next() {
		var a, b, m string
		if err := rows.Scan(&a, &b, &m); err != nil {
			return nil, err
		}
		ta, err1 := time.ParseInLocation(formatoCupo, a, loc)
		tb, err2 := time.ParseInLocation(formatoCupo, b, loc)
		if err1 == nil && err2 == nil {
			out = append(out, bloqueo{ta, tb, m})
		}
	}
	return out, rows.Err()
}

// validarExtrasReserva aplica las reglas de turnos_avanzados: franjas
// bloqueadas, para quién se puede sacar, la mascota registrada (y no
// castrada, en castraciones) y la penalidad por ausencias, que no se aplica
// al mover un turno que ya existe (excluir).
func (s *Store) validarExtrasReserva(ctx context.Context, c consultor, a agenda, t time.Time, in perfil.NuevaReserva, excluir string) error {
	bloq, err := bloqueosAgenda(ctx, c, a.ID, t, t.Add(time.Duration(a.DuracionMin)*time.Minute))
	if err != nil {
		return err
	}
	if m := bloq.cubre(t, a.DuracionMin); m != "" {
		return errCupo("ese horario no se atiende (" + m + ")")
	}
	if in.Para != nil && len(a.Para) > 0 && !slices.Contains(a.Para, in.Para.Tipo) {
		return dominio.ErrRegla("para_no_admitido", "para.tipo", fmt.Sprintf("en «%s» no se sacan turnos para %s", a.Nombre, in.Para.Tipo),
			"Revisá para quién es el turno: este servicio atiende "+strings.Join(a.Para, ", ")+".")
	}
	if in.Para == nil && len(a.Para) > 0 && !slices.Contains(a.Para, perfil.ParaPersona) {
		return dominio.ErrInvalido("para_faltante", "para", fmt.Sprintf("los turnos de «%s» son para %s", a.Nombre, strings.Join(a.Para, " o ")),
			"Completá para con los datos de la mascota o del vehículo.")
	}
	if in.Para != nil && in.Para.MascotaID != "" {
		id, ok := canonico(prefijoMascota, in.Para.MascotaID)
		var especie, dni string
		var castrada bool
		err := errNoEncontrado("la mascota")
		if ok {
			err = c.QueryRowContext(ctx, `SELECT especie, dni, castrada FROM mascotas WHERE id=?`, id).Scan(&especie, &dni, &castrada)
		}
		if errors.Is(err, sql.ErrNoRows) || !ok || (err == nil && dni != in.Vecino.DNI) {
			return dominio.ErrRegla("mascota_inexistente", "para.mascota_id", "no hay una mascota registrada con ese id a nombre de ese DNI",
				"Revisá el id con el vecino o sacá el turno describiendo la mascota (nombre y especie), sin mascota_id.").Con(perfil.HRegistrarMascota)
		}
		if err != nil {
			return err
		}
		if in.Para.Especie != "" && in.Para.Especie != especie {
			return dominio.ErrInvalido("especie_distinta", "para.especie", "la especie no coincide con la de la mascota registrada", "Revisá con el vecino si es perro o gato.")
		}
		if a.castracion && castrada {
			return dominio.ErrRegla("mascota_castrada", "para.mascota_id", "esa mascota ya figura como castrada", "Confirmá con el vecino de qué mascota se trata.")
		}
	}
	if excluir != "" {
		return nil
	}
	return s.penalidad(ctx, c, in.Vecino.DNI)
}

// penalidad: 3 ausencias sin avisar en 6 meses suspenden las reservas
// online por 30 días desde la última.
func (s *Store) penalidad(ctx context.Context, c consultor, dni string) error {
	if dni == "" {
		return nil
	}
	ahora := s.ahora()
	rows, err := c.QueryContext(ctx, `SELECT inicio FROM turnos WHERE dni=? AND asistencia=? AND inicio >= ? AND inicio <= ? ORDER BY inicio DESC`,
		dni, AsistenciaAusente, ahora.AddDate(0, -mesesPenalidad, 0).Format(formatoCupo), ahora.Format(formatoCupo))
	if err != nil {
		return err
	}
	var inicios []string
	for rows.Next() {
		var i string
		if err := rows.Scan(&i); err != nil {
			rows.Close()
			return err
		}
		inicios = append(inicios, i)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	if len(inicios) < ausenciasParaPenalidad {
		return nil
	}
	ultima, err := time.ParseInLocation(formatoCupo, inicios[0], s.loc)
	if err != nil {
		return nil
	}
	hasta := time.Date(ultima.Year(), ultima.Month(), ultima.Day()+diasSuspension, 0, 0, 0, 0, s.loc)
	if !ahora.Before(hasta) {
		return nil
	}
	return dominio.ErrRegla("reservas_suspendidas", "vecino.dni",
		fmt.Sprintf("esa persona faltó sin avisar a %d turnos en los últimos %d meses y no puede sacar turnos online hasta el %s",
			len(inicios), mesesPenalidad, dominio.DiaEnPalabras(hasta)),
		"Explicale al vecino la regla con calma: desde esa fecha puede volver a reservar online; mientras tanto puede pedir el turno en la oficina. No intentes reservar con otro DNI.")
}

// turnoPendiente controla que el sujeto del turno (quien va, la mascota o
// el vehículo) no tenga ya otro turno pendiente en el mismo servicio.
func (s *Store) turnoPendiente(ctx context.Context, c consultor, a agenda, in perfil.NuevaReserva, excluir string) error {
	var cond string
	var args []any
	que := "esa persona"
	switch p := in.Para; {
	case p == nil:
		if in.Vecino.DNI == "" {
			return nil
		}
		cond, args = `dni=? AND (para IS NULL OR para='')`, []any{in.Vecino.DNI}
	case p.Tipo == perfil.ParaPersona:
		cond, args = `(json_extract(para,'$.dni')=? OR ((para IS NULL OR para='') AND dni=?))`, []any{p.DNI, p.DNI}
	case p.Tipo == perfil.ParaMascota && p.MascotaID != "":
		id, _ := canonico(prefijoMascota, p.MascotaID)
		cond, args, que = `mascota_id=?`, []any{id}, "esa mascota"
	case p.Tipo == perfil.ParaMascota:
		cond, args, que = `dni=? AND lower(json_extract(para,'$.nombre'))=lower(?) AND json_extract(para,'$.especie')=?`, []any{in.Vecino.DNI, p.Nombre, p.Especie}, "esa mascota"
	case p.Tipo == perfil.ParaVehiculo:
		cond, args, que = `json_extract(para,'$.patente')=?`, []any{p.Patente}, "ese vehículo"
	default:
		return nil
	}
	var ya string
	q := `SELECT inicio FROM turnos WHERE servicio_id=? AND estado='reservado' AND inicio >= ? AND codigo<>? AND ` + cond + ` LIMIT 1`
	err := c.QueryRowContext(ctx, q, append([]any{a.ID, s.ahora().Format(formatoCupo), excluir}, args...)...).Scan(&ya)
	if err == nil {
		return dominio.ErrRegla("turno_pendiente", "vecino.dni",
			que+" ya tiene un turno pendiente en "+a.Nombre+" ("+textoInicio(ya, s.loc)+")",
			"Contale al vecino que ya tiene un turno; si quiere otro horario, usá reprogramar_turno con el código del turno que ya tiene.")
	}
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	return err
}

// ReprogramarTurno mueve un turno a otro horario libre del mismo servicio
// en una sola transacción: si el horario nuevo no está libre, el turno
// sigue como estaba. Respeta el plazo de cancelación y hasta 3 cambios.
func (s *Store) ReprogramarTurno(ctx context.Context, codigo string, c perfil.Credencial, nuevoInicio string, aplicar bool) (perfil.Turno, error) {
	cod, ok := canonico(prefijoTurno, codigo)
	if !ok {
		return perfil.Turno{}, errNoEncontrado("el turno")
	}
	var out perfil.Turno
	err := s.acceder(ctx, "turno:"+cod, func() error {
		return s.escribir(ctx, func(tx *sql.Tx) error {
			f, err := s.leerTurno(ctx, tx, cod)
			if err == nil && !credencialValida(f.claveHash, f.dni, c) {
				err = errNoEncontrado("el turno")
			}
			if err != nil {
				return err
			}
			t := f.turno
			if t.Estado != TurnoReservado {
				return dominio.ErrConflicto("turno_no_vigente", "ese turno ya está "+t.Estado,
					"Contale al vecino que ese turno ya no está vigente; si quiere otro, usá buscar_turnos y reservar_turno.")
			}
			if ini, err := time.ParseInLocation(formatoCupo, t.Inicio, s.loc); err == nil && !ini.After(s.ahora()) {
				return dominio.ErrRegla("turno_pasado", "codigo", "ese turno ya pasó y no se puede cambiar",
					"Si necesita otro, usá buscar_turnos y reservar_turno.")
			}
			if err := s.dentroDelPlazoDeCambio(ctx, tx, t, "cambiar"); err != nil {
				return err
			}
			if nuevoInicio == t.Inicio {
				return dominio.ErrInvalido("mismo_horario", "nuevo_inicio", "el horario nuevo es el mismo que ya tiene",
					"Preguntale al vecino qué otro horario le sirve y buscalo con buscar_turnos.")
			}
			var reprog int
			var email, tel string
			if err := tx.QueryRowContext(ctx, `SELECT reprogramaciones, COALESCE(email,''), COALESCE(telefono,'') FROM turnos WHERE codigo=?`, cod).
				Scan(&reprog, &email, &tel); err != nil {
				return err
			}
			if reprog >= maxReprogramaciones {
				return dominio.ErrRegla("reprogramaciones_agotadas", "codigo", fmt.Sprintf("ese turno ya se cambió %d veces", reprog),
					"Para otro horario, cancelalo con cancelar_turno y sacá uno nuevo con reservar_turno.")
			}
			in := perfil.NuevaReserva{ServicioID: t.ServicioID, Inicio: nuevoInicio, Para: t.Para, Accesibilidad: t.Accesibilidad,
				Vecino: perfil.Vecino{Nombre: t.Nombre, DNI: f.dni, Email: email, Telefono: tel}}
			r, err := s.validarReservaExcluyendo(ctx, tx, in, cod)
			if err != nil {
				return err
			}
			if !aplicar {
				out = t
				out.Inicio, out.Texto = nuevoInicio, dominio.FechaEnPalabras(r.inicio)
				return nil
			}
			res, err := tx.ExecContext(ctx, `UPDATE turnos SET inicio=?, plaza=?, reprogramaciones=reprogramaciones+1 WHERE codigo=? AND estado=?`,
				nuevoInicio, r.plaza, cod, TurnoReservado)
			if err != nil {
				return err
			}
			if n, _ := res.RowsAffected(); n != 1 {
				return dominio.ErrConflicto("turno_no_vigente", "ese turno ya no está vigente", "Consultá el turno de nuevo.")
			}
			f, err = s.leerTurno(ctx, tx, cod)
			out = f.turno
			return err
		})
	})
	return out, err
}

// ---- Gestión ----

func faltaTurno(codigo string) error {
	return dominio.ErrFaltante("turno_inexistente", fmt.Sprintf("no existe el turno %q", codigo), "Revisá el código en la agenda del día.")
}

// MarcarAsistencia (gestión) registra si el vecino vino al turno. Un turno
// de castración atendido marca la mascota registrada como castrada.
func (s *Store) MarcarAsistencia(ctx context.Context, codigo, asistencia string) (perfil.Turno, error) {
	cod, ok := canonico(prefijoTurno, codigo)
	if !ok {
		return perfil.Turno{}, faltaTurno(codigo)
	}
	asistencia, err := dominio.NormalizarOpcion("asistencia", asistencia, []string{AsistenciaPresente, AsistenciaAusente, AsistenciaAtendido})
	if err != nil {
		return perfil.Turno{}, err
	}
	if asistencia == "" {
		return perfil.Turno{}, dominio.ErrInvalido("dato_faltante", "asistencia", "falta la asistencia", "Usá presente, ausente o atendido.")
	}
	var out perfil.Turno
	err = s.escribir(ctx, func(tx *sql.Tx) error {
		f, err := s.leerTurno(ctx, tx, cod)
		if err != nil {
			return faltaTurno(codigo)
		}
		if f.turno.Estado != TurnoReservado {
			return dominio.ErrConflicto("turno_no_vigente", "ese turno está "+f.turno.Estado, "Solo se marca la asistencia de turnos reservados.")
		}
		if ini, err := time.ParseInLocation(formatoCupo, f.turno.Inicio, s.loc); err == nil && ini.After(s.ahora()) {
			return dominio.ErrRegla("turno_futuro", "codigo", "el turno todavía no empezó", "Marcá la asistencia cuando llegue la hora del turno.")
		}
		if _, err := tx.ExecContext(ctx, `UPDATE turnos SET asistencia=? WHERE codigo=?`, asistencia, cod); err != nil {
			return err
		}
		if asistencia == AsistenciaAtendido {
			if _, err := tx.ExecContext(ctx, `UPDATE mascotas SET castrada=1 WHERE id=(SELECT t.mascota_id FROM turnos t
				JOIN servicios_turno v ON v.id=t.servicio_id WHERE t.codigo=? AND v.castracion=1)`, cod); err != nil {
				return err
			}
		}
		f, err = s.leerTurno(ctx, tx, cod)
		out = f.turno
		return err
	})
	return out, err
}

// ResultadoBloqueo dice qué pasó con los turnos de una franja bloqueada.
type ResultadoBloqueo struct {
	ID            int64               `json:"id"`
	Reprogramados []TurnoReprogramado `json:"reprogramados"`
	Cancelados    []string            `json:"cancelados"`
}

// TurnoReprogramado por un bloqueo.
type TurnoReprogramado struct {
	Codigo string `json:"codigo"`
	Antes  string `json:"antes"`
	Ahora  string `json:"ahora"`
}

// BloquearFranja (gestión) cierra una franja de la agenda (por ejemplo, un
// paro o una capacitación). Los turnos reservados en la franja se
// reprograman al primer horario libre (reprogramar = true) o se cancelan, y
// a cada vecino que lo pidió se le encola un aviso. Todo en una sola
// transacción.
func (s *Store) BloquearFranja(ctx context.Context, servicioID, desde, hasta, motivo string, reprogramar bool) (ResultadoBloqueo, error) {
	out := ResultadoBloqueo{Reprogramados: []TurnoReprogramado{}, Cancelados: []string{}}
	id, err := dominio.ID("servicio_id", servicioID, "")
	if err != nil {
		return out, err
	}
	motivo, err = motivoObligatorio("motivo", motivo, true, "para bloquear una franja hace falta el motivo",
		"Escribí el motivo (por ejemplo, capacitación del personal); el vecino lo ve en el aviso.")
	if err != nil {
		return out, err
	}
	d0, err1 := time.ParseInLocation(formatoCupo, strings.TrimSpace(desde), s.loc)
	d1, err2 := time.ParseInLocation(formatoCupo, strings.TrimSpace(hasta), s.loc)
	if err1 != nil || err2 != nil || !d1.After(d0) {
		return out, dominio.ErrInvalido("franja_invalida", "desde", "desde y hasta tienen que ser AAAA-MM-DDTHH:MM, con hasta después de desde",
			"Por ejemplo desde 2026-12-15T07:30 hasta 2026-12-15T12:30.")
	}
	err = s.escribir(ctx, func(tx *sql.Tx) error {
		a, err := s.agenda(ctx, tx, id)
		if err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, `INSERT INTO bloqueos_agenda(servicio_id,desde,hasta,motivo,creado) VALUES(?,?,?,?,?)`,
			id, d0.Format(formatoCupo), d1.Format(formatoCupo), motivo, s.marcaTiempo())
		if err != nil {
			return err
		}
		out.ID, _ = res.LastInsertId()
		rows, err := tx.QueryContext(ctx, `SELECT codigo, inicio FROM turnos WHERE servicio_id=? AND estado='reservado' AND inicio >= ? AND inicio < ? ORDER BY inicio, plaza`,
			id, d0.Add(-time.Duration(a.DuracionMin)*time.Minute).Format(formatoCupo), d1.Format(formatoCupo))
		if err != nil {
			return err
		}
		type afectado struct{ codigo, inicio string }
		var afectados []afectado
		bloq := bloqueos{{d0, d1, motivo}}
		for rows.Next() {
			var x afectado
			if err := rows.Scan(&x.codigo, &x.inicio); err != nil {
				rows.Close()
				return err
			}
			if t, err := time.ParseInLocation(formatoCupo, x.inicio, s.loc); err == nil && bloq.cubre(t, a.DuracionMin) != "" {
				afectados = append(afectados, x)
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		for _, x := range afectados {
			f, err := s.leerTurno(ctx, tx, x.codigo)
			if err != nil {
				return err
			}
			var email, tel string
			var acepta bool
			if err := tx.QueryRowContext(ctx, `SELECT COALESCE(email,''), COALESCE(telefono,''), acepta_avisos FROM turnos WHERE codigo=?`, x.codigo).
				Scan(&email, &tel, &acepta); err != nil {
				return err
			}
			contacto := contactoAviso{email: email, telefono: tel, acepta: acepta}
			nuevo := ""
			if reprogramar {
				nuevo, err = s.primerLibre(ctx, tx, a, d1, f, x.codigo)
				if err != nil {
					return err
				}
			}
			if nuevo != "" {
				in := perfil.NuevaReserva{ServicioID: id, Inicio: nuevo, Para: f.turno.Para, Vecino: perfil.Vecino{DNI: f.dni}}
				r, err := s.validarReservaExcluyendo(ctx, tx, in, x.codigo)
				if err != nil {
					return err
				}
				if _, err := tx.ExecContext(ctx, `UPDATE turnos SET inicio=?, plaza=? WHERE codigo=?`, nuevo, r.plaza, x.codigo); err != nil {
					return err
				}
				out.Reprogramados = append(out.Reprogramados, TurnoReprogramado{Codigo: x.codigo, Antes: x.inicio, Ahora: nuevo})
				if err := s.encolarAviso(ctx, tx, contacto, x.codigo, "Cambió el horario de tu turno "+x.codigo,
					cuerpoAviso("turno", x.codigo, fmt.Sprintf("por %s, el turno de %s pasó del %s al %s. Si no te sirve, podés cambiarlo o cancelarlo",
						motivo, a.Nombre, textoInicio(x.inicio, s.loc), textoInicio(nuevo, s.loc)))); err != nil {
					return err
				}
				continue
			}
			if _, err := tx.ExecContext(ctx, `UPDATE turnos SET estado=?, cancelado=? WHERE codigo=? AND estado=?`,
				TurnoCancelado, s.marcaTiempo(), x.codigo, TurnoReservado); err != nil {
				return err
			}
			out.Cancelados = append(out.Cancelados, x.codigo)
			if err := s.encolarAviso(ctx, tx, contacto, x.codigo, "Se canceló tu turno "+x.codigo,
				cuerpoAviso("turno", x.codigo, fmt.Sprintf("por %s, se canceló el turno de %s del %s. Podés sacar otro cuando quieras",
					motivo, a.Nombre, textoInicio(x.inicio, s.loc)))); err != nil {
				return err
			}
		}
		return nil
	})
	return out, err
}

// primerLibre busca el primer horario libre después de desde (hasta dos
// meses) para reubicar un turno.
func (s *Store) primerLibre(ctx context.Context, tx *sql.Tx, a agenda, desde time.Time, f filaTurno, excluir string) (string, error) {
	fin := desde.AddDate(0, 0, rangoMaximo)
	fer, err := feriados(ctx, tx, desde.Format(formatoDia), fin.Format(formatoDia))
	if err != nil {
		return "", err
	}
	for dia := time.Date(desde.Year(), desde.Month(), desde.Day(), 0, 0, 0, 0, s.loc); dia.Before(fin); dia = dia.AddDate(0, 0, 1) {
		if _, ok := fer[dia.Format(formatoDia)]; ok {
			continue
		}
		for _, t := range a.cupos(dia) {
			if t.Before(desde) || !t.After(s.ahora()) {
				continue
			}
			in := perfil.NuevaReserva{ServicioID: a.ID, Inicio: t.Format(formatoCupo), Para: f.turno.Para, Vecino: perfil.Vecino{DNI: f.dni}}
			_, err := s.validarReservaExcluyendo(ctx, tx, in, excluir)
			if err == nil {
				return in.Inicio, nil
			}
			if e := dominio.Como(err); e == nil {
				return "", err
			}
		}
	}
	return "", nil
}
