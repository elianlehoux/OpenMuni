// openmuni-adaptador expone el sistema que un municipio ya tiene como un
// servidor MCP con el perfil municipal, a partir de un conector YAML.
//
// Si el municipio ya tiene un sistema de reclamos Open311 GeoReport v2, se
// conecta sin escribir YAML:
//
//	OPENMUNI_CONECTOR_OPEN311_API_KEY=... openmuni-adaptador \
//	    -open311 https://reclamos.municipio.gob.ar/open311/v2 \
//	    -id mi-municipio -nombre "Municipalidad de ..." -provincia "Entre Ríos"
//
// Cada bandera se puede dar como variable OPENMUNI_* (-conector es
// OPENMUNI_CONECTOR, -addr es OPENMUNI_ADDR); la línea de comandos gana.
// Sirve además /salud, /listo y /metricas (OPENMUNI_CLAVE_METRICAS la
// protege) y registra en JSON por la salida de errores.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"openmuni/internal/adaptador"
	"openmuni/internal/entorno"
	"openmuni/internal/observabilidad"
	"openmuni/internal/perfil"
)

func main() {
	ruta := flag.String("conector", "conectores/villa-ejemplo.yaml", "conector YAML")
	addr := flag.String("addr", ":8084", "dirección HTTP (MCP en /mcp)")
	stdio := flag.Bool("stdio", false, "servir por stdio")
	o311 := flag.String("open311", "", "dirección de una API Open311 GeoReport v2 (en lugar de -conector); la api_key va en "+adaptador.VariableAPIKeyOpen311)
	id := flag.String("id", "", "con -open311: id del organismo")
	nombre := flag.String("nombre", "", "con -open311: nombre del organismo")
	provincia := flag.String("provincia", "", "con -open311: provincia")
	jurisdiccion := flag.String("jurisdiccion", "", "con -open311: jurisdiction_id, si el servidor lo pide")
	nivel := flag.String("nivel-log", "info", "nivel de registro: debug, info, warn o error")
	flag.Parse()
	if err := entorno.Aplicar(flag.CommandLine, os.LookupEnv); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	log := observabilidad.NuevoLogger(os.Stderr, "adaptador", perfil.Version, observabilidad.NivelDe(*nivel))
	slog.SetDefault(log)

	var c *adaptador.Conector
	var err error
	if *o311 != "" {
		if *id == "" || *nombre == "" {
			log.Error("con -open311 hacen falta -id y -nombre")
			os.Exit(2)
		}
		c = adaptador.ConectorOpen311(perfil.Municipio{ID: *id, Nombre: *nombre, Provincia: *provincia}, *o311, *jurisdiccion)
		err = c.Validar()
	} else {
		c, err = adaptador.Leer(*ruta)
	}
	if err == nil {
		err = correr(log, c, *addr, *stdio)
	}
	if err != nil {
		log.Error("el adaptador se detuvo", "error", err)
		os.Exit(1)
	}
}

func correr(log *slog.Logger, c *adaptador.Conector, addr string, stdio bool) error {
	b, err := adaptador.Nuevo(c, nil)
	if err != nil {
		return err
	}
	defer b.Cerrar()
	srv := perfil.NuevoServidor(b, c.Organismo.ID)
	o := observabilidad.Nuevo("adaptador", perfil.Version, log)
	srv.AddReceivingMiddleware(o.MiddlewareMCP())
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if stdio {
		if err := srv.Run(ctx, &mcp.StdioTransport{}); err != nil && ctx.Err() == nil {
			return err
		}
		return nil
	}
	mux := http.NewServeMux()
	mux.Handle("/mcp", perfil.Handler(srv))
	o.Montar(mux, os.Getenv("OPENMUNI_CLAVE_METRICAS"), observabilidad.Chequeo{Nombre: "fuentes", Probar: b.Listo})
	hs := &http.Server{Addr: addr, Handler: o.Middleware(mux), ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 120 * time.Second,
		ErrorLog: slog.NewLogLogger(log.Handler(), slog.LevelWarn)}
	errs := make(chan error, 1)
	go func() {
		log.Info("adaptador en marcha", "organismo", c.Organismo.Nombre, "addr", addr, "mcp", "/mcp", "funciones", b.Capacidades().Lista())
		errs <- hs.ListenAndServe()
	}()
	select {
	case err := <-errs:
		return err
	case <-ctx.Done():
	}
	apagar, cancelar := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancelar()
	if err := hs.Shutdown(apagar); err != nil {
		return err
	}
	if err := <-errs; !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}
