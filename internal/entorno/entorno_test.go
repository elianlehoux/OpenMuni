package entorno

import (
	"flag"
	"slices"
	"testing"
	"time"
)

func TestAplicar(t *testing.T) {
	fs := flag.NewFlagSet("x", flag.ContinueOnError)
	addr := fs.String("addr", ":8080", "")
	url := fs.String("url-publica", "", "")
	proxy := fs.Bool("detras-de-proxy", false, "")
	to := fs.Duration("timeout-escritura", time.Second, "")
	if err := fs.Parse([]string{"-addr", ":9000"}); err != nil {
		t.Fatal(err)
	}
	env := map[string]string{
		"OPENMUNI_ADDR":              ":1111", // la línea de comandos gana
		"OPENMUNI_URL_PUBLICA":       " https://muni.example ",
		"OPENMUNI_DETRAS_DE_PROXY":   "true",
		"OPENMUNI_TIMEOUT_ESCRITURA": "20s",
	}
	leer := func(k string) (string, bool) { v, ok := env[k]; return v, ok }
	if err := Aplicar(fs, leer); err != nil {
		t.Fatal(err)
	}
	if *addr != ":9000" || *url != "https://muni.example" || !*proxy || *to != 20*time.Second {
		t.Errorf("addr=%q url=%q proxy=%v timeout=%v", *addr, *url, *proxy, *to)
	}
	env["OPENMUNI_DETRAS_DE_PROXY"] = "talvez"
	fs2 := flag.NewFlagSet("y", flag.ContinueOnError)
	fs2.Bool("detras-de-proxy", false, "")
	_ = fs2.Parse(nil)
	if err := Aplicar(fs2, leer); err == nil {
		t.Error("un booleano inválido tenía que dar error")
	}
}

func TestLista(t *testing.T) {
	if got := Lista(" a, ,b ,c"); !slices.Equal(got, []string{"a", "b", "c"}) {
		t.Errorf("Lista = %v", got)
	}
	if Variable("max-por-host") != "OPENMUNI_MAX_POR_HOST" {
		t.Error(Variable("max-por-host"))
	}
}
