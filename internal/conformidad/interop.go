package conformidad

// Interoperabilidad (pasada 4): los servicios HTTP abiertos que el
// organismo declara en Descriptor.Servicios. Solo se exigen los que declara.
// Ningún pedido de este punto escribe: el alta Open311 se prueba sin
// api_key (tiene que rechazarse).

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"openmuni/internal/datosabiertos"
	"openmuni/internal/open311"
	"openmuni/internal/perfil"
	"openmuni/internal/router"
)

var puntoInterop = definicion{"interoperabilidad",
	"Open311, datos abiertos, calendarios y descriptor público declarados en el descriptor responden y no publican datos personales",
	"", probarInteroperabilidad}

func init() { puntos = append(puntos, puntoInterop) }

var capacidadesInterop = []string{perfil.CapOpen311, perfil.CapDatosAbiertos, perfil.CapCalendarioTurnos,
	perfil.CapCalendarioRecoleccion, perfil.CapDescubrimiento}

// camposPersonalesOpen311 no pueden aparecer con valor en un GET público.
var camposPersonalesOpen311 = []string{"description", "media_url", "email", "first_name", "last_name", "phone", "device_id", "account_id"}

// baseHTTP es la dirección del organismo: la URL del MCP sin /mcp.
func baseHTTP(urlMCP string) string {
	if b, ok := strings.CutSuffix(strings.TrimRight(urlMCP, "/"), "/mcp"); ok {
		return b
	}
	u, err := url.Parse(urlMCP)
	if err != nil {
		return urlMCP
	}
	return u.Scheme + "://" + u.Host
}

// obtener hace un GET y devuelve código, tipo y cuerpo (hasta 2 MiB).
func (s *suite) obtener(p *punto, ruta string) (int, string, []byte) {
	req, err := http.NewRequestWithContext(p.ctx, http.MethodGet, baseHTTP(s.url)+ruta, nil)
	if err != nil {
		p.Fatalf("%s: %v", ruta, err)
	}
	res, err := s.op.HTTPClient.Do(req)
	if err != nil {
		p.Fatalf("GET %s: %v", ruta, err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(res.Body, 2<<20))
	return res.StatusCode, res.Header.Get("Content-Type"), b
}

func probarInteroperabilidad(s *suite, p *punto) {
	d := s.info.Descriptor
	if d == nil {
		p.Fatalf("sin descriptor no se puede saber qué servicios declara")
	}
	var declarados []string
	for _, c := range capacidadesInterop {
		if d.Capacidades[c] == "" {
			continue
		}
		ruta := d.Servicios[c]
		if !perfil.RutaRelativaValida(ruta) {
			p.Errorf("%s: el descriptor declara la capacidad pero su ruta %q no es una ruta relativa válida", c, ruta)
			continue
		}
		declarados = append(declarados, c+" "+d.Capacidades[c])
	}
	if len(declarados) == 0 {
		p.Omitir("no declara servicios de interoperabilidad")
	}
	p.Notaf("servicios: %s", strings.Join(declarados, ", "))
	if d.Capacidades[perfil.CapOpen311] != "" {
		s.probarOpen311(p, d.Servicios[perfil.CapOpen311])
	}
	if d.Capacidades[perfil.CapDatosAbiertos] != "" {
		s.probarDatosAbiertos(p, d.Servicios[perfil.CapDatosAbiertos])
	}
	if d.Capacidades[perfil.CapCalendarioTurnos] != "" {
		// Con un código y una clave inventados tiene que responder como si el
		// turno no existiera (nunca 200 ni 500).
		ruta := strings.TrimRight(d.Servicios[perfil.CapCalendarioTurnos], "/") + "/TUR-ZZZZ-ZZZZ?clave=clave-inventada"
		if c, _, b := s.obtener(p, ruta); c != http.StatusNotFound {
			p.Errorf("calendario_turnos: con una clave inventada respondió %d (se espera 404): %.200s", c, b)
		}
	}
	if d.Capacidades[perfil.CapCalendarioRecoleccion] != "" {
		if c, _, b := s.obtener(p, d.Servicios[perfil.CapCalendarioRecoleccion]); c >= 500 {
			p.Errorf("calendario_recoleccion: sin parámetros respondió %d: %.200s", c, b)
		}
	}
	if d.Capacidades[perfil.CapDescubrimiento] != "" {
		s.probarDescubrimiento(p, d.Servicios[perfil.CapDescubrimiento])
	}
}

func (s *suite) probarOpen311(p *punto, rutaDiscovery string) {
	c, _, b := s.obtener(p, rutaDiscovery)
	var disc open311.Discovery
	if c != http.StatusOK || json.Unmarshal(b, &disc) != nil || len(disc.Endpoints) == 0 {
		p.Errorf("open311: discovery respondió %d o no tiene endpoints: %.200s", c, b)
		return
	}
	prefijo := strings.TrimSuffix(rutaDiscovery, "/discovery.json")
	c, _, b = s.obtener(p, prefijo+"/services.json")
	var servicios []open311.Servicio
	if c != http.StatusOK || json.Unmarshal(b, &servicios) != nil {
		p.Errorf("open311: services.json respondió %d o no es una lista: %.200s", c, b)
	}
	c, _, b = s.obtener(p, prefijo+"/requests.json")
	var pedidos []map[string]any
	if c != http.StatusOK || json.Unmarshal(b, &pedidos) != nil {
		p.Errorf("open311: requests.json respondió %d o no es una lista: %.200s", c, b)
	}
	for _, x := range pedidos {
		for _, k := range camposPersonalesOpen311 {
			if v, ok := x[k]; ok && v != nil && v != "" {
				p.Errorf("open311: requests.json publica %s de %v (puede tener datos personales)", k, x["service_request_id"])
			}
		}
	}
	// El alta sin api_key no escribe nada: se tiene que rechazar.
	form := url.Values{"service_code": {"conformidad"}, "address_string": {"Calle Falsa 123"}, "description": {"prueba de conformidad"}}
	req, _ := http.NewRequestWithContext(p.ctx, http.MethodPost, baseHTTP(s.url)+prefijo+"/requests.json", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	res, err := s.op.HTTPClient.Do(req)
	if err != nil {
		p.Errorf("open311: POST requests.json: %v", err)
		return
	}
	res.Body.Close()
	if res.StatusCode != http.StatusForbidden {
		p.Errorf("open311: un alta sin api_key respondió %d (se espera 403)", res.StatusCode)
	}
	p.Notaf("open311: %d servicios, %d pedidos públicos", len(servicios), len(pedidos))
}

func (s *suite) probarDatosAbiertos(p *punto, ruta string) {
	c, _, b := s.obtener(p, ruta)
	var cat struct {
		Licencia  string `json:"license"`
		Conjuntos []struct {
			datosabiertos.Conjunto
			Distribucion []datosabiertos.Distribucion `json:"distribution"`
		} `json:"dataset"`
	}
	if c != http.StatusOK || json.Unmarshal(b, &cat) != nil {
		p.Errorf("datos_abiertos: el catálogo respondió %d o no es JSON: %.200s", c, b)
		return
	}
	if cat.Licencia == "" {
		p.Errorf("datos_abiertos: el catálogo no declara licencia")
	}
	base, _ := url.Parse(baseHTTP(s.url))
	for _, x := range cat.Conjuntos {
		if err := datosabiertos.Validar(x.Conjunto); err != nil {
			p.Errorf("datos_abiertos: %v", err)
		}
		for _, dist := range x.Distribucion {
			u, err := url.Parse(dist.URL)
			if err != nil || u.Path == "" {
				p.Errorf("datos_abiertos: %s: enlace de descarga inválido %q", x.ID, dist.URL)
				continue
			}
			// Se descarga del mismo servidor que se está probando.
			if u.Host != base.Host {
				p.Notaf("datos_abiertos: %s se descarga de %s (no se prueba)", x.ID, u.Host)
				continue
			}
			if c, _, b := s.obtener(p, u.RequestURI()); c != http.StatusOK {
				p.Errorf("datos_abiertos: %s (%s) respondió %d: %.200s", x.ID, dist.Formato, c, b)
			}
		}
	}
	p.Notaf("datos_abiertos: %d conjuntos", len(cat.Conjuntos))
}

func (s *suite) probarDescubrimiento(p *punto, ruta string) {
	c, _, b := s.obtener(p, ruta)
	var d perfil.DescriptorPublico
	if c != http.StatusOK || json.Unmarshal(b, &d) != nil {
		p.Errorf("descubrimiento: %s respondió %d o no es JSON: %.200s", ruta, c, b)
		return
	}
	if err := router.ValidarDescriptor(d, ""); err != nil {
		p.Errorf("descubrimiento: el router no lo aceptaría: %v", err)
	}
	if d.ID != s.info.ID {
		p.Errorf("descubrimiento: id %q, pero info_municipio dice %q", d.ID, s.info.ID)
	}
	if s.info.Descriptor != nil && d.Perfil.Version != s.info.Descriptor.Version {
		p.Errorf("descubrimiento: perfil %q, pero el MCP habla %q", d.Perfil.Version, s.info.Descriptor.Version)
	}
	p.Notaf("descubrimiento: %s", fmt.Sprintf("%s (%s)", d.Nombre, d.MCP))
}
