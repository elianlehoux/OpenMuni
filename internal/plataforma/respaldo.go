package plataforma

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"strings"
)

// Respaldar copia la base SQLite de origen a destino con VACUUM INTO: una
// copia consistente y compactada, que se puede hacer con la plataforma en
// marcha (lee una instantánea, no frena a los escritores más que un
// lector). destino no puede existir. Después abre la copia y corre
// PRAGMA integrity_check; si falla, borra la copia y devuelve el error.
// La imagen de contenedor no trae sqlite3, por eso esto vive acá.
func Respaldar(ctx context.Context, origen, destino string) error {
	if origen == "" || origen == ":memory:" || destino == "" {
		return errors.New("respaldo: hacen falta la base de origen y un archivo de destino")
	}
	for _, r := range []string{origen, destino} {
		if strings.ContainsAny(r, "?#") {
			return fmt.Errorf("respaldo: la ruta no puede tener '?' ni '#': %q", r)
		}
	}
	if _, err := os.Stat(origen); err != nil {
		return fmt.Errorf("respaldo: %w", err)
	}
	if _, err := os.Stat(destino); err == nil {
		return fmt.Errorf("respaldo: %s ya existe; no se pisa un respaldo", destino)
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("respaldo: %w", err)
	}
	params := fmt.Sprintf("?_pragma=busy_timeout(%d)", busyTimeoutMS)
	db, err := sql.Open("sqlite", "file:"+strings.TrimPrefix(origen, "file:")+params)
	if err != nil {
		return err
	}
	defer db.Close()
	if _, err := db.ExecContext(ctx, `VACUUM INTO ?`, destino); err != nil {
		return fmt.Errorf("respaldo: %w", err)
	}
	if err := verificarRespaldo(ctx, destino, params); err != nil {
		os.Remove(destino)
		return err
	}
	return nil
}

func verificarRespaldo(ctx context.Context, ruta, params string) error {
	db, err := sql.Open("sqlite", "file:"+ruta+params+"&mode=ro")
	if err != nil {
		return err
	}
	defer db.Close()
	var r string
	if err := db.QueryRowContext(ctx, `PRAGMA integrity_check`).Scan(&r); err != nil {
		return fmt.Errorf("respaldo: verificando la copia: %w", err)
	}
	if r != "ok" {
		return fmt.Errorf("respaldo: la copia no pasó integrity_check: %s", r)
	}
	var n int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM migraciones_aplicadas`).Scan(&n); err != nil || n == 0 {
		return fmt.Errorf("respaldo: la copia no parece una base de OpenMuni (%v)", err)
	}
	return nil
}
