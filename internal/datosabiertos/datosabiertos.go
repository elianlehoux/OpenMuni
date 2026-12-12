// Package datosabiertos publica conjuntos de datos abiertos de un organismo:
// un catálogo DCAT-AP simplificado en JSON (GET /datos/) y cada conjunto en
// CSV y JSON (GET /datos/{id}.csv, /datos/{id}.json), con licencia
// Creative Commons Atribución 4.0.
//
// El paquete no sabe de dónde salen los datos: los pide a una Fuente. Como
// defensa en profundidad, rechaza (al armar el handler) cualquier conjunto
// con columnas que suelen tener datos personales (nombre, DNI, email,
// teléfono, descripción libre, etc.): anonimizar es trabajo de la Fuente,
// pero una columna mal elegida no llega a publicarse.
package datosabiertos

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Licencia de todos los conjuntos.
const (
	Licencia       = "https://creativecommons.org/licenses/by/4.0/"
	NombreLicencia = "Creative Commons Atribución 4.0 Internacional (CC BY 4.0)"
	// Prefijo de las rutas.
	Prefijo = "/datos/"
)

// Tipos de columna.
const (
	Texto  = "texto"
	Entero = "entero"
	Numero = "numero"
	Fecha  = "fecha" // AAAA-MM-DD
	Logico = "logico"
)

// Columna de un conjunto.
type Columna struct {
	Nombre      string `json:"nombre"`
	Tipo        string `json:"tipo"`
	Descripcion string `json:"descripcion"`
}

// Conjunto describe un conjunto de datos.
type Conjunto struct {
	ID          string    `json:"identifier"`
	Titulo      string    `json:"title"`
	Descripcion string    `json:"description"`
	Palabras    []string  `json:"keyword,omitempty"`
	Tema        string    `json:"theme,omitempty"`
	Frecuencia  string    `json:"accrualPeriodicity,omitempty"` // ISO 8601: R/P1D, R/P1W...
	Columnas    []Columna `json:"columns"`
}

// Organismo que publica.
type Organismo struct {
	Nombre   string
	ID       string
	Contacto string // email institucional (opcional)
	Web      string // página del organismo (opcional)
}

// Fuente entrega los conjuntos y sus filas (valores como texto, en el
// orden de las columnas; vacío es dato faltante).
type Fuente interface {
	Organismo() Organismo
	Conjuntos() []Conjunto
	Filas(ctx context.Context, id string) ([][]string, error)
}

// Opciones del handler.
type Opciones struct {
	// URLBase pública (https://muni.gob.ar) para los enlaces del catálogo.
	// Vacía: se arma con el Host del pedido.
	URLBase string
	Ahora   func() time.Time
	Log     *slog.Logger
}

// columnasProhibidas: nombres (plegados a minúsculas) que no se publican.
var columnasProhibidas = []string{
	"nombre_vecino", "vecino", "titular", "apellido", "nombre_apellido", "dni", "cuit", "cuil", "documento",
	"email", "correo", "mail", "telefono", "celular", "descripcion", "detalle", "comentario", "observaciones",
	"direccion_exacta", "domicilio", "clave", "clave_hash", "token", "ip",
}

var idValido = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,59}$`)

// Validar controla un conjunto: id, tipos y columnas sin datos personales.
func Validar(c Conjunto) error {
	if !idValido.MatchString(c.ID) {
		return fmt.Errorf("conjunto %q: el id tiene que ser minúsculas, números, - o _", c.ID)
	}
	if c.Titulo == "" || len(c.Columnas) == 0 {
		return fmt.Errorf("conjunto %q: falta el título o las columnas", c.ID)
	}
	vistas := map[string]bool{}
	for _, col := range c.Columnas {
		n := strings.ToLower(col.Nombre)
		if slices.Contains(columnasProhibidas, n) {
			return fmt.Errorf("conjunto %q: la columna %q puede tener datos personales y no se publica", c.ID, col.Nombre)
		}
		if vistas[n] || n == "" {
			return fmt.Errorf("conjunto %q: columna %q vacía o repetida", c.ID, col.Nombre)
		}
		vistas[n] = true
		switch col.Tipo {
		case Texto, Entero, Numero, Fecha, Logico:
		default:
			return fmt.Errorf("conjunto %q: tipo %q de la columna %q desconocido", c.ID, col.Tipo, col.Nombre)
		}
	}
	return nil
}

// Handler sirve el catálogo y los conjuntos. Entra en pánico si algún
// conjunto no pasa Validar (es un error de programación, no del pedido).
func Handler(f Fuente, op Opciones) http.Handler {
	if op.Ahora == nil {
		op.Ahora = time.Now
	}
	if op.Log == nil {
		op.Log = slog.Default()
	}
	conj := map[string]Conjunto{}
	for _, c := range f.Conjuntos() {
		if err := Validar(c); err != nil {
			panic("datosabiertos: " + err.Error())
		}
		conj[c.ID] = c
	}
	h := &handler{f: f, op: op, conj: conj}
	m := http.NewServeMux()
	m.HandleFunc("GET /datos/{$}", h.catalogo)
	m.HandleFunc("GET /datos/catalogo.json", h.catalogo)
	m.HandleFunc("GET /datos/{archivo}", h.conjunto)
	m.HandleFunc("/datos/", func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "no existe; el catálogo está en /datos/", http.StatusNotFound)
	})
	return m
}

type handler struct {
	f    Fuente
	op   Opciones
	conj map[string]Conjunto
}

func (h *handler) base(r *http.Request) string {
	if h.op.URLBase != "" {
		return strings.TrimRight(h.op.URLBase, "/")
	}
	esquema := "http"
	if r.TLS != nil {
		esquema = "https"
	}
	return esquema + "://" + r.Host
}

// Distribucion de un conjunto (DCAT).
type Distribucion struct {
	Titulo    string `json:"title"`
	Formato   string `json:"format"`
	TipoMedio string `json:"mediaType"`
	URL       string `json:"downloadURL"`
	Licencia  string `json:"license"`
}

// ConjuntoDCAT es un conjunto como aparece en el catálogo.
type ConjuntoDCAT struct {
	Conjunto
	Licencia      string         `json:"license"`
	Editor        Agente         `json:"publisher"`
	Modificado    string         `json:"modified"`
	Idioma        string         `json:"language"`
	Distribucion  []Distribucion `json:"distribution"`
	Espacial      string         `json:"spatial,omitempty"`
	PuntoContacto *Contacto      `json:"contactPoint,omitempty"`
}

// Agente que publica.
type Agente struct {
	Nombre string `json:"name"`
	Mbox   string `json:"mbox,omitempty"`
}

// Contacto del catálogo.
type Contacto struct {
	Nombre string `json:"fn"`
	Email  string `json:"hasEmail"`
}

// Catalogo DCAT-AP simplificado.
type Catalogo struct {
	Tipo        string         `json:"@type"`
	Titulo      string         `json:"title"`
	Descripcion string         `json:"description"`
	Editor      Agente         `json:"publisher"`
	Licencia    string         `json:"license"`
	NombreLic   string         `json:"license_title"`
	Idioma      string         `json:"language"`
	Modificado  string         `json:"modified"`
	Pagina      string         `json:"homepage,omitempty"`
	Conjuntos   []ConjuntoDCAT `json:"dataset"`
}

func (h *handler) catalogo(w http.ResponseWriter, r *http.Request) {
	o := h.f.Organismo()
	base := h.base(r)
	hoy := h.op.Ahora().Format("2006-01-02")
	ed := Agente{Nombre: o.Nombre}
	var pc *Contacto
	if o.Contacto != "" {
		ed.Mbox = "mailto:" + o.Contacto
		pc = &Contacto{Nombre: o.Nombre, Email: "mailto:" + o.Contacto}
	}
	cat := Catalogo{Tipo: "dcat:Catalog", Titulo: "Datos abiertos de " + o.Nombre,
		Descripcion: "Conjuntos de datos publicados por " + o.Nombre + " sin datos personales. Reutilizalos citando la fuente.",
		Editor:      ed, Licencia: Licencia, NombreLic: NombreLicencia, Idioma: "es", Modificado: hoy, Pagina: o.Web}
	ids := make([]string, 0, len(h.conj))
	for id := range h.conj {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	for _, id := range ids {
		c := h.conj[id]
		cat.Conjuntos = append(cat.Conjuntos, ConjuntoDCAT{Conjunto: c, Licencia: Licencia, Editor: ed, Modificado: hoy,
			Idioma: "es", Espacial: o.Nombre, PuntoContacto: pc, Distribucion: []Distribucion{
				{Titulo: c.Titulo + " (CSV)", Formato: "CSV", TipoMedio: "text/csv", URL: base + Prefijo + id + ".csv", Licencia: Licencia},
				{Titulo: c.Titulo + " (JSON)", Formato: "JSON", TipoMedio: "application/json", URL: base + Prefijo + id + ".json", Licencia: Licencia},
			}})
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "public, max-age=3600")
	w.Header().Set("Access-Control-Allow-Origin", "*")
	_ = json.NewEncoder(w).Encode(cat)
}

// Respuesta JSON de un conjunto.
type Respuesta struct {
	Conjunto   string           `json:"conjunto"`
	Titulo     string           `json:"titulo"`
	Licencia   string           `json:"licencia"`
	Atribucion string           `json:"atribucion"`
	Generado   string           `json:"generado"`
	Columnas   []Columna        `json:"columnas"`
	Datos      []map[string]any `json:"datos"`
}

func (h *handler) conjunto(w http.ResponseWriter, r *http.Request) {
	id, formato, ok := strings.Cut(r.PathValue("archivo"), ".")
	c, existe := h.conj[id]
	if !ok || !existe || (formato != "csv" && formato != "json") {
		http.Error(w, "no existe ese conjunto; el catálogo está en /datos/", http.StatusNotFound)
		return
	}
	filas, err := h.f.Filas(r.Context(), id)
	if err != nil {
		h.op.Log.ErrorContext(r.Context(), "datos abiertos: no se pudo armar el conjunto", "conjunto", id, "error", err)
		http.Error(w, "no se pudo armar el conjunto; probá más tarde", http.StatusInternalServerError)
		return
	}
	for i, f := range filas {
		if len(f) != len(c.Columnas) {
			h.op.Log.ErrorContext(r.Context(), "datos abiertos: fila con columnas de más o de menos", "conjunto", id, "fila", i)
			http.Error(w, "no se pudo armar el conjunto; probá más tarde", http.StatusInternalServerError)
			return
		}
	}
	o := h.f.Organismo()
	w.Header().Set("Cache-Control", "public, max-age=3600")
	w.Header().Set("Access-Control-Allow-Origin", "*")
	if formato == "csv" {
		w.Header().Set("Content-Type", "text/csv; charset=utf-8")
		w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s.csv"`, id))
		escribirCSV(w, c, filas)
		return
	}
	out := Respuesta{Conjunto: id, Titulo: c.Titulo, Licencia: Licencia, Atribucion: "Fuente: " + o.Nombre + ". " + NombreLicencia + ".",
		Generado: h.op.Ahora().Format(time.RFC3339), Columnas: c.Columnas, Datos: make([]map[string]any, 0, len(filas))}
	for _, f := range filas {
		m := make(map[string]any, len(f))
		for j, col := range c.Columnas {
			m[col.Nombre] = valorJSON(col.Tipo, f[j])
		}
		out.Datos = append(out.Datos, m)
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(out)
}

// valorJSON tipa el valor: números como números, lógicos como booleanos,
// vacío como null.
func valorJSON(tipo, v string) any {
	if v == "" {
		return nil
	}
	switch tipo {
	case Entero, Numero:
		return json.Number(v)
	case Logico:
		return v == "true" || v == "si" || v == "1"
	}
	return v
}

// escribirCSV escribe el conjunto en CSV (RFC 4180, UTF-8 con encabezado).
// Los textos que empiezan con =, +, - o @ llevan un apóstrofo delante para
// que una planilla no los ejecute como fórmula.
func escribirCSV(w http.ResponseWriter, c Conjunto, filas [][]string) {
	cw := csv.NewWriter(w)
	enc := make([]string, len(c.Columnas))
	for i, col := range c.Columnas {
		enc[i] = col.Nombre
	}
	_ = cw.Write(enc)
	fila := make([]string, len(c.Columnas))
	for _, f := range filas {
		for j, col := range c.Columnas {
			v := f[j]
			if col.Tipo == Texto && v != "" && strings.ContainsRune("=+-@\t\r", rune(v[0])) {
				v = "'" + v
			}
			fila[j] = v
		}
		_ = cw.Write(fila)
	}
	cw.Flush()
}
