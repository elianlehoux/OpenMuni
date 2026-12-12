// Package observabilidad junta lo que necesita operar OpenMuni en
// producción sin dependencias nuevas: registro (log/slog) en JSON con id de
// pedido y datos personales enmascarados, métricas en el formato de texto de
// Prometheus escritas a mano, chequeos de vida (/salud) y de servicio
// (/listo), y middlewares para HTTP y para el servidor MCP.
//
// Nada de lo que sale de acá lleva datos de vecinos: las rutas se registran
// por patrón ("GET /api/v1/reclamos/{numero}") y nunca con la URL real, los
// nombres de herramientas son los del perfil y los textos de los logs pasan
// por el enmascarado de DNI, CUIT, email y teléfono.
package observabilidad

import (
	"fmt"
	"io"
	"math"
	"slices"
	"strconv"
	"strings"
	"sync"
)

// maxSeries acota las combinaciones de etiquetas por métrica: lo que pase
// de ese número se cuenta bajo el valor "otra", así una herramienta o una
// ruta inventada por un cliente no hace crecer la memoria sin límite.
const maxSeries = 512

// valorDesborde reemplaza los valores de etiqueta que no entran.
const valorDesborde = "otra"

// LimitesLatencia son los límites (en segundos) de los histogramas de
// latencia: de 5 ms a 30 s, que cubren desde una lectura local hasta una
// escritura lenta en un sistema viejo.
var LimitesLatencia = []float64{0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30}

// familia es una métrica con sus series, lista para escribirse.
type familia interface {
	escribir(w io.Writer) error
	nombreFamilia() string
}

// Registro guarda las métricas de un proceso y las escribe en el formato
// de texto de Prometheus (versión 0.0.4).
type Registro struct {
	mu       sync.Mutex
	familias []familia
}

// NuevoRegistro crea un registro vacío.
func NuevoRegistro() *Registro { return &Registro{} }

func (r *Registro) agregar(f familia) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, x := range r.familias {
		if x.nombreFamilia() == f.nombreFamilia() {
			panic("observabilidad: métrica repetida " + f.nombreFamilia())
		}
	}
	r.familias = append(r.familias, f)
}

// Escribir vuelca todas las métricas, ordenadas por nombre.
func (r *Registro) Escribir(w io.Writer) error {
	r.mu.Lock()
	fs := slices.Clone(r.familias)
	r.mu.Unlock()
	slices.SortFunc(fs, func(a, b familia) int { return strings.Compare(a.nombreFamilia(), b.nombreFamilia()) })
	for _, f := range fs {
		if err := f.escribir(w); err != nil {
			return err
		}
	}
	return nil
}

// ---- contador ----

// Contador es un contador con etiquetas (solo sube).
type Contador struct {
	nombre, ayuda string
	etiquetas     []string
	mu            sync.Mutex
	series        map[string]*serieContador
}

type serieContador struct {
	valores []string
	valor   float64
}

// Contador registra un contador nuevo.
func (r *Registro) Contador(nombre, ayuda string, etiquetas ...string) *Contador {
	validarNombre(nombre, etiquetas)
	c := &Contador{nombre: nombre, ayuda: ayuda, etiquetas: etiquetas, series: map[string]*serieContador{}}
	r.agregar(c)
	return c
}

// Sumar suma v (que tiene que ser positivo) a la serie de esos valores de
// etiqueta, en el mismo orden en que se declararon.
func (c *Contador) Sumar(v float64, valores ...string) {
	if v < 0 || math.IsNaN(v) {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	s := serieDe(c.series, c.etiquetas, valores, func(vs []string) *serieContador { return &serieContador{valores: vs} })
	s.valor += v
}

// Inc suma uno.
func (c *Contador) Inc(valores ...string) { c.Sumar(1, valores...) }

// Valor devuelve el valor actual de una serie (para pruebas).
func (c *Contador) Valor(valores ...string) float64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	if s, ok := c.series[clave(valores)]; ok {
		return s.valor
	}
	return 0
}

func (c *Contador) nombreFamilia() string { return c.nombre }

func (c *Contador) escribir(w io.Writer) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	var b strings.Builder
	cabecera(&b, c.nombre, c.ayuda, "counter")
	for _, k := range clavesOrdenadas(c.series) {
		s := c.series[k]
		b.WriteString(c.nombre)
		b.WriteString(etiquetasTexto(c.etiquetas, s.valores, "", ""))
		b.WriteByte(' ')
		b.WriteString(numero(s.valor))
		b.WriteByte('\n')
	}
	_, err := io.WriteString(w, b.String())
	return err
}

// ---- medidor ----

// Medidor es un valor que sube y baja, leído en el momento de escribir.
type Medidor struct {
	nombre, ayuda string
	etiquetas     []string
	leer          func() []Medida
}

// Medida es una serie de un Medidor.
type Medida struct {
	Valores []string
	Valor   float64
}

// Medidor registra un medidor cuyo valor se calcula con leer cada vez que
// se escriben las métricas.
func (r *Registro) Medidor(nombre, ayuda string, leer func() []Medida, etiquetas ...string) *Medidor {
	validarNombre(nombre, etiquetas)
	m := &Medidor{nombre: nombre, ayuda: ayuda, etiquetas: etiquetas, leer: leer}
	r.agregar(m)
	return m
}

func (m *Medidor) nombreFamilia() string { return m.nombre }

func (m *Medidor) escribir(w io.Writer) error {
	var b strings.Builder
	cabecera(&b, m.nombre, m.ayuda, "gauge")
	ms := m.leer()
	slices.SortFunc(ms, func(a, b Medida) int { return strings.Compare(clave(a.Valores), clave(b.Valores)) })
	for _, x := range ms {
		if len(x.Valores) != len(m.etiquetas) {
			continue
		}
		b.WriteString(m.nombre)
		b.WriteString(etiquetasTexto(m.etiquetas, x.Valores, "", ""))
		b.WriteByte(' ')
		b.WriteString(numero(x.Valor))
		b.WriteByte('\n')
	}
	_, err := io.WriteString(w, b.String())
	return err
}

// ---- histograma ----

// Histograma cuenta observaciones en baldes acumulativos.
type Histograma struct {
	nombre, ayuda string
	etiquetas     []string
	limites       []float64
	mu            sync.Mutex
	series        map[string]*serieHistograma
}

type serieHistograma struct {
	valores []string
	baldes  []uint64 // no acumulativos; el último es +Inf
	suma    float64
	cuenta  uint64
}

// Histograma registra un histograma con los límites dados (en orden
// creciente; +Inf se agrega solo).
func (r *Registro) Histograma(nombre, ayuda string, limites []float64, etiquetas ...string) *Histograma {
	validarNombre(nombre, etiquetas)
	if !slices.IsSorted(limites) || len(limites) == 0 {
		panic("observabilidad: límites del histograma " + nombre + " vacíos o desordenados")
	}
	h := &Histograma{nombre: nombre, ayuda: ayuda, etiquetas: etiquetas, limites: slices.Clone(limites),
		series: map[string]*serieHistograma{}}
	r.agregar(h)
	return h
}

// Observar anota una observación v en la serie de esos valores de etiqueta.
func (h *Histograma) Observar(v float64, valores ...string) {
	if math.IsNaN(v) {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	s := serieDe(h.series, h.etiquetas, valores, func(vs []string) *serieHistograma {
		return &serieHistograma{valores: vs, baldes: make([]uint64, len(h.limites)+1)}
	})
	i, _ := slices.BinarySearch(h.limites, v)
	s.baldes[i]++
	s.suma += v
	s.cuenta++
}

// Cuenta devuelve cuántas observaciones tiene una serie (para pruebas).
func (h *Histograma) Cuenta(valores ...string) uint64 {
	h.mu.Lock()
	defer h.mu.Unlock()
	if s, ok := h.series[clave(valores)]; ok {
		return s.cuenta
	}
	return 0
}

func (h *Histograma) nombreFamilia() string { return h.nombre }

func (h *Histograma) escribir(w io.Writer) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	var b strings.Builder
	cabecera(&b, h.nombre, h.ayuda, "histogram")
	for _, k := range clavesOrdenadas(h.series) {
		s := h.series[k]
		var acum uint64
		for i, n := range s.baldes {
			acum += n
			le := "+Inf"
			if i < len(h.limites) {
				le = numero(h.limites[i])
			}
			b.WriteString(h.nombre + "_bucket")
			b.WriteString(etiquetasTexto(h.etiquetas, s.valores, "le", le))
			b.WriteString(" " + strconv.FormatUint(acum, 10) + "\n")
		}
		et := etiquetasTexto(h.etiquetas, s.valores, "", "")
		b.WriteString(h.nombre + "_sum" + et + " " + numero(s.suma) + "\n")
		b.WriteString(h.nombre + "_count" + et + " " + strconv.FormatUint(s.cuenta, 10) + "\n")
	}
	_, err := io.WriteString(w, b.String())
	return err
}

// ---- utilidades del formato ----

// serieDe busca (o crea, si hay lugar) la serie de esos valores. Si faltan
// valores se completan vacíos; si sobran, se ignoran.
func serieDe[S any](series map[string]*S, etiquetas, valores []string, nueva func([]string) *S) *S {
	vs := make([]string, len(etiquetas))
	copy(vs, valores)
	k := clave(vs)
	if s, ok := series[k]; ok {
		return s
	}
	if len(series) >= maxSeries {
		for i := range vs {
			vs[i] = valorDesborde
		}
		k = clave(vs)
		if s, ok := series[k]; ok {
			return s
		}
	}
	s := nueva(vs)
	series[k] = s
	return s
}

func clave(valores []string) string { return strings.Join(valores, "\x00") }

func clavesOrdenadas[S any](m map[string]*S) []string {
	ks := make([]string, 0, len(m))
	for k := range m {
		ks = append(ks, k)
	}
	slices.Sort(ks)
	return ks
}

func cabecera(b *strings.Builder, nombre, ayuda, tipo string) {
	fmt.Fprintf(b, "# HELP %s %s\n# TYPE %s %s\n", nombre, escaparAyuda(ayuda), nombre, tipo)
}

// etiquetasTexto arma {a="x",b="y"} (con una etiqueta extra opcional, como
// le en los baldes del histograma).
func etiquetasTexto(nombres, valores []string, extra, valorExtra string) string {
	if len(nombres) == 0 && extra == "" {
		return ""
	}
	var b strings.Builder
	b.WriteByte('{')
	for i, n := range nombres {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(n + `="` + escaparValor(valores[i]) + `"`)
	}
	if extra != "" {
		if len(nombres) > 0 {
			b.WriteByte(',')
		}
		b.WriteString(extra + `="` + escaparValor(valorExtra) + `"`)
	}
	b.WriteByte('}')
	return b.String()
}

func escaparValor(s string) string {
	return strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`).Replace(s)
}

func escaparAyuda(s string) string {
	return strings.NewReplacer(`\`, `\\`, "\n", `\n`).Replace(s)
}

func numero(v float64) string {
	switch {
	case math.IsInf(v, 1):
		return "+Inf"
	case math.IsInf(v, -1):
		return "-Inf"
	}
	return strconv.FormatFloat(v, 'g', -1, 64)
}

// validarNombre exige nombres de métrica y de etiqueta válidos para
// Prometheus ([a-zA-Z_:][a-zA-Z0-9_:]* y sin ":" en las etiquetas).
func validarNombre(nombre string, etiquetas []string) {
	ok := func(s string, dosPuntos bool) bool {
		if s == "" {
			return false
		}
		for i, r := range s {
			switch {
			case r == '_' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z':
			case r == ':' && dosPuntos:
			case r >= '0' && r <= '9' && i > 0:
			default:
				return false
			}
		}
		return true
	}
	if !ok(nombre, true) {
		panic("observabilidad: nombre de métrica inválido " + strconv.Quote(nombre))
	}
	for _, e := range etiquetas {
		if !ok(e, false) || e == "le" || strings.HasPrefix(e, "__") {
			panic("observabilidad: etiqueta inválida " + strconv.Quote(e) + " en " + nombre)
		}
	}
}
