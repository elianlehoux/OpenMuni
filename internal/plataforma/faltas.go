package plataforma

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"

	"openmuni/internal/dominio"
	"openmuni/internal/perfil"
)

// Juzgado de faltas: actas de infracción por patente o DNI, boleta con el
// descuento por pago voluntario, descargo (que hace perder el descuento) y la
// gestión del juzgado (alta de actas y resoluciones).

const (
	prefijoActa     = "ACT"
	prefijoDescargo = "DES"
	// diasDescuento por defecto, desde la fecha del acta.
	diasDescuento = 30
)

// ---- Carga de la semilla ----

func (s *Store) cargarFaltas(ctx context.Context, tx *sql.Tx, f *SemillaFaltas) error {
	if err := guardarConfig(ctx, tx, modFaltas, f.Config); err != nil {
		return err
	}
	montos := map[string]int64{}
	for _, i := range f.Infracciones {
		montos[i.Codigo] = centavos(i.Monto)
		if _, err := tx.ExecContext(ctx, `INSERT INTO infracciones(codigo,descripcion,ordenanza,monto) VALUES(?,?,?,?)
			ON CONFLICT(codigo) DO NOTHING`, i.Codigo, i.Descripcion, i.Ordenanza, montos[i.Codigo]); err != nil {
			return err
		}
	}
	dias := siCero(f.Config.DiasDescuento, diasDescuento)
	for _, a := range f.Actas {
		num, _ := canonico(prefijoActa, a.Numero)
		patente := ""
		if a.Patente != "" {
			patente, _ = dominio.NormalizarPatente("patente", a.Patente)
		}
		tit, _ := (perfil.Titular{DNI: a.DNI, CUIT: a.CUIT}).Normalizar()
		estado := siVacio(a.Estado, perfil.ActaPendiente)
		hasta := siVacio(a.DescuentoHasta, sumarDias(a.Fecha, dias))
		var montoRes, resuelta any
		if estado == perfil.ActaResuelta || estado == perfil.ActaPagada {
			if a.MontoResuelto > 0 {
				montoRes = centavos(a.MontoResuelto)
			}
			resuelta = a.Fecha
		}
		perdido := 0
		if estado != perfil.ActaPendiente {
			perdido = 1
		}
		var pagada any
		if estado == perfil.ActaPagada {
			pagada = a.Fecha
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO actas(numero,fecha,infraccion,patente,dni,cuit,nombre,lugar,inspector,monto,
			descuento_hasta,descuento_perdido,estado,monto_resuelto,resolucion,resuelta,pagada,creada)
			VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT(numero) DO NOTHING`,
			num, a.Fecha, a.Infraccion, patente, tit.DNI, tit.CUIT, a.Nombre, a.Lugar, a.Inspector, montos[a.Infraccion],
			hasta, perdido, estado, montoRes, a.Resolucion, resuelta, pagada, s.marcaTiempo()); err != nil {
			return err
		}
	}
	return nil
}

// ---- Lectura ----

type actaFila struct {
	numero, fecha, infraccion, ordenanza, patente, dni, cuit, nombre, lugar string
	monto                                                                   int64
	descuentoHasta                                                          string
	descuentoPerdido                                                        bool
	estado                                                                  string
	montoResuelto                                                           sql.NullInt64
	resolucion                                                              string
	descargo                                                                bool
	// Titular del automotor en rentas, si la patente está cargada.
	dniAuto, cuitAuto string
}

const consultaActas = `SELECT a.numero, a.fecha, i.descripcion, i.ordenanza, a.patente, a.dni, a.cuit, a.nombre, a.lugar, a.monto,
	a.descuento_hasta, a.descuento_perdido, a.estado, a.monto_resuelto, a.resolucion,
	EXISTS(SELECT 1 FROM descargos d WHERE d.acta=a.numero), COALESCE(o.dni,''), COALESCE(o.cuit,'')
	FROM actas a JOIN infracciones i ON i.codigo=a.infraccion
	LEFT JOIN objetos_imponibles o ON o.tipo='automotor' AND o.clave=a.patente AND a.patente<>''`

func leerActas(ctx context.Context, c consultor, where string, args ...any) ([]actaFila, error) {
	rows, err := c.QueryContext(ctx, consultaActas+" WHERE "+where+" ORDER BY a.fecha, a.numero", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []actaFila
	for rows.Next() {
		var a actaFila
		if err := rows.Scan(&a.numero, &a.fecha, &a.infraccion, &a.ordenanza, &a.patente, &a.dni, &a.cuit, &a.nombre, &a.lugar, &a.monto,
			&a.descuentoHasta, &a.descuentoPerdido, &a.estado, &a.montoResuelto, &a.resolucion, &a.descargo, &a.dniAuto, &a.cuitAuto); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// delTitular dice si la credencial es la del infractor del acta o la del
// titular del vehículo.
func (a actaFila) delTitular(t perfil.Titular) bool {
	return t.Coincide(a.dni, a.cuit) || (a.dniAuto+a.cuitAuto != "" && t.Coincide(a.dniAuto, a.cuitAuto))
}

func (a actaFila) impaga() bool {
	return a.estado == perfil.ActaPendiente || a.estado == perfil.ActaEnJuzgado || a.estado == perfil.ActaResuelta
}

func (a actaFila) pagable() bool {
	return a.estado == perfil.ActaPendiente || a.estado == perfil.ActaResuelta
}

func (a actaFila) conDescuento(al string) bool {
	return a.estado == perfil.ActaPendiente && !a.descuentoPerdido && a.descuentoHasta != "" && al <= a.descuentoHasta
}

func (a actaFila) montoVigente() int64 {
	if a.estado == perfil.ActaResuelta && a.montoResuelto.Valid {
		return a.montoResuelto.Int64
	}
	return a.monto
}

func montoConDescuento(m int64) int64 { return m - porcentaje(m, perfil.DescuentoFalta/100.0) }

// aPagar es lo que se paga por el acta si se paga el día al.
func (a actaFila) aPagar(al string) int64 {
	if a.conDescuento(al) {
		return montoConDescuento(a.monto)
	}
	return a.montoVigente()
}

func (a actaFila) multa(hoy, donde string) perfil.Multa {
	m := perfil.Multa{Numero: a.numero, Fecha: a.fecha, Infraccion: a.infraccion, Ordenanza: a.ordenanza, Patente: a.patente,
		Lugar: a.lugar, Estado: a.estado, Monto: imp(a.montoVigente()), DescargoPrevio: a.descargo,
		SePuedePagar: a.pagable(), Resolucion: a.resolucion}
	if a.conDescuento(hoy) {
		d := imp(montoConDescuento(a.monto))
		m.ConDescuento, m.MontoDescuento, m.DescuentoHasta = true, &d, a.descuentoHasta
	}
	switch a.estado {
	case perfil.ActaPendiente:
		if m.ConDescuento {
			m.QueHacer = fmt.Sprintf("Se puede pagar con el %d%% de descuento hasta el %s con generar_boleta_multa. Si el vecino no está de acuerdo, puede presentar un descargo, pero pierde el descuento.",
				perfil.DescuentoFalta, perfil.DiaEnPalabras(a.descuentoHasta))
		} else {
			m.QueHacer = "Venció el plazo del descuento: se paga el monto completo con generar_boleta_multa, o el vecino puede presentar un descargo."
		}
	case perfil.ActaEnJuzgado:
		m.QueHacer = strings.TrimSpace("Está en el juzgado esperando resolución: no se puede pagar hasta que se resuelva. " + donde)
	case perfil.ActaResuelta:
		m.QueHacer = "El juzgado resolvió: se paga el monto de la resolución con generar_boleta_multa."
	case perfil.ActaPagada:
		m.QueHacer = "Está pagada: no hay nada que hacer."
	case perfil.ActaAnulada:
		m.QueHacer = "Fue anulada: no hay que pagar nada."
	}
	return m
}

// ---- ConFaltas ----

// ConsultarMultas busca actas por número o por patente (perfil.ConFaltas).
// Sin credencial, o con solo DNI/CUIT, devuelve la vista pública; con una
// credencial que no coincide con ningún acta, "no encontrado".
func (s *Store) ConsultarMultas(ctx context.Context, in perfil.ConsultaMultas) (perfil.Multas, error) {
	c, err := in.Normalizar()
	if err != nil {
		return perfil.Multas{}, err
	}
	cfg, err := configModulo[ConfigFaltas](ctx, s.db, modFaltas)
	if err != nil {
		return perfil.Multas{}, err
	}
	publica := c.Titular.Vacio() || (c.Patente == "" && c.Acta == "")
	if publica {
		actas, err := s.actasDe(ctx, s.db, c)
		if err != nil {
			return perfil.Multas{}, err
		}
		return perfil.MultasPublicas(s.multas(actas, c.Patente, cfg.Donde)), nil
	}
	var out perfil.Multas
	err = s.acceder(ctx, recursoActas(c.Patente, c.Acta), func() error {
		actas, err := s.actasDe(ctx, s.db, c)
		if err != nil {
			return err
		}
		propias := slices.DeleteFunc(slices.Clone(actas), func(a actaFila) bool { return !a.delTitular(c.Titular) })
		if len(propias) == 0 && (len(actas) > 0 || c.Acta != "") {
			return errNoEncontrado("el acta o las multas de esa patente a nombre de ese titular")
		}
		out = s.multas(propias, c.Patente, cfg.Donde)
		return nil
	})
	return out, err
}

func recursoActas(patente, acta string) string {
	if acta != "" {
		return "acta:" + acta
	}
	return "multas:" + patente
}

// actasDe devuelve las actas (sin las anuladas) de una consulta: por número
// de acta, por patente o, solo para la vista pública, por DNI o CUIT.
func (s *Store) actasDe(ctx context.Context, c consultor, q perfil.ConsultaMultas) ([]actaFila, error) {
	cond := []string{"a.estado<>'anulada'"}
	var args []any
	switch {
	case q.Acta != "":
		num, ok := canonico(prefijoActa, q.Acta)
		if !ok {
			return nil, nil
		}
		cond, args = append(cond, "a.numero=?"), append(args, num)
		if q.Patente != "" {
			cond, args = append(cond, "a.patente=?"), append(args, q.Patente)
		}
	case q.Patente != "":
		cond, args = append(cond, "a.patente=?"), append(args, q.Patente)
	default:
		var alt []string
		if q.DNI != "" {
			alt, args = append(alt, "a.dni=?"), append(args, q.DNI)
		}
		if q.CUIT != "" {
			alt, args = append(alt, "a.cuit=?"), append(args, q.CUIT)
		}
		if len(alt) == 0 {
			return nil, nil
		}
		cond = append(cond, "("+strings.Join(alt, " OR ")+")")
	}
	return leerActas(ctx, c, strings.Join(cond, " AND "), args...)
}

func (s *Store) multas(actas []actaFila, patente, donde string) perfil.Multas {
	hoy := s.hoy()
	m := perfil.Multas{Vista: perfil.VistaDeudaTitular, Patente: patente, CalculadoAl: hoy, Multas: []perfil.Multa{}}
	var total, aprox int64
	for _, a := range actas {
		m.Multas = append(m.Multas, a.multa(hoy, donde))
		if a.impaga() {
			m.Cantidad++
			aprox += a.montoVigente()
		}
		if a.pagable() {
			total += a.aPagar(hoy)
		}
	}
	m.TieneMultas = m.Cantidad > 0
	if m.TieneMultas {
		t := imp(perfil.RedondearArriba(aprox, perfil.PasoTotalAproximado))
		m.TotalAproximado = &t
	}
	if total > 0 {
		t := imp(total)
		m.Total = &t
		m.ComoPagar = "Para pagar, generá la boleta con generar_boleta_multa y dale al vecino el link o el código de pago electrónico: él paga."
	}
	if !m.TieneMultas {
		m.QueHacer = "No hay multas impagas."
	}
	return m
}

// LiquidarBoletaMulta calcula la boleta de multas sin emitirla.
func (s *Store) LiquidarBoletaMulta(ctx context.Context, in perfil.PedidoBoletaMulta) (perfil.Liquidacion, error) {
	p, err := in.Normalizar()
	if err != nil {
		return perfil.Liquidacion{}, err
	}
	var liq perfil.Liquidacion
	err = s.acceder(ctx, recursoActas(p.Patente, strings.Join(p.Actas, ",")), func() error {
		liq, _, err = s.liquidarMultas(ctx, s.db, p)
		return err
	})
	return liq, err
}

func (s *Store) liquidarMultas(ctx context.Context, c consultor, p perfil.PedidoBoletaMulta) (perfil.Liquidacion, []itemCobro, error) {
	cfg, err := configModulo[ConfigFaltas](ctx, c, modFaltas)
	if err != nil {
		return perfil.Liquidacion{}, nil, err
	}
	var sel []actaFila
	if len(p.Actas) == 0 {
		actas, err := s.actasDe(ctx, c, perfil.ConsultaMultas{Patente: p.Patente})
		if err != nil {
			return perfil.Liquidacion{}, nil, err
		}
		propias := slices.DeleteFunc(actas, func(a actaFila) bool { return !a.delTitular(p.Titular) })
		if len(propias) == 0 {
			return perfil.Liquidacion{}, nil, errNoEncontrado("multas de esa patente a nombre de ese titular")
		}
		for _, a := range propias {
			if a.pagable() {
				sel = append(sel, a)
			}
		}
		if len(sel) == 0 {
			return perfil.Liquidacion{}, nil, dominio.ErrRegla("sin_multas_para_pagar", "patente", "no hay multas que se puedan pagar ahora",
				strings.TrimSpace("Las actas en el juzgado se pagan cuando se resuelven. "+cfg.Donde)).Con(perfil.HConsultarMultas)
		}
	} else {
		for _, n := range p.Actas {
			actas, err := s.actasDe(ctx, c, perfil.ConsultaMultas{Acta: n, Patente: p.Patente})
			if err != nil {
				return perfil.Liquidacion{}, nil, err
			}
			if len(actas) != 1 || !actas[0].delTitular(p.Titular) {
				return perfil.Liquidacion{}, nil, errNoEncontrado("el acta " + n + " a nombre de ese titular")
			}
			a := actas[0]
			switch a.estado {
			case perfil.ActaEnJuzgado:
				return perfil.Liquidacion{}, nil, dominio.ErrRegla("acta_en_juzgado", "actas",
					fmt.Sprintf("el acta %s está en el juzgado esperando resolución", a.numero),
					"No se puede pagar hasta que el juzgado resuelva; sacala de actas.")
			case perfil.ActaPagada:
				return perfil.Liquidacion{}, nil, dominio.ErrRegla("acta_pagada", "actas", fmt.Sprintf("el acta %s ya está pagada", a.numero),
					"Sacala de actas.")
			}
			sel = append(sel, a)
		}
	}
	hoy := s.hoy()
	hasta := sumarDias(hoy, diasValidezBoleta-1)
	for _, a := range sel {
		if a.conDescuento(hoy) && a.descuentoHasta < hasta {
			hasta = a.descuentoHasta
		}
	}
	liq := perfil.Liquidacion{CalculadoAl: hasta, ValidaHasta: hasta}
	var items []itemCobro
	var total int64
	for _, a := range sel {
		monto := a.aPagar(hasta)
		desc := fmt.Sprintf("Acta %s del %s: %s", a.numero, a.fecha, a.infraccion)
		if a.conDescuento(hasta) {
			desc += fmt.Sprintf(" (con %d%% de descuento por pago voluntario sobre %s)", perfil.DescuentoFalta, perfil.Pesos(a.monto))
		} else if a.estado == perfil.ActaResuelta {
			desc += " (monto fijado por el juzgado)"
		}
		liq.Items = append(liq.Items, perfil.ItemLiquidacion{Descripcion: desc, Importe: imp(monto)})
		items = append(items, itemCobro{acta: a.numero, importe: monto})
		total += monto
	}
	liq.Total = imp(total)
	liq.Concepto = "Multas del Juzgado de Faltas"
	if p.Patente != "" {
		liq.Concepto += " – patente " + p.Patente
	}
	return liq, items, nil
}

// GenerarBoletaMulta emite la boleta de multas que vio el vecino.
func (s *Store) GenerarBoletaMulta(ctx context.Context, in perfil.PedidoBoletaMulta, esperada perfil.Liquidacion) (perfil.Boleta, error) {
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
		if hecho, err = s.idemBuscar(ctx, tx, perfil.HGenerarBoletaMult, clave, huella, &out); err != nil || hecho {
			return err
		}
		liq, items, err := s.liquidarMultas(ctx, tx, p)
		if err != nil {
			return err
		}
		if dominio.Huella(liq) != dominio.Huella(esperada) {
			return errLiquidacionCambio
		}
		if out, err = s.insertarBoleta(ctx, tx, conceptoMulta, perfil.ObjetoAutomotor, p.Patente, liq, items); err != nil {
			return err
		}
		return s.idemGuardar(ctx, tx, perfil.HGenerarBoletaMult, clave, huella, out)
	})
	if err != nil || hecho {
		return out, err
	}
	return s.adjuntarCobro(ctx, perfil.HGenerarBoletaMult, clave, out)
}

// PrevisualizarDescargo valida que el acta sea del titular y admita descargo,
// y la devuelve como está hoy.
func (s *Store) PrevisualizarDescargo(ctx context.Context, in perfil.NuevoDescargo) (perfil.Multa, error) {
	d, err := in.Normalizar()
	if err != nil {
		return perfil.Multa{}, err
	}
	var m perfil.Multa
	err = s.acceder(ctx, recursoActas("", d.Acta), func() error {
		a, err := s.actaParaDescargo(ctx, s.db, d)
		if err != nil {
			return err
		}
		cfg, _ := configModulo[ConfigFaltas](ctx, s.db, modFaltas)
		m = a.multa(s.hoy(), cfg.Donde)
		return nil
	})
	return m, err
}

func (s *Store) actaParaDescargo(ctx context.Context, c consultor, d perfil.NuevoDescargo) (actaFila, error) {
	actas, err := s.actasDe(ctx, c, perfil.ConsultaMultas{Acta: d.Acta})
	if err != nil {
		return actaFila{}, err
	}
	if len(actas) != 1 || !actas[0].delTitular(perfil.Titular{DNI: d.Vecino.DNI}) {
		return actaFila{}, errNoEncontrado("el acta " + d.Acta + " a nombre de ese DNI")
	}
	a := actas[0]
	if a.descargo {
		return a, dominio.ErrConflicto("descargo_ya_presentado", fmt.Sprintf("ya hay un descargo presentado por el acta %s", a.numero),
			"Contale al vecino que el juzgado ya tiene su descargo; consultar_multas muestra cómo sigue.")
	}
	if a.estado != perfil.ActaPendiente {
		return a, dominio.ErrRegla("acta_sin_descargo", "acta", fmt.Sprintf("el acta %s está %s: ya no admite descargo", a.numero, strings.ReplaceAll(a.estado, "_", " ")),
			"Contale al vecino el estado del acta (consultar_multas).")
	}
	return a, nil
}

// PresentarDescargo registra el descargo: el acta pasa al juzgado y pierde
// el descuento por pago voluntario.
func (s *Store) PresentarDescargo(ctx context.Context, in perfil.NuevoDescargo) (perfil.Descargo, error) {
	d, err := in.Normalizar()
	if err != nil {
		return perfil.Descargo{}, err
	}
	clave := d.ClaveIdempotencia
	d.ClaveIdempotencia = ""
	huella := dominio.Huella(d)
	cfg, err := configModulo[ConfigFaltas](ctx, s.db, modFaltas)
	if err != nil {
		return perfil.Descargo{}, err
	}
	var out perfil.Descargo
	err = s.escribir(ctx, func(tx *sql.Tx) error {
		if hecho, err := s.idemBuscar(ctx, tx, perfil.HPresentarDescargo, clave, huella, &out); err != nil || hecho {
			return err
		}
		a, err := s.actaParaDescargo(ctx, tx, d)
		if err != nil {
			return err
		}
		num, err := numeroLibre(ctx, tx, prefijoDescargo, "descargos", "numero")
		if err != nil {
			return err
		}
		ahora := s.marcaTiempo()
		if _, err := tx.ExecContext(ctx, `INSERT INTO descargos(numero,acta,texto,nombre,dni,email,telefono,presentado) VALUES(?,?,?,?,?,?,?,?)`,
			num, a.numero, d.Texto, d.Vecino.Nombre, d.Vecino.DNI, d.Vecino.Email, d.Vecino.Telefono, ahora); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE actas SET estado=?, descuento_perdido=1 WHERE numero=?`, perfil.ActaEnJuzgado, a.numero); err != nil {
			return err
		}
		// Una boleta pendiente con descuento ya no vale para esta acta.
		if _, err := tx.ExecContext(ctx, `UPDATE boletas SET estado=? WHERE estado=? AND numero IN (SELECT boleta FROM boleta_actas WHERE acta=?)`,
			BoletaReemplazada, BoletaPendiente, a.numero); err != nil {
			return err
		}
		out = perfil.Descargo{Numero: num, Acta: a.numero, Presentado: ahora, Estado: perfil.ActaEnJuzgado,
			QueSigue: strings.TrimSpace("El juzgado lo analiza y resuelve: puede anular el acta, reducir el monto o confirmarlo. Mientras tanto no se puede pagar. " +
				"La resolución se consulta con consultar_multas. " + cfg.Donde)}
		return s.idemGuardar(ctx, tx, perfil.HPresentarDescargo, clave, huella, out)
	})
	return out, err
}

// ---- Gestión del juzgado ----

// NuevaActa es un acta que carga el juzgado o un inspector.
type NuevaActa struct {
	Fecha      string `json:"fecha"`
	Infraccion string `json:"infraccion"`
	Patente    string `json:"patente,omitempty"`
	DNI        string `json:"dni,omitempty"`
	CUIT       string `json:"cuit,omitempty"`
	Nombre     string `json:"nombre,omitempty"`
	Lugar      string `json:"lugar,omitempty"`
	Inspector  string `json:"inspector,omitempty"`
}

// ActaGestion es un acta vista por el juzgado.
type ActaGestion struct {
	perfil.Multa
	DNI      string `json:"dni,omitempty"`
	CUIT     string `json:"cuit,omitempty"`
	Nombre   string `json:"nombre,omitempty"`
	Descargo string `json:"descargo,omitempty"`
}

func faltaActa(numero string) error {
	return dominio.ErrFaltante("acta_inexistente", fmt.Sprintf("no existe el acta %q", numero), "Revisá el número de acta.")
}

// AltaActa carga un acta: el monto sale del código de infracción y el plazo
// del descuento, de la configuración del juzgado.
func (s *Store) AltaActa(ctx context.Context, in NuevaActa) (ActaGestion, error) {
	cfg, err := configModulo[ConfigFaltas](ctx, s.db, modFaltas)
	if err != nil {
		return ActaGestion{}, err
	}
	fecha := strings.TrimSpace(in.Fecha)
	if fecha == "" {
		fecha = s.hoy()
	}
	if !fechaValida(fecha) || fecha > s.hoy() {
		return ActaGestion{}, dominio.ErrInvalido("fecha_invalida", "fecha", "la fecha del acta no es válida o es futura", "Usá AAAA-MM-DD, hoy o antes.")
	}
	codigo, err := dominio.ID("infraccion", in.Infraccion, "")
	if err != nil {
		return ActaGestion{}, err
	}
	var patente string
	if strings.TrimSpace(in.Patente) != "" {
		if patente, err = dominio.NormalizarPatente("patente", in.Patente); err != nil {
			return ActaGestion{}, err
		}
	}
	tit, err := (perfil.Titular{DNI: in.DNI, CUIT: in.CUIT}).Normalizar()
	if err != nil {
		return ActaGestion{}, err
	}
	if patente == "" && tit.Vacio() {
		return ActaGestion{}, dominio.ErrInvalido("dato_faltante", "patente", "el acta necesita la patente o el DNI o CUIT del infractor",
			"Cargá la patente del vehículo o el documento del infractor.")
	}
	campos := map[string]*string{"nombre": &in.Nombre, "lugar": &in.Lugar, "inspector": &in.Inspector}
	for _, k := range []string{"nombre", "lugar", "inspector"} {
		if *campos[k], err = dominio.Linea(k, *campos[k], false, dominio.MaxDireccion); err != nil {
			return ActaGestion{}, err
		}
	}
	var num string
	err = s.escribir(ctx, func(tx *sql.Tx) error {
		var monto int64
		err := tx.QueryRowContext(ctx, `SELECT monto FROM infracciones WHERE codigo=?`, codigo).Scan(&monto)
		if errors.Is(err, sql.ErrNoRows) {
			return dominio.ErrInvalido("infraccion_inexistente", "infraccion", fmt.Sprintf("no existe la infracción %q", codigo),
				"Usá un código del nomenclador de infracciones de la semilla.")
		}
		if err != nil {
			return err
		}
		if num, err = numeroLibre(ctx, tx, prefijoActa, "actas", "numero"); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO actas(numero,fecha,infraccion,patente,dni,cuit,nombre,lugar,inspector,monto,descuento_hasta,estado,creada)
			VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)`, num, fecha, codigo, patente, tit.DNI, tit.CUIT, in.Nombre, in.Lugar, in.Inspector, monto,
			sumarDias(fecha, siCero(cfg.DiasDescuento, diasDescuento)), perfil.ActaPendiente, s.marcaTiempo())
		return err
	})
	if err != nil {
		return ActaGestion{}, err
	}
	return s.VerActa(ctx, num)
}

// Resolución de un acta por el juzgado.
type Resolucion struct {
	// Anular deja el acta sin efecto; si no, MontoCentavos es lo que hay que
	// pagar (cero o ausente: el monto original del acta).
	Anular        bool   `json:"anular,omitempty"`
	MontoCentavos int64  `json:"monto_centavos,omitempty"`
	Texto         string `json:"texto"`
}

// ResolverActa registra la resolución del juez: anula el acta o fija el
// monto a pagar (sin descuento). Solo para actas pendientes o en el juzgado.
func (s *Store) ResolverActa(ctx context.Context, numero string, r Resolucion) (ActaGestion, error) {
	num, ok := canonico(prefijoActa, numero)
	if !ok {
		return ActaGestion{}, faltaActa(numero)
	}
	texto, err := motivoObligatorio("texto", r.Texto, true, "falta el texto de la resolución", "Escribí la resolución: el vecino la ve.")
	if err != nil {
		return ActaGestion{}, err
	}
	if r.MontoCentavos < 0 || (r.Anular && r.MontoCentavos != 0) {
		return ActaGestion{}, dominio.ErrInvalido("monto_invalido", "monto_centavos", "el monto no es válido",
			"Mandá un monto positivo en centavos, o anular sin monto.")
	}
	err = s.escribir(ctx, func(tx *sql.Tx) error {
		var estado string
		var monto int64
		err := tx.QueryRowContext(ctx, `SELECT estado, monto FROM actas WHERE numero=?`, num).Scan(&estado, &monto)
		if errors.Is(err, sql.ErrNoRows) {
			return faltaActa(num)
		}
		if err != nil {
			return err
		}
		if estado != perfil.ActaPendiente && estado != perfil.ActaEnJuzgado {
			return dominio.ErrConflicto("acta_cerrada", fmt.Sprintf("el acta %s está %s", num, estado), "Solo se resuelven actas pendientes o en el juzgado.")
		}
		nuevo, montoRes := perfil.ActaResuelta, any(siCero64(r.MontoCentavos, monto))
		if r.Anular {
			nuevo, montoRes = perfil.ActaAnulada, nil
		}
		if _, err := tx.ExecContext(ctx, `UPDATE actas SET estado=?, monto_resuelto=?, resolucion=?, resuelta=?, descuento_perdido=1 WHERE numero=?`,
			nuevo, montoRes, texto, s.hoy(), num); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `UPDATE boletas SET estado=? WHERE estado=? AND numero IN (SELECT boleta FROM boleta_actas WHERE acta=?)`,
			BoletaReemplazada, BoletaPendiente, num)
		return err
	})
	if err != nil {
		return ActaGestion{}, err
	}
	return s.VerActa(ctx, num)
}

func siCero64(v, def int64) int64 {
	if v <= 0 {
		return def
	}
	return v
}

// VerActa devuelve un acta con los datos del infractor, para el juzgado.
func (s *Store) VerActa(ctx context.Context, numero string) (ActaGestion, error) {
	num, ok := canonico(prefijoActa, numero)
	if !ok {
		return ActaGestion{}, faltaActa(numero)
	}
	l, err := s.ListarActas(ctx, "", "", num)
	if err != nil {
		return ActaGestion{}, err
	}
	if len(l) != 1 {
		return ActaGestion{}, faltaActa(num)
	}
	return l[0], nil
}

// ListarActas lista actas por patente y estado (vacíos: todas).
func (s *Store) ListarActas(ctx context.Context, patente, estado, numero string) ([]ActaGestion, error) {
	cond := []string{"1=1"}
	var args []any
	if strings.TrimSpace(patente) != "" {
		p, err := dominio.NormalizarPatente("patente", patente)
		if err != nil {
			return nil, err
		}
		cond, args = append(cond, "a.patente=?"), append(args, p)
	}
	if estado != "" {
		if !contiene(estadosActa, estado) {
			return nil, dominio.ErrInvalido("estado_invalido", "estado", fmt.Sprintf("el estado %q no existe", estado),
				"Usá pendiente, en_juzgado, resuelta, pagada o anulada.")
		}
		cond, args = append(cond, "a.estado=?"), append(args, estado)
	}
	if numero != "" {
		cond, args = append(cond, "a.numero=?"), append(args, numero)
	}
	actas, err := leerActas(ctx, s.db, strings.Join(cond, " AND "), args...)
	if err != nil {
		return nil, err
	}
	cfg, _ := configModulo[ConfigFaltas](ctx, s.db, modFaltas)
	out := make([]ActaGestion, 0, len(actas))
	hoy := s.hoy()
	for _, a := range actas {
		g := ActaGestion{Multa: a.multa(hoy, cfg.Donde), DNI: a.dni, CUIT: a.cuit, Nombre: a.nombre}
		if a.descargo {
			_ = s.db.QueryRowContext(ctx, `SELECT texto FROM descargos WHERE acta=?`, a.numero).Scan(&g.Descargo)
		}
		out = append(out, g)
	}
	return out, nil
}
