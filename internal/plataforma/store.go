// Package plataforma es la plataforma municipal open source: catálogo de
// trámites, expedientes, reclamos con órdenes de trabajo y turnos, guardados
// en SQLite. Implementa perfil.Backend para exponerse por MCP.
package plataforma

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"
	_ "time/tzdata"

	_ "modernc.org/sqlite"
	"openmuni/internal/perfil"
)

// Estados de reclamos y órdenes de trabajo.
const (
	ReclamoRecibido  = "recibido"
	ReclamoAsignado  = "asignado"
	ReclamoEnCurso   = "en_curso"
	ReclamoResuelto  = "resuelto"
	ReclamoRechazado = "rechazado"
)

var transicionesReclamo = map[string][]string{
	ReclamoRecibido: {ReclamoAsignado, ReclamoRechazado},
	ReclamoAsignado: {ReclamoEnCurso, ReclamoResuelto, ReclamoRechazado},
	ReclamoEnCurso:  {ReclamoResuelto},
}

// Store guarda todo lo de un municipio.
type Store struct {
	db   *sql.DB
	muni perfil.Municipio
	loc  *time.Location
	now  func() time.Time
	mu   sync.Mutex // serializa numeración y reservas
}

const esquema = `
PRAGMA journal_mode=WAL;
PRAGMA foreign_keys=ON;
CREATE TABLE IF NOT EXISTS tramites (
  id TEXT PRIMARY KEY, nombre TEXT NOT NULL, area TEXT, descripcion TEXT,
  requisitos TEXT NOT NULL DEFAULT '[]', costo TEXT, plazo TEXT, donde TEXT,
  online INTEGER NOT NULL DEFAULT 0, servicio_turno TEXT, campos TEXT NOT NULL DEFAULT '[]',
  palabras TEXT NOT NULL DEFAULT '');
CREATE TABLE IF NOT EXISTS expedientes (
  numero TEXT PRIMARY KEY, tramite_id TEXT NOT NULL REFERENCES tramites(id),
  titular TEXT NOT NULL, dni TEXT NOT NULL, email TEXT, telefono TEXT,
  datos TEXT NOT NULL DEFAULT '{}', estado TEXT NOT NULL, area_actual TEXT, creado TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS movimientos_expediente (
  id INTEGER PRIMARY KEY AUTOINCREMENT, numero TEXT NOT NULL REFERENCES expedientes(numero),
  fecha TEXT NOT NULL, oficina TEXT, detalle TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS categorias_reclamo (
  id TEXT PRIMARY KEY, nombre TEXT NOT NULL, area TEXT);
CREATE TABLE IF NOT EXISTS reclamos (
  numero TEXT PRIMARY KEY, categoria_id TEXT NOT NULL REFERENCES categorias_reclamo(id),
  descripcion TEXT NOT NULL, direccion TEXT NOT NULL, lat REAL, lon REAL,
  estado TEXT NOT NULL, area TEXT, nombre TEXT, dni TEXT, email TEXT, telefono TEXT, creado TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS historial_reclamo (
  id INTEGER PRIMARY KEY AUTOINCREMENT, numero TEXT NOT NULL REFERENCES reclamos(numero),
  fecha TEXT NOT NULL, oficina TEXT, detalle TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS cuadrillas (id TEXT PRIMARY KEY, nombre TEXT NOT NULL, area TEXT);
CREATE TABLE IF NOT EXISTS ordenes_trabajo (
  id INTEGER PRIMARY KEY AUTOINCREMENT, reclamo TEXT NOT NULL REFERENCES reclamos(numero),
  cuadrilla_id TEXT NOT NULL REFERENCES cuadrillas(id), estado TEXT NOT NULL,
  notas TEXT, creada TEXT NOT NULL, cerrada TEXT);
CREATE TABLE IF NOT EXISTS servicios_turno (
  id TEXT PRIMARY KEY, nombre TEXT NOT NULL, area TEXT, direccion TEXT,
  duracion_min INTEGER NOT NULL, dias TEXT NOT NULL, hora_inicio TEXT NOT NULL,
  hora_fin TEXT NOT NULL, capacidad INTEGER NOT NULL DEFAULT 1);
CREATE TABLE IF NOT EXISTS turnos (
  codigo TEXT PRIMARY KEY, servicio_id TEXT NOT NULL REFERENCES servicios_turno(id),
  inicio TEXT NOT NULL, nombre TEXT NOT NULL, dni TEXT NOT NULL, email TEXT, telefono TEXT,
  estado TEXT NOT NULL, creado TEXT NOT NULL);
CREATE INDEX IF NOT EXISTS turnos_servicio_inicio ON turnos(servicio_id, inicio, estado);
CREATE TABLE IF NOT EXISTS obras (
  id TEXT PRIMARY KEY, nombre TEXT NOT NULL, empresa TEXT, avance INTEGER NOT NULL DEFAULT 0,
  presupuesto REAL, inicio TEXT, fin_previsto TEXT, lat REAL, lon REAL);
CREATE TABLE IF NOT EXISTS contadores (clave TEXT PRIMARY KEY, valor INTEGER NOT NULL);
`

// Abrir abre (o crea) la base del municipio. ruta ":memory:" sirve para tests.
func Abrir(ruta string, muni perfil.Municipio, zona string) (*Store, error) {
	dsn := ruta
	if ruta == ":memory:" {
		// Una base en memoria compartida por todas las conexiones del pool.
		dsn = fmt.Sprintf("file:mem%d?mode=memory&cache=shared", time.Now().UnixNano())
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1) // SQLite: un escritor; simple y sin "database is locked"
	if _, err := db.Exec(esquema); err != nil {
		return nil, fmt.Errorf("creando esquema: %w", err)
	}
	if zona == "" {
		zona = "America/Argentina/Cordoba"
	}
	loc, err := time.LoadLocation(zona)
	if err != nil {
		return nil, err
	}
	return &Store{db: db, muni: muni, loc: loc, now: time.Now}, nil
}

// Cerrar cierra la base.
func (s *Store) Cerrar() error { return s.db.Close() }

// FijarReloj permite fijar la hora en tests.
func (s *Store) FijarReloj(f func() time.Time) { s.now = f }

func (s *Store) ahora() time.Time { return s.now().In(s.loc) }

func (s *Store) siguiente(ctx context.Context, tx *sql.Tx, prefijo string) (string, error) {
	anio := s.ahora().Year()
	clave := fmt.Sprintf("%s-%d", prefijo, anio)
	var n int
	err := tx.QueryRowContext(ctx, `INSERT INTO contadores(clave, valor) VALUES(?, 1)
		ON CONFLICT(clave) DO UPDATE SET valor = valor + 1 RETURNING valor`, clave).Scan(&n)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%s-%06d", clave, n), nil
}

// ---- Semillas ----

// Semilla es el contenido inicial de un municipio (archivo JSON).
type Semilla struct {
	Municipio  perfil.Municipio   `json:"municipio"`
	Tramites   []TramiteSemilla   `json:"tramites"`
	Categorias []perfil.Categoria `json:"categorias_reclamo"`
	Cuadrillas []Cuadrilla        `json:"cuadrillas"`
	Servicios  []ServicioSemilla  `json:"servicios_turno"`
	Obras      []Obra             `json:"obras"`
}

// TramiteSemilla agrega palabras clave para la búsqueda.
type TramiteSemilla struct {
	perfil.Tramite
	Palabras []string `json:"palabras"`
}

// ServicioSemilla define una agenda.
type ServicioSemilla struct {
	perfil.ServicioTurno
	Dias       []int  `json:"dias"` // 1=lunes ... 7=domingo
	HoraInicio string `json:"hora_inicio"`
	HoraFin    string `json:"hora_fin"`
	Capacidad  int    `json:"capacidad"`
}

// Cuadrilla de trabajo.
type Cuadrilla struct {
	ID     string `json:"id"`
	Nombre string `json:"nombre"`
	Area   string `json:"area"`
}

// Obra pública (módulo de obras / gobierno abierto).
type Obra struct {
	ID          string  `json:"id"`
	Nombre      string  `json:"nombre"`
	Empresa     string  `json:"empresa"`
	Avance      int     `json:"avance"`
	Presupuesto float64 `json:"presupuesto"`
	Inicio      string  `json:"inicio"`
	FinPrevisto string  `json:"fin_previsto"`
	Lat         float64 `json:"lat"`
	Lon         float64 `json:"lon"`
}

// LeerSemilla lee un archivo JSON de semilla.
func LeerSemilla(ruta string) (Semilla, error) {
	var sem Semilla
	b, err := os.ReadFile(ruta)
	if err != nil {
		return sem, err
	}
	err = json.Unmarshal(b, &sem)
	return sem, err
}

// Cargar inserta (o reemplaza) la semilla. Es idempotente.
func (s *Store) Cargar(ctx context.Context, sem Semilla) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, t := range sem.Tramites {
		req, _ := json.Marshal(nn(t.Requisitos))
		campos, _ := json.Marshal(nnc(t.Campos))
		pal := strings.ToLower(strings.Join(append(t.Palabras, t.Nombre, t.Area, t.Descripcion), " "))
		if _, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO tramites
			(id,nombre,area,descripcion,requisitos,costo,plazo,donde,online,servicio_turno,campos,palabras)
			VALUES(?,?,?,?,?,?,?,?,?,?,?,?)`, t.ID, t.Nombre, t.Area, t.Descripcion, string(req), t.Costo, t.Plazo,
			t.Donde, t.Online, t.ServicioTurno, string(campos), sinAcentos(pal)); err != nil {
			return err
		}
	}
	for _, c := range sem.Categorias {
		if _, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO categorias_reclamo(id,nombre,area) VALUES(?,?,?)`, c.ID, c.Nombre, c.Area); err != nil {
			return err
		}
	}
	for _, c := range sem.Cuadrillas {
		if _, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO cuadrillas(id,nombre,area) VALUES(?,?,?)`, c.ID, c.Nombre, c.Area); err != nil {
			return err
		}
	}
	for _, v := range sem.Servicios {
		dias, _ := json.Marshal(v.Dias)
		capac := v.Capacidad
		if capac < 1 {
			capac = 1
		}
		if _, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO servicios_turno
			(id,nombre,area,direccion,duracion_min,dias,hora_inicio,hora_fin,capacidad) VALUES(?,?,?,?,?,?,?,?,?)`,
			v.ID, v.Nombre, v.Area, v.Direccion, v.DuracionMin, string(dias), v.HoraInicio, v.HoraFin, capac); err != nil {
			return err
		}
	}
	for _, o := range sem.Obras {
		if _, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO obras(id,nombre,empresa,avance,presupuesto,inicio,fin_previsto,lat,lon)
			VALUES(?,?,?,?,?,?,?,?,?)`, o.ID, o.Nombre, o.Empresa, o.Avance, o.Presupuesto, o.Inicio, o.FinPrevisto, o.Lat, o.Lon); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// ---- perfil.Backend ----

var _ perfil.Backend = (*Store)(nil)

// Info del municipio.
func (s *Store) Info(context.Context) (perfil.Municipio, error) { return s.muni, nil }

// Capacidades: la plataforma ofrece todo.
func (s *Store) Capacidades() perfil.Capacidades {
	return perfil.Capacidades{Tramites: true, IniciarTramites: true, Expedientes: true, Reclamos: true, Turnos: true}
}

// BuscarTramites busca por palabras (todas deben aparecer), sin importar acentos.
func (s *Store) BuscarTramites(ctx context.Context, texto string) ([]perfil.TramiteResumen, error) {
	q := `SELECT id,nombre,area,online FROM tramites`
	var args []any
	var conds []string
	for _, p := range strings.Fields(sinAcentos(strings.ToLower(texto))) {
		if len(p) < 3 { // descarta "de", "la", etc.
			continue
		}
		conds = append(conds, "palabras LIKE ?")
		args = append(args, "%"+strings.TrimSuffix(p, "s")+"%")
	}
	if len(conds) > 0 {
		q += " WHERE " + strings.Join(conds, " AND ")
	}
	q += " ORDER BY nombre"
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []perfil.TramiteResumen
	for rows.Next() {
		var t perfil.TramiteResumen
		if err := rows.Scan(&t.ID, &t.Nombre, &t.Area, &t.Online); err != nil {
			return nil, err
		}
		t.Organismo = s.muni.ID
		out = append(out, t)
	}
	return out, rows.Err()
}

// VerTramite devuelve la ficha.
func (s *Store) VerTramite(ctx context.Context, id string) (perfil.Tramite, error) {
	var t perfil.Tramite
	var req, campos string
	var serv sql.NullString
	err := s.db.QueryRowContext(ctx, `SELECT id,nombre,area,descripcion,requisitos,costo,plazo,donde,online,servicio_turno,campos
		FROM tramites WHERE id=?`, id).Scan(&t.ID, &t.Nombre, &t.Area, &t.Descripcion, &req, &t.Costo, &t.Plazo, &t.Donde, &t.Online, &serv, &campos)
	if errors.Is(err, sql.ErrNoRows) {
		return t, fmt.Errorf("trámite %q: %w", id, perfil.ErrNoEncontrado)
	}
	if err != nil {
		return t, err
	}
	t.ServicioTurno = serv.String
	_ = json.Unmarshal([]byte(req), &t.Requisitos)
	_ = json.Unmarshal([]byte(campos), &t.Campos)
	return t, nil
}

// IniciarTramite abre un expediente.
func (s *Store) IniciarTramite(ctx context.Context, in perfil.NuevoTramite) (perfil.Expediente, error) {
	t, err := s.VerTramite(ctx, in.TramiteID)
	if err != nil {
		return perfil.Expediente{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return perfil.Expediente{}, err
	}
	defer tx.Rollback()
	num, err := s.siguiente(ctx, tx, "EXP")
	if err != nil {
		return perfil.Expediente{}, err
	}
	ahora := s.ahora().Format(time.RFC3339)
	datos, _ := json.Marshal(in.Datos)
	area := siVacio(t.Area, "Mesa de entradas")
	if _, err := tx.ExecContext(ctx, `INSERT INTO expedientes(numero,tramite_id,titular,dni,email,telefono,datos,estado,area_actual,creado)
		VALUES(?,?,?,?,?,?,?,?,?,?)`, num, t.ID, in.Vecino.Nombre, in.Vecino.DNI, in.Vecino.Email, in.Vecino.Telefono, string(datos), "iniciado", area, ahora); err != nil {
		return perfil.Expediente{}, err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO movimientos_expediente(numero,fecha,oficina,detalle) VALUES(?,?,?,?)`,
		num, ahora, "Mesa de entradas digital", "Trámite iniciado por el vecino por canal digital"); err != nil {
		return perfil.Expediente{}, err
	}
	if err := tx.Commit(); err != nil {
		return perfil.Expediente{}, err
	}
	return s.ConsultarExpediente(ctx, num, in.Vecino.DNI)
}

// ConsultarExpediente exige que el DNI coincida con el del titular.
func (s *Store) ConsultarExpediente(ctx context.Context, numero, dni string) (perfil.Expediente, error) {
	var e perfil.Expediente
	err := s.db.QueryRowContext(ctx, `SELECT e.numero, t.nombre, e.titular, e.estado, e.area_actual, e.creado
		FROM expedientes e JOIN tramites t ON t.id=e.tramite_id WHERE e.numero=? AND e.dni=?`, numero, dni).
		Scan(&e.Numero, &e.Tramite, &e.Titular, &e.Estado, &e.AreaActual, &e.Creado)
	if errors.Is(err, sql.ErrNoRows) {
		return e, perfil.ErrNoEncontrado
	}
	if err != nil {
		return e, err
	}
	e.Movimientos, err = s.movimientos(ctx, `SELECT fecha,oficina,detalle FROM movimientos_expediente WHERE numero=? ORDER BY id`, numero)
	return e, err
}

// CategoriasReclamo lista las categorías.
func (s *Store) CategoriasReclamo(ctx context.Context) ([]perfil.Categoria, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id,nombre,area FROM categorias_reclamo ORDER BY nombre`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []perfil.Categoria
	for rows.Next() {
		var c perfil.Categoria
		if err := rows.Scan(&c.ID, &c.Nombre, &c.Area); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// CrearReclamo carga un reclamo y lo asigna al área de su categoría.
func (s *Store) CrearReclamo(ctx context.Context, in perfil.NuevoReclamo) (perfil.Reclamo, error) {
	var area string
	if err := s.db.QueryRowContext(ctx, `SELECT area FROM categorias_reclamo WHERE id=?`, in.Categoria).Scan(&area); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return perfil.Reclamo{}, fmt.Errorf("la categoría %q no existe; usá listar_categorias_reclamo", in.Categoria)
		}
		return perfil.Reclamo{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return perfil.Reclamo{}, err
	}
	defer tx.Rollback()
	num, err := s.siguiente(ctx, tx, "REC")
	if err != nil {
		return perfil.Reclamo{}, err
	}
	ahora := s.ahora().Format(time.RFC3339)
	if _, err := tx.ExecContext(ctx, `INSERT INTO reclamos(numero,categoria_id,descripcion,direccion,lat,lon,estado,area,nombre,dni,email,telefono,creado)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)`, num, in.Categoria, in.Descripcion, in.Direccion, in.Lat, in.Lon, ReclamoRecibido, area,
		in.Vecino.Nombre, in.Vecino.DNI, in.Vecino.Email, in.Vecino.Telefono, ahora); err != nil {
		return perfil.Reclamo{}, err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO historial_reclamo(numero,fecha,oficina,detalle) VALUES(?,?,?,?)`,
		num, ahora, area, "Reclamo recibido por canal digital"); err != nil {
		return perfil.Reclamo{}, err
	}
	if err := tx.Commit(); err != nil {
		return perfil.Reclamo{}, err
	}
	return s.ConsultarReclamo(ctx, num)
}

// ConsultarReclamo devuelve estado e historial (sin datos personales).
func (s *Store) ConsultarReclamo(ctx context.Context, numero string) (perfil.Reclamo, error) {
	var r perfil.Reclamo
	var lat, lon sql.NullFloat64
	err := s.db.QueryRowContext(ctx, `SELECT r.numero, c.nombre, r.descripcion, r.direccion, r.lat, r.lon, r.estado, r.area, r.creado
		FROM reclamos r JOIN categorias_reclamo c ON c.id=r.categoria_id WHERE r.numero=?`, numero).
		Scan(&r.Numero, &r.Categoria, &r.Descripcion, &r.Direccion, &lat, &lon, &r.Estado, &r.Area, &r.Creado)
	if errors.Is(err, sql.ErrNoRows) {
		return r, perfil.ErrNoEncontrado
	}
	if err != nil {
		return r, err
	}
	r.Lat, r.Lon = lat.Float64, lon.Float64
	r.Historial, err = s.movimientos(ctx, `SELECT fecha,oficina,detalle FROM historial_reclamo WHERE numero=? ORDER BY id`, numero)
	return r, err
}

func (s *Store) movimientos(ctx context.Context, q, numero string) ([]perfil.Movimiento, error) {
	rows, err := s.db.QueryContext(ctx, q, numero)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []perfil.Movimiento
	for rows.Next() {
		var m perfil.Movimiento
		var of sql.NullString
		if err := rows.Scan(&m.Fecha, &of, &m.Detalle); err != nil {
			return nil, err
		}
		m.Oficina = of.String
		out = append(out, m)
	}
	return out, rows.Err()
}

// ServiciosTurnos lista las agendas.
func (s *Store) ServiciosTurnos(ctx context.Context) ([]perfil.ServicioTurno, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id,nombre,area,direccion,duracion_min FROM servicios_turno ORDER BY nombre`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []perfil.ServicioTurno
	for rows.Next() {
		var v perfil.ServicioTurno
		if err := rows.Scan(&v.ID, &v.Nombre, &v.Area, &v.Direccion, &v.DuracionMin); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

type agenda struct {
	perfil.ServicioTurno
	dias           map[time.Weekday]bool
	desdeH, hastaH time.Duration
	capacidad      int
}

func (s *Store) agenda(ctx context.Context, id string) (agenda, error) {
	var a agenda
	var dias, hi, hf string
	err := s.db.QueryRowContext(ctx, `SELECT id,nombre,area,direccion,duracion_min,dias,hora_inicio,hora_fin,capacidad
		FROM servicios_turno WHERE id=?`, id).Scan(&a.ID, &a.Nombre, &a.Area, &a.Direccion, &a.DuracionMin, &dias, &hi, &hf, &a.capacidad)
	if errors.Is(err, sql.ErrNoRows) {
		return a, fmt.Errorf("el servicio %q no existe; usá listar_servicios_turnos", id)
	}
	if err != nil {
		return a, err
	}
	var ds []int
	_ = json.Unmarshal([]byte(dias), &ds)
	a.dias = map[time.Weekday]bool{}
	for _, d := range ds {
		a.dias[time.Weekday(d%7)] = true
	}
	a.desdeH, err = hora(hi)
	if err != nil {
		return a, err
	}
	a.hastaH, err = hora(hf)
	return a, err
}

func hora(s string) (time.Duration, error) {
	t, err := time.Parse("15:04", s)
	if err != nil {
		return 0, fmt.Errorf("hora inválida %q", s)
	}
	return time.Duration(t.Hour())*time.Hour + time.Duration(t.Minute())*time.Minute, nil
}

const formatoCupo = "2006-01-02T15:04"

// TurnosDisponibles calcula los cupos libres a partir de la agenda y las reservas.
func (s *Store) TurnosDisponibles(ctx context.Context, servicioID, desde, hasta string) ([]perfil.Cupo, error) {
	a, err := s.agenda(ctx, servicioID)
	if err != nil {
		return nil, err
	}
	ahora := s.ahora()
	d0 := time.Date(ahora.Year(), ahora.Month(), ahora.Day(), 0, 0, 0, 0, s.loc)
	if desde != "" {
		if d0, err = time.ParseInLocation("2006-01-02", desde, s.loc); err != nil {
			return nil, errors.New("desde tiene que ser AAAA-MM-DD")
		}
	}
	d1 := d0.AddDate(0, 0, 14)
	if hasta != "" {
		if d1, err = time.ParseInLocation("2006-01-02", hasta, s.loc); err != nil {
			return nil, errors.New("hasta tiene que ser AAAA-MM-DD")
		}
		d1 = d1.AddDate(0, 0, 1)
	}
	if d1.Sub(d0) > 62*24*time.Hour {
		return nil, errors.New("el rango puede ser de hasta dos meses")
	}
	ocupados, err := s.ocupados(ctx, servicioID, d0, d1)
	if err != nil {
		return nil, err
	}
	paso := time.Duration(a.DuracionMin) * time.Minute
	var out []perfil.Cupo
	for dia := d0; dia.Before(d1); dia = dia.AddDate(0, 0, 1) {
		if !a.dias[dia.Weekday()] {
			continue
		}
		for t := dia.Add(a.desdeH); t.Add(paso).Compare(dia.Add(a.hastaH)) <= 0; t = t.Add(paso) {
			if !t.After(ahora) {
				continue
			}
			k := t.Format(formatoCupo)
			if libres := a.capacidad - ocupados[k]; libres > 0 {
				out = append(out, perfil.Cupo{ServicioID: a.ID, Inicio: k, Libres: libres})
			}
		}
	}
	return out, nil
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

// ReservarTurno valida el cupo y lo reserva (sin sobreventa: serializado).
func (s *Store) ReservarTurno(ctx context.Context, in perfil.NuevaReserva) (perfil.Turno, error) {
	a, err := s.agenda(ctx, in.ServicioID)
	if err != nil {
		return perfil.Turno{}, err
	}
	t, err := time.ParseInLocation(formatoCupo, in.Inicio, s.loc)
	if err != nil {
		return perfil.Turno{}, errors.New("inicio tiene que ser AAAA-MM-DDTHH:MM, como lo devuelve turnos_disponibles")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	cupos, err := s.TurnosDisponibles(ctx, a.ID, t.Format("2006-01-02"), t.Format("2006-01-02"))
	if err != nil {
		return perfil.Turno{}, err
	}
	ok := false
	for _, c := range cupos {
		if c.Inicio == in.Inicio {
			ok = true
		}
	}
	if !ok {
		return perfil.Turno{}, errors.New("ese horario no está disponible; pedí turnos_disponibles de nuevo")
	}
	var ya int
	_ = s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM turnos WHERE servicio_id=? AND dni=? AND estado='reservado' AND inicio >= ?`,
		a.ID, in.Vecino.DNI, s.ahora().Format(formatoCupo)).Scan(&ya)
	if ya > 0 {
		return perfil.Turno{}, errors.New("ese DNI ya tiene un turno pendiente en este servicio; cancelalo antes de sacar otro")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return perfil.Turno{}, err
	}
	defer tx.Rollback()
	cod, err := s.siguiente(ctx, tx, "TUR")
	if err != nil {
		return perfil.Turno{}, err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO turnos(codigo,servicio_id,inicio,nombre,dni,email,telefono,estado,creado) VALUES(?,?,?,?,?,?,?,?,?)`,
		cod, a.ID, in.Inicio, in.Vecino.Nombre, in.Vecino.DNI, in.Vecino.Email, in.Vecino.Telefono, "reservado", s.ahora().Format(time.RFC3339)); err != nil {
		return perfil.Turno{}, err
	}
	if err := tx.Commit(); err != nil {
		return perfil.Turno{}, err
	}
	return perfil.Turno{Codigo: cod, ServicioID: a.ID, Servicio: a.Nombre, Inicio: in.Inicio, Nombre: in.Vecino.Nombre, Estado: "reservado", Direccion: a.Direccion}, nil
}

// CancelarTurno cancela si el DNI coincide.
func (s *Store) CancelarTurno(ctx context.Context, codigo, dni string) (perfil.Turno, error) {
	var t perfil.Turno
	err := s.db.QueryRowContext(ctx, `SELECT t.codigo, t.servicio_id, v.nombre, t.inicio, t.nombre, t.estado, v.direccion
		FROM turnos t JOIN servicios_turno v ON v.id=t.servicio_id WHERE t.codigo=? AND t.dni=?`, codigo, dni).
		Scan(&t.Codigo, &t.ServicioID, &t.Servicio, &t.Inicio, &t.Nombre, &t.Estado, &t.Direccion)
	if errors.Is(err, sql.ErrNoRows) {
		return t, perfil.ErrNoEncontrado
	}
	if err != nil {
		return t, err
	}
	if t.Estado != "reservado" {
		return t, fmt.Errorf("el turno ya está %s", t.Estado)
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE turnos SET estado='cancelado' WHERE codigo=?`, codigo); err != nil {
		return t, err
	}
	t.Estado = "cancelado"
	return t, nil
}

// ---- utilidades ----

func nn(l []string) []string {
	if l == nil {
		return []string{}
	}
	return l
}

func nnc(l []perfil.Campo) []perfil.Campo {
	if l == nil {
		return []perfil.Campo{}
	}
	return l
}

func siVacio(s, def string) string {
	if strings.TrimSpace(s) == "" {
		return def
	}
	return s
}

var acentos = strings.NewReplacer("á", "a", "é", "e", "í", "i", "ó", "o", "ú", "u", "ü", "u", "ñ", "n")

func sinAcentos(s string) string { return acentos.Replace(s) }
