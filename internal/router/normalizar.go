package router

import (
	"regexp"
	"strings"
	"unicode"
)

// Normalización de nombres de lugares. Los vecinos (y los modelos) escriben
// "Pcia. de Entre Ríos", "ENTRE RIOS", "Libertador Gral. San Martín" o
// "Puiggarí": todo eso tiene que caer en la misma clave.

var sinAcento = strings.NewReplacer(
	"á", "a", "é", "e", "í", "i", "ó", "o", "ú", "u", "ü", "u", "ñ", "n",
	"à", "a", "è", "e", "ì", "i", "ò", "o", "ù", "u", "â", "a", "ê", "e", "î", "i", "ô", "o", "û", "u",
)

// Abreviaturas frecuentes en nombres de localidades argentinas. Se aplican
// por palabra, después de quitar acentos y puntos.
var abreviaturas = map[string]string{
	"gral": "general", "gdor": "gobernador", "pte": "presidente", "pres": "presidente",
	"cnel": "coronel", "tte": "teniente", "cmte": "comandante", "dr": "doctor", "ing": "ingeniero",
	"sta": "santa", "sto": "santo", "sn": "san", "pto": "puerto", "cdad": "ciudad", "va": "villa",
	"pcia": "provincia", "prov": "provincia", "bs": "buenos", "as": "aires", "mte": "monte",
	"cap": "capitan", "fdo": "fernando", "gob": "gobernador",
}

// Palabras que no ayudan a distinguir lugares.
var vacias = map[string]bool{"de": true, "del": true, "la": true, "las": true, "los": true, "el": true, "y": true}

var noAlfanumerico = regexp.MustCompile(`[^a-z0-9]+`)

// normal pasa a minúsculas, quita acentos, puntos y signos, expande
// abreviaturas y colapsa espacios.
func normal(s string) string {
	s = sinAcento.Replace(strings.ToLower(strings.TrimSpace(s)))
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, s)
	s = noAlfanumerico.ReplaceAllString(s, " ")
	palabras := strings.Fields(s)
	for i, p := range palabras {
		if e, ok := abreviaturas[p]; ok {
			palabras[i] = e
		}
	}
	return strings.Join(palabras, " ")
}

// Variantes con las que se nombra a cada provincia (ya normalizadas).
var aliasProvincia = map[string]string{
	"caba":                   "ciudad autonoma de buenos aires",
	"capital federal":        "ciudad autonoma de buenos aires",
	"capital":                "ciudad autonoma de buenos aires",
	"ciudad de buenos aires": "ciudad autonoma de buenos aires",
	"buenos aires ciudad":    "ciudad autonoma de buenos aires",
	"pba":                    "buenos aires",
	"tierra del fuego antartida e islas del atlantico sur": "tierra del fuego",
}

// normalProvincia normaliza el nombre de una provincia: quita "provincia de",
// "Pcia." y resuelve los alias más comunes.
func normalProvincia(s string) string {
	n := normal(s)
	for _, pre := range []string{"provincia de ", "provincia del ", "provincia "} {
		n = strings.TrimPrefix(n, pre)
	}
	if a, ok := aliasProvincia[n]; ok {
		return a
	}
	return n
}

// normalLocalidad normaliza una localidad y quita prefijos administrativos
// ("municipalidad de", "ciudad de") que el vecino agrega a veces.
func normalLocalidad(s string) string {
	n := normal(s)
	for _, pre := range []string{"municipalidad de ", "municipio de ", "comuna de ", "ciudad de ", "localidad de "} {
		n = strings.TrimPrefix(n, pre)
	}
	return n
}

// palabrasClave devuelve las palabras significativas de un nombre normalizado.
func palabrasClave(n string) []string {
	var out []string
	for _, p := range strings.Fields(n) {
		if !vacias[p] {
			out = append(out, p)
		}
	}
	return out
}

// parecida dice si dos localidades normalizadas son probablemente la misma
// escrita distinto: todas las palabras de una están en la otra, y comparten
// al menos dos palabras significativas (o la más corta es de una sola palabra
// larga). "san martin" ~ "libertador san martin"; "villa" no ~ "villa ejemplo".
func parecida(a, b string) bool {
	pa, pb := palabrasClave(a), palabrasClave(b)
	if len(pa) == 0 || len(pb) == 0 {
		return false
	}
	if len(pa) > len(pb) {
		pa, pb = pb, pa
	}
	en := map[string]bool{}
	for _, p := range pb {
		en[p] = true
	}
	for _, p := range pa {
		if !en[p] {
			return false
		}
	}
	return len(pa) >= 2 || len(pa[0]) >= 6
}
