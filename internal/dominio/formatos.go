package dominio

import (
	"fmt"
	"math"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// Formatos que usan los servicios al vecino (pasada 2): fechas, números,
// opciones de una lista, enlaces https, distancias y días hábiles.

// MaxURL es el largo máximo de un enlace que carga un vecino.
const MaxURL = 500

// NormalizarFecha acepta AAAA-MM-DD o DD/MM/AAAA y devuelve AAAA-MM-DD.
func NormalizarFecha(campo, s string) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", nil
	}
	for _, f := range []string{time.DateOnly, "02/01/2006", "2/1/2006", "02-01-2006"} {
		if t, err := time.Parse(f, s); err == nil {
			return t.Format(time.DateOnly), nil
		}
	}
	return "", ErrInvalido("fecha_invalida", campo, fmt.Sprintf("%s no es una fecha válida", campo),
		"Mandá la fecha como AAAA-MM-DD (por ejemplo 2026-12-15); si el vecino la dijo en palabras, pasala a ese formato.")
}

// NormalizarEntero valida un número entero entre min y max (con puntos de
// miles o sin ellos).
func NormalizarEntero(campo, s string, min, max int) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", nil
	}
	limpio := strings.NewReplacer(".", "", " ", "").Replace(s)
	n, err := strconv.Atoi(limpio)
	if err != nil || n < min || n > max {
		return "", ErrInvalido("numero_invalido", campo, fmt.Sprintf("%s tiene que ser un número entero entre %d y %d", campo, min, max),
			"Pedile al vecino el número, sin unidades ni decimales.")
	}
	return strconv.Itoa(n), nil
}

// NormalizarOpcion acepta una de las opciones (sin importar mayúsculas ni
// acentos) y la devuelve como está escrita en la lista.
func NormalizarOpcion(campo, s string, opciones []string) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", nil
	}
	p := Plegar(s)
	for _, o := range opciones {
		if Plegar(o) == p {
			return o, nil
		}
	}
	return "", ErrInvalido("opcion_invalida", campo, fmt.Sprintf("%q no es una opción válida para %s", s, campo),
		"Elegí una de estas opciones: "+strings.Join(opciones, ", ")+".")
}

// NormalizarURL valida un enlace https público (por ejemplo, a una foto) sin
// usuario ni contraseña. No lo abre: solo controla la forma.
func NormalizarURL(campo, s string) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", nil
	}
	malo := ErrInvalido("url_invalida", campo, fmt.Sprintf("%s tiene que ser un enlace https:// válido", campo),
		"Mandá el enlace completo que empieza con https:// (por ejemplo, de una foto subida a la nube). No se aceptan archivos ni enlaces http.")
	if utf8.RuneCountInString(s) > MaxURL || strings.ContainsAny(s, " \t\n<>\"") {
		return "", malo
	}
	u, err := url.Parse(s)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.Opaque != "" {
		return "", malo
	}
	host := u.Hostname()
	if host == "localhost" || !strings.Contains(host, ".") || strings.HasSuffix(host, ".local") || strings.HasSuffix(host, ".internal") {
		return "", malo
	}
	return u.String(), nil
}

// NormalizarURLs valida una lista de enlaces https, sin repetidos y con un
// máximo.
func NormalizarURLs(campo string, l []string, max int) ([]string, error) {
	var out []string
	for i, s := range l {
		u, err := NormalizarURL(fmt.Sprintf("%s[%d]", campo, i), s)
		if err != nil {
			return nil, err
		}
		if u != "" && !contiene(out, u) {
			out = append(out, u)
		}
	}
	if len(out) > max {
		return nil, ErrInvalido("demasiados_enlaces", campo, fmt.Sprintf("se aceptan hasta %d enlaces en %s", max, campo),
			fmt.Sprintf("Elegí con el vecino los %d más útiles.", max))
	}
	return out, nil
}

func contiene(l []string, v string) bool {
	for _, x := range l {
		if x == v {
			return true
		}
	}
	return false
}

// DistanciaMetros es la distancia sobre la Tierra entre dos puntos.
func DistanciaMetros(lat1, lon1, lat2, lon2 float64) float64 {
	const radio = 6371000.0
	rad := func(g float64) float64 { return g * math.Pi / 180 }
	dlat, dlon := rad(lat2-lat1), rad(lon2-lon1)
	a := math.Sin(dlat/2)*math.Sin(dlat/2) + math.Cos(rad(lat1))*math.Cos(rad(lat2))*math.Sin(dlon/2)*math.Sin(dlon/2)
	return 2 * radio * math.Asin(math.Min(1, math.Sqrt(a)))
}

// SumarDiasHabiles cuenta n días hábiles (lunes a viernes que no son
// feriado) después de desde. feriado recibe la fecha AAAA-MM-DD.
func SumarDiasHabiles(desde time.Time, n int, feriado func(string) bool) time.Time {
	d := desde
	for n > 0 {
		d = time.Date(d.Year(), d.Month(), d.Day()+1, d.Hour(), d.Minute(), 0, 0, d.Location())
		if d.Weekday() == time.Saturday || d.Weekday() == time.Sunday || (feriado != nil && feriado(d.Format(time.DateOnly))) {
			continue
		}
		n--
	}
	return d
}

// NombreDia es el nombre del día de la semana en castellano.
func NombreDia(d time.Weekday) string { return diasSemana[d] }

// DiaSemana interpreta el nombre de un día ("lunes", "miércoles", "sab").
func DiaSemana(s string) (time.Weekday, bool) {
	p := Plegar(s)
	for d, n := range diasSemana {
		if pn := Plegar(n); pn == p || (len(p) >= 3 && strings.HasPrefix(pn, p)) {
			return time.Weekday(d), true
		}
	}
	return 0, false
}
