package router

// Registro federado básico (pasada 4).
//
// Cada organismo publica en su dirección pública /.well-known/openmuni.json
// (perfil.DescriptorPublico): nombre, jurisdicción, código INDEC, dirección
// del servidor MCP, capacidades y contacto institucional. Quien opera el
// router importa esos descriptores con `openmuni-router registro importar`,
// revisa el YAML que sale y lo publica. El router nunca se reconfigura solo
// desde internet: el registro sigue siendo configuración de confianza.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/mail"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"openmuni/internal/perfil"
)

// maxDescriptor es el tamaño máximo de un descriptor público.
const maxDescriptor = 64 << 10

var (
	idOrganismo = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,62}$`)
	codigoINDEC = regexp.MustCompile(`^[0-9]{2,8}$`)
)

// ClienteDescubrimiento es un cliente HTTP para leer descriptores: no sigue
// redirecciones (un organismo no puede mandar al router a otro sitio) y
// tiene un plazo corto.
func ClienteDescubrimiento() *http.Client {
	return &http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
}

// DescubrirOrganismo lee y valida el descriptor público de un organismo a
// partir de su dirección (https://municipio.gob.ar).
func DescubrirOrganismo(ctx context.Context, c *http.Client, base string) (perfil.DescriptorPublico, error) {
	var d perfil.DescriptorPublico
	u, err := url.Parse(strings.TrimRight(strings.TrimSpace(base), "/"))
	if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") || u.User != nil {
		return d, fmt.Errorf("%q no es una dirección http(s) válida", base)
	}
	if u.Scheme == "http" && !esLocal(u.Hostname()) {
		return d, fmt.Errorf("%q: fuera de la red propia hace falta https", base)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String()+perfil.RutaDescubrimiento, nil)
	if err != nil {
		return d, err
	}
	req.Header.Set("Accept", "application/json")
	res, err := c.Do(req)
	if err != nil {
		return d, fmt.Errorf("%s: %w", u.Host, err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return d, fmt.Errorf("%s: %s respondió %d", u.Host, perfil.RutaDescubrimiento, res.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(res.Body, maxDescriptor+1))
	if err != nil {
		return d, fmt.Errorf("%s: %w", u.Host, err)
	}
	if len(b) > maxDescriptor {
		return d, fmt.Errorf("%s: el descriptor supera %d bytes", u.Host, maxDescriptor)
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	if err := dec.Decode(&d); err != nil {
		return d, fmt.Errorf("%s: el descriptor no es JSON válido: %w", u.Host, err)
	}
	if err := ValidarDescriptor(d, u.Hostname()); err != nil {
		return d, fmt.Errorf("%s: %w", u.Host, err)
	}
	return d, nil
}

// ValidarDescriptor controla un descriptor público. host, si no es vacío,
// es el servidor de donde se leyó: el MCP tiene que estar en el mismo (o en
// un subdominio), para que un descriptor no pueda apuntar a un tercero.
func ValidarDescriptor(d perfil.DescriptorPublico, host string) error {
	var errs []error
	if d.Formato != perfil.FormatoDescubrimiento {
		errs = append(errs, fmt.Errorf("formato %q desconocido (se espera %q)", d.Formato, perfil.FormatoDescubrimiento))
	}
	if !idOrganismo.MatchString(d.ID) {
		errs = append(errs, fmt.Errorf("id %q inválido: minúsculas, números y guiones", d.ID))
	}
	if strings.TrimSpace(d.Nombre) == "" || len(d.Nombre) > 200 {
		errs = append(errs, errors.New("falta el nombre o es demasiado largo"))
	}
	if !slices.Contains([]string{Municipal, Provincial, Nacional}, d.Nivel) {
		errs = append(errs, fmt.Errorf("nivel %q inválido", d.Nivel))
	}
	if d.Nivel != Nacional && strings.TrimSpace(d.Provincia) == "" {
		errs = append(errs, errors.New("falta la provincia"))
	}
	if d.Nivel == Municipal && len(d.Localidades) == 0 {
		errs = append(errs, errors.New("un municipio tiene que declarar sus localidades"))
	}
	if d.CodigoINDEC != "" && !codigoINDEC.MatchString(d.CodigoINDEC) {
		errs = append(errs, fmt.Errorf("código INDEC %q inválido", d.CodigoINDEC))
	}
	if err := validarURLMCP(d.MCP); err != nil {
		errs = append(errs, err)
	} else if host != "" {
		u, _ := url.Parse(d.MCP)
		h := strings.ToLower(u.Hostname())
		if h != strings.ToLower(host) && !strings.HasSuffix(h, "."+strings.ToLower(host)) {
			errs = append(errs, fmt.Errorf("el MCP %q está en otro servidor que el descriptor (%s)", d.MCP, host))
		}
	}
	if d.Perfil.Version == "" {
		errs = append(errs, errors.New("falta la versión del perfil"))
	}
	if d.Contacto.Email != "" {
		if a, err := mail.ParseAddress(d.Contacto.Email); err != nil || a.Address != d.Contacto.Email {
			errs = append(errs, fmt.Errorf("email de contacto %q inválido", d.Contacto.Email))
		}
	}
	for _, l := range d.Localidades {
		if strings.TrimSpace(l) == "" || len(l) > 120 {
			errs = append(errs, fmt.Errorf("localidad %q inválida", l))
		}
	}
	return errors.Join(errs...)
}

// OrganismoDe convierte un descriptor en una entrada del registro.
func OrganismoDe(d perfil.DescriptorPublico) Organismo {
	return Organismo{ID: d.ID, Nombre: d.Nombre, Nivel: d.Nivel, Provincia: d.Provincia, Localidades: slices.Clone(d.Localidades),
		MCP: d.MCP, CodigoINDEC: d.CodigoINDEC, Contacto: d.Contacto.Email}
}

// ResultadoImportacion dice qué pasó con cada dirección.
type ResultadoImportacion struct {
	Base   string
	ID     string
	Nuevo  bool
	Error  error
	Cambio []string // campos que cambiaron respecto del registro anterior
}

// Importar lee los descriptores de las direcciones y los combina con el
// registro actual (puede ser nil). De lo que ya había conserva lo que
// decide quien opera el router: herramientas bloqueadas, extensiones,
// temas y conector. Si una dirección falla, el organismo queda como estaba.
func Importar(ctx context.Context, c *http.Client, actual *Registro, bases []string) (*Registro, []ResultadoImportacion) {
	var orgs []Organismo
	if actual != nil {
		orgs = slices.Clone(actual.Organismos)
	}
	var res []ResultadoImportacion
	for _, b := range bases {
		r := ResultadoImportacion{Base: b}
		d, err := DescubrirOrganismo(ctx, c, b)
		if err != nil {
			r.Error = err
			res = append(res, r)
			continue
		}
		nuevo := OrganismoDe(d)
		r.ID = nuevo.ID
		i := slices.IndexFunc(orgs, func(o Organismo) bool { return o.ID == nuevo.ID })
		if i < 0 {
			r.Nuevo = true
			orgs = append(orgs, nuevo)
		} else {
			viejo := orgs[i]
			nuevo.Bloqueadas, nuevo.Extensiones, nuevo.Temas, nuevo.Conector = viejo.Bloqueadas, viejo.Extensiones, viejo.Temas, viejo.Conector
			r.Cambio = diferencias(viejo, nuevo)
			orgs[i] = nuevo
		}
		res = append(res, r)
	}
	reg := &Registro{Organismos: orgs}
	if err := reg.indexar(); err != nil {
		// No debería pasar (cada descriptor se validó), salvo choques entre
		// organismos: se informa en todos.
		for i := range res {
			if res[i].Error == nil {
				res[i].Error = err
			}
		}
		return actual, res
	}
	return reg, res
}

func diferencias(a, b Organismo) []string {
	var out []string
	if a.Nombre != b.Nombre {
		out = append(out, "nombre")
	}
	if a.Nivel != b.Nivel || a.Provincia != b.Provincia {
		out = append(out, "jurisdicción")
	}
	if !slices.Equal(a.Localidades, b.Localidades) {
		out = append(out, "localidades")
	}
	if a.MCP != b.MCP {
		out = append(out, "mcp")
	}
	if a.CodigoINDEC != b.CodigoINDEC {
		out = append(out, "codigo_indec")
	}
	if a.Contacto != b.Contacto {
		out = append(out, "contacto")
	}
	return out
}

// EscribirRegistro escribe el registro en YAML, listo para revisar.
func EscribirRegistro(w io.Writer, r *Registro, origen string) error {
	fmt.Fprintf(w, "# Registro de organismos de OpenMuni.\n# Generado por `openmuni-router registro importar` (%s).\n# Revisalo antes de publicarlo: es configuración de confianza del router.\n", origen)
	e := yaml.NewEncoder(w)
	e.SetIndent(2)
	if err := e.Encode(struct {
		Organismos []Organismo `yaml:"organismos"`
	}{r.Organismos}); err != nil {
		return err
	}
	return e.Close()
}
