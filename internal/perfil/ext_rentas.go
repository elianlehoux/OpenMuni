package perfil

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"openmuni/internal/dominio"
)

// Módulo de rentas: deuda de tasas, boletas de pago y simulación de planes,
// y certificados de libre deuda. La IA nunca paga: genera la boleta con un
// código de pago electrónico y un link, y el vecino paga él mismo.

// Herramientas de rentas y libre deuda.
const (
	HConsultarDeuda       = "consultar_deuda"
	HGenerarBoleta        = "generar_boleta"
	HSimularPlan          = "simular_plan_de_pago"
	HEmitirLibreDeuda     = "emitir_libre_deuda"
	HVerificarCertificado = "verificar_certificado"
)

// Tipos de objeto imponible.
const (
	ObjetoInmueble  = "inmueble"
	ObjetoComercio  = "comercio"
	ObjetoAutomotor = "automotor"
)

// Estados de una cuota, tal como se informan al vecino.
const (
	CuotaAVencer   = "a_vencer"
	CuotaVencida   = "vencida"
	CuotaEnPlan    = "en_plan"
	CuotaEnApremio = "en_apremio"
	CuotaExenta    = "exenta"
	CuotaPagada    = "pagada"
)

// Estados de un certificado al verificarlo.
const (
	CertificadoValido      = "valido"
	CertificadoVencido     = "vencido"
	CertificadoAnulado     = "anulado"
	CertificadoInexistente = "inexistente"
)

// PasoTotalAproximado es el redondeo del total que se muestra sin acreditar
// titularidad: $ 1.000.
const PasoTotalAproximado = 100000

// ObjetoTributario identifica lo que paga la tasa: un inmueble (partida), un
// comercio (cuenta) o un vehículo (patente).
type ObjetoTributario struct {
	Tipo  string `json:"tipo,omitempty" jsonschema:"inmueble, comercio o automotor (obligatorio)"`
	Clave string `json:"clave,omitempty" jsonschema:"partida del inmueble, número de cuenta del comercio o patente del vehículo, como figura en la boleta (obligatorio)"`
}

var sinonimosObjeto = map[string]string{
	"inmueble": ObjetoInmueble, "partida": ObjetoInmueble, "casa": ObjetoInmueble, "terreno": ObjetoInmueble,
	"propiedad": ObjetoInmueble, "lote": ObjetoInmueble, "departamento": ObjetoInmueble,
	"comercio": ObjetoComercio, "negocio": ObjetoComercio, "local": ObjetoComercio, "cuenta": ObjetoComercio,
	"automotor": ObjetoAutomotor, "auto": ObjetoAutomotor, "vehiculo": ObjetoAutomotor, "moto": ObjetoAutomotor,
	"patente": ObjetoAutomotor, "camioneta": ObjetoAutomotor, "rodado": ObjetoAutomotor,
}

var reClaveObjeto = regexp.MustCompile(`^[A-Z0-9][A-Z0-9/-]{0,29}$`)

// NormalizarClaveObjeto lleva la clave de un objeto a la forma guardada:
// patente sin separadores; partida o cuenta en mayúsculas, sin espacios ni
// puntos.
func NormalizarClaveObjeto(tipo, clave string) (string, error) {
	if tipo == ObjetoAutomotor {
		return dominio.NormalizarPatente("clave", clave)
	}
	c := strings.ToUpper(strings.NewReplacer(" ", "", ".", "", " ", "").Replace(strings.TrimSpace(clave)))
	if c == "" {
		que := "Pedile al vecino la partida del inmueble; figura en la boleta de la tasa."
		if tipo == ObjetoComercio {
			que = "Pedile al vecino el número de cuenta del comercio; figura en la boleta de la tasa de seguridad e higiene."
		}
		return "", dominio.ErrInvalido("dato_faltante", "clave", "falta la partida o el número de cuenta", que)
	}
	if !reClaveObjeto.MatchString(c) {
		return "", dominio.ErrInvalido("clave_invalida", "clave", "la partida o cuenta no tiene un formato válido",
			"Copiá el número tal como figura en la boleta: números, letras, guiones o barras.")
	}
	return c, nil
}

// Normalizar valida el tipo (acepta sinónimos como "casa" o "auto") y la clave.
func (o ObjetoTributario) Normalizar() (ObjetoTributario, error) {
	t := sinonimosObjeto[dominio.Plegar(strings.TrimSpace(o.Tipo))]
	if t == "" {
		if strings.TrimSpace(o.Tipo) == "" {
			return o, dominio.ErrInvalido("dato_faltante", "tipo", "falta el tipo de objeto",
				"Preguntale al vecino si la tasa es de un inmueble, de un comercio o de un vehículo y mandá inmueble, comercio o automotor.")
		}
		return o, dominio.ErrInvalido("tipo_invalido", "tipo", fmt.Sprintf("el tipo %q no existe", o.Tipo),
			"Usá inmueble, comercio o automotor.")
	}
	c, err := NormalizarClaveObjeto(t, o.Clave)
	if err != nil {
		return o, err
	}
	return ObjetoTributario{Tipo: t, Clave: c}, nil
}

// ConsultaDeuda pide la deuda de un objeto. Sin DNI ni CUIT del titular solo
// se informa si hay deuda vencida y un total aproximado.
type ConsultaDeuda struct {
	ObjetoTributario
	Titular
}

// Normalizar valida la consulta.
func (c ConsultaDeuda) Normalizar() (ConsultaDeuda, error) {
	var err error
	if c.ObjetoTributario, err = c.ObjetoTributario.Normalizar(); err != nil {
		return c, err
	}
	c.Titular, err = c.Titular.Normalizar()
	return c, err
}

// CuotaDeuda es una cuota impaga con su importe calculado a la fecha.
type CuotaDeuda struct {
	TasaID             string  `json:"tasa_id"`
	Tasa               string  `json:"tasa"`
	Periodo            string  `json:"periodo" jsonschema:"AAAA-MM"`
	Vencimiento        string  `json:"vencimiento" jsonschema:"primer vencimiento (AAAA-MM-DD); si cae en día inhábil vale el hábil siguiente"`
	SegundoVencimiento string  `json:"segundo_vencimiento,omitempty"`
	Estado             string  `json:"estado" jsonschema:"a_vencer, vencida, en_plan, en_apremio o exenta"`
	DiasMora           int     `json:"dias_mora,omitempty"`
	Original           Importe `json:"original"`
	Recargo            Importe `json:"recargo" jsonschema:"recargo de segundo vencimiento más interés por mora al día de hoy"`
	Total              Importe `json:"total"`
}

// Vistas de una deuda o de multas.
const (
	VistaDeudaPublica = "publica"
	VistaDeudaTitular = "titular"
)

// Deuda de un objeto. En la vista pública solo van tipo, clave, vista,
// calculado_al, tiene_deuda, total_aproximado y que_hacer.
type Deuda struct {
	Tipo            string       `json:"tipo"`
	Clave           string       `json:"clave"`
	Vista           string       `json:"vista" jsonschema:"publica (sin acreditar titularidad) o titular"`
	CalculadoAl     string       `json:"calculado_al"`
	TieneDeuda      bool         `json:"tiene_deuda" jsonschema:"si hay cuotas vencidas sin pagar"`
	TotalAproximado *Importe     `json:"total_aproximado,omitempty" jsonschema:"solo en la vista pública: total vencido redondeado hacia arriba a $ 1.000"`
	Descripcion     string       `json:"descripcion,omitempty"`
	Titular         string       `json:"titular,omitempty"`
	DeudaVencida    *Importe     `json:"deuda_vencida,omitempty"`
	AVencer         *Importe     `json:"a_vencer,omitempty"`
	Cuotas          []CuotaDeuda `json:"cuotas,omitempty"`
	EnApremio       bool         `json:"en_apremio,omitempty" jsonschema:"hay deuda en gestión judicial: no se paga con boleta común"`
	ComoPagar       string       `json:"como_pagar,omitempty"`
	QueHacer        string       `json:"que_hacer,omitempty"`
}

// DeudaPublica deja de una deuda solo lo que puede ver quien no acreditó ser
// el titular.
func DeudaPublica(d Deuda) Deuda {
	out := Deuda{Tipo: d.Tipo, Clave: d.Clave, Vista: VistaDeudaPublica, CalculadoAl: d.CalculadoAl, TieneDeuda: d.TieneDeuda,
		QueHacer: "Sin el DNI o el CUIT del titular solo se informa si hay deuda vencida y un total aproximado. " +
			"Para ver el detalle o generar la boleta, pedile al vecino el DNI o el CUIT del titular."}
	switch {
	case d.TotalAproximado != nil:
		out.TotalAproximado = d.TotalAproximado
	case d.DeudaVencida != nil:
		t := NuevoImporte(RedondearArriba(d.DeudaVencida.Centavos, PasoTotalAproximado))
		out.TotalAproximado = &t
	}
	if !out.TieneDeuda {
		out.TotalAproximado = nil
	}
	return out
}

// PedidoBoleta pide una boleta de pago para cuotas de un objeto.
type PedidoBoleta struct {
	ObjetoTributario
	Titular
	Periodos          []string `json:"periodos,omitempty" jsonschema:"períodos a pagar (AAAA-MM) tal como los devolvió consultar_deuda; vacío = toda la deuda vencida, o la próxima cuota si no hay deuda vencida"`
	ClaveIdempotencia string   `json:"clave_idempotencia,omitempty" jsonschema:"opcional: un texto único por pedido; si el mismo pedido llega dos veces no se duplica"`
}

var rePeriodo = regexp.MustCompile(`^\d{4}-(0[1-9]|1[0-2])$`)

// Normalizar valida el pedido: objeto, credencial del titular (obligatoria) y
// períodos.
func (p PedidoBoleta) Normalizar() (PedidoBoleta, error) {
	var err error
	if p.ObjetoTributario, err = p.ObjetoTributario.Normalizar(); err != nil {
		return p, err
	}
	if p.Titular, err = p.Titular.Normalizar(); err != nil {
		return p, err
	}
	if p.Titular.Vacio() {
		return p, errTitularFaltante("generar una boleta")
	}
	if p.Periodos, err = normalizarPeriodos(p.Periodos); err != nil {
		return p, err
	}
	p.ClaveIdempotencia, err = normalizarClaveIdem(p.ClaveIdempotencia)
	return p, err
}

func normalizarPeriodos(l []string) ([]string, error) {
	if len(l) > 60 {
		return nil, dominio.ErrInvalido("demasiados_periodos", "periodos", "son demasiados períodos para una boleta (máximo 60)",
			"Dejá periodos vacío para incluir toda la deuda vencida, o generá varias boletas.")
	}
	var out []string
	for _, v := range l {
		v = strings.TrimSpace(v)
		if len(v) == 7 && v[4] == '/' {
			v = v[:4] + "-" + v[5:]
		}
		if !rePeriodo.MatchString(v) {
			return nil, dominio.ErrInvalido("periodo_invalido", "periodos", fmt.Sprintf("el período %q no es válido", v),
				"Usá el formato AAAA-MM, copiado de consultar_deuda (por ejemplo 2026-11).")
		}
		if !slices.Contains(out, v) {
			out = append(out, v)
		}
	}
	slices.Sort(out)
	return out, nil
}

func errTitularFaltante(para string) error {
	return dominio.ErrInvalido("credencial_faltante", "dni", "para "+para+" hace falta el DNI o el CUIT del titular",
		"Pedile al vecino el DNI o el CUIT/CUIL del titular, tal como figura en la boleta o en el título.")
}

// ItemLiquidacion es un renglón de una boleta.
type ItemLiquidacion struct {
	Descripcion string  `json:"descripcion"`
	Periodo     string  `json:"periodo,omitempty"`
	Importe     Importe `json:"importe"`
}

// Liquidacion es lo que va a tener una boleta, calculado antes de emitirla.
type Liquidacion struct {
	Concepto    string            `json:"concepto"`
	Items       []ItemLiquidacion `json:"items"`
	Total       Importe           `json:"total"`
	CalculadoAl string            `json:"calculado_al"`
	ValidaHasta string            `json:"valida_hasta" jsonschema:"último día en que se puede pagar con este importe (AAAA-MM-DD)"`
	Excluidas   []string          `json:"excluidas,omitempty" jsonschema:"lo que no entra en la boleta y por qué (plan de pago, apremio, exenta)"`
}

// Boleta emitida, lista para que el vecino pague.
type Boleta struct {
	Numero      string            `json:"numero"`
	Concepto    string            `json:"concepto"`
	Items       []ItemLiquidacion `json:"items"`
	Total       Importe           `json:"total"`
	Emitida     string            `json:"emitida"`
	ValidaHasta string            `json:"valida_hasta"`
	CodigoPago  string            `json:"codigo_pago_electronico" jsonschema:"44 dígitos con dígito verificador, para pagar en un banco, cajero o billetera"`
	LinkPago    string            `json:"link_pago,omitempty" jsonschema:"link para que el vecino pague él mismo"`
	Estado      string            `json:"estado" jsonschema:"pendiente, pagada o reemplazada"`
	ComoPagar   string            `json:"como_pagar,omitempty"`
}

// OpcionPlan es una opción de plan de pago simulada.
type OpcionPlan struct {
	Plan            string   `json:"plan"`
	Nombre          string   `json:"nombre"`
	Cuotas          int      `json:"cuotas"`
	Anticipo        Importe  `json:"anticipo"`
	ValorCuota      Importe  `json:"valor_cuota"`
	TotalFinanciado Importe  `json:"total_financiado" jsonschema:"anticipo más todas las cuotas"`
	InteresMensual  string   `json:"interes_mensual"`
	Requisitos      []string `json:"requisitos,omitempty"`
}

// SimulacionPlan son las opciones de plan de pago para la deuda vencida de
// un objeto. Es solo una simulación: no adhiere a nada.
type SimulacionPlan struct {
	Tipo          string       `json:"tipo"`
	Clave         string       `json:"clave"`
	CalculadoAl   string       `json:"calculado_al"`
	DeudaIncluida Importe      `json:"deuda_incluida"`
	Opciones      []OpcionPlan `json:"opciones"`
	ComoAdherir   string       `json:"como_adherir"`
	Aviso         string       `json:"aviso"`
}

// ConRentas lo implementa un backend con cuenta corriente de tasas. Publica
// consultar_deuda, generar_boleta y simular_plan_de_pago (capacidad
// "rentas").
type ConRentas interface {
	// ConsultarDeuda verifica la credencial del titular si vino; sin ella
	// devuelve la vista pública.
	ConsultarDeuda(ctx context.Context, c ConsultaDeuda) (Deuda, error)
	// LiquidarBoleta calcula la boleta sin emitirla (vista previa).
	LiquidarBoleta(ctx context.Context, p PedidoBoleta) (Liquidacion, error)
	// GenerarBoleta emite la boleta y su cobro; si la liquidación ya no es
	// la que vio el vecino, devuelve un conflicto.
	GenerarBoleta(ctx context.Context, p PedidoBoleta, esperada Liquidacion) (Boleta, error)
	SimularPlanDePago(ctx context.Context, c ConsultaDeuda) (SimulacionPlan, error)
}

// PedidoLibreDeuda pide un certificado de libre deuda.
type PedidoLibreDeuda struct {
	ObjetoTributario
	Titular
	ClaveIdempotencia string `json:"clave_idempotencia,omitempty" jsonschema:"opcional: un texto único por pedido; si el mismo pedido llega dos veces no se duplica"`
}

// Normalizar valida el pedido: solo inmuebles y automotores, con credencial.
func (p PedidoLibreDeuda) Normalizar() (PedidoLibreDeuda, error) {
	var err error
	if p.ObjetoTributario, err = p.ObjetoTributario.Normalizar(); err != nil {
		return p, err
	}
	if p.Tipo != ObjetoInmueble && p.Tipo != ObjetoAutomotor {
		return p, dominio.ErrRegla("tipo_sin_libre_deuda", "tipo", "el libre deuda se emite para inmuebles y automotores",
			"Para un comercio, el vecino tiene que pedir la constancia en Rentas; info_municipio tiene el contacto.")
	}
	if p.Titular, err = p.Titular.Normalizar(); err != nil {
		return p, err
	}
	if p.Titular.Vacio() {
		return p, errTitularFaltante("pedir un libre deuda")
	}
	p.ClaveIdempotencia, err = normalizarClaveIdem(p.ClaveIdempotencia)
	return p, err
}

// Certificado de libre deuda.
type Certificado struct {
	Numero             string `json:"numero"`
	Tipo               string `json:"tipo"`
	Clave              string `json:"clave"`
	Descripcion        string `json:"descripcion,omitempty"`
	Titular            string `json:"titular,omitempty"`
	Emitido            string `json:"emitido"`
	Vence              string `json:"vence"`
	CodigoVerificacion string `json:"codigo_verificacion,omitempty"`
	URLVerificacion    string `json:"url_verificacion,omitempty" jsonschema:"página pública donde cualquiera puede comprobar el certificado"`
	Leyenda            string `json:"leyenda,omitempty"`
}

// ConsultaCertificado identifica un certificado para verificarlo.
type ConsultaCertificado struct {
	Numero string `json:"numero,omitempty" jsonschema:"número del certificado (obligatorio), por ejemplo LD-7KQ4-M2X9"`
	Codigo string `json:"codigo,omitempty" jsonschema:"código de verificación impreso en el certificado (obligatorio)"`
}

// VerificacionCertificado es el resultado público de verificar un
// certificado: no trae datos personales.
type VerificacionCertificado struct {
	Numero  string `json:"numero"`
	Estado  string `json:"estado" jsonschema:"valido, vencido, anulado o inexistente"`
	Tipo    string `json:"tipo,omitempty"`
	Clave   string `json:"clave,omitempty"`
	Emitido string `json:"emitido,omitempty"`
	Vence   string `json:"vence,omitempty"`
	Nota    string `json:"nota"`
}

// ConLibreDeuda lo implementa un backend que emite certificados de libre
// deuda verificables. Publica emitir_libre_deuda y verificar_certificado
// (capacidad "libre_deuda").
type ConLibreDeuda interface {
	// PrevisualizarLibreDeuda valida el pedido (titular, sin deuda vencida)
	// y devuelve el certificado que se emitiría, sin número ni código.
	PrevisualizarLibreDeuda(ctx context.Context, p PedidoLibreDeuda) (Certificado, error)
	EmitirLibreDeuda(ctx context.Context, p PedidoLibreDeuda) (Certificado, error)
	VerificarCertificado(ctx context.Context, c ConsultaCertificado) (VerificacionCertificado, error)
}

// ---- Registro ----

var moduloRentas = modulo{capacidad: CapRentas, version: "1.0",
	implementa: func(b Backend) bool { _, ok := b.(ConRentas); return ok },
	registrar:  registrarRentas}

var moduloLibreDeuda = modulo{capacidad: CapLibreDeuda, version: "1.0",
	implementa: func(b Backend) bool { _, ok := b.(ConLibreDeuda); return ok },
	registrar:  registrarLibreDeuda}

type (
	inGenerarBoleta struct {
		PedidoBoleta
		TokenConfirmacion string `json:"token_confirmacion,omitempty" jsonschema:"solo en la segunda llamada: el token_confirmacion de la primera, después de que el vecino leyó el resumen y dijo que sí"`
	}
	outBoleta struct {
		Confirmacion
		Liquidacion *Liquidacion `json:"liquidacion,omitempty"`
		Boleta      *Boleta      `json:"boleta,omitempty"`
	}
	inLibreDeuda struct {
		PedidoLibreDeuda
		TokenConfirmacion string `json:"token_confirmacion,omitempty" jsonschema:"solo en la segunda llamada: el token_confirmacion de la primera, después de que el vecino leyó el resumen y dijo que sí"`
	}
	outLibreDeuda struct {
		Confirmacion
		Certificado *Certificado `json:"certificado,omitempty"`
	}
)

func registrarRentas(sv *servidor, s *mcp.Server) {
	r := sv.b.(ConRentas)
	agregar(sv, s, &mcp.Tool{Name: HConsultarDeuda, Title: "Consultar deuda de tasas",
		Description: "Deuda de tasas municipales de un inmueble (partida), un comercio (cuenta) o un vehículo (patente), con recargos calculados al día de hoy. " +
			"Con el DNI o el CUIT del titular trae el detalle por cuota; sin ellos solo dice si hay deuda vencida y un total aproximado. " +
			"No pruebes partidas ni documentos al azar: varios intentos fallidos bloquean la consulta un rato.", Annotations: soloLectura},
		func(ctx context.Context, in ConsultaDeuda) (Deuda, error) {
			c, err := in.Normalizar()
			if err != nil {
				return Deuda{}, err
			}
			if c.Titular.Vacio() {
				d, err := r.ConsultarDeuda(ctx, c)
				return DeudaPublica(d), err
			}
			recurso := "deuda:" + c.Tipo + ":" + c.Clave
			if err := sv.antesDeIntentar(recurso); err != nil {
				return Deuda{}, err
			}
			d, err := r.ConsultarDeuda(ctx, c)
			sv.despuesDeIntentar(recurso, err)
			d.Cuotas = nn(d.Cuotas)
			return d, err
		})
	agregar(sv, s, &mcp.Tool{Name: HGenerarBoleta, Title: "Generar boleta de pago",
		Description: "Genera una boleta para pagar cuotas de una tasa: número, código de pago electrónico de 44 dígitos y link de pago. " +
			"El vecino paga él mismo con el link o el código; generar la boleta no paga nada y nunca tenés que pedir datos de tarjetas. " +
			"Pide el DNI o el CUIT del titular. En dos pasos: primero devuelve la liquidación y un token_confirmacion; con el token (después del sí del vecino) emite la boleta.",
		Annotations: escritura},
		sv.generarBoleta)
	agregar(sv, s, &mcp.Tool{Name: HSimularPlan, Title: "Simular plan de pago",
		Description: "Simula planes de pago para la deuda vencida de un objeto (anticipo, cuotas y total). Es solo una simulación: no adhiere a ningún plan. " +
			"Adherir es reconocer la deuda y se hace en persona o con identidad verificada; la respuesta dice dónde. Pide el DNI o el CUIT del titular.",
		Annotations: soloLectura},
		func(ctx context.Context, in ConsultaDeuda) (SimulacionPlan, error) {
			c, err := in.Normalizar()
			if err != nil {
				return SimulacionPlan{}, err
			}
			if c.Titular.Vacio() {
				return SimulacionPlan{}, errTitularFaltante("simular un plan de pago")
			}
			recurso := "deuda:" + c.Tipo + ":" + c.Clave
			if err := sv.antesDeIntentar(recurso); err != nil {
				return SimulacionPlan{}, err
			}
			p, err := r.SimularPlanDePago(ctx, c)
			sv.despuesDeIntentar(recurso, err)
			p.Opciones = nn(p.Opciones)
			return p, err
		})
}

func registrarLibreDeuda(sv *servidor, s *mcp.Server) {
	l := sv.b.(ConLibreDeuda)
	agregar(sv, s, &mcp.Tool{Name: HEmitirLibreDeuda, Title: "Emitir libre deuda",
		Description: "Emite un certificado de libre deuda de tasas de un inmueble (partida) o de un vehículo (patente), solo si no tiene deuda vencida. " +
			"Trae número, fecha, vencimiento a los 30 días y un código de verificación. Pide el DNI o el CUIT del titular. " +
			"En dos pasos, con token_confirmacion. Si hay deuda, ofrecé generar_boleta.", Annotations: escritura},
		sv.emitirLibreDeuda)
	agregar(sv, s, &mcp.Tool{Name: HVerificarCertificado, Title: "Verificar un certificado",
		Description: "Comprueba un certificado de libre deuda con su número y su código de verificación: dice si es válido, está vencido o no existe. " +
			"Es público (lo usan escribanos y compradores) y no devuelve datos personales.", Annotations: soloLectura},
		func(ctx context.Context, in ConsultaCertificado) (VerificacionCertificado, error) {
			numero, err := dominio.ID("numero", in.Numero, "")
			if err != nil {
				return VerificacionCertificado{}, err
			}
			codigo, err := dominio.Linea("codigo", in.Codigo, true, 40)
			if err != nil {
				return VerificacionCertificado{}, err
			}
			recurso := "certificado:" + strings.ToUpper(numero)
			if err := sv.antesDeIntentar(recurso); err != nil {
				return VerificacionCertificado{}, err
			}
			v, err := l.VerificarCertificado(ctx, ConsultaCertificado{Numero: numero, Codigo: codigo})
			if err == nil && v.Estado == CertificadoInexistente && !sv.limita {
				sv.intentos.fallo(recurso)
			}
			return v, err
		})
}

// firmaBoleta es lo que ata el token de confirmación de una boleta: el pedido
// y la liquidación que vio el vecino.
type firmaBoleta struct {
	Pedido      PedidoBoleta `json:"pedido"`
	Liquidacion Liquidacion  `json:"liquidacion"`
}

func (sv *servidor) generarBoleta(ctx context.Context, in inGenerarBoleta) (outBoleta, error) {
	r := sv.b.(ConRentas)
	p, err := in.PedidoBoleta.Normalizar()
	if err != nil {
		return outBoleta{}, err
	}
	recurso := "deuda:" + p.Tipo + ":" + p.Clave
	if err := sv.antesDeIntentar(recurso); err != nil {
		return outBoleta{}, err
	}
	liq, err := r.LiquidarBoleta(ctx, p)
	sv.despuesDeIntentar(recurso, err)
	if err != nil {
		return outBoleta{}, err
	}
	clave := p.ClaveIdempotencia
	firmado := firmaBoleta{Pedido: p, Liquidacion: liq}
	firmado.Pedido.ClaveIdempotencia = ""
	liq.Items = nn(liq.Items)

	if in.TokenConfirmacion == "" {
		out := outBoleta{Confirmacion: sv.pedirConfirmacion(HGenerarBoleta, firmado, resumenLiquidacion(liq), false), Liquidacion: &liq}
		return out, nil
	}
	var out outBoleta
	if hecho, err := sv.autorizar(ctx, HGenerarBoleta, firmado, in.TokenConfirmacion, clave, &out); err != nil || hecho {
		return out, err
	}
	b, err := r.GenerarBoleta(ctx, p, liq)
	if err != nil {
		return outBoleta{}, err
	}
	out = outBoleta{Confirmacion: Confirmacion{Resumen: resumenBoleta(b)}, Boleta: &b}
	sv.idem.guardar(HGenerarBoleta, clave, dominio.Huella(firmado), out)
	return out, nil
}

func resumenLiquidacion(l Liquidacion) string {
	var partes []string
	for _, it := range l.Items {
		partes = append(partes, it.Descripcion+": "+it.Importe.Texto)
	}
	r := fmt.Sprintf("Vas a generar una boleta de %s por %s (%s), con recargos calculados al %s. Se puede pagar con ese importe hasta el %s.",
		l.Concepto, l.Total.Texto, strings.Join(partes, "; "), DiaEnPalabras(l.CalculadoAl), DiaEnPalabras(l.ValidaHasta))
	if len(l.Excluidas) > 0 {
		r += " No entra en la boleta: " + strings.Join(l.Excluidas, "; ") + "."
	}
	return r + " Generarla no paga nada: el vecino paga después con el link o el código de pago electrónico."
}

func resumenBoleta(b Boleta) string {
	r := fmt.Sprintf("Boleta %s por %s, válida hasta el %s. Código de pago electrónico: %s.", b.Numero, b.Total.Texto,
		DiaEnPalabras(b.ValidaHasta), b.CodigoPago)
	if b.LinkPago != "" {
		r += " Link de pago: " + b.LinkPago + "."
	}
	r += " Dáselos al vecino para que pague él mismo: vos no podés pagar ni pedirle datos de tarjetas o cuentas."
	if b.ComoPagar != "" {
		r += " " + b.ComoPagar
	}
	return r
}

type firmaLibreDeuda struct {
	Pedido PedidoLibreDeuda `json:"pedido"`
	Vence  string           `json:"vence"`
}

func (sv *servidor) emitirLibreDeuda(ctx context.Context, in inLibreDeuda) (outLibreDeuda, error) {
	l := sv.b.(ConLibreDeuda)
	p, err := in.PedidoLibreDeuda.Normalizar()
	if err != nil {
		return outLibreDeuda{}, err
	}
	recurso := "deuda:" + p.Tipo + ":" + p.Clave
	if err := sv.antesDeIntentar(recurso); err != nil {
		return outLibreDeuda{}, err
	}
	vista, err := l.PrevisualizarLibreDeuda(ctx, p)
	sv.despuesDeIntentar(recurso, err)
	if err != nil {
		return outLibreDeuda{}, err
	}
	clave := p.ClaveIdempotencia
	firmado := firmaLibreDeuda{Pedido: p, Vence: vista.Vence}
	firmado.Pedido.ClaveIdempotencia = ""
	if in.TokenConfirmacion == "" {
		objeto := "el inmueble de partida " + p.Clave
		if p.Tipo == ObjetoAutomotor {
			objeto = "el vehículo de patente " + p.Clave
		}
		if vista.Descripcion != "" {
			objeto += " (" + vista.Descripcion + ")"
		}
		resumen := fmt.Sprintf("Vas a emitir un certificado de libre deuda de tasas de %s", objeto)
		if vista.Titular != "" {
			resumen += ", a nombre de " + vista.Titular
		}
		resumen += fmt.Sprintf(". Vence a los 30 días, el %s. Cualquiera puede verificarlo con su número y su código.", DiaEnPalabras(vista.Vence))
		return outLibreDeuda{Confirmacion: sv.pedirConfirmacion(HEmitirLibreDeuda, firmado, resumen, false)}, nil
	}
	var out outLibreDeuda
	if hecho, err := sv.autorizar(ctx, HEmitirLibreDeuda, firmado, in.TokenConfirmacion, clave, &out); err != nil || hecho {
		return out, err
	}
	c, err := l.EmitirLibreDeuda(ctx, p)
	if err != nil {
		return outLibreDeuda{}, err
	}
	out = outLibreDeuda{Confirmacion: Confirmacion{Resumen: fmt.Sprintf("Certificado de libre deuda %s emitido; vence el %s. Código de verificación: %s.",
		c.Numero, DiaEnPalabras(c.Vence), c.CodigoVerificacion)}, Certificado: &c}
	if c.URLVerificacion != "" {
		out.Resumen += " Se verifica en " + c.URLVerificacion + "."
	}
	sv.idem.guardar(HEmitirLibreDeuda, clave, dominio.Huella(firmado), out)
	return out, nil
}

// DiaEnPalabras escribe una fecha AAAA-MM-DD como "lunes 14 de diciembre de
// 2026". Si no es una fecha, la devuelve como vino.
func DiaEnPalabras(fecha string) string {
	if len(fecha) >= 10 {
		if t, err := time.Parse(time.DateOnly, fecha[:10]); err == nil {
			return dominio.DiaEnPalabras(t)
		}
	}
	return fecha
}

// ---- Definiciones para el router (perfil.Herramientas) ----

func (stub) ConsultarDeuda(context.Context, ConsultaDeuda) (Deuda, error) {
	return Deuda{}, ErrNoSoportado
}
func (stub) LiquidarBoleta(context.Context, PedidoBoleta) (Liquidacion, error) {
	return Liquidacion{}, ErrNoSoportado
}
func (stub) GenerarBoleta(context.Context, PedidoBoleta, Liquidacion) (Boleta, error) {
	return Boleta{}, ErrNoSoportado
}
func (stub) SimularPlanDePago(context.Context, ConsultaDeuda) (SimulacionPlan, error) {
	return SimulacionPlan{}, ErrNoSoportado
}
func (stub) PrevisualizarLibreDeuda(context.Context, PedidoLibreDeuda) (Certificado, error) {
	return Certificado{}, ErrNoSoportado
}
func (stub) EmitirLibreDeuda(context.Context, PedidoLibreDeuda) (Certificado, error) {
	return Certificado{}, ErrNoSoportado
}
func (stub) VerificarCertificado(context.Context, ConsultaCertificado) (VerificacionCertificado, error) {
	return VerificacionCertificado{}, ErrNoSoportado
}
