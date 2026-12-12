// Package adaptador conecta el sistema que un municipio ya tiene (una API
// REST, una base de datos o un portal web) al perfil MCP municipal, sin
// tocar ese sistema. Todo se describe en un archivo YAML (el "conector"),
// que se puede escribir a mano o generar con openmuni-mapear.
package adaptador

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"openmuni/internal/perfil"
)

// Versiones del formato del conector que entiende este adaptador. La 0.2
// suma "entorno" y los límites por fuente; un conector 0.1 sigue andando si
// solo usa variables declaradas o con el prefijo OPENMUNI_CONECTOR_.
var versionesConector = []string{"", "0.1", "0.2"}

// VersionConector es la versión que escribe el generador.
const VersionConector = "0.2"

// Conector es la descripción completa de cómo hablar con un sistema existente.
type Conector struct {
	Version   string           `yaml:"version"`
	Organismo perfil.Municipio `yaml:"organismo"`
	// Entorno son las variables de entorno que el conector puede leer con
	// ${VARIABLE} (en base, cabeceras y dsn), además de las que empiezan con
	// OPENMUNI_CONECTOR_. Cualquier otra se rechaza: así un conector no puede
	// mandarle a un tercero una clave del proceso.
	Entorno     []string             `yaml:"entorno,omitempty"`
	Fuentes     map[string]Fuente    `yaml:"fuentes"`
	Operaciones map[string]Operacion `yaml:"operaciones"`
}

// Fuente es un sistema del municipio: rest, sql, html u open311.
type Fuente struct {
	Tipo      string            `yaml:"tipo"`
	Base      string            `yaml:"base,omitempty"`      // rest y html: URL base; admite ${VARIABLE}
	Cabeceras map[string]string `yaml:"cabeceras,omitempty"` // rest: admite ${VARIABLE} de entorno
	Driver    string            `yaml:"driver,omitempty"`    // sql: por ahora "sqlite"
	DSN       string            `yaml:"dsn,omitempty"`       // sql: admite ${VARIABLE}
	// open311: api_key (solo ${VARIABLE}) y jurisdiction_id (open311.go).
	APIKey       string `yaml:"api_key,omitempty"`
	Jurisdiccion string `yaml:"jurisdiccion,omitempty"`
	// Timeout por pedido ("5s", "1m"; un número solo son segundos).
	Timeout time.Duration `yaml:"timeout,omitempty"`
	// MaxPorSegundo y Concurrencia limitan los pedidos hacia el sistema.
	// Por defecto 10 por segundo y 4 a la vez.
	MaxPorSegundo float64 `yaml:"max_por_segundo,omitempty"`
	Concurrencia  int     `yaml:"concurrencia,omitempty"`
}

// UnmarshalYAML interpreta "timeout: 5" como 5 segundos (y no 5 nanosegundos).
func (f *Fuente) UnmarshalYAML(n *yaml.Node) error {
	type plano Fuente
	if err := n.Decode((*plano)(f)); err != nil {
		return err
	}
	for i := 0; i+1 < len(n.Content); i += 2 {
		if k, v := n.Content[i], n.Content[i+1]; k.Value == "timeout" && (v.Tag == "!!int" || v.Tag == "!!float") {
			s, err := strconv.ParseFloat(v.Value, 64)
			if err != nil {
				return fmt.Errorf("timeout %q: %w", v.Value, err)
			}
			f.Timeout = time.Duration(s * float64(time.Second))
		}
	}
	return nil
}

// Operacion implementa una herramienta del perfil contra una fuente.
type Operacion struct {
	Fuente string `yaml:"fuente"`

	// rest
	Metodo   string            `yaml:"metodo,omitempty"`
	Ruta     string            `yaml:"ruta,omitempty"`
	Consulta map[string]string `yaml:"consulta,omitempty"`
	Cuerpo   any               `yaml:"cuerpo,omitempty"`

	// sql (solo lectura, con parámetros :nombre)
	SQL     string            `yaml:"sql,omitempty"`
	Detalle map[string]string `yaml:"detalle,omitempty"` // campo de salida -> consulta que devuelve una lista

	// html
	Pagina string `yaml:"pagina,omitempty"`

	// respuesta
	Lista  string           `yaml:"lista,omitempty"` // rest: ruta al arreglo; html: selector de cada ítem
	Campos map[string]Campo `yaml:"campos,omitempty"`

	// Lo completa el generador para la revisión humana; no afecta la ejecución.
	Confianza float64 `yaml:"confianza,omitempty"`
	Nota      string  `yaml:"nota,omitempty"`
}

// Campo dice de dónde sale un campo del perfil en la respuesta del sistema.
// En YAML puede ser solo la ruta ("titulo", "solicitante.nom", "#tel") o un objeto.
type Campo struct {
	Ruta    string            `yaml:"ruta,omitempty"`
	Separar string            `yaml:"separar,omitempty"` // convierte un texto en lista
	Valores map[string]string `yaml:"valores,omitempty"` // traduce valores (ej. estados)
	Tipo    string            `yaml:"tipo,omitempty"`    // texto, bool o numero
	Fijo    any               `yaml:"fijo,omitempty"`    // valor constante
}

// UnmarshalYAML acepta la forma corta (solo la ruta).
func (c *Campo) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind == yaml.ScalarNode {
		c.Ruta = n.Value
		return nil
	}
	type plano Campo
	return n.Decode((*plano)(c))
}

// MarshalYAML escribe la forma corta cuando alcanza.
func (c Campo) MarshalYAML() (any, error) {
	if c.Separar == "" && c.Valores == nil && c.Tipo == "" && c.Fijo == nil {
		return c.Ruta, nil
	}
	type plano Campo
	return plano(c), nil
}

// Operaciones que entiende el adaptador: las herramientas del perfil.
var operacionesValidas = []string{
	perfil.HInfo, perfil.HBuscarTramites, perfil.HVerTramite, perfil.HIniciarTramite, perfil.HConsultarExpediente,
	perfil.HCategorias, perfil.HCrearReclamo, perfil.HConsultarReclamo,
	perfil.HServicios, perfil.HTurnosDisponibles, perfil.HReservarTurno, perfil.HCancelarTurno,
}

// operacionesDeEscritura cambian algo en el sistema: solo por REST.
var operacionesDeEscritura = []string{perfil.HIniciarTramite, perfil.HCrearReclamo, perfil.HReservarTurno, perfil.HCancelarTurno}

// operacionesConDNI tienen que pasarle el DNI al sistema: es lo único que
// impide ver o cancelar la gestión de otra persona sabiendo el número.
var operacionesConDNI = []string{perfil.HConsultarExpediente, perfil.HCancelarTurno}

var (
	metodosValidos = []string{http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete}
	tiposCampo     = []string{"", "texto", "bool", "numero", "entero", "fecha"}
)

// Leer carga y valida un conector.
func Leer(ruta string) (*Conector, error) {
	b, err := os.ReadFile(ruta)
	if err != nil {
		return nil, err
	}
	return Parsear(b)
}

// Parsear valida un conector en YAML.
func Parsear(b []byte) (*Conector, error) {
	var c Conector
	if err := yaml.Unmarshal(b, &c); err != nil {
		return nil, err
	}
	return &c, c.Validar()
}

// Validar revisa que el conector sea coherente y seguro antes de usarlo. No
// lee variables de entorno ni se conecta a nada: eso lo hace Nuevo.
func (c *Conector) Validar() error {
	var errs []string
	add := func(f string, a ...any) { errs = append(errs, fmt.Sprintf(f, a...)) }

	if !slices.Contains(versionesConector, c.Version) {
		add("versión de conector %q no soportada (usá %s)", c.Version, VersionConector)
	}
	if c.Organismo.ID == "" || c.Organismo.Nombre == "" {
		add("organismo.id y organismo.nombre son obligatorios")
	}
	for _, n := range c.Entorno {
		switch {
		case !nombreEntorno.MatchString(n):
			add("entorno: %q no es un nombre de variable válido", n)
		case entornoProhibido(n):
			add("entorno: el conector no puede leer la variable %s", n)
		}
	}
	abiertas := 0 // fuentes open311
	for _, n := range ordenadas(c.Fuentes) {
		f := c.Fuentes[n]
		donde := "fuente " + n
		switch f.Tipo {
		case "rest", "html":
			if f.Base == "" {
				add("%s: falta base", donde)
			}
			errs = append(errs, c.revisarEntorno(donde+": base", f.Base, true)...)
			if len(VariablesDe(f.Base)) == 0 && f.Base != "" {
				if err := baseValida(f.Base); err != nil {
					add("%s: base: %v", donde, err)
				}
			}
			if f.DSN != "" || f.Driver != "" {
				add("%s: dsn y driver son solo para fuentes sql", donde)
			}
			if len(f.Cabeceras) > 0 && f.Tipo == "html" {
				add("%s: las cabeceras son solo para fuentes rest", donde)
			}
			for _, k := range ordenadas(f.Cabeceras) {
				if !nombreCabecera(k) {
					add("%s: cabecera %q inválida", donde, k)
				}
				if strings.ContainsAny(f.Cabeceras[k], "\r\n") {
					add("%s: la cabecera %s tiene saltos de línea", donde, k)
				}
				errs = append(errs, c.revisarEntorno(donde+": cabecera "+k, f.Cabeceras[k], false)...)
			}
		case "sql":
			if f.Driver != "sqlite" {
				add("%s: driver %q no soportado todavía (solo sqlite)", donde, f.Driver)
			}
			if f.DSN == "" {
				add("%s: falta dsn", donde)
			}
			errs = append(errs, c.revisarEntorno(donde+": dsn", f.DSN, true)...)
			if f.Base != "" || len(f.Cabeceras) > 0 {
				add("%s: base y cabeceras son solo para fuentes rest o html", donde)
			}
		case TipoOpen311:
			errs = append(errs, c.erroresOpen311(donde, f)...)
			abiertas++
		default:
			add("%s: tipo %q desconocido (rest, sql, html u open311)", donde, f.Tipo)
		}
		if f.Tipo != TipoOpen311 && (f.APIKey != "" || f.Jurisdiccion != "") {
			add("%s: api_key y jurisdiccion son solo para fuentes open311", donde)
		}
		if f.Timeout < 0 || (f.Timeout > 0 && f.Timeout < 100*time.Millisecond) || f.Timeout > 2*time.Minute {
			add("%s: timeout %s fuera de rango (entre 100ms y 2m; por ejemplo 5s)", donde, f.Timeout)
		}
		if f.MaxPorSegundo < 0 || f.MaxPorSegundo > 1000 {
			add("%s: max_por_segundo tiene que estar entre 0 y 1000", donde)
		}
		if f.Concurrencia < 0 || f.Concurrencia > 100 {
			add("%s: concurrencia tiene que estar entre 0 y 100", donde)
		}
	}
	if abiertas > 1 {
		add("hay más de una fuente open311; los reclamos van a una sola")
	}
	for _, n := range ordenadas(c.Operaciones) {
		errs = append(errs, c.erroresOperacion(n)...)
	}
	if len(errs) > 0 {
		return fmt.Errorf("conector inválido:\n- %s", strings.Join(errs, "\n- "))
	}
	return nil
}

// ValidarOperacion revisa una sola operación (y que su fuente exista). El
// generador la usa para descartar lo que no pasaría Validar.
func (c *Conector) ValidarOperacion(nombre string) error {
	if errs := c.erroresOperacion(nombre); len(errs) > 0 {
		return errors.New(strings.Join(errs, "; "))
	}
	return nil
}

func (c *Conector) erroresOperacion(n string) []string {
	var errs []string
	add := func(f string, a ...any) { errs = append(errs, fmt.Sprintf(f, a...)) }
	o := c.Operaciones[n]
	if !slices.Contains(operacionesValidas, n) {
		return []string{fmt.Sprintf("operación %q no es del perfil", n)}
	}
	donde := "operación " + n
	f, ok := c.Fuentes[o.Fuente]
	if !ok {
		return []string{fmt.Sprintf("%s: fuente %q no existe", donde, o.Fuente)}
	}
	if slices.Contains(operacionesDeEscritura, n) && f.Tipo != "rest" {
		add("%s: las operaciones que cambian algo solo pueden ir contra una fuente rest", donde)
	}
	var usados []string // variables {{x}} o :x que la operación le pasa al sistema
	switch f.Tipo {
	case "rest":
		if o.SQL != "" || len(o.Detalle) > 0 || o.Pagina != "" {
			add("%s: sql, detalle y pagina no van en una fuente rest", donde)
		}
		if o.Metodo != "" && !slices.Contains(metodosValidos, strings.ToUpper(o.Metodo)) {
			add("%s: método %q no permitido", donde, o.Metodo)
		}
		errs = append(errs, revisarRuta(donde+": ruta", o.Ruta)...)
		usados = append(usados, marcadoresDe(o.Ruta)...)
		for _, v := range o.Consulta {
			usados = append(usados, marcadoresDe(v)...)
		}
		if o.Cuerpo != nil {
			b, err := json.Marshal(o.Cuerpo)
			if err != nil {
				add("%s: cuerpo no se puede pasar a JSON: %v", donde, err)
			}
			usados = append(usados, marcadoresDe(string(b))...)
		}
	case "sql":
		if o.Ruta != "" || o.Pagina != "" || o.Cuerpo != nil || len(o.Consulta) > 0 {
			add("%s: ruta, consulta, cuerpo y pagina no van en una fuente sql", donde)
		}
		if o.SQL == "" {
			add("%s: falta sql", donde)
		}
		for _, campo := range append([]string{""}, ordenadas(o.Detalle)...) {
			q, etiqueta := o.SQL, "sql"
			if campo != "" {
				q, etiqueta = o.Detalle[campo], "detalle "+campo
			}
			a, err := analizarSQL(q)
			if err != nil {
				add("%s: %s: %v (solo se permite una consulta SELECT)", donde, etiqueta, err)
				continue
			}
			if campo == "" {
				usados = append(usados, a.parametros...)
			}
		}
	case TipoOpen311:
		return []string{fmt.Sprintf("%s: una fuente open311 no lleva operaciones (resuelve sola %s)", donde, strings.Join(operacionesOpen311, ", "))}
	case "html":
		if o.SQL != "" || o.Ruta != "" || o.Cuerpo != nil {
			add("%s: sql, ruta y cuerpo no van en una fuente html", donde)
		}
		errs = append(errs, revisarRuta(donde+": pagina", o.Pagina)...)
		usados = append(usados, marcadoresDe(o.Pagina)...)
	}
	if slices.Contains(operacionesConDNI, n) && !slices.Contains(usados, "dni") {
		add("%s: tiene que filtrar por el DNI del titular (:dni o {{dni}}); sin eso cualquiera que sepa el número ve o cambia la gestión ajena", donde)
	}
	for _, k := range ordenadas(o.Campos) {
		cm := o.Campos[k]
		if !slices.Contains(tiposCampo, cm.Tipo) {
			add("%s: campo %s: tipo %q desconocido (texto, bool, numero, entero o fecha)", donde, k, cm.Tipo)
		}
	}
	if o.Confianza < 0 || o.Confianza > 1 {
		add("%s: confianza tiene que estar entre 0 y 1", donde)
	}
	return errs
}

// revisarRuta exige que una ruta o página empiece con "/" y no tenga
// recorridos, esquema, servidor ni variables de entorno.
func revisarRuta(donde, r string) []string {
	var errs []string
	switch {
	case r == "":
		return []string{donde + ": falta"}
	case !strings.HasPrefix(r, "/") || strings.HasPrefix(r, "//"):
		errs = append(errs, donde+": tiene que empezar con una sola \"/\"")
	}
	if strings.Contains(r, "://") || strings.ContainsAny(r, "\\@#") {
		errs = append(errs, donde+": no puede tener esquema, servidor, barra invertida, \"@\" ni \"#\"")
	}
	if strings.Contains(r, "${") {
		errs = append(errs, donde+": las variables de entorno solo van en base, cabeceras o dsn")
	}
	camino, _, _ := strings.Cut(marcador.ReplaceAllString(r, "x"), "?")
	for _, s := range strings.Split(camino, "/") {
		if s == "." || s == ".." {
			errs = append(errs, donde+": no puede tener segmentos . o ..")
			break
		}
	}
	for _, rr := range r {
		if rr < 0x20 || rr == 0x7f {
			errs = append(errs, donde+": tiene caracteres de control")
			break
		}
	}
	return errs
}

// marcadoresDe devuelve los nombres {{x}} de un texto.
func marcadoresDe(s string) []string {
	var out []string
	for _, m := range marcador.FindAllStringSubmatch(s, -1) {
		out = append(out, m[1])
	}
	return out
}

func nombreCabecera(k string) bool {
	if k == "" {
		return false
	}
	for _, r := range k {
		if !(r == '-' || r == '_' || r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z') {
			return false
		}
	}
	return true
}

func ordenadas[V any](m map[string]V) []string {
	l := make([]string, 0, len(m))
	for k := range m {
		l = append(l, k)
	}
	slices.Sort(l)
	return l
}

func valores(m map[string]string) []string {
	var l []string
	for _, k := range ordenadas(m) {
		l = append(l, m[k])
	}
	return l
}

func (c *Conector) tiene(ops ...string) bool {
	for _, o := range ops {
		if _, ok := c.Operaciones[o]; !ok {
			return false
		}
	}
	return true
}
