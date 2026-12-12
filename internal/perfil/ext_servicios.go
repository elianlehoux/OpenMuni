package perfil

import (
	"context"
	"strings"

	"openmuni/internal/dominio"
)

// Servicios al vecino (perfil 0.3, pasada 2). Cada módulo es una interfaz
// opcional con su capacidad versionada en el Descriptor; un backend que no
// la implementa sigue compilando y no publica esas herramientas.
//
//   informacion           ConInformacion           donde_hago, contacto_de_area, farmacias_de_turno, que_dia_pasa_la_basura
//   avisos 1.1            ConAvisos                avisos_vigentes con filtro por zona y tipo
//   reclamos_avanzados    ConReclamosAvanzados     sumarse_a_reclamo, reabrir_reclamo, calificar_reclamo (+ fotos, duplicados, plazos, derivaciones)
//   turnos_avanzados      ConTurnosAvanzados       consultar_turno, reprogramar_turno, buscar_turnos (+ qué llevar, para quién, accesibilidad)
//   expedientes_avanzados ConExpedientesAvanzados  responder_observacion (+ carátula, observaciones, plazo estimado)
//   mascotas              ConMascotas              registrar_mascota, reportar_mascota_perdida, reportar_mascota_encontrada, buscar_mascotas_perdidas
//
// Las escrituras siguen el patrón del perfil: el método recibe aplicar; con
// false solo valida y devuelve lo que necesita el resumen (vista previa), con
// true hace el cambio. El servidor pide el token_confirmacion entre las dos.

// Nombres de las herramientas nuevas.
const (
	HDondeHago        = "donde_hago"
	HContactoArea     = "contacto_de_area"
	HFarmacias        = "farmacias_de_turno"
	HRecoleccion      = "que_dia_pasa_la_basura"
	HSumarseReclamo   = "sumarse_a_reclamo"
	HReabrirReclamo   = "reabrir_reclamo"
	HCalificarReclamo = "calificar_reclamo"
	HConsultarTurno   = "consultar_turno"
	HReprogramarTurno = "reprogramar_turno"
	HBuscarTurnos     = "buscar_turnos"
	HResponderObs     = "responder_observacion"
	HRegistrarMascota = "registrar_mascota"
	HMascotaPerdida   = "reportar_mascota_perdida"
	HMascotaHallada   = "reportar_mascota_encontrada"
	HBuscarPerdidas   = "buscar_mascotas_perdidas"
)

// Límites del módulo.
const (
	MaxFotosReclamo   = 3
	MaxAdjuntos       = 3
	PlazoReapertura   = 15 // días corridos desde que se cerró
	RadioDuplicadoM   = 150
	VentanaDuplicados = 30 // días
)

func valorO(p *int, def int) int {
	if p == nil {
		return def
	}
	return *p
}

// ---- Información útil (sin identidad) ----

// Oficina de atención al público.
type Oficina struct {
	ID            string   `json:"id"`
	Nombre        string   `json:"nombre"`
	Area          string   `json:"area,omitempty"`
	Direccion     string   `json:"direccion,omitempty"`
	Localidad     string   `json:"localidad,omitempty"`
	Horario       string   `json:"horario,omitempty"`
	Telefono      string   `json:"telefono,omitempty"`
	Email         string   `json:"email,omitempty"`
	Tramites      []string `json:"tramites,omitempty" jsonschema:"ids de trámites que se hacen en esta oficina"`
	Accesibilidad string   `json:"accesibilidad,omitempty"`
}

// TelefonoUtil es un teléfono de emergencias o de guardia.
type TelefonoUtil struct {
	Servicio   string `json:"servicio"`
	Telefono   string `json:"telefono"`
	Detalle    string `json:"detalle,omitempty"`
	Emergencia bool   `json:"emergencia"`
}

// DondeSeHace responde "¿dónde hago tal cosa?".
type DondeSeHace struct {
	Consulta string           `json:"consulta"`
	Oficinas []Oficina        `json:"oficinas"`
	Tramites []TramiteResumen `json:"tramites,omitempty"`
	QueHacer string           `json:"que_hacer,omitempty"`
}

// ContactoArea son las oficinas y teléfonos de un área. Con área vacía:
// emergencias, guardias y la lista de áreas.
type ContactoArea struct {
	Area        string         `json:"area,omitempty"`
	Oficinas    []Oficina      `json:"oficinas"`
	Telefonos   []TelefonoUtil `json:"telefonos"`
	Areas       []string       `json:"areas,omitempty"`
	QueHacer    string         `json:"que_hacer,omitempty"`
	Emergencias string         `json:"emergencias,omitempty"`
}

// FarmaciaTurno es una farmacia de turno en una fecha.
type FarmaciaTurno struct {
	Nombre    string `json:"nombre"`
	Direccion string `json:"direccion"`
	Localidad string `json:"localidad,omitempty"`
	Telefono  string `json:"telefono,omitempty"`
	Fecha     string `json:"fecha"`
	Horario   string `json:"horario" jsonschema:"desde cuándo hasta cuándo está de turno, en palabras"`
}

// HorarioRecoleccion de un tipo de residuo en una zona.
type HorarioRecoleccion struct {
	Tipo      string   `json:"tipo" jsonschema:"húmedos, secos, verdes, voluminosos, etc."`
	Dias      []string `json:"dias"`
	Desde     string   `json:"desde"`
	Hasta     string   `json:"hasta"`
	EnFeriado string   `json:"en_feriado" jsonschema:"qué pasa los feriados: no_pasa, pasa o dia_siguiente"`
}

// PasadaRecoleccion es una pasada concreta en los próximos días.
type PasadaRecoleccion struct {
	Fecha string `json:"fecha"`
	Texto string `json:"texto" jsonschema:"el día en palabras, para leérselo al vecino"`
	Tipo  string `json:"tipo"`
	Desde string `json:"desde"`
	Hasta string `json:"hasta"`
	Nota  string `json:"nota,omitempty" jsonschema:"por ejemplo, que se corrió por un feriado"`
}

// Recoleccion es lo que pasa por una dirección o barrio.
type Recoleccion struct {
	Zona       string               `json:"zona"`
	Localidad  string               `json:"localidad,omitempty"`
	Barrios    []string             `json:"barrios,omitempty"`
	Horarios   []HorarioRecoleccion `json:"horarios"`
	Proximas   []PasadaRecoleccion  `json:"proximas"`
	Avisos     []Aviso              `json:"avisos,omitempty"`
	Calendario string               `json:"calendario,omitempty" jsonschema:"ruta del calendario iCal de la zona en el sitio del organismo"`
}

// ConInformacion lo implementa un backend con información útil para el
// vecino, sin identidad: oficinas, emergencias, farmacias y recolección.
type ConInformacion interface {
	DondeHago(ctx context.Context, consulta string) (DondeSeHace, error)
	ContactoDeArea(ctx context.Context, area string) (ContactoArea, error)
	// FarmaciasDeTurno de una fecha AAAA-MM-DD (vacía: ahora).
	FarmaciasDeTurno(ctx context.Context, fecha, localidad string) ([]FarmaciaTurno, error)
	// Recoleccion por dirección o barrio (alcanza con uno).
	Recoleccion(ctx context.Context, direccion, barrio string) (Recoleccion, error)
}

// ---- Reclamos a fondo ----

// Derivacion: quién atiende una categoría que no es del organismo.
type Derivacion struct {
	Organismo string `json:"organismo"`
	Contacto  string `json:"contacto"`
	Motivo    string `json:"motivo,omitempty"`
}

// ReclamoExtendido son los datos de reclamos_avanzados. En la vista pública
// solo quedan fecha estimada, adherentes y duplicado_de.
type ReclamoExtendido struct {
	Fotos            []string `json:"fotos,omitempty"`
	Canal            string   `json:"canal,omitempty"`
	PlazoDiasHabiles int      `json:"plazo_dias_habiles,omitempty"`
	FechaEstimada    string   `json:"fecha_estimada,omitempty" jsonschema:"fecha estimada de resolución AAAA-MM-DD según el plazo de la categoría"`
	Adherentes       int      `json:"adherentes,omitempty" jsonschema:"vecinos que se sumaron al reclamo"`
	Calificacion     int      `json:"calificacion,omitempty" jsonschema:"1 a 5, si el vecino ya lo calificó"`
	Reaperturas      int      `json:"reaperturas,omitempty"`
	DuplicadoDe      string   `json:"duplicado_de,omitempty" jsonschema:"si se unió a otro reclamo, el número a seguir"`
	SePuedeReabrir   string   `json:"se_puede_reabrir_hasta,omitempty"`
}

// ReclamoSimilar es un reclamo abierto parecido al que se va a cargar.
type ReclamoSimilar struct {
	Numero     string `json:"numero"`
	Categoria  string `json:"categoria"`
	Estado     string `json:"estado"`
	Direccion  string `json:"direccion"`
	DistanciaM *int   `json:"distancia_m,omitempty"`
	Creado     string `json:"creado"`
	Adherentes int    `json:"adherentes"`
}

// ConReclamosAvanzados lo implementa un backend con reclamos a fondo.
// CategoriasReclamo puede traer PlazoDiasHabiles y DerivaA; CrearReclamo
// acepta Fotos.
type ConReclamosAvanzados interface {
	// ReclamosSimilares: abiertos, de la misma categoría, a ~150 m o en la
	// misma dirección, de los últimos 30 días.
	ReclamosSimilares(ctx context.Context, r NuevoReclamo) ([]ReclamoSimilar, error)
	// SumarseAReclamo agrega al vecino a un reclamo abierto, sin duplicarlo.
	SumarseAReclamo(ctx context.Context, numero string, v Vecino, aplicar bool) (Reclamo, error)
	// ReabrirReclamo, dentro de los 15 días de cerrado, con motivo.
	ReabrirReclamo(ctx context.Context, numero string, c Credencial, motivo string, aplicar bool) (Reclamo, error)
	// CalificarReclamo de 1 a 5, una sola vez, ya cerrado.
	CalificarReclamo(ctx context.Context, numero string, c Credencial, puntaje int, comentario string, aplicar bool) (Reclamo, error)
}

// ---- Turnos a fondo ----

// Tipos de destinatario de un turno.
const (
	ParaPersona  = "persona"
	ParaMascota  = "mascota"
	ParaVehiculo = "vehiculo"
)

// Destinatario de un turno que no es para quien lo saca.
type Destinatario struct {
	Tipo      string `json:"tipo" jsonschema:"persona, mascota o vehiculo"`
	Nombre    string `json:"nombre,omitempty" jsonschema:"nombre de la persona o de la mascota"`
	DNI       string `json:"dni,omitempty" jsonschema:"DNI de la persona (si es para otra persona)"`
	Especie   string `json:"especie,omitempty" jsonschema:"perro o gato (si es para una mascota)"`
	MascotaID string `json:"mascota_id,omitempty" jsonschema:"id de la mascota registrada (registrar_mascota), si tiene"`
	Patente   string `json:"patente,omitempty" jsonschema:"patente (si es para un vehículo)"`
}

// Normalizar valida el destinatario según su tipo. nil queda nil.
func (d *Destinatario) Normalizar() (*Destinatario, error) {
	if d == nil {
		return nil, nil
	}
	x := *d
	var err error
	tipo := dominio.Plegar(x.Tipo)
	switch tipo {
	case "", "titular", "yo":
		return nil, nil
	case ParaPersona, ParaMascota, ParaVehiculo:
		x.Tipo = tipo
	case "vehículo", "auto", "moto":
		x.Tipo = ParaVehiculo
	default:
		return nil, dominio.ErrInvalido("para_invalido", "para.tipo", "para.tipo tiene que ser persona, mascota o vehiculo",
			"Si el turno es para el mismo vecino, no mandes para; si no, decí si es para otra persona, una mascota o un vehículo.")
	}
	if x.Nombre, err = dominio.Linea("para.nombre", x.Nombre, x.Tipo != ParaVehiculo && x.MascotaID == "", dominio.MaxNombre); err != nil {
		return nil, err
	}
	switch x.Tipo {
	case ParaPersona:
		if x.DNI, err = dominio.NormalizarDNI("para.dni", x.DNI); err != nil {
			return nil, err
		}
		x.Especie, x.MascotaID, x.Patente = "", "", ""
	case ParaMascota:
		if x.MascotaID != "" {
			if x.MascotaID, err = dominio.ID("para.mascota_id", x.MascotaID, HRegistrarMascota); err != nil {
				return nil, err
			}
		}
		if x.Especie, err = dominio.NormalizarOpcion("para.especie", x.Especie, EspeciesMascota); err != nil {
			return nil, err
		}
		if x.Especie == "" && x.MascotaID == "" {
			return nil, dominio.ErrInvalido("dato_faltante", "para.especie", "falta la especie de la mascota",
				"Preguntale al vecino si es perro o gato, o pasá el mascota_id si la registró.")
		}
		x.DNI, x.Patente = "", ""
	case ParaVehiculo:
		if x.Patente, err = dominio.NormalizarPatente("para.patente", x.Patente); err != nil {
			return nil, err
		}
		x.DNI, x.Especie, x.MascotaID = "", "", ""
	}
	return &x, nil
}

// Texto describe al destinatario en el resumen.
func (d *Destinatario) Texto() string {
	if d == nil {
		return ""
	}
	switch d.Tipo {
	case ParaPersona:
		return d.Nombre + " (DNI " + dominio.EnmascararDNI(d.DNI) + ")"
	case ParaMascota:
		s := strings.TrimSpace(d.Nombre)
		if d.Especie != "" {
			s = strings.TrimSpace(s + " (" + d.Especie + ")")
		}
		if s == "" {
			s = "la mascota " + d.MascotaID
		}
		return s
	case ParaVehiculo:
		return "el vehículo patente " + d.Patente
	}
	return ""
}

// ServicioExtendido: lo que hay que saber antes de sacar el turno.
type ServicioExtendido struct {
	QueLlevar          []string `json:"que_llevar,omitempty"`
	CancelarHastaHoras int      `json:"cancelar_hasta_horas,omitempty" jsonschema:"hasta cuántas horas antes se puede cancelar o reprogramar"`
	Accesibilidad      string   `json:"accesibilidad,omitempty"`
	Para               []string `json:"para,omitempty" jsonschema:"para quién se puede sacar: persona, mascota o vehiculo"`
}

// TurnoExtendido son los datos de turnos_avanzados.
type TurnoExtendido struct {
	QueLlevar       []string      `json:"que_llevar,omitempty"`
	Para            *Destinatario `json:"para,omitempty"`
	Accesibilidad   string        `json:"accesibilidad,omitempty"`
	CancelableHasta string        `json:"cancelable_hasta,omitempty" jsonschema:"hasta cuándo se puede cancelar o reprogramar, en palabras"`
	Asistencia      string        `json:"asistencia,omitempty" jsonschema:"presente, ausente o atendido, cuando ya pasó"`
	// Calendario es el enlace al .ics del turno (capacidad calendario_turnos).
	Calendario string `json:"calendario,omitempty" jsonschema:"enlace para agregar el turno al calendario del celular (archivo .ics, con recordatorio); se le puede pasar tal cual al vecino"`
}

// PreferenciasTurno para buscar_turnos.
type PreferenciasTurno struct {
	ServicioID string   `json:"servicio_id,omitempty" jsonschema:"id del servicio (obligatorio; ver listar_servicios_turnos)"`
	Franja     string   `json:"franja,omitempty" jsonschema:"manana (antes de las 12), tarde (desde las 12) o vacío"`
	Desde      string   `json:"desde,omitempty" jsonschema:"fecha AAAA-MM-DD desde la que busca; por defecto hoy"`
	Dias       []string `json:"dias,omitempty" jsonschema:"días de la semana que le sirven al vecino (lunes, martes...); vacío = cualquiera"`
	Limite     int      `json:"limite,omitempty" jsonschema:"cuántas opciones devolver (1 a 10, por defecto 5)"`
}

// ConTurnosAvanzados lo implementa un backend con turnos a fondo (además de
// ConSeguimiento, que da consultar_turno).
type ConTurnosAvanzados interface {
	ConSeguimiento
	// ReprogramarTurno mueve el turno a otro horario de forma atómica: o
	// queda el nuevo, o sigue el viejo.
	ReprogramarTurno(ctx context.Context, codigo string, c Credencial, nuevoInicio string, aplicar bool) (Turno, error)
}

// ConPlazoCancelacion lo implementa un backend que pone un plazo mínimo
// para cancelar: la vista previa de cancelar_turno lo avisa antes de pedir
// la confirmación del vecino.
type ConPlazoCancelacion interface {
	ValidarCancelacion(ctx context.Context, t Turno) error
}

// ---- Expedientes ----

// Estados de un expediente (perfil 0.3).
var EstadosExpediente = []string{"iniciado", "en_revision", "observado", "aprobado", "rechazado", "finalizado", "archivado"}

// Observacion que el área le hizo a un expediente.
type Observacion struct {
	ID         int64    `json:"id"`
	Area       string   `json:"area"`
	Texto      string   `json:"texto"`
	Fecha      string   `json:"fecha"`
	Respuesta  string   `json:"respuesta,omitempty"`
	Adjuntos   []string `json:"adjuntos,omitempty"`
	Respondida string   `json:"respondida,omitempty"`
}

// ExpedienteExtendido son los datos de expedientes_avanzados.
type ExpedienteExtendido struct {
	Caratula         string        `json:"caratula,omitempty"`
	PlazoDiasHabiles int           `json:"plazo_dias_habiles,omitempty"`
	FechaEstimada    string        `json:"fecha_estimada,omitempty"`
	Observaciones    []Observacion `json:"observaciones,omitempty"`
	PasePendiente    string        `json:"pase_pendiente,omitempty" jsonschema:"área a la que se envió y todavía no lo recibió"`
	ProximoPaso      string        `json:"proximo_paso,omitempty" jsonschema:"qué sigue, en palabras, para decírselo al vecino"`
}

// ConExpedientesAvanzados lo implementa un backend con expedientes reales:
// estados cerrados, pases con recepción y observaciones.
type ConExpedientesAvanzados interface {
	// ResponderObservacion contesta la observación pendiente con texto y
	// enlaces; el expediente vuelve a en_revision.
	ResponderObservacion(ctx context.Context, numero string, c Credencial, texto string, adjuntos []string, aplicar bool) (Expediente, error)
}

// ---- Mascotas ----

// EspeciesMascota que se registran.
var EspeciesMascota = []string{"perro", "gato"}

// NuevaMascota para el registro.
type NuevaMascota struct {
	Nombre      string `json:"nombre,omitempty" jsonschema:"nombre de la mascota (obligatorio)"`
	Especie     string `json:"especie,omitempty" jsonschema:"perro o gato (obligatorio)"`
	Raza        string `json:"raza,omitempty" jsonschema:"raza o 'mestiza'"`
	Sexo        string `json:"sexo,omitempty" jsonschema:"macho o hembra"`
	Color       string `json:"color,omitempty"`
	Castrada    bool   `json:"castrada,omitempty"`
	Antirrabica string `json:"antirrabica,omitempty" jsonschema:"fecha AAAA-MM-DD de la última vacuna antirrábica, si la tiene"`
	Chip        string `json:"chip,omitempty" jsonschema:"número de microchip, si tiene (15 dígitos)"`
	Vecino      Vecino `json:"vecino,omitzero" jsonschema:"nombre y DNI del responsable (obligatorios)"`

	ClaveIdempotencia string `json:"clave_idempotencia,omitempty" jsonschema:"opcional: un texto único por pedido; si el mismo pedido llega dos veces no se duplica"`
}

// Normalizar valida el registro de una mascota.
func (m NuevaMascota) Normalizar() (NuevaMascota, error) {
	var err error
	if m.Nombre, err = dominio.Linea("nombre", m.Nombre, true, dominio.MaxNombre); err != nil {
		return m, err
	}
	if strings.TrimSpace(m.Especie) == "" {
		return m, dominio.ErrInvalido("dato_faltante", "especie", "falta la especie", "Preguntale al vecino si es perro o gato.")
	}
	if m.Especie, err = dominio.NormalizarOpcion("especie", m.Especie, EspeciesMascota); err != nil {
		return m, err
	}
	if m.Raza, err = dominio.Linea("raza", m.Raza, false, dominio.MaxNombre); err != nil {
		return m, err
	}
	if m.Sexo, err = dominio.NormalizarOpcion("sexo", m.Sexo, []string{"macho", "hembra"}); err != nil {
		return m, err
	}
	if m.Color, err = dominio.Linea("color", m.Color, false, dominio.MaxNombre); err != nil {
		return m, err
	}
	if m.Antirrabica, err = dominio.NormalizarFecha("antirrabica", m.Antirrabica); err != nil {
		return m, err
	}
	if c := strings.TrimSpace(m.Chip); c != "" {
		d := dominio.Digitos(c)
		if len(d) != 15 || len(d) != len(strings.NewReplacer(" ", "", "-", "", ".", "").Replace(c)) {
			return m, dominio.ErrInvalido("chip_invalido", "chip", "el número de microchip tiene que tener 15 dígitos",
				"Pedile al vecino que lo lea de la libreta sanitaria; si no lo tiene a mano, registrala sin chip.")
		}
		m.Chip = d
	}
	if m.Vecino, err = m.Vecino.Normalizar(true); err != nil {
		return m, err
	}
	m.ClaveIdempotencia, err = normalizarClaveIdem(m.ClaveIdempotencia)
	return m, err
}

// Mascota registrada.
type Mascota struct {
	ID                 string   `json:"id"`
	Nombre             string   `json:"nombre"`
	Especie            string   `json:"especie"`
	Raza               string   `json:"raza,omitempty"`
	Sexo               string   `json:"sexo,omitempty"`
	Color              string   `json:"color,omitempty"`
	Castrada           bool     `json:"castrada"`
	Antirrabica        string   `json:"antirrabica,omitempty"`
	AntirrabicaVigente bool     `json:"antirrabica_vigente"`
	Chip               string   `json:"chip,omitempty"`
	Titular            string   `json:"titular"`
	Creado             string   `json:"creado"`
	Sugerencias        []string `json:"sugerencias,omitempty"`
	ClaveSeguimiento   string   `json:"clave_seguimiento,omitempty"`
}

// Tipos de reporte de mascota.
const (
	ReportePerdida    = "perdida"
	ReporteEncontrada = "encontrada"
)

// NuevoReporteMascota: una mascota perdida o encontrada.
type NuevoReporteMascota struct {
	Tipo      string `json:"-"`
	MascotaID string `json:"mascota_id,omitempty" jsonschema:"id de la mascota registrada, si es una perdida que el vecino registró (con su clave o DNI)"`
	Especie   string `json:"especie,omitempty" jsonschema:"perro o gato (obligatorio si no hay mascota_id)"`
	Nombre    string `json:"nombre,omitempty" jsonschema:"nombre, si se sabe"`
	Raza      string `json:"raza,omitempty"`
	Color     string `json:"color,omitempty"`
	Senas     string `json:"senas,omitempty" jsonschema:"señas particulares: collar, manchas, tamaño"`
	Zona      string `json:"zona,omitempty" jsonschema:"barrio o esquina aproximada donde se perdió o se encontró (obligatorio); nunca la dirección exacta de una casa"`
	Fecha     string `json:"fecha,omitempty" jsonschema:"fecha AAAA-MM-DD; por defecto hoy"`
	Foto      string `json:"foto,omitempty" jsonschema:"enlace https:// a una foto que el vecino ya subió"`
	Contacto  Vecino `json:"contacto,omitzero" jsonschema:"nombre y teléfono o email de quien reporta"`
	// MostrarContacto es el consentimiento para publicar el contacto.
	MostrarContacto bool       `json:"mostrar_contacto,omitempty" jsonschema:"true solo si el vecino aceptó que su nombre y teléfono se muestren en la búsqueda pública"`
	Credencial      Credencial `json:"credencial,omitzero" jsonschema:"clave de seguimiento o DNI del registro, si se usa mascota_id"`

	ClaveIdempotencia string `json:"clave_idempotencia,omitempty" jsonschema:"opcional: un texto único por pedido; si el mismo pedido llega dos veces no se duplica"`
}

// Normalizar valida un reporte.
func (r NuevoReporteMascota) Normalizar() (NuevoReporteMascota, error) {
	var err error
	if r.MascotaID != "" {
		if r.MascotaID, err = dominio.ID("mascota_id", r.MascotaID, HRegistrarMascota); err != nil {
			return r, err
		}
	}
	if r.Especie, err = dominio.NormalizarOpcion("especie", r.Especie, EspeciesMascota); err != nil {
		return r, err
	}
	if r.Especie == "" && r.MascotaID == "" {
		return r, dominio.ErrInvalido("dato_faltante", "especie", "falta la especie", "Preguntale al vecino si es perro o gato.")
	}
	for _, c := range []struct {
		campo string
		v     *string
		max   int
	}{{"nombre", &r.Nombre, dominio.MaxNombre}, {"raza", &r.Raza, dominio.MaxNombre}, {"color", &r.Color, dominio.MaxNombre}, {"senas", &r.Senas, dominio.MaxDato}} {
		if *c.v, err = dominio.Linea(c.campo, *c.v, false, c.max); err != nil {
			return r, err
		}
	}
	if r.Zona, err = dominio.Linea("zona", r.Zona, true, dominio.MaxDireccion); err != nil {
		return r, err
	}
	if r.Fecha, err = dominio.NormalizarFecha("fecha", r.Fecha); err != nil {
		return r, err
	}
	if r.Foto, err = dominio.NormalizarURL("foto", r.Foto); err != nil {
		return r, err
	}
	if r.Contacto, err = r.Contacto.Normalizar(false); err != nil {
		return r, err
	}
	if r.Contacto.Telefono == "" && r.Contacto.Email == "" {
		return r, dominio.ErrInvalido("contacto_faltante", "contacto.telefono", "hace falta un teléfono o un email de contacto",
			"Pedile al vecino un teléfono o email; solo se publica si acepta mostrarlo (mostrar_contacto).")
	}
	if r.Credencial, err = NormalizarCredencial(r.Credencial.Clave, r.Credencial.DNI); err != nil {
		return r, err
	}
	r.ClaveIdempotencia, err = normalizarClaveIdem(r.ClaveIdempotencia)
	return r, err
}

// ReporteMascota es lo que ve cualquiera en la búsqueda pública: sin DNI ni
// dirección, y el contacto solo si quien reportó lo autorizó.
type ReporteMascota struct {
	Numero        string `json:"numero"`
	Tipo          string `json:"tipo" jsonschema:"perdida o encontrada"`
	Especie       string `json:"especie"`
	Nombre        string `json:"nombre,omitempty"`
	Raza          string `json:"raza,omitempty"`
	Color         string `json:"color,omitempty"`
	Senas         string `json:"senas,omitempty"`
	Zona          string `json:"zona"`
	Fecha         string `json:"fecha"`
	Foto          string `json:"foto,omitempty"`
	Estado        string `json:"estado"`
	Contacto      string `json:"contacto,omitempty" jsonschema:"nombre y teléfono o email de quien reportó, solo si lo autorizó"`
	ComoContactar string `json:"como_contactar" jsonschema:"qué hacer para avisar o reclamar la mascota"`
	// ClaveSeguimiento se devuelve una sola vez, al reportar.
	ClaveSeguimiento string `json:"clave_seguimiento,omitempty"`
}

// FiltroMascotas para buscar_mascotas_perdidas.
type FiltroMascotas struct {
	Tipo    string `json:"tipo,omitempty" jsonschema:"perdida, encontrada o vacío para las dos"`
	Especie string `json:"especie,omitempty" jsonschema:"perro o gato"`
	Zona    string `json:"zona,omitempty" jsonschema:"barrio o zona"`
	Texto   string `json:"texto,omitempty" jsonschema:"color, raza, nombre o señas"`
}

// ConMascotas lo implementa un backend con registro de mascotas y
// mascotas perdidas.
type ConMascotas interface {
	RegistrarMascota(ctx context.Context, m NuevaMascota, aplicar bool) (Mascota, error)
	ReportarMascota(ctx context.Context, r NuevoReporteMascota, aplicar bool) (ReporteMascota, error)
	BuscarMascotasPerdidas(ctx context.Context, f FiltroMascotas) ([]ReporteMascota, error)
}

// capacidadesServicios suma al descriptor las capacidades de los módulos
// que implementa el backend.
func capacidadesServicios(b Backend, caps map[string]string) {
	if _, ok := b.(ConAvisos); ok {
		caps["avisos"] = "1.1" // filtro por zona y tipo
	}
	if _, ok := b.(ConInformacion); ok {
		caps["informacion"] = "1.0"
	}
	if _, ok := b.(ConReclamosAvanzados); ok && b.Capacidades().Reclamos {
		caps["reclamos_avanzados"] = "1.0"
	}
	if _, ok := b.(ConTurnosAvanzados); ok && b.Capacidades().Turnos {
		caps["turnos_avanzados"] = "1.0"
	}
	if _, ok := b.(ConExpedientesAvanzados); ok && b.Capacidades().Expedientes {
		caps["expedientes_avanzados"] = "1.0"
	}
	if _, ok := b.(ConMascotas); ok {
		caps["mascotas"] = "1.0"
	}
}
