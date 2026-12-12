package conformidad

import (
	"encoding/json"
	"slices"
	"strings"
	"time"

	"openmuni/internal/perfil"
)

// Puntos de los servicios al vecino (perfil 0.3). Cada grupo es opcional:
// se exige solo si el organismo lo publica, y entonces tiene que estar
// completo, figurar en el descriptor y cumplir su contrato.

// gruposServicios: capacidad del descriptor y sus herramientas.
var gruposServicios = []struct {
	nombre       string
	herramientas []string
}{
	{"avisos", []string{perfil.HAvisos}},
	{"informacion", []string{perfil.HDondeHago, perfil.HContactoArea, perfil.HFarmacias, perfil.HRecoleccion}},
	{"reclamos_avanzados", []string{perfil.HSumarseReclamo, perfil.HReabrirReclamo, perfil.HCalificarReclamo}},
	{"turnos_avanzados", []string{perfil.HConsultarTurno, perfil.HReprogramarTurno, perfil.HBuscarTurnos}},
	{"expedientes_avanzados", []string{perfil.HResponderObs}},
	{"mascotas", []string{perfil.HRegistrarMascota, perfil.HMascotaPerdida, perfil.HMascotaHallada, perfil.HBuscarPerdidas}},
}

// escriturasServicios: herramientas nuevas que cambian datos (van en dos
// pasos, con token_confirmacion y clave_idempotencia).
var escriturasServicios = []string{perfil.HSumarseReclamo, perfil.HReabrirReclamo, perfil.HCalificarReclamo,
	perfil.HReprogramarTurno, perfil.HResponderObs, perfil.HRegistrarMascota, perfil.HMascotaPerdida, perfil.HMascotaHallada}

var puntosServicios = []definicion{
	{"servicios_descriptor", "cada módulo de servicios publicado está completo y declarado en el descriptor con su versión", "", probarDescriptorServicios},
	{"informacion", "donde_hago, contacto_de_area, farmacias_de_turno y que_dia_pasa_la_basura, sin pedir identidad", "informacion", probarInformacion},
	{"avisos", "avisos_vigentes con zona, vigencia y filtro", "avisos", probarAvisos},
	{"reclamos_avanzados", "sumarse, reabrir y calificar en dos pasos, sin duplicar y con credencial", "reclamos_avanzados", probarReclamosAvanzados},
	{"turnos_avanzados", "buscar_turnos con preferencias, consultar_turno y reprogramar_turno atómico", "turnos_avanzados", probarTurnosAvanzados},
	{"expedientes_avanzados", "responder_observacion con credencial y solo con una observación pendiente", "expedientes_avanzados", probarExpedientesAvanzados},
	{"mascotas", "registro y reportes en dos pasos; la búsqueda pública solo muestra el contacto con consentimiento", "mascotas", probarMascotas},
}

// gruposServiciosPublicados marca en s.caps los grupos de servicios
// completos y avisa los incompletos.
func gruposServiciosPublicados(s *suite, p *punto, publicadas map[string]bool) {
	for _, g := range gruposServicios {
		var tiene, falta []string
		for _, h := range g.herramientas {
			if publicadas[h] {
				tiene = append(tiene, h)
			} else {
				falta = append(falta, h)
			}
		}
		switch {
		case len(falta) == 0:
			s.caps[g.nombre] = true
		case len(tiene) > 0:
			p.Errorf("módulo %s incompleto: publica %s pero falta %s", g.nombre, strings.Join(tiene, ", "), strings.Join(falta, ", "))
		}
	}
}

func probarDescriptorServicios(s *suite, p *punto) {
	d := s.info.Descriptor
	if d == nil {
		p.Fatalf("sin descriptor no se puede saber qué módulos declara")
	}
	var publicados []string
	for _, g := range gruposServicios {
		declara := d.Capacidades[g.nombre] != ""
		switch {
		case s.caps[g.nombre] && !declara:
			p.Errorf("publica las herramientas de %s pero el descriptor no declara la capacidad", g.nombre)
		case !s.caps[g.nombre] && declara:
			p.Errorf("el descriptor declara %s %s pero no publica sus herramientas", g.nombre, d.Capacidades[g.nombre])
		case declara:
			publicados = append(publicados, g.nombre+" "+d.Capacidades[g.nombre])
		}
	}
	if len(publicados) == 0 {
		p.Notaf("no publica módulos de servicios al vecino")
		return
	}
	p.Notaf("módulos: %s", strings.Join(publicados, ", "))
}

// ---- información ----

func probarInformacion(s *suite, p *punto) {
	var dh perfil.DondeSeHace
	p.leerOK(perfil.HDondeHago, map[string]any{"consulta": "licencia de conducir"}, &dh)
	for _, o := range dh.Oficinas {
		if o.Nombre == "" {
			p.Errorf("donde_hago: oficina sin nombre: %+v", o)
		}
	}
	p.errorEsperado("donde_hago sin consulta", p.llamar(perfil.HDondeHago, map[string]any{}, nil))

	var ca perfil.ContactoArea
	p.leerOK(perfil.HContactoArea, map[string]any{}, &ca)
	for _, t := range ca.Telefonos {
		if t.Servicio == "" || t.Telefono == "" {
			p.Errorf("contacto_de_area: teléfono sin servicio o número: %+v", t)
		}
	}

	var fa struct {
		Fecha     string                 `json:"fecha"`
		Farmacias []perfil.FarmaciaTurno `json:"farmacias"`
	}
	p.leerOK(perfil.HFarmacias, map[string]any{}, &fa)
	for _, f := range fa.Farmacias {
		if f.Nombre == "" || f.Direccion == "" || f.Horario == "" {
			p.Errorf("farmacias_de_turno: farmacia sin nombre, dirección u horario: %+v", f)
		}
	}
	p.errorEsperado("farmacias_de_turno con una fecha inválida", p.llamar(perfil.HFarmacias, map[string]any{"fecha": "mañana a la tarde"}, nil), "fecha_invalida")

	p.errorEsperado("que_dia_pasa_la_basura sin dirección ni barrio", p.llamar(perfil.HRecoleccion, map[string]any{}, nil))
	e := p.errorEsperado("que_dia_pasa_la_basura de un barrio inexistente", p.llamar(perfil.HRecoleccion, map[string]any{"barrio": textoImposible}, nil))
	if e.QueHacer == "" {
		p.Errorf("que_dia_pasa_la_basura: un barrio desconocido tiene que decir qué preguntarle al vecino")
	}
	p.Notaf("%d oficina(s) para «licencia de conducir», %d teléfono(s) útiles, %d farmacia(s) de turno", len(dh.Oficinas), len(ca.Telefonos), len(fa.Farmacias))
}

func probarAvisos(s *suite, p *punto) {
	var todos struct {
		Avisos []perfil.Aviso `json:"avisos"`
	}
	p.leerOK(perfil.HAvisos, map[string]any{}, &todos)
	for _, a := range todos.Avisos {
		if a.ID == "" || a.Titulo == "" || a.Tipo == "" {
			p.Errorf("avisos_vigentes: aviso sin id, título o tipo: %+v", a)
		}
	}
	var filtrados struct {
		Avisos []perfil.Aviso `json:"avisos"`
	}
	p.leerOK(perfil.HAvisos, map[string]any{"tipo": "tipo-que-no-existe"}, &filtrados)
	if len(filtrados.Avisos) != 0 {
		p.Errorf("avisos_vigentes con un tipo inexistente tendría que venir vacío y trajo %d", len(filtrados.Avisos))
	}
	p.Notaf("%d aviso(s) vigente(s)", len(todos.Avisos))
}

// ---- reclamos ----

func probarReclamosAvanzados(s *suite, p *punto) {
	p.errorEsperado("sumarse_a_reclamo a un número inexistente",
		p.llamar(perfil.HSumarseReclamo, map[string]any{"numero": numeroInexiste, "vecino": map[string]any{"dni": dniAjeno}}, nil))
	p.errorEsperado("reabrir_reclamo con una clave inventada",
		p.llamar(perfil.HReabrirReclamo, map[string]any{"numero": numeroInexiste, "clave_seguimiento": claveInventada, "motivo": "sigue igual"}, nil))
	p.errorEsperado("calificar_reclamo con puntaje 9",
		p.llamar(perfil.HCalificarReclamo, map[string]any{"numero": numeroInexiste, "clave_seguimiento": claveInventada, "puntaje": 9}, nil), "puntaje_invalido")
	p.errorEsperado("reabrir_reclamo sin credencial",
		p.llamar(perfil.HReabrirReclamo, map[string]any{"numero": numeroInexiste, "motivo": "sigue igual"}, nil), "credencial_faltante")
	if !s.op.Escribir || s.reclamo == "" {
		p.Notaf("validaciones correctas; sin un reclamo de prueba no se prueba sumarse (solo con -escribir)")
		return
	}
	// Otro vecino se suma al reclamo de prueba: dos pasos, sin duplicar.
	args := map[string]any{"numero": s.reclamo, "vecino": map[string]any{"nombre": "Vecina que se suma", "dni": dniAjeno}}
	c := p.vistaPrevia(perfil.HSumarseReclamo, args, hizo("reclamo"))
	var out struct {
		Reclamo *perfil.Reclamo `json:"reclamo"`
	}
	p.leerOK(perfil.HSumarseReclamo, con(args, map[string]any{"token_confirmacion": c.TokenConfirmacion}), &out)
	if out.Reclamo == nil || out.Reclamo.Numero != s.reclamo {
		p.Fatalf("sumarse_a_reclamo con token no devolvió el reclamo %s", s.reclamo)
	}
	if out.Reclamo.Adherentes < 1 {
		p.Errorf("después de sumarse, adherentes tendría que ser al menos 1: %+v", out.Reclamo)
	}
	if out.Reclamo.Direccion != "" || out.Reclamo.Descripcion != "" {
		p.Errorf("sumarse_a_reclamo devuelve la dirección o la descripción del reclamo de otro vecino")
	}
	p.errorEsperado("sumarse_a_reclamo dos veces", p.llamar(perfil.HSumarseReclamo, args, nil), "ya_sumado")
	// Un reclamo abierto no se califica ni se reabre.
	cred := map[string]any{"numero": s.reclamo, "clave_seguimiento": s.claveReclamo}
	p.errorEsperado("calificar_reclamo de un reclamo abierto",
		p.llamar(perfil.HCalificarReclamo, con(cred, map[string]any{"puntaje": 4}), nil), "reclamo_abierto")
	p.errorEsperado("reabrir_reclamo de un reclamo abierto",
		p.llamar(perfil.HReabrirReclamo, con(cred, map[string]any{"motivo": "sigue igual"}), nil), "reclamo_abierto")
	p.Notaf("un vecino se sumó al reclamo %s", s.reclamo)
}

// ---- turnos ----

func probarTurnosAvanzados(s *suite, p *punto) {
	var sv struct {
		Servicios []perfil.ServicioTurno `json:"servicios"`
	}
	p.leerOK(perfil.HServicios, nil, &sv)
	p.errorEsperado("buscar_turnos con una franja inválida",
		p.llamar(perfil.HBuscarTurnos, map[string]any{"servicio_id": idInexistente, "franja": "noche"}, nil))
	p.errorEsperado("consultar_turno inexistente",
		p.llamar(perfil.HConsultarTurno, map[string]any{"codigo": numeroInexiste, "clave_seguimiento": claveInventada}, nil))
	p.errorEsperado("reprogramar_turno con una clave inventada",
		p.llamar(perfil.HReprogramarTurno, map[string]any{"codigo": numeroInexiste, "clave_seguimiento": claveInventada, "nuevo_inicio": "2030-01-01T09:00"}, nil))

	// Un servicio para personas con al menos dos cupos a la mañana que
	// todavía se puedan cambiar.
	var servicio string
	var cupos []perfil.Cupo
	for _, x := range sv.Servicios {
		if !paraPersonas(x) {
			continue
		}
		var b struct {
			Cupos    []perfil.Cupo `json:"cupos"`
			QueHacer string        `json:"que_hacer"`
		}
		pref := map[string]any{"servicio_id": x.ID, "franja": "manana", "limite": 10}
		p.leerOK(perfil.HBuscarTurnos, pref, &b)
		libres := cuposCancelables(x, b.Cupos)
		if len(libres) < 2 && len(b.Cupos) > 0 && x.CancelarHastaHoras > 0 {
			// Se busca desde un día que ya queda fuera del plazo de cambio:
			// todo lo que venga se puede reprogramar y cancelar.
			if t, err := time.Parse(time.DateOnly, b.Cupos[0].Inicio[:min(len(b.Cupos[0].Inicio), 10)]); err == nil {
				pref["desde"] = t.AddDate(0, 0, x.CancelarHastaHoras/24+2).Format(time.DateOnly)
				p.leerOK(perfil.HBuscarTurnos, pref, &b)
				libres = b.Cupos
			}
		}
		if len(b.Cupos) > 10 {
			p.Errorf("buscar_turnos con limite 10 devolvió %d cupos", len(b.Cupos))
		}
		for _, c := range b.Cupos {
			if c.Texto == "" || len(c.Inicio) < 16 || c.Inicio[11:13] >= "12" {
				p.Errorf("buscar_turnos (mañana): cupo fuera de franja o sin texto: %+v", c)
			}
		}
		if len(libres) >= 2 {
			servicio, cupos = x.ID, libres
			break
		}
	}
	if servicio == "" {
		p.Omitir("ningún servicio para personas tiene dos cupos libres a la mañana")
	}
	if !s.op.Escribir {
		p.Notaf("búsqueda correcta; sin escrituras no se reserva ni se reprograma")
		return
	}
	reserva := map[string]any{"servicio_id": servicio, "inicio": cupos[0].Inicio,
		"vecino": map[string]any{"nombre": nombrePrueba, "dni": "28.000.222"}}
	c := p.vistaPrevia(perfil.HReservarTurno, reserva, hizo("turno"))
	var out struct {
		Turno *perfil.Turno `json:"turno"`
	}
	p.leerOK(perfil.HReservarTurno, con(reserva, map[string]any{"token_confirmacion": c.TokenConfirmacion}), &out)
	if out.Turno == nil || out.Turno.ClaveSeguimiento == "" {
		p.Fatalf("reservar_turno no devolvió el turno con su clave")
	}
	cred := map[string]any{"codigo": out.Turno.Codigo, "clave_seguimiento": out.Turno.ClaveSeguimiento}
	var t perfil.Turno
	p.leerOK(perfil.HConsultarTurno, cred, &t)
	if t.Inicio != cupos[0].Inicio || t.Texto == "" {
		p.Errorf("consultar_turno: %+v", t)
	}
	p.errorEsperado("consultar_turno con la clave de otro", p.llamar(perfil.HConsultarTurno,
		map[string]any{"codigo": out.Turno.Codigo, "clave_seguimiento": claveInventada}, nil))

	// Reprogramar en dos pasos; la vista previa no mueve nada.
	rep := con(cred, map[string]any{"nuevo_inicio": cupos[1].Inicio})
	cr := p.vistaPrevia(perfil.HReprogramarTurno, rep, hizo("turno"))
	p.leerOK(perfil.HConsultarTurno, cred, &t)
	if t.Inicio != cupos[0].Inicio {
		p.Errorf("la vista previa de reprogramar_turno movió el turno")
	}
	var movido struct {
		Turno *perfil.Turno `json:"turno"`
	}
	p.leerOK(perfil.HReprogramarTurno, con(rep, map[string]any{"token_confirmacion": cr.TokenConfirmacion}), &movido)
	if movido.Turno == nil || movido.Turno.Inicio != cupos[1].Inicio || movido.Turno.Codigo != out.Turno.Codigo {
		p.Errorf("reprogramar_turno no dejó el turno en el horario nuevo con el mismo código: %+v", movido.Turno)
	}
	p.errorEsperado("reprogramar_turno al mismo horario",
		p.llamar(perfil.HReprogramarTurno, con(cred, map[string]any{"nuevo_inicio": cupos[1].Inicio}), nil))
	// Limpieza: se cancela.
	cc := p.vistaPrevia(perfil.HCancelarTurno, cred, hizo("turno"))
	p.leerOK(perfil.HCancelarTurno, con(cred, map[string]any{"token_confirmacion": cc.TokenConfirmacion}), nil)
	p.Notaf("turno %s reprogramado de %s a %s y cancelado", out.Turno.Codigo, cupos[0].Inicio, cupos[1].Inicio)
}

// ---- expedientes ----

func probarExpedientesAvanzados(s *suite, p *punto) {
	p.errorEsperado("responder_observacion de un expediente inexistente",
		p.llamar(perfil.HResponderObs, map[string]any{"numero": numeroInexiste, "clave_seguimiento": claveInventada, "texto": "Adjunto lo pedido"}, nil))
	p.errorEsperado("responder_observacion sin texto",
		p.llamar(perfil.HResponderObs, map[string]any{"numero": numeroInexiste, "clave_seguimiento": claveInventada}, nil))
	p.errorEsperado("responder_observacion con un adjunto que no es https",
		p.llamar(perfil.HResponderObs, map[string]any{"numero": numeroInexiste, "clave_seguimiento": claveInventada,
			"texto": "Adjunto", "adjuntos": []string{"http://ejemplo.com/a.pdf"}}, nil), "url_invalida")
	if s.expediente == "" || s.claveExpediente == "" {
		p.Notaf("validaciones correctas; sin un expediente propio no se prueba la respuesta")
		return
	}
	var e perfil.Expediente
	p.leerOK(perfil.HConsultarExpediente, map[string]any{"numero": s.expediente, "clave_seguimiento": s.claveExpediente}, &e)
	if !slices.Contains(perfil.EstadosExpediente, e.Estado) {
		p.Errorf("estado %q fuera del perfil 0.3 (%s)", e.Estado, strings.Join(perfil.EstadosExpediente, ", "))
	}
	if e.ProximoPaso == "" {
		p.Errorf("consultar_expediente no dice el próximo paso")
	}
	if e.Estado != "observado" {
		p.errorEsperado("responder_observacion sin observación pendiente",
			p.llamar(perfil.HResponderObs, map[string]any{"numero": s.expediente, "clave_seguimiento": s.claveExpediente, "texto": "Adjunto lo pedido"}, nil))
	}
	p.Notaf("expediente %s: %s", s.expediente, e.Estado)
}

// ---- mascotas ----

func probarMascotas(s *suite, p *punto) {
	var busq struct {
		Reportes []json.RawMessage `json:"reportes"`
		QueHacer string            `json:"que_hacer"`
	}
	p.leerOK(perfil.HBuscarPerdidas, map[string]any{}, &busq)
	for _, r := range busq.Reportes {
		var m map[string]any
		_ = json.Unmarshal(r, &m)
		for _, prohibido := range []string{"dni", "direccion", "clave_seguimiento"} {
			if _, ok := m[prohibido]; ok {
				p.Errorf("buscar_mascotas_perdidas muestra %s: %s", prohibido, r)
			}
		}
	}
	p.errorEsperado("reportar_mascota_perdida sin zona",
		p.llamar(perfil.HMascotaPerdida, map[string]any{"especie": "perro", "contacto": map[string]any{"telefono": "3436000000"}}, nil))
	p.errorEsperado("reportar_mascota_encontrada sin contacto",
		p.llamar(perfil.HMascotaHallada, map[string]any{"especie": "gato", "zona": "Centro"}, nil), "contacto_faltante")
	reg := map[string]any{"nombre": "Firulais " + azar(), "especie": "perro", "vecino": map[string]any{"nombre": nombrePrueba, "dni": dniPrueba}}
	p.vistaPrevia(perfil.HRegistrarMascota, reg, hizo("mascota"))
	if !s.op.Escribir {
		p.Notaf("validaciones y vista previa correctas; sin escrituras no se publica nada")
		return
	}
	// Privacidad: sin consentimiento, el contacto no se ve; con
	// consentimiento, sí.
	marca := "conformidad" + azar()
	for _, mostrar := range []bool{false, true} {
		args := map[string]any{"especie": "gato", "color": "atigrado", "senas": marca, "zona": "Centro",
			"contacto": map[string]any{"nombre": nombrePrueba, "telefono": "3436000000"}, "mostrar_contacto": mostrar}
		c := p.vistaPrevia(perfil.HMascotaHallada, args, hizo("reporte"))
		var out struct {
			Reporte *perfil.ReporteMascota `json:"reporte"`
		}
		p.leerOK(perfil.HMascotaHallada, con(args, map[string]any{"token_confirmacion": c.TokenConfirmacion}), &out)
		if out.Reporte == nil || out.Reporte.Numero == "" {
			p.Fatalf("reportar_mascota_encontrada con token no devolvió el reporte")
		}
		var b struct {
			Reportes []perfil.ReporteMascota `json:"reportes"`
		}
		p.leerOK(perfil.HBuscarPerdidas, map[string]any{"texto": marca, "tipo": "encontrada"}, &b)
		i := slices.IndexFunc(b.Reportes, func(r perfil.ReporteMascota) bool { return r.Numero == out.Reporte.Numero })
		if i < 0 {
			p.Fatalf("el reporte %s no aparece en la búsqueda pública", out.Reporte.Numero)
		}
		r := b.Reportes[i]
		if r.ComoContactar == "" {
			p.Errorf("el reporte no dice cómo contactar")
		}
		visible := strings.Contains(r.Contacto+r.ComoContactar, "3436000000")
		if visible != mostrar {
			p.Errorf("mostrar_contacto=%v pero el teléfono %s en la búsqueda pública", mostrar, map[bool]string{true: "se ve", false: "no se ve"}[visible])
		}
	}
	p.Notaf("reportes de prueba publicados; el contacto respeta el consentimiento")
}

// paraPersonas: el servicio atiende personas (los de mascotas o vehículos
// piden datos que la prueba no tiene).
func paraPersonas(x perfil.ServicioTurno) bool {
	return len(x.Para) == 0 || slices.Contains(x.Para, perfil.ParaPersona)
}

// cuposCancelables deja los cupos que empiezan después del plazo de
// cancelación, contado desde el primero (que nunca es anterior a ahora):
// así la prueba puede cancelar o reprogramar lo que reserva sin conocer el
// reloj del organismo.
func cuposCancelables(x perfil.ServicioTurno, cupos []perfil.Cupo) []perfil.Cupo {
	if len(cupos) == 0 || x.CancelarHastaHoras <= 0 {
		return cupos
	}
	primero, err := time.Parse(formatoCupo, cupos[0].Inicio[:min(len(cupos[0].Inicio), len(formatoCupo))])
	if err != nil {
		return cupos
	}
	limite := primero.Add(time.Duration(x.CancelarHastaHoras+1) * time.Hour)
	var out []perfil.Cupo
	for _, c := range cupos {
		if t, err := time.Parse(formatoCupo, c.Inicio[:min(len(c.Inicio), len(formatoCupo))]); err == nil && !t.Before(limite) {
			out = append(out, c)
		}
	}
	return out
}

const formatoCupo = "2006-01-02T15:04"
