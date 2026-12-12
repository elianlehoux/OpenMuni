package plataforma

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"openmuni/internal/dominio"
	"openmuni/internal/perfil"
)

// Mascotas (perfil 0.3, mascotas): registro de perros y gatos, mascotas
// perdidas y encontradas con búsqueda pública, y el vínculo con los turnos
// de castración.
//
// Privacidad: la búsqueda pública nunca muestra el DNI ni una dirección, y
// el contacto de quien reporta solo si dio su consentimiento
// (mostrar_contacto). Sin consentimiento, quien reconoce a la mascota avisa
// a Zoonosis con el número del reporte.

var _ perfil.ConMascotas = (*Store)(nil)

const (
	prefijoMascota = "MAS"
	prefijoReporte = "PER"
	// Estados de un reporte de mascota.
	ReportePublicado = "publicado"
	ReporteResuelto  = "resuelto"
	// vigenciaAntirrabica: la vacuna se da una vez por año.
	vigenciaAntirrabica = 365
	// antiguedadReportes: la búsqueda muestra los reportes de los últimos
	// 90 días.
	antiguedadReportes = 90
)

// RegistrarMascota registra un perro o gato a nombre del vecino. Con
// aplicar = false solo valida (chip libre, sin registro repetido).
func (s *Store) RegistrarMascota(ctx context.Context, in perfil.NuevaMascota, aplicar bool) (perfil.Mascota, error) {
	n, err := in.Normalizar()
	if err != nil {
		return perfil.Mascota{}, err
	}
	if n.Antirrabica != "" && n.Antirrabica > s.ahora().Format(formatoDia) {
		return perfil.Mascota{}, dominio.ErrInvalido("fecha_futura", "antirrabica", "la fecha de la antirrábica no puede ser futura",
			"Pedile al vecino la fecha de la última vacuna, que figura en la libreta sanitaria.")
	}
	clave := n.ClaveIdempotencia
	n.ClaveIdempotencia = ""
	huella := dominio.Huella(n)
	var out perfil.Mascota
	err = s.escribir(ctx, func(tx *sql.Tx) error {
		if aplicar {
			if hecho, err := s.idemBuscar(ctx, tx, perfil.HRegistrarMascota, clave, huella, &out); err != nil || hecho {
				return err
			}
		}
		if n.Chip != "" {
			var x int
			err := tx.QueryRowContext(ctx, `SELECT 1 FROM mascotas WHERE chip=?`, n.Chip).Scan(&x)
			if err == nil {
				return dominio.ErrConflicto("chip_registrado", "ese número de microchip ya está registrado",
					"Pedile al vecino que revise el número; si la mascota ya está registrada, no hace falta registrarla de nuevo.")
			}
			if !errors.Is(err, sql.ErrNoRows) {
				return err
			}
		}
		var ya string
		err := tx.QueryRowContext(ctx, `SELECT id FROM mascotas WHERE dni=? AND especie=? AND lower(nombre)=lower(?)`, n.Vecino.DNI, n.Especie, n.Nombre).Scan(&ya)
		if err == nil {
			return dominio.ErrConflicto("mascota_ya_registrada", fmt.Sprintf("%s ya está registrada a nombre de ese DNI (id %s)", n.Nombre, ya),
				"Contale al vecino que ya figura; si es otra mascota con el mismo nombre, agregale algo al nombre para distinguirla.")
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		out = perfil.Mascota{Nombre: n.Nombre, Especie: n.Especie, Raza: n.Raza, Sexo: n.Sexo, Color: n.Color, Castrada: n.Castrada,
			Antirrabica: n.Antirrabica, Chip: n.Chip, Titular: n.Vecino.Nombre}
		if !aplicar {
			return nil
		}
		id, err := numeroLibre(ctx, tx, prefijoMascota, "mascotas", "id")
		if err != nil {
			return err
		}
		secreto := dominio.NuevaClave()
		ahora := s.marcaTiempo()
		if _, err := tx.ExecContext(ctx, `INSERT INTO mascotas(id,nombre,especie,raza,sexo,color,castrada,antirrabica,chip,titular,dni,email,telefono,clave_hash,creado)
			VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, id, n.Nombre, n.Especie, n.Raza, n.Sexo, n.Color, n.Castrada, n.Antirrabica, n.Chip,
			n.Vecino.Nombre, n.Vecino.DNI, n.Vecino.Email, n.Vecino.Telefono, dominio.HuellaClave(secreto), ahora); err != nil {
			return err
		}
		out.ID, out.Creado, out.ClaveSeguimiento = id, ahora, secreto
		if err := s.completarMascota(ctx, tx, &out); err != nil {
			return err
		}
		return s.idemGuardar(ctx, tx, perfil.HRegistrarMascota, clave, huella, out)
	})
	if err == nil && !aplicar {
		err = s.completarMascota(ctx, s.db, &out)
	}
	return out, err
}

// completarMascota calcula si la antirrábica está vigente y arma las
// sugerencias (castración y vacuna).
func (s *Store) completarMascota(ctx context.Context, c consultor, m *perfil.Mascota) error {
	hoy := s.ahora()
	m.AntirrabicaVigente = false
	if t, err := time.ParseInLocation(formatoDia, m.Antirrabica, s.loc); err == nil {
		m.AntirrabicaVigente = !t.AddDate(0, 0, vigenciaAntirrabica).Before(hoy)
	}
	m.Sugerencias = nil
	if !m.Castrada {
		var id, nombre string
		err := c.QueryRowContext(ctx, `SELECT id, nombre FROM servicios_turno WHERE castracion=1 ORDER BY id LIMIT 1`).Scan(&id, &nombre)
		switch {
		case err == nil && m.ID != "":
			m.Sugerencias = append(m.Sugerencias, fmt.Sprintf("No está castrada: puede sacar turno en «%s» (servicio %s) con reservar_turno, para mascota con mascota_id %s.", nombre, id, m.ID))
		case err == nil:
			m.Sugerencias = append(m.Sugerencias, fmt.Sprintf("No está castrada: después de registrarla puede sacar turno en «%s» (servicio %s).", nombre, id))
		case !errors.Is(err, sql.ErrNoRows):
			return err
		}
	}
	if !m.AntirrabicaVigente {
		m.Sugerencias = append(m.Sugerencias, "La antirrábica no está al día (se aplica una vez por año y es obligatoria): consultá en Zoonosis con contacto_de_area.")
	}
	return nil
}

// mascotaTitular lee una mascota y controla la credencial del titular.
func mascotaTitular(ctx context.Context, c consultor, id string, cred perfil.Credencial) (perfil.Mascota, error) {
	var m perfil.Mascota
	var dni, claveHash string
	err := c.QueryRowContext(ctx, `SELECT id,nombre,especie,raza,sexo,color,castrada,antirrabica,chip,titular,creado,dni,clave_hash FROM mascotas WHERE id=?`, id).
		Scan(&m.ID, &m.Nombre, &m.Especie, &m.Raza, &m.Sexo, &m.Color, &m.Castrada, &m.Antirrabica, &m.Chip, &m.Titular, &m.Creado, &dni, &claveHash)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && !credencialValida(claveHash, dni, cred)) {
		return m, errNoEncontrado("la mascota")
	}
	return m, err
}

// ConsultarMascota devuelve una mascota registrada a su titular.
func (s *Store) ConsultarMascota(ctx context.Context, id string, cred perfil.Credencial) (perfil.Mascota, error) {
	id, ok := canonico(prefijoMascota, id)
	if !ok {
		return perfil.Mascota{}, errNoEncontrado("la mascota")
	}
	var m perfil.Mascota
	err := s.acceder(ctx, "mascota:"+id, func() error {
		var err error
		m, err = mascotaTitular(ctx, s.db, id, cred)
		if err != nil {
			return err
		}
		return s.completarMascota(ctx, s.db, &m)
	})
	return m, err
}

// ReportarMascota publica una mascota perdida o encontrada. Si es una
// perdida registrada (mascota_id), exige la credencial del titular y
// completa los datos con el registro.
func (s *Store) ReportarMascota(ctx context.Context, in perfil.NuevoReporteMascota, aplicar bool) (perfil.ReporteMascota, error) {
	tipo := in.Tipo
	if tipo != perfil.ReportePerdida && tipo != perfil.ReporteEncontrada {
		return perfil.ReporteMascota{}, dominio.ErrInvalido("tipo_invalido", "tipo", "el reporte tiene que ser de una mascota perdida o encontrada", "")
	}
	n, err := in.Normalizar()
	if err != nil {
		return perfil.ReporteMascota{}, err
	}
	n.Tipo = tipo
	hoy := s.ahora().Format(formatoDia)
	if n.Fecha == "" {
		n.Fecha = hoy
	}
	if n.Fecha > hoy || n.Fecha < s.ahora().AddDate(0, 0, -antiguedadReportes).Format(formatoDia) {
		return perfil.ReporteMascota{}, dominio.ErrInvalido("fecha_invalida", "fecha", "la fecha tiene que ser de los últimos 90 días y no futura",
			"Preguntale al vecino qué día se perdió o la encontró.")
	}
	if n.MascotaID != "" && tipo == perfil.ReporteEncontrada {
		return perfil.ReporteMascota{}, dominio.ErrInvalido("dato_no_admitido", "mascota_id", "mascota_id solo se usa para avisar que se perdió una mascota propia registrada",
			"Para una mascota encontrada, describila (especie, color, señas) sin mascota_id.")
	}
	clave := n.ClaveIdempotencia
	n.ClaveIdempotencia = ""
	huella := dominio.Huella(n)
	var out perfil.ReporteMascota
	escribirReporte := func() error {
		return s.escribir(ctx, func(tx *sql.Tx) error {
			if aplicar {
				if hecho, err := s.idemBuscar(ctx, tx, herramientaReporte(tipo), clave, huella, &out); err != nil || hecho {
					return err
				}
			}
			r := n
			if r.MascotaID != "" {
				id, ok := canonico(prefijoMascota, r.MascotaID)
				if !ok {
					return errNoEncontrado("la mascota")
				}
				m, err := mascotaTitular(ctx, tx, id, r.Credencial)
				if err != nil {
					return err
				}
				var ya string
				err = tx.QueryRowContext(ctx, `SELECT numero FROM reportes_mascota WHERE mascota_id=? AND estado=? AND tipo=?`, id, ReportePublicado, perfil.ReportePerdida).Scan(&ya)
				if err == nil {
					return dominio.ErrConflicto("reporte_ya_publicado", fmt.Sprintf("%s ya figura como perdida (reporte %s)", m.Nombre, ya),
						"Contale al vecino que el aviso ya está publicado; no hace falta repetirlo.")
				}
				if !errors.Is(err, sql.ErrNoRows) {
					return err
				}
				r.MascotaID = id
				r.Especie = siVacio(r.Especie, m.Especie)
				r.Nombre = siVacio(r.Nombre, m.Nombre)
				r.Raza = siVacio(r.Raza, m.Raza)
				r.Color = siVacio(r.Color, m.Color)
				if m.Chip != "" && !strings.Contains(r.Senas, "chip") {
					r.Senas = strings.TrimSpace(r.Senas + " Tiene microchip.")
				}
			}
			out = perfil.ReporteMascota{Tipo: tipo, Especie: r.Especie, Nombre: r.Nombre, Raza: r.Raza, Color: r.Color, Senas: r.Senas,
				Zona: r.Zona, Fecha: r.Fecha, Foto: r.Foto, Estado: ReportePublicado}
			if !aplicar {
				return nil
			}
			num, err := numeroLibre(ctx, tx, prefijoReporte, "reportes_mascota", "numero")
			if err != nil {
				return err
			}
			secreto := dominio.NuevaClave()
			var mid any
			if r.MascotaID != "" {
				mid = r.MascotaID
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO reportes_mascota(numero,tipo,mascota_id,especie,nombre,raza,color,senas,zona,fecha,foto,
				contacto_nombre,contacto_telefono,contacto_email,mostrar_contacto,estado,clave_hash,creado) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
				num, tipo, mid, r.Especie, r.Nombre, r.Raza, r.Color, r.Senas, r.Zona, r.Fecha, r.Foto,
				r.Contacto.Nombre, r.Contacto.Telefono, r.Contacto.Email, r.MostrarContacto, ReportePublicado, dominio.HuellaClave(secreto), s.marcaTiempo()); err != nil {
				return err
			}
			out, err = s.reporte(ctx, tx, num)
			if err != nil {
				return err
			}
			out.ClaveSeguimiento = secreto
			return s.idemGuardar(ctx, tx, herramientaReporte(tipo), clave, huella, out)
		})
	}
	if n.MascotaID != "" {
		id, _ := canonico(prefijoMascota, n.MascotaID)
		err = s.acceder(ctx, "mascota:"+id, escribirReporte)
	} else {
		err = escribirReporte()
	}
	if err == nil && !aplicar {
		out.ComoContactar, err = s.comoContactar(ctx, s.db, out.Numero, n.MostrarContacto, n.Contacto)
	}
	return out, err
}

func herramientaReporte(tipo string) string {
	if tipo == perfil.ReporteEncontrada {
		return perfil.HMascotaHallada
	}
	return perfil.HMascotaPerdida
}

// telefonoZoonosis busca el teléfono del área que recibe los avisos de
// mascotas.
func telefonoZoonosis(ctx context.Context, c consultor) (string, error) {
	var tel string
	err := c.QueryRowContext(ctx, `SELECT telefono FROM (
		SELECT telefono, 0 AS p FROM telefonos_utiles WHERE lower(area) LIKE '%zoonosis%' OR lower(servicio) LIKE '%zoonosis%'
		UNION ALL SELECT telefono, 1 FROM oficinas WHERE lower(area) LIKE '%zoonosis%' AND telefono <> '')
		ORDER BY p LIMIT 1`).Scan(&tel)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return tel, err
}

// comoContactar arma el texto para quien reconoce a la mascota.
func (s *Store) comoContactar(ctx context.Context, c consultor, numero string, mostrar bool, contacto perfil.Vecino) (string, error) {
	if mostrar {
		quien := strings.TrimSpace(contacto.Nombre)
		medio := siVacio(contacto.Telefono, contacto.Email)
		if quien == "" {
			return "Comunicate al " + medio + ".", nil
		}
		return "Comunicate con " + quien + " al " + medio + ".", nil
	}
	tel, err := telefonoZoonosis(ctx, c)
	if err != nil {
		return "", err
	}
	ref := "con el número del reporte"
	if numero != "" {
		ref = "con el número " + numero
	}
	if tel == "" {
		return "Avisá al municipio " + ref + ": ellos contactan a quien la reportó.", nil
	}
	return "Avisá a Zoonosis al " + tel + " " + ref + ": ellos contactan a quien la reportó.", nil
}

// reporte lee un reporte en su vista pública.
func (s *Store) reporte(ctx context.Context, c consultor, numero string) (perfil.ReporteMascota, error) {
	var r perfil.ReporteMascota
	var nombre, tel, email string
	var mostrar bool
	err := c.QueryRowContext(ctx, `SELECT numero,tipo,especie,nombre,raza,color,senas,zona,fecha,foto,estado,contacto_nombre,contacto_telefono,contacto_email,mostrar_contacto
		FROM reportes_mascota WHERE numero=?`, numero).Scan(&r.Numero, &r.Tipo, &r.Especie, &r.Nombre, &r.Raza, &r.Color, &r.Senas, &r.Zona,
		&r.Fecha, &r.Foto, &r.Estado, &nombre, &tel, &email, &mostrar)
	if errors.Is(err, sql.ErrNoRows) {
		return r, errNoEncontrado("el reporte")
	}
	if err != nil {
		return r, err
	}
	contacto := perfil.Vecino{Nombre: nombre, Telefono: tel, Email: email}
	if mostrar {
		r.Contacto = strings.TrimSpace(nombre + " " + siVacio(tel, email))
	}
	r.ComoContactar, err = s.comoContactar(ctx, c, r.Numero, mostrar, contacto)
	return r, err
}

// BuscarMascotasPerdidas busca en los reportes publicados de los últimos 90
// días. Es pública: devuelve la vista sin DNI ni dirección.
func (s *Store) BuscarMascotasPerdidas(ctx context.Context, f perfil.FiltroMascotas) ([]perfil.ReporteMascota, error) {
	desde := s.ahora().AddDate(0, 0, -antiguedadReportes).Format(formatoDia)
	rows, err := s.db.QueryContext(ctx, `SELECT numero, zona, nombre, raza, color, senas FROM reportes_mascota
		WHERE estado=? AND fecha >= ? AND (?='' OR tipo=?) AND (?='' OR especie=?) ORDER BY fecha DESC, numero LIMIT 500`,
		ReportePublicado, desde, f.Tipo, f.Tipo, f.Especie, f.Especie)
	if err != nil {
		return nil, err
	}
	zona := dominio.Plegar(f.Zona)
	terminos := dominio.Terminos(f.Texto)
	type candidato struct {
		num      string
		aciertos int
	}
	var cands []candidato
	for rows.Next() {
		var num, z, nombre, raza, color, senas string
		if err := rows.Scan(&num, &z, &nombre, &raza, &color, &senas); err != nil {
			rows.Close()
			return nil, err
		}
		if zona != "" {
			pz := dominio.Plegar(z)
			if !strings.Contains(pz, zona) && !strings.Contains(zona, pz) && !algunaCoincide(dominio.Terminos(z), dominio.Terminos(f.Zona)) {
				continue
			}
		}
		aciertos := coincidencias(dominio.Terminos(strings.Join([]string{nombre, raza, color, senas}, " ")), terminos)
		if len(terminos) > 0 && aciertos == 0 {
			continue
		}
		cands = append(cands, candidato{num, aciertos})
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// Primero los que coinciden con más términos; a igualdad, los más nuevos.
	slices.SortStableFunc(cands, func(a, b candidato) int { return b.aciertos - a.aciertos })
	out := []perfil.ReporteMascota{}
	for _, c := range cands {
		if len(out) == 20 {
			break
		}
		r, err := s.reporte(ctx, s.db, c.num)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, nil
}

// algunaCoincide dice si algún término de q se parece a alguno de texto.
func algunaCoincide(texto, q []string) bool {
	for _, a := range q {
		for _, b := range texto {
			if dominio.Coinciden(a, b) {
				return true
			}
		}
	}
	return false
}

// coincidencias cuenta cuántos términos de q se parecen a alguno de texto.
func coincidencias(texto, q []string) int {
	n := 0
	for _, a := range q {
		if algunaCoincide(texto, []string{a}) {
			n++
		}
	}
	return n
}

// ResolverReporteMascota (gestión) saca un reporte de la búsqueda pública
// cuando la mascota apareció.
func (s *Store) ResolverReporteMascota(ctx context.Context, numero, detalle string) (perfil.ReporteMascota, error) {
	num, ok := canonico(prefijoReporte, numero)
	if !ok {
		return perfil.ReporteMascota{}, dominio.ErrFaltante("reporte_inexistente", fmt.Sprintf("no existe el reporte %q", numero), "Revisá el número.")
	}
	if _, err := dominio.Linea("detalle", detalle, false, dominio.MaxDetalle); err != nil {
		return perfil.ReporteMascota{}, err
	}
	var out perfil.ReporteMascota
	err := s.escribir(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE reportes_mascota SET estado=? WHERE numero=? AND estado=?`, ReporteResuelto, num, ReportePublicado)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return dominio.ErrConflicto("reporte_no_publicado", "ese reporte no existe o ya está resuelto", "Revisá el número en el listado.")
		}
		out, err = s.reporte(ctx, tx, num)
		return err
	})
	return out, err
}

// cargarReportesSemilla carga reportes de ejemplo (con número fijo, para
// que Cargar siga siendo idempotente).
func (s *Store) cargarReportesSemilla(ctx context.Context, tx *sql.Tx, l []ReporteSemilla) error {
	for _, m := range l {
		n, err := m.NuevoReporteMascota.Normalizar()
		if err != nil {
			return err
		}
		if n.Fecha == "" {
			n.Fecha = s.ahora().Format(formatoDia)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO reportes_mascota(numero,tipo,especie,nombre,raza,color,senas,zona,fecha,foto,
			contacto_nombre,contacto_telefono,contacto_email,mostrar_contacto,estado,clave_hash,creado) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
			ON CONFLICT(numero) DO NOTHING`, m.Numero, m.Tipo, n.Especie, n.Nombre, n.Raza, n.Color, n.Senas, n.Zona, n.Fecha, n.Foto,
			n.Contacto.Nombre, n.Contacto.Telefono, n.Contacto.Email, n.MostrarContacto, ReportePublicado,
			dominio.HuellaClave(dominio.NuevaClave()), s.marcaTiempo()); err != nil {
			return err
		}
	}
	return nil
}
