// openmuni-router es el único conector que instala el vecino: rutea cada
// pedido al municipio, la provincia o el organismo nacional que corresponda.
//
// Uso:
//
//	openmuni-router [banderas]                 servidor MCP (HTTP en /mcp o -stdio)
//	openmuni-router registro importar URL...   arma config/registro.yaml con los
//	                                           descriptores /.well-known/openmuni.json
//	openmuni-router registro validar           valida un registro (y, con -en-linea,
//	                                           compara con los descriptores publicados)
//
// Cada bandera se puede dar como variable OPENMUNI_* (-addr es OPENMUNI_ADDR,
// -timeout-escritura es OPENMUNI_TIMEOUT_ESCRITURA); la línea de comandos
// gana. OPENMUNI_CLAVE_METRICAS protege /metricas (opcional). Los registros
// salen en JSON por la salida de errores, con el id de pedido.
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

	"openmuni/internal/entorno"
	"openmuni/internal/observabilidad"
	"openmuni/internal/perfil"
	"openmuni/internal/router"
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == "registro" {
		os.Exit(comandoRegistro(os.Args[2:], os.Stdout, os.Stderr))
	}
	registro := flag.String("registro", "config/registro.yaml", "registro de organismos")
	addr := flag.String("addr", ":8090", "dirección HTTP (MCP en /mcp)")
	stdio := flag.Bool("stdio", false, "servir por stdio (para Claude Desktop y similares)")
	lectura := flag.Duration("timeout", 5*time.Second, "espera máxima por organismo en consultas y búsquedas")
	escritura := flag.Duration("timeout-escritura", 15*time.Second, "espera máxima por organismo en acciones que cambian algo")
	maxConc := flag.Int("max-concurrencia", 64, "pedidos simultáneos máximos hacia todos los organismos")
	maxHost := flag.Int("max-por-host", 8, "pedidos simultáneos máximos hacia un mismo servidor")
	vidaCache := flag.Duration("cache", 2*time.Minute, "cuánto se recuerdan las lecturas no personales (catálogo de trámites, información útil); negativo: nunca")
	georef := flag.Bool("georef", false, "ubicar localidades desconocidas con la API Georef del Estado (hace pedidos a "+router.GeorefBase+")")
	nivel := flag.String("nivel-log", "info", "nivel de registro: debug, info, warn o error")
	flag.Parse()
	if err := entorno.Aplicar(flag.CommandLine, os.LookupEnv); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	log := observabilidad.NuevoLogger(os.Stderr, "router", perfil.Version, observabilidad.NivelDe(*nivel))
	slog.SetDefault(log)

	opts := router.Opciones{TimeoutLectura: *lectura, TimeoutEscritura: *escritura, MaxConcurrencia: *maxConc, MaxPorHost: *maxHost,
		VidaCache: *vidaCache}
	if *georef {
		opts.Nomenclador = &router.Georef{}
	}
	if err := correr(log, *registro, *addr, *stdio, opts); err != nil {
		log.Error("el router se detuvo", "error", err)
		os.Exit(1)
	}
}

func correr(log *slog.Logger, ruta, addr string, stdio bool, opts router.Opciones) error {
	reg, err := router.LeerRegistro(ruta)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	r := router.Nuevo(reg, opts)
	defer r.Cerrar()
	srv, err := r.Servidor(ctx)
	if err != nil {
		return err
	}
	o := observabilidad.Nuevo("router", perfil.Version, log)
	srv.AddReceivingMiddleware(o.MiddlewareMCP())
	o.Metricas.Medidor("openmuni_router_cache_consultas", "Consultas a la caché de lecturas no personales, por resultado.", func() []observabilidad.Medida {
		a, f := r.EstadisticasCache()
		return []observabilidad.Medida{{Valores: []string{"acierto"}, Valor: float64(a)}, {Valores: []string{"fallo"}, Valor: float64(f)}}
	}, "resultado")
	o.Metricas.Medidor("openmuni_router_sesiones", "Conexiones MCP abiertas con organismos.", func() []observabilidad.Medida {
		return []observabilidad.Medida{{Valor: float64(r.Sesiones())}}
	})

	if stdio {
		if err := srv.Run(ctx, &mcp.StdioTransport{}); err != nil && ctx.Err() == nil {
			return err
		}
		return nil
	}
	mux := http.NewServeMux()
	mux.Handle("/mcp", mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv }, &mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true}))
	o.Montar(mux, os.Getenv("OPENMUNI_CLAVE_METRICAS"), observabilidad.Chequeo{Nombre: "registro", Probar: func(context.Context) error {
		if len(reg.Organismos) == 0 {
			return errors.New("el registro no tiene organismos")
		}
		return nil
	}})
	hs := &http.Server{Addr: addr, Handler: o.Middleware(mux), ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 120 * time.Second,
		ErrorLog: slog.NewLogLogger(log.Handler(), slog.LevelWarn)}
	errs := make(chan error, 1)
	go func() {
		log.Info("router OpenMuni en marcha", "organismos", len(reg.Organismos), "addr", addr, "mcp", "/mcp")
		errs <- hs.ListenAndServe()
	}()
	select {
	case err := <-errs:
		return err
	case <-ctx.Done():
	}
	log.Info("cerrando: se terminan los pedidos en curso")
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
