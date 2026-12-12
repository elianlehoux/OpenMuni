package perfil

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"openmuni/internal/dominio"
)

// Módulo de juzgado de faltas: actas de infracción por patente o DNI, boleta
// con descuento por pago voluntario y descargo ante el juzgado.

// Herramientas de faltas.
const (
	HConsultarMultas   = "consultar_multas"
	HGenerarBoletaMult = "generar_boleta_multa"
	HPresentarDescargo = "presentar_descargo"
)

// Estados de un acta.
const (
	ActaPendiente  = "pendiente"
	ActaEnJuzgado  = "en_juzgado"
	ActaResuelta   = "resuelta"
	ActaPagada     = "pagada"
	ActaAnulada    = "anulada"
	DescuentoFalta = 50 // por ciento, por pago voluntario antes del vencimiento
)

// ConsultaMultas busca actas por patente o por número de acta. Con el DNI o
// el CUIT del titular trae el detalle; sin ellos, solo si hay multas, cuántas
// y un total aproximado. Con solo el DNI, sin patente ni acta, también se da
// la vista pública: un DNI no alcanza para ver el detalle de alguien.
type ConsultaMultas struct {
	Patente string `json:"patente,omitempty" jsonschema:"patente del vehículo (por ejemplo AB123CD o ABC123)"`
	Acta    string `json:"acta,omitempty" jsonschema:"número de acta, si el vecino lo tiene"`
	Titular
}

// Normalizar valida la consulta.
func (c ConsultaMultas) Normalizar() (ConsultaMultas, error) {
	var err error
	if strings.TrimSpace(c.Patente) != "" {
		if c.Patente, err = dominio.NormalizarPatente("patente", c.Patente); err != nil {
			return c, err
		}
	} else {
		c.Patente = ""
	}
	if strings.TrimSpace(c.Acta) != "" {
		if c.Acta, err = dominio.ID("acta", strings.ToUpper(c.Acta), ""); err != nil {
			return c, err
		}
	} else {
		c.Acta = ""
	}
	if c.Titular, err = c.Titular.Normalizar(); err != nil {
		return c, err
	}
	if c.Patente == "" && c.Acta == "" && c.Titular.Vacio() {
		return c, dominio.ErrInvalido("dato_faltante", "patente", "falta la patente, el número de acta o el DNI",
			"Pedile al vecino la patente del vehículo o el número de acta; para ver el detalle, también el DNI o el CUIT del titular.")
	}
	return c, nil
}

// Multa es un acta de infracción tal como la ve su titular.
type Multa struct {
	Numero         string   `json:"numero"`
	Fecha          string   `json:"fecha" jsonschema:"fecha del acta (AAAA-MM-DD)"`
	Infraccion     string   `json:"infraccion" jsonschema:"descripción de la infracción"`
	Ordenanza      string   `json:"ordenanza,omitempty" jsonschema:"norma y artículo"`
	Patente        string   `json:"patente,omitempty"`
	Lugar          string   `json:"lugar,omitempty"`
	Estado         string   `json:"estado" jsonschema:"pendiente, en_juzgado, resuelta, pagada o anulada"`
	Monto          Importe  `json:"monto" jsonschema:"monto del acta, o el que fijó el juzgado si está resuelta"`
	ConDescuento   bool     `json:"con_descuento" jsonschema:"si hoy se puede pagar con el descuento por pago voluntario"`
	MontoDescuento *Importe `json:"monto_con_descuento,omitempty"`
	DescuentoHasta string   `json:"descuento_hasta,omitempty" jsonschema:"último día para pagar con descuento (AAAA-MM-DD)"`
	DescargoPrevio bool     `json:"descargo_presentado,omitempty"`
	SePuedePagar   bool     `json:"se_puede_pagar" jsonschema:"si se puede generar la boleta ahora (no se puede mientras está en el juzgado)"`
	Resolucion     string   `json:"resolucion,omitempty"`
	QueHacer       string   `json:"que_hacer,omitempty"`
}

// Multas es el resultado de consultar_multas. En la vista pública solo van
// vista, patente, tiene_multas, cantidad, total_aproximado y que_hacer.
type Multas struct {
	Vista           string   `json:"vista" jsonschema:"publica (sin acreditar titularidad) o titular"`
	Patente         string   `json:"patente,omitempty"`
	CalculadoAl     string   `json:"calculado_al"`
	TieneMultas     bool     `json:"tiene_multas" jsonschema:"si hay actas impagas (pendientes, en el juzgado o resueltas sin pagar)"`
	Cantidad        int      `json:"cantidad"`
	TotalAproximado *Importe `json:"total_aproximado,omitempty" jsonschema:"solo en la vista pública: total redondeado hacia arriba a $ 1.000"`
	Multas          []Multa  `json:"multas,omitempty"`
	Total           *Importe `json:"total,omitempty" jsonschema:"lo que se paga hoy por las actas que se pueden pagar, con los descuentos vigentes"`
	ComoPagar       string   `json:"como_pagar,omitempty"`
	QueHacer        string   `json:"que_hacer,omitempty"`
}

// MultasPublicas deja solo lo que puede ver quien no acreditó ser el titular.
func MultasPublicas(m Multas) Multas {
	out := Multas{Vista: VistaDeudaPublica, Patente: m.Patente, CalculadoAl: m.CalculadoAl, TieneMultas: m.TieneMultas, Cantidad: m.Cantidad,
		QueHacer: "Sin el DNI o el CUIT del titular solo se informa si hay multas impagas, cuántas y un total aproximado. " +
			"Para ver el detalle, pagar o presentar un descargo, pedile al vecino el DNI o el CUIT del titular y la patente o el número de acta."}
	switch {
	case m.TotalAproximado != nil:
		out.TotalAproximado = m.TotalAproximado
	case len(m.Multas) > 0:
		var t int64
		for _, x := range m.Multas {
			if x.Estado == ActaPendiente || x.Estado == ActaEnJuzgado || x.Estado == ActaResuelta {
				t += x.Monto.Centavos
			}
		}
		v := NuevoImporte(RedondearArriba(t, PasoTotalAproximado))
		out.TotalAproximado = &v
	}
	if !out.TieneMultas {
		out.Cantidad, out.TotalAproximado = 0, nil
	}
	return out
}

// PedidoBoletaMulta pide la boleta de una o varias actas.
type PedidoBoletaMulta struct {
	Patente string   `json:"patente,omitempty" jsonschema:"patente del vehículo; sin actas, entran todas las que se pueden pagar"`
	Actas   []string `json:"actas,omitempty" jsonschema:"números de acta a pagar, tal como los devolvió consultar_multas"`
	Titular
	ClaveIdempotencia string `json:"clave_idempotencia,omitempty" jsonschema:"opcional: un texto único por pedido; si el mismo pedido llega dos veces no se duplica"`
}

// Normalizar valida el pedido.
func (p PedidoBoletaMulta) Normalizar() (PedidoBoletaMulta, error) {
	var err error
	if strings.TrimSpace(p.Patente) != "" {
		if p.Patente, err = dominio.NormalizarPatente("patente", p.Patente); err != nil {
			return p, err
		}
	} else {
		p.Patente = ""
	}
	if len(p.Actas) > 30 {
		return p, dominio.ErrInvalido("demasiadas_actas", "actas", "son demasiadas actas para una boleta (máximo 30)", "Generá varias boletas.")
	}
	var actas []string
	for _, a := range p.Actas {
		a, err := dominio.ID("actas", strings.ToUpper(a), HConsultarMultas)
		if err != nil {
			return p, err
		}
		if !slices.Contains(actas, a) {
			actas = append(actas, a)
		}
	}
	slices.Sort(actas)
	p.Actas = actas
	if p.Patente == "" && len(p.Actas) == 0 {
		return p, dominio.ErrInvalido("dato_faltante", "patente", "falta la patente o los números de acta",
			"Pedile al vecino la patente o usá los números de acta que devolvió consultar_multas.")
	}
	if p.Titular, err = p.Titular.Normalizar(); err != nil {
		return p, err
	}
	if p.Titular.Vacio() {
		return p, errTitularFaltante("generar la boleta de una multa")
	}
	p.ClaveIdempotencia, err = normalizarClaveIdem(p.ClaveIdempotencia)
	return p, err
}

// NuevoDescargo es la defensa del vecino ante el juzgado por un acta.
type NuevoDescargo struct {
	Acta              string `json:"acta,omitempty" jsonschema:"número de acta (obligatorio)"`
	Texto             string `json:"texto,omitempty" jsonschema:"el descargo en palabras del vecino: qué pasó y por qué no corresponde la multa (obligatorio; hasta 4000 caracteres). No lo inventes ni lo mejores: escribí lo que dice el vecino"`
	Vecino            Vecino `json:"vecino,omitzero" jsonschema:"nombre y DNI del titular del acta (obligatorios); email o teléfono para la citación, si quiere darlos"`
	ClaveIdempotencia string `json:"clave_idempotencia,omitempty" jsonschema:"opcional: un texto único por pedido; si el mismo pedido llega dos veces no se duplica"`
}

// Normalizar valida el descargo.
func (d NuevoDescargo) Normalizar() (NuevoDescargo, error) {
	var err error
	if d.Acta, err = dominio.ID("acta", strings.ToUpper(d.Acta), HConsultarMultas); err != nil {
		return d, err
	}
	if d.Texto, err = dominio.Parrafo("texto", d.Texto, true, 4000); err != nil {
		return d, err
	}
	if len([]rune(d.Texto)) < 20 {
		return d, dominio.ErrInvalido("texto_corto", "texto", "el descargo es demasiado corto",
			"Pedile al vecino que cuente qué pasó y por qué cree que la multa no corresponde.")
	}
	if d.Vecino, err = d.Vecino.Normalizar(true); err != nil {
		return d, err
	}
	d.ClaveIdempotencia, err = normalizarClaveIdem(d.ClaveIdempotencia)
	return d, err
}

// Descargo presentado.
type Descargo struct {
	Numero     string `json:"numero"`
	Acta       string `json:"acta"`
	Presentado string `json:"presentado"`
	Estado     string `json:"estado_acta" jsonschema:"queda en_juzgado"`
	QueSigue   string `json:"que_sigue"`
}

// ConFaltas lo implementa un backend con juzgado de faltas. Publica
// consultar_multas, generar_boleta_multa y presentar_descargo (capacidad
// "faltas").
type ConFaltas interface {
	ConsultarMultas(ctx context.Context, c ConsultaMultas) (Multas, error)
	LiquidarBoletaMulta(ctx context.Context, p PedidoBoletaMulta) (Liquidacion, error)
	GenerarBoletaMulta(ctx context.Context, p PedidoBoletaMulta, esperada Liquidacion) (Boleta, error)
	// PrevisualizarDescargo valida el descargo (acta del titular, que admita
	// descargo) y devuelve el acta tal como está hoy.
	PrevisualizarDescargo(ctx context.Context, d NuevoDescargo) (Multa, error)
	PresentarDescargo(ctx context.Context, d NuevoDescargo) (Descargo, error)
}

var moduloFaltas = modulo{capacidad: CapFaltas, version: "1.0",
	implementa: func(b Backend) bool { _, ok := b.(ConFaltas); return ok },
	registrar:  registrarFaltas}

type (
	inBoletaMulta struct {
		PedidoBoletaMulta
		TokenConfirmacion string `json:"token_confirmacion,omitempty" jsonschema:"solo en la segunda llamada: el token_confirmacion de la primera, después de que el vecino leyó el resumen y dijo que sí"`
	}
	inDescargo struct {
		NuevoDescargo
		TokenConfirmacion string `json:"token_confirmacion,omitempty" jsonschema:"solo en la segunda llamada: el token_confirmacion de la primera, después de que el vecino leyó el resumen y dijo que sí"`
	}
	outDescargo struct {
		Confirmacion
		Descargo *Descargo `json:"descargo,omitempty"`
	}
)

func recursoMultas(patente, acta string) string {
	if acta != "" {
		return "acta:" + acta
	}
	return "multas:" + patente
}

func registrarFaltas(sv *servidor, s *mcp.Server) {
	f := sv.b.(ConFaltas)
	agregar(sv, s, &mcp.Tool{Name: HConsultarMultas, Title: "Consultar multas",
		Description: "Actas de infracción del Juzgado de Faltas por patente o por número de acta, con el descuento por pago voluntario si está vigente. " +
			"Con el DNI o el CUIT del titular trae el detalle; sin ellos solo dice si hay multas impagas, cuántas y un total aproximado. " +
			"No pruebes patentes ni documentos al azar: varios intentos fallidos bloquean la consulta un rato.", Annotations: soloLectura},
		func(ctx context.Context, in ConsultaMultas) (Multas, error) {
			c, err := in.Normalizar()
			if err != nil {
				return Multas{}, err
			}
			if c.Titular.Vacio() || (c.Patente == "" && c.Acta == "") {
				m, err := f.ConsultarMultas(ctx, ConsultaMultas{Patente: c.Patente, Acta: c.Acta, Titular: c.Titular})
				return MultasPublicas(m), err
			}
			recurso := recursoMultas(c.Patente, c.Acta)
			if err := sv.antesDeIntentar(recurso); err != nil {
				return Multas{}, err
			}
			m, err := f.ConsultarMultas(ctx, c)
			sv.despuesDeIntentar(recurso, err)
			m.Multas = nn(m.Multas)
			return m, err
		})
	agregar(sv, s, &mcp.Tool{Name: HGenerarBoletaMult, Title: "Generar boleta de multa",
		Description: "Genera la boleta para pagar una o varias multas, con el descuento del 50% por pago voluntario si todavía está vigente: número, código de pago electrónico y link. " +
			"El vecino paga él mismo; vos nunca pagás. Las actas que están en el juzgado no se pueden pagar hasta que se resuelvan. " +
			"Pide el DNI o el CUIT del titular. En dos pasos, con token_confirmacion.", Annotations: escritura},
		sv.generarBoletaMulta)
	agregar(sv, s, &mcp.Tool{Name: HPresentarDescargo, Title: "Presentar descargo",
		Description: "Presenta el descargo del vecino ante el Juzgado de Faltas por un acta. Importante: presentar descargo hace perder el descuento por pago voluntario; " +
			"el juzgado resuelve y puede confirmar el monto completo. Avisale eso antes. El texto lo dice el vecino: no lo inventes. " +
			"En dos pasos: la primera llamada devuelve el resumen y un token_confirmacion; con el token (después del sí) se presenta.", Annotations: escritura},
		sv.presentarDescargo)
}

type firmaBoletaMulta struct {
	Pedido      PedidoBoletaMulta `json:"pedido"`
	Liquidacion Liquidacion       `json:"liquidacion"`
}

func (sv *servidor) generarBoletaMulta(ctx context.Context, in inBoletaMulta) (outBoleta, error) {
	f := sv.b.(ConFaltas)
	p, err := in.PedidoBoletaMulta.Normalizar()
	if err != nil {
		return outBoleta{}, err
	}
	recurso := recursoMultas(p.Patente, strings.Join(p.Actas, ","))
	if err := sv.antesDeIntentar(recurso); err != nil {
		return outBoleta{}, err
	}
	liq, err := f.LiquidarBoletaMulta(ctx, p)
	sv.despuesDeIntentar(recurso, err)
	if err != nil {
		return outBoleta{}, err
	}
	clave := p.ClaveIdempotencia
	firmado := firmaBoletaMulta{Pedido: p, Liquidacion: liq}
	firmado.Pedido.ClaveIdempotencia = ""
	liq.Items = nn(liq.Items)
	if in.TokenConfirmacion == "" {
		return outBoleta{Confirmacion: sv.pedirConfirmacion(HGenerarBoletaMult, firmado, resumenLiquidacion(liq), false), Liquidacion: &liq}, nil
	}
	var out outBoleta
	if hecho, err := sv.autorizar(ctx, HGenerarBoletaMult, firmado, in.TokenConfirmacion, clave, &out); err != nil || hecho {
		return out, err
	}
	b, err := f.GenerarBoletaMulta(ctx, p, liq)
	if err != nil {
		return outBoleta{}, err
	}
	out = outBoleta{Confirmacion: Confirmacion{Resumen: resumenBoleta(b)}, Boleta: &b}
	sv.idem.guardar(HGenerarBoletaMult, clave, dominio.Huella(firmado), out)
	return out, nil
}

type firmaDescargo struct {
	Descargo NuevoDescargo `json:"descargo"`
	Estado   string        `json:"estado"`
	Monto    int64         `json:"monto"`
}

func (sv *servidor) presentarDescargo(ctx context.Context, in inDescargo) (outDescargo, error) {
	f := sv.b.(ConFaltas)
	d, err := in.NuevoDescargo.Normalizar()
	if err != nil {
		return outDescargo{}, err
	}
	recurso := recursoMultas("", d.Acta)
	if err := sv.antesDeIntentar(recurso); err != nil {
		return outDescargo{}, err
	}
	m, err := f.PrevisualizarDescargo(ctx, d)
	sv.despuesDeIntentar(recurso, err)
	if err != nil {
		return outDescargo{}, err
	}
	clave := d.ClaveIdempotencia
	firmado := firmaDescargo{Descargo: d, Estado: m.Estado, Monto: m.Monto.Centavos}
	firmado.Descargo.ClaveIdempotencia = ""
	if in.TokenConfirmacion == "" {
		r := fmt.Sprintf("Vas a presentar un descargo ante el Juzgado de Faltas por el acta %s (%s, del %s, monto %s), a nombre de %s (DNI %s).",
			m.Numero, m.Infraccion, DiaEnPalabras(m.Fecha), m.Monto.Texto, d.Vecino.Nombre, dominio.EnmascararDNI(d.Vecino.DNI))
		if m.ConDescuento && m.MontoDescuento != nil {
			r += fmt.Sprintf(" ATENCIÓN: al presentar el descargo se pierde el descuento por pago voluntario: hoy se puede pagar %s hasta el %s; después, el juzgado resuelve y puede confirmar el monto completo de %s.",
				m.MontoDescuento.Texto, DiaEnPalabras(m.DescuentoHasta), m.Monto.Texto)
		} else {
			r += " El acta pasa al juzgado, que resuelve: puede confirmar el monto, reducirlo o anularla. Mientras tanto no se puede pagar."
		}
		r += " Texto del descargo: «" + d.Texto + "»."
		if d.Vecino.Email != "" || d.Vecino.Telefono != "" {
			r += " La citación o la resolución se avisa a " + strings.Trim(d.Vecino.Email+" "+d.Vecino.Telefono, " ") + "."
		}
		return outDescargo{Confirmacion: sv.pedirConfirmacion(HPresentarDescargo, firmado, r, false)}, nil
	}
	var out outDescargo
	if hecho, err := sv.autorizar(ctx, HPresentarDescargo, firmado, in.TokenConfirmacion, clave, &out); err != nil || hecho {
		return out, err
	}
	desc, err := f.PresentarDescargo(ctx, d)
	if err != nil {
		return outDescargo{}, err
	}
	out = outDescargo{Confirmacion: Confirmacion{Resumen: fmt.Sprintf("Descargo %s presentado por el acta %s. %s", desc.Numero, desc.Acta, desc.QueSigue)}, Descargo: &desc}
	sv.idem.guardar(HPresentarDescargo, clave, dominio.Huella(firmado), out)
	return out, nil
}

func (stub) ConsultarMultas(context.Context, ConsultaMultas) (Multas, error) {
	return Multas{}, ErrNoSoportado
}
func (stub) LiquidarBoletaMulta(context.Context, PedidoBoletaMulta) (Liquidacion, error) {
	return Liquidacion{}, ErrNoSoportado
}
func (stub) GenerarBoletaMulta(context.Context, PedidoBoletaMulta, Liquidacion) (Boleta, error) {
	return Boleta{}, ErrNoSoportado
}
func (stub) PrevisualizarDescargo(context.Context, NuevoDescargo) (Multa, error) {
	return Multa{}, ErrNoSoportado
}
func (stub) PresentarDescargo(context.Context, NuevoDescargo) (Descargo, error) {
	return Descargo{}, ErrNoSoportado
}
