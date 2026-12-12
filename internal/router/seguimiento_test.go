package router_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type seguimiento struct {
	Organismo struct{ ID string } `json:"organismo"`
	Seg       struct {
		Tipo, Numero, Estado string
		EnPalabras           string `json:"en_palabras"`
		ProximoPaso          string `json:"proximo_paso"`
		Detalle              bool
	} `json:"seguimiento"`
	Datos struct{ Estado, Direccion string } `json:"datos_del_organismo"`
}

// errorRouter saca el Fallo de un resultado con isError.
func errorRouter(t *testing.T, res *mcp.CallToolResult) (f struct {
	Codigo, Mensaje string
	QueHacer        string `json:"que_hacer"`
	Alternativas    []struct{ Organismo string }
}) {
	t.Helper()
	if !res.IsError {
		t.Fatalf("se esperaba un error: %v", res.StructuredContent)
	}
	var env struct {
		Error *struct {
			Codigo, Mensaje string
			QueHacer        string `json:"que_hacer"`
			Alternativas    []struct{ Organismo string }
		} `json:"error"`
	}
	if err := json.Unmarshal([]byte(textoDeRes(res)), &env); err != nil || env.Error == nil {
		t.Fatalf("error sin estructura: %s", textoDeRes(res))
	}
	return *env.Error
}

func textoDeRes(res *mcp.CallToolResult) string {
	var b strings.Builder
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			b.WriteString(tc.Text)
		}
	}
	return b.String()
}

func TestConsultarSeguimiento(t *testing.T) {
	cs := conectar(t)
	args := map[string]any{"organismo": "libertador-san-martin", "categoria": "bache", "descripcion": "Pozo frente a la plaza",
		"direccion": "Calle Principal 50", "vecino": map[string]any{"nombre": "Ana Pérez", "dni": "30123456"}}
	args["token_confirmacion"] = tokenDe(t, llamar(t, cs, "crear_reclamo", args, nil))
	var hecho struct {
		Datos struct {
			Reclamo struct {
				Numero           string `json:"numero"`
				ClaveSeguimiento string `json:"clave_seguimiento"`
			} `json:"reclamo"`
		} `json:"datos_del_organismo"`
	}
	llamar(t, cs, "crear_reclamo", args, &hecho)
	num, clave := hecho.Datos.Reclamo.Numero, hecho.Datos.Reclamo.ClaveSeguimiento

	// Solo el número, en minúsculas y con espacios: lo encuentra en paralelo
	// (con un organismo caído) y devuelve la vista pública.
	var pub seguimiento
	res := llamar(t, cs, "consultar_seguimiento", map[string]any{"numero": " " + strings.ToLower(num) + " "}, &pub)
	if res.IsError {
		t.Fatalf("no lo encontró: %s", textoDeRes(res))
	}
	if pub.Organismo.ID != "libertador-san-martin" || pub.Seg.Tipo != "reclamo" || pub.Seg.Numero != num || pub.Seg.Estado != "recibido" {
		t.Fatalf("seguimiento = %+v", pub)
	}
	if pub.Seg.Detalle || pub.Datos.Direccion != "" || pub.Seg.EnPalabras == "" || !strings.Contains(pub.Seg.ProximoPaso, "clave_seguimiento") {
		t.Fatalf("sin credencial tiene que ser la vista pública con estado en palabras: %+v", pub)
	}

	// Con la clave, por localidad: el detalle.
	var det seguimiento
	llamar(t, cs, "consultar_seguimiento", map[string]any{"numero": num, "localidad": "Libertador San Martin", "clave_seguimiento": clave}, &det)
	if !det.Seg.Detalle || det.Datos.Direccion != "Calle Principal 50" {
		t.Fatalf("con la clave tiene que verse el detalle: %+v", det)
	}

	// Un número que no existe en ningún lado.
	f := errorRouter(t, llamar(t, cs, "consultar_seguimiento", map[string]any{"numero": "REC-ZZZZ-ZZZZ"}, nil))
	if !strings.Contains(f.Mensaje, "no se encontró") || f.QueHacer == "" {
		t.Fatalf("inexistente: %+v", f)
	}
	// Un prefijo desconocido o algo que no es un número.
	for _, n := range []string{"ABC-1234", "pozo en la esquina", ""} {
		if f := errorRouter(t, llamar(t, cs, "consultar_seguimiento", map[string]any{"numero": n}, nil)); f.Codigo != "argumentos_invalidos" {
			t.Fatalf("%q: %+v", n, f)
		}
	}
	// Un turno sin organismo: no manda la credencial a todos, pregunta.
	f = errorRouter(t, llamar(t, cs, "consultar_seguimiento", map[string]any{"numero": "TUR-AAAA-BBBB", "dni": "30123456"}, nil))
	if f.Codigo != "argumentos_invalidos" || len(f.Alternativas) < 2 {
		t.Fatalf("turno sin organismo: %+v", f)
	}
	// Un expediente con organismo pero sin credencial: la pide.
	f = errorRouter(t, llamar(t, cs, "consultar_seguimiento", map[string]any{"numero": "EXP-AAAA-BBBB", "organismo": "libertador-san-martin"}, nil))
	if !strings.Contains(f.QueHacer, "clave_seguimiento") {
		t.Fatalf("expediente sin credencial: %+v", f)
	}
}
