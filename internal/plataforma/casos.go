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

// Operaciones de gestión con actor: cada una verifica el permiso del actor
// en el área del caso (antes de validar, para no revelar casos de otras
// áreas, y otra vez dentro de la transacción), corre la operación del store
// y deja la fila de auditoría en la misma transacción.

// ContactoVecino son los datos de contacto del vecino en una ficha. Sin
// permiso para verlos van enmascarados.
type ContactoVecino struct {
	Nombre       string `json:"nombre,omitempty"`
	DNI          string `json:"dni,omitempty"`
	Email        string `json:"email,omitempty"`
	Telefono     string `json:"telefono,omitempty"`
	AceptaAvisos bool   `json:"acepta_avisos"`
	Enmascarado  bool   `json:"enmascarado,omitempty"`
}

func contacto(a Actor, area, nombre, dni, email, telefono string, acepta bool) ContactoVecino {
	c := ContactoVecino{Nombre: nombre, DNI: dni, Email: email, Telefono: telefono, AceptaAvisos: acepta}
	if a.Puede(PermVerContacto, area) {
		return c
	}
	c.Enmascarado = true
	c.Nombre = Iniciales(nombre)
	if dni != "" {
		c.DNI = dominio.EnmascararDNI(dni)
	}
	if email != "" {
		c.Email = EnmascararDestino(email)
	}
	if telefono != "" {
		c.Telefono = EnmascararDestino(telefono)
	}
	return c
}

// NotaInterna es un comentario del personal sobre un caso. Nunca la ve el
// vecino ni sale por la API pública.
type NotaInterna struct {
	ID     int64  `json:"id"`
	Autor  string `json:"autor"`
	Texto  string `json:"texto"`
	Creada string `json:"creada"`
}

func notasDe(ctx context.Context, c consultor, entidad, num string) ([]NotaInterna, error) {
	rows, err := c.QueryContext(ctx, `SELECT id, autor, texto, creada FROM notas_internas WHERE entidad=? AND numero=? ORDER BY id`, entidad, num)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []NotaInterna{}
	for rows.Next() {
		var n NotaInterna
		if err := rows.Scan(&n.ID, &n.Autor, &n.Texto, &n.Creada); err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

// Acciones que una ficha puede ofrecer.
const (
	AccionAsignar      = "asignar"
	AccionTomar        = "tomar"
	AccionPrioridad    = "prioridad"
	AccionEstado       = "cambiar_estado"
	AccionRechazar     = "rechazar"
	AccionNota         = "nota_interna"
	AccionResponder    = "responder_vecino"
	AccionOrden        = "crear_orden"
	AccionCerrarOrden  = "cerrar_orden"
	AccionObservar     = "observar"
	AccionAprobar      = "aprobar"
	AccionPase         = "pase"
	AccionRecibirPase  = "recibir_pase"
	AccionVerContacto  = "ver_contacto"
	AccionUnirReclamos = "unir"
)

// FichaReclamo es la vista completa de un reclamo para el personal.
type FichaReclamo struct {
	perfil.Reclamo
	CategoriaID   string         `json:"categoria_id"`
	Prioridad     string         `json:"prioridad"`
	ResponsableID int64          `json:"responsable_id,omitempty"`
	Responsable   string         `json:"responsable,omitempty"`
	CargadoPor    string         `json:"cargado_por,omitempty"`
	Plazo         string         `json:"plazo"`
	Vecino        ContactoVecino `json:"vecino"`
	Notas         []NotaInterna  `json:"notas_internas"`
	Ordenes       []OrdenTrabajo `json:"ordenes"`
	Transiciones  []string       `json:"transiciones"`
	Acciones      []string       `json:"acciones"`
	SoloCuadrilla bool           `json:"solo_cuadrilla,omitempty"`
}

// FichaExpediente es la vista completa de un expediente para el personal.
type FichaExpediente struct {
	perfil.Expediente
	Prioridad     string         `json:"prioridad"`
	ResponsableID int64          `json:"responsable_id,omitempty"`
	Responsable   string         `json:"responsable,omitempty"`
	Canal         string         `json:"canal,omitempty"`
	Plazo         string         `json:"plazo"`
	Vecino        ContactoVecino `json:"vecino"`
	Datos         map[string]any `json:"datos,omitempty"`
	Notas         []NotaInterna  `json:"notas_internas"`
	Pases         []PaseGestion  `json:"pases"`
	Transiciones  []string       `json:"transiciones"`
	Acciones      []string       `json:"acciones"`
}

// PaseGestion es un pase entre áreas.
type PaseGestion struct {
	Desde       string `json:"desde"`
	Hacia       string `json:"hacia"`
	Detalle     string `json:"detalle,omitempty"`
	Enviado     string `json:"enviado"`
	Recibido    string `json:"recibido,omitempty"`
	RecibidoPor string `json:"recibido_por,omitempty"`
}

// ---- Visibilidad ----

type ubicacionCaso struct {
	area, pase string
	cuadrillas []string // cuadrillas con órdenes en el reclamo
}

func (s *Store) ubicarReclamo(ctx context.Context, c consultor, num string) (ubicacionCaso, error) {
	var u ubicacionCaso
	err := c.QueryRowContext(ctx, `SELECT COALESCE(area,'') FROM reclamos WHERE numero=?`, num).Scan(&u.area)
	if errors.Is(err, sql.ErrNoRows) {
		return u, faltaReclamo(num)
	}
	if err != nil {
		return u, err
	}
	rows, err := c.QueryContext(ctx, `SELECT DISTINCT cuadrilla_id FROM ordenes_trabajo WHERE reclamo=?`, num)
	if err != nil {
		return u, err
	}
	defer rows.Close()
	for rows.Next() {
		var x string
		if err := rows.Scan(&x); err != nil {
			return u, err
		}
		u.cuadrillas = append(u.cuadrillas, x)
	}
	return u, rows.Err()
}

func (s *Store) ubicarExpediente(ctx context.Context, c consultor, num string) (ubicacionCaso, error) {
	var u ubicacionCaso
	err := c.QueryRowContext(ctx, `SELECT COALESCE(e.area_actual,''),
		COALESCE((SELECT p.hacia FROM pases_expediente p WHERE p.numero=e.numero AND p.recibido IS NULL ORDER BY p.id DESC LIMIT 1),'')
		FROM expedientes e WHERE e.numero=?`, num).Scan(&u.area, &u.pase)
	if errors.Is(err, sql.ErrNoRows) {
		return u, faltaExpediente(num)
	}
	return u, err
}

// errOtraArea: el caso existe pero es de un área que el actor no ve. No se
// dice cuál ni qué tiene.
func errOtraArea(que string) error {
	return dominio.ErrProhibido("otra_area", "ese "+que+" lo atiende un área en la que no tenés rol",
		"Si creés que te corresponde, pedile al jefe de área que te lo asigne o que te dé el rol.")
}

// verCaso dice si el actor puede ver el caso: por su área actual, por un
// pase que viene a su área, o (cuadrilla) por tener una orden.
func verCaso(a Actor, u ubicacionCaso) (cuadrilla bool, ok bool) {
	if a.Puede(PermVer, u.area) && !a.SoloCuadrilla(u.area) {
		return false, true
	}
	if u.pase != "" && a.Puede(PermVer, u.pase) && !a.SoloCuadrilla(u.pase) {
		return false, true
	}
	if a.Cuadrilla != "" && slices.Contains(u.cuadrillas, a.Cuadrilla) && a.Puede(PermCerrarOrden, u.area) {
		return true, true
	}
	return false, false
}

// operar prepara una operación auditada: verifica el permiso afuera de la
// transacción (errores claros antes de validar datos) y otra vez adentro,
// con los datos bloqueados.
func (s *Store) operar(ctx context.Context, a Actor, accion, entidad, id string,
	autorizar func(ctx context.Context, c consultor) (string, error),
	resumen func(ctx context.Context, c consultor) (any, error)) (context.Context, error) {
	if _, err := autorizar(ctx, s.db); err != nil {
		return ctx, err
	}
	op := &operacion{actor: a, accion: accion, entidad: entidad, id: id, antes: resumen, despues: resumen}
	op.autorizar = func(ctx context.Context, c consultor) error {
		area, err := autorizar(ctx, c)
		op.area = area
		return err
	}
	return conOperacion(ctx, op), nil
}

// autorizarReclamo exige el permiso en el área del reclamo.
func (s *Store) autorizarReclamo(a Actor, num string, p Permiso) func(context.Context, consultor) (string, error) {
	return func(ctx context.Context, c consultor) (string, error) {
		u, err := s.ubicarReclamo(ctx, c, num)
		if err != nil {
			return "", err
		}
		if _, ok := verCaso(a, u); !ok {
			return u.area, errOtraArea("reclamo")
		}
		return u.area, a.exigir(p, u.area)
	}
}

func (s *Store) autorizarExpediente(a Actor, num string, p Permiso, enPase bool) func(context.Context, consultor) (string, error) {
	return func(ctx context.Context, c consultor) (string, error) {
		u, err := s.ubicarExpediente(ctx, c, num)
		if err != nil {
			return "", err
		}
		if _, ok := verCaso(a, u); !ok {
			return u.area, errOtraArea("expediente")
		}
		area := u.area
		if enPase {
			area = u.pase
		}
		return area, a.exigir(p, area)
	}
}

func resumenReclamo(num string) func(context.Context, consultor) (any, error) {
	return func(ctx context.Context, c consultor) (any, error) {
		var estado, prioridad, area string
		var resp sql.NullInt64
		var abiertas int
		err := c.QueryRowContext(ctx, `SELECT estado, prioridad, COALESCE(area,''), responsable_id,
			(SELECT COUNT(*) FROM ordenes_trabajo o WHERE o.reclamo=r.numero AND o.estado='abierta') FROM reclamos r WHERE numero=?`, num).
			Scan(&estado, &prioridad, &area, &resp, &abiertas)
		if err != nil {
			return nil, err
		}
		m := map[string]any{"estado": estado, "prioridad": prioridad, "area": area, "ordenes_abiertas": abiertas}
		if resp.Valid {
			m["responsable_id"] = resp.Int64
		}
		return m, nil
	}
}

func resumenExpediente(num string) func(context.Context, consultor) (any, error) {
	return func(ctx context.Context, c consultor) (any, error) {
		var estado, prioridad, area string
		var resp sql.NullInt64
		err := c.QueryRowContext(ctx, `SELECT estado, prioridad, COALESCE(area_actual,''), responsable_id FROM expedientes WHERE numero=?`, num).
			Scan(&estado, &prioridad, &area, &resp)
		if err != nil {
			return nil, err
		}
		m := map[string]any{"estado": estado, "prioridad": prioridad, "area": area}
		if resp.Valid {
			m["responsable_id"] = resp.Int64
		}
		return m, nil
	}
}

// numeroCaso normaliza el número según el tipo.
func numeroCaso(tipo, numero string) (string, error) {
	switch tipo {
	case CasoReclamo:
		if n, ok := canonico(prefijoReclamo, numero); ok {
			return n, nil
		}
		return "", faltaReclamo(numero)
	case CasoExpediente:
		if n, ok := canonico(prefijoExpediente, numero); ok {
			return n, nil
		}
		return "", faltaExpediente(numero)
	}
	return "", dominio.ErrInvalido("tipo_invalido", "tipo", "el tipo de caso no existe", "Usá reclamo o expediente.")
}

// TipoDeNumero deduce el tipo de caso por el prefijo del número.
func TipoDeNumero(numero string) string {
	if _, ok := canonico(prefijoReclamo, numero); ok {
		return CasoReclamo
	}
	if _, ok := canonico(prefijoExpediente, numero); ok {
		return CasoExpediente
	}
	return ""
}

// ---- Fichas ----

// VerReclamo devuelve la ficha del reclamo para el actor.
func (s *Store) VerReclamo(ctx context.Context, a Actor, numero string) (FichaReclamo, error) {
	var f FichaReclamo
	num, err := numeroCaso(CasoReclamo, numero)
	if err != nil {
		return f, err
	}
	u, err := s.ubicarReclamo(ctx, s.db, num)
	if err != nil {
		return f, err
	}
	soloCuadrilla, ok := verCaso(a, u)
	if !ok {
		return f, errOtraArea("reclamo")
	}
	if f.Reclamo, err = reclamo(ctx, s.db, num); err != nil {
		return f, err
	}
	var nombre, dni, email, tel, cargado string
	var acepta bool
	var resp sql.NullInt64
	err = s.db.QueryRowContext(ctx, `SELECT r.categoria_id, r.prioridad, r.responsable_id, COALESCE(u.nombre,''), COALESCE(c.nombre,''),
		COALESCE(r.nombre,''), COALESCE(r.dni,''), COALESCE(r.email,''), COALESCE(r.telefono,''), r.acepta_avisos
		FROM reclamos r LEFT JOIN usuarios u ON u.id=r.responsable_id LEFT JOIN usuarios c ON c.id=r.cargado_por WHERE r.numero=?`, num).
		Scan(&f.CategoriaID, &f.Prioridad, &resp, &f.Responsable, &cargado, &nombre, &dni, &email, &tel, &acepta)
	if err != nil {
		return f, err
	}
	f.ResponsableID, f.CargadoPor = resp.Int64, cargado
	f.Plazo = plazoDe(s.ahora(), f.FechaEstimada, abierto(f.Estado), false)
	f.Vecino = contacto(a, u.area, nombre, dni, email, tel, acepta)
	if f.Notas, err = notasDe(ctx, s.db, CasoReclamo, num); err != nil {
		return f, err
	}
	if f.Ordenes, err = s.ListarOrdenes(ctx, num); err != nil {
		return f, err
	}
	if soloCuadrilla {
		// La cuadrilla ve lo necesario para el trabajo: sin contacto y sin
		// las órdenes de otras cuadrillas.
		f.SoloCuadrilla = true
		f.Vecino = contacto(Actor{}, "", nombre, dni, email, tel, acepta)
		f.Descripcion = EnmascararTexto(f.Descripcion)
		f.Ordenes = slices.DeleteFunc(f.Ordenes, func(o OrdenTrabajo) bool { return o.CuadrillaID != a.Cuadrilla })
		f.Notas = []NotaInterna{}
	}
	f.Transiciones = slices.Clone(transicionesReclamo[f.Estado])
	f.Acciones = accionesReclamo(a, f, soloCuadrilla)
	return f, nil
}

func accionesReclamo(a Actor, f FichaReclamo, soloCuadrilla bool) []string {
	out := []string{}
	if soloCuadrilla {
		for _, o := range f.Ordenes {
			if o.Estado == OrdenAbierta && o.CuadrillaID == a.Cuadrilla {
				return append(out, AccionCerrarOrden)
			}
		}
		return out
	}
	area := f.Area
	gestiona := a.Puede(PermGestionar, area)
	if a.Puede(PermVerContacto, area) {
		out = append(out, AccionVerContacto)
	}
	if gestiona {
		out = append(out, AccionNota, AccionResponder)
	}
	if abierto(f.Estado) {
		if a.Puede(PermAsignar, area) {
			out = append(out, AccionAsignar, AccionPrioridad)
		} else if gestiona && a.Tipo == ActorUsuario && (f.ResponsableID == 0 || f.ResponsableID == a.ID) && f.ResponsableID != a.ID {
			out = append(out, AccionTomar)
		}
		if gestiona {
			out = append(out, AccionEstado, AccionOrden)
		}
		if a.Puede(PermRechazar, area) {
			out = append(out, AccionRechazar)
		}
		if a.Puede(PermCerrarOrden, area) && slices.ContainsFunc(f.Ordenes, func(o OrdenTrabajo) bool { return o.Estado == OrdenAbierta }) {
			out = append(out, AccionCerrarOrden)
		}
		if gestiona {
			out = append(out, AccionUnirReclamos)
		}
	}
	return out
}

// plazoDe calcula el semáforo de un caso.
func plazoDe(ahora time.Time, vence string, abierto, esperaVecino bool) string {
	switch {
	case !abierto:
		return ""
	case esperaVecino:
		return PlazoEsperando
	case vence == "":
		return PlazoSinPlazo
	}
	hoy := ahora.Format(formatoDia)
	switch {
	case vence < hoy:
		return PlazoVencido
	case vence <= ahora.AddDate(0, 0, PorVencerDias).Format(formatoDia):
		return PlazoPorVencer
	}
	return PlazoEnTermino
}

func expedienteAbierto(e string) bool {
	return slices.Contains([]string{ExpIniciado, ExpEnRevision, ExpObservado, ExpAprobado}, estadoExpediente(e))
}

// VerExpediente devuelve la ficha del expediente para el actor.
func (s *Store) VerExpediente(ctx context.Context, a Actor, numero string) (FichaExpediente, error) {
	var f FichaExpediente
	num, err := numeroCaso(CasoExpediente, numero)
	if err != nil {
		return f, err
	}
	u, err := s.ubicarExpediente(ctx, s.db, num)
	if err != nil {
		return f, err
	}
	if _, ok := verCaso(a, u); !ok {
		return f, errOtraArea("expediente")
	}
	if f.Expediente, err = s.expedienteInterno(ctx, s.db, num); err != nil {
		return f, err
	}
	f.Estado = estadoExpediente(f.Estado)
	var dni, email, tel, datos string
	var acepta bool
	var resp sql.NullInt64
	err = s.db.QueryRowContext(ctx, `SELECT e.prioridad, e.responsable_id, COALESCE(u.nombre,''), e.canal, e.dni, COALESCE(e.email,''),
		COALESCE(e.telefono,''), e.acepta_avisos, e.datos FROM expedientes e LEFT JOIN usuarios u ON u.id=e.responsable_id WHERE e.numero=?`, num).
		Scan(&f.Prioridad, &resp, &f.Responsable, &f.Canal, &dni, &email, &tel, &acepta, &datos)
	if err != nil {
		return f, err
	}
	f.ResponsableID = resp.Int64
	f.Plazo = plazoDe(s.ahora(), f.FechaEstimada, expedienteAbierto(f.Estado), f.Estado == ExpObservado)
	f.Vecino = contacto(a, u.area, f.Titular, dni, email, tel, acepta)
	if f.Vecino.Enmascarado {
		f.Titular = f.Vecino.Nombre
	} else {
		_ = json.Unmarshal([]byte(datos), &f.Datos)
	}
	if f.Notas, err = notasDe(ctx, s.db, CasoExpediente, num); err != nil {
		return f, err
	}
	if f.Pases, err = pasesDe(ctx, s.db, num); err != nil {
		return f, err
	}
	f.Transiciones = slices.Clone(transicionesExpediente[f.Estado])
	f.Acciones = accionesExpediente(a, f, u)
	return f, nil
}

func accionesExpediente(a Actor, f FichaExpediente, u ubicacionCaso) []string {
	out := []string{}
	area := u.area
	gestiona := a.Puede(PermGestionar, area)
	if a.Puede(PermVerContacto, area) {
		out = append(out, AccionVerContacto)
	}
	if gestiona {
		out = append(out, AccionNota, AccionResponder)
	}
	if u.pase != "" && a.Puede(PermGestionar, u.pase) {
		out = append(out, AccionRecibirPase)
	}
	if !expedienteAbierto(f.Estado) {
		if gestiona && slices.Contains(f.Transiciones, ExpArchivado) {
			out = append(out, AccionEstado)
		}
		return out
	}
	if a.Puede(PermAsignar, area) {
		out = append(out, AccionAsignar, AccionPrioridad)
	} else if gestiona && a.Tipo == ActorUsuario && f.ResponsableID == 0 {
		out = append(out, AccionTomar)
	}
	if gestiona {
		out = append(out, AccionEstado)
		if slices.Contains(f.Transiciones, ExpObservado) {
			out = append(out, AccionObservar)
		}
		if u.pase == "" {
			out = append(out, AccionPase)
		}
	}
	if a.Puede(PermAprobar, area) && (slices.Contains(f.Transiciones, ExpAprobado) || slices.Contains(f.Transiciones, ExpRechazado)) {
		out = append(out, AccionAprobar)
	}
	return out
}

func pasesDe(ctx context.Context, c consultor, num string) ([]PaseGestion, error) {
	rows, err := c.QueryContext(ctx, `SELECT desde, hacia, detalle, enviado, COALESCE(recibido,''), recibido_por FROM pases_expediente
		WHERE numero=? ORDER BY id`, num)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []PaseGestion{}
	for rows.Next() {
		var p PaseGestion
		if err := rows.Scan(&p.Desde, &p.Hacia, &p.Detalle, &p.Enviado, &p.Recibido, &p.RecibidoPor); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// ---- Escrituras sobre reclamos ----

// oficinaDe es el nombre que ve el vecino en el historial: el área, nunca
// el nombre de la persona.
func oficinaDe(area string) string { return siVacio(area, "Municipalidad") }

// CambiarEstadoReclamoComo cambia el estado de un reclamo. Rechazar exige el
// permiso de rechazo (operador o más) y el motivo, que ve el vecino.
func (s *Store) CambiarEstadoReclamoComo(ctx context.Context, a Actor, numero, nuevo, detalle string) (FichaReclamo, error) {
	num, err := numeroCaso(CasoReclamo, numero)
	if err != nil {
		return FichaReclamo{}, err
	}
	p := PermGestionar
	if nuevo == ReclamoRechazado {
		p = PermRechazar
	}
	ctx, err = s.operar(ctx, a, "cambiar_estado", CasoReclamo, num, s.autorizarReclamo(a, num, p), resumenReclamo(num))
	if err != nil {
		return FichaReclamo{}, err
	}
	area, _ := leerTexto(ctx, s.db, `SELECT COALESCE(area,'') FROM reclamos WHERE numero=?`, num)
	if _, err := s.CambiarEstadoReclamo(ctx, num, nuevo, oficinaDe(area), detalle); err != nil {
		return FichaReclamo{}, err
	}
	return s.VerReclamo(context.WithoutCancel(ctx), a, num)
}

// CambioAsignacion: responsable (nil = no cambia, 0 = quitar) y prioridad
// (vacía = no cambia).
type CambioAsignacion struct {
	ResponsableID *int64 `json:"responsable_id,omitempty"`
	Prioridad     string `json:"prioridad,omitempty"`
}

// AsignarCaso cambia responsable y prioridad de un reclamo o expediente.
// Asignar a otra persona o cambiar la prioridad es del jefe de área; un
// operador puede tomar un caso sin responsable (asignárselo a sí mismo).
func (s *Store) AsignarCaso(ctx context.Context, a Actor, tipo, numero string, c CambioAsignacion) error {
	num, err := numeroCaso(tipo, numero)
	if err != nil {
		return err
	}
	if c.ResponsableID == nil && c.Prioridad == "" {
		return dominio.ErrInvalido("dato_faltante", "responsable_id", "no hay nada para cambiar", "Indicá el responsable, la prioridad o ambos.")
	}
	if c.Prioridad != "" && !slices.Contains(Prioridades, c.Prioridad) {
		return errPrioridad()
	}
	tabla, colArea, resumen := "reclamos", "area", resumenReclamo(num)
	if tipo == CasoExpediente {
		tabla, colArea, resumen = "expedientes", "area_actual", resumenExpediente(num)
	}
	autorizar := func(ctx context.Context, cs consultor) (string, error) {
		var area string
		var resp sql.NullInt64
		var estado string
		err := cs.QueryRowContext(ctx, `SELECT COALESCE(`+colArea+`,''), responsable_id, estado FROM `+tabla+` WHERE numero=?`, num).Scan(&area, &resp, &estado)
		if errors.Is(err, sql.ErrNoRows) {
			_, err = numeroCaso(tipo, "x")
			return "", err
		}
		if err != nil {
			return "", err
		}
		if !a.Puede(PermVer, area) || a.SoloCuadrilla(area) {
			return area, errOtraArea(tipo)
		}
		if (tipo == CasoReclamo && !abierto(estado)) || (tipo == CasoExpediente && !expedienteAbierto(estado)) {
			return area, dominio.ErrConflicto("caso_cerrado", "el "+tipo+" está "+estado+" y ya no se asigna", "")
		}
		if a.Puede(PermAsignar, area) {
			return area, nil
		}
		// Tomar el caso: solo a sí mismo, solo si no tiene responsable, sin
		// cambiar la prioridad.
		tomar := c.ResponsableID != nil && *c.ResponsableID == a.ID && a.Tipo == ActorUsuario && c.Prioridad == ""
		if tomar && a.Puede(PermGestionar, area) && (!resp.Valid || resp.Int64 == a.ID) {
			return area, nil
		}
		if tomar && resp.Valid {
			return area, dominio.ErrProhibido("ya_asignado", "el caso ya tiene responsable", "Pedile al jefe de área que lo reasigne.")
		}
		return area, errSinPermiso(PermAsignar, area)
	}
	ctx, err = s.operar(ctx, a, "asignar", tipo, num, autorizar, resumen)
	if err != nil {
		return err
	}
	return s.escribir(ctx, func(tx *sql.Tx) error {
		area, err := leerTexto(ctx, tx, `SELECT COALESCE(`+colArea+`,'') FROM `+tabla+` WHERE numero=?`, num)
		if err != nil {
			return err
		}
		if c.ResponsableID != nil {
			var resp any
			if *c.ResponsableID != 0 {
				u, err := leerUsuario(ctx, tx, *c.ResponsableID)
				if err != nil || !u.Activo {
					return dominio.ErrInvalido("responsable_invalido", "responsable_id", "esa persona no existe o está desactivada", "Elegí del listado de responsables.")
				}
				if !actorDeUsuario(u).Puede(PermGestionar, area) {
					return dominio.ErrInvalido("responsable_invalido", "responsable_id", u.Nombre+" no atiende casos de "+area,
						"Elegí a alguien con rol de operador o jefe en el área, o primero dale el rol.")
				}
				resp = u.ID
			}
			if _, err := tx.ExecContext(ctx, `UPDATE `+tabla+` SET responsable_id=? WHERE numero=?`, resp, num); err != nil {
				return err
			}
		}
		if c.Prioridad != "" {
			if _, err := tx.ExecContext(ctx, `UPDATE `+tabla+` SET prioridad=? WHERE numero=?`, c.Prioridad, num); err != nil {
				return err
			}
		}
		return nil
	})
}

// AgregarNota suma una nota interna. La escribe quien atiende el caso, o la
// cuadrilla que tiene una orden en el reclamo.
func (s *Store) AgregarNota(ctx context.Context, a Actor, tipo, numero, texto string) (NotaInterna, error) {
	var n NotaInterna
	num, err := numeroCaso(tipo, numero)
	if err != nil {
		return n, err
	}
	autorizar := func(ctx context.Context, c consultor) (string, error) {
		var u ubicacionCaso
		var err error
		if tipo == CasoReclamo {
			u, err = s.ubicarReclamo(ctx, c, num)
		} else {
			u, err = s.ubicarExpediente(ctx, c, num)
		}
		if err != nil {
			return "", err
		}
		cuadrilla, ok := verCaso(a, u)
		if !ok {
			return u.area, errOtraArea(tipo)
		}
		if cuadrilla {
			return u.area, nil
		}
		if a.Puede(PermGestionar, u.area) || (u.pase != "" && a.Puede(PermGestionar, u.pase)) {
			return u.area, nil
		}
		return u.area, errSinPermiso(PermGestionar, u.area)
	}
	ctx, err = s.operar(ctx, a, "nota_interna", tipo, num, autorizar, nil)
	if err != nil {
		return n, err
	}
	texto, err = dominio.Parrafo("texto", texto, true, dominio.MaxDetalle)
	if err != nil {
		return n, err
	}
	err = s.escribir(ctx, func(tx *sql.Tx) error {
		autor := siVacio(a.Nombre, "Sistema")
		ahora := s.marcaTiempo()
		res, err := tx.ExecContext(ctx, `INSERT INTO notas_internas(entidad,numero,usuario_id,autor,texto,creada) VALUES(?,?,?,?,?,?)`,
			tipo, num, nuloID(a), autor, texto, ahora)
		if err != nil {
			return err
		}
		n.ID, _ = res.LastInsertId()
		n.Autor, n.Texto, n.Creada = autor, texto, ahora
		return nil
	})
	return n, err
}

// ResponderVecino agrega una respuesta pública al historial del caso (el
// vecino la ve al consultar) y le avisa si pidió avisos. Es distinta de la
// nota interna: nunca pongas acá datos de otros vecinos ni comentarios
// internos.
func (s *Store) ResponderVecino(ctx context.Context, a Actor, tipo, numero, texto string) error {
	num, err := numeroCaso(tipo, numero)
	if err != nil {
		return err
	}
	var autorizar func(context.Context, consultor) (string, error)
	resumen := resumenReclamo(num)
	if tipo == CasoReclamo {
		autorizar = s.autorizarReclamo(a, num, PermGestionar)
	} else {
		autorizar, resumen = s.autorizarExpediente(a, num, PermGestionar, false), resumenExpediente(num)
	}
	ctx, err = s.operar(ctx, a, "responder_vecino", tipo, num, autorizar, resumen)
	if err != nil {
		return err
	}
	texto, err = dominio.Parrafo("texto", texto, true, dominio.MaxDetalle)
	if err != nil {
		return err
	}
	return s.escribir(ctx, func(tx *sql.Tx) error {
		ahora := s.marcaTiempo()
		var c contactoAviso
		var area string
		if tipo == CasoReclamo {
			if err := tx.QueryRowContext(ctx, `SELECT COALESCE(area,''), COALESCE(email,''), COALESCE(telefono,''), acepta_avisos FROM reclamos WHERE numero=?`, num).
				Scan(&area, &c.email, &c.telefono, &c.acepta); err != nil {
				return err
			}
			if err := historial(ctx, tx, num, ahora, oficinaDe(area), "Respuesta del municipio: "+texto); err != nil {
				return err
			}
		} else {
			if err := tx.QueryRowContext(ctx, `SELECT COALESCE(area_actual,''), COALESCE(email,''), COALESCE(telefono,''), acepta_avisos FROM expedientes WHERE numero=?`, num).
				Scan(&area, &c.email, &c.telefono, &c.acepta); err != nil {
				return err
			}
			if err := movimiento(ctx, tx, num, ahora, oficinaDe(area), "Respuesta del municipio: "+texto); err != nil {
				return err
			}
		}
		return s.encolarAviso(ctx, tx, c, num, "Respuesta sobre tu "+tipo+" "+num, cuerpoAviso(tipo, num, "el municipio te respondió: "+texto))
	})
}

// CrearOrdenComo crea una orden de trabajo para una cuadrilla del área.
func (s *Store) CrearOrdenComo(ctx context.Context, a Actor, numero, cuadrilla, notas string) (OrdenTrabajo, error) {
	num, err := numeroCaso(CasoReclamo, numero)
	if err != nil {
		return OrdenTrabajo{}, err
	}
	ctx, err = s.operar(ctx, a, "crear_orden", CasoReclamo, num, s.autorizarReclamo(a, num, PermGestionar), resumenReclamo(num))
	if err != nil {
		return OrdenTrabajo{}, err
	}
	return s.CrearOrden(ctx, num, cuadrilla, notas)
}

// ReasignarOrdenComo pasa una orden abierta a otra cuadrilla del área.
func (s *Store) ReasignarOrdenComo(ctx context.Context, a Actor, id int64, cuadrilla, motivo string) (OrdenTrabajo, error) {
	o, err := leerOrden(ctx, s.db, id)
	if err != nil {
		return o, err
	}
	ctx, err = s.operar(ctx, a, "reasignar_orden", CasoReclamo, o.Reclamo, s.autorizarReclamo(a, o.Reclamo, PermGestionar), resumenReclamo(o.Reclamo))
	if err != nil {
		return o, err
	}
	return s.ReasignarOrden(ctx, id, cuadrilla, motivo)
}

// CerrarOrdenComo cierra una orden con su resultado y, opcionalmente, el
// enlace a una foto del trabajo. Las notas de la cuadrilla quedan como nota
// interna; el vecino ve solo que el trabajo se hizo o que se reprograma.
// Una persona con rol cuadrilla solo cierra órdenes de su cuadrilla.
func (s *Store) CerrarOrdenComo(ctx context.Context, a Actor, id int64, resultado, notas, foto string) (OrdenTrabajo, error) {
	o, err := leerOrden(ctx, s.db, id)
	if err != nil {
		return o, err
	}
	autorizar := func(ctx context.Context, c consultor) (string, error) {
		area, err := s.autorizarReclamo(a, o.Reclamo, PermCerrarOrden)(ctx, c)
		if err != nil {
			return area, err
		}
		if a.SoloCuadrilla(area) && a.Cuadrilla != o.CuadrillaID {
			return area, dominio.ErrProhibido("otra_cuadrilla", "esa orden es de otra cuadrilla", "Cerrá solo las órdenes de tu cuadrilla.")
		}
		return area, nil
	}
	ctx, err = s.operar(ctx, a, "cerrar_orden", CasoReclamo, o.Reclamo, autorizar, resumenReclamo(o.Reclamo))
	if err != nil {
		return o, err
	}
	if foto != "" {
		if foto, err = dominio.NormalizarURL("foto", foto); err != nil {
			return o, err
		}
	}
	return s.cerrarOrden(ctx, id, resultado, notas, foto, a, false)
}

// ---- Expedientes ----

// CambiarEstadoExpedienteComo mueve el expediente por el flujo. Aprobar,
// rechazar y finalizar son del jefe de área; observar y pasar a revisión,
// de quien lo atiende. En observar, detalle es la observación que ve el
// vecino.
func (s *Store) CambiarEstadoExpedienteComo(ctx context.Context, a Actor, numero, estado, detalle string) (FichaExpediente, error) {
	num, err := numeroCaso(CasoExpediente, numero)
	if err != nil {
		return FichaExpediente{}, err
	}
	estado = estadoExpediente(estado)
	p := PermGestionar
	if estado == ExpAprobado || estado == ExpRechazado || estado == ExpFinalizado {
		p = PermAprobar
	}
	ctx, err = s.operar(ctx, a, "cambiar_estado", CasoExpediente, num, s.autorizarExpediente(a, num, p, false), resumenExpediente(num))
	if err != nil {
		return FichaExpediente{}, err
	}
	area, _ := leerTexto(ctx, s.db, `SELECT COALESCE(area_actual,'') FROM expedientes WHERE numero=?`, num)
	if _, err := s.CambiarEstadoExpediente(ctx, num, estado, oficinaDe(area), detalle); err != nil {
		return FichaExpediente{}, err
	}
	return s.VerExpediente(context.WithoutCancel(ctx), a, num)
}

// PaseExpedienteComo envía el expediente a otra área.
func (s *Store) PaseExpedienteComo(ctx context.Context, a Actor, numero, hacia, detalle string) (FichaExpediente, error) {
	num, err := numeroCaso(CasoExpediente, numero)
	if err != nil {
		return FichaExpediente{}, err
	}
	ctx, err = s.operar(ctx, a, "pase", CasoExpediente, num, s.autorizarExpediente(a, num, PermGestionar, false), resumenExpediente(num))
	if err != nil {
		return FichaExpediente{}, err
	}
	if _, err := s.PaseExpediente(ctx, num, hacia, detalle); err != nil {
		return FichaExpediente{}, err
	}
	return s.VerExpediente(context.WithoutCancel(ctx), a, num)
}

// RecibirPaseComo registra que el área de destino recibió el expediente.
func (s *Store) RecibirPaseComo(ctx context.Context, a Actor, numero string) (FichaExpediente, error) {
	num, err := numeroCaso(CasoExpediente, numero)
	if err != nil {
		return FichaExpediente{}, err
	}
	autorizar := func(ctx context.Context, c consultor) (string, error) {
		u, err := s.ubicarExpediente(ctx, c, num)
		if err != nil {
			return "", err
		}
		if u.pase == "" {
			if _, ok := verCaso(a, u); !ok {
				return u.area, errOtraArea("expediente")
			}
			return u.area, dominio.ErrConflicto("sin_pase", "el expediente no tiene un pase pendiente de recibir", "")
		}
		return u.pase, a.exigir(PermGestionar, u.pase)
	}
	ctx, err = s.operar(ctx, a, "recibir_pase", CasoExpediente, num, autorizar, resumenExpediente(num))
	if err != nil {
		return FichaExpediente{}, err
	}
	if _, err := s.RecibirPase(ctx, num, "", a.Nombre); err != nil {
		return FichaExpediente{}, err
	}
	return s.VerExpediente(context.WithoutCancel(ctx), a, num)
}

// ---- Alta en ventanilla o por teléfono ----

// Canales de ingreso que registra el personal.
const (
	CanalVentanilla = "ventanilla"
	CanalTelefono   = "telefono"
)

// CargarReclamo da de alta un reclamo que un vecino hizo en ventanilla o
// por teléfono. Queda registrado el canal y quién lo cargó. Devuelve la
// clave de seguimiento una sola vez, para dársela al vecino.
func (s *Store) CargarReclamo(ctx context.Context, a Actor, n perfil.NuevoReclamo, canal string) (perfil.Reclamo, error) {
	if canal != CanalVentanilla && canal != CanalTelefono {
		return perfil.Reclamo{}, dominio.ErrInvalido("canal_invalido", "canal", "el canal no existe", "Usá ventanilla o telefono.")
	}
	n.Canal = canal
	cat, err := dominio.ID("categoria", n.Categoria, "")
	if err != nil {
		return perfil.Reclamo{}, err
	}
	area, err := leerTexto(ctx, s.db, `SELECT COALESCE(area,'') FROM categorias_reclamo WHERE id=?`, cat)
	if errors.Is(err, sql.ErrNoRows) {
		return perfil.Reclamo{}, dominio.ErrInvalido("categoria_inexistente", "categoria", fmt.Sprintf("no existe la categoría %q", cat),
			"Elegí una categoría del listado.")
	}
	if err != nil {
		return perfil.Reclamo{}, err
	}
	if err := a.exigir(PermAlta, area); err != nil {
		return perfil.Reclamo{}, err
	}
	op := &operacion{actor: a, accion: "cargar_reclamo", entidad: CasoReclamo, area: area}
	var numero string
	op.luego = func(ctx context.Context, tx *sql.Tx) error {
		// Con la escritura bloqueada, el reclamo recién insertado es el
		// último de la tabla.
		if err := tx.QueryRowContext(ctx, `SELECT numero FROM reclamos ORDER BY rowid DESC LIMIT 1`).Scan(&numero); err != nil {
			return err
		}
		op.id = numero
		_, err := tx.ExecContext(ctx, `UPDATE reclamos SET cargado_por=? WHERE numero=?`, nuloID(a), numero)
		return err
	}
	op.despues = func(ctx context.Context, c consultor) (any, error) { return resumenReclamo(numero)(ctx, c) }
	return s.CrearReclamo(conOperacion(ctx, op), n)
}

// ---- Cuadrillas ----

// Cuadrillas lista las cuadrillas (de un área, o todas si area es vacía).
func (s *Store) Cuadrillas(ctx context.Context, area string) ([]Cuadrilla, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, nombre, COALESCE(area,'') FROM cuadrillas
		WHERE ?='' OR COALESCE(area,'')='' OR area=? ORDER BY nombre`, area, area)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Cuadrilla{}
	for rows.Next() {
		var c Cuadrilla
		if err := rows.Scan(&c.ID, &c.Nombre, &c.Area); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// OrdenDelDia es una orden de la cuadrilla, con lo necesario para ir.
type OrdenDelDia struct {
	OrdenTrabajo
	Categoria   string   `json:"categoria"`
	Direccion   string   `json:"direccion"`
	Lat         *float64 `json:"lat,omitempty"`
	Lon         *float64 `json:"lon,omitempty"`
	Descripcion string   `json:"descripcion"`
	Prioridad   string   `json:"prioridad"`
	Foto        string   `json:"foto,omitempty"`
}

// MisOrdenes devuelve las órdenes abiertas de la cuadrilla del actor y las
// que cerró hoy. Un jefe o un operador pueden pedir las de una cuadrilla.
func (s *Store) MisOrdenes(ctx context.Context, a Actor, cuadrilla string) ([]OrdenDelDia, error) {
	if cuadrilla == "" {
		cuadrilla = a.Cuadrilla
	}
	if cuadrilla == "" {
		return nil, dominio.ErrInvalido("sin_cuadrilla", "cuadrilla", "no tenés una cuadrilla asignada", "Pedile al administrador que te asigne una.")
	}
	var area string
	err := s.db.QueryRowContext(ctx, `SELECT COALESCE(area,'') FROM cuadrillas WHERE id=?`, cuadrilla).Scan(&area)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, dominio.ErrFaltante("cuadrilla_inexistente", "no existe esa cuadrilla", "")
	}
	if err != nil {
		return nil, err
	}
	if cuadrilla != a.Cuadrilla && (!a.Puede(PermGestionar, area) || (area == "" && !a.Puede(PermGestionar, ""))) {
		return nil, errSinPermiso(PermGestionar, area)
	}
	if cuadrilla == a.Cuadrilla && !a.Puede(PermCerrarOrden, area) && !a.Puede(PermCerrarOrden, "") {
		return nil, errSinPermiso(PermCerrarOrden, area)
	}
	hoy := s.ahora().Format(formatoDia)
	rows, err := s.db.QueryContext(ctx, `SELECT o.id,o.reclamo,o.cuadrilla_id,c.nombre,o.estado,COALESCE(o.resultado,''),COALESCE(o.notas,''),
		o.creada,COALESCE(o.cerrada,''),cat.nombre,r.direccion,r.lat,r.lon,r.descripcion,r.prioridad,o.foto
		FROM ordenes_trabajo o JOIN cuadrillas c ON c.id=o.cuadrilla_id JOIN reclamos r ON r.numero=o.reclamo
		JOIN categorias_reclamo cat ON cat.id=r.categoria_id
		WHERE o.cuadrilla_id=? AND (o.estado='abierta' OR substr(COALESCE(o.cerrada,''),1,10)=?)
		ORDER BY o.estado='abierta' DESC, CASE r.prioridad WHEN 'urgente' THEN 0 WHEN 'alta' THEN 1 ELSE 2 END, o.creada`, cuadrilla, hoy)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []OrdenDelDia{}
	for rows.Next() {
		var o OrdenDelDia
		var lat, lon sql.NullFloat64
		if err := rows.Scan(&o.ID, &o.Reclamo, &o.CuadrillaID, &o.Cuadrilla, &o.Estado, &o.Resultado, &o.Notas, &o.Creada, &o.Cerrada,
			&o.Categoria, &o.Direccion, &lat, &lon, &o.Descripcion, &o.Prioridad, &o.Foto); err != nil {
			return nil, err
		}
		o.Lat, o.Lon = coordenada(lat), coordenada(lon)
		o.Descripcion = EnmascararTexto(o.Descripcion)
		out = append(out, o)
	}
	return out, rows.Err()
}

// ---- Turnos ----

// TurnoDelDia es una fila de la agenda del día con asistencia.
type TurnoDelDia struct {
	Codigo        string `json:"codigo"`
	Inicio        string `json:"inicio"`
	Hora          string `json:"hora"`
	Nombre        string `json:"nombre"`
	DNI           string `json:"dni"`
	Estado        string `json:"estado"`
	Asistencia    string `json:"asistencia,omitempty"`
	Accesibilidad string `json:"accesibilidad,omitempty"`
	Para          string `json:"para,omitempty"`
}

// AgendaDelDiaComo lista los turnos de un servicio en una fecha. Sin
// permiso de contacto, nombre y DNI van enmascarados.
func (s *Store) AgendaDelDiaComo(ctx context.Context, a Actor, servicio, fecha string) ([]TurnoDelDia, error) {
	servicio, err := dominio.ID("servicio", servicio, "")
	if err != nil {
		return nil, err
	}
	area, err := leerTexto(ctx, s.db, `SELECT COALESCE(area,'') FROM servicios_turno WHERE id=?`, servicio)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, dominio.ErrFaltante("servicio_inexistente", fmt.Sprintf("no existe el servicio %q", servicio), "Elegí un servicio del listado.")
	}
	if err != nil {
		return nil, err
	}
	if err := a.exigir(PermVer, area); err != nil {
		return nil, err
	}
	if fecha == "" {
		fecha = s.ahora().Format(formatoDia)
	}
	d, err := time.ParseInLocation(formatoDia, fecha, s.loc)
	if err != nil {
		return nil, errFecha("fecha")
	}
	rows, err := s.db.QueryContext(ctx, `SELECT codigo,inicio,nombre,dni,estado,COALESCE(asistencia,''),accesibilidad,COALESCE(para,'')
		FROM turnos WHERE servicio_id=? AND inicio >= ? AND inicio < ? ORDER BY inicio, plaza`,
		servicio, d.Format(formatoCupo), d.AddDate(0, 0, 1).Format(formatoCupo))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	ver := a.Puede(PermVerContacto, area)
	out := []TurnoDelDia{}
	for rows.Next() {
		var t TurnoDelDia
		if err := rows.Scan(&t.Codigo, &t.Inicio, &t.Nombre, &t.DNI, &t.Estado, &t.Asistencia, &t.Accesibilidad, &t.Para); err != nil {
			return nil, err
		}
		if len(t.Inicio) >= 16 {
			t.Hora = t.Inicio[11:16]
		}
		if !ver {
			t.Nombre, t.DNI = Iniciales(t.Nombre), dominio.EnmascararDNI(t.DNI)
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// ServiciosVisibles lista los servicios de turnos de las áreas del actor.
func (s *Store) ServiciosVisibles(ctx context.Context, a Actor) ([]perfil.ServicioTurno, error) {
	todos, err := s.ServiciosTurnos(ctx)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(todos, func(x perfil.ServicioTurno) bool { return !a.Puede(PermVer, x.Area) || a.SoloCuadrilla(x.Area) }), nil
}

func (s *Store) areaDeTurno(ctx context.Context, c consultor, codigo string) (string, error) {
	cod, ok := canonico(prefijoTurno, codigo)
	if !ok {
		return "", faltaTurno(codigo)
	}
	area, err := leerTexto(ctx, c, `SELECT COALESCE(s.area,'') FROM turnos t JOIN servicios_turno s ON s.id=t.servicio_id WHERE t.codigo=?`, cod)
	if errors.Is(err, sql.ErrNoRows) {
		return "", faltaTurno(codigo)
	}
	return area, err
}

// VerTurnoComo devuelve un turno para el personal con permiso de agenda en
// su área (nombre y DNI enmascarados sin permiso de contacto) y el servicio.
func (s *Store) VerTurnoComo(ctx context.Context, a Actor, codigo string) (TurnoDelDia, string, error) {
	var t TurnoDelDia
	area, err := s.areaDeTurno(ctx, s.db, codigo)
	if err != nil {
		return t, "", err
	}
	if !a.Puede(PermVer, area) || a.SoloCuadrilla(area) {
		return t, "", faltaTurno(codigo)
	}
	if err := a.exigir(PermAgenda, area); err != nil {
		return t, "", err
	}
	cod, _ := canonico(prefijoTurno, codigo)
	var servicio string
	err = s.db.QueryRowContext(ctx, `SELECT codigo,inicio,nombre,dni,estado,COALESCE(asistencia,''),accesibilidad,COALESCE(para,''),servicio_id
		FROM turnos WHERE codigo=?`, cod).Scan(&t.Codigo, &t.Inicio, &t.Nombre, &t.DNI, &t.Estado, &t.Asistencia, &t.Accesibilidad, &t.Para, &servicio)
	if err != nil {
		return t, "", err
	}
	if len(t.Inicio) >= 16 {
		t.Hora = t.Inicio[11:16]
	}
	if !a.Puede(PermVerContacto, area) {
		t.Nombre, t.DNI = Iniciales(t.Nombre), dominio.EnmascararDNI(t.DNI)
	}
	return t, servicio, nil
}

// MarcarAsistenciaComo registra si el vecino vino al turno.
func (s *Store) MarcarAsistenciaComo(ctx context.Context, a Actor, codigo, asistencia string) (perfil.Turno, error) {
	autorizar := func(ctx context.Context, c consultor) (string, error) {
		area, err := s.areaDeTurno(ctx, c, codigo)
		if err != nil {
			return "", err
		}
		return area, a.exigir(PermAgenda, area)
	}
	resumen := func(ctx context.Context, c consultor) (any, error) {
		cod, _ := canonico(prefijoTurno, codigo)
		v, err := leerTexto(ctx, c, `SELECT COALESCE(asistencia,'') FROM turnos WHERE codigo=?`, cod)
		return map[string]any{"asistencia": v}, err
	}
	cod, _ := canonico(prefijoTurno, codigo)
	ctx, err := s.operar(ctx, a, "marcar_asistencia", "turno", cod, autorizar, resumen)
	if err != nil {
		return perfil.Turno{}, err
	}
	return s.MarcarAsistencia(ctx, codigo, asistencia)
}

// BloquearFranjaComo cierra una franja de la agenda: afecta a varios
// vecinos, así que es del jefe de área.
func (s *Store) BloquearFranjaComo(ctx context.Context, a Actor, servicio, desde, hasta, motivo string, reprogramar bool) (ResultadoBloqueo, error) {
	autorizar := func(ctx context.Context, c consultor) (string, error) {
		area, err := leerTexto(ctx, c, `SELECT COALESCE(area,'') FROM servicios_turno WHERE id=?`, servicio)
		if errors.Is(err, sql.ErrNoRows) {
			return "", dominio.ErrFaltante("servicio_inexistente", "no existe ese servicio", "")
		}
		if err != nil {
			return "", err
		}
		return area, a.exigir(PermMasivo, area)
	}
	ctx, err := s.operar(ctx, a, "bloquear_agenda", "servicio", servicio, autorizar, nil)
	if err != nil {
		return ResultadoBloqueo{}, err
	}
	return s.BloquearFranja(ctx, servicio, desde, hasta, motivo, reprogramar)
}

// UnirReclamosComo une un duplicado al principal: hace falta atender las
// dos áreas.
func (s *Store) UnirReclamosComo(ctx context.Context, a Actor, principal, duplicado string) (FichaReclamo, error) {
	p, err := numeroCaso(CasoReclamo, principal)
	if err != nil {
		return FichaReclamo{}, err
	}
	d, err := numeroCaso(CasoReclamo, duplicado)
	if err != nil {
		return FichaReclamo{}, err
	}
	autorizar := func(ctx context.Context, c consultor) (string, error) {
		area, err := s.autorizarReclamo(a, d, PermGestionar)(ctx, c)
		if err != nil {
			return area, err
		}
		return s.autorizarReclamo(a, p, PermGestionar)(ctx, c)
	}
	ctx, err = s.operar(ctx, a, "unir_reclamos", CasoReclamo, d, autorizar, resumenReclamo(d))
	if err != nil {
		return FichaReclamo{}, err
	}
	area, _ := leerTexto(ctx, s.db, `SELECT COALESCE(area,'') FROM reclamos WHERE numero=?`, p)
	if _, err := s.UnirReclamos(ctx, p, d, oficinaDe(area)); err != nil {
		return FichaReclamo{}, err
	}
	return s.VerReclamo(context.WithoutCancel(ctx), a, p)
}

// HistorialPublico es lo que ve el vecino de un caso, para que el empleado
// revise antes de responder.
func HistorialPublico(m []perfil.Movimiento) string {
	var b strings.Builder
	for _, x := range m {
		fmt.Fprintf(&b, "%s · %s · %s\n", x.Fecha, x.Oficina, x.Detalle)
	}
	return b.String()
}
