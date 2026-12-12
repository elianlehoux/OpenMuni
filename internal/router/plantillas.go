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
		descripcion: "Tipos de reclamo que recibe el organismo (bache, luminaria, residuos, etc.), con el plazo de resolución si lo publica. Usá el id de la categoría al crear el reclamo. " +
			"Si una categoría trae deriva_a, ese problema no lo atiende el organismo: dale al vecino el contacto que viene ahí y no cargues el reclamo.",
		clase:       lectura, funcion: "recibir reclamos en línea",
		queHacer: "Hacé el reclamo por teléfono o en persona; info_municipio tiene el contacto.", sugerida: perfil.HInfo,
	},
	perfil.HCrearReclamo: {
		titulo:      "Hacer un reclamo",
		descripcion: "Carga un reclamo del vecino (bache, luminaria, residuos, etc.) con la categoría de listar_categorias_reclamo. Acepta hasta 3 enlaces https a fotos que el vecino ya subió. " +
			"Si la vista previa trae similares (el mismo problema reclamado cerca), preguntale al vecino si es el mismo: si lo es, usá sumarse_a_reclamo en vez de cargar uno repetido.",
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
		perfil.HCrearReclamo, perfil.HConsultarReclamo, perfil.HReservarTurno, perfil.HCancelarTurno,
		// Servicios al vecino (perfil 0.3).
		perfil.HResponderObs, perfil.HSumarseReclamo, perfil.HReabrirReclamo, perfil.HCalificarReclamo, perfil.HConsultarTurno,
		perfil.HReprogramarTurno, perfil.HDondeHago, perfil.HContactoArea, perfil.HFarmacias, perfil.HRecoleccion, perfil.HAvisos,
		perfil.HRegistrarMascota, perfil.HMascotaPerdida}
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

// plantillasServicios: servicios al vecino (perfil 0.3). Cada una dice qué
// pedirle al vecino y qué no hacer nunca.
var plantillasServicios = map[string]plantilla{
	perfil.HAvisos: {
		titulo: "Avisos vigentes",
		descripcion: "Cortes, obras, cambios de recolección, eventos y alertas vigentes del organismo. Se puede filtrar por zona o barrio y por tipo. " +
			"No pide identidad. Contale al vecino solo los que le tocan; no inventes fechas ni zonas que no vengan en el aviso.",
		clase: lectura, funcion: "avisos a los vecinos",
		queHacer: "Buscá las novedades en el sitio oficial o las redes del organismo.",
	},
	perfil.HDondeHago: {
		titulo: "Dónde se hace un trámite",
		descripcion: "Dice en qué oficina se hace algo (dirección, horario, teléfono, accesibilidad) a partir de lo que el vecino quiere hacer, en sus palabras. " +
			"No pide identidad. Si no hay coincidencias, pedile al vecino que lo diga de otra forma; no adivines una oficina.",
		clase: lectura, funcion: "información de oficinas",
		queHacer: "Pedile el contacto al organismo con info_municipio.", sugerida: perfil.HInfo,
	},
	perfil.HContactoArea: {
		titulo: "Teléfonos y guardias",
		descripcion: "Teléfonos de emergencia, guardias y contacto de un área (alumbrado, zoonosis, obras sanitarias...). Sin área devuelve las emergencias y los teléfonos generales. " +
			"Si el vecino describe una emergencia (incendio, accidente, persona en riesgo), dale primero el número de emergencias y no sigas con trámites.",
		clase: lectura, funcion: "teléfonos útiles",
		queHacer: "Pedile el contacto al organismo con info_municipio; en una emergencia, 911.", sugerida: perfil.HInfo,
	},
	perfil.HFarmacias: {
		titulo: "Farmacias de turno",
		descripcion: "Farmacias de turno de un día (por defecto, las de ahora) con dirección, teléfono y horario. No pide identidad. " +
			"Decile al vecino que confirme por teléfono antes de ir; no recomiendes medicamentos.",
		clase: lectura, funcion: "farmacias de turno",
		queHacer: "Consultá el colegio de farmacéuticos o el sitio oficial del organismo.",
	},
	perfil.HRecoleccion: {
		titulo: "Qué día pasa la basura",
		descripcion: "Días y horarios de recolección por dirección (calle y altura) o por barrio, con los cambios por feriado de la próxima semana y un enlace al calendario. " +
			"Pedile al vecino la calle y la altura o el barrio; no hace falta el nombre ni el DNI. Si dice que no encuentra la zona, pedile el barrio.",
		clase: lectura, funcion: "horarios de recolección",
		queHacer: "Consultá los horarios en el sitio oficial o por teléfono; info_municipio tiene el contacto.", sugerida: perfil.HInfo,
	},
	perfil.HSumarseReclamo: {
		titulo: "Sumarse a un reclamo",
		descripcion: "Suma al vecino a un reclamo abierto de otro vecino por el mismo problema (por ejemplo, el que vino en similares al crear un reclamo), en vez de cargar uno repetido. " +
			"Pedile su nombre y DNI, y email o teléfono solo si quiere avisos. Preguntale antes si es el mismo problema; no lo sumes por tu cuenta. " +
			"No le muestres al vecino datos del otro reclamo que no vengan en la respuesta.",
		clase: escritura, funcion: "sumarse a reclamos",
		queHacer: "Cargá un reclamo nuevo con crear_reclamo.", sugerida: perfil.HCrearReclamo,
	},
	perfil.HReabrirReclamo: {
		titulo: "Reabrir un reclamo",
		descripcion: "Reabre un reclamo cerrado hace menos de 15 días si el problema sigue. Pide el número, la clave_seguimiento (o el DNI del titular) y el motivo en palabras del vecino. " +
			"No lo reabras si el vecino no dijo que el problema sigue; si pasó el plazo, ofrecé cargar un reclamo nuevo.",
		clase: escritura, funcion: "reabrir reclamos",
		queHacer: "Cargá un reclamo nuevo con crear_reclamo.", sugerida: perfil.HCrearReclamo,
	},
	perfil.HCalificarReclamo: {
		titulo: "Calificar la atención de un reclamo",
		descripcion: "Califica de 1 a 5 cómo se resolvió un reclamo cerrado, con un comentario opcional. Una sola vez por reclamo. Pide el número y la clave_seguimiento (o el DNI del titular). " +
			"El puntaje lo elige el vecino: no lo pongas vos.",
		clase: escritura, funcion: "calificar reclamos",
		queHacer: "La opinión se puede dejar por teléfono; info_municipio tiene el contacto.", sugerida: perfil.HInfo,
	},
	perfil.HConsultarTurno: {
		titulo: "Ver un turno",
		descripcion: "Cuándo y dónde es un turno, qué llevar, para quién es y hasta cuándo se puede cancelar o reprogramar. Pide el código y la clave_seguimiento (o el DNI con el que se reservó). " +
			"No pruebes códigos ni DNI al azar.",
		clase: lectura, funcion: "consultar turnos",
		queHacer: "Consultá el turno por teléfono; info_municipio tiene el contacto.", sugerida: perfil.HInfo,
	},
	perfil.HReprogramarTurno: {
		titulo: "Cambiar el horario de un turno",
		descripcion: "Mueve un turno a otro horario libre del mismo servicio sin perder el lugar: si el nuevo horario no se puede, el turno queda como estaba. " +
			"Pide el código, la clave_seguimiento (o el DNI) y nuevo_inicio, de buscar_turnos o turnos_disponibles. No canceles y reserves de nuevo para cambiar un horario.",
		clase: escritura, funcion: "reprogramar turnos",
		queHacer: "Cancelá el turno con cancelar_turno y sacá otro, o llamá al organismo.", sugerida: perfil.HCancelarTurno,
	},
	perfil.HBuscarTurnos: {
		titulo: "Buscar turnos que le sirvan",
		descripcion: "Los primeros turnos libres de un servicio que le sirven al vecino: a la mañana o a la tarde, ciertos días de la semana, desde una fecha. " +
			"Preguntale qué le conviene antes de buscar y ofrecele dos o tres opciones; no reserves ninguna sin que elija.",
		clase: lectura, funcion: "dar turnos en línea",
		queHacer: "Usá turnos_disponibles.", sugerida: perfil.HTurnosDisponibles,
	},
	perfil.HResponderObs: {
		titulo: "Responder una observación",
		descripcion: "Responde la observación pendiente de un expediente (lo que el área le pidió corregir o agregar) con texto y enlaces https a documentos que el vecino ya subió; el expediente vuelve a revisión. " +
			"Pide el número y la clave_seguimiento (o el DNI del titular). Leele antes la observación con consultar_expediente; no inventes documentos ni respondas lo que el vecino no dijo.",
		clase: escritura, funcion: "responder observaciones de expedientes",
		queHacer: "Respondé la observación en la mesa de entradas del organismo; info_municipio tiene el contacto.", sugerida: perfil.HInfo,
	},
	perfil.HRegistrarMascota: {
		titulo: "Registrar una mascota",
		descripcion: "Inscribe un perro o gato a nombre del vecino. Pedile nombre y DNI del responsable y los datos de la mascota (nombre, especie; raza, sexo, castrada, antirrábica y chip si los sabe). " +
			"No completes datos que el vecino no dijo. Devuelve el id de la mascota y una clave: sirven para reportarla si se pierde y para sacarle turno.",
		clase: escritura, funcion: "registro de mascotas",
		queHacer: "Registrala en Zoonosis; info_municipio tiene el contacto.", sugerida: perfil.HInfo,
	},
	perfil.HMascotaPerdida: {
		titulo: "Reportar una mascota perdida",
		descripcion: "Publica una mascota perdida en la búsqueda pública. Pedile especie, señas, zona aproximada (barrio o esquina, nunca la dirección de la casa) y un teléfono o email de contacto. " +
			"El contacto se muestra solo si el vecino lo autoriza (mostrar_contacto=true); preguntáselo siempre y no lo pongas en true por tu cuenta. Si la mascota está registrada, usá mascota_id con su clave.",
		clase: escritura, funcion: "mascotas perdidas",
		queHacer: "Avisá en Zoonosis; info_municipio tiene el contacto.", sugerida: perfil.HInfo,
	},
	perfil.HMascotaHallada: {
		titulo: "Reportar una mascota encontrada",
		descripcion: "Publica una mascota encontrada para que su familia la ubique. Pedile especie, señas, zona aproximada y un contacto. " +
			"El contacto se muestra solo si el vecino lo autoriza (mostrar_contacto=true); si no, la familia llama a Zoonosis con el número del reporte. Antes, buscá con buscar_mascotas_perdidas si ya la reportaron.",
		clase: escritura, funcion: "mascotas perdidas",
		queHacer: "Avisá en Zoonosis; info_municipio tiene el contacto.", sugerida: perfil.HInfo,
	},
	perfil.HBuscarPerdidas: {
		titulo: "Buscar mascotas perdidas",
		descripcion: "Mascotas perdidas y encontradas de los últimos 90 días, por especie, zona o señas. No pide identidad. " +
			"Cada resultado dice cómo contactar: si no trae contacto, es por Zoonosis con el número del reporte. No pidas ni busques datos de quien reportó.",
		clase: lectura, funcion: "mascotas perdidas",
		queHacer: "Consultá en Zoonosis; info_municipio tiene el contacto.", sugerida: perfil.HInfo,
	},
}

func init() {
	for n, p := range plantillasServicios {
		plantillas[n] = p
	}
}
