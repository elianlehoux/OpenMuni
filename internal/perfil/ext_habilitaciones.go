package perfil

import (
	"context"
	"fmt"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"openmuni/internal/dominio"
)

// Módulo de habilitaciones comerciales por etapas: rubros con requisitos,
// consulta del estado, verificación pública de un comercio e inicio del
// trámite (que crea un expediente vinculado).

// Herramientas de habilitaciones.
const (
	HRequisitosHabilitacion = "requisitos_habilitacion"
	HConsultarHabilitacion  = "consultar_habilitacion"
	HVerificarComercio      = "verificar_comercio_habilitado"
	HIniciarHabilitacion    = "iniciar_habilitacion"
)

// Etapas de una habilitación, en orden.
const (
	EtapaSolicitud     = "solicitud"
	EtapaDocumentacion = "documentacion"
	EtapaInspeccion    = "inspeccion"
	EtapaPagoDerecho   = "pago_derecho"
	EtapaAprobada      = "aprobada"
	EtapaRechazada     = "rechazada"
	EtapaRenovacion    = "renovacion"
)

// EtapasHabilitacion es el recorrido normal, en orden.
var EtapasHabilitacion = []string{EtapaSolicitud, EtapaDocumentacion, EtapaInspeccion, EtapaPagoDerecho, EtapaAprobada}

// Estados públicos de un comercio.
const (
	ComercioHabilitado = "habilitado"
	ComercioVencido    = "habilitacion_vencida"
	ComercioEnTramite  = "en_tramite"
	ComercioRechazado  = "rechazado"
)

// Rubro comercial con sus requisitos.
type Rubro struct {
	ID            string   `json:"id"`
	Nombre        string   `json:"nombre"`
	Riesgo        string   `json:"riesgo" jsonschema:"bajo, medio o alto"`
	Requisitos    []string `json:"requisitos"`
	Inspecciones  []string `json:"inspecciones" jsonschema:"inspecciones que hay que aprobar"`
	Derecho       Importe  `json:"derecho" jsonschema:"derecho de habilitación que se paga al final"`
	VigenciaAnios int      `json:"vigencia_anios"`
	Plazo         string   `json:"plazo,omitempty"`
}

// RequisitosRubros es el resultado de requisitos_habilitacion.
type RequisitosRubros struct {
	Rubros      []Rubro  `json:"rubros"`
	Etapas      []string `json:"etapas" jsonschema:"recorrido del trámite, en orden"`
	ComoIniciar string   `json:"como_iniciar"`
	Sugerencia  string   `json:"sugerencia,omitempty"`
}

// ConsultaHabilitacion identifica una habilitación ante su titular.
type ConsultaHabilitacion struct {
	Numero string `json:"numero,omitempty" jsonschema:"número de habilitación (obligatorio), por ejemplo HAB-7KQ4-M2X9"`
	CUIT   string `json:"cuit,omitempty" jsonschema:"CUIT del titular del comercio (obligatorio)"`
}

// Inspeccion de una habilitación.
type Inspeccion struct {
	Tipo          string `json:"tipo"`
	Resultado     string `json:"resultado" jsonschema:"aprobada, observada o rechazada"`
	Fecha         string `json:"fecha"`
	Observaciones string `json:"observaciones,omitempty"`
}

// MovimientoHabilitacion es un paso del recorrido.
type MovimientoHabilitacion struct {
	Fecha   string `json:"fecha"`
	Etapa   string `json:"etapa"`
	Detalle string `json:"detalle,omitempty"`
}

// Habilitacion tal como la ve su titular.
type Habilitacion struct {
	Numero           string                   `json:"numero"`
	Rubro            string                   `json:"rubro"`
	RazonSocial      string                   `json:"razon_social"`
	NombreFantasia   string                   `json:"nombre_fantasia,omitempty"`
	Domicilio        string                   `json:"domicilio"`
	Etapa            string                   `json:"etapa" jsonschema:"solicitud, documentacion, inspeccion, pago_derecho, aprobada, rechazada o renovacion"`
	Vencida          bool                     `json:"vencida,omitempty"`
	Iniciada         string                   `json:"iniciada"`
	Otorgada         string                   `json:"otorgada,omitempty"`
	Vence            string                   `json:"vence,omitempty"`
	Expediente       string                   `json:"expediente,omitempty"`
	Pendiente        string                   `json:"pendiente,omitempty" jsonschema:"qué falta para avanzar, en palabras"`
	Motivo           string                   `json:"motivo,omitempty" jsonschema:"motivo del rechazo, si lo hubo"`
	Inspecciones     []Inspeccion             `json:"inspecciones,omitempty"`
	Movimientos      []MovimientoHabilitacion `json:"movimientos,omitempty"`
	ClaveSeguimiento string                   `json:"clave_seguimiento,omitempty" jsonschema:"del expediente; se devuelve una sola vez, al iniciar"`
}

// ConsultaComercio busca comercios por número de habilitación o por nombre
// de fantasía o domicilio.
type ConsultaComercio struct {
	Numero string `json:"numero,omitempty" jsonschema:"número de habilitación, si se tiene (por ejemplo el del cartel del local)"`
	Texto  string `json:"texto,omitempty" jsonschema:"nombre de fantasía o domicilio del comercio (al menos 3 letras)"`
}

// ComercioPublico es lo que cualquiera puede saber de un comercio: si está
// habilitado. No trae datos del titular.
type ComercioPublico struct {
	Numero         string `json:"numero"`
	NombreFantasia string `json:"nombre_fantasia,omitempty"`
	Rubro          string `json:"rubro"`
	Domicilio      string `json:"domicilio"`
	Estado         string `json:"estado" jsonschema:"habilitado, habilitacion_vencida, en_tramite o rechazado"`
	Vence          string `json:"vence,omitempty"`
}

// ComerciosVerificados es el resultado de verificar_comercio_habilitado.
type ComerciosVerificados struct {
	Resultados []ComercioPublico `json:"resultados"`
	Nota       string            `json:"nota"`
}

// NuevaHabilitacion son los datos para iniciar una habilitación.
type NuevaHabilitacion struct {
	RubroID           string `json:"rubro_id,omitempty" jsonschema:"id del rubro (obligatorio; ver requisitos_habilitacion)"`
	CUIT              string `json:"cuit,omitempty" jsonschema:"CUIT del titular del comercio (obligatorio)"`
	RazonSocial       string `json:"razon_social,omitempty" jsonschema:"nombre del titular o razón social, como figura en AFIP/ARCA (obligatorio)"`
	NombreFantasia    string `json:"nombre_fantasia,omitempty" jsonschema:"nombre del local, si tiene"`
	Domicilio         string `json:"domicilio,omitempty" jsonschema:"calle y altura del local (obligatorio)"`
	Vecino            Vecino `json:"vecino,omitzero" jsonschema:"nombre y DNI de quien inicia el trámite (obligatorios); email o teléfono para avisos, si quiere darlos"`
	ClaveIdempotencia string `json:"clave_idempotencia,omitempty" jsonschema:"opcional: un texto único por pedido; si el mismo pedido llega dos veces no se duplica"`
}

// Normalizar valida los datos.
func (h NuevaHabilitacion) Normalizar() (NuevaHabilitacion, error) {
	var err error
	if h.RubroID, err = dominio.ID("rubro_id", h.RubroID, HRequisitosHabilitacion); err != nil {
		return h, err
	}
	if h.CUIT, err = dominio.NormalizarCUIT("cuit", h.CUIT); err != nil {
		return h, err
	}
	if h.RazonSocial, err = dominio.Linea("razon_social", h.RazonSocial, true, 150); err != nil {
		return h, err
	}
	if h.NombreFantasia, err = dominio.Linea("nombre_fantasia", h.NombreFantasia, false, 150); err != nil {
		return h, err
	}
	if h.Domicilio, err = dominio.Linea("domicilio", h.Domicilio, true, 200); err != nil {
		return h, err
	}
	if h.Vecino, err = h.Vecino.Normalizar(true); err != nil {
		return h, err
	}
	h.ClaveIdempotencia, err = normalizarClaveIdem(h.ClaveIdempotencia)
	return h, err
}

// ConHabilitaciones lo implementa un backend con habilitaciones comerciales.
// Publica requisitos_habilitacion, consultar_habilitacion,
// verificar_comercio_habilitado e iniciar_habilitacion (capacidad
// "habilitaciones").
type ConHabilitaciones interface {
	// RequisitosHabilitacion busca rubros por texto; vacío los lista todos.
	RequisitosHabilitacion(ctx context.Context, texto string) (RequisitosRubros, error)
	// ConsultarHabilitacion devuelve ErrNoEncontrado si el CUIT no es el del
	// titular.
	ConsultarHabilitacion(ctx context.Context, c ConsultaHabilitacion) (Habilitacion, error)
	VerificarComercio(ctx context.Context, c ConsultaComercio) (ComerciosVerificados, error)
	// PrevisualizarHabilitacion valida el pedido y devuelve el rubro.
	PrevisualizarHabilitacion(ctx context.Context, h NuevaHabilitacion) (Rubro, error)
	IniciarHabilitacion(ctx context.Context, h NuevaHabilitacion) (Habilitacion, error)
}

var moduloHabilitaciones = modulo{capacidad: CapHabilitaciones, version: "1.0",
	implementa: func(b Backend) bool { _, ok := b.(ConHabilitaciones); return ok },
	registrar:  registrarHabilitaciones}

type (
	inIniciarHabilitacion struct {
		NuevaHabilitacion
		TokenConfirmacion string `json:"token_confirmacion,omitempty" jsonschema:"solo en la segunda llamada: el token_confirmacion de la primera, después de que el vecino leyó el resumen y dijo que sí"`
	}
	outHabilitacion struct {
		Confirmacion
		Habilitacion *Habilitacion `json:"habilitacion,omitempty"`
	}
)

func registrarHabilitaciones(sv *servidor, s *mcp.Server) {
	h := sv.b.(ConHabilitaciones)
	agregar(sv, s, &mcp.Tool{Name: HRequisitosHabilitacion, Title: "Requisitos de habilitación comercial",
		Description: "Rubros comerciales con sus requisitos, inspecciones, derecho a pagar y vigencia. Buscá con las palabras del vecino (por ejemplo 'kiosco' o 'peluquería'); vacío lista todos.",
		Annotations: soloLectura},
		func(ctx context.Context, in inBuscar) (RequisitosRubros, error) {
			t, err := dominio.Linea("texto", in.Texto, false, 200)
			if err != nil {
				return RequisitosRubros{}, err
			}
			r, err := h.RequisitosHabilitacion(ctx, t)
			r.Rubros = nn(r.Rubros)
			for i := range r.Rubros {
				r.Rubros[i].Requisitos = nn(r.Rubros[i].Requisitos)
				r.Rubros[i].Inspecciones = nn(r.Rubros[i].Inspecciones)
			}
			r.Etapas = nn(r.Etapas)
			return r, err
		})
	agregar(sv, s, &mcp.Tool{Name: HConsultarHabilitacion, Title: "Consultar una habilitación",
		Description: "Estado de una habilitación comercial: etapa, inspecciones, qué falta y vencimiento. Pide el número de habilitación y el CUIT del titular. " +
			"No pruebes números al azar: varios intentos fallidos bloquean la consulta un rato.", Annotations: soloLectura},
		func(ctx context.Context, in ConsultaHabilitacion) (Habilitacion, error) {
			numero, err := dominio.ID("numero", strings.ToUpper(in.Numero), "")
			if err != nil {
				return Habilitacion{}, err
			}
			cuit, err := dominio.NormalizarCUIT("cuit", in.CUIT)
			if err != nil {
				return Habilitacion{}, err
			}
			recurso := "habilitacion:" + numero
			if err := sv.antesDeIntentar(recurso); err != nil {
				return Habilitacion{}, err
			}
			r, err := h.ConsultarHabilitacion(ctx, ConsultaHabilitacion{Numero: numero, CUIT: cuit})
			sv.despuesDeIntentar(recurso, err)
			r.Inspecciones = nn(r.Inspecciones)
			r.Movimientos = nn(r.Movimientos)
			return r, err
		})
	agregar(sv, s, &mcp.Tool{Name: HVerificarComercio, Title: "Verificar si un comercio está habilitado",
		Description: "Dice si un comercio está habilitado, con la habilitación vencida o en trámite, por número de habilitación o por nombre o domicilio. " +
			"Es público y no devuelve datos del titular.", Annotations: soloLectura},
		func(ctx context.Context, in ConsultaComercio) (ComerciosVerificados, error) {
			var c ConsultaComercio
			var err error
			if strings.TrimSpace(in.Numero) != "" {
				if c.Numero, err = dominio.ID("numero", strings.ToUpper(in.Numero), ""); err != nil {
					return ComerciosVerificados{}, err
				}
			}
			if c.Texto, err = dominio.Linea("texto", in.Texto, false, 100); err != nil {
				return ComerciosVerificados{}, err
			}
			if c.Numero == "" && len([]rune(c.Texto)) < 3 {
				return ComerciosVerificados{}, dominio.ErrInvalido("dato_faltante", "texto", "falta el número de habilitación o al menos 3 letras del nombre o el domicilio",
					"Pedile al vecino el nombre del local o la dirección, o el número de habilitación del cartel.")
			}
			r, err := h.VerificarComercio(ctx, c)
			r.Resultados = nn(r.Resultados)
			return r, err
		})
	agregar(sv, s, &mcp.Tool{Name: HIniciarHabilitacion, Title: "Iniciar habilitación comercial",
		Description: "Inicia el trámite de habilitación de un comercio: crea la solicitud y un expediente para seguirlo. " +
			"Antes, usá requisitos_habilitacion y contale al vecino qué va a necesitar. La documentación y la declaración jurada se presentan y firman en persona: vos no firmás nada. " +
			"En dos pasos: la primera llamada devuelve el resumen y un token_confirmacion; con el token (después del sí) se inicia.", Annotations: escritura},
		sv.iniciarHabilitacion)
}

type firmaHabilitacion struct {
	Pedido NuevaHabilitacion `json:"pedido"`
	Rubro  string            `json:"rubro"`
	Monto  int64             `json:"derecho"`
}

func (sv *servidor) iniciarHabilitacion(ctx context.Context, in inIniciarHabilitacion) (outHabilitacion, error) {
	h := sv.b.(ConHabilitaciones)
	n, err := in.NuevaHabilitacion.Normalizar()
	if err != nil {
		return outHabilitacion{}, err
	}
	rubro, err := h.PrevisualizarHabilitacion(ctx, n)
	if err != nil {
		return outHabilitacion{}, err
	}
	clave := n.ClaveIdempotencia
	firmado := firmaHabilitacion{Pedido: n, Rubro: rubro.ID, Monto: rubro.Derecho.Centavos}
	firmado.Pedido.ClaveIdempotencia = ""
	if in.TokenConfirmacion == "" {
		local := n.Domicilio
		if n.NombreFantasia != "" {
			local = "«" + n.NombreFantasia + "», " + n.Domicilio
		}
		r := fmt.Sprintf("Vas a iniciar la habilitación de %s, rubro %s, a nombre de %s (CUIT %s); la inicia %s (DNI %s).",
			local, rubro.Nombre, n.RazonSocial, n.CUIT, n.Vecino.Nombre, dominio.EnmascararDNI(n.Vecino.DNI))
		if len(rubro.Requisitos) > 0 {
			r += " Después hay que presentar: " + strings.Join(rubro.Requisitos, "; ") + "."
		}
		if len(rubro.Inspecciones) > 0 {
			r += " Inspecciones: " + strings.Join(rubro.Inspecciones, "; ") + "."
		}
		r += fmt.Sprintf(" Al final se paga el derecho de habilitación (%s). La documentación y la declaración jurada se firman en persona.", rubro.Derecho.Texto)
		if n.Vecino.Email != "" {
			r += " Los avisos van a " + n.Vecino.Email + "."
		}
		return outHabilitacion{Confirmacion: sv.pedirConfirmacion(HIniciarHabilitacion, firmado, r, false)}, nil
	}
	var out outHabilitacion
	if hecho, err := sv.autorizar(ctx, HIniciarHabilitacion, firmado, in.TokenConfirmacion, clave, &out); err != nil || hecho {
		return out, err
	}
	hab, err := h.IniciarHabilitacion(ctx, n)
	if err != nil {
		return outHabilitacion{}, err
	}
	r := "Habilitación iniciada: número " + hab.Numero
	if hab.Expediente != "" {
		r += ", expediente " + hab.Expediente
	}
	r += "."
	if hab.Pendiente != "" {
		r += " Próximo paso: " + hab.Pendiente
	}
	hab.Inspecciones, hab.Movimientos = nn(hab.Inspecciones), nn(hab.Movimientos)
	out = outHabilitacion{Confirmacion: Confirmacion{Resumen: r + textoGuardar(hab.ClaveSeguimiento)}, Habilitacion: &hab}
	sv.idem.guardar(HIniciarHabilitacion, clave, dominio.Huella(firmado), out)
	return out, nil
}

func (stub) RequisitosHabilitacion(context.Context, string) (RequisitosRubros, error) {
	return RequisitosRubros{}, ErrNoSoportado
}
func (stub) ConsultarHabilitacion(context.Context, ConsultaHabilitacion) (Habilitacion, error) {
	return Habilitacion{}, ErrNoSoportado
}
func (stub) VerificarComercio(context.Context, ConsultaComercio) (ComerciosVerificados, error) {
	return ComerciosVerificados{}, ErrNoSoportado
}
func (stub) PrevisualizarHabilitacion(context.Context, NuevaHabilitacion) (Rubro, error) {
	return Rubro{}, ErrNoSoportado
}
func (stub) IniciarHabilitacion(context.Context, NuevaHabilitacion) (Habilitacion, error) {
	return Habilitacion{}, ErrNoSoportado
}
