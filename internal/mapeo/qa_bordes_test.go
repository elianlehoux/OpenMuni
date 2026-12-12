package mapeo

// Pruebas exploratorias de QA del generador. TestRegresion_* fallan mientras el bug exista.

import (
	"database/sql"
	"path/filepath"
	"strings"
	"testing"

	"openmuni/internal/perfil"
)

func TestBorde_OpenAPIVacioORoto(t *testing.T) {
	for _, doc := range []string{`{}`, `{"paths":null}`, `{"paths":{"/x":"no-es-objeto"}}`, `{"paths":{"/x":{"get":{"responses":{"200":{"$ref":"#/no/existe"}}}}}}`} {
		api, err := LeerOpenAPI([]byte(doc))
		if err != nil {
			t.Errorf("%s: %v", doc, err)
			continue
		}
		c, _ := Generar(Entrada{Organismo: perfil.Municipio{ID: "x", Nombre: "X"}, API: api, BaseAPI: "http://x"})
		if err := c.Validar(); err != nil {
			t.Errorf("%s: el conector generado no valida: %v", doc, err)
		}
	}
	if _, err := LeerOpenAPI([]byte("openapi: 3.0.0\npaths: {}\n")); err == nil {
		t.Log("acepta YAML")
	}
}

// Swagger 2.0 (muy común en sistemas municipales viejos) se lee sin error pero
// sin respuestas ni cuerpos: el generador no encuentra nada y no avisa por qué.
func TestRegresion_Swagger2SeIgnoraEnSilencio(t *testing.T) {
	doc := `{"swagger":"2.0","paths":{"/tramites":{"get":{"summary":"Lista de trámites","parameters":[{"name":"q","in":"query","type":"string"}],
	"responses":{"200":{"description":"ok","schema":{"type":"array","items":{"$ref":"#/definitions/Tramite"}}}}}}},
	"definitions":{"Tramite":{"type":"object","properties":{"id":{"type":"string"},"nombre":{"type":"string"},"area":{"type":"string"}}}}}`
	api, err := LeerOpenAPI([]byte(doc))
	if err != nil {
		return // un error explícito también sirve
	}
	if len(api.Endpoints) == 1 && len(api.Endpoints[0].Respuesta) == 0 {
		t.Fatal("Swagger 2.0: el endpoint se leyó sin campos de respuesta y sin error ni advertencia")
	}
}

// Un $ref roto en un parámetro no produce un parámetro de nombre vacío.
func TestBorde_RefRotoEnParametro(t *testing.T) {
	doc := `{"paths":{"/t/{id}":{"get":{"parameters":[{"$ref":"#/components/parameters/NoExiste"}],"responses":{}}}}}`
	api, _ := LeerOpenAPI([]byte(doc))
	for _, p := range api.Endpoints[0].ParamsRuta {
		if p == "" {
			t.Fatal("parámetro de nombre vacío por $ref roto")
		}
	}
	if len(api.Endpoints[0].ParamsRuta) == 0 && len(api.Endpoints[0].ParamsConsulta) == 0 {
		return
	}
}

// Ruta con el parámetro en el medio (/tramites/{id}/ficha): no se usa para
// ver_tramite. Y con dos parámetros, el primero queda literal "{municipio}".
func TestRegresion_ParametroDeRutaNoFinal(t *testing.T) {
	doc := `{"paths":{"/m/{municipio}/tramites/{codigo}":{"get":{"summary":"Ficha de trámite","responses":{"200":{"content":{"application/json":{"schema":
	{"type":"object","properties":{"codigo":{"type":"string"},"titulo":{"type":"string"},"requisitos":{"type":"string"},"costo":{"type":"string"}}}}}}}}}}}`
	api, _ := LeerOpenAPI([]byte(doc))
	c, _ := Generar(Entrada{Organismo: perfil.Municipio{ID: "x", Nombre: "X"}, API: api, BaseAPI: "http://x"})
	if op, ok := c.Operaciones["ver_tramite"]; ok && strings.Contains(op.Ruta, "{municipio}") {
		t.Fatalf("ruta generada con un parámetro sin resolver: %s", op.Ruta)
	}
}

// Con dos arreglos en la respuesta, la elección de "lista" depende del orden de
// un map: el mismo OpenAPI genera conectores distintos en corridas distintas.
func TestRegresion_ListaEnNoDeterministica(t *testing.T) {
	doc := `{"paths":{"/tramites":{"get":{"responses":{"200":{"content":{"application/json":{"schema":{"type":"object","properties":{
	"items":{"type":"array","items":{"type":"object","properties":{"id":{"type":"string"}}}},
	"avisos":{"type":"array","items":{"type":"object","properties":{"texto":{"type":"string"}}}}}}}}}}}}}}`
	vistos := map[string]bool{}
	for range 200 {
		api, _ := LeerOpenAPI([]byte(doc))
		vistos[api.Endpoints[0].ListaEn] = true
	}
	if len(vistos) > 1 {
		t.Fatalf("ListaEn cambia entre corridas: %v", vistos)
	}
}

// Sin columna de documento, el generador arma consultar_expediente sin control
// de DNI. Lo anota en la nota, pero el YAML resultante es válido y funcional:
// cualquiera que sepa el número ve el expediente.
func TestRegresion_GeneradorSinDNIProduceConectorValido(t *testing.T) {
	db := filepath.Join(t.TempDir(), "x.db")
	raw, _ := sql.Open("sqlite", db)
	raw.Exec(`CREATE TABLE expedientes(numero TEXT, asunto TEXT, iniciador TEXT, estado TEXT, oficina TEXT, fecha TEXT)`)
	raw.Close()
	tablas, err := LeerSQLite(db)
	if err != nil {
		t.Fatal(err)
	}
	c, _ := Generar(Entrada{Organismo: perfil.Municipio{ID: "x", Nombre: "X"}, Tablas: tablas, DSN: db})
	op, ok := c.Operaciones["consultar_expediente"]
	if !ok {
		t.Skip("no generó la operación")
	}
	if !strings.Contains(op.SQL, ":dni") && c.Validar() == nil {
		t.Fatalf("conector válido sin control de DNI: %s", op.SQL)
	}
}

func TestBorde_SQLiteConNombresRaros(t *testing.T) {
	db := filepath.Join(t.TempDir(), "x.db")
	raw, _ := sql.Open("sqlite", db)
	_, err := raw.Exec(`CREATE TABLE "Exp Tes""2"("Nro Expte" TEXT, "DNI-Titular" TEXT, "Estado" TEXT, "Fecha Alta" TEXT)`)
	raw.Close()
	if err != nil {
		t.Fatal(err)
	}
	tablas, err := LeerSQLite(db)
	if err != nil {
		t.Fatal(err)
	}
	c, _ := Generar(Entrada{Organismo: perfil.Municipio{ID: "x", Nombre: "X"}, Tablas: tablas, DSN: db})
	if op, ok := c.Operaciones["consultar_expediente"]; ok {
		raw, _ := sql.Open("sqlite", db)
		defer raw.Close()
		q := strings.NewReplacer(":numero", "'1'", ":dni", "'2'").Replace(op.SQL)
		if _, err := raw.Exec(q); err != nil {
			t.Fatalf("SQL generado inválido: %s: %v", op.SQL, err)
		}
	}
}
