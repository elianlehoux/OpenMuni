package plataforma

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"openmuni/internal/dominio"
	"openmuni/internal/perfil"
)

// Expedientes reales (perfil 0.3, expedientes_avanzados): carátula,
// estados cerrados con transiciones válidas, pases entre áreas con
// recepción, observaciones que el vecino responde y plazo estimado.

var _ perfil.ConExpedientesAvanzados = (*Store)(nil)

// Estados de un expediente.
const (
	ExpIniciado   = "iniciado"
	ExpEnRevision = "en_revision"
	ExpObservado  = "observado"
	ExpAprobado   = "aprobado"
	ExpRechazado  = "rechazado"
	ExpFinalizado = "finalizado"
	ExpArchivado  = "archivado"
)

// transicionesExpediente: el flujo válido de un expediente.
var transicionesExpediente = map[string][]string{
	ExpIniciado:   {ExpEnRevision, ExpObservado, ExpRechazado},
	ExpEnRevision: {ExpObservado, ExpAprobado, ExpRechazado},
	ExpObservado:  {ExpEnRevision, ExpRechazado, ExpArchivado},
	ExpAprobado:   {ExpFinalizado},
	ExpRechazado:  {ExpArchivado},
	ExpFinalizado: {ExpArchivado},
}

// estadoExpediente acepta el alias en_curso de la versión anterior.
func estadoExpediente(e string) string {
	if e == "en_curso" {
		return ExpEnRevision
	}
	return e
}

func errTransicionExpediente(actual, nuevo string) error {
	validos := transicionesExpediente[actual]
	que := "Ese expediente ya terminó su recorrido."
	if len(validos) > 0 {
		que = "Desde " + actual + " se puede pasar a: " + strings.Join(validos, ", ") + "."
	}
	return dominio.ErrConflicto("transicion_invalida", fmt.Sprintf("no se puede pasar el expediente de %s a %s", actual, nuevo), que)
}

// areasValidas son las áreas que existen en el organismo: las de trámites,
// categorías, cuadrillas, servicios y oficinas, más Mesa de entradas.
func areasValidas(ctx context.Context, c consultor) (map[string]string, error) {
	rows, err := c.QueryContext(ctx, `SELECT area FROM tramites UNION SELECT area FROM categorias_reclamo UNION SELECT area FROM cuadrillas
		UNION SELECT area FROM servicios_turno UNION SELECT area FROM oficinas`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	m := map[string]string{dominio.Plegar("Mesa de entradas"): "Mesa de entradas"}
	for rows.Next() {
		var a sql.NullString
		if err := rows.Scan(&a); err != nil {
			return nil, err
		}
		if strings.TrimSpace(a.String) != "" {
			m[dominio.Plegar(a.String)] = a.String
		}
	}
	return m, rows.Err()
}

// validarArea devuelve el nombre canónico del área o un error con la lista.
func validarArea(ctx context.Context, c consultor, campo, area string) (string, error) {
	area, err := dominio.Linea(campo, area, true, dominio.MaxNombre)
	if err != nil {
		return "", err
	}
	m, err := areasValidas(ctx, c)
	if err != nil {
		return "", err
	}
	if v, ok := m[dominio.Plegar(area)]; ok {
		return v, nil
	}
	var l []string
	for _, v := range m {
		l = append(l, v)
	}
	slices.Sort(l)
	return "", dominio.ErrInvalido("area_inexistente", campo, fmt.Sprintf("el área %q no existe en el organismo", area),
		"Usá una de: "+strings.Join(l, ", ")+".")
}

// caratula del expediente: "PÉREZ, ANA s/ Registro de mascota".
func caratula(titular, tramite string) string {
	return strings.ToUpper(strings.TrimSpace(titular)) + " s/ " + tramite
}

// completarExpediente guarda dentro de tx la carátula, la fecha estimada y
// el consentimiento de avisos de un expediente recién iniciado.
func (s *Store) completarExpediente(ctx context.Context, tx *sql.Tx, num string, t perfil.Tramite, v perfil.Vecino) error {
	var plazo sql.NullInt64
	if err := tx.QueryRowContext(ctx, `SELECT plazo_dias FROM tramites WHERE id=?`, t.ID).Scan(&plazo); err != nil {
		return err
	}
	var estimada any
	if plazo.Int64 > 0 {
		f, err := fechaHabil(ctx, tx, s.ahora(), int(plazo.Int64))
		if err != nil {
			return err
		}
		estimada = f.Format(formatoDia)
	}
	acepta := v.AceptaAvisos && (v.Email != "" || v.Telefono != "")
	_, err := tx.ExecContext(ctx, `UPDATE expedientes SET caratula=?, fecha_estimada=?, acepta_avisos=? WHERE numero=?`,
		caratula(v.Nombre, t.Nombre), estimada, acepta, num)
	return err
}

// extenderExpediente completa carátula, plazo, observaciones, pase
// pendiente y el próximo paso en palabras.
func extenderExpediente(ctx context.Context, c consultor, e *perfil.Expediente) error {
	e.Estado = estadoExpediente(e.Estado)
	var plazo sql.NullInt64
	var estimada sql.NullString
	err := c.QueryRowContext(ctx, `SELECT e.caratula, t.plazo_dias, e.fecha_estimada FROM expedientes e JOIN tramites t ON t.id=e.tramite_id WHERE e.numero=?`, e.Numero).
		Scan(&e.Caratula, &plazo, &estimada)
	if err != nil {
		return err
	}
	e.PlazoDiasHabiles = int(plazo.Int64)
	e.FechaEstimada = ""
	if slices.Contains([]string{ExpIniciado, ExpEnRevision, ExpObservado}, e.Estado) {
		e.FechaEstimada = estimada.String
	}
	rows, err := c.QueryContext(ctx, `SELECT id, area, texto, creada, COALESCE(respuesta,''), adjuntos, COALESCE(respondida,'')
		FROM observaciones_expediente WHERE numero=? ORDER BY id`, e.Numero)
	if err != nil {
		return err
	}
	e.Observaciones = nil
	for rows.Next() {
		var o perfil.Observacion
		var adj string
		if err := rows.Scan(&o.ID, &o.Area, &o.Texto, &o.Fecha, &o.Respuesta, &adj, &o.Respondida); err != nil {
			rows.Close()
			return err
		}
		_ = json.Unmarshal([]byte(adj), &o.Adjuntos)
		e.Observaciones = append(e.Observaciones, o)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	var hacia string
	err = c.QueryRowContext(ctx, `SELECT hacia FROM pases_expediente WHERE numero=? AND recibido IS NULL ORDER BY id DESC LIMIT 1`, e.Numero).Scan(&hacia)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	e.PasePendiente = hacia
	e.ProximoPaso = proximoPasoExpediente(*e)
	return nil
}

// proximoPasoExpediente dice qué sigue, para leérselo al vecino.
func proximoPasoExpediente(e perfil.Expediente) string {
	area := siVacio(e.AreaActual, "el área")
	cuando := ""
	if e.FechaEstimada != "" {
		if t, err := time.Parse(formatoDia, e.FechaEstimada); err == nil {
			cuando = " La fecha estimada de resolución es el " + dominio.DiaEnPalabras(t) + "."
		}
	}
	switch e.Estado {
	case ExpIniciado:
		return "Está en " + area + ", esperando que lo tomen para revisarlo. No hace falta hacer nada por ahora." + cuando
	case ExpEnRevision:
		if e.PasePendiente != "" {
			return "Se envió a " + e.PasePendiente + " y está por recibirse allí. No hace falta hacer nada por ahora." + cuando
		}
		return "Lo está revisando " + area + ". No hace falta hacer nada por ahora." + cuando
	case ExpObservado:
		for _, o := range e.Observaciones {
			if o.Respondida == "" {
				return "El área pidió una corrección: «" + o.Texto + "». Hay que responderla con responder_observacion (texto y, si hace falta, enlaces a documentos)."
			}
		}
		return "El área hizo una observación; consultá en " + area + "."
	case ExpAprobado:
		return "Está aprobado. Falta que " + area + " lo termine (por ejemplo, la emisión o la entrega); le avisan cuando esté."
	case ExpRechazado:
		motivo := ""
		if n := len(e.Movimientos); n > 0 {
			motivo = " Motivo: " + strings.TrimPrefix(e.Movimientos[n-1].Detalle, "Rechazado: ")
		}
		return "Fue rechazado." + motivo + " Si corresponde, puede iniciar el trámite de nuevo o consultar en " + area + "."
	case ExpFinalizado:
		return "Terminó: no hay nada más que hacer."
	case ExpArchivado:
		return "Está archivado: no hay nada más que hacer."
	}
	return ""
}

// expedienteInterno lee el expediente completo (gestión).
func (s *Store) expedienteInterno(ctx context.Context, c consultor, num string) (perfil.Expediente, error) {
	var e perfil.Expediente
	var area sql.NullString
	err := c.QueryRowContext(ctx, `SELECT e.numero, t.nombre, e.titular, e.estado, e.area_actual, e.creado
		FROM expedientes e JOIN tramites t ON t.id=e.tramite_id WHERE e.numero=?`, num).
		Scan(&e.Numero, &e.Tramite, &e.Titular, &e.Estado, &area, &e.Creado)
	if errors.Is(err, sql.ErrNoRows) {
		return e, faltaExpediente(num)
	}
	if err != nil {
		return e, err
	}
	e.AreaActual = area.String
	if e.Movimientos, err = movimientos(ctx, c, `SELECT fecha,oficina,detalle FROM movimientos_expediente WHERE numero=? ORDER BY id`, num); err != nil {
		return e, err
	}
	return e, extenderExpediente(ctx, c, &e)
}

// ExpedienteInterno devuelve un expediente completo para un empleado.
func (s *Store) ExpedienteInterno(ctx context.Context, numero string) (perfil.Expediente, error) {
	num, ok := canonico(prefijoExpediente, numero)
	if !ok {
		return perfil.Expediente{}, faltaExpediente(numero)
	}
	return s.expedienteInterno(ctx, s.db, num)
}

func movimiento(ctx context.Context, tx *sql.Tx, num, fecha, oficina, detalle string) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO movimientos_expediente(numero,fecha,oficina,detalle) VALUES(?,?,?,?)`, num, fecha, oficina, detalle)
	return err
}

// cambiarEstadoExpediente aplica una transición dentro de tx y encola el
// aviso al titular si lo pidió.
func (s *Store) cambiarEstadoExpediente(ctx context.Context, tx *sql.Tx, num, nuevo, oficina, detalle string) error {
	var actual string
	if err := tx.QueryRowContext(ctx, `SELECT estado FROM expedientes WHERE numero=?`, num).Scan(&actual); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return faltaExpediente(num)
		}
		return err
	}
	actual = estadoExpediente(actual)
	if !slices.Contains(transicionesExpediente[actual], nuevo) {
		return errTransicionExpediente(actual, nuevo)
	}
	alias := actual
	if actual == ExpEnRevision {
		alias = "en_curso" // bases de la versión anterior
	}
	res, err := tx.ExecContext(ctx, `UPDATE expedientes SET estado=? WHERE numero=? AND estado IN (?,?)`, nuevo, num, actual, alias)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return dominio.ErrConflicto("expediente_modificado", "el expediente cambió mientras se procesaba", "Volvé a cargarlo y reintentá.")
	}
	ahora := s.marcaTiempo()
	if err := movimiento(ctx, tx, num, ahora, oficina, detalle); err != nil {
		return err
	}
	var c contactoAviso
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(email,''), COALESCE(telefono,''), acepta_avisos FROM expedientes WHERE numero=?`, num).
		Scan(&c.email, &c.telefono, &c.acepta); err != nil {
		return err
	}
	novedad := "pasó a " + textoEstado(nuevo)
	if nuevo == ExpObservado || nuevo == ExpRechazado {
		novedad += " (" + detalle + ")"
	}
	return s.encolarAviso(ctx, tx, c, num, "Tu expediente "+num+": "+strings.ReplaceAll(nuevo, "_", " "), cuerpoAviso("expediente", num, novedad))
}

// CambiarEstadoExpediente (gestión) mueve el expediente por el flujo:
// observar (el detalle es la observación que ve el vecino), aprobar,
// rechazar (con motivo), finalizar o archivar.
func (s *Store) CambiarEstadoExpediente(ctx context.Context, numero, estado, oficina, detalle string) (perfil.Expediente, error) {
	num, ok := canonico(prefijoExpediente, numero)
	if !ok {
		return perfil.Expediente{}, faltaExpediente(numero)
	}
	estado = estadoExpediente(estado)
	if !slices.Contains(perfil.EstadosExpediente, estado) {
		return perfil.Expediente{}, dominio.ErrInvalido("estado_invalido", "estado", fmt.Sprintf("el estado %q no existe", estado),
			"Usá uno de: "+strings.Join(perfil.EstadosExpediente, ", ")+".")
	}
	oficina, err := dominio.Linea("oficina", oficina, false, dominio.MaxNombre)
	if err != nil {
		return perfil.Expediente{}, err
	}
	obligatorio := estado == ExpObservado || estado == ExpRechazado
	detalle, err = motivoObligatorio("detalle", detalle, obligatorio, "para observar o rechazar un expediente hace falta el motivo",
		"Escribí en detalle qué tiene que corregir el vecino o por qué se rechaza; el vecino lo ve.")
	if err != nil {
		return perfil.Expediente{}, err
	}
	var out perfil.Expediente
	err = s.escribir(ctx, func(tx *sql.Tx) error {
		e, err := s.expedienteInterno(ctx, tx, num)
		if err != nil {
			return err
		}
		oficina = siVacio(oficina, e.AreaActual)
		texto := detalle
		switch estado {
		case ExpObservado:
			if _, err := tx.ExecContext(ctx, `INSERT INTO observaciones_expediente(numero,area,texto,creada) VALUES(?,?,?,?)`,
				num, oficina, detalle, s.marcaTiempo()); err != nil {
				return err
			}
			texto = "Observado: " + detalle
		case ExpRechazado:
			texto = "Rechazado: " + detalle
		default:
			if texto == "" {
				texto = "Estado: " + strings.ReplaceAll(estado, "_", " ")
			}
		}
		if err := s.cambiarEstadoExpediente(ctx, tx, num, estado, oficina, texto); err != nil {
			return err
		}
		out, err = s.expedienteInterno(ctx, tx, num)
		return err
	})
	return out, err
}

// PaseExpediente (gestión) envía el expediente a otra área. Queda pendiente
// hasta que el área lo recibe (RecibirPase).
func (s *Store) PaseExpediente(ctx context.Context, numero, hacia, detalle string) (perfil.Expediente, error) {
	num, ok := canonico(prefijoExpediente, numero)
	if !ok {
		return perfil.Expediente{}, faltaExpediente(numero)
	}
	detalle, err := dominio.Parrafo("detalle", detalle, false, dominio.MaxDetalle)
	if err != nil {
		return perfil.Expediente{}, err
	}
	var out perfil.Expediente
	err = s.escribir(ctx, func(tx *sql.Tx) error {
		hacia, err := validarArea(ctx, tx, "hacia", hacia)
		if err != nil {
			return err
		}
		e, err := s.expedienteInterno(ctx, tx, num)
		if err != nil {
			return err
		}
		if e.Estado == ExpFinalizado || e.Estado == ExpArchivado {
			return dominio.ErrConflicto("expediente_cerrado", "el expediente está "+e.Estado+" y no se puede enviar a otra área", "")
		}
		if e.PasePendiente != "" {
			return dominio.ErrConflicto("pase_pendiente", "el expediente ya está enviado a "+e.PasePendiente+" y todavía no se recibió",
				"Que el área "+e.PasePendiente+" lo reciba antes de enviarlo a otra.")
		}
		if dominio.Plegar(hacia) == dominio.Plegar(e.AreaActual) {
			return dominio.ErrInvalido("misma_area", "hacia", "el expediente ya está en "+hacia, "Elegí otra área.")
		}
		ahora := s.marcaTiempo()
		if _, err := tx.ExecContext(ctx, `INSERT INTO pases_expediente(numero,desde,hacia,detalle,enviado) VALUES(?,?,?,?,?)`,
			num, e.AreaActual, hacia, detalle, ahora); err != nil {
			return err
		}
		txt := "Pase a " + hacia
		if detalle != "" {
			txt += ": " + detalle
		}
		if err := movimiento(ctx, tx, num, ahora, e.AreaActual, txt); err != nil {
			return err
		}
		out, err = s.expedienteInterno(ctx, tx, num)
		return err
	})
	return out, err
}

// RecibirPase (gestión) registra que el área recibió el expediente: pasa a
// ser el área actual. Un expediente iniciado pasa a revisión.
func (s *Store) RecibirPase(ctx context.Context, numero, area, quien string) (perfil.Expediente, error) {
	num, ok := canonico(prefijoExpediente, numero)
	if !ok {
		return perfil.Expediente{}, faltaExpediente(numero)
	}
	quien, err := dominio.Linea("recibido_por", quien, false, dominio.MaxNombre)
	if err != nil {
		return perfil.Expediente{}, err
	}
	var out perfil.Expediente
	err = s.escribir(ctx, func(tx *sql.Tx) error {
		var id int64
		var hacia string
		err := tx.QueryRowContext(ctx, `SELECT id, hacia FROM pases_expediente WHERE numero=? AND recibido IS NULL ORDER BY id DESC LIMIT 1`, num).Scan(&id, &hacia)
		if errors.Is(err, sql.ErrNoRows) {
			return dominio.ErrConflicto("sin_pase", "el expediente no tiene un pase pendiente de recibir", "Revisá el número.")
		}
		if err != nil {
			return err
		}
		if strings.TrimSpace(area) != "" && dominio.Plegar(area) != dominio.Plegar(hacia) {
			return dominio.ErrConflicto("area_distinta", "el pase es para "+hacia+", no para "+area, "Lo tiene que recibir "+hacia+".")
		}
		ahora := s.marcaTiempo()
		if _, err := tx.ExecContext(ctx, `UPDATE pases_expediente SET recibido=?, recibido_por=? WHERE id=?`, ahora, quien, id); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE expedientes SET area_actual=? WHERE numero=?`, hacia, num); err != nil {
			return err
		}
		if err := movimiento(ctx, tx, num, ahora, hacia, "Recibido en "+hacia); err != nil {
			return err
		}
		var estado string
		if err := tx.QueryRowContext(ctx, `SELECT estado FROM expedientes WHERE numero=?`, num).Scan(&estado); err != nil {
			return err
		}
		if estado == ExpIniciado {
			if err := s.cambiarEstadoExpediente(ctx, tx, num, ExpEnRevision, hacia, "En revisión en "+hacia); err != nil {
				return err
			}
		}
		out, err = s.expedienteInterno(ctx, tx, num)
		return err
	})
	return out, err
}

// ResponderObservacion: el vecino contesta la observación pendiente con
// texto y enlaces; el expediente vuelve a en_revision.
func (s *Store) ResponderObservacion(ctx context.Context, numero string, c perfil.Credencial, texto string, adjuntos []string, aplicar bool) (perfil.Expediente, error) {
	num, ok := canonico(prefijoExpediente, numero)
	if !ok {
		return perfil.Expediente{}, errNoEncontrado("el expediente")
	}
	texto, err := dominio.Parrafo("texto", texto, true, dominio.MaxDescripcion)
	if err != nil {
		return perfil.Expediente{}, err
	}
	adj, err := dominio.NormalizarURLs("adjuntos", adjuntos, perfil.MaxAdjuntos)
	if err != nil {
		return perfil.Expediente{}, err
	}
	var out perfil.Expediente
	err = s.acceder(ctx, "expediente:"+num, func() error {
		return s.escribir(ctx, func(tx *sql.Tx) error {
			var dni, claveHash string
			err := tx.QueryRowContext(ctx, `SELECT dni, clave_hash FROM expedientes WHERE numero=?`, num).Scan(&dni, &claveHash)
			if errors.Is(err, sql.ErrNoRows) || (err == nil && !credencialValida(claveHash, dni, c)) {
				return errNoEncontrado("el expediente")
			}
			if err != nil {
				return err
			}
			e, err := s.expedienteInterno(ctx, tx, num)
			if err != nil {
				return err
			}
			var obs *perfil.Observacion
			for i := range e.Observaciones {
				if e.Observaciones[i].Respondida == "" {
					obs = &e.Observaciones[i]
				}
			}
			if e.Estado != ExpObservado || obs == nil {
				return dominio.ErrRegla("sin_observacion", "numero", "el expediente no tiene una observación pendiente (está "+e.Estado+")",
					"Contale al vecino en qué estado está con consultar_expediente; no hace falta responder nada.")
			}
			if !aplicar {
				out = e
				return nil
			}
			ahora := s.marcaTiempo()
			aj, _ := json.Marshal(nn(adj))
			if _, err := tx.ExecContext(ctx, `UPDATE observaciones_expediente SET respuesta=?, adjuntos=?, respondida=? WHERE id=? AND respondida IS NULL`,
				texto, string(aj), ahora, obs.ID); err != nil {
				return err
			}
			if err := s.cambiarEstadoExpediente(ctx, tx, num, ExpEnRevision, e.AreaActual, "El vecino respondió la observación"); err != nil {
				return err
			}
			out, err = s.expedienteInterno(ctx, tx, num)
			return err
		})
	})
	return out, err
}
