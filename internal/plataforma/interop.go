package plataforma

// Interoperabilidad (pasada 4): fachada Open311 GeoReport v2 sobre los
// reclamos, datos abiertos sin datos personales, calendario .ics de cada
// turno, descriptor público en /.well-known/openmuni.json y chequeo /listo.
//
// Regla de privacidad que atraviesa todo el archivo: lo que sale por acá es
// público (sin clave). Nunca nombre, DNI, email, teléfono, descripción libre
// ni fotos; la dirección se reduce a la cuadra y solo si la calle figura en
// el callejero del municipio (si no, puede ser una referencia personal:
// "frente a lo de Juan"); las coordenadas se redondean a ~100 m.

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base32"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"openmuni/internal/datosabiertos"
	"openmuni/internal/dominio"
	"openmuni/internal/open311"
	"openmuni/internal/perfil"
)

// CanalOpen311 es el canal de los reclamos que llegan por Open311.
const CanalOpen311 = "open311"

// Interop configura los servicios abiertos de la plataforma.
type Interop struct {
	// Open311 son las integraciones autorizadas a cargar reclamos por
	// POST /open311/v2/requests.json (nombre y api_key).
	Open311 []open311.Integracion
	// Contacto es el email institucional que se publica en Open311,
	// datos abiertos y el descriptor público.
	Contacto string
	// ClaveMetricas protege /metricas con "Authorization: Bearer ...".
	// Vacía: /metricas queda abierta (no tiene datos personales).
	ClaveMetricas string
}

// Versiones de los servicios de interoperabilidad.
const (
	versionOpen311     = "georeport-v2"
	versionDatos       = "1.0"
	versionCalendario  = "1.0"
	versionDescriptor  = "1"
	rutaICalTurno      = "/ical/turno/"
	decimalesPublicos  = 3 // ~100 m
	maxFilasDatos      = 50000
	duracionPorDefecto = 30 * time.Minute
)

var _ perfil.ConInteroperabilidad = (*Store)(nil)

// Interoperabilidad declara en el descriptor los servicios abiertos que
// sirve APICon.
func (s *Store) Interoperabilidad() []perfil.ServicioInterop {
	return []perfil.ServicioInterop{
		{Capacidad: perfil.CapOpen311, Version: versionOpen311, Ruta: open311.Prefijo + "/discovery.json"},
		{Capacidad: perfil.CapDatosAbiertos, Version: versionDatos, Ruta: datosabiertos.Prefijo},
		{Capacidad: perfil.CapCalendarioTurnos, Version: versionCalendario, Ruta: rutaICalTurno},
		{Capacidad: perfil.CapCalendarioRecoleccion, Version: versionCalendario, Ruta: "/ical/recoleccion"},
		{Capacidad: perfil.CapDescubrimiento, Version: versionDescriptor, Ruta: perfil.RutaDescubrimiento},
	}
}

// Listo dice si la plataforma puede atender: la base responde y tiene
// aplicadas todas las migraciones que trae este binario.
func (s *Store) Listo(ctx context.Context) error {
	if err := s.db.PingContext(ctx); err != nil {
		return fmt.Errorf("la base no responde: %w", err)
	}
	ms, err := migraciones()
	if err != nil {
		return err
	}
	var faltan []string
	for _, m := range ms {
		var n int
		if err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM migraciones_aplicadas WHERE numero=?`, m.numero).Scan(&n); err != nil {
			return err
		}
		if n == 0 {
			faltan = append(faltan, m.nombre)
		}
	}
	if len(faltan) > 0 {
		return fmt.Errorf("faltan migraciones: %s", strings.Join(faltan, ", "))
	}
	return nil
}

// rutasInterop monta Open311, datos abiertos, el calendario de turnos y el
// descriptor público.
func (a *api) rutasInterop(m *http.ServeMux, cfg Interop, lim *limitador, proxy bool) {
	s := a.s
	base := s.urlPublica()
	o311 := open311.Opciones{Integraciones: cfg.Open311, Contacto: cfg.Contacto, Zona: s.loc, Log: a.log,
		Ahora:      func() time.Time { return s.ahora() },
		ClavesInfo: "Pedí una api_key al municipio (" + siVacio(cfg.Contacto, "área de sistemas") + ")."}
	if base != "" {
		o311.URLBase = base + open311.Prefijo
	}
	m.Handle(open311.Prefijo+"/", conLimite(lim, proxy, open311.Handler(fuenteOpen311{s}, o311)))
	m.Handle(datosabiertos.Prefijo, conLimite(lim, proxy, datosabiertos.Handler(fuenteDatos{s: s, contacto: cfg.Contacto},
		datosabiertos.Opciones{URLBase: base, Ahora: func() time.Time { return s.ahora() }, Log: a.log})))
	m.Handle("GET "+rutaICalTurno+"{codigo}", conLimite(lim, proxy, http.HandlerFunc(a.manejarICalTurno)))
	m.HandleFunc("GET "+perfil.RutaDescubrimiento, func(w http.ResponseWriter, r *http.Request) {
		d, err := s.DescriptorPublico(r.Context(), baseDe(base, r), cfg.Contacto)
		if err != nil {
			a.responder(w, r, 0, nil, err)
			return
		}
		w.Header().Set("Cache-Control", "public, max-age=3600")
		w.Header().Set("Access-Control-Allow-Origin", "*")
		escribirJSON(w, http.StatusOK, d)
	})
}

// baseDe es la dirección pública configurada o, si no hay, la del pedido.
func baseDe(base string, r *http.Request) string {
	if base != "" {
		return base
	}
	esquema := "http"
	if r.TLS != nil {
		esquema = "https"
	}
	return esquema + "://" + r.Host
}

// DescriptorPublico arma el documento de /.well-known/openmuni.json.
func (s *Store) DescriptorPublico(ctx context.Context, base, contacto string) (perfil.DescriptorPublico, error) {
	i, err := s.Info(ctx)
	if err != nil {
		return perfil.DescriptorPublico{}, err
	}
	locs, err := s.localidades(ctx)
	if err != nil {
		return perfil.DescriptorPublico{}, err
	}
	return perfil.DescriptorPublico{
		Formato: perfil.FormatoDescubrimiento, ID: i.ID, Nombre: i.Nombre, Nivel: "municipal", Provincia: i.Provincia,
		CodigoINDEC: i.CodigoINDEC, Localidades: locs, MCP: strings.TrimRight(base, "/") + "/mcp", Sitio: i.Sitio,
		Perfil:      perfil.DescriptorDe(s),
		Contacto:    perfil.ContactoOrganismo{Email: contacto, Telefono: i.Telefono},
		Actualizado: s.ahora().Format(time.DateOnly),
	}, nil
}

// localidades junta las localidades que aparecen en oficinas y zonas.
func (s *Store) localidades(ctx context.Context) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT localidad FROM oficinas WHERE localidad<>'' UNION SELECT localidad FROM zonas_recoleccion WHERE localidad<>'' ORDER BY 1`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var l string
		if err := rows.Scan(&l); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

// ---- Ubicación anonimizada ----

// ubicacionPublica reduce una dirección a cuadra, barrio y zona. La cuadra
// sale solo si la calle está en el callejero de recolección y hay altura.
func ubicacionPublica(zs []zonaRecoleccion, direccion string) (cuadraPub, barrio, zona string) {
	calle, altura := separarDireccion(direccion)
	if altura >= 0 && calle != "" {
	buscar:
		for _, z := range zs {
			for _, t := range z.calles {
				if plegarDireccion(t.Calle) == calle {
					cuadraPub = fmt.Sprintf("%s al %d", t.Calle, altura/100*100)
					break buscar
				}
			}
		}
	}
	if z, ok := zonaDe(zs, direccion, ""); ok {
		zona = z.nombre
		p := dominio.Plegar(direccion)
		for _, b := range z.barrios {
			if pb := dominio.Plegar(b); len(pb) >= 4 && strings.Contains(" "+p+" ", " "+pb+" ") {
				barrio = b
			}
		}
		if barrio == "" && len(z.barrios) == 1 {
			barrio = z.barrios[0]
		}
	}
	return cuadraPub, barrio, zona
}

func redondearPublico(v *float64) *float64 {
	if v == nil {
		return nil
	}
	p := math.Pow10(decimalesPublicos)
	r := math.Round(*v*p) / p
	return &r
}

// ---- Open311 ----

type fuenteOpen311 struct{ s *Store }

func (f fuenteOpen311) Jurisdiccion() string {
	return siVacio(f.s.muni.CodigoINDEC, f.s.muni.ID)
}

// Servicios: las categorías de reclamo que atiende el municipio (las
// derivadas a otro organismo no se ofrecen).
func (f fuenteOpen311) Servicios(ctx context.Context) ([]open311.Servicio, error) {
	cs, err := f.s.CategoriasReclamo(ctx)
	if err != nil {
		return nil, err
	}
	out := []open311.Servicio{}
	for _, c := range cs {
		if c.DerivaA != nil {
			continue
		}
		desc := c.Nombre
		if c.Area != "" {
			desc += ". Lo atiende " + c.Area
		}
		if c.PlazoDiasHabiles > 0 {
			desc += fmt.Sprintf(", en %d días hábiles", c.PlazoDiasHabiles)
		}
		out = append(out, open311.Servicio{Codigo: c.ID, Nombre: c.Nombre, Descripcion: desc + ".", Metadata: true,
			Tipo: open311.TipoRealtime, Grupo: c.Area})
	}
	return out, nil
}

// atributoAvisos es el único atributo: el consentimiento para avisos.
var atributoAvisos = open311.Atributo{Variable: true, Codigo: "acepta_avisos", TipoDato: open311.DatoSingleValue,
	DescripcionTipo: "si o no", Orden: 1,
	Descripcion: "¿El vecino acepta recibir avisos de cambios de estado en el email o teléfono que dio?",
	Valores:     []open311.Valor{{Clave: "si", Nombre: "Sí"}, {Clave: "no", Nombre: "No"}}}

func (f fuenteOpen311) Definicion(ctx context.Context, codigo string) (open311.DefinicionServicio, error) {
	ss, err := f.Servicios(ctx)
	if err != nil {
		return open311.DefinicionServicio{}, err
	}
	if !slices.ContainsFunc(ss, func(x open311.Servicio) bool { return x.Codigo == codigo }) {
		return open311.DefinicionServicio{}, dominio.ErrNoEncontrado
	}
	return open311.DefinicionServicio{Codigo: codigo, Atributos: []open311.Atributo{atributoAvisos}}, nil
}

// Crear carga el reclamo con las mismas validaciones que la API y el MCP.
func (f fuenteOpen311) Crear(ctx context.Context, a open311.Alta) (open311.RespuestaAlta, error) {
	dir := a.Direccion
	if dir == "" && a.Lat != nil && a.Long != nil {
		dir = fmt.Sprintf("Punto en el mapa: %.6f, %.6f", *a.Lat, *a.Long)
	}
	acepta := false
	if v := a.Atributos["acepta_avisos"]; len(v) > 0 {
		switch strings.ToLower(v[0]) {
		case "si", "sí", "true":
			acepta = true
		case "no", "false":
		default:
			return open311.RespuestaAlta{}, dominio.ErrInvalido("valor_invalido", "acepta_avisos", "acepta_avisos tiene que ser si o no", "Mandá attribute[acepta_avisos]=si o no.")
		}
	}
	in := perfil.NuevoReclamo{Categoria: a.Codigo, Descripcion: a.Descripcion, Direccion: dir, Lat: a.Lat, Lon: a.Long,
		Vecino: perfil.Vecino{Nombre: strings.TrimSpace(a.Nombre + " " + a.Apellido), Email: a.Email, Telefono: a.Telefono, AceptaAvisos: acepta},
		Canal:  CanalOpen311}
	if a.MediaURL != "" {
		in.Fotos = []string{a.MediaURL}
	}
	if a.ClaveIdempotencia != "" {
		in.ClaveIdempotencia = "open311:" + a.Integracion + ":" + a.ClaveIdempotencia
	}
	r, err := f.s.CrearReclamo(ctx, in)
	if err != nil {
		return open311.RespuestaAlta{}, err
	}
	tok, err := f.s.tokenOpen311(ctx, r.Numero, a.Integracion, a.Cuenta)
	if err != nil {
		return open311.RespuestaAlta{}, err
	}
	aviso := "Reclamo recibido"
	if r.Area != "" {
		aviso += "; lo atiende " + r.Area
	}
	if r.FechaEstimada != "" {
		aviso += "; fecha estimada de resolución " + r.FechaEstimada
	}
	return open311.RespuestaAlta{ID: r.Numero, Token: tok, Aviso: aviso + ".", ClaveSeguimiento: r.ClaveSeguimiento}, nil
}

// tokenOpen311 devuelve el token del reclamo (el mismo si el pedido se
// repitió con la misma clave de idempotencia).
func (s *Store) tokenOpen311(ctx context.Context, numero, integracion, cuenta string) (string, error) {
	var tok string
	err := s.escribir(ctx, func(tx *sql.Tx) error {
		err := tx.QueryRowContext(ctx, `SELECT token FROM open311_pedidos WHERE numero=? AND integracion=?`, numero, integracion).Scan(&tok)
		if err == nil || !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		b := make([]byte, 15)
		if _, err := rand.Read(b); err != nil {
			return err
		}
		tok = strings.ToLower(base32.StdEncoding.EncodeToString(b))
		_, err = tx.ExecContext(ctx, `INSERT INTO open311_pedidos(token,numero,integracion,cuenta,creado) VALUES(?,?,?,?,?)`,
			tok, numero, integracion, cuenta, s.marcaTiempo())
		return err
	})
	return tok, err
}

func (f fuenteOpen311) Token(ctx context.Context, token string) (open311.RespuestaToken, error) {
	var num string
	err := f.s.db.QueryRowContext(ctx, `SELECT numero FROM open311_pedidos WHERE token=?`, strings.ToLower(token)).Scan(&num)
	if errors.Is(err, sql.ErrNoRows) {
		return open311.RespuestaToken{}, dominio.ErrNoEncontrado
	}
	return open311.RespuestaToken{ID: num, Token: strings.ToLower(token)}, err
}

// notasEstado son textos fijos: el historial puede tener datos personales.
var notasEstado = map[string]string{
	ReclamoRecibido:  "Recibido, pendiente de asignación.",
	ReclamoAsignado:  "Asignado al área responsable.",
	ReclamoEnCurso:   "En curso: hay una cuadrilla trabajando.",
	ReclamoResuelto:  "Resuelto.",
	ReclamoRechazado: "Cerrado sin intervención (el motivo lo ve el vecino con su clave de seguimiento).",
}

// Buscar devuelve la vista pública de los reclamos.
func (f fuenteOpen311) Buscar(ctx context.Context, fl open311.Filtro) ([]open311.Pedido, error) {
	s := f.s
	var cond []string
	var args []any
	if len(fl.IDs) > 0 {
		ph := make([]string, 0, len(fl.IDs))
		for _, id := range fl.IDs {
			if num, ok := canonico(prefijoReclamo, id); ok {
				ph = append(ph, "?")
				args = append(args, num)
			}
		}
		if len(ph) == 0 {
			return []open311.Pedido{}, nil
		}
		cond = append(cond, "r.numero IN ("+strings.Join(ph, ",")+")")
	} else {
		for _, b := range []struct {
			v, op string
		}{{fl.Desde, ">="}, {fl.Hasta, "<="}} {
			if b.v == "" {
				continue
			}
			t, err := time.Parse(time.RFC3339, b.v)
			if err != nil {
				return nil, dominio.ErrInvalido("fecha_invalida", "start_date", "fecha inválida", "Usá el formato ISO 8601.")
			}
			cond = append(cond, "r.creado "+b.op+" ?")
			args = append(args, t.In(s.loc).Format(time.RFC3339))
		}
		if len(fl.Codigos) > 0 {
			cond = append(cond, "r.categoria_id IN ("+strings.TrimSuffix(strings.Repeat("?,", len(fl.Codigos)), ",")+")")
			for _, c := range fl.Codigos {
				args = append(args, c)
			}
		}
		switch fl.Estado {
		case open311.Abierto:
			cond = append(cond, "r.estado IN (?,?,?)")
			args = append(args, ReclamoRecibido, ReclamoAsignado, ReclamoEnCurso)
		case open311.Cerrado:
			cond = append(cond, "r.estado IN (?,?)")
			args = append(args, ReclamoResuelto, ReclamoRechazado)
		}
	}
	q := `SELECT r.numero, r.categoria_id, c.nombre, r.estado, COALESCE(r.area,''), r.direccion, r.lat, r.lon, r.creado,
		COALESCE(r.actualizado,''), COALESCE(r.fecha_estimada,'') FROM reclamos r JOIN categorias_reclamo c ON c.id=r.categoria_id`
	if len(cond) > 0 {
		q += " WHERE " + strings.Join(cond, " AND ")
	}
	lim := fl.Limite
	if lim <= 0 || lim > 1000 {
		lim = 1000
	}
	q += " ORDER BY r.creado DESC LIMIT " + strconv.Itoa(lim)
	zs, err := s.zonasRecoleccion(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []open311.Pedido{}
	for rows.Next() {
		var p open311.Pedido
		var estado, dir, estimada string
		var lat, lon sql.NullFloat64
		if err := rows.Scan(&p.ID, &p.Codigo, &p.NombreServ, &estado, &p.Agencia, &dir, &lat, &lon, &p.Pedido, &p.Actualizado, &estimada); err != nil {
			return nil, err
		}
		p.Estado = open311.Estado(estado)
		p.NotasEstado = notasEstado[estado]
		p.Direccion, _, _ = ubicacionPublica(zs, dir)
		if lat.Valid && lon.Valid {
			p.Lat, p.Long = redondearPublico(&lat.Float64), redondearPublico(&lon.Float64)
		}
		if estimada != "" && p.Estado == open311.Abierto {
			if t, err := time.ParseInLocation(formatoDia, estimada, s.loc); err == nil {
				p.Esperado = t.Add(18 * time.Hour).Format(time.RFC3339)
			}
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// ---- Datos abiertos ----

type fuenteDatos struct {
	s        *Store
	contacto string
}

func (f fuenteDatos) Organismo() datosabiertos.Organismo {
	return datosabiertos.Organismo{Nombre: f.s.muni.Nombre, ID: f.s.muni.ID, Contacto: f.contacto, Web: f.s.muni.Sitio}
}

func col(nombre, tipo, desc string) datosabiertos.Columna {
	return datosabiertos.Columna{Nombre: nombre, Tipo: tipo, Descripcion: desc}
}

// Tipos de columna, abreviados para la tabla de conjuntos.
const (
	cTexto  = datosabiertos.Texto
	cEntero = datosabiertos.Entero
	cNumero = datosabiertos.Numero
	cFecha  = datosabiertos.Fecha
	cLogico = datosabiertos.Logico
)

// conjuntosPlataforma son los conjuntos que publica la plataforma.
var conjuntosPlataforma = []datosabiertos.Conjunto{
	{ID: "reclamos", Titulo: "Reclamos de vecinos (anonimizados)", Tema: "servicios-publicos", Frecuencia: "R/P1D",
		Descripcion: "Un registro por reclamo: categoría, área, ubicación aproximada (cuadra solo si la calle está en el callejero), fechas, estado y días de resolución. Sin datos de quien reclamó ni descripción.",
		Palabras:    []string{"reclamos", "servicios", "311"},
		Columnas: []datosabiertos.Columna{col("categoria", cTexto, "categoría del reclamo"), col("area", cTexto, "área responsable"),
			col("barrio", cTexto, "barrio, si se pudo determinar"), col("zona", cTexto, "zona de servicios"), col("cuadra", cTexto, "calle y centena"),
			col("fecha_creado", cFecha, "día en que se cargó"), col("fecha_cerrado", cFecha, "día en que se cerró"),
			col("estado", cTexto, "recibido, asignado, en_curso, resuelto o rechazado"),
			col("dias_resolucion", cEntero, "días corridos entre la carga y el cierre"), col("canal", cTexto, "canal de ingreso")}},
	{ID: "tramites", Titulo: "Catálogo de trámites", Tema: "gobierno", Frecuencia: "R/P1W",
		Descripcion: "Trámites que se hacen en el municipio, con área, costo, plazo y si se pueden iniciar online.",
		Palabras:    []string{"tramites", "guia"},
		Columnas: []datosabiertos.Columna{col("id", cTexto, ""), col("nombre", cTexto, ""), col("area", cTexto, ""), col("costo", cTexto, ""),
			col("plazo", cTexto, ""), col("donde", cTexto, ""), col("online", cLogico, "se puede iniciar online")}},
	{ID: "oficinas", Titulo: "Oficinas de atención", Tema: "gobierno", Frecuencia: "R/P1M",
		Descripcion: "Oficinas municipales con dirección, horario, accesibilidad y coordenadas.", Palabras: []string{"oficinas", "atencion"},
		Columnas: []datosabiertos.Columna{col("id", cTexto, ""), col("nombre", cTexto, ""), col("area", cTexto, ""), col("direccion_oficina", cTexto, ""),
			col("localidad", cTexto, ""), col("horario", cTexto, ""), col("telefono_oficina", cTexto, "teléfono institucional"),
			col("accesibilidad", cTexto, ""), col("lat", cNumero, ""), col("lon", cNumero, "")}},
	{ID: "recoleccion", Titulo: "Recolección de residuos por zona", Tema: "ambiente", Frecuencia: "R/P1M",
		Descripcion: "Días y horarios de recolección por zona y tipo de residuo.", Palabras: []string{"residuos", "recoleccion", "basura"},
		Columnas: []datosabiertos.Columna{col("zona_id", cTexto, ""), col("zona", cTexto, ""), col("localidad", cTexto, ""), col("barrios", cTexto, "separados por |"),
			col("tipo", cTexto, ""), col("dias", cTexto, "separados por |"), col("desde", cTexto, "HH:MM"), col("hasta", cTexto, "HH:MM"),
			col("en_feriado", cTexto, "no_pasa, pasa o dia_siguiente")}},
	{ID: "obras", Titulo: "Obras públicas", Tema: "obras", Frecuencia: "R/P1W",
		Descripcion: "Obras en ejecución con empresa, avance, presupuesto y fechas.", Palabras: []string{"obras", "presupuesto"},
		Columnas: []datosabiertos.Columna{col("id", cTexto, ""), col("nombre", cTexto, ""), col("empresa", cTexto, ""), col("avance", cEntero, "porcentaje"),
			col("presupuesto", cNumero, "pesos"), col("inicio", cFecha, ""), col("fin_previsto", cFecha, ""), col("lat", cNumero, ""), col("lon", cNumero, "")}},
	{ID: "farmacias_turno", Titulo: "Farmacias de turno", Tema: "salud", Frecuencia: "R/P1D",
		Descripcion: "Cronograma de farmacias de turno.", Palabras: []string{"farmacias", "turno", "salud"},
		Columnas: []datosabiertos.Columna{col("fecha", cFecha, "día en que empieza el turno"), col("desde", cTexto, ""), col("hasta", cTexto, "hora del día siguiente"),
			col("farmacia", cTexto, ""), col("direccion_farmacia", cTexto, ""), col("localidad", cTexto, ""), col("telefono_farmacia", cTexto, "")}},
}

func (f fuenteDatos) Conjuntos() []datosabiertos.Conjunto { return conjuntosPlataforma }

// Filas arma cada conjunto con consultas propias (nunca SELECT *: una
// columna nueva con datos personales no se cuela sola).
func (f fuenteDatos) Filas(ctx context.Context, id string) ([][]string, error) {
	s := f.s
	switch id {
	case "reclamos":
		return f.reclamos(ctx)
	case "tramites":
		return consultaFilas(ctx, s.db, `SELECT id,nombre,COALESCE(area,''),COALESCE(costo,''),COALESCE(plazo,''),COALESCE(donde,''),
			CASE WHEN online<>0 THEN 'true' ELSE 'false' END FROM tramites ORDER BY nombre`)
	case "oficinas":
		return consultaFilas(ctx, s.db, `SELECT id,nombre,area,direccion,localidad,horario,telefono,accesibilidad,
			COALESCE(CAST(lat AS TEXT),''),COALESCE(CAST(lon AS TEXT),'') FROM oficinas ORDER BY nombre`)
	case "obras":
		return consultaFilas(ctx, s.db, `SELECT id,nombre,COALESCE(empresa,''),CAST(avance AS TEXT),COALESCE(CAST(presupuesto AS TEXT),''),
			COALESCE(inicio,''),COALESCE(fin_previsto,''),COALESCE(CAST(lat AS TEXT),''),COALESCE(CAST(lon AS TEXT),'') FROM obras ORDER BY id`)
	case "farmacias_turno":
		return consultaFilas(ctx, s.db, `SELECT t.fecha,t.desde,t.hasta,f.nombre,f.direccion,f.localidad,f.telefono
			FROM farmacias_turno t JOIN farmacias f ON f.id=t.farmacia_id ORDER BY t.fecha, f.nombre`)
	case "recoleccion":
		zs, err := s.zonasRecoleccion(ctx)
		if err != nil {
			return nil, err
		}
		var out [][]string
		for _, z := range zs {
			for _, h := range z.horarios {
				out = append(out, []string{z.id, z.nombre, z.localidad, strings.Join(z.barrios, "|"), h.Tipo,
					strings.Join(h.Dias, "|"), h.Desde, h.Hasta, h.EnFeriado})
			}
		}
		return out, nil
	}
	return nil, fmt.Errorf("conjunto desconocido %q", id)
}

func (f fuenteDatos) reclamos(ctx context.Context) ([][]string, error) {
	s := f.s
	zs, err := s.zonasRecoleccion(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT c.nombre, COALESCE(r.area,''), r.direccion, r.creado, COALESCE(r.cerrado_en,''), r.estado, r.canal
		FROM reclamos r JOIN categorias_reclamo c ON c.id=r.categoria_id ORDER BY r.creado LIMIT ?`, maxFilasDatos)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out [][]string
	for rows.Next() {
		var cat, area, dir, creado, cerrado, estado, canal string
		if err := rows.Scan(&cat, &area, &dir, &creado, &cerrado, &estado, &canal); err != nil {
			return nil, err
		}
		cu, barrio, zona := ubicacionPublica(zs, dir)
		dias := ""
		fc, fcErr := time.Parse(time.RFC3339, creado)
		fcer, fcerErr := time.Parse(time.RFC3339, cerrado)
		if fcErr == nil && fcerErr == nil && !abierto(estado) {
			dias = strconv.Itoa(int(fcer.Sub(fc).Hours() / 24))
		}
		out = append(out, []string{cat, area, barrio, zona, cu, dia(creado), dia(cerrado), estado, dias, canal})
	}
	return out, rows.Err()
}

// dia se queda con AAAA-MM-DD de una marca RFC 3339.
func dia(v string) string {
	if len(v) >= 10 {
		return v[:10]
	}
	return ""
}

func consultaFilas(ctx context.Context, c consultor, q string) ([][]string, error) {
	rows, err := c.QueryContext(ctx, q)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	cols, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	var out [][]string
	for rows.Next() {
		f := make([]string, len(cols))
		ptrs := make([]any, len(cols))
		for i := range f {
			ptrs[i] = &f[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			return nil, err
		}
		out = append(out, f)
		if len(out) >= maxFilasDatos {
			break
		}
	}
	return out, rows.Err()
}

// ---- Calendario de turnos ----

// claveInterop lee la clave HMAC de interoperabilidad (la crea la
// migración 0006).
func claveInterop(ctx context.Context, c consultor) ([]byte, error) {
	var k []byte
	err := c.QueryRowContext(ctx, `SELECT valor FROM secretos WHERE nombre='interop'`).Scan(&k)
	if err == nil && len(k) < 16 {
		err = errors.New("clave de interoperabilidad demasiado corta")
	}
	return k, err
}

// claveCalendario deriva la clave del enlace .ics de un turno. No es la
// clave de seguimiento: solo sirve para leer el .ics, que no tiene nombre
// ni DNI, así que el vecino puede compartir el enlace sin riesgo.
func claveCalendario(k []byte, codigo, claveHash string) string {
	m := hmac.New(sha256.New, k)
	m.Write([]byte("calendario-turno\x00" + codigo + "\x00" + claveHash))
	return strings.ToLower(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(m.Sum(nil)[:16]))
}

// calendarioTurno completa Turno.Calendario si el turno está reservado y
// la plataforma conoce su dirección pública (el enlace tiene que poder
// abrirse desde el celular del vecino).
func (s *Store) calendarioTurno(ctx context.Context, c consultor, t *perfil.Turno) error {
	t.Calendario = ""
	base := s.urlPublica()
	if t.Estado != TurnoReservado || base == "" {
		return nil
	}
	var claveHash string
	if err := c.QueryRowContext(ctx, `SELECT clave_hash FROM turnos WHERE codigo=?`, t.Codigo).Scan(&claveHash); err != nil {
		return err
	}
	k, err := claveInterop(ctx, c)
	if err != nil {
		return err
	}
	t.Calendario = base + rutaICalTurno + url.PathEscape(t.Codigo) + "?clave=" + claveCalendario(k, t.Codigo, claveHash)
	return nil
}

// ICalTurno arma el evento iCalendar de un turno: servicio, lugar, qué
// llevar y dos recordatorios (un día y dos horas antes). Con la clave
// equivocada responde como si el turno no existiera.
func (s *Store) ICalTurno(ctx context.Context, codigo, clave string) ([]byte, error) {
	cod, ok := canonico(prefijoTurno, codigo)
	if !ok || clave == "" {
		return nil, errNoEncontrado("el turno")
	}
	f, err := s.leerTurno(ctx, s.db, cod)
	if err != nil {
		return nil, err
	}
	var duracion int
	if err := s.db.QueryRowContext(ctx, `SELECT v.duracion_min FROM turnos t JOIN servicios_turno v ON v.id=t.servicio_id WHERE t.codigo=?`, cod).Scan(&duracion); err != nil {
		return nil, err
	}
	k, err := claveInterop(ctx, s.db)
	if err != nil {
		return nil, err
	}
	if subtle.ConstantTimeCompare([]byte(strings.ToLower(clave)), []byte(claveCalendario(k, cod, f.claveHash))) != 1 {
		return nil, errNoEncontrado("el turno")
	}
	t := f.turno
	ini, err := time.ParseInLocation(formatoCupo, t.Inicio, s.loc)
	if err != nil {
		return nil, err
	}
	dur := time.Duration(duracion) * time.Minute
	if dur <= 0 {
		dur = duracionPorDefecto
	}
	var b strings.Builder
	linea := func(l string) { b.WriteString(plegarICal(l)) }
	utc := func(x time.Time) string { return x.UTC().Format("20060102T150405Z") }
	linea("BEGIN:VCALENDAR")
	linea("VERSION:2.0")
	linea("PRODID:-//OpenMuni//Turnos//ES")
	linea("CALSCALE:GREGORIAN")
	linea("METHOD:PUBLISH")
	linea("BEGIN:VEVENT")
	linea("UID:" + strings.ToLower(cod) + "@" + siVacio(s.muni.ID, "openmuni"))
	linea("DTSTAMP:" + utc(s.ahora()))
	linea("DTSTART:" + utc(ini))
	linea("DTEND:" + utc(ini.Add(dur)))
	linea("SUMMARY:" + escaparICal("Turno: "+t.Servicio+" ("+s.muni.Nombre+")"))
	if t.Direccion != "" {
		linea("LOCATION:" + escaparICal(t.Direccion))
	}
	desc := "Código de turno: " + cod + "."
	if len(t.QueLlevar) > 0 {
		desc += "\nQué llevar: " + strings.Join(t.QueLlevar, "; ") + "."
	}
	if t.CancelableHasta != "" {
		desc += "\nSi no podés ir, cancelalo " + t.CancelableHasta + " para liberar el lugar."
	}
	linea("DESCRIPTION:" + escaparICal(desc))
	if t.Estado == TurnoReservado {
		linea("STATUS:CONFIRMED")
		for _, antes := range []struct{ dur, texto string }{{"-P1D", "mañana"}, {"-PT2H", "en dos horas"}} {
			linea("BEGIN:VALARM")
			linea("ACTION:DISPLAY")
			linea("TRIGGER:" + antes.dur)
			linea("DESCRIPTION:" + escaparICal("Tenés turno "+antes.texto+": "+t.Servicio))
			linea("END:VALARM")
		}
	} else {
		linea("STATUS:CANCELLED")
	}
	linea("END:VEVENT")
	linea("END:VCALENDAR")
	return []byte(b.String()), nil
}

// manejarICalTurno: GET /ical/turno/{codigo}?clave=...
func (a *api) manejarICalTurno(w http.ResponseWriter, r *http.Request) {
	cal, err := a.s.ICalTurno(r.Context(), r.PathValue("codigo"), r.URL.Query().Get("clave"))
	if err != nil {
		a.responder(w, r, 0, nil, err)
		return
	}
	w.Header().Set("Content-Type", "text/calendar; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="turno.ics"`)
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	_, _ = w.Write(cal)
}
