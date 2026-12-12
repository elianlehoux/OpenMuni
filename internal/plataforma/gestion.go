package plataforma

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"openmuni/internal/dominio"
	"openmuni/internal/perfil"
)

// Funciones de gestión interna (backoffice): lo que usan los empleados. Cada
// operación valida sus datos con el dominio y escribe en una sola
// transacción inmediata, con guardas de estado en los UPDATE.

// ReclamoGestion es un reclamo con datos de contacto, solo para empleados.
type ReclamoGestion struct {
	perfil.Reclamo
	CategoriaID string `json:"categoria_id"`
	Vecino      string `json:"vecino,omitempty"`
	Telefono    string `json:"telefono,omitempty"`
	Email       string `json:"email,omitempty"`
}

var estadosReclamo = []string{ReclamoRecibido, ReclamoAsignado, ReclamoEnCurso, ReclamoResuelto, ReclamoRechazado}

func errEstadoReclamo(estado string) error {
	return dominio.ErrInvalido("estado_invalido", "estado", fmt.Sprintf("el estado %q no existe", estado),
		"Usá uno de: recibido, asignado, en_curso, resuelto, rechazado.")
}

// ListarReclamos filtra por estado y área (vacío = todos).
func (s *Store) ListarReclamos(ctx context.Context, estado, area string) ([]ReclamoGestion, error) {
	if estado != "" && !slices.Contains(estadosReclamo, estado) {
		return nil, errEstadoReclamo(estado)
	}
	area, err := dominio.Linea("area", area, false, dominio.MaxNombre)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT r.numero, r.categoria_id, c.nombre, r.descripcion, r.direccion, r.lat, r.lon,
		r.estado, COALESCE(r.area,''), r.creado, COALESCE(r.actualizado,''), COALESCE(r.nombre,''), COALESCE(r.telefono,''), COALESCE(r.email,'')
		FROM reclamos r JOIN categorias_reclamo c ON c.id=r.categoria_id
		WHERE (?='' OR r.estado=?) AND (?='' OR r.area=?) ORDER BY r.creado DESC, r.numero`, estado, estado, area, area)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ReclamoGestion{}
	for rows.Next() {
		var r ReclamoGestion
		var lat, lon sql.NullFloat64
		if err := rows.Scan(&r.Numero, &r.CategoriaID, &r.Categoria, &r.Descripcion, &r.Direccion, &lat, &lon,
			&r.Estado, &r.Area, &r.Creado, &r.Actualizado, &r.Vecino, &r.Telefono, &r.Email); err != nil {
			return nil, err
		}
		r.Lat, r.Lon = coordenada(lat), coordenada(lon)
		out = append(out, r)
	}
	return out, rows.Err()
}

// ReclamoInterno devuelve el reclamo completo, con historial, para un empleado.
func (s *Store) ReclamoInterno(ctx context.Context, numero string) (perfil.Reclamo, error) {
	num, ok := canonico(prefijoReclamo, numero)
	if !ok {
		return perfil.Reclamo{}, faltaReclamo(numero)
	}
	return reclamo(ctx, s.db, num)
}

func faltaReclamo(numero string) error {
	return dominio.ErrFaltante("reclamo_inexistente", fmt.Sprintf("no existe el reclamo %q", numero),
		"Revisá el número en el listado de reclamos.")
}

// cambiarEstado aplica una transición del flujo dentro de tx.
func (s *Store) cambiarEstado(ctx context.Context, tx *sql.Tx, numero, nuevo, oficina, detalle string) error {
	var actual string
	if err := tx.QueryRowContext(ctx, `SELECT estado FROM reclamos WHERE numero=?`, numero).Scan(&actual); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return faltaReclamo(numero)
		}
		return err
	}
	if !slices.Contains(transicionesReclamo[actual], nuevo) {
		return dominio.ErrConflicto("transicion_invalida", fmt.Sprintf("no se puede pasar el reclamo de %s a %s", actual, nuevo),
			"Respetá el flujo recibido → asignado → en_curso → resuelto; rechazar se puede mientras no esté resuelto.")
	}
	res, err := tx.ExecContext(ctx, `UPDATE reclamos SET estado=? WHERE numero=? AND estado=?`, nuevo, numero, actual)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return dominio.ErrConflicto("reclamo_modificado", "el reclamo cambió mientras se procesaba", "Volvé a cargarlo y reintentá.")
	}
	if nuevo == ReclamoRechazado {
		// Un reclamo rechazado no deja órdenes abiertas colgando.
		if _, err := tx.ExecContext(ctx, `UPDATE ordenes_trabajo SET estado=?, cerrada=?, resultado='cancelada'
			WHERE reclamo=? AND estado=?`, OrdenCancelada, s.marcaTiempo(), numero, OrdenAbierta); err != nil {
			return err
		}
	}
	if err := s.trasCambioReclamo(ctx, tx, numero, nuevo, detalle); err != nil {
		return err
	}
	if detalle == "" {
		detalle = "Estado: " + nuevo
	}
	return historial(ctx, tx, numero, s.marcaTiempo(), oficina, detalle)
}

// motivoObligatorio valida un texto obligatorio y, si falta, devuelve un
// error con el código motivo_faltante y la indicación dada.
func motivoObligatorio(campo, v string, obligatorio bool, mensaje, queHacer string) (string, error) {
	v, err := dominio.Parrafo(campo, v, obligatorio, dominio.MaxDetalle)
	if e := dominio.Como(err); e != nil && e.Codigo == "dato_faltante" {
		return "", dominio.ErrInvalido("motivo_faltante", campo, mensaje, queHacer)
	}
	return v, err
}

// CambiarEstadoReclamo respeta el flujo recibido → asignado → en_curso →
// resuelto. Rechazar exige el motivo en detalle (el vecino lo ve) y cancela
// las órdenes abiertas.
func (s *Store) CambiarEstadoReclamo(ctx context.Context, numero, nuevo, oficina, detalle string) (perfil.Reclamo, error) {
	num, ok := canonico(prefijoReclamo, numero)
	if !ok {
		return perfil.Reclamo{}, faltaReclamo(numero)
	}
	if !slices.Contains(estadosReclamo, nuevo) {
		return perfil.Reclamo{}, errEstadoReclamo(nuevo)
	}
	oficina, err := dominio.Linea("oficina", oficina, false, dominio.MaxNombre)
	if err != nil {
		return perfil.Reclamo{}, err
	}
	detalle, err = motivoObligatorio("detalle", detalle, nuevo == ReclamoRechazado,
		"para rechazar un reclamo hace falta el motivo",
		"Escribí en detalle por qué se rechaza (por ejemplo, duplicado de otro reclamo o no es competencia municipal); el vecino lo ve.")
	if err != nil {
		return perfil.Reclamo{}, err
	}
	if nuevo == ReclamoRechazado {
		detalle = "Rechazado: " + detalle
	}
	var r perfil.Reclamo
	err = s.escribir(ctx, func(tx *sql.Tx) error {
		if err := s.cambiarEstado(ctx, tx, num, nuevo, oficina, detalle); err != nil {
			return err
		}
		var err error
		r, err = reclamo(ctx, tx, num)
		return err
	})
	return r, err
}

// Estados y resultados de una orden de trabajo.
const (
	OrdenAbierta   = "abierta"
	OrdenCerrada   = "cerrada"
	OrdenCancelada = "cancelada"

	ResultadoRealizada   = "realizada"
	ResultadoNoRealizada = "no_realizada"
)

// OrdenTrabajo para una cuadrilla.
type OrdenTrabajo struct {
	ID          int64  `json:"id"`
	Reclamo     string `json:"reclamo"`
	CuadrillaID string `json:"cuadrilla_id"`
	Cuadrilla   string `json:"cuadrilla"`
	Estado      string `json:"estado"`
	Resultado   string `json:"resultado,omitempty"`
	Notas       string `json:"notas,omitempty"`
	Creada      string `json:"creada"`
	Cerrada     string `json:"cerrada,omitempty"`
}

func faltaOrden(id int64) error {
	return dominio.ErrFaltante("orden_inexistente", fmt.Sprintf("no existe la orden %d", id), "Revisá el número de orden.")
}

func leerOrden(ctx context.Context, c consultor, id int64) (OrdenTrabajo, error) {
	var o OrdenTrabajo
	var res, notas, cerrada sql.NullString
	err := c.QueryRowContext(ctx, `SELECT o.id,o.reclamo,o.cuadrilla_id,c.nombre,o.estado,o.resultado,o.notas,o.creada,o.cerrada
		FROM ordenes_trabajo o JOIN cuadrillas c ON c.id=o.cuadrilla_id WHERE o.id=?`, id).
		Scan(&o.ID, &o.Reclamo, &o.CuadrillaID, &o.Cuadrilla, &o.Estado, &res, &notas, &o.Creada, &cerrada)
	if errors.Is(err, sql.ErrNoRows) {
		return o, faltaOrden(id)
	}
	o.Resultado, o.Notas, o.Cerrada = res.String, notas.String, cerrada.String
	return o, err
}

// cuadrillaDelArea controla que la cuadrilla exista y sea del área que
// atiende el reclamo. Una cuadrilla sin área sirve para cualquiera.
func cuadrillaDelArea(ctx context.Context, tx *sql.Tx, cuadrilla, areaReclamo string) (string, error) {
	var nombre string
	var area sql.NullString
	err := tx.QueryRowContext(ctx, `SELECT nombre, area FROM cuadrillas WHERE id=?`, cuadrilla).Scan(&nombre, &area)
	if errors.Is(err, sql.ErrNoRows) {
		return "", dominio.ErrFaltante("cuadrilla_inexistente", fmt.Sprintf("no existe la cuadrilla %q", cuadrilla),
			"Elegí una cuadrilla del listado.")
	}
	if err != nil {
		return "", err
	}
	if area.String != "" && areaReclamo != "" && dominio.Plegar(area.String) != dominio.Plegar(areaReclamo) {
		return "", dominio.ErrRegla("cuadrilla_de_otra_area", "cuadrilla",
			fmt.Sprintf("la cuadrilla «%s» es de %s y el reclamo lo atiende %s", nombre, area.String, areaReclamo),
			"Elegí una cuadrilla del área del reclamo, o primero derivá el reclamo al área que corresponde.")
	}
	return nombre, nil
}

// CrearOrden asigna el reclamo a una cuadrilla de su área; si estaba
// recibido pasa a asignado. No puede haber dos órdenes abiertas para el mismo
// reclamo (para cambiar de cuadrilla está ReasignarOrden); después de una
// orden no realizada se puede crear otra.
func (s *Store) CrearOrden(ctx context.Context, reclamoNum, cuadrilla, notas string) (OrdenTrabajo, error) {
	num, ok := canonico(prefijoReclamo, reclamoNum)
	if !ok {
		return OrdenTrabajo{}, faltaReclamo(reclamoNum)
	}
	cuadrilla, err := dominio.ID("cuadrilla", cuadrilla, "")
	if err != nil {
		return OrdenTrabajo{}, err
	}
	if notas, err = dominio.Parrafo("notas", notas, false, dominio.MaxDetalle); err != nil {
		return OrdenTrabajo{}, err
	}
	var o OrdenTrabajo
	err = s.escribir(ctx, func(tx *sql.Tx) error {
		var estado string
		var area sql.NullString
		if err := tx.QueryRowContext(ctx, `SELECT estado, area FROM reclamos WHERE numero=?`, num).Scan(&estado, &area); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return faltaReclamo(num)
			}
			return err
		}
		if !slices.Contains([]string{ReclamoRecibido, ReclamoAsignado, ReclamoEnCurso}, estado) {
			return dominio.ErrConflicto("reclamo_cerrado", "el reclamo está "+estado+" y no admite órdenes de trabajo",
				"Revisá el número del reclamo.")
		}
		var abierta int64
		err := tx.QueryRowContext(ctx, `SELECT id FROM ordenes_trabajo WHERE reclamo=? AND estado=? LIMIT 1`, num, OrdenAbierta).Scan(&abierta)
		if err == nil {
			return dominio.ErrConflicto("orden_abierta", fmt.Sprintf("el reclamo ya tiene la orden %d abierta", abierta),
				"Para cambiar de cuadrilla reasigná esa orden; para otra visita, cerrala primero.")
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		nombre, err := cuadrillaDelArea(ctx, tx, cuadrilla, area.String)
		if err != nil {
			return err
		}
		ahora := s.marcaTiempo()
		res, err := tx.ExecContext(ctx, `INSERT INTO ordenes_trabajo(reclamo,cuadrilla_id,estado,notas,creada) VALUES(?,?,?,?,?)`,
			num, cuadrilla, OrdenAbierta, notas, ahora)
		if err != nil {
			return err
		}
		id, err := res.LastInsertId()
		if err != nil {
			return err
		}
		if estado == ReclamoRecibido {
			err = s.cambiarEstado(ctx, tx, num, ReclamoAsignado, "Coordinación", "Asignado a "+nombre)
		} else {
			err = historial(ctx, tx, num, ahora, "Coordinación", "Nueva orden de trabajo para "+nombre)
		}
		if err != nil {
			return err
		}
		o, err = leerOrden(ctx, tx, id)
		return err
	})
	return o, err
}

// ReasignarOrden pasa una orden abierta a otra cuadrilla del área.
func (s *Store) ReasignarOrden(ctx context.Context, id int64, cuadrilla, motivo string) (OrdenTrabajo, error) {
	cuadrilla, err := dominio.ID("cuadrilla", cuadrilla, "")
	if err != nil {
		return OrdenTrabajo{}, err
	}
	if motivo, err = dominio.Linea("motivo", motivo, false, dominio.MaxDetalle); err != nil {
		return OrdenTrabajo{}, err
	}
	var o OrdenTrabajo
	err = s.escribir(ctx, func(tx *sql.Tx) error {
		actual, err := leerOrden(ctx, tx, id)
		if err != nil {
			return err
		}
		if actual.Estado != OrdenAbierta {
			return dominio.ErrConflicto("orden_cerrada", "la orden ya está "+actual.Estado,
				"Solo se reasignan órdenes abiertas; si hace falta otra visita, creá una orden nueva.")
		}
		if actual.CuadrillaID == cuadrilla {
			return dominio.ErrConflicto("misma_cuadrilla", "la orden ya es de esa cuadrilla", "Elegí otra cuadrilla.")
		}
		var area sql.NullString
		if err := tx.QueryRowContext(ctx, `SELECT area FROM reclamos WHERE numero=?`, actual.Reclamo).Scan(&area); err != nil {
			return err
		}
		nombre, err := cuadrillaDelArea(ctx, tx, cuadrilla, area.String)
		if err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, `UPDATE ordenes_trabajo SET cuadrilla_id=? WHERE id=? AND estado=?`, cuadrilla, id, OrdenAbierta)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return dominio.ErrConflicto("orden_cerrada", "la orden ya no está abierta", "Volvé a cargarla.")
		}
		detalle := fmt.Sprintf("Reasignado de %s a %s", actual.Cuadrilla, nombre)
		if motivo != "" {
			detalle += ": " + motivo
		}
		if err := historial(ctx, tx, actual.Reclamo, s.marcaTiempo(), "Coordinación", detalle); err != nil {
			return err
		}
		o, err = leerOrden(ctx, tx, id)
		return err
	})
	return o, err
}

// CerrarOrden cierra una orden abierta con su resultado, todo en una
// transacción. "realizada" (o vacío) resuelve el reclamo; "no_realizada"
// exige el motivo en notas, deja el reclamo como estaba y permite crear otra
// orden. Cerrar dos veces da conflicto (409) y no toca nada.
func (s *Store) CerrarOrden(ctx context.Context, id int64, resultado, notas string) (OrdenTrabajo, error) {
	return s.cerrarOrden(ctx, id, resultado, notas, "", Actor{}, true)
}

// cerrarOrden hace el cierre. Con legado, las notas de la cuadrilla van al
// historial público (comportamiento de la API anterior); si no, quedan como
// nota interna del reclamo y el vecino ve un texto sin ellas.
func (s *Store) cerrarOrden(ctx context.Context, id int64, resultado, notas, foto string, a Actor, legado bool) (OrdenTrabajo, error) {
	if resultado == "" {
		resultado = ResultadoRealizada
	}
	if resultado != ResultadoRealizada && resultado != ResultadoNoRealizada {
		return OrdenTrabajo{}, dominio.ErrInvalido("resultado_invalido", "resultado", fmt.Sprintf("el resultado %q no existe", resultado),
			"Usá realizada o no_realizada.")
	}
	notas, err := motivoObligatorio("notas", notas, resultado == ResultadoNoRealizada,
		"para cerrar una orden como no realizada hace falta el motivo",
		"Escribí en notas por qué no se pudo hacer el trabajo.")
	if err != nil {
		return OrdenTrabajo{}, err
	}
	var o OrdenTrabajo
	err = s.escribir(ctx, func(tx *sql.Tx) error {
		actual, err := leerOrden(ctx, tx, id)
		if err != nil {
			return err
		}
		cerrada := s.marcaTiempo()
		res, err := tx.ExecContext(ctx, `UPDATE ordenes_trabajo SET estado=?, resultado=?, cerrada=?, foto=?, cerrada_por=?,
			notas=TRIM(COALESCE(notas,'') || CASE WHEN ?='' THEN '' ELSE char(10) || ? END)
			WHERE id=? AND estado=?`, OrdenCerrada, resultado, cerrada, foto, nuloID(a), notas, notas, id, OrdenAbierta)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return dominio.ErrConflicto("orden_cerrada", "la orden ya está "+actual.Estado, "No hace falta cerrarla de nuevo.")
		}
		if !legado && notas != "" {
			if _, err := tx.ExecContext(ctx, `INSERT INTO notas_internas(entidad,numero,usuario_id,autor,texto,creada) VALUES(?,?,?,?,?,?)`,
				CasoReclamo, actual.Reclamo, nuloID(a), siVacio(a.Nombre, actual.Cuadrilla),
				fmt.Sprintf("Orden %d (%s): %s", id, strings.ReplaceAll(resultado, "_", " "), notas), cerrada); err != nil {
				return err
			}
		}
		publicas := legado && notas != ""
		if resultado == ResultadoRealizada {
			detalle := "Trabajo terminado por " + actual.Cuadrilla
			if publicas {
				detalle += ": " + notas
			}
			err = s.cambiarEstado(ctx, tx, actual.Reclamo, ReclamoResuelto, actual.Cuadrilla, detalle)
		} else {
			detalle := "La cuadrilla no pudo hacer el trabajo; se va a reprogramar"
			if legado {
				detalle = "La cuadrilla no pudo hacer el trabajo: " + notas
			}
			err = historial(ctx, tx, actual.Reclamo, cerrada, actual.Cuadrilla, detalle)
		}
		if err != nil {
			return err
		}
		o, err = leerOrden(ctx, tx, id)
		return err
	})
	return o, err
}

// ListarOrdenes devuelve las órdenes de un reclamo, o todas las abiertas si
// reclamo está vacío.
func (s *Store) ListarOrdenes(ctx context.Context, reclamoNum string) ([]OrdenTrabajo, error) {
	filtro, args := `o.estado=?`, []any{OrdenAbierta}
	if reclamoNum != "" {
		num, ok := canonico(prefijoReclamo, reclamoNum)
		if !ok {
			return nil, faltaReclamo(reclamoNum)
		}
		filtro, args = `o.reclamo=?`, []any{num}
	}
	rows, err := s.db.QueryContext(ctx, `SELECT o.id,o.reclamo,o.cuadrilla_id,c.nombre,o.estado,COALESCE(o.resultado,''),
		COALESCE(o.notas,''),o.creada,COALESCE(o.cerrada,'')
		FROM ordenes_trabajo o JOIN cuadrillas c ON c.id=o.cuadrilla_id WHERE `+filtro+` ORDER BY o.id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []OrdenTrabajo{}
	for rows.Next() {
		var o OrdenTrabajo
		if err := rows.Scan(&o.ID, &o.Reclamo, &o.CuadrillaID, &o.Cuadrilla, &o.Estado, &o.Resultado, &o.Notas, &o.Creada, &o.Cerrada); err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

// EstadosExpediente son los estados válidos de un expediente (en_curso se
// acepta como alias de en_revision).
var EstadosExpediente = perfil.EstadosExpediente

func faltaExpediente(numero string) error {
	return dominio.ErrFaltante("expediente_inexistente", fmt.Sprintf("no existe el expediente %q", numero), "Revisá el número.")
}

// MoverExpediente registra un pase de oficina o un cambio de estado. El
// detalle es obligatorio: es lo que el vecino ve en el recorrido.
func (s *Store) MoverExpediente(ctx context.Context, numero, area, estado, detalle string) error {
	num, ok := canonico(prefijoExpediente, numero)
	if !ok {
		return faltaExpediente(numero)
	}
	estado = estadoExpediente(estado)
	if estado != "" && !slices.Contains(EstadosExpediente, estado) {
		return dominio.ErrInvalido("estado_invalido", "estado", fmt.Sprintf("el estado %q no existe", estado),
			"Usá uno de: iniciado, en_revision, observado, aprobado, rechazado, finalizado, archivado.")
	}
	area, err := dominio.Linea("area", area, false, dominio.MaxNombre)
	if err != nil {
		return err
	}
	if detalle, err = dominio.Parrafo("detalle", detalle, true, dominio.MaxDetalle); err != nil {
		return err
	}
	return s.escribir(ctx, func(tx *sql.Tx) error {
		var actual string
		if err := tx.QueryRowContext(ctx, `SELECT estado FROM expedientes WHERE numero=?`, num).Scan(&actual); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return faltaExpediente(num)
			}
			return err
		}
		if area != "" {
			if _, err := tx.ExecContext(ctx, `UPDATE expedientes SET area_actual=? WHERE numero=?`, area, num); err != nil {
				return err
			}
		}
		if estado != "" && estado != estadoExpediente(actual) {
			if estado == ExpObservado {
				if _, err := tx.ExecContext(ctx, `INSERT INTO observaciones_expediente(numero,area,texto,creada) VALUES(?,?,?,?)`,
					num, area, detalle, s.marcaTiempo()); err != nil {
					return err
				}
			}
			return s.cambiarEstadoExpediente(ctx, tx, num, estado, area, detalle)
		}
		return movimiento(ctx, tx, num, s.marcaTiempo(), area, detalle)
	})
}

// TurnoAgenda es una fila de la agenda del día para el empleado.
type TurnoAgenda struct {
	Codigo string `json:"codigo"`
	Inicio string `json:"inicio"`
	Nombre string `json:"nombre"`
	DNI    string `json:"dni"`
	Estado string `json:"estado"`
}

// AgendaDelDia lista los turnos de un servicio en una fecha (AAAA-MM-DD).
func (s *Store) AgendaDelDia(ctx context.Context, servicio, fecha string) ([]TurnoAgenda, error) {
	servicio, err := dominio.ID("servicio", servicio, "")
	if err != nil {
		return nil, err
	}
	if _, err := s.agenda(ctx, s.db, servicio); err != nil {
		return nil, err
	}
	d, err := time.ParseInLocation(formatoDia, fecha, s.loc)
	if err != nil {
		return nil, errFecha("fecha")
	}
	rows, err := s.db.QueryContext(ctx, `SELECT codigo,inicio,nombre,dni,estado FROM turnos
		WHERE servicio_id=? AND inicio >= ? AND inicio < ? ORDER BY inicio, plaza`,
		servicio, d.Format(formatoCupo), d.AddDate(0, 0, 1).Format(formatoCupo))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []TurnoAgenda{}
	for rows.Next() {
		var t TurnoAgenda
		if err := rows.Scan(&t.Codigo, &t.Inicio, &t.Nombre, &t.DNI, &t.Estado); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// Obras lista las obras públicas (datos abiertos).
func (s *Store) Obras(ctx context.Context) ([]Obra, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id,nombre,COALESCE(empresa,''),avance,COALESCE(presupuesto,0),COALESCE(inicio,''),
		COALESCE(fin_previsto,''),lat,lon FROM obras ORDER BY nombre`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Obra{}
	for rows.Next() {
		var o Obra
		var lat, lon sql.NullFloat64
		if err := rows.Scan(&o.ID, &o.Nombre, &o.Empresa, &o.Avance, &o.Presupuesto, &o.Inicio, &o.FinPrevisto, &lat, &lon); err != nil {
			return nil, err
		}
		o.Lat, o.Lon = coordenada(lat), coordenada(lon)
		out = append(out, o)
	}
	return out, rows.Err()
}

// Tablero resume la gestión para el intendente o un secretario.
type Tablero struct {
	ReclamosPorEstado map[string]int `json:"reclamos_por_estado"`
	ReclamosPorArea   map[string]int `json:"reclamos_por_area"`
	OrdenesAbiertas   int            `json:"ordenes_abiertas"`
	Expedientes       map[string]int `json:"expedientes_por_estado"`
	TurnosProximos    int            `json:"turnos_proximos"`
}

// ArmarTablero calcula los indicadores.
func (s *Store) ArmarTablero(ctx context.Context) (Tablero, error) {
	t := Tablero{ReclamosPorEstado: map[string]int{}, ReclamosPorArea: map[string]int{}, Expedientes: map[string]int{}}
	contar := func(q string, m map[string]int) error {
		rows, err := s.db.QueryContext(ctx, q)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var k string
			var n int
			if err := rows.Scan(&k, &n); err != nil {
				return err
			}
			m[k] = n
		}
		return rows.Err()
	}
	if err := contar(`SELECT estado, COUNT(*) FROM reclamos GROUP BY estado`, t.ReclamosPorEstado); err != nil {
		return t, err
	}
	if err := contar(`SELECT COALESCE(area,''), COUNT(*) FROM reclamos GROUP BY COALESCE(area,'')`, t.ReclamosPorArea); err != nil {
		return t, err
	}
	if err := contar(`SELECT estado, COUNT(*) FROM expedientes GROUP BY estado`, t.Expedientes); err != nil {
		return t, err
	}
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM ordenes_trabajo WHERE estado=?`, OrdenAbierta).Scan(&t.OrdenesAbiertas); err != nil {
		return t, err
	}
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM turnos WHERE estado=? AND inicio >= ?`,
		TurnoReservado, s.ahora().Format(formatoCupo)).Scan(&t.TurnosProximos)
	return t, err
}

// idOrden convierte el id de la ruta.
func idOrden(s string) (int64, error) {
	id, err := strconv.ParseInt(s, 10, 64)
	if err != nil || id <= 0 {
		return 0, dominio.ErrInvalido("id_invalido", "id", "el número de orden no es válido", "Usá el id numérico de la orden.")
	}
	return id, nil
}
