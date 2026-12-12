package dominio

import (
	"fmt"
	"math"
	"net/mail"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Largos máximos de los textos que carga un vecino.
const (
	MaxNombre      = 120
	MaxDireccion   = 200
	MaxDescripcion = 2000
	MaxEmail       = 254
	MaxTelefono    = 30
	MaxDato        = 500 // cada respuesta de un formulario de trámite
	MaxDatos       = 30  // cantidad de respuestas de un formulario
	MaxID          = 100 // ids de trámites, categorías, servicios y números
	MaxBusqueda    = 200
	MaxDetalle     = 1000 // detalle de un movimiento de gestión
)

// Linea normaliza un texto de una sola línea: recorta espacios, cambia saltos
// de línea y tabulaciones por espacios, quita caracteres de control y colapsa
// espacios repetidos. Si es obligatorio y queda vacío, o si supera max
// caracteres, devuelve un error con el campo.
func Linea(campo, v string, obligatorio bool, max int) (string, error) {
	v = limpiar(v, false)
	return largo(campo, v, obligatorio, max)
}

// Parrafo es como Linea pero conserva los saltos de línea.
func Parrafo(campo, v string, obligatorio bool, max int) (string, error) {
	v = limpiar(v, true)
	return largo(campo, v, obligatorio, max)
}

func largo(campo, v string, obligatorio bool, max int) (string, error) {
	if v == "" {
		if obligatorio {
			return "", ErrInvalido("dato_faltante", campo, fmt.Sprintf("falta el dato %q", campo),
				fmt.Sprintf("Pedile al vecino el dato %q y volvé a llamar.", campo))
		}
		return "", nil
	}
	if n := utf8.RuneCountInString(v); n > max {
		return "", ErrInvalido("texto_largo", campo, fmt.Sprintf("el dato %q es demasiado largo (%d caracteres; el máximo es %d)", campo, n, max),
			fmt.Sprintf("Resumí %q en menos de %d caracteres y volvé a llamar.", campo, max))
	}
	return v, nil
}

func limpiar(v string, saltos bool) string {
	v = strings.ToValidUTF8(v, "")
	var b strings.Builder
	b.Grow(len(v))
	espacio := false
	for _, r := range v {
		switch {
		case r == '\n' && saltos:
			b.WriteRune('\n')
			espacio = false
			continue
		case r == '\r' && saltos:
			continue
		case unicode.IsSpace(r):
			if !espacio {
				b.WriteRune(' ')
			}
			espacio = true
			continue
		case unicode.IsControl(r) || unicode.Is(unicode.Cf, r):
			// controles y marcas invisibles (RLO, ZWJ sueltos, etc.)
			continue
		}
		espacio = false
		b.WriteRune(r)
	}
	s := b.String()
	if saltos {
		ls := strings.Split(s, "\n")
		for i := range ls {
			ls[i] = strings.TrimSpace(ls[i])
		}
		s = strings.Join(ls, "\n")
		for strings.Contains(s, "\n\n\n") {
			s = strings.ReplaceAll(s, "\n\n\n", "\n\n")
		}
	}
	return strings.TrimSpace(s)
}

// Digitos deja solo los dígitos de s.
func Digitos(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r >= '0' && r <= '9' {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// soloSeparadores dice si s tiene únicamente dígitos y los separadores que la
// gente usa al dictar números (puntos, guiones, espacios).
func soloSeparadores(s string) bool {
	for _, r := range s {
		if !(r >= '0' && r <= '9') && r != '.' && r != '-' && r != ' ' && r != ' ' {
			return false
		}
	}
	return true
}

// NormalizarDNI acepta un DNI con puntos o espacios ("30.123.456") y devuelve
// solo los dígitos. Tiene que tener entre 6 y 8 dígitos (las libretas viejas
// tienen 6 o 7).
func NormalizarDNI(campo, s string) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", ErrInvalido("dato_faltante", campo, "falta el DNI", "Pedile al vecino su número de DNI.")
	}
	d := Digitos(s)
	if !soloSeparadores(s) || len(d) < 6 || len(d) > 8 {
		return "", ErrInvalido("dni_invalido", campo, "el DNI no es válido: tiene que tener entre 6 y 8 números",
			"Pedile al vecino que lo dicte de nuevo, solo los números (puede tener puntos).")
	}
	d = strings.TrimLeft(d, "0")
	if len(d) < 6 {
		return "", ErrInvalido("dni_invalido", campo, "el DNI no es válido", "Pedile al vecino que lo dicte de nuevo.")
	}
	return d, nil
}

// EnmascararDNI muestra un DNI sin exponerlo entero: 30123456 → 30.1**.**6.
func EnmascararDNI(dni string) string {
	d := Digitos(dni)
	if len(d) < 6 {
		return "***"
	}
	// Se formatea con puntos y se tapan los dígitos del medio.
	con := conPuntos(d)
	r := []rune(con)
	visibles := 0
	for i := range r {
		if r[i] == '.' {
			continue
		}
		visibles++
		if visibles > 3 && i < len(r)-1 {
			r[i] = '*'
		}
	}
	return string(r)
}

func conPuntos(d string) string {
	var partes []string
	for len(d) > 3 {
		partes = append([]string{d[len(d)-3:]}, partes...)
		d = d[:len(d)-3]
	}
	partes = append([]string{d}, partes...)
	return strings.Join(partes, ".")
}

var prefijosCUIT = map[string]bool{"20": true, "23": true, "24": true, "25": true, "26": true, "27": true, "30": true, "33": true, "34": true}

// NormalizarCUIT valida un CUIT o CUIL (con o sin guiones) y su dígito
// verificador, y lo devuelve con el formato 20-12345678-3.
func NormalizarCUIT(campo, s string) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", ErrInvalido("dato_faltante", campo, "falta el CUIT o CUIL", "Pedile al vecino su CUIT o CUIL (11 números).")
	}
	d := Digitos(s)
	malo := ErrInvalido("cuit_invalido", campo, "el CUIT o CUIL no es válido",
		"Pedile al vecino que lo revise: son 11 números, por ejemplo 20-12345678-3. Lo encuentra en su constancia de AFIP/ARCA.")
	if !soloSeparadores(s) || len(d) != 11 || !prefijosCUIT[d[:2]] {
		return "", malo
	}
	pesos := []int{5, 4, 3, 2, 7, 6, 5, 4, 3, 2}
	suma := 0
	for i, p := range pesos {
		suma += int(d[i]-'0') * p
	}
	dv := 11 - suma%11
	switch dv {
	case 11:
		dv = 0
	case 10:
		return "", malo
	}
	if int(d[10]-'0') != dv {
		return "", malo
	}
	return d[:2] + "-" + d[2:10] + "-" + d[10:], nil
}

// NormalizarEmail valida una dirección de correo simple (sin nombre visible).
func NormalizarEmail(campo, s string) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", nil
	}
	malo := ErrInvalido("email_invalido", campo, "el email no es válido", "Pedile al vecino que lo dicte de nuevo, letra por letra.")
	if len(s) > MaxEmail || strings.ContainsAny(s, " <>\"") {
		return "", malo
	}
	a, err := mail.ParseAddress(s)
	if err != nil || a.Address != s || a.Name != "" {
		return "", malo
	}
	arroba := strings.LastIndexByte(s, '@')
	dom := s[arroba+1:]
	if !strings.Contains(dom, ".") || strings.HasPrefix(dom, ".") || strings.HasSuffix(dom, ".") {
		return "", malo
	}
	return s[:arroba] + "@" + strings.ToLower(dom), nil
}

var reTelefono = regexp.MustCompile(`^\+?[0-9 ()\-.]+$`)

// NormalizarTelefono valida un teléfono: entre 6 y 15 dígitos, con espacios,
// guiones, paréntesis o un + inicial.
func NormalizarTelefono(campo, s string) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", nil
	}
	d := Digitos(s)
	if len(s) > MaxTelefono || !reTelefono.MatchString(s) || len(d) < 6 || len(d) > 15 {
		return "", ErrInvalido("telefono_invalido", campo, "el teléfono no es válido",
			"Pedile al vecino el teléfono con característica, por ejemplo 343 412-3456.")
	}
	if strings.HasPrefix(s, "+") {
		return "+" + d, nil
	}
	return d, nil
}

var (
	patenteVieja    = regexp.MustCompile(`^[A-Z]{3}[0-9]{3}$`)
	patenteMercosur = regexp.MustCompile(`^[A-Z]{2}[0-9]{3}[A-Z]{2}$`)
)

// NormalizarPatente acepta la patente vieja (ABC123) y la del Mercosur
// (AB123CD), con o sin espacios o guiones, y la devuelve en mayúsculas sin
// separadores.
func NormalizarPatente(campo, s string) (string, error) {
	s = strings.ToUpper(strings.TrimSpace(s))
	if s == "" {
		return "", ErrInvalido("dato_faltante", campo, "falta la patente", "Pedile al vecino la patente del vehículo.")
	}
	p := strings.NewReplacer(" ", "", "-", "", ".", "").Replace(s)
	if !patenteVieja.MatchString(p) && !patenteMercosur.MatchString(p) {
		return "", ErrInvalido("patente_invalida", campo, "la patente no es válida",
			"Pedile al vecino que la revise: puede ser del tipo ABC 123 o AB 123 CD.")
	}
	return p, nil
}

// Coordenadas valida un par latitud y longitud. Las dos son opcionales, pero
// van juntas; 0,0 se rechaza (es el valor que queda cuando no se cargó nada).
func Coordenadas(lat, lon *float64) error {
	if lat == nil && lon == nil {
		return nil
	}
	if lat == nil || lon == nil {
		return ErrInvalido("coordenadas_incompletas", "lat", "faltan la latitud o la longitud",
			"Mandá las dos coordenadas o ninguna; si el vecino no sabe dónde es exactamente, alcanza con la dirección.")
	}
	la, lo := *lat, *lon
	if math.IsNaN(la) || math.IsNaN(lo) || la < -90 || la > 90 || lo < -180 || lo > 180 {
		return ErrInvalido("coordenadas_invalidas", "lat", "las coordenadas no son válidas",
			"No mandes coordenadas si no las tenés de un mapa; alcanza con la dirección.")
	}
	if la == 0 && lo == 0 {
		return ErrInvalido("coordenadas_invalidas", "lat", "las coordenadas 0,0 no son una ubicación real",
			"No mandes coordenadas si no las tenés de un mapa; alcanza con la dirección.")
	}
	return nil
}

var reID = regexp.MustCompile(`^[\p{L}\p{N}][\p{L}\p{N}._/:\-]*$`)

// ID valida un identificador (de trámite, categoría, servicio o número de
// gestión) tal como lo devolvió otra herramienta.
func ID(campo, s, herramienta string) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		e := ErrInvalido("dato_faltante", campo, fmt.Sprintf("falta el dato %q", campo), "")
		if herramienta != "" {
			e.QueHacer = fmt.Sprintf("Usá %s para obtenerlo.", herramienta)
			e.Herramienta = herramienta
		} else {
			e.QueHacer = fmt.Sprintf("Pedile al vecino el dato %q.", campo)
		}
		return "", e
	}
	if utf8.RuneCountInString(s) > MaxID || !reID.MatchString(s) || strings.Contains(s, "..") {
		e := ErrInvalido("id_invalido", campo, fmt.Sprintf("el dato %q no tiene un formato válido", campo),
			"Copiá el valor tal como lo devolvió la herramienta, sin agregarle texto.")
		e.Herramienta = herramienta
		return "", e
	}
	return s, nil
}
