package router_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"openmuni/internal/plataforma"
	"openmuni/internal/router"
)

// levantar arranca una plataforma OpenMuni en memoria y devuelve la URL de su MCP.
func levantar(t *testing.T, semilla string) string {
	t.Helper()
	sem, err := plataforma.LeerSemilla("../../semillas/" + semilla)
	if err != nil {
		t.Fatal(err)
	}
	s, err := plataforma.Abrir(":memory:", sem.Municipio, "")
	if err != nil {
		t.Fatal(err)
	}
	s.FijarReloj(func() time.Time { return time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC) })
	if err := s.Cargar(context.Background(), sem); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(plataforma.API(s, ""))
	t.Cleanup(func() { srv.Close(); s.Cerrar() })
	return srv.URL + "/mcp"
}

func conectar(t *testing.T) *mcp.ClientSession {
	t.Helper()
	caido := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { http.Error(w, "caído", 503) }))
	t.Cleanup(caido.Close)
	reg, err := router.NuevoRegistro(
		router.Organismo{ID: "libertador-san-martin", Nombre: "Libertador San Martín", Nivel: router.Municipal, Provincia: "Entre Ríos", Localidades: []string{"Libertador San Martín"}, MCP: levantar(t, "libertador-san-martin.json")},
		router.Organismo{ID: "pueblo-caido", Nombre: "Pueblo Caído", Nivel: router.Municipal, Provincia: "Entre Ríos", Localidades: []string{"Pueblo Caído"}, MCP: caido.URL},
		router.Organismo{ID: "provincia-entre-rios", Nombre: "Entre Ríos", Nivel: router.Provincial, Provincia: "Entre Ríos", MCP: levantar(t, "provincia-entre-rios.json")},
		router.Organismo{ID: "nacional", Nombre: "Nacional", Nivel: router.Nacional, MCP: levantar(t, "nacional.json"), Bloqueadas: []string{"iniciar_tramite"}},
	)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	r := router.Nuevo(reg, router.Opciones{TimeoutOrganismo: 2 * time.Second})
	t.Cleanup(r.Cerrar)
	srv, err := r.Servidor(ctx)
	if err != nil {
		t.Fatal(err)
	}
	ts, tc := mcp.NewInMemoryTransports()
	if _, err := srv.Connect(ctx, ts, nil); err != nil {
		t.Fatal(err)
	}
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "prueba"}, nil).Connect(ctx, tc, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cs.Close() })
	return cs
}

func llamar(t *testing.T, cs *mcp.ClientSession, nombre string, args map[string]any, out any) *mcp.CallToolResult {
	t.Helper()
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: nombre, Arguments: args})
	if err != nil {
		t.Fatalf("%s: %v", nombre, err)
	}
	if out != nil && !res.IsError {
		b, _ := json.Marshal(res.StructuredContent)
		if err := json.Unmarshal(b, out); err != nil {
			t.Fatal(err)
		}
	}
	return res
}

func TestCascadaPorLocalidad(t *testing.T) {
	cs := conectar(t)
	var out struct {
		Organismos []struct{ ID, Nivel string } `json:"organismos"`
	}
	llamar(t, cs, "ubicar_vecino", map[string]any{"localidad": "libertador san martin"}, &out)
	var ids []string
	for _, o := range out.Organismos {
		ids = append(ids, o.ID)
	}
	if got := strings.Join(ids, ","); got != "libertador-san-martin,provincia-entre-rios,nacional" {
		t.Fatalf("cascada = %s", got)
	}
}

func TestBusquedaEnParaleloToleraCaidas(t *testing.T) {
	cs := conectar(t)
	var out struct {
		Resultados []struct {
			Organismo string
			Datos     struct {
				Tramites []struct{ ID, Organismo string }
			} `json:"datos_del_organismo"`
		} `json:"resultados"`
		SinRespuesta []string `json:"sin_respuesta"`
	}
	llamar(t, cs, "buscar_tramites", map[string]any{"texto": "licencia"}, &out)
	if len(out.Resultados) != 2 || out.Resultados[0].Organismo != "libertador-san-martin" || out.Resultados[1].Organismo != "provincia-entre-rios" {
		t.Fatalf("resultados = %+v", out.Resultados)
	}
	if out.Resultados[0].Datos.Tramites[0].Organismo != "libertador-san-martin" {
		t.Fatal("cada trámite tiene que decir de qué organismo es")
	}
	if len(out.SinRespuesta) != 1 || out.SinRespuesta[0] != "Pueblo Caído" {
		t.Fatalf("sin_respuesta = %v", out.SinRespuesta)
	}
}

// tokenDe saca el token_confirmacion de una vista previa ruteada.
func tokenDe(t *testing.T, res *mcp.CallToolResult) string {
	t.Helper()
	if res.IsError {
		t.Fatalf("la vista previa falló: %v", res.Content)
	}
	var env struct {
		Datos struct {
			RequiereConfirmacion bool   `json:"requiere_confirmacion"`
			Token                string `json:"token_confirmacion"`
		} `json:"datos_del_organismo"`
	}
	b, _ := json.Marshal(res.StructuredContent)
	if err := json.Unmarshal(b, &env); err != nil {
		t.Fatal(err)
	}
	if !env.Datos.RequiereConfirmacion || env.Datos.Token == "" {
		t.Fatalf("la vista previa no trajo token_confirmacion: %s", b)
	}
	return env.Datos.Token
}

func TestReclamoRuteadoConConfirmacion(t *testing.T) {
	cs := conectar(t)
	args := map[string]any{
		"organismo": "libertador-san-martin", "categoria": "bache", "descripcion": "Pozo grande en la calle",
		"direccion": "San Martín 300", "vecino": map[string]any{"nombre": "Ana Pérez", "dni": "30123456"},
	}
	type salida struct {
		Datos struct {
			RequiereConfirmacion bool   `json:"requiere_confirmacion"`
			Token                string `json:"token_confirmacion"`
			Reclamo              *struct {
				Numero           string `json:"numero"`
				ClaveSeguimiento string `json:"clave_seguimiento"`
			} `json:"reclamo"`
		} `json:"datos_del_organismo"`
	}
	var vista salida
	res := llamar(t, cs, "crear_reclamo", args, &vista)
	if !vista.Datos.RequiereConfirmacion || vista.Datos.Reclamo != nil {
		t.Fatal("sin confirmar no tiene que cargar nada")
	}
	tok := tokenDe(t, res)

	// confirmado=true sin token ya no alcanza: vuelve otro resumen.
	args["confirmado"] = true
	var otra salida
	llamar(t, cs, "crear_reclamo", args, &otra)
	if !otra.Datos.RequiereConfirmacion || otra.Datos.Reclamo != nil {
		t.Fatal("confirmado=true sin token no tiene que cargar nada")
	}

	args["token_confirmacion"] = tok
	var hecho salida
	llamar(t, cs, "crear_reclamo", args, &hecho)
	r := hecho.Datos.Reclamo
	if r == nil || !strings.HasPrefix(r.Numero, "REC-") || r.ClaveSeguimiento == "" {
		t.Fatalf("no se cargó: %+v", hecho)
	}

	// Repetir la misma confirmación (por ejemplo tras un corte) no duplica:
	// el router deriva la clave de idempotencia del token.
	var otraVez salida
	llamar(t, cs, "crear_reclamo", args, &otraVez)
	if otraVez.Datos.Reclamo == nil || otraVez.Datos.Reclamo.Numero != r.Numero {
		t.Fatalf("repetir la confirmación tiene que devolver el mismo reclamo: %+v", otraVez)
	}

	// Con solo el número: vista pública, sin dirección.
	var pub struct {
		Datos struct{ Estado, Direccion, Descripcion string } `json:"datos_del_organismo"`
	}
	llamar(t, cs, "consultar_reclamo", map[string]any{"organismo": "libertador-san-martin", "numero": r.Numero}, &pub)
	if pub.Datos.Estado != "recibido" || pub.Datos.Direccion != "" || pub.Datos.Descripcion != "" {
		t.Fatalf("vista pública = %+v", pub.Datos)
	}
	// Con la clave de seguimiento: el detalle.
	var det struct {
		Datos struct{ Estado, Direccion string } `json:"datos_del_organismo"`
	}
	llamar(t, cs, "consultar_reclamo", map[string]any{"organismo": "libertador-san-martin", "numero": r.Numero,
		"clave_seguimiento": r.ClaveSeguimiento}, &det)
	if det.Datos.Direccion != "San Martín 300" {
		t.Fatalf("con la clave tiene que verse el detalle: %+v", det.Datos)
	}
}

func TestPermisosYOrganismoDesconocido(t *testing.T) {
	cs := conectar(t)
	res := llamar(t, cs, "iniciar_tramite", map[string]any{"organismo": "nacional", "tramite_id": "pasaporte"}, nil)
	if !res.IsError {
		t.Fatal("iniciar_tramite está bloqueado para nacional")
	}
	res = llamar(t, cs, "ver_tramite", map[string]any{"organismo": "no-existe", "id": "x"}, nil)
	if !res.IsError {
		t.Fatal("organismo desconocido tiene que dar error")
	}
	var hs struct{ Herramientas []struct{ Nombre string } }
	llamar(t, cs, "herramientas_de_organismo", map[string]any{"organismo": "nacional"}, &hs)
	for _, h := range hs.Herramientas {
		if h.Nombre == "iniciar_tramite" {
			t.Fatal("una herramienta bloqueada no se lista")
		}
	}
}

// confirmado=true (obsoleto) no hace nada en ninguna herramienta: las que lo
// declaran lo ignoran y a las que no, el router no se lo reenvía (si no, el
// organismo rechazaría el pedido por un campo que su esquema no tiene).
func TestConfirmadoObsoletoNoRompeHerramientasNuevas(t *testing.T) {
	cs := conectar(t)
	const muni = "libertador-san-martin"
	var req struct {
		Datos struct {
			Rubros []struct{ ID string } `json:"rubros"`
		} `json:"datos_del_organismo"`
	}
	llamar(t, cs, "requisitos_habilitacion", map[string]any{"organismo": muni, "texto": "panadería"}, &req)
	if len(req.Datos.Rubros) == 0 {
		t.Fatal("la semilla no tiene rubro de panadería")
	}
	vecina := map[string]any{"nombre": "Ana Pérez", "dni": "30123456"}
	hab := map[string]any{"organismo": muni, "rubro_id": req.Datos.Rubros[0].ID, "cuit": "27-30111222-5", "razon_social": "Ana Pérez",
		"nombre_fantasia": "Panadería de prueba", "domicilio": "Calle de prueba 456", "vecino": vecina, "confirmado": true}
	tokenDe(t, llamar(t, cs, "iniciar_habilitacion", hab, nil)) // vista previa, no rechazo

	rec := map[string]any{"organismo": muni, "categoria": "bache", "descripcion": "Pozo en la esquina",
		"direccion": "Calle Principal 80", "vecino": vecina, "confirmado": true}
	tokenDe(t, llamar(t, cs, "crear_reclamo", rec, nil)) // lo declara: sigue siendo vista previa
}
