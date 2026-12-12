package router

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// LocalidadOficial es una localidad según un nomenclador oficial.
type LocalidadOficial struct {
	Nombre       string `json:"nombre"`
	Provincia    string `json:"provincia"`
	Departamento string `json:"departamento,omitempty"`
	Municipio    string `json:"municipio,omitempty"`
}

// Nomenclador resuelve localidades que no están en el registro, para saber
// al menos a qué provincia pertenecen. Es opcional: sin él el router usa
// solo su registro.
type Nomenclador interface {
	BuscarLocalidades(ctx context.Context, localidad, provincia string) ([]LocalidadOficial, error)
}

// GeorefBase es la API pública de normalización geográfica del Estado
// argentino.
const GeorefBase = "https://apis.datos.gob.ar/georef/api"

// Georef consulta la API Georef. Las pruebas la usan contra un servidor
// local; nunca contra la API real.
type Georef struct {
	Base string // por defecto GeorefBase
	HTTP *http.Client
}

// BuscarLocalidades implementa Nomenclador.
func (g *Georef) BuscarLocalidades(ctx context.Context, localidad, provincia string) ([]LocalidadOficial, error) {
	base := strings.TrimRight(g.Base, "/")
	if base == "" {
		base = GeorefBase
	}
	c := g.HTTP
	if c == nil {
		c = &http.Client{Timeout: 4 * time.Second}
	}
	q := url.Values{"nombre": {localidad}, "max": {"10"},
		"campos": {"nombre,provincia.nombre,departamento.nombre,municipio.nombre"}}
	if provincia != "" {
		q.Set("provincia", provincia)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/localidades?"+q.Encode(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	res, err := c.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("georef: %s", res.Status)
	}
	var v struct {
		Localidades []struct {
			Nombre       string                  `json:"nombre"`
			Provincia    struct{ Nombre string } `json:"provincia"`
			Departamento struct{ Nombre string } `json:"departamento"`
			Municipio    struct{ Nombre string } `json:"municipio"`
		} `json:"localidades"`
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&v); err != nil {
		return nil, fmt.Errorf("georef: %w", err)
	}
	var out []LocalidadOficial
	for _, l := range v.Localidades {
		out = append(out, LocalidadOficial{
			Nombre:       limpiarTexto(l.Nombre, 120),
			Provincia:    limpiarTexto(l.Provincia.Nombre, 120),
			Departamento: limpiarTexto(l.Departamento.Nombre, 120),
			Municipio:    limpiarTexto(l.Municipio.Nombre, 120),
		})
	}
	return out, nil
}

// ubicar resuelve la localidad con el registro y, si no la conoce y hay
// nomenclador, le pregunta a qué provincia pertenece.
func (r *Router) ubicar(ctx context.Context, localidad, provincia string) Ubicacion {
	u := r.reg.Ubicar(localidad, provincia)
	if r.opts.Nomenclador == nil || len(u.municipios) > 0 || strings.TrimSpace(localidad) == "" {
		return u
	}
	ctx, cancel := context.WithTimeout(ctx, r.opts.TimeoutLectura)
	defer cancel()
	ls, err := r.opts.Nomenclador.BuscarLocalidades(ctx, localidad, provincia)
	if err != nil || len(ls) == 0 {
		return u
	}
	var provs []string
	var cands []Candidato
	for _, l := range ls {
		p := normalProvincia(l.Provincia)
		if p == "" {
			continue
		}
		if provincia != "" && p != normalProvincia(provincia) {
			continue
		}
		if !contieneTexto(provs, p) {
			provs = append(provs, p)
			cands = append(cands, Candidato{Localidad: l.Nombre, Provincia: l.Provincia, Municipio: l.Municipio})
		}
	}
	switch {
	case len(provs) == 1:
		v := r.reg.Ubicar(localidad, cands[0].Provincia)
		v.Nota = strings.TrimSpace(v.Nota + " Ubicada con el nomenclador oficial: " + cands[0].Localidad + " está en " + cands[0].Provincia + ".")
		return v
	case len(provs) > 1:
		u.NecesitaProvincia = false
		u.Ambigua = true
		u.Candidatos = cands
		u.Pregunta = preguntaCandidatos(cands)
		u.Nota = "Hay varias localidades con ese nombre y su municipio no está conectado a OpenMuni. Con la provincia te muestro lo provincial; mientras tanto, esto es lo nacional."
	}
	return u
}

func contieneTexto(l []string, s string) bool {
	for _, e := range l {
		if e == s {
			return true
		}
	}
	return false
}
