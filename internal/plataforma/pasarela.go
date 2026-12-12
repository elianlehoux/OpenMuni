package plataforma

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"openmuni/internal/dominio"
)

// Pasarela de pago. La plataforma solo GENERA el instrumento de pago (link y
// código de pago electrónico) y después concilia: ninguna herramienta paga.
// En producción, la pasarela es la del municipio (por ejemplo, la de su
// banco o un checkout); acá viene una simulada local para pruebas y la demo.

// Cobro es lo que la plataforma le pide cobrar a la pasarela.
type Cobro struct {
	// Referencia es el número de boleta.
	Referencia string
	Concepto   string
	// Importe en centavos.
	Importe int64
	// Vence es el último día de pago (AAAA-MM-DD).
	Vence string
	// CodigoPago es el código de pago electrónico de la boleta.
	CodigoPago string
}

// InstrumentoPago es lo que devuelve la pasarela al crear un cobro.
type InstrumentoPago struct {
	ID   string
	Link string
}

// Estados de un cobro en la pasarela.
const (
	CobroPendiente = "pendiente"
	CobroPagado    = "pagado"
	CobroVencido   = "vencido"
)

// EstadoCobro es lo que informa la pasarela de un cobro.
type EstadoCobro struct {
	ID         string
	Referencia string
	Estado     string
	// Importe cobrado, en centavos (cero si no se pagó).
	Importe int64
	// Fecha de pago (AAAA-MM-DD), si se pagó.
	Fecha string
}

// PasarelaPago genera cobros y dice en qué estado están. No tiene ningún
// método que pague: eso lo hace el vecino en la pasarela.
type PasarelaPago interface {
	CrearCobro(ctx context.Context, c Cobro) (InstrumentoPago, error)
	ConsultarCobro(ctx context.Context, id string) (EstadoCobro, error)
}

// ErrCobroInexistente lo devuelve la pasarela si no conoce el cobro.
var ErrCobroInexistente = dominio.ErrFaltante("cobro_inexistente", "la pasarela no conoce ese cobro",
	"Revisá el identificador del cobro que mandó la pasarela.")

// PasarelaSimulada es una pasarela en memoria para pruebas y la demo. Sus
// links apuntan a /pagos/simulada/{id} de la propia plataforma, una página
// que muestra el cobro y aclara que es una simulación.
type PasarelaSimulada struct {
	mu     sync.Mutex
	base   string
	ahora  func() time.Time
	cobros map[string]*cobroSimulado
}

type cobroSimulado struct {
	cobro  Cobro
	estado EstadoCobro
}

// NuevaPasarelaSimulada arma una pasarela simulada. base es la URL pública
// de la plataforma (vacía: links relativos); ahora, el reloj.
func NuevaPasarelaSimulada(base string, ahora func() time.Time) *PasarelaSimulada {
	if ahora == nil {
		ahora = time.Now
	}
	return &PasarelaSimulada{base: strings.TrimRight(base, "/"), ahora: ahora, cobros: map[string]*cobroSimulado{}}
}

func (p *PasarelaSimulada) fijarBase(base string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.base = strings.TrimRight(base, "/")
}

// CrearCobro registra el cobro y devuelve su link.
func (p *PasarelaSimulada) CrearCobro(_ context.Context, c Cobro) (InstrumentoPago, error) {
	if c.Importe <= 0 || c.Referencia == "" {
		return InstrumentoPago{}, errors.New("pasarela simulada: cobro sin importe o sin referencia")
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	id := dominio.NuevoNumero("COB")
	p.cobros[id] = &cobroSimulado{cobro: c, estado: EstadoCobro{ID: id, Referencia: c.Referencia, Estado: CobroPendiente}}
	return InstrumentoPago{ID: id, Link: p.base + "/pagos/simulada/" + id}, nil
}

// ConsultarCobro devuelve el estado de un cobro.
func (p *PasarelaSimulada) ConsultarCobro(_ context.Context, id string) (EstadoCobro, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	c, ok := p.cobros[id]
	if !ok {
		return EstadoCobro{}, ErrCobroInexistente
	}
	if c.estado.Estado == CobroPendiente && p.ahora().Format(time.DateOnly) > c.cobro.Vence {
		c.estado.Estado = CobroVencido
	}
	return c.estado, nil
}

// Cobro devuelve lo que se pidió cobrar (para la página de la simulación).
func (p *PasarelaSimulada) Cobro(id string) (Cobro, EstadoCobro, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	c, ok := p.cobros[id]
	if !ok {
		return Cobro{}, EstadoCobro{}, false
	}
	return c.cobro, c.estado, true
}

// SimularPago marca un cobro como pagado, como si el vecino hubiera pagado
// en la pasarela. Solo existe en la simulación (pruebas y demo); después hay
// que avisarle a la plataforma, como haría el webhook de una pasarela real.
func (p *PasarelaSimulada) SimularPago(id string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	c, ok := p.cobros[id]
	if !ok {
		return ErrCobroInexistente
	}
	hoy := p.ahora().Format(time.DateOnly)
	switch {
	case c.estado.Estado == CobroPagado:
		return fmt.Errorf("pasarela simulada: el cobro %s ya está pagado", id)
	case hoy > c.cobro.Vence:
		return fmt.Errorf("pasarela simulada: el cobro %s venció el %s", id, c.cobro.Vence)
	}
	c.estado.Estado, c.estado.Importe, c.estado.Fecha = CobroPagado, c.cobro.Importe, hoy
	return nil
}
