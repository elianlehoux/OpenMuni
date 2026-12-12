package perfil

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"openmuni/internal/dominio"
)

// Herramientas de los servicios al vecino. Se publican solo si el backend
// implementa la interfaz de cada módulo.

type (
	inConsulta struct {
		Consulta string `json:"consulta,omitempty" jsonschema:"qué quiere hacer o qué oficina busca el vecino, con sus palabras (obligatorio), por ejemplo 'sacar el carnet' o 'pagar la tasa'"`
	}
	inArea struct {
		Area string `json:"area,omitempty" jsonschema:"área o tema (por ejemplo 'Tránsito', 'zoonosis', 'agua'); vacío devuelve emergencias, guardias y la lista de áreas"`
	}
	inFarmacias struct {
		Fecha     string `json:"fecha,omitempty" jsonschema:"fecha AAAA-MM-DD; por defecto, ahora"`
		Localidad string `json:"localidad,omitempty" jsonschema:"localidad, si el organismo atiende varias"`
	}
	inRecoleccion struct {
		Direccion string `json:"direccion,omitempty" jsonschema:"calle y altura del vecino, por ejemplo 'San Martín 250'"`
		Barrio    string `json:"barrio,omitempty" jsonschema:"barrio, si no sabe la dirección exacta"`
	}
	inAvisosFiltro struct {
		Zona string `json:"zona,omitempty" jsonschema:"barrio o zona del vecino para ver solo lo que lo afecta; vacío = todos"`
		Tipo string `json:"tipo,omitempty" jsonschema:"corte, obra, evento, alerta, recoleccion, transito u otro; vacío = todos"`
	}
	inSumarse struct {
		Numero            string `json:"numero,omitempty" jsonschema:"número del reclamo existente al que se suma (obligatorio), de similares en la vista previa de crear_reclamo"`
		Vecino            Vecino `json:"vecino,omitzero" jsonschema:"datos de quien se suma: hace falta DNI, email o teléfono para no contarlo dos veces"`
		TokenConfirmacion string `json:"token_confirmacion,omitempty" jsonschema:"solo en la segunda llamada: el token_confirmacion de la primera, después del sí del vecino"`
		Confirmado        bool   `json:"confirmado,omitempty" jsonschema:"obsoleto: no alcanza para ejecutar; usá token_confirmacion"`
		ClaveIdempotencia string `json:"clave_idempotencia,omitempty" jsonschema:"opcional: un texto único por pedido"`
	}
	inReabrir struct {
		Numero            string `json:"numero,omitempty" jsonschema:"número de reclamo (obligatorio)"`
		ClaveSeguimiento  string `json:"clave_seguimiento,omitempty" jsonschema:"clave de seguimiento del reclamo (o el DNI del titular)"`
		DNI               string `json:"dni,omitempty" jsonschema:"DNI del titular, si no tiene la clave"`
		Motivo            string `json:"motivo,omitempty" jsonschema:"por qué no quedó resuelto, en palabras del vecino (obligatorio)"`
		TokenConfirmacion string `json:"token_confirmacion,omitempty" jsonschema:"solo en la segunda llamada: el token_confirmacion de la primera, después del sí del vecino"`
		Confirmado        bool   `json:"confirmado,omitempty" jsonschema:"obsoleto: no alcanza para ejecutar; usá token_confirmacion"`
		ClaveIdempotencia string `json:"clave_idempotencia,omitempty" jsonschema:"opcional: un texto único por pedido"`
	}
	inCalificar struct {
		Numero            string `json:"numero,omitempty" jsonschema:"número de reclamo (obligatorio)"`
		ClaveSeguimiento  string `json:"clave_seguimiento,omitempty" jsonschema:"clave de seguimiento del reclamo (o el DNI del titular)"`
		DNI               string `json:"dni,omitempty" jsonschema:"DNI del titular, si no tiene la clave"`
		Puntaje           int    `json:"puntaje,omitempty" jsonschema:"de 1 (muy mal) a 5 (muy bien), lo que diga el vecino (obligatorio)"`
		Comentario        string `json:"comentario,omitempty" jsonschema:"opcional, en palabras del vecino"`
		TokenConfirmacion string `json:"token_confirmacion,omitempty" jsonschema:"solo en la segunda llamada: el token_confirmacion de la primera, después del sí del vecino"`
		Confirmado        bool   `json:"confirmado,omitempty" jsonschema:"obsoleto: no alcanza para ejecutar; usá token_confirmacion"`
		ClaveIdempotencia string `json:"clave_idempotencia,omitempty" jsonschema:"opcional: un texto único por pedido"`
	}
	inTurnoCodigo struct {
		Codigo           string `json:"codigo,omitempty" jsonschema:"código del turno (obligatorio)"`
		ClaveSeguimiento string `json:"clave_seguimiento,omitempty" jsonschema:"clave de seguimiento que recibió al reservar"`
		DNI              string `json:"dni,omitempty" jsonschema:"DNI con el que se reservó, si no tiene la clave"`
	}
	inReprogramar struct {
		Codigo            string `json:"codigo,omitempty" jsonschema:"código del turno (obligatorio)"`
		ClaveSeguimiento  string `json:"clave_seguimiento,omitempty" jsonschema:"clave de seguimiento que recibió al reservar"`
		DNI               string `json:"dni,omitempty" jsonschema:"DNI con el que se reservó, si no tiene la clave"`
		NuevoInicio       string `json:"nuevo_inicio,omitempty" jsonschema:"el horario nuevo, copiado tal cual de buscar_turnos o turnos_disponibles (obligatorio)"`
		TokenConfirmacion string `json:"token_confirmacion,omitempty" jsonschema:"solo en la segunda llamada: el token_confirmacion de la primera, después del sí del vecino"`
		Confirmado        bool   `json:"confirmado,omitempty" jsonschema:"obsoleto: no alcanza para ejecutar; usá token_confirmacion"`
		ClaveIdempotencia string `json:"clave_idempotencia,omitempty" jsonschema:"opcional: un texto único por pedido"`
	}
	inResponder struct {
		Numero            string   `json:"numero,omitempty" jsonschema:"número de expediente (obligatorio)"`
		ClaveSeguimiento  string   `json:"clave_seguimiento,omitempty" jsonschema:"clave de seguimiento del expediente (o el DNI del titular)"`
		DNI               string   `json:"dni,omitempty" jsonschema:"DNI del titular, si no tiene la clave"`
		Texto             string   `json:"texto,omitempty" jsonschema:"la respuesta del vecino a la observación, en sus palabras (obligatorio)"`
		Adjuntos          []string `json:"adjuntos,omitempty" jsonschema:"hasta 3 enlaces https:// a documentos que el vecino ya subió; nunca inventes enlaces"`
		TokenConfirmacion string   `json:"token_confirmacion,omitempty" jsonschema:"solo en la segunda llamada: el token_confirmacion de la primera, después del sí del vecino"`
		Confirmado        bool     `json:"confirmado,omitempty" jsonschema:"obsoleto: no alcanza para ejecutar; usá token_confirmacion"`
		ClaveIdempotencia string   `json:"clave_idempotencia,omitempty" jsonschema:"opcional: un texto único por pedido"`
	}
	inMascota struct {
		NuevaMascota
		TokenConfirmacion string `json:"token_confirmacion,omitempty" jsonschema:"solo en la segunda llamada: el token_confirmacion de la primera, después del sí del vecino"`
		Confirmado        bool   `json:"confirmado,omitempty" jsonschema:"obsoleto: no alcanza para ejecutar; usá token_confirmacion"`
	}
	inReporte struct {
		NuevoReporteMascota
		TokenConfirmacion string `json:"token_confirmacion,omitempty" jsonschema:"solo en la segunda llamada: el token_confirmacion de la primera, después del sí del vecino"`
		Confirmado        bool   `json:"confirmado,omitempty" jsonschema:"obsoleto: no alcanza para ejecutar; usá token_confirmacion"`
	}
)

type (
	outFarmacias struct {
		Fecha     string          `json:"fecha"`
		Farmacias []FarmaciaTurno `json:"farmacias"`
		QueHacer  string          `json:"que_hacer,omitempty"`
	}
	outCuposBuscados struct {
		Cupos    []Cupo `json:"cupos"`
		QueHacer string `json:"que_hacer,omitempty"`
	}
	outMascota struct {
		Confirmacion
		Mascota *Mascota `json:"mascota,omitempty"`
	}
	outReporte struct {
		Confirmacion
		Reporte *ReporteMascota `json:"reporte,omitempty"`
	}
	outPerdidas struct {
		Reportes []ReporteMascota `json:"reportes"`
		QueHacer string           `json:"que_hacer"`
	}
)

func (sv *servidor) registrarServicios(s *mcp.Server) {
	b := sv.b
	c := b.Capacidades()

	if a, ok := b.(ConAvisos); ok {
		agregar(sv, s, &mcp.Tool{Name: HAvisos, Title: "Avisos vigentes",
			Description: "Avisos vigentes del organismo: cortes programados, obras, eventos, alertas y cambios de recolección, con zona, vigencia y fuente. " +
				"Filtrá por zona para ver solo lo que afecta al vecino.", Annotations: soloLectura},
			func(ctx context.Context, in inAvisosFiltro) (outAvisos, error) {
				zona, err := dominio.Linea("zona", in.Zona, false, dominio.MaxDireccion)
				if err != nil {
					return outAvisos{}, err
				}
				tipo, err := dominio.Linea("tipo", in.Tipo, false, 40)
				if err != nil {
					return outAvisos{}, err
				}
				l, err := a.AvisosVigentes(ctx)
				return outAvisos{Avisos: nn(FiltrarAvisos(l, zona, tipo))}, err
			})
	}

	if inf, ok := b.(ConInformacion); ok {
		agregar(sv, s, &mcp.Tool{Name: HDondeHago, Title: "¿Dónde lo hago?",
			Description: "Dice en qué oficina se hace algo (dirección, horario, teléfono, accesibilidad) y qué trámites tienen que ver. No pide datos del vecino.", Annotations: soloLectura},
			func(ctx context.Context, in inConsulta) (DondeSeHace, error) {
				q, err := dominio.Linea("consulta", in.Consulta, true, dominio.MaxBusqueda)
				if err != nil {
					return DondeSeHace{}, err
				}
				r, err := inf.DondeHago(ctx, q)
				r.Oficinas = nn(r.Oficinas)
				return r, err
			})
		agregar(sv, s, &mcp.Tool{Name: HContactoArea, Title: "Contacto de un área",
			Description: "Oficinas, horarios y teléfonos de un área del organismo. Sin área: teléfonos de emergencia y guardias, y la lista de áreas.", Annotations: soloLectura},
			func(ctx context.Context, in inArea) (ContactoArea, error) {
				area, err := dominio.Linea("area", in.Area, false, dominio.MaxNombre)
				if err != nil {
					return ContactoArea{}, err
				}
				r, err := inf.ContactoDeArea(ctx, area)
				r.Oficinas, r.Telefonos = nn(r.Oficinas), nn(r.Telefonos)
				return r, err
			})
		agregar(sv, s, &mcp.Tool{Name: HFarmacias, Title: "Farmacias de turno",
			Description: "Farmacias de turno en una fecha (por defecto, ahora), con dirección, teléfono y horario del turno.", Annotations: soloLectura},
			func(ctx context.Context, in inFarmacias) (outFarmacias, error) {
				fecha, err := dominio.NormalizarFecha("fecha", in.Fecha)
				if err != nil {
					return outFarmacias{}, err
				}
				loc, err := dominio.Linea("localidad", in.Localidad, false, dominio.MaxNombre)
				if err != nil {
					return outFarmacias{}, err
				}
				l, err := inf.FarmaciasDeTurno(ctx, fecha, loc)
				out := outFarmacias{Fecha: fecha, Farmacias: nn(l)}
				if len(l) > 0 && fecha == "" {
					out.Fecha = l[0].Fecha
				}
				if err == nil && len(l) == 0 {
					out.QueHacer = "No hay farmacias de turno cargadas para esa fecha o localidad. No inventes una: dale al vecino el teléfono de emergencias de contacto_de_area."
				}
				return out, err
			})
		agregar(sv, s, &mcp.Tool{Name: HRecoleccion, Title: "¿Qué día pasa la basura?",
			Description: "Días y horarios de recolección por tipo de residuo para una dirección o barrio, las próximas pasadas (con los cambios por feriado) y los avisos de la zona.", Annotations: soloLectura},
			func(ctx context.Context, in inRecoleccion) (Recoleccion, error) {
				dir, err := dominio.Linea("direccion", in.Direccion, false, dominio.MaxDireccion)
				if err != nil {
					return Recoleccion{}, err
				}
				barrio, err := dominio.Linea("barrio", in.Barrio, false, dominio.MaxNombre)
				if err != nil {
					return Recoleccion{}, err
				}
				if dir == "" && barrio == "" {
					return Recoleccion{}, dominio.ErrInvalido("dato_faltante", "direccion", "hace falta la dirección o el barrio",
						"Preguntale al vecino la calle y la altura, o el barrio.")
				}
				r, err := inf.Recoleccion(ctx, dir, barrio)
				r.Horarios, r.Proximas = nn(r.Horarios), nn(r.Proximas)
				return r, err
			})
	}

	if ra, ok := b.(ConReclamosAvanzados); ok && c.Reclamos {
		agregar(sv, s, &mcp.Tool{Name: HSumarseReclamo, Title: "Sumarse a un reclamo",
			Description: "Suma al vecino a un reclamo abierto que ya existe (el mismo problema), en lugar de cargar uno duplicado. En dos pasos, con token_confirmacion.", Annotations: escritura},
			func(ctx context.Context, in inSumarse) (outReclamo, error) { return sv.sumarse(ctx, ra, in) })
		agregar(sv, s, &mcp.Tool{Name: HReabrirReclamo, Title: "Reabrir un reclamo",
			Description: "Reabre un reclamo resuelto o rechazado dentro de los 15 días, con el motivo y la clave de seguimiento (o el DNI del titular). En dos pasos, con token_confirmacion.", Annotations: escritura},
			func(ctx context.Context, in inReabrir) (outReclamo, error) { return sv.reabrir(ctx, ra, in) })
		agregar(sv, s, &mcp.Tool{Name: HCalificarReclamo, Title: "Calificar la atención de un reclamo",
			Description: "Califica de 1 a 5 cómo se resolvió un reclamo cerrado, una sola vez, con la clave de seguimiento (o el DNI del titular). En dos pasos, con token_confirmacion.", Annotations: escritura},
			func(ctx context.Context, in inCalificar) (outReclamo, error) { return sv.calificar(ctx, ra, in) })
	}

	if ta, ok := b.(ConTurnosAvanzados); ok && c.Turnos {
		agregar(sv, s, &mcp.Tool{Name: HConsultarTurno, Title: "Ver un turno",
			Description: "Estado de un turno con su código y la clave de seguimiento (o el DNI): cuándo, dónde, qué llevar, para quién y hasta cuándo se puede cancelar.", Annotations: soloLectura},
			func(ctx context.Context, in inTurnoCodigo) (Turno, error) { return sv.consultarTurno(ctx, ta, in) })
		agregar(sv, s, &mcp.Tool{Name: HReprogramarTurno, Title: "Cambiar el horario de un turno",
			Description: "Mueve un turno a otro horario libre del mismo servicio, sin perder el lugar si el nuevo no está disponible (es atómico). En dos pasos, con token_confirmacion.", Annotations: escritura},
			func(ctx context.Context, in inReprogramar) (outTurno, error) { return sv.reprogramar(ctx, ta, in) })
		agregar(sv, s, &mcp.Tool{Name: HBuscarTurnos, Title: "Buscar turnos que le sirvan",
			Description: "Busca los primeros turnos libres que le sirven al vecino: mañana o tarde, días de la semana, desde una fecha. Cada cupo trae la fecha en palabras.", Annotations: soloLectura},
			sv.buscarTurnos)
	}

	if ea, ok := b.(ConExpedientesAvanzados); ok && c.Expedientes {
		agregar(sv, s, &mcp.Tool{Name: HResponderObs, Title: "Responder una observación",
			Description: "Responde la observación pendiente de un expediente con texto y enlaces a documentos; el expediente vuelve a revisión. Con la clave de seguimiento o el DNI del titular. En dos pasos, con token_confirmacion.", Annotations: escritura},
			func(ctx context.Context, in inResponder) (outExpediente, error) {
				return sv.responderObservacion(ctx, ea, in)
			})
	}

	if m, ok := b.(ConMascotas); ok {
		agregar(sv, s, &mcp.Tool{Name: HRegistrarMascota, Title: "Registrar una mascota",
			Description: "Registra un perro o gato a nombre del vecino (especie, nombre, raza, castrada, antirrábica, chip). En dos pasos, con token_confirmacion.", Annotations: escritura},
			func(ctx context.Context, in inMascota) (outMascota, error) { return sv.registrarMascota(ctx, m, in) })
		agregar(sv, s, &mcp.Tool{Name: HMascotaPerdida, Title: "Avisar que se perdió una mascota",
			Description: "Publica una mascota perdida en la búsqueda pública. El contacto se muestra solo si el vecino lo autoriza (mostrar_contacto). En dos pasos, con token_confirmacion.", Annotations: escritura},
			func(ctx context.Context, in inReporte) (outReporte, error) {
				return sv.reportarMascota(ctx, m, ReportePerdida, in)
			})
		agregar(sv, s, &mcp.Tool{Name: HMascotaHallada, Title: "Avisar que se encontró una mascota",
			Description: "Publica una mascota encontrada en la búsqueda pública. El contacto se muestra solo si el vecino lo autoriza (mostrar_contacto). En dos pasos, con token_confirmacion.", Annotations: escritura},
			func(ctx context.Context, in inReporte) (outReporte, error) {
				return sv.reportarMascota(ctx, m, ReporteEncontrada, in)
			})
		agregar(sv, s, &mcp.Tool{Name: HBuscarPerdidas, Title: "Buscar mascotas perdidas",
			Description: "Busca mascotas perdidas o encontradas por especie, zona o señas. Es público: no trae DNI ni direcciones, y el contacto solo si quien reportó lo autorizó.", Annotations: soloLectura},
			func(ctx context.Context, in FiltroMascotas) (outPerdidas, error) {
				f, err := in.normalizar()
				if err != nil {
					return outPerdidas{}, err
				}
				l, err := m.BuscarMascotasPerdidas(ctx, f)
				q := "Si alguna coincide, contale al vecino cómo contactar (campo como_contactar). No le pidas datos de terceros ni publiques direcciones."
				if err == nil && len(l) == 0 {
					q = "No hay reportes que coincidan. Si el vecino perdió o encontró una mascota, ofrecele reportarla."
				}
				return outPerdidas{Reportes: nn(l), QueHacer: q}, err
			})
	}
}

// FiltrarAvisos deja los avisos de una zona (o generales, sin zona) y de un
// tipo. Zona y tipo vacíos no filtran.
func FiltrarAvisos(l []Aviso, zona, tipo string) []Aviso {
	z, t := dominio.Plegar(zona), dominio.Plegar(tipo)
	var out []Aviso
	for _, a := range l {
		if t != "" && dominio.Plegar(a.Tipo) != t {
			continue
		}
		if z != "" && a.Zona != "" {
			az := dominio.Plegar(a.Zona)
			if !strings.Contains(az, z) && !strings.Contains(z, az) && !dominio.Coinciden(az, z) {
				continue
			}
		}
		out = append(out, a)
	}
	return out
}

func (f FiltroMascotas) normalizar() (FiltroMascotas, error) {
	var err error
	if f.Tipo, err = dominio.NormalizarOpcion("tipo", f.Tipo, []string{ReportePerdida, ReporteEncontrada}); err != nil {
		return f, err
	}
	if f.Especie, err = dominio.NormalizarOpcion("especie", f.Especie, EspeciesMascota); err != nil {
		return f, err
	}
	if f.Zona, err = dominio.Linea("zona", f.Zona, false, dominio.MaxDireccion); err != nil {
		return f, err
	}
	f.Texto, err = dominio.Linea("texto", f.Texto, false, dominio.MaxBusqueda)
	return f, err
}

// credencialObligatoria normaliza clave o DNI y exige al menos uno.
func credencialObligatoria(clave, dni, que string) (Credencial, error) {
	cred, err := NormalizarCredencial(clave, dni)
	if err != nil {
		return cred, err
	}
	if cred.Vacia() {
		return cred, dominio.ErrInvalido("credencial_faltante", "clave_seguimiento", "para "+que+" hace falta la clave de seguimiento o el DNI del titular",
			"Pedile al vecino la clave de seguimiento que recibió (o el DNI con el que hizo la gestión).")
	}
	return cred, nil
}

// ---- Reclamos ----

// extrasReclamo completa la vista previa de crear_reclamo con lo de
// reclamos_avanzados: derivación, plazo, fotos y reclamos parecidos.
func (sv *servidor) extrasReclamo(ctx context.Context, n *NuevoReclamo, cat Categoria) ([]ReclamoSimilar, string, error) {
	if d := cat.DerivaA; d != nil {
		que := fmt.Sprintf("No cargues el reclamo: «%s» lo atiende %s", siVacio(cat.Nombre, cat.ID), d.Organismo)
		if d.Contacto != "" {
			que += ". Contacto: " + d.Contacto
		}
		if d.Motivo != "" {
			que += ". " + d.Motivo
		}
		return nil, "", dominio.ErrRegla("reclamo_derivado", "categoria",
			fmt.Sprintf("los reclamos de «%s» no los atiende este organismo sino %s", siVacio(cat.Nombre, cat.ID), d.Organismo), que+". Explicáselo al vecino.")
	}
	n.Canal = "asistente"
	ra, ok := sv.b.(ConReclamosAvanzados)
	if !ok {
		if len(n.Fotos) > 0 {
			return nil, "", dominio.ErrRegla("fotos_no_soportadas", "fotos", "este organismo no recibe fotos por este canal",
				"Cargá el reclamo sin fotos y contale al vecino que puede llevarlas a la oficina.")
		}
		return nil, "", nil
	}
	var extra []string
	if len(n.Fotos) > 0 {
		extra = append(extra, fmt.Sprintf("Con %d foto(s).", len(n.Fotos)))
	}
	if cat.PlazoDiasHabiles > 0 {
		extra = append(extra, fmt.Sprintf("El área se compromete a resolverlo en %d días hábiles.", cat.PlazoDiasHabiles))
	}
	if n.Vecino.AceptaAvisos {
		extra = append(extra, "Le avisamos los cambios de estado a "+siVacio(n.Vecino.Email, n.Vecino.Telefono)+".")
	}
	sim, err := ra.ReclamosSimilares(ctx, *n)
	if err != nil {
		return nil, "", err
	}
	if len(sim) > 0 {
		extra = append(extra, fmt.Sprintf("Ojo: ya hay %d reclamo(s) abierto(s) parecido(s) cerca (%s). Si es el mismo problema, conviene sumarse con sumarse_a_reclamo en lugar de cargar otro.",
			len(sim), sim[0].Numero))
	}
	return sim, strings.Join(extra, " "), nil
}

func (sv *servidor) sumarse(ctx context.Context, ra ConReclamosAvanzados, in inSumarse) (outReclamo, error) {
	numero, err := dominio.ID("numero", in.Numero, HCrearReclamo)
	if err != nil {
		return outReclamo{}, err
	}
	v, err := in.Vecino.Normalizar(false)
	if err != nil {
		return outReclamo{}, err
	}
	if v.DNI == "" && v.Email == "" && v.Telefono == "" {
		return outReclamo{}, dominio.ErrInvalido("contacto_faltante", "vecino.dni", "para sumarse hace falta el DNI, un email o un teléfono",
			"Pedile al vecino su DNI o un contacto: así no se lo cuenta dos veces y, si quiere, le avisamos los cambios.")
	}
	clave, err := normalizarClaveIdem(in.ClaveIdempotencia)
	if err != nil {
		return outReclamo{}, err
	}
	firmado := struct {
		Numero string `json:"numero"`
		Vecino Vecino `json:"vecino"`
	}{numero, v}
	if in.TokenConfirmacion == "" {
		r, err := ra.SumarseAReclamo(ctx, numero, v, false)
		if err != nil {
			return outReclamo{}, err
		}
		resumen := fmt.Sprintf("Te vas a sumar al reclamo %s de «%s» (estado: %s, %d vecino(s) ya sumados). No se carga un reclamo nuevo.",
			r.Numero, r.Categoria, r.Estado, r.Adherentes)
		if v.AceptaAvisos {
			resumen += " Te avisamos los cambios a " + siVacio(v.Email, v.Telefono) + "."
		}
		return outReclamo{Confirmacion: sv.pedirConfirmacion(HSumarseReclamo, firmado, resumen, in.Confirmado)}, nil
	}
	var out outReclamo
	if hecho, err := sv.autorizar(ctx, HSumarseReclamo, firmado, in.TokenConfirmacion, clave, &out); err != nil || hecho {
		return out, err
	}
	r, err := ra.SumarseAReclamo(ctx, numero, v, true)
	if err != nil {
		return outReclamo{}, err
	}
	r = Publico(r)
	out = outReclamo{Confirmacion: Confirmacion{Resumen: fmt.Sprintf("Listo: el vecino quedó sumado al reclamo %s. Lo puede seguir con ese número.", r.Numero)}, Reclamo: &r}
	sv.idem.guardar(HSumarseReclamo, clave, dominio.Huella(firmado), out)
	return out, nil
}

func (sv *servidor) reabrir(ctx context.Context, ra ConReclamosAvanzados, in inReabrir) (outReclamo, error) {
	numero, err := dominio.ID("numero", in.Numero, "")
	if err != nil {
		return outReclamo{}, err
	}
	cred, err := credencialObligatoria(in.ClaveSeguimiento, in.DNI, "reabrir un reclamo")
	if err != nil {
		return outReclamo{}, err
	}
	motivo, err := dominio.Parrafo("motivo", in.Motivo, true, dominio.MaxDetalle)
	if err != nil {
		return outReclamo{}, err
	}
	clave, err := normalizarClaveIdem(in.ClaveIdempotencia)
	if err != nil {
		return outReclamo{}, err
	}
	firmado := struct {
		Numero     string     `json:"numero"`
		Credencial Credencial `json:"credencial"`
		Motivo     string     `json:"motivo"`
	}{numero, cred, motivo}
	recurso := "reclamo:" + numero
	if in.TokenConfirmacion == "" {
		if err := sv.antesDeIntentar(recurso); err != nil {
			return outReclamo{}, err
		}
		r, err := ra.ReabrirReclamo(ctx, numero, cred, motivo, false)
		sv.despuesDeIntentar(recurso, err)
		if err != nil {
			return outReclamo{}, err
		}
		resumen := fmt.Sprintf("Vas a reabrir el reclamo %s de «%s» (hoy %s) con este motivo: «%s». Vuelve al área para que lo revise.",
			r.Numero, r.Categoria, r.Estado, motivo)
		return outReclamo{Confirmacion: sv.pedirConfirmacion(HReabrirReclamo, firmado, resumen, in.Confirmado)}, nil
	}
	var out outReclamo
	if hecho, err := sv.autorizar(ctx, HReabrirReclamo, firmado, in.TokenConfirmacion, clave, &out); err != nil || hecho {
		return out, err
	}
	if err := sv.antesDeIntentar(recurso); err != nil {
		return outReclamo{}, err
	}
	r, err := ra.ReabrirReclamo(ctx, numero, cred, motivo, true)
	sv.despuesDeIntentar(recurso, err)
	if err != nil {
		return outReclamo{}, err
	}
	out = outReclamo{Confirmacion: Confirmacion{Resumen: "Reclamo " + r.Numero + " reabierto: volvió al área."}, Reclamo: &r}
	sv.idem.guardar(HReabrirReclamo, clave, dominio.Huella(firmado), out)
	return out, nil
}

func (sv *servidor) calificar(ctx context.Context, ra ConReclamosAvanzados, in inCalificar) (outReclamo, error) {
	numero, err := dominio.ID("numero", in.Numero, "")
	if err != nil {
		return outReclamo{}, err
	}
	cred, err := credencialObligatoria(in.ClaveSeguimiento, in.DNI, "calificar un reclamo")
	if err != nil {
		return outReclamo{}, err
	}
	if in.Puntaje < 1 || in.Puntaje > 5 {
		return outReclamo{}, dominio.ErrInvalido("puntaje_invalido", "puntaje", "el puntaje va de 1 a 5",
			"Preguntale al vecino del 1 (muy mal) al 5 (muy bien) cómo se resolvió.")
	}
	comentario, err := dominio.Parrafo("comentario", in.Comentario, false, dominio.MaxDetalle)
	if err != nil {
		return outReclamo{}, err
	}
	clave, err := normalizarClaveIdem(in.ClaveIdempotencia)
	if err != nil {
		return outReclamo{}, err
	}
	firmado := struct {
		Numero     string     `json:"numero"`
		Credencial Credencial `json:"credencial"`
		Puntaje    int        `json:"puntaje"`
		Comentario string     `json:"comentario"`
	}{numero, cred, in.Puntaje, comentario}
	recurso := "reclamo:" + numero
	if in.TokenConfirmacion == "" {
		if err := sv.antesDeIntentar(recurso); err != nil {
			return outReclamo{}, err
		}
		r, err := ra.CalificarReclamo(ctx, numero, cred, in.Puntaje, comentario, false)
		sv.despuesDeIntentar(recurso, err)
		if err != nil {
			return outReclamo{}, err
		}
		resumen := fmt.Sprintf("Vas a calificar con %d de 5 cómo se resolvió el reclamo %s de «%s»", in.Puntaje, r.Numero, r.Categoria)
		if comentario != "" {
			resumen += ", con el comentario «" + comentario + "»"
		}
		resumen += ". Se califica una sola vez."
		return outReclamo{Confirmacion: sv.pedirConfirmacion(HCalificarReclamo, firmado, resumen, in.Confirmado)}, nil
	}
	var out outReclamo
	if hecho, err := sv.autorizar(ctx, HCalificarReclamo, firmado, in.TokenConfirmacion, clave, &out); err != nil || hecho {
		return out, err
	}
	if err := sv.antesDeIntentar(recurso); err != nil {
		return outReclamo{}, err
	}
	r, err := ra.CalificarReclamo(ctx, numero, cred, in.Puntaje, comentario, true)
	sv.despuesDeIntentar(recurso, err)
	if err != nil {
		return outReclamo{}, err
	}
	out = outReclamo{Confirmacion: Confirmacion{Resumen: "Gracias: la calificación quedó registrada."}, Reclamo: &r}
	sv.idem.guardar(HCalificarReclamo, clave, dominio.Huella(firmado), out)
	return out, nil
}

// ---- Turnos ----

// extrasReserva valida lo de turnos_avanzados en la vista previa de
// reservar_turno y arma su parte del resumen.
func (sv *servidor) extrasReserva(n NuevaReserva, serv ServicioTurno) (string, error) {
	_, avanzado := sv.b.(ConTurnosAvanzados)
	if !avanzado && (n.Para != nil || n.Accesibilidad != "") {
		return "", dominio.ErrRegla("dato_no_soportado", "para", "este organismo no toma turnos para terceros ni pedidos de accesibilidad por este canal",
			"Reservá a nombre de quien va al turno, sin para ni accesibilidad, y sugerile al vecino llamar a la oficina por lo que necesita.")
	}
	if n.Para != nil && len(serv.Para) > 0 && !slices.Contains(serv.Para, n.Para.Tipo) {
		return "", dominio.ErrRegla("para_no_admitido", "para.tipo",
			fmt.Sprintf("en «%s» no se sacan turnos para %s", serv.Nombre, n.Para.Tipo),
			"Revisá para quién es el turno: este servicio atiende "+strings.Join(serv.Para, ", ")+".")
	}
	var extra []string
	if t := n.Para.Texto(); t != "" {
		extra = append(extra, "Es para "+t+".")
	}
	if n.Accesibilidad != "" {
		extra = append(extra, "Se avisa a la oficina que necesita: "+n.Accesibilidad+".")
	}
	if len(serv.QueLlevar) > 0 {
		extra = append(extra, "Tiene que llevar: "+strings.Join(serv.QueLlevar, "; ")+".")
	}
	if serv.CancelarHastaHoras > 0 {
		extra = append(extra, fmt.Sprintf("Se puede cancelar o cambiar hasta %d horas antes; si falta sin avisar 3 veces en 6 meses, no puede sacar turnos online por 30 días.", serv.CancelarHastaHoras))
	}
	if n.Vecino.AceptaAvisos {
		extra = append(extra, "Le avisamos cambios a "+siVacio(n.Vecino.Email, n.Vecino.Telefono)+".")
	}
	return strings.Join(extra, " "), nil
}

func (sv *servidor) consultarTurno(ctx context.Context, ta ConTurnosAvanzados, in inTurnoCodigo) (Turno, error) {
	codigo, err := dominio.ID("codigo", in.Codigo, "")
	if err != nil {
		return Turno{}, err
	}
	cred, err := credencialObligatoria(in.ClaveSeguimiento, in.DNI, "ver un turno")
	if err != nil {
		return Turno{}, err
	}
	recurso := "turno:" + codigo
	if err := sv.antesDeIntentar(recurso); err != nil {
		return Turno{}, err
	}
	t, err := ta.ConsultarTurnoTitular(ctx, codigo, cred)
	sv.despuesDeIntentar(recurso, err)
	if t.Texto == "" {
		t.Texto = textoFecha(t.Inicio)
	}
	return t, err
}

func (sv *servidor) reprogramar(ctx context.Context, ta ConTurnosAvanzados, in inReprogramar) (outTurno, error) {
	codigo, err := dominio.ID("codigo", in.Codigo, "")
	if err != nil {
		return outTurno{}, err
	}
	cred, err := credencialObligatoria(in.ClaveSeguimiento, in.DNI, "cambiar un turno")
	if err != nil {
		return outTurno{}, err
	}
	nuevo, err := dominio.Linea("nuevo_inicio", in.NuevoInicio, true, 40)
	if err != nil {
		return outTurno{}, dominio.Como(err).Con(HBuscarTurnos)
	}
	clave, err := normalizarClaveIdem(in.ClaveIdempotencia)
	if err != nil {
		return outTurno{}, err
	}
	firmado := struct {
		Codigo      string     `json:"codigo"`
		Credencial  Credencial `json:"credencial"`
		NuevoInicio string     `json:"nuevo_inicio"`
	}{codigo, cred, nuevo}
	recurso := "turno:" + codigo
	if in.TokenConfirmacion == "" {
		if err := sv.antesDeIntentar(recurso); err != nil {
			return outTurno{}, err
		}
		actual, err := ta.ConsultarTurnoTitular(ctx, codigo, cred)
		sv.despuesDeIntentar(recurso, err)
		if err != nil {
			return outTurno{}, err
		}
		t, err := ta.ReprogramarTurno(ctx, codigo, cred, nuevo, false)
		if err != nil {
			return outTurno{}, err
		}
		resumen := fmt.Sprintf("Vas a cambiar el turno de «%s» del %s al %s. Si el horario nuevo se ocupa antes de confirmar, el turno queda como estaba.",
			actual.Servicio, siVacio(actual.Texto, textoFecha(actual.Inicio)), siVacio(t.Texto, textoFecha(t.Inicio)))
		return outTurno{Confirmacion: sv.pedirConfirmacion(HReprogramarTurno, firmado, resumen, in.Confirmado)}, nil
	}
	var out outTurno
	if hecho, err := sv.autorizar(ctx, HReprogramarTurno, firmado, in.TokenConfirmacion, clave, &out); err != nil || hecho {
		return out, err
	}
	if err := sv.antesDeIntentar(recurso); err != nil {
		return outTurno{}, err
	}
	t, err := ta.ReprogramarTurno(ctx, codigo, cred, nuevo, true)
	sv.despuesDeIntentar(recurso, err)
	if err != nil {
		return outTurno{}, err
	}
	if t.Texto == "" {
		t.Texto = textoFecha(t.Inicio)
	}
	out = outTurno{Confirmacion: Confirmacion{Resumen: "Turno cambiado al " + t.Texto + ". El código y la clave siguen siendo los mismos."}, Turno: &t}
	sv.idem.guardar(HReprogramarTurno, clave, dominio.Huella(firmado), out)
	return out, nil
}

// buscarTurnos recorre la agenda desde la fecha pedida, de a dos semanas y
// hasta dos meses, y se queda con los cupos de la franja y los días que le
// sirven al vecino.
func (sv *servidor) buscarTurnos(ctx context.Context, in PreferenciasTurno) (outCuposBuscados, error) {
	id, err := dominio.ID("servicio_id", in.ServicioID, HServicios)
	if err != nil {
		return outCuposBuscados{}, err
	}
	franja := dominio.Plegar(in.Franja)
	switch franja {
	case "", "manana", "tarde":
	default:
		return outCuposBuscados{}, dominio.ErrInvalido("franja_invalida", "franja", "franja tiene que ser manana, tarde o vacía",
			"Preguntale al vecino si le sirve a la mañana o a la tarde.")
	}
	desde, err := dominio.NormalizarFecha("desde", in.Desde)
	if err != nil {
		return outCuposBuscados{}, err
	}
	dias := map[time.Weekday]bool{}
	for _, d := range in.Dias {
		w, ok := dominio.DiaSemana(d)
		if !ok {
			return outCuposBuscados{}, dominio.ErrInvalido("dia_invalido", "dias", fmt.Sprintf("%q no es un día de la semana", d),
				"Mandá los días en palabras: lunes, martes, miércoles, jueves, viernes o sábado.")
		}
		dias[w] = true
	}
	limite := in.Limite
	if limite <= 0 {
		limite = 5
	}
	limite = min(limite, 10)
	d0 := time.Now()
	if r, ok := sv.b.(ConReloj); ok {
		d0 = r.Ahora()
	}
	if desde != "" {
		d0, _ = time.Parse(time.DateOnly, desde)
	}
	out := outCuposBuscados{Cupos: []Cupo{}}
	for i := 0; i < 4 && len(out.Cupos) < limite; i++ {
		a := d0.AddDate(0, 0, 15*i)
		l, err := sv.b.TurnosDisponibles(ctx, id, a.Format(time.DateOnly), a.AddDate(0, 0, 14).Format(time.DateOnly))
		if err != nil {
			return outCuposBuscados{}, err
		}
		for _, c := range l {
			t, err := time.Parse("2006-01-02T15:04", c.Inicio)
			if err != nil || c.Libres <= 0 {
				continue
			}
			if (franja == "manana" && t.Hour() >= 12) || (franja == "tarde" && t.Hour() < 12) || (len(dias) > 0 && !dias[t.Weekday()]) {
				continue
			}
			if c.Texto == "" {
				c.Texto = dominio.FechaEnPalabras(t)
			}
			out.Cupos = append(out.Cupos, c)
			if len(out.Cupos) == limite {
				break
			}
		}
	}
	if len(out.Cupos) == 0 {
		out.QueHacer = "No hay turnos con esas preferencias en los próximos dos meses. Preguntale al vecino si le sirve otra franja u otros días."
	} else {
		out.QueHacer = "Leele las opciones al vecino (campo texto). Para reservar, usá reservar_turno copiando inicio tal cual."
	}
	return out, nil
}

// ---- Expedientes ----

func (sv *servidor) responderObservacion(ctx context.Context, ea ConExpedientesAvanzados, in inResponder) (outExpediente, error) {
	numero, err := dominio.ID("numero", in.Numero, "")
	if err != nil {
		return outExpediente{}, err
	}
	cred, err := credencialObligatoria(in.ClaveSeguimiento, in.DNI, "responder una observación")
	if err != nil {
		return outExpediente{}, err
	}
	texto, err := dominio.Parrafo("texto", in.Texto, true, dominio.MaxDescripcion)
	if err != nil {
		return outExpediente{}, err
	}
	adj, err := dominio.NormalizarURLs("adjuntos", in.Adjuntos, MaxAdjuntos)
	if err != nil {
		return outExpediente{}, err
	}
	clave, err := normalizarClaveIdem(in.ClaveIdempotencia)
	if err != nil {
		return outExpediente{}, err
	}
	firmado := struct {
		Numero     string     `json:"numero"`
		Credencial Credencial `json:"credencial"`
		Texto      string     `json:"texto"`
		Adjuntos   []string   `json:"adjuntos"`
	}{numero, cred, texto, adj}
	recurso := "expediente:" + numero
	if in.TokenConfirmacion == "" {
		if err := sv.antesDeIntentar(recurso); err != nil {
			return outExpediente{}, err
		}
		e, err := ea.ResponderObservacion(ctx, numero, cred, texto, adj, false)
		sv.despuesDeIntentar(recurso, err)
		if err != nil {
			return outExpediente{}, err
		}
		obs := ""
		for _, o := range e.Observaciones {
			if o.Respondida == "" {
				obs = o.Texto
			}
		}
		resumen := fmt.Sprintf("Vas a responder la observación del expediente %s (%s): «%s». Respuesta: «%s».", e.Numero, e.Tramite, obs, texto)
		if len(adj) > 0 {
			resumen += fmt.Sprintf(" Con %d enlace(s) adjunto(s).", len(adj))
		}
		resumen += " El expediente vuelve a revisión."
		return outExpediente{Confirmacion: sv.pedirConfirmacion(HResponderObs, firmado, resumen, in.Confirmado)}, nil
	}
	var out outExpediente
	if hecho, err := sv.autorizar(ctx, HResponderObs, firmado, in.TokenConfirmacion, clave, &out); err != nil || hecho {
		return out, err
	}
	if err := sv.antesDeIntentar(recurso); err != nil {
		return outExpediente{}, err
	}
	e, err := ea.ResponderObservacion(ctx, numero, cred, texto, adj, true)
	sv.despuesDeIntentar(recurso, err)
	if err != nil {
		return outExpediente{}, err
	}
	out = outExpediente{Confirmacion: Confirmacion{Resumen: "Respuesta enviada: el expediente " + e.Numero + " volvió a revisión."}, Expediente: &e}
	sv.idem.guardar(HResponderObs, clave, dominio.Huella(firmado), out)
	return out, nil
}

// ---- Mascotas ----

func (sv *servidor) registrarMascota(ctx context.Context, m ConMascotas, in inMascota) (outMascota, error) {
	n, err := in.NuevaMascota.Normalizar()
	if err != nil {
		return outMascota{}, err
	}
	clave := n.ClaveIdempotencia
	firmado := n
	firmado.ClaveIdempotencia = ""
	if in.TokenConfirmacion == "" {
		if _, err := m.RegistrarMascota(ctx, n, false); err != nil {
			return outMascota{}, err
		}
		resumen := fmt.Sprintf("Vas a registrar a %s (%s", n.Nombre, n.Especie)
		if n.Raza != "" {
			resumen += ", " + n.Raza
		}
		resumen += fmt.Sprintf(") a nombre de %s (DNI %s). Castrada: %s.", n.Vecino.Nombre, dominio.EnmascararDNI(n.Vecino.DNI), siNo(n.Castrada))
		if n.Antirrabica != "" {
			resumen += " Última antirrábica: " + n.Antirrabica + "."
		}
		if n.Chip != "" {
			resumen += " Chip " + n.Chip + "."
		}
		return outMascota{Confirmacion: sv.pedirConfirmacion(HRegistrarMascota, firmado, resumen, in.Confirmado)}, nil
	}
	var out outMascota
	if hecho, err := sv.autorizar(ctx, HRegistrarMascota, firmado, in.TokenConfirmacion, clave, &out); err != nil || hecho {
		return out, err
	}
	r, err := m.RegistrarMascota(ctx, n, true)
	if err != nil {
		return outMascota{}, err
	}
	out = outMascota{Confirmacion: Confirmacion{Resumen: "Mascota registrada con el id " + r.ID + "." + textoGuardar(r.ClaveSeguimiento)}, Mascota: &r}
	sv.idem.guardar(HRegistrarMascota, clave, dominio.Huella(firmado), out)
	return out, nil
}

func (sv *servidor) reportarMascota(ctx context.Context, m ConMascotas, tipo string, in inReporte) (outReporte, error) {
	in.NuevoReporteMascota.Tipo = tipo
	n, err := in.NuevoReporteMascota.Normalizar()
	if err != nil {
		return outReporte{}, err
	}
	herramienta := HMascotaPerdida
	if tipo == ReporteEncontrada {
		herramienta = HMascotaHallada
	}
	clave := n.ClaveIdempotencia
	firmado := struct {
		Tipo    string              `json:"tipo"`
		Reporte NuevoReporteMascota `json:"reporte"`
	}{tipo, n}
	firmado.Reporte.ClaveIdempotencia = ""
	if in.TokenConfirmacion == "" {
		r, err := m.ReportarMascota(ctx, n, false)
		if err != nil {
			return outReporte{}, err
		}
		que := "perdida"
		if tipo == ReporteEncontrada {
			que = "encontrada"
		}
		resumen := fmt.Sprintf("Vas a publicar como %s: %s", que, r.Especie)
		if r.Nombre != "" {
			resumen += " «" + r.Nombre + "»"
		}
		if r.Color != "" {
			resumen += ", " + r.Color
		}
		resumen += fmt.Sprintf(", zona %s, el %s.", r.Zona, r.Fecha)
		if n.MostrarContacto {
			resumen += " Tu contacto (" + strings.TrimSpace(n.Contacto.Nombre+" "+siVacio(n.Contacto.Telefono, n.Contacto.Email)) + ") se va a ver en la búsqueda pública."
		} else {
			resumen += " Tu contacto NO se publica: quien la reconozca avisa al organismo con el número del reporte."
		}
		return outReporte{Confirmacion: sv.pedirConfirmacion(herramienta, firmado, resumen, in.Confirmado)}, nil
	}
	var out outReporte
	if hecho, err := sv.autorizar(ctx, herramienta, firmado, in.TokenConfirmacion, clave, &out); err != nil || hecho {
		return out, err
	}
	r, err := m.ReportarMascota(ctx, n, true)
	if err != nil {
		return outReporte{}, err
	}
	out = outReporte{Confirmacion: Confirmacion{Resumen: "Reporte publicado con el número " + r.Numero + "." + textoGuardar(r.ClaveSeguimiento)}, Reporte: &r}
	sv.idem.guardar(herramienta, clave, dominio.Huella(firmado), out)
	return out, nil
}

func siNo(b bool) string {
	if b {
		return "sí"
	}
	return "no"
}
