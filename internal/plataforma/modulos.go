package plataforma

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"sync"
	"time"

	"openmuni/internal/dominio"
	"openmuni/internal/perfil"
)

// Módulos de la pasada 2 en la plataforma: rentas (tasas, boletas, pagos y
// libre deuda), juzgado de faltas y habilitaciones comerciales. Cada uno se
// enciende si la semilla trae su sección (tabla config_modulos); si no, el
// servidor MCP no publica sus herramientas.

var (
	_ perfil.ConModulos        = (*Store)(nil)
	_ perfil.ConRentas         = (*Store)(nil)
	_ perfil.ConLibreDeuda     = (*Store)(nil)
	_ perfil.ConFaltas         = (*Store)(nil)
	_ perfil.ConHabilitaciones = (*Store)(nil)
)

// Claves de config_modulos.
const (
	modRentas         = "rentas"
	modFaltas         = "faltas"
	modHabilitaciones = "habilitaciones"
)

// estadoModulos es la configuración en memoria de los módulos: la pasarela
// de pago, la URL pública (para armar links) y la clave de los certificados.
// El valor cero sirve: pasarela simulada, links relativos y clave guardada en
// la base.
type estadoModulos struct {
	mu         sync.Mutex
	pasarela   PasarelaPago
	urlPublica string
	claveCert  []byte
}

// FijarPasarela cambia la pasarela de pago (por defecto, una simulada local).
func (s *Store) FijarPasarela(p PasarelaPago) {
	s.mod.mu.Lock()
	defer s.mod.mu.Unlock()
	s.mod.pasarela = p
}

// Pasarela devuelve la pasarela de pago en uso.
func (s *Store) Pasarela() PasarelaPago {
	s.mod.mu.Lock()
	defer s.mod.mu.Unlock()
	if s.mod.pasarela == nil {
		s.mod.pasarela = NuevaPasarelaSimulada(s.mod.urlPublica, s.ahora)
	}
	return s.mod.pasarela
}

// FijarURLPublica es la dirección con la que el vecino llega a la plataforma
// (por ejemplo https://tramites.municipio.gob.ar), para los links de pago y
// de verificación de certificados. Vacía: links relativos.
func (s *Store) FijarURLPublica(u string) {
	s.mod.mu.Lock()
	defer s.mod.mu.Unlock()
	s.mod.urlPublica = strings.TrimRight(strings.TrimSpace(u), "/")
	if ps, ok := s.mod.pasarela.(*PasarelaSimulada); ok {
		ps.fijarBase(s.mod.urlPublica)
	}
}

func (s *Store) urlPublica() string {
	s.mod.mu.Lock()
	defer s.mod.mu.Unlock()
	return s.mod.urlPublica
}

// FijarClaveCertificados fija la clave HMAC que firma los códigos de
// verificación de los certificados (al menos 32 bytes). Sin ella, la
// plataforma genera una al azar y la guarda en la base.
func (s *Store) FijarClaveCertificados(k []byte) error {
	if len(k) < 32 {
		return errors.New("la clave de certificados tiene que tener al menos 32 bytes")
	}
	s.mod.mu.Lock()
	defer s.mod.mu.Unlock()
	s.mod.claveCert = append([]byte(nil), k...)
	return nil
}

func (s *Store) claveCertificados(ctx context.Context) ([]byte, error) {
	s.mod.mu.Lock()
	k := s.mod.claveCert
	s.mod.mu.Unlock()
	if k != nil {
		return k, nil
	}
	nueva := make([]byte, 32)
	if _, err := rand.Read(nueva); err != nil {
		return nil, err
	}
	err := s.escribir(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO secretos(nombre,valor) VALUES('certificados',?) ON CONFLICT(nombre) DO NOTHING`, nueva); err != nil {
			return err
		}
		return tx.QueryRowContext(ctx, `SELECT valor FROM secretos WHERE nombre='certificados'`).Scan(&k)
	})
	if err != nil {
		return nil, err
	}
	s.mod.mu.Lock()
	defer s.mod.mu.Unlock()
	if s.mod.claveCert == nil {
		s.mod.claveCert = k
	}
	return s.mod.claveCert, nil
}

// ModuloActivo dice si el organismo ofrece un módulo (perfil.ConModulos).
// Las capacidades que esta función no conoce se consideran activas: las
// decide la interfaz que implemente el Store.
func (s *Store) ModuloActivo(capacidad string) bool {
	var clave string
	switch capacidad {
	case perfil.CapRentas, perfil.CapLibreDeuda:
		clave = modRentas
	case perfil.CapFaltas:
		clave = modFaltas
	case perfil.CapHabilitaciones:
		clave = modHabilitaciones
	default:
		return true
	}
	var n int
	if err := s.db.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM config_modulos WHERE modulo=?`, clave).Scan(&n); err != nil {
		return false
	}
	return n > 0
}

// configModulo lee la configuración JSON de un módulo; si el módulo no está
// cargado devuelve un error NoSoportado.
func configModulo[T any](ctx context.Context, c consultor, modulo string) (T, error) {
	var v T
	var b string
	err := c.QueryRowContext(ctx, `SELECT valor FROM config_modulos WHERE modulo=?`, modulo).Scan(&b)
	if errors.Is(err, sql.ErrNoRows) {
		return v, perfil.ErrNoSoportado
	}
	if err != nil {
		return v, err
	}
	return v, json.Unmarshal([]byte(b), &v)
}

// ---- Fechas y días hábiles ----

func (s *Store) hoy() string { return s.ahora().Format(time.DateOnly) }

func sumarDias(fecha string, n int) string {
	t, err := time.Parse(time.DateOnly, fecha)
	if err != nil {
		return fecha
	}
	return t.AddDate(0, 0, n).Format(time.DateOnly)
}

// diasEntre cuenta los días de a a b (positivo si b es posterior).
func diasEntre(a, b string) int {
	ta, err1 := time.Parse(time.DateOnly, a)
	tb, err2 := time.Parse(time.DateOnly, b)
	if err1 != nil || err2 != nil {
		return 0
	}
	return int(math.Round(tb.Sub(ta).Hours() / 24))
}

func fechaValida(f string) bool {
	_, err := time.Parse(time.DateOnly, f)
	return err == nil
}

// calendario sabe qué días son hábiles: ni sábado, ni domingo, ni feriado o
// asueto cargado.
type calendario map[string]bool

func cargarCalendario(ctx context.Context, c consultor) (calendario, error) {
	rows, err := c.QueryContext(ctx, `SELECT fecha FROM feriados`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	cal := calendario{}
	for rows.Next() {
		var f string
		if err := rows.Scan(&f); err != nil {
			return nil, err
		}
		cal[f] = true
	}
	return cal, rows.Err()
}

// habil devuelve la fecha si es hábil o el primer día hábil siguiente: un
// vencimiento que cae en día inhábil pasa al hábil siguiente.
func (cal calendario) habil(fecha string) string {
	t, err := time.Parse(time.DateOnly, fecha)
	if err != nil {
		return fecha
	}
	for range 30 {
		f := t.Format(time.DateOnly)
		if t.Weekday() != time.Saturday && t.Weekday() != time.Sunday && !cal[f] {
			return f
		}
		t = t.AddDate(0, 0, 1)
	}
	return t.Format(time.DateOnly)
}

// ---- Montos ----

// centavos pasa un monto en pesos (como viene en la semilla) a centavos.
func centavos(pesos float64) int64 { return int64(math.Round(pesos * 100)) }

// porcentaje aplica una fracción a un monto, redondeando al centavo.
func porcentaje(monto int64, fraccion float64) int64 {
	return int64(math.Round(float64(monto) * fraccion))
}

func imp(c int64) perfil.Importe { return perfil.NuevoImporte(c) }

// textoCSV neutraliza una celda que una planilla podría tomar como fórmula.
func textoCSV(v string) string {
	if v != "" && strings.ContainsRune("=+-@\t\r", rune(v[0])) {
		return "'" + v
	}
	return v
}

// ---- Semilla de los módulos ----

// SemillaRentas es la sección "rentas" de la semilla.
type SemillaRentas struct {
	Config  ConfigRentas    `json:"config"`
	Tasas   []TasaSemilla   `json:"tasas"`
	Objetos []ObjetoSemilla `json:"objetos"`
	Planes  []PlanSemilla   `json:"planes_pago"`
}

// ConfigRentas configura el módulo de rentas.
type ConfigRentas struct {
	// Ente es el código de 4 dígitos del organismo en el código de pago
	// electrónico.
	Ente string `json:"ente"`
	// DondePagar explica dónde se paga con la boleta.
	DondePagar string `json:"donde_pagar"`
	// DondeAdherir explica dónde y cómo se adhiere a un plan de pago y dónde
	// se atiende la deuda en apremio.
	DondeAdherir string `json:"donde_adherir"`
	// DiasValidezBoleta es cuántos días vale una boleta (por defecto 3).
	DiasValidezBoleta int `json:"dias_validez_boleta,omitempty"`
}

// TasaSemilla es una tasa con su calendario de vencimientos.
type TasaSemilla struct {
	ID     string `json:"id"`
	Nombre string `json:"nombre"`
	// Objeto es inmueble, comercio o automotor.
	Objeto string `json:"objeto"`
	// InteresDiario es el interés resarcitorio por día después del segundo
	// vencimiento, como fracción (0.001 = 0,1 % diario).
	InteresDiario float64 `json:"interes_diario"`
	// RecargoSegundo es el recargo por pagar entre el primer y el segundo
	// vencimiento, como fracción (0.05 = 5 %).
	RecargoSegundo float64          `json:"recargo_segundo_vencimiento"`
	Norma          string           `json:"norma,omitempty"`
	Periodos       []PeriodoSemilla `json:"periodos"`
}

// PeriodoSemilla es una cuota del calendario de una tasa.
type PeriodoSemilla struct {
	Periodo string `json:"periodo"` // AAAA-MM
	Vence1  string `json:"vence1"`
	Vence2  string `json:"vence2,omitempty"`
}

// ObjetoSemilla es un inmueble, comercio o vehículo con sus cuentas.
type ObjetoSemilla struct {
	Tipo        string          `json:"tipo"`
	Clave       string          `json:"clave"`
	Descripcion string          `json:"descripcion"`
	Titular     string          `json:"titular"`
	DNI         string          `json:"dni,omitempty"`
	CUIT        string          `json:"cuit,omitempty"`
	Cuentas     []CuentaSemilla `json:"tasas"`
}

// CuentaSemilla es la situación de un objeto en una tasa: el monto de la
// cuota y qué períodos están pagados, en plan, en apremio o exentos (los
// demás quedan pendientes).
type CuentaSemilla struct {
	Tasa         string   `json:"tasa"`
	Monto        float64  `json:"monto"` // pesos por cuota
	PagadasHasta string   `json:"pagadas_hasta,omitempty"`
	Pagadas      []string `json:"pagadas,omitempty"`
	EnPlan       []string `json:"en_plan,omitempty"`
	EnApremio    []string `json:"en_apremio,omitempty"`
	Exentas      []string `json:"exentas,omitempty"`
}

// PlanSemilla es un régimen de plan de pagos.
type PlanSemilla struct {
	ID             string   `json:"id"`
	Nombre         string   `json:"nombre"`
	Cuotas         []int    `json:"cuotas"`
	InteresMensual float64  `json:"interes_mensual"`
	Anticipo       float64  `json:"anticipo"`
	CuotaMinima    float64  `json:"cuota_minima"` // pesos
	Requisitos     []string `json:"requisitos,omitempty"`
}

// SemillaFaltas es la sección "faltas" de la semilla.
type SemillaFaltas struct {
	Config       ConfigFaltas        `json:"config"`
	Infracciones []InfraccionSemilla `json:"infracciones"`
	Actas        []ActaSemilla       `json:"actas"`
}

// ConfigFaltas configura el juzgado de faltas.
type ConfigFaltas struct {
	// Donde es la dirección y horario del juzgado.
	Donde string `json:"donde"`
	// DiasDescuento es el plazo para pagar con descuento desde el acta
	// (por defecto 30).
	DiasDescuento int `json:"dias_descuento,omitempty"`
}

// InfraccionSemilla es una infracción del código de faltas.
type InfraccionSemilla struct {
	Codigo      string  `json:"codigo"`
	Descripcion string  `json:"descripcion"`
	Ordenanza   string  `json:"ordenanza"`
	Monto       float64 `json:"monto"` // pesos
}

// ActaSemilla es un acta labrada.
type ActaSemilla struct {
	Numero         string  `json:"numero"`
	Fecha          string  `json:"fecha"`
	Infraccion     string  `json:"infraccion"`
	Patente        string  `json:"patente,omitempty"`
	DNI            string  `json:"dni,omitempty"`
	CUIT           string  `json:"cuit,omitempty"`
	Nombre         string  `json:"nombre,omitempty"`
	Lugar          string  `json:"lugar,omitempty"`
	Inspector      string  `json:"inspector,omitempty"`
	Estado         string  `json:"estado,omitempty"`
	DescuentoHasta string  `json:"descuento_hasta,omitempty"`
	MontoResuelto  float64 `json:"monto_resuelto,omitempty"`
	Resolucion     string  `json:"resolucion,omitempty"`
}

// SemillaHabilitaciones es la sección "habilitaciones" de la semilla.
type SemillaHabilitaciones struct {
	Config    ConfigHabilitaciones `json:"config"`
	Rubros    []RubroSemilla       `json:"rubros"`
	Comercios []ComercioSemilla    `json:"comercios"`
}

// ConfigHabilitaciones configura el módulo de habilitaciones.
type ConfigHabilitaciones struct {
	// Donde se presenta la documentación.
	Donde string `json:"donde"`
	// Tramite es el id del trámite del catálogo al que se vinculan los
	// expedientes (por defecto habilitacion-comercial).
	Tramite string `json:"tramite,omitempty"`
}

// RubroSemilla es un rubro comercial.
type RubroSemilla struct {
	ID            string   `json:"id"`
	Nombre        string   `json:"nombre"`
	Riesgo        string   `json:"riesgo"`
	Requisitos    []string `json:"requisitos"`
	Inspecciones  []string `json:"inspecciones"`
	Derecho       float64  `json:"derecho"` // pesos
	VigenciaAnios int      `json:"vigencia_anios"`
	Plazo         string   `json:"plazo,omitempty"`
	Palabras      []string `json:"palabras,omitempty"`
}

// ComercioSemilla es una habilitación existente.
type ComercioSemilla struct {
	Numero         string              `json:"numero"`
	Rubro          string              `json:"rubro"`
	CUIT           string              `json:"cuit"`
	RazonSocial    string              `json:"razon_social"`
	NombreFantasia string              `json:"nombre_fantasia,omitempty"`
	Domicilio      string              `json:"domicilio"`
	Etapa          string              `json:"etapa"`
	Iniciada       string              `json:"iniciada"`
	Otorgada       string              `json:"otorgada,omitempty"`
	Vence          string              `json:"vence,omitempty"`
	Inspecciones   []InspeccionSemilla `json:"inspecciones,omitempty"`
}

// InspeccionSemilla es una inspección hecha.
type InspeccionSemilla struct {
	Tipo      string `json:"tipo"`
	Resultado string `json:"resultado"`
	Fecha     string `json:"fecha"`
}

func errSemilla(formato string, args ...any) error {
	return fmt.Errorf("semilla: "+formato, args...)
}

func (sem Semilla) validarModulos() error {
	if r := sem.Rentas; r != nil {
		if err := r.validar(); err != nil {
			return err
		}
	}
	if f := sem.Faltas; f != nil {
		if err := f.validar(); err != nil {
			return err
		}
	}
	if h := sem.Habilitaciones; h != nil {
		if err := h.validar(); err != nil {
			return err
		}
	}
	return nil
}

func (r *SemillaRentas) validar() error {
	if len(r.Config.Ente) != 4 || strings.Trim(r.Config.Ente, "0123456789") != "" {
		return errSemilla("rentas.config.ente tiene que ser un código de 4 dígitos")
	}
	tasas := map[string]TasaSemilla{}
	for _, t := range r.Tasas {
		if _, err := dominio.ID("tasa.id", t.ID, ""); err != nil || t.Nombre == "" || tasas[t.ID].ID != "" {
			return errSemilla("tasa %q inválida o repetida", t.ID)
		}
		if t.Objeto != perfil.ObjetoInmueble && t.Objeto != perfil.ObjetoComercio && t.Objeto != perfil.ObjetoAutomotor {
			return errSemilla("tasa %q: objeto %q (usá inmueble, comercio o automotor)", t.ID, t.Objeto)
		}
		if t.InteresDiario < 0 || t.InteresDiario > 0.01 || t.RecargoSegundo < 0 || t.RecargoSegundo > 0.5 {
			return errSemilla("tasa %q: interés o recargo fuera de rango", t.ID)
		}
		vistos := map[string]bool{}
		for _, p := range t.Periodos {
			if len(p.Periodo) != 7 || vistos[p.Periodo] || !fechaValida(p.Vence1) || (p.Vence2 != "" && (!fechaValida(p.Vence2) || p.Vence2 < p.Vence1)) {
				return errSemilla("tasa %q: período %q inválido o repetido", t.ID, p.Periodo)
			}
			vistos[p.Periodo] = true
		}
		tasas[t.ID] = t
	}
	objetos := map[string]bool{}
	for _, o := range r.Objetos {
		clave, err := perfil.NormalizarClaveObjeto(o.Tipo, o.Clave)
		if err != nil || objetos[o.Tipo+":"+clave] {
			return errSemilla("objeto %s %q inválido o repetido", o.Tipo, o.Clave)
		}
		objetos[o.Tipo+":"+clave] = true
		if (o.DNI == "" && o.CUIT == "") || o.Titular == "" {
			return errSemilla("objeto %s %q sin titular", o.Tipo, o.Clave)
		}
		if _, err := (perfil.Titular{DNI: o.DNI, CUIT: o.CUIT}).Normalizar(); err != nil {
			return errSemilla("objeto %s %q: DNI o CUIT inválido", o.Tipo, o.Clave)
		}
		for _, c := range o.Cuentas {
			t, ok := tasas[c.Tasa]
			if !ok || t.Objeto != o.Tipo || c.Monto <= 0 {
				return errSemilla("objeto %s %q: tasa %q inexistente, de otro tipo de objeto o sin monto", o.Tipo, o.Clave, c.Tasa)
			}
		}
	}
	for _, p := range r.Planes {
		if _, err := dominio.ID("plan.id", p.ID, ""); err != nil || p.Nombre == "" || len(p.Cuotas) == 0 ||
			p.InteresMensual < 0 || p.InteresMensual > 0.2 || p.Anticipo < 0 || p.Anticipo >= 1 {
			return errSemilla("plan de pago %q inválido", p.ID)
		}
		for _, n := range p.Cuotas {
			if n < 1 || n > 120 {
				return errSemilla("plan de pago %q: cantidad de cuotas %d inválida", p.ID, n)
			}
		}
	}
	return nil
}

// EstadosActa válidos en la semilla y en la gestión.
var estadosActa = []string{perfil.ActaPendiente, perfil.ActaEnJuzgado, perfil.ActaResuelta, perfil.ActaPagada, perfil.ActaAnulada}

func (f *SemillaFaltas) validar() error {
	inf := map[string]bool{}
	for _, i := range f.Infracciones {
		if _, err := dominio.ID("infraccion.codigo", i.Codigo, ""); err != nil || i.Descripcion == "" || i.Monto <= 0 || inf[i.Codigo] {
			return errSemilla("infracción %q inválida o repetida", i.Codigo)
		}
		inf[i.Codigo] = true
	}
	actas := map[string]bool{}
	for _, a := range f.Actas {
		num, ok := canonico(prefijoActa, a.Numero)
		if !ok || actas[num] || !fechaValida(a.Fecha) || !inf[a.Infraccion] {
			return errSemilla("acta %q inválida, repetida o con infracción inexistente", a.Numero)
		}
		actas[num] = true
		if a.Patente == "" && a.DNI == "" && a.CUIT == "" {
			return errSemilla("acta %q sin patente ni DNI ni CUIT", a.Numero)
		}
		if a.Estado != "" && !contiene(estadosActa, a.Estado) {
			return errSemilla("acta %q: estado %q inválido", a.Numero, a.Estado)
		}
		if a.DescuentoHasta != "" && !fechaValida(a.DescuentoHasta) {
			return errSemilla("acta %q: descuento_hasta inválido", a.Numero)
		}
	}
	return nil
}

func (h *SemillaHabilitaciones) validar() error {
	rubros := map[string]RubroSemilla{}
	for _, r := range h.Rubros {
		if _, err := dominio.ID("rubro.id", r.ID, ""); err != nil || r.Nombre == "" || rubros[r.ID].ID != "" || r.VigenciaAnios < 1 {
			return errSemilla("rubro %q inválido o repetido", r.ID)
		}
		rubros[r.ID] = r
	}
	nums := map[string]bool{}
	for _, c := range h.Comercios {
		num, ok := canonico(prefijoHabilitacion, c.Numero)
		r, hay := rubros[c.Rubro]
		if !ok || nums[num] || !hay || c.Domicilio == "" || !fechaValida(c.Iniciada) || !contiene(etapasValidas, c.Etapa) {
			return errSemilla("comercio %q inválido, repetido, con rubro o etapa inexistente", c.Numero)
		}
		nums[num] = true
		if _, err := dominio.NormalizarCUIT("cuit", c.CUIT); err != nil {
			return errSemilla("comercio %q: CUIT inválido", c.Numero)
		}
		for _, i := range c.Inspecciones {
			if !contiene(r.Inspecciones, i.Tipo) || !contiene(resultadosInspeccion, i.Resultado) || !fechaValida(i.Fecha) {
				return errSemilla("comercio %q: inspección %q inválida", c.Numero, i.Tipo)
			}
		}
	}
	return nil
}

func contiene[T comparable](l []T, v T) bool {
	for _, x := range l {
		if x == v {
			return true
		}
	}
	return false
}

// cargarModulos inserta lo que falta de las secciones de los módulos, como
// Cargar con el resto de la semilla.
func (s *Store) cargarModulos(ctx context.Context, tx *sql.Tx, sem Semilla) error {
	if sem.Rentas != nil {
		if err := cargarRentas(ctx, tx, sem.Rentas); err != nil {
			return err
		}
	}
	if sem.Faltas != nil {
		if err := s.cargarFaltas(ctx, tx, sem.Faltas); err != nil {
			return err
		}
	}
	if sem.Habilitaciones != nil {
		if err := s.cargarHabilitaciones(ctx, tx, sem.Habilitaciones); err != nil {
			return err
		}
	}
	return nil
}

func guardarConfig(ctx context.Context, tx *sql.Tx, modulo string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO config_modulos(modulo,valor) VALUES(?,?) ON CONFLICT(modulo) DO NOTHING`, modulo, string(b))
	return err
}

func cargarRentas(ctx context.Context, tx *sql.Tx, r *SemillaRentas) error {
	if err := guardarConfig(ctx, tx, modRentas, r.Config); err != nil {
		return err
	}
	tasas := map[string]TasaSemilla{}
	for _, t := range r.Tasas {
		tasas[t.ID] = t
		if _, err := tx.ExecContext(ctx, `INSERT INTO tasas(id,nombre,objeto,interes_diario,recargo_segundo,norma) VALUES(?,?,?,?,?,?)
			ON CONFLICT(id) DO NOTHING`, t.ID, t.Nombre, t.Objeto, t.InteresDiario, t.RecargoSegundo, t.Norma); err != nil {
			return err
		}
	}
	for _, o := range r.Objetos {
		clave, _ := perfil.NormalizarClaveObjeto(o.Tipo, o.Clave)
		tit, _ := (perfil.Titular{DNI: o.DNI, CUIT: o.CUIT}).Normalizar()
		if _, err := tx.ExecContext(ctx, `INSERT INTO objetos_imponibles(tipo,clave,descripcion,titular,dni,cuit) VALUES(?,?,?,?,?,?)
			ON CONFLICT(tipo,clave) DO NOTHING`, o.Tipo, clave, o.Descripcion, o.Titular, tit.DNI, tit.CUIT); err != nil {
			return err
		}
		for _, c := range o.Cuentas {
			t := tasas[c.Tasa]
			monto1 := centavos(c.Monto)
			for _, p := range t.Periodos {
				estado := "pendiente"
				switch {
				case (c.PagadasHasta != "" && p.Periodo <= c.PagadasHasta) || contiene(c.Pagadas, p.Periodo):
					estado = "pagada"
				case contiene(c.EnPlan, p.Periodo):
					estado = "en_plan"
				case contiene(c.EnApremio, p.Periodo):
					estado = "en_apremio"
				case contiene(c.Exentas, p.Periodo):
					estado = "exenta"
				}
				var vence2 any
				var monto2 any
				if p.Vence2 != "" {
					vence2, monto2 = p.Vence2, monto1+porcentaje(monto1, t.RecargoSegundo)
				}
				var pagada any
				if estado == "pagada" {
					pagada = p.Vence1
				}
				if _, err := tx.ExecContext(ctx, `INSERT INTO cuotas(tasa_id,tipo,clave,periodo,vence1,monto1,vence2,monto2,estado,pagada)
					VALUES(?,?,?,?,?,?,?,?,?,?) ON CONFLICT(tasa_id,tipo,clave,periodo) DO NOTHING`,
					t.ID, o.Tipo, clave, p.Periodo, p.Vence1, monto1, vence2, monto2, estado, pagada); err != nil {
					return err
				}
			}
		}
	}
	for _, p := range r.Planes {
		cuotas, _ := json.Marshal(p.Cuotas)
		req, _ := json.Marshal(nn(p.Requisitos))
		if _, err := tx.ExecContext(ctx, `INSERT INTO planes_pago(id,nombre,cuotas,interes_mensual,anticipo,cuota_minima,requisitos)
			VALUES(?,?,?,?,?,?,?) ON CONFLICT(id) DO NOTHING`, p.ID, p.Nombre, string(cuotas), p.InteresMensual, p.Anticipo,
			centavos(p.CuotaMinima), string(req)); err != nil {
			return err
		}
	}
	return nil
}
