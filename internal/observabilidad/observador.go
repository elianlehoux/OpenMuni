package observabilidad

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"runtime/debug"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// ---- id de pedido ----

type clavePedido struct{}

// CabeceraPedido es la cabecera con la que entra y sale el id de pedido.
const CabeceraPedido = "X-Request-Id"

// ConPedido guarda el id de pedido en el contexto.
func ConPedido(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, clavePedido{}, id)
}

// PedidoDe devuelve el id de pedido del contexto, o "".
func PedidoDe(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	id, _ := ctx.Value(clavePedido{}).(string)
	return id
}

// NuevoIDPedido genera un id de pedido de 16 caracteres hexadecimales.
func NuevoIDPedido() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// idPedidoValido acepta el id que manda un proxy o el router si es corto y
// sin caracteres raros (si no, se genera uno: no se copia basura al log).
func idPedidoValido(s string) bool {
	if len(s) < 8 || len(s) > 64 {
		return false
	}
	for _, r := range s {
		if !(r == '-' || r == '_' || r == '.' || r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z') {
			return false
		}
	}
	return true
}

// ---- Observador ----

// Observador junta el logger y las métricas de un servicio (plataforma,
// router o adaptador).
type Observador struct {
	Log      *slog.Logger
	Metricas *Registro
	servicio string

	pedidos      *Contador
	duracion     *Histograma
	herramientas *Contador
	duracionMCP  *Histograma
	errores      *Contador
	enCurso      atomic.Int64
	inicio       time.Time
}

// Nuevo arma el observador de un servicio con sus métricas base:
//
//	openmuni_http_pedidos_total{ruta,metodo,codigo}
//	openmuni_http_duracion_segundos{ruta}            (histograma)
//	openmuni_http_en_curso
//	openmuni_mcp_llamadas_total{herramienta,resultado}  resultado: ok, error_herramienta, error
//	openmuni_mcp_duracion_segundos{herramienta}       (histograma)
//	openmuni_errores_total{origen}                    origen: http_5xx, mcp, panico, ...
//	openmuni_info{servicio,version}
//	openmuni_inicio_segundos
//
// log puede ser nil (slog.Default()).
func Nuevo(servicio, version string, log *slog.Logger) *Observador {
	if log == nil {
		log = slog.Default()
	}
	r := NuevoRegistro()
	o := &Observador{Log: log, Metricas: r, servicio: servicio, inicio: time.Now()}
	o.pedidos = r.Contador("openmuni_http_pedidos_total", "Pedidos HTTP atendidos, por patrón de ruta, método y código de respuesta.", "ruta", "metodo", "codigo")
	o.duracion = r.Histograma("openmuni_http_duracion_segundos", "Duración de los pedidos HTTP, por patrón de ruta.", LimitesLatencia, "ruta")
	o.herramientas = r.Contador("openmuni_mcp_llamadas_total", "Llamadas a herramientas MCP, por herramienta y resultado (ok, error_herramienta o error).", "herramienta", "resultado")
	o.duracionMCP = r.Histograma("openmuni_mcp_duracion_segundos", "Duración de las llamadas a herramientas MCP.", LimitesLatencia, "herramienta")
	o.errores = r.Contador("openmuni_errores_total", "Errores por origen (http_5xx, mcp, panico u otros que registre el servicio).", "origen")
	r.Medidor("openmuni_http_en_curso", "Pedidos HTTP en curso.", func() []Medida {
		return []Medida{{Valor: float64(o.enCurso.Load())}}
	})
	r.Medidor("openmuni_info", "Servicio y versión del binario (siempre 1).", func() []Medida {
		return []Medida{{Valores: []string{servicio, version}, Valor: 1}}
	}, "servicio", "version")
	r.Medidor("openmuni_inicio_segundos", "Momento de arranque del proceso (segundos desde 1970).", func() []Medida {
		return []Medida{{Valor: float64(o.inicio.Unix())}}
	})
	return o
}

// Error cuenta un error de un origen (para los que el servicio detecta por
// su cuenta, por ejemplo una entrega de avisos fallida).
func (o *Observador) Error(origen string) {
	if o != nil {
		o.errores.Inc(origen)
	}
}

// Errores devuelve el contador de errores (para pruebas).
func (o *Observador) Errores() *Contador { return o.errores }

// Pedidos devuelve el contador de pedidos HTTP (para pruebas).
func (o *Observador) Pedidos() *Contador { return o.pedidos }

// Llamadas devuelve el contador de llamadas MCP (para pruebas).
func (o *Observador) Llamadas() *Contador { return o.herramientas }

// ---- HTTP ----

// respuesta captura el código de respuesta.
type respuesta struct {
	http.ResponseWriter
	codigo int
}

func (r *respuesta) WriteHeader(c int) {
	if r.codigo == 0 {
		r.codigo = c
	}
	r.ResponseWriter.WriteHeader(c)
}

func (r *respuesta) Write(b []byte) (int, error) {
	if r.codigo == 0 {
		r.codigo = http.StatusOK
	}
	return r.ResponseWriter.Write(b)
}

func (r *respuesta) Unwrap() http.ResponseWriter { return r.ResponseWriter }

// Flush deja pasar el vaciado (SSE del MCP).
func (r *respuesta) Flush() {
	if f, ok := r.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// Middleware envuelve un handler HTTP: id de pedido (X-Request-Id, se
// respeta el que llega si es válido), métricas por patrón de ruta, registro
// de acceso sin query string ni ruta real, y recuperación de pánicos (500
// sin detalles para el cliente).
func (o *Observador) Middleware(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		inicio := time.Now()
		id := r.Header.Get(CabeceraPedido)
		if !idPedidoValido(id) {
			id = NuevoIDPedido()
		}
		w.Header().Set(CabeceraPedido, id)
		r = r.WithContext(ConPedido(r.Context(), id))
		rw := &respuesta{ResponseWriter: w}
		o.enCurso.Add(1)
		defer func() {
			o.enCurso.Add(-1)
			if v := recover(); v != nil {
				if v == http.ErrAbortHandler {
					panic(v)
				}
				o.errores.Inc("panico")
				o.Log.ErrorContext(r.Context(), "pánico atendiendo un pedido", "ruta", rutaDe(r), "panico", v, "pila", string(debug.Stack()))
				if rw.codigo == 0 {
					http.Error(rw, `{"error":"error interno del servidor","codigo":"error_interno"}`, http.StatusInternalServerError)
				}
			}
			codigo := rw.codigo
			if codigo == 0 {
				codigo = http.StatusOK
			}
			ruta := rutaDe(r)
			d := time.Since(inicio)
			o.pedidos.Inc(ruta, metodoNormal(r.Method), strconv.Itoa(codigo))
			o.duracion.Observar(d.Seconds(), ruta)
			if codigo >= 500 {
				o.errores.Inc("http_5xx")
			}
			nivel := slog.LevelInfo
			switch {
			case codigo >= 500:
				nivel = slog.LevelError
			case ruta == "/salud" || ruta == "/listo" || ruta == "/metricas" || strings.HasSuffix(ruta, " /salud") ||
				strings.HasSuffix(ruta, " /listo") || strings.HasSuffix(ruta, " /metricas"):
				nivel = slog.LevelDebug
			}
			o.Log.Log(r.Context(), nivel, "pedido", "metodo", r.Method, "ruta", ruta, "codigo", codigo,
				"ms", d.Milliseconds(), "bytes_entrada", max(r.ContentLength, 0))
		}()
		h.ServeHTTP(rw, r)
	})
}

// rutaDe devuelve el patrón con que el mux atendió el pedido (nunca la URL
// real, que puede llevar números de gestión o claves).
func rutaDe(r *http.Request) string {
	if r.Pattern != "" {
		return r.Pattern
	}
	return "sin_ruta"
}

func metodoNormal(m string) string {
	switch m {
	case http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete, http.MethodOptions:
		return m
	}
	return "OTRO"
}

// ---- MCP ----

// MiddlewareMCP cuenta y mide cada llamada a una herramienta (tools/call)
// del servidor MCP y registra las que fallan, sin argumentos (pueden traer
// datos del vecino).
func (o *Observador) MiddlewareMCP() mcp.Middleware {
	return func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, metodo string, req mcp.Request) (mcp.Result, error) {
			if metodo != "tools/call" {
				return next(ctx, metodo, req)
			}
			nombre := "desconocida"
			if p, ok := req.GetParams().(*mcp.CallToolParamsRaw); ok && p != nil {
				nombre = nombreHerramienta(p.Name)
			}
			inicio := time.Now()
			res, err := next(ctx, metodo, req)
			d := time.Since(inicio)
			resultado := "ok"
			switch {
			case err != nil:
				resultado = "error"
				o.errores.Inc("mcp")
				o.Log.WarnContext(ctx, "herramienta MCP con error de protocolo", "herramienta", nombre, "error", err, "ms", d.Milliseconds())
			default:
				if ct, ok := res.(*mcp.CallToolResult); ok && ct != nil && ct.IsError {
					resultado = "error_herramienta"
				}
			}
			o.herramientas.Inc(nombre, resultado)
			o.duracionMCP.Observar(d.Seconds(), nombre)
			o.Log.DebugContext(ctx, "herramienta MCP", "herramienta", nombre, "resultado", resultado, "ms", d.Milliseconds())
			return res, err
		}
	}
}

// nombreHerramienta deja pasar nombres de herramienta razonables; lo demás
// se cuenta como "invalida" (un cliente puede mandar cualquier cosa).
func nombreHerramienta(n string) string {
	if n == "" || len(n) > 64 {
		return "invalida"
	}
	for _, r := range n {
		if !(r == '_' || r == '-' || r == '.' || r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z') {
			return "invalida"
		}
	}
	return n
}

// ---- /metricas, /salud, /listo ----

// HandlerMetricas sirve las métricas en el formato de texto de Prometheus.
// Si clave no está vacía, exige "Authorization: Bearer <clave>".
func (o *Observador) HandlerMetricas(clave string) http.Handler {
	huella := sha256.Sum256([]byte(clave))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if clave != "" {
			dada, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
			h := sha256.Sum256([]byte(dada))
			if !ok || subtle.ConstantTimeCompare(h[:], huella[:]) != 1 {
				w.Header().Set("WWW-Authenticate", `Bearer realm="metricas"`)
				http.Error(w, "falta la clave de métricas", http.StatusUnauthorized)
				return
			}
		}
		w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		if err := o.Metricas.Escribir(w); err != nil {
			o.Log.WarnContext(r.Context(), "no se pudieron escribir las métricas", "error", err)
		}
	})
}

// HandlerSalud responde 200 mientras el proceso esté vivo (no mira
// dependencias: para eso está /listo).
func HandlerSalud() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write([]byte("ok\n"))
	})
}

// Chequeo es una dependencia que tiene que andar para atender pedidos.
type Chequeo struct {
	Nombre string
	Probar func(ctx context.Context) error
}

// EstadoListo es la respuesta de /listo.
type EstadoListo struct {
	Listo    bool              `json:"listo"`
	Chequeos map[string]string `json:"chequeos"`
}

// errorTiempo es lo que se informa si un chequeo no contesta a tiempo.
var errorTiempo = errors.New("no contestó a tiempo")

// HandlerListo corre los chequeos (con 3 s como mucho) y responde 200 si
// todos andan o 503 si alguno falla. El detalle del error va al log; la
// respuesta solo dice "ok" o "falla" por chequeo.
func (o *Observador) HandlerListo(chequeos ...Chequeo) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
		defer cancel()
		e := EstadoListo{Listo: true, Chequeos: map[string]string{}}
		for _, c := range chequeos {
			err := c.Probar(ctx)
			if err == nil && ctx.Err() != nil {
				err = errorTiempo
			}
			if err != nil {
				e.Listo = false
				e.Chequeos[c.Nombre] = "falla"
				o.Log.WarnContext(r.Context(), "chequeo de servicio fallido", "chequeo", c.Nombre, "error", err)
				continue
			}
			e.Chequeos[c.Nombre] = "ok"
		}
		codigo := http.StatusOK
		if !e.Listo {
			codigo = http.StatusServiceUnavailable
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(codigo)
		_ = json.NewEncoder(w).Encode(e)
	})
}

// Montar agrega /salud, /listo y /metricas a un mux (los tres por GET).
func (o *Observador) Montar(m *http.ServeMux, claveMetricas string, chequeos ...Chequeo) {
	m.Handle("GET /salud", HandlerSalud())
	m.Handle("GET /listo", o.HandlerListo(chequeos...))
	m.Handle("GET /metricas", o.HandlerMetricas(claveMetricas))
}
