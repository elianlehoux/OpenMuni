// Package router es el conector único del vecino: un servidor MCP que sabe
// qué organismos existen (municipios, provincias, organismos nacionales),
// a cuál le toca cada localidad y cómo hablar con cada uno.
package router

import (
	"fmt"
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

// Organismo es una entrada del registro.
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
}

// Registro es la lista de organismos conectados.
type Registro struct {
	Organismos []Organismo `yaml:"organismos"`
	porID      map[string]*Organismo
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
		r.porID[o.ID] = o
	}
	return nil
}

// Buscar devuelve un organismo por id.
func (r *Registro) Buscar(id string) (*Organismo, bool) {
	o, ok := r.porID[id]
	return o, ok
}

// Filtrar por nivel y provincia (vacío = todos).
func (r *Registro) Filtrar(nivel, provincia string) []Organismo {
	var out []Organismo
	for _, o := range r.Organismos {
		if nivel != "" && o.Nivel != nivel {
			continue
		}
		if provincia != "" && normal(o.Provincia) != normal(provincia) {
			continue
		}
		out = append(out, o)
	}
	return out
}

// ParaLocalidad devuelve, en orden, el municipio de esa localidad, su
// provincia y los organismos nacionales: todo lo que le toca a un vecino de ahí.
func (r *Registro) ParaLocalidad(localidad, provincia string) []Organismo {
	loc := normal(localidad)
	var muni, prov, nac []Organismo
	provDeMuni := normal(provincia)
	for _, o := range r.Organismos {
		if o.Nivel != Municipal {
			continue
		}
		if provDeMuni != "" && normal(o.Provincia) != provDeMuni {
			continue
		}
		for _, l := range o.Localidades {
			if normal(l) == loc {
				muni = append(muni, o)
				if provDeMuni == "" {
					provDeMuni = normal(o.Provincia)
				}
				break
			}
		}
	}
	for _, o := range r.Organismos {
		switch {
		case o.Nivel == Provincial && provDeMuni != "" && normal(o.Provincia) == provDeMuni:
			prov = append(prov, o)
		case o.Nivel == Nacional:
			nac = append(nac, o)
		}
	}
	return append(append(muni, prov...), nac...)
}

var acentos = strings.NewReplacer("á", "a", "é", "e", "í", "i", "ó", "o", "ú", "u", "ü", "u", "ñ", "n")

func normal(s string) string { return acentos.Replace(strings.ToLower(strings.TrimSpace(s))) }
