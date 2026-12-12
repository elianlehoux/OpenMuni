// Package router es el conector único del vecino: un servidor MCP que sabe
// qué organismos existen (municipios, provincias, organismos nacionales),
// a cuál le toca cada localidad y cómo hablar con cada uno.
package router

import (
	"fmt"
	"net"
	"net/url"
	"os"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"
)

// Niveles de gobierno.
const (
	Municipal  = "municipal"
	Provincial = "provincial"
	Nacional   = "nacional"
)

// Organismo es una entrada del registro. El registro es configuración de
// confianza: lo escribe quien opera el router, no el organismo.
type Organismo struct {
	ID          string   `yaml:"id" json:"id"`
	Nombre      string   `yaml:"nombre" json:"nombre"`
	Nivel       string   `yaml:"nivel" json:"nivel"`
	Provincia   string   `yaml:"provincia,omitempty" json:"provincia,omitempty"`
	Localidades []string `yaml:"localidades,omitempty" json:"localidades,omitempty"`
	MCP         string   `yaml:"mcp" json:"-"`
	Conector    string   `yaml:"conector,omitempty" json:"conector,omitempty"`
	Temas       []string `yaml:"temas,omitempty" json:"temas,omitempty"`
	// Bloqueadas son herramientas que el router no deja usar en este organismo
	// (por ejemplo, acciones con efecto legal que todavía no tienen login).
	Bloqueadas []string `yaml:"bloqueadas,omitempty" json:"-"`
	// Extensiones son herramientas propias del organismo (fuera del perfil)
	// que el router acepta reenviar con usar_herramienta. Las que no están en
	// esta lista no se ofrecen ni se ejecutan.
	Extensiones []string `yaml:"extensiones,omitempty" json:"-"`
	// CodigoINDEC y Contacto (email institucional) vienen del descriptor
	// público del organismo (federado.go).
	CodigoINDEC string `yaml:"codigo_indec,omitempty" json:"codigo_indec,omitempty"`
	Contacto    string `yaml:"contacto,omitempty" json:"contacto,omitempty"`
}

// Registro es la lista de organismos conectados.
type Registro struct {
	Organismos []Organismo `yaml:"organismos"`

	porID        map[string]*Organismo
	porLocalidad map[string][]*Organismo // localidad normalizada → municipios
	provinciales map[string][]*Organismo // provincia normalizada → organismos provinciales
	nacionales   []*Organismo
}

// LeerRegistro lee el YAML del registro y lo valida.
func LeerRegistro(ruta string) (*Registro, error) {
	b, err := os.ReadFile(ruta)
	if err != nil {
		return nil, err
	}
	var r Registro
	if err := yaml.Unmarshal(b, &r); err != nil {
		return nil, err
	}
	return &r, r.indexar()
}

// NuevoRegistro arma un registro desde código (tests y demo).
func NuevoRegistro(orgs ...Organismo) (*Registro, error) {
	r := &Registro{Organismos: orgs}
	return r, r.indexar()
}

func (r *Registro) indexar() error {
	r.porID = map[string]*Organismo{}
	r.porLocalidad = map[string][]*Organismo{}
	r.provinciales = map[string][]*Organismo{}
	r.nacionales = nil
	for i := range r.Organismos {
		o := &r.Organismos[i]
		if o.ID == "" || o.MCP == "" {
			return fmt.Errorf("organismo %d: faltan id o mcp", i)
		}
		if !slices.Contains([]string{Municipal, Provincial, Nacional}, o.Nivel) {
			return fmt.Errorf("organismo %s: nivel %q inválido", o.ID, o.Nivel)
		}
		if _, dup := r.porID[o.ID]; dup {
			return fmt.Errorf("organismo %s repetido", o.ID)
		}
		if err := validarURLMCP(o.MCP); err != nil {
			return fmt.Errorf("organismo %s: %w", o.ID, err)
		}
		if o.Nivel != Nacional && strings.TrimSpace(o.Provincia) == "" {
			return fmt.Errorf("organismo %s: un organismo %s necesita provincia", o.ID, o.Nivel)
		}
		if o.Nombre == "" {
			o.Nombre = o.ID
		}
		r.porID[o.ID] = o
		switch o.Nivel {
		case Municipal:
			for _, l := range o.Localidades {
				k := normalLocalidad(l)
				if !slices.Contains(r.porLocalidad[k], o) {
					r.porLocalidad[k] = append(r.porLocalidad[k], o)
				}
			}
		case Provincial:
			k := normalProvincia(o.Provincia)
			r.provinciales[k] = append(r.provinciales[k], o)
		case Nacional:
			r.nacionales = append(r.nacionales, o)
		}
	}
	return nil
}

// validarURLMCP exige una URL http(s) con host. HTTP plano solo se acepta
// dentro de una red propia (la máquina local, IPs privadas o nombres de un
// solo nivel, como los servicios de docker compose); por internet, HTTPS.
func validarURLMCP(s string) error {
	u, err := url.Parse(s)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return fmt.Errorf("mcp %q no es una URL http(s) válida", s)
	}
	if u.User != nil {
		return fmt.Errorf("mcp %q: no pongas credenciales en la URL", s)
	}
	if u.Scheme == "http" && !esLocal(u.Hostname()) {
		return fmt.Errorf("mcp %q: fuera de la red propia hace falta https", s)
	}
	return nil
}

func esLocal(host string) bool {
	if ip := net.ParseIP(host); ip != nil {
		return ip.IsLoopback() || ip.IsPrivate()
	}
	return host == "localhost" || !strings.Contains(host, ".")
}

// Buscar devuelve un organismo por id.
func (r *Registro) Buscar(id string) (*Organismo, bool) {
	o, ok := r.porID[strings.TrimSpace(id)]
	return o, ok
}

// Filtrar por nivel y provincia (vacío = todos).
func (r *Registro) Filtrar(nivel, provincia string) []Organismo {
	out := []Organismo{}
	p := normalProvincia(provincia)
	for _, o := range r.Organismos {
		if nivel != "" && o.Nivel != strings.ToLower(strings.TrimSpace(nivel)) {
			continue
		}
		if provincia != "" && normalProvincia(o.Provincia) != p {
			continue
		}
		out = append(out, o)
	}
	return out
}

// ParaLocalidad devuelve, en orden, los municipios de esa localidad, sus
// provincias y los organismos nacionales: todo lo que le toca a un vecino de
// ahí. Si la localidad es ambigua (el mismo nombre en dos provincias) devuelve
// todos los candidatos; usá Ubicar para saber si hay que preguntar.
func (r *Registro) ParaLocalidad(localidad, provincia string) []Organismo {
	u := r.Ubicar(localidad, provincia)
	var out []Organismo
	for _, o := range r.organismosDe(u, true) {
		out = append(out, *o)
	}
	return out
}

// Candidato es una localidad posible cuando el nombre no alcanza para decidir.
type Candidato struct {
	Localidad string `json:"localidad"`
	Provincia string `json:"provincia"`
	Municipio string `json:"municipio,omitempty"`
	// Conectado dice si ese municipio ya está en OpenMuni.
	Conectado bool   `json:"conectado"`
	Organismo string `json:"organismo,omitempty"`
}

// Ubicacion es el resultado de resolver una localidad contra el registro.
type Ubicacion struct {
	// Resuelta es true cuando se sabe con certeza qué le toca al vecino.
	Resuelta bool `json:"resuelta"`
	// Ambigua es true cuando hay varios lugares posibles y hay que preguntar.
	Ambigua bool `json:"ambigua"`
	// NecesitaProvincia es true cuando la localidad no se conoce y sin la
	// provincia no se puede saber qué organismo provincial le corresponde.
	NecesitaProvincia bool `json:"necesita_provincia,omitempty"`
	// Aproximada es true cuando el nombre no coincide exacto y hay que
	// confirmar el candidato con el vecino.
	Aproximada bool        `json:"aproximada,omitempty"`
	Localidad  string      `json:"localidad,omitempty"`
	Provincia  string      `json:"provincia,omitempty"`
	Candidatos []Candidato `json:"candidatos,omitempty"`
	Pregunta   string      `json:"pregunta_sugerida,omitempty"`
	Nota       string      `json:"nota,omitempty"`

	municipios []*Organismo
	provincias []string // normalizadas
}

// Ubicar resuelve una localidad (y opcionalmente su provincia) contra el
// registro local, sin red. No descarta homónimos: si "San Martín" existe en
// dos provincias y no se dio la provincia, devuelve los dos como candidatos.
func (r *Registro) Ubicar(localidad, provincia string) Ubicacion {
	loc, prov := normalLocalidad(localidad), normalProvincia(provincia)
	u := Ubicacion{Localidad: strings.TrimSpace(localidad), Provincia: strings.TrimSpace(provincia)}
	if loc == "" {
		if prov != "" {
			u.Resuelta, u.provincias = true, []string{prov}
			u.Provincia = r.nombreProvincia(prov, provincia)
		} else {
			u.NecesitaProvincia = true
			u.Pregunta = "¿En qué localidad y provincia vive (o hace el trámite) el vecino?"
		}
		return u
	}

	filtrar := func(l []*Organismo) []*Organismo {
		if prov == "" {
			return l
		}
		var out []*Organismo
		for _, o := range l {
			if normalProvincia(o.Provincia) == prov {
				out = append(out, o)
			}
		}
		return out
	}
	munis := filtrar(r.porLocalidad[loc])
	if len(munis) == 0 { // coincidencia aproximada: "Libertador Gral. San Martín"
		claves := make([]string, 0, len(r.porLocalidad))
		for k := range r.porLocalidad {
			claves = append(claves, k)
		}
		slices.Sort(claves)
		for _, k := range claves {
			if parecida(loc, k) {
				for _, o := range filtrar(r.porLocalidad[k]) {
					if !slices.Contains(munis, o) {
						munis = append(munis, o)
					}
				}
			}
		}
		u.Aproximada = len(munis) > 0
	}

	switch {
	case len(munis) == 0:
		// El municipio no está conectado. Con la provincia, igual se muestra
		// lo provincial; sin ella hay que preguntar (antes la nota prometía lo
		// provincial y no lo mostraba).
		if prov != "" {
			u.Resuelta, u.provincias = true, []string{prov}
			u.Provincia = r.nombreProvincia(prov, provincia)
			if len(r.provinciales[prov]) > 0 {
				u.Nota = "El municipio de " + u.Localidad + " todavía no está conectado a OpenMuni. Te muestro lo provincial y lo nacional."
			} else {
				u.Nota = "Ni el municipio de " + u.Localidad + " ni la provincia están conectados todavía. Te muestro lo nacional."
			}
		} else {
			u.NecesitaProvincia = true
			u.Pregunta = "¿En qué provincia queda " + u.Localidad + "?"
			u.Nota = "No encuentro " + u.Localidad + " entre los municipios conectados. Con la provincia te muestro lo provincial; mientras tanto, esto es lo nacional."
		}
	default:
		u.municipios = munis
		u.provincias = provinciasDe(munis)
		for _, o := range munis {
			u.Candidatos = append(u.Candidatos, candidatoDe(o, loc))
		}
		switch {
		case u.Aproximada && len(munis) == 1:
			c := u.Candidatos[0]
			u.Pregunta = fmt.Sprintf("¿Te referís a %s (%s)?", c.Localidad, c.Provincia)
		case len(u.provincias) > 1 || u.Aproximada:
			u.Ambigua = true
			u.Pregunta = preguntaCandidatos(u.Candidatos)
		default:
			u.Resuelta = true
			u.Provincia = munis[0].Provincia
			u.Candidatos = nil
		}
	}
	return u
}

func candidatoDe(o *Organismo, loc string) Candidato {
	nombre := o.Localidades[0]
	for _, l := range o.Localidades {
		if n := normalLocalidad(l); n == loc || parecida(loc, n) {
			nombre = l
			break
		}
	}
	return Candidato{Localidad: nombre, Provincia: o.Provincia, Municipio: o.Nombre, Conectado: true, Organismo: o.ID}
}

func provinciasDe(l []*Organismo) []string {
	var out []string
	for _, o := range l {
		if p := normalProvincia(o.Provincia); !slices.Contains(out, p) {
			out = append(out, p)
		}
	}
	return out
}

func preguntaCandidatos(cs []Candidato) string {
	var ops []string
	for _, c := range cs {
		ops = append(ops, fmt.Sprintf("%s (%s)", c.Localidad, c.Provincia))
	}
	if len(ops) == 2 {
		return "¿Es " + ops[0] + " o " + ops[1] + "?"
	}
	return "¿Cuál de estos lugares es: " + strings.Join(ops, ", ") + "?"
}

// nombreProvincia devuelve el nombre de la provincia como figura en el
// registro (con acentos), o el que escribió el vecino si no figura.
func (r *Registro) nombreProvincia(prov, escrito string) string {
	for _, o := range r.Organismos {
		if o.Provincia != "" && normalProvincia(o.Provincia) == prov {
			return o.Provincia
		}
	}
	return strings.TrimSpace(escrito)
}

// organismosDe arma la lista ordenada de organismos de una ubicación
// (municipios, provincias, nacionales), sin repetir. Con candidatos, incluye
// los organismos de todos ellos (sirve para buscar en paralelo mientras el
// vecino aclara dónde vive).
func (r *Registro) organismosDe(u Ubicacion, conCandidatos bool) []*Organismo {
	var out []*Organismo
	agregar := func(o *Organismo) {
		if !slices.Contains(out, o) {
			out = append(out, o)
		}
	}
	if u.Resuelta || conCandidatos {
		for _, o := range u.municipios {
			agregar(o)
		}
		for _, p := range u.provincias {
			for _, o := range r.provinciales[p] {
				agregar(o)
			}
		}
	}
	for _, o := range r.nacionales {
		agregar(o)
	}
	return out
}
