// openmuni-plataforma levanta la plataforma de un organismo: API REST, panel
// de gestión en /panel, MCP de vecinos en /mcp y MCP del personal en
// /mcp/gestion.
//
// Primer uso: crear el administrador y salir (la contraseña sale de
// OPENMUNI_ADMIN_CLAVE o de la entrada estándar, nunca de un argumento):
//
//	openmuni-plataforma -crear-admin -admin-email ana@muni.gob.ar -admin-nombre "Ana Pérez"
//
// Variables de entorno:
//
//	OPENMUNI_CLAVE_GESTION       clave X-Api-Key para integraciones heredadas de la API de
//	                             gestión (vacía: solo usuarios y tokens del panel)
//	OPENMUNI_SMTP_HOST, _PUERTO, _USUARIO, _CLAVE, _REMITENTE, _SEGURIDAD (starttls|tls|ninguna)
//	                             servidor de correo para los avisos a vecinos (vacío: solo log)
//	OPENMUNI_URL_PUBLICA         dirección pública (https://...) para los enlaces de baja de avisos
//	OPENMUNI_CLAVE_CONFIRMACION  clave que firma los tokens de confirmación del MCP;
//	                             las réplicas que comparten base tienen que usar la misma
//	                             (vacía: una al azar por proceso)
//	OPENMUNI_CLAVE_CERTIFICADOS  clave HMAC de los códigos de verificación de los
//	                             certificados de libre deuda, de al menos 32 caracteres
//	                             (vacía: una al azar, guardada en la base)
package main

import (
	"context"
	"errors"
	"flag"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"openmuni/internal/plataforma"
)

func main() {
	semilla := flag.String("semilla", "semillas/libertador-san-martin.json", "archivo JSON con el contenido inicial del organismo")
	base := flag.String("db", "openmuni.db", "archivo SQLite (':memory:' para no guardar nada)")
	dir := flag.String("addr", ":8080", "dirección donde escuchar")
	zona := flag.String("zona", plataforma.ZonaPorDefecto, "zona horaria del organismo")
	tasa := flag.Float64("tasa", plataforma.TasaPorDefecto, "pedidos por segundo por IP en /api/v1 y /mcp (negativo: sin límite)")
	rafaga := flag.Int("rafaga", plataforma.RafagaPorDefecto, "ráfaga de pedidos permitida por IP")
	proxy := flag.Bool("detras-de-proxy", false, "tomar la IP del cliente de X-Forwarded-For y marcar la cookie del panel como Secure")
	urlPublica := flag.String("url-publica", "", "dirección pública de la plataforma (https://...), para los links de pago y de verificación de certificados")
	admin := flag.Bool("crear-admin", false, "crear un administrador del panel y salir (contraseña en "+EnvClaveAdmin+" o por la entrada estándar)")
	adminEmail := flag.String("admin-email", "", "email del administrador (con -crear-admin)")
	adminNombre := flag.String("admin-nombre", "", "nombre del administrador (con -crear-admin)")
	flag.Parse()

	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	if *admin {
		adminACrear = &[2]string{*adminEmail, *adminNombre}
	}
	if err := correr(log, *semilla, *base, *dir, *zona, *urlPublica, *tasa, *rafaga, *proxy); err != nil {
		log.Error("la plataforma se detuvo", "error", err)
		os.Exit(1)
	}
}

// adminACrear (email, nombre) es el administrador a crear con -crear-admin.
var adminACrear *[2]string

func correr(log *slog.Logger, semilla, base, dir, zona, urlPublica string, tasa float64, rafaga int, proxy bool) error {
	clave := os.Getenv("OPENMUNI_CLAVE_GESTION")
	claveConf := os.Getenv("OPENMUNI_CLAVE_CONFIRMACION")
	if claveConf == "" {
		log.Warn("OPENMUNI_CLAVE_CONFIRMACION vacía: los tokens de confirmación no sobreviven a un reinicio ni sirven entre réplicas")
	} else if len(claveConf) < 32 {
		return errors.New("OPENMUNI_CLAVE_CONFIRMACION tiene que tener al menos 32 caracteres")
	}

	sem, err := plataforma.LeerSemilla(semilla)
	if err != nil {
		return err
	}
	s, err := plataforma.Abrir(base, sem.Municipio, zona)
	if err != nil {
		return err
	}
	defer s.Cerrar()
	s.FijarURLPublica(urlPublica)
	if k := os.Getenv("OPENMUNI_CLAVE_CERTIFICADOS"); k != "" {
		if err := s.FijarClaveCertificados([]byte(k)); err != nil {
			return errors.New("OPENMUNI_CLAVE_CERTIFICADOS tiene que tener al menos 32 caracteres")
		}
	}
	ctx, parar := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer parar()
	if err := s.Cargar(ctx, sem); err != nil {
		return err
	}
	if adminACrear != nil {
		return crearAdmin(ctx, s, adminACrear[0], adminACrear[1], os.Stdin, log)
	}
	if hay, err := s.HayAdministrador(ctx); err == nil && !hay {
		log.Warn("todavía no hay administrador del panel: crealo con -crear-admin")
	}
	avisos, err := notificador(s, log)
	if err != nil {
		return err
	}

	h := plataforma.APICon(s, plataforma.Config{ClaveGestion: clave, ClaveConfirmacion: []byte(claveConf),
		Tasa: tasa, Rafaga: rafaga, ConfiarProxy: proxy, CookieSegura: proxy, Registro: log,
		MCPGestion: mcpGestion(s, claveConf, log)})
	srv := &http.Server{
		Addr:              dir,
		Handler:           h,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    64 << 10,
		ErrorLog:          slog.NewLogLogger(log.Handler(), slog.LevelWarn),
	}
	// Cola de avisos a vecinos (SMTP o log).
	go s.EntregarAvisos(ctx, avisos, 30*time.Second, log)

	errs := make(chan error, 1)
	go func() {
		log.Info("plataforma OpenMuni en marcha", "organismo", sem.Municipio.Nombre, "addr", dir, "mcp", "/mcp", "panel", "/panel", "mcp_gestion", "/mcp/gestion",
			"esquema", plataforma.VersionEsquema())
		errs <- srv.ListenAndServe()
	}()
	select {
	case err := <-errs:
		return err
	case <-ctx.Done():
	}
	log.Info("cerrando: se terminan los pedidos en curso")
	apagar, cancelar := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancelar()
	if err := srv.Shutdown(apagar); err != nil {
		return err
	}
	if err := <-errs; !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}
