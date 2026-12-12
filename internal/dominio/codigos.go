package dominio

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
)

// Alfabeto de Crockford (base 32 sin I, L, O ni U): fácil de dictar y de leer
// en voz alta, sin letras que se confundan con números.
const alfabeto = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"

var valor = func() [256]int8 {
	var v [256]int8
	for i := range v {
		v[i] = -1
	}
	for i := range len(alfabeto) {
		v[alfabeto[i]] = int8(i)
		v[strings.ToLower(alfabeto[i : i+1])[0]] = int8(i)
	}
	// Equivalencias de Crockford para lo que la gente dicta o tipea mal.
	for _, p := range [][2]byte{{'O', '0'}, {'o', '0'}, {'I', '1'}, {'i', '1'}, {'L', '1'}, {'l', '1'}} {
		v[p[0]] = v[p[1]]
	}
	return v
}()

func aleatorio(n int) []byte {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic("dominio: sin fuente de azar: " + err.Error())
	}
	out := make([]byte, n)
	for i := range b {
		out[i] = alfabeto[b[i]&31]
	}
	return out
}

// control calcula el carácter de control con Luhn mod 32: detecta un carácter
// mal copiado y casi todas las transposiciones de dos vecinos.
func control(s []byte) byte {
	const n = 32
	factor, suma := 2, 0
	for i := len(s) - 1; i >= 0; i-- {
		a := int(valor[s[i]]) * factor
		suma += a/n + a%n
		if factor == 2 {
			factor = 1
		} else {
			factor = 2
		}
	}
	return alfabeto[(n-suma%n)%n]
}

// NuevoNumero arma un número público no adivinable para un reclamo, turno o
// expediente: prefijo, siete caracteres al azar (35 bits) y uno de control,
// por ejemplo REC-7KQ4-M2X9. No es un secreto: con el número solo se ve el
// estado; el detalle pide la clave de seguimiento o el DNI del titular.
func NuevoNumero(prefijo string) string {
	r := aleatorio(7)
	c := control(r)
	return prefijo + "-" + string(r[:4]) + "-" + string(r[4:]) + string(c)
}

// NormalizarNumero lleva un número con el formato de NuevoNumero a su forma
// canónica (mayúsculas, equivalencias O→0 e I/L→1) y verifica el carácter de
// control. ok es false si no tiene ese formato o el control no coincide.
func NormalizarNumero(prefijo, s string) (string, bool) {
	s = strings.ToUpper(strings.TrimSpace(s))
	s = strings.NewReplacer(" ", "", ".", "").Replace(s)
	if !strings.HasPrefix(s, prefijo+"-") {
		return "", false
	}
	cuerpo := strings.ReplaceAll(s[len(prefijo)+1:], "-", "")
	if len(cuerpo) != 8 {
		return "", false
	}
	b := []byte(cuerpo)
	for i := range b {
		v := valor[b[i]]
		if v < 0 {
			return "", false
		}
		b[i] = alfabeto[v]
	}
	if control(b[:7]) != b[7] {
		return "", false
	}
	return prefijo + "-" + string(b[:4]) + "-" + string(b[4:]), true
}

// NuevaClave genera una clave de seguimiento de 60 bits en grupos de cuatro,
// por ejemplo 7KQ4-M2XP-9HTD. Se le da al vecino una sola vez y se guarda solo
// su huella.
func NuevaClave() string {
	r := aleatorio(12)
	return string(r[:4]) + "-" + string(r[4:8]) + "-" + string(r[8:])
}

// NormalizarClave acepta la clave con o sin guiones, en minúsculas o con las
// equivalencias de Crockford. ok es false si no tiene 12 caracteres válidos.
func NormalizarClave(s string) (string, bool) {
	s = strings.NewReplacer("-", "", " ", "", ".", "").Replace(strings.TrimSpace(s))
	if len(s) != 12 {
		return "", false
	}
	b := []byte(s)
	for i := range b {
		v := valor[b[i]]
		if v < 0 {
			return "", false
		}
		b[i] = alfabeto[v]
	}
	return string(b), true
}

// HuellaClave devuelve el hash con el que se guarda una clave de seguimiento.
// La clave tiene 60 bits de azar, así que alcanza con SHA-256 sin sal.
func HuellaClave(clave string) string {
	c, ok := NormalizarClave(clave)
	if !ok {
		return ""
	}
	h := sha256.Sum256([]byte("openmuni-clave-v1:" + c))
	return hex.EncodeToString(h[:])
}

// Huella resume un valor (normalizado) para compararlo: idempotencia y
// tokens de confirmación. Usa JSON, que ordena las claves de los mapas.
func Huella(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		panic("dominio: huella de un valor no serializable: " + err.Error())
	}
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}
