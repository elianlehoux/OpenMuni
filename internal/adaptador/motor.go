package adaptador

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"github.com/PuerkitoBio/goquery"
	_ "modernc.org/sqlite"

	"openmuni/internal/open311"
	"openmuni/internal/perfil"
)

// Motor ejecuta las operaciones de un conector.
type Motor struct {
	c       *Conector
	http    *http.Client
	dbs     map[string]*sql.DB
	fuentes map[string]fuenteLista
	sqls    map[string]consultaSQL // por texto de consulta, ya analizada
	// o311 es el cliente de la fuente open311, si hay (open311.go).
	o311   *open311.Cliente
	lim311 *limitador
}

// fuenteLista es una fuente con las variables de entorno ya expandidas y su
// limitador de tasa.
type fuenteLista struct {
	Fuente
	base      string
	cabeceras map[string]string
	lim       *limitador
}

// NuevoMotor abre las fuentes de un conector. Expande las variables de
// entorno (solo las permitidas) una sola vez, acá.
func NuevoMotor(c *Conector, cliente *http.Client) (*Motor, error) {
	if err := c.Validar(); err != nil {
		return nil, err
	}
	var propias []string
	for _, f := range c.Fuentes {
		for k := range f.Cabeceras {
			propias = append(propias, k)
		}
	}
	m := &Motor{c: c, http: clienteSeguro(cliente, propias), dbs: map[string]*sql.DB{},
		fuentes: map[string]fuenteLista{}, sqls: map[string]consultaSQL{}}
	falla := func(err error) (*Motor, error) {
		m.Cerrar()
		return nil, err
	}
	for _, n := range ordenadas(c.Fuentes) {
		f := c.Fuentes[n]
		fl := fuenteLista{Fuente: f, lim: nuevoLimitador(f.MaxPorSegundo, f.Concurrencia), cabeceras: map[string]string{}}
		switch f.Tipo {
		case "rest", "html":
			base, err := c.expandir(f.Base)
			if err != nil {
				return falla(fmt.Errorf("fuente %s: %w", n, err))
			}
			if err := baseValida(base); err != nil {
				return falla(fmt.Errorf("fuente %s: %w", n, err))
			}
			fl.base = strings.TrimRight(base, "/")
			for k, v := range f.Cabeceras {
				x, err := c.expandir(v)
				if err != nil {
					return falla(fmt.Errorf("fuente %s, cabecera %s: %w", n, k, err))
				}
				if strings.ContainsAny(x, "\r\n") {
					return falla(fmt.Errorf("fuente %s, cabecera %s: el valor tiene saltos de línea", n, k))
				}
				fl.cabeceras[k] = x
			}
		case "sql":
			dsn, err := c.expandir(f.DSN)
			if err != nil {
				return falla(fmt.Errorf("fuente %s: %w", n, err))
			}
			// Doble seguro: además de aceptar solo SELECT, la conexión es de solo lectura.
			sep := "?"
			if strings.Contains(dsn, "?") {
				sep = "&"
			}
			db, err := sql.Open("sqlite", dsn+sep+"_pragma=query_only(1)")
			if err != nil {
				return falla(fmt.Errorf("fuente %s: %w", n, err))
			}
			m.dbs[n] = db
		case TipoOpen311:
			cl, err := m.clienteOpen311(f)
			if err != nil {
				return falla(fmt.Errorf("fuente %s: %w", n, err))
			}
			m.o311, m.lim311 = cl, fl.lim
		}
		m.fuentes[n] = fl
	}
	for _, o := range c.Operaciones {
		for _, q := range append([]string{o.SQL}, valores(o.Detalle)...) {
			if q == "" {
				continue
			}
			a, err := analizarSQL(q)
			if err != nil {
				return falla(err)
			}
			m.sqls[q] = a
		}
	}
	return m, nil
}

// Cerrar cierra las bases abiertas.
func (m *Motor) Cerrar() {
	for _, db := range m.dbs {
		db.Close()
	}
}

// Ejecutar corre una operación con las variables dadas y devuelve un objeto
// (map) o una lista ([]any) con los nombres de campo del perfil.
func (m *Motor) Ejecutar(ctx context.Context, op string, vars map[string]any) (any, error) {
	o, ok := m.c.Operaciones[op]
	if !ok {
		return nil, perfil.ErrNoSoportado
	}
	f, ok := m.fuentes[o.Fuente]
	if !ok {
		return nil, fmt.Errorf("fuente %s inexistente", o.Fuente)
	}
	if f.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, f.Timeout)
		defer cancel()
	}
	liberar, err := f.lim.tomar(ctx)
	if err != nil {
		return nil, err
	}
	defer liberar()
	switch f.Tipo {
	case "rest":
		return m.rest(ctx, f, o, vars)
	case "sql":
		return m.sql(ctx, m.dbs[o.Fuente], o, vars)
	case "html":
		return m.html(ctx, f, o, vars)
	}
	return nil, fmt.Errorf("fuente %s sin tipo", o.Fuente)
}

// ---- REST ----

// maxRespuesta es lo más que se lee de una respuesta del sistema viejo.
const maxRespuesta = 4 << 20

var errRespuestaGrande = errors.New("la respuesta del sistema del municipio es demasiado grande")

func leerTodo(r io.Reader) ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(r, maxRespuesta+1))
	if err == nil && len(b) > maxRespuesta {
		return nil, errRespuestaGrande
	}
	return b, err
}

func (m *Motor) rest(ctx context.Context, f fuenteLista, o Operacion, vars map[string]any) (any, error) {
	ruta, err := interpolarRuta(o.Ruta, vars)
	if err != nil {
		return nil, err
	}
	u, err := unirURL(f.base, ruta)
	if err != nil {
		return nil, err
	}
	if len(o.Consulta) > 0 {
		q := u.Query()
		for _, k := range ordenadas(o.Consulta) {
			if s := interpolar(o.Consulta[k], vars, nil); s != "" {
				q.Set(k, s)
			}
		}
		u.RawQuery = q.Encode()
	}
	metodo := strings.ToUpper(o.Metodo)
	if metodo == "" {
		metodo = http.MethodGet
	}
	var cuerpo io.Reader
	if o.Cuerpo != nil {
		b, err := json.Marshal(sustituir(o.Cuerpo, vars))
		if err != nil {
			return nil, err
		}
		cuerpo = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, metodo, u.String(), cuerpo)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	if cuerpo != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range f.cabeceras {
		req.Header.Set(k, v)
	}
	res, err := m.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("el sistema del municipio no respondió: %w", err)
	}
	defer res.Body.Close()
	b, err := leerTodo(res.Body)
	if err != nil {
		return nil, err
	}
	switch {
	case res.StatusCode == http.StatusNotFound:
		return nil, perfil.ErrNoEncontrado
	case res.StatusCode >= 300:
		return nil, fmt.Errorf("el sistema del municipio contestó %d", res.StatusCode)
	}
	var v any
	if len(bytes.TrimSpace(b)) > 0 {
		if err := json.Unmarshal(b, &v); err != nil {
			return nil, fmt.Errorf("respuesta no es JSON: %w", err)
		}
	}
	if o.Lista != "" && v != nil {
		l, ok := obtenerOK(v, o.Lista)
		if !ok {
			return nil, fmt.Errorf("%w: no tiene %q", errRespuestaInesperada, o.Lista)
		}
		v = l
	}
	return mapearValor(v, o.Campos), nil
}

// errRespuestaInesperada: el sistema contestó algo que no tiene la forma que
// dice el conector (por ejemplo, un objeto de error con 200).
var errRespuestaInesperada = errors.New("la respuesta del sistema del municipio no tiene la forma esperada")

// ---- SQL ----

func (m *Motor) consultar(ctx context.Context, db *sql.DB, q string, vars map[string]any) ([]any, error) {
	a, ok := m.sqls[q]
	if !ok {
		var err error
		if a, err = analizarSQL(q); err != nil {
			return nil, err
		}
	}
	args := make([]any, len(a.parametros))
	for i, p := range a.parametros {
		args[i] = obtener(vars, p)
	}
	rows, err := db.QueryContext(ctx, a.texto, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	cols, _ := rows.Columns()
	var out []any
	for rows.Next() {
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			return nil, err
		}
		fila := map[string]any{}
		for i, c := range cols {
			if b, ok := vals[i].([]byte); ok {
				vals[i] = string(b)
			}
			fila[strings.ToLower(c)] = vals[i]
		}
		out = append(out, fila)
		if len(out) > maxFilas {
			return nil, errDemasiadasFilas
		}
	}
	return out, rows.Err()
}

// maxFilas es lo más que devuelve una consulta del conector.
const maxFilas = 1000

var errDemasiadasFilas = errors.New("la consulta a la base del municipio devolvió demasiadas filas")

func (m *Motor) sql(ctx context.Context, db *sql.DB, o Operacion, vars map[string]any) (any, error) {
	filas, err := m.consultar(ctx, db, o.SQL, vars)
	if err != nil {
		return nil, fmt.Errorf("consulta a la base del municipio: %w", err)
	}
	for _, f := range filas {
		fila := f.(map[string]any)
		ctxVars := map[string]any{}
		for k, v := range vars {
			ctxVars[k] = v
		}
		for k, v := range fila {
			ctxVars[k] = v
		}
		for campo, q := range o.Detalle {
			sub, err := m.consultar(ctx, db, q, ctxVars)
			if err != nil {
				return nil, fmt.Errorf("detalle %s: %w", campo, err)
			}
			if sub == nil {
				sub = []any{}
			}
			fila[campo] = sub
		}
	}
	res := mapearValor(toAny(filas), o.Campos)
	return res, nil
}

func toAny(l []any) any {
	if l == nil {
		return []any{}
	}
	return l
}

// ---- HTML ----

func (m *Motor) html(ctx context.Context, f fuenteLista, o Operacion, vars map[string]any) (any, error) {
	ruta, err := interpolarRuta(o.Pagina, vars)
	if err != nil {
		return nil, err
	}
	u, err := unirURL(f.base, ruta)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, err
	}
	res, err := m.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("el portal del municipio no respondió: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusNotFound {
		return nil, perfil.ErrNoEncontrado
	}
	if res.StatusCode >= 300 {
		return nil, fmt.Errorf("el portal del municipio contestó %d", res.StatusCode)
	}
	b, err := leerTodo(res.Body)
	if err != nil {
		return nil, err
	}
	doc, err := goquery.NewDocumentFromReader(bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	extraer := func(sel *goquery.Selection) map[string]any {
		out := map[string]any{}
		for campo, c := range o.Campos {
			if c.Fijo != nil {
				out[campo] = c.Fijo
				continue
			}
			selector, attr, _ := strings.Cut(c.Ruta, "@")
			s := sel
			if selector != "" {
				s = sel.Find(selector).First()
			}
			var v string
			if attr != "" {
				v, _ = s.Attr(attr)
			} else {
				v = strings.Join(strings.Fields(s.Text()), " ")
			}
			if v == "" {
				continue // lo que no está en la página no se inventa
			}
			out[campo] = transformar(v, c)
		}
		return out
	}
	if o.Lista != "" {
		l := []any{}
		doc.Find(o.Lista).Each(func(_ int, s *goquery.Selection) {
			if it := extraer(s); conDatos(it, o.Campos) {
				l = append(l, it)
			}
		})
		return l, nil
	}
	return extraer(doc.Selection), nil
}

// ---- mapeo ----

func mapearValor(v any, campos map[string]Campo) any {
	switch x := v.(type) {
	case []any:
		out := make([]any, 0, len(x))
		for _, it := range x {
			m := mapearValor(it, campos)
			if mm, ok := m.(map[string]any); ok && len(campos) > 0 && !conDatos(mm, campos) {
				continue // ítem sin ningún dato del sistema: no se inventa
			}
			out = append(out, m)
		}
		return out
	case map[string]any:
		if len(campos) == 0 {
			return x
		}
		out := map[string]any{}
		for campo, c := range campos {
			if c.Fijo != nil {
				out[campo] = c.Fijo
				continue
			}
			if val := obtener(x, c.Ruta); val != nil {
				out[campo] = transformar(val, c)
			}
		}
		return out
	}
	return v
}

func transformar(v any, c Campo) any {
	if s, ok := v.(string); ok && c.Valores != nil {
		for _, k := range ordenadas(c.Valores) {
			if strings.EqualFold(strings.TrimSpace(s), k) {
				v = c.Valores[k]
				break
			}
		}
	}
	if s, ok := v.(string); ok && c.Separar != "" {
		l := []any{}
		for _, p := range strings.Split(s, c.Separar) {
			if p = strings.TrimSpace(p); p != "" {
				l = append(l, p)
			}
		}
		return l
	}
	switch c.Tipo {
	case "texto":
		if v == nil {
			return ""
		}
		return textoDe(v)
	case "bool":
		if b, ok := aBool(v); ok {
			return b
		}
		return false
	case "numero":
		if f, ok := aNumero(v); ok {
			return f
		}
	case "entero":
		if f, ok := aNumero(v); ok {
			return math.Trunc(f)
		}
	case "fecha":
		if s, ok := v.(string); ok {
			if f, ok := aFecha(s); ok {
				return f
			}
		}
	}
	return v
}

// conDatos dice si un ítem mapeado trae al menos un campo del sistema (no
// fijo). Un ítem sin nada es un "fantasma" y no se devuelve.
func conDatos(it map[string]any, campos map[string]Campo) bool {
	if len(campos) == 0 {
		return len(it) > 0
	}
	for k, c := range campos {
		if v, ok := it[k]; ok && c.Fijo == nil && v != nil && v != "" {
			return true
		}
	}
	return false
}

// obtener sigue una ruta con puntos ("solicitante.nom", "items.0.id").
// Las claves se comparan sin distinguir mayúsculas.
func obtener(v any, ruta string) any {
	x, _ := obtenerOK(v, ruta)
	return x
}

// obtenerOK es obtener, diciendo además si la ruta existe (aunque valga null).
func obtenerOK(v any, ruta string) (any, bool) {
	if ruta == "" || ruta == "." {
		return v, true
	}
	for _, p := range strings.Split(ruta, ".") {
		switch x := v.(type) {
		case map[string]any:
			nv, ok := x[p]
			if !ok {
				for _, k := range ordenadas(x) {
					if strings.EqualFold(k, p) {
						nv, ok = x[k], true
						break
					}
				}
			}
			if !ok {
				return nil, false
			}
			v = nv
		case []any:
			i, err := strconv.Atoi(p)
			if err != nil || i < 0 || i >= len(x) {
				return nil, false
			}
			v = x[i]
		default:
			return nil, false
		}
	}
	return v, true
}

var marcador = regexp.MustCompile(`\{\{\s*([a-zA-Z0-9_.]+)\s*\}\}`)

func interpolar(s string, vars map[string]any, escapar func(string) string) string {
	return marcador.ReplaceAllStringFunc(s, func(m string) string {
		v := obtener(vars, marcador.FindStringSubmatch(m)[1])
		if v == nil {
			return ""
		}
		t := textoDe(v)
		if escapar != nil {
			t = escapar(t)
		}
		return t
	})
}

// sustituir reemplaza los marcadores en un cuerpo JSON. Un texto que es solo
// "{{x}}" conserva el tipo original de x (número, objeto, etc.).
func sustituir(v any, vars map[string]any) any {
	switch x := v.(type) {
	case string:
		if m := marcador.FindStringSubmatch(x); m != nil && strings.TrimSpace(x) == m[0] {
			return obtener(vars, m[1])
		}
		return interpolar(x, vars, nil)
	case map[string]any:
		out := map[string]any{}
		for k, e := range x {
			out[k] = sustituir(e, vars)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = sustituir(e, vars)
		}
		return out
	}
	return v
}
