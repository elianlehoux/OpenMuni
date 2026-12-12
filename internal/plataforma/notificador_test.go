package plataforma

import (
	"bufio"
	"io"
	"mime"
	"mime/quotedprintable"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"

	"openmuni/internal/perfil"
)

// smtpFalso es un servidor SMTP mínimo en 127.0.0.1 que guarda lo que recibe.
type smtpFalso struct {
	ln        net.Listener
	starttls  bool // anuncia STARTTLS (sin poder hacerlo)
	mu        sync.Mutex
	mensajes  []string
	auth      []string
	destinos  []string
	remitente string
}

func nuevoSMTPFalso(t *testing.T, starttls bool) *smtpFalso {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	f := &smtpFalso{ln: ln, starttls: starttls}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go f.atender(c)
		}
	}()
	return f
}

func (f *smtpFalso) puerto() int { return f.ln.Addr().(*net.TCPAddr).Port }

func (f *smtpFalso) atender(c net.Conn) {
	defer c.Close()
	r := bufio.NewReader(c)
	esc := func(s string) { _, _ = io.WriteString(c, s+"\r\n") }
	esc("220 localhost ESMTP prueba")
	for {
		l, err := r.ReadString('\n')
		if err != nil {
			return
		}
		l = strings.TrimRight(l, "\r\n")
		cmd := strings.ToUpper(strings.SplitN(l, " ", 2)[0])
		switch cmd {
		case "EHLO", "HELO":
			if f.starttls {
				esc("250-localhost")
				esc("250-STARTTLS")
			} else {
				esc("250-localhost")
			}
			esc("250 AUTH PLAIN")
		case "AUTH":
			f.mu.Lock()
			f.auth = append(f.auth, l)
			f.mu.Unlock()
			esc("235 2.7.0 ok")
		case "MAIL":
			f.mu.Lock()
			f.remitente = l
			f.mu.Unlock()
			esc("250 ok")
		case "RCPT":
			f.mu.Lock()
			f.destinos = append(f.destinos, l)
			f.mu.Unlock()
			esc("250 ok")
		case "DATA":
			esc("354 dale")
			var b strings.Builder
			for {
				x, err := r.ReadString('\n')
				if err != nil {
					return
				}
				if x == ".\r\n" {
					break
				}
				b.WriteString(x)
			}
			f.mu.Lock()
			f.mensajes = append(f.mensajes, b.String())
			f.mu.Unlock()
			esc("250 ok: en cola")
		case "QUIT":
			esc("221 chau")
			return
		default:
			esc("502 no implementado")
		}
	}
}

func TestNotificadorSMTP_EntregaYBajaPorEnlace(t *testing.T) {
	s := nuevaPrueba(t)
	srv := nuevoSMTPFalso(t, false)
	h := API(s, "")
	web := nuevoClienteHTTP(t, h)
	cfg, ok, err := ConfigSMTPDesdeEntorno(func(k string) string {
		return map[string]string{EnvSMTPHost: "127.0.0.1", EnvSMTPPuerto: itoaPrueba(srv.puerto()), EnvSMTPUsuario: "avisos",
			EnvSMTPClave: "secreto", EnvSMTPRemitente: "avisos@municipio.gob.ar", EnvSMTPSeguridad: "ninguna",
			EnvURLPublica: web.srv.URL}[k]
	})
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	n, err := NuevoNotificadorSMTP(s, cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	rec, err := s.CrearReclamo(ctxb, perfil.NuevoReclamo{Categoria: "bache", Descripcion: "Pozo grande", Direccion: "San Martín 300",
		Vecino: perfil.Vecino{Nombre: "Ana Pérez", DNI: "30123456", Email: "ana@example.com", AceptaAvisos: true}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CambiarEstadoReclamo(ctxb, rec.Numero, ReclamoAsignado, "Obras públicas", "Va la cuadrilla el jueves"); err != nil {
		t.Fatal(err)
	}
	if k, err := s.ProcesarAvisos(ctxb, n, 0); err != nil || k == 0 {
		t.Fatalf("entrega: %d %v", k, err)
	}
	srv.mu.Lock()
	msg, auth, rcpt := srv.mensajes[len(srv.mensajes)-1], srv.auth, srv.destinos
	srv.mu.Unlock()
	if len(auth) == 0 || !strings.Contains(rcpt[len(rcpt)-1], "<ana@example.com>") {
		t.Fatalf("sin autenticación o destino equivocado: %v %v", auth, rcpt)
	}
	cab, cuerpo, _ := strings.Cut(msg, "\r\n\r\n")
	var asunto, baja string
	for _, l := range strings.Split(cab, "\r\n") {
		k, v, _ := strings.Cut(l, ": ")
		switch k {
		case "Subject":
			asunto, _ = new(mime.WordDecoder).DecodeHeader(v)
		case "List-Unsubscribe":
			baja = strings.Trim(v, "<>")
		}
	}
	plano, _ := io.ReadAll(quotedprintable.NewReader(strings.NewReader(cuerpo)))
	texto := string(plano)
	if asunto == "" || !strings.Contains(texto, rec.Numero) || !strings.Contains(texto, "no respondas") || !strings.Contains(texto, baja) {
		t.Fatalf("mensaje: asunto %q\n%s", asunto, texto)
	}
	if strings.Contains(texto, "30123456") || strings.Contains(texto, rec.ClaveSeguimiento) {
		t.Fatal("el aviso no puede llevar DNI ni clave de seguimiento")
	}
	if strings.Contains(baja, "ana") {
		t.Fatal("el enlace de baja no tiene que llevar el email")
	}

	// El enlace: el GET solo pregunta (los lectores de correo abren
	// enlaces); el POST da la baja. Una firma cambiada no sirve.
	u, _ := url.Parse(baja)
	if codigo, b := web.pagina(u.RequestURI()); codigo != 200 || !strings.Contains(b, "<form") {
		t.Fatalf("GET baja: %d", codigo)
	}
	if baja, _ := s.DadoDeBaja(ctxb, "ana@example.com"); baja {
		t.Fatal("el GET no tiene que dar de baja")
	}
	q := u.Query()
	malo := url.Values{"d": {q.Get("d")}, "f": {strings.Repeat("0", 32)}}
	if r := web.formulario("/avisos/baja", malo, nil); r.StatusCode != http.StatusBadRequest {
		t.Fatalf("firma falsa: %d", r.StatusCode)
	}
	// Un clic desde el cliente de correo (POST a la misma URL, otro sitio).
	if r := web.formulario(u.RequestURI(), url.Values{"List-Unsubscribe": {"One-Click"}}, map[string]string{"Sec-Fetch-Site": "cross-site"}); r.StatusCode != 200 {
		t.Fatalf("baja: %d %s", r.StatusCode, web.ultimo)
	}
	if baja, _ := s.DadoDeBaja(ctxb, "ANA@example.com "); !baja {
		t.Fatal("no quedó la baja")
	}
	antes, _ := s.AvisosDe(ctxb, rec.Numero)
	if _, err := s.CambiarEstadoReclamo(ctxb, rec.Numero, ReclamoEnCurso, "Obras públicas", "Trabajando"); err != nil {
		t.Fatal(err)
	}
	if despues, _ := s.AvisosDe(ctxb, rec.Numero); len(despues) != len(antes) {
		t.Fatal("se encoló un aviso para quien se dio de baja")
	}
}

func TestNotificadorSMTP_ExigeCifradoYSeDaPorVencidoSinReintentar(t *testing.T) {
	s := nuevaPrueba(t)
	srv := nuevoSMTPFalso(t, false) // no ofrece STARTTLS
	n, err := NuevoNotificadorSMTP(s, ConfigSMTP{Host: "127.0.0.1", Puerto: srv.puerto(), Remitente: "avisos@municipio.gob.ar"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	rec, _ := s.CrearReclamo(ctxb, perfil.NuevoReclamo{Categoria: "bache", Descripcion: "Pozo", Direccion: "San Martín 300",
		Vecino: perfil.Vecino{Nombre: "Ana", DNI: "30123456", Email: "ana@example.com", AceptaAvisos: true}})
	s.CambiarEstadoReclamo(ctxb, rec.Numero, ReclamoAsignado, "Obras públicas", "")
	if k, err := s.ProcesarAvisos(ctxb, n, 0); err != nil || k != 0 {
		t.Fatalf("sin STARTTLS no tiene que mandar: %d %v", k, err)
	}
	l, _ := s.AvisosDe(ctxb, rec.Numero)
	if len(l) == 0 || l[0].Intentos != maxIntentosAviso || !strings.Contains(l[0].Error, "STARTTLS") {
		t.Fatalf("error permanente: %+v", l)
	}
	if _, _, err := ConfigSMTPDesdeEntorno(func(k string) string {
		return map[string]string{EnvSMTPHost: "smtp.x", EnvSMTPRemitente: "no es un email"}[k]
	}); err == nil {
		t.Fatal("remitente inválido aceptado")
	}
}

func itoaPrueba(n int) string { return textoID(int64(n)) }
