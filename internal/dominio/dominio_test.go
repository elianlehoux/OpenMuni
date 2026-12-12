package dominio

import (
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestNormalizarDNI(t *testing.T) {
	for in, want := range map[string]string{
		"30123456": "30123456", "30.123.456": "30123456", " 30 123 456 ": "30123456",
		"7.123.456": "7123456", "123456": "123456", "30-123-456": "30123456",
	} {
		got, err := NormalizarDNI("dni", in)
		if err != nil || got != want {
			t.Errorf("%q → %q, %v (quería %q)", in, got, err, want)
		}
	}
	for _, in := range []string{"", "x0", "12345", "123456789", "30123456a", "000001", "30,123,456"} {
		if _, err := NormalizarDNI("dni", in); err == nil {
			t.Errorf("%q: debería rechazarse", in)
		}
	}
	// Normalizar dos veces es igual a normalizar una vez.
	a, _ := NormalizarDNI("dni", "30.123.456")
	b, _ := NormalizarDNI("dni", a)
	if a != b {
		t.Error("no es idempotente")
	}
}

func TestEnmascararDNI(t *testing.T) {
	if got := EnmascararDNI("30123456"); got != "30.1**.**6" {
		t.Errorf("got %q", got)
	}
	if got := EnmascararDNI("7123456"); strings.Count(got, "*") == 0 || strings.Contains(got, "123456") {
		t.Errorf("got %q", got)
	}
}

func TestNormalizarCUIT(t *testing.T) {
	for in, want := range map[string]string{
		"20-12345678-6": "20-12345678-6", "20123456786": "20-12345678-6", "30-71234567-1": "30-71234567-1",
		"27.28111222.3": "27-28111222-3",
	} {
		got, err := NormalizarCUIT("cuit", in)
		if err != nil || got != want {
			t.Errorf("%q → %q, %v (quería %q)", in, got, err, want)
		}
	}
	for _, in := range []string{"", "20-12345678-5", "2012345678", "99-12345678-6", "20-1234567A-6", "201234567861"} {
		if _, err := NormalizarCUIT("cuit", in); err == nil {
			t.Errorf("%q: debería rechazarse", in)
		}
	}
}

func TestEmailTelefonoPatente(t *testing.T) {
	if e, err := NormalizarEmail("email", " ana@Ejemplo.COM "); err != nil || e != "ana@ejemplo.com" {
		t.Errorf("email: %q %v", e, err)
	}
	for _, malo := range []string{"ana", "ana@", "Ana <ana@x.com>", "ana@x", "a b@x.com", "ana@x.com."} {
		if _, err := NormalizarEmail("email", malo); err == nil {
			t.Errorf("email %q aceptado", malo)
		}
	}
	if v, err := NormalizarEmail("email", ""); err != nil || v != "" {
		t.Error("email vacío es opcional")
	}
	if tel, err := NormalizarTelefono("tel", "(343) 412-3456"); err != nil || tel != "3434123456" {
		t.Errorf("tel: %q %v", tel, err)
	}
	if tel, err := NormalizarTelefono("tel", "+54 9 343 412 3456"); err != nil || tel != "+5493434123456" {
		t.Errorf("tel: %q %v", tel, err)
	}
	if _, err := NormalizarTelefono("tel", "llamame"); err == nil {
		t.Error("teléfono con letras aceptado")
	}
	for in, want := range map[string]string{"abc123": "ABC123", "AB 123 CD": "AB123CD", "ab-123-cd": "AB123CD"} {
		if got, err := NormalizarPatente("patente", in); err != nil || got != want {
			t.Errorf("patente %q → %q %v", in, got, err)
		}
	}
	for _, malo := range []string{"", "A123BC", "ABCD12", "123ABC", "AB1234C"} {
		if _, err := NormalizarPatente("patente", malo); err == nil {
			t.Errorf("patente %q aceptada", malo)
		}
	}
}

func TestTextosYCoordenadas(t *testing.T) {
	if v, err := Linea("nombre", "  Ana \n\t Pérez‮ ", true, 120); err != nil || v != "Ana Pérez" {
		t.Errorf("linea: %q %v", v, err)
	}
	if v, _ := Parrafo("d", "Hola\r\n\n\n\n  mundo  ", true, 100); v != "Hola\n\nmundo" {
		t.Errorf("parrafo: %q", v)
	}
	if _, err := Linea("nombre", "   ", true, 10); err == nil {
		t.Error("vacío obligatorio aceptado")
	}
	if _, err := Parrafo("descripcion", strings.Repeat("á", 2001), true, 2000); err == nil {
		t.Error("texto largo aceptado")
	}
	f := func(v float64) *float64 { return &v }
	if Coordenadas(nil, nil) != nil || Coordenadas(f(-32.1), f(-60.4)) != nil {
		t.Error("coordenadas válidas rechazadas")
	}
	for _, c := range [][2]*float64{{f(0), f(0)}, {f(-32), nil}, {f(91), f(0.1)}, {f(-32), f(-200)}} {
		if Coordenadas(c[0], c[1]) == nil {
			t.Errorf("coordenadas %v aceptadas", c)
		}
	}
}

func TestErroresTipados(t *testing.T) {
	e := ErrFaltante("x", "no está", "")
	if !errors.Is(e, ErrNoEncontrado) || e.HTTP() != http.StatusNotFound {
		t.Error("NoEncontrado")
	}
	if Como(errors.New("db rota")) != nil {
		t.Error("un error interno no es del dominio")
	}
	if c := Como(ErrNoSoportado); c == nil || c.HTTP() != http.StatusNotImplemented {
		t.Error("centinela no reconocido")
	}
	for tipo, code := range map[Tipo]int{Invalido: 400, Conflicto: 409, Regla: 422, Limite: 429} {
		if (&Error{Tipo: tipo}).HTTP() != code {
			t.Errorf("tipo %d", tipo)
		}
	}
}

func TestNumerosYClaves(t *testing.T) {
	vistos := map[string]bool{}
	for range 2000 {
		n := NuevoNumero("REC")
		if len(n) != len("REC-7KQ4-M2X9") || vistos[n] {
			t.Fatalf("número %q", n)
		}
		vistos[n] = true
		if got, ok := NormalizarNumero("REC", strings.ToLower(n)); !ok || got != n {
			t.Fatalf("%q no se reconoce: %q", n, got)
		}
		// Un carácter cambiado se detecta.
		b := []byte(n)
		i := 4
		if b[i] == '7' {
			b[i] = '8'
		} else {
			b[i] = '7'
		}
		if _, ok := NormalizarNumero("REC", string(b)); ok {
			t.Fatalf("%q con un error de tipeo pasó el control", b)
		}
	}
	if _, ok := NormalizarNumero("REC", "REC-2026-000001"); ok {
		t.Error("el formato viejo no es un número nuevo")
	}
	c := NuevaClave()
	if len(c) != 14 || HuellaClave(c) == "" || HuellaClave(strings.ToLower(strings.ReplaceAll(c, "-", ""))) != HuellaClave(c) {
		t.Fatalf("clave %q", c)
	}
	if HuellaClave("corta") != "" {
		t.Error("clave inválida con huella")
	}
}

func TestTerminosYParecido(t *testing.T) {
	if got := strings.Join(Terminos("¿Cómo renuevo las LICENCIAS de conducir?"), " "); got != "renuevo licencia conducir" {
		t.Errorf("términos: %q", got)
	}
	for _, p := range [][2]string{{"vencio", "vencida"}, {"castrar", "castracion"}, {"conducir", "conductor"}} {
		if !Coinciden(p[0], p[1]) {
			t.Errorf("%v deberían coincidir", p)
		}
	}
	for _, p := range [][2]string{{"perro", "permiso"}, {"licencia", "licitacion"}, {"mascota", "mascarilla"}} {
		if Coinciden(p[0], p[1]) {
			t.Errorf("%v no deberían coincidir", p)
		}
	}
	if Parecido("licensia", "Licencia de conducir") < 0.5 || Parecido("zzzz", "Licencia") != 0 {
		t.Error("parecido")
	}
	loc, _ := time.LoadLocation("America/Argentina/Buenos_Aires")
	if got := FechaEnPalabras(time.Date(2026, 12, 15, 8, 0, 0, 0, loc)); got != "martes 15 de diciembre de 2026 a las 08:00" {
		t.Errorf("fecha: %q", got)
	}
}

func TestHuellaEstable(t *testing.T) {
	a := Huella(map[string]any{"b": 1, "a": "x"})
	b := Huella(map[string]any{"a": "x", "b": 1})
	if a != b || a == Huella(map[string]any{"a": "y", "b": 1}) {
		t.Error("huella")
	}
}
