// openmuni-mapear mira el sistema que un municipio ya tiene (la descripción
// OpenAPI de su API, su base de datos y las páginas de su portal) y propone el
// conector YAML para enchufarlo a OpenMuni. Todo lo que hace es leer.
//
//	openmuni-mapear -openapi http://localhost:8085/openapi.json \
//	  -sqlite legado.db -html http://localhost:8085/portal/municipio \
//	  -id villa-ejemplo -nombre "Villa Ejemplo" -provincia "Entre Ríos" \
//	  -base '${VILLA_EJEMPLO_API}' -dsn 'file:${VILLA_EJEMPLO_DB}?mode=ro' \
//	  -salida conectores/villa-ejemplo.propuesto.yaml -probar
package main

import (
	"context"
	"flag"
	"fmt"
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
	var html lista
	openapi := flag.String("openapi", "", "URL o archivo con la descripción OpenAPI 3 (JSON) de la API del municipio")
	sqlite := flag.String("sqlite", "", "base SQLite del sistema (se abre en solo lectura)")
	flag.Var(&html, "html", "página del portal con los datos de contacto (se puede repetir)")
	base := flag.String("base", "", "base de la API a escribir en el conector (por defecto la del OpenAPI; admite ${VARIABLE})")
	dsn := flag.String("dsn", "", "dsn a escribir en el conector (por defecto la ruta de -sqlite en solo lectura)")
	id := flag.String("id", "", "identificador del organismo, por ejemplo villa-ejemplo")
	nombre := flag.String("nombre", "", "nombre del organismo")
	provincia := flag.String("provincia", "", "provincia")
	salida := flag.String("salida", "", "archivo YAML de salida (por defecto, la terminal)")
	probar := flag.Bool("probar", false, "probar las operaciones de solo lectura del conector generado")
	ia := flag.Bool("ia", false, "pedirle a Claude que revise y mejore la propuesta (necesita credenciales de Anthropic)")
	flag.Parse()

	if *id == "" || *nombre == "" || (*openapi == "" && *sqlite == "" && len(html) == 0) {
		fmt.Fprintln(os.Stderr, "uso: openmuni-mapear -id ID -nombre NOMBRE [-openapi URL] [-sqlite RUTA] [-html URL]...")
		flag.PrintDefaults()
		os.Exit(2)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()

	rel, err := mapeo.Relevar(ctx, mapeo.Origenes{OpenAPI: *openapi, SQLite: *sqlite, HTML: html}, nil)
	salir(err)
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
	origen := "heurística"
	y, err := mapeo.YAML(c, inf, origen)
	salir(err)
	fmt.Fprintf(os.Stderr, "Propuesta para %s:\n%s", *nombre, inf.Resumen())

	if *ia {
		fmt.Fprintf(os.Stderr, "\nRevisando la propuesta con %s (si el modelo declina, la API reintenta con otro)...\n", mapeo.ModeloIA)
		c2, y2, notas, err := mapeo.Mejorar(ctx, rel, y)
		if err != nil {
			fmt.Fprintf(os.Stderr, "La revisión con IA no se pudo usar (%v); me quedo con la propuesta heurística.\n", err)
		} else {
			c, y = c2, append([]byte("# Conector PROPUESTO por openmuni-mapear (heurística + revisión de "+mapeo.ModeloIA+").\n# Es un borrador: revisalo antes de usarlo.\n"), y2...)
			fmt.Fprintf(os.Stderr, "Cambios sugeridos:\n%s\n", notas)
		}
	}

	if *salida == "" {
		os.Stdout.Write(y)
	} else {
		salir(os.WriteFile(*salida, y, 0o644))
		fmt.Fprintf(os.Stderr, "\nEscribí %s\n", *salida)
	}
	if *probar {
		probarConector(ctx, c)
	}
}

// probarConector ejecuta solo operaciones que leen; no crea reclamos ni nada.
func probarConector(ctx context.Context, c *adaptador.Conector) {
	b, err := adaptador.Nuevo(c, nil)
	salir(err)
	defer b.Cerrar()
	fmt.Fprintln(os.Stderr, "\nPrueba de solo lectura:")
	ok := func(n string, err error, detalle string) {
		if err != nil {
			fmt.Fprintf(os.Stderr, "  ✗ %s: %v\n", n, err)
			return
		}
		fmt.Fprintf(os.Stderr, "  ✓ %s: %s\n", n, detalle)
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
}

func salir(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}
