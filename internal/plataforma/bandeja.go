package plataforma

import (
	"context"
	"database/sql"
	"slices"
	"strings"
	"time"

	"openmuni/internal/dominio"
)

// Bandeja de trabajo por área: reclamos y expedientes abiertos que el
// empleado puede ver, con prioridad, vencimiento (SLA de la categoría o del
// trámite), responsable, filtros, orden por urgencia y paginación.

// Prioridades de un caso, de menor a mayor.
const (
	PrioridadBaja    = "baja"
	PrioridadNormal  = "normal"
	PrioridadAlta    = "alta"
	PrioridadUrgente = "urgente"
)

var Prioridades = []string{PrioridadBaja, PrioridadNormal, PrioridadAlta, PrioridadUrgente}

// Tipos de caso en la bandeja.
const (
	CasoReclamo    = "reclamo"
	CasoExpediente = "expediente"
)

// PorVencerDias: un caso vence "pronto" si le quedan esta cantidad de días
// corridos o menos.
const PorVencerDias = 2

// Semáforo del plazo.
const (
	PlazoVencido   = "vencido"
	PlazoPorVencer = "por_vencer"
	PlazoEnTermino = "en_plazo"
	PlazoSinPlazo  = "sin_plazo"
	PlazoEsperando = "esperando_vecino" // expediente observado: el reloj es del vecino
)

const (
	porPaginaBandeja = 25
	maxPorPagina     = 200
)

// FiltroBandeja son los filtros de la bandeja. Todos opcionales.
type FiltroBandeja struct {
	Tipo        string `json:"tipo,omitempty"`        // reclamo | expediente
	Area        string `json:"area,omitempty"`        // una de las áreas visibles
	Estado      string `json:"estado,omitempty"`      // un estado del tipo
	Prioridad   string `json:"prioridad,omitempty"`   // baja | normal | alta | urgente
	Plazo       string `json:"plazo,omitempty"`       // vencido | por_vencer
	Responsable string `json:"responsable,omitempty"` // mios | sin_asignar | id numérico
	Canal       string `json:"canal,omitempty"`
	Texto       string `json:"texto,omitempty"` // número, dirección, categoría o descripción
	Cerrados    bool   `json:"cerrados,omitempty"`
	Pagina      int    `json:"pagina,omitempty"`
	PorPagina   int    `json:"por_pagina,omitempty"`
}

// ItemBandeja es una fila de la bandeja.
type ItemBandeja struct {
	Tipo          string `json:"tipo"`
	Numero        string `json:"numero"`
	Titulo        string `json:"titulo"` // categoría o trámite
	Area          string `json:"area"`
	Estado        string `json:"estado"`
	Prioridad     string `json:"prioridad"`
	Creado        string `json:"creado"`
	Vence         string `json:"vence,omitempty"`
	DiasRestantes *int   `json:"dias_restantes,omitempty"`
	Plazo         string `json:"plazo"`
	ResponsableID int64  `json:"responsable_id,omitempty"`
	Responsable   string `json:"responsable,omitempty"`
	Lugar         string `json:"lugar,omitempty"`
	Canal         string `json:"canal,omitempty"`
	Resumen       string `json:"resumen,omitempty"` // texto del vecino, recortado y enmascarado
	PasePendiente string `json:"pase_pendiente,omitempty"`
}

// PaginaBandeja es una página de la bandeja con los totales del filtro.
type PaginaBandeja struct {
	Items     []ItemBandeja `json:"items"`
	Total     int           `json:"total"`
	Vencidos  int           `json:"vencidos"`
	PorVencer int           `json:"por_vencer"`
	Pagina    int           `json:"pagina"`
	Paginas   int           `json:"paginas"`
	Hoy       string        `json:"hoy"`
	Areas     []string      `json:"areas"` // áreas que el actor ve (vacío = todas)
}

// casosSQL une reclamos y expedientes en columnas comunes. ?1 = hoy,
// ?2 = hoy + PorVencerDias (AAAA-MM-DD).
const casosSQL = `WITH casos AS (
  SELECT 'reclamo' AS tipo, r.numero, c.nombre AS titulo, COALESCE(r.area,'') AS area, r.estado, r.prioridad, r.creado,
    COALESCE(r.fecha_estimada,'') AS vence, COALESCE(r.responsable_id,0) AS resp_id, COALESCE(u.nombre,'') AS resp,
    r.direccion AS lugar, r.canal, r.descripcion AS texto, '' AS pase,
    r.estado IN ('recibido','asignado','en_curso') AS abierto, 0 AS espera
  FROM reclamos r JOIN categorias_reclamo c ON c.id=r.categoria_id LEFT JOIN usuarios u ON u.id=r.responsable_id
  WHERE r.duplicado_de IS NULL
  UNION ALL
  SELECT 'expediente', e.numero, t.nombre, COALESCE(e.area_actual,''), e.estado, e.prioridad, e.creado,
    COALESCE(e.fecha_estimada,''), COALESCE(e.responsable_id,0), COALESCE(u.nombre,''),
    '', e.canal, e.caratula,
    COALESCE((SELECT p.hacia FROM pases_expediente p WHERE p.numero=e.numero AND p.recibido IS NULL ORDER BY p.id DESC LIMIT 1),''),
    e.estado IN ('iniciado','en_revision','en_curso','observado','aprobado'), e.estado='observado'
  FROM expedientes e JOIN tramites t ON t.id=e.tramite_id LEFT JOIN usuarios u ON u.id=e.responsable_id
), con_plazo AS (
  SELECT *, CASE
    WHEN NOT abierto THEN ''
    WHEN espera THEN 'esperando_vecino'
    WHEN vence = '' THEN 'sin_plazo'
    WHEN vence < ? THEN 'vencido'
    WHEN vence <= ? THEN 'por_vencer'
    ELSE 'en_plazo' END AS plazo
  FROM casos)
`

// areasBandeja son las áreas cuyos casos ve el actor en la bandeja: las que
// tiene con permiso de ver, salvo las que solo atiende como cuadrilla (esas
// las ve en "mis órdenes").
func areasBandeja(a Actor) (todas bool, areas []string) {
	todas, areas = a.AreasCon(PermVer)
	if a.Tipo != ActorUsuario {
		return todas, areas
	}
	if todas && a.Roles[TodasLasAreas] == RolCuadrilla {
		todas = false
		for k := range a.Roles {
			if k != TodasLasAreas {
				areas = append(areas, k)
			}
		}
	}
	areas = slices.DeleteFunc(areas, a.SoloCuadrilla)
	slices.Sort(areas)
	return todas, slices.Compact(areas)
}

// condicionesBandeja arma el WHERE de la bandeja (sobre con_plazo).
func (s *Store) condicionesBandeja(ctx context.Context, a Actor, f FiltroBandeja) (string, []any, error) {
	todas, areas := areasBandeja(a)
	if !todas && len(areas) == 0 {
		return "", nil, errSinPermiso(PermVer, "")
	}
	cond, args := []string{}, []any{}
	agregar := func(c string, v ...any) { cond = append(cond, c); args = append(args, v...) }
	// Visibilidad: el área actual, o el área a la que está yendo un pase.
	vis, va := filtroAreas("area", todas, areas)
	vis2, va2 := filtroAreas("pase", todas, areas)
	agregar("("+vis+" OR (pase<>'' AND "+vis2+"))", append(va, va2...)...)

	switch f.Tipo {
	case "", CasoReclamo, CasoExpediente:
		if f.Tipo != "" {
			agregar("tipo=?", f.Tipo)
		}
	default:
		return "", nil, dominio.ErrInvalido("tipo_invalido", "tipo", "el tipo de caso no existe", "Usá reclamo o expediente.")
	}
	if f.Area != "" {
		m, err := areasValidas(ctx, s.db)
		if err != nil {
			return "", nil, err
		}
		area, ok := m[dominio.Plegar(f.Area)]
		if !ok {
			return "", nil, dominio.ErrInvalido("area_inexistente", "area", "el área no existe", "Elegí un área del listado.")
		}
		if !todas && !slices.Contains(areas, area) {
			return "", nil, errSinPermiso(PermVer, area)
		}
		agregar("(area=? OR pase=?)", area, area)
	}
	if f.Estado != "" {
		e := estadoExpediente(f.Estado)
		if !slices.Contains(estadosReclamo, e) && !slices.Contains(EstadosExpediente, e) {
			return "", nil, dominio.ErrInvalido("estado_invalido", "estado", "el estado no existe",
				"Reclamos: recibido, asignado, en_curso, resuelto, rechazado. Expedientes: iniciado, en_revision, observado, aprobado, rechazado, finalizado, archivado.")
		}
		agregar("estado IN (?,?)", e, f.Estado)
	} else if !f.Cerrados {
		agregar("abierto")
	}
	if f.Prioridad != "" {
		if !slices.Contains(Prioridades, f.Prioridad) {
			return "", nil, errPrioridad()
		}
		agregar("prioridad=?", f.Prioridad)
	}
	switch f.Plazo {
	case "":
	case PlazoVencido, PlazoPorVencer, PlazoEnTermino, PlazoSinPlazo, PlazoEsperando:
		agregar("plazo=?", f.Plazo)
	default:
		return "", nil, dominio.ErrInvalido("plazo_invalido", "plazo", "el filtro de plazo no existe",
			"Usá vencido, por_vencer, en_plazo, sin_plazo o esperando_vecino.")
	}
	switch r := f.Responsable; {
	case r == "":
	case r == "mios":
		if a.Tipo != ActorUsuario {
			return "", nil, dominio.ErrInvalido("responsable_invalido", "responsable", "una integración no tiene casos propios", "")
		}
		agregar("resp_id=?", a.ID)
	case r == "sin_asignar":
		agregar("resp_id=0")
	default:
		id, err := idOrden(r)
		if err != nil {
			return "", nil, dominio.ErrInvalido("responsable_invalido", "responsable", "el responsable no es válido",
				"Usá mios, sin_asignar o el id de la persona.")
		}
		agregar("resp_id=?", id)
	}
	if f.Canal != "" {
		c, err := dominio.ID("canal", f.Canal, "")
		if err != nil {
			return "", nil, err
		}
		agregar("canal=?", c)
	}
	if t := strings.TrimSpace(f.Texto); t != "" {
		t, err := dominio.Linea("texto", t, false, 100)
		if err != nil {
			return "", nil, err
		}
		if num, ok := canonico(prefijoReclamo, t); ok {
			agregar("numero=?", num)
		} else if num, ok := canonico(prefijoExpediente, t); ok {
			agregar("numero=?", num)
		} else {
			like := "%" + escaparLike(t) + "%"
			agregar(`(numero LIKE ? ESCAPE '\' OR titulo LIKE ? ESCAPE '\' OR lugar LIKE ? ESCAPE '\' OR texto LIKE ? ESCAPE '\')`,
				like, like, like, like)
		}
	}
	if len(cond) == 0 {
		return "1=1", nil, nil
	}
	return strings.Join(cond, " AND "), args, nil
}

func errPrioridad() error {
	return dominio.ErrInvalido("prioridad_invalida", "prioridad", "la prioridad no existe", "Usá baja, normal, alta o urgente.")
}

// ordenBandeja: primero lo vencido (lo más atrasado arriba), después lo que
// vence pronto, después por prioridad y por antigüedad.
const ordenBandeja = `ORDER BY CASE plazo WHEN 'vencido' THEN 0 WHEN 'por_vencer' THEN 1 ELSE 2 END,
  CASE prioridad WHEN 'urgente' THEN 0 WHEN 'alta' THEN 1 WHEN 'normal' THEN 2 ELSE 3 END,
  CASE WHEN vence='' THEN '9999' ELSE vence END, creado, numero`

// Bandeja devuelve una página de casos que el actor puede ver.
func (s *Store) Bandeja(ctx context.Context, a Actor, f FiltroBandeja) (PaginaBandeja, error) {
	hoy := s.ahora()
	out := PaginaBandeja{Items: []ItemBandeja{}, Hoy: hoy.Format(formatoDia)}
	where, args, err := s.condicionesBandeja(ctx, a, f)
	if err != nil {
		return out, err
	}
	if todas, areas := areasBandeja(a); !todas {
		out.Areas = areas
	}
	pargs := []any{hoy.Format(formatoDia), hoy.AddDate(0, 0, PorVencerDias).Format(formatoDia)}
	all := append(slices.Clone(pargs), args...)
	if err := s.db.QueryRowContext(ctx, casosSQL+`SELECT COUNT(*), COALESCE(SUM(plazo='vencido'),0), COALESCE(SUM(plazo='por_vencer'),0)
		FROM con_plazo WHERE `+where, all...).Scan(&out.Total, &out.Vencidos, &out.PorVencer); err != nil {
		return out, err
	}
	pag := paginar(f.Pagina, f.PorPagina, out.Total)
	out.Pagina, out.Paginas = pag.pagina, pag.paginas
	items, err := s.leerCasos(ctx, casosSQL+`SELECT tipo,numero,titulo,area,estado,prioridad,creado,vence,resp_id,resp,lugar,canal,texto,pase,plazo
		FROM con_plazo WHERE `+where+` `+ordenBandeja+` LIMIT ? OFFSET ?`, append(all, pag.limite, pag.desde)...)
	if err != nil {
		return out, err
	}
	out.Items = items
	return out, nil
}

// TodaLaBandeja devuelve todos los casos del filtro (para exportar), con un
// tope de seguridad.
func (s *Store) TodaLaBandeja(ctx context.Context, a Actor, f FiltroBandeja) ([]ItemBandeja, error) {
	if err := a.exigir(PermExportar, ""); err != nil {
		return nil, err
	}
	hoy := s.ahora()
	where, args, err := s.condicionesBandeja(ctx, a, f)
	if err != nil {
		return nil, err
	}
	all := append([]any{hoy.Format(formatoDia), hoy.AddDate(0, 0, PorVencerDias).Format(formatoDia)}, args...)
	return s.leerCasos(ctx, casosSQL+`SELECT tipo,numero,titulo,area,estado,prioridad,creado,vence,resp_id,resp,lugar,canal,texto,pase,plazo
		FROM con_plazo WHERE `+where+` `+ordenBandeja+` LIMIT 20000`, all...)
}

func (s *Store) leerCasos(ctx context.Context, q string, args ...any) ([]ItemBandeja, error) {
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	hoy, _ := time.ParseInLocation(formatoDia, s.ahora().Format(formatoDia), s.loc)
	out := []ItemBandeja{}
	for rows.Next() {
		var it ItemBandeja
		var texto string
		if err := rows.Scan(&it.Tipo, &it.Numero, &it.Titulo, &it.Area, &it.Estado, &it.Prioridad, &it.Creado, &it.Vence,
			&it.ResponsableID, &it.Responsable, &it.Lugar, &it.Canal, &texto, &it.PasePendiente, &it.Plazo); err != nil {
			return nil, err
		}
		if it.Plazo == "" {
			it.Plazo = PlazoSinPlazo
			it.Vence = ""
		}
		if v, err := time.ParseInLocation(formatoDia, it.Vence, s.loc); err == nil && it.Plazo != PlazoEsperando {
			d := int(v.Sub(hoy).Hours() / 24)
			it.DiasRestantes = &d
		}
		it.Estado = estadoExpediente(it.Estado)
		// El texto libre del vecino puede tener datos personales: en la
		// bandeja va siempre enmascarado (completo, en la ficha).
		it.Resumen = recortar(EnmascararTexto(texto), 140)
		out = append(out, it)
	}
	return out, rows.Err()
}

// ResumenArea son los números de la bandeja de un área.
type ResumenArea struct {
	Area           string `json:"area"`
	Abiertos       int    `json:"abiertos"`
	Vencidos       int    `json:"vencidos"`
	PorVencer      int    `json:"por_vencer"`
	SinResponsable int    `json:"sin_responsable"`
	Urgentes       int    `json:"urgentes"`
	MasAtrasado    string `json:"mas_atrasado,omitempty"` // número del caso vencido hace más tiempo
}

// VencidosPorArea resume, por área visible, los casos abiertos, vencidos y
// por vencer (para el jefe de área y el intendente).
func (s *Store) VencidosPorArea(ctx context.Context, a Actor) ([]ResumenArea, error) {
	hoy := s.ahora()
	where, args, err := s.condicionesBandeja(ctx, a, FiltroBandeja{})
	if err != nil {
		return nil, err
	}
	all := append([]any{hoy.Format(formatoDia), hoy.AddDate(0, 0, PorVencerDias).Format(formatoDia)}, args...)
	rows, err := s.db.QueryContext(ctx, casosSQL+`SELECT area, COUNT(*), SUM(plazo='vencido'), SUM(plazo='por_vencer'), SUM(resp_id=0),
		SUM(prioridad='urgente'),
		COALESCE((SELECT c2.numero FROM con_plazo c2 WHERE c2.area=con_plazo.area AND c2.plazo='vencido' ORDER BY c2.vence, c2.creado LIMIT 1),'')
		FROM con_plazo WHERE `+where+` GROUP BY area ORDER BY SUM(plazo='vencido') DESC, area`, all...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ResumenArea{}
	for rows.Next() {
		var r ResumenArea
		if err := rows.Scan(&r.Area, &r.Abiertos, &r.Vencidos, &r.PorVencer, &r.SinResponsable, &r.Urgentes, &r.MasAtrasado); err != nil {
			return nil, err
		}
		if r.Area == "" {
			r.Area = "Sin área"
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// ---- Utilidades de listados ----

type pagina struct {
	pagina, paginas, limite, desde int
}

// paginar normaliza página y tamaño (página 1 por defecto, hasta 200 por
// página) y calcula el desplazamiento. Una página pasada del final queda en
// la última.
func paginar(p, porPagina, total int) pagina {
	if porPagina <= 0 {
		porPagina = porPaginaBandeja
	}
	porPagina = min(porPagina, maxPorPagina)
	paginas := max(1, (total+porPagina-1)/porPagina)
	p = min(max(p, 1), paginas)
	return pagina{pagina: p, paginas: paginas, limite: porPagina, desde: (p - 1) * porPagina}
}

// rango interpreta desde y hasta (AAAA-MM-DD, hasta inclusive) en la zona
// del organismo. Devuelve tiempos cero para los extremos vacíos y el
// comienzo del día siguiente a hasta.
func (s *Store) rango(desde, hasta string, maxDias int) (time.Time, time.Time, error) {
	var d0, d1 time.Time
	var err error
	if desde != "" {
		if d0, err = time.ParseInLocation(formatoDia, desde, s.loc); err != nil {
			return d0, d1, errFecha("desde")
		}
	}
	if hasta != "" {
		if d1, err = time.ParseInLocation(formatoDia, hasta, s.loc); err != nil {
			return d0, d1, errFecha("hasta")
		}
		d1 = d1.AddDate(0, 0, 1)
	}
	if !d0.IsZero() && !d1.IsZero() {
		if !d0.Before(d1) {
			return d0, d1, dominio.ErrInvalido("rango_invalido", "hasta", "la fecha hasta es anterior a desde", "Revisá las fechas.")
		}
		if maxDias > 0 && d1.Sub(d0) > time.Duration(maxDias)*24*time.Hour {
			return d0, d1, dominio.ErrInvalido("rango_invalido", "hasta", "el rango de fechas es demasiado largo", "Pedí un período más corto.")
		}
	}
	return d0, d1, nil
}

// leerNullString evita repetir sql.NullString en lecturas simples.
func leerTexto(ctx context.Context, c consultor, q string, args ...any) (string, error) {
	var v sql.NullString
	err := c.QueryRowContext(ctx, q, args...).Scan(&v)
	return v.String, err
}
