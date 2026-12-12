package perfil

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"strings"
	"sync"
	"time"

	"openmuni/internal/dominio"
)

// VigenciaConfirmacion es cuánto dura un token de confirmación.
const VigenciaConfirmacion = 10 * time.Minute

// Errores de la confirmación.
var (
	errTokenInvalido = &dominio.Error{Tipo: dominio.Conflicto, Codigo: "confirmacion_no_coincide", Campo: "token_confirmacion",
		Mensaje:  "los datos no coinciden con el resumen que confirmó el vecino",
		QueHacer: "Algo cambió desde el resumen. Llamá de nuevo sin token_confirmacion, mostrale al vecino el resumen nuevo y usá el token nuevo solo si dice que sí."}
	errTokenVencido = &dominio.Error{Tipo: dominio.Conflicto, Codigo: "confirmacion_vencida", Campo: "token_confirmacion",
		Mensaje:  "la confirmación venció (dura 10 minutos)",
		QueHacer: "Llamá de nuevo sin token_confirmacion para obtener un resumen nuevo, mostráselo al vecino y confirmá con el token nuevo."}
	// ErrConfirmacionUsada lo devuelve un RegistroConfirmaciones cuando el
	// token ya se usó para otro pedido.
	ErrConfirmacionUsada = &dominio.Error{Tipo: dominio.Conflicto, Codigo: "confirmacion_usada", Campo: "token_confirmacion",
		Mensaje:  "esa confirmación ya se usó",
		QueHacer: "Cada token sirve una sola vez. Si el vecino quiere hacer otra gestión, pedí un resumen nuevo. Si era un reintento, mandá la misma clave_idempotencia que la primera vez."}
)

// confirmador firma y verifica tokens de confirmación. El token ata la
// herramienta y los datos ya normalizados a un vencimiento; no hace falta
// guardar nada para verificarlo, salvo qué tokens ya se usaron.
type confirmador struct {
	clave []byte
	ahora func() time.Time
}

const versionToken = 1

func (c *confirmador) firma(herramienta, huella string, cuerpo []byte) []byte {
	m := hmac.New(sha256.New, c.clave)
	m.Write([]byte("openmuni-confirmacion-v1\n" + herramienta + "\n" + huella + "\n"))
	m.Write(cuerpo)
	return m.Sum(nil)
}

// emitir devuelve un token para estos datos y su vencimiento.
func (c *confirmador) emitir(herramienta string, datos any) (string, time.Time) {
	vence := c.ahora().Add(VigenciaConfirmacion).Truncate(time.Second)
	cuerpo := make([]byte, 1+8+12)
	cuerpo[0] = versionToken
	binary.BigEndian.PutUint64(cuerpo[1:9], uint64(vence.Unix()))
	if _, err := rand.Read(cuerpo[9:]); err != nil {
		panic("perfil: sin fuente de azar: " + err.Error())
	}
	f := c.firma(herramienta, dominio.Huella(datos), cuerpo)
	enc := base64.RawURLEncoding
	return enc.EncodeToString(cuerpo) + "." + enc.EncodeToString(f), vence
}

// verificar controla firma y vencimiento, y devuelve el id de un solo uso.
func (c *confirmador) verificar(herramienta string, datos any, token string) (string, time.Time, error) {
	enc := base64.RawURLEncoding
	partes := strings.Split(strings.TrimSpace(token), ".")
	if len(partes) != 2 {
		return "", time.Time{}, errTokenInvalido
	}
	cuerpo, err1 := enc.DecodeString(partes[0])
	f, err2 := enc.DecodeString(partes[1])
	if err1 != nil || err2 != nil || len(cuerpo) != 21 || cuerpo[0] != versionToken {
		return "", time.Time{}, errTokenInvalido
	}
	if !hmac.Equal(f, c.firma(herramienta, dominio.Huella(datos), cuerpo)) {
		return "", time.Time{}, errTokenInvalido
	}
	vence := time.Unix(int64(binary.BigEndian.Uint64(cuerpo[1:9])), 0)
	if !c.ahora().Before(vence) {
		return "", time.Time{}, errTokenVencido
	}
	return hex.EncodeToString(cuerpo[9:]), vence, nil
}

// ---- Registros en memoria (cuando el backend no los ofrece) ----

type usoToken struct {
	clave string
	vence time.Time
}

// confirmacionesMemoria recuerda los tokens usados hasta que vencen.
type confirmacionesMemoria struct {
	mu    sync.Mutex
	usos  map[string]usoToken
	ahora func() time.Time
}

func (m *confirmacionesMemoria) UsarConfirmacion(_ context.Context, id, clave string, vence time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	ahora := m.ahora()
	if len(m.usos) > 1000 {
		for k, u := range m.usos {
			if !ahora.Before(u.vence) {
				delete(m.usos, k)
			}
		}
	}
	if u, ok := m.usos[id]; ok {
		if clave != "" && u.clave == clave {
			return nil
		}
		return ErrConfirmacionUsada
	}
	m.usos[id] = usoToken{clave: clave, vence: vence}
	return nil
}

// idempotencia guarda en memoria, por 24 horas, el resultado de cada
// escritura con clave_idempotencia, para devolver lo mismo si el pedido se
// repite. El backend de la plataforma además lo guarda en su base.
type idempotencia struct {
	mu    sync.Mutex
	datos map[string]resultadoIdem
	ahora func() time.Time
}

type resultadoIdem struct {
	huella string
	json   []byte
	vence  time.Time
}

const (
	vigenciaIdempotencia = 24 * time.Hour
	maxIdempotencia      = 10000
)

var errIdemOtrosDatos = &dominio.Error{Tipo: dominio.Conflicto, Codigo: "clave_idempotencia_reusada", Campo: "clave_idempotencia",
	Mensaje:  "esa clave_idempotencia ya se usó para un pedido distinto",
	QueHacer: "Usá una clave_idempotencia nueva para cada pedido distinto; repetila solo al reintentar exactamente el mismo pedido."}

// buscar devuelve el resultado guardado (en dst) si la clave ya se usó con los
// mismos datos.
func (m *idempotencia) buscar(herramienta, clave, huella string, dst any) (bool, error) {
	if clave == "" {
		return false, nil
	}
	m.mu.Lock()
	r, ok := m.datos[herramienta+"\x00"+clave]
	m.mu.Unlock()
	if !ok || !m.ahora().Before(r.vence) {
		return false, nil
	}
	if r.huella != huella {
		return false, errIdemOtrosDatos
	}
	return true, json.Unmarshal(r.json, dst)
}

func (m *idempotencia) guardar(herramienta, clave, huella string, v any) {
	if clave == "" {
		return
	}
	b, err := json.Marshal(v)
	if err != nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	ahora := m.ahora()
	if len(m.datos) >= maxIdempotencia {
		for k, r := range m.datos {
			if !ahora.Before(r.vence) || len(m.datos) >= maxIdempotencia {
				delete(m.datos, k)
			}
		}
	}
	m.datos[herramienta+"\x00"+clave] = resultadoIdem{huella: huella, json: b, vence: ahora.Add(vigenciaIdempotencia)}
}

// intentos limita en memoria los accesos fallidos por recurso (número de
// expediente, reclamo o turno): MaxIntentos en VentanaIntentos.
type intentos struct {
	mu     sync.Mutex
	fallas map[string][]time.Time
	ahora  func() time.Time
}

// Límite de intentos fallidos por recurso.
const (
	MaxIntentos     = 5
	VentanaIntentos = 15 * time.Minute
)

// ErrDemasiadosIntentos se devuelve cuando un recurso acumuló demasiados
// intentos fallidos.
var ErrDemasiadosIntentos = dominio.ErrLimite("hubo demasiados intentos fallidos con ese número; por seguridad hay que esperar 15 minutos",
	"No sigas probando combinaciones. Pedile al vecino que revise el número y la clave en el comprobante que recibió, y volvé a intentar más tarde.")

func (m *intentos) recientes(recurso string) []time.Time {
	desde := m.ahora().Add(-VentanaIntentos)
	l := m.fallas[recurso]
	i := 0
	for i < len(l) && l[i].Before(desde) {
		i++
	}
	l = l[i:]
	if len(l) == 0 {
		delete(m.fallas, recurso)
	} else {
		m.fallas[recurso] = l
	}
	return l
}

func (m *intentos) bloqueado(recurso string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.recientes(recurso)) >= MaxIntentos
}

func (m *intentos) fallo(recurso string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.fallas) > 10000 {
		for k := range m.fallas {
			m.recientes(k)
		}
	}
	m.fallas[recurso] = append(m.recientes(recurso), m.ahora())
}
