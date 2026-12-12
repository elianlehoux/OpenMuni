package plataforma

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"openmuni/internal/perfil"
)

// notificadorPrueba guarda lo que se envía y puede fallar a pedido.
type notificadorPrueba struct {
	mu       sync.Mutex
	enviados []AvisoVecino
	fallar   bool
}

func (n *notificadorPrueba) Enviar(_ context.Context, a AvisoVecino) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.fallar {
		return errors.New("servidor de correo caído")
	}
	n.enviados = append(n.enviados, a)
	return nil
}

func TestAvisos_ColaConConsentimientoYReintentos(t *testing.T) {
	s := nuevaPrueba(t)
	cs := clienteMCP(t, s)
	quiere := reclamoMCP(t, cs, argsBache("Pozo", "Calle Principal 500", latCentro,
		map[string]any{"nombre": "Ana Pérez", "dni": "30123456", "email": "ana@example.com", "acepta_avisos": true}))
	noQuiere := reclamoMCP(t, cs, argsBache("Pozo", "Avenida de Acceso 1200", latCentro+0.01,
		map[string]any{"nombre": "Beto Gómez", "dni": "28111222", "email": "beto@example.com"}))
	// Aceptar avisos sin dar un contacto se rechaza en la vista previa.
	if e := errorMCP(t, llamarMCP(t, cs, perfil.HCrearReclamo, argsBache("Pozo", "Avenida de Acceso 1400", latCentro+0.02,
		map[string]any{"nombre": "Caro", "dni": "33444555", "acepta_avisos": true}), nil)); !strings.HasPrefix(e.Campo, "vecino") {
		t.Fatalf("avisos sin contacto: %+v", e)
	}
	for _, num := range []string{quiere.Numero, noQuiere.Numero} {
		if _, err := s.CambiarEstadoReclamo(ctxb, num, ReclamoAsignado, "Obras públicas", "Cuadrilla 1"); err != nil {
			t.Fatal(err)
		}
	}
	// Solo se encola el de quien dio contacto y aceptó.
	for num, quiere := range map[string]int{quiere.Numero: 1, noQuiere.Numero: 0} {
		if l, _ := s.AvisosDe(ctxb, num); len(l) != quiere {
			t.Fatalf("%s: %d avisos, se esperaban %d", num, len(l), quiere)
		}
	}

	// Falla el envío: se reintenta más tarde, no enseguida.
	n := &notificadorPrueba{fallar: true}
	if k, err := s.ProcesarAvisos(ctxb, n, 0); err != nil || k != 0 {
		t.Fatalf("con el envío caído: %d %v", k, err)
	}
	l, _ := s.AvisosDe(ctxb, quiere.Numero)
	if l[0].Intentos != 1 || l[0].Error == "" || l[0].Enviado != "" {
		t.Fatalf("intento fallido registrado: %+v", l[0])
	}
	n.fallar = false
	if k, _ := s.ProcesarAvisos(ctxb, n, 0); k != 0 {
		t.Fatal("antes de la espera no se reintenta")
	}
	s.FijarReloj(func() time.Time { return time.Date(2026, 12, 14, 9, 2, 0, 0, time.UTC) })
	if k, err := s.ProcesarAvisos(ctxb, n, 0); err != nil || k != 1 || len(n.enviados) != 1 {
		t.Fatalf("reintento: %d %v", k, err)
	}
	a := n.enviados[0]
	if a.Canal != "email" || a.Destino != "ana@example.com" || !strings.Contains(a.Cuerpo, quiere.Numero) || !strings.Contains(a.Cuerpo, "asignado") {
		t.Fatalf("aviso: %+v", a)
	}
	if strings.Contains(a.Cuerpo, quiere.ClaveSeguimiento) || strings.Contains(a.Cuerpo, "30123456") || strings.Contains(a.Cuerpo, "Calle Principal") {
		t.Fatalf("el aviso no lleva la clave, el DNI ni la dirección: %s", a.Cuerpo)
	}
	// Ya enviado: no se vuelve a mandar.
	if k, _ := s.ProcesarAvisos(ctxb, n, 0); k != 0 || len(n.enviados) != 1 {
		t.Fatal("un aviso enviado no se repite")
	}

	// A quien se sumó con contacto y consentimiento también se le avisa.
	confirmarMCP(t, cs, perfil.HSumarseReclamo, map[string]any{"numero": quiere.Numero,
		"vecino": map[string]any{"nombre": "Dani", "dni": "35000111", "telefono": "343 555-7777", "acepta_avisos": true}}, nil)
	resolver2 := []string{ReclamoEnCurso, ReclamoResuelto}
	for _, e := range resolver2 {
		if _, err := s.CambiarEstadoReclamo(ctxb, quiere.Numero, e, "Obras públicas", "Avance"); err != nil {
			t.Fatal(err)
		}
	}
	l, _ = s.AvisosDe(ctxb, quiere.Numero)
	tel := 0
	for _, x := range l {
		if x.Canal == "telefono" {
			tel++
		}
	}
	if len(l) != 5 || tel != 2 {
		t.Fatalf("avisos a titular y adherente: %+v", l)
	}
}

func TestAvisos_NotificadorLogEnmascara(t *testing.T) {
	var buf bytes.Buffer
	n := NotificadorLog{Log: slog.New(slog.NewTextHandler(&buf, nil))}
	if err := n.Enviar(ctxb, AvisoVecino{Canal: "email", Destino: "ana.perez@example.com", Asunto: "Novedades", Referencia: "REC-AAAA-BBBB",
		Cuerpo: "texto"}); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(buf.String(), "ana.perez@example.com") || !strings.Contains(buf.String(), "REC-AAAA-BBBB") {
		t.Fatalf("el log no lleva el destino completo: %s", buf.String())
	}
	for in, quiere := range map[string]string{"3435551234": "******1234", "ana.perez@example.com": "an***@example.com", "12": "****"} {
		if got := EnmascararDestino(in); got != quiere {
			t.Errorf("EnmascararDestino(%q) = %q, se esperaba %q", in, got, quiere)
		}
	}
}
