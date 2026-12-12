package open311

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"openmuni/internal/dominio"
)

// fuenteFalsa guarda los pedidos en memoria, como haría la plataforma.
type fuenteFalsa struct {
	altas   []Alta
	pedidos []Pedido
	filtros []Filtro
}

func (f *fuenteFalsa) Jurisdiccion() string { return "300084" }

func (f *fuenteFalsa) Servicios(context.Context) ([]Servicio, error) {
	return []Servicio{{Codigo: "luminaria", Nombre: "Luminaria apagada", Descripcion: "Lámparas apagadas o intermitentes",
		Metadata: true, Tipo: TipoRealtime, Palabras: "luz, lampara", Grupo: "Servicios Públicos"}}, nil
}

func (f *fuenteFalsa) Definicion(_ context.Context, c string) (DefinicionServicio, error) {
	if c != "luminaria" {
		return DefinicionServicio{}, dominio.ErrNoEncontrado
	}
	return DefinicionServicio{Codigo: c, Atributos: []Atributo{{Variable: true, Codigo: "acepta_avisos", TipoDato: DatoSingleValue,
		Orden: 1, Descripcion: "¿Quiere avisos?", Valores: []Valor{{"si", "Sí"}, {"no", "No"}}}}}, nil
}

func (f *fuenteFalsa) Crear(_ context.Context, a Alta) (RespuestaAlta, error) {
	if a.Codigo != "luminaria" {
		return RespuestaAlta{}, dominio.ErrRegla("categoria_inexistente", "categoria", "la categoría no existe", "Usá services.json.")
	}
	f.altas = append(f.altas, a)
	return RespuestaAlta{ID: "REC-AAAA-BBBB", Token: "T0KEN0000001", Aviso: "Se atiende en 5 días hábiles", ClaveSeguimiento: "CLAVE"}, nil
}

func (f *fuenteFalsa) Buscar(_ context.Context, fl Filtro) ([]Pedido, error) {
	f.filtros = append(f.filtros, fl)
	var out []Pedido
	for _, p := range f.pedidos {
		if len(fl.IDs) > 0 && !slices.Contains(fl.IDs, p.ID) {
			continue
		}
		out = append(out, p)
	}
	return out, nil
}

func (f *fuenteFalsa) Token(_ context.Context, t string) (RespuestaToken, error) {
	if t != "T0KEN0000001" {
		return RespuestaToken{}, dominio.ErrNoEncontrado
	}
	return RespuestaToken{ID: "REC-AAAA-BBBB", Token: t}, nil
}

func lat(v float64) *float64 { return &v }

func servidorPrueba(t *testing.T) (*fuenteFalsa, *httptest.Server) {
	f := &fuenteFalsa{pedidos: []Pedido{{ID: "REC-AAAA-BBBB", Estado: Abierto, NombreServ: "Luminaria apagada", Codigo: "luminaria",
		Descripcion: "lo dijo Juan Pérez, DNI 30123456", MediaURL: "https://fotos.example/x.jpg",
		Pedido: "2026-12-01T10:00:00-03:00", Direccion: "San Martín al 200", Lat: lat(-32.06), Long: lat(-60.45)}}}
	ahora := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	srv := httptest.NewServer(Handler(f, Opciones{Integraciones: []Integracion{{"app-reclamos", "clave-de-prueba-larga"}},
		Ahora: func() time.Time { return ahora }, Contacto: "gobierno.abierto@muni.example"}))
	t.Cleanup(srv.Close)
	return f, srv
}

func obtener(t *testing.T, u string) (int, string, string) {
	t.Helper()
	res, err := http.Get(u)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return res.StatusCode, res.Header.Get("Content-Type"), string(b)
}

func TestDiscoveryYServicios(t *testing.T) {
	_, srv := servidorPrueba(t)
	cod, _, cuerpo := obtener(t, srv.URL+"/open311/v2/discovery.json")
	var d Discovery
	if err := json.Unmarshal([]byte(cuerpo), &d); err != nil || cod != 200 {
		t.Fatalf("discovery: %d %s", cod, cuerpo)
	}
	if len(d.Endpoints) != 1 || d.Endpoints[0].Especificacion != Especificacion || d.Endpoints[0].URL != srv.URL+"/open311/v2" ||
		!slices.Contains(d.Endpoints[0].Formatos, "text/xml") {
		t.Errorf("discovery: %+v", d)
	}
	// Mismas claves que el ejemplo de la especificación.
	cod, _, cuerpo = obtener(t, srv.URL+"/open311/v2/services.json?jurisdiction_id=300084")
	var crudo []map[string]any
	if err := json.Unmarshal([]byte(cuerpo), &crudo); err != nil || cod != 200 || len(crudo) != 1 {
		t.Fatalf("services: %d %s", cod, cuerpo)
	}
	for _, k := range []string{"service_code", "service_name", "description", "metadata", "type", "keywords", "group"} {
		if _, ok := crudo[0][k]; !ok {
			t.Errorf("services.json sin %s: %v", k, crudo[0])
		}
	}
	cod, ct, cuerpo := obtener(t, srv.URL+"/open311/v2/services.xml")
	var x struct {
		XMLName  xml.Name `xml:"services"`
		Servicio []struct {
			Codigo   string `xml:"service_code"`
			Metadata bool   `xml:"metadata"`
		} `xml:"service"`
	}
	if err := xml.Unmarshal([]byte(cuerpo), &x); err != nil || cod != 200 || !strings.HasPrefix(ct, "text/xml") ||
		len(x.Servicio) != 1 || x.Servicio[0].Codigo != "luminaria" || !x.Servicio[0].Metadata {
		t.Errorf("services.xml: %d %q %s (%v)", cod, ct, cuerpo, err)
	}
	cod, _, cuerpo = obtener(t, srv.URL+"/open311/v2/services.json?jurisdiction_id=otra")
	if cod != 404 || !strings.Contains(cuerpo, `"code":404`) {
		t.Errorf("jurisdicción ajena: %d %s", cod, cuerpo)
	}
}

func TestDefinicionDeServicio(t *testing.T) {
	_, srv := servidorPrueba(t)
	cod, _, cuerpo := obtener(t, srv.URL+"/open311/v2/services/luminaria.json")
	var crudo map[string]any
	if err := json.Unmarshal([]byte(cuerpo), &crudo); err != nil || cod != 200 {
		t.Fatalf("%d %s", cod, cuerpo)
	}
	at := crudo["attributes"].([]any)[0].(map[string]any)
	for _, k := range []string{"variable", "code", "datatype", "required", "datatype_description", "order", "description", "values"} {
		if _, ok := at[k]; !ok {
			t.Errorf("atributo sin %s: %v", k, at)
		}
	}
	cod, _, cuerpo = obtener(t, srv.URL+"/open311/v2/services/luminaria.xml")
	if cod != 200 || !strings.Contains(cuerpo, "<service_definition><service_code>luminaria</service_code><attributes><attribute>") ||
		!strings.Contains(cuerpo, "<values><value><key>si</key>") {
		t.Errorf("xml: %s", cuerpo)
	}
	if cod, _, _ := obtener(t, srv.URL+"/open311/v2/services/nada.json"); cod != 404 {
		t.Errorf("servicio inexistente: %d", cod)
	}
	if cod, _, _ := obtener(t, srv.URL+"/open311/v2/services/luminaria.csv"); cod != 404 {
		t.Errorf("formato inválido: %d", cod)
	}
}

// El POST del ejemplo de la especificación, adaptado: formulario con
// attribute[...] repetido, lat/long y datos de contacto.
func TestAltaComoEnLaEspecificacion(t *testing.T) {
	f, srv := servidorPrueba(t)
	form := "jurisdiction_id=300084&service_code=luminaria&lat=-32.0601&long=-60.4512&address_string=San+Mart%C3%ADn+250" +
		"&email=vecina%40correo.example&device_id=tt222111&account_id=123456&first_name=Ana&last_name=Paz&phone=3434123456" +
		"&description=La+luminaria+de+la+esquina+est%C3%A1+apagada&media_url=https%3A%2F%2Ffotos.example%2F1.jpg" +
		"&attribute[acepta_avisos]=si&attribute[WHISHETN][]=123&attribute[WHISHETN][]=124"
	enviar := func(cuerpo string, tipo string) (int, string) {
		req, _ := http.NewRequest("POST", srv.URL+"/open311/v2/requests.json", strings.NewReader(cuerpo))
		req.Header.Set("Content-Type", tipo)
		req.Header.Set("Idempotency-Key", "pedido-1")
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(b)
	}
	if cod, cuerpo := enviar(form, "application/x-www-form-urlencoded"); cod != 403 || !strings.Contains(cuerpo, "api_key") {
		t.Errorf("sin api_key: %d %s", cod, cuerpo)
	}
	if cod, _ := enviar(form+"&api_key=otra", "application/x-www-form-urlencoded"); cod != 403 {
		t.Errorf("api_key inválida: %d", cod)
	}
	cod, cuerpo := enviar(form+"&api_key=clave-de-prueba-larga", "application/x-www-form-urlencoded")
	var r []RespuestaAlta
	if err := json.Unmarshal([]byte(cuerpo), &r); err != nil || cod != 201 || len(r) != 1 || r[0].ID != "REC-AAAA-BBBB" ||
		r[0].Token == "" || r[0].Cuenta != "123456" {
		t.Fatalf("alta: %d %s", cod, cuerpo)
	}
	a := f.altas[0]
	if a.Integracion != "app-reclamos" || a.ClaveIdempotencia != "pedido-1" || *a.Lat != -32.0601 || a.Direccion != "San Martín 250" ||
		a.Nombre != "Ana" || a.Apellido != "Paz" || !slices.Equal(a.Atributos["WHISHETN"], []string{"123", "124"}) ||
		!slices.Equal(a.Atributos["acepta_avisos"], []string{"si"}) {
		t.Errorf("alta leída: %+v", a)
	}
	for _, c := range []struct{ cuerpo, tipo, contiene string }{
		{"api_key=clave-de-prueba-larga&service_code=luminaria", "application/x-www-form-urlencoded", "ubicación"},
		{"api_key=clave-de-prueba-larga&service_code=luminaria&lat=-32", "application/x-www-form-urlencoded", "lat y long"},
		{"api_key=clave-de-prueba-larga&address_string=x", "application/x-www-form-urlencoded", "service_code es obligatorio"},
		{"api_key=clave-de-prueba-larga&service_code=bache&address_string=x", "application/x-www-form-urlencoded", "service_code: la categoría no existe"},
		{`{"service_code":"luminaria"}`, "application/json", "x-www-form-urlencoded"},
	} {
		cod, cuerpo := enviar(c.cuerpo, c.tipo)
		var es []Error
		if err := json.Unmarshal([]byte(cuerpo), &es); err != nil || cod != 400 || len(es) != 1 || es[0].Codigo != 400 ||
			!strings.Contains(es[0].Descripcion, c.contiene) {
			t.Errorf("%s: %d %s", c.cuerpo, cod, cuerpo)
		}
	}
}

func TestConsultasSinDatosPersonales(t *testing.T) {
	f, srv := servidorPrueba(t)
	for _, ruta := range []string{"/open311/v2/requests.json", "/open311/v2/requests/REC-AAAA-BBBB.json",
		"/open311/v2/requests.json?service_request_id=REC-AAAA-BBBB,REC-CCCC-DDDD", "/open311/v2/requests.xml"} {
		cod, _, cuerpo := obtener(t, srv.URL+ruta)
		if cod != 200 || !strings.Contains(cuerpo, "REC-AAAA-BBBB") {
			t.Errorf("%s: %d %s", ruta, cod, cuerpo)
		}
		for _, p := range []string{"Juan", "30123456", "fotos.example", "description", "media_url"} {
			if strings.Contains(cuerpo, p) {
				t.Errorf("%s publica %q: %s", ruta, p, cuerpo)
			}
		}
	}
	// Sin fechas: los últimos 90 días hasta ahora.
	fl := f.filtros[0]
	if fl.Hasta != "2026-12-12T12:00:00Z" || fl.Desde != "2026-09-13T12:00:00Z" || fl.Limite != 1000 {
		t.Errorf("ventana por defecto: %+v", fl)
	}
	q := url.Values{"service_code": {"luminaria,bache"}, "status": {"open"}, "start_date": {"2026-11-01"}, "end_date": {"2026-11-30T23:59:59Z"}}
	if cod, _, cuerpo := obtener(t, srv.URL+"/open311/v2/requests.json?"+q.Encode()); cod != 200 {
		t.Fatalf("filtros: %d %s", cod, cuerpo)
	}
	fl = f.filtros[len(f.filtros)-1]
	if !slices.Equal(fl.Codigos, []string{"luminaria", "bache"}) || fl.Estado != "open" || fl.Desde != "2026-11-01T00:00:00Z" {
		t.Errorf("filtros: %+v", fl)
	}
	for _, q := range []string{"status=pendiente", "start_date=ayer", "start_date=2026-01-01&end_date=2026-12-01",
		"start_date=2026-12-01&end_date=2026-11-01", "service_request_id=a%27b"} {
		if cod, _, _ := obtener(t, srv.URL+"/open311/v2/requests.json?"+q); cod != 400 {
			t.Errorf("%s: %d, quería 400", q, cod)
		}
	}
	if cod, _, cuerpo := obtener(t, srv.URL+"/open311/v2/requests/REC-ZZZZ-ZZZZ.xml"); cod != 404 ||
		!strings.Contains(cuerpo, "<errors><error><code>404</code>") {
		t.Errorf("inexistente: %d %s", cod, cuerpo)
	}
	cod, _, cuerpo := obtener(t, srv.URL+"/open311/v2/tokens/T0KEN0000001.json")
	if cod != 200 || !strings.Contains(cuerpo, `"service_request_id":"REC-AAAA-BBBB"`) {
		t.Errorf("token: %d %s", cod, cuerpo)
	}
}

func TestEstado(t *testing.T) {
	for e, want := range map[string]string{"recibido": "open", "asignado": "open", "en_curso": "open", "resuelto": "closed", "rechazado": "closed"} {
		if Estado(e) != want {
			t.Errorf("Estado(%s) = %s", e, Estado(e))
		}
	}
}

// El cliente entiende las respuestas de la especificación (con los ceros a
// la izquierda corregidos, que no son JSON válido), con números
// donde OpenMuni pone textos y null en los campos vacíos.
func TestClienteConEjemplosDeLaEspecificacion(t *testing.T) {
	var recibido url.Values
	m := http.NewServeMux()
	m.HandleFunc("GET /v2/services.json", func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `[{"service_code":"001","service_name":"Cans left out 24x7","description":"Garbage or recycling cans that have been left out for more than 24 hours after collection. Violators will be cited.","metadata":true,"type":"realtime","keywords":"lorem, ipsum, dolor","group":"sanitation"},{"service_code":2,"metadata":"true","type":"realtime","keywords":"lorem, ipsum, dolor","group":"street","service_name":"Construction plate shifted","description":"Metal construction plate covering the street or sidewalk has been moved."}]`)
	})
	m.HandleFunc("GET /v2/requests/638344.json", func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `[{"service_request_id":638344,"status":"closed","status_notes":"Duplicate request.","service_name":"Sidewalk and Curb Issues","service_code":6,"description":null,"agency_responsible":null,"service_notice":null,"requested_datetime":"2010-04-14T06:37:38-08:00","updated_datetime":"2010-04-14T06:37:38-08:00","expected_datetime":"2010-04-15T06:37:38-08:00","address":"8TH AVE and JUDAH ST","address_id":545483,"zipcode":94122,"lat":37.762221815,"long":-122.4651145,"media_url":"http://city.gov.s3.amazonaws.com/requests/media/638344.jpg "}]`)
	})
	m.HandleFunc("POST /v2/requests.json", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		recibido = r.PostForm
		_, _ = io.WriteString(w, `[{"service_request_id":293944,"service_notice":"The City will inspect and require the responsible party to correct within 24 hours and/or issue a Correction Notice or Notice of Violation of the Public Works Code","account_id":null}]`)
	})
	m.HandleFunc("GET /v2/requests/999.json", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(404)
		_, _ = io.WriteString(w, `[{"code":404,"description":"not found"}]`)
	})
	srv := httptest.NewServer(m)
	defer srv.Close()
	c := &Cliente{Base: srv.URL + "/v2", APIKey: "xyz", Jurisdiccion: "city.gov", HTTP: srv.Client()}
	ctx := context.Background()
	ss, err := c.Servicios(ctx)
	if err != nil || len(ss) != 2 || ss[0].Codigo != "001" || ss[1].Codigo != "2" || !ss[1].Metadata || ss[1].Grupo != "street" {
		t.Fatalf("servicios: %+v %v", ss, err)
	}
	p, err := c.Pedido(ctx, "638344")
	if err != nil || p.ID != "638344" || p.Estado != Cerrado || p.CodPostal != "94122" || *p.Lat != 37.762221815 || p.Descripcion != "" {
		t.Fatalf("pedido: %+v %v", p, err)
	}
	r, err := c.Crear(ctx, Alta{Codigo: "001", Direccion: "1234 5th street", Descripcion: "A large sinkhole",
		Atributos: map[string][]string{"WHISHETN": {"123", "124"}}}, "clave-1")
	if err != nil || r.ID != "293944" {
		t.Fatalf("crear: %+v %v", r, err)
	}
	if recibido.Get("api_key") != "xyz" || recibido.Get("jurisdiction_id") != "" || !slices.Equal(recibido["attribute[WHISHETN]"], []string{"123", "124"}) {
		t.Errorf("formulario enviado: %v", recibido)
	}
	if _, err := c.Pedido(ctx, "999"); !dominio.Como(err).Is(dominio.ErrNoEncontrado) {
		t.Errorf("404: %v", err)
	}
	if _, err := c.Pedido(ctx, "../x"); err == nil {
		t.Error("un id con / tenía que rechazarse sin pedir nada")
	}
}

func TestLeerIntegraciones(t *testing.T) {
	l, err := LeerIntegraciones(" app-barrial:clave-larga-de-la-app-123 , otra:otra-clave-bien-larga-0000 ,")
	if err != nil || len(l) != 2 || l[0].Nombre != "app-barrial" || l[1].Clave != "otra-clave-bien-larga-0000" {
		t.Fatalf("%+v %v", l, err)
	}
	for _, mal := range []string{"sin-clave", "a:corta", "App:clave-larga-de-la-app-123", "a:clave-larga-de-la-app-123,a:clave-larga-de-la-app-456",
		"a:clave-larga-de-la-app-123,b:clave-larga-de-la-app-123"} {
		if _, err := LeerIntegraciones(mal); err == nil {
			t.Errorf("%q tenía que fallar", mal)
		}
	}
	if l, err := LeerIntegraciones(""); err != nil || len(l) != 0 {
		t.Errorf("vacía: %v %v", l, err)
	}
}
