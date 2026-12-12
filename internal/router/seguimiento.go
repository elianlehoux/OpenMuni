package router

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"openmuni/internal/perfil"
)

// consultar_seguimiento: el vecino tiene un número (reclamo, turno o
// expediente) y no sabe, o no dice, de qué organismo es. El prefijo dice qué
// es; el organismo sale del parámetro, de la localidad o de una búsqueda en
// paralelo. Las credenciales (clave o DNI) van a un solo organismo, nunca a
// todos: la búsqueda en paralelo solo manda el número, y solo para reclamos,
// que tienen vista pública.

const HConsultarSeguimiento = "consultar_seguimiento"

type inSeguimiento struct {
	Numero           string `json:"numero" jsonschema:"número tal como figura en el comprobante: REC-... (reclamo), TUR-... (turno) o EXP-... (expediente)"`
	Organismo        string `json:"organismo,omitempty" jsonschema:"id del organismo, si se sabe; si no, se busca"`
	Localidad        string `json:"localidad,omitempty" jsonschema:"localidad del vecino, para buscar solo en sus organismos"`
	Provincia        string `json:"provincia,omitempty"`
	ClaveSeguimiento string `json:"clave_seguimiento,omitempty" jsonschema:"la clave que recibió el vecino al hacerlo; con ella se ve el detalle"`
	DNI              string `json:"dni,omitempty" jsonschema:"DNI del titular, si no tiene la clave"`
}

// Seguimiento es la respuesta: el estado en palabras y el próximo paso los
// arma el router; lo que mandó el organismo va aparte, en datos_del_organismo.
type Seguimiento struct {
	Tipo        string `json:"tipo" jsonschema:"reclamo, turno o expediente"`
	Numero      string `json:"numero"`
	Estado      string `json:"estado,omitempty"`
	EnPalabras  string `json:"en_palabras,omitempty"`
	ProximoPaso string `json:"proximo_paso"`
	// Detalle es true si se consultó con credencial (se ve todo); false es
	// la vista pública.
	Detalle bool `json:"detalle"`
}

// tipoSeguimiento: qué es cada prefijo y con qué herramienta se consulta.
type tipoSeguimiento struct {
	tipo, herramienta, campo string
	// publico: se puede consultar solo con el número.
	publico bool
}

var prefijosSeguimiento = map[string]tipoSeguimiento{
	"REC": {"reclamo", perfil.HConsultarReclamo, "numero", true},
	"TUR": {"turno", perfil.HConsultarTurno, "codigo", false},
	"EXP": {"expediente", perfil.HConsultarExpediente, "numero", false},
}

var reNumeroSeguimiento = regexp.MustCompile(`^[A-Z]{3}-[A-Z0-9][A-Z0-9-]{1,30}$`)

func falloNumero(msg string) *Fallo {
	return &Fallo{Codigo: FalloArgumentos, Mensaje: msg,
		QueHacer: "Pedile al vecino el número como figura en el comprobante o en el aviso: empieza con REC- (reclamo), TUR- (turno) o EXP- (expediente). No lo completes ni lo adivines."}
}

func (r *Router) consultarSeguimiento(ctx context.Context, in inSeguimiento) *mcp.CallToolResult {
	numero := strings.ToUpper(strings.Join(strings.Fields(in.Numero), ""))
	if !reNumeroSeguimiento.MatchString(numero) {
		return resultadoFallo(falloNumero("el número no tiene el formato de un comprobante"), nil, nil)
	}
	ts, ok := prefijosSeguimiento[numero[:3]]
	if !ok {
		return resultadoFallo(falloNumero(fmt.Sprintf("%s- no es un prefijo conocido", numero[:3])), nil, nil)
	}
	cred := map[string]any{}
	if c := strings.TrimSpace(in.ClaveSeguimiento); c != "" {
		cred["clave_seguimiento"] = c
	}
	if d := strings.TrimSpace(in.DNI); d != "" {
		cred["dni"] = d
	}
	args := func(conCred bool) map[string]any {
		a := map[string]any{ts.campo: numero}
		if conCred {
			for k, v := range cred {
				a[k] = v
			}
		}
		return a
	}

	// Organismo conocido: una sola consulta, con la credencial.
	if id := strings.TrimSpace(in.Organismo); id != "" {
		return r.seguimientoEn(ctx, id, ts, numero, args(true), len(cred) > 0)
	}

	candidatos := r.candidatosSeguimiento(ctx, in, ts.herramienta)
	if len(candidatos) == 0 {
		return resultadoFallo(&Fallo{Codigo: FalloNoSoportado,
			Mensaje:  "ningún organismo conectado permite seguir un " + ts.tipo + " por este canal",
			QueHacer: "Pedile al vecino de qué organismo es y dale su contacto (info_municipio)."}, nil, nil)
	}
	if len(candidatos) == 1 {
		return r.seguimientoEn(ctx, candidatos[0].ID, ts, numero, args(true), len(cred) > 0)
	}
	if !ts.publico {
		// Sin vista pública no se puede buscar sin mandar la credencial a
		// todos: se pregunta el organismo.
		f := &Fallo{Codigo: FalloArgumentos,
			Mensaje:  fmt.Sprintf("un %s se consulta en un solo organismo y hay %d posibles", ts.tipo, len(candidatos)),
			QueHacer: "Preguntale al vecino en qué organismo lo sacó o lo inició (las alternativas están abajo) y volvé a llamar con organismo."}
		for _, o := range candidatos {
			f.Alternativas = append(f.Alternativas, Alternativa{o.ID, o.Nombre, o.Nivel})
		}
		return resultadoFallo(f, nil, nil)
	}

	// Reclamo: se busca en paralelo con el número solo.
	type hallazgo struct {
		o  *Organismo
		ok bool
	}
	ch := make(chan hallazgo, len(candidatos))
	for _, o := range candidatos {
		go func() {
			res, err := r.Llamar(ctx, o.ID, ts.herramienta, args(false))
			ok := err == nil && !res.IsError && res.StructuredContent != nil
			if ok {
				_, err = r.revisar(r.validadores[ts.herramienta], res.StructuredContent)
				ok = err == nil
			}
			ch <- hallazgo{o, ok}
		}()
	}
	var encontrados []*Organismo
	for range candidatos {
		if h := <-ch; h.ok {
			encontrados = append(encontrados, h.o)
		}
	}
	switch len(encontrados) {
	case 0:
		var donde []string
		for _, o := range candidatos {
			donde = append(donde, o.Nombre)
		}
		slices.Sort(donde)
		return resultadoFallo(&Fallo{Codigo: FalloDelOrganismo,
			Mensaje:  "no se encontró el " + ts.tipo + " " + numero + " en: " + strings.Join(donde, ", "),
			QueHacer: "Revisá el número con el vecino (letra por letra). Si está bien, puede ser de un organismo que no está conectado: dale el contacto de su municipio."}, nil, nil)
	case 1:
		// Recién ahora, y solo a ese organismo, va la credencial.
		return r.seguimientoEn(ctx, encontrados[0].ID, ts, numero, args(true), len(cred) > 0)
	}
	f := &Fallo{Codigo: FalloArgumentos, Mensaje: "ese número existe en más de un organismo",
		QueHacer: "Preguntale al vecino de cuál es (las alternativas están abajo) y volvé a llamar con organismo."}
	for _, o := range encontrados {
		f.Alternativas = append(f.Alternativas, Alternativa{o.ID, o.Nombre, o.Nivel})
	}
	return resultadoFallo(f, nil, nil)
}

// candidatosSeguimiento: organismos de la localidad (o todos, hasta el
// máximo de una búsqueda) que publican la herramienta de consulta.
func (r *Router) candidatosSeguimiento(ctx context.Context, in inSeguimiento, herramienta string) []*Organismo {
	var orgs []*Organismo
	if in.Localidad != "" || in.Provincia != "" {
		orgs = r.reg.organismosDe(r.ubicar(ctx, in.Localidad, in.Provincia), true)
	} else {
		for _, o := range r.reg.Organismos {
			if p, ok := r.reg.Buscar(o.ID); ok {
				orgs = append(orgs, p)
			}
		}
	}
	if len(orgs) > r.opts.MaxOrganismosBusqueda {
		orgs = orgs[:r.opts.MaxOrganismosBusqueda]
	}
	publica := make([]bool, len(orgs))
	hecho := make(chan struct{}, len(orgs))
	for i, o := range orgs {
		go func() {
			if hs, err := r.herramientasDe(ctx, o); err == nil {
				_, publica[i] = hs[herramienta]
			}
			hecho <- struct{}{}
		}()
	}
	for range orgs {
		<-hecho
	}
	var out []*Organismo
	for i, o := range orgs {
		if publica[i] {
			out = append(out, o)
		}
	}
	return out
}

// seguimientoEn consulta en un organismo y arma la respuesta.
func (r *Router) seguimientoEn(ctx context.Context, id string, ts tipoSeguimiento, numero string, args map[string]any, conCred bool) *mcp.CallToolResult {
	o, _ := r.reg.Buscar(id)
	if !ts.publico && !conCred {
		return resultadoFallo(&Fallo{Codigo: FalloArgumentos, Mensaje: "para ver un " + ts.tipo + " hace falta la clave de seguimiento o el DNI del titular",
			QueHacer: "Pedile al vecino la clave_seguimiento que recibió (o su DNI, si es el titular). No pruebes DNI al azar."}, o, nil)
	}
	res, err := r.Llamar(ctx, id, ts.herramienta, args)
	if err != nil {
		var f *Fallo
		if !errors.As(err, &f) {
			f = &Fallo{Codigo: FalloSinRespuesta, Mensaje: limpiarTexto(err.Error(), 300), QueHacer: "Probá de nuevo en unos minutos.", SePuedeReintentar: true}
		}
		return resultadoFallo(f, o, nil)
	}
	if res.IsError {
		return r.falloDelOrganismo(o, res)
	}
	datos, err := r.revisar(r.validadores[ts.herramienta], res.StructuredContent)
	if err != nil {
		return resultadoFallo(&Fallo{Codigo: FalloRespuestaInvalida, Mensaje: o.Nombre + " contestó algo que no se puede usar: " + err.Error(),
			QueHacer: "No uses esa respuesta; dale al vecino el contacto del organismo."}, o, nil)
	}
	m, _ := datos.(map[string]any)
	estado, _ := m["estado"].(string)
	seg := Seguimiento{Tipo: ts.tipo, Numero: numero, Estado: estado, Detalle: conCred}
	seg.EnPalabras, seg.ProximoPaso = estadoEnPalabras(ts.tipo, estado, m)
	if !conCred && ts.publico {
		seg.ProximoPaso += " Con la clave_seguimiento (o el DNI del titular) se ve el detalle y el historial."
	}
	out := map[string]any{"organismo": refDe(o), "seguimiento": seg, "datos_del_organismo": datos}
	b, _ := json.Marshal(out)
	return &mcp.CallToolResult{StructuredContent: out, Content: []mcp.Content{&mcp.TextContent{Text: string(b)}}}
}

// estadoEnPalabras: texto del router (no del organismo) para cada estado del
// perfil. Un estado desconocido no se interpreta.
func estadoEnPalabras(tipo, estado string, datos map[string]any) (string, string) {
	presente := func(k string) bool { v, ok := datos[k]; return ok && v != nil && v != "" }
	switch tipo {
	case "reclamo":
		switch estado {
		case "recibido":
			return "El reclamo fue recibido y espera que el área lo asigne.", "Esperar. Si trae fecha_estimada, decísela al vecino."
		case "asignado":
			return "El reclamo ya está asignado a una cuadrilla del área.", "Esperar a que la cuadrilla lo atienda. Si trae fecha_estimada, decísela al vecino."
		case "en_curso":
			return "Están trabajando en el problema.", "Esperar a que lo terminen."
		case "resuelto":
			return "El área lo dio por resuelto.", "Si el problema sigue, puede reabrirlo dentro de los 15 días con reabrir_reclamo; si quedó bien, puede calificar la atención con calificar_reclamo."
		case "rechazado":
			if presente("duplicado_de") {
				return "Se unió a otro reclamo por el mismo problema.", "Seguir el reclamo que figura en duplicado_de: ahí se ve el avance."
			}
			return "El área lo rechazó.", "El motivo está en el historial (hace falta la clave). Si corresponde, se puede cargar un reclamo nuevo."
		}
	case "turno":
		switch estado {
		case "reservado":
			return "El turno está reservado.", "Ir el día y la hora indicados con lo que hay que llevar. Si no puede, reprogramarlo o cancelarlo antes del plazo que figura en cancelable_hasta."
		case "cancelado":
			return "El turno está cancelado.", "Si todavía lo necesita, buscar otro con buscar_turnos o turnos_disponibles."
		case "atendido", "presente":
			return "El turno ya se atendió.", "Nada más por hacer con este turno."
		case "ausente":
			return "El turno figura como ausente.", "Si necesita, sacar otro. Tres ausencias en seis meses suspenden las reservas en línea por 30 días."
		}
	case "expediente":
		textos := map[string][2]string{
			"iniciado":    {"El expediente fue iniciado y espera que el área lo tome.", "Esperar a que lo revisen."},
			"en_curso":    {"El expediente está en trámite.", "Esperar a que lo revisen."},
			"en_revision": {"El área está revisando el expediente.", "Esperar el resultado de la revisión."},
			"observado":   {"El área pidió corregir o agregar algo.", "Leer la observación y responderla con responder_observacion (con lo que el vecino diga y los enlaces a los documentos que ya subió)."},
			"aprobado":    {"El expediente fue aprobado.", "Seguir las indicaciones del organismo para retirar o usar lo aprobado."},
			"rechazado":   {"El expediente fue rechazado.", "El motivo está en el recorrido (hace falta la clave). Si corresponde, se puede iniciar de nuevo."},
			"finalizado":  {"El trámite terminó.", "Nada más por hacer."},
			"archivado":   {"El expediente está archivado.", "Si necesita retomarlo, consultar en mesa de entradas."},
		}
		if t, ok := textos[estado]; ok {
			return t[0], t[1]
		}
	}
	return "", "Leé el estado en datos_del_organismo y, si no se entiende, dale al vecino el contacto del organismo."
}
