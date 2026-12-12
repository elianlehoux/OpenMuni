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
	timeout := flag.Duration("timeout", 4*time.Second, "espera máxima por organismo en búsquedas")
	flag.Parse()

	reg, err := router.LeerRegistro(*registro)
	if err != nil {
		log.Fatal(err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	r := router.Nuevo(reg, router.Opciones{TimeoutOrganismo: *timeout})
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
