package plataforma

import (
	"bytes"
	"errors"
	"html/template"
	"net/http"

	"openmuni/internal/perfil"
)

// Rutas HTTP de rentas, libre deuda, faltas y habilitaciones:
//
//	GET  /api/v1/deuda/{tipo}/{clave}           deuda (titular en X-DNI o X-CUIT; sin ellos, vista pública)
//	GET  /api/v1/certificados/{numero}?codigo=   verificación pública de un libre deuda
//	GET  /api/v1/comercios?numero=&q=            ¿está habilitado? (público, sin datos del titular)
//	GET  /api/v1/habilitaciones/rubros?q=        rubros con sus requisitos
//	POST /api/v1/pagos/notificacion              aviso (webhook) de la pasarela: {"cobro_id": "..."}
//
//	POST /api/gestion/pagos                      pago manual {boleta, importe_centavos, fecha, referencia, nota}
//	GET  /api/gestion/boletas/{numero}
//	GET  /api/gestion/morosos?tasa=&formato=csv
//	POST /api/gestion/certificados/{numero}/anular {motivo}
//	GET  /api/gestion/actas?patente=&estado=     y POST para cargar un acta
//	POST /api/gestion/actas/{numero}/resolucion  {anular, monto_centavos, texto}
//	GET  /api/gestion/habilitaciones?etapa=      y GET /{numero}
//	POST /api/gestion/habilitaciones/{numero}/etapa        {etapa, detalle}
//	POST /api/gestion/habilitaciones/{numero}/inspecciones {tipo, resultado, fecha, inspector, observaciones}
//
//	GET  /verificar/{numero}?codigo=             página imprimible de verificación de un certificado
//	GET  /pagos/simulada/{id}                    página de la pasarela simulada (solo si es la simulada)

func (a *api) rutasPublicasModulos(m *http.ServeMux) {
	s := a.s
	m.HandleFunc("GET /api/v1/deuda/{tipo}/{clave}", func(w http.ResponseWriter, r *http.Request) {
		d, err := s.ConsultarDeuda(r.Context(), perfil.ConsultaDeuda{
			ObjetoTributario: perfil.ObjetoTributario{Tipo: r.PathValue("tipo"), Clave: r.PathValue("clave")},
			Titular:          perfil.Titular{DNI: r.Header.Get("X-DNI"), CUIT: r.Header.Get("X-CUIT")}})
		d.Cuotas = nn(d.Cuotas)
		a.responder(w, r, http.StatusOK, d, err)
	})
	m.HandleFunc("GET /api/v1/certificados/{numero}", func(w http.ResponseWriter, r *http.Request) {
		v, err := s.VerificarCertificado(r.Context(), perfil.ConsultaCertificado{Numero: r.PathValue("numero"), Codigo: r.URL.Query().Get("codigo")})
		a.responder(w, r, http.StatusOK, v, err)
	})
	m.HandleFunc("GET /api/v1/comercios", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		v, err := s.VerificarComercio(r.Context(), perfil.ConsultaComercio{Numero: q.Get("numero"), Texto: q.Get("q")})
		a.responder(w, r, http.StatusOK, v, err)
	})
	m.HandleFunc("GET /api/v1/habilitaciones/rubros", func(w http.ResponseWriter, r *http.Request) {
		v, err := s.RequisitosHabilitacion(r.Context(), r.URL.Query().Get("q"))
		a.responder(w, r, http.StatusOK, v, err)
	})
	// La pasarela avisa que un cobro cambió; la plataforma no le cree al
	// aviso: consulta el estado a la pasarela y concilia.
	m.HandleFunc("POST /api/v1/pagos/notificacion", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			CobroID string `json:"cobro_id"`
		}
		if !a.leer(w, r, &in) {
			return
		}
		c, err := s.ConciliarCobro(r.Context(), in.CobroID)
		a.responder(w, r, http.StatusOK, c, err)
	})
}

func (a *api) rutasGestionModulos(m *http.ServeMux) {
	s := a.s
	m.HandleFunc("POST /api/gestion/pagos", func(w http.ResponseWriter, r *http.Request) {
		var in PagoManual
		if !a.leer(w, r, &in) {
			return
		}
		b, err := s.RegistrarPago(r.Context(), in)
		a.responder(w, r, http.StatusCreated, b, err)
	})
	m.HandleFunc("GET /api/gestion/boletas/{numero}", func(w http.ResponseWriter, r *http.Request) {
		b, err := s.VerBoleta(r.Context(), r.PathValue("numero"))
		a.responder(w, r, http.StatusOK, b, err)
	})
	m.HandleFunc("GET /api/gestion/morosos", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		l, err := s.Morosos(r.Context(), q.Get("tasa"))
		if err != nil || q.Get("formato") != "csv" {
			a.responder(w, r, http.StatusOK, l, err)
			return
		}
		var buf bytes.Buffer
		if err := EscribirMorososCSV(&buf, l); err != nil {
			a.responder(w, r, 0, nil, err)
			return
		}
		w.Header().Set("Content-Type", "text/csv; charset=utf-8")
		w.Header().Set("Content-Disposition", `attachment; filename="morosos-`+q.Get("tasa")+`.csv"`)
		_, _ = w.Write(buf.Bytes())
	})
	m.HandleFunc("POST /api/gestion/certificados/{numero}/anular", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Motivo string `json:"motivo"`
		}
		if !a.leer(w, r, &in) {
			return
		}
		err := s.AnularCertificado(r.Context(), r.PathValue("numero"), in.Motivo)
		a.responder(w, r, http.StatusOK, map[string]bool{"ok": true}, err)
	})
	m.HandleFunc("GET /api/gestion/actas", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		l, err := s.ListarActas(r.Context(), q.Get("patente"), q.Get("estado"), "")
		a.responder(w, r, http.StatusOK, l, err)
	})
	m.HandleFunc("POST /api/gestion/actas", func(w http.ResponseWriter, r *http.Request) {
		var in NuevaActa
		if !a.leer(w, r, &in) {
			return
		}
		v, err := s.AltaActa(r.Context(), in)
		a.responder(w, r, http.StatusCreated, v, err)
	})
	m.HandleFunc("POST /api/gestion/actas/{numero}/resolucion", func(w http.ResponseWriter, r *http.Request) {
		var in Resolucion
		if !a.leer(w, r, &in) {
			return
		}
		v, err := s.ResolverActa(r.Context(), r.PathValue("numero"), in)
		a.responder(w, r, http.StatusOK, v, err)
	})
	m.HandleFunc("GET /api/gestion/habilitaciones", func(w http.ResponseWriter, r *http.Request) {
		l, err := s.ListarHabilitaciones(r.Context(), r.URL.Query().Get("etapa"))
		a.responder(w, r, http.StatusOK, l, err)
	})
	m.HandleFunc("GET /api/gestion/habilitaciones/{numero}", func(w http.ResponseWriter, r *http.Request) {
		h, err := s.VerHabilitacion(r.Context(), r.PathValue("numero"))
		a.responder(w, r, http.StatusOK, h, err)
	})
	m.HandleFunc("POST /api/gestion/habilitaciones/{numero}/etapa", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Etapa   string `json:"etapa"`
			Detalle string `json:"detalle"`
		}
		if !a.leer(w, r, &in) {
			return
		}
		h, err := s.AvanzarEtapa(r.Context(), r.PathValue("numero"), in.Etapa, in.Detalle)
		a.responder(w, r, http.StatusOK, h, err)
	})
	m.HandleFunc("POST /api/gestion/habilitaciones/{numero}/inspecciones", func(w http.ResponseWriter, r *http.Request) {
		var in NuevaInspeccion
		if !a.leer(w, r, &in) {
			return
		}
		h, err := s.RegistrarInspeccion(r.Context(), r.PathValue("numero"), in)
		a.responder(w, r, http.StatusCreated, h, err)
	})
}

// rutasPaginasModulos agrega las páginas HTML públicas: la verificación
// imprimible de certificados y la página de la pasarela simulada.
func (a *api) rutasPaginasModulos(m *http.ServeMux, lim *limitador, confiarProxy bool) {
	s := a.s
	m.Handle("GET /verificar/{numero}", conLimite(lim, confiarProxy, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		v, err := s.VerificarCertificado(r.Context(), perfil.ConsultaCertificado{Numero: r.PathValue("numero"), Codigo: r.URL.Query().Get("codigo")})
		codigo := http.StatusOK
		if err != nil {
			v = perfil.VerificacionCertificado{Numero: r.PathValue("numero"), Estado: "error", Nota: "No se pudo verificar ahora. Probá de nuevo en unos minutos."}
			codigo = http.StatusTooManyRequests
			if !errors.Is(err, perfil.ErrDemasiadosIntentos) {
				codigo = http.StatusServiceUnavailable
			}
		}
		a.pagina(w, codigo, plantillaVerificacion, map[string]any{"Muni": s.Municipio(), "V": v,
			"Valido": v.Estado == perfil.CertificadoValido})
	})))
	m.HandleFunc("GET /pagos/simulada/{id}", func(w http.ResponseWriter, r *http.Request) {
		ps, ok := s.Pasarela().(*PasarelaSimulada)
		if !ok {
			rutaInexistente(w, r)
			return
		}
		c, e, ok := ps.Cobro(r.PathValue("id"))
		if !ok {
			a.pagina(w, http.StatusNotFound, plantillaPagoSimulado, map[string]any{"Muni": s.Municipio()})
			return
		}
		if est, err := ps.ConsultarCobro(r.Context(), e.ID); err == nil {
			e = est
		}
		a.pagina(w, http.StatusOK, plantillaPagoSimulado, map[string]any{"Muni": s.Municipio(), "C": c, "E": e,
			"Importe": perfil.Pesos(c.Importe)})
	})
}

func (a *api) pagina(w http.ResponseWriter, codigo int, t *template.Template, datos any) {
	var buf bytes.Buffer
	if err := t.Execute(&buf, datos); err != nil {
		a.log.Error("api: página", "error", err)
		http.Error(w, "error interno", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(codigo)
	_, _ = w.Write(buf.Bytes())
}

const estiloPagina = `body{font-family:system-ui,sans-serif;max-width:40rem;margin:2rem auto;padding:0 1rem;color:#222}
h1{font-size:1.3rem}.estado{font-size:1.5rem;font-weight:bold;padding:.6rem 1rem;border:2px solid;display:inline-block}
.valido{color:#15603a}.otro{color:#9a1b1b}dl{display:grid;grid-template-columns:max-content 1fr;gap:.3rem 1rem}
dt{font-weight:bold}.nota{margin-top:1rem}.pie{margin-top:2rem;font-size:.85rem;color:#555}
@media print{.pie{color:#000}}`

var plantillaVerificacion = template.Must(template.New("verificar").Parse(`<!doctype html><html lang="es"><head><meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1"><title>Verificación de certificado · {{.Muni.Nombre}}</title>
<style>` + estiloPagina + `</style></head><body><main>
<h1>{{.Muni.Nombre}} · Verificación de certificado de libre deuda</h1>
<p class="estado {{if .Valido}}valido{{else}}otro{{end}}">{{.V.Estado}}</p>
<dl><dt>Número</dt><dd>{{.V.Numero}}</dd>
{{if .V.Tipo}}<dt>Objeto</dt><dd>{{.V.Tipo}} {{.V.Clave}}</dd>{{end}}
{{if .V.Emitido}}<dt>Emitido</dt><dd>{{.V.Emitido}}</dd>{{end}}
{{if .V.Vence}}<dt>Vence</dt><dd>{{.V.Vence}}</dd>{{end}}</dl>
<p class="nota">{{.V.Nota}}</p>
<p class="pie">Esta página no muestra datos personales del titular. {{.Muni.Aviso}}</p>
</main></body></html>`))

var plantillaPagoSimulado = template.Must(template.New("pago").Parse(`<!doctype html><html lang="es"><head><meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1"><title>Pasarela de pago simulada · {{.Muni.Nombre}}</title>
<style>` + estiloPagina + `</style></head><body><main>
<h1>Pasarela de pago SIMULADA · {{.Muni.Nombre}}</h1>
<p class="estado otro">Simulación: acá no se cobra nada</p>
{{if .C.Referencia}}<dl><dt>Boleta</dt><dd>{{.C.Referencia}}</dd><dt>Concepto</dt><dd>{{.C.Concepto}}</dd>
<dt>Importe</dt><dd>{{.Importe}}</dd><dt>Pagar hasta</dt><dd>{{.C.Vence}}</dd>
<dt>Código de pago electrónico</dt><dd>{{.C.CodigoPago}}</dd><dt>Estado del cobro</dt><dd>{{.E.Estado}}</dd></dl>
{{else}}<p>No existe ese cobro.</p>{{end}}
<p class="pie">En producción, este link lleva a la pasarela de pago del municipio. {{.Muni.Aviso}}</p>
</main></body></html>`))
