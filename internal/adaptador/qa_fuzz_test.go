package adaptador

import (
	"encoding/json"
	"testing"
)

// go test ./internal/adaptador -run '^$' -fuzz FuzzParsear -fuzztime 30s
func FuzzParsear(f *testing.F) {
	f.Add([]byte("organismo: {id: x, nombre: X}\n"))
	f.Add([]byte("fuentes: {a: {tipo: sql, driver: sqlite, dsn: x}}\noperaciones: {consultar_expediente: {fuente: a, sql: 'select 1'}}"))
	f.Add([]byte("operaciones: {ver_tramite: {campos: {id: {ruta: a, valores: {A: b}}}}}"))
	f.Fuzz(func(t *testing.T, b []byte) {
		Parsear(b) // no tiene que entrar en pánico
	})
}

// El mapeo de respuestas de un sistema viejo no puede entrar en pánico con nada.
func FuzzMapearRespuesta(f *testing.F) {
	f.Add([]byte(`{"items":[{"codigo":1,"titulo":"a","web":"S"}]}`), "items", "codigo", ";")
	f.Add([]byte(`[1,2,{"a":{"b":[null]}}]`), "0.a.b.0", "a.b", "")
	f.Fuzz(func(t *testing.T, cuerpo []byte, lista, ruta, sep string) {
		var v any
		if json.Unmarshal(cuerpo, &v) != nil {
			return
		}
		campos := map[string]Campo{"id": {Ruta: ruta, Tipo: "texto"}, "online": {Ruta: ruta, Tipo: "bool"},
			"requisitos": {Ruta: ruta, Separar: sep}, "n": {Ruta: ruta, Tipo: "numero", Valores: map[string]string{"x": "y"}}}
		mapearValor(obtener(v, lista), campos)
		interpolar("/a/{{"+ruta+"}}?q={{x}}", map[string]any{"x": v}, nil)
		sustituir(map[string]any{"k": "{{" + ruta + "}}", "l": []any{"{{x}}"}}, map[string]any{"x": v})
	})
}
