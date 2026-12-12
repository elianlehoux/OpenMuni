package perfil

import (
	"strings"
)

// Interoperabilidad (perfil 0.3, pasada 4). Estas capacidades no agregan
// herramientas MCP: declaran servicios HTTP abiertos que el organismo sirve
// junto al MCP, para que otros sistemas (apps de reclamos, portales de datos
// abiertos, calendarios, el router) los encuentren sin configuración.

// Capacidades de interoperabilidad (claves del descriptor).
const (
	// CapOpen311: fachada Open311 GeoReport v2 sobre los reclamos.
	CapOpen311 = "open311"
	// CapDatosAbiertos: catálogo DCAT simple y datasets CSV/JSON sin datos
	// personales (licencia CC-BY 4.0).
	CapDatosAbiertos = "datos_abiertos"
	// CapCalendarioTurnos: cada turno reservado trae un enlace .ics
	// (Turno.Calendario) con el lugar, qué llevar y un recordatorio.
	CapCalendarioTurnos = "calendario_turnos"
	// CapCalendarioRecoleccion: calendario .ics de recolección por zona.
	CapCalendarioRecoleccion = "calendario_recoleccion"
	// CapDescubrimiento: descriptor público en /.well-known/openmuni.json.
	CapDescubrimiento = "descubrimiento"
)

// RutaDescubrimiento es donde un organismo publica su descriptor público.
const RutaDescubrimiento = "/.well-known/openmuni.json"

// ServicioInterop es un servicio HTTP abierto del organismo: su capacidad,
// la versión que habla y la ruta (relativa a la dirección pública del
// organismo, empieza con "/") donde se lo encuentra.
type ServicioInterop struct {
	Capacidad string
	Version   string
	Ruta      string
}

// ConInteroperabilidad lo implementa un backend que sirve estándares
// abiertos por HTTP además del perfil MCP. Lo que devuelve va al
// Descriptor: la capacidad con su versión y la ruta en Servicios.
type ConInteroperabilidad interface {
	Interoperabilidad() []ServicioInterop
}

// capacidadesInterop suma al descriptor los servicios de interoperabilidad
// del backend. Ignora los que no tengan capacidad, versión o una ruta
// relativa válida (un backend mal configurado no rompe el descriptor).
func capacidadesInterop(b Backend, d *Descriptor) {
	i, ok := b.(ConInteroperabilidad)
	if !ok {
		return
	}
	for _, s := range i.Interoperabilidad() {
		if s.Capacidad == "" || s.Version == "" || !RutaRelativaValida(s.Ruta) {
			continue
		}
		if d.Servicios == nil {
			d.Servicios = map[string]string{}
		}
		d.Capacidades[s.Capacidad] = s.Version
		d.Servicios[s.Capacidad] = s.Ruta
	}
}

// RutaRelativaValida exige una ruta que empiece con una sola "/", sin
// esquema, servidor, recorridos ni caracteres de control: el descriptor no
// puede mandar a nadie a otro sitio.
func RutaRelativaValida(r string) bool {
	if !strings.HasPrefix(r, "/") || strings.HasPrefix(r, "//") || len(r) > 200 {
		return false
	}
	if strings.Contains(r, "://") || strings.ContainsAny(r, "\\@#") {
		return false
	}
	camino, _, _ := strings.Cut(r, "?")
	for _, s := range strings.Split(camino, "/") {
		if s == "." || s == ".." {
			return false
		}
	}
	for _, c := range r {
		if c < 0x20 || c == 0x7f {
			return false
		}
	}
	return true
}

// FormatoDescubrimiento identifica el formato de /.well-known/openmuni.json.
const FormatoDescubrimiento = "openmuni-descubrimiento/1"

// DescriptorPublico es lo que un organismo publica en RutaDescubrimiento
// para sumarse al registro federado del router: quién es, dónde está su
// servidor MCP, qué capacidades habla y a quién escribirle. No lleva datos
// personales: el contacto es institucional.
type DescriptorPublico struct {
	Formato     string            `json:"formato"`
	ID          string            `json:"id"`
	Nombre      string            `json:"nombre"`
	Nivel       string            `json:"nivel,omitempty"` // municipal, provincial o nacional
	Provincia   string            `json:"provincia,omitempty"`
	CodigoINDEC string            `json:"codigo_indec,omitempty"`
	Localidades []string          `json:"localidades,omitempty"`
	MCP         string            `json:"mcp"`
	Sitio       string            `json:"sitio,omitempty"`
	Perfil      Descriptor        `json:"perfil"`
	Contacto    ContactoOrganismo `json:"contacto,omitzero"`
	Actualizado string            `json:"actualizado,omitempty"`
}

// ContactoOrganismo es el contacto institucional (nunca el de una persona).
type ContactoOrganismo struct {
	Email    string `json:"email,omitempty"`
	Telefono string `json:"telefono,omitempty"`
}
