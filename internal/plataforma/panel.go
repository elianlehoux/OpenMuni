package plataforma

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"html/template"
	"log/slog"
	"net/http"
	"sync"
	"time"
)

// Acceso de empleados. La clave de gestión nunca viaja en la URL (quedaría en
// el historial, en los logs y en el Referer): la API la recibe en el header
// X-Api-Key y el panel la pide en un formulario que, por POST, abre una
// sesión con cookie HttpOnly y SameSite=Strict.

const (
	cookieSesion    = "openmuni_sesion"
	duracionSesion  = 8 * time.Hour
	maxSesiones     = 10_000
	largoTokenBytes = 32
)

type sesiones struct {
	mu    sync.Mutex
	vence map[[32]byte]time.Time // huella del token → vencimiento
	ahora func() time.Time
}

func nuevasSesiones() *sesiones {
	return &sesiones{vence: map[[32]byte]time.Time{}, ahora: time.Now}
}

func (s *sesiones) abrir() (string, error) {
	b := make([]byte, largoTokenBytes)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	tok := base64.RawURLEncoding.EncodeToString(b)
	s.mu.Lock()
	defer s.mu.Unlock()
	ahora := s.ahora()
	if len(s.vence) >= maxSesiones {
		for k, v := range s.vence {
			if !ahora.Before(v) {
				delete(s.vence, k)
			}
		}
		if len(s.vence) >= maxSesiones {
			clear(s.vence)
		}
	}
	s.vence[sha256.Sum256([]byte(tok))] = ahora.Add(duracionSesion)
	return tok, nil
}

func (s *sesiones) valida(tok string) bool {
	if tok == "" {
		return false
	}
	h := sha256.Sum256([]byte(tok))
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.vence[h]
	if ok && !s.ahora().Before(v) {
		delete(s.vence, h)
		return false
	}
	return ok
}

func (s *sesiones) cerrar(tok string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.vence, sha256.Sum256([]byte(tok)))
}

// acceso controla la clave de gestión y las sesiones del panel.
type acceso struct {
	clave   string
	ses     *sesiones
	segura  bool // cookie solo por HTTPS aunque la conexión llegue sin TLS (proxy)
	limite  *limitador
	proxy   bool
	log     *slog.Logger
	cruzado *http.CrossOriginProtection
}

func (a *acceso) claveValida(dada string) bool {
	return a.clave != "" && dada != "" && subtle.ConstantTimeCompare([]byte(dada), []byte(a.clave)) == 1
}

// autenticado acepta el header X-Api-Key o una sesión del panel.
func (a *acceso) autenticado(r *http.Request) bool {
	if a.clave == "" {
		return false
	}
	if a.claveValida(r.Header.Get("X-Api-Key")) {
		return true
	}
	c, err := r.Cookie(cookieSesion)
	return err == nil && a.ses.valida(c.Value)
}

// exigir protege la API de gestión: sin credencial responde 401 en JSON.
// Las escrituras con cookie además pasan la protección contra pedidos
// cruzados (CSRF).
func (a *acceso) exigir(h http.Handler) http.Handler {
	return a.cruzado.Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !a.autenticado(r) {
			w.Header().Set("WWW-Authenticate", `ApiKey header="X-Api-Key"`)
			escribirJSON(w, http.StatusUnauthorized, cuerpoError{Error: "falta la clave de gestión o la sesión venció",
				Codigo: "no_autorizado", QueHacer: "Mandá la clave en el header X-Api-Key o iniciá sesión en /panel."})
			return
		}
		h.ServeHTTP(w, r)
	}))
}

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

// rutasPanel registra el panel y su inicio y cierre de sesión.
func (a *acceso) rutasPanel(m *http.ServeMux, s *Store) {
	m.Handle("GET /panel", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !a.autenticado(r) {
			a.ingreso(w, http.StatusUnauthorized, "")
			return
		}
		t, err := s.ArmarTablero(r.Context())
		if err != nil {
			a.log.Error("panel", "error", err)
			http.Error(w, "error interno", http.StatusInternalServerError)
			return
		}
		recs, err := s.ListarReclamos(r.Context(), "", "")
		if err != nil {
			a.log.Error("panel", "error", err)
			http.Error(w, "error interno", http.StatusInternalServerError)
			return
		}
		ords, _ := s.ListarOrdenes(r.Context(), "")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_ = plantillaPanel.Execute(w, map[string]any{"Muni": s.muni, "T": t, "Reclamos": recs, "Ordenes": ords})
	}))
	ingresar := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, 4<<10)
		if err := r.ParseForm(); err != nil || !a.claveValida(r.PostForm.Get("clave")) {
			a.log.Warn("panel: ingreso fallido", "ip", ipCliente(r, a.proxy))
			a.ingreso(w, http.StatusUnauthorized, "La clave no es correcta.")
			return
		}
		tok, err := a.ses.abrir()
		if err != nil {
			http.Error(w, "error interno", http.StatusInternalServerError)
			return
		}
		http.SetCookie(w, a.cookie(r, tok, duracionSesion))
		http.Redirect(w, r, "/panel", http.StatusSeeOther)
	})
	// El ingreso tiene un límite propio, más estricto, contra la fuerza bruta.
	m.Handle("POST /panel/sesion", a.cruzado.Handler(conLimite(a.limite, a.proxy, ingresar)))
	m.Handle("POST /panel/salir", a.cruzado.Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if c, err := r.Cookie(cookieSesion); err == nil {
			a.ses.cerrar(c.Value)
		}
		http.SetCookie(w, a.cookie(r, "", 0))
		http.Redirect(w, r, "/panel", http.StatusSeeOther)
	})))
}

func (a *acceso) ingreso(w http.ResponseWriter, codigo int, aviso string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(codigo)
	_ = plantillaIngreso.Execute(w, map[string]any{"Aviso": aviso, "Cerrado": a.clave == ""})
}

const estiloPanel = `body{font-family:system-ui,sans-serif;margin:0;background:#f6f7f9;color:#1d2430}
header{background:#1d4ed8;color:#fff;padding:16px 24px;display:flex;justify-content:space-between;align-items:center}
header h1{margin:0;font-size:20px}header button{background:#fff2;color:#fff;border:1px solid #fff6;border-radius:6px;padding:6px 10px}
main{padding:24px;max-width:1100px;margin:auto}.kpis{display:flex;gap:12px;flex-wrap:wrap}
.kpi{background:#fff;border-radius:10px;padding:14px 18px;min-width:150px;box-shadow:0 1px 2px #0001}
.kpi b{display:block;font-size:26px}table{width:100%;border-collapse:collapse;background:#fff;margin-top:20px;border-radius:10px;overflow:hidden}
th,td{padding:8px 10px;border-bottom:1px solid #eee;text-align:left;font-size:14px}th{background:#eef2ff}
.e{padding:2px 8px;border-radius:99px;font-size:12px;background:#e5e7eb}.recibido{background:#fde68a}.asignado{background:#bfdbfe}.resuelto{background:#bbf7d0}.rechazado{background:#fecaca}
form.ingreso{background:#fff;max-width:360px;margin:60px auto;padding:24px;border-radius:10px;box-shadow:0 1px 2px #0001}
form.ingreso input{width:100%;padding:8px;margin:8px 0 14px;box-sizing:border-box}.aviso{color:#b91c1c}`

var plantillaIngreso = template.Must(template.New("ingreso").Parse(`<!doctype html><html lang="es"><head><meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1"><title>OpenMuni · Ingreso</title><style>` + estiloPanel + `</style></head>
<body><main>{{if .Cerrado}}<p class="aviso">El panel está cerrado: falta configurar OPENMUNI_CLAVE_GESTION.</p>{{else}}
<form class="ingreso" method="post" action="/panel/sesion"><h1>Panel de gestión</h1>
{{if .Aviso}}<p class="aviso">{{.Aviso}}</p>{{end}}
<label for="clave">Clave de gestión</label><input id="clave" name="clave" type="password" autocomplete="current-password" required autofocus>
<button type="submit">Ingresar</button></form>{{end}}</main></body></html>`))

var plantillaPanel = template.Must(template.New("panel").Parse(`<!doctype html><html lang="es"><head><meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1"><title>OpenMuni · {{.Muni.Nombre}}</title><style>` + estiloPanel + `</style></head>
<body><header><h1>OpenMuni · {{.Muni.Nombre}}</h1><form method="post" action="/panel/salir"><button type="submit">Salir</button></form></header><main>
<div class="kpis">
{{range $k,$v := .T.ReclamosPorEstado}}<div class="kpi">Reclamos {{$k}}<b>{{$v}}</b></div>{{end}}
<div class="kpi">Órdenes abiertas<b>{{.T.OrdenesAbiertas}}</b></div>
<div class="kpi">Turnos próximos<b>{{.T.TurnosProximos}}</b></div>
</div>
<table><tr><th>Número</th><th>Tipo</th><th>Dirección</th><th>Área</th><th>Estado</th></tr>
{{range .Reclamos}}<tr><td>{{.Numero}}</td><td>{{.Categoria}}</td><td>{{.Direccion}}</td><td>{{.Area}}</td><td><span class="e {{.Estado}}">{{.Estado}}</span></td></tr>{{else}}<tr><td colspan="5">Sin reclamos todavía</td></tr>{{end}}
</table>
<table><tr><th>Orden</th><th>Reclamo</th><th>Cuadrilla</th><th>Desde</th></tr>
{{range .Ordenes}}<tr><td>{{.ID}}</td><td>{{.Reclamo}}</td><td>{{.Cuadrilla}}</td><td>{{.Creada}}</td></tr>{{else}}<tr><td colspan="4">Sin órdenes abiertas</td></tr>{{end}}
</table></main></body></html>`))
