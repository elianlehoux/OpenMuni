package adaptador

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/PuerkitoBio/goquery"
	_ "modernc.org/sqlite"

	"openmuni/internal/perfil"
)

// Motor ejecuta las operaciones de un conector.
type Motor struct {
	c    *Conector
	http *http.Client
	dbs  map[string]*sql.DB
}

// NuevoMotor abre las fuentes de un conector.
func NuevoMotor(c *Conector, cliente *http.Client) (*Motor, error) {
	if cliente == nil {
		cliente = &http.Client{Timeout: 15 * time.Second}
	}
	m := &Motor{c: c, http: cliente, dbs: map[string]*sql.DB{}}
	for n, f := range c.Fuentes {
		if f.Tipo != "sql" {
			continue
		}
		dsn := os.ExpandEnv(f.DSN)
		// Doble seguro: además de aceptar solo SELECT, la conexión es de solo lectura.
		sep := "?"
		if strings.Contains(dsn, "?") {
			sep = "&"
		}
		db, err := sql.Open("sqlite", dsn+sep+"_pragma=query_only(1)")
		if err != nil {
			m.Cerrar()
			return nil, fmt.Errorf("fuente %s: %w", n, err)
		}
		m.dbs[n] = db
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
	f := m.c.Fuentes[o.Fuente]
	if f.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, f.Timeout)
		defer cancel()
	}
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

func (m *Motor) rest(ctx context.Context, f Fuente, o Operacion, vars map[string]any) (any, error) {
	u := strings.TrimRight(os.ExpandEnv(f.Base), "/") + interpolar(o.Ruta, vars, url.PathEscape)
	if len(o.Consulta) > 0 {
		q := url.Values{}
		for k, v := range o.Consulta {
			if s := interpolar(v, vars, nil); s != "" {
				q.Set(k, s)
			}
		}
		if len(q) > 0 {
			u += "?" + q.Encode()
		}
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
	req, err := http.NewRequestWithContext(ctx, metodo, u, cuerpo)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	if cuerpo != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range f.Cabeceras {
		req.Header.Set(k, os.ExpandEnv(v))
	}
	res, err := m.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("el sistema del municipio no respondió: %w", err)
	}
	defer res.Body.Close()
	b, err := io.ReadAll(io.LimitReader(res.Body, 4<<20))
	if err != nil {
		return nil, err
	}
	switch {
	case res.StatusCode == http.StatusNotFound:
		return nil, perfil.ErrNoEncontrado
	case res.StatusCode >= 400:
		return nil, fmt.Errorf("el sistema del municipio contestó %d", res.StatusCode)
	}
	var v any
	if len(bytes.TrimSpace(b)) > 0 {
		if err := json.Unmarshal(b, &v); err != nil {
			return nil, fmt.Errorf("respuesta no es JSON: %w", err)
		}
	}
	if o.Lista != "" {
		v = obtener(v, o.Lista)
	}
	return mapearValor(v, o.Campos), nil
}

// ---- SQL ----

var paramSQL = regexp.MustCompile(`:([a-zA-Z_][a-zA-Z0-9_.]*)`)

func (m *Motor) consultar(ctx context.Context, db *sql.DB, q string, vars map[string]any) ([]any, error) {
	var args []any
	q = paramSQL.ReplaceAllStringFunc(q, func(s string) string {
		args = append(args, obtener(vars, s[1:]))
		return "?"
	})
	rows, err := db.QueryContext(ctx, q, args...)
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
	}
	return out, rows.Err()
}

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

func (m *Motor) html(ctx context.Context, f Fuente, o Operacion, vars map[string]any) (any, error) {
	u := strings.TrimRight(os.ExpandEnv(f.Base), "/") + interpolar(o.Pagina, vars, url.PathEscape)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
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
	if res.StatusCode >= 400 {
		return nil, fmt.Errorf("el portal del municipio contestó %d", res.StatusCode)
	}
	doc, err := goquery.NewDocumentFromReader(io.LimitReader(res.Body, 4<<20))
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
			out[campo] = transformar(v, c)
		}
		return out
	}
	if o.Lista != "" {
		l := []any{}
		doc.Find(o.Lista).Each(func(_ int, s *goquery.Selection) { l = append(l, extraer(s)) })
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
			out = append(out, mapearValor(it, campos))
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
		for k, nuevo := range c.Valores {
			if strings.EqualFold(strings.TrimSpace(s), k) {
				v = nuevo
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
		if f, ok := v.(float64); ok {
			return strconv.FormatFloat(f, 'f', -1, 64)
		}
		return fmt.Sprint(v)
	case "bool":
		switch x := v.(type) {
		case bool:
			return x
		case int64:
			return x != 0
		case float64:
			return x != 0
		case string:
			switch strings.ToLower(strings.TrimSpace(x)) {
			case "1", "s", "si", "sí", "y", "yes", "true", "verdadero", "t":
				return true
			}
			return false
		}
	case "numero":
		if s, ok := v.(string); ok {
			if f, err := strconv.ParseFloat(strings.TrimSpace(s), 64); err == nil {
				return f
			}
		}
	}
	return v
}

// obtener sigue una ruta con puntos ("solicitante.nom", "items.0.id").
// Las claves se comparan sin distinguir mayúsculas.
func obtener(v any, ruta string) any {
	if ruta == "" || ruta == "." {
		return v
	}
	for _, p := range strings.Split(ruta, ".") {
		switch x := v.(type) {
		case map[string]any:
			nv, ok := x[p]
			if !ok {
				for k, kv := range x {
					if strings.EqualFold(k, p) {
						nv, ok = kv, true
						break
					}
				}
			}
			if !ok {
				return nil
			}
			v = nv
		case []any:
			i, err := strconv.Atoi(p)
			if err != nil || i < 0 || i >= len(x) {
				return nil
			}
			v = x[i]
		default:
			return nil
		}
	}
	return v
}

var marcador = regexp.MustCompile(`\{\{\s*([a-zA-Z0-9_.]+)\s*\}\}`)

func interpolar(s string, vars map[string]any, escapar func(string) string) string {
	return marcador.ReplaceAllStringFunc(s, func(m string) string {
		v := obtener(vars, marcador.FindStringSubmatch(m)[1])
		if v == nil {
			return ""
		}
		t := fmt.Sprint(v)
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
