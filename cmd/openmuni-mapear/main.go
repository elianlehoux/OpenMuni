// openmuni-mapear mira el sistema que un municipio ya tiene (la descripción
// OpenAPI de su API, su base de datos y las páginas de su portal) y propone el
// conector YAML para enchufarlo a OpenMuni. Todo lo que hace es leer.
//
//	openmuni-mapear -openapi http://localhost:8085/openapi.json \
//	  -sqlite legado.db -html http://localhost:8085/portal/municipio \
//	  -id villa-ejemplo -nombre "Villa Ejemplo" -provincia "Entre Ríos" \
//	  -base '${VILLA_EJEMPLO_API}' -dsn 'file:${VILLA_EJEMPLO_DB}?mode=ro' \
//	  -salida conectores/villa-ejemplo.propuesto.yaml -probar
//
// Con -ia, la propuesta la revisa un modelo de IA, que no puede cambiar el
// organismo, las fuentes (base, dsn, cabeceras) ni las variables de entorno
// que diste. Lo que propone la IA no se prueba contra el sistema salvo con
// -probar-ia.
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"openmuni/internal/adaptador"
	"openmuni/internal/mapeo"
	"openmuni/internal/perfil"
)

type lista []string

func (l *lista) String() string     { return strings.Join(*l, ",") }
func (l *lista) Set(v string) error { *l = append(*l, v); return nil }

func main() {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	os.Exit(ejecutar(ctx, os.Args[1:], os.Stdout, os.Stderr, mapeo.ModeloAnthropic()))
}

// ejecutar corre el generador con los argumentos dados y devuelve el código
// de salida. modelo es el que revisa la propuesta con -ia (en las pruebas, uno
// local).
func ejecutar(ctx context.Context, args []string, stdout, stderr io.Writer, modelo mapeo.Modelo) int {
	fs := flag.NewFlagSet("openmuni-mapear", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var html lista
	openapi := fs.String("openapi", "", "URL o archivo con la descripción OpenAPI 3 o Swagger 2.0 (JSON) de la API del municipio")
	sqlite := fs.String("sqlite", "", "base SQLite del sistema (se abre en solo lectura)")
	fs.Var(&html, "html", "página del portal con los datos de contacto (se puede repetir)")
	base := fs.String("base", "", "base de la API a escribir en el conector (por defecto la del OpenAPI; admite ${VARIABLE})")
	dsn := fs.String("dsn", "", "dsn a escribir en el conector (por defecto la ruta de -sqlite en solo lectura)")
	id := fs.String("id", "", "identificador del organismo, por ejemplo villa-ejemplo")
	nombre := fs.String("nombre", "", "nombre del organismo")
	provincia := fs.String("provincia", "", "provincia")
	salida := fs.String("salida", "", "archivo YAML de salida (por defecto, la terminal)")
	probar := fs.Bool("probar", false, "probar las operaciones de solo lectura del conector generado (si lo revisó la IA, hace falta además -probar-ia)")
	probarIA := fs.Bool("probar-ia", false, "permitir -probar sobre un conector revisado por la IA (implica -probar); revisá antes el YAML")
	ia := fs.Bool("ia", false, "pedirle a Claude que revise y mejore la propuesta (necesita credenciales de Anthropic)")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	if *id == "" || *nombre == "" || (*openapi == "" && *sqlite == "" && len(html) == 0) {
		fmt.Fprintln(stderr, "uso: openmuni-mapear -id ID -nombre NOMBRE [-openapi URL] [-sqlite RUTA] [-html URL]...")
		fs.PrintDefaults()
		return 2
	}
	// Las variables ${X} que se escriban en -base y -dsn son las únicas que el
	// conector va a poder leer; se revisan antes de relevar nada.
	for _, v := range []struct{ bandera, valor string }{{"-base", *base}, {"-dsn", *dsn}} {
		if err := mapeo.RevisarVariables(v.valor); err != nil {
			fmt.Fprintf(stderr, "error: %s: %v\n", v.bandera, err)
			return 2
		}
	}

	rel, err := mapeo.Relevar(ctx, mapeo.Origenes{OpenAPI: *openapi, SQLite: *sqlite, HTML: html}, nil)
	if err != nil {
		return fallar(stderr, err)
	}
	e := mapeo.Entrada{
		Organismo: perfil.Municipio{ID: *id, Nombre: *nombre, Provincia: *provincia,
			Aviso: "Conector generado automáticamente; revisar antes de usar."},
		API: rel.API, BaseAPI: *base,
		Tablas: rel.Tablas, DSN: *dsn,
		Paginas: rel.Paginas,
	}
	if e.BaseAPI == "" {
		e.BaseAPI = mapeo.RaizURL(*openapi)
		if rel.API != nil && strings.HasPrefix(rel.API.Servidor, "http") {
			e.BaseAPI = strings.TrimSuffix(rel.API.Servidor, "/")
		}
	}
	if len(html) > 0 && mapeo.RaizURL(html[0]) != "" && *base == "" {
		e.BasePortal = mapeo.RaizURL(html[0])
	}
	if e.DSN == "" && *sqlite != "" {
		e.DSN = "file:" + *sqlite + "?mode=ro"
	}

	c, inf := mapeo.Generar(e)
	y, err := mapeo.YAML(c, inf, "heurística")
	if err != nil {
		return fallar(stderr, err)
	}
	fmt.Fprintf(stderr, "Propuesta para %s:\n%s", *nombre, inf.Resumen())

	deIA := false
	if *ia {
		fmt.Fprintf(stderr, "\nRevisando la propuesta con %s (si el modelo declina, la API reintenta con otro)...\n", mapeo.ModeloIA)
		c2, y2, notas, err := mapeo.Mejorar(ctx, rel, y, modelo)
		if err != nil {
			fmt.Fprintf(stderr, "La revisión con IA no se pudo usar (%v); me quedo con la propuesta heurística.\n", err)
		} else {
			deIA = true
			c, y = c2, append([]byte("# Conector PROPUESTO por openmuni-mapear (heurística + revisión de "+mapeo.ModeloIA+").\n# Es un borrador: revisalo antes de usarlo.\n"), y2...)
			fmt.Fprintf(stderr, "Cambios sugeridos:\n%s\n", notas)
		}
	}

	if *salida == "" {
		stdout.Write(y)
	} else {
		if err := os.WriteFile(*salida, y, 0o644); err != nil {
			return fallar(stderr, err)
		}
		fmt.Fprintf(stderr, "\nEscribí %s\n", *salida)
	}
	switch {
	case deIA && *probar && !*probarIA:
		// Lo que escribió el modelo no se ejecuta contra el sistema del
		// municipio sin que una persona lo pida explícitamente.
		fmt.Fprintln(stderr, "\nNo probé el conector: lo revisó la IA. Leé el YAML y, si está bien, volvé a correr con -probar-ia.")
	case *probar || *probarIA:
		if err := probarConector(ctx, c, stderr); err != nil {
			return fallar(stderr, err)
		}
	}
	return 0
}

// probarConector ejecuta solo operaciones que leen; no crea reclamos ni nada.
func probarConector(ctx context.Context, c *adaptador.Conector, stderr io.Writer) error {
	b, err := adaptador.Nuevo(c, nil)
	if err != nil {
		return err
	}
	defer b.Cerrar()
	fmt.Fprintln(stderr, "\nPrueba de solo lectura:")
	ok := func(n string, err error, detalle string) {
		if err != nil {
			fmt.Fprintf(stderr, "  ✗ %s: %v\n", n, err)
			return
		}
		fmt.Fprintf(stderr, "  ✓ %s: %s\n", n, detalle)
	}
	if _, has := c.Operaciones["info_municipio"]; has {
		m, err := b.Info(ctx)
		ok("info_municipio", err, m.Telefono)
	}
	if _, has := c.Operaciones["buscar_tramites"]; has {
		ts, err := b.BuscarTramites(ctx, "")
		ok("buscar_tramites", err, fmt.Sprintf("%d trámites", len(ts)))
		if _, has := c.Operaciones["ver_tramite"]; has && err == nil && len(ts) > 0 {
			t, err := b.VerTramite(ctx, ts[0].ID)
			ok("ver_tramite", err, fmt.Sprintf("%s, %d requisitos", t.Nombre, len(t.Requisitos)))
		}
	}
	if _, has := c.Operaciones["listar_categorias_reclamo"]; has {
		cs, err := b.CategoriasReclamo(ctx)
		ok("listar_categorias_reclamo", err, fmt.Sprintf("%d categorías", len(cs)))
	}
	return nil
}

func fallar(stderr io.Writer, err error) int {
	fmt.Fprintln(stderr, "error:", err)
	return 1
}
