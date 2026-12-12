package perfil

import (
	"fmt"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"openmuni/internal/dominio"
)

// Módulos de la pasada 2 (rentas, libre deuda, faltas, habilitaciones, ...).
// Cada uno es una interfaz opcional del backend con su capacidad versionada:
//
//   - activo dice si el backend lo implementa (aserción de tipo) y, si además
//     implementa ConModulos, si lo tiene encendido (por ejemplo, porque su
//     semilla trae los datos del módulo).
//   - registrar publica sus herramientas en el servidor MCP.
//
// El orden de la lista es el orden en que aparecen en info_municipio.funciones
// y en el descriptor; la suite de conformidad usa el mismo orden.
type modulo struct {
	capacidad  string
	version    string
	implementa func(Backend) bool
	registrar  func(sv *servidor, s *mcp.Server)
}

// modulos registrados, en orden.
var modulos = []modulo{moduloRentas, moduloLibreDeuda, moduloFaltas, moduloHabilitaciones}

// ConModulos lo implementa un backend que implementa la interfaz de un módulo
// pero puede tenerlo apagado (la plataforma, por ejemplo, ofrece rentas solo
// si su semilla configura tasas). Sin esta interfaz, implementar la interfaz
// del módulo alcanza para publicarlo.
type ConModulos interface {
	ModuloActivo(capacidad string) bool
}

func (m modulo) activo(b Backend) bool {
	if !m.implementa(b) {
		return false
	}
	if c, ok := b.(ConModulos); ok {
		return c.ModuloActivo(m.capacidad)
	}
	return true
}

// modulosActivos devuelve los módulos que el backend ofrece, en orden.
func modulosActivos(b Backend) []modulo {
	var out []modulo
	for _, m := range modulos {
		if m.activo(b) {
			out = append(out, m)
		}
	}
	return out
}

// funcionesModulos son los nombres de las capacidades de los módulos activos,
// para info_municipio.funciones.
func funcionesModulos(b Backend) []string {
	var out []string
	for _, m := range modulosActivos(b) {
		out = append(out, m.capacidad)
	}
	return out
}

// Capacidades de los módulos (claves del descriptor).
const (
	CapRentas         = "rentas"
	CapLibreDeuda     = "libre_deuda"
	CapFaltas         = "faltas"
	CapHabilitaciones = "habilitaciones"
)

// ---- Importes ----

// Importe es un monto en pesos: en centavos (para cuentas) y en texto (para
// leérselo al vecino). Los montos nunca viajan como punto flotante.
type Importe struct {
	Centavos int64  `json:"centavos"`
	Texto    string `json:"texto" jsonschema:"el monto escrito como se lee: $ 12.345,67"`
}

// NuevoImporte arma un Importe.
func NuevoImporte(centavos int64) Importe { return Importe{Centavos: centavos, Texto: Pesos(centavos)} }

// Pesos escribe un monto en centavos como "$ 12.345,67".
func Pesos(centavos int64) string {
	signo := ""
	if centavos < 0 {
		signo, centavos = "-", -centavos
	}
	enteros := fmt.Sprintf("%d", centavos/100)
	var partes []string
	for len(enteros) > 3 {
		partes = append([]string{enteros[len(enteros)-3:]}, partes...)
		enteros = enteros[:len(enteros)-3]
	}
	partes = append([]string{enteros}, partes...)
	return fmt.Sprintf("%s$ %s,%02d", signo, strings.Join(partes, "."), centavos%100)
}

// RedondearArriba lleva un monto al múltiplo de paso siguiente (para mostrar
// un total aproximado sin dar el número exacto).
func RedondearArriba(centavos, paso int64) int64 {
	if centavos <= 0 || paso <= 0 {
		return max(centavos, 0)
	}
	return (centavos + paso - 1) / paso * paso
}

// ---- Credencial de titular por DNI o CUIT ----

// Titular es cómo acredita el vecino que una cuenta, un vehículo o un
// comercio es suyo: con el DNI o el CUIT/CUIL del titular.
type Titular struct {
	DNI  string `json:"dni,omitempty" jsonschema:"DNI del titular; puede tener puntos"`
	CUIT string `json:"cuit,omitempty" jsonschema:"CUIT o CUIL del titular, con o sin guiones"`
}

// Normalizar valida el DNI y el CUIT, si vinieron.
func (t Titular) Normalizar() (Titular, error) {
	var err error
	if strings.TrimSpace(t.DNI) != "" {
		if t.DNI, err = dominio.NormalizarDNI("dni", t.DNI); err != nil {
			return t, err
		}
	} else {
		t.DNI = ""
	}
	if strings.TrimSpace(t.CUIT) != "" {
		if t.CUIT, err = dominio.NormalizarCUIT("cuit", t.CUIT); err != nil {
			return t, err
		}
	} else {
		t.CUIT = ""
	}
	return t, nil
}

// Vacio dice si no se dio ni DNI ni CUIT.
func (t Titular) Vacio() bool { return t.DNI == "" && t.CUIT == "" }

// Coincide dice si la credencial corresponde a un titular con ese DNI y ese
// CUIT (guardados ya normalizados; cualquiera de los dos puede estar vacío).
// Un CUIL de persona física lleva el DNI en el medio, así que el DNI acredita
// a un titular registrado solo con CUIT y viceversa.
func (t Titular) Coincide(dni, cuit string) bool {
	dniDeCUIT := func(c string) string {
		d := strings.ReplaceAll(c, "-", "")
		if len(d) != 11 || (d[0] != '2') {
			return "" // solo personas físicas (20, 23, 24, 27)
		}
		return strings.TrimLeft(d[2:10], "0")
	}
	switch {
	case t.CUIT != "" && cuit != "" && t.CUIT == cuit:
		return true
	case t.DNI != "" && dni != "" && t.DNI == dni:
		return true
	case t.DNI != "" && cuit != "" && dniDeCUIT(cuit) == t.DNI:
		return true
	case t.CUIT != "" && dni != "" && dniDeCUIT(t.CUIT) == dni:
		return true
	}
	return false
}
