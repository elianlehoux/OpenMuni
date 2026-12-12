package plataforma

import (
	"cmp"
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

// Habilitaciones comerciales por etapas: solicitud → documentación →
// inspección → pago del derecho → aprobada (con vencimiento y renovación), o
// rechazada. Cada solicitud iniciada por el vecino abre un expediente del
// trámite de habilitación, y los avances de etapa también se registran en él.

const (
	prefijoHabilitacion = "HAB"
	tramiteHabilitacion = "habilitacion-comercial"
	maxComercios        = 10
)

// etapasValidas son todas las etapas, en el orden del recorrido.
var etapasValidas = append(slices.Clone(perfil.EtapasHabilitacion), perfil.EtapaRechazada, perfil.EtapaRenovacion)

// Resultados de una inspección.
const (
	InspeccionAprobada  = "aprobada"
	InspeccionObservada = "observada"
	InspeccionRechazada = "rechazada"
)

var resultadosInspeccion = []string{InspeccionAprobada, InspeccionObservada, InspeccionRechazada}

// siguienteEtapa es el avance normal de cada etapa.
var siguienteEtapa = map[string]string{
	perfil.EtapaSolicitud:     perfil.EtapaDocumentacion,
	perfil.EtapaDocumentacion: perfil.EtapaInspeccion,
	perfil.EtapaInspeccion:    perfil.EtapaPagoDerecho,
	perfil.EtapaPagoDerecho:   perfil.EtapaAprobada,
	perfil.EtapaAprobada:      perfil.EtapaRenovacion,
	perfil.EtapaRenovacion:    perfil.EtapaAprobada,
}

// estadoExpedienteHabilitacion es el estado del expediente vinculado en cada
// etapa, con los estados de expedientes_avanzado.go (en_curso pasó a ser
// en_revision).
func estadoExpedienteHabilitacion(etapa string) string {
	switch etapa {
	case perfil.EtapaAprobada:
		return ExpAprobado
	case perfil.EtapaRechazada:
		return ExpRechazado
	case perfil.EtapaSolicitud:
		return ExpIniciado
	}
	return ExpEnRevision
}

// ---- Carga de la semilla ----

func (s *Store) cargarHabilitaciones(ctx context.Context, tx *sql.Tx, h *SemillaHabilitaciones) error {
	if err := guardarConfig(ctx, tx, modHabilitaciones, h.Config); err != nil {
		return err
	}
	for _, r := range h.Rubros {
		req, _ := json.Marshal(nn(r.Requisitos))
		ins, _ := json.Marshal(nn(r.Inspecciones))
		pal, _ := json.Marshal(nn(r.Palabras))
		if _, err := tx.ExecContext(ctx, `INSERT INTO rubros(id,nombre,riesgo,requisitos,inspecciones,derecho,vigencia_anios,plazo,palabras)
			VALUES(?,?,?,?,?,?,?,?,?) ON CONFLICT(id) DO NOTHING`, r.ID, r.Nombre, siVacio(r.Riesgo, "medio"), string(req), string(ins),
			centavos(r.Derecho), r.VigenciaAnios, r.Plazo, string(pal)); err != nil {
			return err
		}
	}
	for _, c := range h.Comercios {
		num, _ := canonico(prefijoHabilitacion, c.Numero)
		cuit, _ := dominio.NormalizarCUIT("cuit", c.CUIT)
		var otorgada, vence any
		if c.Otorgada != "" {
			otorgada = c.Otorgada
		}
		if c.Vence != "" {
			vence = c.Vence
		}
		res, err := tx.ExecContext(ctx, `INSERT INTO habilitaciones(numero,rubro_id,cuit,razon_social,nombre_fantasia,domicilio,etapa,
			iniciada,actualizada,otorgada,vence) VALUES(?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT(numero) DO NOTHING`,
			num, c.Rubro, cuit, c.RazonSocial, c.NombreFantasia, c.Domicilio, c.Etapa, c.Iniciada, siVacio(c.Otorgada, c.Iniciada), otorgada, vence)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			continue
		}
		movs := [][3]string{{c.Iniciada, perfil.EtapaSolicitud, "Solicitud de habilitación"}}
		for _, i := range c.Inspecciones {
			if _, err := tx.ExecContext(ctx, `INSERT INTO inspecciones(habilitacion,tipo,resultado,fecha) VALUES(?,?,?,?)`,
				num, i.Tipo, i.Resultado, i.Fecha); err != nil {
				return err
			}
			movs = append(movs, [3]string{i.Fecha, perfil.EtapaInspeccion, "Inspección " + i.Tipo + ": " + i.Resultado})
		}
		if c.Otorgada != "" {
			movs = append(movs, [3]string{c.Otorgada, perfil.EtapaAprobada, "Habilitación otorgada"})
		}
		if c.Etapa != perfil.EtapaSolicitud && c.Etapa != perfil.EtapaAprobada && c.Etapa != perfil.EtapaInspeccion {
			movs = append(movs, [3]string{siVacio(c.Otorgada, c.Iniciada), c.Etapa, "Pasa a " + strings.ReplaceAll(c.Etapa, "_", " ")})
		}
		for _, m := range movs {
			if _, err := tx.ExecContext(ctx, `INSERT INTO movimientos_habilitacion(numero,fecha,etapa,detalle) VALUES(?,?,?,?)`,
				num, m[0], m[1], m[2]); err != nil {
				return err
			}
		}
	}
	return nil
}

// ---- Rubros ----

type filaRubro struct {
	rubro    perfil.Rubro
	palabras []string
}

func leerRubros(ctx context.Context, c consultor, id string) ([]filaRubro, error) {
	q := `SELECT id,nombre,riesgo,requisitos,inspecciones,derecho,vigencia_anios,plazo,palabras FROM rubros`
	var args []any
	if id != "" {
		q, args = q+` WHERE id=?`, append(args, id)
	}
	rows, err := c.QueryContext(ctx, q+` ORDER BY nombre`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []filaRubro
	for rows.Next() {
		var f filaRubro
		var req, ins, pal string
		var derecho int64
		if err := rows.Scan(&f.rubro.ID, &f.rubro.Nombre, &f.rubro.Riesgo, &req, &ins, &derecho, &f.rubro.VigenciaAnios, &f.rubro.Plazo, &pal); err != nil {
			return nil, err
		}
		if err := errors.Join(json.Unmarshal([]byte(req), &f.rubro.Requisitos), json.Unmarshal([]byte(ins), &f.rubro.Inspecciones),
			json.Unmarshal([]byte(pal), &f.palabras)); err != nil {
			return nil, err
		}
		f.rubro.Derecho = imp(derecho)
		f.rubro.Requisitos, f.rubro.Inspecciones = nn(f.rubro.Requisitos), nn(f.rubro.Inspecciones)
		out = append(out, f)
	}
	return out, rows.Err()
}

func rubro(ctx context.Context, c consultor, id string) (perfil.Rubro, error) {
	l, err := leerRubros(ctx, c, id)
	if err != nil {
		return perfil.Rubro{}, err
	}
	if len(l) == 0 {
		return perfil.Rubro{}, dominio.ErrFaltante("rubro_inexistente", fmt.Sprintf("no existe el rubro %q", id),
			"Buscá el rubro con requisitos_habilitacion y usá su id.").Con(perfil.HRequisitosHabilitacion)
	}
	return l[0].rubro, nil
}

// RequisitosHabilitacion busca rubros por texto; vacío los lista todos
// (perfil.ConHabilitaciones).
func (s *Store) RequisitosHabilitacion(ctx context.Context, texto string) (perfil.RequisitosRubros, error) {
	cfg, err := configModulo[ConfigHabilitaciones](ctx, s.db, modHabilitaciones)
	if err != nil {
		return perfil.RequisitosRubros{}, err
	}
	texto, err = dominio.Linea("texto", texto, false, dominio.MaxBusqueda)
	if err != nil {
		return perfil.RequisitosRubros{}, err
	}
	filas, err := leerRubros(ctx, s.db, "")
	if err != nil {
		return perfil.RequisitosRubros{}, err
	}
	out := perfil.RequisitosRubros{Rubros: []perfil.Rubro{}, Etapas: slices.Clone(perfil.EtapasHabilitacion),
		ComoIniciar: strings.TrimSpace("Se inicia con iniciar_habilitacion (CUIT, razón social, domicilio del local y nombre y DNI de quien lo inicia). " +
			"La documentación se presenta después, en persona: " + cfg.Donde)}
	if dominio.ConsultaGeneral(texto) {
		for _, f := range filas {
			out.Rubros = append(out.Rubros, f.rubro)
		}
		return out, nil
	}
	docs := make([]dominio.Documento, len(filas))
	for i, f := range filas {
		docs[i] = dominio.Documento{Nombre: f.rubro.Nombre, Palabras: f.palabras, Descripcion: strings.Join(f.rubro.Requisitos, " ")}
	}
	for _, r := range dominio.Puntuar(texto, docs) {
		out.Rubros = append(out.Rubros, filas[r.Indice].rubro)
	}
	if len(out.Rubros) == 0 {
		out.Sugerencia = "Ningún rubro coincide con esa búsqueda. Probá con otras palabras o llamá sin texto para ver todos los rubros."
	}
	return out, nil
}

// ---- Lectura de habilitaciones ----

type filaHabilitacion struct {
	h               perfil.Habilitacion
	rubroID, cuit   string
	expediente      sql.NullString
	otorgada, vence sql.NullString
}

const consultaHabilitaciones = `SELECT h.numero, h.rubro_id, r.nombre, h.cuit, h.razon_social, h.nombre_fantasia, h.domicilio, h.etapa,
	h.iniciada, h.otorgada, h.vence, h.expediente, h.motivo FROM habilitaciones h JOIN rubros r ON r.id=h.rubro_id`

func leerHabilitaciones(ctx context.Context, c consultor, where string, args ...any) ([]filaHabilitacion, error) {
	rows, err := c.QueryContext(ctx, consultaHabilitaciones+" WHERE "+where+" ORDER BY h.iniciada, h.numero", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []filaHabilitacion
	for rows.Next() {
		var f filaHabilitacion
		if err := rows.Scan(&f.h.Numero, &f.rubroID, &f.h.Rubro, &f.cuit, &f.h.RazonSocial, &f.h.NombreFantasia, &f.h.Domicilio, &f.h.Etapa,
			&f.h.Iniciada, &f.otorgada, &f.vence, &f.expediente, &f.h.Motivo); err != nil {
			return nil, err
		}
		f.h.Otorgada, f.h.Vence, f.h.Expediente = f.otorgada.String, f.vence.String, f.expediente.String
		out = append(out, f)
	}
	return out, rows.Err()
}

func (s *Store) vencida(f filaHabilitacion) bool {
	return f.vence.Valid && f.vence.String < s.hoy() && (f.h.Etapa == perfil.EtapaAprobada || f.h.Etapa == perfil.EtapaRenovacion)
}

// estadoPublico traduce la etapa a lo que cualquiera puede saber.
func (s *Store) estadoPublico(f filaHabilitacion) string {
	switch f.h.Etapa {
	case perfil.EtapaAprobada, perfil.EtapaRenovacion:
		if s.vencida(f) {
			if f.h.Etapa == perfil.EtapaRenovacion {
				return perfil.ComercioEnTramite
			}
			return perfil.ComercioVencido
		}
		return perfil.ComercioHabilitado
	case perfil.EtapaRechazada:
		return perfil.ComercioRechazado
	}
	return perfil.ComercioEnTramite
}

func inspeccionesDe(ctx context.Context, c consultor, numero string) ([]perfil.Inspeccion, error) {
	rows, err := c.QueryContext(ctx, `SELECT tipo,resultado,fecha,observaciones FROM inspecciones WHERE habilitacion=? ORDER BY fecha, id`, numero)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []perfil.Inspeccion{}
	for rows.Next() {
		var i perfil.Inspeccion
		if err := rows.Scan(&i.Tipo, &i.Resultado, &i.Fecha, &i.Observaciones); err != nil {
			return nil, err
		}
		out = append(out, i)
	}
	return out, rows.Err()
}

// inspeccionesFaltantes son las inspecciones del rubro cuyo último
// resultado no es "aprobada".
func inspeccionesFaltantes(r perfil.Rubro, hechas []perfil.Inspeccion) []string {
	ultimo := map[string]string{}
	for _, i := range hechas {
		ultimo[i.Tipo] = i.Resultado
	}
	var falta []string
	for _, t := range r.Inspecciones {
		if ultimo[t] != InspeccionAprobada {
			falta = append(falta, t)
		}
	}
	return falta
}

// completar agrega inspecciones, movimientos y qué falta.
func (s *Store) completar(ctx context.Context, c consultor, f filaHabilitacion) (perfil.Habilitacion, error) {
	h := f.h
	var err error
	if h.Inspecciones, err = inspeccionesDe(ctx, c, h.Numero); err != nil {
		return h, err
	}
	rows, err := c.QueryContext(ctx, `SELECT fecha,etapa,detalle FROM movimientos_habilitacion WHERE numero=? ORDER BY id`, h.Numero)
	if err != nil {
		return h, err
	}
	defer rows.Close()
	h.Movimientos = []perfil.MovimientoHabilitacion{}
	for rows.Next() {
		var m perfil.MovimientoHabilitacion
		if err := rows.Scan(&m.Fecha, &m.Etapa, &m.Detalle); err != nil {
			return h, err
		}
		h.Movimientos = append(h.Movimientos, m)
	}
	if err := rows.Err(); err != nil {
		return h, err
	}
	r, err := rubro(ctx, c, f.rubroID)
	if err != nil {
		return h, err
	}
	cfg, _ := configModulo[ConfigHabilitaciones](ctx, c, modHabilitaciones)
	h.Vencida = s.vencida(f)
	switch h.Etapa {
	case perfil.EtapaSolicitud:
		h.Pendiente = strings.TrimSpace("Presentar la documentación del rubro: " + strings.Join(r.Requisitos, "; ") + ". " + cfg.Donde)
	case perfil.EtapaDocumentacion:
		h.Pendiente = "La oficina revisa la documentación; después se coordina la inspección del local."
	case perfil.EtapaInspeccion:
		if falta := inspeccionesFaltantes(r, h.Inspecciones); len(falta) > 0 {
			h.Pendiente = "Falta aprobar la inspección: " + strings.Join(falta, "; ") + "."
		} else {
			h.Pendiente = "Inspecciones aprobadas; la oficina habilita el pago del derecho."
		}
	case perfil.EtapaPagoDerecho:
		h.Pendiente = fmt.Sprintf("Pagar el derecho de habilitación (%s). %s", r.Derecho.Texto, cfg.Donde)
	case perfil.EtapaAprobada:
		if h.Vencida {
			h.Pendiente = "La habilitación está vencida: hay que pedir la renovación. " + cfg.Donde
		}
	case perfil.EtapaRenovacion:
		h.Pendiente = "Renovación en trámite."
	}
	h.Pendiente = strings.TrimSpace(h.Pendiente)
	return h, nil
}

// ConsultarHabilitacion muestra una habilitación a quien da su número y el
// CUIT del titular (perfil.ConHabilitaciones).
func (s *Store) ConsultarHabilitacion(ctx context.Context, in perfil.ConsultaHabilitacion) (perfil.Habilitacion, error) {
	num, ok := canonico(prefijoHabilitacion, in.Numero)
	if !ok {
		return perfil.Habilitacion{}, errNoEncontrado("la habilitación")
	}
	cuit, err := dominio.NormalizarCUIT("cuit", in.CUIT)
	if err != nil {
		return perfil.Habilitacion{}, err
	}
	var h perfil.Habilitacion
	err = s.acceder(ctx, "habilitacion:"+num, func() error {
		l, err := leerHabilitaciones(ctx, s.db, "h.numero=?", num)
		if err != nil {
			return err
		}
		if len(l) != 1 || l[0].cuit != cuit {
			return errNoEncontrado("la habilitación")
		}
		h, err = s.completar(ctx, s.db, l[0])
		return err
	})
	return h, err
}

// VerificarComercio dice si un comercio está habilitado, buscándolo por
// número o por nombre de fantasía o domicilio. No devuelve datos del
// titular.
func (s *Store) VerificarComercio(ctx context.Context, c perfil.ConsultaComercio) (perfil.ComerciosVerificados, error) {
	if _, err := configModulo[ConfigHabilitaciones](ctx, s.db, modHabilitaciones); err != nil {
		return perfil.ComerciosVerificados{}, err
	}
	out := perfil.ComerciosVerificados{Resultados: []perfil.ComercioPublico{},
		Nota: "«habilitado» quiere decir que tiene la habilitación municipal vigente. Por privacidad no se informan datos del titular."}
	var filas []filaHabilitacion
	var err error
	if strings.TrimSpace(c.Numero) != "" {
		num, ok := canonico(prefijoHabilitacion, c.Numero)
		if ok {
			filas, err = leerHabilitaciones(ctx, s.db, "h.numero=?", num)
		}
	} else {
		texto, e := dominio.Linea("texto", c.Texto, true, dominio.MaxBusqueda)
		if e != nil {
			return perfil.ComerciosVerificados{}, e
		}
		var todas []filaHabilitacion
		if todas, err = leerHabilitaciones(ctx, s.db, "1=1"); err == nil {
			type puntaje struct {
				f filaHabilitacion
				p float64
			}
			var l []puntaje
			for _, f := range todas {
				p := max(dominio.Parecido(texto, f.h.NombreFantasia), dominio.Parecido(texto, f.h.Domicilio))
				if p >= 0.99 {
					l = append(l, puntaje{f, p})
				}
			}
			slices.SortStableFunc(l, func(a, b puntaje) int { return cmp.Compare(b.p, a.p) })
			for _, x := range l[:min(len(l), maxComercios)] {
				filas = append(filas, x.f)
			}
		}
	}
	if err != nil {
		return perfil.ComerciosVerificados{}, err
	}
	for _, f := range filas {
		p := perfil.ComercioPublico{Numero: f.h.Numero, NombreFantasia: f.h.NombreFantasia, Rubro: f.h.Rubro, Domicilio: f.h.Domicilio,
			Estado: s.estadoPublico(f)}
		if p.Estado == perfil.ComercioHabilitado || p.Estado == perfil.ComercioVencido {
			p.Vence = f.vence.String
		}
		out.Resultados = append(out.Resultados, p)
	}
	if len(out.Resultados) == 0 {
		out.Nota = "No se encontró ningún comercio con esos datos. Puede figurar con otro nombre: probá con el domicilio o con el número de habilitación del cartel del local. " +
			"Que no aparezca no prueba que esté en infracción."
	}
	return out, nil
}

// PrevisualizarHabilitacion valida el pedido y devuelve el rubro.
func (s *Store) PrevisualizarHabilitacion(ctx context.Context, in perfil.NuevaHabilitacion) (perfil.Rubro, error) {
	n, err := in.Normalizar()
	if err != nil {
		return perfil.Rubro{}, err
	}
	if _, err := s.tramiteHabilitacion(ctx, s.db); err != nil {
		return perfil.Rubro{}, err
	}
	r, err := rubro(ctx, s.db, n.RubroID)
	if err != nil {
		return perfil.Rubro{}, err
	}
	return r, s.sinDuplicado(ctx, s.db, n)
}

func (s *Store) tramiteHabilitacion(ctx context.Context, c consultor) (perfil.Tramite, error) {
	cfg, err := configModulo[ConfigHabilitaciones](ctx, c, modHabilitaciones)
	if err != nil {
		return perfil.Tramite{}, err
	}
	return s.tramite(ctx, c, siVacio(cfg.Tramite, tramiteHabilitacion))
}

// sinDuplicado rechaza una segunda solicitud en curso para el mismo CUIT y
// el mismo local.
func (s *Store) sinDuplicado(ctx context.Context, c consultor, n perfil.NuevaHabilitacion) error {
	l, err := leerHabilitaciones(ctx, c, "h.cuit=? AND h.etapa NOT IN ('aprobada','rechazada')", n.CUIT)
	if err != nil {
		return err
	}
	for _, f := range l {
		if dominio.Plegar(f.h.Domicilio) == dominio.Plegar(n.Domicilio) {
			return dominio.ErrConflicto("habilitacion_en_curso",
				"ya hay una solicitud de habilitación en curso para ese CUIT en ese domicilio",
				"Pedile al vecino el número de habilitación que recibió y consultalo con consultar_habilitacion.")
		}
	}
	return nil
}

// IniciarHabilitacion crea la solicitud y su expediente (perfil.ConHabilitaciones).
// La clave de seguimiento del expediente se devuelve una sola vez.
func (s *Store) IniciarHabilitacion(ctx context.Context, in perfil.NuevaHabilitacion) (perfil.Habilitacion, error) {
	n, err := in.Normalizar()
	if err != nil {
		return perfil.Habilitacion{}, err
	}
	clave := n.ClaveIdempotencia
	n.ClaveIdempotencia = ""
	huella := dominio.Huella(n)
	var out perfil.Habilitacion
	err = s.escribir(ctx, func(tx *sql.Tx) error {
		if hecho, err := s.idemBuscar(ctx, tx, perfil.HIniciarHabilitacion, clave, huella, &out); err != nil || hecho {
			return err
		}
		t, err := s.tramiteHabilitacion(ctx, tx)
		if err != nil {
			return err
		}
		r, err := rubro(ctx, tx, n.RubroID)
		if err != nil {
			return err
		}
		if err := s.sinDuplicado(ctx, tx, n); err != nil {
			return err
		}
		num, err := numeroLibre(ctx, tx, prefijoHabilitacion, "habilitaciones", "numero")
		if err != nil {
			return err
		}
		exp, err := numeroLibre(ctx, tx, prefijoExpediente, "expedientes", "numero")
		if err != nil {
			return err
		}
		secreto := dominio.NuevaClave()
		ahora := s.marcaTiempo()
		datos, _ := json.Marshal(map[string]string{"habilitacion": num, "rubro": r.Nombre, "cuit": n.CUIT, "razon_social": n.RazonSocial,
			"nombre_fantasia": n.NombreFantasia, "domicilio": n.Domicilio})
		area := siVacio(t.Area, "Mesa de entradas")
		if _, err := tx.ExecContext(ctx, `INSERT INTO expedientes(numero,tramite_id,titular,dni,email,telefono,datos,estado,area_actual,creado,clave_hash)
			VALUES(?,?,?,?,?,?,?,?,?,?,?)`, exp, t.ID, n.Vecino.Nombre, n.Vecino.DNI, n.Vecino.Email, n.Vecino.Telefono, string(datos),
			ExpIniciado, area, ahora, dominio.HuellaClave(secreto)); err != nil {
			return err
		}
		// Carátula, fecha estimada y consentimiento de avisos, como cualquier
		// expediente iniciado (expedientes_avanzado.go).
		if err := s.completarExpediente(ctx, tx, exp, t, n.Vecino); err != nil {
			return err
		}
		detalle := "Solicitud de habilitación " + num + " iniciada por canal digital"
		if _, err := tx.ExecContext(ctx, `INSERT INTO movimientos_expediente(numero,fecha,oficina,detalle) VALUES(?,?,?,?)`,
			exp, ahora, "Mesa de entradas digital", detalle); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO habilitaciones(numero,rubro_id,cuit,razon_social,nombre_fantasia,domicilio,solicitante,dni,
			email,telefono,etapa,expediente,iniciada,actualizada) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, num, r.ID, n.CUIT, n.RazonSocial,
			n.NombreFantasia, n.Domicilio, n.Vecino.Nombre, n.Vecino.DNI, n.Vecino.Email, n.Vecino.Telefono, perfil.EtapaSolicitud, exp,
			s.hoy(), ahora); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO movimientos_habilitacion(numero,fecha,etapa,detalle) VALUES(?,?,?,?)`,
			num, ahora, perfil.EtapaSolicitud, "Solicitud iniciada por canal digital"); err != nil {
			return err
		}
		l, err := leerHabilitaciones(ctx, tx, "h.numero=?", num)
		if err != nil {
			return err
		}
		if out, err = s.completar(ctx, tx, l[0]); err != nil {
			return err
		}
		out.ClaveSeguimiento = secreto
		if err := s.purgar(ctx, tx); err != nil {
			return err
		}
		return s.idemGuardar(ctx, tx, perfil.HIniciarHabilitacion, clave, huella, out)
	})
	return out, err
}

// ---- Gestión ----

// HabilitacionGestion es una habilitación vista por la oficina.
type HabilitacionGestion struct {
	perfil.Habilitacion
	CUIT        string `json:"cuit"`
	Solicitante string `json:"solicitante,omitempty"`
	Estado      string `json:"estado_publico"`
}

func faltaHabilitacion(numero string) error {
	return dominio.ErrFaltante("habilitacion_inexistente", fmt.Sprintf("no existe la habilitación %q", numero), "Revisá el número.")
}

// VerHabilitacion devuelve una habilitación para la oficina.
func (s *Store) VerHabilitacion(ctx context.Context, numero string) (HabilitacionGestion, error) {
	num, ok := canonico(prefijoHabilitacion, numero)
	if !ok {
		return HabilitacionGestion{}, faltaHabilitacion(numero)
	}
	l, err := s.listarHabilitaciones(ctx, "h.numero=?", num)
	if err != nil {
		return HabilitacionGestion{}, err
	}
	if len(l) != 1 {
		return HabilitacionGestion{}, faltaHabilitacion(num)
	}
	return l[0], nil
}

// ListarHabilitaciones lista habilitaciones por etapa (vacía: todas).
func (s *Store) ListarHabilitaciones(ctx context.Context, etapa string) ([]HabilitacionGestion, error) {
	if etapa == "" {
		return s.listarHabilitaciones(ctx, "1=1")
	}
	if !contiene(etapasValidas, etapa) {
		return nil, errEtapa(etapa)
	}
	return s.listarHabilitaciones(ctx, "h.etapa=?", etapa)
}

func errEtapa(etapa string) error {
	return dominio.ErrInvalido("etapa_invalida", "etapa", fmt.Sprintf("la etapa %q no existe", etapa),
		"Usá solicitud, documentacion, inspeccion, pago_derecho, aprobada, rechazada o renovacion.")
}

func (s *Store) listarHabilitaciones(ctx context.Context, where string, args ...any) ([]HabilitacionGestion, error) {
	l, err := leerHabilitaciones(ctx, s.db, where, args...)
	if err != nil {
		return nil, err
	}
	out := make([]HabilitacionGestion, 0, len(l))
	for _, f := range l {
		h, err := s.completar(ctx, s.db, f)
		if err != nil {
			return nil, err
		}
		g := HabilitacionGestion{Habilitacion: h, CUIT: f.cuit, Estado: s.estadoPublico(f)}
		_ = s.db.QueryRowContext(ctx, `SELECT solicitante FROM habilitaciones WHERE numero=?`, f.h.Numero).Scan(&g.Solicitante)
		out = append(out, g)
	}
	return out, nil
}

// AvanzarEtapa mueve una habilitación a la etapa siguiente o la rechaza. El
// rechazo exige el motivo (el vecino lo ve); pasar de inspección a pago del
// derecho exige todas las inspecciones del rubro aprobadas; aprobar fija la
// fecha de otorgamiento y el vencimiento según la vigencia del rubro.
func (s *Store) AvanzarEtapa(ctx context.Context, numero, etapa, detalle string) (HabilitacionGestion, error) {
	num, ok := canonico(prefijoHabilitacion, numero)
	if !ok {
		return HabilitacionGestion{}, faltaHabilitacion(numero)
	}
	if !contiene(etapasValidas, etapa) {
		return HabilitacionGestion{}, errEtapa(etapa)
	}
	detalle, err := motivoObligatorio("detalle", detalle, etapa == perfil.EtapaRechazada, "falta el motivo del rechazo",
		"Escribí por qué se rechaza: el vecino lo ve.")
	if err != nil {
		return HabilitacionGestion{}, err
	}
	err = s.escribir(ctx, func(tx *sql.Tx) error {
		l, err := leerHabilitaciones(ctx, tx, "h.numero=?", num)
		if err != nil {
			return err
		}
		if len(l) != 1 {
			return faltaHabilitacion(num)
		}
		f := l[0]
		actual := f.h.Etapa
		valida := siguienteEtapa[actual] == etapa ||
			(etapa == perfil.EtapaRechazada && actual != perfil.EtapaAprobada && actual != perfil.EtapaRechazada)
		if !valida {
			return dominio.ErrConflicto("etapa_no_permitida",
				fmt.Sprintf("la habilitación %s está en %s: no puede pasar a %s", num, actual, etapa),
				"Desde "+actual+" se pasa a "+siVacio(siguienteEtapa[actual], "ninguna etapa")+" (o a rechazada, si no está aprobada).")
		}
		r, err := rubro(ctx, tx, f.rubroID)
		if err != nil {
			return err
		}
		if actual == perfil.EtapaInspeccion && etapa == perfil.EtapaPagoDerecho {
			hechas, err := inspeccionesDe(ctx, tx, num)
			if err != nil {
				return err
			}
			if falta := inspeccionesFaltantes(r, hechas); len(falta) > 0 {
				return dominio.ErrRegla("inspecciones_pendientes", "etapa", "falta aprobar la inspección: "+strings.Join(falta, "; "),
					"Registrá las inspecciones aprobadas antes de pasar al pago del derecho.")
			}
		}
		hoy, ahora := s.hoy(), s.marcaTiempo()
		motivo := f.h.Motivo
		if etapa == perfil.EtapaRechazada {
			motivo = detalle
		}
		var otorgada, vence any = f.otorgada, f.vence
		if etapa == perfil.EtapaAprobada {
			otorgada = hoy
			desde := hoy
			if actual == perfil.EtapaRenovacion && f.vence.Valid && f.vence.String > hoy {
				desde = f.vence.String
			}
			vence = fechaMasAnios(desde, r.VigenciaAnios)
		}
		if _, err := tx.ExecContext(ctx, `UPDATE habilitaciones SET etapa=?, actualizada=?, otorgada=?, vence=?, motivo=? WHERE numero=?`,
			etapa, ahora, otorgada, vence, motivo, num); err != nil {
			return err
		}
		texto := siVacio(detalle, "Pasa a "+strings.ReplaceAll(etapa, "_", " "))
		if _, err := tx.ExecContext(ctx, `INSERT INTO movimientos_habilitacion(numero,fecha,etapa,detalle) VALUES(?,?,?,?)`,
			num, ahora, etapa, texto); err != nil {
			return err
		}
		if !f.expediente.Valid {
			return nil
		}
		if _, err := tx.ExecContext(ctx, `UPDATE expedientes SET estado=? WHERE numero=?`, estadoExpedienteHabilitacion(etapa), f.expediente.String); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO movimientos_expediente(numero,fecha,oficina,detalle) VALUES(?,?,?,?)`,
			f.expediente.String, ahora, "Habilitaciones", "Habilitación "+num+": "+texto)
		return err
	})
	if err != nil {
		return HabilitacionGestion{}, err
	}
	return s.VerHabilitacion(ctx, num)
}

func fechaMasAnios(fecha string, anios int) string {
	t, err := time.Parse(time.DateOnly, fecha)
	if err != nil {
		return fecha
	}
	return t.AddDate(anios, 0, 0).Format(time.DateOnly)
}

// NuevaInspeccion es el resultado de una inspección.
type NuevaInspeccion struct {
	Tipo          string `json:"tipo"`
	Resultado     string `json:"resultado"`
	Fecha         string `json:"fecha,omitempty"`
	Inspector     string `json:"inspector,omitempty"`
	Observaciones string `json:"observaciones,omitempty"`
}

// RegistrarInspeccion guarda una inspección de una habilitación que está en
// la etapa de inspección. Una observada o rechazada se puede repetir.
func (s *Store) RegistrarInspeccion(ctx context.Context, numero string, in NuevaInspeccion) (HabilitacionGestion, error) {
	num, ok := canonico(prefijoHabilitacion, numero)
	if !ok {
		return HabilitacionGestion{}, faltaHabilitacion(numero)
	}
	if !contiene(resultadosInspeccion, in.Resultado) {
		return HabilitacionGestion{}, dominio.ErrInvalido("resultado_invalido", "resultado", fmt.Sprintf("el resultado %q no existe", in.Resultado),
			"Usá aprobada, observada o rechazada.")
	}
	fecha := siVacio(strings.TrimSpace(in.Fecha), s.hoy())
	if !fechaValida(fecha) || fecha > s.hoy() {
		return HabilitacionGestion{}, dominio.ErrInvalido("fecha_invalida", "fecha", "la fecha no es válida o es futura", "Usá AAAA-MM-DD, hoy o antes.")
	}
	inspector, err := dominio.Linea("inspector", in.Inspector, false, dominio.MaxNombre)
	if err != nil {
		return HabilitacionGestion{}, err
	}
	obs, err := motivoObligatorio("observaciones", in.Observaciones, in.Resultado != InspeccionAprobada,
		"falta explicar qué se observó", "Escribí qué tiene que corregir el comercio: el titular lo ve.")
	if err != nil {
		return HabilitacionGestion{}, err
	}
	err = s.escribir(ctx, func(tx *sql.Tx) error {
		l, err := leerHabilitaciones(ctx, tx, "h.numero=?", num)
		if err != nil {
			return err
		}
		if len(l) != 1 {
			return faltaHabilitacion(num)
		}
		if l[0].h.Etapa != perfil.EtapaInspeccion {
			return dominio.ErrConflicto("etapa_no_permitida", fmt.Sprintf("la habilitación %s está en %s, no en inspección", num, l[0].h.Etapa),
				"Pasala a la etapa inspeccion antes de registrar inspecciones.")
		}
		r, err := rubro(ctx, tx, l[0].rubroID)
		if err != nil {
			return err
		}
		if !contiene(r.Inspecciones, in.Tipo) {
			return dominio.ErrInvalido("inspeccion_invalida", "tipo", fmt.Sprintf("el rubro %s no lleva la inspección %q", r.Nombre, in.Tipo),
				"Usá una de: "+strings.Join(r.Inspecciones, ", ")+".")
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO inspecciones(habilitacion,tipo,resultado,fecha,inspector,observaciones) VALUES(?,?,?,?,?,?)`,
			num, in.Tipo, in.Resultado, fecha, inspector, obs); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO movimientos_habilitacion(numero,fecha,etapa,detalle) VALUES(?,?,?,?)`,
			num, s.marcaTiempo(), perfil.EtapaInspeccion, "Inspección "+in.Tipo+": "+in.Resultado)
		return err
	})
	if err != nil {
		return HabilitacionGestion{}, err
	}
	return s.VerHabilitacion(ctx, num)
}
