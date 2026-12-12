package plataforma

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"time"

	"openmuni/internal/perfil"
)

// Funciones de gestión interna (backoffice): lo que usan los empleados.

// ReclamoGestion es un reclamo con datos de contacto, solo para empleados.
type ReclamoGestion struct {
	perfil.Reclamo
	CategoriaID string `json:"categoria_id"`
	Vecino      string `json:"vecino"`
	Telefono    string `json:"telefono,omitempty"`
	Email       string `json:"email,omitempty"`
}

// ListarReclamos filtra por estado y área (vacío = todos).
func (s *Store) ListarReclamos(ctx context.Context, estado, area string) ([]ReclamoGestion, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT r.numero, r.categoria_id, c.nombre, r.descripcion, r.direccion, COALESCE(r.lat,0), COALESCE(r.lon,0),
		r.estado, r.area, r.creado, COALESCE(r.nombre,''), COALESCE(r.telefono,''), COALESCE(r.email,'')
		FROM reclamos r JOIN categorias_reclamo c ON c.id=r.categoria_id
		WHERE (?='' OR r.estado=?) AND (?='' OR r.area=?) ORDER BY r.creado DESC`, estado, estado, area, area)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ReclamoGestion
	for rows.Next() {
		var r ReclamoGestion
		if err := rows.Scan(&r.Numero, &r.CategoriaID, &r.Categoria, &r.Descripcion, &r.Direccion, &r.Lat, &r.Lon,
			&r.Estado, &r.Area, &r.Creado, &r.Vecino, &r.Telefono, &r.Email); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// CambiarEstadoReclamo respeta el flujo recibido → asignado → en_curso → resuelto.
func (s *Store) CambiarEstadoReclamo(ctx context.Context, numero, nuevo, oficina, detalle string) (perfil.Reclamo, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var actual string
	if err := s.db.QueryRowContext(ctx, `SELECT estado FROM reclamos WHERE numero=?`, numero).Scan(&actual); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return perfil.Reclamo{}, perfil.ErrNoEncontrado
		}
		return perfil.Reclamo{}, err
	}
	if !slices.Contains(transicionesReclamo[actual], nuevo) {
		return perfil.Reclamo{}, fmt.Errorf("no se puede pasar de %s a %s", actual, nuevo)
	}
	if detalle == "" {
		detalle = "Estado: " + nuevo
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return perfil.Reclamo{}, err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `UPDATE reclamos SET estado=? WHERE numero=?`, nuevo, numero); err != nil {
		return perfil.Reclamo{}, err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO historial_reclamo(numero,fecha,oficina,detalle) VALUES(?,?,?,?)`,
		numero, s.ahora().Format(time.RFC3339), oficina, detalle); err != nil {
		return perfil.Reclamo{}, err
	}
	if err := tx.Commit(); err != nil {
		return perfil.Reclamo{}, err
	}
	return s.ConsultarReclamo(ctx, numero)
}

// OrdenTrabajo para una cuadrilla.
type OrdenTrabajo struct {
	ID        int64  `json:"id"`
	Reclamo   string `json:"reclamo"`
	Cuadrilla string `json:"cuadrilla"`
	Estado    string `json:"estado"`
	Notas     string `json:"notas,omitempty"`
	Creada    string `json:"creada"`
	Cerrada   string `json:"cerrada,omitempty"`
}

// CrearOrden asigna el reclamo a una cuadrilla (el reclamo pasa a "asignado").
func (s *Store) CrearOrden(ctx context.Context, reclamo, cuadrilla, notas string) (OrdenTrabajo, error) {
	var nombre string
	if err := s.db.QueryRowContext(ctx, `SELECT nombre FROM cuadrillas WHERE id=?`, cuadrilla).Scan(&nombre); err != nil {
		return OrdenTrabajo{}, fmt.Errorf("cuadrilla %q: %w", cuadrilla, perfil.ErrNoEncontrado)
	}
	if _, err := s.CambiarEstadoReclamo(ctx, reclamo, ReclamoAsignado, "Coordinación", "Asignado a "+nombre); err != nil {
		return OrdenTrabajo{}, err
	}
	ahora := s.ahora().Format(time.RFC3339)
	res, err := s.db.ExecContext(ctx, `INSERT INTO ordenes_trabajo(reclamo,cuadrilla_id,estado,notas,creada) VALUES(?,?,?,?,?)`,
		reclamo, cuadrilla, "abierta", notas, ahora)
	if err != nil {
		return OrdenTrabajo{}, err
	}
	id, _ := res.LastInsertId()
	return OrdenTrabajo{ID: id, Reclamo: reclamo, Cuadrilla: nombre, Estado: "abierta", Notas: notas, Creada: ahora}, nil
}

// CerrarOrden marca la orden como hecha y resuelve el reclamo.
func (s *Store) CerrarOrden(ctx context.Context, id int64, notas string) (OrdenTrabajo, error) {
	var o OrdenTrabajo
	err := s.db.QueryRowContext(ctx, `SELECT o.id,o.reclamo,c.nombre,o.estado,COALESCE(o.notas,''),o.creada FROM ordenes_trabajo o
		JOIN cuadrillas c ON c.id=o.cuadrilla_id WHERE o.id=?`, id).Scan(&o.ID, &o.Reclamo, &o.Cuadrilla, &o.Estado, &o.Notas, &o.Creada)
	if errors.Is(err, sql.ErrNoRows) {
		return o, perfil.ErrNoEncontrado
	}
	if err != nil {
		return o, err
	}
	if o.Estado != "abierta" {
		return o, errors.New("la orden ya está cerrada")
	}
	o.Cerrada = s.ahora().Format(time.RFC3339)
	if _, err := s.db.ExecContext(ctx, `UPDATE ordenes_trabajo SET estado='cerrada', cerrada=?, notas=TRIM(COALESCE(notas,'')||' '||?) WHERE id=?`, o.Cerrada, notas, id); err != nil {
		return o, err
	}
	o.Estado = "cerrada"
	detalle := "Trabajo terminado por " + o.Cuadrilla
	if notas != "" {
		detalle += ": " + notas
	}
	_, err = s.CambiarEstadoReclamo(ctx, o.Reclamo, ReclamoResuelto, o.Cuadrilla, detalle)
	return o, err
}

// MoverExpediente registra un pase de oficina o cambio de estado.
func (s *Store) MoverExpediente(ctx context.Context, numero, area, estado, detalle string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `UPDATE expedientes SET area_actual=COALESCE(NULLIF(?,''),area_actual), estado=COALESCE(NULLIF(?,''),estado) WHERE numero=?`, area, estado, numero)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return perfil.ErrNoEncontrado
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO movimientos_expediente(numero,fecha,oficina,detalle) VALUES(?,?,?,?)`,
		numero, s.ahora().Format(time.RFC3339), area, detalle); err != nil {
		return err
	}
	return tx.Commit()
}

// TurnoAgenda es una fila de la agenda del día para el empleado.
type TurnoAgenda struct {
	Codigo string `json:"codigo"`
	Inicio string `json:"inicio"`
	Nombre string `json:"nombre"`
	DNI    string `json:"dni"`
	Estado string `json:"estado"`
}

// AgendaDelDia lista los turnos de un servicio en una fecha.
func (s *Store) AgendaDelDia(ctx context.Context, servicio, fecha string) ([]TurnoAgenda, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT codigo,inicio,nombre,dni,estado FROM turnos WHERE servicio_id=? AND inicio LIKE ? ORDER BY inicio`, servicio, fecha+"%")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []TurnoAgenda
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
	rows, err := s.db.QueryContext(ctx, `SELECT id,nombre,COALESCE(empresa,''),avance,COALESCE(presupuesto,0),COALESCE(inicio,''),COALESCE(fin_previsto,''),COALESCE(lat,0),COALESCE(lon,0) FROM obras ORDER BY nombre`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Obra
	for rows.Next() {
		var o Obra
		if err := rows.Scan(&o.ID, &o.Nombre, &o.Empresa, &o.Avance, &o.Presupuesto, &o.Inicio, &o.FinPrevisto, &o.Lat, &o.Lon); err != nil {
			return nil, err
		}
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
	contar := func(q string, m map[string]int, args ...any) error {
		rows, err := s.db.QueryContext(ctx, q, args...)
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
	if err := contar(`SELECT area, COUNT(*) FROM reclamos GROUP BY area`, t.ReclamosPorArea); err != nil {
		return t, err
	}
	if err := contar(`SELECT estado, COUNT(*) FROM expedientes GROUP BY estado`, t.Expedientes); err != nil {
		return t, err
	}
	_ = s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM ordenes_trabajo WHERE estado='abierta'`).Scan(&t.OrdenesAbiertas)
	_ = s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM turnos WHERE estado='reservado' AND inicio >= ?`, s.ahora().Format(formatoCupo)).Scan(&t.TurnosProximos)
	return t, nil
}
