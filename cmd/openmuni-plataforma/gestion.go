package main

import (
	"bufio"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"strings"

	"openmuni/internal/gestionmcp"
	"openmuni/internal/plataforma"
)

// EnvClaveAdmin es la variable de la contraseña del primer administrador
// (-crear-admin). Si falta, se lee una línea de la entrada estándar.
const EnvClaveAdmin = "OPENMUNI_ADMIN_CLAVE"

// crearAdmin da de alta un administrador y termina. La contraseña nunca va
// como argumento (quedaría en el historial y en la lista de procesos).
func crearAdmin(ctx context.Context, s *plataforma.Store, email, nombre string, entrada io.Reader, log *slog.Logger) error {
	if strings.TrimSpace(email) == "" || strings.TrimSpace(nombre) == "" {
		return errors.New("-crear-admin necesita -admin-email y -admin-nombre")
	}
	clave := os.Getenv(EnvClaveAdmin)
	if clave == "" {
		fmt.Fprint(os.Stderr, "Contraseña del administrador (entre 10 y 128 caracteres): ")
		l, err := bufio.NewReader(entrada).ReadString('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return err
		}
		clave = strings.TrimRight(l, "\r\n")
	}
	hay, err := s.HayAdministrador(ctx)
	if err != nil {
		return err
	}
	if hay {
		log.Warn("ya hay un administrador activo: se agrega otro")
	}
	u, err := s.CrearAdministrador(ctx, email, nombre, clave)
	if err != nil {
		return err
	}
	log.Info("administrador creado; entrá al panel en /panel con ese email", "id", u.ID, "email", u.Email)
	return nil
}

// notificador elige cómo se entregan los avisos a vecinos: SMTP si está
// configurado (OPENMUNI_SMTP_*), si no, solo se registran en el log.
func notificador(s *plataforma.Store, log *slog.Logger) (plataforma.Notificador, error) {
	c, ok, err := plataforma.ConfigSMTPDesdeEntorno(os.Getenv)
	if err != nil {
		return nil, err
	}
	if !ok {
		log.Warn("OPENMUNI_SMTP_HOST vacío: los avisos a vecinos solo se registran en el log")
		return plataforma.NotificadorLog{Log: log}, nil
	}
	n, err := plataforma.NuevoNotificadorSMTP(s, c, log)
	if err != nil {
		return nil, err
	}
	log.Info("avisos por email", "servidor", c.Host, "remitente", c.Remitente)
	return n, nil
}

// mcpGestion arma el MCP del personal (/mcp/gestion). Sus tokens de
// confirmación se firman con una clave derivada de la del MCP de vecinos,
// así dos réplicas con la misma configuración se entienden.
func mcpGestion(s *plataforma.Store, claveConfirmacion string, log *slog.Logger) http.Handler {
	var clave []byte
	if claveConfirmacion != "" {
		m := hmac.New(sha256.New, []byte(claveConfirmacion))
		m.Write([]byte("openmuni-mcp-gestion"))
		clave = m.Sum(nil)
	}
	return gestionmcp.Handler(s, gestionmcp.Opciones{Clave: clave, Registro: log})
}
