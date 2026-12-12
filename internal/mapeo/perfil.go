package mapeo

// Lo que el generador sabe del perfil MCP municipal: qué operación busca,
// con qué palabras suele aparecer en un sistema existente, y cómo se llaman
// habitualmente los campos. Es conocimiento de dominio, no de un proveedor.

type specCampo struct {
	Campo     string
	Sinonimos []string
	Tipo      string // texto, bool, lista
}

type specOp struct {
	Nombre    string
	Metodo    string
	Grupos    [][]string // cada grupo tiene que aparecer en la ruta, el operationId o el resumen
	Lista     bool
	ParamRuta string // variable del perfil que va en el parámetro final de la ruta
	Consulta  string // variable del perfil que va como parámetro de búsqueda
	Campos    []specCampo
	Cuerpo    []specCampo // POST: variable del perfil -> campo del sistema
}

var (
	gTramite = []string{"tramite", "catalogo", "guia", "procedimiento", "gestion"}
	gReclamo = []string{"incidencia", "reclamo", "denuncia", "solicitud", "queja", "pedido"}
	gTipo    = []string{"tipo", "categoria", "rubro", "motivo", "clase"}

	cID     = specCampo{"id", []string{"id", "codigo", "cod", "clave", "identificador"}, "texto"}
	cNombre = specCampo{"nombre", []string{"nombre", "titulo", "denominacion"}, "texto"}
	cArea   = specCampo{"area", []string{"area", "dependencia", "oficina", "secretaria", "reparticion"}, "texto"}
	cOnline = specCampo{"online", []string{"online", "web", "digital", "en_linea", "virtual"}, "bool"}

	camposReclamo = []specCampo{
		{"numero", []string{"numero", "nro", "num", "id", "codigo"}, "texto"},
		{"categoria", []string{"tipo", "categoria", "rubro", "motivo"}, "texto"},
		{"descripcion", []string{"texto", "descripcion", "detalle", "observacion"}, "texto"},
		{"direccion", []string{"ubicacion", "direccion", "domicilio", "calle", "lugar"}, "texto"},
		{"estado", []string{"estado", "situacion", "status"}, "texto"},
		{"creado", []string{"fecha_alta", "alta", "fecha", "creado", "fecha_creacion"}, "texto"},
	}
)

var specs = []specOp{
	{Nombre: "buscar_tramites", Metodo: "GET", Grupos: [][]string{gTramite}, Lista: true, Consulta: "texto",
		Campos: []specCampo{cID, cNombre, cArea, cOnline}},
	{Nombre: "ver_tramite", Metodo: "GET", Grupos: [][]string{gTramite}, ParamRuta: "id",
		Campos: []specCampo{cID, cNombre, cArea, cOnline,
			{"descripcion", []string{"descripcion", "detalle", "observacion"}, "texto"},
			{"requisitos", []string{"requisitos", "requisito", "documentacion"}, "lista"},
			{"costo", []string{"costo", "arancel", "precio", "tasa", "importe", "monto"}, "texto"},
			{"plazo", []string{"plazo", "demora", "tiempo", "duracion"}, "texto"},
			{"donde", []string{"donde", "lugar", "ubicacion", "sede"}, "texto"},
		}},
	{Nombre: "listar_categorias_reclamo", Metodo: "GET", Grupos: [][]string{gTipo, gReclamo}, Lista: true,
		Campos: []specCampo{
			{"id", []string{"id", "codigo", "cod", "clave"}, "texto"},
			{"nombre", []string{"nombre", "desc", "descripcion", "titulo"}, "texto"},
		}},
	{Nombre: "crear_reclamo", Metodo: "POST", Grupos: [][]string{gReclamo},
		Campos: camposReclamo,
		Cuerpo: []specCampo{
			{"categoria", []string{"tipo", "categoria", "rubro", "motivo", "cod_tipo"}, "texto"},
			{"descripcion", []string{"texto", "descripcion", "detalle", "observacion"}, "texto"},
			{"direccion", []string{"ubicacion", "direccion", "domicilio", "calle", "lugar"}, "texto"},
			{"vecino.nombre", []string{"nom", "nombre", "apellido_nombre", "solicitante"}, "texto"},
			{"vecino.dni", []string{"doc", "dni", "documento", "nro_documento"}, "texto"},
			{"vecino.email", []string{"email", "mail", "correo"}, "texto"},
			{"vecino.telefono", []string{"telefono", "tel", "celular"}, "texto"},
		}},
	{Nombre: "consultar_reclamo", Metodo: "GET", Grupos: [][]string{gReclamo}, ParamRuta: "numero",
		Campos: camposReclamo},
}

// Estados del perfil y cómo suelen llamarse en los sistemas.
var estadosReclamo = map[string][]string{
	"recibido":  {"pendiente", "recibido", "nuevo", "ingresado", "abierto"},
	"asignado":  {"asignado", "derivado"},
	"en_curso":  {"en proceso", "en curso", "proceso", "en tramite", "trabajando"},
	"resuelto":  {"cerrado", "resuelto", "finalizado", "solucionado"},
	"rechazado": {"anulado", "rechazado", "cancelado"},
}

var estadosExpediente = map[string][]string{
	"iniciado":   {"iniciado", "ingresado", "nuevo", "pendiente"},
	"en_curso":   {"en tramite", "en curso", "en proceso", "tramite"},
	"finalizado": {"finalizado", "cerrado", "archivado", "resuelto", "terminado"},
}

var (
	gExpediente = []string{"expte", "expediente", "actuacion", "legajo"}
	camposExpte = []specCampo{
		{"numero", []string{"nro_expte", "numero", "nro", "expte", "expediente"}, "texto"},
		{"tramite", []string{"asunto", "tramite", "caratula", "objeto", "motivo"}, "texto"},
		{"titular", []string{"iniciador", "titular", "solicitante", "nombre", "contribuyente"}, "texto"},
		{"dni", []string{"doc", "dni", "documento", "cuit", "cuil"}, "texto"},
		{"estado", []string{"estado", "situacion"}, "texto"},
		{"area_actual", []string{"oficina_actual", "oficina", "area", "sector", "ubicacion"}, "texto"},
		{"creado", []string{"f_inicio", "fecha_inicio", "fecha_alta", "inicio", "fecha", "creado"}, "texto"},
	}
	camposPase = []specCampo{
		{"fecha", []string{"fecha", "f_pase", "fecha_pase", "fecha_movimiento"}, "texto"},
		{"oficina", []string{"oficina", "area", "destino", "sector"}, "texto"},
		{"detalle", []string{"obs", "observacion", "detalle", "descripcion", "motivo"}, "texto"},
	}
)

func traducirValores(valores []string, estados map[string][]string) map[string]string {
	out := map[string]string{}
	for _, v := range valores {
		nv := normal(v)
		for nuestro, sin := range estados {
			for _, s := range sin {
				if nv == normal(s) || nv == normal(nuestro) {
					out[v] = nuestro
				}
			}
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}
