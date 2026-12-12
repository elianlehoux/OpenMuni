package plataforma

import (
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
)

// En las pruebas el hash de contraseñas usa pocas iteraciones: la fuerza
// del hash se prueba aparte y así la suite sigue siendo rápida.
func init() { iteracionesClave = 1_000 }

const claveDePrueba = "una clave larga de prueba"

// usuarioDePrueba da de alta una persona con esos roles y la clave de prueba.
func usuarioDePrueba(t *testing.T, s *Store, email string, cuadrilla string, roles ...RolArea) Usuario {
	t.Helper()
	u, err := s.CrearUsuario(ctxb, ActorSistemaInterno("pruebas"), NuevoUsuario{Email: email, Nombre: strings.Split(email, "@")[0],
		Clave: claveDePrueba, Roles: roles, Cuadrilla: cuadrilla})
	if err != nil {
		t.Fatalf("alta de %s: %v", email, err)
	}
	return u
}

// actorDePrueba ingresa con la clave de prueba y devuelve el actor de la sesión.
func actorDePrueba(t *testing.T, s *Store, email string) Actor {
	t.Helper()
	tok, _, err := s.Ingresar(ctxb, email, claveDePrueba, "127.0.0.1")
	if err != nil {
		t.Fatalf("ingreso de %s: %v", email, err)
	}
	a, err := s.ResolverSesion(ctxb, tok, SesionPanel)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

// ingresarPanel inicia sesión en el panel con el cliente (queda la cookie).
func (c *clienteHTTP) ingresarPanel(email, clave string) *http.Response {
	c.t.Helper()
	return c.formulario("/panel/sesion", url.Values{"email": {email}, "clave": {clave}}, nil)
}

// formulario manda un POST de formulario y devuelve la respuesta (con el
// cuerpo leído en c.ultimo).
func (c *clienteHTTP) formulario(ruta string, v url.Values, cab map[string]string) *http.Response {
	c.t.Helper()
	req, _ := http.NewRequest("POST", c.srv.URL+ruta, strings.NewReader(v.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	for k, x := range cab {
		req.Header.Set(k, x)
	}
	r, err := c.c.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	b, _ := io.ReadAll(r.Body)
	r.Body.Close()
	c.ultimo = string(b)
	return r
}

// pagina pide una página HTML y devuelve código y cuerpo.
func (c *clienteHTTP) pagina(ruta string) (int, string) {
	c.t.Helper()
	r, err := c.c.Get(c.srv.URL + ruta)
	if err != nil {
		c.t.Fatal(err)
	}
	b, _ := io.ReadAll(r.Body)
	r.Body.Close()
	return r.StatusCode, string(b)
}

var reCSRF = regexp.MustCompile(`name="csrf" value="([0-9a-f]+)"`)

// csrf lee el token anti-CSRF de una página del panel.
func (c *clienteHTTP) csrf(ruta string) string {
	c.t.Helper()
	_, b := c.pagina(ruta)
	m := reCSRF.FindStringSubmatch(b)
	if m == nil {
		c.t.Fatalf("%s no tiene token CSRF", ruta)
	}
	return m[1]
}
