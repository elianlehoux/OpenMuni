package router_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"openmuni/internal/router"
)

func registroHomonimos(t *testing.T) *router.Registro {
	t.Helper()
	reg, err := router.NuevoRegistro(
		router.Organismo{ID: "sm-er", Nombre: "San Martín (ER)", Nivel: router.Municipal, Provincia: "Entre Ríos", Localidades: []string{"San Martín"}, MCP: "http://sm-er"},
		router.Organismo{ID: "sm-mza", Nombre: "San Martín (Mendoza)", Nivel: router.Municipal, Provincia: "Mendoza", Localidades: []string{"San Martín"}, MCP: "http://sm-mza"},
		router.Organismo{ID: "lsm", Nombre: "Libertador San Martín", Nivel: router.Municipal, Provincia: "Entre Ríos", Localidades: []string{"Libertador San Martín"}, MCP: "http://lsm"},
		router.Organismo{ID: "er", Nombre: "Entre Ríos", Nivel: router.Provincial, Provincia: "Entre Ríos", MCP: "http://er"},
		router.Organismo{ID: "mza", Nombre: "Mendoza", Nivel: router.Provincial, Provincia: "Mendoza", MCP: "http://mza"},
		router.Organismo{ID: "caba", Nombre: "Ciudad de Buenos Aires", Nivel: router.Provincial, Provincia: "Ciudad Autónoma de Buenos Aires", MCP: "http://caba"},
		router.Organismo{ID: "nac", Nombre: "Nación", Nivel: router.Nacional, MCP: "http://nac"},
	)
	if err != nil {
		t.Fatal(err)
	}
	return reg
}

func ids(l []router.Organismo) string {
	var out []string
	for _, o := range l {
		out = append(out, o.ID)
	}
	return strings.Join(out, ",")
}

func TestHomonimosNoSeDescartan(t *testing.T) {
	reg := registroHomonimos(t)
	u := reg.Ubicar("san martin", "")
	if !u.Ambigua || u.Resuelta || len(u.Candidatos) != 2 || !strings.Contains(u.Pregunta, "Mendoza") {
		t.Fatalf("ubicación = %+v", u)
	}
	if got := ids(reg.ParaLocalidad("San Martín", "")); got != "sm-er,sm-mza,er,mza,nac" {
		t.Fatalf("candidatos = %s", got)
	}
	for _, prov := range []string{"Mendoza", "mendoza", "Pcia. de Mendoza", "Provincia de MENDOZA"} {
		u := reg.Ubicar("SAN MARTIN", prov)
		if got := ids(reg.ParaLocalidad("SAN MARTIN", prov)); !u.Resuelta || got != "sm-mza,mza,nac" {
			t.Fatalf("%q: %+v / %s", prov, u, got)
		}
	}
}

func TestNormalizacionDeNombres(t *testing.T) {
	reg := registroHomonimos(t)
	for _, loc := range []string{"Libertador San Martín", "libertador san martin", "  LIBERTADOR   SAN MARTIN ", "Municipalidad de Libertador San Martín"} {
		if u := reg.Ubicar(loc, ""); !u.Resuelta || u.Candidatos != nil {
			t.Errorf("%q: %+v", loc, u)
		}
	}
	u := reg.Ubicar("Libertador Gral. San Martin", "")
	if u.Resuelta || !u.Aproximada || !strings.Contains(u.Pregunta, "Libertador San Martín") {
		t.Fatalf("una coincidencia aproximada se confirma con el vecino: %+v", u)
	}
	if u := reg.Ubicar("Palermo", "CABA"); !u.Resuelta || ids(reg.ParaLocalidad("Palermo", "Capital Federal")) != "caba,nac" {
		t.Fatalf("CABA / Capital Federal: %+v", u)
	}
}

// Antes la nota decía "te muestro lo provincial" y no lo mostraba.
func TestLocalidadNoConectadaMuestraLaProvincia(t *testing.T) {
	reg := registroHomonimos(t)
	if got := ids(reg.ParaLocalidad("Concordia", "Entre Ríos")); got != "er,nac" {
		t.Fatalf("con provincia = %s", got)
	}
	u := reg.Ubicar("Concordia", "")
	if !u.NecesitaProvincia || !strings.Contains(u.Pregunta, "provincia") {
		t.Fatalf("sin provincia hay que preguntarla: %+v", u)
	}
	if got := ids(reg.ParaLocalidad("Concordia", "")); got != "nac" {
		t.Fatalf("sin provincia solo lo nacional: %s", got)
	}
}

type nomencladorFalso map[string][]router.LocalidadOficial

func (n nomencladorFalso) BuscarLocalidades(_ context.Context, loc, _ string) ([]router.LocalidadOficial, error) {
	return n[strings.ToLower(loc)], nil
}

func TestUbicarVecinoConNomenclador(t *testing.T) {
	_, url := plataformaConStore(t, nil)
	nom := nomencladorFalso{
		"concordia":   {{Nombre: "Concordia", Provincia: "Entre Ríos"}},
		"san antonio": {{Nombre: "San Antonio", Provincia: "Entre Ríos"}, {Nombre: "San Antonio", Provincia: "Misiones"}},
	}
	cs := clienteRouter(t, router.Opciones{Nomenclador: nom},
		router.Organismo{ID: "er", Nombre: "Entre Ríos", Nivel: router.Provincial, Provincia: "Entre Ríos", MCP: url})
	var out struct {
		Ubicacion  router.Ubicacion
		Organismos []router.OrganismoVecino
	}
	res := llamarHerr(t, cs, "ubicar_vecino", map[string]any{"localidad": "Concordia"})
	json.Unmarshal([]byte(mustJSON(res.StructuredContent)), &out)
	if !out.Ubicacion.Resuelta || len(out.Organismos) != 1 || out.Organismos[0].ID != "er" {
		t.Fatalf("Concordia: %s", mustJSON(res.StructuredContent))
	}
	if o := out.Organismos[0]; !o.Disponible || len(o.Funciones) == 0 || len(o.Herramientas) == 0 {
		t.Fatalf("ubicar_vecino dice qué ofrece cada organismo: %+v", o)
	}
	out.Ubicacion, out.Organismos = router.Ubicacion{}, nil
	res = llamarHerr(t, cs, "ubicar_vecino", map[string]any{"localidad": "San Antonio"})
	json.Unmarshal([]byte(mustJSON(res.StructuredContent)), &out)
	if !out.Ubicacion.Ambigua || len(out.Ubicacion.Candidatos) != 2 || out.Ubicacion.Candidatos[0].Conectado {
		t.Fatalf("San Antonio: %s", mustJSON(res.StructuredContent))
	}
}

func TestGeorefLeeLaRespuesta(t *testing.T) {
	var pedido string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		pedido = r.URL.Path + "?" + r.URL.RawQuery
		w.Write([]byte(`{"localidades":[{"nombre":"CONCORDIA","provincia":{"nombre":"Entre Ríos"},"departamento":{"nombre":"Concordia"},"municipio":{"nombre":"Concordia"}}]}`))
	}))
	defer srv.Close()
	g := &router.Georef{Base: srv.URL}
	ls, err := g.BuscarLocalidades(context.Background(), "concordia", "entre rios")
	if err != nil || len(ls) != 1 || ls[0].Provincia != "Entre Ríos" || ls[0].Municipio != "Concordia" {
		t.Fatalf("%v %+v", err, ls)
	}
	if !strings.HasPrefix(pedido, "/localidades?") || !strings.Contains(pedido, "nombre=concordia") || !strings.Contains(pedido, "provincia=entre+rios") {
		t.Fatalf("pedido = %s", pedido)
	}
}

func TestBuscarConLocalidadAmbiguaAvisa(t *testing.T) {
	_, a := plataformaConStore(t, nil)
	_, b := plataformaConStore(t, nil)
	cs := clienteRouter(t, router.Opciones{},
		router.Organismo{ID: "sm-er", Nivel: router.Municipal, Provincia: "Entre Ríos", Localidades: []string{"San Martín"}, MCP: a},
		router.Organismo{ID: "sm-mza", Nivel: router.Municipal, Provincia: "Mendoza", Localidades: []string{"San Martín"}, MCP: b})
	res := llamarHerr(t, cs, "buscar_tramites", map[string]any{"texto": "poda", "localidad": "San Martin"})
	txt := mustJSON(res.StructuredContent)
	if !strings.Contains(txt, `"ambigua":true`) || !strings.Contains(txt, "sm-er") || !strings.Contains(txt, "sm-mza") {
		t.Fatalf("la búsqueda tiene que avisar la ambigüedad y buscar en ambos: %s", txt)
	}
}

func TestRegistroValidaURLs(t *testing.T) {
	malas := []string{"esto no es una url", "ftp://x/mcp", "http://municipio.gob.ar/mcp", "https://usuario:clave@m.gob.ar/mcp", "https:///mcp"}
	for _, u := range malas {
		if _, err := router.NuevoRegistro(router.Organismo{ID: "a", Nivel: router.Nacional, MCP: u}); err == nil {
			t.Errorf("se aceptó %q", u)
		}
	}
	buenas := []string{"https://municipio.gob.ar/mcp", "http://localhost:8081/mcp", "http://127.0.0.1:9/mcp", "http://10.0.0.5/mcp", "http://plataforma:8080/mcp"}
	for _, u := range buenas {
		if _, err := router.NuevoRegistro(router.Organismo{ID: "a", Nivel: router.Nacional, MCP: u}); err != nil {
			t.Errorf("%q: %v", u, err)
		}
	}
	if _, err := router.NuevoRegistro(router.Organismo{ID: "a", Nivel: router.Municipal, MCP: "http://x"}); err == nil {
		t.Error("un municipio sin provincia no se puede ubicar")
	}
}
