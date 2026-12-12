package plataforma

import (
	"database/sql"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	_ "modernc.org/sqlite"

	"openmuni/internal/dominio"
	"openmuni/internal/perfil"
)

func codigo(err error) string {
	if e := dominio.Como(err); e != nil {
		return e.Codigo
	}
	if err != nil {
		return "interno: " + err.Error()
	}
	return ""
}

func http_(err error) int {
	if e := dominio.Como(err); e != nil {
		return e.HTTP()
	}
	return 0
}

// ---------- Turnos ----------

func dosStores(t *testing.T) (*Store, *Store) {
	t.Helper()
	sem, _ := LeerSemilla("../../semillas/libertador-san-martin.json")
	ruta := t.TempDir() + "/muni.db"
	var st []*Store
	for range 2 {
		s, err := Abrir(ruta, sem.Municipio, "")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { s.Cerrar() })
		fijar(s, art(2026, 12, 14, 6, 0))
		st = append(st, s)
	}
	// Las dos cargan la semilla: no se pisan ni fallan.
	for _, s := range st {
		if err := s.Cargar(ctxb, sem); err != nil {
			t.Fatal(err)
		}
	}
	return st[0], st[1]
}

func TestTurnos_DosProcesosSinSobreventaNiTurnoDoble(t *testing.T) {
	a, b := dosStores(t)
	stores := []*Store{a, b}
	// 40 vecinos por el mismo cupo de capacidad 2, repartidos en dos procesos.
	var ok atomic.Int32
	var otros sync.Map
	var wg sync.WaitGroup
	for i := range 40 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			v := perfil.Vecino{Nombre: "V", DNI: fmt.Sprintf("2200%04d", i)}
			_, err := stores[i%2].ReservarTurno(ctxb, perfil.NuevaReserva{ServicioID: "licencias", Inicio: "2026-12-15T08:00", Vecino: v})
			if err == nil {
				ok.Add(1)
			} else if c := codigo(err); c != "cupo_no_disponible" {
				otros.Store(c, true)
			}
		}()
	}
	wg.Wait()
	if ok.Load() != 2 {
		t.Fatalf("se reservaron %d turnos con capacidad 2", ok.Load())
	}
	otros.Range(func(k, _ any) bool { t.Errorf("error inesperado: %v", k); return true })

	// El mismo DNI pide dos horarios distintos a la vez desde los dos procesos.
	var dobles atomic.Int32
	for i := range 10 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			in := perfil.NuevaReserva{ServicioID: "licencias", Inicio: fmt.Sprintf("2026-12-16T%02d:%02d", 8+i/2, 30*(i%2)), Vecino: vecina}
			if _, err := stores[i%2].ReservarTurno(ctxb, in); err == nil {
				dobles.Add(1)
			}
		}()
	}
	wg.Wait()
	if dobles.Load() != 1 {
		t.Fatalf("un mismo DNI sacó %d turnos pendientes en el mismo servicio", dobles.Load())
	}
}

func TestTurnos_FeriadosYAsuetos(t *testing.T) {
	s := nuevaPrueba(t)
	l, err := s.TurnosDisponibles(ctxb, "licencias", "2026-12-21", "2027-01-08")
	if err != nil {
		t.Fatal(err)
	}
	dias := map[string]bool{}
	for _, c := range l {
		dias[c.Inicio[:10]] = true
		if c.Texto == "" {
			t.Errorf("cupo sin texto para leer: %+v", c)
		}
	}
	for _, d := range []string{"2026-12-24", "2026-12-25", "2027-01-01"} {
		if dias[d] {
			t.Errorf("se ofrecen turnos el %s (feriado o asueto)", d)
		}
	}
	for _, d := range []string{"2026-12-23", "2026-12-28", "2027-01-04"} {
		if !dias[d] {
			t.Errorf("faltan turnos el %s, día hábil", d)
		}
	}
	// Carnaval 2027 cae lunes 8 y martes 9 de febrero.
	l, _ = s.TurnosDisponibles(ctxb, "licencias", "2027-02-08", "2027-02-10")
	for _, c := range l {
		if !strings.HasPrefix(c.Inicio, "2027-02-10") {
			t.Fatalf("turno en carnaval: %s", c.Inicio)
		}
	}
	_, err = s.ReservarTurno(ctxb, perfil.NuevaReserva{ServicioID: "licencias", Inicio: "2026-12-24T08:00", Vecino: vecina})
	if codigo(err) != "dia_no_habil" || http_(err) != 422 {
		t.Fatalf("reservar en asueto: %v", err)
	}
	f, err := s.Feriados(ctxb, "2026-12-01", "2026-12-31")
	if err != nil {
		t.Fatal(err)
	}
	tipos := map[string]string{}
	for _, x := range f {
		tipos[x.Fecha] = x.Tipo
	}
	if tipos["2026-12-08"] != "nacional" || tipos["2026-12-24"] != "asueto" || tipos["2026-12-07"] == "" {
		t.Fatalf("feriados de diciembre: %v", f)
	}
}

func TestFeriadosNacionalesBienFormados(t *testing.T) {
	l, err := FeriadosNacionales()
	if err != nil {
		t.Fatal(err)
	}
	anios := map[string]int{}
	for _, f := range l {
		if f.Nombre == "" || len(f.Fecha) != 10 {
			t.Errorf("feriado mal cargado: %+v", f)
		}
		anios[f.Fecha[:4]]++
	}
	if anios["2026"] < 15 || anios["2027"] < 15 {
		t.Fatalf("faltan feriados: %v", anios)
	}
}

func TestTurnos_RangoYCancelacion(t *testing.T) {
	s := nuevaPrueba(t)
	if _, err := s.TurnosDisponibles(ctxb, "licencias", "2026-12-20", "2026-12-15"); codigo(err) != "rango_invertido" || http_(err) != 400 {
		t.Fatalf("rango invertido: %v", err)
	}
	if _, err := s.TurnosDisponibles(ctxb, "no-existe", "", ""); http_(err) != 404 {
		t.Fatalf("servicio inexistente: %v", err)
	}
	tu, err := s.ReservarTurno(ctxb, perfil.NuevaReserva{ServicioID: "castraciones", Inicio: "2026-12-15T08:00", Vecino: vecina, Para: toby})
	if err != nil || tu.ClaveSeguimiento == "" {
		t.Fatal(err, tu)
	}
	if _, err := s.CancelarTurnoTitular(ctxb, tu.Codigo, perfil.Credencial{Clave: "AAAA-AAAA-AAAA"}); http_(err) != 404 {
		t.Fatalf("cancelar con otra clave: %v", err)
	}
	c, err := s.CancelarTurnoTitular(ctxb, strings.ToLower(tu.Codigo), perfil.Credencial{Clave: tu.ClaveSeguimiento})
	if err != nil || c.Estado != TurnoCancelado {
		t.Fatalf("cancelar con la clave: %v %+v", err, c)
	}
	if _, err := s.CancelarTurnoTitular(ctxb, tu.Codigo, perfil.Credencial{DNI: vecina.DNI}); codigo(err) != "turno_no_vigente" || http_(err) != 409 {
		t.Fatalf("cancelar dos veces: %v", err)
	}
	// El cupo y el límite por DNI se liberan.
	if _, err := s.ReservarTurno(ctxb, perfil.NuevaReserva{ServicioID: "castraciones", Inicio: "2026-12-15T08:00", Vecino: vecina, Para: toby}); err != nil {
		t.Fatalf("no se liberó el cupo: %v", err)
	}
}

// ---------- Órdenes de trabajo ----------

func reclamoBache(t *testing.T, s *Store) perfil.Reclamo {
	t.Helper()
	r, err := s.CrearReclamo(ctxb, perfil.NuevoReclamo{Categoria: "bache", Descripcion: "Pozo", Direccion: "Urquiza 10", Vecino: vecina})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestOrdenes_GuardasDeEstado(t *testing.T) {
	s := nuevaPrueba(t)
	r := reclamoBache(t, s)
	if _, err := s.CrearOrden(ctxb, r.Numero, "alumbrado-1", ""); codigo(err) != "cuadrilla_de_otra_area" || http_(err) != 422 {
		t.Fatalf("cuadrilla de otra área: %v", err)
	}
	if _, err := s.CrearOrden(ctxb, r.Numero, "no-existe", ""); http_(err) != 404 {
		t.Fatalf("cuadrilla inexistente: %v", err)
	}
	o, err := s.CrearOrden(ctxb, r.Numero, "obras-1", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CrearOrden(ctxb, r.Numero, "obras-1", ""); codigo(err) != "orden_abierta" || http_(err) != 409 {
		t.Fatalf("segunda orden abierta: %v", err)
	}
	if _, err := s.CerrarOrden(ctxb, o.ID, ResultadoNoRealizada, ""); codigo(err) != "motivo_faltante" {
		t.Fatalf("no realizada sin motivo: %v", err)
	}
	if _, err := s.CerrarOrden(ctxb, o.ID, "a medias", ""); codigo(err) != "resultado_invalido" {
		t.Fatalf("resultado inválido: %v", err)
	}
	o, err = s.CerrarOrden(ctxb, o.ID, ResultadoNoRealizada, "Había un auto estacionado encima")
	if err != nil || o.Resultado != ResultadoNoRealizada {
		t.Fatal(err, o)
	}
	rec, _ := s.ReclamoInterno(ctxb, r.Numero)
	if rec.Estado != ReclamoAsignado {
		t.Fatalf("una orden no realizada resolvió el reclamo: %s", rec.Estado)
	}
	if _, err := s.CerrarOrden(ctxb, o.ID, ResultadoRealizada, ""); codigo(err) != "orden_cerrada" || http_(err) != 409 {
		t.Fatalf("cerrar dos veces: %v", err)
	}
	// Segunda visita.
	o2, err := s.CrearOrden(ctxb, r.Numero, "obras-1", "Volver a la tarde")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CerrarOrden(ctxb, o2.ID, "", "Bache tapado"); err != nil {
		t.Fatal(err)
	}
	rec, _ = s.ReclamoInterno(ctxb, r.Numero)
	if rec.Estado != ReclamoResuelto {
		t.Fatalf("estado = %s", rec.Estado)
	}
	l, _ := s.ListarOrdenes(ctxb, r.Numero)
	if len(l) != 2 || l[0].Resultado != ResultadoNoRealizada || l[1].Resultado != ResultadoRealizada {
		t.Fatalf("órdenes del reclamo: %+v", l)
	}
}

func TestOrdenes_RechazoConMotivoCancelaOrdenes(t *testing.T) {
	s := nuevaPrueba(t)
	r := reclamoBache(t, s)
	o, _ := s.CrearOrden(ctxb, r.Numero, "obras-1", "")
	if _, err := s.CambiarEstadoReclamo(ctxb, r.Numero, ReclamoRechazado, "Obras", "  "); codigo(err) != "motivo_faltante" || http_(err) != 400 {
		t.Fatalf("rechazo sin motivo: %v", err)
	}
	rec, err := s.CambiarEstadoReclamo(ctxb, r.Numero, ReclamoRechazado, "Obras", "Duplicado de otro reclamo")
	if err != nil || rec.Estado != ReclamoRechazado || !strings.Contains(rec.Historial[len(rec.Historial)-1].Detalle, "Duplicado") {
		t.Fatalf("rechazo: %v %+v", err, rec)
	}
	l, _ := s.ListarOrdenes(ctxb, r.Numero)
	if len(l) != 1 || l[0].Estado != OrdenCancelada {
		t.Fatalf("la orden quedó abierta: %+v", l)
	}
	if _, err := s.CerrarOrden(ctxb, o.ID, ResultadoRealizada, ""); http_(err) != 409 {
		t.Fatalf("cerrar orden de un reclamo rechazado: %v", err)
	}
	if _, err := s.CambiarEstadoReclamo(ctxb, r.Numero, "inventado", "", ""); http_(err) != 400 {
		t.Fatalf("estado inventado: %v", err)
	}
	if _, err := s.ListarReclamos(ctxb, "<b>", ""); http_(err) != 400 {
		t.Fatalf("filtro de estado inventado: %v", err)
	}
}

func TestOrdenes_ReasignarYCerrarEnCarrera(t *testing.T) {
	s := nuevaPrueba(t)
	r, _ := s.CrearReclamo(ctxb, perfil.NuevoReclamo{Categoria: "arbol", Descripcion: "Rama caída", Direccion: "Mitre 5", Vecino: vecina})
	o, _ := s.CrearOrden(ctxb, r.Numero, "verdes-1", "")
	if _, err := s.ReasignarOrden(ctxb, o.ID, "obras-1", ""); codigo(err) != "cuadrilla_de_otra_area" {
		t.Fatalf("reasignar a otra área: %v", err)
	}
	if _, err := s.ReasignarOrden(ctxb, o.ID, "verdes-1", ""); codigo(err) != "misma_cuadrilla" {
		t.Fatalf("reasignar a la misma: %v", err)
	}
	var ok atomic.Int32
	var wg sync.WaitGroup
	for i := range 6 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var err error
			if i%2 == 0 {
				_, err = s.CerrarOrden(ctxb, o.ID, ResultadoRealizada, "listo")
			} else {
				_, err = s.ReasignarOrden(ctxb, o.ID, "verdes-2", "")
			}
			if err == nil {
				ok.Add(1)
			}
		}()
	}
	wg.Wait()
	l, _ := s.ListarOrdenes(ctxb, r.Numero)
	if len(l) != 1 || l[0].Estado != OrdenCerrada {
		t.Fatalf("órdenes: %+v", l)
	}
	// Se cierra una sola vez; a lo sumo una reasignación llega antes.
	if ok.Load() < 1 || ok.Load() > 2 {
		t.Fatalf("operaciones exitosas: %d", ok.Load())
	}
}

func TestGestion_MoverExpedienteYAgenda(t *testing.T) {
	s := nuevaPrueba(t)
	e, err := s.IniciarTramite(ctxb, perfil.NuevoTramite{TramiteID: "poda", Vecino: vecina, Datos: datosPoda})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.MoverExpediente(ctxb, e.Numero, "Espacios verdes", "cualquiera", "x"); http_(err) != 400 {
		t.Fatalf("estado inventado: %v", err)
	}
	if err := s.MoverExpediente(ctxb, e.Numero, "Espacios verdes", "en_revision", ""); codigo(err) != "dato_faltante" {
		t.Fatalf("movimiento sin detalle: %v", err)
	}
	if err := s.MoverExpediente(ctxb, strings.ToLower(e.Numero), "Espacios verdes", "en_revision", "Inspección"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ReservarTurno(ctxb, perfil.NuevaReserva{ServicioID: "licencias", Inicio: "2026-12-15T08:00", Vecino: vecina}); err != nil {
		t.Fatal(err)
	}
	ag, err := s.AgendaDelDia(ctxb, "licencias", "2026-12-15")
	if err != nil || len(ag) != 1 {
		t.Fatalf("agenda: %v %+v", err, ag)
	}
	if _, err := s.AgendaDelDia(ctxb, "licencias", "2026-12-1%"); http_(err) != 400 {
		t.Fatalf("fecha con comodín: %v", err)
	}
}

// ---------- Búsqueda ----------

func TestBusqueda_FrasesDelVecino(t *testing.T) {
	s := nuevaPrueba(t)
	for frase, primero := range map[string]string{
		"se me venció el carnet":            "licencia-conducir-renovacion",
		"quiero abrir un kiosco":            "habilitacion-comercial",
		"pagar la tasa":                     "pago-tasas",
		"me llegó una multa":                "multas-transito",
		"quiero castrar a mi perra":         "castracion",
		"tengo que tirar un colchón":        "residuos-voluminosos",
		"cuándo pasa la basura":             "recoleccion-residuos",
		"quiero construir una pieza":        "permiso-edificacion",
		"LICENCIAS DE CONDUCIR":             "licencia-conducir-original",
		"libre deuda del auto":              "libre-deuda-automotor",
		"el árbol de la vereda":             "poda",
		"quiero vender en la feria":         "feria-emprendedores",
		"renovar nicho del cementerio":      "cementerio-nicho",
		"habilitaciones de comercios":       "habilitacion-comercial",
		"quiero registrar a mi mascota":     "registro-mascota",
		"bromatologia carnet manipular":     "carnet-manipulador",
		"conexión de agua para mi casa":     "conexion-agua",
		"certificado libre deuda tasas":     "libre-deuda",
		"se me vencio el registro":          "licencia-conducir-renovacion",
		"perro":                             "castracion",
		"necesito habilitar mi negocio":     "habilitacion-comercial",
		"boleta de la tasa municipal":       "pago-tasas",
		"permiso para edificar":             "permiso-edificacion",
		"retiro de escombros":               "residuos-voluminosos",
		"me pusieron una fotomulta":         "multas-transito",
		"quiero sacar el carnet de manejar": "licencia-conducir-original",
	} {
		l, err := s.BuscarTramites(ctxb, frase)
		if err != nil {
			t.Fatal(err)
		}
		if len(l) == 0 || l[0].ID != primero {
			var ids []string
			for _, x := range l {
				ids = append(ids, x.ID)
			}
			t.Errorf("%q: primero %v, esperaba %s", frase, ids, primero)
		}
	}
}

func TestBusqueda_SugerenciasSinResultados(t *testing.T) {
	s := nuevaPrueba(t)
	cs := clienteMCP(t, s)
	var out struct {
		Tramites    []perfil.TramiteResumen `json:"tramites"`
		Sugerencias *perfil.Sugerencias     `json:"sugerencias"`
	}
	llamarMCP(t, cs, perfil.HBuscarTramites, map[string]any{"texto": "licensia de condusir"}, &out)
	if len(out.Tramites) == 0 && (out.Sugerencias == nil || len(out.Sugerencias.Tramites) == 0) {
		t.Fatalf("con errores de tipeo no encontró ni sugirió nada: %+v", out)
	}
	out.Sugerencias = nil
	llamarMCP(t, cs, perfil.HBuscarTramites, map[string]any{"texto": "zzzz qqqq"}, &out)
	if len(out.Tramites) != 0 || out.Sugerencias == nil || out.Sugerencias.QueHacer == "" {
		t.Fatalf("sin resultados no hay sugerencias: %+v", out)
	}
}

// ---------- Migraciones ----------

// Una base de la versión 0.1 (sin user_version) se migra sin perder datos:
// números viejos, coordenadas 0,0 y palabras separadas por espacios.
func TestMigracion_DesdeVersion01(t *testing.T) {
	ruta := t.TempDir() + "/vieja.db"
	db, err := sql.Open("sqlite", ruta)
	if err != nil {
		t.Fatal(err)
	}
	esquema, err := archivosMigracion.ReadFile("migraciones/0001_esquema.sql")
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{string(esquema),
		`INSERT INTO tramites(id,nombre,area,palabras) VALUES('poda','Poda de árboles','Espacios verdes','arbol rama poda')`,
		`INSERT INTO categorias_reclamo VALUES('bache','Bache','Obras públicas')`,
		`INSERT INTO reclamos VALUES('REC-2026-000001','bache','Pozo','San Martín 1',0,0,'recibido','Obras públicas','Ana','30123456','','','2026-11-01T10:00:00-03:00')`,
		`INSERT INTO historial_reclamo(numero,fecha,oficina,detalle) VALUES('REC-2026-000001','2026-11-01T10:00:00-03:00','','Reclamo recibido')`,
		`INSERT INTO servicios_turno VALUES('licencias','Licencias','Tránsito','',30,'[1,2,3,4,5]','07:30','12:30',2)`,
		`INSERT INTO turnos(codigo,servicio_id,inicio,nombre,dni,estado,creado) VALUES('TUR-1','licencias','2026-12-15T08:00','A','1111111','reservado','x'),
			('TUR-2','licencias','2026-12-15T08:00','B','2222222','reservado','x')`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	db.Close()

	sem, _ := LeerSemilla("../../semillas/libertador-san-martin.json")
	s, err := Abrir(ruta, sem.Municipio, "")
	if err != nil {
		t.Fatal(err)
	}
	fijar(s, art(2026, 12, 14, 6, 0))
	var v int
	s.db.QueryRow(`PRAGMA user_version`).Scan(&v)
	if v != VersionEsquema() {
		t.Fatalf("user_version = %d, esperaba %d", v, VersionEsquema())
	}
	r, err := s.ConsultarReclamoTitular(ctxb, "rec-2026-000001", perfil.Credencial{DNI: "30123456"})
	if err != nil || r.Lat != nil || r.Lon != nil || r.Actualizado == "" {
		t.Fatalf("reclamo migrado: %v %+v", err, r)
	}
	if l, _ := s.BuscarTramites(ctxb, "ramas"); len(l) != 1 {
		t.Fatalf("palabras viejas: %v", l)
	}
	// Los dos turnos viejos ocupan las dos plazas: no entra un tercero.
	if _, err := s.ReservarTurno(ctxb, perfil.NuevaReserva{ServicioID: "licencias", Inicio: "2026-12-15T08:00", Vecino: vecina}); codigo(err) != "cupo_no_disponible" {
		t.Fatalf("sobreventa sobre turnos migrados: %v", err)
	}
	// Cargar la semilla encima no pisa lo que ya había.
	if err := s.Cargar(ctxb, sem); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ReclamoInterno(ctxb, "REC-2026-000001"); err != nil {
		t.Fatal(err)
	}
	s.Cerrar()

	// Reabrir no vuelve a migrar; una base más nueva que el binario se rechaza.
	s, err = Abrir(ruta, sem.Municipio, "")
	if err != nil {
		t.Fatal(err)
	}
	s.db.Exec(fmt.Sprintf(`PRAGMA user_version = %d`, VersionEsquema()+1))
	s.Cerrar()
	if _, err := Abrir(ruta, sem.Municipio, ""); err == nil {
		t.Fatal("abrió una base de una versión más nueva")
	}
}

func TestDescriptor_DetectaInterfacesOpcionales(t *testing.T) {
	s := nuevaPrueba(t)
	d := perfil.DescriptorDe(s)
	if d.Version != perfil.Version || d.Capacidades["reclamos"] != "1.1" || d.Capacidades["turnos"] != "1.1" {
		t.Fatalf("descriptor: %+v", d)
	}
}
