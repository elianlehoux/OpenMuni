// openmuni-adaptador expone el sistema que un municipio ya tiene como un
// servidor MCP con el perfil municipal, a partir de un conector YAML.
package main

import (
	"context"
	"flag"
	"log"
	"net/http"
	"os"
	"os/signal"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"openmuni/internal/adaptador"
	"openmuni/internal/perfil"
)

func main() {
	ruta := flag.String("conector", "conectores/villa-ejemplo.yaml", "conector YAML")
	addr := flag.String("addr", ":8084", "dirección HTTP (MCP en /mcp)")
	stdio := flag.Bool("stdio", false, "servir por stdio")
	flag.Parse()

	c, err := adaptador.Leer(*ruta)
	if err != nil {
		log.Fatal(err)
	}
	b, err := adaptador.Nuevo(c, nil)
	if err != nil {
		log.Fatal(err)
	}
	defer b.Cerrar()
	srv := perfil.NuevoServidor(b, c.Organismo.ID)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if *stdio {
		log.SetOutput(os.Stderr)
		if err := srv.Run(ctx, &mcp.StdioTransport{}); err != nil && ctx.Err() == nil {
			log.Fatal(err)
		}
		return
	}
	mux := http.NewServeMux()
	mux.Handle("/mcp", perfil.Handler(srv))
	hs := &http.Server{Addr: *addr, Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	go func() { <-ctx.Done(); hs.Shutdown(context.Background()) }()
	log.Printf("adaptador de %q en %s (MCP en /mcp) (funciones: %v)", c.Organismo.Nombre, *addr, b.Capacidades().Lista())
	if err := hs.ListenAndServe(); err != http.ErrServerClosed {
		log.Fatal(err)
	}
}
