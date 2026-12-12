package adaptador

import (
	"context"
	"encoding/json"
	"net/http"

	"openmuni/internal/dominio"
	"openmuni/internal/perfil"
)

// Backend implementa perfil.Backend sobre un conector: así el sistema viejo
// del municipio habla el mismo idioma que la plataforma OpenMuni.
type Backend struct {
	c *Conector
	m *Motor
}

// Nuevo arma el backend de un conector ya validado.
func Nuevo(c *Conector, cliente *http.Client) (*Backend, error) {
	m, err := NuevoMotor(c, cliente)
	if err != nil {
		return nil, err
	}
	return &Backend{c: c, m: m}, nil
}

// Cerrar libera las fuentes.
func (b *Backend) Cerrar() { b.m.Cerrar() }

// Capacidades se deducen de las operaciones que el conector define.
func (b *Backend) Capacidades() perfil.Capacidades {
	return perfil.Capacidades{
		Tramites:        b.c.tiene(perfil.HBuscarTramites, "ver_tramite"),
		IniciarTramites: b.c.tiene(perfil.HIniciarTramite),
		Expedientes:     b.c.tiene("consultar_expediente"),
		Reclamos:        b.c.tiene("listar_categorias_reclamo", perfil.HCrearReclamo, "consultar_reclamo") || b.m.o311 != nil,
		Turnos:          b.c.tiene("listar_servicios_turnos", "turnos_disponibles", "reservar_turno", "cancelar_turno"),
	}
}

// a convierte cualquier valor a un mapa genérico (para usarlo de variables).
func a(v any) map[string]any {
	out := map[string]any{}
	bs, _ := json.Marshal(v)
	_ = json.Unmarshal(bs, &out)
	return out
}

// errSinConfirmar: el sistema aceptó un alta pero no devolvió qué creó. No
// es "no encontrado" (el alta pudo haberse hecho) y no conviene reintentarla.
var errSinConfirmar = &dominio.Error{Tipo: dominio.Conflicto, Codigo: "resultado_desconocido",
	Mensaje:  "el sistema del organismo no confirmó la operación",
	QueHacer: "No la repitas: puede haberse registrado igual. Dale al vecino el contacto que devuelve info_municipio para verificarlo."}

// uno ejecuta una operación que devuelve un objeto; si viene una lista, toma
// el primero. En un alta, una respuesta vacía es errSinConfirmar.
func (b *Backend) uno(ctx context.Context, op string, vars map[string]any, base map[string]any, dst any) error {
	return b.unoDe(ctx, op, vars, base, dst, false)
}

func (b *Backend) alta(ctx context.Context, op string, vars map[string]any, base map[string]any, dst any) error {
	return b.unoDe(ctx, op, vars, base, dst, true)
}

func (b *Backend) unoDe(ctx context.Context, op string, vars map[string]any, base map[string]any, dst any, esAlta bool) error {
	res, err := b.m.Ejecutar(ctx, op, vars)
	if err != nil {
		return err
	}
	vacio := perfil.ErrNoEncontrado
	if esAlta {
		vacio = errSinConfirmar
	}
	if l, ok := res.([]any); ok {
		if len(l) == 0 {
			return vacio
		}
		res = l[0]
	}
	obj, _ := res.(map[string]any)
	if len(obj) == 0 {
		return vacio
	}
	for k, v := range base { // lo que el sistema no devuelve, se completa con lo enviado
		if _, ok := obj[k]; !ok {
			obj[k] = v
		}
	}
	return llenar(obj, dst)
}

func (b *Backend) lista(ctx context.Context, op string, vars map[string]any, dst any) error {
	res, err := b.m.Ejecutar(ctx, op, vars)
	if err != nil {
		return err
	}
	switch x := res.(type) {
	case []any:
	case nil: // sin resultados: lista vacía, no un elemento fantasma
		res = []any{}
	case map[string]any:
		// Un objeto donde se esperaba una lista: si trae datos es un único
		// resultado; si está vacío, es un error del sistema con 200.
		if len(x) == 0 {
			return errRespuestaInesperada
		}
		res = []any{x}
	default:
		return errRespuestaInesperada
	}
	return llenar(res, dst)
}

func (b *Backend) Info(ctx context.Context) (perfil.Municipio, error) {
	m := b.c.Organismo
	if _, ok := b.c.Operaciones["info_municipio"]; ok {
		var extra perfil.Municipio
		if err := b.uno(ctx, "info_municipio", nil, nil, &extra); err == nil {
			for dst, src := range map[*string]string{&m.Telefono: extra.Telefono, &m.Direccion: extra.Direccion, &m.Horario: extra.Horario, &m.Sitio: extra.Sitio} {
				if src != "" {
					*dst = src
				}
			}
		}
	}
	m.Funciones = b.Capacidades().Lista()
	return m, nil
}

func (b *Backend) BuscarTramites(ctx context.Context, texto string) ([]perfil.TramiteResumen, error) {
	var l []perfil.TramiteResumen
	err := b.lista(ctx, perfil.HBuscarTramites, map[string]any{"texto": texto}, &l)
	return l, err
}

func (b *Backend) VerTramite(ctx context.Context, id string) (perfil.Tramite, error) {
	var t perfil.Tramite
	err := b.uno(ctx, "ver_tramite", map[string]any{"id": id}, map[string]any{"id": id}, &t)
	return t, err
}

func (b *Backend) IniciarTramite(ctx context.Context, in perfil.NuevoTramite) (perfil.Expediente, error) {
	var e perfil.Expediente
	err := b.alta(ctx, perfil.HIniciarTramite, a(in), map[string]any{"tramite": in.TramiteID, "titular": in.Vecino.Nombre}, &e)
	return e, err
}

func (b *Backend) ConsultarExpediente(ctx context.Context, numero, dni string) (perfil.Expediente, error) {
	var e perfil.Expediente
	err := b.uno(ctx, "consultar_expediente", map[string]any{"numero": numero, "dni": dni}, nil, &e)
	return e, err
}

func (b *Backend) CategoriasReclamo(ctx context.Context) ([]perfil.Categoria, error) {
	if b.m.o311 != nil {
		return b.categoriasOpen311(ctx)
	}
	var l []perfil.Categoria
	err := b.lista(ctx, "listar_categorias_reclamo", nil, &l)
	return l, err
}

func (b *Backend) CrearReclamo(ctx context.Context, in perfil.NuevoReclamo) (perfil.Reclamo, error) {
	if b.m.o311 != nil {
		return b.crearOpen311(ctx, in)
	}
	var r perfil.Reclamo
	v := a(in)
	delete(v, "vecino")
	err := b.alta(ctx, perfil.HCrearReclamo, a(in), v, &r)
	return r, err
}

func (b *Backend) ConsultarReclamo(ctx context.Context, numero string) (perfil.Reclamo, error) {
	if b.m.o311 != nil {
		return b.consultarOpen311(ctx, numero)
	}
	var r perfil.Reclamo
	err := b.uno(ctx, "consultar_reclamo", map[string]any{"numero": numero}, nil, &r)
	return r, err
}

func (b *Backend) ServiciosTurnos(ctx context.Context) ([]perfil.ServicioTurno, error) {
	var l []perfil.ServicioTurno
	err := b.lista(ctx, "listar_servicios_turnos", nil, &l)
	return l, err
}

func (b *Backend) TurnosDisponibles(ctx context.Context, servicioID, desde, hasta string) ([]perfil.Cupo, error) {
	var l []perfil.Cupo
	err := b.lista(ctx, "turnos_disponibles", map[string]any{"servicio_id": servicioID, "desde": desde, "hasta": hasta}, &l)
	return l, err
}

func (b *Backend) ReservarTurno(ctx context.Context, in perfil.NuevaReserva) (perfil.Turno, error) {
	var t perfil.Turno
	err := b.alta(ctx, "reservar_turno", a(in), map[string]any{"servicio_id": in.ServicioID, "inicio": in.Inicio, "nombre": in.Vecino.Nombre}, &t)
	return t, err
}

func (b *Backend) CancelarTurno(ctx context.Context, codigo, dni string) (perfil.Turno, error) {
	var t perfil.Turno
	err := b.uno(ctx, "cancelar_turno", map[string]any{"codigo": codigo, "dni": dni}, map[string]any{"codigo": codigo}, &t)
	return t, err
}

var _ perfil.Backend = (*Backend)(nil)
