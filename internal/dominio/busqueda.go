package dominio

import (
	"bufio"
	_ "embed"
	"sort"
	"strings"
)

// Búsqueda tolerante de trámites: no exige que estén todas las palabras,
// suma puntos por cada coincidencia (más si es en el nombre), entiende
// plurales, acentos, variantes de una misma palabra y los sinónimos con los
// que la gente nombra los trámites ("carnet" por licencia de conducir). La
// usan la plataforma y cualquier backend que quiera ordenar su catálogo.

//go:embed sinonimos.txt
var sinonimosTxt string

// sinonimo es una regla del archivo: si están todos los términos de
// expresion en la consulta, se suman los términos de agrega.
type sinonimo struct {
	expresion []string
	agrega    []string
}

var sinonimos = cargarSinonimos(sinonimosTxt)

func cargarSinonimos(txt string) []sinonimo {
	var out []sinonimo
	sc := bufio.NewScanner(strings.NewReader(txt))
	for sc.Scan() {
		l := strings.TrimSpace(sc.Text())
		if l == "" || strings.HasPrefix(l, "#") {
			continue
		}
		izq, der, ok := strings.Cut(l, "=")
		if !ok {
			panic("dominio: línea de sinónimos sin '=': " + l)
		}
		agrega := Terminos(der)
		for _, e := range strings.Split(izq, ",") {
			if t := Terminos(e); len(t) > 0 {
				out = append(out, sinonimo{expresion: t, agrega: agrega})
			}
		}
	}
	return out
}

// Documento es lo que se indexa de un trámite.
type Documento struct {
	Nombre      string
	Area        string
	Descripcion string
	Palabras    []string
}

// Resultado de Puntuar: la posición del documento en la lista y su puntaje.
type Resultado struct {
	Indice  int
	Puntaje float64
}

// Pesos de cada parte del documento y de las palabras que suma un sinónimo.
const (
	pesoNombre      = 3
	pesoPalabras    = 2
	pesoArea        = 1.5
	pesoDescripcion = 1
	pesoSinonimo    = 0.9
	// Un resultado tiene que tener al menos esta fracción del puntaje del
	// mejor para aparecer: corta el ruido de coincidencias sueltas.
	cortePuntaje = 0.35
)

type campoIndice struct {
	terminos []string
	peso     float64
}

type alternativa struct {
	termino string
	peso    float64
}

// expandir devuelve, por cada término de la consulta, las palabras que lo
// representan: el término mismo y lo que suman los sinónimos que aplican.
func expandir(consulta string) [][]alternativa {
	q := Terminos(consulta)
	grupos := make([][]alternativa, len(q))
	for i, t := range q {
		grupos[i] = []alternativa{{t, 1}}
	}
	for _, s := range sinonimos {
		primero := -1
		todos := true
		for _, e := range s.expresion {
			j := indiceCoincidente(q, e)
			if j < 0 {
				todos = false
				break
			}
			if primero < 0 {
				primero = j
			}
		}
		if !todos {
			continue
		}
		for _, a := range s.agrega {
			grupos[primero] = append(grupos[primero], alternativa{a, pesoSinonimo})
		}
	}
	return grupos
}

func indiceCoincidente(q []string, e string) int {
	for i, t := range q {
		if t == e || (len(e) >= 5 && Coinciden(t, e)) {
			return i
		}
	}
	return -1
}

// Puntuar ordena los documentos según cuánto se parecen a la consulta. Una
// consulta sin palabras significativas ("de la") no filtra: devuelve nil y
// quien llama decide (la plataforma lista todo el catálogo).
func Puntuar(consulta string, docs []Documento) []Resultado {
	grupos := expandir(consulta)
	if len(grupos) == 0 {
		return nil
	}
	var res []Resultado
	mejor := 0.0
	for i, d := range docs {
		campos := []campoIndice{
			{Terminos(d.Nombre), pesoNombre},
			{Terminos(strings.Join(d.Palabras, " ")), pesoPalabras},
			{Terminos(d.Area), pesoArea},
			{Terminos(d.Descripcion), pesoDescripcion},
		}
		total, cubiertos := 0.0, 0
		for _, g := range grupos {
			p := puntajeGrupo(g, campos)
			if p > 0 {
				cubiertos++
			}
			total += p
		}
		if total == 0 {
			continue
		}
		// Premia cubrir toda la consulta, sin exigirlo.
		total *= 1 + float64(cubiertos)/float64(len(grupos))
		res = append(res, Resultado{Indice: i, Puntaje: total})
		mejor = max(mejor, total)
	}
	out := res[:0]
	for _, r := range res {
		if r.Puntaje >= mejor*cortePuntaje {
			out = append(out, r)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Puntaje > out[j].Puntaje })
	return out
}

func puntajeGrupo(g []alternativa, campos []campoIndice) float64 {
	mejor := 0.0
	for _, a := range g {
		for _, c := range campos {
			if a.peso*c.peso <= mejor {
				continue
			}
			for _, t := range c.terminos {
				if Coinciden(a.termino, t) {
					mejor = a.peso * c.peso
					break
				}
			}
		}
	}
	return mejor
}

// EscaparLike escapa los comodines de LIKE (% y _) y la barra, para usar con
// ESCAPE '\'.
func EscaparLike(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}
