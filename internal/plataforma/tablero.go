package plataforma

import (
	"context"
	"database/sql"
	"encoding/csv"
	"fmt"
	"io"
	"math"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"openmuni/internal/dominio"
)

// Tablero de gestión: tiempos de resolución (mediana y p90), cumplimiento
// del plazo, vencidos, satisfacción, reclamos por barrio y ausentismo en
// turnos, por área y categoría, para el período pedido y las áreas que el
// actor puede ver. Las exportaciones salen en CSV para planilla de cálculo
// en español (BOM UTF-8 y punto y coma).

// PeriodoTablero por defecto: los últimos 90 días.
const diasTableroDefecto = 90

// Indicador de reclamos para un área o una categoría.
type Indicador struct {
	Area           string   `json:"area"`
	Categoria      string   `json:"categoria,omitempty"`
	Ingresados     int      `json:"ingresados"`
	Resueltos      int      `json:"resueltos"`
	Rechazados     int      `json:"rechazados"`
	MedianaDias    *float64 `json:"mediana_dias,omitempty"`
	P90Dias        *float64 `json:"p90_dias,omitempty"`
	ConPlazo       int      `json:"con_plazo"`              // resueltos que tenían plazo
	EnPlazo        int      `json:"en_plazo"`               // de esos, resueltos a tiempo
	PctEnPlazo     *float64 `json:"pct_en_plazo,omitempty"` // EnPlazo / ConPlazo
	Abiertos       int      `json:"abiertos"`               // hoy
	Vencidos       int      `json:"vencidos"`               // hoy
	Calificaciones int      `json:"calificaciones"`         // cuántos calificaron
	Satisfaccion   *float64 `json:"satisfaccion,omitempty"` // promedio 1 a 5
	duraciones     []float64
	sumaCalif      int
}

// Barrio cuenta los reclamos del período por barrio (o zona de recolección).
type Barrio struct {
	Barrio   string `json:"barrio"`
	Total    int    `json:"total"`
	Abiertos int    `json:"abiertos"`
	Vencidos int    `json:"vencidos"`
}

// CeldaCalor es un cuadrado de unos 500 m con la cantidad de reclamos del
// período que tienen coordenadas (para pintar un mapa de calor).
type CeldaCalor struct {
	Lat      float64 `json:"lat"`
	Lon      float64 `json:"lon"`
	Cantidad int     `json:"cantidad"`
}

// AusentismoServicio resume la asistencia a los turnos pasados del período.
type AusentismoServicio struct {
	ServicioID    string   `json:"servicio_id"`
	Servicio      string   `json:"servicio"`
	Area          string   `json:"area"`
	Turnos        int      `json:"turnos"`
	Presentes     int      `json:"presentes"` // presente o atendido
	Ausentes      int      `json:"ausentes"`
	SinMarcar     int      `json:"sin_marcar"`
	Cancelados    int      `json:"cancelados"`
	PctAusentismo *float64 `json:"pct_ausentismo,omitempty"` // ausentes / marcados
}

// ExpedientesArea resume los expedientes abiertos de un área.
type ExpedientesArea struct {
	Area       string `json:"area"`
	Abiertos   int    `json:"abiertos"`
	Vencidos   int    `json:"vencidos"`
	Observados int    `json:"observados"`
	Iniciados  int    `json:"iniciados_periodo"`
}

// TableroGestion es el tablero completo.
type TableroGestion struct {
	Desde           string               `json:"desde"`
	Hasta           string               `json:"hasta"`
	Areas           []string             `json:"areas,omitempty"` // vacío = todas
	Total           Indicador            `json:"total"`
	PorArea         []Indicador          `json:"por_area"`
	PorCategoria    []Indicador          `json:"por_categoria"`
	PorBarrio       []Barrio             `json:"por_barrio"`
	Calor           []CeldaCalor         `json:"mapa_de_calor"`
	Expedientes     []ExpedientesArea    `json:"expedientes"`
	Turnos          []AusentismoServicio `json:"turnos"`
	OrdenesAbiertas int                  `json:"ordenes_abiertas"`
}

// ArmarTableroGestion calcula el tablero para el actor. desde y hasta (AAAA-MM-DD,
// inclusive) son opcionales: por defecto, los últimos 90 días.
func (s *Store) ArmarTableroGestion(ctx context.Context, a Actor, desde, hasta string) (TableroGestion, error) {
	var t TableroGestion
	if err := a.exigir(PermTablero, ""); err != nil {
		return t, err
	}
	d0, d1, err := s.rango(desde, hasta, 3*366)
	if err != nil {
		return t, err
	}
	hoy := s.ahora()
	if d1.IsZero() {
		d1, _ = time.ParseInLocation(formatoDia, hoy.AddDate(0, 0, 1).Format(formatoDia), s.loc)
	}
	if d0.IsZero() {
		d0 = d1.AddDate(0, 0, -diasTableroDefecto)
	}
	t.Desde, t.Hasta = d0.Format(formatoDia), d1.AddDate(0, 0, -1).Format(formatoDia)
	todas, areas := a.AreasCon(PermTablero)
	if !todas {
		t.Areas = areas
	}
	vis, va := filtroAreas("r.area", todas, areas)
	ini, fin := d0.Format(time.RFC3339), d1.Format(time.RFC3339)
	hoyDia := hoy.Format(formatoDia)

	porArea := map[string]*Indicador{}
	porCat := map[[2]string]*Indicador{}
	t.Total.Area = "Total"
	ind := func(area, cat string) []*Indicador {
		pa := porArea[area]
		if pa == nil {
			pa = &Indicador{Area: area}
			porArea[area] = pa
		}
		k := [2]string{area, cat}
		pc := porCat[k]
		if pc == nil {
			pc = &Indicador{Area: area, Categoria: cat}
			porCat[k] = pc
		}
		return []*Indicador{&t.Total, pa, pc}
	}
	zonas, err := s.zonasRecoleccion(ctx)
	if err != nil {
		return t, err
	}
	barrios := map[string]*Barrio{}
	celdas := map[[2]int]int{}

	// Reclamos que ingresaron en el período, o que se cerraron en él, o
	// que siguen abiertos (para vencidos de hoy).
	rows, err := s.db.QueryContext(ctx, `SELECT COALESCE(r.area,''), c.nombre, r.estado, r.creado, COALESCE(r.cerrado_en,''),
		COALESCE(r.fecha_estimada,''), r.calificacion, r.direccion, r.lat, r.lon
		FROM reclamos r JOIN categorias_reclamo c ON c.id=r.categoria_id
		WHERE r.duplicado_de IS NULL AND `+vis+` AND ((r.creado >= ? AND r.creado < ?) OR (r.cerrado_en >= ? AND r.cerrado_en < ?)
		  OR r.estado IN ('recibido','asignado','en_curso'))`, append(va, ini, fin, ini, fin)...)
	if err != nil {
		return t, err
	}
	defer rows.Close()
	for rows.Next() {
		var area, cat, estado, creado, cerrado, vence, dir string
		var calif sql.NullInt64
		var lat, lon sql.NullFloat64
		if err := rows.Scan(&area, &cat, &estado, &creado, &cerrado, &vence, &calif, &dir, &lat, &lon); err != nil {
			return t, err
		}
		area = siVacio(area, "Sin área")
		ingresado := creado >= ini && creado < fin
		cerradoEnPeriodo := cerrado != "" && cerrado >= ini && cerrado < fin
		abiertoHoy := abierto(estado)
		vencido := abiertoHoy && vence != "" && vence < hoyDia
		for _, x := range ind(area, cat) {
			if ingresado {
				x.Ingresados++
			}
			if abiertoHoy {
				x.Abiertos++
			}
			if vencido {
				x.Vencidos++
			}
			if cerradoEnPeriodo && estado == ReclamoRechazado {
				x.Rechazados++
			}
			if cerradoEnPeriodo && estado == ReclamoResuelto {
				x.Resueltos++
				if dur, ok := diasResolucion(creado, cerrado); ok {
					x.duraciones = append(x.duraciones, dur)
				}
				if vence != "" {
					x.ConPlazo++
					if cerrado[:10] <= vence {
						x.EnPlazo++
					}
				}
				if calif.Valid {
					x.Calificaciones++
					x.sumaCalif += int(calif.Int64)
				}
			}
		}
		if ingresado || abiertoHoy {
			nombre := barrioDe(zonas, dir)
			b := barrios[nombre]
			if b == nil {
				b = &Barrio{Barrio: nombre}
				barrios[nombre] = b
			}
			if ingresado {
				b.Total++
			}
			if abiertoHoy {
				b.Abiertos++
			}
			if vencido {
				b.Vencidos++
			}
			if ingresado && lat.Valid && lon.Valid {
				celdas[[2]int{int(math.Floor(lat.Float64 / tamCelda)), int(math.Floor(lon.Float64 / tamCelda))}]++
			}
		}
	}
	if err := rows.Err(); err != nil {
		return t, err
	}
	cerrarIndicador(&t.Total)
	t.PorArea, t.PorCategoria = []Indicador{}, []Indicador{}
	for _, x := range porArea {
		cerrarIndicador(x)
		t.PorArea = append(t.PorArea, *x)
	}
	for _, x := range porCat {
		cerrarIndicador(x)
		t.PorCategoria = append(t.PorCategoria, *x)
	}
	slices.SortFunc(t.PorArea, func(a, b Indicador) int { return strings.Compare(a.Area, b.Area) })
	slices.SortFunc(t.PorCategoria, func(a, b Indicador) int {
		return strings.Compare(a.Area+"\x00"+a.Categoria, b.Area+"\x00"+b.Categoria)
	})
	t.PorBarrio = []Barrio{}
	for _, b := range barrios {
		t.PorBarrio = append(t.PorBarrio, *b)
	}
	sort.Slice(t.PorBarrio, func(i, j int) bool {
		a, b := t.PorBarrio[i], t.PorBarrio[j]
		if a.Total != b.Total {
			return a.Total > b.Total
		}
		return a.Barrio < b.Barrio
	})
	t.Calor = []CeldaCalor{}
	for k, n := range celdas {
		t.Calor = append(t.Calor, CeldaCalor{Lat: redondear((float64(k[0])+0.5)*tamCelda, 4), Lon: redondear((float64(k[1])+0.5)*tamCelda, 4), Cantidad: n})
	}
	slices.SortFunc(t.Calor, func(a, b CeldaCalor) int {
		if a.Cantidad != b.Cantidad {
			return b.Cantidad - a.Cantidad
		}
		return strings.Compare(fmt.Sprint(a.Lat, a.Lon), fmt.Sprint(b.Lat, b.Lon))
	})
	if t.Expedientes, err = s.tableroExpedientes(ctx, todas, areas, ini, fin, hoyDia); err != nil {
		return t, err
	}
	if t.Turnos, err = s.tableroTurnos(ctx, todas, areas, d0, d1); err != nil {
		return t, err
	}
	vo, vao := filtroAreas("r.area", todas, areas)
	err = s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM ordenes_trabajo o JOIN reclamos r ON r.numero=o.reclamo WHERE o.estado=? AND `+vo,
		append([]any{OrdenAbierta}, vao...)...).Scan(&t.OrdenesAbiertas)
	return t, err
}

// tamCelda en grados (≈ 550 m de latitud).
const tamCelda = 0.005

func redondear(v float64, dec int) float64 {
	p := math.Pow(10, float64(dec))
	return math.Round(v*p) / p
}

func diasResolucion(desde, hasta string) (float64, bool) {
	a, err1 := time.Parse(time.RFC3339, desde)
	b, err2 := time.Parse(time.RFC3339, hasta)
	if err1 != nil || err2 != nil || b.Before(a) {
		return 0, false
	}
	return b.Sub(a).Hours() / 24, true
}

// percentil por el método del rango más cercano sobre datos ordenados.
func percentil(ordenados []float64, p float64) float64 {
	if len(ordenados) == 0 {
		return 0
	}
	i := int(math.Ceil(p/100*float64(len(ordenados)))) - 1
	return ordenados[min(max(i, 0), len(ordenados)-1)]
}

// mediana: el promedio de los dos del medio si la cantidad es par.
func mediana(ordenados []float64) float64 {
	n := len(ordenados)
	if n == 0 {
		return 0
	}
	if n%2 == 1 {
		return ordenados[n/2]
	}
	return (ordenados[n/2-1] + ordenados[n/2]) / 2
}

func ptr(v float64) *float64 { return &v }

func cerrarIndicador(x *Indicador) {
	if len(x.duraciones) > 0 {
		slices.Sort(x.duraciones)
		x.MedianaDias = ptr(redondear(mediana(x.duraciones), 1))
		x.P90Dias = ptr(redondear(percentil(x.duraciones, 90), 1))
	}
	if x.ConPlazo > 0 {
		x.PctEnPlazo = ptr(redondear(100*float64(x.EnPlazo)/float64(x.ConPlazo), 1))
	}
	if x.Calificaciones > 0 {
		x.Satisfaccion = ptr(redondear(float64(x.sumaCalif)/float64(x.Calificaciones), 2))
	}
	x.duraciones = nil
}

// barrioDe ubica una dirección en un barrio mencionado en ella o en la zona
// de recolección de su calle; si no, "Sin identificar".
func barrioDe(zs []zonaRecoleccion, direccion string) string {
	p := dominio.Plegar(direccion)
	for _, z := range zs {
		for _, b := range z.barrios {
			pb := dominio.Plegar(b)
			if len(pb) >= 4 && strings.Contains(" "+p+" ", " "+pb+" ") {
				return b
			}
		}
	}
	if z, ok := zonaDe(zs, direccion, ""); ok {
		if len(z.barrios) == 1 {
			return z.barrios[0]
		}
		return z.nombre
	}
	return "Sin identificar"
}

func (s *Store) tableroExpedientes(ctx context.Context, todas bool, areas []string, ini, fin, hoy string) ([]ExpedientesArea, error) {
	vis, va := filtroAreas("e.area_actual", todas, areas)
	rows, err := s.db.QueryContext(ctx, `SELECT COALESCE(e.area_actual,''),
		SUM(e.estado IN ('iniciado','en_revision','en_curso','observado','aprobado')),
		SUM(e.estado IN ('iniciado','en_revision','en_curso','aprobado') AND COALESCE(e.fecha_estimada,'')<>'' AND e.fecha_estimada < ?),
		SUM(e.estado='observado'),
		SUM(e.creado >= ? AND e.creado < ?)
		FROM expedientes e WHERE `+vis+` GROUP BY COALESCE(e.area_actual,'') ORDER BY 1`, append([]any{hoy, ini, fin}, va...)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ExpedientesArea{}
	for rows.Next() {
		var x ExpedientesArea
		if err := rows.Scan(&x.Area, &x.Abiertos, &x.Vencidos, &x.Observados, &x.Iniciados); err != nil {
			return nil, err
		}
		x.Area = siVacio(x.Area, "Sin área")
		if x.Abiertos+x.Iniciados > 0 {
			out = append(out, x)
		}
	}
	return out, rows.Err()
}

func (s *Store) tableroTurnos(ctx context.Context, todas bool, areas []string, d0, d1 time.Time) ([]AusentismoServicio, error) {
	vis, va := filtroAreas("s.area", todas, areas)
	limite := d1
	if ahora := s.ahora(); ahora.Before(limite) {
		limite = ahora
	}
	rows, err := s.db.QueryContext(ctx, `SELECT s.id, s.nombre, COALESCE(s.area,''),
		SUM(t.estado='reservado'),
		SUM(t.estado='reservado' AND t.asistencia IN ('presente','atendido')),
		SUM(t.estado='reservado' AND t.asistencia='ausente'),
		SUM(t.estado='reservado' AND t.asistencia IS NULL),
		SUM(t.estado='cancelado')
		FROM turnos t JOIN servicios_turno s ON s.id=t.servicio_id
		WHERE t.inicio >= ? AND t.inicio < ? AND `+vis+` GROUP BY s.id ORDER BY s.nombre`,
		append([]any{d0.Format(formatoCupo), limite.Format(formatoCupo)}, va...)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []AusentismoServicio{}
	for rows.Next() {
		var x AusentismoServicio
		if err := rows.Scan(&x.ServicioID, &x.Servicio, &x.Area, &x.Turnos, &x.Presentes, &x.Ausentes, &x.SinMarcar, &x.Cancelados); err != nil {
			return nil, err
		}
		if m := x.Presentes + x.Ausentes; m > 0 {
			x.PctAusentismo = ptr(redondear(100*float64(x.Ausentes)/float64(m), 1))
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

// ---- CSV para planillas en español ----

const bomUTF8 = "\uFEFF"

// EscribirCSV escribe una tabla con BOM UTF-8, punto y coma como separador y
// fin de línea CRLF, que Excel y LibreOffice abren bien con configuración
// regional en español. Neutraliza celdas que empiezan como fórmula.
func EscribirCSV(w io.Writer, encabezado []string, filas [][]string) error {
	if _, err := io.WriteString(w, bomUTF8); err != nil {
		return err
	}
	cw := csv.NewWriter(w)
	cw.Comma, cw.UseCRLF = ';', true
	if err := cw.Write(encabezado); err != nil {
		return err
	}
	for _, f := range filas {
		fila := make([]string, len(f))
		for i, v := range f {
			fila[i] = textoCSV(v)
		}
		if err := cw.Write(fila); err != nil {
			return err
		}
	}
	cw.Flush()
	return cw.Error()
}

// numeroCSV escribe un decimal con coma, como lo espera una planilla en
// español.
func numeroCSV(v *float64) string {
	if v == nil {
		return ""
	}
	return strings.Replace(strconv.FormatFloat(*v, 'f', -1, 64), ".", ",", 1)
}

// CSVBandeja exporta la bandeja.
func CSVBandeja(w io.Writer, l []ItemBandeja) error {
	filas := make([][]string, 0, len(l))
	for _, x := range l {
		dias := ""
		if x.DiasRestantes != nil {
			dias = strconv.Itoa(*x.DiasRestantes)
		}
		filas = append(filas, []string{x.Tipo, x.Numero, x.Titulo, x.Area, x.Estado, x.Prioridad, x.Creado, x.Vence, dias, x.Plazo,
			x.Responsable, x.Lugar, x.Canal})
	}
	return EscribirCSV(w, []string{"tipo", "numero", "titulo", "area", "estado", "prioridad", "creado", "vence", "dias_restantes",
		"plazo", "responsable", "lugar", "canal"}, filas)
}

// CSVTablero exporta los indicadores por área y categoría.
func CSVTablero(w io.Writer, t TableroGestion) error {
	var filas [][]string
	agregar := func(x Indicador) {
		filas = append(filas, []string{t.Desde, t.Hasta, x.Area, x.Categoria, strconv.Itoa(x.Ingresados), strconv.Itoa(x.Resueltos),
			strconv.Itoa(x.Rechazados), numeroCSV(x.MedianaDias), numeroCSV(x.P90Dias), numeroCSV(x.PctEnPlazo), strconv.Itoa(x.Abiertos),
			strconv.Itoa(x.Vencidos), numeroCSV(x.Satisfaccion), strconv.Itoa(x.Calificaciones)})
	}
	agregar(t.Total)
	for _, x := range t.PorArea {
		agregar(x)
	}
	for _, x := range t.PorCategoria {
		agregar(x)
	}
	return EscribirCSV(w, []string{"desde", "hasta", "area", "categoria", "ingresados", "resueltos", "rechazados", "mediana_dias",
		"p90_dias", "pct_en_plazo", "abiertos_hoy", "vencidos_hoy", "satisfaccion", "calificaciones"}, filas)
}

// CSVAgenda exporta la agenda del día.
func CSVAgenda(w io.Writer, servicio, fecha string, l []TurnoDelDia) error {
	filas := make([][]string, 0, len(l))
	for _, t := range l {
		filas = append(filas, []string{servicio, fecha, t.Hora, t.Codigo, t.Nombre, t.DNI, t.Estado, t.Asistencia, t.Accesibilidad})
	}
	return EscribirCSV(w, []string{"servicio", "fecha", "hora", "codigo", "nombre", "dni", "estado", "asistencia", "accesibilidad"}, filas)
}
