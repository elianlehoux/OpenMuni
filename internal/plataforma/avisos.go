package plataforma

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"
)

// Cola de avisos al vecino (outbox). Cada cambio de estado de un reclamo,
// turno o expediente deja un aviso en la tabla avisos_vecino dentro de la
// misma transacción que hace el cambio: si el cambio se deshace, el aviso
// también. Un proceso aparte (ProcesarAvisos) los entrega con un
// Notificador y reintenta con espera creciente.
//
// Solo se encola si el vecino dio un email o un teléfono y aceptó recibir
// avisos (acepta_avisos). El cuerpo nunca lleva la clave de seguimiento ni
// el DNI: el aviso puede leerlo otra persona.

// AvisoVecino es un aviso pendiente de entrega.
type AvisoVecino struct {
	ID         int64  `json:"id"`
	Canal      string `json:"canal"` // email o telefono
	Destino    string `json:"destino"`
	Asunto     string `json:"asunto"`
	Cuerpo     string `json:"cuerpo"`
	Referencia string `json:"referencia"` // número del reclamo, turno o expediente
	Intentos   int    `json:"intentos"`
	Creado     string `json:"creado"`
	Enviado    string `json:"enviado,omitempty"`
	Error      string `json:"error,omitempty"`
}

// Notificador entrega un aviso por email, SMS, WhatsApp u otro canal. Un
// error hace que se reintente más tarde.
type Notificador interface {
	Enviar(ctx context.Context, a AvisoVecino) error
}

// NotificadorLog solo registra el aviso (sin el cuerpo ni el destino
// completo): sirve para desarrollo y para municipios que todavía no
// configuraron un canal de salida.
type NotificadorLog struct {
	Log *slog.Logger
}

// Enviar registra el aviso.
func (n NotificadorLog) Enviar(_ context.Context, a AvisoVecino) error {
	l := n.Log
	if l == nil {
		l = slog.Default()
	}
	l.Info("aviso al vecino", "canal", a.Canal, "destino", EnmascararDestino(a.Destino), "asunto", a.Asunto, "referencia", a.Referencia)
	return nil
}

// EnmascararDestino deja ver solo el principio y el final de un email o un
// teléfono, para los registros.
func EnmascararDestino(d string) string {
	if u, dom, ok := strings.Cut(d, "@"); ok {
		if len(u) > 2 {
			u = u[:2]
		}
		return u + "***@" + dom
	}
	if len(d) <= 4 {
		return "****"
	}
	return strings.Repeat("*", len(d)-4) + d[len(d)-4:]
}

// Parámetros de la entrega.
const (
	maxIntentosAviso = 8
	reservaAviso     = 5 * time.Minute // un proceso toma el aviso por este tiempo
	esperaBaseAviso  = time.Minute
)

// contactoAviso es a quién avisar y si aceptó.
type contactoAviso struct {
	email, telefono string
	acepta          bool
}

// encolarAviso agrega un aviso dentro de tx, solo si el vecino aceptó y dio
// dónde avisarle.
func (s *Store) encolarAviso(ctx context.Context, tx *sql.Tx, c contactoAviso, referencia, asunto, cuerpo string) error {
	if !c.acepta {
		return nil
	}
	canal, destino := "email", strings.TrimSpace(c.email)
	if destino == "" {
		canal, destino = "telefono", strings.TrimSpace(c.telefono)
	}
	if destino == "" {
		return nil
	}
	// Quien pidió la baja por enlace no recibe más avisos.
	var baja int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM bajas_avisos WHERE huella=?`, huellaDestino(destino)).Scan(&baja); err != nil || baja > 0 {
		return err
	}
	ahora := utc(s.ahora())
	_, err := tx.ExecContext(ctx, `INSERT INTO avisos_vecino(canal,destino,asunto,cuerpo,referencia,creado,proximo) VALUES(?,?,?,?,?,?,?)`,
		canal, destino, asunto, cuerpo, referencia, ahora, ahora)
	return err
}

// ProcesarAvisos entrega hasta lote avisos pendientes con n. Primero los
// reserva (así dos réplicas no mandan el mismo) y después los envía fuera
// de la transacción. Un fallo se reintenta con espera creciente hasta
// maxIntentosAviso veces. Devuelve cuántos se entregaron.
func (s *Store) ProcesarAvisos(ctx context.Context, n Notificador, lote int) (int, error) {
	if lote <= 0 {
		lote = 50
	}
	var pendientes []AvisoVecino
	err := s.escribir(ctx, func(tx *sql.Tx) error {
		ahora := s.ahora()
		rows, err := tx.QueryContext(ctx, `SELECT id,canal,destino,asunto,cuerpo,referencia,intentos,creado FROM avisos_vecino
			WHERE enviado IS NULL AND intentos < ? AND proximo <= ? ORDER BY id LIMIT ?`, maxIntentosAviso, utc(ahora), lote)
		if err != nil {
			return err
		}
		for rows.Next() {
			var a AvisoVecino
			if err := rows.Scan(&a.ID, &a.Canal, &a.Destino, &a.Asunto, &a.Cuerpo, &a.Referencia, &a.Intentos, &a.Creado); err != nil {
				rows.Close()
				return err
			}
			pendientes = append(pendientes, a)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		for _, a := range pendientes {
			if _, err := tx.ExecContext(ctx, `UPDATE avisos_vecino SET proximo=? WHERE id=?`, utc(ahora.Add(reservaAviso)), a.ID); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	enviados := 0
	for _, a := range pendientes {
		errEnvio := n.Enviar(ctx, a)
		err := s.escribir(ctx, func(tx *sql.Tx) error {
			ahora := s.ahora()
			if errEnvio == nil {
				_, err := tx.ExecContext(ctx, `UPDATE avisos_vecino SET enviado=?, intentos=intentos+1, error='' WHERE id=?`, utc(ahora), a.ID)
				return err
			}
			espera := esperaBaseAviso << min(a.Intentos, 10)
			intentos := a.Intentos + 1
			if errors.Is(errEnvio, errPermanente) {
				intentos = maxIntentosAviso // reintentar no lo arregla
			}
			_, err := tx.ExecContext(ctx, `UPDATE avisos_vecino SET intentos=?, error=?, proximo=? WHERE id=?`,
				intentos, recortar(errEnvio.Error(), 300), utc(ahora.Add(espera)), a.ID)
			return err
		})
		if err != nil {
			return enviados, err
		}
		if errEnvio == nil {
			enviados++
		}
		if ctx.Err() != nil {
			return enviados, ctx.Err()
		}
	}
	return enviados, nil
}

// EntregarAvisos procesa la cola cada intervalo hasta que se cancele ctx.
// Los errores se registran y no la detienen.
func (s *Store) EntregarAvisos(ctx context.Context, n Notificador, cada time.Duration, log *slog.Logger) {
	if log == nil {
		log = slog.Default()
	}
	t := time.NewTicker(cada)
	defer t.Stop()
	for {
		if _, err := s.ProcesarAvisos(ctx, n, 0); err != nil && !errors.Is(err, context.Canceled) {
			log.Error("cola de avisos", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// AvisosDe lista los avisos de una referencia (reclamo, turno o
// expediente), para gestión y pruebas.
func (s *Store) AvisosDe(ctx context.Context, referencia string) ([]AvisoVecino, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id,canal,destino,asunto,cuerpo,referencia,intentos,creado,COALESCE(enviado,''),error
		FROM avisos_vecino WHERE referencia=? ORDER BY id`, referencia)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []AvisoVecino{}
	for rows.Next() {
		var a AvisoVecino
		if err := rows.Scan(&a.ID, &a.Canal, &a.Destino, &a.Asunto, &a.Cuerpo, &a.Referencia, &a.Intentos, &a.Creado, &a.Enviado, &a.Error); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// textoEstado pone en palabras el estado de un reclamo, turno o expediente.
func textoEstado(estado string) string {
	if t, ok := estadosEnPalabras[estado]; ok {
		return t
	}
	return strings.ReplaceAll(estado, "_", " ")
}

var estadosEnPalabras = map[string]string{
	ReclamoRecibido:  "recibido, esperando que el área lo asigne",
	ReclamoAsignado:  "asignado a una cuadrilla",
	ReclamoEnCurso:   "en curso: la cuadrilla está trabajando",
	ReclamoResuelto:  "resuelto",
	ReclamoRechazado: "rechazado",
	TurnoReservado:   "reservado",
	TurnoCancelado:   "cancelado",
	"iniciado":       "iniciado, esperando que lo tome el área",
	"en_revision":    "en revisión en el área",
	"observado":      "observado: el área espera una respuesta del vecino",
	"aprobado":       "aprobado",
	"finalizado":     "finalizado",
	"archivado":      "archivado",
}

func cuerpoAviso(que, numero, novedad string) string {
	return fmt.Sprintf("Novedades de tu %s %s: %s. Podés consultarlo con el número y tu clave de seguimiento. "+
		"Recibís este aviso porque lo pediste; para no recibir más, avisá al municipio.", que, numero, novedad)
}

// recortar corta s a n runas como mucho.
func recortar(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}
