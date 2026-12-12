package mapeo

import (
	"testing"

	"openmuni/internal/perfil"
)

// go test ./internal/mapeo -run '^$' -fuzz FuzzLeerOpenAPI -fuzztime 30s
func FuzzLeerOpenAPI(f *testing.F) {
	f.Add([]byte(`{"paths":{"/t/{id}":{"get":{"parameters":[{"name":"id","in":"path"}],"responses":{"200":{"content":{"application/json":{"schema":{"$ref":"#/components/schemas/T"}}}}}}}},"components":{"schemas":{"T":{"properties":{"a":{"$ref":"#/components/schemas/T"}}}}}}`))
	f.Add([]byte(`{"paths":{"/x":{"post":{"requestBody":{"content":{"application/json":{"schema":{"type":"array"}}}}}}}}`))
	f.Fuzz(func(t *testing.T, b []byte) {
		api, err := LeerOpenAPI(b)
		if err != nil {
			return
		}
		c, inf := Generar(Entrada{Organismo: perfil.Municipio{ID: "x", Nombre: "X"}, API: api, BaseAPI: "http://x"})
		if _, err := YAML(c, inf, "fuzz"); err != nil {
			t.Fatal(err)
		}
	})
}
