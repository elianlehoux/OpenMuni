// Package adaptador conecta el sistema que un municipio ya tiene (una API
// REST, una base de datos o un portal web) al perfil MCP municipal, sin
// tocar ese sistema. Todo se describe en un archivo YAML (el "conector"),
// que se puede escribir a mano o generar con openmuni-mapear.
package adaptador

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"openmuni/internal/perfil"
)

// Conector es la descripción completa de cómo hablar con un sistema existente.
type Conector struct {
	Version     string               `yaml:"version"`
	Organismo   perfil.Municipio     `yaml:"organismo"`
	Fuentes     map[string]Fuente    `yaml:"fuentes"`
	Operaciones map[string]Operacion `yaml:"operaciones"`
}

// Fuente es un sistema del municipio: rest, sql o html.
type Fuente struct {
	Tipo      string            `yaml:"tipo"`
	Base      string            `yaml:"base,omitempty"`      // rest y html: URL base; admite ${VARIABLE}
	Cabeceras map[string]string `yaml:"cabeceras,omitempty"` // rest: admite ${VARIABLE} de entorno
	Driver    string            `yaml:"driver,omitempty"`    // sql: por ahora "sqlite"
	DSN       string            `yaml:"dsn,omitempty"`       // sql: admite ${VARIABLE}
	Timeout   time.Duration     `yaml:"timeout,omitempty"`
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
	"info_municipio", perfil.HBuscarTramites, "ver_tramite", perfil.HIniciarTramite, "consultar_expediente",
	"listar_categorias_reclamo", perfil.HCrearReclamo, "consultar_reclamo",
	"listar_servicios_turnos", "turnos_disponibles", "reservar_turno", "cancelar_turno",
}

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

// Validar revisa que el conector sea coherente antes de usarlo.
func (c *Conector) Validar() error {
	var errs []string
	if c.Organismo.ID == "" || c.Organismo.Nombre == "" {
		errs = append(errs, "organismo.id y organismo.nombre son obligatorios")
	}
	for n, f := range c.Fuentes {
		switch f.Tipo {
		case "rest", "html":
			if f.Base == "" {
				errs = append(errs, fmt.Sprintf("fuente %s: falta base", n))
			}
		case "sql":
			if f.Driver != "sqlite" {
				errs = append(errs, fmt.Sprintf("fuente %s: driver %q no soportado todavía (solo sqlite)", n, f.Driver))
			}
			if f.DSN == "" {
				errs = append(errs, fmt.Sprintf("fuente %s: falta dsn", n))
			}
		default:
			errs = append(errs, fmt.Sprintf("fuente %s: tipo %q desconocido (rest, sql o html)", n, f.Tipo))
		}
	}
	for n, o := range c.Operaciones {
		if !slices.Contains(operacionesValidas, n) {
			errs = append(errs, fmt.Sprintf("operación %q no es del perfil", n))
			continue
		}
		f, ok := c.Fuentes[o.Fuente]
		if !ok {
			errs = append(errs, fmt.Sprintf("operación %s: fuente %q no existe", n, o.Fuente))
			continue
		}
		switch f.Tipo {
		case "rest":
			if o.Ruta == "" {
				errs = append(errs, fmt.Sprintf("operación %s: falta ruta", n))
			}
		case "sql":
			for _, q := range append([]string{o.SQL}, valores(o.Detalle)...) {
				if !soloLectura(q) {
					errs = append(errs, fmt.Sprintf("operación %s: solo se permiten consultas SELECT", n))
				}
			}
		case "html":
			if o.Pagina == "" {
				errs = append(errs, fmt.Sprintf("operación %s: falta pagina", n))
			}
		}
	}
	if len(errs) > 0 {
		return fmt.Errorf("conector inválido:\n- %s", strings.Join(errs, "\n- "))
	}
	return nil
}

func valores(m map[string]string) []string {
	var l []string
	for _, v := range m {
		l = append(l, v)
	}
	return l
}

func soloLectura(q string) bool {
	q = strings.ToLower(strings.TrimSpace(q))
	if strings.Contains(strings.TrimSuffix(q, ";"), ";") {
		return false
	}
	return strings.HasPrefix(q, "select") || strings.HasPrefix(q, "with")
}

func (c *Conector) tiene(ops ...string) bool {
	for _, o := range ops {
		if _, ok := c.Operaciones[o]; !ok {
			return false
		}
	}
	return true
}
