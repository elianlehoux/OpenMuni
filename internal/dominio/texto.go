package dominio

import (
	"fmt"
	"strings"
	"time"
	"unicode"
)

var plegado = strings.NewReplacer(
	"á", "a", "é", "e", "í", "i", "ó", "o", "ú", "u", "ü", "u", "ñ", "n",
	"Á", "a", "É", "e", "Í", "i", "Ó", "o", "Ú", "u", "Ü", "u", "Ñ", "n",
	"à", "a", "è", "e", "ì", "i", "ò", "o", "ù", "u", "ç", "c")

// Plegar pasa a minúsculas, quita acentos y cambia todo lo que no es letra o
// número por un espacio. Sirve para comparar textos como los escribe la gente.
func Plegar(s string) string {
	s = plegado.Replace(strings.ToLower(s))
	var b strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		} else if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
		} else {
			b.WriteByte(' ')
		}
	}
	return strings.Join(strings.Fields(b.String()), " ")
}

// vacias son palabras que no aportan a una búsqueda de trámites.
var vacias = map[string]bool{}

func init() {
	for _, p := range strings.Fields(`a al algo alguna alguno ante como con cual cuando de del desde donde
		el ella ellos en entre era es esa ese eso esta este esto estoy fue ha hay hace hacer
		la las le les lo los me mi mis muy necesito necesitaria no nos o para pero por porque puedo
		que quiero quisiera saber se ser si sin sobre su sus tambien tengo tenia todo tu un una unos unas
		ya yo hola buenas buen dia tarde noche gracias favor quiero tramite tramites tramitar
		vengo voy ir hago puede podria debo deberia tendria`) {
		vacias[p] = true
	}
}

// EsVacia dice si una palabra plegada no aporta a una búsqueda ("de", "la",
// "quiero").
func EsVacia(p string) bool { return vacias[p] }

// ConsultaGeneral dice si una búsqueda no pide nada en particular: vacía o
// hecha solo de palabras vacías ("de la", "quiero hacer un trámite"). Una
// consulta de puros símbolos o letras sueltas ("___", "a_c") no es general:
// no encuentra nada.
func ConsultaGeneral(s string) bool {
	if strings.TrimSpace(s) == "" {
		return true
	}
	palabras := strings.Fields(Plegar(s))
	if len(palabras) == 0 {
		return false
	}
	for _, p := range palabras {
		if !vacias[p] {
			return false
		}
	}
	return true
}

// Raiz recorta los plurales más comunes del castellano: licencias → licencia,
// habilitaciones → habilitacion, luces → luz.
func Raiz(p string) string {
	switch {
	case len(p) > 4 && strings.HasSuffix(p, "ces"):
		return p[:len(p)-3] + "z"
	case len(p) > 5 && strings.HasSuffix(p, "ones"):
		return p[:len(p)-2]
	case len(p) > 4 && strings.HasSuffix(p, "es") && !strings.ContainsRune("aeiou", rune(p[len(p)-3])):
		return p[:len(p)-2]
	case len(p) > 3 && strings.HasSuffix(p, "s") && !strings.HasSuffix(p, "ss"):
		return p[:len(p)-1]
	}
	return p
}

// Terminos devuelve las palabras significativas de un texto, plegadas y en
// singular, sin palabras vacías ni repetidas.
func Terminos(s string) []string {
	var out []string
	vistos := map[string]bool{}
	for _, p := range strings.Fields(Plegar(s)) {
		if vacias[p] || len([]rune(p)) < 2 {
			continue
		}
		p = Raiz(p)
		if !vistos[p] {
			vistos[p] = true
			out = append(out, p)
		}
	}
	return out
}

// Coinciden dice si dos términos ya normalizados son la misma palabra o
// variantes de ella ("vencio" y "vencida", "castrar" y "castracion"): igual,
// o comparten un prefijo de al menos cinco letras que cubre casi toda la más
// corta.
func Coinciden(a, b string) bool {
	if a == b {
		return true
	}
	ra, rb := []rune(a), []rune(b)
	if len(ra) < 4 || len(rb) < 4 {
		return false
	}
	n := 0
	for n < len(ra) && n < len(rb) && ra[n] == rb[n] {
		n++
	}
	corta := min(len(ra), len(rb))
	return n >= 5 || (n == 4 && corta == 4) || (n >= 4 && n*10 >= corta*7)
}

// Distancia es la distancia de edición (Levenshtein) entre dos textos.
func Distancia(a, b string) int {
	ra, rb := []rune(a), []rune(b)
	prev := make([]int, len(rb)+1)
	cur := make([]int, len(rb)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(ra); i++ {
		cur[0] = i
		for j := 1; j <= len(rb); j++ {
			c := 1
			if ra[i-1] == rb[j-1] {
				c = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+c)
		}
		prev, cur = cur, prev
	}
	return prev[len(rb)]
}

// Parecido mide de 0 a 1 cuánto se parece una consulta a un texto, palabra a
// palabra, tolerando errores de tipeo. Sirve para sugerir cuando una búsqueda
// no encontró nada.
func Parecido(consulta, texto string) float64 {
	q, t := Terminos(consulta), Terminos(texto)
	if len(q) == 0 || len(t) == 0 {
		return 0
	}
	total := 0.0
	for _, a := range q {
		mejor := 0.0
		for _, b := range t {
			if Coinciden(a, b) {
				mejor = 1
				break
			}
			d := Distancia(a, b)
			l := max(len([]rune(a)), len([]rune(b)))
			if s := 1 - float64(d)/float64(l); s > mejor {
				mejor = s
			}
		}
		if mejor < 0.6 {
			mejor = 0
		}
		total += mejor
	}
	return total / float64(len(q))
}

var (
	diasSemana = []string{"domingo", "lunes", "martes", "miércoles", "jueves", "viernes", "sábado"}
	meses      = []string{"", "enero", "febrero", "marzo", "abril", "mayo", "junio", "julio", "agosto",
		"septiembre", "octubre", "noviembre", "diciembre"}
)

// FechaEnPalabras escribe una fecha y hora como se la diría a un vecino:
// "martes 15 de diciembre de 2026 a las 08:00".
func FechaEnPalabras(t time.Time) string {
	return fmt.Sprintf("%s %d de %s de %d a las %s", diasSemana[t.Weekday()], t.Day(), meses[t.Month()], t.Year(), t.Format("15:04"))
}

// DiaEnPalabras escribe solo el día: "martes 15 de diciembre de 2026".
func DiaEnPalabras(t time.Time) string {
	return fmt.Sprintf("%s %d de %s de %d", diasSemana[t.Weekday()], t.Day(), meses[t.Month()], t.Year())
}
