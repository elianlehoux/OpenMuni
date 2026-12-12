package plataforma

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"openmuni/internal/dominio"
	"openmuni/internal/perfil"
)

// Idempotencia, confirmaciones de un solo uso y límite de intentos, guardados
// en la base para que valgan entre réplicas y reinicios. Las fechas de estas
// tablas se guardan en UTC para poder compararlas como texto.

const vigenciaIdempotencia = 24 * time.Hour

func utc(t time.Time) string { return t.UTC().Format(time.RFC3339) }

var errIdemOtrosDatos = &dominio.Error{Tipo: dominio.Conflicto, Codigo: "clave_idempotencia_reusada", Campo: "clave_idempotencia",
	Mensaje:  "esa clave de idempotencia ya se usó para un pedido distinto",
	QueHacer: "Usá una clave_idempotencia nueva para cada pedido distinto; repetila solo al reintentar exactamente el mismo pedido."}

// idemBuscar devuelve en dst la respuesta guardada si la clave ya se usó con
// los mismos datos (huella), y un conflicto si se usó con otros.
func (s *Store) idemBuscar(ctx context.Context, tx *sql.Tx, operacion, clave, huella string, dst any) (bool, error) {
	if clave == "" {
		return false, nil
	}
	var h, resp, creado string
	err := tx.QueryRowContext(ctx, `SELECT huella, respuesta, creado FROM idempotencia WHERE operacion=? AND clave=?`, operacion, clave).
		Scan(&h, &resp, &creado)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if creado < utc(s.ahora().Add(-vigenciaIdempotencia)) {
		// Vencida: se olvida y el pedido se trata como nuevo.
		_, err := tx.ExecContext(ctx, `DELETE FROM idempotencia WHERE operacion=? AND clave=?`, operacion, clave)
		return false, err
	}
	if h != huella {
		return false, errIdemOtrosDatos
	}
	return true, json.Unmarshal([]byte(resp), dst)
}

func (s *Store) idemGuardar(ctx context.Context, tx *sql.Tx, operacion, clave, huella string, v any) error {
	if clave == "" {
		return nil
	}
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO idempotencia(operacion,clave,huella,respuesta,creado) VALUES(?,?,?,?,?)`,
		operacion, clave, huella, string(b), utc(s.ahora()))
	return err
}

// UsarConfirmacion marca un token de confirmación como usado
// (perfil.RegistroConfirmaciones). Un reintento con la misma clave de
// idempotencia se acepta; cualquier otro uso repetido no.
func (s *Store) UsarConfirmacion(ctx context.Context, id, clave string, vence time.Time) error {
	return s.escribir(ctx, func(tx *sql.Tx) error {
		if err := s.purgar(ctx, tx); err != nil {
			return err
		}
		var previa string
		err := tx.QueryRowContext(ctx, `SELECT clave_idempotencia FROM confirmaciones_usadas WHERE id=?`, id).Scan(&previa)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			_, err = tx.ExecContext(ctx, `INSERT INTO confirmaciones_usadas(id,clave_idempotencia,vence) VALUES(?,?,?)`, id, clave, utc(vence))
			return err
		case err != nil:
			return err
		case clave != "" && previa == clave:
			return nil
		}
		return perfil.ErrConfirmacionUsada
	})
}

// LimitaIntentos: la plataforma cuenta los intentos fallidos en su base
// (perfil.LimitaIntentos).
func (s *Store) LimitaIntentos() bool { return true }

// bloqueado dice si un recurso acumuló demasiados intentos fallidos.
func (s *Store) bloqueado(ctx context.Context, c consultor, recurso string) error {
	var n int
	err := c.QueryRowContext(ctx, `SELECT COUNT(*) FROM intentos_fallidos WHERE recurso=? AND momento >= ?`,
		recurso, utc(s.ahora().Add(-perfil.VentanaIntentos))).Scan(&n)
	if err != nil {
		return err
	}
	if n >= perfil.MaxIntentos {
		return perfil.ErrDemasiadosIntentos
	}
	return nil
}

// fallo registra un intento fallido.
func (s *Store) fallo(ctx context.Context, recurso string) error {
	return s.escribir(ctx, func(tx *sql.Tx) error {
		if err := s.purgar(ctx, tx); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO intentos_fallidos(recurso,momento) VALUES(?,?)`, recurso, utc(s.ahora()))
		return err
	})
}

// acceder corre una consulta protegida por credencial: si el recurso está
// bloqueado no la corre, y si da "no encontrado" cuenta un intento fallido.
func (s *Store) acceder(ctx context.Context, recurso string, f func() error) error {
	if err := s.bloqueado(ctx, s.db, recurso); err != nil {
		return err
	}
	err := f()
	if errors.Is(err, perfil.ErrNoEncontrado) {
		if e := s.fallo(ctx, recurso); e != nil {
			return e
		}
	}
	return err
}

// credencialValida compara lo que guardó la base con lo que dio quien
// consulta: la huella de la clave de seguimiento o el DNI del titular.
func credencialValida(claveHash, dni string, c perfil.Credencial) bool {
	if c.Clave != "" && claveHash != "" && dominio.HuellaClave(c.Clave) == claveHash {
		return true
	}
	return c.DNI != "" && dni != "" && c.DNI == dni
}

// errNoEncontrado es la respuesta única para "no existe" y "la credencial no
// coincide": no le dice a quien prueba cuál de las dos pasó.
func errNoEncontrado(que string) error {
	return &dominio.Error{Tipo: dominio.NoEncontrado, Codigo: "no_encontrado",
		Mensaje: "no se encontró " + que + " con esos datos"}
}
