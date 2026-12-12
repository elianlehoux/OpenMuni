// Package perfil define el "perfil MCP municipal": el contrato común que
// exponen tanto la plataforma propia como el adaptador para sistemas
// existentes. El router del vecino solo conoce este contrato, así que un
// municipio con plataforma nueva y uno con sistema viejo se ven iguales.
package perfil

import (
	"context"

	"openmuni/internal/dominio"
)

// ErrNoSoportado lo devuelve un backend cuando el municipio no ofrece una
// función (por ejemplo, un sistema viejo sin turnos).
var ErrNoSoportado = dominio.ErrNoSoportado

// ErrNoEncontrado indica que el recurso pedido no existe (o que la credencial
// del vecino no coincide).
var ErrNoEncontrado = dominio.ErrNoEncontrado

// Municipio describe al organismo.
type Municipio struct {
	ID        string `json:"id"`
	Nombre    string `json:"nombre"`
	Provincia string `json:"provincia"`
	// CodigoINDEC identifica al gobierno local (código de Georef/INDEC). Lo
	// usan Open311 (jurisdiction_id) y el registro federado del router.
	CodigoINDEC string   `json:"codigo_indec,omitempty" yaml:"codigo_indec,omitempty"`
	Sitio       string   `json:"sitio,omitempty" yaml:"sitio,omitempty"`
	Telefono    string   `json:"telefono,omitempty" yaml:"telefono,omitempty"`
	Direccion   string   `json:"direccion,omitempty" yaml:"direccion,omitempty"`
	Horario     string   `json:"horario,omitempty" yaml:"horario,omitempty"`
	Funciones   []string `json:"funciones" yaml:"funciones,omitempty"`
	Aviso       string   `json:"aviso,omitempty" yaml:"aviso,omitempty"`
	// Descriptor dice qué versión del perfil y de cada capacidad habla el
	// organismo. Lo completa el servidor del perfil.
	Descriptor *Descriptor `json:"descriptor,omitempty" yaml:"-"`
}

// TramiteResumen es una fila del catálogo de trámites.
type TramiteResumen struct {
	ID        string `json:"id"`
	Nombre    string `json:"nombre"`
	Area      string `json:"area,omitempty"`
	Online    bool   `json:"online"`
	Organismo string `json:"organismo,omitempty"`
}

// Tramite es la ficha completa de un trámite.
type Tramite struct {
	ID            string   `json:"id"`
	Nombre        string   `json:"nombre"`
	Area          string   `json:"area,omitempty"`
	Descripcion   string   `json:"descripcion,omitempty"`
	Requisitos    []string `json:"requisitos"`
	Costo         string   `json:"costo,omitempty"`
	Plazo         string   `json:"plazo,omitempty"`
	Donde         string   `json:"donde,omitempty"`
	Online        bool     `json:"online"`
	ServicioTurno string   `json:"servicio_turno,omitempty"`
	Campos        []Campo  `json:"campos,omitempty"`
}

// Campo es un dato que pide el formulario online de un trámite.
type Campo struct {
	Nombre      string `json:"nombre"`
	Etiqueta    string `json:"etiqueta"`
	Obligatorio bool   `json:"obligatorio"`
	// Tipo valida y normaliza la respuesta: texto (por defecto), dni, cuit,
	// email, telefono, patente, fecha, numero u opcion.
	Tipo string `json:"tipo,omitempty"`
	// Opciones válidas de un campo de tipo opcion.
	Opciones []string `json:"opciones,omitempty" yaml:"opciones,omitempty"`
	// Min y Max acotan un campo de tipo numero.
	Min *int `json:"min,omitempty" yaml:"min,omitempty"`
	Max *int `json:"max,omitempty" yaml:"max,omitempty"`
}

// Categoria de reclamo.
type Categoria struct {
	ID     string `json:"id"`
	Nombre string `json:"nombre"`
	Area   string `json:"area,omitempty"`
	// PlazoDiasHabiles es el plazo de resolución que se compromete el área.
	PlazoDiasHabiles int `json:"plazo_dias_habiles,omitempty" yaml:"-"`
	// DerivaA dice que esto no lo atiende el organismo: no se carga el
	// reclamo y se le da al vecino el contacto de quien sí.
	DerivaA *Derivacion `json:"deriva_a,omitempty" yaml:"-"`
}

// Vistas de un reclamo.
const (
	// VistaPublica: solo número, categoría, estado y fechas. Es lo que ve
	// cualquiera que tenga el número.
	VistaPublica = "publica"
	// VistaTitular: el detalle completo, para quien acreditó la clave de
	// seguimiento o el DNI del titular.
	VistaTitular = "titular"
)

// Reclamo hecho por un vecino. Sin credencial solo se completan Numero,
// Categoria, Estado, Creado y Actualizado (Vista = "publica").
type Reclamo struct {
	Numero      string       `json:"numero"`
	Categoria   string       `json:"categoria"`
	Descripcion string       `json:"descripcion,omitempty"`
	Direccion   string       `json:"direccion,omitempty"`
	Lat         *float64     `json:"lat,omitempty"`
	Lon         *float64     `json:"lon,omitempty"`
	Estado      string       `json:"estado"`
	Area        string       `json:"area,omitempty"`
	Creado      string       `json:"creado"`
	Actualizado string       `json:"actualizado,omitempty"`
	Historial   []Movimiento `json:"historial,omitempty"`
	Vista       string       `json:"vista,omitempty"`
	ReclamoExtendido
	// ClaveSeguimiento se devuelve una sola vez, al crear el reclamo.
	ClaveSeguimiento string `json:"clave_seguimiento,omitempty"`
}

// Movimiento en el historial de un reclamo o expediente.
type Movimiento struct {
	Fecha   string `json:"fecha"`
	Oficina string `json:"oficina,omitempty"`
	Detalle string `json:"detalle"`
}

// ServicioTurno es una agenda donde se pueden sacar turnos.
type ServicioTurno struct {
	ID                string `json:"id"`
	Nombre            string `json:"nombre"`
	Area              string `json:"area,omitempty"`
	Direccion         string `json:"direccion,omitempty" yaml:"direccion,omitempty"`
	DuracionMin       int    `json:"duracion_min"`
	ServicioExtendido `yaml:"-"`
}

// Cupo libre en una agenda.
type Cupo struct {
	ServicioID string `json:"servicio_id"`
	Inicio     string `json:"inicio"`
	Libres     int    `json:"libres"`
	// Texto es la fecha y hora en palabras, para leérsela al vecino.
	Texto string `json:"texto,omitempty"`
}

// Turno reservado.
type Turno struct {
	Codigo         string `json:"codigo"`
	ServicioID     string `json:"servicio_id"`
	Servicio       string `json:"servicio"`
	Inicio         string `json:"inicio"`
	Nombre         string `json:"nombre"`
	Estado         string `json:"estado"`
	Direccion      string `json:"direccion,omitempty" yaml:"direccion,omitempty"`
	Texto          string `json:"texto,omitempty" yaml:"-"`
	TurnoExtendido `yaml:"-"`
	// ClaveSeguimiento se devuelve una sola vez, al reservar.
	ClaveSeguimiento string `json:"clave_seguimiento,omitempty" yaml:"-"`
}

// Expediente es un trámite iniciado y su recorrido.
type Expediente struct {
	Numero      string       `json:"numero"`
	Tramite     string       `json:"tramite"`
	Titular     string       `json:"titular"`
	Estado      string       `json:"estado"`
	AreaActual  string       `json:"area_actual,omitempty"`
	Creado      string       `json:"creado"`
	Movimientos []Movimiento `json:"movimientos,omitempty"`
	ExpedienteExtendido
	// ClaveSeguimiento se devuelve una sola vez, al iniciar el trámite.
	ClaveSeguimiento string `json:"clave_seguimiento,omitempty"`
}

// Vecino son los datos de contacto que acompañan una gestión.
type Vecino struct {
	Nombre   string `json:"nombre,omitempty" jsonschema:"nombre y apellido del vecino, como lo dijo"`
	DNI      string `json:"dni,omitempty" jsonschema:"número de DNI; puede tener puntos"`
	Email    string `json:"email,omitempty" jsonschema:"email para avisos, solo si el vecino quiere darlo"`
	Telefono string `json:"telefono,omitempty" jsonschema:"teléfono para avisos, solo si el vecino quiere darlo"`
	// AceptaAvisos es el consentimiento para recibir avisos de cambios de
	// estado en el email o el teléfono que dio.
	AceptaAvisos bool `json:"acepta_avisos,omitempty" jsonschema:"true solo si el vecino dijo que quiere recibir avisos cuando cambie el estado (hace falta email o teléfono)"`
}

// NuevoReclamo son los datos para cargar un reclamo. Los datos del vecino son
// opcionales: con el número y la clave de seguimiento alcanza para seguirlo.
type NuevoReclamo struct {
	Categoria   string   `json:"categoria,omitempty" jsonschema:"id de la categoría (obligatorio; ver listar_categorias_reclamo)"`
	Descripcion string   `json:"descripcion,omitempty" jsonschema:"qué pasa, con detalle, en palabras del vecino (obligatorio; hasta 2000 caracteres)"`
	Direccion   string   `json:"direccion,omitempty" jsonschema:"calle y altura o una referencia clara (obligatorio)"`
	Lat         *float64 `json:"lat,omitempty" jsonschema:"latitud, solo si viene de un mapa"`
	Lon         *float64 `json:"lon,omitempty" jsonschema:"longitud, solo si viene de un mapa"`
	Vecino      Vecino   `json:"vecino,omitzero" jsonschema:"datos de contacto, opcionales"`
	// Fotos son enlaces https a fotos del problema (hasta 3).
	Fotos []string `json:"fotos,omitempty" jsonschema:"hasta 3 enlaces https:// a fotos del problema que el vecino ya subió; nunca inventes enlaces"`
	// Canal de ingreso (asistente, web, api, panel). Lo completa quien recibe
	// el pedido, no el vecino.
	Canal string `json:"-"`
	// ClaveIdempotencia evita duplicados si el mismo pedido llega dos veces.
	ClaveIdempotencia string `json:"clave_idempotencia,omitempty" jsonschema:"opcional: un texto único por pedido (por ejemplo un UUID); si el mismo pedido llega dos veces no se duplica"`
}

// NuevaReserva son los datos para reservar un turno.
type NuevaReserva struct {
	ServicioID        string `json:"servicio_id,omitempty" jsonschema:"id del servicio (obligatorio; ver listar_servicios_turnos)"`
	Inicio            string `json:"inicio,omitempty" jsonschema:"fecha y hora del cupo, tal como la devuelve turnos_disponibles (obligatorio)"`
	Vecino            Vecino `json:"vecino,omitzero" jsonschema:"nombre y DNI de quien va al turno (obligatorios)"`
	ClaveIdempotencia string `json:"clave_idempotencia,omitempty" jsonschema:"opcional: un texto único por pedido; si el mismo pedido llega dos veces no se duplica"`
	// Para indica que el turno es para otra persona, una mascota o un
	// vehículo; vacío, es para el vecino.
	Para *Destinatario `json:"para,omitempty" jsonschema:"solo si el turno es para otra persona, una mascota o un vehículo (ver para en listar_servicios_turnos)"`
	// Accesibilidad: lo que necesita quien va al turno.
	Accesibilidad string `json:"accesibilidad,omitempty" jsonschema:"opcional: lo que necesita quien va (silla de ruedas, intérprete de lengua de señas, etc.), con sus palabras"`
}

// NuevoTramite son los datos para iniciar un trámite online.
type NuevoTramite struct {
	TramiteID         string            `json:"tramite_id,omitempty" jsonschema:"id del trámite (obligatorio)"`
	Datos             map[string]string `json:"datos,omitempty" jsonschema:"respuestas a los campos del formulario del trámite (ver ver_tramite)"`
	Vecino            Vecino            `json:"vecino,omitzero" jsonschema:"nombre y DNI del titular (obligatorios)"`
	ClaveIdempotencia string            `json:"clave_idempotencia,omitempty" jsonschema:"opcional: un texto único por pedido; si el mismo pedido llega dos veces no se duplica"`
}

// Credencial acredita que quien consulta es el titular de una gestión: la
// clave de seguimiento que recibió al crearla, o su DNI.
type Credencial struct {
	Clave string `json:"clave_seguimiento,omitempty"`
	DNI   string `json:"dni,omitempty"`
}

// Vacia dice si no se dio ninguna credencial.
func (c Credencial) Vacia() bool { return c.Clave == "" && c.DNI == "" }

// Backend es lo que tiene que implementar un municipio para hablar el perfil.
// Un backend que no ofrece una función devuelve ErrNoSoportado y la
// herramienta correspondiente no se publica (ver Capacidades).
//
// Esta interfaz está congelada desde el perfil 0.1: lo nuevo entra como
// interfaces opcionales (ver extension.go), que el servidor detecta con una
// aserción de tipo. Así ningún backend existente deja de compilar.
type Backend interface {
	Info(ctx context.Context) (Municipio, error)
	Capacidades() Capacidades

	BuscarTramites(ctx context.Context, texto string) ([]TramiteResumen, error)
	VerTramite(ctx context.Context, id string) (Tramite, error)
	IniciarTramite(ctx context.Context, in NuevoTramite) (Expediente, error)
	ConsultarExpediente(ctx context.Context, numero, dni string) (Expediente, error)

	CategoriasReclamo(ctx context.Context) ([]Categoria, error)
	CrearReclamo(ctx context.Context, in NuevoReclamo) (Reclamo, error)
	ConsultarReclamo(ctx context.Context, numero string) (Reclamo, error)

	ServiciosTurnos(ctx context.Context) ([]ServicioTurno, error)
	TurnosDisponibles(ctx context.Context, servicioID, desde, hasta string) ([]Cupo, error)
	ReservarTurno(ctx context.Context, in NuevaReserva) (Turno, error)
	CancelarTurno(ctx context.Context, codigo, dni string) (Turno, error)
}

// Capacidades dice qué grupos de funciones ofrece un backend.
type Capacidades struct {
	Tramites        bool `json:"tramites"`
	IniciarTramites bool `json:"iniciar_tramites"`
	Expedientes     bool `json:"expedientes"`
	Reclamos        bool `json:"reclamos"`
	Turnos          bool `json:"turnos"`
}

// Lista devuelve los nombres de los grupos activos.
func (c Capacidades) Lista() []string {
	var l []string
	if c.Tramites {
		l = append(l, "tramites")
	}
	if c.IniciarTramites {
		l = append(l, "iniciar_tramites")
	}
	if c.Expedientes {
		l = append(l, "expedientes")
	}
	if c.Reclamos {
		l = append(l, "reclamos")
	}
	if c.Turnos {
		l = append(l, "turnos")
	}
	return l
}
