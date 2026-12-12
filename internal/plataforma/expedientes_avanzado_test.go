package plataforma

import (
	"strings"
	"testing"

	"openmuni/internal/perfil"
)

type salidaExp struct {
	Token      string             `json:"token_confirmacion"`
	Expediente *perfil.Expediente `json:"expediente"`
}

func TestExpedientes_TransicionesObservacionesYPases(t *testing.T) {
	s := nuevaPrueba(t)
	cs := clienteMCP(t, s)
	var ini salidaExp
	if res := confirmarMCP(t, cs, perfil.HIniciarTramite, map[string]any{"tramite_id": "poda",
		"datos":  map[string]any{"domicilio": "Calle Principal 300", "cantidad_arboles": "2", "motivo": "Ramas sobre cables"},
		"vecino": map[string]any{"nombre": "Ana Pérez", "dni": "30123456", "email": "ana@example.com", "acepta_avisos": true}}, &ini); res.IsError || ini.Expediente == nil {
		t.Fatalf("iniciar: %s", texto(res))
	}
	e := *ini.Expediente
	if e.Caratula != "ANA PÉREZ s/ Solicitud de poda o extracción de árbol" {
		t.Fatalf("carátula: %q", e.Caratula)
	}
	if e.PlazoDiasHabiles != 20 || e.FechaEstimada == "" || e.ProximoPaso == "" {
		t.Fatalf("plazo y próximo paso: %+v", e.ExpedienteExtendido)
	}
	num, cred := e.Numero, map[string]any{"numero": e.Numero, "clave_seguimiento": e.ClaveSeguimiento}

	// Transiciones inválidas: de iniciado no se aprueba ni se finaliza.
	for _, est := range []string{"aprobado", "finalizado", "archivado", "volando"} {
		if _, err := s.CambiarEstadoExpediente(ctxb, num, est, "Espacios verdes", "x"); err == nil {
			t.Fatalf("iniciado → %s tendría que fallar", est)
		}
	}
	if _, err := s.CambiarEstadoExpediente(ctxb, num, "aprobado", "Espacios verdes", ""); codigo(err) != "transicion_invalida" {
		t.Fatalf("código de la transición inválida: %v", err)
	}
	// Sin observación pendiente no se responde.
	if er := errorMCP(t, llamarMCP(t, cs, perfil.HResponderObs, con(cred, "texto", "Adjunto"), nil)); er.Codigo != "sin_observacion" {
		t.Fatalf("sin observación: %+v", er)
	}
	// Observar exige el detalle (lo que el vecino tiene que corregir).
	if _, err := s.CambiarEstadoExpediente(ctxb, num, "en_revision", "Espacios verdes", "Se revisa"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CambiarEstadoExpediente(ctxb, num, "observado", "Espacios verdes", ""); err == nil {
		t.Fatal("observar sin detalle")
	}
	if _, err := s.CambiarEstadoExpediente(ctxb, num, "observado", "Espacios verdes", "Falta una foto del árbol"); err != nil {
		t.Fatal(err)
	}
	var obs perfil.Expediente
	llamarMCP(t, cs, perfil.HConsultarExpediente, cred, &obs)
	if obs.Estado != "observado" || len(obs.Observaciones) != 1 || obs.Observaciones[0].Texto != "Falta una foto del árbol" ||
		!strings.Contains(obs.ProximoPaso, perfil.HResponderObs) {
		t.Fatalf("observado: %+v", obs)
	}
	// El vecino responde en dos pasos (con otra clave, no).
	if er := errorMCP(t, llamarMCP(t, cs, perfil.HResponderObs, map[string]any{"numero": num, "clave_seguimiento": "AAAA-AAAA-AAAA", "texto": "x"}, nil)); er.Codigo != "no_encontrado" {
		t.Fatalf("otra clave: %+v", er)
	}
	resp := con(con(cred, "texto", "Subí la foto"), "adjuntos", []string{"https://archivos.example.com/foto.jpg"})
	var r salidaExp
	if res := confirmarMCP(t, cs, perfil.HResponderObs, resp, &r); res.IsError || r.Expediente == nil || r.Expediente.Estado != "en_revision" {
		t.Fatalf("responder: %s", texto(res))
	}
	if o := r.Expediente.Observaciones[0]; o.Respuesta != "Subí la foto" || len(o.Adjuntos) != 1 || o.Respondida == "" {
		t.Fatalf("respuesta registrada: %+v", o)
	}
	// Pase con recepción: mientras está pendiente no se hace otro.
	if _, err := s.PaseExpediente(ctxb, num, "Área que no existe", ""); codigo(err) != "area_inexistente" {
		t.Fatalf("área inexistente: %v", err)
	}
	p, err := s.PaseExpediente(ctxb, num, "Obras públicas", "Para cortar ramas sobre cables")
	if err != nil || p.PasePendiente == "" {
		t.Fatalf("pase: %v %+v", err, p.ExpedienteExtendido)
	}
	if _, err := s.PaseExpediente(ctxb, num, "Alumbrado", ""); codigo(err) != "pase_pendiente" {
		t.Fatalf("pase con otro pendiente: %v", err)
	}
	rec, err := s.RecibirPase(ctxb, num, "Obras públicas", "Juan (cuadrilla)")
	if err != nil || rec.PasePendiente != "" || rec.AreaActual != "Obras públicas" {
		t.Fatalf("recepción: %v %+v", err, rec)
	}
	// aprobado → finalizado → archivado; finalizado no vuelve atrás.
	for _, est := range []string{"aprobado", "finalizado"} {
		if _, err := s.CambiarEstadoExpediente(ctxb, num, est, "Obras públicas", "Listo"); err != nil {
			t.Fatalf("%s: %v", est, err)
		}
	}
	if _, err := s.CambiarEstadoExpediente(ctxb, num, "en_revision", "Obras públicas", "x"); codigo(err) != "transicion_invalida" {
		t.Fatalf("finalizado → en_revision: %v", err)
	}
	if _, err := s.PaseExpediente(ctxb, num, "Alumbrado", ""); codigo(err) != "expediente_cerrado" {
		t.Fatalf("pase de un cerrado: %v", err)
	}
	var fin perfil.Expediente
	llamarMCP(t, cs, perfil.HConsultarExpediente, cred, &fin)
	if fin.Estado != "finalizado" || fin.FechaEstimada != "" {
		t.Fatalf("finalizado sin fecha estimada: %+v", fin.ExpedienteExtendido)
	}
	// Cada cambio de estado le avisó a la vecina (aceptó avisos).
	if av, _ := s.AvisosDe(ctxb, num); len(av) < 4 {
		t.Fatalf("avisos de cambios de estado: %d", len(av))
	}
}

func TestExpedientes_CamposTipados(t *testing.T) {
	s := nuevaPrueba(t)
	cs := clienteMCP(t, s)
	vecina := map[string]any{"nombre": "Ana Pérez", "dni": "30123456"}
	casos := []struct {
		tramite string
		datos   map[string]any
		campo   string
	}{
		{"registro-mascota", map[string]any{"nombre_mascota": "Toby", "especie": "loro", "domicilio": "Belgrano 12"}, "datos.especie"},
		{"registro-mascota", map[string]any{"nombre_mascota": "Toby", "especie": "perro", "domicilio": "Belgrano 12", "edad_anios": "cuarenta"}, "datos.edad_anios"},
		{"registro-mascota", map[string]any{"nombre_mascota": "Toby", "especie": "perro", "domicilio": "Belgrano 12", "edad_anios": "40"}, "datos.edad_anios"},
		{"registro-mascota", map[string]any{"nombre_mascota": "Toby", "especie": "perro", "domicilio": "Belgrano 12", "telefono": "llamame"}, "datos.telefono"},
		{"residuos-voluminosos", map[string]any{"domicilio": "Mitre 1", "detalle": "Un sillón", "tipo_residuo": "nuclear"}, "datos.tipo_residuo"},
		{"residuos-voluminosos", map[string]any{"domicilio": "Mitre 1", "detalle": "Un sillón", "cantidad_bultos": "0"}, "datos.cantidad_bultos"},
		{"poda", map[string]any{"domicilio": "Mitre 1", "email": "no-es-un-email"}, "datos.email"},
		{"poda", map[string]any{"domicilio": "Mitre 1", "cantidad_arboles": "21"}, "datos.cantidad_arboles"},
		{"poda", map[string]any{"cantidad_arboles": "2"}, "datos.domicilio"},
	}
	for _, c := range casos {
		e := errorMCP(t, llamarMCP(t, cs, perfil.HIniciarTramite, map[string]any{"tramite_id": c.tramite, "datos": c.datos, "vecino": vecina}, nil))
		if e.Campo != c.campo {
			t.Errorf("%s %v: campo %q, se esperaba %q (%s)", c.tramite, c.datos, e.Campo, c.campo, e.Error)
		}
	}
	// Los válidos se normalizan: opción sin mayúsculas, número limpio.
	var ok salidaExp
	if res := confirmarMCP(t, cs, perfil.HIniciarTramite, map[string]any{"tramite_id": "registro-mascota",
		"datos": map[string]any{"nombre_mascota": "Toby", "especie": "PERRO", "domicilio": "Belgrano 12", "edad_anios": " 4 "}, "vecino": vecina}, &ok); res.IsError {
		t.Fatalf("válido: %s", texto(res))
	}
	if d := datosExpediente(t, s, ok.Expediente.Numero); d["especie"] != "perro" || d["edad_anios"] != "4" {
		t.Fatalf("normalizados: %v", d)
	}
	// La ficha publica los campos con su tipo y opciones.
	var tr perfil.Tramite
	llamarMCP(t, cs, perfil.HVerTramite, map[string]any{"id": "residuos-voluminosos"}, &tr)
	tipos := map[string]string{}
	for _, c := range tr.Campos {
		tipos[c.Nombre] = c.Tipo
	}
	if tipos["tipo_residuo"] != "opcion" || tipos["cantidad_bultos"] != "numero" || tipos["telefono"] != "telefono" {
		t.Fatalf("tipos en la ficha: %v", tipos)
	}
}
