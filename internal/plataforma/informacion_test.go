package plataforma

import (
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"openmuni/internal/perfil"
)

func TestInformacion_OficinasContactosYFarmacias(t *testing.T) {
	s := nuevaPrueba(t)
	cs := clienteMCP(t, s)

	var dh perfil.DondeSeHace
	llamarMCP(t, cs, perfil.HDondeHago, map[string]any{"consulta": "quiero sacar el carnet de conducir"}, &dh)
	if len(dh.Oficinas) == 0 || dh.Oficinas[0].ID != "transito" || dh.Oficinas[0].Horario == "" {
		t.Fatalf("donde_hago licencia: %+v", dh)
	}
	llamarMCP(t, cs, perfil.HDondeHago, map[string]any{"consulta": "vacuna antirrábica para mi perro"}, &dh)
	if len(dh.Oficinas) == 0 || dh.Oficinas[0].ID != "zoonosis" {
		t.Fatalf("donde_hago antirrábica: %+v", dh.Oficinas)
	}
	if e := errorMCP(t, llamarMCP(t, cs, perfil.HDondeHago, map[string]any{}, nil)); e.Campo != "consulta" {
		t.Fatalf("sin consulta: %+v", e)
	}

	var ca perfil.ContactoArea
	llamarMCP(t, cs, perfil.HContactoArea, map[string]any{}, &ca)
	emergencias := 0
	for _, x := range ca.Telefonos {
		if x.Emergencia {
			emergencias++
		}
	}
	if emergencias < 4 || len(ca.Areas) == 0 {
		t.Fatalf("sin área: emergencias y áreas: %+v", ca)
	}
	llamarMCP(t, cs, perfil.HContactoArea, map[string]any{"area": "zoonosis"}, &ca)
	if len(ca.Oficinas) == 0 || ca.Oficinas[0].ID != "zoonosis" || len(ca.Telefonos) == 0 {
		t.Fatalf("zoonosis: %+v", ca)
	}

	// Farmacias: una por día, rotando; sin fecha, la del turno en curso
	// (a las 6 de la mañana todavía sigue la de ayer, que termina a las 8).
	var fa struct {
		Fecha     string                 `json:"fecha"`
		Farmacias []perfil.FarmaciaTurno `json:"farmacias"`
	}
	llamarMCP(t, cs, perfil.HFarmacias, map[string]any{"fecha": "2026-12-14"}, &fa)
	if len(fa.Farmacias) != 1 || fa.Farmacias[0].Nombre != "Farmacia del Centro (ejemplo)" || fa.Farmacias[0].Horario == "" {
		t.Fatalf("farmacia del 14: %+v", fa)
	}
	llamarMCP(t, cs, perfil.HFarmacias, map[string]any{}, &fa)
	if len(fa.Farmacias) != 1 || fa.Farmacias[0].Fecha != "2026-12-13" {
		t.Fatalf("farmacia de turno a las 6: %+v", fa)
	}
	llamarMCP(t, cs, perfil.HFarmacias, map[string]any{"fecha": "2027-03-01"}, &fa)
	if len(fa.Farmacias) != 0 {
		t.Fatalf("sin datos para esa fecha no se inventa nada: %+v", fa)
	}

	// Avisos vigentes, filtrados por zona.
	var av struct {
		Avisos []perfil.Aviso `json:"avisos"`
	}
	llamarMCP(t, cs, perfil.HAvisos, map[string]any{}, &av)
	if len(av.Avisos) != 3 {
		t.Fatalf("avisos de la semilla: %+v", av.Avisos)
	}
	llamarMCP(t, cs, perfil.HAvisos, map[string]any{"zona": "Puiggari", "tipo": "evento"}, &av)
	if len(av.Avisos) != 1 || av.Avisos[0].ID != "aviso-castracion-puiggari" {
		t.Fatalf("avisos de Puiggari: %+v", av.Avisos)
	}
}

func TestInformacion_RecoleccionConFeriado(t *testing.T) {
	s := nuevaPrueba(t)
	// Martes 22 de diciembre: la semana tiene el asueto del 24 y Navidad.
	s.FijarReloj(func() time.Time { return time.Date(2026, 12, 22, 9, 0, 0, 0, time.UTC) })
	cs := clienteMCP(t, s)
	pasa := func(r perfil.Recoleccion, fecha, tipo string) *perfil.PasadaRecoleccion {
		for i := range r.Proximas {
			if r.Proximas[i].Fecha == fecha && strings.HasPrefix(r.Proximas[i].Tipo, tipo) {
				return &r.Proximas[i]
			}
		}
		return nil
	}

	// Centro (por dirección): los húmedos del viernes 25 se corren al sábado.
	var c perfil.Recoleccion
	llamarMCP(t, cs, perfil.HRecoleccion, map[string]any{"direccion": "calle principal 350"}, &c)
	if c.Zona != "Centro" || c.Calendario != "/ical/recoleccion?zona=centro" {
		t.Fatalf("zona por dirección: %+v", c)
	}
	if pasa(c, "2026-12-25", "húmedos") != nil {
		t.Fatal("el 25 no pasa en el Centro")
	}
	if p := pasa(c, "2026-12-26", "húmedos"); p == nil || !strings.Contains(p.Nota, "feriado") {
		t.Fatalf("el 25 se corre al 26: %+v", c.Proximas)
	}

	// Zona Norte (por barrio, sin acentos): el jueves 24 no pasa y lo avisa.
	var n perfil.Recoleccion
	llamarMCP(t, cs, perfil.HRecoleccion, map[string]any{"barrio": "villa aurora"}, &n)
	if n.Zona != "Zona Norte" || pasa(n, "2026-12-24", "húmedos") != nil {
		t.Fatalf("Norte el 24: %+v", n.Proximas)
	}
	aviso := false
	for _, a := range n.Avisos {
		if a.Tipo == "recoleccion" && a.Desde == "2026-12-24" && strings.Contains(a.Titulo, "no pasa") {
			aviso = true
		}
	}
	if !aviso || pasa(n, "2026-12-26", "húmedos") == nil {
		t.Fatalf("aviso de suspensión y la pasada del sábado: %+v", n)
	}

	// Zona Sur: los húmedos pasan igual el 25, con nota.
	var su perfil.Recoleccion
	llamarMCP(t, cs, perfil.HRecoleccion, map[string]any{"direccion": "Avenida de Acceso 900"}, &su)
	if p := pasa(su, "2026-12-25", "húmedos"); su.Zona != "Zona Sur" || p == nil || !strings.Contains(p.Nota, "pasa igual") {
		t.Fatalf("Sur el 25: %+v", su)
	}
	// Avenida de Acceso 300 es de la Zona Norte: la altura decide.
	llamarMCP(t, cs, perfil.HRecoleccion, map[string]any{"direccion": "Avenida de Acceso 300"}, &su)
	if su.Zona != "Zona Norte" {
		t.Fatalf("altura 300: %s", su.Zona)
	}
	// Un barrio desconocido: dice cuáles hay.
	if e := errorMCP(t, llamarMCP(t, cs, perfil.HRecoleccion, map[string]any{"barrio": "Barrio Inventado"}, nil)); e.Codigo != "zona_no_encontrada" ||
		!strings.Contains(e.QueHacer, "Puiggari") {
		t.Fatalf("barrio desconocido: %+v", e)
	}
}

func TestInformacion_ICalYAPI(t *testing.T) {
	s := nuevaPrueba(t)
	c := nuevoClienteHTTP(t, API(s, "clave-de-gestion-de-prueba"))

	res, err := http.Get(c.srv.URL + "/ical/recoleccion?barrio=Puiggari")
	if err != nil {
		t.Fatal(err)
	}
	cuerpo, _ := io.ReadAll(res.Body)
	res.Body.Close()
	cal := string(cuerpo)
	if res.StatusCode != 200 || !strings.HasPrefix(res.Header.Get("Content-Type"), "text/calendar") {
		t.Fatalf("iCal: %d %s", res.StatusCode, res.Header.Get("Content-Type"))
	}
	// RFC 5545: CRLF en todas las líneas, ninguna de más de 75 octetos,
	// VCALENDAR con VERSION y PRODID, eventos balanceados con UID único y
	// horas en UTC.
	if !strings.HasPrefix(cal, "BEGIN:VCALENDAR\r\n") || !strings.HasSuffix(cal, "END:VCALENDAR\r\n") {
		t.Fatalf("envoltorio: %q", cal[:min(len(cal), 80)])
	}
	if strings.Count(cal, "\n") != strings.Count(cal, "\r\n") {
		t.Fatal("hay saltos de línea sin CR")
	}
	lineas := strings.Split(strings.TrimSuffix(cal, "\r\n"), "\r\n")
	uids := map[string]bool{}
	eventos := 0
	for _, l := range lineas {
		if len(l) > 75 {
			t.Fatalf("línea de %d octetos sin plegar: %q", len(l), l)
		}
		switch {
		case l == "BEGIN:VEVENT":
			eventos++
		case strings.HasPrefix(l, "UID:"):
			if uids[l] {
				t.Fatalf("UID repetido: %s", l)
			}
			uids[l] = true
		case strings.HasPrefix(l, "DTSTART:"), strings.HasPrefix(l, "DTEND:"), strings.HasPrefix(l, "DTSTAMP:"):
			if v := l[strings.Index(l, ":")+1:]; len(v) != 16 || !strings.HasSuffix(v, "Z") {
				t.Fatalf("fecha no UTC: %s", l)
			}
		}
	}
	for _, obligatoria := range []string{"VERSION:2.0", "PRODID:"} {
		if !strings.Contains(cal, obligatoria) {
			t.Fatalf("falta %s", obligatoria)
		}
	}
	// Puiggari: martes, jueves y viernes durante 8 semanas, menos el
	// viernes 25 (no_pasa) y con el jueves 24 corrido al 25.
	if eventos < 20 || eventos != strings.Count(cal, "END:VEVENT") || len(uids) != eventos {
		t.Fatalf("eventos: %d, uids: %d", eventos, len(uids))
	}
	for ruta, quiere := range map[string]int{"/ical/recoleccion": 400, "/ical/recoleccion?barrio=Inventado": 404, "/ical/recoleccion?zona=centro": 200} {
		r, err := http.Get(c.srv.URL + ruta)
		if err != nil {
			t.Fatal(err)
		}
		r.Body.Close()
		if r.StatusCode != quiere {
			t.Errorf("%s: %d, se esperaba %d", ruta, r.StatusCode, quiere)
		}
	}

	// API pública de información.
	var farm []perfil.FarmaciaTurno
	if r := c.pedir("GET", "/api/v1/farmacias?fecha=2026-12-20", "", nil, &farm); r.StatusCode != 200 || len(farm) != 1 {
		t.Fatalf("farmacias: %d %+v", r.StatusCode, farm)
	}
	var rec perfil.Recoleccion
	if r := c.pedir("GET", "/api/v1/recoleccion?barrio=Centro", "", nil, &rec); r.StatusCode != 200 || rec.Zona != "Centro" {
		t.Fatalf("recolección: %d %+v", r.StatusCode, rec)
	}
	var perdidas []perfil.ReporteMascota
	if r := c.pedir("GET", "/api/v1/mascotas/perdidas?especie=gato", "", nil, &perdidas); r.StatusCode != 200 || len(perdidas) != 1 {
		t.Fatalf("mascotas: %d %+v", r.StatusCode, perdidas)
	}
	if r := c.pedir("GET", "/api/v1/mascotas/perdidas?especie=loro", "", nil, nil); r.StatusCode != 400 {
		t.Fatalf("especie inválida: %d", r.StatusCode)
	}

	// ABM de avisos en gestión: sin clave, no; con clave, alta, cambio y baja.
	gestion := map[string]string{"X-Api-Key": "clave-de-gestion-de-prueba"}
	if r := c.pedir("POST", "/api/gestion/avisos", `{"tipo":"corte","titulo":"Corte de agua"}`, nil, nil); r.StatusCode != 401 {
		t.Fatalf("sin clave: %d", r.StatusCode)
	}
	var nuevo perfil.Aviso
	if r := c.pedir("POST", "/api/gestion/avisos", `{"tipo":"corte","titulo":"Corte de agua en Puiggari","zona":"Puiggari",
		"desde":"2026-12-14","hasta":"2026-12-15"}`, gestion, &nuevo); r.StatusCode != 201 || nuevo.ID == "" || nuevo.Desde != "2026-12-14T00:00" {
		t.Fatalf("alta: %d %+v", r.StatusCode, nuevo)
	}
	if r := c.pedir("POST", "/api/gestion/avisos", `{"tipo":"rumor","titulo":"x"}`, gestion, nil); r.StatusCode != 400 {
		t.Fatalf("tipo inválido: %d", r.StatusCode)
	}
	var vigentes []perfil.Aviso
	c.pedir("GET", "/api/v1/avisos?zona=Puiggari&tipo=corte", "", nil, &vigentes)
	if len(vigentes) != 1 || vigentes[0].ID != nuevo.ID {
		t.Fatalf("el aviso nuevo se publica: %+v", vigentes)
	}
	var cambiado perfil.Aviso
	if r := c.pedir("PUT", "/api/gestion/avisos/"+nuevo.ID, `{"tipo":"corte","titulo":"Corte de agua en Puiggari (reprogramado)",
		"zona":"Puiggari","desde":"2026-12-14","hasta":"2026-12-16"}`, gestion, &cambiado); r.StatusCode != 200 || cambiado.ID != nuevo.ID {
		t.Fatalf("cambio: %d %+v", r.StatusCode, cambiado)
	}
	if r := c.pedir("DELETE", "/api/gestion/avisos/"+nuevo.ID, "", gestion, nil); r.StatusCode != 200 {
		t.Fatalf("baja: %d", r.StatusCode)
	}
	c.pedir("GET", "/api/v1/avisos?zona=Puiggari&tipo=corte", "", nil, &vigentes)
	if len(vigentes) != 0 {
		t.Fatalf("el aviso borrado no se publica: %+v", vigentes)
	}
	// Reclamo por la web: canal web.
	var r perfil.Reclamo
	c.pedir("POST", "/api/v1/reclamos", `{"categoria":"bache","descripcion":"Pozo","direccion":"Mitre 1","vecino":{"nombre":"Ana","dni":"30123456"}}`, nil, &r)
	if r.Canal != CanalWeb {
		t.Fatalf("canal del reclamo web: %+v", r.ReclamoExtendido)
	}
}
