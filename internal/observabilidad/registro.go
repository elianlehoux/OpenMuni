package observabilidad

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"regexp"
	"strings"
)

// Oculto reemplaza el valor entero de un atributo con nombre sensible.
const Oculto = "[oculto]"

// clavesSensibles son nombres de atributo cuyo valor nunca se registra,
// escritos sin tildes, en minúscula y con "_" (ver normalizarClave).
var clavesSensibles = map[string]bool{
	"dni": true, "cuit": true, "cuil": true, "email": true, "correo": true, "mail": true,
	"telefono": true, "tel": true, "celular": true, "whatsapp": true,
	"clave": true, "clave_seguimiento": true, "clave_idempotencia": true, "token": true, "token_confirmacion": true,
	"password": true, "contrasena": true, "api_key": true, "authorization": true, "cookie": true, "secreto": true,
	"titular": true, "vecino": true, "domicilio": true, "direccion": true, "descripcion": true,
}

// Patrones de datos personales dentro de textos libres (mensajes, errores).
// El orden importa: primero lo más específico.
var patronesSensibles = []struct {
	re   *regexp.Regexp
	repl string
}{
	{regexp.MustCompile(`[A-Za-z0-9._%+\-]+@[A-Za-z0-9.\-]+\.[A-Za-z]{2,}`), "[email]"},
	// CUIT/CUIL con o sin guiones: 20-12345678-3 o 20123456783.
	{regexp.MustCompile(`\b\d{2}-\d{8}-\d\b|\b(?:20|23|24|27|30|33|34)\d{9}\b`), "[cuit]"},
	// DNI con puntos: 30.123.456 o 5.123.456.
	{regexp.MustCompile(`\b\d{1,2}\.\d{3}\.\d{3}\b`), "[dni]"},
	// Teléfonos con separadores: +54 9 343 412-3456, (0343) 412 3456, 343-4123456.
	{regexp.MustCompile(`(?:\+?54[\s\-]?)?(?:9[\s\-]?)?(?:\(?0?\d{2,4}\)?[\s\-])\d{3,4}[\s\-]?\d{4}\b`), "[telefono]"},
	// Corridas de 9 o más dígitos (teléfonos sin separadores).
	{regexp.MustCompile(`\b\d{9,}\b`), "[numero]"},
	// Corridas de 7 u 8 dígitos (un DNI sin puntos).
	{regexp.MustCompile(`\b\d{7,8}\b`), "[dni]"},
}

// Enmascarar reemplaza en un texto los DNI, CUIT, emails y teléfonos.
func Enmascarar(s string) string {
	if s == "" {
		return s
	}
	tieneDigito := strings.ContainsAny(s, "0123456789")
	if !tieneDigito && !strings.Contains(s, "@") {
		return s
	}
	for _, p := range patronesSensibles {
		s = p.re.ReplaceAllString(s, p.repl)
	}
	return s
}

// normalizarClave pasa "Clave-Seguimiento" o "teléfono" a "clave_seguimiento"
// o "telefono" para compararla con clavesSensibles.
func normalizarClave(k string) string {
	k = strings.ToLower(strings.TrimSpace(k))
	k = strings.NewReplacer("á", "a", "é", "e", "í", "i", "ó", "o", "ú", "u", "ñ", "n", "-", "_", " ", "_").Replace(k)
	return k
}

// ClaveSensible dice si un atributo con ese nombre se oculta entero.
func ClaveSensible(k string) bool {
	n := normalizarClave(k)
	if clavesSensibles[n] {
		return true
	}
	// x_dni, dni_titular, email_vecino...
	for _, parte := range strings.Split(n, "_") {
		switch parte {
		case "dni", "cuit", "cuil", "email", "telefono", "password", "contrasena", "token", "secreto":
			return true
		}
	}
	return false
}

// manejadorSeguro envuelve un slog.Handler: enmascara datos personales en
// el mensaje y en los atributos, y agrega el id del pedido del contexto.
type manejadorSeguro struct {
	slog.Handler
}

// NuevoManejadorSeguro envuelve h con el enmascarado y el id de pedido.
func NuevoManejadorSeguro(h slog.Handler) slog.Handler {
	if _, ok := h.(manejadorSeguro); ok {
		return h
	}
	return manejadorSeguro{h}
}

func (m manejadorSeguro) Handle(ctx context.Context, r slog.Record) error {
	nr := slog.NewRecord(r.Time, r.Level, Enmascarar(r.Message), r.PC)
	if id := PedidoDe(ctx); id != "" {
		nr.AddAttrs(slog.String("pedido", id))
	}
	r.Attrs(func(a slog.Attr) bool {
		nr.AddAttrs(enmascararAttr(a))
		return true
	})
	return m.Handler.Handle(ctx, nr)
}

func (m manejadorSeguro) WithAttrs(as []slog.Attr) slog.Handler {
	out := make([]slog.Attr, len(as))
	for i, a := range as {
		out[i] = enmascararAttr(a)
	}
	return manejadorSeguro{m.Handler.WithAttrs(out)}
}

func (m manejadorSeguro) WithGroup(n string) slog.Handler {
	return manejadorSeguro{m.Handler.WithGroup(n)}
}

func enmascararAttr(a slog.Attr) slog.Attr {
	if ClaveSensible(a.Key) {
		return slog.String(a.Key, Oculto)
	}
	v := a.Value.Resolve()
	switch v.Kind() {
	case slog.KindString:
		return slog.String(a.Key, Enmascarar(v.String()))
	case slog.KindGroup:
		g := v.Group()
		out := make([]slog.Attr, len(g))
		for i, x := range g {
			out[i] = enmascararAttr(x)
		}
		return slog.Attr{Key: a.Key, Value: slog.GroupValue(out...)}
	case slog.KindAny:
		switch x := v.Any().(type) {
		case error:
			return slog.String(a.Key, Enmascarar(x.Error()))
		case fmt.Stringer:
			return slog.String(a.Key, Enmascarar(x.String()))
		default:
			return slog.String(a.Key, Enmascarar(fmt.Sprint(x)))
		}
	}
	return slog.Attr{Key: a.Key, Value: v}
}

// NuevoLogger arma el logger JSON de un servicio: cada línea lleva servicio
// y versión, el id de pedido cuando hay, y los datos personales enmascarados.
func NuevoLogger(w io.Writer, servicio, version string, nivel slog.Leveler) *slog.Logger {
	h := slog.NewJSONHandler(w, &slog.HandlerOptions{Level: nivel})
	return slog.New(NuevoManejadorSeguro(h)).With("servicio", servicio, "version", version)
}

// NivelDe interpreta "debug", "info", "warn" o "error" (por defecto info).
func NivelDe(s string) slog.Level {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "debug", "depuracion":
		return slog.LevelDebug
	case "warn", "aviso", "advertencia":
		return slog.LevelWarn
	case "error":
		return slog.LevelError
	}
	return slog.LevelInfo
}
