package router

import (
	"context"
	crand "crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"openmuni/internal/perfil"
)

// Opciones del router. Los ceros toman valores por defecto razonables.
type Opciones struct {
	// TimeoutLectura es lo máximo que se espera a un organismo en una
	// herramienta que solo lee (incluida cada rama de la búsqueda en
	// paralelo). Por defecto 5 s.
	TimeoutLectura time.Duration
	// TimeoutOrganismo es el nombre anterior de TimeoutLectura; se usa si
	// TimeoutLectura no está puesto.
	TimeoutOrganismo time.Duration
	// TimeoutEscritura es lo máximo que se espera en una herramienta que
	// escribe. Por defecto 15 s.
	TimeoutEscritura time.Duration
	// Reintentos de una lectura que falló por la red (las escrituras nunca se
	// reintentan). Por defecto 2.
	Reintentos int

	// MaxConcurrencia limita los pedidos en vuelo hacia todos los organismos;
	// MaxPorHost, hacia un mismo servidor. Por defecto 64 y 8.
	MaxConcurrencia int
	MaxPorHost      int

	// FallasParaCortar fallas seguidas de un organismo abren el corte: durante
	// PausaCorte no se le manda nada y se responde enseguida que no está
	// disponible. Después se deja pasar un pedido de prueba. Por defecto 5 y 30 s.
	FallasParaCortar int
	PausaCorte       time.Duration

	// VidaSesion es cuánto se reutiliza una conexión MCP con un organismo
	// antes de renovarla; MaxSesiones, cuántas se mantienen abiertas.
	// Por defecto 10 min y 256.
	VidaSesion  time.Duration
	MaxSesiones int
	// VidaCatalogo es cuánto se recuerda la lista de herramientas de cada
	// organismo. Por defecto 5 min.
	VidaCatalogo time.Duration
	// VidaCache es cuánto se recuerda la respuesta de una lectura que no
	// depende del vecino (catálogo de trámites, información útil; ver
	// cache.go); MaxCache, cuántas respuestas. Por defecto 2 min y 1024.
	// VidaCache negativa la desactiva.
	VidaCache time.Duration
	MaxCache  int

	// MaxRespuesta es el tamaño máximo (bytes) de una respuesta de un
	// organismo; MaxTexto, el largo máximo (caracteres) de cada texto que se
	// le pasa al modelo. Por defecto 1 MiB y 2000.
	MaxRespuesta int
	MaxTexto     int
	// MaxOrganismosBusqueda limita los ids explícitos en buscar_tramites.
	// Por defecto 20.
	MaxOrganismosBusqueda int

	HTTPClient *http.Client
	// Nomenclador, si está, resuelve localidades que no están en el registro
	// (por ejemplo la API Georef). Sin él, el router solo usa el registro.
	Nomenclador Nomenclador
	// Reloj permite fijar la hora en pruebas.
	Reloj func() time.Time
}

func (o *Opciones) completar() {
	def := func(d *time.Duration, v time.Duration) {
		if *d <= 0 {
			*d = v
		}
	}
	defi := func(d *int, v int) {
		if *d <= 0 {
			*d = v
		}
	}
	if o.TimeoutLectura <= 0 {
		o.TimeoutLectura = o.TimeoutOrganismo
	}
	def(&o.TimeoutLectura, 5*time.Second)
	o.TimeoutOrganismo = o.TimeoutLectura
	def(&o.TimeoutEscritura, 15*time.Second)
	if o.Reintentos == 0 {
		o.Reintentos = 2
	}
	defi(&o.MaxConcurrencia, 64)
	defi(&o.MaxPorHost, 8)
	defi(&o.FallasParaCortar, 5)
	def(&o.PausaCorte, 30*time.Second)
	def(&o.VidaSesion, 10*time.Minute)
	defi(&o.MaxSesiones, 256)
	def(&o.VidaCatalogo, 5*time.Minute)
	if o.VidaCache == 0 {
		o.VidaCache = 2 * time.Minute
	}
	defi(&o.MaxCache, 1024)
	defi(&o.MaxRespuesta, 1<<20)
	defi(&o.MaxTexto, 2000)
	defi(&o.MaxOrganismosBusqueda, 20)
	if o.Reloj == nil {
		o.Reloj = time.Now
	}
	o.HTTPClient = clienteSeguro(o.HTTPClient, o.TimeoutEscritura+5*time.Second, int64(o.MaxRespuesta)*2)
}

// clienteSeguro copia el cliente HTTP y le agrega: no seguir redirecciones
// (un organismo no puede mandar al router a otro lado) y un tope de tamaño a
// cada respuesta.
func clienteSeguro(c *http.Client, timeout time.Duration, maxBytes int64) *http.Client {
	var out http.Client
	if c != nil {
		out = *c
	} else {
		out.Timeout = timeout
	}
	base := out.Transport
	if base == nil {
		base = http.DefaultTransport
	}
	out.Transport = &transporteLimitado{base: base, max: maxBytes}
	out.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &out
}

type transporteLimitado struct {
	base http.RoundTripper
	max  int64
}

func (t *transporteLimitado) RoundTrip(r *http.Request) (*http.Response, error) {
	res, err := t.base.RoundTrip(r)
	if err != nil || res.Body == nil {
		return res, err
	}
	res.Body = &cuerpoLimitado{ReadCloser: res.Body, resto: t.max}
	return res, nil
}

var errRespuestaGrande = errors.New("la respuesta del organismo es demasiado grande")

type cuerpoLimitado struct {
	io.ReadCloser
	resto int64
}

func (c *cuerpoLimitado) Read(p []byte) (int, error) {
	if c.resto <= 0 {
		return 0, errRespuestaGrande
	}
	if int64(len(p)) > c.resto {
		p = p[:c.resto]
	}
	n, err := c.ReadCloser.Read(p)
	c.resto -= int64(n)
	return n, err
}

// ---- errores para el modelo ----

// Códigos de Fallo.
const (
	FalloOrganismoDesconocido = "organismo_desconocido"
	FalloBloqueada            = "bloqueada"
	FalloNoSoportado          = "no_soportado"
	FalloNoDisponible         = "organismo_no_disponible"
	FalloSinRespuesta         = "sin_respuesta"
	FalloIncierto             = "resultado_incierto"
	FalloRechazado            = "rechazado"
	FalloRespuestaInvalida    = "respuesta_invalida"
	FalloArgumentos           = "argumentos_invalidos"
	FalloDelOrganismo         = "error_del_organismo"
)

// Alternativa es otro organismo que sí ofrece la función pedida.
type Alternativa struct {
	Organismo string `json:"organismo"`
	Nombre    string `json:"nombre"`
	Nivel     string `json:"nivel"`
}

// Fallo es un error pensado para el modelo: qué pasó, qué hacer, y si tiene
// sentido reintentar. El router lo devuelve como resultado con isError y
// estos campos en structuredContent.error.
type Fallo struct {
	Codigo              string        `json:"codigo"`
	Mensaje             string        `json:"mensaje"`
	QueHacer            string        `json:"que_hacer"`
	HerramientaSugerida string        `json:"herramienta_sugerida,omitempty"`
	Alternativas        []Alternativa `json:"alternativas,omitempty"`
	SePuedeReintentar   bool          `json:"se_puede_reintentar"`
	causa               error
}

func (f *Fallo) Error() string {
	if f.causa != nil {
		return f.Mensaje + ": " + f.causa.Error()
	}
	return f.Mensaje
}

func (f *Fallo) Unwrap() error { return f.causa }

// ---- conexiones ----

type conexion struct {
	s          *mcp.ClientSession
	creada     time.Time
	usada      time.Time
	usos       int // llamadas en curso
	descartada bool
}

// tomar devuelve una conexión MCP con el organismo, abriéndola si hace falta.
// Cada tomar va con un soltar.
func (r *Router) tomar(ctx context.Context, o *Organismo) (*conexion, error) {
	ahora := r.opts.Reloj()
	r.mu.Lock()
	if c, ok := r.conexiones[o.ID]; ok {
		if ahora.Sub(c.creada) < r.opts.VidaSesion {
			c.usos++
			c.usada = ahora
			r.mu.Unlock()
			return c, nil
		}
		r.descartarLocked(o.ID, c) // vencida: se renueva
	}
	r.mu.Unlock()

	cli := mcp.NewClient(&mcp.Implementation{Name: "openmuni-router", Version: perfil.Version}, nil)
	s, err := cli.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: o.MCP, HTTPClient: r.opts.HTTPClient,
		DisableStandaloneSSE: true, MaxRetries: -1}, nil)
	if err != nil {
		return nil, err
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	if prev, ok := r.conexiones[o.ID]; ok && ahora.Sub(prev.creada) < r.opts.VidaSesion { // otra goroutine conectó primero
		go s.Close()
		prev.usos++
		prev.usada = ahora
		return prev, nil
	}
	for len(r.conexiones) >= r.opts.MaxSesiones {
		r.desalojarLocked()
	}
	c := &conexion{s: s, creada: ahora, usada: ahora, usos: 1}
	r.conexiones[o.ID] = c
	return c, nil
}

// soltar devuelve la conexión. Si se rompió, se descarta; se cierra recién
// cuando nadie más la está usando.
func (r *Router) soltar(o *Organismo, c *conexion, rota bool) {
	r.mu.Lock()
	c.usos--
	if rota && r.conexiones[o.ID] == c {
		delete(r.conexiones, o.ID)
		c.descartada = true
	}
	cerrar := c.descartada && c.usos == 0
	r.mu.Unlock()
	if cerrar {
		c.s.Close()
	}
}

func (r *Router) descartarLocked(id string, c *conexion) {
	delete(r.conexiones, id)
	c.descartada = true
	if c.usos == 0 {
		go c.s.Close()
	}
}

// desalojarLocked saca la conexión usada hace más tiempo (preferentemente una
// que no esté en uso).
func (r *Router) desalojarLocked() {
	var id string
	var vieja *conexion
	for k, c := range r.conexiones {
		mejor := vieja == nil || (c.usos == 0 && vieja.usos > 0) ||
			((c.usos == 0) == (vieja.usos == 0) && c.usada.Before(vieja.usada))
		if mejor {
			id, vieja = k, c
		}
	}
	if vieja != nil {
		r.descartarLocked(id, vieja)
	}
}

// Sesiones devuelve cuántas conexiones con organismos hay abiertas.
func (r *Router) Sesiones() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.conexiones)
}

// ---- concurrencia ----

func (r *Router) semaforoHost(o *Organismo) chan struct{} {
	host := o.MCP
	if u, err := url.Parse(o.MCP); err == nil {
		host = u.Host
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	s, ok := r.porHost[host]
	if !ok {
		s = make(chan struct{}, r.opts.MaxPorHost)
		r.porHost[host] = s
	}
	return s
}

// conCupo corre f con un lugar en el semáforo global y en el del host.
func (r *Router) conCupo(ctx context.Context, o *Organismo, f func() error) error {
	host := r.semaforoHost(o)
	for _, sem := range []chan struct{}{r.global, host} {
		select {
		case sem <- struct{}{}:
			defer func() { <-sem }()
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return f()
}

// ---- corte (circuit breaker) ----

type corte struct {
	fallas       int
	abiertoHasta time.Time
	probando     bool
}

// permitir dice si se le puede mandar un pedido al organismo.
func (r *Router) permitir(o *Organismo) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	c := r.cortes[o.ID]
	if c == nil || c.fallas < r.opts.FallasParaCortar {
		return true
	}
	if r.opts.Reloj().Before(c.abiertoHasta) || c.probando {
		return false
	}
	c.probando = true // medio abierto: pasa un solo pedido de prueba
	return true
}

func (r *Router) anotar(o *Organismo, ok bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	c := r.cortes[o.ID]
	if c == nil {
		c = &corte{}
		r.cortes[o.ID] = c
	}
	c.probando = false
	if ok {
		c.fallas = 0
		return
	}
	c.fallas++
	if c.fallas >= r.opts.FallasParaCortar {
		c.abiertoHasta = r.opts.Reloj().Add(r.opts.PausaCorte)
	}
}

// ---- catálogo de herramientas por organismo ----

type catalogo struct {
	listo        chan struct{}
	herramientas map[string]*mcp.Tool
	err          error
	cargado      time.Time
}

// herramientasDe devuelve las herramientas que publica un organismo (sin las
// bloqueadas), recordándolas un rato.
func (r *Router) herramientasDe(ctx context.Context, o *Organismo) (map[string]*mcp.Tool, error) {
	r.mu.Lock()
	c, ok := r.catalogos[o.ID]
	if ok && c.cargado.IsZero() || ok && r.opts.Reloj().Sub(c.cargado) < r.opts.VidaCatalogo {
		r.mu.Unlock()
		select {
		case <-c.listo:
			return c.herramientas, c.err
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	c = &catalogo{listo: make(chan struct{})}
	r.catalogos[o.ID] = c
	r.mu.Unlock()

	hs, err := r.listar(ctx, o)
	r.mu.Lock()
	c.herramientas, c.err = hs, err
	if err != nil {
		delete(r.catalogos, o.ID) // el próximo pedido vuelve a intentar
	} else {
		c.cargado = r.opts.Reloj()
	}
	r.mu.Unlock()
	close(c.listo)
	return hs, err
}

func (r *Router) listar(ctx context.Context, o *Organismo) (map[string]*mcp.Tool, error) {
	if !r.permitir(o) {
		return nil, r.falloCortado(o)
	}
	ctx, cancel := context.WithTimeout(ctx, r.opts.TimeoutLectura)
	defer cancel()
	var res *mcp.ListToolsResult
	err := r.conCupo(ctx, o, func() error {
		c, err := r.tomar(ctx, o)
		if err != nil {
			return err
		}
		res, err = c.s.ListTools(ctx, nil)
		r.soltar(o, c, err != nil)
		return err
	})
	r.anotar(o, err == nil)
	if err != nil {
		return nil, &Fallo{Codigo: FalloNoDisponible, Mensaje: o.Nombre + " no está respondiendo; no se le envió ningún pedido",
			QueHacer: "Probá de nuevo en unos minutos o comunicate con el organismo por otro canal.", SePuedeReintentar: true, causa: err}
	}
	out := map[string]*mcp.Tool{}
	for _, t := range res.Tools {
		if t != nil && !slices.Contains(o.Bloqueadas, t.Name) && !delPersonal(t.Name) {
			out[t.Name] = t
		}
	}
	return out, nil
}

func (r *Router) falloCortado(o *Organismo) *Fallo {
	return &Fallo{Codigo: FalloNoDisponible,
		Mensaje:           o.Nombre + " falló varias veces seguidas y el router dejó de consultarlo por un rato; no se le envió ningún pedido",
		QueHacer:          "Avisale al vecino que el sistema del organismo no está disponible y probá de nuevo en unos minutos.",
		SePuedeReintentar: true}
}

// ---- llamada ----

// Llamar ejecuta una herramienta en un organismo y devuelve la respuesta
// cruda del organismo (sin envolver). Las lecturas se reintentan con espera
// corta si falla la red; las escrituras nunca. Los errores son *Fallo.
func (r *Router) Llamar(ctx context.Context, organismo, herramienta string, args map[string]any) (*mcp.CallToolResult, error) {
	o, ok := r.reg.Buscar(organismo)
	if !ok {
		return nil, &Fallo{Codigo: FalloOrganismoDesconocido, Mensaje: fmt.Sprintf("no conozco el organismo %q", organismo),
			QueHacer: "Usá ubicar_vecino con la localidad del vecino para obtener los ids de sus organismos.", HerramientaSugerida: "ubicar_vecino"}
	}
	herramienta = strings.TrimSpace(herramienta)
	if slices.Contains(o.Bloqueadas, herramienta) {
		p := plantillas[herramienta]
		return nil, &Fallo{Codigo: FalloBloqueada,
			Mensaje:  fmt.Sprintf("%s no habilitó %s por este canal", o.Nombre, siVacio(p.funcion, herramienta)),
			QueHacer: "Hacelo en el sitio oficial del organismo o en persona; ver_tramite y info_municipio dicen dónde.", HerramientaSugerida: perfil.HInfo}
	}
	if delPersonal(herramienta) {
		return nil, &Fallo{Codigo: FalloNoSoportado,
			Mensaje:  fmt.Sprintf("%q es una herramienta del personal municipal y no se ofrece a vecinos", herramienta),
			QueHacer: "Usá herramientas_de_organismo para ver qué puede hacer el vecino.", HerramientaSugerida: "herramientas_de_organismo"}
	}
	cl := claseDe(herramienta)
	if _, delPerfil := plantillas[herramienta]; !delPerfil && !slices.Contains(o.Extensiones, herramienta) {
		return nil, &Fallo{Codigo: FalloNoSoportado, Mensaje: fmt.Sprintf("%q no es una herramienta habilitada en %s", herramienta, o.Nombre),
			QueHacer: "Usá herramientas_de_organismo para ver qué se puede hacer.", HerramientaSugerida: "herramientas_de_organismo"}
	}
	// Un solo plazo para todo el pedido (catálogo, conexión, reintentos).
	timeout := r.opts.TimeoutLectura
	if cl != lectura {
		timeout = r.opts.TimeoutEscritura
	}
	claveCache, recordable := r.cache.clave(o.ID, herramienta, args)
	if recordable {
		if res, ok := r.cache.leer(claveCache); ok {
			return res, nil
		}
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	hs, err := r.herramientasDe(ctx, o)
	if err != nil {
		return nil, comoFallo(err, o, lectura) // todavía no se envió nada
	}
	t, ok := hs[herramienta]
	if !ok {
		return nil, r.falloNoSoportado(o, herramienta)
	}
	if args == nil {
		args = map[string]any{}
	}
	args = sinObsoletos(args, t)
	if cl != lectura {
		args = conClave(o.ID, herramienta, args, t)
	}

	intentos := 1
	if cl == lectura {
		intentos += max(r.opts.Reintentos, 0)
	}
	var ultimo error
	for i := 0; i < intentos; i++ {
		if i > 0 {
			espera := time.Duration(50<<(2*(i-1)))*time.Millisecond + time.Duration(rand.Int64N(int64(30*time.Millisecond)))
			select {
			case <-time.After(espera):
			case <-ctx.Done():
				return nil, comoFallo(ultimo, o, cl)
			}
		}
		if !r.permitir(o) {
			return nil, r.falloCortado(o)
		}
		var res *mcp.CallToolResult
		enviado := false
		err := r.conCupo(ctx, o, func() error {
			c, err := r.tomar(ctx, o)
			if err != nil {
				return err
			}
			enviado = true
			res, err = c.s.CallTool(ctx, &mcp.CallToolParams{Name: herramienta, Arguments: args})
			_, contesto := respuestaDeError(err)
			r.soltar(o, c, err != nil && !contesto)
			return err
		})
		rpc, contesto := respuestaDeError(err)
		switch {
		case err == nil:
			r.anotar(o, true)
			if recordable {
				r.cache.guardar(claveCache, res)
			}
			return res, nil
		case contesto:
			r.anotar(o, true) // el organismo contestó: está vivo
			return nil, &Fallo{Codigo: FalloRechazado, Mensaje: o.Nombre + " rechazó el pedido",
				QueHacer: "Revisá los datos con el vecino y volvé a intentar.", causa: errors.New(limpiarTexto(rpc.Message, 300))}
		}
		r.anotar(o, false)
		ultimo = err
		if !enviado {
			ultimo = &Fallo{Codigo: FalloNoDisponible, Mensaje: "no pude conectar con " + o.Nombre + "; no se envió nada",
				QueHacer: "Probá de nuevo en unos minutos.", SePuedeReintentar: true, causa: err}
		}
		if cl != lectura || ctx.Err() != nil {
			break
		}
	}
	return nil, comoFallo(ultimo, o, cl)
}

// codigoRechazoTransporte es el código con que el SDK envuelve los errores
// de red (jsonrpc2.ErrRejected): no es una respuesta del organismo.
const codigoRechazoTransporte = -32005

// respuestaDeError dice si err es un error JSON-RPC que mandó el organismo
// (está vivo y contestó) y no una falla de red.
func respuestaDeError(err error) (*jsonrpc.Error, bool) {
	var rpc *jsonrpc.Error
	if err == nil || !errors.As(err, &rpc) || rpc.Code == codigoRechazoTransporte {
		return nil, false
	}
	return rpc, true
}

// comoFallo traduce un error de red en un Fallo con lo que hay que hacer.
func comoFallo(err error, o *Organismo, cl clase) error {
	var f *Fallo
	if errors.As(err, &f) {
		return f
	}
	if cl != lectura {
		return &Fallo{Codigo: FalloIncierto,
			Mensaje:  "no sé si " + o.Nombre + " registró el pedido: la conexión se cortó o tardó demasiado",
			QueHacer: "NO lo repitas todavía: puede haberse hecho. Consultá primero (por ejemplo con consultar_reclamo o con el organismo) y recién si no figura, volvé a intentarlo.",
			causa:    err}
	}
	return &Fallo{Codigo: FalloSinRespuesta, Mensaje: o.Nombre + " no respondió a tiempo",
		QueHacer: "Probá de nuevo en unos minutos; si sigue así, dale al vecino el contacto del organismo.", SePuedeReintentar: true, causa: err}
}

// falloNoSoportado arma "este organismo no ofrece X; probá Y", con otros
// organismos que sí lo ofrecen (de los catálogos ya conocidos).
func (r *Router) falloNoSoportado(o *Organismo, herramienta string) *Fallo {
	p := plantillas[herramienta]
	f := &Fallo{Codigo: FalloNoSoportado,
		Mensaje:             fmt.Sprintf("%s no ofrece %s por este canal", o.Nombre, siVacio(p.funcion, herramienta)),
		QueHacer:            siVacio(p.queHacer, "Consultá al organismo por otro canal."),
		HerramientaSugerida: p.sugerida,
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, alt := range r.reg.Organismos {
		if alt.ID == o.ID {
			continue
		}
		mismaZona := alt.Nivel == Nacional || normalProvincia(alt.Provincia) == normalProvincia(o.Provincia)
		if !mismaZona || (alt.Nivel == Municipal && o.Nivel == Municipal) {
			continue // otro municipio no atiende a vecinos de este
		}
		if c, ok := r.catalogos[alt.ID]; ok && !c.cargado.IsZero() {
			if _, tiene := c.herramientas[herramienta]; tiene {
				f.Alternativas = append(f.Alternativas, Alternativa{alt.ID, alt.Nombre, alt.Nivel})
			}
		}
	}
	if len(f.Alternativas) > 0 {
		f.QueHacer += " Si el trámite corresponde a otro nivel de gobierno, estos organismos sí lo ofrecen: mirá alternativas."
	}
	return f
}

// conClave agrega una clave_idempotencia a una escritura si el organismo la
// acepta y el modelo no mandó una. Si la llamada trae token_confirmacion, la
// clave se deriva del token: repetir la misma confirmación (por ejemplo
// después de un corte) devuelve lo que ya se hizo en vez de chocar con el
// token usado o de duplicar la gestión. Sin token se genera una al azar.
// Si el organismo no la acepta (perfil 0.1), se saca para no hacer fallar la
// llamada.
func conClave(organismo, herramienta string, args map[string]any, t *mcp.Tool) map[string]any {
	acepta, abierto := propiedad(t.InputSchema, "clave_idempotencia")
	_, tiene := args["clave_idempotencia"]
	switch {
	case acepta && !tiene:
		args = clonar(args)
		if tok, _ := args["token_confirmacion"].(string); strings.TrimSpace(tok) != "" {
			args["clave_idempotencia"] = claveDeToken(organismo, herramienta, strings.TrimSpace(tok))
		} else {
			args["clave_idempotencia"] = nuevaClave()
		}
	case tiene && !acepta && !abierto:
		args = clonar(args)
		delete(args, "clave_idempotencia")
	}
	return args
}

// camposObsoletos son argumentos viejos del perfil que el modelo puede seguir
// mandando (confirmado=true, de la versión 0.1) y que ya no hacen nada. Las
// herramientas que los declaran los aceptan como no-op; a las que no (rentas,
// faltas, habilitaciones), el router no se los reenvía, porque su esquema es
// cerrado y el organismo rechazaría el pedido entero.
var camposObsoletos = []string{"confirmado"}

func sinObsoletos(args map[string]any, t *mcp.Tool) map[string]any {
	for _, c := range camposObsoletos {
		if _, tiene := args[c]; !tiene {
			continue
		}
		if declarada, abierto := propiedad(t.InputSchema, c); declarada || abierto {
			continue
		}
		args = clonar(args)
		delete(args, c)
	}
	return args
}

// claveDeToken deriva una clave de idempotencia estable de un token de
// confirmación. No revela el token: es un resumen SHA-256 recortado.
func claveDeToken(organismo, herramienta, token string) string {
	h := sha256.Sum256([]byte("openmuni-router-idem-v1\x00" + organismo + "\x00" + herramienta + "\x00" + token))
	return "om-t-" + hex.EncodeToString(h[:16])
}

// propiedad dice si un esquema de entrada declara una propiedad, y si acepta
// propiedades no declaradas.
func propiedad(esquema any, nombre string) (declarada, abierto bool) {
	m := aMapa(esquema)
	props, _ := m["properties"].(map[string]any)
	_, declarada = props[nombre]
	ap, hay := m["additionalProperties"]
	abierto = !hay || ap == true
	if am, ok := ap.(map[string]any); ok && len(am) > 0 {
		abierto = true
	}
	return declarada, abierto
}

func nuevaClave() string {
	b := make([]byte, 16)
	_, _ = crand.Read(b)
	return "om-" + hex.EncodeToString(b)
}

func clonar(m map[string]any) map[string]any {
	out := make(map[string]any, len(m)+1)
	for k, v := range m {
		out[k] = v
	}
	return out
}

func siVacio(s, def string) string {
	if strings.TrimSpace(s) == "" {
		return def
	}
	return s
}
