package plataforma

// Pruebas exploratorias de QA (casos borde), integradas en la pasada 1A y
// ajustadas al contrato nuevo (números no adivinables, token de
// confirmación, clave de gestión fuera de la URL). Convención:
//   TestBorde_*  documentan un comportamiento correcto (red de seguridad).
//   TestBug_*    reproducían un bug o hueco de la versión 0.1; hoy pasan.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"openmuni/internal/dominio"
	"openmuni/internal/perfil"
)

var ctxb = context.Background()

func fijar(s *Store, t time.Time) { s.FijarReloj(func() time.Time { return t }) }

// art arma una hora local de Argentina (UTC-3).
func art(a int, m time.Month, d, h, min int) time.Time {
	loc, _ := time.LoadLocation("America/Argentina/Cordoba")
	return time.Date(a, m, d, h, min, 0, 0, loc)
}

// ---------- Turnos ----------

func TestBorde_TurnoFueraDeGrillaYEnElPasado(t *testing.T) {
	s := nuevaPrueba(t) // ahora: lunes 14/12/2026 06:00 ART
	for _, inicio := range []string{
		"2026-12-14T07:45",       // no cae en la grilla de 30 min
		"2026-12-11T08:00",       // viernes pasado
		"2026-12-14T12:30",       // fin de agenda: el cupo terminaría 13:00
		"2026-12-13T08:00",       // domingo, sin atención
		"2026-12-14T07:30:00",    // con segundos
		"2026-12-14T07:30-03:00", // con zona
		"2026-13-01T08:00",       // mes inválido
		"",
	} {
		_, err := s.ReservarTurno(ctxb, perfil.NuevaReserva{ServicioID: "licencias", Inicio: inicio, Vecino: vecina})
		if err == nil {
			t.Errorf("%q: debería rechazarse", inicio)
		}
	}
}

func TestBorde_TurnosCruzanFinDeMesYAnio(t *testing.T) {
	s := nuevaPrueba(t)
	l, err := s.TurnosDisponibles(ctxb, "licencias", "2026-12-30", "2027-01-05")
	if err != nil {
		t.Fatal(err)
	}
	dias := map[string]bool{}
	for _, c := range l {
		dias[c.Inicio[:10]] = true
	}
	for _, d := range []string{"2026-12-30", "2026-12-31", "2027-01-04", "2027-01-05"} {
		if !dias[d] {
			t.Errorf("faltan cupos el %s (cruce de año)", d)
		}
	}
	if dias["2027-01-02"] || dias["2027-01-03"] {
		t.Error("hay cupos en fin de semana")
	}
}

// Hueco: no hay calendario de feriados ni de asuetos. El 25/12 y el 1/1 (viernes)
// se ofrecen como días hábiles.
func TestBug_TurnosEnFeriados(t *testing.T) {
	s := nuevaPrueba(t)
	l, err := s.TurnosDisponibles(ctxb, "licencias", "2026-12-24", "2027-01-01")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range l {
		if strings.HasPrefix(c.Inicio, "2026-12-25") || strings.HasPrefix(c.Inicio, "2027-01-01") {
			t.Fatalf("se ofrece turno en feriado nacional: %s", c.Inicio)
		}
	}
}

// Bug menor: desde > hasta devuelve lista vacía sin error, y el vecino (o el
// asistente) entiende "no hay turnos" en lugar de "pediste mal el rango".
func TestBug_RangoInvertidoNoDaError(t *testing.T) {
	s := nuevaPrueba(t)
	l, err := s.TurnosDisponibles(ctxb, "licencias", "2026-12-20", "2026-12-15")
	if err == nil {
		t.Fatalf("rango invertido aceptado; devolvió %d cupos y ningún error", len(l))
	}
}

func TestBorde_RangoMayorADosMeses(t *testing.T) {
	s := nuevaPrueba(t)
	if _, err := s.TurnosDisponibles(ctxb, "licencias", "2026-12-15", "2027-03-15"); err == nil {
		t.Fatal("debería rechazar más de dos meses")
	}
	if _, err := s.TurnosDisponibles(ctxb, "licencias", "15/12/2026", ""); err == nil {
		t.Fatal("formato de fecha inválido aceptado")
	}
}

// La fecha por defecto (hoy) tiene que salir de la hora local, no de UTC.
// 15/12 02:30 UTC = 14/12 23:30 ART: los cupos de hoy (lunes) ya pasaron.
func TestBorde_HoyEsLocalNoUTC(t *testing.T) {
	s := nuevaPrueba(t)
	fijar(s, time.Date(2026, 12, 15, 2, 30, 0, 0, time.UTC))
	l, err := s.TurnosDisponibles(ctxb, "licencias", "", "")
	if err != nil || len(l) == 0 {
		t.Fatal(err, len(l))
	}
	if l[0].Inicio != "2026-12-15T07:30" {
		t.Fatalf("primer cupo = %s", l[0].Inicio)
	}
}

// En zonas con horario de verano (la zona es configurable) la grilla se corre
// una hora el día del cambio, porque se suma una Duration a la medianoche.
func TestBug_GrillaConHorarioDeVerano(t *testing.T) {
	sem, _ := LeerSemilla("../../semillas/libertador-san-martin.json")
	s, err := Abrir(":memory:", sem.Municipio, "America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Cerrar()
	fijar(s, time.Date(2027, 3, 10, 12, 0, 0, 0, time.UTC))
	var v ServicioSemilla
	v.ID, v.Nombre, v.DuracionMin, v.Dias, v.HoraInicio, v.HoraFin, v.Capacidad = "todos", "Todos los días", 60, []int{1, 2, 3, 4, 5, 6, 7}, "08:00", "10:00", 1
	sem.Servicios = []ServicioSemilla{v}
	if err := s.Cargar(ctxb, sem); err != nil {
		t.Fatal(err)
	}
	l, err := s.TurnosDisponibles(ctxb, "todos", "2027-03-14", "2027-03-14") // domingo de cambio de hora en EE.UU.
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, c := range l {
		got = append(got, c.Inicio[11:])
	}
	if strings.Join(got, ",") != "08:00,09:00" {
		t.Fatalf("grilla del día de cambio de hora = %v (esperaba 08:00,09:00)", got)
	}
}

func TestBorde_ConcurrenciaSinSobreventa(t *testing.T) {
	s := nuevaPrueba(t) // licencias: capacidad 2
	var ok atomic.Int32
	var wg sync.WaitGroup
	for i := range 30 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			v := perfil.Vecino{Nombre: "V", DNI: fmt.Sprintf("2000%04d", i)}
			if _, err := s.ReservarTurno(ctxb, perfil.NuevaReserva{ServicioID: "licencias", Inicio: "2026-12-15T08:00", Vecino: v}); err == nil {
				ok.Add(1)
			}
		}()
	}
	wg.Wait()
	if ok.Load() != 2 {
		t.Fatalf("se reservaron %d turnos con capacidad 2", ok.Load())
	}
}

// Dos procesos (o dos réplicas) sobre el mismo archivo: el mutex es por Store,
// la verificación de cupo está fuera de la transacción y no hay busy_timeout.
// Resultado: errores "database is locked" al azar y riesgo de sobreventa.
func TestBug_DosInstanciasSobreElMismoArchivo(t *testing.T) {
	sem, _ := LeerSemilla("../../semillas/libertador-san-martin.json")
	ruta := t.TempDir() + "/muni.db"
	var stores []*Store
	for range 2 {
		s, err := Abrir(ruta, sem.Municipio, "")
		if err != nil {
			t.Fatal(err)
		}
		defer s.Cerrar()
		fijar(s, art(2026, 12, 14, 6, 0))
		stores = append(stores, s)
	}
	if err := stores[0].Cargar(ctxb, sem); err != nil {
		t.Fatal(err)
	}
	var ok, bloqueos atomic.Int32
	var wg sync.WaitGroup
	for i := range 40 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			v := perfil.Vecino{Nombre: "V", DNI: fmt.Sprintf("2100%04d", i)}
			_, err := stores[i%2].ReservarTurno(ctxb, perfil.NuevaReserva{ServicioID: "licencias", Inicio: "2026-12-15T08:00", Vecino: v})
			switch {
			case err == nil:
				ok.Add(1)
			case strings.Contains(err.Error(), "locked"):
				bloqueos.Add(1)
			}
		}()
	}
	wg.Wait()
	if ok.Load() > 2 {
		t.Errorf("sobreventa: %d reservas para capacidad 2", ok.Load())
	}
	if bloqueos.Load() > 0 {
		t.Errorf("%d vecinos recibieron \"database is locked\" (falta busy_timeout)", bloqueos.Load())
	}
}

// ---------- Numeración ----------

func TestBorde_NumeracionAlCambiarDeAnio(t *testing.T) {
	// Los números ya no son secuenciales por año: no se pueden adivinar ni
	// recorrer, y no cambian de forma con el año.
	s := nuevaPrueba(t)
	in := perfil.NuevoReclamo{Categoria: "bache", Descripcion: "x", Direccion: "y", Vecino: vecina}
	fijar(s, time.Date(2027, 1, 1, 2, 59, 0, 0, time.UTC)) // 31/12 23:59 ART
	r1, err1 := s.CrearReclamo(ctxb, in)
	fijar(s, time.Date(2027, 1, 1, 3, 1, 0, 0, time.UTC)) // 1/1 00:01 ART
	r2, err2 := s.CrearReclamo(ctxb, in)
	r3, err3 := s.CrearReclamo(ctxb, in)
	if err := errors.Join(err1, err2, err3); err != nil {
		t.Fatal(err)
	}
	vistos := map[string]bool{}
	for _, r := range []perfil.Reclamo{r1, r2, r3} {
		if _, ok := dominio.NormalizarNumero("REC", r.Numero); !ok || vistos[r.Numero] {
			t.Fatalf("numeración: %s %s %s", r1.Numero, r2.Numero, r3.Numero)
		}
		vistos[r.Numero] = true
	}
}

// ---------- Reclamos ----------

func TestBorde_ReclamoCategoriaInexistente(t *testing.T) {
	s := nuevaPrueba(t)
	_, err := s.CrearReclamo(ctxb, perfil.NuevoReclamo{Categoria: "ovnis", Descripcion: "x", Direccion: "y", Vecino: vecina})
	if err == nil || !strings.Contains(err.Error(), "no existe") {
		t.Fatalf("err = %v", err)
	}
}

// Hueco: el Store no valida nada (largo, vacíos, DNI). La validación vive solo
// en la capa MCP, así que la API REST la saltea (ver TestBug_APIRESTSinValidacion).
func TestBug_ReclamoTextoEnormeYVacios(t *testing.T) {
	s := nuevaPrueba(t)
	enorme := strings.Repeat("a", 900_000)
	if _, err := s.CrearReclamo(ctxb, perfil.NuevoReclamo{Categoria: "bache", Descripcion: enorme, Direccion: "y", Vecino: vecina}); err == nil {
		t.Error("una descripción de 900 KB se guardó sin límite")
	}
	if _, err := s.CrearReclamo(ctxb, perfil.NuevoReclamo{Categoria: "bache"}); err == nil {
		t.Error("reclamo sin descripción, dirección ni vecino aceptado")
	}
}

// ---------- DNI ----------

// Bug grave: iniciar_tramite no normaliza el DNI (crear_reclamo y reservar_turno sí).
// Si el vecino lo escribe con puntos, el expediente queda guardado con puntos y
// consultar_expediente (que sí normaliza) nunca lo encuentra.
func TestBug_ExpedienteIniciadoConDNIConPuntosNoSePuedeConsultar(t *testing.T) {
	s := nuevaPrueba(t)
	cs := clienteMCP(t, s)
	args := map[string]any{"tramite_id": "poda", "datos": map[string]any{"domicilio": "San Martín 300"},
		"vecino": map[string]any{"nombre": "Ana", "dni": "30.123.456"}}
	var out struct {
		Expediente *struct{ Numero string } `json:"expediente"`
	}
	confirmarMCP(t, cs, "iniciar_tramite", args, &out)
	if out.Expediente == nil {
		t.Fatal("no se inició")
	}
	res := llamarMCP(t, cs, "consultar_expediente", map[string]any{"numero": out.Expediente.Numero, "dni": "30.123.456"}, nil)
	if res.IsError {
		t.Fatalf("el titular no puede consultar su propio expediente: %s", texto(res))
	}
}

// La API REST no pasa por validarVecino ni normaliza el DNI: con puntos se
// esquiva el límite de un turno pendiente por DNI y por servicio.
func TestBug_APIRESTSinValidacion(t *testing.T) {
	s := nuevaPrueba(t)
	srv := httptest.NewServer(API(s, "clave"))
	defer srv.Close()
	post := func(ruta, cuerpo string) int {
		r, err := http.Post(srv.URL+ruta, "application/json", strings.NewReader(cuerpo))
		if err != nil {
			t.Fatal(err)
		}
		r.Body.Close()
		return r.StatusCode
	}
	if c := post("/api/v1/reclamos", `{"categoria":"bache"}`); c < 300 {
		t.Error("POST /api/v1/reclamos sin descripción, dirección ni vecino: 200")
	}
	c1 := post("/api/v1/turnos", `{"servicio_id":"licencias","inicio":"2026-12-15T08:00","vecino":{"nombre":"A","dni":"30123456"}}`)
	c2 := post("/api/v1/turnos", `{"servicio_id":"licencias","inicio":"2026-12-16T08:00","vecino":{"nombre":"A","dni":"30.123.456"}}`)
	if c1 < 300 && c2 < 300 {
		t.Error("el mismo DNI (con y sin puntos) sacó dos turnos pendientes en el mismo servicio")
	}
	if c := post("/api/v1/turnos", `{"servicio_id":"licencias","inicio":"2026-12-17T08:00","vecino":{"nombre":"","dni":""}}`); c < 300 {
		t.Error("turno sin nombre ni DNI aceptado por REST")
	}
}

func TestBorde_ExpedienteConDNIDistinto(t *testing.T) {
	s := nuevaPrueba(t)
	e, err := s.IniciarTramite(ctxb, perfil.NuevoTramite{TramiteID: "poda", Vecino: vecina, Datos: datosPoda})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.ConsultarExpediente(ctxb, e.Numero, "99999999"); !errors.Is(err, perfil.ErrNoEncontrado) {
		t.Fatalf("otro DNI ve el expediente: %v", err)
	}
	if _, err := s.ConsultarExpediente(ctxb, e.Numero, ""); !errors.Is(err, perfil.ErrNoEncontrado) {
		t.Fatalf("DNI vacío ve el expediente: %v", err)
	}
}

// ---------- Búsqueda ----------

// Los comodines de LIKE (% y _) no se escapan: "___" devuelve todo el catálogo
// en vez de nada.
func TestBug_BusquedaConComodinesLIKE(t *testing.T) {
	s := nuevaPrueba(t)
	todos, _ := s.BuscarTramites(ctxb, "")
	for _, q := range []string{"___", "%%%", "a_c"} {
		l, err := s.BuscarTramites(ctxb, q)
		if err != nil {
			t.Fatal(err)
		}
		if len(l) == len(todos) || len(l) > 0 && q == "%%%" {
			t.Errorf("buscar %q devolvió %d de %d trámites", q, len(l), len(todos))
		}
	}
}

// Palabras cortas: si todas se descartan, se devuelve el catálogo entero. Con
// "de la" está bien; con "ID" o "ok" confunde. Se documenta el comportamiento.
func TestBorde_BusquedaPalabrasCortasYSimbolos(t *testing.T) {
	s := nuevaPrueba(t)
	todos, _ := s.BuscarTramites(ctxb, "")
	for _, q := range []string{"de la", "'; DROP TABLE tramites; --", "😀😀", "ÁRBOL!!!", "perro\x00gato"} {
		if _, err := s.BuscarTramites(ctxb, q); err != nil {
			t.Errorf("%q: %v", q, err)
		}
	}
	l, _ := s.BuscarTramites(ctxb, "de la")
	if len(l) != len(todos) {
		t.Errorf("'de la' = %d", len(l))
	}
	if l, _ := s.BuscarTramites(ctxb, "zzzz"); len(l) != 0 {
		t.Errorf("zzzz = %d", len(l))
	}
	if n, _ := s.BuscarTramites(ctxb, ""); len(n) != len(todos) {
		t.Error("la tabla se rompió")
	}
}

// ---------- Gestión ----------

func TestBorde_MoverExpedienteInexistente(t *testing.T) {
	s := nuevaPrueba(t)
	if err := s.MoverExpediente(ctxb, "EXP-1999-000001", "Obras", "en_curso", "x"); !errors.Is(err, perfil.ErrNoEncontrado) {
		t.Fatalf("err = %v", err)
	}
}

// Hueco: el estado del expediente es texto libre (sin flujo como el de reclamos)
// y se aceptan movimientos vacíos.
func TestBug_MoverExpedienteSinValidar(t *testing.T) {
	s := nuevaPrueba(t)
	e, _ := s.IniciarTramite(ctxb, perfil.NuevoTramite{TramiteID: "poda", Vecino: vecina, Datos: datosPoda})
	if err := s.MoverExpediente(ctxb, e.Numero, "", "<b>cualquier cosa</b>", ""); err == nil {
		t.Error("estado arbitrario y movimiento vacío aceptados")
	}
}

func TestBorde_OrdenCerradaDosVeces(t *testing.T) {
	s := nuevaPrueba(t)
	r, _ := s.CrearReclamo(ctxb, perfil.NuevoReclamo{Categoria: "bache", Descripcion: "x", Direccion: "y", Vecino: vecina})
	o, err := s.CrearOrden(ctxb, r.Numero, "obras-1", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CerrarOrden(ctxb, o.ID, ResultadoRealizada, "listo"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CerrarOrden(ctxb, o.ID, ResultadoRealizada, "otra vez"); err == nil {
		t.Fatal("se cerró dos veces")
	}
}

// CerrarOrden no es atómica: marca la orden cerrada y DESPUÉS intenta resolver
// el reclamo. Si el reclamo ya fue rechazado, devuelve error pero la orden
// queda cerrada igual (estado inconsistente; la API responde 400).
func TestBug_CerrarOrdenNoEsAtomica(t *testing.T) {
	s := nuevaPrueba(t)
	r, _ := s.CrearReclamo(ctxb, perfil.NuevoReclamo{Categoria: "bache", Descripcion: "x", Direccion: "y", Vecino: vecina})
	o, _ := s.CrearOrden(ctxb, r.Numero, "obras-1", "")
	if _, err := s.CambiarEstadoReclamo(ctxb, r.Numero, ReclamoRechazado, "Obras", "duplicado"); err != nil {
		t.Fatal(err)
	}
	_, err := s.CerrarOrden(ctxb, o.ID, ResultadoRealizada, "fui igual")
	var estado string
	s.db.QueryRow(`SELECT estado FROM ordenes_trabajo WHERE id=?`, o.ID).Scan(&estado)
	if err != nil && estado == "cerrada" {
		t.Fatalf("CerrarOrden falló (%v) pero la orden quedó %q", err, estado)
	}
}

// Dos empleados cierran la misma orden a la vez: lectura y escritura no están
// en la misma transacción ni bajo el mutex.
func TestBug_CerrarOrdenConcurrente(t *testing.T) {
	s := nuevaPrueba(t)
	peor := 0
	for vuelta := range 20 {
		r, _ := s.CrearReclamo(ctxb, perfil.NuevoReclamo{Categoria: "bache", Descripcion: "x", Direccion: "y", Vecino: vecina})
		o, _ := s.CrearOrden(ctxb, r.Numero, "obras-1", "")
		var wg sync.WaitGroup
		for i := range 8 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				s.CerrarOrden(ctxb, o.ID, ResultadoRealizada, fmt.Sprintf("n%d-%d", vuelta, i))
			}()
		}
		wg.Wait()
		var notas string
		s.db.QueryRow(`SELECT notas FROM ordenes_trabajo WHERE id=?`, o.ID).Scan(&notas)
		if n := len(strings.Fields(notas)); n > peor {
			peor = n
		}
	}
	if peor > 1 {
		t.Fatalf("una orden se cerró %d veces a la vez (notas duplicadas)", peor)
	}
}

// Una orden no se puede dar a una cuadrilla de otra área; para cambiar de
// cuadrilla se reasigna la orden abierta.
func TestBug_NoSePuedeReasignarCuadrilla(t *testing.T) {
	s := nuevaPrueba(t)
	r, _ := s.CrearReclamo(ctxb, perfil.NuevoReclamo{Categoria: "arbol", Descripcion: "x", Direccion: "y", Vecino: vecina})
	if _, err := s.CrearOrden(ctxb, r.Numero, "obras-1", ""); err == nil {
		t.Fatal("se asignó un árbol caído a la cuadrilla de Obras")
	}
	o, err := s.CrearOrden(ctxb, r.Numero, "verdes-1", "")
	if err != nil {
		t.Fatal(err)
	}
	if o, err = s.ReasignarOrden(ctxb, o.ID, "verdes-2", "verdes-1 está de licencia"); err != nil || o.CuadrillaID != "verdes-2" {
		t.Fatalf("no se puede reasignar: %v %+v", err, o)
	}
}

func TestBorde_CargarSemillaDeNuevoConDatos(t *testing.T) {
	s := nuevaPrueba(t)
	e, _ := s.IniciarTramite(ctxb, perfil.NuevoTramite{TramiteID: "poda", Vecino: vecina, Datos: datosPoda})
	sem, _ := LeerSemilla("../../semillas/libertador-san-martin.json")
	if err := s.Cargar(ctxb, sem); err != nil {
		t.Fatalf("recargar la semilla con expedientes vivos: %v", err)
	}
	if _, err := s.ConsultarExpediente(ctxb, e.Numero, vecina.DNI); err != nil {
		t.Fatal(err)
	}
}

// ---------- API HTTP ----------

func TestBorde_APIJSONInvalido(t *testing.T) {
	s := nuevaPrueba(t)
	srv := httptest.NewServer(API(s, "clave"))
	defer srv.Close()
	for _, cuerpo := range []string{"", "{", "[]", `{"categoria":1}`, "null"} {
		r, _ := http.Post(srv.URL+"/api/v1/reclamos", "application/json", strings.NewReader(cuerpo))
		b, _ := io.ReadAll(r.Body)
		r.Body.Close()
		if r.StatusCode < 300 {
			t.Errorf("%q → %d %s", cuerpo, r.StatusCode, b)
		}
	}
}

// Detalles de la API: el error de JSON se manda como text/plain aunque el cuerpo
// es JSON; se acepta basura después del objeto; un id no numérico da 404.
func TestBug_APIDetallesDeContrato(t *testing.T) {
	s := nuevaPrueba(t)
	srv := httptest.NewServer(API(s, "clave"))
	defer srv.Close()
	r, _ := http.Post(srv.URL+"/api/v1/reclamos", "application/json", strings.NewReader("{"))
	r.Body.Close()
	if ct := r.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Errorf("error de JSON con Content-Type %q", ct)
	}
	r, _ = http.Post(srv.URL+"/api/v1/reclamos", "application/json",
		strings.NewReader(`{"categoria":"bache","descripcion":"x","direccion":"y","vecino":{"nombre":"A","dni":"30123456"}} BASURA`))
	r.Body.Close()
	if r.StatusCode < 300 {
		t.Error("se aceptó un cuerpo con basura después del JSON")
	}
}

func TestBorde_GestionSinClave(t *testing.T) {
	s := nuevaPrueba(t)
	for _, clave := range []string{"", "x"} {
		srv := httptest.NewServer(API(s, clave))
		for _, ruta := range []string{"/api/gestion/tablero", "/panel", "/panel?clave=", "/api/gestion/reclamos"} {
			r, _ := http.Get(srv.URL + ruta)
			r.Body.Close()
			if r.StatusCode != 401 {
				t.Errorf("clave=%q %s → %d", clave, ruta, r.StatusCode)
			}
		}
		srv.Close()
	}
}

func TestBorde_PanelEscapaHTML(t *testing.T) {
	sem, _ := LeerSemilla("../../semillas/libertador-san-martin.json")
	sem.Municipio.Nombre = `<script>alert("muni")</script>`
	sem.Categorias = append(sem.Categorias, perfil.Categoria{ID: "xss", Nombre: `<img src=x onerror=alert(1)>`, Area: `"><svg onload=alert(2)>`})
	s, _ := Abrir(":memory:", sem.Municipio, "")
	defer s.Cerrar()
	s.Cargar(ctxb, sem)
	rec, _ := s.CrearReclamo(ctxb, perfil.NuevoReclamo{Categoria: "xss", Descripcion: `<script>alert(3)</script>`,
		Direccion: `</td><script>alert(4)</script>`, Vecino: vecina})
	usuarioDePrueba(t, s, "admin@muni.gob.ar", "", RolArea{Area: TodasLasAreas, Rol: RolAdministrador})
	c := nuevoClienteHTTP(t, API(s, "k"))
	if r := c.ingresarPanel("admin@muni.gob.ar", claveDePrueba); r.StatusCode != 303 {
		t.Fatal("ingreso", r.StatusCode)
	}
	// La clave de integración no abre el panel.
	pedido, _ := http.NewRequest("GET", c.srv.URL+"/panel/bandeja", nil)
	pedido.Header.Set("X-Api-Key", "k")
	if r, err := http.DefaultClient.Do(pedido); err != nil || r.StatusCode != 401 {
		t.Fatal("X-Api-Key en el panel", err)
	}
	for _, ruta := range []string{"/panel/bandeja", "/panel/reclamos/" + rec.Numero, "/panel/tablero", "/panel/nuevo-reclamo", "/panel/usuarios"} {
		codigo, b := c.pagina(ruta)
		if codigo != 200 {
			t.Fatalf("%s: %d", ruta, codigo)
		}
		for _, malo := range []string{"<script>", "<img", "<svg onload"} {
			if strings.Contains(b, malo) {
				t.Errorf("%s no escapó %s", ruta, malo)
			}
		}
	}
}

// Privacidad: cualquiera puede recorrer los reclamos de todos por número
// secuencial, sin DNI ni clave, y ver descripción y dirección.
func TestBug_ReclamosEnumerablesSinAutenticacion(t *testing.T) {
	s := nuevaPrueba(t)
	rec, err := s.CrearReclamo(ctxb, perfil.NuevoReclamo{Categoria: "animal", Descripcion: "Mi vecino de Belgrano 120 maltrata al perro",
		Direccion: "Belgrano 120", Vecino: vecina})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(API(s, "k"))
	defer srv.Close()
	// Aun con el número real, sin clave ni DNI solo se ve el estado.
	r, _ := http.Get(srv.URL + "/api/v1/reclamos/" + rec.Numero)
	b, _ := io.ReadAll(r.Body)
	r.Body.Close()
	if r.StatusCode == 200 && bytes.Contains(b, []byte("Belgrano 120")) {
		t.Fatal("un tercero leyó un reclamo ajeno adivinando el número (secuencial)")
	}
}

// ---------- helpers MCP ----------

func clienteMCP(t *testing.T, b perfil.Backend) *mcp.ClientSession {
	t.Helper()
	ts, tc := mcp.NewInMemoryTransports()
	if _, err := perfil.NuevoServidor(b, "prueba").Connect(ctxb, ts, nil); err != nil {
		t.Fatal(err)
	}
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "qa"}, nil).Connect(ctxb, tc, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cs.Close() })
	return cs
}

func llamarMCP(t *testing.T, cs *mcp.ClientSession, nombre string, args map[string]any, out any) *mcp.CallToolResult {
	t.Helper()
	res, err := cs.CallTool(ctxb, &mcp.CallToolParams{Name: nombre, Arguments: args})
	if err != nil {
		t.Fatalf("%s: %v", nombre, err)
	}
	if out != nil && !res.IsError {
		b, _ := json.Marshal(res.StructuredContent)
		json.Unmarshal(b, out)
	}
	return res
}

// datosPoda completa el formulario de poda (domicilio obligatorio).
var datosPoda = map[string]string{"domicilio": "San Martín 300"}

// confirmarMCP hace los dos pasos de una escritura: la vista previa y la
// confirmación con su token_confirmacion.
func confirmarMCP(t *testing.T, cs *mcp.ClientSession, nombre string, args map[string]any, out any) *mcp.CallToolResult {
	t.Helper()
	delete(args, "confirmado")
	var vista struct {
		Token string `json:"token_confirmacion"`
	}
	if res := llamarMCP(t, cs, nombre, args, &vista); res.IsError || vista.Token == "" {
		t.Fatalf("%s: la vista previa no dio token: %s", nombre, texto(res))
	}
	args["confirmado"] = true
	args["token_confirmacion"] = vista.Token
	return llamarMCP(t, cs, nombre, args, out)
}

func texto(res *mcp.CallToolResult) string {
	var b strings.Builder
	for _, c := range res.Content {
		if t, ok := c.(*mcp.TextContent); ok {
			b.WriteString(t.Text)
		}
	}
	return b.String()
}

// Riesgo de diseño: la confirmación no queda atada al resumen. Un modelo puede
// mandar confirmado=true de entrada (el propio guion de la demo lo hace con
// reservar_turno) o confirmar datos distintos de los que vio el vecino.
func TestBug_ConfirmacionNoAtadaAlResumen(t *testing.T) {
	s := nuevaPrueba(t)
	cs := clienteMCP(t, s)
	base := map[string]any{"categoria": "bache", "descripcion": "Pozo", "direccion": "San Martín 300",
		"vecino": map[string]any{"nombre": "Ana", "dni": "30123456"}}
	llamarMCP(t, cs, "crear_reclamo", base, nil) // el vecino ve "San Martín 300"
	base["direccion"] = "Otra calle 999"
	base["confirmado"] = true
	var out struct{ Reclamo *perfil.Reclamo }
	llamarMCP(t, cs, "crear_reclamo", base, &out)
	if out.Reclamo != nil && out.Reclamo.Direccion != "San Martín 300" {
		t.Fatalf("se cargó %q aunque el vecino confirmó otro resumen", out.Reclamo.Direccion)
	}
}
