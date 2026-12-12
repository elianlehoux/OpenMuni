package plataforma

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"openmuni/internal/dominio"
)

// Acceso a la gestión. Las personas entran al panel con su email y su
// contraseña y quedan con una sesión en la base (cookie HttpOnly,
// SameSite=Strict, Secure detrás de TLS) que vence a las 10 horas o tras una
// hora sin uso. Su asistente de IA entra al MCP de gestión con un token
// propio (Bearer) que la persona crea y revoca desde el panel. Las
// integraciones usan tokens de servicio con permisos acotados (X-Api-Key o
// Bearer); la clave compartida OPENMUNI_CLAVE_GESTION queda como una
// integración más: ya no abre el panel.
//
// Ninguna credencial viaja en la URL (quedaría en el historial, en los logs
// y en el Referer).

const cookieSesion = "openmuni_sesion"

// acceso resuelve quién hace cada pedido a la gestión.
type acceso struct {
	s       *Store
	clave   string // clave compartida heredada (integración)
	segura  bool   // cookie solo por HTTPS aunque la conexión llegue sin TLS (proxy)
	limite  *limitador
	proxy   bool
	log     *slog.Logger
	cruzado *http.CrossOriginProtection
	porCaso map[string]bool // rutas de gestión que controlan el permiso por caso
}

func (a *acceso) claveValida(dada string) bool {
	return a.clave != "" && dada != "" && subtle.ConstantTimeCompare([]byte(dada), []byte(a.clave)) == 1
}

var errNoAutorizado = errors.New("no autorizado")

// tokenDe lee el token del header Authorization: Bearer.
func tokenDe(r *http.Request) string {
	h := r.Header.Get("Authorization")
	if len(h) > 7 && strings.EqualFold(h[:7], "bearer ") {
		return strings.TrimSpace(h[7:])
	}
	return ""
}

// actorAPI resuelve el actor de un pedido a la API o al MCP de
// gestión: X-Api-Key (clave heredada o token de servicio), Bearer (token de
// servicio o acceso de asistente) o, solo si permitirCookie, la sesión del
// panel.
func (a *acceso) actorAPI(r *http.Request, permitirCookie bool) (Actor, error) {
	ctx := r.Context()
	var act Actor
	var err error
	switch k, b := r.Header.Get("X-Api-Key"), tokenDe(r); {
	case k != "" && a.claveValida(k):
		act = ActorClaveGestion()
	case k != "":
		act, err = a.s.ResolverTokenServicio(ctx, k)
	case strings.HasPrefix(b, prefijoTokenServicio):
		act, err = a.s.ResolverTokenServicio(ctx, b)
	case b != "":
		act, err = a.s.ResolverSesion(ctx, b, SesionAsistente)
		act.Canal = CanalAuditMCP
	case permitirCookie:
		c, e := r.Cookie(cookieSesion)
		if e != nil {
			return act, errNoAutorizado
		}
		act, err = a.s.ResolverSesion(ctx, c.Value, SesionPanel)
		act.Canal = CanalAuditPanel
	default:
		return act, errNoAutorizado
	}
	if err != nil {
		return act, errNoAutorizado
	}
	if act.Canal == "" {
		act.Canal = CanalAuditAPI
	}
	act.IP = ipCliente(r, a.proxy)
	return act, nil
}

func noAutorizado(w http.ResponseWriter) {
	w.Header().Set("WWW-Authenticate", `Bearer realm="openmuni-gestion"`)
	escribirJSON(w, http.StatusUnauthorized, cuerpoError{Error: "falta la credencial de gestión o venció",
		Codigo: "no_autorizado", QueHacer: "Mandá un token de servicio en X-Api-Key o Authorization: Bearer, o iniciá sesión en /panel."})
}

// exigir protege la API de gestión: resuelve el actor, controla el permiso
// de las rutas que no lo controlan caso por caso (permisosRuta; una ruta sin
// regla exige gestionar en todas las áreas) y, en esas escrituras, deja la
// fila de auditoría en la misma transacción. Las
// escrituras con cookie además pasan la protección contra pedidos cruzados.
func (a *acceso) exigir(g *http.ServeMux) http.Handler {
	return a.cruzado.Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		act, err := a.actorAPI(r, true)
		if err != nil {
			noAutorizado(w)
			return
		}
		if act.DebeCambiarClave {
			escribirJSON(w, http.StatusForbidden, cuerpoError{Error: "tenés que cambiar la contraseña temporal antes de seguir",
				Codigo: "cambiar_clave", QueHacer: "Entrá a /panel/clave y elegí una contraseña nueva."})
			return
		}
		ctx := ConActor(r.Context(), act)
		_, patron := g.Handler(r)
		p, ok := permisosRuta[patron]
		if !ok && !a.porCaso[patron] && patron != "" && patron != "/api/gestion/" {
			// Ruta sin regla propia: solo quien gestiona en todas las áreas.
			p, ok = permisoRuta{PermGestionar, TodasLasAreas, "gestion"}, true
		}
		if ok {
			if !act.Puede(p.permiso, p.area) {
				escribirJSON(w, http.StatusForbidden, cuerpoErrorDe(errSinPermiso(p.permiso, p.area)))
				return
			}
			if r.Method != http.MethodGet {
				ctx = conOperacion(ctx, &operacion{actor: act, accion: accionDeRuta(patron), entidad: p.entidad,
					id: recortar(r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:], 60), area: p.area})
			}
		}
		g.ServeHTTP(w, r.WithContext(ctx))
	}))
}

func cuerpoErrorDe(err error) cuerpoError {
	e := dominio.Como(err)
	if e == nil {
		return cuerpoError{Error: "error interno del servidor", Codigo: "error_interno"}
	}
	return cuerpoError{Error: e.Mensaje, Codigo: e.Codigo, Campo: e.Campo, QueHacer: siVacio(e.QueHacer, queHacerPorTipo[e.Tipo])}
}

// accionDeRuta arma el nombre de la acción para la auditoría a partir del
// patrón ("POST /api/gestion/actas/{numero}/resolucion" → "POST actas/resolucion").
func accionDeRuta(patron string) string {
	metodo, ruta, _ := strings.Cut(patron, " ")
	var partes []string
	for _, p := range strings.Split(strings.TrimPrefix(ruta, "/api/gestion/"), "/") {
		if !strings.HasPrefix(p, "{") {
			partes = append(partes, p)
		}
	}
	return metodo + " " + strings.Join(partes, "/")
}

// permisoRuta: permiso que exige una ruta de gestión que no controla el
// área caso por caso (módulos y avisos generales).
type permisoRuta struct {
	permiso Permiso
	area    string // "" = en alguna área
	entidad string
}

// Áreas de los módulos de la pasada 2, como las nombra la semilla. Un rol
// en esas áreas (o en todas) habilita cada módulo.
const (
	AreaRentas   = "Rentas"
	AreaFaltas   = "Juzgado de Faltas"
	AreaComercio = "Comercio"
	AreaZoonosis = "Zoonosis"
)

var permisosRuta = map[string]permisoRuta{
	"GET /api/gestion/avisos":                                {PermVer, "", "aviso"},
	"POST /api/gestion/avisos":                               {PermAvisos, "", "aviso"},
	"PUT /api/gestion/avisos/{id}":                           {PermAvisos, "", "aviso"},
	"DELETE /api/gestion/avisos/{id}":                        {PermAvisos, "", "aviso"},
	"GET /api/gestion/avisos-vecinos":                        {PermVerContacto, "", "aviso_vecino"},
	"POST /api/gestion/mascotas/reportes/{numero}/resolver":  {PermGestionar, AreaZoonosis, "reporte_mascota"},
	"POST /api/gestion/pagos":                                {PermModulos, AreaRentas, "pago"},
	"GET /api/gestion/boletas/{numero}":                      {PermModulos, AreaRentas, "boleta"},
	"GET /api/gestion/morosos":                               {PermModulos, AreaRentas, "moroso"},
	"POST /api/gestion/certificados/{numero}/anular":         {PermModulos, AreaRentas, "certificado"},
	"GET /api/gestion/actas":                                 {PermModulos, AreaFaltas, "acta"},
	"POST /api/gestion/actas":                                {PermModulos, AreaFaltas, "acta"},
	"POST /api/gestion/actas/{numero}/resolucion":            {PermModulos, AreaFaltas, "acta"},
	"GET /api/gestion/habilitaciones":                        {PermModulos, AreaComercio, "habilitacion"},
	"GET /api/gestion/habilitaciones/{numero}":               {PermModulos, AreaComercio, "habilitacion"},
	"POST /api/gestion/habilitaciones/{numero}/etapa":        {PermModulos, AreaComercio, "habilitacion"},
	"POST /api/gestion/habilitaciones/{numero}/inspecciones": {PermModulos, AreaComercio, "habilitacion"},
}

// actor devuelve el actor que dejó exigir en el contexto.
func actor(r *http.Request) Actor {
	a, _ := ActorDe(r.Context())
	return a
}

// ---- Sesión del panel ----

func (a *acceso) cookie(r *http.Request, valor string, vida time.Duration) *http.Cookie {
	c := &http.Cookie{Name: cookieSesion, Value: valor, Path: "/", HttpOnly: true,
		SameSite: http.SameSiteStrictMode, Secure: a.segura || r.TLS != nil}
	if vida > 0 {
		c.MaxAge = int(vida.Seconds())
	} else {
		c.MaxAge = -1
	}
	return c
}

// csrfDe es el token anti-CSRF de la sesión: se deriva de la huella de la
// sesión (que no sale del servidor), así que no hace falta guardarlo.
func csrfDe(a Actor) string {
	h := sha256.Sum256([]byte("openmuni-csrf\n" + a.sesion))
	return hex.EncodeToString(h[:16])
}

func csrfValido(a Actor, dado string) bool {
	return a.sesion != "" && dado != "" && subtle.ConstantTimeCompare([]byte(csrfDe(a)), []byte(dado)) == 1
}

// sesionPanel devuelve el actor de la sesión del panel, o muestra el
// ingreso. Con una clave temporal, manda a cambiarla.
func (a *acceso) sesionPanel(w http.ResponseWriter, r *http.Request, permitirClaveTemporal bool) (Actor, bool) {
	c, err := r.Cookie(cookieSesion)
	if err != nil {
		a.ingreso(w, r, http.StatusUnauthorized, "")
		return Actor{}, false
	}
	act, err := a.s.ResolverSesion(r.Context(), c.Value, SesionPanel)
	if err != nil {
		http.SetCookie(w, a.cookie(r, "", 0))
		a.ingreso(w, r, http.StatusUnauthorized, "Tu sesión venció. Volvé a ingresar.")
		return Actor{}, false
	}
	act.Canal, act.IP = CanalAuditPanel, ipCliente(r, a.proxy)
	if act.DebeCambiarClave && !permitirClaveTemporal {
		http.Redirect(w, r, "/panel/clave", http.StatusSeeOther)
		return Actor{}, false
	}
	return act, true
}

// postPanel valida sesión y token CSRF de un formulario del panel.
func (a *acceso) postPanel(w http.ResponseWriter, r *http.Request, permitirClaveTemporal bool) (Actor, bool) {
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "formulario inválido", http.StatusBadRequest)
		return Actor{}, false
	}
	act, ok := a.sesionPanel(w, r, permitirClaveTemporal)
	if !ok {
		return act, false
	}
	if !csrfValido(act, r.PostForm.Get("csrf")) {
		a.log.Warn("panel: token CSRF inválido", "ip", act.IP, "ruta", r.URL.Path)
		http.Error(w, "El formulario venció o no es de este sitio. Volvé atrás, recargá la página y reintentá.", http.StatusForbidden)
		return act, false
	}
	return act, true
}

// rutasPanel registra el ingreso, la salida y las páginas del panel.
func (a *acceso) rutasPanel(m *http.ServeMux) {
	ingresar := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, 4<<10)
		if err := r.ParseForm(); err != nil {
			a.ingreso(w, r, http.StatusBadRequest, "El formulario no es válido.")
			return
		}
		ip := ipCliente(r, a.proxy)
		tok, act, err := a.s.Ingresar(r.Context(), r.PostForm.Get("email"), r.PostForm.Get("clave"), ip)
		if err != nil {
			a.log.Warn("panel: ingreso fallido", "ip", ip)
			codigo, msg := http.StatusUnauthorized, "El email o la contraseña no son correctos."
			if e := dominio.Como(err); e != nil {
				msg = e.Mensaje + ". " + e.QueHacer
				if e.Tipo == dominio.Limite {
					codigo = http.StatusTooManyRequests
				}
			}
			a.ingreso(w, r, codigo, msg)
			return
		}
		http.SetCookie(w, a.cookie(r, tok, VidaSesionPanel))
		destino := "/panel"
		if act.DebeCambiarClave {
			destino = "/panel/clave"
		}
		http.Redirect(w, r, destino, http.StatusSeeOther)
	})
	// El ingreso tiene un límite propio por IP, más estricto, contra la
	// fuerza bruta (además del bloqueo de la cuenta tras 5 intentos).
	m.Handle("POST /panel/sesion", a.cruzado.Handler(conLimite(a.limite, a.proxy, ingresar)))
	m.Handle("POST /panel/salir", a.cruzado.Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if act, ok := a.postPanel(w, r, true); ok {
			if err := a.s.CerrarSesion(r.Context(), act); err != nil {
				a.log.Error("panel: cerrar sesión", "error", err)
			}
			http.SetCookie(w, a.cookie(r, "", 0))
			http.Redirect(w, r, "/panel", http.StatusSeeOther)
		}
	})))
	p := &panel{acc: a, s: a.s}
	p.rutas(m)
}

func (a *acceso) ingreso(w http.ResponseWriter, r *http.Request, codigo int, aviso string) {
	hay, err := a.s.HayAdministrador(r.Context())
	if err != nil {
		a.log.Error("panel: ingreso", "error", err)
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(codigo)
	if err := paginasPanel["ingreso"].ExecuteTemplate(w, "base", vistaPanel{Muni: a.s.muni.Nombre, Titulo: "Ingreso",
		Error: aviso, Datos: map[string]any{"SinUsuarios": !hay}}); err != nil {
		a.log.Error("panel: plantilla de ingreso", "error", err)
	}
}

// conActorMCP protege el MCP de gestión: solo token (servicio o acceso de
// asistente), nunca la cookie del panel; el actor queda en el contexto.
func (a *acceso) conActorMCP(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		act, err := a.actorAPI(r, false)
		if err != nil {
			noAutorizado(w)
			return
		}
		if act.Canal == CanalAuditAPI {
			act.Canal = CanalAuditMCP
		}
		h.ServeHTTP(w, r.WithContext(ConActor(r.Context(), act)))
	})
}
