// Package plataforma es la plataforma municipal open source: catálogo de
// trámites, expedientes, reclamos con órdenes de trabajo y turnos, guardados
// en SQLite. Implementa perfil.Backend (y sus extensiones opcionales) para
// exponerse por MCP, y sirve además una API REST y un panel de gestión.
//
// Reglas de concurrencia: toda escritura corre en una transacción inmediata
// (BEGIN IMMEDIATE) con busy_timeout, así dos procesos sobre el mismo archivo
// se turnan en lugar de pisarse, y las verificaciones (cupo libre, estado de
// una orden) se hacen dentro de la misma transacción que escribe.
package plataforma

import (
	"context"
	"database/sql"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	_ "time/tzdata"

	_ "modernc.org/sqlite"

	"openmuni/internal/dominio"
	"openmuni/internal/perfil"
)

// ZonaPorDefecto es la zona horaria de los municipios argentinos.
const ZonaPorDefecto = "America/Argentina/Buenos_Aires"

// Estados de reclamos.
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
	ReclamoEnCurso:  {ReclamoResuelto, ReclamoRechazado},
}

// Prefijos de los números públicos.
const (
	prefijoReclamo    = "REC"
	prefijoExpediente = "EXP"
	prefijoTurno      = "TUR"
)

// Store guarda todo lo de un municipio.
type Store struct {
	db   *sql.DB
	muni perfil.Municipio
	loc  *time.Location
	now  atomic.Pointer[func() time.Time]
	// mu serializa las escrituras de este proceso; entre procesos las
	// serializa SQLite con BEGIN IMMEDIATE y busy_timeout.
	mu sync.Mutex
	// ultimaPurga evita limpiar las tablas auxiliares en cada escritura.
	ultimaPurga atomic.Int64
	// mod: pasarela de pago, URL pública y clave de certificados de los
	// módulos de rentas, faltas y habilitaciones (modulos.go).
	mod estadoModulos
}

//go:embed migraciones/*.sql
var archivosMigracion embed.FS

//go:embed feriados_nacionales.json
var feriadosNacionalesJSON []byte

// migracion es un script de migraciones/: NNNN_nombre.sql.
type migracion struct {
	numero int
	nombre string
	sql    string
}

// migraciones devuelve los scripts ordenados por número. Los números
// pueden tener huecos (cada frente de trabajo reserva el suyo): se aplica
// cada script que falte, aunque llegue después de uno de número mayor.
func migraciones() ([]migracion, error) {
	nombres, err := fs.Glob(archivosMigracion, "migraciones/*.sql")
	if err != nil {
		return nil, err
	}
	out := make([]migracion, 0, len(nombres))
	vistos := map[int]string{}
	for _, n := range nombres {
		base := path.Base(n)
		pre, _, ok := strings.Cut(base, "_")
		num, err := strconv.Atoi(pre)
		if !ok || err != nil || num <= 0 {
			return nil, fmt.Errorf("migración %q: el nombre tiene que empezar con un número y '_'", base)
		}
		if otro, dup := vistos[num]; dup {
			return nil, fmt.Errorf("migraciones %q y %q tienen el mismo número", otro, base)
		}
		vistos[num] = base
		b, err := archivosMigracion.ReadFile(n)
		if err != nil {
			return nil, err
		}
		out = append(out, migracion{numero: num, nombre: base, sql: string(b)})
	}
	slices.SortFunc(out, func(a, b migracion) int { return a.numero - b.numero })
	return out, nil
}

// VersionEsquema es la versión de base que deja Abrir: el número de la
// última migración conocida (PRAGMA user_version).
func VersionEsquema() int {
	m, _ := migraciones()
	if len(m) == 0 {
		return 0
	}
	return m[len(m)-1].numero
}

// busyTimeoutMS es cuánto espera una conexión a que otra suelte la base.
const busyTimeoutMS = 10000

// Abrir abre (o crea) la base del municipio y la lleva a la última versión
// del esquema. ruta ":memory:" sirve para pruebas. zona vacía usa
// ZonaPorDefecto.
func Abrir(ruta string, muni perfil.Municipio, zona string) (*Store, error) {
	if zona == "" {
		zona = ZonaPorDefecto
	}
	loc, err := time.LoadLocation(zona)
	if err != nil {
		return nil, fmt.Errorf("zona horaria %q: %w", zona, err)
	}
	params := fmt.Sprintf("_pragma=busy_timeout(%d)&_pragma=foreign_keys(1)&_txlock=immediate", busyTimeoutMS)
	var dsn string
	memoria := ruta == ":memory:"
	switch {
	case memoria:
		// Una base en memoria compartida por las conexiones del pool.
		dsn = fmt.Sprintf("file:openmuni-mem-%d?mode=memory&cache=shared&%s", time.Now().UnixNano(), params)
	case strings.ContainsAny(ruta, "?#"):
		return nil, fmt.Errorf("la ruta de la base no puede tener '?' ni '#': %q", ruta)
	default:
		dsn = "file:" + strings.TrimPrefix(ruta, "file:") + "?" + params +
			"&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)"
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	if memoria {
		// La caché compartida bloquea por tabla y no respeta busy_timeout:
		// en memoria alcanza con una conexión.
		db.SetMaxOpenConns(1)
	} else {
		// WAL: varios lectores y un escritor a la vez.
		db.SetMaxOpenConns(8)
		db.SetMaxIdleConns(4)
	}
	s := &Store{db: db, muni: muni, loc: loc}
	ahora := time.Now
	s.now.Store(&ahora)
	if err := s.migrar(context.Background()); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

// migrar aplica, cada una en su transacción, las migraciones que falten. La
// versión sale del número del archivo (0003_rentas.sql es la 3), no de su
// posición: cada frente de trabajo reserva su número y el runner aplica las
// que falten aunque haya huecos o una de número menor llegue después. Las
// aplicadas se anotan en migraciones_aplicadas; user_version queda en la más
// alta, para que un binario viejo no abra una base más nueva. Una base
// anterior a esa tabla tiene aplicadas las de número 1..user_version (el
// runner viejo contaba scripts, sin huecos).
func (s *Store) migrar(ctx context.Context) error {
	ms, err := migraciones()
	if err != nil {
		return err
	}
	return s.aplicarMigraciones(ctx, ms)
}

// aplicarMigraciones aplica, en orden, las de ms que no estén anotadas.
func (s *Store) aplicarMigraciones(ctx context.Context, ms []migracion) error {
	ultima := 0
	if len(ms) > 0 {
		ultima = ms[len(ms)-1].numero
	}
	err := s.escribir(ctx, func(tx *sql.Tx) error {
		var actual int
		if err := tx.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&actual); err != nil {
			return err
		}
		if actual > ultima {
			return fmt.Errorf("la base está en la versión %d y este programa conoce hasta la %d: actualizá OpenMuni", actual, ultima)
		}
		var hay int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_master WHERE type='table' AND name='migraciones_aplicadas'`).Scan(&hay); err != nil {
			return err
		}
		if hay > 0 {
			return verificarConocidas(ctx, tx, ms)
		}
		if _, err := tx.ExecContext(ctx, `CREATE TABLE migraciones_aplicadas (numero INTEGER PRIMARY KEY, nombre TEXT NOT NULL, aplicada TEXT NOT NULL)`); err != nil {
			return err
		}
		for _, m := range ms {
			if m.numero <= actual {
				if _, err := tx.ExecContext(ctx, `INSERT INTO migraciones_aplicadas VALUES (?,?,?)`, m.numero, m.nombre, "previa"); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	for _, m := range ms {
		err := s.escribir(ctx, func(tx *sql.Tx) error {
			var ya int
			if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM migraciones_aplicadas WHERE numero = ?`, m.numero).Scan(&ya); err != nil {
				return err
			}
			if ya > 0 {
				return nil
			}
			if _, err := tx.ExecContext(ctx, m.sql); err != nil {
				return fmt.Errorf("migración %s: %w", m.nombre, err)
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO migraciones_aplicadas VALUES (?,?,?)`, m.numero, m.nombre, time.Now().UTC().Format(time.RFC3339)); err != nil {
				return err
			}
			var actual int
			if err := tx.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&actual); err != nil {
				return err
			}
			if m.numero > actual {
				_, err := tx.ExecContext(ctx, fmt.Sprintf(`PRAGMA user_version = %d`, m.numero))
				return err
			}
			return nil
		})
		if err != nil {
			return err
		}
	}
	return nil
}

// verificarConocidas falla si la base tiene anotada una migración que este
// programa no trae (la aplicó un binario más nuevo o de otra rama): seguir
// podría dejar el esquema a medias.
func verificarConocidas(ctx context.Context, tx *sql.Tx, ms []migracion) error {
	conocidas := map[int]bool{}
	for _, m := range ms {
		conocidas[m.numero] = true
	}
	rows, err := tx.QueryContext(ctx, `SELECT numero FROM migraciones_aplicadas ORDER BY numero`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var n int
		if err := rows.Scan(&n); err != nil {
			return err
		}
		if !conocidas[n] {
			return fmt.Errorf("la base tiene la migración %d, que este programa no conoce: actualizá OpenMuni", n)
		}
	}
	return rows.Err()
}

// Cerrar cierra la base.
func (s *Store) Cerrar() error { return s.db.Close() }

// FijarReloj permite fijar la hora en pruebas.
func (s *Store) FijarReloj(f func() time.Time) { s.now.Store(&f) }

func (s *Store) ahora() time.Time { return (*s.now.Load())().In(s.loc) }

// Municipio devuelve los datos del organismo.
// Ahora es la hora del organismo según el reloj del Store (perfil.ConReloj).
func (s *Store) Ahora() time.Time { return s.ahora() }

func (s *Store) Municipio() perfil.Municipio { return s.muni }

// ---- Transacciones ----

// consultor es lo común a *sql.DB y *sql.Tx.
type consultor interface {
	ExecContext(ctx context.Context, q string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, q string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, q string, args ...any) *sql.Row
}

// escribir corre f en una transacción inmediata. Dentro de f solo se usa tx:
// con una base en memoria hay una sola conexión.
func (s *Store) escribir(ctx context.Context, f func(tx *sql.Tx) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// Una escritura de gestión auditada (auditoria.go) corre su permiso, su
	// resumen y su fila de auditoría en esta misma transacción, una sola vez.
	if op := operacionDe(ctx); op != nil && !op.usada {
		if err := s.correrOperacion(ctx, tx, op, f); err != nil {
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
		op.usada = true
		return nil
	}
	if err := f(tx); err != nil {
		return err
	}
	return tx.Commit()
}

// purgar borra, como mucho una vez por minuto, lo vencido de las tablas
// auxiliares: idempotencia (24 h), confirmaciones e intentos fallidos.
func (s *Store) purgar(ctx context.Context, tx *sql.Tx) error {
	ahora := s.ahora()
	ult := s.ultimaPurga.Load()
	if ahora.Unix()-ult < 60 && ahora.Unix() >= ult {
		return nil
	}
	s.ultimaPurga.Store(ahora.Unix())
	for _, q := range []struct {
		sql   string
		corte time.Time
	}{
		{`DELETE FROM idempotencia WHERE creado < ?`, ahora.Add(-vigenciaIdempotencia)},
		{`DELETE FROM confirmaciones_usadas WHERE vence < ?`, ahora},
		{`DELETE FROM intentos_fallidos WHERE momento < ?`, ahora.Add(-perfil.VentanaIntentos)},
	} {
		if _, err := tx.ExecContext(ctx, q.sql, q.corte.UTC().Format(time.RFC3339)); err != nil {
			return err
		}
	}
	return nil
}

// numeroLibre genera un número público que no esté usado en la tabla.
func numeroLibre(ctx context.Context, tx *sql.Tx, prefijo, tabla, columna string) (string, error) {
	for range 10 {
		n := dominio.NuevoNumero(prefijo)
		var x int
		err := tx.QueryRowContext(ctx, `SELECT 1 FROM `+tabla+` WHERE `+columna+`=?`, n).Scan(&x)
		if errors.Is(err, sql.ErrNoRows) {
			return n, nil
		}
		if err != nil {
			return "", err
		}
	}
	return "", errors.New("no se pudo generar un número libre")
}

// canonico lleva un número dictado por el vecino a la forma guardada. Acepta
// el formato nuevo (con control) y el de la versión 0.1 (REC-2026-000001).
func canonico(prefijo, v string) (string, bool) {
	if n, ok := dominio.NormalizarNumero(prefijo, v); ok {
		return n, true
	}
	v = strings.ToUpper(strings.TrimSpace(v))
	if _, err := dominio.ID("numero", v, ""); err != nil || !strings.HasPrefix(v, prefijo+"-") {
		return "", false
	}
	return v, true
}

func (s *Store) marcaTiempo() string { return s.ahora().Format(time.RFC3339) }

// ---- Semillas ----

// Semilla es el contenido inicial de un municipio (archivo JSON).
type Semilla struct {
	Municipio  perfil.Municipio   `json:"municipio"`
	Tramites   []TramiteSemilla   `json:"tramites"`
	Categorias []perfil.Categoria `json:"categorias_reclamo"`
	Cuadrillas []Cuadrilla        `json:"cuadrillas"`
	Servicios  []ServicioSemilla  `json:"servicios_turno"`
	Obras      []Obra             `json:"obras"`
	// Feriados son los asuetos y feriados locales (los nacionales vienen
	// incluidos en la plataforma).
	Feriados []Feriado `json:"feriados"`
	// SemillaServicios: oficinas, farmacias, recolección, avisos y
	// mascotas (servicios al vecino).
	SemillaServicios
	// Módulos opcionales (modulos.go): sin su sección, el organismo no los
	// ofrece.
	Rentas         *SemillaRentas         `json:"rentas,omitempty"`
	Faltas         *SemillaFaltas         `json:"faltas,omitempty"`
	Habilitaciones *SemillaHabilitaciones `json:"habilitaciones,omitempty"`
}

// TramiteSemilla agrega palabras clave para la búsqueda.
type TramiteSemilla struct {
	perfil.Tramite
	Palabras []string `json:"palabras"`
	// PlazoDias es el plazo de resolución en días hábiles.
	PlazoDias int `json:"plazo_dias,omitempty"`
}

// ServicioSemilla define una agenda.
type ServicioSemilla struct {
	perfil.ServicioTurno
	Dias       []int  `json:"dias"` // 1=lunes ... 7=domingo
	HoraInicio string `json:"hora_inicio"`
	HoraFin    string `json:"hora_fin"`
	Capacidad  int    `json:"capacidad"`
	// Castracion marca la agenda de castraciones (se vincula con mascotas).
	Castracion bool `json:"castracion,omitempty"`
}

// Cuadrilla de trabajo.
type Cuadrilla struct {
	ID     string `json:"id"`
	Nombre string `json:"nombre"`
	Area   string `json:"area"`
}

// Obra pública (módulo de obras / gobierno abierto).
type Obra struct {
	ID          string   `json:"id"`
	Nombre      string   `json:"nombre"`
	Empresa     string   `json:"empresa,omitempty"`
	Avance      int      `json:"avance"`
	Presupuesto float64  `json:"presupuesto,omitempty"`
	Inicio      string   `json:"inicio,omitempty"`
	FinPrevisto string   `json:"fin_previsto,omitempty"`
	Lat         *float64 `json:"lat,omitempty"`
	Lon         *float64 `json:"lon,omitempty"`
}

// Feriado o asueto: ese día no se dan turnos.
type Feriado struct {
	Fecha  string `json:"fecha"` // AAAA-MM-DD
	Nombre string `json:"nombre"`
	Tipo   string `json:"tipo,omitempty"` // nacional, puente, no_laborable, local
}

// FeriadosNacionales devuelve el calendario nacional que trae la plataforma.
func FeriadosNacionales() ([]Feriado, error) {
	var f struct {
		Feriados []Feriado `json:"feriados"`
	}
	if err := json.Unmarshal(feriadosNacionalesJSON, &f); err != nil {
		return nil, err
	}
	return f.Feriados, nil
}

// LeerSemilla lee un archivo JSON de semilla.
func LeerSemilla(ruta string) (Semilla, error) {
	var sem Semilla
	b, err := os.ReadFile(ruta)
	if err != nil {
		return sem, err
	}
	if err := json.Unmarshal(b, &sem); err != nil {
		return sem, fmt.Errorf("%s: %w", ruta, err)
	}
	return sem, sem.Validar()
}

// Validar controla que la semilla sea coherente antes de cargarla.
func (sem Semilla) Validar() error {
	ids := map[string]bool{}
	for _, t := range sem.Tramites {
		if _, err := dominio.ID("tramite.id", t.ID, ""); err != nil || t.Nombre == "" || ids["t:"+t.ID] {
			return fmt.Errorf("semilla: trámite %q inválido o repetido", t.ID)
		}
		ids["t:"+t.ID] = true
	}
	for _, c := range sem.Categorias {
		if _, err := dominio.ID("categoria.id", c.ID, ""); err != nil || c.Nombre == "" || ids["c:"+c.ID] {
			return fmt.Errorf("semilla: categoría %q inválida o repetida", c.ID)
		}
		ids["c:"+c.ID] = true
	}
	for _, v := range sem.Servicios {
		if _, err := dominio.ID("servicio.id", v.ID, ""); err != nil || v.DuracionMin <= 0 {
			return fmt.Errorf("semilla: servicio %q inválido", v.ID)
		}
		a, b := minutos(v.HoraInicio), minutos(v.HoraFin)
		if a < 0 || b < 0 || b <= a {
			return fmt.Errorf("semilla: servicio %q con horario inválido", v.ID)
		}
	}
	for _, f := range sem.Feriados {
		if _, err := time.Parse(time.DateOnly, f.Fecha); err != nil {
			return fmt.Errorf("semilla: feriado con fecha inválida %q", f.Fecha)
		}
	}
	if err := sem.SemillaServicios.validar(); err != nil {
		return err
	}
	return sem.validarModulos()
}

// Cargar inserta lo que falta de la semilla, sin pisar lo que ya está en la
// base (un empleado pudo haber corregido un trámite o una agenda). Es
// idempotente y se puede correr con datos vivos.
func (s *Store) Cargar(ctx context.Context, sem Semilla) error {
	if err := sem.Validar(); err != nil {
		return err
	}
	nac, err := FeriadosNacionales()
	if err != nil {
		return err
	}
	return s.escribir(ctx, func(tx *sql.Tx) error {
		for _, t := range sem.Tramites {
			req, _ := json.Marshal(nn(t.Requisitos))
			campos, _ := json.Marshal(nn(t.Campos))
			pal, _ := json.Marshal(nn(t.Palabras))
			if _, err := tx.ExecContext(ctx, `INSERT INTO tramites
				(id,nombre,area,descripcion,requisitos,costo,plazo,donde,online,servicio_turno,campos,palabras)
				VALUES(?,?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT(id) DO NOTHING`, t.ID, t.Nombre, t.Area, t.Descripcion, string(req),
				t.Costo, t.Plazo, t.Donde, t.Online, t.ServicioTurno, string(campos), string(pal)); err != nil {
				return err
			}
		}
		for _, c := range sem.Categorias {
			if _, err := tx.ExecContext(ctx, `INSERT INTO categorias_reclamo(id,nombre,area) VALUES(?,?,?) ON CONFLICT(id) DO NOTHING`,
				c.ID, c.Nombre, c.Area); err != nil {
				return err
			}
		}
		for _, c := range sem.Cuadrillas {
			if _, err := tx.ExecContext(ctx, `INSERT INTO cuadrillas(id,nombre,area) VALUES(?,?,?) ON CONFLICT(id) DO NOTHING`,
				c.ID, c.Nombre, c.Area); err != nil {
				return err
			}
		}
		for _, v := range sem.Servicios {
			dias, _ := json.Marshal(v.Dias)
			if _, err := tx.ExecContext(ctx, `INSERT INTO servicios_turno
				(id,nombre,area,direccion,duracion_min,dias,hora_inicio,hora_fin,capacidad) VALUES(?,?,?,?,?,?,?,?,?)
				ON CONFLICT(id) DO NOTHING`,
				v.ID, v.Nombre, v.Area, v.Direccion, v.DuracionMin, string(dias), v.HoraInicio, v.HoraFin, max(v.Capacidad, 1)); err != nil {
				return err
			}
		}
		for _, o := range sem.Obras {
			if _, err := tx.ExecContext(ctx, `INSERT INTO obras(id,nombre,empresa,avance,presupuesto,inicio,fin_previsto,lat,lon)
				VALUES(?,?,?,?,?,?,?,?,?) ON CONFLICT(id) DO NOTHING`, o.ID, o.Nombre, o.Empresa, o.Avance, o.Presupuesto,
				o.Inicio, o.FinPrevisto, o.Lat, o.Lon); err != nil {
				return err
			}
		}
		for _, l := range [][]Feriado{nac, sem.Feriados} {
			for _, f := range l {
				if _, err := tx.ExecContext(ctx, `INSERT INTO feriados(fecha,nombre,tipo) VALUES(?,?,?) ON CONFLICT(fecha) DO NOTHING`,
					f.Fecha, f.Nombre, siVacio(f.Tipo, "local")); err != nil {
					return err
				}
			}
		}
		if err := s.cargarServicios(ctx, tx, sem); err != nil {
			return err
		}
		return s.cargarModulos(ctx, tx, sem)
	})
}

// ---- perfil.Backend: datos del organismo ----

var (
	_ perfil.Backend                = (*Store)(nil)
	_ perfil.ConSeguimiento         = (*Store)(nil)
	_ perfil.Prevalidador           = (*Store)(nil)
	_ perfil.RegistroConfirmaciones = (*Store)(nil)
	_ perfil.LimitaIntentos         = (*Store)(nil)
	_ perfil.ConReloj               = (*Store)(nil)
)

// Info del municipio.
func (s *Store) Info(context.Context) (perfil.Municipio, error) {
	m := s.muni
	m.Funciones = s.Capacidades().Lista()
	return m, nil
}

// Capacidades: la plataforma ofrece todo.
func (s *Store) Capacidades() perfil.Capacidades {
	return perfil.Capacidades{Tramites: true, IniciarTramites: true, Expedientes: true, Reclamos: true, Turnos: true}
}

// Prevalidar chequea las reglas propias de la plataforma antes de que el
// vecino vea el resumen, para que nada falle después del "sí".
func (s *Store) Prevalidar(ctx context.Context, herramienta string, entrada any) error {
	switch herramienta {
	case perfil.HReservarTurno:
		in, ok := entrada.(perfil.NuevaReserva)
		if !ok {
			return nil
		}
		_, err := s.validarReserva(ctx, s.db, in)
		return err
	case perfil.HCrearReclamo:
		in, ok := entrada.(perfil.NuevoReclamo)
		if !ok {
			return nil
		}
		_, err := s.areaCategoria(ctx, s.db, in.Categoria)
		return err
	}
	return nil
}

// ---- utilidades ----

func nn[T any](l []T) []T {
	if l == nil {
		return []T{}
	}
	return l
}

func siVacio(s, def string) string {
	if strings.TrimSpace(s) == "" {
		return def
	}
	return s
}

// minutos pasa "HH:MM" a minutos desde la medianoche; -1 si es inválida.
func minutos(h string) int {
	t, err := time.Parse("15:04", h)
	if err != nil {
		return -1
	}
	return t.Hour()*60 + t.Minute()
}
