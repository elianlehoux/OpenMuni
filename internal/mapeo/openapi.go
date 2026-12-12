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

// LeerOpenAPI interpreta un documento OpenAPI 3 o Swagger 2.0 (JSON). De
// Swagger 2.0, muy común en sistemas municipales viejos, se leen los esquemas
// de respuesta ("schema" directo en la respuesta), los parámetros "in: body" y
// el servidor (schemes, host y basePath).
func LeerOpenAPI(b []byte) (*API, error) {
	var doc map[string]any
	if err := json.Unmarshal(b, &doc); err != nil {
		return nil, fmt.Errorf("OpenAPI no es JSON válido: %w", err)
	}
	if v, ok := doc["swagger"]; ok {
		if sv, _ := v.(string); !strings.HasPrefix(sv, "2.") {
			return nil, fmt.Errorf("versión de Swagger no soportada: %v (se leen OpenAPI 3 y Swagger 2.0)", v)
		}
	}
	api := &API{}
	if info, ok := doc["info"].(map[string]any); ok {
		api.Titulo, _ = info["title"].(string)
	}
	if ss, ok := doc["servers"].([]any); ok && len(ss) > 0 {
		if s, ok := ss[0].(map[string]any); ok {
			api.Servidor, _ = s["url"].(string)
		}
	} else if host, _ := doc["host"].(string); host != "" {
		esquema := "https"
		if l := lista(doc["schemes"]); len(l) > 0 {
			if e, _ := l[0].(string); e == "http" || e == "https" {
				esquema = e
			}
		}
		basePath, _ := doc["basePath"].(string)
		api.Servidor = esquema + "://" + host + strings.TrimSuffix(basePath, "/")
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
				if nombre == "" {
					continue // $ref roto o parámetro sin nombre
				}
				switch pm["in"] {
				case "path":
					e.ParamsRuta = append(e.ParamsRuta, nombre)
				case "query":
					e.ParamsConsulta = append(e.ParamsConsulta, nombre)
				}
			}
			esq := cuerpo(op, r)
			if esq == nil { // Swagger 2.0: el cuerpo es un parámetro "in: body"
				for _, p := range append(lista(item["parameters"]), lista(op["parameters"])...) {
					if pm, _ := r.res(p).(map[string]any); pm["in"] == "body" {
						esq, _ = r.res(pm["schema"]).(map[string]any)
					}
				}
			}
			if esq != nil {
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
		// Swagger 2.0: el esquema va directo en la respuesta.
		if m, _ := r.res(rs[code]).(map[string]any); m != nil {
			if s, _ := r.res(m["schema"]).(map[string]any); s != nil {
				return s
			}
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
	// Orden determinístico: primero los nombres típicos de listas, después el
	// resto en orden alfabético (antes dependía del orden de un map).
	nombres := make([]string, 0, len(props))
	for n := range props {
		nombres = append(nombres, n)
	}
	sort.SliceStable(nombres, func(i, j int) bool {
		pi, pj := prioridadLista(nombres[i]), prioridadLista(nombres[j])
		if pi != pj {
			return pi < pj
		}
		return nombres[i] < nombres[j]
	})
	for _, nombre := range nombres {
		pm, _ := r.res(props[nombre]).(map[string]any)
		if pm["type"] == "array" {
			if it, ok := r.res(pm["items"]).(map[string]any); ok && (it["type"] == "object" || it["properties"] != nil) {
				return true, nombre, r.aplanar(it, "", 0)
			}
		}
	}
	return false, "", r.aplanar(s, "", 0)
}

// nombresDeLista son los nombres habituales del arreglo principal de una respuesta.
var nombresDeLista = []string{"items", "data", "datos", "resultados", "results", "registros", "lista", "content", "rows"}

func prioridadLista(n string) int {
	for i, x := range nombresDeLista {
		if strings.EqualFold(n, x) {
			return i
		}
	}
	return len(nombresDeLista)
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
