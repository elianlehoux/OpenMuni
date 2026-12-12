package plataforma

import (
	"bytes"
	"context"
	"encoding/csv"
	"errors"
	"strings"
	"testing"
	"time"

	"openmuni/internal/dominio"
	"openmuni/internal/perfil"
)

var ctxr = context.Background()

// Objetos de la semilla de Libertador San Martín.
var (
	partidaAlDia    = perfil.ObjetoTributario{Tipo: "inmueble", Clave: "12-0345-6"} // Ana Pérez, DNI 30111222
	partidaVencida  = perfil.ObjetoTributario{Tipo: "inmueble", Clave: "12-0412-3"} // Juan Gómez, DNI 25444555
	partidaVieja    = perfil.ObjetoTributario{Tipo: "inmueble", Clave: "15-1180-0"} // María Rodríguez, DNI 22333444
	partidaEnPlan   = perfil.ObjetoTributario{Tipo: "inmueble", Clave: "15-1201-7"} // Carlos Benítez, DNI 27888999
	partidaApremio  = perfil.ObjetoTributario{Tipo: "inmueble", Clave: "18-0077-2"} // sucesión, CUIT 20-10234567-4
	titularAna      = perfil.Titular{DNI: "30.111.222"}
	titularGomez    = perfil.Titular{DNI: "25444555"}
	titularRodrigue = perfil.Titular{DNI: "22333444"}
)

func fijarDia(s *Store, fecha string) {
	t, _ := time.Parse(time.DateOnly, fecha)
	s.FijarReloj(func() time.Time { return t.Add(15 * time.Hour) }) // 12:00 en Argentina
}

func TestMora_SegundoVencimientoEInteresDiario(t *testing.T) {
	q := cuotaFila{monto1: 1_000_000, monto2: 1_050_000, vence1: "2026-11-10", vence2: "2026-11-20", interes: 0.001, estado: "pendiente"}
	cal := calendario{}
	casos := []struct {
		al     string
		estado string
		total  int64
		mora   int
	}{
		{"2026-11-05", perfil.CuotaAVencer, 1_000_000, 0},
		{"2026-11-10", perfil.CuotaAVencer, 1_000_000, 0}, // el día del vencimiento todavía vale el monto original
		{"2026-11-11", perfil.CuotaVencida, 1_050_000, 1},
		{"2026-11-20", perfil.CuotaVencida, 1_050_000, 10},
		{"2026-11-30", perfil.CuotaVencida, 1_050_000 + 10_500, 20}, // 10 días × 0,1 % sobre el monto con recargo
	}
	for _, c := range casos {
		k := calcular(q, c.al, cal)
		if k.estado != c.estado || k.total != c.total || k.diasMora != c.mora || k.recargo != k.total-q.monto1 {
			t.Errorf("al %s: %+v; esperaba %s %d (mora %d)", c.al, k, c.estado, c.total, c.mora)
		}
	}
	// Un vencimiento en día inhábil pasa al hábil siguiente.
	q.vence1, q.vence2 = "2026-11-14", "" // sábado
	if k := calcular(q, "2026-11-16", cal); k.estado != perfil.CuotaAVencer {
		t.Errorf("vencimiento del sábado pasa al lunes: %+v", k)
	}
	if k := calcular(q, "2026-11-16", calendario{"2026-11-16": true}); k.estado != perfil.CuotaAVencer {
		t.Errorf("con el lunes feriado pasa al martes: %+v", k)
	}
	if k := calcular(q, "2026-11-17", cal); k.estado != perfil.CuotaVencida || k.total != 1_000_000+1_000 {
		t.Errorf("sin segundo vencimiento, interés desde el primero: %+v", k)
	}
	// En plan no suma recargos; en apremio cuenta como vencida.
	q.estado = "en_plan"
	if k := calcular(q, "2027-06-01", cal); k.estado != perfil.CuotaEnPlan || k.total != q.monto1 {
		t.Errorf("en plan: %+v", k)
	}
	q.estado = "en_apremio"
	if k := calcular(q, "2026-11-01", cal); k.estado != perfil.CuotaEnApremio {
		t.Errorf("en apremio: %+v", k)
	}
}

func TestDigitoVerificador_CodigoDePago(t *testing.T) {
	c, err := CodigoPagoElectronico("0473", "01", 42, 2_236_500, "2026-12-16")
	if err != nil {
		t.Fatal(err)
	}
	if len(c) != 44 || !CodigoPagoValido(c) {
		t.Fatalf("código %q inválido", c)
	}
	if !strings.HasPrefix(c, "047301000000000042000002236500202612160000") {
		t.Fatalf("estructura inesperada: %s", c)
	}
	// Cualquier dígito cambiado se detecta.
	for i := range 44 {
		for d := byte('0'); d <= '9'; d++ {
			if d == c[i] {
				continue
			}
			mal := c[:i] + string(d) + c[i+1:]
			if CodigoPagoValido(mal) {
				t.Fatalf("no detectó el cambio en la posición %d: %s", i, mal)
			}
		}
	}
	// Ejemplo calculado a mano: pesos 3,1,3,1... desde la derecha.
	if DigitoVerificador("123") != '6' { // 3·3 + 2·1 + 1·3 = 14 → 6
		t.Fatal("dígito verificador mal calculado")
	}
	for _, mal := range [][]any{{"473", "01"}, {"0473", "1"}, {"04A3", "01"}} {
		if _, err := CodigoPagoElectronico(mal[0].(string), mal[1].(string), 1, 100, "2026-12-16"); err == nil {
			t.Errorf("aceptó ente/concepto %v", mal)
		}
	}
	if CodigoPagoValido(c[:43]) || CodigoPagoValido(c[:43]+"x") {
		t.Fatal("aceptó un código de largo o caracteres inválidos")
	}
}

func TestDeuda_PrivacidadSinIdentidad(t *testing.T) {
	s := nuevaPrueba(t)
	d, err := s.ConsultarDeuda(ctxr, perfil.ConsultaDeuda{ObjetoTributario: partidaVieja})
	if err != nil {
		t.Fatal(err)
	}
	if d.Vista != perfil.VistaDeudaPublica || !d.TieneDeuda || d.TotalAproximado == nil {
		t.Fatalf("vista pública: %+v", d)
	}
	if d.Titular != "" || d.Descripcion != "" || len(d.Cuotas) > 0 || d.DeudaVencida != nil || d.ComoPagar != "" {
		t.Fatalf("la vista pública muestra datos del titular: %+v", d)
	}
	if d.TotalAproximado.Centavos%perfil.PasoTotalAproximado != 0 {
		t.Fatalf("total sin redondear: %v", d.TotalAproximado)
	}
	tit, err := s.ConsultarDeuda(ctxr, perfil.ConsultaDeuda{ObjetoTributario: partidaVieja, Titular: titularRodrigue})
	if err != nil {
		t.Fatal(err)
	}
	if tit.DeudaVencida.Centavos > d.TotalAproximado.Centavos || d.TotalAproximado.Centavos-tit.DeudaVencida.Centavos >= perfil.PasoTotalAproximado {
		t.Fatalf("redondeo: exacto %v, aproximado %v", tit.DeudaVencida, d.TotalAproximado)
	}
	// Al día: la vista pública no dice ningún monto.
	d, _ = s.ConsultarDeuda(ctxr, perfil.ConsultaDeuda{ObjetoTributario: partidaAlDia})
	if d.TieneDeuda || d.TotalAproximado != nil {
		t.Fatalf("al día: %+v", d)
	}
	// DNI equivocado: "no encontrado", igual que una partida inexistente, y
	// cuenta intentos hasta bloquear.
	for i := range perfil.MaxIntentos {
		_, err := s.ConsultarDeuda(ctxr, perfil.ConsultaDeuda{ObjetoTributario: partidaVieja, Titular: perfil.Titular{DNI: "11111111"}})
		if !errors.Is(err, perfil.ErrNoEncontrado) {
			t.Fatalf("intento %d: %v", i, err)
		}
	}
	if _, err := s.ConsultarDeuda(ctxr, perfil.ConsultaDeuda{ObjetoTributario: partidaVieja, Titular: titularRodrigue}); !errors.Is(err, perfil.ErrDemasiadosIntentos) {
		t.Fatalf("después de %d fallos: %v", perfil.MaxIntentos, err)
	}
	_, err = s.ConsultarDeuda(ctxr, perfil.ConsultaDeuda{ObjetoTributario: perfil.ObjetoTributario{Tipo: "inmueble", Clave: "99-9999-9"}, Titular: titularAna})
	if !errors.Is(err, perfil.ErrNoEncontrado) {
		t.Fatalf("partida inexistente: %v", err)
	}
}

func TestDeuda_DetalleDelTitular(t *testing.T) {
	s := nuevaPrueba(t) // lunes 14 de diciembre de 2026
	d, err := s.ConsultarDeuda(ctxr, perfil.ConsultaDeuda{ObjetoTributario: partidaVencida, Titular: titularGomez})
	if err != nil {
		t.Fatal(err)
	}
	if !d.TieneDeuda || d.Titular != "Juan Gómez" || d.Vista != perfil.VistaDeudaTitular {
		t.Fatalf("deuda: %+v", d)
	}
	porPeriodo := map[string]perfil.CuotaDeuda{}
	for _, c := range d.Cuotas {
		porPeriodo[c.Periodo] = c
	}
	nov, dic, ene := porPeriodo["2026-11"], porPeriodo["2026-12"], porPeriodo["2027-01"]
	if nov.Estado != perfil.CuotaVencida || nov.Recargo.Centavos <= 2_130_000*5/100 {
		t.Errorf("noviembre (pasó el segundo vencimiento, suma interés): %+v", nov)
	}
	if dic.Estado != perfil.CuotaVencida || dic.Total.Centavos != 2_236_500 {
		t.Errorf("diciembre (entre vencimientos, 5 %% de recargo): %+v", dic)
	}
	if ene.Estado != perfil.CuotaAVencer || ene.Total.Centavos != 2_130_000 {
		t.Errorf("enero (a vencer): %+v", ene)
	}
	if _, ok := porPeriodo["2027-03"]; ok {
		t.Error("lista cuotas que vencen en más de 60 días")
	}
	if d.DeudaVencida.Centavos != nov.Total.Centavos+dic.Total.Centavos {
		t.Errorf("total vencido %v", d.DeudaVencida)
	}
	// Exenta: no aparece; apremio: marcado; en plan: sin recargos.
	ap, _ := s.ConsultarDeuda(ctxr, perfil.ConsultaDeuda{ObjetoTributario: partidaApremio, Titular: perfil.Titular{CUIT: "20102345674"}})
	if !ap.EnApremio || !ap.TieneDeuda {
		t.Errorf("apremio: %+v", ap)
	}
	pl, _ := s.ConsultarDeuda(ctxr, perfil.ConsultaDeuda{ObjetoTributario: partidaEnPlan, Titular: perfil.Titular{DNI: "27888999"}})
	if pl.TieneDeuda || pl.QueHacer == "" {
		t.Errorf("en plan no es deuda vencida: %+v", pl)
	}
}

func TestBoleta_LiquidacionYPago(t *testing.T) {
	s := nuevaPrueba(t)
	p := perfil.PedidoBoleta{ObjetoTributario: partidaVencida, Titular: titularGomez}
	liq, err := s.LiquidarBoleta(ctxr, p)
	if err != nil {
		t.Fatal(err)
	}
	if len(liq.Items) != 2 || liq.ValidaHasta != "2026-12-16" {
		t.Fatalf("liquidación: %+v", liq)
	}
	if contarFilas(t, s, "boletas") != 0 {
		t.Fatal("liquidar escribió una boleta")
	}
	b, err := s.GenerarBoleta(ctxr, p, liq)
	if err != nil {
		t.Fatal(err)
	}
	if !CodigoPagoValido(b.CodigoPago) || b.Total != liq.Total || !strings.Contains(b.LinkPago, "/pagos/simulada/COB-") {
		t.Fatalf("boleta: %+v", b)
	}
	// Una liquidación que no es la que vio el vecino no se emite.
	otra := liq
	otra.Total = imp(liq.Total.Centavos - 1)
	if _, err := s.GenerarBoleta(ctxr, p, otra); codigo(err) != "liquidacion_cambio" {
		t.Fatalf("liquidación distinta: %v", err)
	}
	// Un pago por otro importe no se imputa; por el total, sí, una vez.
	if _, err := s.RegistrarPago(ctxr, PagoManual{Boleta: b.Numero, ImporteCentavos: 100}); codigo(err) != "importe_distinto" {
		t.Fatalf("pago parcial: %v", err)
	}
	pagada, err := s.RegistrarPago(ctxr, PagoManual{Boleta: b.Numero, ImporteCentavos: b.Total.Centavos, Referencia: "caja 1"})
	if err != nil || pagada.Estado != BoletaPagada {
		t.Fatalf("pago: %+v %v", pagada, err)
	}
	if _, err := s.RegistrarPago(ctxr, PagoManual{Boleta: b.Numero, ImporteCentavos: b.Total.Centavos}); codigo(err) != "boleta_pagada" {
		t.Fatalf("pago doble: %v", err)
	}
	d, _ := s.ConsultarDeuda(ctxr, perfil.ConsultaDeuda{ObjetoTributario: partidaVencida, Titular: titularGomez})
	if d.TieneDeuda {
		t.Fatalf("después de pagar sigue con deuda: %+v", d)
	}
	// Sin deuda vencida, la boleta es por la próxima cuota.
	liq, err = s.LiquidarBoleta(ctxr, p)
	if err != nil || len(liq.Items) != 1 || liq.Items[0].Periodo != "2027-01" {
		t.Fatalf("próxima cuota: %+v %v", liq, err)
	}
	// Una cuota en plan o en apremio no entra en una boleta común.
	_, err = s.LiquidarBoleta(ctxr, perfil.PedidoBoleta{ObjetoTributario: partidaApremio, Titular: perfil.Titular{CUIT: "20-10234567-4"}, Periodos: []string{"2026-02"}})
	if codigo(err) != "cuota_en_apremio" {
		t.Fatalf("apremio: %v", err)
	}
}

func TestBoleta_ConciliacionPorPasarela(t *testing.T) {
	s := nuevaPrueba(t)
	p := perfil.PedidoBoleta{ObjetoTributario: partidaVieja, Titular: titularRodrigue}
	liq, _ := s.LiquidarBoleta(ctxr, p)
	b, err := s.GenerarBoleta(ctxr, p, liq)
	if err != nil {
		t.Fatal(err)
	}
	g, _ := s.VerBoleta(ctxr, b.Numero)
	// Un aviso de la pasarela sin pago no cambia nada.
	if c, err := s.ConciliarCobro(ctxr, g.CobroID); err != nil || c.Estado != BoletaPendiente {
		t.Fatalf("conciliar sin pago: %+v %v", c, err)
	}
	if err := s.Pasarela().(*PasarelaSimulada).SimularPago(g.CobroID); err != nil {
		t.Fatal(err)
	}
	for range 2 { // el aviso puede llegar dos veces
		if c, err := s.ConciliarCobro(ctxr, g.CobroID); err != nil || c.Estado != BoletaPagada {
			t.Fatalf("conciliar: %+v %v", c, err)
		}
	}
	if n := contarFilas(t, s, "pagos"); n != 1 {
		t.Fatalf("pagos registrados: %d", n)
	}
	if _, err := s.ConciliarCobro(ctxr, "COB-NOEXISTE"); codigo(err) != "cobro_inexistente" {
		t.Fatalf("cobro inexistente: %v", err)
	}
}

func TestBoleta_SegundaBoletaReemplazaALaPrimera(t *testing.T) {
	s := nuevaPrueba(t)
	p := perfil.PedidoBoleta{ObjetoTributario: partidaVencida, Titular: titularGomez}
	liq, _ := s.LiquidarBoleta(ctxr, p)
	b1, _ := s.GenerarBoleta(ctxr, p, liq)
	b2, err := s.GenerarBoleta(ctxr, p, liq)
	if err != nil || b2.Numero == b1.Numero {
		t.Fatalf("segunda boleta: %+v %v", b2, err)
	}
	if g, _ := s.VerBoleta(ctxr, b1.Numero); g.Estado != BoletaReemplazada {
		t.Fatalf("la primera quedó %s", g.Estado)
	}
}

func TestPlanDePago_SimulaSinAdherir(t *testing.T) {
	s := nuevaPrueba(t)
	sim, err := s.SimularPlanDePago(ctxr, perfil.ConsultaDeuda{ObjetoTributario: partidaVieja, Titular: titularRodrigue})
	if err != nil {
		t.Fatal(err)
	}
	if len(sim.Opciones) == 0 || sim.ComoAdherir == "" || !strings.Contains(sim.Aviso, "no adhiere") {
		t.Fatalf("simulación: %+v", sim)
	}
	for _, o := range sim.Opciones {
		if o.TotalFinanciado.Centavos < sim.DeudaIncluida.Centavos || o.ValorCuota.Centavos < 1_500_000 {
			t.Errorf("opción %+v", o)
		}
	}
	if _, err := s.SimularPlanDePago(ctxr, perfil.ConsultaDeuda{ObjetoTributario: partidaAlDia, Titular: titularAna}); codigo(err) != "sin_deuda_vencida" {
		t.Fatalf("sin deuda: %v", err)
	}
	if _, err := s.SimularPlanDePago(ctxr, perfil.ConsultaDeuda{ObjetoTributario: partidaVieja}); codigo(err) != "credencial_faltante" {
		t.Fatalf("sin titular: %v", err)
	}
	if contarFilas(t, s, "boletas") != 0 {
		t.Fatal("simular escribió algo")
	}
	if c := cuotaFrancesa(1_200_000, 0, 12); c != 100_000 {
		t.Fatalf("sin interés: %d", c)
	}
	if c := cuotaFrancesa(1_000_000, 0.02, 12); c != 94_560 {
		t.Fatalf("francés: %d", c)
	}
}

func TestLibreDeuda_BloqueadoPorDeuda(t *testing.T) {
	s := nuevaPrueba(t)
	casos := []struct {
		o      perfil.ObjetoTributario
		t      perfil.Titular
		codigo string
	}{
		{partidaVencida, titularGomez, "tiene_deuda"},
		{partidaEnPlan, perfil.Titular{DNI: "27888999"}, "deuda_en_plan"},
		{partidaApremio, perfil.Titular{CUIT: "20102345674"}, "deuda_en_apremio"},
		{perfil.ObjetoTributario{Tipo: "comercio", Clave: "SH-00412"}, perfil.Titular{CUIT: "30715551248"}, "tipo_sin_libre_deuda"},
	}
	for _, c := range casos {
		_, err := s.EmitirLibreDeuda(ctxr, perfil.PedidoLibreDeuda{ObjetoTributario: c.o, Titular: c.t})
		if codigo(err) != c.codigo {
			t.Errorf("%s: %v", c.o.Clave, err)
		}
	}
	if contarFilas(t, s, "certificados") != 0 {
		t.Fatal("emitió un certificado con deuda")
	}
}

func TestLibreDeuda_EmisionYVerificacion(t *testing.T) {
	s := nuevaPrueba(t)
	s.FijarURLPublica("https://tramites.example.gob.ar/")
	p := perfil.PedidoLibreDeuda{ObjetoTributario: partidaAlDia, Titular: titularAna}
	vista, err := s.PrevisualizarLibreDeuda(ctxr, p)
	if err != nil || vista.Numero != "" || vista.CodigoVerificacion != "" || vista.Vence != "2027-01-13" {
		t.Fatalf("vista previa: %+v %v", vista, err)
	}
	c, err := s.EmitirLibreDeuda(ctxr, p)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(c.Numero, "LD-") || len(c.CodigoVerificacion) != 14 ||
		c.URLVerificacion != "https://tramites.example.gob.ar/verificar/"+c.Numero+"?codigo="+c.CodigoVerificacion {
		t.Fatalf("certificado: %+v", c)
	}
	// Válido, también con el código en minúsculas y sin guiones.
	for _, cod := range []string{c.CodigoVerificacion, strings.ToLower(strings.ReplaceAll(c.CodigoVerificacion, "-", ""))} {
		v, err := s.VerificarCertificado(ctxr, perfil.ConsultaCertificado{Numero: strings.ToLower(c.Numero), Codigo: cod})
		if err != nil || v.Estado != perfil.CertificadoValido || v.Clave != partidaAlDia.Clave {
			t.Fatalf("verificar %q: %+v %v", cod, v, err)
		}
	}
	// Código de otro certificado o número inexistente: "inexistente".
	mal := []byte(c.CodigoVerificacion)
	mal[0] = map[bool]byte{true: 'B', false: 'A'}[mal[0] == 'A']
	if v, _ := s.VerificarCertificado(ctxr, perfil.ConsultaCertificado{Numero: c.Numero, Codigo: string(mal)}); v.Estado != perfil.CertificadoInexistente || v.Vence != "" {
		t.Fatalf("código falso: %+v", v)
	}
	if v, _ := s.VerificarCertificado(ctxr, perfil.ConsultaCertificado{Numero: "LD-0000-0000", Codigo: c.CodigoVerificacion}); v.Estado != perfil.CertificadoInexistente {
		t.Fatalf("número inexistente: %+v", v)
	}
	// Otra plataforma con otra clave no puede validar el código.
	otra := nuevaPrueba(t)
	if v, _ := otra.VerificarCertificado(ctxr, perfil.ConsultaCertificado{Numero: c.Numero, Codigo: c.CodigoVerificacion}); v.Estado != perfil.CertificadoInexistente {
		t.Fatalf("otra base: %+v", v)
	}
	// Vencido a los 30 días.
	fijarDia(s, "2027-01-14")
	if v, _ := s.VerificarCertificado(ctxr, perfil.ConsultaCertificado{Numero: c.Numero, Codigo: c.CodigoVerificacion}); v.Estado != perfil.CertificadoVencido {
		t.Fatalf("vencido: %+v", v)
	}
	if err := s.AnularCertificado(ctxr, c.Numero, "emitido por error"); err != nil {
		t.Fatal(err)
	}
	if v, _ := s.VerificarCertificado(ctxr, perfil.ConsultaCertificado{Numero: c.Numero, Codigo: c.CodigoVerificacion}); v.Estado != perfil.CertificadoAnulado {
		t.Fatalf("anulado: %+v", v)
	}
	// Probar códigos al azar bloquea la verificación de ese número.
	for range perfil.MaxIntentos {
		s.VerificarCertificado(ctxr, perfil.ConsultaCertificado{Numero: c.Numero, Codigo: "AAAA-AAAA-AAAA"})
	}
	if _, err := s.VerificarCertificado(ctxr, perfil.ConsultaCertificado{Numero: c.Numero, Codigo: c.CodigoVerificacion}); !errors.Is(err, perfil.ErrDemasiadosIntentos) {
		t.Fatalf("sin bloqueo: %v", err)
	}
}

func TestLibreDeuda_ClaveFijaEntreReinicios(t *testing.T) {
	k := bytes.Repeat([]byte("k"), 32)
	a, b := nuevaPrueba(t), nuevaPrueba(t)
	if err := errors.Join(a.FijarClaveCertificados(k), b.FijarClaveCertificados(k)); err != nil {
		t.Fatal(err)
	}
	if err := a.FijarClaveCertificados([]byte("corta")); err == nil {
		t.Fatal("aceptó una clave corta")
	}
	c1 := codigoCertificado(k, "LD-1", "inmueble", "1", "2026-12-14", "2027-01-13")
	if c1 != codigoCertificado(k, "LD-1", "inmueble", "1", "2026-12-14", "2027-01-13") ||
		c1 == codigoCertificado(k, "LD-1", "inmueble", "1", "2026-12-14", "2027-01-14") {
		t.Fatal("el código no depende solo de los datos firmados")
	}
	if _, ok := dominio.NormalizarClave(c1); !ok {
		t.Fatalf("el código %q no se puede dictar con el alfabeto de las claves", c1)
	}
}

func TestMorosos_CSV(t *testing.T) {
	s := nuevaPrueba(t)
	l, err := s.Morosos(ctxr, "servicios-propiedad")
	if err != nil {
		t.Fatal(err)
	}
	claves := map[string]Moroso{}
	for _, m := range l {
		claves[m.Clave] = m
	}
	if _, ok := claves["12-0345-6"]; ok {
		t.Error("lista una partida al día")
	}
	if _, ok := claves["18-0099-5"]; ok {
		t.Error("lista una partida exenta")
	}
	if m := claves["15-1180-0"]; m.CuotasVencidas != 9 || m.Desde != "2026-04" || m.Actualizada <= m.Original {
		t.Errorf("deuda vieja: %+v", m)
	}
	if !claves["18-0077-2"].EnApremio {
		t.Error("no marca el apremio")
	}
	if l[0].Actualizada < l[len(l)-1].Actualizada {
		t.Error("no está ordenado de mayor a menor")
	}
	var buf bytes.Buffer
	if err := EscribirMorososCSV(&buf, l); err != nil {
		t.Fatal(err)
	}
	lector := csv.NewReader(strings.NewReader(strings.TrimPrefix(buf.String(), "\uFEFF")))
	lector.Comma = ';'
	filas, err := lector.ReadAll()
	if err != nil || len(filas) != len(l)+1 || filas[0][0] != "tipo" || !strings.HasPrefix(buf.String(), "\uFEFF") {
		t.Fatalf("CSV: %v %v", filas, err)
	}
	if _, err := s.Morosos(ctxr, "no-existe"); codigo(err) != "tasa_inexistente" {
		t.Fatalf("tasa inexistente: %v", err)
	}
}
