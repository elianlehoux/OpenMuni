package plataforma

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"openmuni/internal/dominio"
	"openmuni/internal/perfil"
)

// Rentas: cuenta corriente de tasas por objeto (inmueble, comercio,
// automotor), boletas con código de pago electrónico, simulación de planes de
// pago, pagos (manuales o por la pasarela) y certificados de libre deuda.
//
// Cómo se calcula una cuota impaga a una fecha:
//   - hasta el primer vencimiento (o el hábil siguiente): el monto original;
//   - hasta el segundo vencimiento: el monto con recargo de segundo
//     vencimiento;
//   - después: ese monto más el interés diario de la tasa por cada día desde
//     el último vencimiento.

const (
	prefijoCertificado = "LD"
	prefijoBoleta      = "BOL"
	conceptoTasa       = "tasa"
	conceptoMulta      = "multa"
	// Código de concepto dentro del código de pago electrónico.
	codigoConceptoTasa  = "01"
	codigoConceptoMulta = "02"
	// diasValidezBoleta por defecto.
	diasValidezBoleta = 3
	// vigenciaCertificado del libre deuda, en días.
	vigenciaCertificado = 30
	// horizonteAVencer: cuotas a vencer que se muestran en la deuda.
	horizonteAVencer = 60
)

// Estados guardados de una boleta.
const (
	BoletaPendiente   = "pendiente"
	BoletaPagada      = "pagada"
	BoletaReemplazada = "reemplazada"
)

// ---- Lectura de objetos y cuotas ----

type objetoFila struct {
	tipo, clave, descripcion, titular, dni, cuit string
}

func (o objetoFila) texto() string {
	switch o.tipo {
	case perfil.ObjetoInmueble:
		return "partida " + o.clave
	case perfil.ObjetoComercio:
		return "cuenta " + o.clave
	}
	return "patente " + o.clave
}

func (o objetoFila) acredita(t perfil.Titular) bool { return t.Coincide(o.dni, o.cuit) }

func objetoImponible(ctx context.Context, c consultor, tipo, clave string) (objetoFila, error) {
	o := objetoFila{tipo: tipo, clave: clave}
	err := c.QueryRowContext(ctx, `SELECT descripcion,titular,dni,cuit FROM objetos_imponibles WHERE tipo=? AND clave=?`, tipo, clave).
		Scan(&o.descripcion, &o.titular, &o.dni, &o.cuit)
	if errors.Is(err, sql.ErrNoRows) {
		return o, errNoEncontrado("la " + map[string]string{perfil.ObjetoInmueble: "partida", perfil.ObjetoComercio: "cuenta",
			perfil.ObjetoAutomotor: "patente"}[tipo])
	}
	return o, err
}

type cuotaFila struct {
	id                int64
	tasaID, tasa      string
	interes, recargo2 float64
	periodo, vence1   string
	vence2            string
	monto1, monto2    int64
	estado            string
}

func cuotasImpagas(ctx context.Context, c consultor, tipo, clave string) ([]cuotaFila, error) {
	rows, err := c.QueryContext(ctx, `SELECT q.id, q.tasa_id, t.nombre, t.interes_diario, t.recargo_segundo, q.periodo, q.vence1,
		COALESCE(q.vence2,''), q.monto1, COALESCE(q.monto2, q.monto1), q.estado
		FROM cuotas q JOIN tasas t ON t.id=q.tasa_id
		WHERE q.tipo=? AND q.clave=? AND q.estado<>'pagada' ORDER BY q.vence1, q.tasa_id`, tipo, clave)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []cuotaFila
	for rows.Next() {
		var q cuotaFila
		if err := rows.Scan(&q.id, &q.tasaID, &q.tasa, &q.interes, &q.recargo2, &q.periodo, &q.vence1, &q.vence2,
			&q.monto1, &q.monto2, &q.estado); err != nil {
			return nil, err
		}
		out = append(out, q)
	}
	return out, rows.Err()
}

// calculo es una cuota valuada a una fecha.
type calculo struct {
	estado   string // a_vencer, vencida, en_plan, en_apremio o exenta
	diasMora int
	recargo  int64
	total    int64
	// proximo es el próximo cambio de importe (vencimiento hábil), si hay.
	proximo string
}

// calcular valúa una cuota impaga a la fecha al.
func calcular(q cuotaFila, al string, cal calendario) calculo {
	switch q.estado {
	case "en_plan":
		return calculo{estado: perfil.CuotaEnPlan, total: q.monto1}
	case "exenta":
		return calculo{estado: perfil.CuotaExenta}
	}
	v1 := cal.habil(q.vence1)
	if al <= v1 && q.estado != "en_apremio" {
		return calculo{estado: perfil.CuotaAVencer, total: q.monto1, proximo: v1}
	}
	c := calculo{estado: perfil.CuotaVencida, diasMora: max(diasEntre(v1, al), 0)}
	if q.estado == "en_apremio" {
		c.estado = perfil.CuotaEnApremio
	}
	base, ultimo := q.monto1, v1
	if q.vence2 != "" {
		v2 := cal.habil(q.vence2)
		base, ultimo = q.monto2, v2
		if al <= v2 {
			c.recargo, c.total, c.proximo = q.monto2-q.monto1, q.monto2, v2
			return c
		}
	}
	interes := porcentaje(base, q.interes*float64(max(diasEntre(ultimo, al), 0)))
	c.recargo = base - q.monto1 + interes
	c.total = base + interes
	return c
}

func cuotaDeuda(q cuotaFila, c calculo, cal calendario) perfil.CuotaDeuda {
	d := perfil.CuotaDeuda{TasaID: q.tasaID, Tasa: q.tasa, Periodo: q.periodo, Vencimiento: cal.habil(q.vence1), Estado: c.estado,
		DiasMora: c.diasMora, Original: imp(q.monto1), Recargo: imp(c.recargo), Total: imp(c.total)}
	if q.vence2 != "" {
		d.SegundoVencimiento = cal.habil(q.vence2)
	}
	return d
}

// ---- Consultar deuda ----

// ConsultarDeuda devuelve la deuda de un objeto calculada a hoy
// (perfil.ConRentas). Sin DNI ni CUIT del titular devuelve la vista pública;
// con una credencial que no coincide, "no encontrado" (y cuenta el intento).
func (s *Store) ConsultarDeuda(ctx context.Context, in perfil.ConsultaDeuda) (perfil.Deuda, error) {
	c, err := in.Normalizar()
	if err != nil {
		return perfil.Deuda{}, err
	}
	if c.Titular.Vacio() {
		d, err := s.deuda(ctx, s.db, c.ObjetoTributario, nil)
		return perfil.DeudaPublica(d), err
	}
	var d perfil.Deuda
	err = s.acceder(ctx, recursoDeuda(c.ObjetoTributario), func() error {
		d, err = s.deuda(ctx, s.db, c.ObjetoTributario, &c.Titular)
		return err
	})
	return d, err
}

func recursoDeuda(o perfil.ObjetoTributario) string { return "deuda:" + o.Tipo + ":" + o.Clave }

func (s *Store) deuda(ctx context.Context, c consultor, ot perfil.ObjetoTributario, t *perfil.Titular) (perfil.Deuda, error) {
	cfg, err := configModulo[ConfigRentas](ctx, c, modRentas)
	if err != nil {
		return perfil.Deuda{}, err
	}
	o, err := objetoImponible(ctx, c, ot.Tipo, ot.Clave)
	if err != nil {
		return perfil.Deuda{}, err
	}
	if t != nil && !o.acredita(*t) {
		return perfil.Deuda{}, errNoEncontrado(o.texto() + " a nombre de ese titular")
	}
	cuotas, err := cuotasImpagas(ctx, c, o.tipo, o.clave)
	if err != nil {
		return perfil.Deuda{}, err
	}
	cal, err := cargarCalendario(ctx, c)
	if err != nil {
		return perfil.Deuda{}, err
	}
	hoy := s.hoy()
	limite := sumarDias(hoy, horizonteAVencer)
	d := perfil.Deuda{Tipo: o.tipo, Clave: o.clave, Vista: perfil.VistaDeudaTitular, CalculadoAl: hoy,
		Descripcion: o.descripcion, Titular: o.titular, Cuotas: []perfil.CuotaDeuda{}}
	var vencida, aVencer int64
	for _, q := range cuotas {
		k := calcular(q, hoy, cal)
		switch k.estado {
		case perfil.CuotaExenta:
			continue
		case perfil.CuotaAVencer:
			if cal.habil(q.vence1) > limite {
				continue
			}
			aVencer += k.total
		case perfil.CuotaVencida:
			vencida += k.total
		case perfil.CuotaEnApremio:
			vencida += k.total
			d.EnApremio = true
		}
		d.Cuotas = append(d.Cuotas, cuotaDeuda(q, k, cal))
	}
	d.TieneDeuda = vencida > 0
	dv, av := imp(vencida), imp(aVencer)
	d.DeudaVencida, d.AVencer = &dv, &av
	switch {
	case d.TieneDeuda:
		d.ComoPagar = "Para pagar, generá una boleta con generar_boleta y dale al vecino el link o el código de pago electrónico. " + cfg.DondePagar
	case aVencer > 0:
		d.ComoPagar = "No tiene deuda vencida. Si quiere adelantar la próxima cuota, generá la boleta con generar_boleta. " + cfg.DondePagar
	}
	if d.EnApremio {
		d.QueHacer = "Parte de la deuda está en gestión judicial (apremio): no se paga con boleta común. " + cfg.DondeAdherir
	} else if slices.ContainsFunc(d.Cuotas, func(c perfil.CuotaDeuda) bool { return c.Estado == perfil.CuotaEnPlan }) {
		d.QueHacer = "Las cuotas en_plan se pagan con las boletas del plan de pagos, no con generar_boleta."
	}
	d.ComoPagar = strings.TrimSpace(d.ComoPagar)
	return d, nil
}

// ---- Boletas ----

// itemCobro es lo que una boleta cancela: una cuota o un acta.
type itemCobro struct {
	cuota   int64
	acta    string
	importe int64
}

// LiquidarBoleta calcula la boleta sin emitirla (perfil.ConRentas).
func (s *Store) LiquidarBoleta(ctx context.Context, in perfil.PedidoBoleta) (perfil.Liquidacion, error) {
	p, err := in.Normalizar()
	if err != nil {
		return perfil.Liquidacion{}, err
	}
	var liq perfil.Liquidacion
	err = s.acceder(ctx, recursoDeuda(p.ObjetoTributario), func() error {
		liq, _, err = s.liquidarTasas(ctx, s.db, p)
		return err
	})
	return liq, err
}

func (s *Store) liquidarTasas(ctx context.Context, c consultor, p perfil.PedidoBoleta) (perfil.Liquidacion, []itemCobro, error) {
	cfg, err := configModulo[ConfigRentas](ctx, c, modRentas)
	if err != nil {
		return perfil.Liquidacion{}, nil, err
	}
	o, err := objetoImponible(ctx, c, p.Tipo, p.Clave)
	if err != nil {
		return perfil.Liquidacion{}, nil, err
	}
	if !o.acredita(p.Titular) {
		return perfil.Liquidacion{}, nil, errNoEncontrado(o.texto() + " a nombre de ese titular")
	}
	cuotas, err := cuotasImpagas(ctx, c, o.tipo, o.clave)
	if err != nil {
		return perfil.Liquidacion{}, nil, err
	}
	cal, err := cargarCalendario(ctx, c)
	if err != nil {
		return perfil.Liquidacion{}, nil, err
	}
	hoy := s.hoy()
	var sel []cuotaFila
	var excluidas []string
	if len(p.Periodos) == 0 {
		var proxima *cuotaFila
		for i, q := range cuotas {
			switch calcular(q, hoy, cal).estado {
			case perfil.CuotaVencida:
				sel = append(sel, q)
			case perfil.CuotaAVencer:
				if proxima == nil {
					proxima = &cuotas[i]
				}
			case perfil.CuotaEnPlan:
				excluidas = append(excluidas, q.periodo+" de "+q.tasa+" (en plan de pagos)")
			case perfil.CuotaEnApremio:
				excluidas = append(excluidas, q.periodo+" de "+q.tasa+" (en apremio: "+cfg.DondeAdherir+")")
			}
		}
		if len(sel) == 0 && proxima != nil {
			sel = append(sel, *proxima)
		}
		if len(sel) == 0 {
			e := dominio.ErrRegla("sin_cuotas_para_pagar", "periodos", "no hay cuotas para pagar con boleta",
				"Contale al vecino que no tiene cuotas pendientes que se paguen con boleta común.")
			if len(excluidas) > 0 {
				e.Mensaje += ": " + strings.Join(excluidas, "; ")
			}
			return perfil.Liquidacion{}, nil, e
		}
	} else {
		for _, per := range p.Periodos {
			var hay bool
			for _, q := range cuotas {
				if q.periodo != per {
					continue
				}
				hay = true
				switch q.estado {
				case "en_plan":
					return perfil.Liquidacion{}, nil, dominio.ErrRegla("cuota_en_plan", "periodos",
						fmt.Sprintf("la cuota %s de %s está en un plan de pagos", per, q.tasa),
						"Se paga con las boletas del plan; sacala de periodos.")
				case "en_apremio":
					return perfil.Liquidacion{}, nil, dominio.ErrRegla("cuota_en_apremio", "periodos",
						fmt.Sprintf("la cuota %s de %s está en gestión judicial (apremio)", per, q.tasa),
						"No se paga con boleta común. "+cfg.DondeAdherir)
				case "exenta":
					return perfil.Liquidacion{}, nil, dominio.ErrRegla("cuota_exenta", "periodos",
						fmt.Sprintf("la cuota %s de %s está exenta", per, q.tasa), "No hay que pagarla; sacala de periodos.")
				}
				sel = append(sel, q)
			}
			if !hay {
				return perfil.Liquidacion{}, nil, dominio.ErrRegla("periodo_sin_deuda", "periodos",
					fmt.Sprintf("el período %s no tiene cuotas impagas", per),
					"Usá los períodos que devuelve consultar_deuda (puede estar pagado o no existir).").Con(perfil.HConsultarDeuda)
			}
		}
	}

	// El importe se calcula al último día de validez, así pagando cualquier
	// día hasta entonces alcanza; la boleta no cruza un vencimiento, porque
	// ahí cambia el importe.
	hasta := sumarDias(hoy, siCero(cfg.DiasValidezBoleta, diasValidezBoleta)-1)
	for _, q := range sel {
		if k := calcular(q, hoy, cal); k.proximo != "" && k.proximo < hasta {
			hasta = k.proximo
		}
	}
	liq := perfil.Liquidacion{CalculadoAl: hasta, ValidaHasta: hasta, Excluidas: excluidas}
	var items []itemCobro
	var total int64
	var tasas []string
	for _, q := range sel {
		k := calcular(q, hasta, cal)
		desc := fmt.Sprintf("%s, cuota %s", q.tasa, q.periodo)
		if k.recargo > 0 {
			desc += fmt.Sprintf(" (%s más %s de recargos)", perfil.Pesos(q.monto1), perfil.Pesos(k.recargo))
		}
		liq.Items = append(liq.Items, perfil.ItemLiquidacion{Descripcion: desc, Periodo: q.periodo, Importe: imp(k.total)})
		items = append(items, itemCobro{cuota: q.id, importe: k.total})
		total += k.total
		if !slices.Contains(tasas, q.tasa) {
			tasas = append(tasas, q.tasa)
		}
	}
	liq.Total = imp(total)
	liq.Concepto = strings.Join(tasas, " y ") + " – " + o.texto()
	return liq, items, nil
}

func siCero(v, def int) int {
	if v <= 0 {
		return def
	}
	return v
}

var errLiquidacionCambio = dominio.ErrConflicto("liquidacion_cambio",
	"el importe o las cuotas de la boleta cambiaron desde el resumen (por ejemplo, se registró un pago o pasó un vencimiento)",
	"Llamá de nuevo sin token_confirmacion, mostrale al vecino el resumen nuevo y confirmá con el token nuevo.")

// GenerarBoleta emite la boleta que vio el vecino y crea su cobro en la
// pasarela (perfil.ConRentas). Si la liquidación cambió, devuelve un
// conflicto. Con la misma clave de idempotencia devuelve la misma boleta.
func (s *Store) GenerarBoleta(ctx context.Context, in perfil.PedidoBoleta, esperada perfil.Liquidacion) (perfil.Boleta, error) {
	p, err := in.Normalizar()
	if err != nil {
		return perfil.Boleta{}, err
	}
	clave := p.ClaveIdempotencia
	p.ClaveIdempotencia = ""
	huella := dominio.Huella(p)
	var out perfil.Boleta
	hecho := false
	err = s.escribir(ctx, func(tx *sql.Tx) error {
		if hecho, err = s.idemBuscar(ctx, tx, perfil.HGenerarBoleta, clave, huella, &out); err != nil || hecho {
			return err
		}
		liq, items, err := s.liquidarTasas(ctx, tx, p)
		if err != nil {
			return err
		}
		if dominio.Huella(liq) != dominio.Huella(esperada) {
			return errLiquidacionCambio
		}
		if out, err = s.insertarBoleta(ctx, tx, conceptoTasa, p.Tipo, p.Clave, liq, items); err != nil {
			return err
		}
		return s.idemGuardar(ctx, tx, perfil.HGenerarBoleta, clave, huella, out)
	})
	if err != nil || hecho {
		return out, err
	}
	return s.adjuntarCobro(ctx, perfil.HGenerarBoleta, clave, out)
}

// insertarBoleta guarda una boleta con su código de pago electrónico y
// marca como reemplazadas las boletas pendientes que cobraban lo mismo.
func (s *Store) insertarBoleta(ctx context.Context, tx *sql.Tx, concepto, tipo, clave string, liq perfil.Liquidacion, items []itemCobro) (perfil.Boleta, error) {
	ente, dondePagar, err := datosCobro(ctx, tx)
	if err != nil {
		return perfil.Boleta{}, err
	}
	var sec int64
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(secuencia),0)+1 FROM boletas`).Scan(&sec); err != nil {
		return perfil.Boleta{}, err
	}
	codConcepto := codigoConceptoTasa
	if concepto == conceptoMulta {
		codConcepto = codigoConceptoMulta
	}
	codigo, err := CodigoPagoElectronico(ente, codConcepto, sec, liq.Total.Centavos, liq.ValidaHasta)
	if err != nil {
		return perfil.Boleta{}, err
	}
	b := perfil.Boleta{Numero: fmt.Sprintf("%s-%08d", prefijoBoleta, sec), Concepto: liq.Concepto, Items: liq.Items, Total: liq.Total,
		Emitida: s.hoy(), ValidaHasta: liq.ValidaHasta, CodigoPago: codigo, Estado: BoletaPendiente,
		ComoPagar: strings.TrimSpace("Se paga con el link o con el código de pago electrónico (homebanking, cajeros o billeteras, en «Pago de servicios»). " + dondePagar)}
	itemsJSON, _ := json.Marshal(b.Items)
	if _, err := tx.ExecContext(ctx, `INSERT INTO boletas(numero,secuencia,concepto,tipo,clave,items,total,valida_hasta,codigo_pago,estado,emitida)
		VALUES(?,?,?,?,?,?,?,?,?,?,?)`, b.Numero, sec, concepto, tipo, clave, string(itemsJSON), b.Total.Centavos, b.ValidaHasta, codigo,
		BoletaPendiente, s.marcaTiempo()); err != nil {
		return perfil.Boleta{}, err
	}
	for _, it := range items {
		var previa sql.NullString
		if it.acta != "" {
			if err := tx.QueryRowContext(ctx, `SELECT boleta FROM actas WHERE numero=?`, it.acta).Scan(&previa); err != nil {
				return perfil.Boleta{}, err
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO boleta_actas(boleta,acta,importe) VALUES(?,?,?)`, b.Numero, it.acta, it.importe); err != nil {
				return perfil.Boleta{}, err
			}
			if _, err := tx.ExecContext(ctx, `UPDATE actas SET boleta=? WHERE numero=?`, b.Numero, it.acta); err != nil {
				return perfil.Boleta{}, err
			}
		} else {
			if err := tx.QueryRowContext(ctx, `SELECT boleta FROM cuotas WHERE id=?`, it.cuota).Scan(&previa); err != nil {
				return perfil.Boleta{}, err
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO boleta_cuotas(boleta,cuota_id,importe) VALUES(?,?,?)`, b.Numero, it.cuota, it.importe); err != nil {
				return perfil.Boleta{}, err
			}
			if _, err := tx.ExecContext(ctx, `UPDATE cuotas SET boleta=? WHERE id=?`, b.Numero, it.cuota); err != nil {
				return perfil.Boleta{}, err
			}
		}
		if previa.Valid && previa.String != "" {
			if _, err := tx.ExecContext(ctx, `UPDATE boletas SET estado=? WHERE numero=? AND estado=?`,
				BoletaReemplazada, previa.String, BoletaPendiente); err != nil {
				return perfil.Boleta{}, err
			}
		}
	}
	return b, nil
}

// enteSinRentas es el código de ente cuando el organismo no cargó rentas
// (por ejemplo, solo el juzgado de faltas).
const enteSinRentas = "0000"

// datosCobro devuelve el ente del código de pago y dónde se paga, de la
// configuración de rentas si existe.
func datosCobro(ctx context.Context, c consultor) (ente, dondePagar string, err error) {
	cfg, err := configModulo[ConfigRentas](ctx, c, modRentas)
	if errors.Is(err, perfil.ErrNoSoportado) {
		return enteSinRentas, "", nil
	}
	if err != nil {
		return "", "", err
	}
	return siVacio(cfg.Ente, enteSinRentas), cfg.DondePagar, nil
}

// adjuntarCobro crea el cobro en la pasarela, fuera de la transacción (puede
// ser un servicio remoto), y le agrega el link a la boleta. Si la pasarela
// falla, la boleta igual sirve con el código de pago electrónico.
func (s *Store) adjuntarCobro(ctx context.Context, operacion, clave string, b perfil.Boleta) (perfil.Boleta, error) {
	ins, err := s.Pasarela().CrearCobro(ctx, Cobro{Referencia: b.Numero, Concepto: b.Concepto, Importe: b.Total.Centavos,
		Vence: b.ValidaHasta, CodigoPago: b.CodigoPago})
	if err != nil {
		b.ComoPagar = "El link de pago no está disponible ahora: se paga con el código de pago electrónico. " + b.ComoPagar
		return b, nil
	}
	b.LinkPago = ins.Link
	err = s.escribir(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `UPDATE boletas SET cobro_id=?, link=? WHERE numero=?`, ins.ID, ins.Link, b.Numero); err != nil {
			return err
		}
		if clave == "" {
			return nil
		}
		resp, _ := json.Marshal(b)
		_, err := tx.ExecContext(ctx, `UPDATE idempotencia SET respuesta=? WHERE operacion=? AND clave=?`, string(resp), operacion, clave)
		return err
	})
	return b, err
}

// CodigoPagoElectronico arma el código de 44 dígitos de una boleta:
//
//	ente (4) · concepto (2) · secuencia de la boleta (12) · importe en
//	centavos (12) · vencimiento AAAAMMDD (8) · relleno 00000 (5) · dígito
//	verificador (1)
//
// El dígito verificador es módulo 10 con pesos 3 y 1 desde la derecha (como
// los códigos GS1): detecta cualquier dígito mal copiado.
func CodigoPagoElectronico(ente, concepto string, secuencia, centavos int64, vence string) (string, error) {
	t, err := time.Parse(time.DateOnly, vence)
	switch {
	case len(ente) != 4 || strings.Trim(ente, "0123456789") != "":
		return "", errors.New("código de pago: el ente tiene que tener 4 dígitos")
	case len(concepto) != 2 || strings.Trim(concepto, "0123456789") != "":
		return "", errors.New("código de pago: el concepto tiene que tener 2 dígitos")
	case secuencia < 0 || secuencia > 999999999999 || centavos <= 0 || centavos > 999999999999:
		return "", errors.New("código de pago: secuencia o importe fuera de rango")
	case err != nil:
		return "", fmt.Errorf("código de pago: vencimiento %q inválido", vence)
	}
	cuerpo := fmt.Sprintf("%s%s%012d%012d%s00000", ente, concepto, secuencia, centavos, t.Format("20060102"))
	return cuerpo + string(DigitoVerificador(cuerpo)), nil
}

// DigitoVerificador calcula el dígito verificador módulo 10 (pesos 3 y 1
// desde la derecha) de una cadena de dígitos.
func DigitoVerificador(digitos string) byte {
	suma := 0
	peso := 3
	for i := len(digitos) - 1; i >= 0; i-- {
		suma += int(digitos[i]-'0') * peso
		peso = 4 - peso // 3, 1, 3, 1...
	}
	return byte('0' + (10-suma%10)%10)
}

// CodigoPagoValido dice si un código de pago electrónico tiene 44 dígitos y
// el verificador correcto.
func CodigoPagoValido(c string) bool {
	if len(c) != 44 || strings.Trim(c, "0123456789") != "" {
		return false
	}
	return DigitoVerificador(c[:43]) == c[43]
}

// ---- Pagos ----

// PagoManual es un pago que registra un empleado (ventanilla o banco).
type PagoManual struct {
	Boleta          string `json:"boleta"`
	ImporteCentavos int64  `json:"importe_centavos"`
	// Fecha de pago (AAAA-MM-DD); vacía = hoy.
	Fecha      string `json:"fecha,omitempty"`
	Referencia string `json:"referencia,omitempty"`
	Nota       string `json:"nota,omitempty"`
}

// BoletaGestion es una boleta vista por un empleado.
type BoletaGestion struct {
	perfil.Boleta
	ConceptoTipo string `json:"concepto_tipo" jsonschema:"tasa o multa"`
	Tipo         string `json:"tipo,omitempty"`
	Clave        string `json:"clave,omitempty"`
	Pagada       string `json:"pagada,omitempty"`
	CobroID      string `json:"cobro_id,omitempty"`
}

func faltaBoleta(numero string) error {
	return dominio.ErrFaltante("boleta_inexistente", fmt.Sprintf("no existe la boleta %q", numero), "Revisá el número impreso en la boleta.")
}

// Origen de un pago.
const (
	PagoManualOrigen   = "manual"
	PagoPasarelaOrigen = "pasarela"
)

// RegistrarPago registra un pago hecho en ventanilla o en el banco: tiene que
// ser por el total de la boleta y no posterior a su validez.
func (s *Store) RegistrarPago(ctx context.Context, in PagoManual) (BoletaGestion, error) {
	numero := strings.ToUpper(strings.TrimSpace(in.Boleta))
	if numero == "" {
		return BoletaGestion{}, dominio.ErrInvalido("dato_faltante", "boleta", "falta el número de boleta", "Mandá el número impreso en la boleta.")
	}
	fecha := strings.TrimSpace(in.Fecha)
	if fecha == "" {
		fecha = s.hoy()
	}
	if !fechaValida(fecha) || fecha > s.hoy() {
		return BoletaGestion{}, dominio.ErrInvalido("fecha_invalida", "fecha", "la fecha de pago no es válida o es futura", "Usá AAAA-MM-DD, hoy o antes.")
	}
	ref, err := dominio.Linea("referencia", in.Referencia, false, 100)
	if err != nil {
		return BoletaGestion{}, err
	}
	nota, err := dominio.Linea("nota", in.Nota, false, 300)
	if err != nil {
		return BoletaGestion{}, err
	}
	var out BoletaGestion
	err = s.escribir(ctx, func(tx *sql.Tx) error {
		b, err := leerBoleta(ctx, tx, numero)
		if err != nil {
			return err
		}
		if fecha > b.ValidaHasta {
			return dominio.ErrRegla("boleta_vencida", "fecha", fmt.Sprintf("la boleta valía hasta el %s", b.ValidaHasta),
				"El pago fuera de término no se imputa a esta boleta: generá una boleta nueva con el importe actualizado.")
		}
		if err := s.registrarPago(ctx, tx, b, in.ImporteCentavos, fecha, PagoManualOrigen, ref, nota); err != nil {
			return err
		}
		out, err = leerBoleta(ctx, tx, numero)
		return err
	})
	return out, err
}

// registrarPago imputa un pago a una boleta y cancela sus cuotas o actas.
func (s *Store) registrarPago(ctx context.Context, tx *sql.Tx, b BoletaGestion, importe int64, fecha, origen, ref, nota string) error {
	if b.Estado == BoletaPagada {
		return dominio.ErrConflicto("boleta_pagada", fmt.Sprintf("la boleta %s ya figura pagada el %s", b.Numero, b.Pagada),
			"No registres el pago dos veces; si hubo un pago duplicado, tramitá la devolución en Rentas.")
	}
	if importe != b.Total.Centavos {
		return dominio.ErrRegla("importe_distinto", "importe_centavos",
			fmt.Sprintf("el importe pagado (%s) no es el total de la boleta (%s)", perfil.Pesos(importe), b.Total.Texto),
			"Los pagos parciales no se imputan a una boleta: registrá el total o generá otra boleta.")
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO pagos(boleta,importe,fecha,origen,referencia,nota,registrado) VALUES(?,?,?,?,?,?,?)`,
		b.Numero, importe, fecha, origen, ref, nota, s.marcaTiempo()); err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx, `UPDATE boletas SET estado=?, pagada=? WHERE numero=? AND estado<>?`, BoletaPagada, fecha, b.Numero, BoletaPagada)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return dominio.ErrConflicto("boleta_modificada", "la boleta cambió mientras se registraba el pago", "Volvé a consultarla.")
	}
	if _, err := tx.ExecContext(ctx, `UPDATE cuotas SET estado='pagada', pagada=? WHERE estado IN ('pendiente','en_apremio')
		AND id IN (SELECT cuota_id FROM boleta_cuotas WHERE boleta=?)`, fecha, b.Numero); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE actas SET estado=?, pagada=? WHERE estado IN (?,?)
		AND numero IN (SELECT acta FROM boleta_actas WHERE boleta=?)`, perfil.ActaPagada, fecha, perfil.ActaPendiente, perfil.ActaResuelta, b.Numero)
	return err
}

func leerBoleta(ctx context.Context, c consultor, numero string) (BoletaGestion, error) {
	var b BoletaGestion
	var items string
	var total int64
	var pagada sql.NullString
	err := c.QueryRowContext(ctx, `SELECT numero,concepto,tipo,clave,items,total,valida_hasta,codigo_pago,cobro_id,link,estado,emitida,pagada
		FROM boletas WHERE numero=?`, numero).Scan(&b.Numero, &b.ConceptoTipo, &b.Tipo, &b.Clave, &items, &total, &b.ValidaHasta,
		&b.CodigoPago, &b.CobroID, &b.LinkPago, &b.Estado, &b.Emitida, &pagada)
	if errors.Is(err, sql.ErrNoRows) {
		return b, faltaBoleta(numero)
	}
	if err != nil {
		return b, err
	}
	if err := json.Unmarshal([]byte(items), &b.Items); err != nil {
		return b, err
	}
	b.Total, b.Pagada = imp(total), pagada.String
	if len(b.Items) > 0 {
		b.Concepto = b.Items[0].Descripcion
	}
	return b, nil
}

// VerBoleta devuelve una boleta para un empleado.
func (s *Store) VerBoleta(ctx context.Context, numero string) (BoletaGestion, error) {
	return leerBoleta(ctx, s.db, strings.ToUpper(strings.TrimSpace(numero)))
}

// Conciliacion es la respuesta a un aviso de la pasarela.
type Conciliacion struct {
	Boleta string `json:"boleta"`
	Estado string `json:"estado"`
}

// ConciliarCobro procesa el aviso (webhook) de la pasarela de que un cobro
// cambió. No confía en el aviso: le pregunta a la pasarela el estado del
// cobro y, si está pagado, registra el pago una sola vez.
func (s *Store) ConciliarCobro(ctx context.Context, cobroID string) (Conciliacion, error) {
	id, err := dominio.ID("cobro_id", cobroID, "")
	if err != nil {
		return Conciliacion{}, err
	}
	var numero string
	err = s.db.QueryRowContext(ctx, `SELECT numero FROM boletas WHERE cobro_id=?`, id).Scan(&numero)
	if errors.Is(err, sql.ErrNoRows) {
		return Conciliacion{}, ErrCobroInexistente
	}
	if err != nil {
		return Conciliacion{}, err
	}
	est, err := s.Pasarela().ConsultarCobro(ctx, id)
	if err != nil {
		return Conciliacion{}, err
	}
	out := Conciliacion{Boleta: numero}
	err = s.escribir(ctx, func(tx *sql.Tx) error {
		b, err := leerBoleta(ctx, tx, numero)
		if err != nil {
			return err
		}
		out.Estado = b.Estado
		if est.Estado != CobroPagado || b.Estado == BoletaPagada {
			return nil
		}
		if err := s.registrarPago(ctx, tx, b, est.Importe, siVacio(est.Fecha, s.hoy()), PagoPasarelaOrigen, id, "aviso de la pasarela"); err != nil {
			return err
		}
		out.Estado = BoletaPagada
		return nil
	})
	return out, err
}

// ---- Morosos ----

// Moroso es un objeto con cuotas vencidas de una tasa.
type Moroso struct {
	Tipo           string `json:"tipo"`
	Clave          string `json:"clave"`
	Descripcion    string `json:"descripcion"`
	Titular        string `json:"titular"`
	DNI            string `json:"dni,omitempty"`
	CUIT           string `json:"cuit,omitempty"`
	CuotasVencidas int    `json:"cuotas_vencidas"`
	Desde          string `json:"desde" jsonschema:"período impago más viejo"`
	Original       int64  `json:"original_centavos"`
	Actualizada    int64  `json:"actualizada_centavos"`
	EnApremio      bool   `json:"en_apremio"`
}

// Morosos lista los objetos con deuda vencida de una tasa, de mayor a menor
// deuda actualizada a hoy.
func (s *Store) Morosos(ctx context.Context, tasaID string) ([]Moroso, error) {
	tasaID, err := dominio.ID("tasa", tasaID, "")
	if err != nil {
		return nil, err
	}
	var x int
	if err := s.db.QueryRowContext(ctx, `SELECT 1 FROM tasas WHERE id=?`, tasaID).Scan(&x); errors.Is(err, sql.ErrNoRows) {
		return nil, dominio.ErrFaltante("tasa_inexistente", fmt.Sprintf("no existe la tasa %q", tasaID), "Revisá el id de la tasa en la semilla.")
	} else if err != nil {
		return nil, err
	}
	cal, err := cargarCalendario(ctx, s.db)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT q.id, q.tasa_id, t.nombre, t.interes_diario, t.recargo_segundo, q.periodo, q.vence1,
		COALESCE(q.vence2,''), q.monto1, COALESCE(q.monto2,q.monto1), q.estado, o.tipo, o.clave, o.descripcion, o.titular, o.dni, o.cuit
		FROM cuotas q JOIN tasas t ON t.id=q.tasa_id JOIN objetos_imponibles o ON o.tipo=q.tipo AND o.clave=q.clave
		WHERE q.tasa_id=? AND q.estado IN ('pendiente','en_apremio') ORDER BY o.tipo, o.clave, q.periodo`, tasaID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	hoy := s.hoy()
	porObjeto := map[string]*Moroso{}
	var orden []string
	for rows.Next() {
		var q cuotaFila
		var o objetoFila
		if err := rows.Scan(&q.id, &q.tasaID, &q.tasa, &q.interes, &q.recargo2, &q.periodo, &q.vence1, &q.vence2, &q.monto1, &q.monto2,
			&q.estado, &o.tipo, &o.clave, &o.descripcion, &o.titular, &o.dni, &o.cuit); err != nil {
			return nil, err
		}
		k := calcular(q, hoy, cal)
		if k.estado != perfil.CuotaVencida && k.estado != perfil.CuotaEnApremio {
			continue
		}
		id := o.tipo + ":" + o.clave
		m := porObjeto[id]
		if m == nil {
			m = &Moroso{Tipo: o.tipo, Clave: o.clave, Descripcion: o.descripcion, Titular: o.titular, DNI: o.dni, CUIT: o.cuit, Desde: q.periodo}
			porObjeto[id] = m
			orden = append(orden, id)
		}
		m.CuotasVencidas++
		m.Original += q.monto1
		m.Actualizada += k.total
		m.EnApremio = m.EnApremio || k.estado == perfil.CuotaEnApremio
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := make([]Moroso, 0, len(orden))
	for _, id := range orden {
		out = append(out, *porObjeto[id])
	}
	slices.SortStableFunc(out, func(a, b Moroso) int {
		switch {
		case a.Actualizada > b.Actualizada:
			return -1
		case a.Actualizada < b.Actualizada:
			return 1
		}
		return 0
	})
	return out, nil
}

// EscribirMorososCSV escribe los morosos de una tasa como CSV (separado por
// comas, con encabezado). Los montos van en pesos con punto decimal.
func EscribirMorososCSV(w io.Writer, l []Moroso) error {
	filas := make([][]string, 0, len(l))
	for _, m := range l {
		filas = append(filas, []string{m.Tipo, m.Clave, m.Descripcion, m.Titular, m.DNI, m.CUIT,
			strconv.Itoa(m.CuotasVencidas), m.Desde, decimalCSV(m.Original), decimalCSV(m.Actualizada), siNo(m.EnApremio)})
	}
	return EscribirCSV(w, []string{"tipo", "clave", "descripcion", "titular", "dni", "cuit", "cuotas_vencidas", "desde",
		"deuda_original", "deuda_actualizada", "en_apremio"}, filas)
}

// decimalCSV escribe centavos con coma decimal (planilla en español).
func decimalCSV(c int64) string { return strings.Replace(decimal(c), ".", ",", 1) }

func siNo(b bool) string {
	if b {
		return "si"
	}
	return "no"
}

func decimal(c int64) string { return fmt.Sprintf("%d.%02d", c/100, c%100) }

// ---- Planes de pago ----

// SimularPlanDePago calcula opciones de plan para la deuda vencida (sin la
// que está en apremio, que se regulariza aparte). No adhiere a nada.
func (s *Store) SimularPlanDePago(ctx context.Context, in perfil.ConsultaDeuda) (perfil.SimulacionPlan, error) {
	c, err := in.Normalizar()
	if err != nil {
		return perfil.SimulacionPlan{}, err
	}
	if c.Titular.Vacio() {
		return perfil.SimulacionPlan{}, dominio.ErrInvalido("credencial_faltante", "dni", "para simular un plan de pago hace falta el DNI o el CUIT del titular",
			"Pedile al vecino el DNI o el CUIT/CUIL del titular.")
	}
	var d perfil.Deuda
	err = s.acceder(ctx, recursoDeuda(c.ObjetoTributario), func() error {
		d, err = s.deuda(ctx, s.db, c.ObjetoTributario, &c.Titular)
		return err
	})
	if err != nil {
		return perfil.SimulacionPlan{}, err
	}
	cfg, err := configModulo[ConfigRentas](ctx, s.db, modRentas)
	if err != nil {
		return perfil.SimulacionPlan{}, err
	}
	var total int64
	for _, q := range d.Cuotas {
		if q.Estado == perfil.CuotaVencida {
			total += q.Total.Centavos
		}
	}
	if total == 0 {
		return perfil.SimulacionPlan{}, dominio.ErrRegla("sin_deuda_vencida", "clave", "no hay deuda vencida para financiar",
			"Contale al vecino que no tiene deuda vencida que se pueda incluir en un plan.")
	}
	planes, err := s.planes(ctx)
	if err != nil {
		return perfil.SimulacionPlan{}, err
	}
	sim := perfil.SimulacionPlan{Tipo: d.Tipo, Clave: d.Clave, CalculadoAl: d.CalculadoAl, DeudaIncluida: imp(total),
		Opciones: []perfil.OpcionPlan{}, ComoAdherir: cfg.DondeAdherir,
		Aviso: "Es una simulación: no adhiere a ningún plan. Adherir es reconocer la deuda y lo hace el titular en persona o con identidad verificada; vos no podés adherir por él."}
	if d.EnApremio {
		sim.Aviso += " La deuda en apremio no se incluyó: se regulariza aparte."
	}
	for _, p := range planes {
		anticipo := porcentaje(total, p.Anticipo)
		saldo := total - anticipo
		for _, n := range p.Cuotas {
			cuota := cuotaFrancesa(saldo, p.InteresMensual, n)
			if cuota < centavos(p.CuotaMinima) {
				continue
			}
			sim.Opciones = append(sim.Opciones, perfil.OpcionPlan{Plan: p.ID, Nombre: p.Nombre, Cuotas: n, Anticipo: imp(anticipo),
				ValorCuota: imp(cuota), TotalFinanciado: imp(anticipo + cuota*int64(n)),
				InteresMensual: strings.Replace(strconv.FormatFloat(p.InteresMensual*100, 'f', -1, 64), ".", ",", 1) + " % mensual",
				Requisitos:     nn(p.Requisitos)})
		}
	}
	if len(sim.Opciones) == 0 {
		sim.Aviso += " Con este monto no hay opciones: la deuda no llega a la cuota mínima de los planes."
	}
	return sim, nil
}

// cuotaFrancesa es la cuota fija de un préstamo de saldo centavos a n cuotas
// con interés i mensual, redondeada hacia arriba al centavo.
func cuotaFrancesa(saldo int64, i float64, n int) int64 {
	if n <= 0 {
		return saldo
	}
	if i == 0 {
		return (saldo + int64(n) - 1) / int64(n)
	}
	c := float64(saldo) * i / (1 - math.Pow(1+i, -float64(n)))
	return int64(math.Ceil(c - 1e-9))
}

func (s *Store) planes(ctx context.Context) ([]PlanSemilla, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id,nombre,cuotas,interes_mensual,anticipo,cuota_minima,requisitos FROM planes_pago ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []PlanSemilla
	for rows.Next() {
		var p PlanSemilla
		var cuotas, req string
		var minima int64
		if err := rows.Scan(&p.ID, &p.Nombre, &cuotas, &p.InteresMensual, &p.Anticipo, &minima, &req); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(cuotas), &p.Cuotas); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(req), &p.Requisitos); err != nil {
			return nil, err
		}
		p.CuotaMinima = float64(minima) / 100
		out = append(out, p)
	}
	return out, rows.Err()
}

// ---- Libre deuda ----

var (
	_ perfil.ConLibreDeuda = (*Store)(nil)
)

// PrevisualizarLibreDeuda valida el pedido y devuelve el certificado que se
// emitiría, sin número ni código (perfil.ConLibreDeuda).
func (s *Store) PrevisualizarLibreDeuda(ctx context.Context, in perfil.PedidoLibreDeuda) (perfil.Certificado, error) {
	p, err := in.Normalizar()
	if err != nil {
		return perfil.Certificado{}, err
	}
	var c perfil.Certificado
	err = s.acceder(ctx, recursoDeuda(p.ObjetoTributario), func() error {
		c, err = s.certificadoPosible(ctx, s.db, p)
		return err
	})
	return c, err
}

func (s *Store) certificadoPosible(ctx context.Context, c consultor, p perfil.PedidoLibreDeuda) (perfil.Certificado, error) {
	d, err := s.deuda(ctx, c, p.ObjetoTributario, &p.Titular)
	if err != nil {
		return perfil.Certificado{}, err
	}
	var vencidas, enPlan []string
	for _, q := range d.Cuotas {
		switch q.Estado {
		case perfil.CuotaVencida, perfil.CuotaEnApremio:
			vencidas = append(vencidas, q.Periodo)
		case perfil.CuotaEnPlan:
			enPlan = append(enPlan, q.Periodo)
		}
	}
	switch {
	case d.EnApremio:
		cfg, _ := configModulo[ConfigRentas](ctx, c, modRentas)
		return perfil.Certificado{}, dominio.ErrRegla("deuda_en_apremio", "clave", "no se puede emitir el libre deuda: hay deuda en gestión judicial (apremio)",
			"Explicale al vecino que primero tiene que regularizar la deuda en apremio. "+cfg.DondeAdherir)
	case len(vencidas) > 0:
		return perfil.Certificado{}, dominio.ErrRegla("tiene_deuda", "clave",
			fmt.Sprintf("no se puede emitir el libre deuda: tiene %d cuota(s) vencida(s) por %s (%s)", len(vencidas), d.DeudaVencida.Texto, strings.Join(vencidas, ", ")),
			"Ofrecele al vecino generar la boleta con generar_boleta; cuando el pago se acredite, puede pedir el libre deuda.").Con(perfil.HGenerarBoleta)
	case len(enPlan) > 0:
		return perfil.Certificado{}, dominio.ErrRegla("deuda_en_plan", "clave",
			"no se puede emitir el libre deuda: hay cuotas incluidas en un plan de pagos ("+strings.Join(enPlan, ", ")+")",
			"El libre deuda se emite cuando se cancela el plan. Para un certificado con plan vigente, el vecino tiene que pedirlo en Rentas.")
	}
	hoy := s.hoy()
	return perfil.Certificado{Tipo: d.Tipo, Clave: d.Clave, Descripcion: d.Descripcion, Titular: d.Titular,
		Emitido: hoy, Vence: sumarDias(hoy, vigenciaCertificado), Leyenda: leyendaCertificado(d.Tipo, d.Clave, hoy)}, nil
}

func leyendaCertificado(tipo, clave, fecha string) string {
	objeto := "el inmueble de partida " + clave
	if tipo == perfil.ObjetoAutomotor {
		objeto = "el vehículo de patente " + clave
	}
	return fmt.Sprintf("Se certifica que al %s %s no registra deuda vencida de tasas municipales. No incluye impuestos provinciales ni multas del Juzgado de Faltas. "+
		"Vale 30 días desde su emisión y se verifica con su número y su código.", perfil.DiaEnPalabras(fecha), objeto)
}

// EmitirLibreDeuda emite el certificado (perfil.ConLibreDeuda). Con la misma
// clave de idempotencia devuelve el mismo certificado.
func (s *Store) EmitirLibreDeuda(ctx context.Context, in perfil.PedidoLibreDeuda) (perfil.Certificado, error) {
	p, err := in.Normalizar()
	if err != nil {
		return perfil.Certificado{}, err
	}
	clave := p.ClaveIdempotencia
	p.ClaveIdempotencia = ""
	huella := dominio.Huella(p)
	k, err := s.claveCertificados(ctx)
	if err != nil {
		return perfil.Certificado{}, err
	}
	var out perfil.Certificado
	err = s.escribir(ctx, func(tx *sql.Tx) error {
		if hecho, err := s.idemBuscar(ctx, tx, perfil.HEmitirLibreDeuda, clave, huella, &out); err != nil || hecho {
			return err
		}
		c, err := s.certificadoPosible(ctx, tx, p)
		if err != nil {
			return err
		}
		if c.Numero, err = numeroLibre(ctx, tx, prefijoCertificado, "certificados", "numero"); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO certificados(numero,tipo,clave,emitido,vence) VALUES(?,?,?,?,?)`,
			c.Numero, c.Tipo, c.Clave, c.Emitido, c.Vence); err != nil {
			return err
		}
		c.CodigoVerificacion = codigoCertificado(k, c.Numero, c.Tipo, c.Clave, c.Emitido, c.Vence)
		c.URLVerificacion = s.urlPublica() + "/verificar/" + c.Numero + "?codigo=" + c.CodigoVerificacion
		out = c
		return s.idemGuardar(ctx, tx, perfil.HEmitirLibreDeuda, clave, huella, out)
	})
	return out, err
}

// alfabetoCodigo es el de Crockford, el mismo de los números públicos.
const alfabetoCodigo = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"

// codigoCertificado firma el certificado con HMAC-SHA256 y toma 60 bits en
// doce caracteres fáciles de dictar (XXXX-XXXX-XXXX). Sin la clave no se
// puede fabricar un código válido para otro número.
func codigoCertificado(k []byte, numero, tipo, clave, emitido, vence string) string {
	m := hmac.New(sha256.New, k)
	m.Write([]byte("openmuni-libre-deuda-v1\n" + numero + "\n" + tipo + "\n" + clave + "\n" + emitido + "\n" + vence))
	sum := m.Sum(nil)
	var b [12]byte
	bits, n, j := uint64(0), 0, 0
	for _, x := range sum {
		bits = bits<<8 | uint64(x)
		n += 8
		for n >= 5 && j < 12 {
			n -= 5
			b[j] = alfabetoCodigo[(bits>>uint(n))&31]
			j++
		}
		if j == 12 {
			break
		}
	}
	return string(b[:4]) + "-" + string(b[4:8]) + "-" + string(b[8:])
}

// VerificarCertificado es la verificación pública de un certificado: dice si
// es válido, está vencido, anulado o no existe, sin datos personales. Un
// número o un código equivocados dan "inexistente" y cuentan un intento.
func (s *Store) VerificarCertificado(ctx context.Context, in perfil.ConsultaCertificado) (perfil.VerificacionCertificado, error) {
	num, okNum := canonico(prefijoCertificado, in.Numero)
	codigo, okCod := dominio.NormalizarClave(in.Codigo)
	out := perfil.VerificacionCertificado{Numero: strings.ToUpper(strings.TrimSpace(in.Numero)), Estado: perfil.CertificadoInexistente,
		Nota: "No hay un certificado con ese número y ese código. Revisá que estén copiados tal cual figuran en el certificado."}
	if !okNum {
		return out, nil
	}
	out.Numero = num
	recurso := "certificado:" + num
	if err := s.bloqueado(ctx, s.db, recurso); err != nil {
		return perfil.VerificacionCertificado{}, err
	}
	var tipo, clave, emitido, vence string
	var anulado sql.NullString
	err := s.db.QueryRowContext(ctx, `SELECT tipo,clave,emitido,vence,anulado FROM certificados WHERE numero=?`, num).
		Scan(&tipo, &clave, &emitido, &vence, &anulado)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return perfil.VerificacionCertificado{}, err
	}
	valido := false
	if err == nil && okCod {
		k, err := s.claveCertificados(ctx)
		if err != nil {
			return perfil.VerificacionCertificado{}, err
		}
		esperado, _ := dominio.NormalizarClave(codigoCertificado(k, num, tipo, clave, emitido, vence))
		valido = hmac.Equal([]byte(esperado), []byte(codigo))
	}
	if !valido {
		return out, s.fallo(ctx, recurso)
	}
	out = perfil.VerificacionCertificado{Numero: num, Tipo: tipo, Clave: clave, Emitido: emitido, Vence: vence}
	switch {
	case anulado.Valid:
		out.Estado, out.Nota = perfil.CertificadoAnulado, "El certificado fue anulado por el municipio el "+perfil.DiaEnPalabras(anulado.String)+": no tiene validez."
	case s.hoy() > vence:
		out.Estado, out.Nota = perfil.CertificadoVencido, "El certificado es auténtico pero venció el "+perfil.DiaEnPalabras(vence)+": hay que pedir uno nuevo."
	default:
		out.Estado, out.Nota = perfil.CertificadoValido, "El certificado es auténtico y está vigente hasta el "+perfil.DiaEnPalabras(vence)+"."
	}
	return out, nil
}

// AnularCertificado deja sin efecto un certificado (por ejemplo, emitido por
// error o con un pago revertido).
func (s *Store) AnularCertificado(ctx context.Context, numero, motivo string) error {
	num, ok := canonico(prefijoCertificado, numero)
	if !ok {
		return dominio.ErrFaltante("certificado_inexistente", "no existe ese certificado", "Revisá el número.")
	}
	if _, err := motivoObligatorio("motivo", motivo, true, "falta el motivo de la anulación", "Indicá por qué se anula."); err != nil {
		return err
	}
	return s.escribir(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE certificados SET anulado=? WHERE numero=? AND anulado IS NULL`, s.hoy(), num)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return dominio.ErrFaltante("certificado_inexistente", "no existe ese certificado o ya está anulado", "Revisá el número.")
		}
		return nil
	})
}
