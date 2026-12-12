package plataforma

import (
	"encoding/json"
	"strings"
	"testing"

	"openmuni/internal/perfil"
)

type salidaReporte struct {
	Token   string                 `json:"token_confirmacion"`
	Reporte *perfil.ReporteMascota `json:"reporte"`
}

type busquedaMascotas struct {
	Reportes []perfil.ReporteMascota `json:"reportes"`
}

func TestMascotas_PrivacidadDelContacto(t *testing.T) {
	s := nuevaPrueba(t)
	cs := clienteMCP(t, s)

	// Un reporte sin consentimiento: el teléfono no aparece en ninguna
	// parte de la búsqueda pública.
	sin := map[string]any{"especie": "gato", "color": "negro", "senas": "collar verde con cascabel", "zona": "Barrio Norte",
		"contacto": map[string]any{"nombre": "Ana Pérez", "telefono": "343 555-1111", "dni": "30123456"}}
	var r1 salidaReporte
	if res := confirmarMCP(t, cs, perfil.HMascotaPerdida, sin, &r1); res.IsError || r1.Reporte == nil {
		t.Fatalf("reportar: %s", texto(res))
	}
	con := map[string]any{"especie": "perro", "color": "marrón", "senas": "sin cola, muy manso", "zona": "Puiggari",
		"contacto": map[string]any{"nombre": "Beto Gómez", "telefono": "343 555-2222"}, "mostrar_contacto": true}
	var r2 salidaReporte
	confirmarMCP(t, cs, perfil.HMascotaHallada, con, &r2)

	res := llamarMCP(t, cs, perfil.HBuscarPerdidas, map[string]any{}, nil)
	crudo := texto(res)
	for _, prohibido := range []string{"5551111", "555-1111", "Ana Pérez", "30123456", "3430000002", "vecina@example.com", "clave_seguimiento"} {
		if strings.Contains(crudo, prohibido) {
			t.Errorf("la búsqueda pública muestra %q", prohibido)
		}
	}
	var b busquedaMascotas
	json.Unmarshal([]byte(crudo), &b)
	var vistoSin, vistoCon *perfil.ReporteMascota
	for i := range b.Reportes {
		switch b.Reportes[i].Numero {
		case r1.Reporte.Numero:
			vistoSin = &b.Reportes[i]
		case r2.Reporte.Numero:
			vistoCon = &b.Reportes[i]
		}
	}
	if vistoSin == nil || vistoCon == nil {
		t.Fatalf("faltan reportes en la búsqueda: %s", crudo)
	}
	if vistoSin.Contacto != "" || !strings.Contains(vistoSin.ComoContactar, r1.Reporte.Numero) || !strings.Contains(vistoSin.ComoContactar, "Zoonosis") {
		t.Fatalf("sin consentimiento: por Zoonosis con el número del reporte: %+v", vistoSin)
	}
	if !strings.Contains(vistoCon.Contacto+vistoCon.ComoContactar, "5552222") && !strings.Contains(vistoCon.Contacto+vistoCon.ComoContactar, "555-2222") {
		t.Fatalf("con consentimiento se ve el contacto: %+v", vistoCon)
	}
	// La semilla trae cuatro reportes de ejemplo; se filtran por tipo, especie y texto.
	var f busquedaMascotas
	llamarMCP(t, cs, perfil.HBuscarPerdidas, map[string]any{"tipo": "perdida", "especie": "perro"}, &f)
	for _, r := range f.Reportes {
		if r.Tipo != perfil.ReportePerdida || r.Especie != "perro" {
			t.Fatalf("filtro: %+v", r)
		}
	}
	llamarMCP(t, cs, perfil.HBuscarPerdidas, map[string]any{"texto": "caniche blanco"}, &f)
	if len(f.Reportes) == 0 || f.Reportes[0].Numero != "PER-SEM1-0004" {
		t.Fatalf("búsqueda por señas: %+v", f.Reportes)
	}
	// La zona es obligatoria y el contacto también.
	if e := errorMCP(t, llamarMCP(t, cs, perfil.HMascotaPerdida, map[string]any{"especie": "perro", "contacto": map[string]any{"telefono": "3435551111"}}, nil)); e.Campo != "zona" {
		t.Fatalf("sin zona: %+v", e)
	}
	if e := errorMCP(t, llamarMCP(t, cs, perfil.HMascotaHallada, map[string]any{"especie": "perro", "zona": "Centro"}, nil)); e.Codigo != "contacto_faltante" {
		t.Fatalf("sin contacto: %+v", e)
	}
	// Gestión lo da por resuelto y deja de verse.
	if _, err := s.ResolverReporteMascota(ctxb, r2.Reporte.Numero, "Volvió con su familia"); err != nil {
		t.Fatal(err)
	}
	llamarMCP(t, cs, perfil.HBuscarPerdidas, map[string]any{"zona": "Puiggari", "especie": "perro"}, &f)
	for _, r := range f.Reportes {
		if r.Numero == r2.Reporte.Numero {
			t.Fatal("un reporte resuelto no se publica")
		}
	}
}

func TestMascotas_RegistroYReporteDeLaPropia(t *testing.T) {
	s := nuevaPrueba(t)
	cs := clienteMCP(t, s)
	ana := map[string]any{"nombre": "Ana Pérez", "dni": "30123456"}
	var reg struct {
		Token   string          `json:"token_confirmacion"`
		Mascota *perfil.Mascota `json:"mascota"`
	}
	llamarMCP(t, cs, perfil.HRegistrarMascota, map[string]any{"nombre": "Luna", "especie": "gata", "vecino": ana}, nil)
	args := map[string]any{"nombre": "Luna", "especie": "gato", "color": "tricolor", "chip": "985112003456789", "castrada": true,
		"antirrabica": "2026-03-10", "vecino": ana}
	if res := confirmarMCP(t, cs, perfil.HRegistrarMascota, args, &reg); res.IsError || reg.Mascota == nil || reg.Mascota.ClaveSeguimiento == "" {
		t.Fatalf("registrar: %s", texto(res))
	}
	m := *reg.Mascota
	if !m.AntirrabicaVigente {
		t.Fatalf("antirrábica de marzo vigente en diciembre: %+v", m)
	}
	// El mismo chip no se registra dos veces.
	delete(args, "token_confirmacion")
	if e := errorMCP(t, llamarMCP(t, cs, perfil.HRegistrarMascota, con(args, "nombre", "Otra"), nil)); e.Codigo != "chip_registrado" {
		t.Fatalf("chip repetido: %+v", e)
	}
	// Se reporta perdida con su id: con otra clave, no; con la suya, sí, y
	// los datos salen del registro.
	rep := map[string]any{"mascota_id": m.ID, "zona": "Centro", "contacto": map[string]any{"telefono": "3435553333"},
		"credencial": map[string]any{"clave_seguimiento": "AAAA-AAAA-AAAA"}}
	if e := errorMCP(t, llamarMCP(t, cs, perfil.HMascotaPerdida, rep, nil)); e.Codigo != "no_encontrado" {
		t.Fatalf("otra clave: %+v", e)
	}
	rep["credencial"] = map[string]any{"clave_seguimiento": m.ClaveSeguimiento}
	var out salidaReporte
	if res := confirmarMCP(t, cs, perfil.HMascotaPerdida, rep, &out); res.IsError || out.Reporte == nil {
		t.Fatalf("reporte de la propia: %s", texto(res))
	}
	if out.Reporte.Especie != "gato" || out.Reporte.Nombre != "Luna" || out.Reporte.Color != "tricolor" {
		t.Fatalf("datos del registro: %+v", out.Reporte)
	}
	delete(rep, "token_confirmacion")
	if e := errorMCP(t, llamarMCP(t, cs, perfil.HMascotaPerdida, rep, nil)); e.Codigo != "reporte_ya_publicado" {
		t.Fatalf("reporte repetido: %+v", e)
	}
	// La fecha no puede ser futura.
	if e := errorMCP(t, llamarMCP(t, cs, perfil.HMascotaHallada, map[string]any{"especie": "perro", "zona": "Centro", "fecha": "2027-01-10",
		"contacto": map[string]any{"telefono": "3435551111"}}, nil)); e.Campo != "fecha" {
		t.Fatalf("fecha futura: %+v", e)
	}
}
