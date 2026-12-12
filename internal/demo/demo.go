// Package demo levanta OpenMuni completo en un solo proceso: tres organismos
// con la plataforma propia (municipio, provincia y nación), un municipio con
// un sistema viejo enchufado con un conector generado por openmuni-mapear, y
// el router que los une. Todos los datos son de ejemplo.
package demo

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"openmuni/internal/adaptador"
	"openmuni/internal/gestionmcp"
	"openmuni/internal/legado"
	"openmuni/internal/mapeo"
	"openmuni/internal/perfil"
	"openmuni/internal/plataforma"
	"openmuni/internal/router"
)

// Entorno es todo lo levantado.
type Entorno struct {
	Router   *router.Router
	Conector []byte // conector de Villa Ejemplo generado automáticamente
	Informe  mapeo.Informe
	// Municipio es la plataforma de Libertador San Martín, que además
	// publica el MCP de gestión para su personal en URLMunicipio/mcp/gestion.
	Municipio    *plataforma.Store
	URLMunicipio string
	cierres      []func()
}

// Cerrar apaga todo.
func (e *Entorno) Cerrar() {
	for i := len(e.cierres) - 1; i >= 0; i-- {
		e.cierres[i]()
	}
}

// Levantar arranca los organismos y el router. raiz es la carpeta del repo.
func Levantar(ctx context.Context, raiz string) (*Entorno, error) {
	e := &Entorno{}
	var orgs []router.Organismo
	plataformas := []struct {
		semilla, nivel string
		localidades    []string
		bloqueadas     []string
	}{
		{"libertador-san-martin.json", router.Municipal, []string{"Libertador San Martín", "Puiggari"}, nil},
		{"provincia-entre-rios.json", router.Provincial, nil, nil},
		{"nacional.json", router.Nacional, nil, []string{perfil.HIniciarTramite}},
	}
	for _, p := range plataformas {
		sem, err := plataforma.LeerSemilla(filepath.Join(raiz, "semillas", p.semilla))
		if err != nil {
			e.Cerrar()
			return nil, err
		}
		s, err := plataforma.Abrir(":memory:", sem.Municipio, "America/Argentina/Cordoba")
		if err != nil {
			e.Cerrar()
			return nil, err
		}
		if err := s.Cargar(ctx, sem); err != nil {
			e.Cerrar()
			return nil, err
		}
		cfg := plataforma.Config{}
		if p.nivel == router.Municipal {
			cfg.MCPGestion = gestionmcp.Handler(s, gestionmcp.Opciones{})
		}
		srv := httptest.NewServer(plataforma.APICon(s, cfg))
		e.cierres = append(e.cierres, func() { srv.Close(); s.Cerrar() })
		if p.nivel == router.Municipal {
			e.Municipio, e.URLMunicipio = s, srv.URL
		}
		provincia := sem.Municipio.Provincia
		orgs = append(orgs, router.Organismo{ID: sem.Municipio.ID, Nombre: sem.Municipio.Nombre, Nivel: p.nivel,
			Provincia: provincia, Localidades: p.localidades, MCP: srv.URL + "/mcp", Conector: "plataforma", Bloqueadas: p.bloqueadas})
	}

	// Villa Ejemplo: sistema viejo + conector generado en el momento.
	v, err := LevantarVillaEjemplo(ctx)
	if err != nil {
		e.Cerrar()
		return nil, err
	}
	e.cierres = append(e.cierres, v.Cerrar)
	e.Conector, e.Informe = v.Conector, v.Informe
	orgs = append(orgs, router.Organismo{ID: v.Municipio.ID, Nombre: v.Municipio.Nombre, Nivel: router.Municipal, Provincia: "Entre Ríos",
		Localidades: []string{"Villa Ejemplo"}, MCP: v.URLMCP, Conector: "adaptador"})

	reg, err := router.NuevoRegistro(orgs...)
	if err != nil {
		e.Cerrar()
		return nil, err
	}
	e.Router = router.Nuevo(reg, router.Opciones{})
	e.cierres = append(e.cierres, e.Router.Cerrar)
	return e, nil
}

// Villa es el municipio de ejemplo con un sistema viejo (simulado) enchufado
// por el adaptador, con un conector que genera openmuni-mapear en el momento.
type Villa struct {
	Municipio perfil.Municipio
	URLMCP    string // servidor MCP del adaptador
	URLViejo  string // API, portal y OpenAPI del sistema viejo
	BaseDatos string // archivo SQLite de expedientes del sistema viejo
	Conector  []byte
	Informe   mapeo.Informe
	cierres   []func()
}

// Cerrar apaga el adaptador y el sistema viejo y borra sus archivos.
func (v *Villa) Cerrar() {
	for i := len(v.cierres) - 1; i >= 0; i-- {
		v.cierres[i]()
	}
}

// Datos de Villa Ejemplo que ya trae el sistema viejo simulado.
const (
	ExpedienteVilla    = "2026-0815"
	DNIExpedienteVilla = "28111222"
)

// LevantarVillaEjemplo arranca el sistema viejo simulado, lo releva, genera
// el conector y lo sirve por MCP con el adaptador.
func LevantarVillaEjemplo(ctx context.Context) (*Villa, error) {
	v := &Villa{Municipio: perfil.Municipio{ID: "villa-ejemplo", Nombre: "Municipalidad de Villa Ejemplo (sistema existente, simulado)",
		Provincia: "Entre Ríos", Aviso: "Datos de ejemplo para demostración."}}
	dir, err := os.MkdirTemp("", "openmuni-demo-")
	if err != nil {
		return nil, err
	}
	v.cierres = append(v.cierres, func() { os.RemoveAll(dir) })
	v.BaseDatos = filepath.Join(dir, "legado.db")
	sis, err := legado.Abrir(v.BaseDatos)
	if err != nil {
		v.Cerrar()
		return nil, err
	}
	viejo := httptest.NewServer(sis.Handler())
	v.cierres = append(v.cierres, func() { viejo.Close(); sis.Cerrar() })
	v.URLViejo = viejo.URL
	rel, err := mapeo.Relevar(ctx, mapeo.Origenes{OpenAPI: viejo.URL + "/openapi.json", SQLite: v.BaseDatos,
		HTML: []string{viejo.URL + "/portal/municipio"}}, nil)
	if err != nil {
		v.Cerrar()
		return nil, err
	}
	c, inf := mapeo.Generar(mapeo.Entrada{Organismo: v.Municipio, API: rel.API, BaseAPI: viejo.URL,
		Tablas: rel.Tablas, DSN: "file:" + v.BaseDatos + "?mode=ro", Paginas: rel.Paginas})
	v.Informe = inf
	if v.Conector, err = mapeo.YAML(c, inf, "demo"); err != nil {
		v.Cerrar()
		return nil, err
	}
	b, err := adaptador.Nuevo(c, nil)
	if err != nil {
		v.Cerrar()
		return nil, err
	}
	ad := httptest.NewServer(perfil.Handler(perfil.NuevoServidor(b, v.Municipio.ID)))
	v.cierres = append(v.cierres, func() { ad.Close(); b.Cerrar() })
	v.URLMCP = ad.URL + "/mcp"
	return v, nil
}

// Handler expone el router por HTTP (MCP en /mcp).
func (e *Entorno) Handler(ctx context.Context) (http.Handler, error) {
	srv, err := e.Router.Servidor(ctx)
	if err != nil {
		return nil, err
	}
	mux := http.NewServeMux()
	mux.Handle("/mcp", mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv },
		&mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true}))
	return mux, nil
}

// Cliente conecta un cliente MCP al router, en memoria.
func (e *Entorno) Cliente(ctx context.Context) (*mcp.ClientSession, error) {
	srv, err := e.Router.Servidor(ctx)
	if err != nil {
		return nil, err
	}
	ts, tc := mcp.NewInMemoryTransports()
	if _, err := srv.Connect(ctx, ts, nil); err != nil {
		return nil, err
	}
	return mcp.NewClient(&mcp.Implementation{Name: "vecino-demo"}, nil).Connect(ctx, tc, nil)
}

type paso struct {
	w  io.Writer
	cs *mcp.ClientSession
	n  int
}

func (p *paso) titulo(s string) {
	p.n++
	fmt.Fprintf(p.w, "\n%d. %s\n", p.n, s)
}

func (p *paso) llamar(ctx context.Context, herramienta string, args map[string]any, out any) error {
	fmt.Fprintf(p.w, "   → %s %s\n", herramienta, compacto(args))
	res, err := p.cs.CallTool(ctx, &mcp.CallToolParams{Name: herramienta, Arguments: args})
	if err != nil {
		return err
	}
	if res.IsError {
		var t []string
		for _, c := range res.Content {
			if tc, ok := c.(*mcp.TextContent); ok {
				t = append(t, tc.Text)
			}
		}
		txt := strings.Join(t, " ")
		var f struct {
			Error struct {
				Mensaje  string `json:"mensaje"`
				QueHacer string `json:"que_hacer"`
			} `json:"error"`
		}
		if json.Unmarshal([]byte(txt), &f) == nil && f.Error.Mensaje != "" {
			txt = f.Error.Mensaje + ". " + f.Error.QueHacer
		}
		return errorHerramienta(txt)
	}
	b, _ := json.Marshal(res.StructuredContent)
	// Las herramientas del perfil devuelven lo del organismo envuelto; las
	// propias del router (buscar_tramites, consultar_seguimiento) se leen
	// enteras.
	var env struct {
		Datos json.RawMessage `json:"datos_del_organismo"`
	}
	propia := herramienta == "buscar_tramites" || herramienta == router.HConsultarSeguimiento
	if json.Unmarshal(b, &env) == nil && len(env.Datos) > 0 && !propia {
		b = env.Datos
	}
	return json.Unmarshal(b, out)
}

// confirmar prepara la segunda llamada de una acción en dos pasos: agrega el
// token_confirmacion de la vista previa (sin él no se ejecuta nada) y
// confirmado=true, que solo lo usan los organismos con el perfil 0.1.
func confirmar(args map[string]any, vista map[string]any) {
	args["confirmado"] = true
	if tok, ok := vista["token_confirmacion"].(string); ok && tok != "" {
		args["token_confirmacion"] = tok
	}
}

type errorHerramienta string

func (e errorHerramienta) Error() string { return string(e) }

func compacto(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

// Guion recorre lo que haría un asistente de IA por una vecina de Puiggari.
func Guion(ctx context.Context, cs *mcp.ClientSession, w io.Writer) error {
	p := &paso{w: w, cs: cs}
	vecina := map[string]any{"nombre": "Ana Pérez (ejemplo)", "dni": "30111222"}

	p.titulo("Una vecina de Puiggari pregunta dónde hace sus trámites")
	var donde struct {
		Organismos []router.OrganismoVecino `json:"organismos"`
	}
	if err := p.llamar(ctx, "ubicar_vecino", map[string]any{"localidad": "Puiggari"}, &donde); err != nil {
		return err
	}
	for _, o := range donde.Organismos {
		fmt.Fprintf(w, "   %-10s %s: %s\n", o.Nivel, o.Nombre, strings.Join(o.Funciones, ", "))
	}

	p.titulo("Busca \"licencia\" en todos sus organismos a la vez")
	var bus struct {
		Resultados []struct {
			Nombre string `json:"nombre"`
			Datos  struct {
				Tramites []perfil.TramiteResumen `json:"tramites"`
			} `json:"datos_del_organismo"`
		} `json:"resultados"`
		Demora string `json:"demora"`
	}
	if err := p.llamar(ctx, "buscar_tramites", map[string]any{"texto": "licencia", "localidad": "Puiggari"}, &bus); err != nil {
		return err
	}
	for _, r := range bus.Resultados {
		for _, t := range r.Datos.Tramites {
			fmt.Fprintf(w, "   %s: %s\n", r.Nombre, t.Nombre)
		}
	}
	fmt.Fprintf(w, "   (respondieron todos en %s)\n", bus.Demora)

	p.titulo("Reclama por una luminaria en su municipio (primero ve el resumen, después confirma)")
	var cats struct {
		Categorias []perfil.Categoria `json:"categorias"`
	}
	if err := p.llamar(ctx, "listar_categorias_reclamo", map[string]any{"organismo": "libertador-san-martin"}, &cats); err != nil {
		return err
	}
	cat := cats.Categorias[0].ID
	for _, c := range cats.Categorias {
		if t := strings.ToLower(c.ID + " " + c.Nombre); c.DerivaA == nil && (strings.Contains(t, "lumin") || strings.Contains(t, "luz")) {
			cat = c.ID
			break
		}
	}
	rec := map[string]any{"organismo": "libertador-san-martin", "categoria": cat, "descripcion": "Luminaria apagada hace una semana",
		"direccion": "Calle de ejemplo 123", "vecino": vecina}
	var vista map[string]any
	if err := p.llamar(ctx, "crear_reclamo", rec, &vista); err != nil {
		return err
	}
	fmt.Fprintf(w, "   resumen: %v\n", vista["resumen"])
	confirmar(rec, vista)
	var r1 struct {
		Reclamo *perfil.Reclamo `json:"reclamo"`
	}
	if err := p.llamar(ctx, "crear_reclamo", rec, &r1); err != nil {
		return err
	}
	if r1.Reclamo == nil {
		return errors.New("no se creó el reclamo")
	}
	fmt.Fprintf(w, "   reclamo %s, estado %s (con clave de seguimiento para ver el detalle)\n", r1.Reclamo.Numero, r1.Reclamo.Estado)

	p.titulo("Más tarde pregunta \"¿cómo va mi reclamo?\" solo con el número")
	var seg struct {
		Seguimiento router.Seguimiento `json:"seguimiento"`
	}
	if err := p.llamar(ctx, router.HConsultarSeguimiento, map[string]any{"numero": r1.Reclamo.Numero, "localidad": "Puiggari"}, &seg); err != nil {
		return err
	}
	if seg.Seguimiento.EnPalabras == "" {
		return errors.New("consultar_seguimiento no explicó el estado")
	}
	fmt.Fprintf(w, "   %s: %s\n   próximo paso: %s\n", seg.Seguimiento.Numero, seg.Seguimiento.EnPalabras, seg.Seguimiento.ProximoPaso)

	p.titulo("Pregunta qué día pasa la basura y qué farmacia está de turno")
	var basura perfil.Recoleccion
	if err := p.llamar(ctx, perfil.HRecoleccion, map[string]any{"organismo": "libertador-san-martin", "barrio": "Puiggari"}, &basura); err != nil {
		return err
	}
	fmt.Fprintf(w, "   zona %s, calendario en %s\n", basura.Zona, basura.Calendario)
	for i, x := range basura.Proximas {
		if i == 3 {
			break
		}
		nota := ""
		if x.Nota != "" {
			nota = " (" + x.Nota + ")"
		}
		fmt.Fprintf(w, "   %s: %s de %s a %s%s\n", x.Texto, x.Tipo, x.Desde, x.Hasta, nota)
	}
	var farm struct {
		Farmacias []perfil.FarmaciaTurno `json:"farmacias"`
	}
	if err := p.llamar(ctx, perfil.HFarmacias, map[string]any{"organismo": "libertador-san-martin"}, &farm); err != nil {
		return err
	}
	if len(farm.Farmacias) == 0 {
		fmt.Fprintln(w, "   el municipio no tiene cargado el turno de farmacias para hoy (el router no inventa uno)")
	}
	for _, f := range farm.Farmacias {
		fmt.Fprintf(w, "   %s, %s (%s)\n", f.Nombre, f.Direccion, f.Horario)
	}

	p.titulo("Busca si alguien encontró un perro (el contacto solo aparece si quien reportó lo autorizó)")
	var perdidas struct {
		Reportes []perfil.ReporteMascota `json:"reportes"`
	}
	if err := p.llamar(ctx, perfil.HBuscarPerdidas, map[string]any{"organismo": "libertador-san-martin", "especie": "perro"}, &perdidas); err != nil {
		return err
	}
	for _, m := range perdidas.Reportes {
		contacto := m.Contacto
		if contacto == "" {
			contacto = "sin contacto público: " + m.ComoContactar
		}
		fmt.Fprintf(w, "   %s %s en %s: %s\n", m.Numero, m.Tipo, m.Zona, contacto)
	}

	if err := guionModulos(ctx, p, vecina); err != nil {
		return err
	}

	p.titulo("Consulta un expediente en Villa Ejemplo, que tiene un sistema viejo enchufado con un conector generado")
	var ex struct {
		Numero     string `json:"numero"`
		Tramite    string `json:"tramite"`
		Estado     string `json:"estado"`
		AreaActual string `json:"area_actual"`
	}
	if err := p.llamar(ctx, "consultar_expediente", map[string]any{"organismo": "villa-ejemplo", "numero": "2026-0815", "dni": "28111222"}, &ex); err != nil {
		return err
	}
	fmt.Fprintf(w, "   %s (%s): %s, en %s\n", ex.Numero, ex.Tramite, ex.Estado, ex.AreaActual)

	p.titulo("Saca turno para renovar el DNI en el organismo nacional")
	var svs struct {
		Servicios []perfil.ServicioTurno `json:"servicios"`
	}
	if err := p.llamar(ctx, "listar_servicios_turnos", map[string]any{"organismo": "nacional"}, &svs); err != nil {
		return err
	}
	var cupos struct {
		Cupos []perfil.Cupo `json:"cupos"`
	}
	if err := p.llamar(ctx, "turnos_disponibles", map[string]any{"organismo": "nacional", "servicio_id": svs.Servicios[0].ID}, &cupos); err != nil {
		return err
	}
	if len(cupos.Cupos) == 0 {
		return errors.New("no hay cupos")
	}
	fmt.Fprintf(w, "   %d horarios libres; el primero es %s\n", len(cupos.Cupos), cupos.Cupos[0].Inicio)
	res := map[string]any{"organismo": "nacional", "servicio_id": svs.Servicios[0].ID,
		"inicio": cupos.Cupos[0].Inicio, "vecino": vecina}
	var vistaTurno map[string]any
	if err := p.llamar(ctx, "reservar_turno", res, &vistaTurno); err != nil {
		return err
	}
	fmt.Fprintf(w, "   resumen: %v\n", vistaTurno["resumen"])
	confirmar(res, vistaTurno)
	var t struct {
		Turno *perfil.Turno `json:"turno"`
	}
	if err := p.llamar(ctx, "reservar_turno", res, &t); err != nil {
		return err
	}
	if t.Turno == nil {
		return errors.New("no se reservó el turno")
	}
	fmt.Fprintf(w, "   turno %s para %s\n", t.Turno.Codigo, t.Turno.Inicio)

	p.titulo("Intenta iniciar un trámite nacional online, que el registro deja bloqueado para el router")
	var nada map[string]any
	err := p.llamar(ctx, "iniciar_tramite", map[string]any{"organismo": "nacional", "tramite_id": "dni-renovacion", "vecino": vecina}, &nada)
	var eh errorHerramienta
	if !errors.As(err, &eh) {
		return fmt.Errorf("esperaba que el router lo bloqueara, obtuve %v", err)
	}
	fmt.Fprintf(w, "   el router responde: %s\n", eh)
	return nil
}
