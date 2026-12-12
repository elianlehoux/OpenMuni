// openmuni-router es el único conector que instala el vecino: rutea cada
// pedido al municipio, la provincia o el organismo nacional que corresponda.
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

	"openmuni/internal/router"
)

func main() {
	registro := flag.String("registro", "config/registro.yaml", "registro de organismos")
	addr := flag.String("addr", ":8090", "dirección HTTP (MCP en /mcp)")
	stdio := flag.Bool("stdio", false, "servir por stdio (para Claude Desktop y similares)")
	lectura := flag.Duration("timeout", 5*time.Second, "espera máxima por organismo en consultas y búsquedas")
	escritura := flag.Duration("timeout-escritura", 15*time.Second, "espera máxima por organismo en acciones que cambian algo")
	maxConc := flag.Int("max-concurrencia", 64, "pedidos simultáneos máximos hacia todos los organismos")
	maxHost := flag.Int("max-por-host", 8, "pedidos simultáneos máximos hacia un mismo servidor")
	georef := flag.Bool("georef", false, "ubicar localidades desconocidas con la API Georef del Estado (hace pedidos a "+router.GeorefBase+")")
	flag.Parse()

	reg, err := router.LeerRegistro(*registro)
	if err != nil {
		log.Fatal(err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	opts := router.Opciones{TimeoutLectura: *lectura, TimeoutEscritura: *escritura, MaxConcurrencia: *maxConc, MaxPorHost: *maxHost}
	if *georef {
		opts.Nomenclador = &router.Georef{}
	}
	r := router.Nuevo(reg, opts)
	defer r.Cerrar()
	srv, err := r.Servidor(ctx)
	if err != nil {
		log.Fatal(err)
	}

	if *stdio {
		log.SetOutput(os.Stderr)
		if err := srv.Run(ctx, &mcp.StdioTransport{}); err != nil && ctx.Err() == nil {
			log.Fatal(err)
		}
		return
	}
	mux := http.NewServeMux()
	mux.Handle("/mcp", mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv }, &mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true}))
	mux.HandleFunc("/salud", func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte("ok\n")) })
	hs := &http.Server{Addr: *addr, Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	go func() { <-ctx.Done(); hs.Shutdown(context.Background()) }()
	log.Printf("router OpenMuni con %d organismos en %s (MCP en /mcp)", len(reg.Organismos), *addr)
	if err := hs.ListenAndServe(); err != http.ErrServerClosed {
		log.Fatal(err)
	}
}
