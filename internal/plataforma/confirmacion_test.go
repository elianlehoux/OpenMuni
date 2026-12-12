package plataforma

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"openmuni/internal/dominio"
	"openmuni/internal/perfil"
)

// errorMCP devuelve el error estructurado de una herramienta.
func errorMCP(t *testing.T, res *mcp.CallToolResult) perfil.ErrorHerramienta {
	t.Helper()
	if !res.IsError {
		t.Fatalf("esperaba un error y la herramienta respondió bien: %v", res.StructuredContent)
	}
	var e perfil.ErrorHerramienta
	b, _ := json.Marshal(res.StructuredContent)
	if err := json.Unmarshal(b, &e); err != nil || e.Codigo == "" {
		// Algunos clientes solo ven el texto: tiene que ser el mismo JSON.
		if err := json.Unmarshal([]byte(texto(res)), &e); err != nil {
			t.Fatalf("error sin estructura: %s", texto(res))
		}
	}
	if e.QueHacer == "" {
		t.Errorf("el error %q no dice qué hacer", e.Codigo)
	}
	return e
}

func datosExpediente(t *testing.T, s *Store, numero string) map[string]string {
	t.Helper()
	var crudo string
	if err := s.db.QueryRow(`SELECT datos FROM expedientes WHERE numero=?`, numero).Scan(&crudo); err != nil {
		t.Fatal(err)
	}
	d := map[string]string{}
	if err := json.Unmarshal([]byte(crudo), &d); err != nil {
		t.Fatal(err)
	}
	return d
}

func errDominio(err error) *dominio.Error { return dominio.Como(err) }

func campoDe(err error) string {
	if e := dominio.Como(err); e != nil {
		return e.Campo
	}
	return ""
}

func contarFilas(t *testing.T, s *Store, tabla string) int {
	t.Helper()
	var n int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM ` + tabla).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func reclamoBase() map[string]any {
	return map[string]any{"categoria": "bache", "descripcion": "Pozo grande frente a la escuela", "direccion": "San Martín 300",
		"vecino": map[string]any{"nombre": "Ana Pérez", "dni": "30.123.456"}}
}

type salidaReclamo struct {
	RequiereConfirmacion bool            `json:"requiere_confirmacion"`
	Resumen              string          `json:"resumen"`
	Token                string          `json:"token_confirmacion"`
	QueHacer             string          `json:"que_hacer"`
	Reclamo              *perfil.Reclamo `json:"reclamo"`
}

func TestConfirmacion_VistaPreviaNoEscribeYDaToken(t *testing.T) {
	s := nuevaPrueba(t)
	cs := clienteMCP(t, s)
	var v salidaReclamo
	llamarMCP(t, cs, perfil.HCrearReclamo, reclamoBase(), &v)
	if !v.RequiereConfirmacion || v.Token == "" || v.Reclamo != nil {
		t.Fatalf("vista previa inesperada: %+v", v)
	}
	if !strings.Contains(v.Resumen, "San Martín 300") || !strings.Contains(v.Resumen, "30.1**.**6") {
		t.Errorf("el resumen no describe el pedido en lenguaje claro: %q", v.Resumen)
	}
	if n := contarFilas(t, s, "reclamos"); n != 0 {
		t.Fatalf("la vista previa escribió %d reclamos", n)
	}
}

func TestConfirmacion_ConfirmadoSinTokenNoAlcanza(t *testing.T) {
	s := nuevaPrueba(t)
	cs := clienteMCP(t, s)
	args := reclamoBase()
	args["confirmado"] = true
	var v salidaReclamo
	llamarMCP(t, cs, perfil.HCrearReclamo, args, &v)
	if !v.RequiereConfirmacion || v.Token == "" || v.Reclamo != nil || !strings.Contains(v.QueHacer, "token_confirmacion") {
		t.Fatalf("confirmado=true sin token tiene que devolver el resumen y un token: %+v", v)
	}
	if n := contarFilas(t, s, "reclamos"); n != 0 {
		t.Fatalf("se escribieron %d reclamos sin token", n)
	}
}

func TestConfirmacion_TokenAtadoALosDatos(t *testing.T) {
	s := nuevaPrueba(t)
	cs := clienteMCP(t, s)
	var v salidaReclamo
	llamarMCP(t, cs, perfil.HCrearReclamo, reclamoBase(), &v)

	// El modelo cambia la dirección después de que el vecino vio el resumen.
	otro := reclamoBase()
	otro["direccion"] = "Otra calle 999"
	otro["token_confirmacion"] = v.Token
	if e := errorMCP(t, llamarMCP(t, cs, perfil.HCrearReclamo, otro, nil)); e.Codigo != "confirmacion_no_coincide" {
		t.Fatalf("código = %q", e.Codigo)
	}
	// El token tampoco sirve para otra herramienta.
	turno := map[string]any{"servicio_id": "licencias", "inicio": "2026-12-15T08:00",
		"vecino": map[string]any{"nombre": "Ana Pérez", "dni": "30123456"}, "token_confirmacion": v.Token}
	if e := errorMCP(t, llamarMCP(t, cs, perfil.HReservarTurno, turno, nil)); e.Codigo != "confirmacion_no_coincide" {
		t.Fatalf("código = %q", e.Codigo)
	}
	// Con los mismos datos (el DNI puede venir escrito distinto) sí.
	igual := reclamoBase()
	igual["vecino"] = map[string]any{"nombre": "Ana  Pérez", "dni": "30123456"}
	igual["token_confirmacion"] = v.Token
	var hecho salidaReclamo
	llamarMCP(t, cs, perfil.HCrearReclamo, igual, &hecho)
	if hecho.Reclamo == nil || hecho.Reclamo.Direccion != "San Martín 300" || hecho.Reclamo.ClaveSeguimiento == "" {
		t.Fatalf("no se cargó lo que el vecino confirmó: %+v", hecho)
	}
}

func TestConfirmacion_UnSoloUsoYVencimiento(t *testing.T) {
	s := nuevaPrueba(t)
	cs := clienteMCP(t, s)
	var v salidaReclamo
	llamarMCP(t, cs, perfil.HCrearReclamo, reclamoBase(), &v)
	args := reclamoBase()
	args["token_confirmacion"] = v.Token
	llamarMCP(t, cs, perfil.HCrearReclamo, args, nil)
	if e := errorMCP(t, llamarMCP(t, cs, perfil.HCrearReclamo, args, nil)); e.Codigo != "confirmacion_usada" {
		t.Fatalf("segundo uso del token: código = %q", e.Codigo)
	}
	if n := contarFilas(t, s, "reclamos"); n != 1 {
		t.Fatalf("hay %d reclamos", n)
	}

	llamarMCP(t, cs, perfil.HCrearReclamo, reclamoBase(), &v)
	fijar(s, time.Date(2026, 12, 14, 9, 11, 0, 0, time.UTC)) // 11 minutos después
	args["token_confirmacion"] = v.Token
	if e := errorMCP(t, llamarMCP(t, cs, perfil.HCrearReclamo, args, nil)); e.Codigo != "confirmacion_vencida" {
		t.Fatalf("token vencido: código = %q", e.Codigo)
	}
}

func TestConfirmacion_Idempotencia(t *testing.T) {
	s := nuevaPrueba(t)
	cs := clienteMCP(t, s)
	args := reclamoBase()
	args["clave_idempotencia"] = "pedido-123"
	var v salidaReclamo
	llamarMCP(t, cs, perfil.HCrearReclamo, args, &v)
	args["token_confirmacion"] = v.Token
	var a, b salidaReclamo
	llamarMCP(t, cs, perfil.HCrearReclamo, args, &a) // la respuesta se perdió
	llamarMCP(t, cs, perfil.HCrearReclamo, args, &b) // el cliente reintenta igual
	if a.Reclamo == nil || b.Reclamo == nil || a.Reclamo.Numero != b.Reclamo.Numero {
		t.Fatalf("el reintento no devolvió el mismo reclamo: %+v %+v", a.Reclamo, b.Reclamo)
	}
	if n := contarFilas(t, s, "reclamos"); n != 1 {
		t.Fatalf("el reintento duplicó: %d reclamos", n)
	}

	// En el Store (REST, otra réplica): misma clave y mismos datos, mismo
	// resultado; misma clave con otros datos, conflicto.
	in := perfil.NuevoReclamo{Categoria: "luminaria", Descripcion: "Sin luz", Direccion: "Belgrano 10", Vecino: vecina, ClaveIdempotencia: "k1"}
	r1, err1 := s.CrearReclamo(ctxb, in)
	r2, err2 := s.CrearReclamo(ctxb, in)
	if err1 != nil || err2 != nil || r1.Numero != r2.Numero || r1.ClaveSeguimiento != r2.ClaveSeguimiento {
		t.Fatalf("idempotencia del Store: %v %v %s %s", err1, err2, r1.Numero, r2.Numero)
	}
	in.Direccion = "Belgrano 20"
	if _, err := s.CrearReclamo(ctxb, in); errDominio(err) == nil || errDominio(err).Codigo != "clave_idempotencia_reusada" {
		t.Fatalf("misma clave con otros datos: %v", err)
	}
	tr := perfil.NuevaReserva{ServicioID: "licencias", Inicio: "2026-12-15T08:00", Vecino: vecina, ClaveIdempotencia: "t1"}
	t1, err1 := s.ReservarTurno(ctxb, tr)
	t2, err2 := s.ReservarTurno(ctxb, tr)
	if err1 != nil || err2 != nil || t1.Codigo != t2.Codigo {
		t.Fatalf("idempotencia del turno: %v %v", err1, err2)
	}
}

// Dos réplicas con la misma clave de confirmación sobre la misma base: el
// token de una sirve en la otra, una sola vez.
func TestConfirmacion_EntreReplicas(t *testing.T) {
	sem, _ := LeerSemilla("../../semillas/libertador-san-martin.json")
	ruta := t.TempDir() + "/muni.db"
	clave := []byte(strings.Repeat("k", 32))
	var sesiones []*mcp.ClientSession
	for i := range 2 {
		s, err := Abrir(ruta, sem.Municipio, "")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { s.Cerrar() })
		fijar(s, art(2026, 12, 14, 6, 0))
		if i == 0 {
			if err := s.Cargar(ctxb, sem); err != nil {
				t.Fatal(err)
			}
		}
		ts, tc := mcp.NewInMemoryTransports()
		if _, err := perfil.NuevoServidorCon(s, "replica", perfil.Opciones{ClaveConfirmacion: clave}).Connect(ctxb, ts, nil); err != nil {
			t.Fatal(err)
		}
		cs, err := mcp.NewClient(&mcp.Implementation{Name: "prueba"}, nil).Connect(ctxb, tc, nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { cs.Close() })
		sesiones = append(sesiones, cs)
	}
	var v salidaReclamo
	llamarMCP(t, sesiones[0], perfil.HCrearReclamo, reclamoBase(), &v)
	args := reclamoBase()
	args["token_confirmacion"] = v.Token
	var hecho salidaReclamo
	llamarMCP(t, sesiones[1], perfil.HCrearReclamo, args, &hecho)
	if hecho.Reclamo == nil {
		t.Fatal("la otra réplica no aceptó el token")
	}
	if e := errorMCP(t, llamarMCP(t, sesiones[0], perfil.HCrearReclamo, args, nil)); e.Codigo != "confirmacion_usada" {
		t.Fatalf("el token se usó dos veces entre réplicas: %q", e.Codigo)
	}
}

func TestSeguimiento_ReclamoPublicoYTitular(t *testing.T) {
	s := nuevaPrueba(t)
	cs := clienteMCP(t, s)
	var hecho salidaReclamo
	confirmarMCP(t, cs, perfil.HCrearReclamo, reclamoBase(), &hecho)
	if hecho.Reclamo == nil {
		t.Fatal("no se cargó")
	}
	num, clave := hecho.Reclamo.Numero, hecho.Reclamo.ClaveSeguimiento

	var pub perfil.Reclamo
	llamarMCP(t, cs, perfil.HConsultarReclamo, map[string]any{"numero": num}, &pub)
	if pub.Estado != ReclamoRecibido || pub.Categoria == "" || pub.Creado == "" || pub.Direccion != "" || pub.Descripcion != "" || len(pub.Historial) != 0 {
		t.Fatalf("con solo el número se ve de más: %+v", pub)
	}
	for _, cred := range []map[string]any{{"clave_seguimiento": strings.ToLower(clave)}, {"dni": "30123456"}} {
		cred["numero"] = num
		var r perfil.Reclamo
		llamarMCP(t, cs, perfil.HConsultarReclamo, cred, &r)
		if r.Direccion != "San Martín 300" || len(r.Historial) == 0 || r.Vista != perfil.VistaTitular {
			t.Fatalf("el titular no ve el detalle con %v: %+v", cred, r)
		}
	}
	// Cinco claves equivocadas bloquean ese número un rato, aun con la buena.
	for range 5 {
		if e := errorMCP(t, llamarMCP(t, cs, perfil.HConsultarReclamo, map[string]any{"numero": num, "dni": "99999999"}, nil)); e.Codigo != "no_encontrado" {
			t.Fatalf("código = %q", e.Codigo)
		}
	}
	if e := errorMCP(t, llamarMCP(t, cs, perfil.HConsultarReclamo, map[string]any{"numero": num, "clave_seguimiento": clave}, nil)); e.Codigo != "demasiados_intentos" {
		t.Fatalf("sin límite de intentos: %q", e.Codigo)
	}
	fijar(s, time.Date(2026, 12, 14, 9, 16, 0, 0, time.UTC))
	llamarMCP(t, cs, perfil.HConsultarReclamo, map[string]any{"numero": num, "clave_seguimiento": clave}, nil)
}

func TestSeguimiento_ExpedienteConDNIOClave(t *testing.T) {
	s := nuevaPrueba(t)
	cs := clienteMCP(t, s)
	var out struct {
		Expediente *perfil.Expediente `json:"expediente"`
	}
	confirmarMCP(t, cs, perfil.HIniciarTramite, map[string]any{"tramite_id": "habilitacion-comercial",
		"datos":  map[string]any{"rubro": "Kiosco", "domicilio_local": "Urquiza 50", "cuit": "20 30123456 3", "extra": "x"},
		"vecino": map[string]any{"nombre": "Ana", "dni": "30123456"}}, &out)
	if out.Expediente == nil || out.Expediente.ClaveSeguimiento == "" {
		t.Fatalf("no se inició: %+v", out)
	}
	num := out.Expediente.Numero
	if e := errorMCP(t, llamarMCP(t, cs, perfil.HConsultarExpediente, map[string]any{"numero": num}, nil)); e.Codigo != "credencial_faltante" {
		t.Fatalf("sin credencial: %q", e.Codigo)
	}
	for _, cred := range []map[string]any{{"dni": "30.123.456"}, {"clave_seguimiento": out.Expediente.ClaveSeguimiento}} {
		cred["numero"] = num
		var e perfil.Expediente
		if res := llamarMCP(t, cs, perfil.HConsultarExpediente, cred, &e); res.IsError || e.Numero != num {
			t.Fatalf("con %v: %s", cred, texto(res))
		}
	}
	if d := datosExpediente(t, s, num); d["cuit"] != "20-30123456-3" || d["extra"] != "" {
		t.Fatalf("datos del formulario sin normalizar o con campos no declarados: %v", d)
	}
}

func TestValidacion_FormularioPorTipo(t *testing.T) {
	s := nuevaPrueba(t)
	casos := []struct {
		tramite string
		datos   map[string]string
		campo   string
	}{
		{"habilitacion-comercial", map[string]string{"rubro": "Kiosco", "domicilio_local": "Urquiza 50", "cuit": "20-30123456-2"}, "datos.cuit"},
		{"libre-deuda-automotor", map[string]string{"patente": "ABC 12"}, "datos.patente"},
		{"libre-deuda-automotor", map[string]string{"patente": "AB123CD", "email": "ana@"}, "datos.email"},
		{"poda", map[string]string{}, "datos.domicilio"},
	}
	for _, c := range casos {
		_, err := s.IniciarTramite(ctxb, perfil.NuevoTramite{TramiteID: c.tramite, Datos: c.datos, Vecino: vecina})
		if e := errDominio(err); e == nil || e.Campo != c.campo || e.HTTP() != 400 {
			t.Errorf("%s %v: %v (campo %q)", c.tramite, c.datos, err, campoDe(err))
		}
	}
	ok, err := s.IniciarTramite(ctxb, perfil.NuevoTramite{TramiteID: "libre-deuda-automotor",
		Datos: map[string]string{"patente": "ab 123 cd"}, Vecino: vecina})
	if err != nil {
		t.Fatal(err)
	}
	if d := datosExpediente(t, s, ok.Numero); d["patente"] != "AB123CD" {
		t.Fatalf("patente Mercosur: %v", d)
	}
}
