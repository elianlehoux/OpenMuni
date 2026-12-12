package plataforma

import (
	"math"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

// limitador es un token bucket por IP, en memoria. Cada réplica tiene el
// suyo: alcanza para frenar abusos de un cliente, no reemplaza a un límite
// en el balanceador.
type limitador struct {
	tasa    float64 // fichas por segundo
	rafaga  float64
	ahora   func() time.Time
	mu      sync.Mutex
	cubos   map[string]*cubo
	barrido time.Time
}

type cubo struct {
	fichas float64
	ultimo time.Time
}

// maxCubos acota la memoria: si hay más IPs que esto se descartan primero los
// cubos llenos (clientes inactivos) y, si no alcanza, todos.
const maxCubos = 100_000

func nuevoLimitador(tasa float64, rafaga int) *limitador {
	return &limitador{tasa: tasa, rafaga: float64(rafaga), ahora: time.Now, cubos: map[string]*cubo{}}
}

// permitir descuenta una ficha a la clave. Si no hay, dice cuánto esperar.
func (l *limitador) permitir(clave string) (bool, time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	ahora := l.ahora()
	if ahora.Sub(l.barrido) > time.Minute || len(l.cubos) >= maxCubos {
		l.barrer(ahora)
	}
	c := l.cubos[clave]
	if c == nil {
		c = &cubo{fichas: l.rafaga, ultimo: ahora}
		l.cubos[clave] = c
	}
	if d := ahora.Sub(c.ultimo).Seconds(); d > 0 {
		c.fichas = math.Min(l.rafaga, c.fichas+d*l.tasa)
	}
	c.ultimo = ahora
	if c.fichas >= 1 {
		c.fichas--
		return true, 0
	}
	espera := time.Duration((1 - c.fichas) / l.tasa * float64(time.Second))
	return false, espera
}

func (l *limitador) barrer(ahora time.Time) {
	l.barrido = ahora
	for k, c := range l.cubos {
		if c.fichas+ahora.Sub(c.ultimo).Seconds()*l.tasa >= l.rafaga {
			delete(l.cubos, k)
		}
	}
	if len(l.cubos) >= maxCubos {
		clear(l.cubos)
	}
}

// ipCliente devuelve la IP de quien pide. Con confiarProxy toma la última
// dirección de X-Forwarded-For (la que agregó el proxy propio); si no, la
// conexión. Las IPv6 se agrupan por /64.
func ipCliente(r *http.Request, confiarProxy bool) string {
	ip := ""
	if confiarProxy {
		if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
			partes := strings.Split(xff, ",")
			ip = strings.TrimSpace(partes[len(partes)-1])
		}
	}
	if ip == "" {
		h, _, err := net.SplitHostPort(r.RemoteAddr)
		if err != nil {
			h = r.RemoteAddr
		}
		ip = h
	}
	if p := net.ParseIP(ip); p != nil && p.To4() == nil {
		return p.Mask(net.CIDRMask(64, 128)).String() + "/64"
	}
	return ip
}

// conLimite aplica el limitador; al pasarse responde 429 con Retry-After.
func conLimite(l *limitador, confiarProxy bool, h http.Handler) http.Handler {
	if l == nil {
		return h
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ok, espera := l.permitir(ipCliente(r, confiarProxy))
		if !ok {
			w.Header().Set("Retry-After", strconv.Itoa(int(math.Ceil(espera.Seconds()))))
			escribirJSON(w, http.StatusTooManyRequests, cuerpoError{
				Error:    "demasiados pedidos seguidos desde esta dirección",
				Codigo:   "demasiados_pedidos",
				QueHacer: "Esperá unos segundos (ver Retry-After) y reintentá.",
			})
			return
		}
		h.ServeHTTP(w, r)
	})
}

// conCuerpoMaximo corta los cuerpos más grandes que max bytes.
func conCuerpoMaximo(max int64, h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.ContentLength > max {
			escribirJSON(w, http.StatusRequestEntityTooLarge, cuerpoError{
				Error: "el pedido es demasiado grande", Codigo: "cuerpo_grande",
				QueHacer: "Mandá menos datos: los textos largos tienen un máximo por campo.",
			})
			return
		}
		if r.Body != nil {
			r.Body = http.MaxBytesReader(w, r.Body, max)
		}
		h.ServeHTTP(w, r)
	})
}

// conCabecerasSeguras agrega las cabeceras de seguridad a toda respuesta.
func conCabecerasSeguras(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c := w.Header()
		c.Set("X-Content-Type-Options", "nosniff")
		c.Set("Referrer-Policy", "no-referrer")
		c.Set("X-Frame-Options", "DENY")
		c.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; form-action 'self'; frame-ancestors 'none'; base-uri 'none'")
		c.Set("Cross-Origin-Opener-Policy", "same-origin")
		c.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
		if r.TLS != nil {
			c.Set("Strict-Transport-Security", "max-age=31536000")
		}
		if !strings.HasPrefix(r.URL.Path, "/salud") {
			c.Set("Cache-Control", "no-store")
		}
		h.ServeHTTP(w, r)
	})
}
