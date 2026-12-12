// openmuni-demo levanta OpenMuni completo en un proceso y recorre el caso de
// una vecina que usa un solo conector para su municipio, su provincia y la
// nación. Con -servir deja el router escuchando para conectarlo a un asistente.
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"time"

	"openmuni/internal/demo"
)

func main() {
	raiz := flag.String("raiz", ".", "carpeta del repositorio (donde está semillas/)")
	servir := flag.Bool("servir", false, "después del recorrido, dejar el router escuchando")
	addr := flag.String("addr", "127.0.0.1:8090", "dirección del router con -servir")
	verConector := flag.Bool("conector", false, "mostrar el conector generado para Villa Ejemplo")
	flag.Parse()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	e, err := demo.Levantar(ctx, *raiz)
	if err != nil {
		log.Fatal(err)
	}
	defer e.Cerrar()

	fmt.Println("OpenMuni: un solo conector para cualquier trámite de gobierno (datos de ejemplo)")
	fmt.Println("\nVilla Ejemplo tiene un sistema viejo. openmuni-mapear lo relevó y propuso este conector:")
	fmt.Print(e.Informe.Resumen())
	if *verConector {
		fmt.Printf("\n%s", e.Conector)
	}
	cs, err := e.Cliente(ctx)
	if err != nil {
		log.Fatal(err)
	}
	if err := demo.Guion(ctx, cs, os.Stdout); err != nil {
		log.Fatalf("\nel recorrido falló: %v", err)
	}
	cs.Close()
	fmt.Println("\nListo: los cuatro organismos respondieron a través de un solo servidor MCP.")
	if err := e.GuionEmpleado(ctx, os.Stdout); err != nil {
		log.Fatalf("\nel recorrido del municipio falló: %v", err)
	}
	fmt.Println("\nListo: el municipio atendió el reclamo con su propio asistente, con permisos por área y todo auditado.")

	if !*servir {
		return
	}
	h, err := e.Handler(ctx)
	if err != nil {
		log.Fatal(err)
	}
	hs := &http.Server{Addr: *addr, Handler: h, ReadHeaderTimeout: 10 * time.Second}
	go func() { <-ctx.Done(); hs.Shutdown(context.Background()) }()
	fmt.Printf("\nRouter escuchando en http://%s/mcp (Ctrl+C para salir)\n", *addr)
	if err := hs.ListenAndServe(); err != http.ErrServerClosed {
		log.Fatal(err)
	}
}
