package plataforma

import (
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"openmuni/internal/perfil"
)

// ---------- Juzgado de faltas ----------

// Actas de la semilla: ACT-2026-0412 (AB123CD, Ana Pérez, pendiente del
// 1/12/2026, descuento hasta el 31/12), ACT-2026-0388 (AC456EF, en el
// juzgado), ACT-2026-0350 (AC456EF, resuelta en $ 70.000) y ACT-2026-0301
// (KLM456, pagada).

func TestFaltas_DescuentoPorPagoVoluntario(t *testing.T) {
	s := nuevaPrueba(t) // 14/12/2026
	m, err := s.ConsultarMultas(ctxr, perfil.ConsultaMultas{Patente: "ab 123 cd", Titular: titularAna})
	if err != nil {
		t.Fatal(err)
	}
	if m.Vista != perfil.VistaDeudaTitular || len(m.Multas) != 1 {
		t.Fatalf("multas: %+v", m)
	}
	a := m.Multas[0]
	if !a.ConDescuento || a.MontoDescuento == nil || a.MontoDescuento.Centavos != 2_250_000 || a.Monto.Centavos != 4_500_000 ||
		a.DescuentoHasta != "2026-12-31" || m.Total.Centavos != 2_250_000 {
		t.Fatalf("descuento: %+v total %v", a, m.Total)
	}
	// La boleta no vale más allá del último día del descuento.
	fijarDia(s, "2026-12-30")
	liq, err := s.LiquidarBoletaMulta(ctxr, perfil.PedidoBoletaMulta{Patente: "AB123CD", Titular: titularAna})
	if err != nil || liq.ValidaHasta != "2026-12-31" || liq.Total.Centavos != 2_250_000 {
		t.Fatalf("liquidación con descuento: %+v %v", liq, err)
	}
	// Vencido el plazo, el monto completo.
	fijarDia(s, "2027-01-04")
	m, _ = s.ConsultarMultas(ctxr, perfil.ConsultaMultas{Patente: "AB123CD", Titular: titularAna})
	if m.Multas[0].ConDescuento || m.Total.Centavos != 4_500_000 {
		t.Fatalf("sin descuento: %+v", m)
	}
}

func TestFaltas_PrivacidadYEstados(t *testing.T) {
	s := nuevaPrueba(t)
	pub, err := s.ConsultarMultas(ctxr, perfil.ConsultaMultas{Patente: "AC456EF"})
	if err != nil {
		t.Fatal(err)
	}
	if pub.Vista != perfil.VistaDeudaPublica || !pub.TieneMultas || pub.Cantidad != 2 || len(pub.Multas) > 0 || pub.Total != nil {
		t.Fatalf("vista pública: %+v", pub)
	}
	// Con solo DNI tampoco hay detalle.
	if m, _ := s.ConsultarMultas(ctxr, perfil.ConsultaMultas{Titular: titularGomez}); m.Vista != perfil.VistaDeudaPublica || len(m.Multas) > 0 {
		t.Fatalf("solo DNI: %+v", m)
	}
	if _, err := s.ConsultarMultas(ctxr, perfil.ConsultaMultas{Patente: "AC456EF", Titular: titularAna}); !errors.Is(err, perfil.ErrNoEncontrado) {
		t.Fatalf("titular ajeno: %v", err)
	}
	m, err := s.ConsultarMultas(ctxr, perfil.ConsultaMultas{Patente: "AC456EF", Titular: titularGomez})
	if err != nil {
		t.Fatal(err)
	}
	est := map[string]perfil.Multa{}
	for _, x := range m.Multas {
		est[x.Estado] = x
	}
	if j := est[perfil.ActaEnJuzgado]; j.SePuedePagar || j.ConDescuento {
		t.Errorf("en el juzgado no se paga: %+v", j)
	}
	if r := est[perfil.ActaResuelta]; !r.SePuedePagar || r.Monto.Centavos != 7_000_000 {
		t.Errorf("resuelta: %+v", r)
	}
	if m.Total.Centavos != 7_000_000 {
		t.Errorf("total a pagar: %v", m.Total)
	}
	if _, err := s.LiquidarBoletaMulta(ctxr, perfil.PedidoBoletaMulta{Actas: []string{"ACT-2026-0388"}, Titular: titularGomez}); codigo(err) != "acta_en_juzgado" {
		t.Fatalf("pagar un acta en el juzgado: %v", err)
	}
}

func TestFaltas_DescargoPierdeElDescuento(t *testing.T) {
	s := nuevaPrueba(t)
	d := perfil.NuevoDescargo{Acta: "ACT-2026-0412", Texto: "El auto estaba detenido por una emergencia médica, tengo el certificado.",
		Vecino: perfil.Vecino{Nombre: "Ana Pérez", DNI: "30111222"}}
	vista, err := s.PrevisualizarDescargo(ctxr, d)
	if err != nil || !vista.ConDescuento {
		t.Fatalf("vista previa: %+v %v", vista, err)
	}
	// Una boleta con descuento emitida antes queda sin efecto.
	pb := perfil.PedidoBoletaMulta{Patente: "AB123CD", Titular: titularAna}
	liq, _ := s.LiquidarBoletaMulta(ctxr, pb)
	b, err := s.GenerarBoletaMulta(ctxr, pb, liq)
	if err != nil {
		t.Fatal(err)
	}
	desc, err := s.PresentarDescargo(ctxr, d)
	if err != nil || desc.Estado != perfil.ActaEnJuzgado || !strings.HasPrefix(desc.Numero, "DES-") {
		t.Fatalf("descargo: %+v %v", desc, err)
	}
	if g, _ := s.VerBoleta(ctxr, b.Numero); g.Estado != BoletaReemplazada {
		t.Fatalf("la boleta con descuento sigue %s", g.Estado)
	}
	if _, err := s.PresentarDescargo(ctxr, d); codigo(err) != "descargo_ya_presentado" {
		t.Fatalf("segundo descargo: %v", err)
	}
	// El juzgado resuelve: se paga el monto completo, sin descuento.
	r, err := s.ResolverActa(ctxr, "ACT-2026-0412", Resolucion{Texto: "Se confirma el acta."})
	if err != nil || r.Estado != perfil.ActaResuelta || r.ConDescuento || r.Monto.Centavos != 4_500_000 || r.Descargo == "" {
		t.Fatalf("resolución: %+v %v", r, err)
	}
	if _, err := s.PresentarDescargo(ctxr, perfil.NuevoDescargo{Acta: "ACT-2026-0412", Texto: d.Texto,
		Vecino: perfil.Vecino{Nombre: "Otra persona", DNI: "11222333"}}); !errors.Is(err, perfil.ErrNoEncontrado) {
		t.Fatalf("descargo de un tercero: %v", err)
	}
}

func TestFaltas_GestionAltaYAnulacion(t *testing.T) {
	s := nuevaPrueba(t)
	a, err := s.AltaActa(ctxr, NuevaActa{Infraccion: "T-03", Patente: "KLM456", DNI: "33.222.111", Lugar: "Calle 9 de Julio 300"})
	if err != nil || a.Estado != perfil.ActaPendiente || a.Monto.Centavos != 6_000_000 || a.DescuentoHasta != "2027-01-13" {
		t.Fatalf("alta: %+v %v", a, err)
	}
	if _, err := s.AltaActa(ctxr, NuevaActa{Infraccion: "X-99", Patente: "KLM456"}); codigo(err) != "infraccion_inexistente" {
		t.Fatalf("infracción inexistente: %v", err)
	}
	if _, err := s.AltaActa(ctxr, NuevaActa{Infraccion: "T-03"}); codigo(err) != "dato_faltante" {
		t.Fatalf("sin infractor: %v", err)
	}
	an, err := s.ResolverActa(ctxr, a.Numero, Resolucion{Anular: true, Texto: "Error en la patente."})
	if err != nil || an.Estado != perfil.ActaAnulada {
		t.Fatalf("anular: %+v %v", an, err)
	}
	if _, err := s.ResolverActa(ctxr, a.Numero, Resolucion{Texto: "otra"}); codigo(err) != "acta_cerrada" {
		t.Fatalf("resolver dos veces: %v", err)
	}
	if l, _ := s.ListarActas(ctxr, "KLM456", perfil.ActaAnulada, ""); len(l) != 1 {
		t.Fatalf("listar: %+v", l)
	}
}

// ---------- Habilitaciones ----------

var nuevaHab = perfil.NuevaHabilitacion{RubroID: "peluqueria", CUIT: "27-31444777-3", RazonSocial: "Valeria Ríos",
	NombreFantasia: "Estilo Norte", Domicilio: "Calle Moreno 450", Vecino: perfil.Vecino{Nombre: "Valeria Ríos", DNI: "31444777"}}

func TestHabilitaciones_RequisitosYVerificacionPublica(t *testing.T) {
	s := nuevaPrueba(t)
	r, err := s.RequisitosHabilitacion(ctxr, "quiero abrir una barbería")
	if err != nil || len(r.Rubros) == 0 || r.Rubros[0].ID != "peluqueria" || len(r.Etapas) != 5 {
		t.Fatalf("requisitos: %+v %v", r, err)
	}
	todos, _ := s.RequisitosHabilitacion(ctxr, "")
	if len(todos.Rubros) != 6 {
		t.Fatalf("rubros: %d", len(todos.Rubros))
	}
	v, err := s.VerificarComercio(ctxr, perfil.ConsultaComercio{Texto: "la espiga"})
	if err != nil || len(v.Resultados) != 1 || v.Resultados[0].Estado != perfil.ComercioHabilitado {
		t.Fatalf("verificar: %+v %v", v, err)
	}
	en, _ := s.VerificarComercio(ctxr, perfil.ConsultaComercio{Numero: "hab-2026-0318"})
	if len(en.Resultados) != 1 || en.Resultados[0].Estado != perfil.ComercioEnTramite || en.Resultados[0].Vence != "" {
		t.Fatalf("en trámite: %+v", en)
	}
	// Vencida: después del vencimiento de la panadería.
	fijarDia(s, "2027-03-11")
	v, _ = s.VerificarComercio(ctxr, perfil.ConsultaComercio{Texto: "Panadería La Espiga"})
	if v.Resultados[0].Estado != perfil.ComercioVencido {
		t.Fatalf("vencida: %+v", v)
	}
	if strings.Contains(strings.ToLower(v.Resultados[0].NombreFantasia+v.Resultados[0].Rubro), "srl") {
		t.Fatal("muestra la razón social")
	}
	if v, _ := s.VerificarComercio(ctxr, perfil.ConsultaComercio{Texto: "zzzz"}); len(v.Resultados) != 0 || v.Nota == "" {
		t.Fatalf("sin resultados: %+v", v)
	}
}

func TestHabilitaciones_RecorridoCompleto(t *testing.T) {
	s := nuevaPrueba(t)
	if _, err := s.PrevisualizarHabilitacion(ctxr, perfil.NuevaHabilitacion{RubroID: "no-existe", CUIT: nuevaHab.CUIT,
		RazonSocial: "x", Domicilio: "y", Vecino: nuevaHab.Vecino}); codigo(err) != "rubro_inexistente" {
		t.Fatalf("rubro inexistente: %v", err)
	}
	h, err := s.IniciarHabilitacion(ctxr, nuevaHab)
	if err != nil {
		t.Fatal(err)
	}
	if h.Etapa != perfil.EtapaSolicitud || !strings.HasPrefix(h.Expediente, "EXP-") || h.ClaveSeguimiento == "" || h.Pendiente == "" {
		t.Fatalf("inicio: %+v", h)
	}
	// El expediente vinculado se sigue con su clave.
	e, err := s.ConsultarExpedienteTitular(ctxr, h.Expediente, perfil.Credencial{Clave: h.ClaveSeguimiento})
	if err != nil || e.Tramite == "" {
		t.Fatalf("expediente: %+v %v", e, err)
	}
	if d := datosExpediente(t, s, h.Expediente); d["habilitacion"] != h.Numero {
		t.Fatalf("datos del expediente: %v", d)
	}
	if _, err := s.IniciarHabilitacion(ctxr, nuevaHab); codigo(err) != "habilitacion_en_curso" {
		t.Fatalf("duplicada: %v", err)
	}
	// El titular la consulta con el CUIT; con otro, no existe.
	if _, err := s.ConsultarHabilitacion(ctxr, perfil.ConsultaHabilitacion{Numero: h.Numero, CUIT: "20-28999111-6"}); !errors.Is(err, perfil.ErrNoEncontrado) {
		t.Fatalf("CUIT ajeno: %v", err)
	}
	paso := func(etapa, detalle, esperado string) {
		t.Helper()
		_, err := s.AvanzarEtapa(ctxr, h.Numero, etapa, detalle)
		if codigo(err) != esperado {
			t.Fatalf("→ %s: %v (esperaba %q)", etapa, err, esperado)
		}
	}
	paso(perfil.EtapaInspeccion, "", "etapa_no_permitida") // no se saltea la documentación
	paso(perfil.EtapaDocumentacion, "", "")
	paso(perfil.EtapaInspeccion, "", "")
	paso(perfil.EtapaPagoDerecho, "", "inspecciones_pendientes")
	if _, err := s.RegistrarInspeccion(ctxr, h.Numero, NuevaInspeccion{Tipo: "bromatologia", Resultado: "aprobada"}); codigo(err) != "inspeccion_invalida" {
		t.Fatalf("inspección que el rubro no lleva: %v", err)
	}
	if _, err := s.RegistrarInspeccion(ctxr, h.Numero, NuevaInspeccion{Tipo: "seguridad", Resultado: "observada"}); codigo(err) != "motivo_faltante" {
		t.Fatalf("observada sin observaciones: %v", err)
	}
	if _, err := s.RegistrarInspeccion(ctxr, h.Numero, NuevaInspeccion{Tipo: "seguridad", Resultado: "aprobada", Inspector: "Insp. 3"}); err != nil {
		t.Fatal(err)
	}
	paso(perfil.EtapaPagoDerecho, "", "")
	paso(perfil.EtapaAprobada, "", "")
	g, err := s.VerHabilitacion(ctxr, h.Numero)
	if err != nil || g.Otorgada != "2026-12-14" || g.Vence != "2028-12-14" || g.Estado != perfil.ComercioHabilitado {
		t.Fatalf("aprobada: %+v %v", g, err)
	}
	paso(perfil.EtapaRechazada, "", "motivo_faltante")
	paso(perfil.EtapaRechazada, "x", "etapa_no_permitida") // una aprobada no se rechaza: vence o se renueva
	e, _ = s.ConsultarExpedienteTitular(ctxr, h.Expediente, perfil.Credencial{Clave: h.ClaveSeguimiento})
	if e.Estado != "aprobado" || len(e.Movimientos) < 5 {
		t.Fatalf("el expediente no siguió a la habilitación: %+v", e)
	}
	vista, err := s.ConsultarHabilitacion(ctxr, perfil.ConsultaHabilitacion{Numero: h.Numero, CUIT: "27314447773"})
	if err != nil || len(vista.Inspecciones) != 1 || vista.ClaveSeguimiento != "" {
		t.Fatalf("consulta del titular: %+v %v", vista, err)
	}
}

// ---------- Flujos MCP completos ----------

// dosPasos hace la vista previa y la confirmación con su token.
func dosPasos(t *testing.T, s *Store, herramienta string, args map[string]any, out any) (resumen string) {
	t.Helper()
	cs := clienteMCP(t, s)
	var vista struct {
		Requiere bool   `json:"requiere_confirmacion"`
		Resumen  string `json:"resumen"`
		Token    string `json:"token_confirmacion"`
	}
	if res := llamarMCP(t, cs, herramienta, args, &vista); res.IsError || !vista.Requiere || vista.Token == "" {
		t.Fatalf("%s: la vista previa no pidió confirmación: %s", herramienta, texto(res))
	}
	args["token_confirmacion"] = vista.Token
	if res := llamarMCP(t, cs, herramienta, args, out); res.IsError {
		t.Fatalf("%s confirmado: %s", herramienta, texto(res))
	}
	return vista.Resumen
}

func TestMCP_GenerarBoleta(t *testing.T) {
	s := nuevaPrueba(t)
	cs := clienteMCP(t, s)
	// Sin DNI ni CUIT no hay boleta.
	res := llamarMCP(t, cs, perfil.HGenerarBoleta, map[string]any{"tipo": "casa", "clave": "12-0412-3"}, nil)
	if e := errorMCP(t, res); e.Codigo != "credencial_faltante" {
		t.Fatalf("sin titular: %+v", e)
	}
	var out struct {
		Boleta *perfil.Boleta `json:"boleta"`
	}
	resumen := dosPasos(t, s, perfil.HGenerarBoleta, map[string]any{"tipo": "inmueble", "clave": "12-0412-3", "dni": "25.444.555"}, &out)
	if !strings.Contains(resumen, "no paga nada") || contarFilas(t, s, "boletas") != 1 {
		t.Fatalf("resumen: %s", resumen)
	}
	b := out.Boleta
	if b == nil || !CodigoPagoValido(b.CodigoPago) || b.LinkPago == "" || b.Estado != BoletaPendiente {
		t.Fatalf("boleta: %+v", b)
	}
	// La lista de herramientas publica los módulos de la semilla.
	l, err := cs.ListTools(ctxr, nil)
	if err != nil {
		t.Fatal(err)
	}
	nombres := map[string]bool{}
	for _, h := range l.Tools {
		nombres[h.Name] = true
	}
	for _, n := range []string{perfil.HConsultarDeuda, perfil.HGenerarBoleta, perfil.HSimularPlan, perfil.HEmitirLibreDeuda,
		perfil.HVerificarCertificado, perfil.HConsultarMultas, perfil.HGenerarBoletaMult, perfil.HPresentarDescargo,
		perfil.HRequisitosHabilitacion, perfil.HConsultarHabilitacion, perfil.HVerificarComercio, perfil.HIniciarHabilitacion} {
		if !nombres[n] {
			t.Errorf("falta la herramienta %s", n)
		}
	}
}

func TestMCP_IniciarHabilitacion(t *testing.T) {
	s := nuevaPrueba(t)
	var out struct {
		Habilitacion *perfil.Habilitacion `json:"habilitacion"`
	}
	args := map[string]any{"rubro_id": "gastronomia", "cuit": "20-28999111-6", "razon_social": "Héctor Ramírez",
		"nombre_fantasia": "Bar La Esquina", "domicilio": "Calle Moreno 50",
		"vecino": map[string]any{"nombre": "Héctor Ramírez", "dni": "28999111", "email": "hector@example.com"}}
	resumen := dosPasos(t, s, perfil.HIniciarHabilitacion, args, &out)
	if !strings.Contains(resumen, "Carnet de manipulador") || !strings.Contains(resumen, "$ 320.000") {
		t.Fatalf("el resumen no cuenta requisitos y derecho: %s", resumen)
	}
	h := out.Habilitacion
	if h == nil || h.Etapa != perfil.EtapaSolicitud || h.Expediente == "" || h.ClaveSeguimiento == "" {
		t.Fatalf("habilitación: %+v", h)
	}
	cs := clienteMCP(t, s)
	var vista perfil.Habilitacion
	if res := llamarMCP(t, cs, perfil.HConsultarHabilitacion, map[string]any{"numero": h.Numero, "cuit": "20289991116"}, &vista); res.IsError || vista.Numero != h.Numero {
		t.Fatalf("consultar: %s", texto(res))
	}
	var pub perfil.ComerciosVerificados
	llamarMCP(t, cs, perfil.HVerificarComercio, map[string]any{"texto": "La Esquina"}, &pub)
	if len(pub.Resultados) != 1 || pub.Resultados[0].Estado != perfil.ComercioEnTramite {
		t.Fatalf("verificar: %+v", pub)
	}
}

// ---------- API de gestión y páginas ----------

func TestAPI_GestionModulos(t *testing.T) {
	s := nuevaPrueba(t)
	c := nuevoClienteHTTP(t, API(s, "k"))
	k := map[string]string{"X-Api-Key": "k"}

	// Pago manual de una boleta y su imputación.
	p := perfil.PedidoBoleta{ObjetoTributario: partidaVencida, Titular: titularGomez}
	liq, _ := s.LiquidarBoleta(ctxr, p)
	b, _ := s.GenerarBoleta(ctxr, p, liq)
	var bg BoletaGestion
	if res := c.pedir("POST", "/api/gestion/pagos", `{"boleta":"`+b.Numero+`","importe_centavos":`+itoa(b.Total.Centavos)+`,"referencia":"caja 2"}`, k, &bg); res.StatusCode != 201 || bg.Estado != BoletaPagada {
		t.Fatalf("pago manual: %d %+v", res.StatusCode, bg)
	}
	if res := c.pedir("POST", "/api/gestion/pagos", `{"boleta":"BOL-99999999","importe_centavos":1}`, k, nil); res.StatusCode != 404 {
		t.Fatalf("boleta inexistente: %d", res.StatusCode)
	}
	if res := c.pedir("POST", "/api/gestion/pagos", `{"boleta":"`+b.Numero+`","importe_centavos":1}`, nil, nil); res.StatusCode != 401 {
		t.Fatalf("sin clave: %d", res.StatusCode)
	}
	// Morosos en CSV.
	req, _ := http.NewRequest("GET", c.srv.URL+"/api/gestion/morosos?tasa=servicios-propiedad&formato=csv", nil)
	req.Header.Set("X-Api-Key", "k")
	res, err := c.c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	cuerpo, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if !strings.HasPrefix(res.Header.Get("Content-Type"), "text/csv") || !strings.Contains(string(cuerpo), "15-1180-0") ||
		strings.Contains(string(cuerpo), "12-0412-3") {
		t.Fatalf("CSV de morosos: %s", cuerpo)
	}
	// Juzgado: alta de acta y resolución.
	var acta ActaGestion
	if res := c.pedir("POST", "/api/gestion/actas", `{"infraccion":"T-01","patente":"AC 456 EF","lugar":"Belgrano 10"}`, k, &acta); res.StatusCode != 201 || acta.Estado != "pendiente" {
		t.Fatalf("alta de acta: %d %+v", res.StatusCode, acta)
	}
	if res := c.pedir("POST", "/api/gestion/actas/"+acta.Numero+"/resolucion", `{"monto_centavos":3000000,"texto":"Se reduce."}`, k, &acta); res.StatusCode != 200 || acta.Monto.Centavos != 3_000_000 {
		t.Fatalf("resolución: %d %+v", res.StatusCode, acta)
	}
	// Habilitaciones: etapa e inspección.
	var hg HabilitacionGestion
	if res := c.pedir("POST", "/api/gestion/habilitaciones/HAB-2026-0318/inspecciones", `{"tipo":"bromatologia","resultado":"aprobada"}`, k, &hg); res.StatusCode != 201 {
		t.Fatalf("inspección: %d", res.StatusCode)
	}
	if res := c.pedir("POST", "/api/gestion/habilitaciones/HAB-2026-0318/etapa", `{"etapa":"pago_derecho"}`, k, nil); res.StatusCode != 422 {
		t.Fatalf("falta la inspección de seguridad: %d", res.StatusCode)
	}
	c.pedir("POST", "/api/gestion/habilitaciones/HAB-2026-0318/inspecciones", `{"tipo":"seguridad","resultado":"aprobada"}`, k, nil)
	if res := c.pedir("POST", "/api/gestion/habilitaciones/HAB-2026-0318/etapa", `{"etapa":"pago_derecho"}`, k, &hg); res.StatusCode != 200 || hg.Etapa != "pago_derecho" {
		t.Fatalf("avanzar: %d %+v", res.StatusCode, hg)
	}
	var lista []HabilitacionGestion
	if c.pedir("GET", "/api/gestion/habilitaciones?etapa=aprobada", "", k, &lista); len(lista) != 3 {
		t.Fatalf("aprobadas: %d", len(lista))
	}
}

func TestAPI_PublicaModulosYPaginas(t *testing.T) {
	s := nuevaPrueba(t)
	c := nuevoClienteHTTP(t, API(s, ""))
	var d perfil.Deuda
	c.pedir("GET", "/api/v1/deuda/inmueble/15-1180-0", "", nil, &d)
	if d.Vista != perfil.VistaDeudaPublica || d.Titular != "" || !d.TieneDeuda {
		t.Fatalf("deuda pública: %+v", d)
	}
	c.pedir("GET", "/api/v1/deuda/inmueble/15-1180-0", "", map[string]string{"X-DNI": "22333444"}, &d)
	if d.Titular != "María Rodríguez" {
		t.Fatalf("deuda del titular: %+v", d)
	}
	cert, err := s.EmitirLibreDeuda(ctxr, perfil.PedidoLibreDeuda{ObjetoTributario: partidaAlDia, Titular: titularAna})
	if err != nil {
		t.Fatal(err)
	}
	var v perfil.VerificacionCertificado
	c.pedir("GET", "/api/v1/certificados/"+cert.Numero+"?codigo="+cert.CodigoVerificacion, "", nil, &v)
	if v.Estado != perfil.CertificadoValido {
		t.Fatalf("verificación: %+v", v)
	}
	html := func(ruta string) (int, string) {
		res, err := c.c.Get(c.srv.URL + ruta)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(res.Body)
		res.Body.Close()
		return res.StatusCode, string(b)
	}
	if cod, h := html("/verificar/" + cert.Numero + "?codigo=" + cert.CodigoVerificacion); cod != 200 || !strings.Contains(h, ">valido<") || strings.Contains(h, "Ana") {
		t.Fatalf("página de verificación: %d %s", cod, h)
	}
	if _, h := html("/verificar/" + cert.Numero + "?codigo=XXXX"); !strings.Contains(h, ">inexistente<") {
		t.Fatalf("página con código falso: %s", h)
	}
	// Link de pago de la pasarela simulada y aviso (webhook).
	p := perfil.PedidoBoleta{ObjetoTributario: partidaVencida, Titular: titularGomez}
	liq, _ := s.LiquidarBoleta(ctxr, p)
	b, _ := s.GenerarBoleta(ctxr, p, liq)
	if cod, h := html(b.LinkPago); cod != 200 || !strings.Contains(h, "SIMULADA") || !strings.Contains(h, b.CodigoPago) {
		t.Fatalf("página de pago: %d %s", cod, h)
	}
	g, _ := s.VerBoleta(ctxr, b.Numero)
	s.Pasarela().(*PasarelaSimulada).SimularPago(g.CobroID)
	var con Conciliacion
	if res := c.pedir("POST", "/api/v1/pagos/notificacion", `{"cobro_id":"`+g.CobroID+`"}`, nil, &con); res.StatusCode != 200 || con.Estado != BoletaPagada {
		t.Fatalf("webhook: %d %+v", res.StatusCode, con)
	}
	var com perfil.ComerciosVerificados
	c.pedir("GET", "/api/v1/comercios?q=kiosco+el+sol", "", nil, &com)
	if len(com.Resultados) != 1 || com.Resultados[0].Estado != perfil.ComercioHabilitado {
		t.Fatalf("comercios: %+v", com)
	}
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }
