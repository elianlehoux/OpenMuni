package mapeo

import (
	"database/sql"
	"fmt"
	"strings"

	_ "modernc.org/sqlite"
)

// Tabla es una tabla de la base existente.
type Tabla struct {
	Nombre   string              `json:"nombre"`
	Columnas []string            `json:"columnas"`
	Valores  map[string][]string `json:"valores,omitempty"` // valores distintos de columnas tipo "estado"
}

// LeerSQLite lee el esquema de una base SQLite en modo solo lectura.
func LeerSQLite(ruta string) ([]Tabla, error) {
	db, err := sql.Open("sqlite", "file:"+ruta+"?mode=ro&_pragma=query_only(1)")
	if err != nil {
		return nil, err
	}
	defer db.Close()
	rows, err := db.Query(`SELECT name FROM sqlite_master WHERE type IN ('table','view') AND name NOT LIKE 'sqlite_%' ORDER BY name`)
	if err != nil {
		return nil, fmt.Errorf("no pude leer la base: %w", err)
	}
	var nombres []string
	for rows.Next() {
		var n string
		rows.Scan(&n)
		nombres = append(nombres, n)
	}
	rows.Close()
	var out []Tabla
	for _, n := range nombres {
		t := Tabla{Nombre: n, Valores: map[string][]string{}}
		cr, err := db.Query(`SELECT name FROM pragma_table_info(?)`, n)
		if err != nil {
			return nil, err
		}
		for cr.Next() {
			var c string
			cr.Scan(&c)
			t.Columnas = append(t.Columnas, c)
		}
		cr.Close()
		for _, c := range t.Columnas {
			if parecido(c, []string{"estado", "situacion", "status"}) < 0.75 {
				continue
			}
			vr, err := db.Query(fmt.Sprintf(`SELECT DISTINCT %s FROM %s LIMIT 20`, citar(c), citar(n)))
			if err != nil {
				continue
			}
			for vr.Next() {
				var v sql.NullString
				vr.Scan(&v)
				if v.Valid {
					t.Valores[c] = append(t.Valores[c], v.String)
				}
			}
			vr.Close()
		}
		out = append(out, t)
	}
	return out, nil
}

func citar(id string) string { return `"` + strings.ReplaceAll(id, `"`, `""`) + `"` }
