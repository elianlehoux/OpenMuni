package perfil

import (
	"context"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"openmuni/internal/dominio"
)

// Recetas: prompts MCP con los pasos de las gestiones más comunes. Un cliente
// puede ofrecerlas como accesos directos ("hacer un reclamo") y el modelo
// recibe el paso a paso correcto en lugar de improvisarlo.

type receta struct {
	prompt *mcp.Prompt
	texto  func(args map[string]string) string
	activa func(Capacidades) bool
}

var recetas = []receta{
	{
		prompt: &mcp.Prompt{Name: "hacer_un_reclamo", Title: "Hacer un reclamo",
			Description: "Guía para cargar un reclamo (bache, luminaria, basura, árbol) y darle al vecino su número y clave.",
			Arguments:   []*mcp.PromptArgument{{Name: "problema", Title: "Qué pasa", Description: "lo que cuenta el vecino, si ya lo dijo"}}},
		activa: func(c Capacidades) bool { return c.Reclamos },
		texto: func(a map[string]string) string {
			return conProblema(a["problema"]) + `Ayudame a hacer un reclamo al organismo:
1. Usá listar_categorias_reclamo y elegí la categoría que corresponda; si dudás entre dos, preguntame.
2. Pedime la dirección (calle y altura o una referencia) y una descripción breve. Mis datos de contacto son opcionales.
3. Llamá a crear_reclamo sin token y leeme el resumen tal cual.
4. Solo si digo que sí, llamá de nuevo con los mismos datos y el token_confirmacion.
5. Dame el número y la clave de seguimiento y recordame guardarlos.`
		},
	},
	{
		prompt: &mcp.Prompt{Name: "sacar_un_turno", Title: "Sacar un turno",
			Description: "Guía para reservar un turno: servicio, horario libre, confirmación y comprobante.",
			Arguments:   []*mcp.PromptArgument{{Name: "servicio", Title: "Para qué", Description: "para qué es el turno (licencia, castración, etc.), si ya lo dijo"}}},
		activa: func(c Capacidades) bool { return c.Turnos },
		texto: func(a map[string]string) string {
			s := ""
			if v := limpio(a["servicio"]); v != "" {
				s = "Quiero un turno para: " + v + ".\n"
			}
			return s + `Ayudame a sacar un turno:
1. Usá listar_servicios_turnos para elegir el servicio y, si hay un trámite detrás, ver_tramite para saber qué tengo que llevar.
2. Usá turnos_disponibles y ofreceme dos o tres horarios leyendo el campo "texto" de cada cupo.
3. Pedime nombre y DNI de quien va al turno.
4. Llamá a reservar_turno sin token y leeme el resumen. Solo si digo que sí, llamá de nuevo con el token_confirmacion.
5. Dame el código, la clave de seguimiento y qué tengo que llevar.`
		},
	},
	{
		prompt: &mcp.Prompt{Name: "seguir_mi_tramite", Title: "Seguir mi trámite o reclamo",
			Description: "Guía para consultar el estado de un expediente, reclamo o turno con el número y la clave.",
			Arguments:   []*mcp.PromptArgument{{Name: "numero", Title: "Número", Description: "número de reclamo, expediente o turno, si lo tiene"}}},
		activa: func(c Capacidades) bool { return c.Reclamos || c.Expedientes },
		texto: func(a map[string]string) string {
			s := ""
			if v := limpio(a["numero"]); v != "" {
				s = "Mi número es " + v + ".\n"
			}
			return s + `Quiero saber cómo va mi gestión:
1. Si el número empieza con REC, usá consultar_reclamo; si empieza con EXP, consultar_expediente.
2. Pedime la clave de seguimiento (o el DNI del titular). Sin clave, de un reclamo solo se ve el estado.
3. Contame el estado y el último movimiento en palabras simples, sin inventar plazos.
4. Si algo no coincide, pedime que revise el comprobante; no pruebes combinaciones.`
		},
	},
	{
		prompt: &mcp.Prompt{Name: "que_necesito_para", Title: "Qué necesito para un trámite",
			Description: "Busca un trámite con las palabras del vecino y explica requisitos, costo y dónde se hace.",
			Arguments:   []*mcp.PromptArgument{{Name: "tramite", Title: "Trámite", Description: "lo que quiere hacer, con sus palabras (por ejemplo 'renovar el carnet')", Required: true}}},
		activa: func(c Capacidades) bool { return c.Tramites },
		texto: func(a map[string]string) string {
			return "Quiero saber qué necesito para: " + siVacio(limpio(a["tramite"]), "un trámite") + `.
1. Usá buscar_tramites con esas mismas palabras; si no hay resultados, mirá "sugerencias" y preguntame cuál es.
2. Con ver_tramite explicame los requisitos como lista, el costo, el plazo y dónde se hace.
3. Decime si se puede iniciar online o si hace falta turno, y ofrecé hacerlo.
4. No agregues requisitos que no estén en la ficha. Si algo se paga, explicá dónde, pero no pagues ni pidas datos de tarjeta.`
		},
	},
	{
		prompt: &mcp.Prompt{Name: "modo_simple", Title: "Hablar simple",
			Description: "Pide respuestas cortas y en lenguaje llano, una pregunta por vez (adultos mayores, lectura fácil)."},
		activa: func(Capacidades) bool { return true },
		texto: func(map[string]string) string {
			return `Hablame simple: frases cortas, sin siglas ni palabras técnicas, una sola pregunta por vez.
Antes de hacer algo en mi nombre, contame qué vas a hacer y esperá que diga que sí.
Al final, repetime el número y la clave de seguimiento para que los anote.`
		},
	},
}

// limpio acota lo que llega como argumento de una receta: una línea corta,
// sin caracteres de control.
func limpio(s string) string {
	v, err := dominio.Linea("argumento", s, false, dominio.MaxBusqueda)
	if err != nil {
		r := []rune(strings.TrimSpace(s))
		if len(r) > dominio.MaxBusqueda {
			r = r[:dominio.MaxBusqueda]
		}
		v, _ = dominio.Linea("argumento", string(r), false, dominio.MaxBusqueda)
	}
	return v
}

func conProblema(p string) string {
	if v := limpio(p); v != "" {
		return "Lo que pasa: " + v + ".\n"
	}
	return ""
}

// agregarRecetas publica las recetas que tienen sentido para las capacidades
// del organismo.
func agregarRecetas(s *mcp.Server, c Capacidades) {
	for _, r := range recetas {
		if !r.activa(c) {
			continue
		}
		s.AddPrompt(r.prompt, func(_ context.Context, req *mcp.GetPromptRequest) (*mcp.GetPromptResult, error) {
			var args map[string]string
			if req != nil && req.Params != nil {
				args = req.Params.Arguments
			}
			return &mcp.GetPromptResult{Description: r.prompt.Description, Messages: []*mcp.PromptMessage{
				{Role: "user", Content: &mcp.TextContent{Text: r.texto(args)}},
			}}, nil
		})
	}
}

// Recetas devuelve los nombres de las recetas que publica un organismo con
// estas capacidades.
func Recetas(c Capacidades) []string {
	var l []string
	for _, r := range recetas {
		if r.activa(c) {
			l = append(l, r.prompt.Name)
		}
	}
	return l
}
