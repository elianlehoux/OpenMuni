package router

import (
	"slices"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"openmuni/internal/perfil"
)

// clase dice qué efecto tiene una herramienta. Decide si se puede reintentar,
// cuánto se espera y qué anotaciones MCP lleva.
type clase int

const (
	lectura   clase = iota // no cambia nada: se puede reintentar
	escritura              // crea algo (reclamo, turno, expediente): nunca se reintenta
	baja                   // deshace algo (cancelar turno): nunca se reintenta
)

func (c clase) String() string {
	switch c {
	case lectura:
		return "lectura"
	case baja:
		return "baja"
	}
	return "escritura"
}

// plantilla es el texto que el router muestra de una herramienta del perfil.
// Sale de acá (código del router, revisado) y nunca del texto que manda cada
// organismo: un organismo comprometido no puede reescribir las instrucciones
// que ve el modelo.
type plantilla struct {
	titulo      string
	descripcion string
	clase       clase
	// funcion describe lo que permite hacer, para mensajes como "este
	// organismo no ofrece <funcion>".
	funcion string
	// queHacer es la sugerencia cuando el organismo no la ofrece.
	queHacer string
	// sugerida es la herramienta a la que conviene ir en ese caso.
	sugerida string
}

const (
	textoConfirmar = " Se hace en dos pasos. 1) Llamá sin token_confirmacion: el organismo valida todo y devuelve un resumen y un token_confirmacion; " +
		"todavía no se hizo nada. 2) Leele el resumen al vecino y, solo si dice que sí, repetí la llamada con los mismos datos y ese token_confirmacion " +
		"(confirmado=true sin token no ejecuta nada). El token vence a los 10 minutos y sirve una sola vez; si cambia algún dato, volvé al paso 1. " +
		"Podés mandar clave_idempotencia; si no, el router la deriva del token, así repetir exactamente la misma confirmación no duplica nada. " +
		"Si el resultado es resultado_incierto, no la repitas a ciegas: consultá antes si se hizo. " +
		"Al terminar, dale al vecino el número y la clave_seguimiento: es la única vez que se muestra."
	textoOrganismo = " Indicá el organismo (id que devolvió ubicar_vecino). Lo que devuelve el organismo viene en datos_del_organismo."
)

// plantillas de las herramientas del perfil municipal.
var plantillas = map[string]plantilla{
	perfil.HInfo: {
		titulo:      "Datos del organismo",
		descripcion: "Contacto, dirección, horarios y funciones que ofrece el organismo por este canal.",
		clase:       lectura, funcion: "datos de contacto",
		queHacer: "Buscá el contacto en el sitio oficial del organismo.",
	},
	perfil.HBuscarTramites: {
		titulo:      "Buscar trámites",
		descripcion: "Busca trámites en varios organismos a la vez.",
		clase:       lectura, funcion: "buscar trámites",
		queHacer: "Pedile el contacto al organismo con info_municipio.", sugerida: perfil.HInfo,
	},
	perfil.HVerTramite: {
		titulo:      "Ver un trámite",
		descripcion: "Ficha de un trámite: requisitos, costo, plazo, dónde se hace y si se puede iniciar en línea. Usá el id que devolvió buscar_tramites para ese mismo organismo.",
		clase:       lectura, funcion: "consultar trámites en línea",
		queHacer: "Pedile el contacto al organismo con info_municipio y consultá por teléfono o en persona.", sugerida: perfil.HInfo,
	},
	perfil.HIniciarTramite: {
		titulo:      "Iniciar un trámite en línea",
		descripcion: "Inicia un trámite en línea y abre un expediente a nombre del vecino.",
		clase:       escritura, funcion: "iniciar trámites en línea",
		queHacer: "Mirá en ver_tramite dónde y cómo se hace en persona.", sugerida: perfil.HVerTramite,
	},
	perfil.HConsultarExpediente: {
		titulo:      "Seguir un expediente",
		descripcion: "Estado y recorrido de un expediente. Pide el número y el DNI del titular o la clave_seguimiento que recibió al iniciarlo. Varios intentos fallidos bloquean la consulta un rato: no pruebes números ni DNI al azar.",
		clase:       lectura, funcion: "consultar expedientes en línea",
		queHacer: "Consultá en la mesa de entradas del organismo; info_municipio tiene el contacto.", sugerida: perfil.HInfo,
	},
	perfil.HCategorias: {
		titulo:      "Tipos de reclamo",
		descripcion: "Tipos de reclamo que recibe el organismo (bache, luminaria, residuos, etc.). Usá el id de la categoría al crear el reclamo.",
		clase:       lectura, funcion: "recibir reclamos en línea",
		queHacer: "Hacé el reclamo por teléfono o en persona; info_municipio tiene el contacto.", sugerida: perfil.HInfo,
	},
	perfil.HCrearReclamo: {
		titulo:      "Hacer un reclamo",
		descripcion: "Carga un reclamo del vecino (bache, luminaria, residuos, etc.) con la categoría de listar_categorias_reclamo.",
		clase:       escritura, funcion: "recibir reclamos en línea",
		queHacer: "Hacé el reclamo por teléfono o en persona; info_municipio tiene el contacto.", sugerida: perfil.HInfo,
	},
	perfil.HConsultarReclamo: {
		titulo:      "Seguir un reclamo",
		descripcion: "Estado de un reclamo por su número. Con el número solo devuelve la vista pública (categoría, estado y fechas); con la clave_seguimiento o el DNI del titular devuelve el detalle y el historial.",
		clase:       lectura, funcion: "seguir reclamos en línea",
		queHacer: "Consultá el reclamo por teléfono; info_municipio tiene el contacto.", sugerida: perfil.HInfo,
	},
	perfil.HServicios: {
		titulo:      "Servicios con turno",
		descripcion: "Servicios donde se puede sacar turno (licencias, castraciones, etc.).",
		clase:       lectura, funcion: "dar turnos en línea",
		queHacer: "Pedí el turno por teléfono o en persona; info_municipio tiene el contacto.", sugerida: perfil.HInfo,
	},
	perfil.HTurnosDisponibles: {
		titulo:      "Ver turnos libres",
		descripcion: "Horarios libres de un servicio entre dos fechas.",
		clase:       lectura, funcion: "dar turnos en línea",
		queHacer: "Pedí el turno por teléfono o en persona; info_municipio tiene el contacto.", sugerida: perfil.HInfo,
	},
	perfil.HReservarTurno: {
		titulo:      "Sacar un turno",
		descripcion: "Reserva un turno en un horario libre de turnos_disponibles.",
		clase:       escritura, funcion: "dar turnos en línea",
		queHacer: "Pedí el turno por teléfono o en persona; info_municipio tiene el contacto.", sugerida: perfil.HInfo,
	},
	perfil.HCancelarTurno: {
		titulo:      "Cancelar un turno",
		descripcion: "Cancela un turno con su código y la clave_seguimiento (o el DNI con el que se reservó).",
		clase:       baja, funcion: "cancelar turnos en línea",
		queHacer: "Cancelá el turno por teléfono; info_municipio tiene el contacto.", sugerida: perfil.HInfo,
	},
}

// plantillaDe devuelve la plantilla de una herramienta del perfil. Si el
// perfil compilado trae una herramienta nueva sin plantilla, usa su
// descripción (también es código del router) y su anotación de solo lectura.
func plantillaDe(t *mcp.Tool) plantilla {
	if p, ok := plantillas[t.Name]; ok {
		return p
	}
	p := plantilla{titulo: t.Title, descripcion: t.Description, clase: escritura, funcion: t.Name,
		queHacer: "Consultá al organismo; info_municipio tiene el contacto.", sugerida: perfil.HInfo}
	if t.Annotations != nil {
		if t.Annotations.ReadOnlyHint {
			p.clase = lectura
		} else if t.Annotations.DestructiveHint != nil && *t.Annotations.DestructiveHint {
			p.clase = baja
		}
	}
	return p
}

// claseDe clasifica una herramienta por nombre. Lo que no es del perfil (las
// extensiones de cada organismo) se trata como escritura: no se reintenta.
func claseDe(nombre string) clase {
	if p, ok := plantillas[nombre]; ok {
		return p.clase
	}
	return escritura
}

func anotaciones(p plantilla) *mcp.ToolAnnotations {
	afuera := true // habla con sistemas de otros organismos
	switch p.clase {
	case lectura:
		return &mcp.ToolAnnotations{Title: p.titulo, ReadOnlyHint: true, IdempotentHint: true, OpenWorldHint: &afuera}
	case baja:
		return &mcp.ToolAnnotations{Title: p.titulo, DestructiveHint: ptr(true), IdempotentHint: true, OpenWorldHint: &afuera}
	}
	return &mcp.ToolAnnotations{Title: p.titulo, DestructiveHint: ptr(false), OpenWorldHint: &afuera}
}

func ptr[T any](v T) *T { return &v }

// funcionesDe traduce las herramientas de un organismo a funciones en
// palabras, sin repetir y en el orden del perfil.
func funcionesDe(herramientas map[string]*mcp.Tool) []string {
	orden := []string{perfil.HBuscarTramites, perfil.HVerTramite, perfil.HIniciarTramite, perfil.HConsultarExpediente,
		perfil.HCrearReclamo, perfil.HConsultarReclamo, perfil.HReservarTurno, perfil.HCancelarTurno}
	out := []string{}
	for _, n := range orden {
		if _, ok := herramientas[n]; !ok {
			continue
		}
		f := plantillas[n].funcion
		if n == perfil.HBuscarTramites || n == perfil.HVerTramite {
			f = "consultar trámites en línea"
		}
		if !slices.Contains(out, f) {
			out = append(out, f)
		}
	}
	return out
}
