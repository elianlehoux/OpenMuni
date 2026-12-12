package datosabiertos

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

type fuente struct{ conj []Conjunto }

func (fuente) Organismo() Organismo {
	return Organismo{Nombre: "Municipio de Prueba", ID: "prueba", Contacto: "datos@muni.example"}
}
func (f fuente) Conjuntos() []Conjunto { return f.conj }
func (fuente) Filas(_ context.Context, id string) ([][]string, error) {
	return [][]string{{"Bache", "=HYPERLINK(\"x\")", "12", "2026-12-01", "true"}, {"Luz", "", "", "", "false"}}, nil
}

var reclamos = Conjunto{ID: "reclamos", Titulo: "Reclamos", Descripcion: "Reclamos anonimizados", Frecuencia: "R/P1D",
	Columnas: []Columna{{"categoria", Texto, ""}, {"cuadra", Texto, ""}, {"dias_resolucion", Entero, ""}, {"creado", Fecha, ""}, {"resuelto", Logico, ""}}}

func TestValidarRechazaDatosPersonales(t *testing.T) {
	for _, col := range []string{"dni", "Email", "telefono", "descripcion", "titular"} {
		c := reclamos
		c.Columnas = append(append([]Columna(nil), c.Columnas...), Columna{col, Texto, ""})
		if Validar(c) == nil {
			t.Errorf("la columna %s tenía que rechazarse", col)
		}
	}
	if err := Validar(reclamos); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if recover() == nil {
			t.Error("Handler tenía que entrar en pánico con un conjunto con DNI")
		}
	}()
	c := reclamos
	c.Columnas = []Columna{{"dni", Texto, ""}}
	Handler(fuente{[]Conjunto{c}}, Opciones{})
}

func TestCatalogoYConjuntos(t *testing.T) {
	srv := httptest.NewServer(Handler(fuente{[]Conjunto{reclamos}}, Opciones{URLBase: "https://muni.example",
		Ahora: func() time.Time { return time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC) }}))
	defer srv.Close()
	get := func(ruta string) (int, http.Header, string) {
		res, err := http.Get(srv.URL + ruta)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		return res.StatusCode, res.Header, string(b)
	}
	cod, _, cuerpo := get("/datos/")
	var cat Catalogo
	if err := json.Unmarshal([]byte(cuerpo), &cat); err != nil || cod != 200 {
		t.Fatalf("%d %s", cod, cuerpo)
	}
	if cat.Licencia != Licencia || len(cat.Conjuntos) != 1 || cat.Conjuntos[0].Licencia != Licencia ||
		cat.Conjuntos[0].Distribucion[0].URL != "https://muni.example/datos/reclamos.csv" || cat.Modificado != "2026-12-12" ||
		cat.Editor.Mbox != "mailto:datos@muni.example" {
		t.Errorf("catálogo: %+v", cat)
	}
	cod, h, cuerpo := get("/datos/reclamos.csv")
	if cod != 200 || !strings.HasPrefix(h.Get("Content-Type"), "text/csv") {
		t.Fatalf("csv: %d %s", cod, cuerpo)
	}
	filas, err := csv.NewReader(strings.NewReader(cuerpo)).ReadAll()
	if err != nil || len(filas) != 3 || filas[0][0] != "categoria" || filas[1][1] != `'=HYPERLINK("x")` {
		t.Errorf("csv: %q %v", filas, err)
	}
	cod, _, cuerpo = get("/datos/reclamos.json")
	var r struct {
		Licencia string           `json:"licencia"`
		Datos    []map[string]any `json:"datos"`
	}
	if err := json.Unmarshal([]byte(cuerpo), &r); err != nil || cod != 200 || r.Licencia != Licencia ||
		r.Datos[0]["dias_resolucion"] != float64(12) || r.Datos[0]["resuelto"] != true || r.Datos[1]["creado"] != nil {
		t.Errorf("json: %d %s", cod, cuerpo)
	}
	for _, ruta := range []string{"/datos/otro.csv", "/datos/reclamos.xml", "/datos/reclamos", "/datos/a/b"} {
		if cod, _, _ := get(ruta); cod != 404 {
			t.Errorf("%s: %d", ruta, cod)
		}
	}
}
