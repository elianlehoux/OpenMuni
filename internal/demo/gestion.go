package demo

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"openmuni/internal/perfil"
	"openmuni/internal/plataforma"
)

// El lado del municipio: el personal de Libertador San Martín atiende con
// su propio asistente, por el MCP de gestión (/mcp/gestion), el reclamo que
// la vecina hizo por el router. Cada paso queda en la auditoría.

const claveDemo = "clave de ejemplo para la demo"

// GuionEmpleado da de alta al personal del municipio y recorre lo que haría
// el asistente de un operador de Alumbrado.
func (e *Entorno) GuionEmpleado(ctx context.Context, w io.Writer) error {
	s := e.Municipio
	if s == nil {
		return errors.New("la demo no levantó la plataforma del municipio")
	}
	fmt.Fprintln(w, "\nDel lado del municipio (MCP de gestión, para el personal):")
	p := &paso{w: w}
	p.titulo("Del otro lado: el municipio da de alta a su personal (el primer administrador sale de openmuni-plataforma -crear-admin)")
	if _, err := s.CrearAdministrador(ctx, "intendencia@libertador.example", "Intendencia (ejemplo)", claveDemo); err != nil {
		return err
	}
	admin, err := ingresar(ctx, s, "intendencia@libertador.example")
	if err != nil {
		return err
	}
	for _, u := range []plataforma.NuevoUsuario{
		{Email: "juan@libertador.example", Nombre: "Juan Operador (ejemplo)", Clave: claveDemo,
			Roles: []plataforma.RolArea{{Area: "Alumbrado", Rol: plataforma.RolOperador}}},
		{Email: "laura@libertador.example", Nombre: "Laura Jefa (ejemplo)", Clave: claveDemo,
			Roles: []plataforma.RolArea{{Area: "Alumbrado", Rol: plataforma.RolJefeArea}}},
	} {
		if _, err := s.CrearUsuario(ctx, admin, u); err != nil {
			return err
		}
		fmt.Fprintf(w, "   %s: %s en %s\n", u.Nombre, u.Roles[0].Rol, u.Roles[0].Area)
	}

	p.titulo("Juan crea en el panel un acceso para su asistente de IA y lo conecta a /mcp/gestion")
	juan, err := ingresar(ctx, s, "juan@libertador.example")
	if err != nil {
		return err
	}
	acceso, err := s.CrearAccesoAsistente(ctx, juan, "Asistente de Juan", 30)
	if err != nil {
		return err
	}
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "asistente-de-juan"}, nil).Connect(ctx,
		&mcp.StreamableClientTransport{Endpoint: e.URLMunicipio + perfil.RutaMCPGestion, HTTPClient: &http.Client{Transport: bearer(acceso.Token)}}, nil)
	if err != nil {
		return err
	}
	defer cs.Close()
	p.cs = cs
	herramientas, err := cs.ListTools(ctx, nil)
	if err != nil {
		return err
	}
	fmt.Fprintf(w, "   %d herramientas de gestión, con los permisos de Juan (vence en 30 días; se revoca desde el panel)\n", len(herramientas.Tools))

	p.titulo("\"¿Qué tengo pendiente?\"")
	var bandeja struct {
		Casos []struct {
			Numero, Titulo, Area, Plazo, Lugar string
			TextoDelVecino                     string `json:"texto_del_vecino"`
		} `json:"casos"`
		Total int `json:"total"`
	}
	if err := p.llamarGestion(ctx, perfil.HGMiBandeja, nil, &bandeja); err != nil {
		return err
	}
	if len(bandeja.Casos) == 0 {
		return errors.New("la bandeja de Alumbrado está vacía")
	}
	caso := bandeja.Casos[0]
	for _, c := range bandeja.Casos {
		fmt.Fprintf(w, "   %s %s en %s (%s)\n", c.Numero, c.Titulo, c.Lugar, c.Plazo)
	}

	p.titulo("Abre el caso: los datos de la vecina llegan enmascarados y su texto, marcado como no confiable")
	var ficha struct {
		Estado, Plazo  string
		Vecino         map[string]any `json:"vecino"`
		TextoDelVecino string         `json:"texto_del_vecino"`
		Acciones       []string       `json:"acciones"`
	}
	if err := p.llamarGestion(ctx, perfil.HGVerCaso, map[string]any{"numero": caso.Numero}, &ficha); err != nil {
		return err
	}
	fmt.Fprintf(w, "   %s, vecina %v (DNI %v), dice: %q\n   puede: %s\n", ficha.Estado, ficha.Vecino["iniciales"], ficha.Vecino["dni"],
		ficha.TextoDelVecino, strings.Join(ficha.Acciones, ", "))

	p.titulo("\"Tomalo vos\": el asistente muestra el resumen y solo confirma cuando Juan dice que sí")
	if err := p.dosPasos(ctx, perfil.HGAsignar, map[string]any{"numero": caso.Numero, "responsable_id": juan.ID}); err != nil {
		return err
	}

	p.titulo("Deja una nota interna y le responde a la vecina")
	if err := p.dosPasos(ctx, perfil.HGNotaInterna, map[string]any{"numero": caso.Numero,
		"texto": "La luminaria está en la red vieja; pedir repuesto al depósito."}); err != nil {
		return err
	}
	if err := p.dosPasos(ctx, perfil.HGResponderVecino, map[string]any{"numero": caso.Numero,
		"texto": "Recibimos tu reclamo y ya está asignado. Vamos a reemplazar la luminaria."}); err != nil {
		return err
	}

	p.titulo("Si intenta algo que no le toca, el municipio lo frena (asignar varios casos es de la jefa)")
	err = p.llamarGestion(ctx, perfil.HGAsignarVarios, map[string]any{"numeros": []string{caso.Numero}, "prioridad": "alta"}, nil)
	if err == nil {
		return errors.New("un operador hizo una acción masiva")
	}
	fmt.Fprintf(w, "   %v\n", err)

	p.titulo("La jefa mira el tablero del área")
	laura, err := ingresar(ctx, s, "laura@libertador.example")
	if err != nil {
		return err
	}
	t, err := s.ArmarTableroGestion(ctx, laura, "", "")
	if err != nil {
		return err
	}
	fmt.Fprintf(w, "   %d reclamos ingresados, %d abiertos, %d vencidos en el período %s a %s\n",
		t.Total.Ingresados, t.Total.Abiertos, t.Total.Vencidos, t.Desde, t.Hasta)

	p.titulo("Todo quedó en la auditoría encadenada")
	v, err := s.VerificarAuditoria(ctx, admin)
	if err != nil {
		return err
	}
	if !v.Integra {
		return errors.New("la auditoría no verifica: " + v.Detalle)
	}
	fmt.Fprintf(w, "   %d registros, cadena íntegra\n", v.Filas)
	return nil
}

func ingresar(ctx context.Context, s *plataforma.Store, email string) (plataforma.Actor, error) {
	tok, _, err := s.Ingresar(ctx, email, claveDemo, "127.0.0.1")
	if err != nil {
		return plataforma.Actor{}, err
	}
	return s.ResolverSesion(ctx, tok, plataforma.SesionPanel)
}

type bearer string

func (b bearer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+string(b))
	return http.DefaultTransport.RoundTrip(r)
}

// llamarGestion llama a una herramienta del MCP de gestión (sin el sobre
// del router) y decodifica el resultado.
func (p *paso) llamarGestion(ctx context.Context, herramienta string, args map[string]any, out any) error {
	if args == nil {
		args = map[string]any{}
	}
	fmt.Fprintf(p.w, "   → %s %s\n", herramienta, compacto(args))
	res, err := p.cs.CallTool(ctx, &mcp.CallToolParams{Name: herramienta, Arguments: args})
	if err != nil {
		return err
	}
	b, _ := json.Marshal(res.StructuredContent)
	if res.IsError {
		var e perfil.ErrorHerramienta
		_ = json.Unmarshal(b, &e)
		return errorHerramienta(e.Error + ". " + e.QueHacer)
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(b, out)
}

// dosPasos hace una escritura: vista previa, "confirmación" y ejecución.
func (p *paso) dosPasos(ctx context.Context, herramienta string, args map[string]any) error {
	var vista gestionVista
	if err := p.llamarGestion(ctx, herramienta, args, &vista); err != nil {
		return err
	}
	fmt.Fprintf(p.w, "   resumen: %s\n", vista.Resumen)
	for _, a := range vista.Advertencias {
		fmt.Fprintf(p.w, "   ojo: %s\n", a)
	}
	conf := copia(args)
	conf["token_confirmacion"] = vista.Token
	fmt.Fprintln(p.w, "   (Juan confirma)")
	return p.llamarGestion(ctx, herramienta, conf, nil)
}

type gestionVista struct {
	Resumen      string   `json:"resumen"`
	Advertencias []string `json:"advertencias"`
	Token        string   `json:"token_confirmacion"`
}
