package plataforma

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"html/template"
	"log/slog"
	"mime"
	"mime/quotedprintable"
	"net"
	"net/http"
	"net/mail"
	"net/smtp"
	"net/url"
	"strconv"
	"strings"
	textoplano "text/template"
	"time"

	"openmuni/internal/dominio"
)

// Entrega real de los avisos al vecino por email (SMTP, solo biblioteca
// estándar) y baja de avisos por enlace. Los avisos por teléfono siguen en
// el canal que el municipio configure (por defecto, solo se registran).

// ConfigSMTP es el servidor de correo saliente del municipio.
type ConfigSMTP struct {
	Host      string
	Puerto    int
	Usuario   string
	Clave     string
	Remitente string // dirección From, por ejemplo avisos@municipio.gob.ar
	// Seguridad: "starttls" (por defecto; exige que el servidor lo ofrezca),
	// "tls" (conexión cifrada desde el inicio, puerto 465) o "ninguna"
	// (solo para un relé local en la misma máquina o red privada).
	Seguridad string
	// URLPublica es la dirección pública de la plataforma, para el enlace
	// de baja (por ejemplo https://turnos.municipio.gob.ar).
	URLPublica string
	Espera     time.Duration // por conexión; por defecto 20 s
	// configTLS solo para pruebas (certificado del servidor falso).
	configTLS *tls.Config
}

// Variables de entorno del correo saliente.
const (
	EnvSMTPHost       = "OPENMUNI_SMTP_HOST"
	EnvSMTPPuerto     = "OPENMUNI_SMTP_PUERTO"
	EnvSMTPUsuario    = "OPENMUNI_SMTP_USUARIO"
	EnvSMTPClave      = "OPENMUNI_SMTP_CLAVE"
	EnvSMTPRemitente  = "OPENMUNI_SMTP_REMITENTE"
	EnvSMTPSeguridad  = "OPENMUNI_SMTP_SEGURIDAD"
	EnvURLPublica     = "OPENMUNI_URL_PUBLICA"
	seguridadStartTLS = "starttls"
	seguridadTLS      = "tls"
	seguridadNinguna  = "ninguna"
)

// ConfigSMTPDesdeEntorno lee la configuración del correo saliente. Sin
// OPENMUNI_SMTP_HOST devuelve ok=false (los avisos solo se registran).
func ConfigSMTPDesdeEntorno(getenv func(string) string) (c ConfigSMTP, ok bool, err error) {
	c.Host = strings.TrimSpace(getenv(EnvSMTPHost))
	if c.Host == "" {
		return c, false, nil
	}
	c.Usuario, c.Clave = getenv(EnvSMTPUsuario), getenv(EnvSMTPClave)
	c.Remitente = strings.TrimSpace(getenv(EnvSMTPRemitente))
	c.Seguridad = strings.ToLower(strings.TrimSpace(getenv(EnvSMTPSeguridad)))
	c.URLPublica = strings.TrimRight(strings.TrimSpace(getenv(EnvURLPublica)), "/")
	c.Puerto = 587
	if v := strings.TrimSpace(getenv(EnvSMTPPuerto)); v != "" {
		if c.Puerto, err = strconv.Atoi(v); err != nil || c.Puerto <= 0 || c.Puerto > 65535 {
			return c, false, fmt.Errorf("%s no es un puerto válido: %q", EnvSMTPPuerto, v)
		}
	}
	return c, true, c.validar()
}

func (c *ConfigSMTP) validar() error {
	if c.Seguridad == "" {
		c.Seguridad = seguridadStartTLS
		if c.Puerto == 465 {
			c.Seguridad = seguridadTLS
		}
	}
	switch c.Seguridad {
	case seguridadStartTLS, seguridadTLS, seguridadNinguna:
	default:
		return fmt.Errorf("%s tiene que ser starttls, tls o ninguna", EnvSMTPSeguridad)
	}
	if _, err := mail.ParseAddress(c.Remitente); err != nil {
		return fmt.Errorf("%s no es un email válido", EnvSMTPRemitente)
	}
	if c.URLPublica != "" {
		u, err := url.Parse(c.URLPublica)
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
			return fmt.Errorf("%s tiene que ser una dirección http(s) completa", EnvURLPublica)
		}
	}
	if c.Espera <= 0 {
		c.Espera = 20 * time.Second
	}
	return nil
}

// NotificadorSMTP entrega los avisos por email. Los de teléfono los pasa a
// Otros (por defecto, NotificadorLog).
type NotificadorSMTP struct {
	cfg   ConfigSMTP
	s     *Store
	Otros Notificador
}

// NuevoNotificadorSMTP arma el notificador. s firma los enlaces de baja.
func NuevoNotificadorSMTP(s *Store, c ConfigSMTP, log *slog.Logger) (*NotificadorSMTP, error) {
	if err := c.validar(); err != nil {
		return nil, err
	}
	return &NotificadorSMTP{cfg: c, s: s, Otros: NotificadorLog{Log: log}}, nil
}

// errPermanente marca un error que no se arregla reintentando.
var errPermanente = errors.New("rechazo permanente")

// Enviar manda el aviso. Un email dado de baja después de encolado no se manda.
func (n *NotificadorSMTP) Enviar(ctx context.Context, a AvisoVecino) error {
	if a.Canal != "email" {
		return n.Otros.Enviar(ctx, a)
	}
	destino, err := mail.ParseAddress(a.Destino)
	if err != nil {
		return fmt.Errorf("%w: destino inválido", errPermanente)
	}
	if baja, err := n.s.DadoDeBaja(ctx, destino.Address); err != nil || baja {
		return err // dado de baja: se da por entregado sin mandar nada
	}
	enlace := ""
	if n.cfg.URLPublica != "" {
		if enlace, err = n.s.EnlaceBaja(ctx, n.cfg.URLPublica, destino.Address); err != nil {
			return err
		}
	}
	msg, err := n.mensaje(a, destino.Address, enlace)
	if err != nil {
		return err
	}
	return n.entregar(ctx, destino.Address, msg)
}

// plantillaAviso es el cuerpo del email, en texto plano.
var plantillaAviso = textoplano.Must(textoplano.New("aviso").Parse(`Hola:

{{.Cuerpo}}

Número de referencia: {{.Referencia}}
Podés seguirlo con ese número y la clave que te dieron al iniciarlo, en la web del municipio{{if .Sitio}} ({{.Sitio}}){{end}}{{if .Telefono}} o al {{.Telefono}}{{end}}.

--
{{.Muni}}
Este es un aviso automático: no respondas a este correo.
Nunca te vamos a pedir contraseñas, claves de seguimiento ni datos de tarjetas por email.
{{if .Baja}}Si no querés recibir más avisos por email: {{.Baja}}
{{end}}`))

// mensaje arma el email (RFC 5322, UTF-8, quoted-printable).
func (n *NotificadorSMTP) mensaje(a AvisoVecino, destino, enlaceBaja string) ([]byte, error) {
	m := n.s.muni
	var cuerpo bytes.Buffer
	datos := map[string]string{"Cuerpo": a.Cuerpo, "Referencia": a.Referencia, "Sitio": m.Sitio, "Telefono": m.Telefono,
		"Muni": m.Nombre, "Baja": enlaceBaja}
	if err := plantillaAviso.Execute(&cuerpo, datos); err != nil {
		return nil, err
	}
	var b bytes.Buffer
	from := mail.Address{Name: m.Nombre, Address: n.cfg.Remitente}
	cab := [][2]string{
		{"From", from.String()},
		{"To", (&mail.Address{Address: destino}).String()},
		{"Subject", mime.QEncoding.Encode("utf-8", limpiarCabecera(a.Asunto))},
		{"Date", n.s.ahora().Format(time.RFC1123Z)},
		{"Message-ID", "<aviso-" + strconv.FormatInt(a.ID, 10) + "-" + hex.EncodeToString(aleatorio(6)) + "@" + dominioDe(n.cfg.Remitente) + ">"},
		{"MIME-Version", "1.0"},
		{"Content-Type", "text/plain; charset=utf-8"},
		{"Content-Transfer-Encoding", "quoted-printable"},
		{"Auto-Submitted", "auto-generated"},
	}
	if enlaceBaja != "" {
		cab = append(cab, [2]string{"List-Unsubscribe", "<" + enlaceBaja + ">"},
			[2]string{"List-Unsubscribe-Post", "List-Unsubscribe=One-Click"})
	}
	for _, c := range cab {
		b.WriteString(c[0] + ": " + c[1] + "\r\n")
	}
	b.WriteString("\r\n")
	qp := quotedprintable.NewWriter(&b)
	if _, err := qp.Write(bytes.ReplaceAll(cuerpo.Bytes(), []byte("\n"), []byte("\r\n"))); err != nil {
		return nil, err
	}
	if err := qp.Close(); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

func limpiarCabecera(v string) string {
	return strings.Join(strings.Fields(v), " ")
}

func dominioDe(email string) string {
	if _, d, ok := strings.Cut(email, "@"); ok {
		return d
	}
	return "openmuni.invalid"
}

func aleatorio(n int) []byte {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return b
}

// entregar abre la conexión, se autentica si corresponde y manda el mensaje.
func (n *NotificadorSMTP) entregar(ctx context.Context, destino string, msg []byte) error {
	ctx, cancelar := context.WithTimeout(ctx, n.cfg.Espera)
	defer cancelar()
	dir := net.JoinHostPort(n.cfg.Host, strconv.Itoa(n.cfg.Puerto))
	cfgTLS := n.cfg.configTLS
	if cfgTLS == nil {
		cfgTLS = &tls.Config{ServerName: n.cfg.Host, MinVersion: tls.VersionTLS12}
	}
	var conn net.Conn
	var err error
	d := &net.Dialer{}
	if n.cfg.Seguridad == seguridadTLS {
		conn, err = (&tls.Dialer{NetDialer: d, Config: cfgTLS}).DialContext(ctx, "tcp", dir)
	} else {
		conn, err = d.DialContext(ctx, "tcp", dir)
	}
	if err != nil {
		return fmt.Errorf("smtp: conectar: %w", err)
	}
	if dl, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(dl)
	}
	c, err := smtp.NewClient(conn, n.cfg.Host)
	if err != nil {
		conn.Close()
		return fmt.Errorf("smtp: saludo: %w", err)
	}
	defer c.Close()
	if err := c.Hello(dominioDe(n.cfg.Remitente)); err != nil {
		return fmt.Errorf("smtp: EHLO: %w", err)
	}
	if n.cfg.Seguridad == seguridadStartTLS {
		if ok, _ := c.Extension("STARTTLS"); !ok {
			return fmt.Errorf("%w: el servidor no ofrece STARTTLS (configurá %s=tls o ninguna)", errPermanente, EnvSMTPSeguridad)
		}
		if err := c.StartTLS(cfgTLS); err != nil {
			return fmt.Errorf("smtp: STARTTLS: %w", err)
		}
	}
	if n.cfg.Usuario != "" {
		if ok, _ := c.Extension("AUTH"); !ok {
			return fmt.Errorf("%w: el servidor no acepta autenticación", errPermanente)
		}
		if err := c.Auth(smtp.PlainAuth("", n.cfg.Usuario, n.cfg.Clave, n.cfg.Host)); err != nil {
			return fmt.Errorf("smtp: autenticación: %w", err)
		}
	}
	if err := c.Mail(n.cfg.Remitente); err != nil {
		return fmt.Errorf("smtp: MAIL FROM: %w", err)
	}
	if err := c.Rcpt(destino); err != nil {
		return fmt.Errorf("smtp: RCPT TO %s: %w", EnmascararDestino(destino), err)
	}
	w, err := c.Data()
	if err != nil {
		return fmt.Errorf("smtp: DATA: %w", err)
	}
	if _, err := w.Write(msg); err != nil {
		w.Close()
		return fmt.Errorf("smtp: mensaje: %w", err)
	}
	if err := w.Close(); err != nil {
		return fmt.Errorf("smtp: fin del mensaje: %w", err)
	}
	return c.Quit()
}

// ---- Baja de avisos por enlace ----

// huellaDestino identifica un email o teléfono sin guardarlo en claro.
func huellaDestino(d string) string {
	h := sha256.Sum256([]byte("openmuni-baja\n" + strings.ToLower(strings.TrimSpace(d))))
	return hex.EncodeToString(h[:])
}

// secreto devuelve (y crea la primera vez) un secreto de la instalación.
func (s *Store) secreto(ctx context.Context, nombre string) ([]byte, error) {
	var v []byte
	err := s.db.QueryRowContext(ctx, `SELECT valor FROM secretos WHERE nombre=?`, nombre).Scan(&v)
	if err == nil {
		return v, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	err = s.escribir(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO secretos(nombre,valor) VALUES(?,?)`, nombre, aleatorio(32))
		return err
	})
	if err != nil {
		return nil, err
	}
	err = s.db.QueryRowContext(ctx, `SELECT valor FROM secretos WHERE nombre=?`, nombre).Scan(&v)
	return v, err
}

func (s *Store) firmaBaja(ctx context.Context, huella string) (string, error) {
	k, err := s.secreto(ctx, "baja_avisos")
	if err != nil {
		return "", err
	}
	m := hmac.New(sha256.New, k)
	m.Write([]byte(huella))
	return hex.EncodeToString(m.Sum(nil)[:16]), nil
}

// EnlaceBaja arma el enlace firmado para dejar de recibir avisos en ese
// destino. No lleva el email: solo su huella y la firma.
func (s *Store) EnlaceBaja(ctx context.Context, base, destino string) (string, error) {
	h := huellaDestino(destino)
	f, err := s.firmaBaja(ctx, h)
	if err != nil {
		return "", err
	}
	return strings.TrimRight(base, "/") + "/avisos/baja?d=" + h + "&f=" + f, nil
}

// DadoDeBaja dice si el destino pidió no recibir más avisos.
func (s *Store) DadoDeBaja(ctx context.Context, destino string) (bool, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM bajas_avisos WHERE huella=?`, huellaDestino(destino)).Scan(&n)
	return n > 0, err
}

var errEnlaceBaja = dominio.ErrInvalido("enlace_invalido", "f", "el enlace de baja no es válido o está incompleto",
	"Copiá el enlace completo del último aviso que recibiste.")

// DarDeBaja registra la baja pedida con un enlace (huella y firma).
// Repetirla no es un error.
func (s *Store) DarDeBaja(ctx context.Context, huella, firma string) error {
	if len(huella) != 64 || len(firma) != 32 {
		return errEnlaceBaja
	}
	if _, err := hex.DecodeString(huella); err != nil {
		return errEnlaceBaja
	}
	f, err := s.firmaBaja(ctx, huella)
	if err != nil {
		return err
	}
	if !hmac.Equal([]byte(f), []byte(strings.ToLower(firma))) {
		return errEnlaceBaja
	}
	return s.escribir(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO bajas_avisos(huella,creada) VALUES(?,?)`, huella, s.marcaTiempo()); err != nil {
			return err
		}
		// Los avisos que ya estaban en cola para ese destino no se mandan.
		return s.descartarAvisosDe(ctx, tx, huella)
	})
}

// descartarAvisosDe marca como no enviables los avisos en cola de ese destino.
func (s *Store) descartarAvisosDe(ctx context.Context, tx *sql.Tx, huella string) error {
	rows, err := tx.QueryContext(ctx, `SELECT id, destino FROM avisos_vecino WHERE enviado IS NULL`)
	if err != nil {
		return err
	}
	var ids []int64
	for rows.Next() {
		var id int64
		var d string
		if err := rows.Scan(&id, &d); err != nil {
			rows.Close()
			return err
		}
		if huellaDestino(d) == huella {
			ids = append(ids, id)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, id := range ids {
		if _, err := tx.ExecContext(ctx, `UPDATE avisos_vecino SET intentos=?, error='dado de baja' WHERE id=?`, maxIntentosAviso, id); err != nil {
			return err
		}
	}
	return nil
}

// paginaBaja es la página pública de baja: el GET solo muestra el botón
// (los lectores de correo abren los enlaces para previsualizarlos) y el
// POST da la baja (también sirve al "un clic" de List-Unsubscribe-Post).
var paginaBaja = template.Must(template.New("baja").Parse(`<!doctype html>
<html lang="es"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<meta name="robots" content="noindex"><title>Avisos por email · {{.Muni}}</title>
<style>body{font-family:system-ui,sans-serif;max-width:520px;margin:40px auto;padding:0 16px;line-height:1.5}
button{font:inherit;background:#1d4ed8;color:#fff;border:0;border-radius:6px;padding:10px 16px}</style></head>
<body><h1>Avisos por email</h1>
{{if .Hecho}}<p role="status">Listo: no vas a recibir más avisos de {{.Muni}} en ese email. Si cambiás de idea, al iniciar un reclamo o trámite podés volver a pedir avisos con otro email.</p>
{{else if .Error}}<p role="alert">{{.Error}}</p>
{{else}}<p>¿Querés dejar de recibir los avisos automáticos de {{.Muni}} sobre tus reclamos, turnos y trámites en este email?</p>
<form method="post"><input type="hidden" name="d" value="{{.D}}"><input type="hidden" name="f" value="{{.F}}"><button type="submit">Sí, no quiero más avisos</button></form>{{end}}
</body></html>`))

func (a *api) rutasBajaAvisos(m *http.ServeMux, lim *limitador, proxy bool) {
	mostrar := func(w http.ResponseWriter, codigo int, d map[string]any) {
		d["Muni"] = a.s.muni.Nombre
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(codigo)
		_ = paginaBaja.Execute(w, d)
	}
	m.Handle("GET /avisos/baja", conLimite(lim, proxy, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		mostrar(w, http.StatusOK, map[string]any{"D": q.Get("d"), "F": q.Get("f")})
	})))
	m.Handle("POST /avisos/baja", conLimite(lim, proxy, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, 4<<10)
		_ = r.ParseForm()
		// El "un clic" del cliente de correo manda d y f en la URL.
		d, f := siVacio(r.PostForm.Get("d"), r.URL.Query().Get("d")), siVacio(r.PostForm.Get("f"), r.URL.Query().Get("f"))
		if err := a.s.DarDeBaja(r.Context(), d, f); err != nil {
			codigo, msg := http.StatusInternalServerError, "No pudimos registrar la baja. Probá de nuevo en un rato."
			if e := dominio.Como(err); e != nil {
				codigo, msg = e.HTTP(), e.Mensaje+". "+e.QueHacer
			} else {
				a.log.Error("baja de avisos", "error", err)
			}
			mostrar(w, codigo, map[string]any{"Error": msg})
			return
		}
		mostrar(w, http.StatusOK, map[string]any{"Hecho": true})
	})))
}
