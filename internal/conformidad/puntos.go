package conformidad

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"openmuni/internal/perfil"
)

// definicion de un punto del contrato. requiere es el grupo de herramientas
// que tiene que publicar el organismo para que el punto aplique.
type definicion struct {
	nombre, descripcion, requiere string
	correr                        func(*suite, *punto)
}

// Los puntos corren en este orden; algunos dejan datos para los siguientes.
var puntos = []definicion{
	{"herramientas", "las herramientas publicadas forman grupos completos, con anotaciones y confirmación en dos pasos", "", probarHerramientas},
	{"info_municipio", "info_municipio trae id, nombre, funciones coherentes con las herramientas y el descriptor del perfil", "", probarInfo},
	{"errores", "los errores vienen como {error, codigo, campo, que_hacer}", "", probarErrores},
	{"tramites", "buscar_tramites y ver_tramite", "tramites", probarTramites},
	{"iniciar_tramite", "iniciar_tramite en dos pasos, con token y DNI con puntos", "iniciar_tramites", probarIniciar},
	{"expedientes", "consultar_expediente pide el DNI del titular (con o sin puntos) o la clave de seguimiento", "expedientes", probarExpedientes},
	{"reclamos_vista_previa", "crear_reclamo valida todo en la vista previa (categoría incluida) y devuelve token_confirmacion", "reclamos", probarReclamoVistaPrevia},
	{"reclamos_escritura", "crear_reclamo con token, idempotencia, clave_seguimiento y vista pública sin dirección", "reclamos", probarReclamoEscritura},
	{"turnos", "turnos en dos pasos; solo el titular cancela", "turnos", probarTurnos},
	{"rentas", "consultar_deuda sin titular solo da la vista pública; boleta y plan piden DNI o CUIT", "rentas", probarRentas},
	{"libre_deuda", "verificar_certificado es público y sin datos personales; emitir pide titular", "libre_deuda", probarLibreDeuda},
	{"faltas", "consultar_multas sin titular solo da la vista pública; boleta y descargo validan al titular", "faltas", probarFaltas},
	{"habilitaciones", "rubros, verificación pública sin datos del titular e iniciar_habilitacion en dos pasos", "habilitaciones", probarHabilitaciones},
}

func init() { puntos = append(puntos, puntosServicios...) }

// grupos de herramientas del perfil, en el orden de perfil.Capacidades.Lista.
var grupos = []struct {
	nombre       string
	herramientas []string
}{
	{"tramites", []string{perfil.HBuscarTramites, perfil.HVerTramite}},
	{"iniciar_tramites", []string{perfil.HIniciarTramite}},
	{"expedientes", []string{perfil.HConsultarExpediente}},
	{"reclamos", []string{perfil.HCategorias, perfil.HCrearReclamo, perfil.HConsultarReclamo}},
	{"turnos", []string{perfil.HServicios, perfil.HTurnosDisponibles, perfil.HReservarTurno, perfil.HCancelarTurno}},
	// Módulos opcionales (capacidades versionadas del descriptor).
	{"rentas", []string{perfil.HConsultarDeuda, perfil.HGenerarBoleta, perfil.HSimularPlan}},
	{"libre_deuda", []string{perfil.HEmitirLibreDeuda, perfil.HVerificarCertificado}},
	{"faltas", []string{perfil.HConsultarMultas, perfil.HGenerarBoletaMult, perfil.HPresentarDescargo}},
	{"habilitaciones", []string{perfil.HRequisitosHabilitacion, perfil.HConsultarHabilitacion, perfil.HVerificarComercio, perfil.HIniciarHabilitacion}},
}

var escrituras = []string{perfil.HIniciarTramite, perfil.HCrearReclamo, perfil.HReservarTurno, perfil.HCancelarTurno,
	perfil.HGenerarBoleta, perfil.HEmitirLibreDeuda, perfil.HGenerarBoletaMult, perfil.HPresentarDescargo, perfil.HIniciarHabilitacion}

// ---- herramientas ----

func probarHerramientas(s *suite, p *punto) {
	res, err := s.cs.ListTools(p.ctx, nil)
	if err != nil {
		p.Fatalf("tools/list: %v", err)
	}
	publicadas := map[string]bool{}
	for _, h := range res.Tools {
		publicadas[h.Name] = true
		if h.Annotations == nil {
			p.Errorf("%s no tiene anotaciones", h.Name)
			continue
		}
		esEscritura := slices.Contains(escrituras, h.Name) || slices.Contains(escriturasServicios, h.Name)
		if h.Annotations.ReadOnlyHint == esEscritura {
			p.Errorf("%s: readOnlyHint=%v, pero %s", h.Name, h.Annotations.ReadOnlyHint,
				map[bool]string{true: "cambia datos", false: "solo lee"}[esEscritura])
		}
		if esEscritura {
			props := propiedades(h.InputSchema)
			for _, campo := range []string{"token_confirmacion", "clave_idempotencia"} {
				if !props[campo] {
					p.Errorf("%s no acepta %s", h.Name, campo)
				}
			}
		}
	}
	if !publicadas[perfil.HInfo] {
		p.Errorf("falta %s, que es obligatoria", perfil.HInfo)
	}
	for _, g := range grupos {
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
			p.Errorf("grupo %s incompleto: publica %s pero falta %s", g.nombre, strings.Join(tiene, ", "), strings.Join(falta, ", "))
		}
	}
	gruposServiciosPublicados(s, p, publicadas)
	p.Notaf("grupos: %s", strings.Join(append(listaCaps(s.caps), listaCapsServicios(s.caps)...), ", "))
}

func propiedades(esquema any) map[string]bool {
	b, _ := json.Marshal(esquema)
	var e struct {
		Properties map[string]json.RawMessage `json:"properties"`
	}
	_ = json.Unmarshal(b, &e)
	out := map[string]bool{}
	for k := range e.Properties {
		out[k] = true
	}
	return out
}

// listaCapsServicios son los módulos de servicios al vecino publicados: van
// en el descriptor (probarDescriptorServicios), no en info_municipio.funciones.
func listaCapsServicios(caps map[string]bool) []string {
	var l []string
	for _, g := range gruposServicios {
		if caps[g.nombre] {
			l = append(l, g.nombre)
		}
	}
	return l
}

// listaCaps son los grupos que info_municipio.funciones tiene que listar.
func listaCaps(caps map[string]bool) []string {
	var l []string
	for _, g := range grupos {
		if caps[g.nombre] {
			l = append(l, g.nombre)
		}
	}
	return l
}

// ---- info_municipio ----

func probarInfo(s *suite, p *punto) {
	var info perfil.Municipio
	p.leerOK(perfil.HInfo, nil, &info)
	s.info = info
	if info.ID == "" || info.Nombre == "" {
		p.Errorf("faltan id o nombre: %+v", info)
	}
	if want := listaCaps(s.caps); !slices.Equal(info.Funciones, want) && !(len(info.Funciones) == 0 && len(want) == 0) {
		p.Errorf("funciones %v no coincide con las herramientas publicadas (%v)", info.Funciones, want)
	}
	d := info.Descriptor
	if d == nil {
		p.Fatalf("falta el descriptor del perfil (nombre, versión y versión por capacidad)")
	}
	if d.Nombre == "" || d.Version == "" {
		p.Errorf("descriptor sin nombre o versión: %+v", *d)
	}
	for _, f := range info.Funciones {
		if d.Capacidades[f] == "" {
			p.Errorf("el descriptor no dice qué versión habla de %s", f)
		}
	}
	if info.Telefono == "" && info.Sitio == "" && info.Direccion == "" {
		p.Errorf("sin ningún dato de contacto (teléfono, sitio o dirección) para derivar al vecino")
	}
	p.Notaf("%s, perfil %s %s", info.Nombre, d.Nombre, d.Version)
}

// version11 dice si el organismo declara la versión 1.1 de una capacidad
// (clave de seguimiento y vista del titular).
func (s *suite) version11(capacidad string) bool {
	return s.info.Descriptor != nil && s.info.Descriptor.Capacidades[capacidad] == "1.1"
}

// ---- errores ----

func probarErrores(s *suite, p *punto) {
	casos := []struct {
		grupo, herramienta, campo string
	}{
		{"tramites", perfil.HVerTramite, "id"},
		{"expedientes", perfil.HConsultarExpediente, "numero"},
		{"reclamos", perfil.HConsultarReclamo, "numero"},
		{"turnos", perfil.HTurnosDisponibles, "servicio_id"},
	}
	n := 0
	for _, c := range casos {
		if !s.caps[c.grupo] {
			continue
		}
		n++
		e := p.errorEsperado(c.herramienta+" sin datos", p.llamar(c.herramienta, map[string]any{}, nil))
		if e.Campo != c.campo {
			p.Errorf("%s sin datos: campo %q, se esperaba %q", c.herramienta, e.Campo, c.campo)
		}
	}
	if n == 0 {
		p.Omitir("el organismo no publica herramientas con datos obligatorios")
	}
}

// ---- trámites ----

type listaTramites struct {
	Tramites    []perfil.TramiteResumen `json:"tramites"`
	Sugerencias *perfil.Sugerencias     `json:"sugerencias"`
}

func probarTramites(s *suite, p *punto) {
	var l listaTramites
	p.leerOK(perfil.HBuscarTramites, map[string]any{"texto": ""}, &l)
	if len(l.Tramites) == 0 {
		p.Fatalf("buscar_tramites con texto vacío tiene que listar el catálogo y vino vacío")
	}
	for _, x := range l.Tramites {
		if x.ID == "" || x.Nombre == "" {
			p.Errorf("trámite sin id o nombre: %+v", x)
		}
	}
	var ficha perfil.Tramite
	p.leerOK(perfil.HVerTramite, map[string]any{"id": l.Tramites[0].ID}, &ficha)
	if ficha.ID != l.Tramites[0].ID || ficha.Nombre == "" {
		p.Errorf("ver_tramite %s devolvió otra ficha: %+v", l.Tramites[0].ID, ficha)
	}
	var sinNil struct {
		Requisitos json.RawMessage `json:"requisitos"`
	}
	p.leerOK(perfil.HVerTramite, map[string]any{"id": l.Tramites[0].ID}, &sinNil)
	if string(sinNil.Requisitos) == "null" || len(sinNil.Requisitos) == 0 {
		p.Errorf("ver_tramite: requisitos tiene que ser una lista (vacía si no hay), no null")
	}
	p.errorEsperado("ver_tramite de un id inexistente", p.llamar(perfil.HVerTramite, map[string]any{"id": idInexistente}, nil))
	var vacia listaTramites
	p.leerOK(perfil.HBuscarTramites, map[string]any{"texto": textoImposible}, &vacia)
	if len(vacia.Tramites) != 0 {
		p.Errorf("una búsqueda imposible devolvió %d trámites", len(vacia.Tramites))
	}
	if vacia.Sugerencias == nil || vacia.Sugerencias.QueHacer == "" {
		p.Errorf("una búsqueda sin resultados tiene que traer sugerencias con que_hacer")
	}
	p.Notaf("%d trámites en el catálogo", len(l.Tramites))
}

// ---- iniciar_tramite ----

func probarIniciar(s *suite, p *punto) {
	var l listaTramites
	p.leerOK(perfil.HBuscarTramites, map[string]any{"texto": ""}, &l)
	var ficha perfil.Tramite
	for _, x := range l.Tramites {
		if !x.Online {
			continue
		}
		p.leerOK(perfil.HVerTramite, map[string]any{"id": x.ID}, &ficha)
		if ficha.Online {
			break
		}
	}
	if !ficha.Online {
		p.Omitir("el catálogo no tiene trámites online")
	}
	datos := map[string]any{}
	for _, c := range ficha.Campos {
		if c.Obligatorio {
			datos[c.Nombre] = valorDePrueba(c)
		}
	}
	args := map[string]any{"tramite_id": ficha.ID, "datos": datos,
		"vecino": map[string]any{"nombre": nombrePrueba, "dni": dniPrueba}}
	c := p.vistaPrevia(perfil.HIniciarTramite, args, hizo("expediente"))
	sinDNICompleto(p, perfil.HIniciarTramite, c.Resumen)
	p.errorEsperado("iniciar_tramite sin el campo obligatorio del vecino", p.llamar(perfil.HIniciarTramite,
		map[string]any{"tramite_id": ficha.ID, "datos": datos}, nil))
	if !s.op.Escribir {
		p.Notaf("vista previa de «%s» correcta; no se inició (sin escrituras)", ficha.Nombre)
		return
	}
	// Se confirma con el DNI sin puntos: el token está atado a los datos
	// normalizados, así que tiene que coincidir.
	var out struct {
		Expediente *perfil.Expediente `json:"expediente"`
	}
	args["vecino"] = map[string]any{"nombre": nombrePrueba, "dni": dniPruebaPlano}
	p.leerOK(perfil.HIniciarTramite, con(args, map[string]any{"token_confirmacion": c.TokenConfirmacion}), &out)
	if out.Expediente == nil || out.Expediente.Numero == "" {
		p.Fatalf("iniciar_tramite con token no devolvió el expediente")
	}
	if s.version11("iniciar_tramites") && s.version11("expedientes") && out.Expediente.ClaveSeguimiento == "" {
		p.Errorf("el organismo declara expedientes 1.1 pero iniciar_tramite no devolvió clave_seguimiento")
	}
	s.expediente, s.dniExpediente, s.claveExpediente = out.Expediente.Numero, dniPruebaPlano, out.Expediente.ClaveSeguimiento
	p.Notaf("expediente %s iniciado", out.Expediente.Numero)
}

// valorDePrueba arma un dato válido según el tipo del campo del formulario.
func valorDePrueba(c perfil.Campo) string {
	t := strings.ToLower(c.Tipo)
	if t == "" {
		switch strings.ToLower(c.Nombre) {
		case "cuit", "cuil", "cuit_cuil":
			t = "cuit"
		case "dni", "email", "telefono", "patente":
			t = strings.ToLower(c.Nombre)
		case "correo":
			t = "email"
		case "dominio":
			t = "patente"
		}
	}
	switch t {
	case "dni":
		return dniPrueba
	case "cuit":
		return "20-27000111-5"
	case "email":
		return "conformidad@example.org"
	case "telefono":
		return "343 412-3456"
	case "patente":
		return "AB 123 CD"
	}
	return "Dato de prueba de conformidad"
}

// ---- expedientes ----

func probarExpedientes(s *suite, p *punto) {
	numero, dni := s.expediente, s.dniExpediente
	if numero == "" {
		numero, dni = s.op.Expediente, s.op.DNIExpediente
	}
	p.errorEsperado("consultar_expediente sin DNI ni clave", p.llamar(perfil.HConsultarExpediente,
		map[string]any{"numero": numeroOtro(numero)}, nil), "credencial_faltante", "dni_faltante")
	p.errorEsperado("consultar_expediente inexistente", p.llamar(perfil.HConsultarExpediente,
		map[string]any{"numero": numeroInexiste, "dni": dniPruebaPlano}, nil))
	if numero == "" {
		p.Notaf("sin un expediente conocido solo se probaron los casos de error (usá -expediente y -dni, o -escribir)")
		return
	}
	for _, d := range []string{dni, conPuntos(dni), " " + dni + " "} {
		var e perfil.Expediente
		p.leerOK(perfil.HConsultarExpediente, map[string]any{"numero": numero, "dni": d}, &e)
		if e.Numero == "" || e.Estado == "" {
			p.Errorf("expediente con DNI %q sin número o estado: %+v", d, e)
		}
	}
	if s.claveExpediente != "" {
		var e perfil.Expediente
		p.leerOK(perfil.HConsultarExpediente, map[string]any{"numero": numero, "clave_seguimiento": s.claveExpediente}, &e)
	}
	// Un solo intento con otro DNI: no tiene que mostrar nada (y no gasta el
	// límite de intentos fallidos).
	p.errorEsperado("consultar_expediente con el DNI de otra persona", p.llamar(perfil.HConsultarExpediente,
		map[string]any{"numero": numero, "dni": dniAjeno}, nil))
}

func numeroOtro(n string) string {
	if n == "" {
		return numeroInexiste
	}
	return n
}

func conPuntos(dni string) string {
	if len(dni) != 8 {
		return dni
	}
	return dni[:2] + "." + dni[2:5] + "." + dni[5:]
}

// ---- reclamos ----

// argsReclamo arma un reclamo de prueba único para esta corrida.
func (s *suite) argsReclamo(p *punto) map[string]any {
	var cats struct {
		Categorias []perfil.Categoria `json:"categorias"`
	}
	p.leerOK(perfil.HCategorias, nil, &cats)
	if len(cats.Categorias) == 0 {
		p.Fatalf("listar_categorias_reclamo vino vacío")
	}
	return map[string]any{"categoria": cats.Categorias[0].ID,
		"descripcion": "Prueba de conformidad del perfil " + azar() + ", no atender.",
		"direccion":   "Calle de Prueba 123",
		"vecino":      map[string]any{"nombre": nombrePrueba, "dni": dniPrueba}}
}

func probarReclamoVistaPrevia(s *suite, p *punto) {
	args := s.argsReclamo(p)
	c := p.vistaPrevia(perfil.HCrearReclamo, args, hizo("reclamo"))
	sinDNICompleto(p, perfil.HCrearReclamo, c.Resumen)

	// La categoría se valida en la vista previa, no recién al confirmar.
	e := p.errorEsperado("crear_reclamo (vista previa) con una categoría inexistente",
		p.llamar(perfil.HCrearReclamo, con(args, map[string]any{"categoria": "categoria-que-no-existe"}), nil), "categoria_inexistente")
	if e.Campo != "" && e.Campo != "categoria" {
		p.Errorf("categoría inexistente: campo %q, se esperaba categoria", e.Campo)
	}
	p.errorEsperado("crear_reclamo (vista previa) sin dirección",
		p.llamar(perfil.HCrearReclamo, con(args, map[string]any{"direccion": ""}), nil))

	// confirmado=true ya no alcanza: tiene que volver a pedir confirmación.
	c2 := p.vistaPrevia(perfil.HCrearReclamo, con(args, map[string]any{"confirmado": true}), hizo("reclamo"))
	if c2.TokenConfirmacion == c.TokenConfirmacion {
		p.Errorf("cada vista previa tiene que dar un token nuevo")
	}
	// Un token inventado no ejecuta nada.
	p.errorEsperado("crear_reclamo con un token inventado",
		p.llamar(perfil.HCrearReclamo, con(args, map[string]any{"token_confirmacion": "token-inventado"}), nil))
	// Un token de otros datos tampoco (y no se consume).
	p.errorEsperado("crear_reclamo con el token de otro resumen",
		p.llamar(perfil.HCrearReclamo, con(args, map[string]any{"token_confirmacion": c.TokenConfirmacion,
			"descripcion": "Otra descripción distinta " + azar()}), nil), "confirmacion_no_coincide")
	p.errorEsperado("consultar_reclamo de un número inexistente",
		p.llamar(perfil.HConsultarReclamo, map[string]any{"numero": numeroInexiste}, nil))
}

func probarReclamoEscritura(s *suite, p *punto) {
	if !s.op.Escribir {
		p.Omitir("sin escrituras (se crea un reclamo de prueba solo con -escribir)")
	}
	args := s.argsReclamo(p)
	c := p.vistaPrevia(perfil.HCrearReclamo, args, hizo("reclamo"))

	// Confirmación con el DNI sin puntos: el token está atado a los datos
	// normalizados, así que el DNI con puntos de la vista previa tiene que
	// haberse normalizado.
	clave := "conformidad-" + azar()
	conf := con(args, map[string]any{"token_confirmacion": c.TokenConfirmacion, "clave_idempotencia": clave,
		"vecino": map[string]any{"nombre": nombrePrueba, "dni": dniPruebaPlano}})
	var out struct {
		Resumen string          `json:"resumen"`
		Reclamo *perfil.Reclamo `json:"reclamo"`
	}
	p.leerOK(perfil.HCrearReclamo, conf, &out)
	if out.Reclamo == nil || out.Reclamo.Numero == "" {
		p.Fatalf("crear_reclamo con token no devolvió el número: %+v", out)
	}
	r := *out.Reclamo
	if !slices.Contains(estadosReclamo, r.Estado) {
		p.Errorf("estado %q fuera del perfil (%s)", r.Estado, strings.Join(estadosReclamo, ", "))
	}
	if s.version11("reclamos") && r.ClaveSeguimiento == "" {
		p.Errorf("el organismo declara reclamos 1.1 pero no devolvió clave_seguimiento al crear")
	}

	// Reintento idéntico con la misma clave_idempotencia: mismo reclamo.
	var otra struct {
		Reclamo *perfil.Reclamo `json:"reclamo"`
	}
	p.leerOK(perfil.HCrearReclamo, conf, &otra)
	if otra.Reclamo == nil || otra.Reclamo.Numero != r.Numero {
		p.Errorf("el reintento con la misma clave_idempotencia no devolvió el mismo reclamo (%s)", r.Numero)
	}
	// El token es de un solo uso.
	p.errorEsperado("crear_reclamo reusando el token sin clave_idempotencia",
		p.llamar(perfil.HCrearReclamo, con(conf, map[string]any{"clave_idempotencia": ""}), nil), "confirmacion_usada")

	// Con solo el número: vista pública, sin dirección ni descripción.
	var pub perfil.Reclamo
	p.leerOK(perfil.HConsultarReclamo, map[string]any{"numero": r.Numero}, &pub)
	if pub.Numero != r.Numero || !slices.Contains(estadosReclamo, pub.Estado) {
		p.Errorf("consultar_reclamo %s: %+v", r.Numero, pub)
	}
	if pub.Direccion != "" || pub.Descripcion != "" {
		p.Errorf("consultar_reclamo con solo el número muestra la dirección o la descripción (tiene que ser la vista pública)")
	}

	// Con la clave de seguimiento (o el DNI del titular), el detalle.
	if r.ClaveSeguimiento != "" {
		var det perfil.Reclamo
		p.leerOK(perfil.HConsultarReclamo, map[string]any{"numero": r.Numero, "clave_seguimiento": r.ClaveSeguimiento}, &det)
		if det.Direccion == "" {
			p.Errorf("con la clave de seguimiento tendría que verse el detalle (dirección)")
		}
		var porDNI perfil.Reclamo
		p.leerOK(perfil.HConsultarReclamo, map[string]any{"numero": r.Numero, "dni": dniPrueba}, &porDNI)
		if porDNI.Direccion == "" {
			p.Errorf("con el DNI del titular (con puntos) tendría que verse el detalle")
		}
		p.errorEsperado("consultar_reclamo con una clave de seguimiento equivocada",
			p.llamar(perfil.HConsultarReclamo, map[string]any{"numero": r.Numero, "clave_seguimiento": claveInventada}, nil))
	}
	s.reclamo, s.claveReclamo = r.Numero, r.ClaveSeguimiento
	p.Notaf("reclamo %s creado", r.Numero)
}

// ---- turnos ----

func probarTurnos(s *suite, p *punto) {
	var sv struct {
		Servicios []perfil.ServicioTurno `json:"servicios"`
	}
	p.leerOK(perfil.HServicios, nil, &sv)
	if len(sv.Servicios) == 0 {
		p.Fatalf("listar_servicios_turnos vino vacío")
	}
	var servicio string
	var cupo perfil.Cupo
	for _, x := range sv.Servicios {
		if !paraPersonas(x) {
			continue
		}
		var cu struct {
			Cupos []perfil.Cupo `json:"cupos"`
		}
		p.leerOK(perfil.HTurnosDisponibles, map[string]any{"servicio_id": x.ID}, &cu)
		if l := cuposCancelables(x, cu.Cupos); len(l) > 0 {
			servicio, cupo = x.ID, l[0]
			break
		}
	}
	if servicio == "" {
		p.Omitir("ningún servicio tiene cupos libres en los próximos días")
	}
	if cupo.Texto == "" {
		p.Errorf("el cupo no trae la fecha en palabras (texto)")
	}
	p.errorEsperado("turnos_disponibles de un servicio inexistente",
		p.llamar(perfil.HTurnosDisponibles, map[string]any{"servicio_id": idInexistente}, nil))
	args := map[string]any{"servicio_id": servicio, "inicio": cupo.Inicio,
		"vecino": map[string]any{"nombre": nombrePrueba, "dni": dniPrueba}}
	c := p.vistaPrevia(perfil.HReservarTurno, args, hizo("turno"))
	sinDNICompleto(p, perfil.HReservarTurno, c.Resumen)
	p.errorEsperado("reservar_turno con un token inventado",
		p.llamar(perfil.HReservarTurno, con(args, map[string]any{"token_confirmacion": "token-inventado"}), nil))
	if !s.op.Escribir {
		p.Notaf("vista previa del turno correcta; no se reservó (sin escrituras)")
		return
	}

	args["vecino"] = map[string]any{"nombre": nombrePrueba, "dni": dniPruebaPlano}
	var out struct {
		Turno *perfil.Turno `json:"turno"`
	}
	p.leerOK(perfil.HReservarTurno, con(args, map[string]any{"token_confirmacion": c.TokenConfirmacion}), &out)
	if out.Turno == nil || out.Turno.Codigo == "" {
		p.Fatalf("reservar_turno con token no devolvió el turno")
	}
	t := *out.Turno
	if s.version11("turnos") && t.ClaveSeguimiento == "" {
		p.Errorf("el organismo declara turnos 1.1 pero no devolvió clave_seguimiento al reservar")
	}

	// Otra persona no puede cancelarlo: falla en la vista previa o al confirmar.
	cancelarDebeFallar(p, "cancelar_turno con el DNI de otra persona", map[string]any{"codigo": t.Codigo, "dni": dniAjeno})

	// El titular sí, en dos pasos.
	titular := map[string]any{"codigo": t.Codigo, "dni": dniPrueba}
	if t.ClaveSeguimiento != "" {
		titular = map[string]any{"codigo": t.Codigo, "clave_seguimiento": t.ClaveSeguimiento}
	}
	cc := p.vistaPrevia(perfil.HCancelarTurno, titular, hizo("turno"))
	var cancelado struct {
		Turno *perfil.Turno `json:"turno"`
	}
	p.leerOK(perfil.HCancelarTurno, con(titular, map[string]any{"token_confirmacion": cc.TokenConfirmacion}), &cancelado)
	if cancelado.Turno != nil && cancelado.Turno.Estado != "" && cancelado.Turno.Estado != estadoCancelado {
		p.Errorf("después de cancelar, el turno quedó %q", cancelado.Turno.Estado)
	}
	// Y no se cancela dos veces.
	cancelarDebeFallar(p, "cancelar_turno dos veces", titular)
	p.Notaf("turno %s reservado y cancelado", t.Codigo)
}

// ---- auxiliares ----

// cancelarDebeFallar exige que la cancelación falle, en la vista previa (si
// el organismo puede verificar al titular antes) o al confirmar con el token.
func cancelarDebeFallar(p *punto, que string, args map[string]any) {
	var c confirmacion
	res := p.llamar(perfil.HCancelarTurno, args, &c)
	if res.IsError {
		p.errorEsperado(que, res)
		return
	}
	if c.TokenConfirmacion == "" {
		p.Errorf("%s: la vista previa no devolvió token_confirmacion", que)
		return
	}
	p.errorEsperado(que, p.llamar(perfil.HCancelarTurno, con(args, map[string]any{"token_confirmacion": c.TokenConfirmacion}), nil))
}

// hizo devuelve un control que dice si la respuesta ya trae el objeto creado.
func hizo(clave string) func(json.RawMessage) bool {
	return func(b json.RawMessage) bool {
		var m map[string]json.RawMessage
		_ = json.Unmarshal(b, &m)
		v, ok := m[clave]
		return ok && string(v) != "null"
	}
}

// sinDNICompleto exige que el resumen que se le lee al vecino no muestre el
// DNI entero.
func sinDNICompleto(p *punto, herramienta, resumen string) {
	if strings.Contains(resumen, dniPrueba) || strings.Contains(resumen, dniPruebaPlano) {
		p.Errorf("%s: el resumen muestra el DNI completo: %q", herramienta, resumen)
	}
}

func azar() string {
	b := make([]byte, 6)
	if _, err := rand.Read(b); err != nil {
		panic(fmt.Sprintf("sin fuente de azar: %v", err))
	}
	return hex.EncodeToString(b)
}
