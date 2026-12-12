package adaptador

// Defensas del adaptador frente a un conector mal escrito (o propuesto por una
// IA) y frente a valores que llegan del vecino: variables de entorno por lista
// declarada, rutas sin recorridos, SQL de una sola sentencia de lectura,
// redirecciones que no se llevan las credenciales y un límite de tasa hacia el
// sistema viejo, que suele ser frágil.

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"openmuni/internal/dominio"
)

// ---- Variables de entorno ----

// PrefijoEntorno es el prefijo de las variables que un conector puede usar sin
// declararlas en "entorno".
const PrefijoEntorno = "OPENMUNI_CONECTOR_"

var (
	varEntorno    = regexp.MustCompile(`\$\{([^}]*)\}`)
	nombreEntorno = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	// $NOMBRE sin llaves: os.ExpandEnv lo expandía; ahora es ambiguo y se rechaza.
	varSinLlaves = regexp.MustCompile(`\$[A-Za-z_]`)
)

// entornoProhibido son variables que ningún conector puede leer aunque las
// declare: credenciales del propio OpenMuni y de servicios que usa.
func entornoProhibido(n string) bool {
	u := strings.ToUpper(n)
	return (strings.HasPrefix(u, "OPENMUNI_") && !strings.HasPrefix(u, PrefijoEntorno)) ||
		strings.HasPrefix(u, "ANTHROPIC_")
}

// entornoPermitido dice si el conector puede leer la variable.
func (c *Conector) entornoPermitido(n string) bool {
	if !nombreEntorno.MatchString(n) || entornoProhibido(n) {
		return false
	}
	return strings.HasPrefix(n, PrefijoEntorno) || slices.Contains(c.Entorno, n)
}

// VariablesDe devuelve los nombres ${VARIABLE} que aparecen en un texto, en orden y sin repetir.
func VariablesDe(s string) []string {
	var out []string
	for _, m := range varEntorno.FindAllStringSubmatch(s, -1) {
		if !slices.Contains(out, m[1]) {
			out = append(out, m[1])
		}
	}
	return out
}

// VariablesUsadas devuelve todas las variables de entorno que usa el conector
// (en base, cabeceras y dsn), ordenadas.
func (c *Conector) VariablesUsadas() []string {
	var out []string
	for _, f := range c.Fuentes {
		textos := []string{f.Base, f.DSN}
		for _, v := range f.Cabeceras {
			textos = append(textos, v)
		}
		for _, t := range textos {
			for _, v := range VariablesDe(t) {
				if !slices.Contains(out, v) {
					out = append(out, v)
				}
			}
		}
	}
	slices.Sort(out)
	return out
}

// revisarEntorno valida las variables de un texto del conector.
func (c *Conector) revisarEntorno(donde, s string, sinLlaves bool) []string {
	var errs []string
	for _, n := range VariablesDe(s) {
		switch {
		case !nombreEntorno.MatchString(n):
			errs = append(errs, fmt.Sprintf("%s: ${%s} no es un nombre de variable válido", donde, n))
		case entornoProhibido(n):
			errs = append(errs, fmt.Sprintf("%s: el conector no puede leer la variable %s", donde, n))
		case !c.entornoPermitido(n):
			errs = append(errs, fmt.Sprintf("%s: la variable %s no está declarada en \"entorno\" (o usá el prefijo %s)", donde, n, PrefijoEntorno))
		}
	}
	if sinLlaves && varSinLlaves.MatchString(varEntorno.ReplaceAllString(s, "")) {
		errs = append(errs, fmt.Sprintf("%s: usá ${VARIABLE} con llaves", donde))
	}
	return errs
}

// RevisarVariables revisa un texto con ${VARIABLE} (una base o un dsn) antes
// de escribirlo en un conector: nombres válidos, ninguna variable prohibida y
// sin $VARIABLE sin llaves. No exige que estén declaradas en "entorno": el
// generador declara justamente las que se le dan.
func RevisarVariables(s string) error {
	c := &Conector{Entorno: VariablesDe(s)}
	if errs := c.revisarEntorno("valor", s, true); len(errs) > 0 {
		return errors.New(strings.ReplaceAll(strings.Join(errs, "; "), "valor: ", ""))
	}
	return nil
}

// expandir reemplaza ${VARIABLE} por su valor, solo si el conector puede
// leerla y está definida. El resto del texto (incluido un "$" suelto) queda igual.
func (c *Conector) expandir(s string) (string, error) {
	var err error
	out := varEntorno.ReplaceAllStringFunc(s, func(m string) string {
		n := m[2 : len(m)-1]
		if !c.entornoPermitido(n) {
			if err == nil {
				err = fmt.Errorf("la variable %s no está permitida en este conector", n)
			}
			return ""
		}
		v, ok := os.LookupEnv(n)
		if !ok || v == "" {
			if err == nil {
				err = fmt.Errorf("la variable de entorno %s no está definida", n)
			}
			return ""
		}
		return v
	})
	return out, err
}

// ---- Rutas ----

// errValorRuta se devuelve cuando un dato del vecino no puede ir en la ruta.
func errValorRuta(campo string) *dominio.Error {
	return dominio.ErrInvalido("valor_invalido", campo, "el dato tiene caracteres que no se pueden usar",
		"Revisá el dato con el vecino: tiene que ser un número o código, sin barras, puntos sueltos ni espacios raros.")
}

// segmentoSeguro valida un valor que va dentro de una ruta: sin barras,
// sin "." ni "..", sin "%" (doble decodificación) y sin caracteres de control.
func segmentoSeguro(campo, v string) (string, error) {
	if v == "" || v == "." || v == ".." || strings.ContainsAny(v, `/\%`) || strings.Contains(v, "..") {
		return "", errValorRuta(campo)
	}
	for _, r := range v {
		if unicode.IsControl(r) || r == unicode.ReplacementChar || unicode.Is(unicode.Cf, r) {
			return "", errValorRuta(campo)
		}
	}
	return url.PathEscape(v), nil
}

// interpolarRuta arma una ruta con los marcadores {{x}} validados como segmentos.
func interpolarRuta(plantilla string, vars map[string]any) (string, error) {
	var err error
	out := marcador.ReplaceAllStringFunc(plantilla, func(m string) string {
		nombre := marcador.FindStringSubmatch(m)[1]
		v := obtener(vars, nombre)
		if v == nil {
			if err == nil {
				err = errValorRuta(nombre)
			}
			return ""
		}
		s, e := segmentoSeguro(nombre, textoDe(v))
		if e != nil && err == nil {
			err = e
		}
		return s
	})
	return out, err
}

// unirURL pega base y ruta y verifica que el resultado siga en el mismo
// servidor y no tenga segmentos "." o "..".
func unirURL(base, ruta string) (*url.URL, error) {
	b, err := url.Parse(base)
	if err != nil {
		return nil, fmt.Errorf("base inválida: %w", err)
	}
	u, err := url.Parse(strings.TrimRight(base, "/") + ruta)
	if err != nil {
		return nil, fmt.Errorf("ruta inválida: %w", err)
	}
	if u.Scheme != b.Scheme || u.Host != b.Host || u.User != nil {
		return nil, errors.New("la ruta cambia de servidor")
	}
	for _, s := range strings.Split(u.Path, "/") {
		if s == "." || s == ".." {
			return nil, errors.New("la ruta tiene segmentos . o ..")
		}
	}
	return u, nil
}

// baseValida revisa una base ya expandida: http o https, con servidor y sin
// usuario ni contraseña en la URL.
func baseValida(base string) error {
	u, err := url.Parse(base)
	if err != nil {
		return err
	}
	if (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return fmt.Errorf("%q no es una URL http(s)", base)
	}
	if u.User != nil {
		return errors.New("la base no puede llevar usuario o contraseña; usá cabeceras con ${VARIABLE}")
	}
	if u.RawQuery != "" || u.Fragment != "" {
		return errors.New("la base no puede llevar consulta ni fragmento")
	}
	return nil
}

// ---- SQL ----

// palabrasSQLProhibidas son palabras clave que no pueden aparecer fuera de un
// texto entre comillas en una consulta del conector.
var palabrasSQLProhibidas = map[string]bool{
	"INSERT": true, "UPDATE": true, "DELETE": true, "REPLACE": true, "MERGE": true, "UPSERT": true,
	"CREATE": true, "DROP": true, "ALTER": true, "TRUNCATE": true, "ATTACH": true, "DETACH": true,
	"PRAGMA": true, "VACUUM": true, "REINDEX": true, "ANALYZE": true, "GRANT": true, "REVOKE": true,
	"EXEC": true, "EXECUTE": true, "CALL": true, "INTO": true, "COPY": true, "BEGIN": true, "COMMIT": true,
	"ROLLBACK": true, "SAVEPOINT": true, "RELEASE": true, "LOCK": true,
	"LOAD_EXTENSION": true, "WRITEFILE": true, "READFILE": true, "FTS3_TOKENIZER": true,
}

// funcionesPermitidas son palabras prohibidas como sentencia pero válidas como
// función de lectura (replace(x, y, z)).
var funcionesPermitidas = map[string]bool{"REPLACE": true}

// consultaSQL es una consulta analizada: el texto listo para el driver (con
// "?") y los parámetros en orden.
type consultaSQL struct {
	texto      string
	parametros []string
}

// analizarSQL revisa que q sea una única sentencia de lectura (SELECT o
// WITH ... SELECT) y reemplaza los parámetros :nombre por "?". Los textos
// entre comillas, identificadores citados y comentarios no se tocan.
func analizarSQL(q string) (consultaSQL, error) {
	var out strings.Builder
	var params []string
	var palabras []string
	terminada := false
	r := []rune(q)
	n := len(r)
	esIdent := func(c rune) bool { return c == '_' || unicode.IsLetter(c) || unicode.IsDigit(c) }
	for i := 0; i < n; {
		c := r[i]
		switch {
		case unicode.IsSpace(c):
			out.WriteRune(c)
			i++
			continue
		case c == '-' && i+1 < n && r[i+1] == '-':
			for i < n && r[i] != '\n' {
				i++
			}
			out.WriteRune(' ')
			continue
		case c == '/' && i+1 < n && r[i+1] == '*':
			fin := -1
			for j := i + 2; j+1 < n; j++ {
				if r[j] == '*' && r[j+1] == '/' {
					fin = j + 2
					break
				}
			}
			if fin < 0 {
				return consultaSQL{}, errors.New("comentario sin cerrar")
			}
			i = fin
			out.WriteRune(' ')
			continue
		}
		if terminada {
			return consultaSQL{}, errors.New("hay más de una sentencia (solo se permite una)")
		}
		switch {
		case c == ';':
			terminada = true
			i++
		case c == '\'' || c == '"' || c == '`' || c == '[':
			cierre := c
			if c == '[' {
				cierre = ']'
			}
			j := i + 1
			for ; j < n; j++ {
				if r[j] == cierre {
					if cierre != ']' && j+1 < n && r[j+1] == cierre { // comilla duplicada: escape
						j++
						continue
					}
					break
				}
			}
			if j >= n {
				return consultaSQL{}, errors.New("texto o identificador entre comillas sin cerrar")
			}
			out.WriteString(string(r[i : j+1]))
			i = j + 1
		case c == ':' && i+1 < n && (r[i+1] == '_' || unicode.IsLetter(r[i+1])) && (i == 0 || r[i-1] != ':'):
			j := i + 1
			for j < n && (esIdent(r[j]) || (r[j] == '.' && j+1 < n && esIdent(r[j+1]))) {
				j++
			}
			params = append(params, string(r[i+1:j]))
			out.WriteRune('?')
			i = j
		case c == '?' || c == '$' || c == '@':
			return consultaSQL{}, errors.New("usá parámetros :nombre (no ?, $1 ni @x)")
		case c == '_' || unicode.IsLetter(c):
			j := i
			for j < n && (esIdent(r[j]) || r[j] == '$') {
				j++
			}
			p := strings.ToUpper(string(r[i:j]))
			k := j
			for k < n && unicode.IsSpace(r[k]) {
				k++
			}
			funcion := k < n && r[k] == '('
			if palabrasSQLProhibidas[p] && !(funcion && funcionesPermitidas[p]) {
				return consultaSQL{}, fmt.Errorf("la consulta usa %s; solo se permiten consultas de lectura", p)
			}
			palabras = append(palabras, p)
			out.WriteString(string(r[i:j]))
			i = j
		default:
			out.WriteRune(c)
			i++
		}
	}
	if len(palabras) == 0 || (palabras[0] != "SELECT" && palabras[0] != "WITH") {
		return consultaSQL{}, errors.New("la consulta tiene que empezar con SELECT (o WITH ... SELECT)")
	}
	if palabras[0] == "WITH" && !slices.Contains(palabras, "SELECT") {
		return consultaSQL{}, errors.New("un WITH tiene que terminar en SELECT")
	}
	return consultaSQL{texto: strings.TrimSpace(out.String()), parametros: params}, nil
}

// ---- Redirecciones ----

// cabecerasSensibles nunca siguen una redirección a otro servidor.
var cabecerasSensibles = []string{"Authorization", "Proxy-Authorization", "Cookie", "X-Api-Key", "Api-Key", "X-Auth-Token"}

const maxRedirecciones = 5

// clienteSeguro copia el cliente y le pone una política de redirecciones:
// como mucho cinco, y si cambian de servidor o de esquema, sin las cabeceras
// sensibles ni las que declaró el conector (Go solo saca Authorization y
// Cookie, y reenvía X-Api-Key tal cual).
func clienteSeguro(base *http.Client, propias []string) *http.Client {
	var c http.Client
	if base != nil {
		c = *base
	} else {
		c.Timeout = 15 * time.Second
	}
	previa := c.CheckRedirect
	quitar := append(slices.Clone(cabecerasSensibles), propias...)
	c.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= maxRedirecciones {
			return errors.New("el sistema del municipio redirigió demasiadas veces")
		}
		orig := via[0].URL
		if req.URL.Scheme != orig.Scheme || !strings.EqualFold(req.URL.Host, orig.Host) {
			for _, h := range quitar {
				req.Header.Del(h)
			}
		}
		if previa != nil {
			return previa(req, via)
		}
		return nil
	}
	return &c
}

// ---- Límite de tasa ----

// Valores por defecto del límite hacia cada fuente.
const (
	TasaPorDefecto         = 10.0 // pedidos por segundo
	ConcurrenciaPorDefecto = 4
	esperaMaxima           = 10 * time.Second
)

var errSistemaOcupado = &dominio.Error{Tipo: dominio.Limite, Codigo: "sistema_ocupado",
	Mensaje:  "el sistema del organismo está recibiendo demasiados pedidos",
	QueHacer: "Esperá unos segundos y probá de nuevo. No repitas una acción que cambia algo sin consultar antes si se hizo."}

// limitador combina un balde de fichas (pedidos por segundo) con un tope de
// pedidos en vuelo. Protege al sistema viejo, que suele ser frágil.
type limitador struct {
	mu      sync.Mutex
	tasa    float64
	rafaga  float64
	fichas  float64
	ultimo  time.Time
	enVuelo chan struct{}
	ahora   func() time.Time
}

func nuevoLimitador(tasa float64, concurrencia int) *limitador {
	if tasa <= 0 {
		tasa = TasaPorDefecto
	}
	if concurrencia <= 0 {
		concurrencia = ConcurrenciaPorDefecto
	}
	rafaga := max(tasa, 1)
	return &limitador{tasa: tasa, rafaga: rafaga, fichas: rafaga, enVuelo: make(chan struct{}, concurrencia), ahora: time.Now}
}

// tomar espera turno para un pedido y devuelve la función que lo libera.
func (l *limitador) tomar(ctx context.Context) (func(), error) {
	l.mu.Lock()
	ahora := l.ahora()
	if !l.ultimo.IsZero() {
		l.fichas = min(l.rafaga, l.fichas+ahora.Sub(l.ultimo).Seconds()*l.tasa)
	}
	l.ultimo = ahora
	l.fichas--
	espera := time.Duration(0)
	if l.fichas < 0 {
		espera = time.Duration(-l.fichas / l.tasa * float64(time.Second))
	}
	if espera > esperaMaxima {
		l.fichas++
		l.mu.Unlock()
		return nil, errSistemaOcupado
	}
	l.mu.Unlock()
	devolver := func() {
		l.mu.Lock()
		l.fichas = min(l.rafaga, l.fichas+1)
		l.mu.Unlock()
	}
	if espera > 0 {
		t := time.NewTimer(espera)
		select {
		case <-t.C:
		case <-ctx.Done():
			t.Stop()
			devolver()
			return nil, ctx.Err()
		}
	}
	tope := time.NewTimer(esperaMaxima)
	defer tope.Stop()
	select {
	case l.enVuelo <- struct{}{}:
		return func() { <-l.enVuelo }, nil
	case <-tope.C:
		return nil, errSistemaOcupado
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}
