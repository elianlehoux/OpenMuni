package mapeo

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

// Endpoint es una operación de la API existente, ya leída de su OpenAPI.
type Endpoint struct {
	Metodo         string        `json:"metodo"`
	Ruta           string        `json:"ruta"`
	OperationID    string        `json:"operation_id,omitempty"`
	Resumen        string        `json:"resumen,omitempty"`
	ParamsRuta     []string      `json:"params_ruta,omitempty"`
	ParamsConsulta []string      `json:"params_consulta,omitempty"`
	Lista          bool          `json:"lista"`              // la respuesta es una lista
	ListaEn        string        `json:"lista_en,omitempty"` // ruta al arreglo dentro de la respuesta
	Respuesta      []CampoFuente `json:"respuesta,omitempty"`
	Cuerpo         []CampoFuente `json:"cuerpo,omitempty"`
}

// CampoFuente es un campo del sistema existente.
type CampoFuente struct {
	Ruta string   `json:"ruta"`
	Tipo string   `json:"tipo,omitempty"`
	Desc string   `json:"desc,omitempty"`
	Enum []string `json:"enum,omitempty"`
}

// API es lo que se sabe de una API REST existente.
type API struct {
	Titulo    string     `json:"titulo"`
	Servidor  string     `json:"servidor,omitempty"`
	Endpoints []Endpoint `json:"endpoints"`
}

// LeerOpenAPI interpreta un documento OpenAPI 3 (JSON).
func LeerOpenAPI(b []byte) (*API, error) {
	var doc map[string]any
	if err := json.Unmarshal(b, &doc); err != nil {
		return nil, fmt.Errorf("OpenAPI no es JSON válido: %w", err)
	}
	api := &API{}
	if info, ok := doc["info"].(map[string]any); ok {
		api.Titulo, _ = info["title"].(string)
	}
	if ss, ok := doc["servers"].([]any); ok && len(ss) > 0 {
		if s, ok := ss[0].(map[string]any); ok {
			api.Servidor, _ = s["url"].(string)
		}
	}
	r := resolutor{doc: doc}
	paths, _ := doc["paths"].(map[string]any)
	rutas := make([]string, 0, len(paths))
	for p := range paths {
		rutas = append(rutas, p)
	}
	sort.Strings(rutas)
	for _, ruta := range rutas {
		item, _ := paths[ruta].(map[string]any)
		for _, metodo := range []string{"get", "post", "put", "patch"} {
			op, ok := item[metodo].(map[string]any)
			if !ok {
				continue
			}
			e := Endpoint{Metodo: strings.ToUpper(metodo), Ruta: ruta}
			e.OperationID, _ = op["operationId"].(string)
			e.Resumen, _ = op["summary"].(string)
			for _, p := range append(lista(item["parameters"]), lista(op["parameters"])...) {
				pm, _ := r.res(p).(map[string]any)
				nombre, _ := pm["name"].(string)
				switch pm["in"] {
				case "path":
					e.ParamsRuta = append(e.ParamsRuta, nombre)
				case "query":
					e.ParamsConsulta = append(e.ParamsConsulta, nombre)
				}
			}
			if esq := cuerpo(op, r); esq != nil {
				e.Cuerpo = r.aplanar(esq, "", 0)
			}
			if esq := respuesta(op, r); esq != nil {
				e.Lista, e.ListaEn, e.Respuesta = r.analizarRespuesta(esq)
			}
			api.Endpoints = append(api.Endpoints, e)
		}
	}
	return api, nil
}

func lista(v any) []any { l, _ := v.([]any); return l }

type resolutor struct{ doc map[string]any }

func (r resolutor) res(v any) any {
	for i := 0; i < 10; i++ {
		m, ok := v.(map[string]any)
		if !ok {
			return v
		}
		ref, ok := m["$ref"].(string)
		if !ok || !strings.HasPrefix(ref, "#/") {
			return v
		}
		var cur any = r.doc
		for _, p := range strings.Split(strings.TrimPrefix(ref, "#/"), "/") {
			cm, _ := cur.(map[string]any)
			cur = cm[p]
		}
		v = cur
	}
	return v
}

func contenidoJSON(v any, r resolutor) map[string]any {
	m, _ := r.res(v).(map[string]any)
	c, _ := m["content"].(map[string]any)
	for tipo, x := range c {
		if strings.Contains(tipo, "json") {
			xm, _ := x.(map[string]any)
			s, _ := r.res(xm["schema"]).(map[string]any)
			return s
		}
	}
	return nil
}

func cuerpo(op map[string]any, r resolutor) map[string]any {
	return contenidoJSON(op["requestBody"], r)
}

func respuesta(op map[string]any, r resolutor) map[string]any {
	rs, _ := op["responses"].(map[string]any)
	for _, code := range []string{"200", "201", "default"} {
		if s := contenidoJSON(rs[code], r); s != nil {
			return s
		}
	}
	return nil
}

func (r resolutor) analizarRespuesta(s map[string]any) (bool, string, []CampoFuente) {
	if s["type"] == "array" {
		it, _ := r.res(s["items"]).(map[string]any)
		return true, "", r.aplanar(it, "", 0)
	}
	props, _ := s["properties"].(map[string]any)
	for nombre, p := range props {
		pm, _ := r.res(p).(map[string]any)
		if pm["type"] == "array" {
			if it, ok := r.res(pm["items"]).(map[string]any); ok && (it["type"] == "object" || it["properties"] != nil) {
				return true, nombre, r.aplanar(it, "", 0)
			}
		}
	}
	return false, "", r.aplanar(s, "", 0)
}

func (r resolutor) aplanar(s map[string]any, pre string, prof int) []CampoFuente {
	props, _ := s["properties"].(map[string]any)
	nombres := make([]string, 0, len(props))
	for n := range props {
		nombres = append(nombres, n)
	}
	sort.Strings(nombres)
	var out []CampoFuente
	for _, n := range nombres {
		pm, _ := r.res(props[n]).(map[string]any)
		ruta := pre + n
		tipo, _ := pm["type"].(string)
		if (tipo == "object" || pm["properties"] != nil) && prof < 2 {
			out = append(out, r.aplanar(pm, ruta+".", prof+1)...)
			continue
		}
		c := CampoFuente{Ruta: ruta, Tipo: tipo}
		c.Desc, _ = pm["description"].(string)
		for _, e := range lista(pm["enum"]) {
			if s, ok := e.(string); ok {
				c.Enum = append(c.Enum, s)
			}
		}
		out = append(out, c)
	}
	return out
}
