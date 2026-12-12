package plataforma

import (
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"openmuni/internal/perfil"
)

// Centro de Libertador San Martín (aproximado) y desplazamientos en grados
// de latitud: 0,0009° ≈ 100 m.
const (
	latCentro = -32.0712
	lonCentro = -60.4597
)

type salidaRec struct {
	Token     string                  `json:"token_confirmacion"`
	Reclamo   *perfil.Reclamo         `json:"reclamo"`
	Similares []perfil.ReclamoSimilar `json:"similares"`
}

// reclamoMCP carga un reclamo en dos pasos y devuelve número y clave.
func reclamoMCP(t *testing.T, cs *mcp.ClientSession, args map[string]any) perfil.Reclamo {
	t.Helper()
	var out salidaRec
	if res := confirmarMCP(t, cs, perfil.HCrearReclamo, args, &out); res.IsError || out.Reclamo == nil {
		t.Fatalf("crear_reclamo: %s", texto(res))
	}
	return *out.Reclamo
}

func argsBache(desc, dir string, lat float64, v map[string]any) map[string]any {
	return map[string]any{"categoria": "bache", "descripcion": desc, "direccion": dir, "lat": lat, "lon": lonCentro, "vecino": v}
}

func TestReclamos_DuplicadosPorDistanciaYSumarse(t *testing.T) {
	s := nuevaPrueba(t)
	cs := clienteMCP(t, s)
	ana := map[string]any{"nombre": "Ana Pérez", "dni": "30123456"}
	r := reclamoMCP(t, cs, argsBache("Pozo grande frente a la plaza", "Calle Principal 100", latCentro, ana))
	if r.Canal != CanalAsistente || r.PlazoDiasHabiles != 15 || r.FechaEstimada == "" {
		t.Fatalf("canal, plazo y fecha estimada: %+v", r.ReclamoExtendido)
	}

	// A unos 100 m, misma categoría: la vista previa lo muestra como similar.
	var cerca salidaRec
	llamarMCP(t, cs, perfil.HCrearReclamo, argsBache("Bache en la esquina", "Calle del Parque 20", latCentro+0.0009,
		map[string]any{"nombre": "Beto Gómez", "dni": "28111222"}), &cerca)
	if len(cerca.Similares) != 1 || cerca.Similares[0].Numero != r.Numero || cerca.Similares[0].DistanciaM == nil ||
		*cerca.Similares[0].DistanciaM < 80 || *cerca.Similares[0].DistanciaM > 120 {
		t.Fatalf("a 100 m tendría que aparecer como similar: %+v", cerca.Similares)
	}
	if cerca.Similares[0].Direccion != "Calle Principal al 100" {
		t.Fatalf("del reclamo de otro vecino se ve solo la cuadra: %q", cerca.Similares[0].Direccion)
	}
	// A unos 300 m no es el mismo problema.
	var lejos salidaRec
	llamarMCP(t, cs, perfil.HCrearReclamo, argsBache("Bache", "Avenida de Acceso 900", latCentro+0.0027, ana), &lejos)
	if len(lejos.Similares) != 0 {
		t.Fatalf("a 300 m no tiene que haber similares: %+v", lejos.Similares)
	}
	// Sin coordenadas, la misma dirección (con otra escritura) también cuenta.
	var misma salidaRec
	llamarMCP(t, cs, perfil.HCrearReclamo, map[string]any{"categoria": "bache", "descripcion": "Pozo", "direccion": "calle principal 100",
		"vecino": ana}, &misma)
	if len(misma.Similares) != 1 {
		t.Fatalf("misma dirección: %+v", misma.Similares)
	}
	// Otra categoría en el mismo lugar no es duplicado.
	var otra salidaRec
	llamarMCP(t, cs, perfil.HCrearReclamo, map[string]any{"categoria": "luminaria", "descripcion": "Luz apagada", "direccion": "Calle Principal 100",
		"lat": latCentro, "lon": lonCentro, "vecino": ana}, &otra)
	if len(otra.Similares) != 0 {
		t.Fatalf("otra categoría: %+v", otra.Similares)
	}

	// Beto se suma en dos pasos: la vista previa no suma.
	beto := map[string]any{"numero": r.Numero, "vecino": map[string]any{"nombre": "Beto Gómez", "dni": "28.111.222"}}
	var vista salidaRec
	llamarMCP(t, cs, perfil.HSumarseReclamo, beto, &vista)
	if vista.Token == "" || vista.Reclamo != nil {
		t.Fatalf("la vista previa de sumarse no tiene que sumar: %+v", vista)
	}
	var sumado salidaRec
	if res := confirmarMCP(t, cs, perfil.HSumarseReclamo, beto, &sumado); res.IsError || sumado.Reclamo == nil || sumado.Reclamo.Adherentes != 1 {
		t.Fatalf("sumarse: %s", texto(res))
	}
	if sumado.Reclamo.Direccion != "" || sumado.Reclamo.Descripcion != "" || sumado.Reclamo.ClaveSeguimiento != "" {
		t.Fatalf("quien se suma ve solo la vista pública: %+v", sumado.Reclamo)
	}
	// Ni dos veces, ni el titular.
	delete(beto, "token_confirmacion")
	if e := errorMCP(t, llamarMCP(t, cs, perfil.HSumarseReclamo, beto, nil)); e.Codigo != "ya_sumado" {
		t.Fatalf("sumarse dos veces: %+v", e)
	}
	if e := errorMCP(t, llamarMCP(t, cs, perfil.HSumarseReclamo, map[string]any{"numero": r.Numero, "vecino": ana}, nil)); e.Codigo != "ya_sumado" {
		t.Fatalf("el titular no se suma a su propio reclamo: %+v", e)
	}
	// Un reclamo cerrado no suma adherentes.
	resolver(t, s, r.Numero)
	if e := errorMCP(t, llamarMCP(t, cs, perfil.HSumarseReclamo, map[string]any{"numero": r.Numero,
		"vecino": map[string]any{"nombre": "Caro", "dni": "33444555"}}, nil)); e.Codigo != "reclamo_cerrado" {
		t.Fatalf("sumarse a un cerrado: %+v", e)
	}
}

func TestReclamos_ReabrirYCalificar(t *testing.T) {
	s := nuevaPrueba(t)
	cs := clienteMCP(t, s)
	r := reclamoMCP(t, cs, argsBache("Pozo", "Calle Principal 300", latCentro, map[string]any{"nombre": "Ana Pérez", "dni": "30123456"}))
	cred := map[string]any{"numero": r.Numero, "clave_seguimiento": r.ClaveSeguimiento}

	// Abierto: ni se reabre ni se califica.
	if e := errorMCP(t, llamarMCP(t, cs, perfil.HReabrirReclamo, con(cred, "motivo", "Sigue el pozo"), nil)); e.Codigo != "reclamo_abierto" {
		t.Fatalf("reabrir abierto: %+v", e)
	}
	if e := errorMCP(t, llamarMCP(t, cs, perfil.HCalificarReclamo, con(cred, "puntaje", 4), nil)); e.Codigo != "reclamo_abierto" {
		t.Fatalf("calificar abierto: %+v", e)
	}
	resolver(t, s, r.Numero)
	// Con otra clave: la misma respuesta que un número inexistente.
	if e := errorMCP(t, llamarMCP(t, cs, perfil.HReabrirReclamo, map[string]any{"numero": r.Numero, "clave_seguimiento": "AAAA-AAAA-AAAA",
		"motivo": "Sigue"}, nil)); e.Codigo != "no_encontrado" {
		t.Fatalf("reabrir con otra clave: %+v", e)
	}
	var det perfil.Reclamo
	llamarMCP(t, cs, perfil.HConsultarReclamo, cred, &det)
	if det.SePuedeReabrir == "" {
		t.Fatalf("un reclamo resuelto dice hasta cuándo se puede reabrir: %+v", det.ReclamoExtendido)
	}

	// Dentro de los 15 días: se reabre en dos pasos.
	s.FijarReloj(func() time.Time { return time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC) })
	var re salidaRec
	if res := confirmarMCP(t, cs, perfil.HReabrirReclamo, con(cred, "motivo", "El pozo volvió a abrirse"), &re); res.IsError || re.Reclamo == nil {
		t.Fatalf("reabrir: %s", texto(res))
	}
	if re.Reclamo.Estado != ReclamoRecibido || re.Reclamo.Reaperturas != 1 || re.Reclamo.SePuedeReabrir != "" {
		t.Fatalf("reabierto: %+v", re.Reclamo)
	}

	// Se vuelve a cerrar y pasan 16 días: fuera de plazo.
	resolver(t, s, r.Numero)
	s.FijarReloj(func() time.Time { return time.Date(2027, 1, 6, 12, 0, 0, 0, time.UTC) })
	if e := errorMCP(t, llamarMCP(t, cs, perfil.HReabrirReclamo, con(cred, "motivo", "Otra vez"), nil)); e.Codigo != "fuera_de_plazo" {
		t.Fatalf("reabrir fuera de plazo: %+v", e)
	}

	// Calificar: de 1 a 5, una sola vez, y solo el titular.
	if e := errorMCP(t, llamarMCP(t, cs, perfil.HCalificarReclamo, con(cred, "puntaje", 6), nil)); e.Campo != "puntaje" {
		t.Fatalf("puntaje 6: %+v", e)
	}
	var cal salidaRec
	if res := confirmarMCP(t, cs, perfil.HCalificarReclamo, con(con(cred, "puntaje", 4), "comentario", "Tardaron pero quedó bien"), &cal); res.IsError ||
		cal.Reclamo == nil || cal.Reclamo.Calificacion != 4 {
		t.Fatalf("calificar: %s", texto(res))
	}
	if e := errorMCP(t, llamarMCP(t, cs, perfil.HCalificarReclamo, con(cred, "puntaje", 1), nil)); e.Codigo != "ya_calificado" {
		t.Fatalf("calificar dos veces: %+v", e)
	}
}

func TestReclamos_DerivadosFotosYUnion(t *testing.T) {
	s := nuevaPrueba(t)
	cs := clienteMCP(t, s)
	ana := map[string]any{"nombre": "Ana Pérez", "dni": "30123456"}

	// La categoría derivada no carga nada y dice a quién ir.
	e := errorMCP(t, llamarMCP(t, cs, perfil.HCrearReclamo, map[string]any{"categoria": "luz-domiciliaria", "descripcion": "Sin luz",
		"direccion": "Calle Principal 1", "vecino": ana}, nil))
	if e.Codigo != "reclamo_derivado" || !strings.Contains(e.QueHacer, "0800") {
		t.Fatalf("derivado: %+v", e)
	}
	// Fotos: solo https y hasta tres.
	args := argsBache("Pozo", "Calle Principal 400", latCentro, ana)
	args["fotos"] = []string{"http://fotos.example.com/1.jpg"}
	if e := errorMCP(t, llamarMCP(t, cs, perfil.HCrearReclamo, args, nil)); !strings.HasPrefix(e.Campo, "fotos") {
		t.Fatalf("foto sin https: %+v", e)
	}
	args["fotos"] = []string{"https://f.example.com/1.jpg", "https://f.example.com/2.jpg", "https://f.example.com/3.jpg", "https://f.example.com/4.jpg"}
	if e := errorMCP(t, llamarMCP(t, cs, perfil.HCrearReclamo, args, nil)); !strings.HasPrefix(e.Campo, "fotos") {
		t.Fatalf("cuatro fotos: %+v", e)
	}
	args["fotos"] = []string{"https://f.example.com/1.jpg"}
	principal := reclamoMCP(t, cs, args)
	if len(principal.Fotos) != 1 {
		t.Fatalf("fotos: %+v", principal.Fotos)
	}

	// Gestión une un duplicado: el titular del duplicado pasa a adherente.
	dup := reclamoMCP(t, cs, argsBache("Pozo enorme", "Calle Principal 410", latCentro+0.0001,
		map[string]any{"nombre": "Beto", "dni": "28111222", "email": "beto@example.com", "acepta_avisos": true}))
	u, err := s.UnirReclamos(ctxb, principal.Numero, dup.Numero, "Obras públicas")
	if err != nil || u.Adherentes != 1 {
		t.Fatalf("unir: %v %+v", err, u)
	}
	var pub perfil.Reclamo
	llamarMCP(t, cs, perfil.HConsultarReclamo, map[string]any{"numero": dup.Numero}, &pub)
	if pub.Estado != ReclamoRechazado || pub.DuplicadoDe != principal.Numero {
		t.Fatalf("el duplicado apunta al principal: %+v", pub)
	}
	if _, err := s.UnirReclamos(ctxb, principal.Numero, principal.Numero, "Obras públicas"); err == nil {
		t.Fatal("un reclamo no se une consigo mismo")
	}
	if avisos, _ := s.AvisosDe(ctxb, dup.Numero); len(avisos) != 1 {
		t.Fatalf("al titular del duplicado se le avisa: %+v", avisos)
	}
}

// con agrega un argumento a una copia.
func con(args map[string]any, k string, v any) map[string]any {
	out := map[string]any{k: v}
	for kk, vv := range args {
		if kk != k {
			out[kk] = vv
		}
	}
	return out
}

// resolver lleva un reclamo por el flujo de gestión hasta resuelto.
func resolver(t *testing.T, s *Store, numero string) {
	t.Helper()
	for _, e := range []string{ReclamoAsignado, ReclamoEnCurso, ReclamoResuelto} {
		if _, err := s.CambiarEstadoReclamo(ctxb, numero, e, "Obras públicas", "Avance de prueba"); err != nil {
			t.Fatalf("%s: %v", e, err)
		}
	}
}
