// Package perfil define el "perfil MCP municipal": el contrato común que
// exponen tanto la plataforma propia como el adaptador para sistemas
// existentes. El router del vecino solo conoce este contrato, así que un
// municipio con plataforma nueva y uno con sistema viejo se ven iguales.
package perfil

import (
	"context"
	"errors"
)

// ErrNoSoportado lo devuelve un backend cuando el municipio no ofrece una
// función (por ejemplo, un sistema viejo sin turnos).
var ErrNoSoportado = errors.New("esta función no está disponible en este municipio")

// ErrNoEncontrado indica que el recurso pedido no existe (o no coincide el DNI).
var ErrNoEncontrado = errors.New("no se encontró lo que buscás; revisá el número y el DNI")

// Municipio describe al organismo.
type Municipio struct {
	ID        string   `json:"id"`
	Nombre    string   `json:"nombre"`
	Provincia string   `json:"provincia"`
	Sitio     string   `json:"sitio,omitempty" yaml:"sitio,omitempty"`
	Telefono  string   `json:"telefono,omitempty" yaml:"telefono,omitempty"`
	Direccion string   `json:"direccion,omitempty" yaml:"direccion,omitempty"`
	Horario   string   `json:"horario,omitempty" yaml:"horario,omitempty"`
	Funciones []string `json:"funciones" yaml:"funciones,omitempty"`
	Aviso     string   `json:"aviso,omitempty" yaml:"aviso,omitempty"`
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
}

// Categoria de reclamo.
type Categoria struct {
	ID     string `json:"id"`
	Nombre string `json:"nombre"`
	Area   string `json:"area,omitempty"`
}

// Reclamo hecho por un vecino.
type Reclamo struct {
	Numero      string       `json:"numero"`
	Categoria   string       `json:"categoria"`
	Descripcion string       `json:"descripcion"`
	Direccion   string       `json:"direccion"`
	Lat         float64      `json:"lat,omitempty"`
	Lon         float64      `json:"lon,omitempty"`
	Estado      string       `json:"estado"`
	Area        string       `json:"area,omitempty"`
	Creado      string       `json:"creado"`
	Historial   []Movimiento `json:"historial,omitempty"`
}

// Movimiento en el historial de un reclamo o expediente.
type Movimiento struct {
	Fecha   string `json:"fecha"`
	Oficina string `json:"oficina,omitempty"`
	Detalle string `json:"detalle"`
}

// ServicioTurno es una agenda donde se pueden sacar turnos.
type ServicioTurno struct {
	ID          string `json:"id"`
	Nombre      string `json:"nombre"`
	Area        string `json:"area,omitempty"`
	Direccion   string `json:"direccion,omitempty" yaml:"direccion,omitempty"`
	DuracionMin int    `json:"duracion_min"`
}

// Cupo libre en una agenda.
type Cupo struct {
	ServicioID string `json:"servicio_id"`
	Inicio     string `json:"inicio"`
	Libres     int    `json:"libres"`
}

// Turno reservado.
type Turno struct {
	Codigo     string `json:"codigo"`
	ServicioID string `json:"servicio_id"`
	Servicio   string `json:"servicio"`
	Inicio     string `json:"inicio"`
	Nombre     string `json:"nombre"`
	Estado     string `json:"estado"`
	Direccion  string `json:"direccion,omitempty" yaml:"direccion,omitempty"`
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
}

// Vecino son los datos de contacto que acompañan una gestión.
type Vecino struct {
	Nombre   string `json:"nombre" jsonschema:"nombre y apellido del vecino"`
	DNI      string `json:"dni" jsonschema:"DNI sin puntos"`
	Email    string `json:"email,omitempty" jsonschema:"email para avisos"`
	Telefono string `json:"telefono,omitempty" jsonschema:"teléfono para avisos"`
}

// NuevoReclamo son los datos para cargar un reclamo.
type NuevoReclamo struct {
	Categoria   string  `json:"categoria" jsonschema:"id de la categoría (ver listar_categorias_reclamo)"`
	Descripcion string  `json:"descripcion" jsonschema:"qué pasa, con detalle"`
	Direccion   string  `json:"direccion" jsonschema:"calle y altura o referencia"`
	Lat         float64 `json:"lat,omitempty" jsonschema:"latitud, si se conoce"`
	Lon         float64 `json:"lon,omitempty" jsonschema:"longitud, si se conoce"`
	Vecino      Vecino  `json:"vecino"`
}

// NuevaReserva son los datos para reservar un turno.
type NuevaReserva struct {
	ServicioID string `json:"servicio_id" jsonschema:"id del servicio (ver listar_servicios_turnos)"`
	Inicio     string `json:"inicio" jsonschema:"fecha y hora del cupo, tal como la devuelve turnos_disponibles"`
	Vecino     Vecino `json:"vecino"`
}

// NuevoTramite son los datos para iniciar un trámite online.
type NuevoTramite struct {
	TramiteID string            `json:"tramite_id" jsonschema:"id del trámite"`
	Datos     map[string]string `json:"datos,omitempty" jsonschema:"respuestas a los campos del formulario del trámite"`
	Vecino    Vecino            `json:"vecino"`
}

// Backend es lo que tiene que implementar un municipio para hablar el perfil.
// Un backend que no ofrece una función devuelve ErrNoSoportado y la
// herramienta correspondiente no se publica (ver Capacidades).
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
