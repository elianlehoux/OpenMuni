package plataforma

import (
	"context"
	"slices"
	"strconv"
	"strings"

	"openmuni/internal/dominio"
)

// Quién hace cada cosa en la gestión interna y qué puede hacer. Un actor es
// una persona (usuario del municipio, con sesión del panel o del asistente)
// o una integración (token de servicio). Los permisos salen del rol que la
// persona tiene en cada área; una integración trae sus permisos y áreas
// explícitos. El actor nunca sale del cuerpo del pedido: lo pone el
// middleware a partir de la cookie o del token.

// Roles de los usuarios del municipio.
const (
	RolAdministrador = "administrador" // todo, en todas las áreas; usuarios y auditoría
	RolJefeArea      = "jefe_area"     // todo lo de su área, asignar, aprobar y acciones masivas
	RolOperador      = "operador"      // atiende casos de su área
	RolCuadrilla     = "cuadrilla"     // solo las órdenes de su cuadrilla
	RolConsulta      = "consulta"      // lectura y tablero, sin datos personales (intendente, secretarios)
)

// Roles en orden de menor a mayor alcance.
var Roles = []string{RolConsulta, RolCuadrilla, RolOperador, RolJefeArea, RolAdministrador}

// TodasLasAreas es el área comodín de usuario_areas.
const TodasLasAreas = "*"

// Permiso es una operación de gestión.
type Permiso string

// Permisos de gestión.
const (
	PermVer         Permiso = "ver"          // bandeja y fichas del área
	PermVerContacto Permiso = "ver_contacto" // nombre, DNI, email y teléfono del vecino sin enmascarar
	PermGestionar   Permiso = "gestionar"    // estados, notas internas, respuestas al vecino, órdenes, pases
	PermRechazar    Permiso = "rechazar"     // rechazar reclamos
	PermCerrarOrden Permiso = "cerrar_orden" // cerrar órdenes de trabajo
	PermAsignar     Permiso = "asignar"      // asignar responsable a otra persona y prioridad
	PermAprobar     Permiso = "aprobar"      // aprobar o rechazar expedientes
	PermMasivo      Permiso = "masivo"       // acciones sobre varios casos y bloqueos de agenda
	PermAgenda      Permiso = "agenda"       // asistencia de turnos
	PermAvisos      Permiso = "avisos"       // avisos a la población
	PermAlta        Permiso = "alta"         // cargar casos en ventanilla o por teléfono
	PermTablero     Permiso = "tablero"      // indicadores
	PermExportar    Permiso = "exportar"     // descargar CSV
	PermModulos     Permiso = "modulos"      // rentas, faltas y habilitaciones (pagos, actas, etapas)
	PermUsuarios    Permiso = "usuarios"     // alta y baja de usuarios y tokens (solo administrador)
	PermAuditoria   Permiso = "auditoria"    // leer y verificar la auditoría (solo administrador)
)

// permisosDeRol: lo que habilita cada rol en sus áreas.
var permisosDeRol = map[string][]Permiso{
	RolConsulta:  {PermVer, PermTablero, PermExportar},
	RolCuadrilla: {PermVer, PermCerrarOrden},
	RolOperador: {PermVer, PermVerContacto, PermGestionar, PermRechazar, PermCerrarOrden, PermAgenda, PermAlta,
		PermTablero, PermExportar, PermModulos},
	RolJefeArea: {PermVer, PermVerContacto, PermGestionar, PermRechazar, PermCerrarOrden, PermAsignar, PermAprobar,
		PermMasivo, PermAgenda, PermAvisos, PermAlta, PermTablero, PermExportar, PermModulos},
	RolAdministrador: {PermVer, PermVerContacto, PermGestionar, PermRechazar, PermCerrarOrden, PermAsignar, PermAprobar,
		PermMasivo, PermAgenda, PermAvisos, PermAlta, PermTablero, PermExportar, PermModulos, PermUsuarios, PermAuditoria},
}

// PermisosOperativos son los que puede tener un token de servicio: todos
// menos administrar usuarios y leer la auditoría, que son de personas.
var PermisosOperativos = []Permiso{PermVer, PermVerContacto, PermGestionar, PermRechazar, PermCerrarOrden, PermAsignar,
	PermAprobar, PermMasivo, PermAgenda, PermAvisos, PermAlta, PermTablero, PermExportar, PermModulos}

// Tipos de actor.
const (
	ActorUsuario  = "usuario"
	ActorServicio = "servicio"
	ActorSistema  = "sistema"
)

// Canales por los que actúa un actor (quedan en la auditoría).
const (
	CanalAuditPanel   = "panel"
	CanalAuditAPI     = "api"
	CanalAuditMCP     = "mcp"
	CanalAuditSistema = "sistema"
)

// Actor es quien hace una operación de gestión.
type Actor struct {
	Tipo   string `json:"tipo"`
	ID     int64  `json:"id,omitempty"`
	Nombre string `json:"nombre"`
	Email  string `json:"email,omitempty"`
	// Roles por área (TodasLasAreas = todas). Solo personas.
	Roles map[string]string `json:"roles,omitempty"`
	// Cuadrilla de un usuario con rol cuadrilla.
	Cuadrilla string `json:"cuadrilla,omitempty"`
	// Permisos y Areas de un token de servicio.
	Permisos []Permiso `json:"permisos,omitempty"`
	Areas    []string  `json:"areas,omitempty"`
	// DebeCambiarClave: la persona entró con una clave temporal.
	DebeCambiarClave bool `json:"debe_cambiar_clave,omitempty"`
	// Canal e IP de la operación en curso (para la auditoría).
	Canal string `json:"-"`
	IP    string `json:"-"`
	// sesion es la huella de la sesión con la que entró (para cerrarla).
	sesion string
}

// ActorSistemaInterno es el actor de las tareas de la propia plataforma
// (alta del primer administrador, purgas).
func ActorSistemaInterno(nombre string) Actor {
	return Actor{Tipo: ActorSistema, Nombre: nombre, Canal: CanalAuditSistema,
		Roles: map[string]string{TodasLasAreas: RolAdministrador}}
}

// IDAuditoria identifica al actor en la auditoría.
func (a Actor) IDAuditoria() string {
	switch a.Tipo {
	case ActorUsuario:
		return "u" + textoID(a.ID)
	case ActorServicio:
		return "s" + textoID(a.ID)
	}
	return "sistema"
}

// EsAdministrador dice si la persona es administrador del organismo.
func (a Actor) EsAdministrador() bool {
	return a.Tipo != ActorServicio && a.Roles[TodasLasAreas] == RolAdministrador
}

// RolEn devuelve el rol de mayor alcance que el actor tiene en el área
// (vacío si no tiene ninguno). Para un token de servicio, vacío.
func (a Actor) RolEn(area string) string {
	mejor := -1
	for k, r := range a.Roles {
		if k != TodasLasAreas && dominio.Plegar(k) != dominio.Plegar(area) {
			continue
		}
		if i := slices.Index(Roles, r); i > mejor {
			mejor = i
		}
	}
	if mejor < 0 {
		return ""
	}
	return Roles[mejor]
}

// Puede dice si el actor tiene el permiso en el área. area vacía pregunta
// si lo tiene en alguna.
func (a Actor) Puede(p Permiso, area string) bool {
	if a.Tipo == ActorServicio {
		if !slices.Contains(a.Permisos, p) {
			return false
		}
		if area == "" {
			return len(a.Areas) > 0
		}
		for _, x := range a.Areas {
			if x == TodasLasAreas || dominio.Plegar(x) == dominio.Plegar(area) {
				return true
			}
		}
		return false
	}
	if area == "" {
		for _, r := range a.Roles {
			if slices.Contains(permisosDeRol[r], p) {
				return true
			}
		}
		return false
	}
	return slices.Contains(permisosDeRol[a.RolEn(area)], p)
}

// AreasCon devuelve las áreas donde el actor tiene el permiso; todas=true si
// las tiene todas.
func (a Actor) AreasCon(p Permiso) (todas bool, areas []string) {
	if a.Tipo == ActorServicio {
		if !slices.Contains(a.Permisos, p) {
			return false, nil
		}
		if slices.Contains(a.Areas, TodasLasAreas) {
			return true, nil
		}
		return false, slices.Clone(a.Areas)
	}
	for k, r := range a.Roles {
		if !slices.Contains(permisosDeRol[r], p) {
			continue
		}
		if k == TodasLasAreas {
			return true, nil
		}
		areas = append(areas, k)
	}
	slices.Sort(areas)
	return false, areas
}

// SoloCuadrilla dice si el actor solo ve las órdenes de su cuadrilla en esa
// área (rol cuadrilla y nada más alto).
func (a Actor) SoloCuadrilla(area string) bool {
	return a.Tipo == ActorUsuario && a.RolEn(area) == RolCuadrilla
}

// errSinPermiso explica qué falta. No dice si el caso existe en otra área:
// para quien no la ve, es como si no existiera.
func errSinPermiso(p Permiso, area string) error {
	que := map[Permiso]string{
		PermVer:         "ver casos",
		PermVerContacto: "ver los datos de contacto del vecino",
		PermGestionar:   "atender casos",
		PermRechazar:    "rechazar reclamos",
		PermCerrarOrden: "cerrar órdenes de trabajo",
		PermAsignar:     "asignar responsables y prioridad",
		PermAprobar:     "aprobar o rechazar expedientes",
		PermMasivo:      "hacer acciones sobre varios casos a la vez o bloquear agendas",
		PermAgenda:      "marcar asistencia de turnos",
		PermAvisos:      "publicar avisos",
		PermAlta:        "cargar casos en ventanilla",
		PermTablero:     "ver el tablero",
		PermExportar:    "exportar",
		PermModulos:     "operar rentas, faltas y habilitaciones",
		PermUsuarios:    "administrar usuarios",
		PermAuditoria:   "ver la auditoría",
	}[p]
	if que == "" {
		que = string(p)
	}
	msg := "no tenés permiso para " + que
	if area != "" {
		msg += " en " + area
	}
	return dominio.ErrProhibido("sin_permiso", msg,
		"Pedile a quien administra OpenMuni en el municipio que te dé el rol que corresponde, o derivá el caso a quien lo atiende.")
}

// exigir devuelve un error si el actor no tiene el permiso en el área.
func (a Actor) exigir(p Permiso, area string) error {
	if a.Puede(p, area) {
		return nil
	}
	return errSinPermiso(p, area)
}

// ---- Actor en el contexto ----

type claveActor struct{}

// ConActor guarda el actor en el contexto del pedido.
func ConActor(ctx context.Context, a Actor) context.Context {
	return context.WithValue(ctx, claveActor{}, a)
}

// ActorDe devuelve el actor del pedido.
func ActorDe(ctx context.Context) (Actor, bool) {
	a, ok := ctx.Value(claveActor{}).(Actor)
	return a, ok
}

// filtroAreas arma la condición SQL "la columna está en las áreas que el
// actor puede ver" (comparación plegada en Go: SQLite no pliega tildes).
// Devuelve la condición y sus argumentos; todas=true no filtra.
func filtroAreas(columna string, todas bool, areas []string) (string, []any) {
	if todas {
		return "1=1", nil
	}
	if len(areas) == 0 {
		return "1=0", nil
	}
	marcas := strings.TrimSuffix(strings.Repeat("?,", len(areas)), ",")
	args := make([]any, len(areas))
	for i, x := range areas {
		args[i] = x
	}
	return "COALESCE(" + columna + ",'') IN (" + marcas + ")", args
}

func textoID(n int64) string { return strconv.FormatInt(n, 10) }

// OfreceGestionMunicipal: la plataforma publica el MCP de gestión para el
// personal (perfil.ConGestionMunicipal), aparte del perfil del vecino.
func (s *Store) OfreceGestionMunicipal() bool { return true }

// ErrSinPermiso es el error de permiso faltante, para quien prepara una
// operación fuera de este paquete (MCP de gestión) y quiere explicar lo
// mismo que el store.
func ErrSinPermiso(p Permiso, area string) error { return errSinPermiso(p, area) }

// Areas lista las áreas del organismo, ordenadas.
func (s *Store) Areas(ctx context.Context) ([]string, error) {
	m, err := areasValidas(ctx, s.db)
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(m))
	for _, v := range m {
		out = append(out, v)
	}
	slices.Sort(out)
	return out, nil
}
