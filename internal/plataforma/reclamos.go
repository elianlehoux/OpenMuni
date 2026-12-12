package plataforma

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"openmuni/internal/dominio"
	"openmuni/internal/perfil"
)

// CategoriasReclamo lista las categorías.
func (s *Store) CategoriasReclamo(ctx context.Context) ([]perfil.Categoria, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id,nombre,COALESCE(area,''),COALESCE(plazo_dias,0),COALESCE(deriva_a,'') FROM categorias_reclamo ORDER BY nombre`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []perfil.Categoria{}
	for rows.Next() {
		var c perfil.Categoria
		var deriva string
		if err := rows.Scan(&c.ID, &c.Nombre, &c.Area, &c.PlazoDiasHabiles, &deriva); err != nil {
			return nil, err
		}
		c.DerivaA = leerDerivacion(deriva)
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s *Store) areaCategoria(ctx context.Context, c consultor, id string) (string, error) {
	var area, nombre, deriva sql.NullString
	err := c.QueryRowContext(ctx, `SELECT area, nombre, deriva_a FROM categorias_reclamo WHERE id=?`, id).Scan(&area, &nombre, &deriva)
	if errors.Is(err, sql.ErrNoRows) {
		e := dominio.ErrRegla("categoria_inexistente", "categoria", fmt.Sprintf("la categoría %q no existe en este organismo", id),
			"Usá listar_categorias_reclamo, elegí el id de la categoría que mejor describa el problema y volvé a llamar.")
		return "", e.Con(perfil.HCategorias)
	}
	if d := leerDerivacion(deriva.String); err == nil && d != nil {
		return "", errDerivado(nombre.String, d)
	}
	return area.String, err
}

// CrearReclamo valida el reclamo y lo carga con número no adivinable y clave
// de seguimiento, asignado al área de su categoría.
func (s *Store) CrearReclamo(ctx context.Context, in perfil.NuevoReclamo) (perfil.Reclamo, error) {
	n, err := in.Normalizar()
	if err != nil {
		return perfil.Reclamo{}, err
	}
	clave := n.ClaveIdempotencia
	n.ClaveIdempotencia = ""
	huella := dominio.Huella(n)

	var out perfil.Reclamo
	err = s.escribir(ctx, func(tx *sql.Tx) error {
		if hecho, err := s.idemBuscar(ctx, tx, perfil.HCrearReclamo, clave, huella, &out); err != nil || hecho {
			return err
		}
		area, err := s.areaCategoria(ctx, tx, n.Categoria)
		if err != nil {
			return err
		}
		num, err := numeroLibre(ctx, tx, prefijoReclamo, "reclamos", "numero")
		if err != nil {
			return err
		}
		secreto := dominio.NuevaClave()
		ahora := s.marcaTiempo()
		if _, err := tx.ExecContext(ctx, `INSERT INTO reclamos(numero,categoria_id,descripcion,direccion,lat,lon,estado,area,
			nombre,dni,email,telefono,creado,actualizado,clave_hash) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
			num, n.Categoria, n.Descripcion, n.Direccion, n.Lat, n.Lon, ReclamoRecibido, area,
			n.Vecino.Nombre, n.Vecino.DNI, n.Vecino.Email, n.Vecino.Telefono, ahora, ahora, dominio.HuellaClave(secreto)); err != nil {
			return err
		}
		if err := s.completarReclamo(ctx, tx, num, n); err != nil {
			return err
		}
		if err := historial(ctx, tx, num, ahora, area, "Reclamo recibido por "+textoIngreso(n.Canal)); err != nil {
			return err
		}
		out, err = reclamo(ctx, tx, num)
		if err != nil {
			return err
		}
		out.Vista = perfil.VistaTitular
		out.ClaveSeguimiento = secreto
		if err := s.purgar(ctx, tx); err != nil {
			return err
		}
		return s.idemGuardar(ctx, tx, perfil.HCrearReclamo, clave, huella, out)
	})
	return out, err
}

func historial(ctx context.Context, tx *sql.Tx, numero, fecha, oficina, detalle string) error {
	if _, err := tx.ExecContext(ctx, `INSERT INTO historial_reclamo(numero,fecha,oficina,detalle) VALUES(?,?,?,?)`,
		numero, fecha, oficina, detalle); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `UPDATE reclamos SET actualizado=? WHERE numero=?`, fecha, numero)
	return err
}

// ConsultarReclamo (perfil 0.1) devuelve la vista pública: número,
// categoría, área, estado y fechas. Sin descripción, dirección, coordenadas
// ni historial, que pueden tener datos personales.
func (s *Store) ConsultarReclamo(ctx context.Context, numero string) (perfil.Reclamo, error) {
	num, ok := canonico(prefijoReclamo, numero)
	if !ok {
		return perfil.Reclamo{}, errNoEncontrado("el reclamo")
	}
	r, err := reclamo(ctx, s.db, num)
	if err != nil {
		return r, err
	}
	return perfil.Publico(r), nil
}

// ConsultarReclamoTitular devuelve el reclamo completo a quien acredita la
// clave de seguimiento o el DNI que se dio al cargarlo.
func (s *Store) ConsultarReclamoTitular(ctx context.Context, numero string, c perfil.Credencial) (perfil.Reclamo, error) {
	num, ok := canonico(prefijoReclamo, numero)
	if !ok {
		return perfil.Reclamo{}, errNoEncontrado("el reclamo")
	}
	var r perfil.Reclamo
	err := s.acceder(ctx, "reclamo:"+num, func() error {
		var claveHash, dni string
		err := s.db.QueryRowContext(ctx, `SELECT clave_hash, COALESCE(dni,'') FROM reclamos WHERE numero=?`, num).Scan(&claveHash, &dni)
		if errors.Is(err, sql.ErrNoRows) || (err == nil && !credencialValida(claveHash, dni, c)) {
			return errNoEncontrado("el reclamo")
		}
		if err != nil {
			return err
		}
		r, err = reclamo(ctx, s.db, num)
		r.Vista = perfil.VistaTitular
		return err
	})
	s.ajustarReapertura(&r)
	return r, err
}

// reclamo lee el reclamo completo (uso interno y de gestión).
func reclamo(ctx context.Context, c consultor, numero string) (perfil.Reclamo, error) {
	var r perfil.Reclamo
	var lat, lon sql.NullFloat64
	var area, act sql.NullString
	err := c.QueryRowContext(ctx, `SELECT r.numero, c.nombre, r.descripcion, r.direccion, r.lat, r.lon, r.estado, r.area, r.creado, r.actualizado
		FROM reclamos r JOIN categorias_reclamo c ON c.id=r.categoria_id WHERE r.numero=?`, numero).
		Scan(&r.Numero, &r.Categoria, &r.Descripcion, &r.Direccion, &lat, &lon, &r.Estado, &area, &r.Creado, &act)
	if errors.Is(err, sql.ErrNoRows) {
		return r, errNoEncontrado("el reclamo")
	}
	if err != nil {
		return r, err
	}
	r.Area, r.Actualizado = area.String, act.String
	r.Lat, r.Lon = coordenada(lat), coordenada(lon)
	r.Historial, err = movimientos(ctx, c, `SELECT fecha,oficina,detalle FROM historial_reclamo WHERE numero=? ORDER BY id`, numero)
	if err != nil {
		return r, err
	}
	return r, extenderReclamo(ctx, c, &r)
}

func coordenada(v sql.NullFloat64) *float64 {
	if !v.Valid {
		return nil
	}
	return &v.Float64
}

// textoIngreso pone en palabras el canal por el que entró un caso.
func textoIngreso(canal string) string {
	switch canal {
	case CanalVentanilla:
		return "ventanilla"
	case CanalTelefono:
		return "teléfono"
	}
	return "canal digital"
}
