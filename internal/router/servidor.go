package router

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"openmuni/internal/perfil"
)

// Opciones del router.
type Opciones struct {
	// TimeoutOrganismo es lo máximo que se espera a cada organismo en una
	// consulta en paralelo. Un municipio lento no frena a los demás.
	TimeoutOrganismo time.Duration
	HTTPClient       *http.Client
}

// Router mantiene una conexión MCP por organismo y las reutiliza.
type Router struct {
	reg  *Registro
	opts Opciones

	mu       sync.Mutex
	sesiones map[string]*mcp.ClientSession
}

// Nuevo crea el router.
func Nuevo(reg *Registro, opts Opciones) *Router {
	if opts.TimeoutOrganismo == 0 {
		opts.TimeoutOrganismo = 4 * time.Second
	}
	if opts.HTTPClient == nil {
		opts.HTTPClient = &http.Client{Timeout: 30 * time.Second}
	}
	return &Router{reg: reg, opts: opts, sesiones: map[string]*mcp.ClientSession{}}
}

// Cerrar cierra todas las conexiones.
func (r *Router) Cerrar() {
	r.mu.Lock()
	defer r.mu.Unlock()
	for id, s := range r.sesiones {
		s.Close()
		delete(r.sesiones, id)
	}
}

func (r *Router) sesion(ctx context.Context, o *Organismo) (*mcp.ClientSession, error) {
	r.mu.Lock()
	s, ok := r.sesiones[o.ID]
	r.mu.Unlock()
	if ok {
		return s, nil
	}
	c := mcp.NewClient(&mcp.Implementation{Name: "openmuni-router", Version: perfil.Version}, nil)
	s, err := c.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: o.MCP, HTTPClient: r.opts.HTTPClient, DisableStandaloneSSE: true, MaxRetries: -1}, nil)
	if err != nil {
		return nil, fmt.Errorf("no pude conectar con %s: %w", o.Nombre, err)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if prev, ok := r.sesiones[o.ID]; ok { // otro goroutine conectó primero
		s.Close()
		return prev, nil
	}
	r.sesiones[o.ID] = s
	return s, nil
}

func (r *Router) olvidar(id string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if s, ok := r.sesiones[id]; ok {
		s.Close()
		delete(r.sesiones, id)
	}
}

// Llamar ejecuta una herramienta en un organismo, con un reintento si la
// conexión se había caído.
func (r *Router) Llamar(ctx context.Context, organismo, herramienta string, args any) (*mcp.CallToolResult, error) {
	o, ok := r.reg.Buscar(organismo)
	if !ok {
		return nil, fmt.Errorf("no conozco el organismo %q; usá donde_hago_mi_tramite o listar_organismos", organismo)
	}
	if slices.Contains(o.Bloqueadas, herramienta) {
		return nil, fmt.Errorf("%s no habilitó %q por este canal", o.Nombre, herramienta)
	}
	for intento := 0; ; intento++ {
		s, err := r.sesion(ctx, o)
		if err != nil {
			return nil, err
		}
		res, err := s.CallTool(ctx, &mcp.CallToolParams{Name: herramienta, Arguments: args})
		if err != nil && intento == 0 && ctx.Err() == nil {
			r.olvidar(o.ID)
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("%s no respondió: %w", o.Nombre, err)
		}
		return res, nil
	}
}

// Herramientas lista las herramientas que ofrece un organismo.
func (r *Router) Herramientas(ctx context.Context, organismo string) ([]*mcp.Tool, error) {
	o, ok := r.reg.Buscar(organismo)
	if !ok {
		return nil, fmt.Errorf("no conozco el organismo %q", organismo)
	}
	s, err := r.sesion(ctx, o)
	if err != nil {
		return nil, err
	}
	res, err := s.ListTools(ctx, nil)
	if err != nil {
		r.olvidar(o.ID)
		return nil, err
	}
	var out []*mcp.Tool
	for _, t := range res.Tools {
		if !slices.Contains(o.Bloqueadas, t.Name) {
			out = append(out, t)
		}
	}
	return out, nil
}

// ---- herramientas propias del router ----

type (
	inLugar struct {
		Localidad string `json:"localidad" jsonschema:"ciudad o pueblo donde vive o hace el trámite el vecino"`
		Provincia string `json:"provincia,omitempty" jsonschema:"provincia, para desambiguar"`
	}
	inListar struct {
		Nivel     string `json:"nivel,omitempty" jsonschema:"municipal, provincial o nacional"`
		Provincia string `json:"provincia,omitempty"`
	}
	inBuscarTodo struct {
		Texto      string   `json:"texto" jsonschema:"qué quiere hacer el vecino, en pocas palabras"`
		Localidad  string   `json:"localidad,omitempty" jsonschema:"si se indica, busca en su municipio, su provincia y los organismos nacionales"`
		Provincia  string   `json:"provincia,omitempty"`
		Organismos []string `json:"organismos,omitempty" jsonschema:"ids de organismos donde buscar; vacío = según localidad o todos"`
	}
	inOrganismo struct {
		Organismo string `json:"organismo" jsonschema:"id del organismo"`
	}
	inUsar struct {
		Organismo   string         `json:"organismo" jsonschema:"id del organismo"`
		Herramienta string         `json:"herramienta" jsonschema:"nombre de la herramienta, de herramientas_de_organismo"`
		Argumentos  map[string]any `json:"argumentos,omitempty"`
	}

	outOrganismos struct {
		Organismos []Organismo `json:"organismos"`
		Nota       string      `json:"nota,omitempty"`
	}
	resultadoBusqueda struct {
		Organismo string                  `json:"organismo"`
		Nombre    string                  `json:"nombre"`
		Nivel     string                  `json:"nivel"`
		Tramites  []perfil.TramiteResumen `json:"tramites"`
	}
	outBusqueda struct {
		Resultados   []resultadoBusqueda `json:"resultados"`
		SinRespuesta []string            `json:"sin_respuesta,omitempty"`
		Demora       string              `json:"demora"`
	}
	outHerramientas struct {
		Herramientas []herramienta `json:"herramientas"`
	}
	herramienta struct {
		Nombre      string `json:"nombre"`
		Descripcion string `json:"descripcion"`
		Esquema     any    `json:"esquema"`
	}
)

// Servidor arma el servidor MCP del router: el único conector que instala el vecino.
func (r *Router) Servidor(ctx context.Context) (*mcp.Server, error) {
	s := mcp.NewServer(&mcp.Implementation{Name: "openmuni", Title: "OpenMuni", Version: perfil.Version}, &mcp.ServerOptions{
		Instructions: "OpenMuni conecta al vecino con su municipio, su provincia y los organismos nacionales con un solo conector. " +
			"Primero averiguá dónde vive con donde_hago_mi_tramite; después usá buscar_tramites y las demás herramientas pasando el id del organismo. " +
			"Las acciones que cambian algo devuelven primero un resumen: mostráselo al vecino y repetí con confirmado=true solo si dice que sí.",
	})
	ro := &mcp.ToolAnnotations{ReadOnlyHint: true, IdempotentHint: true}

	mcp.AddTool(s, &mcp.Tool{Name: "donde_hago_mi_tramite", Description: "Dada una localidad, devuelve los organismos que le tocan al vecino: su municipio, su provincia y los nacionales.", Annotations: ro},
		func(_ context.Context, _ *mcp.CallToolRequest, in inLugar) (*mcp.CallToolResult, outOrganismos, error) {
			l := r.reg.ParaLocalidad(in.Localidad, in.Provincia)
			out := outOrganismos{Organismos: l}
			if len(l) == 0 || l[0].Nivel != Municipal {
				out.Nota = "Ese municipio todavía no está conectado a OpenMuni. Te muestro lo provincial y nacional que sí está."
			}
			return nil, out, nil
		})
	mcp.AddTool(s, &mcp.Tool{Name: "listar_organismos", Description: "Lista los organismos conectados, filtrando por nivel o provincia.", Annotations: ro},
		func(_ context.Context, _ *mcp.CallToolRequest, in inListar) (*mcp.CallToolResult, outOrganismos, error) {
			return nil, outOrganismos{Organismos: r.reg.Filtrar(in.Nivel, in.Provincia)}, nil
		})
	mcp.AddTool(s, &mcp.Tool{Name: "buscar_tramites", Description: "Busca un trámite en varios organismos a la vez (en paralelo). Con localidad, busca en lo que le toca a ese vecino.", Annotations: ro},
		func(ctx context.Context, _ *mcp.CallToolRequest, in inBuscarTodo) (*mcp.CallToolResult, outBusqueda, error) {
			return nil, r.buscarEnParalelo(ctx, in), nil
		})
	mcp.AddTool(s, &mcp.Tool{Name: "herramientas_de_organismo", Description: "Lista todas las herramientas de un organismo, incluidas las que no son del perfil común.", Annotations: ro},
		func(ctx context.Context, _ *mcp.CallToolRequest, in inOrganismo) (*mcp.CallToolResult, outHerramientas, error) {
			ts, err := r.Herramientas(ctx, in.Organismo)
			var out outHerramientas
			for _, t := range ts {
				out.Herramientas = append(out.Herramientas, herramienta{t.Name, t.Description, t.InputSchema})
			}
			return nil, out, err
		})
	s.AddTool(&mcp.Tool{Name: "usar_herramienta", Description: "Usa una herramienta propia de un organismo (las que lista herramientas_de_organismo).",
		InputSchema: map[string]any{"type": "object", "required": []string{"organismo", "herramienta"}, "properties": map[string]any{
			"organismo":   map[string]any{"type": "string", "description": "id del organismo"},
			"herramienta": map[string]any{"type": "string"},
			"argumentos":  map[string]any{"type": "object"},
		}}},
		func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			var in inUsar
			if err := json.Unmarshal(req.Params.Arguments, &in); err != nil {
				return errorTexto("argumentos inválidos"), nil
			}
			res, err := r.Llamar(ctx, in.Organismo, in.Herramienta, in.Argumentos)
			if err != nil {
				return errorTexto(err.Error()), nil
			}
			return res, nil
		})

	// Las herramientas del perfil común, con un parámetro "organismo" agregado.
	defs, err := perfil.Herramientas(ctx)
	if err != nil {
		return nil, err
	}
	for _, d := range defs {
		if d.Name == perfil.HBuscarTramites {
			continue // la reemplaza la búsqueda en paralelo
		}
		t := *d
		t.InputSchema = conOrganismo(d.InputSchema)
		t.Description = d.Description + " Indicá el organismo (id de donde_hago_mi_tramite)."
		t.OutputSchema = nil // la respuesta la arma el organismo
		nombre := d.Name
		s.AddTool(&t, func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			args := map[string]any{}
			if len(req.Params.Arguments) > 0 {
				if err := json.Unmarshal(req.Params.Arguments, &args); err != nil {
					return errorTexto("argumentos inválidos"), nil
				}
			}
			org, _ := args["organismo"].(string)
			delete(args, "organismo")
			res, err := r.Llamar(ctx, org, nombre, args)
			if err != nil {
				return errorTexto(err.Error()), nil
			}
			return res, nil
		})
	}
	return s, nil
}

func conOrganismo(esquema any) map[string]any {
	var m map[string]any
	b, _ := json.Marshal(esquema)
	_ = json.Unmarshal(b, &m)
	if m == nil {
		m = map[string]any{"type": "object"}
	}
	props, _ := m["properties"].(map[string]any)
	if props == nil {
		props = map[string]any{}
	}
	props = maps.Clone(props)
	props["organismo"] = map[string]any{"type": "string", "description": "id del organismo (municipio, provincia u organismo nacional)"}
	m["properties"] = props
	req, _ := m["required"].([]any)
	m["required"] = append(req, "organismo")
	return m
}

func errorTexto(msg string) *mcp.CallToolResult {
	return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: msg}}}
}

func (r *Router) buscarEnParalelo(ctx context.Context, in inBuscarTodo) outBusqueda {
	t0 := time.Now()
	var orgs []Organismo
	switch {
	case len(in.Organismos) > 0:
		for _, id := range in.Organismos {
			if o, ok := r.reg.Buscar(id); ok {
				orgs = append(orgs, *o)
			}
		}
	case in.Localidad != "":
		orgs = r.reg.ParaLocalidad(in.Localidad, in.Provincia)
	default:
		orgs = r.reg.Organismos
	}

	type parcial struct {
		res resultadoBusqueda
		err error
	}
	ch := make(chan parcial, len(orgs))
	for _, o := range orgs {
		go func() {
			cctx, cancel := context.WithTimeout(ctx, r.opts.TimeoutOrganismo)
			defer cancel()
			res, err := r.Llamar(cctx, o.ID, perfil.HBuscarTramites, map[string]any{"texto": in.Texto})
			p := parcial{res: resultadoBusqueda{Organismo: o.ID, Nombre: o.Nombre, Nivel: o.Nivel}}
			switch {
			case err != nil:
				p.err = err
			case res.IsError:
				p.err = errors.New(textoDe(res))
			default:
				var v struct {
					Tramites []perfil.TramiteResumen `json:"tramites"`
				}
				b, _ := json.Marshal(res.StructuredContent)
				_ = json.Unmarshal(b, &v)
				for i := range v.Tramites {
					v.Tramites[i].Organismo = o.ID
				}
				p.res.Tramites = v.Tramites
			}
			ch <- p
		}()
	}
	var out outBusqueda
	orden := map[string]int{Municipal: 0, Provincial: 1, Nacional: 2}
	for range orgs {
		p := <-ch
		if p.err != nil {
			out.SinRespuesta = append(out.SinRespuesta, p.res.Nombre)
			continue
		}
		if len(p.res.Tramites) > 0 {
			out.Resultados = append(out.Resultados, p.res)
		}
	}
	sort.Slice(out.Resultados, func(i, j int) bool {
		a, b := out.Resultados[i], out.Resultados[j]
		if orden[a.Nivel] != orden[b.Nivel] {
			return orden[a.Nivel] < orden[b.Nivel]
		}
		return a.Nombre < b.Nombre
	})
	sort.Strings(out.SinRespuesta)
	if out.Resultados == nil {
		out.Resultados = []resultadoBusqueda{}
	}
	out.Demora = time.Since(t0).Round(time.Millisecond).String()
	return out
}

func textoDe(res *mcp.CallToolResult) string {
	var b strings.Builder
	for _, c := range res.Content {
		if t, ok := c.(*mcp.TextContent); ok {
			b.WriteString(t.Text)
		}
	}
	return b.String()
}
