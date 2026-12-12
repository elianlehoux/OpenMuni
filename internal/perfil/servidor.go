package perfil

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Nombres de herramientas del perfil. El router usa estos mismos nombres.
const (
	HInfo                = "info_municipio"
	HBuscarTramites      = "buscar_tramites"
	HVerTramite          = "ver_tramite"
	HIniciarTramite      = "iniciar_tramite"
	HConsultarExpediente = "consultar_expediente"
	HCategorias          = "listar_categorias_reclamo"
	HCrearReclamo        = "crear_reclamo"
	HConsultarReclamo    = "consultar_reclamo"
	HServicios           = "listar_servicios_turnos"
	HTurnosDisponibles   = "turnos_disponibles"
	HReservarTurno       = "reservar_turno"
	HCancelarTurno       = "cancelar_turno"
)

// Version del perfil. Cambia si se rompe el contrato.
const Version = "0.1"

var (
	soloLectura = &mcp.ToolAnnotations{ReadOnlyHint: true, IdempotentHint: true}
	escritura   = &mcp.ToolAnnotations{ReadOnlyHint: false, DestructiveHint: ptr(false)}
	baja        = &mcp.ToolAnnotations{ReadOnlyHint: false, DestructiveHint: ptr(true)}
)

func ptr[T any](v T) *T { return &v }

// Entradas de herramientas.
type (
	inVacio  struct{}
	inBuscar struct {
		Texto string `json:"texto" jsonschema:"palabras clave, por ejemplo 'licencia de conducir' o 'mascota'"`
	}
	inID struct {
		ID string `json:"id" jsonschema:"id del trámite"`
	}
	inExpediente struct {
		Numero string `json:"numero" jsonschema:"número de expediente, por ejemplo EXP-2026-000123"`
		DNI    string `json:"dni" jsonschema:"DNI del titular, sin puntos"`
	}
	inReclamoNumero struct {
		Numero string `json:"numero" jsonschema:"número de reclamo, por ejemplo REC-2026-000045"`
	}
	inDisponibles struct {
		ServicioID string `json:"servicio_id" jsonschema:"id del servicio"`
		Desde      string `json:"desde,omitempty" jsonschema:"fecha AAAA-MM-DD; por defecto hoy"`
		Hasta      string `json:"hasta,omitempty" jsonschema:"fecha AAAA-MM-DD; por defecto 14 días después de desde"`
	}
	inCancelar struct {
		Codigo     string `json:"codigo" jsonschema:"código del turno"`
		DNI        string `json:"dni" jsonschema:"DNI con el que se reservó"`
		Confirmado bool   `json:"confirmado,omitempty" jsonschema:"true solo después de que el vecino confirmó"`
	}
	inCrearReclamo struct {
		NuevoReclamo
		Confirmado bool `json:"confirmado,omitempty" jsonschema:"true solo después de mostrarle el resumen al vecino y que diga que sí"`
	}
	inReservar struct {
		NuevaReserva
		Confirmado bool `json:"confirmado,omitempty" jsonschema:"true solo después de mostrarle el resumen al vecino y que diga que sí"`
	}
	inIniciar struct {
		NuevoTramite
		Confirmado bool `json:"confirmado,omitempty" jsonschema:"true solo después de mostrarle el resumen al vecino y que diga que sí"`
	}
)

// Salidas que envuelven listas (el SDK pide objetos en structuredContent).
type (
	outTramites struct {
		Tramites []TramiteResumen `json:"tramites"`
	}
	outCategorias struct {
		Categorias []Categoria `json:"categorias"`
	}
	outServicios struct {
		Servicios []ServicioTurno `json:"servicios"`
	}
	outCupos struct {
		Cupos []Cupo `json:"cupos"`
	}

	// Confirmacion es la respuesta de una acción que cambia algo.
	// Si RequiereConfirmacion es true, todavía no se hizo nada.
	outReclamo struct {
		RequiereConfirmacion bool     `json:"requiere_confirmacion"`
		Resumen              string   `json:"resumen"`
		Reclamo              *Reclamo `json:"reclamo,omitempty"`
	}
	outTurno struct {
		RequiereConfirmacion bool   `json:"requiere_confirmacion"`
		Resumen              string `json:"resumen"`
		Turno                *Turno `json:"turno,omitempty"`
	}
	outExpediente struct {
		RequiereConfirmacion bool        `json:"requiere_confirmacion"`
		Resumen              string      `json:"resumen"`
		Expediente           *Expediente `json:"expediente,omitempty"`
	}
)

const textoConfirmacion = "No se hizo nada todavía. Mostrale este resumen al vecino y, si confirma, volvé a llamar con confirmado=true."

// NuevoServidor arma un servidor MCP que expone el backend con el perfil municipal.
func NuevoServidor(b Backend, nombre string) *mcp.Server {
	s := mcp.NewServer(&mcp.Implementation{Name: nombre, Version: Version}, &mcp.ServerOptions{
		Instructions: "Servidor de trámites de un municipio (perfil MCP municipal " + Version + "). " +
			"Las acciones que cambian algo (crear reclamo, reservar o cancelar turno, iniciar trámite) " +
			"primero devuelven un resumen sin hacer nada; solo se ejecutan con confirmado=true después de que el vecino dijo que sí.",
	})
	c := b.Capacidades()

	mcp.AddTool(s, &mcp.Tool{Name: HInfo, Description: "Datos del municipio: contacto, horarios y qué funciones ofrece por este canal.", Annotations: soloLectura},
		func(ctx context.Context, _ *mcp.CallToolRequest, _ inVacio) (*mcp.CallToolResult, Municipio, error) {
			m, err := b.Info(ctx)
			if err == nil {
				m.Funciones = c.Lista()
			}
			return nil, m, err
		})

	if c.Tramites {
		mcp.AddTool(s, &mcp.Tool{Name: HBuscarTramites, Description: "Busca trámites del municipio por palabras clave. Texto vacío lista todos.", Annotations: soloLectura},
			func(ctx context.Context, _ *mcp.CallToolRequest, in inBuscar) (*mcp.CallToolResult, outTramites, error) {
				l, err := b.BuscarTramites(ctx, in.Texto)
				return nil, outTramites{Tramites: nn(l)}, err
			})
		mcp.AddTool(s, &mcp.Tool{Name: HVerTramite, Description: "Ficha completa de un trámite: requisitos, costo, plazo, dónde se hace y si se puede iniciar online.", Annotations: soloLectura},
			func(ctx context.Context, _ *mcp.CallToolRequest, in inID) (*mcp.CallToolResult, Tramite, error) {
				t, err := b.VerTramite(ctx, in.ID)
				return nil, t, err
			})
	}
	if c.IniciarTramites {
		mcp.AddTool(s, &mcp.Tool{Name: HIniciarTramite, Description: "Inicia un trámite online y abre un expediente. Pide confirmación antes de presentarlo.", Annotations: escritura},
			func(ctx context.Context, _ *mcp.CallToolRequest, in inIniciar) (*mcp.CallToolResult, outExpediente, error) {
				if err := validarVecino(in.Vecino); err != nil {
					return nil, outExpediente{}, err
				}
				t, err := b.VerTramite(ctx, in.TramiteID)
				if err != nil {
					return nil, outExpediente{}, err
				}
				if !t.Online {
					return nil, outExpediente{}, fmt.Errorf("el trámite %q no se puede iniciar online; se hace en: %s", t.Nombre, t.Donde)
				}
				for _, f := range t.Campos {
					if f.Obligatorio && strings.TrimSpace(in.Datos[f.Nombre]) == "" {
						return nil, outExpediente{}, fmt.Errorf("falta el dato %q (%s)", f.Nombre, f.Etiqueta)
					}
				}
				if !in.Confirmado {
					return nil, outExpediente{RequiereConfirmacion: true, Resumen: fmt.Sprintf(
						"Iniciar el trámite %q a nombre de %s (DNI %s). Costo: %s. %s", t.Nombre, in.Vecino.Nombre, in.Vecino.DNI, siVacio(t.Costo, "sin costo informado"), textoConfirmacion)}, nil
				}
				e, err := b.IniciarTramite(ctx, in.NuevoTramite)
				if err != nil {
					return nil, outExpediente{}, err
				}
				return nil, outExpediente{Resumen: "Trámite iniciado. Guardá el número de expediente para seguirlo.", Expediente: &e}, nil
			})
	}
	if c.Expedientes {
		mcp.AddTool(s, &mcp.Tool{Name: HConsultarExpediente, Description: "Estado y recorrido de un expediente. Pide el número y el DNI del titular.", Annotations: soloLectura},
			func(ctx context.Context, _ *mcp.CallToolRequest, in inExpediente) (*mcp.CallToolResult, Expediente, error) {
				if in.DNI == "" {
					return nil, Expediente{}, errors.New("hace falta el DNI del titular")
				}
				e, err := b.ConsultarExpediente(ctx, strings.TrimSpace(in.Numero), soloDigitos(in.DNI))
				return nil, e, err
			})
	}
	if c.Reclamos {
		mcp.AddTool(s, &mcp.Tool{Name: HCategorias, Description: "Tipos de reclamo que recibe el municipio (bache, luminaria, residuos, etc.).", Annotations: soloLectura},
			func(ctx context.Context, _ *mcp.CallToolRequest, _ inVacio) (*mcp.CallToolResult, outCategorias, error) {
				l, err := b.CategoriasReclamo(ctx)
				return nil, outCategorias{Categorias: nn(l)}, err
			})
		mcp.AddTool(s, &mcp.Tool{Name: HCrearReclamo, Description: "Carga un reclamo del vecino. Pide confirmación antes de enviarlo.", Annotations: escritura},
			func(ctx context.Context, _ *mcp.CallToolRequest, in inCrearReclamo) (*mcp.CallToolResult, outReclamo, error) {
				if err := validarVecino(in.Vecino); err != nil {
					return nil, outReclamo{}, err
				}
				if strings.TrimSpace(in.Descripcion) == "" || strings.TrimSpace(in.Direccion) == "" {
					return nil, outReclamo{}, errors.New("hacen falta la descripción y la dirección")
				}
				if !in.Confirmado {
					return nil, outReclamo{RequiereConfirmacion: true, Resumen: fmt.Sprintf(
						"Reclamo de tipo %q en %s: %q, a nombre de %s. %s", in.Categoria, in.Direccion, in.Descripcion, in.Vecino.Nombre, textoConfirmacion)}, nil
				}
				in.Vecino.DNI = soloDigitos(in.Vecino.DNI)
				r, err := b.CrearReclamo(ctx, in.NuevoReclamo)
				if err != nil {
					return nil, outReclamo{}, err
				}
				return nil, outReclamo{Resumen: "Reclamo cargado. Guardá el número para seguirlo.", Reclamo: &r}, nil
			})
		mcp.AddTool(s, &mcp.Tool{Name: HConsultarReclamo, Description: "Estado e historial de un reclamo por su número.", Annotations: soloLectura},
			func(ctx context.Context, _ *mcp.CallToolRequest, in inReclamoNumero) (*mcp.CallToolResult, Reclamo, error) {
				r, err := b.ConsultarReclamo(ctx, strings.TrimSpace(in.Numero))
				return nil, r, err
			})
	}
	if c.Turnos {
		mcp.AddTool(s, &mcp.Tool{Name: HServicios, Description: "Servicios donde se puede sacar turno (licencias, castraciones, etc.).", Annotations: soloLectura},
			func(ctx context.Context, _ *mcp.CallToolRequest, _ inVacio) (*mcp.CallToolResult, outServicios, error) {
				l, err := b.ServiciosTurnos(ctx)
				return nil, outServicios{Servicios: nn(l)}, err
			})
		mcp.AddTool(s, &mcp.Tool{Name: HTurnosDisponibles, Description: "Cupos libres de un servicio entre dos fechas.", Annotations: soloLectura},
			func(ctx context.Context, _ *mcp.CallToolRequest, in inDisponibles) (*mcp.CallToolResult, outCupos, error) {
				l, err := b.TurnosDisponibles(ctx, in.ServicioID, in.Desde, in.Hasta)
				return nil, outCupos{Cupos: nn(l)}, err
			})
		mcp.AddTool(s, &mcp.Tool{Name: HReservarTurno, Description: "Reserva un turno. Pide confirmación antes de reservar.", Annotations: escritura},
			func(ctx context.Context, _ *mcp.CallToolRequest, in inReservar) (*mcp.CallToolResult, outTurno, error) {
				if err := validarVecino(in.Vecino); err != nil {
					return nil, outTurno{}, err
				}
				if !in.Confirmado {
					return nil, outTurno{RequiereConfirmacion: true, Resumen: fmt.Sprintf(
						"Turno de %q el %s a nombre de %s (DNI %s). %s", in.ServicioID, in.Inicio, in.Vecino.Nombre, in.Vecino.DNI, textoConfirmacion)}, nil
				}
				in.Vecino.DNI = soloDigitos(in.Vecino.DNI)
				t, err := b.ReservarTurno(ctx, in.NuevaReserva)
				if err != nil {
					return nil, outTurno{}, err
				}
				return nil, outTurno{Resumen: "Turno reservado.", Turno: &t}, nil
			})
		mcp.AddTool(s, &mcp.Tool{Name: HCancelarTurno, Description: "Cancela un turno con su código y el DNI. Pide confirmación.", Annotations: baja},
			func(ctx context.Context, _ *mcp.CallToolRequest, in inCancelar) (*mcp.CallToolResult, outTurno, error) {
				if !in.Confirmado {
					return nil, outTurno{RequiereConfirmacion: true, Resumen: fmt.Sprintf("Cancelar el turno %s. %s", in.Codigo, textoConfirmacion)}, nil
				}
				t, err := b.CancelarTurno(ctx, strings.TrimSpace(in.Codigo), soloDigitos(in.DNI))
				if err != nil {
					return nil, outTurno{}, err
				}
				return nil, outTurno{Resumen: "Turno cancelado.", Turno: &t}, nil
			})
	}
	return s
}

// Handler devuelve un http.Handler MCP (transporte streamable HTTP, sin estado
// de sesión del lado del servidor, apto para varias réplicas detrás de un balanceador).
func Handler(s *mcp.Server) http.Handler {
	return mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return s },
		&mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true})
}

func validarVecino(v Vecino) error {
	if strings.TrimSpace(v.Nombre) == "" {
		return errors.New("falta el nombre del vecino")
	}
	if d := soloDigitos(v.DNI); len(d) < 7 || len(d) > 8 {
		return errors.New("el DNI tiene que tener 7 u 8 dígitos")
	}
	return nil
}

var noDigito = regexp.MustCompile(`\D`)

func soloDigitos(s string) string { return noDigito.ReplaceAllString(s, "") }

func siVacio(s, def string) string {
	if strings.TrimSpace(s) == "" {
		return def
	}
	return s
}

func nn[T any](l []T) []T {
	if l == nil {
		return []T{}
	}
	return l
}
