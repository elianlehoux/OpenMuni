package mapeo

import (
	"regexp"
	"strings"
	"unicode"
)

var acentos = strings.NewReplacer("á", "a", "é", "e", "í", "i", "ó", "o", "ú", "u", "ü", "u", "ñ", "n")

// tokens parte un nombre técnico en palabras: "nroIncidencia", "NRO_EXPTE",
// "/api/v2/tipos-incidencia" -> nro, incidencia, expte, tipos, incidencia...
func tokens(s string) []string {
	var b strings.Builder
	var prev rune
	for _, r := range s {
		if unicode.IsUpper(r) && unicode.IsLower(prev) {
			b.WriteRune(' ')
		}
		b.WriteRune(r)
		prev = r
	}
	s = acentos.Replace(strings.ToLower(b.String()))
	f := strings.FieldsFunc(s, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
	out := f[:0]
	for _, t := range f {
		if len(t) > 1 || t == "f" {
			out = append(out, singular(t))
		}
	}
	return out
}

func singular(t string) string {
	switch {
	case len(t) > 4 && strings.HasSuffix(t, "es") && !strings.HasSuffix(t, "ores"):
		return strings.TrimSuffix(t, "es")
	case len(t) > 3 && strings.HasSuffix(t, "s"):
		return strings.TrimSuffix(t, "s")
	}
	return t
}

func normal(s string) string { return strings.Join(tokens(s), "_") }

// parecido dice qué tan bien un nombre técnico coincide con una lista de sinónimos.
// 1: el nombre es un sinónimo; 0.9: su primera palabra lo es; 0.75: alguna palabra lo es.
func parecido(nombre string, sinonimos []string) float64 {
	n := normal(nombre)
	ts := tokens(nombre)
	if len(ts) == 0 {
		return 0
	}
	mejor := 0.0
	for _, s := range sinonimos {
		sn := normal(s)
		switch {
		case n == sn:
			return 1
		case ts[0] == sn || strings.HasPrefix(n, sn+"_"):
			mejor = max(mejor, 0.9)
		case contiene(ts, sn) || strings.Contains("_"+n+"_", "_"+sn+"_"):
			mejor = max(mejor, 0.75)
		}
	}
	return mejor
}

func contiene(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}

func algunaPalabra(texto string, grupo []string) bool {
	ts := tokens(texto)
	for _, g := range grupo {
		for _, t := range tokens(g) {
			if contiene(ts, t) {
				return true
			}
		}
	}
	return false
}

var telefono = regexp.MustCompile(`\(?\+?\d{2,4}\)?[\s.-]?\d{3,4}[\s.-]?\d{3,4}`)
