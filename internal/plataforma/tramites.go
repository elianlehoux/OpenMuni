package plataforma

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"openmuni/internal/dominio"
	"openmuni/internal/perfil"
)

// ---- Catálogo ----

type filaTramite struct {
	resumen perfil.TramiteResumen
	doc     dominio.Documento
}

// BuscarTramites ordena el catálogo por parecido con lo que dijo el vecino
// (ver dominio.Puntuar): no exige todas las palabras, entiende sinónimos,
// plurales y acentos. Una consulta vacía o de palabras vacías ("de la")
// devuelve todo el catálogo; una de puros símbolos, nada.
func (s *Store) BuscarTramites(ctx context.Context, texto string) ([]perfil.TramiteResumen, error) {
	texto, err := dominio.Linea("texto", texto, false, dominio.MaxBusqueda)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id,nombre,COALESCE(area,''),COALESCE(descripcion,''),online,palabras FROM tramites ORDER BY nombre`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var filas []filaTramite
	for rows.Next() {
		var f filaTramite
		var pal string
		if err := rows.Scan(&f.resumen.ID, &f.resumen.Nombre, &f.resumen.Area, &f.doc.Descripcion, &f.resumen.Online, &pal); err != nil {
			return nil, err
		}
		f.resumen.Organismo = s.muni.ID
		f.doc.Nombre, f.doc.Area = f.resumen.Nombre, f.resumen.Area
		if err := json.Unmarshal([]byte(pal), &f.doc.Palabras); err != nil {
			// Bases de la versión 0.1: palabras sueltas separadas por espacios.
			f.doc.Palabras = strings.Fields(pal)
		}
		filas = append(filas, f)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := []perfil.TramiteResumen{}
	if dominio.ConsultaGeneral(texto) {
		for _, f := range filas {
			out = append(out, f.resumen)
		}
		return out, nil
	}
	docs := make([]dominio.Documento, len(filas))
	for i, f := range filas {
		docs[i] = f.doc
	}
	for _, r := range dominio.Puntuar(texto, docs) {
		out = append(out, filas[r.Indice].resumen)
	}
	return out, nil
}

// VerTramite devuelve la ficha.
func (s *Store) VerTramite(ctx context.Context, id string) (perfil.Tramite, error) {
	id, err := dominio.ID("id", id, perfil.HBuscarTramites)
	if err != nil {
		return perfil.Tramite{}, err
	}
	return s.tramite(ctx, s.db, id)
}

func (s *Store) tramite(ctx context.Context, c consultor, id string) (perfil.Tramite, error) {
	var t perfil.Tramite
	var req, campos string
	var area, desc, costo, plazo, donde, serv sql.NullString
	err := c.QueryRowContext(ctx, `SELECT id,nombre,area,descripcion,requisitos,costo,plazo,donde,online,servicio_turno,campos
		FROM tramites WHERE id=?`, id).Scan(&t.ID, &t.Nombre, &area, &desc, &req, &costo, &plazo, &donde, &t.Online, &serv, &campos)
	if errors.Is(err, sql.ErrNoRows) {
		e := dominio.ErrFaltante("tramite_inexistente", fmt.Sprintf("no existe el trámite %q", id),
			"Usá buscar_tramites para encontrar el id correcto del trámite.")
		return t, e.Con(perfil.HBuscarTramites)
	}
	if err != nil {
		return t, err
	}
	t.Area, t.Descripcion, t.Costo, t.Plazo, t.Donde, t.ServicioTurno = area.String, desc.String, costo.String, plazo.String, donde.String, serv.String
	if err := json.Unmarshal([]byte(req), &t.Requisitos); err != nil {
		return t, fmt.Errorf("requisitos del trámite %q: %w", id, err)
	}
	if err := json.Unmarshal([]byte(campos), &t.Campos); err != nil {
		return t, fmt.Errorf("campos del trámite %q: %w", id, err)
	}
	t.Requisitos = nn(t.Requisitos)
	return t, nil
}

// ---- Expedientes ----

// IniciarTramite valida el pedido (titular, formulario del trámite) y abre
// un expediente con número no adivinable y clave de seguimiento. Con la
// misma clave de idempotencia y los mismos datos devuelve el mismo
// expediente sin abrir otro.
func (s *Store) IniciarTramite(ctx context.Context, in perfil.NuevoTramite) (perfil.Expediente, error) {
	n, err := in.Normalizar()
	if err != nil {
		return perfil.Expediente{}, err
	}
	t, err := s.tramite(ctx, s.db, n.TramiteID)
	if err != nil {
		return perfil.Expediente{}, err
	}
	if !t.Online {
		return perfil.Expediente{}, dominio.ErrRegla("tramite_no_online", "tramite_id",
			fmt.Sprintf("el trámite «%s» no se puede iniciar online", t.Nombre),
			"Explicale al vecino dónde se hace según la ficha del trámite (ver_tramite).")
	}
	if n.Datos, err = perfil.ValidarDatos(t, n.Datos); err != nil {
		return perfil.Expediente{}, err
	}
	clave := n.ClaveIdempotencia
	n.ClaveIdempotencia = ""
	huella := dominio.Huella(n)

	var out perfil.Expediente
	err = s.escribir(ctx, func(tx *sql.Tx) error {
		if hecho, err := s.idemBuscar(ctx, tx, perfil.HIniciarTramite, clave, huella, &out); err != nil || hecho {
			return err
		}
		num, err := numeroLibre(ctx, tx, prefijoExpediente, "expedientes", "numero")
		if err != nil {
			return err
		}
		secreto := dominio.NuevaClave()
		ahora := s.marcaTiempo()
		datos, _ := json.Marshal(n.Datos)
		area := siVacio(t.Area, "Mesa de entradas")
		if _, err := tx.ExecContext(ctx, `INSERT INTO expedientes(numero,tramite_id,titular,dni,email,telefono,datos,estado,area_actual,creado,clave_hash)
			VALUES(?,?,?,?,?,?,?,?,?,?,?)`, num, t.ID, n.Vecino.Nombre, n.Vecino.DNI, n.Vecino.Email, n.Vecino.Telefono, string(datos),
			"iniciado", area, ahora, dominio.HuellaClave(secreto)); err != nil {
			return err
		}
		mov := perfil.Movimiento{Fecha: ahora, Oficina: "Mesa de entradas digital", Detalle: "Trámite iniciado por el vecino por canal digital"}
		if _, err := tx.ExecContext(ctx, `INSERT INTO movimientos_expediente(numero,fecha,oficina,detalle) VALUES(?,?,?,?)`,
			num, mov.Fecha, mov.Oficina, mov.Detalle); err != nil {
			return err
		}
		if err := s.completarExpediente(ctx, tx, num, t, n.Vecino); err != nil {
			return err
		}
		out = perfil.Expediente{Numero: num, Tramite: t.Nombre, Titular: n.Vecino.Nombre, Estado: "iniciado", AreaActual: area,
			Creado: ahora, Movimientos: []perfil.Movimiento{mov}, ClaveSeguimiento: secreto}
		if err := extenderExpediente(ctx, tx, &out); err != nil {
			return err
		}
		if err := s.purgar(ctx, tx); err != nil {
			return err
		}
		return s.idemGuardar(ctx, tx, perfil.HIniciarTramite, clave, huella, out)
	})
	return out, err
}

// ConsultarExpediente (perfil 0.1) exige el DNI del titular.
func (s *Store) ConsultarExpediente(ctx context.Context, numero, dni string) (perfil.Expediente, error) {
	var c perfil.Credencial
	if strings.TrimSpace(dni) != "" {
		d, err := dominio.NormalizarDNI("dni", dni)
		if err != nil {
			return perfil.Expediente{}, err
		}
		c.DNI = d
	}
	return s.ConsultarExpedienteTitular(ctx, numero, c)
}

// ConsultarExpedienteTitular muestra el expediente a quien acredita la clave
// de seguimiento o el DNI del titular. Cuenta los intentos fallidos.
func (s *Store) ConsultarExpedienteTitular(ctx context.Context, numero string, c perfil.Credencial) (perfil.Expediente, error) {
	num, ok := canonico(prefijoExpediente, numero)
	if !ok {
		return perfil.Expediente{}, errNoEncontrado("el expediente")
	}
	var e perfil.Expediente
	err := s.acceder(ctx, "expediente:"+num, func() error {
		var dni, claveHash string
		var area sql.NullString
		err := s.db.QueryRowContext(ctx, `SELECT e.numero, t.nombre, e.titular, e.estado, e.area_actual, e.creado, e.dni, e.clave_hash
			FROM expedientes e JOIN tramites t ON t.id=e.tramite_id WHERE e.numero=?`, num).
			Scan(&e.Numero, &e.Tramite, &e.Titular, &e.Estado, &area, &e.Creado, &dni, &claveHash)
		if errors.Is(err, sql.ErrNoRows) || (err == nil && !credencialValida(claveHash, dni, c)) {
			return errNoEncontrado("el expediente")
		}
		if err != nil {
			return err
		}
		e.AreaActual = area.String
		e.Movimientos, err = movimientos(ctx, s.db, `SELECT fecha,oficina,detalle FROM movimientos_expediente WHERE numero=? ORDER BY id`, num)
		if err != nil {
			return err
		}
		return extenderExpediente(ctx, s.db, &e)
	})
	return e, err
}

func movimientos(ctx context.Context, c consultor, q, numero string) ([]perfil.Movimiento, error) {
	rows, err := c.QueryContext(ctx, q, numero)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []perfil.Movimiento
	for rows.Next() {
		var m perfil.Movimiento
		var of sql.NullString
		if err := rows.Scan(&m.Fecha, &of, &m.Detalle); err != nil {
			return nil, err
		}
		m.Oficina = of.String
		out = append(out, m)
	}
	return out, rows.Err()
}
