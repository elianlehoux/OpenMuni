package plataforma

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"openmuni/internal/observabilidad"
	"openmuni/internal/open311"
	"openmuni/internal/perfil"
)

// datosPersonales no pueden aparecer en ninguna salida pública.
var datosPersonales = []string{"Ana", "Pérez", "30123456", "ana@example.com", "3434999888", "perro ladra", "Juan", "fotos.example"}

func sinDatosPersonales(t *testing.T, donde, cuerpo string) {
	t.Helper()
	for _, p := range datosPersonales {
		if strings.Contains(cuerpo, p) {
			t.Errorf("%s publica %q:\n%s", donde, p, cuerpo)
		}
	}
}

func servidorInterop(t *testing.T) (*Store, string, *observabilidad.Observador) {
	s := nuevaPrueba(t)
	s.FijarURLPublica("https://muni.example")
	o := observabilidad.Nuevo("plataforma", "prueba", slog.New(slog.NewTextHandler(io.Discard, nil)))
	h := APICon(s, Config{Interop: Interop{Open311: []open311.Integracion{{Nombre: "app-barrial", Clave: "clave-larga-de-la-app"}},
		Contacto: "datos@muni.example"}, Observador: o})
	c := nuevoClienteHTTP(t, h)
	return s, c.srv.URL, o
}

func traer(t *testing.T, u string) (int, string) {
	t.Helper()
	res, err := http.Get(u)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(b)
}

func altaOpen311(t *testing.T, base string, v url.Values, idem string) (int, string) {
	t.Helper()
	req, _ := http.NewRequest("POST", base+"/open311/v2/requests.json", strings.NewReader(v.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if idem != "" {
		req.Header.Set("Idempotency-Key", idem)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(b)
}

func TestInterop_Open311SobreReclamos(t *testing.T) {
	s, base, _ := servidorInterop(t)
	ctx := context.Background()

	cod, cuerpo := traer(t, base+"/open311/v2/discovery.json")
	if cod != 200 || !strings.Contains(cuerpo, `"url":"https://muni.example/open311/v2"`) || !strings.Contains(cuerpo, "datos@muni.example") {
		t.Errorf("discovery: %d %s", cod, cuerpo)
	}
	cod, cuerpo = traer(t, base+"/open311/v2/services.json?jurisdiction_id=libertador-san-martin")
	if cod != 200 || !strings.Contains(cuerpo, `"service_code":"bache"`) || strings.Contains(cuerpo, "luz-domiciliaria") {
		t.Errorf("services (sin categorías derivadas): %d %s", cod, cuerpo)
	}
	if cod, cuerpo := traer(t, base+"/open311/v2/services/luz-domiciliaria.json"); cod != 404 {
		t.Errorf("categoría derivada: %d %s", cod, cuerpo)
	}
	cod, cuerpo = traer(t, base+"/open311/v2/services/bache.xml")
	if cod != 200 || !strings.Contains(cuerpo, "<code>acepta_avisos</code>") {
		t.Errorf("definición: %d %s", cod, cuerpo)
	}

	alta := url.Values{"api_key": {"clave-larga-de-la-app"}, "service_code": {"bache"}, "address_string": {"Calle Principal 250"},
		"lat": {"-32.0712345"}, "long": {"-60.4598765"}, "description": {"Pozo enorme, lo dijo Juan de al lado"},
		"first_name": {"Ana"}, "last_name": {"Pérez"}, "email": {"ana@example.com"}, "phone": {"3434999888"},
		"media_url": {"https://fotos.example/pozo.jpg"}, "attribute[acepta_avisos]": {"si"}}
	if cod, _ := altaOpen311(t, base, url.Values{"service_code": {"bache"}, "address_string": {"x"}}, ""); cod != 403 {
		t.Errorf("sin api_key: %d", cod)
	}
	cod, cuerpo = altaOpen311(t, base, alta, "app-1")
	var r []open311.RespuestaAlta
	if err := json.Unmarshal([]byte(cuerpo), &r); err != nil || cod != 201 || len(r) != 1 || !strings.HasPrefix(r[0].ID, "REC-") ||
		r[0].Token == "" || r[0].ClaveSeguimiento == "" {
		t.Fatalf("alta: %d %s", cod, cuerpo)
	}
	// Reintento con la misma clave: mismo reclamo y mismo token.
	_, cuerpo2 := altaOpen311(t, base, alta, "app-1")
	var r2 []open311.RespuestaAlta
	_ = json.Unmarshal([]byte(cuerpo2), &r2)
	if len(r2) != 1 || r2[0].ID != r[0].ID || r2[0].Token != r[0].Token {
		t.Errorf("idempotencia: %s vs %s", cuerpo, cuerpo2)
	}
	// El reclamo quedó con las validaciones y los datos de siempre.
	rec, err := s.ConsultarReclamoTitular(ctx, r[0].ID, perfil.Credencial{Clave: r[0].ClaveSeguimiento})
	if err != nil || rec.Canal != CanalOpen311 || len(rec.Fotos) != 1 || rec.Descripcion == "" {
		t.Fatalf("reclamo: %+v %v", rec, err)
	}
	// Mismas validaciones de dominio: una foto que no es https se rechaza.
	mal := url.Values{"api_key": {"clave-larga-de-la-app"}, "service_code": {"bache"}, "address_string": {"Calle Principal 250"},
		"description": {"Pozo"}, "media_url": {"http://inseguro.example/x.jpg"}}
	if cod, cuerpo := altaOpen311(t, base, mal, ""); cod != 400 || !strings.Contains(cuerpo, `"code":400`) {
		t.Errorf("foto http: %d %s", cod, cuerpo)
	}
	mal = url.Values{"api_key": {"clave-larga-de-la-app"}, "service_code": {"luz-domiciliaria"}, "address_string": {"Calle Principal 250"}, "description": {"Sin luz"}}
	if cod, cuerpo := altaOpen311(t, base, mal, ""); cod != 400 || !strings.Contains(cuerpo, "Distribuidora") {
		t.Errorf("categoría derivada: %d %s", cod, cuerpo)
	}
	// Un reclamo con una referencia en lugar de dirección: no se publica.
	otro := url.Values{"api_key": {"clave-larga-de-la-app"}, "service_code": {"arbol"}, "address_string": {"frente a lo de Juan Gómez"},
		"description": {"Rama caída"}}
	if cod, cuerpo := altaOpen311(t, base, otro, ""); cod != 201 {
		t.Fatalf("alta 2: %d %s", cod, cuerpo)
	}

	for _, ruta := range []string{"/open311/v2/requests.json", "/open311/v2/requests/" + r[0].ID + ".json", "/open311/v2/requests.xml"} {
		cod, cuerpo := traer(t, base+ruta)
		if cod != 200 || !strings.Contains(cuerpo, r[0].ID) {
			t.Fatalf("%s: %d %s", ruta, cod, cuerpo)
		}
		sinDatosPersonales(t, ruta, cuerpo)
		if strings.Contains(cuerpo, "Gómez") || strings.Contains(cuerpo, "frente a") {
			t.Errorf("%s publica una referencia personal: %s", ruta, cuerpo)
		}
	}
	_, cuerpo = traer(t, base+"/open311/v2/requests/"+r[0].ID+".json")
	var ps []open311.Pedido
	if err := json.Unmarshal([]byte(cuerpo), &ps); err != nil || len(ps) != 1 {
		t.Fatal(cuerpo)
	}
	p := ps[0]
	if p.Estado != open311.Abierto || p.Direccion != "Calle Principal al 200" || *p.Lat != -32.071 || *p.Long != -60.46 ||
		p.Codigo != "bache" || p.NotasEstado == "" || p.Esperado == "" {
		t.Errorf("pedido público: %+v", p)
	}
	if cod, cuerpo := traer(t, base+"/open311/v2/requests.json?status=closed"); cod != 200 || strings.Contains(cuerpo, r[0].ID) {
		t.Errorf("filtro closed: %d %s", cod, cuerpo)
	}
	if cod, cuerpo := traer(t, base+"/open311/v2/requests.json?service_code=arbol"); cod != 200 || strings.Contains(cuerpo, r[0].ID) ||
		!strings.Contains(cuerpo, `"service_code":"arbol"`) {
		t.Errorf("filtro service_code: %d %s", cod, cuerpo)
	}
	cod, cuerpo = traer(t, base+"/open311/v2/tokens/"+r[0].Token+".json")
	if cod != 200 || !strings.Contains(cuerpo, r[0].ID) {
		t.Errorf("token: %d %s", cod, cuerpo)
	}
}

func TestInterop_DatosAbiertosSinDatosPersonales(t *testing.T) {
	s, base, _ := servidorInterop(t)
	ctx := context.Background()
	rec, err := s.CrearReclamo(ctx, perfil.NuevoReclamo{Categoria: "bache", Descripcion: "El perro ladra y hay un pozo",
		Direccion: "Calle Principal 250", Vecino: perfil.Vecino{Nombre: "Ana Pérez", DNI: "30123456", Email: "ana@example.com", Telefono: "3434999888"},
		Fotos: []string{"https://fotos.example/1.jpg"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CrearReclamo(ctx, perfil.NuevoReclamo{Categoria: "arbol", Descripcion: "Rama", Direccion: "frente a lo de Juan"}); err != nil {
		t.Fatal(err)
	}
	cupos, err := s.TurnosDisponibles(ctx, "licencias", "2026-12-14", "2026-12-20")
	if err != nil || len(cupos) == 0 {
		t.Fatal(err)
	}
	if _, err := s.ReservarTurno(ctx, perfil.NuevaReserva{ServicioID: "licencias", Inicio: cupos[0].Inicio, Vecino: vecina}); err != nil {
		t.Fatal(err)
	}
	cod, cuerpo := traer(t, base+"/datos/")
	var cat struct {
		Licencia  string `json:"license"`
		Conjuntos []struct {
			ID string `json:"identifier"`
		} `json:"dataset"`
	}
	if err := json.Unmarshal([]byte(cuerpo), &cat); err != nil || cod != 200 || len(cat.Conjuntos) != 6 ||
		cat.Licencia != "https://creativecommons.org/licenses/by/4.0/" {
		t.Fatalf("catálogo: %d %s", cod, cuerpo)
	}
	for _, c := range cat.Conjuntos {
		for _, f := range []string{".csv", ".json"} {
			cod, cuerpo := traer(t, base+"/datos/"+c.ID+f)
			if cod != 200 {
				t.Errorf("%s%s: %d %s", c.ID, f, cod, cuerpo)
			}
			sinDatosPersonales(t, c.ID+f, cuerpo)
			if strings.Contains(cuerpo, rec.Numero) || strings.Contains(cuerpo, "frente a") {
				t.Errorf("%s%s publica el número o una referencia: %s", c.ID, f, cuerpo)
			}
		}
	}
	_, cuerpo = traer(t, base+"/datos/reclamos.csv")
	if !strings.Contains(cuerpo, "Bache o calle rota,") || !strings.Contains(cuerpo, "Calle Principal al 200") || !strings.Contains(cuerpo, "2026-12-14") {
		t.Errorf("reclamos.csv: %s", cuerpo)
	}
	_, cuerpo = traer(t, base+"/datos/recoleccion.json")
	if !strings.Contains(cuerpo, `"zona":"Centro"`) {
		t.Errorf("recoleccion.json: %s", cuerpo)
	}
}

func TestInterop_CalendarioDelTurno(t *testing.T) {
	s, base, _ := servidorInterop(t)
	ctx := context.Background()
	cupos, err := s.TurnosDisponibles(ctx, "licencias", "2026-12-17", "2026-12-23")
	if err != nil || len(cupos) == 0 {
		t.Fatal(err)
	}
	tur, err := s.ReservarTurno(ctx, perfil.NuevaReserva{ServicioID: "licencias", Inicio: cupos[0].Inicio, Vecino: vecina})
	if err != nil {
		t.Fatal(err)
	}
	pre := "https://muni.example/ical/turno/" + tur.Codigo + "?clave="
	if !strings.HasPrefix(tur.Calendario, pre) {
		t.Fatalf("enlace: %q", tur.Calendario)
	}
	clave := strings.TrimPrefix(tur.Calendario, pre)
	if clave == tur.ClaveSeguimiento || len(clave) < 20 {
		t.Errorf("la clave del calendario no puede ser la de seguimiento: %q", clave)
	}
	visto, err := s.ConsultarTurnoTitular(ctx, tur.Codigo, perfil.Credencial{Clave: tur.ClaveSeguimiento})
	if err != nil || visto.Calendario != tur.Calendario {
		t.Errorf("consulta: %q %v", visto.Calendario, err)
	}
	cod, cal := traer(t, base+"/ical/turno/"+tur.Codigo+"?clave="+clave)
	if cod != 200 || !strings.HasPrefix(cal, "BEGIN:VCALENDAR\r\n") || !strings.Contains(cal, "LOCATION:") ||
		!strings.Contains(cal, "Qué llevar: DNI original") || !strings.Contains(cal, "TRIGGER:-P1D") ||
		!strings.Contains(cal, "TRIGGER:-PT2H") || !strings.Contains(cal, "STATUS:CONFIRMED") || !strings.Contains(cal, "DTSTART:202612") {
		t.Fatalf("ics: %d\n%s", cod, cal)
	}
	for _, l := range strings.Split(cal, "\r\n") {
		if len(l) > 75 {
			t.Errorf("línea sin plegar: %q", l)
		}
	}
	sinDatosPersonales(t, "ics", cal)
	// Otra clave del mismo largo (cambia el último carácter; mayúsculas o
	// minúsculas da igual, base32).
	otra := clave[:len(clave)-1] + "a"
	if strings.HasSuffix(clave, "a") {
		otra = clave[:len(clave)-1] + "b"
	}
	for _, mala := range []string{"", "x", strings.ToUpper(otra), tur.ClaveSeguimiento} {
		if cod, _ := traer(t, base+"/ical/turno/"+tur.Codigo+"?clave="+url.QueryEscape(mala)); cod != 404 {
			t.Errorf("clave %q: %d", mala, cod)
		}
	}
	if cod, _ := traer(t, base+"/ical/turno/TUR-0000-0000?clave="+clave); cod != 404 {
		t.Errorf("otro turno: %d", cod)
	}
	cancelado, err := s.CancelarTurnoTitular(ctx, tur.Codigo, perfil.Credencial{Clave: tur.ClaveSeguimiento})
	if err != nil || cancelado.Calendario != "" {
		t.Fatalf("cancelado: %q %v", cancelado.Calendario, err)
	}
	if cod, cal := traer(t, base+"/ical/turno/"+tur.Codigo+"?clave="+clave); cod != 200 || !strings.Contains(cal, "STATUS:CANCELLED") ||
		strings.Contains(cal, "VALARM") {
		t.Errorf("ics cancelado: %d %s", cod, cal)
	}
}

func TestInterop_DescriptorListoYMetricas(t *testing.T) {
	_, base, _ := servidorInterop(t)
	cod, cuerpo := traer(t, base+"/.well-known/openmuni.json")
	var d perfil.DescriptorPublico
	if err := json.Unmarshal([]byte(cuerpo), &d); err != nil || cod != 200 {
		t.Fatalf("%d %s", cod, cuerpo)
	}
	if d.Formato != perfil.FormatoDescubrimiento || d.MCP != "https://muni.example/mcp" || d.ID != "libertador-san-martin" ||
		d.Perfil.Capacidades[perfil.CapOpen311] == "" || d.Perfil.Servicios[perfil.CapDatosAbiertos] != "/datos/" ||
		d.Contacto.Email != "datos@muni.example" || len(d.Localidades) == 0 {
		t.Errorf("descriptor: %+v", d)
	}
	if cod, cuerpo := traer(t, base+"/api/v1/municipio"); cod != 200 || !strings.Contains(cuerpo, `"calendario_turnos":"1.0"`) {
		t.Errorf("municipio: %d %s", cod, cuerpo)
	}
	if cod, cuerpo := traer(t, base+"/listo"); cod != 200 || !strings.Contains(cuerpo, `"listo":true`) {
		t.Errorf("listo: %d %s", cod, cuerpo)
	}
	cod, cuerpo = traer(t, base+"/metricas")
	if cod != 200 || !strings.Contains(cuerpo, `openmuni_http_pedidos_total{ruta="GET /.well-known/openmuni.json",metodo="GET",codigo="200"} 1`) ||
		!strings.Contains(cuerpo, `openmuni_info{servicio="plataforma",version="prueba"} 1`) {
		t.Errorf("métricas: %d %s", cod, cuerpo)
	}
}
