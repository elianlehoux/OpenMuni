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
