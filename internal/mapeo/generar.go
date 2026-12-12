// Package mapeo genera un conector del adaptador a partir de lo que un
// municipio ya tiene: la descripción de su API (OpenAPI), el esquema de su
// base de datos y las páginas de su portal. El resultado es una propuesta en
// YAML, con la confianza de cada operación y lo que falta, para que una
// persona la revise antes de usarla. Opcionalmente, un modelo de IA la mejora.
package mapeo

import (
	"fmt"
	"math"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"openmuni/internal/adaptador"
	"openmuni/internal/perfil"
)

// Entrada es todo lo que se relevó del sistema existente.
type Entrada struct {
	Organismo perfil.Municipio

	API     *API
	BaseAPI string // lo que va en fuentes.api.base (puede ser ${VARIABLE})

	Tablas []Tabla
	DSN    string // lo que va en fuentes.expedientes.dsn

	Paginas    []Pagina
	BasePortal string
}

// Hallazgo resume cómo se resolvió una operación del perfil.
type Hallazgo struct {
	Operacion string  `json:"operacion"`
	Fuente    string  `json:"fuente"`
	Origen    string  `json:"origen"` // endpoint, tabla o página usada
	Confianza float64 `json:"confianza"`
	Nota      string  `json:"nota,omitempty"`
}

// Informe acompaña al conector generado.
type Informe struct {
	Hallazgos []Hallazgo `json:"hallazgos"`
	Faltan    []string   `json:"faltan"`
	// Descartadas son operaciones que se encontraron pero no se incluyen
	// porque no serían seguras (por ejemplo, expedientes sin control de DNI).
	Descartadas []Hallazgo `json:"descartadas,omitempty"`
}

// Generar arma la propuesta de conector.
func Generar(e Entrada) (*adaptador.Conector, Informe) {
	c := &adaptador.Conector{
		Version:     adaptador.VersionConector,
		Organismo:   e.Organismo,
		Fuentes:     map[string]adaptador.Fuente{},
		Operaciones: map[string]adaptador.Operacion{},
	}
	var inf Informe
	if e.API != nil {
		c.Fuentes["api"] = adaptador.Fuente{Tipo: "rest", Base: e.BaseAPI, Timeout: 5 * time.Second}
		for _, s := range specs {
			if op, h, ok := mapearREST(s, e.API.Endpoints); ok {
				c.Operaciones[s.Nombre] = op
				inf.Hallazgos = append(inf.Hallazgos, h)
			}
		}
	}
	if len(e.Tablas) > 0 {
		if op, h, ok := mapearExpediente(e.Tablas); ok {
			c.Fuentes["expedientes"] = adaptador.Fuente{Tipo: "sql", Driver: "sqlite", DSN: e.DSN}
			c.Operaciones["consultar_expediente"] = op
			inf.Hallazgos = append(inf.Hallazgos, h)
		}
	}
	if len(e.Paginas) > 0 {
		base := e.BasePortal
		if base == "" {
			base = e.BaseAPI
		}
		if op, h, ok := mapearPortal(e.Paginas); ok {
			c.Fuentes["portal"] = adaptador.Fuente{Tipo: "html", Base: base}
			c.Operaciones["info_municipio"] = op
			inf.Hallazgos = append(inf.Hallazgos, h)
		}
	}
	// Lo que no pasaría Validar no se propone: se informa como descartado.
	var buenos []Hallazgo
	for _, h := range inf.Hallazgos {
		if err := c.ValidarOperacion(h.Operacion); err != nil {
			delete(c.Operaciones, h.Operacion)
			h.Nota = strings.TrimPrefix(strings.TrimSpace(h.Nota+"; descartada: "+err.Error()), "; ")
			inf.Descartadas = append(inf.Descartadas, h)
			continue
		}
		buenos = append(buenos, h)
	}
	inf.Hallazgos = buenos
	for n := range c.Fuentes { // fuentes que quedaron sin operaciones
		usada := false
		for _, o := range c.Operaciones {
			usada = usada || o.Fuente == n
		}
		if !usada {
			delete(c.Fuentes, n)
		}
	}
	// Las variables ${X} que dio quien corre el generador (en -base y -dsn)
	// quedan declaradas; ninguna otra.
	c.Entorno = c.VariablesUsadas()
	for _, n := range operacionesPerfil {
		if _, ok := c.Operaciones[n]; !ok {
			inf.Faltan = append(inf.Faltan, n)
		}
	}
	sort.Slice(inf.Hallazgos, func(i, j int) bool {
		return slices.Index(operacionesPerfil, inf.Hallazgos[i].Operacion) < slices.Index(operacionesPerfil, inf.Hallazgos[j].Operacion)
	})
	return c, inf
}

var operacionesPerfil = []string{
	"info_municipio", "buscar_tramites", "ver_tramite", "iniciar_tramite", "consultar_expediente",
	"listar_categorias_reclamo", "crear_reclamo", "consultar_reclamo",
	"listar_servicios_turnos", "turnos_disponibles", "reservar_turno", "cancelar_turno",
}

var paramFinal = regexp.MustCompile(`\{([^}]+)\}$`)

func redondear(x float64) float64 { return math.Round(x*100) / 100 }

// puntaje compara un campo (que puede venir anidado, "solicitante.nom") con
// sinónimos, priorizando su último tramo.
func puntaje(ruta string, sin []string) float64 {
	partes := strings.Split(ruta, ".")
	return max(parecido(partes[len(partes)-1], sin), 0.8*parecido(ruta, sin))
}

// emparejar asigna a cada campo del perfil el campo del sistema más parecido,
// sin repetir. Devuelve también la cobertura (0 a 1).
func emparejar(spec []specCampo, fuente []CampoFuente) (map[string]CampoFuente, float64) {
	usados := map[string]bool{}
	out := map[string]CampoFuente{}
	for _, s := range spec {
		var mejor CampoFuente
		mp := 0.0
		for _, f := range fuente {
			if usados[f.Ruta] {
				continue
			}
			if p := puntaje(f.Ruta, append([]string{s.Campo}, s.Sinonimos...)); p > mp {
				mejor, mp = f, p
			}
		}
		if mp >= 0.75 {
			out[s.Campo] = mejor
			usados[mejor.Ruta] = true
		}
	}
	if len(spec) == 0 {
		return out, 1
	}
	return out, float64(len(out)) / float64(len(spec))
}

func mapearREST(s specOp, eps []Endpoint) (adaptador.Operacion, Hallazgo, bool) {
	var mejor *Endpoint
	var mejorCampos map[string]CampoFuente
	mc := -1.0
	for i := range eps {
		e := &eps[i]
		if e.Metodo != s.Metodo {
			continue
		}
		texto := e.Ruta + " " + e.OperationID + " " + e.Resumen
		ok := true
		for _, g := range s.Grupos {
			ok = ok && algunaPalabra(texto, g)
		}
		if !ok {
			continue
		}
		if s.Metodo == "GET" && e.Lista != s.Lista {
			continue
		}
		// Con parámetro: uno solo y al final de la ruta. Sin parámetro: ninguno
		// (si no, quedaría un "{municipio}" literal en la ruta generada).
		n := strings.Count(e.Ruta, "{")
		if s.ParamRuta != "" && (n != 1 || !paramFinal.MatchString(e.Ruta)) || s.ParamRuta == "" && n != 0 {
			continue
		}
		campos, cob := emparejar(s.Campos, e.Respuesta)
		if cob > mc {
			mejor, mejorCampos, mc = e, campos, cob
		}
	}
	if mejor == nil || mc < 0.3 {
		return adaptador.Operacion{}, Hallazgo{}, false
	}
	e := mejor
	op := adaptador.Operacion{Fuente: "api", Ruta: e.Ruta, Lista: e.ListaEn, Campos: map[string]adaptador.Campo{}}
	if e.Metodo != "GET" {
		op.Metodo = e.Metodo
	}
	var notas []string
	if s.ParamRuta != "" {
		op.Ruta = paramFinal.ReplaceAllString(e.Ruta, "{{"+s.ParamRuta+"}}")
	}
	if s.Consulta != "" {
		if q := elegirConsulta(e.ParamsConsulta); q != "" {
			op.Consulta = map[string]string{q: "{{" + s.Consulta + "}}"}
		} else {
			notas = append(notas, "el endpoint no tiene parámetro de búsqueda: devuelve todo el catálogo")
		}
	}
	tipos := map[string]string{}
	for _, sc := range s.Campos {
		tipos[sc.Campo] = sc.Tipo
	}
	for nuestro, f := range mejorCampos {
		cm := adaptador.Campo{Ruta: f.Ruta}
		if tipos[nuestro] == "lista" && f.Tipo == "string" {
			cm.Separar = separador(f.Desc)
			notas = append(notas, fmt.Sprintf("%s viene como texto; lo separo por %q (revisar)", nuestro, cm.Separar))
		}
		if tipos[nuestro] == "bool" && f.Tipo == "string" {
			cm.Tipo = "bool"
		}
		if nuestro == "estado" && len(f.Enum) > 0 {
			cm.Valores = traducirValores(f.Enum, estadosReclamo)
			if len(cm.Valores) < len(f.Enum) {
				notas = append(notas, "hay estados del sistema que no supe traducir")
			}
		}
		op.Campos[nuestro] = cm
	}
	if len(s.Cuerpo) > 0 {
		cuerpo, cob := emparejar(s.Cuerpo, e.Cuerpo)
		m := map[string]any{}
		for nuestro, f := range cuerpo {
			poner(m, f.Ruta, "{{"+nuestro+"}}")
		}
		op.Cuerpo = m
		if cob < 0.5 {
			notas = append(notas, "el cuerpo del pedido quedó incompleto")
		}
		mc = (mc + cob) / 2
	}
	for _, sc := range s.Campos {
		if _, ok := mejorCampos[sc.Campo]; !ok {
			notas = append(notas, "sin equivalente para "+sc.Campo)
		}
	}
	conf := redondear(0.55 + 0.4*mc)
	op.Confianza, op.Nota = conf, strings.Join(notas, "; ")
	return op, Hallazgo{s.Nombre, "api", e.Metodo + " " + e.Ruta, conf, op.Nota}, true
}

func elegirConsulta(params []string) string {
	mejor, mp := "", 0.0
	for _, p := range params {
		v := parecido(p, []string{"texto", "buscar", "busqueda", "search", "query", "filtro", "nombre"})
		if strings.EqualFold(p, "q") {
			v = 1
		}
		if v > mp {
			mejor, mp = p, v
		}
	}
	return mejor
}

func separador(desc string) string {
	for _, s := range []string{";", "|", ","} {
		if strings.Contains(desc, s) {
			return s
		}
	}
	return ";"
}

func poner(m map[string]any, ruta string, v any) {
	partes := strings.Split(ruta, ".")
	for _, p := range partes[:len(partes)-1] {
		sub, ok := m[p].(map[string]any)
		if !ok {
			sub = map[string]any{}
			m[p] = sub
		}
		m = sub
	}
	m[partes[len(partes)-1]] = v
}

func ident(s string) string {
	if regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`).MatchString(s) {
		return s
	}
	return citar(s)
}

func columnas(t Tabla) []CampoFuente {
	out := make([]CampoFuente, len(t.Columnas))
	for i, c := range t.Columnas {
		out[i] = CampoFuente{Ruta: c}
	}
	return out
}

func mapearExpediente(tablas []Tabla) (adaptador.Operacion, Hallazgo, bool) {
	var tabla Tabla
	var campos map[string]CampoFuente
	mejor := 0.0
	for _, t := range tablas {
		cs, cob := emparejar(camposExpte, columnas(t))
		if _, ok := cs["numero"]; !ok {
			continue
		}
		p := 0.6*cob + 0.4*parecido(t.Nombre, gExpediente)
		if p > mejor {
			tabla, campos, mejor = t, cs, p
		}
	}
	if mejor < 0.4 {
		return adaptador.Operacion{}, Hallazgo{}, false
	}
	var sel []string
	op := adaptador.Operacion{Fuente: "expedientes", Campos: map[string]adaptador.Campo{}}
	var notas []string
	for _, sc := range camposExpte {
		f, ok := campos[sc.Campo]
		if !ok {
			if sc.Campo != "dni" {
				notas = append(notas, "sin columna para "+sc.Campo)
			}
			continue
		}
		if sc.Campo == "dni" {
			continue
		}
		sel = append(sel, fmt.Sprintf("%s AS %s", ident(f.Ruta), sc.Campo))
		cm := adaptador.Campo{Ruta: sc.Campo}
		if sc.Campo == "estado" {
			cm.Valores = traducirValores(tabla.Valores[f.Ruta], estadosExpediente)
		}
		op.Campos[sc.Campo] = cm
	}
	nro := ident(campos["numero"].Ruta)
	where := nro + " = :numero"
	if d, ok := campos["dni"]; ok {
		where += " AND " + ident(d.Ruta) + " = :dni"
	} else {
		notas = append(notas, "no encontré la columna del documento: cualquiera que sepa el número vería el expediente; agregar un control antes de publicar")
	}
	op.SQL = fmt.Sprintf("SELECT %s FROM %s WHERE %s", strings.Join(sel, ", "), ident(tabla.Nombre), where)
	origen := "tabla " + tabla.Nombre

	// Movimientos: otra tabla que tenga la misma columna de número.
	var mov Tabla
	var movCampos map[string]CampoFuente
	mm := 0.0
	for _, t := range tablas {
		if t.Nombre == tabla.Nombre || !slices.ContainsFunc(t.Columnas, func(c string) bool { return strings.EqualFold(c, campos["numero"].Ruta) }) {
			continue
		}
		cs, cob := emparejar(camposPase, columnas(t))
		if cob > mm {
			mov, movCampos, mm = t, cs, cob
		}
	}
	if mm >= 0.5 {
		var ms []string
		for _, sc := range camposPase {
			if f, ok := movCampos[sc.Campo]; ok {
				ms = append(ms, fmt.Sprintf("%s AS %s", ident(f.Ruta), sc.Campo))
			}
		}
		orden := ""
		if f, ok := movCampos["fecha"]; ok {
			orden = " ORDER BY " + ident(f.Ruta)
		}
		op.Detalle = map[string]string{"movimientos": fmt.Sprintf("SELECT %s FROM %s WHERE %s = :numero%s", strings.Join(ms, ", "), ident(mov.Nombre), nro, orden)}
		op.Campos["movimientos"] = adaptador.Campo{Ruta: "movimientos"}
		origen += " + " + mov.Nombre
	} else {
		notas = append(notas, "no encontré la tabla de movimientos (pases)")
	}
	conf := redondear(0.5 + 0.45*mejor)
	op.Confianza, op.Nota = conf, strings.Join(notas, "; ")
	return op, Hallazgo{"consultar_expediente", "expedientes", origen, conf, op.Nota}, true
}

func mapearPortal(ps []Pagina) (adaptador.Operacion, Hallazgo, bool) {
	var mejor Pagina
	for _, p := range ps {
		if len(p.Datos) > len(mejor.Datos) {
			mejor = p
		}
	}
	if len(mejor.Datos) == 0 {
		return adaptador.Operacion{}, Hallazgo{}, false
	}
	op := adaptador.Operacion{Fuente: "portal", Pagina: mejor.Ruta, Campos: map[string]adaptador.Campo{}}
	suma := 0.0
	var notas []string
	for _, d := range mejor.Datos {
		if d.Selector == "" {
			notas = append(notas, "no pude armar un selector estable para "+d.Campo)
			continue
		}
		op.Campos[d.Campo] = adaptador.Campo{Ruta: d.Selector}
		suma += d.Confianza
	}
	conf := redondear(suma / 3)
	if len(op.Campos) < 3 {
		notas = append(notas, "el portal no muestra todos los datos de contacto")
	}
	op.Confianza, op.Nota = conf, strings.Join(notas, "; ")
	return op, Hallazgo{"info_municipio", "portal", "página " + mejor.Ruta, conf, op.Nota}, true
}

// YAML escribe el conector con un encabezado que pide revisarlo.
func YAML(c *adaptador.Conector, inf Informe, origen string) ([]byte, error) {
	var b strings.Builder
	b.WriteString("# Conector PROPUESTO por openmuni-mapear (" + origen + ").\n")
	b.WriteString("# Es un borrador: revisá cada operación (confianza y nota) antes de usarlo.\n")
	if len(inf.Faltan) > 0 {
		b.WriteString("# Sin equivalente en el sistema: " + strings.Join(inf.Faltan, ", ") + ".\n")
	}
	for _, h := range inf.Descartadas {
		b.WriteString("# DESCARTADA " + h.Operacion + ": " + strings.ReplaceAll(h.Nota, "\n", " ") + "\n")
	}
	var nodo yaml.Node
	if err := nodo.Encode(c); err != nil {
		return nil, err
	}
	var out strings.Builder
	enc := yaml.NewEncoder(&out)
	enc.SetIndent(2)
	if err := enc.Encode(&nodo); err != nil {
		return nil, err
	}
	enc.Close()
	return []byte(b.String() + out.String()), nil
}

// Resumen es el informe legible para la terminal.
func (inf Informe) Resumen() string {
	var b strings.Builder
	for _, h := range inf.Hallazgos {
		fmt.Fprintf(&b, "  %-26s %3.0f%%  %s", h.Operacion, h.Confianza*100, h.Origen)
		if h.Nota != "" {
			fmt.Fprintf(&b, "\n  %-26s       ↳ %s", "", h.Nota)
		}
		b.WriteString("\n")
	}
	for _, h := range inf.Descartadas {
		fmt.Fprintf(&b, "  %-26s  ✗   %s\n  %-26s       ↳ %s\n", h.Operacion, h.Origen, "", h.Nota)
	}
	if len(inf.Faltan) > 0 {
		fmt.Fprintf(&b, "  sin equivalente: %s\n", strings.Join(inf.Faltan, ", "))
	}
	return b.String()
}
