// Package entorno completa las banderas de un programa con variables de
// entorno OPENMUNI_*, para configurarlo en un contenedor sin armar la línea
// de comandos: la bandera -url-publica se lee de OPENMUNI_URL_PUBLICA,
// -detras-de-proxy de OPENMUNI_DETRAS_DE_PROXY, etc. Lo que se pasa en la
// línea de comandos gana sobre el entorno.
package entorno

import (
	"flag"
	"fmt"
	"os"
	"strings"
)

// Prefijo de las variables de entorno de OpenMuni.
const Prefijo = "OPENMUNI_"

// Variable devuelve el nombre de la variable de una bandera:
// "timeout-escritura" → "OPENMUNI_TIMEOUT_ESCRITURA".
func Variable(bandera string) string {
	return Prefijo + strings.ToUpper(strings.NewReplacer("-", "_", ".", "_").Replace(bandera))
}

// Aplicar asigna a cada bandera que no vino en la línea de comandos el
// valor de su variable de entorno, si está definida. Se llama después de
// fs.Parse. leer es os.LookupEnv salvo en pruebas.
func Aplicar(fs *flag.FlagSet, leer func(string) (string, bool)) error {
	if leer == nil {
		leer = os.LookupEnv
	}
	dadas := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { dadas[f.Name] = true })
	var errs []string
	fs.VisitAll(func(f *flag.Flag) {
		if dadas[f.Name] {
			return
		}
		v, ok := leer(Variable(f.Name))
		if !ok {
			return
		}
		if err := fs.Set(f.Name, strings.TrimSpace(v)); err != nil {
			errs = append(errs, fmt.Sprintf("%s: %v", Variable(f.Name), err))
		}
	})
	if len(errs) > 0 {
		return fmt.Errorf("variables de entorno inválidas: %s", strings.Join(errs, "; "))
	}
	return nil
}

// Lista separa una variable "a,b, c" en sus elementos no vacíos.
func Lista(v string) []string {
	var out []string
	for _, x := range strings.Split(v, ",") {
		if x = strings.TrimSpace(x); x != "" {
			out = append(out, x)
		}
	}
	return out
}
