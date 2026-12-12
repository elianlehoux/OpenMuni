package perfil

import (
	"context"
	"maps"
	"slices"
	"time"
)

// Cómo crece el perfil sin romper a nadie:
//
//  1. Backend (v0.1) queda congelado.
//  2. Cada función nueva es una interfaz opcional. NuevoServidor la detecta
//     con una aserción de tipo y recién entonces publica sus herramientas.
//  3. Los JSON solo suman campos opcionales; un cambio de semántica lleva un
//     nombre nuevo de herramienta.
//  4. El Descriptor dice qué versión de cada capacidad habla el organismo,
//     para que el router y los clientes no tengan que adivinar.

// NombrePerfil identifica el contrato en el Descriptor.
const NombrePerfil = "openmuni/perfil-municipal"

// Descriptor describe el perfil que habla un organismo: nombre, versión y la
// versión de cada capacidad (menor = cambios aditivos).
type Descriptor struct {
	Nombre      string            `json:"nombre"`
	Version     string            `json:"version"`
	Capacidades map[string]string `json:"capacidades"`
	Extensiones []string          `json:"extensiones,omitempty"`
	// Servicios son las rutas HTTP (relativas a la dirección del organismo)
	// de las capacidades que no son herramientas MCP: Open311, datos
	// abiertos, calendarios, descriptor público (ver ConInteroperabilidad).
	Servicios map[string]string `json:"servicios,omitempty"`
}

// Describible lo implementa un backend que quiere declarar su descriptor él
// mismo (por ejemplo, para anunciar extensiones propias). Si no, se deriva de
// Capacidades y de las interfaces opcionales que implementa.
type Describible interface {
	Descriptor() Descriptor
}

// DescriptorDe arma el descriptor de un backend.
func DescriptorDe(b Backend) Descriptor {
	if d, ok := b.(Describible); ok {
		x := d.Descriptor()
		x.Capacidades = maps.Clone(x.Capacidades)
		x.Servicios = maps.Clone(x.Servicios)
		return x
	}
	c := b.Capacidades()
	_, seguimiento := b.(ConSeguimiento)
	caps := map[string]string{}
	v := func(base string) string {
		if seguimiento {
			return "1.1"
		}
		return base
	}
	if c.Tramites {
		caps["tramites"] = "1.1" // búsqueda tolerante con sugerencias
	}
	if c.IniciarTramites {
		caps["iniciar_tramites"] = "1.1" // token de confirmación e idempotencia
	}
	if c.Expedientes {
		caps["expedientes"] = v("1.0")
	}
	if c.Reclamos {
		caps["reclamos"] = v("1.0")
	}
	if c.Turnos {
		caps["turnos"] = v("1.0")
	}
	capacidadesServicios(b, caps)
	if g, ok := b.(ConGestionMunicipal); ok && g.OfreceGestionMunicipal() {
		caps[CapGestionMunicipal] = VersionGestionMunicipal
	}
	for _, m := range modulosActivos(b) {
		caps[m.capacidad] = m.version
	}
	d := Descriptor{Nombre: NombrePerfil, Version: Version, Capacidades: caps}
	capacidadesInterop(b, &d)
	return d
}

// CapacidadesOrdenadas devuelve los nombres de las capacidades del descriptor.
func (d Descriptor) CapacidadesOrdenadas() []string {
	return slices.Sorted(maps.Keys(d.Capacidades))
}

// ---- Interfaces opcionales (perfil 0.2) ----

// ConSeguimiento lo implementa un backend que entrega una clave de
// seguimiento al crear cada gestión y la verifica (o el DNI del titular). Sin
// esta interfaz, consultar_reclamo devuelve solo la vista pública y
// cancelar_turno exige el DNI.
type ConSeguimiento interface {
	ConsultarReclamoTitular(ctx context.Context, numero string, c Credencial) (Reclamo, error)
	ConsultarExpedienteTitular(ctx context.Context, numero string, c Credencial) (Expediente, error)
	ConsultarTurnoTitular(ctx context.Context, codigo string, c Credencial) (Turno, error)
	CancelarTurnoTitular(ctx context.Context, codigo string, c Credencial) (Turno, error)
}

// Prevalidador lo implementa un backend que puede chequear sus reglas propias
// antes de mostrarle el resumen al vecino (por ejemplo, "un turno pendiente
// por DNI"), para que nada falle después del "sí". entrada es el dato ya
// normalizado: NuevoReclamo, NuevaReserva o NuevoTramite.
type Prevalidador interface {
	Prevalidar(ctx context.Context, herramienta string, entrada any) error
}

// RegistroConfirmaciones lo implementa un backend que guarda qué tokens de
// confirmación ya se usaron, así el "un solo uso" vale entre réplicas. Usar
// el mismo token otra vez solo se acepta si llega con la misma clave de
// idempotencia (un reintento del mismo pedido); si no, devuelve un error.
// Sin esta interfaz el servidor recuerda los tokens en memoria.
type RegistroConfirmaciones interface {
	UsarConfirmacion(ctx context.Context, id, claveIdempotencia string, vence time.Time) error
}

// LimitaIntentos lo implementa un backend que ya limita los intentos fallidos
// de acceso a expedientes, reclamos y turnos (por ejemplo, en su base). Si no,
// el servidor del perfil los limita en memoria.
type LimitaIntentos interface {
	LimitaIntentos() bool
}

// Aviso es una novedad vigente del organismo: corte de agua programado,
// cambio de recolección por feriado, emergencia.
type Aviso struct {
	ID      string `json:"id"`
	Tipo    string `json:"tipo" jsonschema:"corte, recoleccion, emergencia, transito u otro"`
	Titulo  string `json:"titulo"`
	Detalle string `json:"detalle,omitempty"`
	Zona    string `json:"zona,omitempty"`
	Desde   string `json:"desde,omitempty"`
	Hasta   string `json:"hasta,omitempty"`
	Fuente  string `json:"fuente,omitempty"`
}

// ConAvisos es el ejemplo del patrón para los módulos de la pasada 2: un
// backend que lo implementa publica la herramienta avisos_vigentes y suma la
// capacidad "avisos" a su descriptor. Deuda, recolección por dirección o
// multas siguen la misma forma: una interfaz chica, una herramienta y una
// capacidad con versión.
type ConAvisos interface {
	AvisosVigentes(ctx context.Context) ([]Aviso, error)
}

// ConReloj lo implementa un backend con reloj propio (por ejemplo, fijado en
// pruebas). El servidor lo usa para vencer tokens e idempotencia con la misma
// hora que el backend.
type ConReloj interface {
	Ahora() time.Time
}
