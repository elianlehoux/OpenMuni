package perfil

import (
	"encoding/json"
	"log/slog"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"openmuni/internal/dominio"
)

// ErrorHerramienta es el contenido estructurado de una herramienta que falló.
// Le dice al modelo qué pasó, en qué dato y qué hacer después.
type ErrorHerramienta struct {
	Error       string `json:"error"`
	Codigo      string `json:"codigo"`
	Campo       string `json:"campo,omitempty"`
	QueHacer    string `json:"que_hacer"`
	Herramienta string `json:"herramienta_sugerida,omitempty"`
}

// queHacerNoEncontrado es la sugerencia por defecto cuando algo no aparece.
var queHacerNoEncontrado = map[string]struct{ texto, herramienta string }{
	HVerTramite:          {"Usá buscar_tramites para encontrar el id correcto del trámite.", HBuscarTramites},
	HIniciarTramite:      {"Usá buscar_tramites para encontrar el id correcto del trámite.", HBuscarTramites},
	HConsultarExpediente: {"Pedile al vecino que revise el número y el DNI o la clave de seguimiento en su comprobante. No pruebes combinaciones al azar.", ""},
	HConsultarReclamo:    {"Pedile al vecino que revise el número del reclamo (y la clave de seguimiento, si la dio) en su comprobante.", ""},
	HCancelarTurno:       {"Pedile al vecino que revise el código del turno y la clave de seguimiento (o el DNI con el que lo sacó).", ""},
	HTurnosDisponibles:   {"Usá listar_servicios_turnos para ver los servicios y sus ids.", HServicios},
	HReservarTurno:       {"Usá listar_servicios_turnos y turnos_disponibles para elegir un servicio y un horario válidos.", HServicios},
	HCrearReclamo:        {"Usá listar_categorias_reclamo y elegí la categoría que mejor describa el problema.", HCategorias},
}

// resultadoError convierte cualquier error en un resultado de herramienta
// con contenido estructurado. Los errores internos no se muestran: se
// registran y el modelo recibe un mensaje genérico.
func (s *servidor) resultadoError(herramienta string, err error) *mcp.CallToolResult {
	e := dominio.Como(err)
	if e == nil {
		s.log.Error("error interno en herramienta", "herramienta", herramienta, "organismo", s.nombre, "err", err)
		e = &dominio.Error{Codigo: "error_interno", Mensaje: "no se pudo completar la operación en el sistema del organismo",
			QueHacer: "Probá de nuevo en unos minutos. Si sigue fallando, dale al vecino el contacto que devuelve info_municipio. No inventes una respuesta."}
	}
	if e.QueHacer == "" {
		if q, ok := queHacerNoEncontrado[herramienta]; ok && e.Tipo == dominio.NoEncontrado {
			e = &dominio.Error{Tipo: e.Tipo, Codigo: e.Codigo, Campo: e.Campo, Mensaje: e.Mensaje, QueHacer: q.texto, Herramienta: q.herramienta}
		} else {
			e = &dominio.Error{Tipo: e.Tipo, Codigo: e.Codigo, Campo: e.Campo, Mensaje: e.Mensaje, Herramienta: e.Herramienta,
				QueHacer: "Explicale al vecino lo que pasó con tus palabras y pedile lo que falte. No inventes datos."}
		}
	}
	obj := ErrorHerramienta{Error: e.Mensaje, Codigo: e.Codigo, Campo: e.Campo, QueHacer: e.QueHacer, Herramienta: e.Herramienta}
	if obj.Codigo == "" {
		obj.Codigo = "error"
	}
	texto := e.Mensaje + ". Qué hacer: " + e.QueHacer
	b, _ := json.Marshal(obj)
	return &mcp.CallToolResult{IsError: true, StructuredContent: json.RawMessage(b), Content: []mcp.Content{&mcp.TextContent{Text: texto}}}
}

var registroPorDefecto = slog.Default
