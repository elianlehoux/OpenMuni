package plataforma

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"openmuni/internal/dominio"
	"openmuni/internal/perfil"
)

// Información útil sin identidad (perfil 0.3, informacion y avisos):
// oficinas, teléfonos de emergencia y guardias, farmacias de turno,
// recolección por dirección o barrio (con feriados) y avisos vigentes.

var (
	_ perfil.ConInformacion = (*Store)(nil)
	_ perfil.ConAvisos      = (*Store)(nil)
)

// ---- Semilla ----

// SemillaServicios es la parte de la semilla de los servicios al vecino.
// Va embebida en Semilla, así un archivo viejo sin estas claves sigue
// cargando.
type SemillaServicios struct {
	Oficinas  []OficinaSemilla  `json:"oficinas,omitempty"`
	Telefonos []TelefonoSemilla `json:"telefonos_utiles,omitempty"`
	Farmacias []FarmaciaSemilla `json:"farmacias,omitempty"`
	Zonas     []ZonaSemilla     `json:"zonas_recoleccion,omitempty"`
	Avisos    []perfil.Aviso    `json:"avisos,omitempty"`
	Mascotas  []ReporteSemilla  `json:"mascotas_perdidas,omitempty"`
}

// OficinaSemilla agrega palabras clave para donde_hago.
type OficinaSemilla struct {
	perfil.Oficina
	Palabras []string `json:"palabras,omitempty"`
	Lat      *float64 `json:"lat,omitempty"`
	Lon      *float64 `json:"lon,omitempty"`
}

// TelefonoSemilla es un teléfono útil.
type TelefonoSemilla struct {
	ID string `json:"id"`
	perfil.TelefonoUtil
	Area string `json:"area,omitempty"`
}

// FarmaciaSemilla con sus turnos.
type FarmaciaSemilla struct {
	ID        string          `json:"id"`
	Nombre    string          `json:"nombre"`
	Direccion string          `json:"direccion"`
	Localidad string          `json:"localidad,omitempty"`
	Telefono  string          `json:"telefono,omitempty"`
	Turnos    []TurnoFarmacia `json:"turnos,omitempty"`
}

// TurnoFarmacia: de Fecha a las Desde hasta el día siguiente a las Hasta.
type TurnoFarmacia struct {
	Fecha string `json:"fecha"`
	Desde string `json:"desde,omitempty"`
	Hasta string `json:"hasta,omitempty"`
}

// TramoCalle de una zona de recolección: una calle entre dos alturas.
type TramoCalle struct {
	Calle string `json:"calle"`
	Desde int    `json:"desde"`
	Hasta int    `json:"hasta"`
}

// ZonaSemilla de recolección.
type ZonaSemilla struct {
	ID        string                      `json:"id"`
	Nombre    string                      `json:"nombre"`
	Localidad string                      `json:"localidad,omitempty"`
	Barrios   []string                    `json:"barrios,omitempty"`
	Calles    []TramoCalle                `json:"calles,omitempty"`
	Horarios  []perfil.HorarioRecoleccion `json:"horarios"`
}

// ReporteSemilla es una mascota perdida o encontrada de ejemplo.
type ReporteSemilla struct {
	perfil.NuevoReporteMascota
	Tipo   string `json:"tipo"`
	Numero string `json:"numero"`
}

// Comportamientos de la recolección en un feriado.
var enFeriadoValidos = []string{"no_pasa", "pasa", "dia_siguiente"}

// TiposAviso que se cargan desde gestión.
var TiposAviso = []string{"corte", "obra", "evento", "alerta", "recoleccion", "transito", "otro"}

func (sem SemillaServicios) validar() error {
	for _, o := range sem.Oficinas {
		if _, err := dominio.ID("oficina.id", o.ID, ""); err != nil || o.Nombre == "" {
			return fmt.Errorf("semilla: oficina %q inválida", o.ID)
		}
	}
	for _, t := range sem.Telefonos {
		if _, err := dominio.ID("telefono.id", t.ID, ""); err != nil || t.Servicio == "" || t.Telefono == "" {
			return fmt.Errorf("semilla: teléfono útil %q inválido", t.ID)
		}
	}
	for _, f := range sem.Farmacias {
		if _, err := dominio.ID("farmacia.id", f.ID, ""); err != nil || f.Nombre == "" || f.Direccion == "" {
			return fmt.Errorf("semilla: farmacia %q inválida", f.ID)
		}
		for _, t := range f.Turnos {
			if _, err := time.Parse(time.DateOnly, t.Fecha); err != nil {
				return fmt.Errorf("semilla: turno de la farmacia %q con fecha inválida %q", f.ID, t.Fecha)
			}
			if (t.Desde != "" && minutos(t.Desde) < 0) || (t.Hasta != "" && minutos(t.Hasta) < 0) {
				return fmt.Errorf("semilla: turno de la farmacia %q con hora inválida", f.ID)
			}
		}
	}
	for _, z := range sem.Zonas {
		if _, err := dominio.ID("zona.id", z.ID, ""); err != nil || z.Nombre == "" || len(z.Horarios) == 0 {
			return fmt.Errorf("semilla: zona de recolección %q inválida", z.ID)
		}
		for _, h := range z.Horarios {
			if h.Tipo == "" || len(h.Dias) == 0 || minutos(h.Desde) < 0 || minutos(h.Hasta) <= minutos(h.Desde) {
				return fmt.Errorf("semilla: horario de recolección %q/%q inválido", z.ID, h.Tipo)
			}
			for _, d := range h.Dias {
				if _, ok := dominio.DiaSemana(d); !ok {
					return fmt.Errorf("semilla: día %q inválido en la zona %q", d, z.ID)
				}
			}
			if h.EnFeriado != "" && !slices.Contains(enFeriadoValidos, h.EnFeriado) {
				return fmt.Errorf("semilla: en_feriado %q inválido en la zona %q", h.EnFeriado, z.ID)
			}
		}
	}
	for _, a := range sem.Avisos {
		if _, err := normalizarAviso(a); err != nil {
			return fmt.Errorf("semilla: aviso %q: %v", a.ID, err)
		}
	}
	for _, m := range sem.Mascotas {
		if _, err := dominio.ID("mascota.numero", m.Numero, ""); err != nil || !strings.HasPrefix(m.Numero, prefijoReporte+"-") {
			return fmt.Errorf("semilla: reporte de mascota con número %q inválido (tiene que empezar con %s-)", m.Numero, prefijoReporte)
		}
		if m.Tipo != perfil.ReportePerdida && m.Tipo != perfil.ReporteEncontrada {
			return fmt.Errorf("semilla: reporte de mascota con tipo %q", m.Tipo)
		}
		if _, err := m.NuevoReporteMascota.Normalizar(); err != nil {
			return fmt.Errorf("semilla: reporte de mascota: %v", err)
		}
	}
	return nil
}

// cargarServicios inserta, dentro de la transacción de Cargar, lo que falta
// de los servicios al vecino y completa los datos nuevos de categorías,
// trámites y servicios de turnos solo si todavía no se cargaron (así no pisa
// lo que corrigió un empleado).
func (s *Store) cargarServicios(ctx context.Context, tx *sql.Tx, sem Semilla) error {
	ex := func(q string, args ...any) error {
		_, err := tx.ExecContext(ctx, q, args...)
		return err
	}
	for _, c := range sem.Categorias {
		var deriva any
		if c.DerivaA != nil {
			b, _ := json.Marshal(c.DerivaA)
			deriva = string(b)
		}
		var plazo any
		if c.PlazoDiasHabiles > 0 {
			plazo = c.PlazoDiasHabiles
		}
		if err := ex(`UPDATE categorias_reclamo SET plazo_dias=COALESCE(plazo_dias,?), deriva_a=COALESCE(deriva_a,?) WHERE id=?`, plazo, deriva, c.ID); err != nil {
			return err
		}
	}
	for _, t := range sem.Tramites {
		if t.PlazoDias > 0 {
			if err := ex(`UPDATE tramites SET plazo_dias=COALESCE(plazo_dias,?) WHERE id=?`, t.PlazoDias, t.ID); err != nil {
				return err
			}
		}
	}
	for _, v := range sem.Servicios {
		ql, _ := json.Marshal(nn(v.QueLlevar))
		para := v.Para
		if len(para) == 0 {
			para = []string{perfil.ParaPersona}
		}
		pj, _ := json.Marshal(para)
		if err := ex(`UPDATE servicios_turno SET que_llevar=CASE WHEN que_llevar='[]' THEN ? ELSE que_llevar END,
			cancelar_hasta_horas=CASE WHEN cancelar_hasta_horas=0 THEN ? ELSE cancelar_hasta_horas END,
			accesibilidad=CASE WHEN accesibilidad='' THEN ? ELSE accesibilidad END,
			para=CASE WHEN para='["persona"]' THEN ? ELSE para END,
			castracion=MAX(castracion, ?) WHERE id=?`,
			string(ql), v.CancelarHastaHoras, v.Accesibilidad, string(pj), v.Castracion, v.ID); err != nil {
			return err
		}
	}
	for _, o := range sem.Oficinas {
		tr, _ := json.Marshal(nn(o.Tramites))
		if err := ex(`INSERT INTO oficinas(id,nombre,area,direccion,localidad,horario,telefono,email,tramites,palabras,accesibilidad,lat,lon)
			VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT(id) DO NOTHING`, o.ID, o.Nombre, o.Area, o.Direccion, o.Localidad, o.Horario,
			o.Telefono, o.Email, string(tr), strings.Join(o.Palabras, " "), o.Accesibilidad, o.Lat, o.Lon); err != nil {
			return err
		}
	}
	for i, t := range sem.Telefonos {
		if err := ex(`INSERT INTO telefonos_utiles(id,servicio,telefono,detalle,emergencia,area,orden) VALUES(?,?,?,?,?,?,?) ON CONFLICT(id) DO NOTHING`,
			t.ID, t.Servicio, t.Telefono, t.Detalle, t.Emergencia, t.Area, i); err != nil {
			return err
		}
	}
	for _, f := range sem.Farmacias {
		if err := ex(`INSERT INTO farmacias(id,nombre,direccion,localidad,telefono) VALUES(?,?,?,?,?) ON CONFLICT(id) DO NOTHING`,
			f.ID, f.Nombre, f.Direccion, f.Localidad, f.Telefono); err != nil {
			return err
		}
		for _, t := range f.Turnos {
			if err := ex(`INSERT INTO farmacias_turno(farmacia_id,fecha,desde,hasta) VALUES(?,?,?,?) ON CONFLICT DO NOTHING`,
				f.ID, t.Fecha, siVacio(t.Desde, "08:00"), siVacio(t.Hasta, "08:00")); err != nil {
				return err
			}
		}
	}
	for _, z := range sem.Zonas {
		b, _ := json.Marshal(nn(z.Barrios))
		c, _ := json.Marshal(nn(z.Calles))
		if err := ex(`INSERT INTO zonas_recoleccion(id,nombre,localidad,barrios,calles) VALUES(?,?,?,?,?) ON CONFLICT(id) DO NOTHING`,
			z.ID, z.Nombre, z.Localidad, string(b), string(c)); err != nil {
			return err
		}
		for _, h := range z.Horarios {
			d, _ := json.Marshal(h.Dias)
			if err := ex(`INSERT INTO horarios_recoleccion(zona_id,tipo,dias,desde,hasta,en_feriado) VALUES(?,?,?,?,?,?) ON CONFLICT DO NOTHING`,
				z.ID, h.Tipo, string(d), h.Desde, h.Hasta, siVacio(h.EnFeriado, "no_pasa")); err != nil {
				return err
			}
		}
	}
	ahora := s.marcaTiempo()
	for _, a := range sem.Avisos {
		a, _ = normalizarAviso(a)
		if err := ex(`INSERT INTO avisos(id,tipo,titulo,detalle,zona,desde,hasta,fuente,creado,actualizado) VALUES(?,?,?,?,?,?,?,?,?,?)
			ON CONFLICT(id) DO NOTHING`, a.ID, a.Tipo, a.Titulo, a.Detalle, a.Zona, a.Desde, a.Hasta, a.Fuente, ahora, ahora); err != nil {
			return err
		}
	}
	return s.cargarReportesSemilla(ctx, tx, sem.Mascotas)
}

// ---- Oficinas y teléfonos ----

func (s *Store) oficinas(ctx context.Context) ([]perfil.Oficina, []dominio.Documento, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id,nombre,area,direccion,localidad,horario,telefono,email,tramites,palabras,accesibilidad FROM oficinas ORDER BY nombre`)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	var ofs []perfil.Oficina
	var docs []dominio.Documento
	for rows.Next() {
		var o perfil.Oficina
		var tr, pal string
		if err := rows.Scan(&o.ID, &o.Nombre, &o.Area, &o.Direccion, &o.Localidad, &o.Horario, &o.Telefono, &o.Email, &tr, &pal, &o.Accesibilidad); err != nil {
			return nil, nil, err
		}
		_ = json.Unmarshal([]byte(tr), &o.Tramites)
		ofs = append(ofs, o)
		docs = append(docs, dominio.Documento{Nombre: o.Nombre, Area: o.Area, Descripcion: o.Direccion, Palabras: strings.Fields(pal)})
	}
	return ofs, docs, rows.Err()
}

// DondeHago busca la oficina donde se hace algo: por parecido con la
// consulta y por los trámites que atiende cada oficina.
func (s *Store) DondeHago(ctx context.Context, consulta string) (perfil.DondeSeHace, error) {
	out := perfil.DondeSeHace{Consulta: consulta, Oficinas: []perfil.Oficina{}}
	ofs, docs, err := s.oficinas(ctx)
	if err != nil {
		return out, err
	}
	trs, err := s.BuscarTramites(ctx, consulta)
	if err != nil {
		return out, err
	}
	if dominio.ConsultaGeneral(consulta) {
		trs = nil
	}
	if len(trs) > 3 {
		trs = trs[:3]
	}
	out.Tramites = trs
	elegida := map[string]bool{}
	agregar := func(o perfil.Oficina) {
		if !elegida[o.ID] && len(out.Oficinas) < 3 {
			elegida[o.ID] = true
			out.Oficinas = append(out.Oficinas, o)
		}
	}
	// Primero, la oficina que atiende el trámite más parecido.
	for _, t := range trs {
		for _, o := range ofs {
			if slices.Contains(o.Tramites, t.ID) {
				agregar(o)
			}
		}
	}
	if !dominio.ConsultaGeneral(consulta) {
		for _, r := range dominio.Puntuar(consulta, docs) {
			agregar(ofs[r.Indice])
		}
	}
	// Después, la oficina del área del trámite.
	for _, t := range trs {
		for _, o := range ofs {
			if t.Area != "" && dominio.Plegar(o.Area) == dominio.Plegar(t.Area) {
				agregar(o)
			}
		}
	}
	switch {
	case len(out.Oficinas) == 0:
		out.QueHacer = "No hay una oficina que coincida. Preguntale al vecino qué necesita con otras palabras o usá contacto_de_area sin área para ver las áreas."
	case len(out.Tramites) > 0:
		out.QueHacer = "Decile al vecino la dirección, el horario y la accesibilidad de la primera oficina. Si el trámite es online, ofrecé hacerlo con ver_tramite."
	default:
		out.QueHacer = "Decile al vecino la dirección y el horario de la primera oficina."
	}
	return out, nil
}

// ContactoDeArea devuelve oficinas y teléfonos de un área; sin área,
// emergencias, guardias y la lista de áreas.
func (s *Store) ContactoDeArea(ctx context.Context, area string) (perfil.ContactoArea, error) {
	out := perfil.ContactoArea{Area: area, Oficinas: []perfil.Oficina{}, Telefonos: []perfil.TelefonoUtil{}}
	ofs, docs, err := s.oficinas(ctx)
	if err != nil {
		return out, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT servicio,telefono,detalle,emergencia,area FROM telefonos_utiles ORDER BY emergencia DESC, orden, servicio`)
	if err != nil {
		return out, err
	}
	type tel struct {
		perfil.TelefonoUtil
		area string
	}
	var tels []tel
	for rows.Next() {
		var t tel
		if err := rows.Scan(&t.Servicio, &t.Telefono, &t.Detalle, &t.Emergencia, &t.area); err != nil {
			rows.Close()
			return out, err
		}
		tels = append(tels, t)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return out, err
	}
	var emerg []string
	for _, t := range tels {
		if t.Emergencia {
			emerg = append(emerg, t.Servicio+" "+t.Telefono)
		}
	}
	if len(emerg) > 0 {
		out.Emergencias = "Ante una emergencia: " + strings.Join(emerg, ", ") + "."
	}
	areas := map[string]bool{}
	for _, o := range ofs {
		if o.Area != "" && !areas[o.Area] {
			areas[o.Area] = true
			out.Areas = append(out.Areas, o.Area)
		}
	}
	slices.Sort(out.Areas)
	if area == "" {
		for _, t := range tels {
			if t.Emergencia || t.area == "" {
				out.Telefonos = append(out.Telefonos, t.TelefonoUtil)
			}
		}
		out.QueHacer = "Si es una emergencia, dale al vecino el teléfono primero. Para un área puntual, volvé a llamar con area."
		return out, nil
	}
	q := dominio.Plegar(area)
	coincide := func(a string) bool {
		p := dominio.Plegar(a)
		return p != "" && (p == q || strings.Contains(p, q) || strings.Contains(q, p) || dominio.Coinciden(p, q))
	}
	for _, o := range ofs {
		if coincide(o.Area) || coincide(o.Nombre) {
			out.Oficinas = append(out.Oficinas, o)
		}
	}
	if len(out.Oficinas) == 0 && !dominio.ConsultaGeneral(area) {
		for _, r := range dominio.Puntuar(area, docs) {
			out.Oficinas = append(out.Oficinas, ofs[r.Indice])
			if len(out.Oficinas) == 3 {
				break
			}
		}
	}
	for _, t := range tels {
		if coincide(t.area) || coincide(t.Servicio) {
			out.Telefonos = append(out.Telefonos, t.TelefonoUtil)
		}
	}
	if len(out.Oficinas) == 0 && len(out.Telefonos) == 0 {
		out.QueHacer = "No hay un área con ese nombre. Leele al vecino la lista de áreas y preguntale cuál busca."
	} else {
		out.QueHacer = "Dale al vecino la dirección, el horario y el teléfono. No inventes otros datos de contacto."
		out.Areas = nil
	}
	return out, nil
}

// ---- Farmacias ----

// FarmaciasDeTurno de una fecha. Sin fecha: las que están de turno ahora
// (antes de la hora de cambio todavía sigue el turno de ayer).
func (s *Store) FarmaciasDeTurno(ctx context.Context, fecha, localidad string) ([]perfil.FarmaciaTurno, error) {
	ahora := s.ahora()
	var fechas []string
	if fecha == "" {
		fechas = []string{ahora.AddDate(0, 0, -1).Format(formatoDia), ahora.Format(formatoDia)}
	} else {
		fechas = []string{fecha}
	}
	rows, err := s.db.QueryContext(ctx, `SELECT f.nombre,f.direccion,f.localidad,f.telefono,t.fecha,t.desde,t.hasta
		FROM farmacias_turno t JOIN farmacias f ON f.id=t.farmacia_id WHERE t.fecha IN (?,?) ORDER BY t.fecha, f.nombre`,
		fechas[0], fechas[len(fechas)-1])
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	loc := dominio.Plegar(localidad)
	out := []perfil.FarmaciaTurno{}
	for rows.Next() {
		var f perfil.FarmaciaTurno
		var desde, hasta string
		if err := rows.Scan(&f.Nombre, &f.Direccion, &f.Localidad, &f.Telefono, &f.Fecha, &desde, &hasta); err != nil {
			return nil, err
		}
		if loc != "" && f.Localidad != "" && !dominio.Coinciden(dominio.Plegar(f.Localidad), loc) && !strings.Contains(dominio.Plegar(f.Localidad), loc) {
			continue
		}
		dia, err := time.ParseInLocation(formatoDia, f.Fecha, s.loc)
		if err != nil {
			continue
		}
		ini := dia.Add(time.Duration(minutos(desde)) * time.Minute)
		fin := dia.AddDate(0, 0, 1).Add(time.Duration(minutos(hasta)) * time.Minute)
		if fecha == "" && (ahora.Before(ini) || !ahora.Before(fin)) {
			continue
		}
		f.Horario = "desde el " + dominio.FechaEnPalabras(ini) + " hasta el " + dominio.FechaEnPalabras(fin)
		out = append(out, f)
	}
	return out, rows.Err()
}

// ---- Recolección ----

type zonaRecoleccion struct {
	id, nombre, localidad string
	barrios               []string
	calles                []TramoCalle
	horarios              []perfil.HorarioRecoleccion
}

func (s *Store) zonasRecoleccion(ctx context.Context) ([]zonaRecoleccion, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id,nombre,localidad,barrios,calles FROM zonas_recoleccion ORDER BY id`)
	if err != nil {
		return nil, err
	}
	var zs []zonaRecoleccion
	for rows.Next() {
		var z zonaRecoleccion
		var b, c string
		if err := rows.Scan(&z.id, &z.nombre, &z.localidad, &b, &c); err != nil {
			rows.Close()
			return nil, err
		}
		_ = json.Unmarshal([]byte(b), &z.barrios)
		_ = json.Unmarshal([]byte(c), &z.calles)
		zs = append(zs, z)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i := range zs {
		hr, err := s.db.QueryContext(ctx, `SELECT tipo,dias,desde,hasta,en_feriado FROM horarios_recoleccion WHERE zona_id=? ORDER BY tipo`, zs[i].id)
		if err != nil {
			return nil, err
		}
		for hr.Next() {
			var h perfil.HorarioRecoleccion
			var d string
			if err := hr.Scan(&h.Tipo, &d, &h.Desde, &h.Hasta, &h.EnFeriado); err != nil {
				hr.Close()
				return nil, err
			}
			_ = json.Unmarshal([]byte(d), &h.Dias)
			zs[i].horarios = append(zs[i].horarios, h)
		}
		hr.Close()
		if err := hr.Err(); err != nil {
			return nil, err
		}
	}
	return zs, nil
}

// separarDireccion divide "San Martín 250" en calle y altura.
func separarDireccion(d string) (string, int) {
	campos := strings.Fields(dominio.Plegar(d))
	for i := len(campos) - 1; i >= 0; i-- {
		if n, err := strconv.Atoi(campos[i]); err == nil {
			return plegarDireccion(strings.Join(campos[:i], " ")), n
		}
	}
	return plegarDireccion(d), -1
}

// zonaDe encuentra la zona de una dirección (calle y altura) o de un barrio.
func zonaDe(zs []zonaRecoleccion, direccion, barrio string) (zonaRecoleccion, bool) {
	if direccion != "" {
		calle, altura := separarDireccion(direccion)
		var candidatas []zonaRecoleccion
		for _, z := range zs {
			for _, t := range z.calles {
				if plegarDireccion(t.Calle) != calle {
					continue
				}
				if altura < 0 || (altura >= t.Desde && altura <= t.Hasta) {
					candidatas = append(candidatas, z)
					break
				}
			}
		}
		if len(candidatas) == 1 {
			return candidatas[0], true
		}
	}
	for _, q := range []string{barrio, direccion} {
		p := dominio.Plegar(q)
		if p == "" {
			continue
		}
		for _, z := range zs {
			for _, b := range z.barrios {
				pb := dominio.Plegar(b)
				if mismoBarrio(pb, p) || (len(pb) >= 4 && strings.Contains(" "+p+" ", " "+pb+" ")) {
					return z, true
				}
			}
		}
	}
	return zonaRecoleccion{}, false
}

// mismoBarrio compara dos nombres de barrio ya plegados. Ignora las palabras
// genéricas del principio ("barrio", "b", "bo") y tolera variantes palabra
// por palabra ("paraiso" y "paraisos"), pero exige que todas las palabras
// coincidan: "Barrio Inventado" no es "Barrio Universitario".
func mismoBarrio(a, b string) bool {
	pa, pb := palabrasBarrio(a), palabrasBarrio(b)
	if len(pa) == 0 || len(pa) != len(pb) {
		return false
	}
	for i := range pa {
		if !dominio.Coinciden(pa[i], pb[i]) {
			return false
		}
	}
	return true
}

func palabrasBarrio(s string) []string {
	ps := strings.Fields(s)
	for len(ps) > 1 && (ps[0] == "barrio" || ps[0] == "b" || ps[0] == "bo") {
		ps = ps[1:]
	}
	return ps
}

// pasada concreta de recolección.
type pasada struct {
	dia         time.Time
	tipo        string
	desde       string
	hasta       string
	nota        string
	suspendida  bool
	feriado     string
	diaOriginal time.Time
}

// pasadasZona arma las pasadas de los días [desde, desde+dias), con los
// cambios por feriado. Las suspendidas vuelven con suspendida = true.
func pasadasZona(z zonaRecoleccion, desde time.Time, dias int, fer map[string]string) []pasada {
	var out []pasada
	for i := 0; i < dias; i++ {
		d := time.Date(desde.Year(), desde.Month(), desde.Day()+i, 0, 0, 0, 0, desde.Location())
		for _, h := range z.horarios {
			toca := false
			for _, n := range h.Dias {
				if w, ok := dominio.DiaSemana(n); ok && w == d.Weekday() {
					toca = true
				}
			}
			if !toca {
				continue
			}
			p := pasada{dia: d, tipo: h.Tipo, desde: h.Desde, hasta: h.Hasta, diaOriginal: d}
			if nombre, f := fer[d.Format(formatoDia)]; f {
				p.feriado = nombre
				switch h.EnFeriado {
				case "pasa":
					p.nota = "es feriado (" + nombre + ") pero la recolección pasa igual"
				case "dia_siguiente":
					p.dia = d.AddDate(0, 0, 1)
					p.nota = "se corrió un día por el feriado del " + dominio.DiaEnPalabras(d) + " (" + nombre + ")"
				default:
					p.suspendida = true
					p.nota = "no pasa por el feriado (" + nombre + ")"
				}
			}
			out = append(out, p)
		}
	}
	slices.SortStableFunc(out, func(a, b pasada) int {
		if c := a.dia.Compare(b.dia); c != 0 {
			return c
		}
		return minutos(a.desde) - minutos(b.desde)
	})
	return out
}

// Recoleccion dice qué pasa por una dirección o barrio, las pasadas de los
// próximos 7 días y los avisos de la zona.
func (s *Store) Recoleccion(ctx context.Context, direccion, barrio string) (perfil.Recoleccion, error) {
	zs, err := s.zonasRecoleccion(ctx)
	if err != nil {
		return perfil.Recoleccion{}, err
	}
	z, ok := zonaDe(zs, direccion, barrio)
	if !ok {
		var barrios []string
		for _, z := range zs {
			barrios = append(barrios, z.barrios...)
		}
		e := dominio.ErrFaltante("zona_no_encontrada", "no se encontró la zona de recolección de esa dirección o barrio",
			"Preguntale al vecino el barrio. Los barrios con recolección cargada son: "+strings.Join(barrios, ", ")+".")
		e.Campo = "direccion"
		return perfil.Recoleccion{}, e
	}
	out := perfil.Recoleccion{Zona: z.nombre, Localidad: z.localidad, Barrios: z.barrios, Horarios: z.horarios,
		Proximas: []perfil.PasadaRecoleccion{}, Calendario: "/ical/recoleccion?zona=" + url.QueryEscape(z.id)}
	ahora := s.ahora()
	hoy := time.Date(ahora.Year(), ahora.Month(), ahora.Day(), 0, 0, 0, 0, s.loc)
	fer, err := feriados(ctx, s.db, hoy.Format(formatoDia), hoy.AddDate(0, 0, 8).Format(formatoDia))
	if err != nil {
		return out, err
	}
	for _, p := range pasadasZona(z, hoy, 7, fer) {
		if p.suspendida {
			out.Avisos = append(out.Avisos, perfil.Aviso{ID: "feriado-" + p.diaOriginal.Format(formatoDia) + "-" + p.tipo, Tipo: "recoleccion",
				Titulo:  fmt.Sprintf("El %s no pasa la recolección de %s", dominio.DiaEnPalabras(p.diaOriginal), p.tipo),
				Detalle: "Por el feriado (" + p.feriado + "). Sacá los residuos el día de la próxima pasada.",
				Zona:    z.nombre, Desde: p.diaOriginal.Format(formatoDia), Hasta: p.diaOriginal.Format(formatoDia), Fuente: s.muni.Nombre})
			continue
		}
		fin := p.dia.Add(time.Duration(minutos(p.hasta)) * time.Minute)
		if !fin.After(ahora) {
			continue
		}
		out.Proximas = append(out.Proximas, perfil.PasadaRecoleccion{Fecha: p.dia.Format(formatoDia), Texto: dominio.DiaEnPalabras(p.dia),
			Tipo: p.tipo, Desde: p.desde, Hasta: p.hasta, Nota: p.nota})
	}
	avisos, err := s.AvisosVigentes(ctx)
	if err != nil {
		return out, err
	}
	vistos := map[string]bool{}
	for _, clave := range append([]string{z.nombre, z.localidad}, z.barrios...) {
		if clave == "" {
			continue
		}
		for _, a := range perfil.FiltrarAvisos(avisos, clave, "") {
			if (a.Zona != "" || a.Tipo == "recoleccion") && !vistos[a.ID] {
				vistos[a.ID] = true
				out.Avisos = append(out.Avisos, a)
			}
		}
	}
	return out, nil
}

// ICalRecoleccion arma el calendario iCalendar (RFC 5545) de una zona,
// buscada por id o por barrio, con las pasadas de las próximas 8 semanas.
func (s *Store) ICalRecoleccion(ctx context.Context, zonaID, barrio string) ([]byte, error) {
	zs, err := s.zonasRecoleccion(ctx)
	if err != nil {
		return nil, err
	}
	var z zonaRecoleccion
	ok := false
	for _, x := range zs {
		if zonaID != "" && x.id == zonaID {
			z, ok = x, true
		}
	}
	if !ok && barrio != "" {
		z, ok = zonaDe(zs, "", barrio)
	}
	if !ok {
		return nil, dominio.ErrFaltante("zona_no_encontrada", "no se encontró la zona de recolección",
			"Pasá ?barrio= con el barrio o ?zona= con el id de la zona.")
	}
	ahora := s.ahora()
	hoy := time.Date(ahora.Year(), ahora.Month(), ahora.Day(), 0, 0, 0, 0, s.loc)
	const dias = 56
	fer, err := feriados(ctx, s.db, hoy.Format(formatoDia), hoy.AddDate(0, 0, dias+1).Format(formatoDia))
	if err != nil {
		return nil, err
	}
	var b strings.Builder
	linea := func(l string) { b.WriteString(plegarICal(l)) }
	linea("BEGIN:VCALENDAR")
	linea("VERSION:2.0")
	linea("PRODID:-//OpenMuni//Recoleccion//ES")
	linea("CALSCALE:GREGORIAN")
	linea("METHOD:PUBLISH")
	linea("X-WR-CALNAME:" + escaparICal("Recolección "+z.nombre+" - "+s.muni.Nombre))
	linea("X-WR-TIMEZONE:" + s.loc.String())
	sello := ahora.UTC().Format("20060102T150405Z")
	dominioUID := siVacio(s.muni.ID, "openmuni")
	for _, p := range pasadasZona(z, hoy, dias, fer) {
		if p.suspendida {
			continue
		}
		ini := p.dia.Add(time.Duration(minutos(p.desde)) * time.Minute)
		fin := p.dia.Add(time.Duration(minutos(p.hasta)) * time.Minute)
		linea("BEGIN:VEVENT")
		linea("UID:" + z.id + "-" + strings.ReplaceAll(dominio.Plegar(p.tipo), " ", "-") + "-" + p.diaOriginal.Format("20060102") + "@" + dominioUID)
		linea("DTSTAMP:" + sello)
		linea("DTSTART:" + ini.UTC().Format("20060102T150405Z"))
		linea("DTEND:" + fin.UTC().Format("20060102T150405Z"))
		linea("SUMMARY:" + escaparICal("Recolección de "+p.tipo))
		desc := "Zona " + z.nombre + ". Sacá los residuos antes de las " + p.desde + "."
		if p.nota != "" {
			desc += " Ojo: " + p.nota + "."
		}
		linea("DESCRIPTION:" + escaparICal(desc))
		linea("TRANSP:TRANSPARENT")
		linea("END:VEVENT")
	}
	linea("END:VCALENDAR")
	return []byte(b.String()), nil
}

// escaparICal escapa un texto según RFC 5545 (3.3.11).
func escaparICal(s string) string {
	return strings.NewReplacer(`\`, `\\`, ";", `\;`, ",", `\,`, "\r\n", `\n`, "\n", `\n`).Replace(s)
}

// plegarICal corta una línea en tramos de 75 octetos como mucho, sin partir
// caracteres UTF-8, y termina con CRLF.
func plegarICal(l string) string {
	var b strings.Builder
	n := 0
	for _, r := range l {
		w := len(string(r))
		if n+w > 75 {
			b.WriteString("\r\n ")
			n = 1
		}
		b.WriteRune(r)
		n += w
	}
	b.WriteString("\r\n")
	return b.String()
}

// ---- Avisos ----

// formatoAviso es como se guardan desde y hasta.
const formatoAviso = "2006-01-02T15:04"

// normalizarAviso valida un aviso y lleva desde y hasta a AAAA-MM-DDTHH:MM
// (una fecha sola vale desde las 00:00 o hasta las 23:59).
func normalizarAviso(a perfil.Aviso) (perfil.Aviso, error) {
	var err error
	if a.ID != "" {
		if a.ID, err = dominio.ID("id", a.ID, ""); err != nil {
			return a, err
		}
	}
	if a.Tipo, err = dominio.NormalizarOpcion("tipo", a.Tipo, TiposAviso); err != nil {
		return a, err
	}
	if a.Tipo == "" {
		return a, dominio.ErrInvalido("dato_faltante", "tipo", "falta el tipo de aviso", "Elegí uno de: "+strings.Join(TiposAviso, ", ")+".")
	}
	if a.Titulo, err = dominio.Linea("titulo", a.Titulo, true, dominio.MaxNombre); err != nil {
		return a, err
	}
	if a.Detalle, err = dominio.Parrafo("detalle", a.Detalle, false, dominio.MaxDescripcion); err != nil {
		return a, err
	}
	if a.Zona, err = dominio.Linea("zona", a.Zona, false, dominio.MaxDireccion); err != nil {
		return a, err
	}
	if a.Fuente, err = dominio.Linea("fuente", a.Fuente, false, dominio.MaxNombre); err != nil {
		return a, err
	}
	fecha := func(campo, v, hora string) (string, error) {
		v = strings.TrimSpace(v)
		if t, err := time.Parse(formatoAviso, v); err == nil {
			return t.Format(formatoAviso), nil
		}
		if t, err := time.Parse(time.RFC3339, v); err == nil {
			return t.Format(formatoAviso), nil
		}
		f, err := dominio.NormalizarFecha(campo, v)
		if err != nil || f == "" {
			return "", dominio.ErrInvalido("fecha_invalida", campo, campo+" tiene que ser AAAA-MM-DD o AAAA-MM-DDTHH:MM",
				"Indicá desde y hasta cuándo vale el aviso, por ejemplo 2026-12-15 o 2026-12-15T08:00.")
		}
		return f + "T" + hora, nil
	}
	if a.Desde, err = fecha("desde", a.Desde, "00:00"); err != nil {
		return a, err
	}
	if a.Hasta, err = fecha("hasta", a.Hasta, "23:59"); err != nil {
		return a, err
	}
	if a.Hasta < a.Desde {
		return a, dominio.ErrInvalido("rango_invertido", "hasta", "el aviso termina antes de empezar", "Revisá desde y hasta.")
	}
	return a, nil
}

func leerAvisos(ctx context.Context, c consultor, q string, args ...any) ([]perfil.Aviso, error) {
	rows, err := c.QueryContext(ctx, `SELECT id,tipo,titulo,detalle,zona,desde,hasta,fuente FROM avisos `+q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []perfil.Aviso{}
	for rows.Next() {
		var a perfil.Aviso
		if err := rows.Scan(&a.ID, &a.Tipo, &a.Titulo, &a.Detalle, &a.Zona, &a.Desde, &a.Hasta, &a.Fuente); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// AvisosVigentes devuelve los avisos que valen ahora.
func (s *Store) AvisosVigentes(ctx context.Context) ([]perfil.Aviso, error) {
	ahora := s.ahora().Format(formatoAviso)
	return leerAvisos(ctx, s.db, `WHERE desde <= ? AND hasta >= ? ORDER BY desde, id`, ahora, ahora)
}

// ListarAvisos (gestión) lista los avisos; con vencidos = false, solo los
// vigentes y los que todavía no empezaron.
func (s *Store) ListarAvisos(ctx context.Context, vencidos bool) ([]perfil.Aviso, error) {
	if vencidos {
		return leerAvisos(ctx, s.db, `ORDER BY desde DESC, id`)
	}
	return leerAvisos(ctx, s.db, `WHERE hasta >= ? ORDER BY desde, id`, s.ahora().Format(formatoAviso))
}

func faltaAviso(id string) error {
	return dominio.ErrFaltante("aviso_inexistente", fmt.Sprintf("no existe el aviso %q", id), "Revisá el id en el listado de avisos.")
}

// GuardarAviso (gestión) crea un aviso (sin id) o reemplaza uno existente.
func (s *Store) GuardarAviso(ctx context.Context, a perfil.Aviso) (perfil.Aviso, error) {
	a, err := normalizarAviso(a)
	if err != nil {
		return a, err
	}
	if a.Fuente == "" {
		a.Fuente = s.muni.Nombre
	}
	err = s.escribir(ctx, func(tx *sql.Tx) error {
		ahora := s.marcaTiempo()
		if a.ID == "" {
			id, err := numeroLibre(ctx, tx, "AVI", "avisos", "id")
			if err != nil {
				return err
			}
			a.ID = id
			_, err = tx.ExecContext(ctx, `INSERT INTO avisos(id,tipo,titulo,detalle,zona,desde,hasta,fuente,creado,actualizado) VALUES(?,?,?,?,?,?,?,?,?,?)`,
				a.ID, a.Tipo, a.Titulo, a.Detalle, a.Zona, a.Desde, a.Hasta, a.Fuente, ahora, ahora)
			return err
		}
		res, err := tx.ExecContext(ctx, `UPDATE avisos SET tipo=?,titulo=?,detalle=?,zona=?,desde=?,hasta=?,fuente=?,actualizado=? WHERE id=?`,
			a.Tipo, a.Titulo, a.Detalle, a.Zona, a.Desde, a.Hasta, a.Fuente, ahora, a.ID)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return faltaAviso(a.ID)
		}
		return nil
	})
	return a, err
}

// BorrarAviso (gestión) quita un aviso.
func (s *Store) BorrarAviso(ctx context.Context, id string) error {
	id, err := dominio.ID("id", id, "")
	if err != nil {
		return err
	}
	return s.escribir(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `DELETE FROM avisos WHERE id=?`, id)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return faltaAviso(id)
		}
		return nil
	})
}
