// Package open311 implementa Open311 GeoReport v2 (http://wiki.open311.org/GeoReport_v2)
// para los reclamos de OpenMuni, en las dos direcciones:
//
//   - Handler sirve la API sobre cualquier Fuente (la plataforma la
//     implementa con sus reclamos): una app de reclamos, un tablero o un
//     portal que ya habla Open311 se conecta sin código propio.
//   - Cliente habla con un municipio que ya expone Open311 (lo usa el
//     adaptador, con la fuente de tipo "open311").
//
// Lo público (GET requests) nunca lleva nombre, email, teléfono, DNI ni la
// descripción libre del vecino: solo categoría, estado, fechas, área y una
// ubicación aproximada. Las altas (POST requests) piden api_key de una
// integración y pasan por las mismas validaciones que el resto de los
// canales.
package open311

import (
	"encoding/xml"
	"strconv"
	"strings"
)

// Especificacion es la URL de la especificación que se anuncia en discovery.
const Especificacion = "http://wiki.open311.org/GeoReport_v2"

// Estados de un pedido en Open311.
const (
	Abierto = "open"
	Cerrado = "closed"
)

// Tipos de servicio.
const (
	TipoRealtime = "realtime"
	TipoBatch    = "batch"
	TipoBlackbox = "blackbox"
)

// Tipos de dato de los atributos.
const (
	DatoString       = "string"
	DatoNumber       = "number"
	DatoDatetime     = "datetime"
	DatoText         = "text"
	DatoSingleValue  = "singlevaluelist"
	DatoMultiValue   = "multivaluelist"
	maxResultados    = 1000
	ventanaDiasGET   = 90
	formatoJSON      = "json"
	formatoXML       = "xml"
	tipoContenidoXML = "text/xml; charset=utf-8"
)

// Servicio es una categoría de reclamo ("service" en Open311).
type Servicio struct {
	Codigo      string `json:"service_code" xml:"service_code"`
	Nombre      string `json:"service_name" xml:"service_name"`
	Descripcion string `json:"description" xml:"description"`
	Metadata    bool   `json:"metadata" xml:"metadata"`
	Tipo        string `json:"type" xml:"type"`
	Palabras    string `json:"keywords" xml:"keywords"`
	Grupo       string `json:"group" xml:"group"`
}

// Valor de un atributo de lista.
type Valor struct {
	Clave  string `json:"key" xml:"key"`
	Nombre string `json:"name" xml:"name"`
}

// Atributo es un dato extra que pide un servicio.
type Atributo struct {
	Variable        bool    `json:"variable" xml:"variable"`
	Codigo          string  `json:"code" xml:"code"`
	TipoDato        string  `json:"datatype" xml:"datatype"`
	Obligatorio     bool    `json:"required" xml:"required"`
	DescripcionTipo string  `json:"datatype_description" xml:"datatype_description"`
	Orden           int     `json:"order" xml:"order"`
	Descripcion     string  `json:"description" xml:"description"`
	Valores         []Valor `json:"values,omitempty" xml:"values>value,omitempty"`
}

// DefinicionServicio son los atributos de un servicio.
type DefinicionServicio struct {
	XMLName   xml.Name   `json:"-" xml:"service_definition"`
	Codigo    string     `json:"service_code" xml:"service_code"`
	Atributos []Atributo `json:"attributes" xml:"attributes>attribute"`
}

// Pedido es un reclamo ("service_request") tal como se publica.
type Pedido struct {
	ID          string   `json:"service_request_id" xml:"service_request_id"`
	Estado      string   `json:"status" xml:"status"`
	NotasEstado string   `json:"status_notes,omitempty" xml:"status_notes,omitempty"`
	NombreServ  string   `json:"service_name" xml:"service_name"`
	Codigo      string   `json:"service_code" xml:"service_code"`
	Descripcion string   `json:"description,omitempty" xml:"description,omitempty"`
	Agencia     string   `json:"agency_responsible,omitempty" xml:"agency_responsible,omitempty"`
	Aviso       string   `json:"service_notice,omitempty" xml:"service_notice,omitempty"`
	Pedido      string   `json:"requested_datetime" xml:"requested_datetime"`
	Actualizado string   `json:"updated_datetime,omitempty" xml:"updated_datetime,omitempty"`
	Esperado    string   `json:"expected_datetime,omitempty" xml:"expected_datetime,omitempty"`
	Direccion   string   `json:"address,omitempty" xml:"address,omitempty"`
	IDDireccion string   `json:"address_id,omitempty" xml:"address_id,omitempty"`
	CodPostal   string   `json:"zipcode,omitempty" xml:"zipcode,omitempty"`
	Lat         *float64 `json:"lat,omitempty" xml:"lat,omitempty"`
	Long        *float64 `json:"long,omitempty" xml:"long,omitempty"`
	MediaURL    string   `json:"media_url,omitempty" xml:"media_url,omitempty"`
}

// RespuestaAlta es la respuesta a POST requests. Trae el número del
// reclamo y además un token (Open311 lo prevé para cuando el número tarda):
// con tokens/{token} se recupera el número. ClaveSeguimiento es una
// extensión de OpenMuni: la clave que el vecino necesita para ver el
// detalle por los otros canales; se devuelve una sola vez.
type RespuestaAlta struct {
	ID               string `json:"service_request_id,omitempty" xml:"service_request_id,omitempty"`
	Token            string `json:"token,omitempty" xml:"token,omitempty"`
	Aviso            string `json:"service_notice,omitempty" xml:"service_notice,omitempty"`
	Cuenta           string `json:"account_id,omitempty" xml:"account_id,omitempty"`
	ClaveSeguimiento string `json:"clave_seguimiento,omitempty" xml:"clave_seguimiento,omitempty"`
}

// RespuestaToken es la respuesta de GET tokens/{token}.
type RespuestaToken struct {
	ID    string `json:"service_request_id" xml:"service_request_id"`
	Token string `json:"token" xml:"token"`
}

// Error de la API: [{code, description}].
type Error struct {
	Codigo      int    `json:"code" xml:"code"`
	Descripcion string `json:"description" xml:"description"`
}

func (e Error) Error() string { return strconv.Itoa(e.Codigo) + ": " + e.Descripcion }

// Discovery describe el servicio (discovery.json).
type Discovery struct {
	XMLName   xml.Name   `json:"-" xml:"discovery"`
	Changeset string     `json:"changeset" xml:"changeset"`
	Contacto  string     `json:"contact" xml:"contact"`
	Claves    string     `json:"key_service" xml:"key_service"`
	Endpoints []Endpoint `json:"endpoints" xml:"endpoints>endpoint"`
}

// Endpoint de discovery.
type Endpoint struct {
	Especificacion string   `json:"specification" xml:"specification"`
	URL            string   `json:"url" xml:"url"`
	Changeset      string   `json:"changeset" xml:"changeset"`
	Tipo           string   `json:"type" xml:"type"`
	Formatos       []string `json:"formats" xml:"formats>format"`
}

// Envoltorios XML de las listas (en JSON son arreglos sin envoltorio).
type (
	xmlServicios struct {
		XMLName   xml.Name   `xml:"services"`
		Servicios []Servicio `xml:"service"`
	}
	xmlPedidos struct {
		XMLName xml.Name `xml:"service_requests"`
		Pedidos []Pedido `xml:"request"`
	}
	xmlAltas struct {
		XMLName xml.Name        `xml:"service_requests"`
		Altas   []RespuestaAlta `xml:"request"`
	}
	xmlTokens struct {
		XMLName xml.Name         `xml:"service_requests"`
		Tokens  []RespuestaToken `xml:"request"`
	}
	xmlErrores struct {
		XMLName xml.Name `xml:"errors"`
		Errores []Error  `xml:"error"`
	}
)

// Alta son los datos de un POST requests ya leídos del formulario.
type Alta struct {
	Codigo      string
	Descripcion string
	Direccion   string
	IDDireccion string
	Lat, Long   *float64
	Email       string
	Telefono    string
	Nombre      string
	Apellido    string
	IDDisp      string
	Cuenta      string
	MediaURL    string
	// Atributos: attribute[codigo] (y attribute[codigo][] para listas).
	Atributos map[string][]string
	// Integracion es el nombre de la integración dueña de la api_key.
	Integracion string
	// ClaveIdempotencia viene de la cabecera Idempotency-Key.
	ClaveIdempotencia string
}

// Filtro de GET requests.
type Filtro struct {
	// IDs: si vienen, se ignoran los demás filtros (como dice la especificación).
	IDs     []string
	Codigos []string
	Estado  string // open, closed o vacío
	// Desde y Hasta en RFC 3339; los completa el handler (ventana de 90 días).
	Desde, Hasta string
	Limite       int
}

// separarArchivo divide "services.json" en ("services", "json"). Solo
// acepta json y xml.
func separarArchivo(a string) (nombre, formato string, ok bool) {
	i := strings.LastIndexByte(a, '.')
	if i <= 0 {
		return "", "", false
	}
	nombre, formato = a[:i], strings.ToLower(a[i+1:])
	return nombre, formato, formato == formatoJSON || formato == formatoXML
}
