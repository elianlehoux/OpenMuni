package plataforma

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"
)

type clienteHTTP struct {
	t      *testing.T
	srv    *httptest.Server
	c      *http.Client
	ultimo string // cuerpo de la última respuesta a un formulario
}

func nuevoClienteHTTP(t *testing.T, h http.Handler) *clienteHTTP {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	jar, _ := cookiejar.New(nil)
	c := &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return &clienteHTTP{t: t, srv: srv, c: c}
}

// pedir hace un pedido y decodifica el JSON de la respuesta en out.
func (c *clienteHTTP) pedir(metodo, ruta, cuerpo string, cab map[string]string, out any) *http.Response {
	c.t.Helper()
	var r io.Reader
	if cuerpo != "" {
		r = strings.NewReader(cuerpo)
	}
	req, _ := http.NewRequest(metodo, c.srv.URL+ruta, r)
	if cuerpo != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range cab {
		req.Header.Set(k, v)
	}
	res, err := c.c.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	b, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if out != nil {
		if err := json.Unmarshal(b, out); err != nil {
			c.t.Fatalf("%s %s → %d, no es JSON: %s", metodo, ruta, res.StatusCode, b)
		}
	}
	return res
}

const reclamoJSON = `{"categoria":"bache","descripcion":"Pozo profundo","direccion":"San Martín 300","vecino":{"nombre":"Ana Pérez","dni":"30.123.456"}}`

func TestAPI_ReclamoPublicoYTitular(t *testing.T) {
	s := nuevaPrueba(t)
	c := nuevoClienteHTTP(t, API(s, "k"))
	var r struct {
		Numero, Estado, Direccion string
		Clave                     string `json:"clave_seguimiento"`
	}
	if res := c.pedir("POST", "/api/v1/reclamos", reclamoJSON, nil, &r); res.StatusCode != 201 || r.Clave == "" {
		t.Fatalf("crear: %d %+v", res.StatusCode, r)
	}
	var pub map[string]any
	c.pedir("GET", "/api/v1/reclamos/"+r.Numero, "", nil, &pub)
	if pub["estado"] != "recibido" || pub["direccion"] != nil || pub["descripcion"] != nil {
		t.Fatalf("vista pública: %v", pub)
	}
	var tit map[string]any
	c.pedir("GET", "/api/v1/reclamos/"+r.Numero, "", map[string]string{"X-Clave-Seguimiento": r.Clave}, &tit)
	if tit["direccion"] != "San Martín 300" {
		t.Fatalf("vista del titular: %v", tit)
	}
	var e cuerpoError
	if res := c.pedir("GET", "/api/v1/reclamos/"+r.Numero, "", map[string]string{"X-DNI": "99999999"}, &e); res.StatusCode != 404 || e.QueHacer == "" {
		t.Fatalf("otro DNI: %d %+v", res.StatusCode, e)
	}
	if res := c.pedir("GET", "/api/v1/reclamos/"+r.Numero, "", map[string]string{"X-Clave-Seguimiento": "no"}, &e); res.StatusCode != 400 || e.Campo != "clave_seguimiento" {
		t.Fatalf("clave mal formada: %d %+v", res.StatusCode, e)
	}
}

func TestAPI_ErroresConFormato(t *testing.T) {
	s := nuevaPrueba(t)
	c := nuevoClienteHTTP(t, API(s, "k"))
	casos := []struct {
		cuerpo string
		estado int
		codigo string
		campo  string
	}{
		{`{"categoria":"bache","descripcion":"x","direccion":"y","vecino":{"nombre":"A","dni":"123"}}`, 400, "dni_invalido", "vecino.dni"},
		{`{"categoria":"ovnis","descripcion":"x","direccion":"y"}`, 422, "categoria_inexistente", "categoria"},
		{`{"categoria":"bache","descripcion":"x","direccion":"y","lat":0,"lon":0}`, 400, "coordenadas_invalidas", "lat"},
		{`{"categoria":"bache","descripcion":"x","direccion":"y","vecino":{"email":"a@b"}}`, 400, "email_invalido", "vecino.email"},
		{`{"categoria":"bache","descripcion":"","direccion":"y"}`, 400, "dato_faltante", "descripcion"},
		{`{"categoria":1}`, 400, "tipo_invalido", "categoria"},
		{`{"categoria":"bache"} {}`, 400, "json_invalido", ""},
	}
	for _, k := range casos {
		var e cuerpoError
		res := c.pedir("POST", "/api/v1/reclamos", k.cuerpo, nil, &e)
		if res.StatusCode != k.estado || e.Codigo != k.codigo || e.Campo != k.campo || e.Error == "" || e.QueHacer == "" {
			t.Errorf("%s → %d %+v", k.cuerpo, res.StatusCode, e)
		}
	}
	var e cuerpoError
	if res := c.pedir("POST", "/api/v1/reclamos", reclamoJSON, map[string]string{"Content-Type": "text/plain"}, &e); res.StatusCode != 415 {
		t.Errorf("sin JSON: %d", res.StatusCode)
	}
	grande := `{"categoria":"bache","descripcion":"` + strings.Repeat("a", 100_000) + `","direccion":"y"}`
	if res := c.pedir("POST", "/api/v1/reclamos", grande, nil, &e); res.StatusCode != 413 {
		t.Errorf("cuerpo grande: %d", res.StatusCode)
	}
	if res := c.pedir("GET", "/api/v1/turnos/servicios/licencias/cupos?desde=2026-12-20&hasta=2026-12-10", "", nil, &e); res.StatusCode != 400 || e.Codigo != "rango_invertido" {
		t.Errorf("rango invertido: %d %+v", res.StatusCode, e)
	}
	if res := c.pedir("GET", "/api/v1/tramites/no-existe", "", nil, &e); res.StatusCode != 404 {
		t.Errorf("trámite inexistente: %d", res.StatusCode)
	}
	if res := c.pedir("GET", "/api/v1/nada", "", nil, &e); res.StatusCode != 404 || e.Codigo != "ruta_inexistente" {
		t.Errorf("ruta inexistente: %d %+v", res.StatusCode, e)
	}
}

func TestAPI_IdempotenciaTurnosYExpedientes(t *testing.T) {
	s := nuevaPrueba(t)
	c := nuevoClienteHTTP(t, API(s, "k"))
	var a, b struct{ Numero string }
	idem := map[string]string{"Idempotency-Key": "abc-123"}
	c.pedir("POST", "/api/v1/reclamos", reclamoJSON, idem, &a)
	c.pedir("POST", "/api/v1/reclamos", reclamoJSON, idem, &b)
	if a.Numero == "" || a.Numero != b.Numero || contarFilas(t, s, "reclamos") != 1 {
		t.Fatalf("Idempotency-Key no evitó el duplicado: %s %s", a.Numero, b.Numero)
	}

	var tu struct {
		Codigo string
		Clave  string `json:"clave_seguimiento"`
	}
	res := c.pedir("POST", "/api/v1/turnos", `{"servicio_id":"licencias","inicio":"2026-12-15T08:00","vecino":{"nombre":"Ana","dni":"30123456"}}`, nil, &tu)
	if res.StatusCode != 201 || tu.Clave == "" {
		t.Fatalf("turno: %d %+v", res.StatusCode, tu)
	}
	var e cuerpoError
	if res := c.pedir("POST", "/api/v1/turnos", `{"servicio_id":"licencias","inicio":"2026-12-24T08:00","vecino":{"nombre":"Bea","dni":"31123456"}}`, nil, &e); res.StatusCode != 422 || e.Codigo != "dia_no_habil" {
		t.Fatalf("turno en asueto: %d %+v", res.StatusCode, e)
	}
	var visto struct{ Estado string }
	if res := c.pedir("GET", "/api/v1/turnos/"+tu.Codigo, "", map[string]string{"X-DNI": "30.123.456"}, &visto); res.StatusCode != 200 || visto.Estado != "reservado" {
		t.Fatalf("consultar turno: %d %+v", res.StatusCode, visto)
	}
	if res := c.pedir("DELETE", "/api/v1/turnos/"+tu.Codigo, "", map[string]string{"X-Clave-Seguimiento": tu.Clave}, &visto); res.StatusCode != 200 || visto.Estado != "cancelado" {
		t.Fatalf("cancelar turno: %d %+v", res.StatusCode, visto)
	}
	if res := c.pedir("DELETE", "/api/v1/turnos/"+tu.Codigo, "", map[string]string{"X-Clave-Seguimiento": tu.Clave}, &e); res.StatusCode != 409 {
		t.Fatalf("cancelar dos veces: %d", res.StatusCode)
	}

	var ex struct {
		Numero string
		Clave  string `json:"clave_seguimiento"`
	}
	res = c.pedir("POST", "/api/v1/expedientes", `{"tramite_id":"poda","datos":{"domicilio":"Mitre 1"},"vecino":{"nombre":"Ana","dni":"30123456"}}`, nil, &ex)
	if res.StatusCode != 201 || ex.Clave == "" {
		t.Fatalf("expediente: %d %+v", res.StatusCode, ex)
	}
	if res := c.pedir("GET", "/api/v1/expedientes/"+ex.Numero, "", nil, &e); res.StatusCode != 404 {
		t.Fatalf("expediente sin credencial: %d", res.StatusCode)
	}
	if res := c.pedir("GET", "/api/v1/expedientes/"+ex.Numero, "", map[string]string{"X-Clave-Seguimiento": ex.Clave}, &visto); res.StatusCode != 200 {
		t.Fatalf("expediente con clave: %d", res.StatusCode)
	}
}

func TestAPI_CabecerasYLimitePorIP(t *testing.T) {
	s := nuevaPrueba(t)
	c := nuevoClienteHTTP(t, APICon(s, Config{ClaveGestion: "k", Tasa: 1, Rafaga: 3}))
	res := c.pedir("GET", "/api/v1/municipio", "", nil, nil)
	for k, v := range map[string]string{"X-Content-Type-Options": "nosniff", "X-Frame-Options": "DENY", "Cache-Control": "no-store", "Referrer-Policy": "no-referrer"} {
		if res.Header.Get(k) != v {
			t.Errorf("%s = %q", k, res.Header.Get(k))
		}
	}
	if !strings.Contains(res.Header.Get("Content-Security-Policy"), "frame-ancestors 'none'") {
		t.Error("falta la CSP")
	}
	c.pedir("GET", "/api/v1/municipio", "", nil, nil)
	c.pedir("GET", "/api/v1/municipio", "", nil, nil)
	var e cuerpoError
	res = c.pedir("GET", "/api/v1/municipio", "", nil, &e)
	if res.StatusCode != 429 || res.Header.Get("Retry-After") == "" || e.Codigo != "demasiados_pedidos" {
		t.Fatalf("sin límite por IP: %d %+v", res.StatusCode, e)
	}
	// /mcp comparte el límite; /salud no lo tiene.
	if res := c.pedir("POST", "/mcp", `{}`, nil, nil); res.StatusCode != 429 {
		t.Fatalf("/mcp sin límite: %d", res.StatusCode)
	}
	if res := c.pedir("GET", "/salud", "", nil, nil); res.StatusCode != 200 {
		t.Fatalf("/salud: %d", res.StatusCode)
	}
}

func TestLimitador_RecuperaFichasYAgrupaIPv6(t *testing.T) {
	l := nuevoLimitador(2, 1)
	ahora := art(2026, 12, 14, 6, 0)
	l.ahora = func() time.Time { return ahora }
	if ok, _ := l.permitir("a"); !ok {
		t.Fatal("primer pedido")
	}
	if ok, espera := l.permitir("a"); ok || espera <= 0 {
		t.Fatal("tendría que esperar")
	}
	if ok, _ := l.permitir("b"); !ok {
		t.Fatal("otra IP no comparte el cubo")
	}
	ahora = ahora.Add(600 * time.Millisecond) // 0,6 s: más de una ficha
	if ok, _ := l.permitir("a"); !ok {
		t.Fatal("no recuperó fichas")
	}
	r1 := httptest.NewRequest("GET", "/", nil)
	r1.RemoteAddr = "[2001:db8::1]:1234"
	r2 := httptest.NewRequest("GET", "/", nil)
	r2.RemoteAddr = "[2001:db8::ffff]:999"
	if ipCliente(r1, false) != ipCliente(r2, false) {
		t.Fatal("IPv6 de la misma /64 en cubos distintos")
	}
	r1.Header.Set("X-Forwarded-For", "1.1.1.1, 10.0.0.9")
	if ipCliente(r1, true) != "10.0.0.9" || ipCliente(r1, false) == "10.0.0.9" {
		t.Fatal("X-Forwarded-For mal interpretado")
	}
}

func TestGestion_APIConClave(t *testing.T) {
	s := nuevaPrueba(t)
	c := nuevoClienteHTTP(t, API(s, "secreta"))
	var e cuerpoError
	if res := c.pedir("GET", "/api/gestion/reclamos", "", nil, &e); res.StatusCode != 401 || e.QueHacer == "" {
		t.Fatalf("sin clave: %d", res.StatusCode)
	}
	if res := c.pedir("GET", "/api/gestion/reclamos?clave=secreta", "", nil, &e); res.StatusCode != 401 {
		t.Fatalf("la clave en la URL no tiene que servir: %d", res.StatusCode)
	}
	k := map[string]string{"X-Api-Key": "secreta"}
	var r struct{ Numero string }
	c.pedir("POST", "/api/v1/reclamos", reclamoJSON, nil, &r)

	var lista []ReclamoGestion
	if res := c.pedir("GET", "/api/gestion/reclamos?estado=recibido", "", k, &lista); res.StatusCode != 200 || len(lista) != 1 || lista[0].Vecino != "Ana Pérez" {
		t.Fatalf("listar: %d %+v", res.StatusCode, lista)
	}
	if res := c.pedir("POST", "/api/gestion/ordenes", `{"reclamo":"`+r.Numero+`","cuadrilla":"alumbrado-1"}`, k, &e); res.StatusCode != 422 {
		t.Fatalf("cuadrilla de otra área: %d %+v", res.StatusCode, e)
	}
	var o OrdenTrabajo
	if res := c.pedir("POST", "/api/gestion/ordenes", `{"reclamo":"`+r.Numero+`","cuadrilla":"obras-1"}`, k, &o); res.StatusCode != 201 {
		t.Fatalf("crear orden: %d", res.StatusCode)
	}
	ruta := "/api/gestion/ordenes/" + strconv.FormatInt(o.ID, 10)
	if res := c.pedir("POST", ruta+"/reasignar", `{"cuadrilla":"obras-1"}`, k, &e); res.StatusCode != 409 {
		t.Fatalf("reasignar a la misma: %d", res.StatusCode)
	}
	if res := c.pedir("POST", ruta+"/cerrar", `{"resultado":"realizada","notas":"Tapado"}`, k, &o); res.StatusCode != 200 || o.Resultado != "realizada" {
		t.Fatalf("cerrar: %d %+v", res.StatusCode, o)
	}
	if res := c.pedir("POST", ruta+"/cerrar", `{"resultado":"realizada"}`, k, &e); res.StatusCode != 409 || e.Codigo != "orden_cerrada" {
		t.Fatalf("cerrar dos veces: %d %+v", res.StatusCode, e)
	}
	if res := c.pedir("POST", "/api/gestion/ordenes/abc/cerrar", `{}`, k, &e); res.StatusCode != 400 {
		t.Fatalf("id no numérico: %d", res.StatusCode)
	}
	if res := c.pedir("POST", "/api/gestion/reclamos/"+r.Numero+"/estado", `{"estado":"rechazado"}`, k, &e); res.StatusCode != 409 && res.StatusCode != 400 {
		t.Fatalf("rechazar resuelto sin motivo: %d", res.StatusCode)
	}
	var tab Tablero
	if res := c.pedir("GET", "/api/gestion/tablero", "", k, &tab); res.StatusCode != 200 || tab.ReclamosPorEstado["resuelto"] != 1 {
		t.Fatalf("tablero: %d %+v", res.StatusCode, tab)
	}
}

func TestPanel_SesionPorFormulario(t *testing.T) {
	s := nuevaPrueba(t)
	usuarioDePrueba(t, s, "jefa@municipio.gob.ar", "", RolArea{Area: TodasLasAreas, Rol: RolAdministrador})
	c := nuevoClienteHTTP(t, API(s, "secreta"))
	res := c.pedir("GET", "/panel", "", nil, nil)
	if res.StatusCode != 401 {
		t.Fatalf("panel sin sesión: %d", res.StatusCode)
	}
	if res := c.pedir("GET", "/panel?clave=secreta", "", nil, nil); res.StatusCode != 401 {
		t.Fatalf("la clave en la URL no tiene que abrir el panel: %d", res.StatusCode)
	}
	if r := c.ingresarPanel("jefa@municipio.gob.ar", "mala clave de prueba"); r.StatusCode != 401 {
		t.Fatalf("clave equivocada: %d", r.StatusCode)
	}
	if r := c.ingresarPanel("", "secreta"); r.StatusCode != 401 {
		t.Fatalf("la clave de integración no abre el panel: %d", r.StatusCode)
	}
	if r := c.formulario("/panel/sesion", url.Values{"email": {"jefa@municipio.gob.ar"}, "clave": {claveDePrueba}},
		map[string]string{"Sec-Fetch-Site": "cross-site"}); r.StatusCode != 403 {
		t.Fatalf("ingreso desde otro sitio: %d", r.StatusCode)
	}
	r := c.ingresarPanel("jefa@municipio.gob.ar", claveDePrueba)
	if r.StatusCode != 303 {
		t.Fatalf("ingreso: %d", r.StatusCode)
	}
	var ck *http.Cookie
	for _, x := range r.Cookies() {
		if x.Name == cookieSesion {
			ck = x
		}
	}
	if ck == nil || !ck.HttpOnly || ck.SameSite != http.SameSiteStrictMode || strings.Contains(r.Header.Get("Location"), "clave") {
		t.Fatalf("cookie de sesión: %+v", ck)
	}
	if res := c.pedir("GET", "/panel/bandeja", "", nil, nil); res.StatusCode != 200 {
		t.Fatalf("panel con sesión: %d", res.StatusCode)
	}
	if res := c.pedir("GET", "/api/gestion/tablero", "", nil, nil); res.StatusCode != 200 {
		t.Fatalf("la sesión no sirve para la API de gestión: %d", res.StatusCode)
	}
	if r := c.formulario("/panel/salir", url.Values{}, nil); r.StatusCode != 403 {
		t.Fatalf("salir sin token CSRF: %d", r.StatusCode)
	}
	c.formulario("/panel/salir", url.Values{"csrf": {c.csrf("/panel/bandeja")}}, nil)
	if res := c.pedir("GET", "/panel", "", nil, nil); res.StatusCode != 401 {
		t.Fatalf("la sesión sigue abierta después de salir: %d", res.StatusCode)
	}
}

func TestPanel_IngresoConLimiteDeIntentos(t *testing.T) {
	s := nuevaPrueba(t)
	c := nuevoClienteHTTP(t, API(s, "secreta"))
	ultimo := 0
	for range 8 {
		req, _ := http.NewRequest("POST", c.srv.URL+"/panel/sesion", strings.NewReader("clave=x"))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r, _ := c.c.Do(req)
		r.Body.Close()
		ultimo = r.StatusCode
	}
	if ultimo != 429 {
		t.Fatalf("ocho intentos de ingreso seguidos: %d", ultimo)
	}
}
