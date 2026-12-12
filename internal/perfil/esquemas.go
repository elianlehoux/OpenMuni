package perfil

import (
	"context"
	"sync"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// stub es un backend vacío que declara todas las capacidades. Sirve para
// obtener las definiciones (nombre, descripción y esquema JSON) de todas las
// herramientas del perfil sin depender de un municipio real.
type stub struct{}

func (stub) Info(context.Context) (Municipio, error) { return Municipio{}, ErrNoSoportado }
func (stub) Capacidades() Capacidades {
	return Capacidades{Tramites: true, IniciarTramites: true, Expedientes: true, Reclamos: true, Turnos: true}
}
func (stub) BuscarTramites(context.Context, string) ([]TramiteResumen, error) {
	return nil, ErrNoSoportado
}
func (stub) VerTramite(context.Context, string) (Tramite, error) { return Tramite{}, ErrNoSoportado }
func (stub) IniciarTramite(context.Context, NuevoTramite) (Expediente, error) {
	return Expediente{}, ErrNoSoportado
}
func (stub) ConsultarExpediente(context.Context, string, string) (Expediente, error) {
	return Expediente{}, ErrNoSoportado
}
func (stub) CategoriasReclamo(context.Context) ([]Categoria, error) { return nil, ErrNoSoportado }
func (stub) CrearReclamo(context.Context, NuevoReclamo) (Reclamo, error) {
	return Reclamo{}, ErrNoSoportado
}
func (stub) ConsultarReclamo(context.Context, string) (Reclamo, error) {
	return Reclamo{}, ErrNoSoportado
}
func (stub) ServiciosTurnos(context.Context) ([]ServicioTurno, error) { return nil, ErrNoSoportado }
func (stub) TurnosDisponibles(context.Context, string, string, string) ([]Cupo, error) {
	return nil, ErrNoSoportado
}
func (stub) ReservarTurno(context.Context, NuevaReserva) (Turno, error) {
	return Turno{}, ErrNoSoportado
}
func (stub) CancelarTurno(context.Context, string, string) (Turno, error) {
	return Turno{}, ErrNoSoportado
}

var (
	esquemasOnce sync.Once
	esquemas     []*mcp.Tool
	esquemasErr  error
)

// Herramientas devuelve la definición de todas las herramientas del perfil,
// tal como las ve un cliente MCP.
func Herramientas(ctx context.Context) ([]*mcp.Tool, error) {
	esquemasOnce.Do(func() {
		s := NuevoServidor(stub{}, "perfil")
		ct, st := mcp.NewInMemoryTransports()
		ss, err := s.Connect(ctx, st, nil)
		if err != nil {
			esquemasErr = err
			return
		}
		defer ss.Close()
		cs, err := mcp.NewClient(&mcp.Implementation{Name: "perfil"}, nil).Connect(ctx, ct, nil)
		if err != nil {
			esquemasErr = err
			return
		}
		defer cs.Close()
		res, err := cs.ListTools(ctx, nil)
		if err != nil {
			esquemasErr = err
			return
		}
		esquemas = res.Tools
	})
	return esquemas, esquemasErr
}

// El stub declara también los módulos opcionales, así Herramientas trae los
// esquemas de todas las herramientas que puede publicar un organismo.
var (
	_ ConAvisos               = stub{}
	_ ConInformacion          = stub{}
	_ ConReclamosAvanzados    = stub{}
	_ ConTurnosAvanzados      = stub{}
	_ ConExpedientesAvanzados = stub{}
	_ ConMascotas             = stub{}
)

func (stub) AvisosVigentes(context.Context) ([]Aviso, error) { return nil, ErrNoSoportado }
func (stub) DondeHago(context.Context, string) (DondeSeHace, error) {
	return DondeSeHace{}, ErrNoSoportado
}
func (stub) ContactoDeArea(context.Context, string) (ContactoArea, error) {
	return ContactoArea{}, ErrNoSoportado
}
func (stub) FarmaciasDeTurno(context.Context, string, string) ([]FarmaciaTurno, error) {
	return nil, ErrNoSoportado
}
func (stub) Recoleccion(context.Context, string, string) (Recoleccion, error) {
	return Recoleccion{}, ErrNoSoportado
}
func (stub) ReclamosSimilares(context.Context, NuevoReclamo) ([]ReclamoSimilar, error) {
	return nil, ErrNoSoportado
}
func (stub) SumarseAReclamo(context.Context, string, Vecino, bool) (Reclamo, error) {
	return Reclamo{}, ErrNoSoportado
}
func (stub) ReabrirReclamo(context.Context, string, Credencial, string, bool) (Reclamo, error) {
	return Reclamo{}, ErrNoSoportado
}
func (stub) CalificarReclamo(context.Context, string, Credencial, int, string, bool) (Reclamo, error) {
	return Reclamo{}, ErrNoSoportado
}
func (stub) ConsultarReclamoTitular(context.Context, string, Credencial) (Reclamo, error) {
	return Reclamo{}, ErrNoSoportado
}
func (stub) ConsultarExpedienteTitular(context.Context, string, Credencial) (Expediente, error) {
	return Expediente{}, ErrNoSoportado
}
func (stub) ConsultarTurnoTitular(context.Context, string, Credencial) (Turno, error) {
	return Turno{}, ErrNoSoportado
}
func (stub) CancelarTurnoTitular(context.Context, string, Credencial) (Turno, error) {
	return Turno{}, ErrNoSoportado
}
func (stub) ReprogramarTurno(context.Context, string, Credencial, string, bool) (Turno, error) {
	return Turno{}, ErrNoSoportado
}
func (stub) ResponderObservacion(context.Context, string, Credencial, string, []string, bool) (Expediente, error) {
	return Expediente{}, ErrNoSoportado
}
func (stub) RegistrarMascota(context.Context, NuevaMascota, bool) (Mascota, error) {
	return Mascota{}, ErrNoSoportado
}
func (stub) ReportarMascota(context.Context, NuevoReporteMascota, bool) (ReporteMascota, error) {
	return ReporteMascota{}, ErrNoSoportado
}
func (stub) BuscarMascotasPerdidas(context.Context, FiltroMascotas) ([]ReporteMascota, error) {
	return nil, ErrNoSoportado
}
