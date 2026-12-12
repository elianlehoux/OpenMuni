package plataforma

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net/http"

	"openmuni/internal/dominio"
	"openmuni/internal/observabilidad"
	"openmuni/internal/perfil"
)

// Config ajusta el servidor HTTP de la plataforma. Los valores cero toman
// los valores por defecto.
type Config struct {
	// ClaveGestion habilita la API de gestión y el panel. Vacía: cerrados.
	ClaveGestion string
	// ClaveConfirmacion firma los tokens de confirmación del servidor MCP.
	// Las réplicas que atienden el mismo /mcp tienen que compartirla.
	ClaveConfirmacion []byte
	// Tasa y Rafaga del límite por IP en /api/v1 y /mcp (pedidos por segundo
	// y ráfaga). Tasa negativa desactiva el límite.
	Tasa   float64
	Rafaga int
	// ConfiarProxy usa la última dirección de X-Forwarded-For como IP del
	// cliente. Solo si hay un proxy propio delante.
	ConfiarProxy bool
	// CookieSegura marca la cookie del panel como Secure aunque la conexión
	// llegue sin TLS (HTTPS terminado en el proxy).
	CookieSegura bool
	// MaxCuerpo es el tamaño máximo de un pedido a la API (bytes).
	MaxCuerpo int64
	// Registro de errores internos. Por defecto slog.Default().
	Registro *slog.Logger
	// Interop: Open311, datos abiertos y descriptor público (interop.go).
	Interop Interop
	// Observador mide pedidos y herramientas MCP y sirve /metricas y
	// /listo. Nil: sin métricas (y /listo igual responde).
	Observador *observabilidad.Observador
}

// Valores por defecto de Config.
const (
	TasaPorDefecto      = 20
	RafagaPorDefecto    = 60
	MaxCuerpoPorDefecto = 64 << 10
	maxCuerpoMCP        = 256 << 10
)

// API arma el servidor HTTP con la configuración por defecto y la clave de
// gestión dada.
func API(s *Store, claveGestion string) http.Handler {
	return APICon(s, Config{ClaveGestion: claveGestion})
}

// APICon arma el servidor HTTP de la plataforma:
//
//	/mcp             servidor MCP (perfil municipal) para asistentes y el router
//	/api/v1/...      API pública REST para la web o la app del vecino
//	/api/gestion/... API interna para empleados (header X-Api-Key o sesión)
//	/ical/recoleccion calendario de recolección por zona o barrio
//	/ical/turno/...  calendario de un turno (enlace que trae el turno)
//	/open311/v2/...  Open311 GeoReport v2 sobre los reclamos
//	/datos/          datos abiertos (catálogo DCAT y CSV/JSON)
//	/.well-known/openmuni.json descriptor público para el registro federado
//	/panel           tablero HTML para empleados (ingreso por formulario)
//	/salud, /listo   chequeos de vida y de disponibilidad (base y migraciones)
//	/metricas        métricas Prometheus (si hay Observador)
//
// Los errores salen como JSON {error, codigo, campo, que_hacer} con el
// código HTTP del tipo de error (400, 404, 409, 422, 429).
func APICon(s *Store, cfg Config) http.Handler {
	if cfg.Tasa == 0 {
		cfg.Tasa = TasaPorDefecto
	}
	if cfg.Rafaga <= 0 {
		cfg.Rafaga = RafagaPorDefecto
	}
	if cfg.MaxCuerpo <= 0 {
		cfg.MaxCuerpo = MaxCuerpoPorDefecto
	}
	if cfg.Registro == nil {
		cfg.Registro = slog.Default()
	}
	var lim *limitador
	if cfg.Tasa > 0 {
		lim = nuevoLimitador(cfg.Tasa, cfg.Rafaga)
	}
	a := &api{s: s, log: cfg.Registro}
	acc := &acceso{clave: cfg.ClaveGestion, ses: nuevasSesiones(), segura: cfg.CookieSegura, proxy: cfg.ConfiarProxy,
		limite: nuevoLimitador(0.2, 5), log: cfg.Registro, cruzado: http.NewCrossOriginProtection()}

	m := http.NewServeMux()
	mcpSrv := perfil.NuevoServidorCon(s, "openmuni-"+s.muni.ID, perfil.Opciones{
		ClaveConfirmacion: cfg.ClaveConfirmacion, Registro: cfg.Registro})
	if cfg.Observador != nil {
		mcpSrv.AddReceivingMiddleware(cfg.Observador.MiddlewareMCP())
	}
	m.Handle("/mcp", conLimite(lim, cfg.ConfiarProxy, conCuerpoMaximo(maxCuerpoMCP, perfil.Handler(mcpSrv))))
	m.HandleFunc("GET /salud", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = w.Write([]byte("ok"))
	})

	pub := http.NewServeMux()
	a.rutasPublicas(pub)
	a.rutasServicios(pub)
	a.rutasPublicasModulos(pub)
	m.Handle("/api/v1/", conLimite(lim, cfg.ConfiarProxy, conCuerpoMaximo(cfg.MaxCuerpo, pub)))
	m.Handle("GET /ical/recoleccion", conLimite(lim, cfg.ConfiarProxy, http.HandlerFunc(a.manejarICal)))

	g := http.NewServeMux()
	a.rutasGestion(g)
	a.rutasGestionServicios(g)
	a.rutasGestionModulos(g)
	m.Handle("/api/gestion/", conCuerpoMaximo(cfg.MaxCuerpo, acc.exigir(g)))
	acc.rutasPanel(m, s)
	a.rutasPaginasModulos(m, lim, cfg.ConfiarProxy)
	a.rutasInterop(m, cfg.Interop, lim, cfg.ConfiarProxy)
	listo := observabilidad.Chequeo{Nombre: "base", Probar: s.Listo}
	if o := cfg.Observador; o != nil {
		m.Handle("GET /listo", o.HandlerListo(listo))
		m.Handle("GET /metricas", o.HandlerMetricas(cfg.Interop.ClaveMetricas))
		return o.Middleware(conCabecerasSeguras(m))
	}
	m.Handle("GET /listo", observabilidad.Nuevo("plataforma", "", cfg.Registro).HandlerListo(listo))
	return conCabecerasSeguras(m)
}

type api struct {
	s   *Store
	log *slog.Logger
}

func (a *api) rutasPublicas(m *http.ServeMux) {
	s := a.s
	m.HandleFunc("GET /api/v1/municipio", func(w http.ResponseWriter, r *http.Request) {
		i, err := s.Info(r.Context())
		d := perfil.DescriptorDe(s)
		i.Descriptor = &d
		a.responder(w, r, http.StatusOK, i, err)
	})
	m.HandleFunc("GET /api/v1/tramites", func(w http.ResponseWriter, r *http.Request) {
		l, err := s.BuscarTramites(r.Context(), r.URL.Query().Get("q"))
		a.responder(w, r, http.StatusOK, l, err)
	})
	m.HandleFunc("GET /api/v1/tramites/{id}", func(w http.ResponseWriter, r *http.Request) {
		t, err := s.VerTramite(r.Context(), r.PathValue("id"))
		a.responder(w, r, http.StatusOK, t, err)
	})
	m.HandleFunc("POST /api/v1/expedientes", func(w http.ResponseWriter, r *http.Request) {
		var in perfil.NuevoTramite
		if !a.leer(w, r, &in) {
			return
		}
		in.ClaveIdempotencia = siVacio(in.ClaveIdempotencia, r.Header.Get("Idempotency-Key"))
		e, err := s.IniciarTramite(r.Context(), in)
		a.responder(w, r, http.StatusCreated, e, err)
	})
	m.HandleFunc("GET /api/v1/expedientes/{numero}", func(w http.ResponseWriter, r *http.Request) {
		c, ok := a.credencial(w, r)
		if !ok {
			return
		}
		e, err := s.ConsultarExpedienteTitular(r.Context(), r.PathValue("numero"), c)
		a.responder(w, r, http.StatusOK, e, err)
	})
	m.HandleFunc("GET /api/v1/reclamos/categorias", func(w http.ResponseWriter, r *http.Request) {
		l, err := s.CategoriasReclamo(r.Context())
		a.responder(w, r, http.StatusOK, l, err)
	})
	m.HandleFunc("POST /api/v1/reclamos", func(w http.ResponseWriter, r *http.Request) {
		var in perfil.NuevoReclamo
		if !a.leer(w, r, &in) {
			return
		}
		in.ClaveIdempotencia = siVacio(in.ClaveIdempotencia, r.Header.Get("Idempotency-Key"))
		in.Canal = CanalWeb
		rec, err := s.CrearReclamo(r.Context(), in)
		a.responder(w, r, http.StatusCreated, rec, err)
	})
	// Con solo el número: estado, categoría y fechas. Con la clave de
	// seguimiento o el DNI del titular (headers): el reclamo completo.
	m.HandleFunc("GET /api/v1/reclamos/{numero}", func(w http.ResponseWriter, r *http.Request) {
		c, ok := a.credencial(w, r)
		if !ok {
			return
		}
		var rec perfil.Reclamo
		var err error
		if c.Clave == "" && c.DNI == "" {
			rec, err = s.ConsultarReclamo(r.Context(), r.PathValue("numero"))
		} else {
			rec, err = s.ConsultarReclamoTitular(r.Context(), r.PathValue("numero"), c)
		}
		a.responder(w, r, http.StatusOK, rec, err)
	})
	m.HandleFunc("GET /api/v1/turnos/servicios", func(w http.ResponseWriter, r *http.Request) {
		l, err := s.ServiciosTurnos(r.Context())
		a.responder(w, r, http.StatusOK, l, err)
	})
	m.HandleFunc("GET /api/v1/turnos/servicios/{id}/cupos", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		l, err := s.TurnosDisponibles(r.Context(), r.PathValue("id"), q.Get("desde"), q.Get("hasta"))
		a.responder(w, r, http.StatusOK, l, err)
	})
	m.HandleFunc("GET /api/v1/feriados", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		l, err := s.Feriados(r.Context(), q.Get("desde"), q.Get("hasta"))
		a.responder(w, r, http.StatusOK, l, err)
	})
	m.HandleFunc("POST /api/v1/turnos", func(w http.ResponseWriter, r *http.Request) {
		var in perfil.NuevaReserva
		if !a.leer(w, r, &in) {
			return
		}
		in.ClaveIdempotencia = siVacio(in.ClaveIdempotencia, r.Header.Get("Idempotency-Key"))
		t, err := s.ReservarTurno(r.Context(), in)
		a.responder(w, r, http.StatusCreated, t, err)
	})
	m.HandleFunc("GET /api/v1/turnos/{codigo}", func(w http.ResponseWriter, r *http.Request) {
		c, ok := a.credencial(w, r)
		if !ok {
			return
		}
		t, err := s.ConsultarTurnoTitular(r.Context(), r.PathValue("codigo"), c)
		a.responder(w, r, http.StatusOK, t, err)
	})
	m.HandleFunc("DELETE /api/v1/turnos/{codigo}", func(w http.ResponseWriter, r *http.Request) {
		c, ok := a.credencial(w, r)
		if !ok {
			return
		}
		t, err := s.CancelarTurnoTitular(r.Context(), r.PathValue("codigo"), c)
		a.responder(w, r, http.StatusOK, t, err)
	})
	m.HandleFunc("GET /api/v1/obras", func(w http.ResponseWriter, r *http.Request) {
		l, err := s.Obras(r.Context())
		a.responder(w, r, http.StatusOK, l, err)
	})
	m.HandleFunc("/api/v1/", rutaInexistente)
}

func (a *api) rutasGestion(m *http.ServeMux) {
	s := a.s
	m.HandleFunc("GET /api/gestion/tablero", func(w http.ResponseWriter, r *http.Request) {
		t, err := s.ArmarTablero(r.Context())
		a.responder(w, r, http.StatusOK, t, err)
	})
	m.HandleFunc("GET /api/gestion/reclamos", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		l, err := s.ListarReclamos(r.Context(), q.Get("estado"), q.Get("area"))
		a.responder(w, r, http.StatusOK, l, err)
	})
	m.HandleFunc("GET /api/gestion/reclamos/{numero}", func(w http.ResponseWriter, r *http.Request) {
		rec, err := s.ReclamoInterno(r.Context(), r.PathValue("numero"))
		a.responder(w, r, http.StatusOK, rec, err)
	})
	m.HandleFunc("POST /api/gestion/reclamos/{numero}/estado", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Estado  string `json:"estado"`
			Oficina string `json:"oficina"`
			Detalle string `json:"detalle"`
		}
		if !a.leer(w, r, &in) {
			return
		}
		rec, err := s.CambiarEstadoReclamo(r.Context(), r.PathValue("numero"), in.Estado, in.Oficina, in.Detalle)
		a.responder(w, r, http.StatusOK, rec, err)
	})
	m.HandleFunc("GET /api/gestion/ordenes", func(w http.ResponseWriter, r *http.Request) {
		l, err := s.ListarOrdenes(r.Context(), r.URL.Query().Get("reclamo"))
		a.responder(w, r, http.StatusOK, l, err)
	})
	m.HandleFunc("POST /api/gestion/ordenes", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Reclamo   string `json:"reclamo"`
			Cuadrilla string `json:"cuadrilla"`
			Notas     string `json:"notas"`
		}
		if !a.leer(w, r, &in) {
			return
		}
		o, err := s.CrearOrden(r.Context(), in.Reclamo, in.Cuadrilla, in.Notas)
		a.responder(w, r, http.StatusCreated, o, err)
	})
	m.HandleFunc("POST /api/gestion/ordenes/{id}/reasignar", func(w http.ResponseWriter, r *http.Request) {
		id, err := idOrden(r.PathValue("id"))
		if err != nil {
			a.responder(w, r, 0, nil, err)
			return
		}
		var in struct {
			Cuadrilla string `json:"cuadrilla"`
			Motivo    string `json:"motivo"`
		}
		if !a.leer(w, r, &in) {
			return
		}
		o, err := s.ReasignarOrden(r.Context(), id, in.Cuadrilla, in.Motivo)
		a.responder(w, r, http.StatusOK, o, err)
	})
	m.HandleFunc("POST /api/gestion/ordenes/{id}/cerrar", func(w http.ResponseWriter, r *http.Request) {
		id, err := idOrden(r.PathValue("id"))
		if err != nil {
			a.responder(w, r, 0, nil, err)
			return
		}
		var in struct {
			Resultado string `json:"resultado"`
			Notas     string `json:"notas"`
		}
		if !a.leer(w, r, &in) {
			return
		}
		o, err := s.CerrarOrden(r.Context(), id, in.Resultado, in.Notas)
		a.responder(w, r, http.StatusOK, o, err)
	})
	m.HandleFunc("POST /api/gestion/expedientes/{numero}/movimientos", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Area    string `json:"area"`
			Estado  string `json:"estado"`
			Detalle string `json:"detalle"`
		}
		if !a.leer(w, r, &in) {
			return
		}
		err := s.MoverExpediente(r.Context(), r.PathValue("numero"), in.Area, in.Estado, in.Detalle)
		a.responder(w, r, http.StatusOK, map[string]bool{"ok": true}, err)
	})
	m.HandleFunc("GET /api/gestion/turnos/{servicio}/{fecha}", func(w http.ResponseWriter, r *http.Request) {
		l, err := s.AgendaDelDia(r.Context(), r.PathValue("servicio"), r.PathValue("fecha"))
		a.responder(w, r, http.StatusOK, l, err)
	})
	m.HandleFunc("/api/gestion/", rutaInexistente)
}

func rutaInexistente(w http.ResponseWriter, _ *http.Request) {
	escribirJSON(w, http.StatusNotFound, cuerpoError{Error: "no existe esa ruta", Codigo: "ruta_inexistente",
		QueHacer: "Revisá la ruta y el método."})
}

// credencial lee la clave de seguimiento y el DNI de los headers
// X-Clave-Seguimiento y X-DNI (nunca de la URL, que queda en los logs).
func (a *api) credencial(w http.ResponseWriter, r *http.Request) (perfil.Credencial, bool) {
	c, err := perfil.NormalizarCredencial(r.Header.Get("X-Clave-Seguimiento"), r.Header.Get("X-DNI"))
	if err != nil {
		a.responder(w, r, 0, nil, err)
		return c, false
	}
	return c, true
}

// cuerpoError es el formato de error de toda la API.
type cuerpoError struct {
	Error    string `json:"error"`
	Codigo   string `json:"codigo,omitempty"`
	Campo    string `json:"campo,omitempty"`
	QueHacer string `json:"que_hacer,omitempty"`
}

// leer decodifica un único objeto JSON del cuerpo. Exige Content-Type
// application/json y rechaza lo que venga después del objeto.
func (a *api) leer(w http.ResponseWriter, r *http.Request, v any) bool {
	if mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mt != "application/json" {
		escribirJSON(w, http.StatusUnsupportedMediaType, cuerpoError{Error: "el cuerpo tiene que ser JSON",
			Codigo: "tipo_no_soportado", QueHacer: "Mandá el header Content-Type: application/json."})
		return false
	}
	dec := json.NewDecoder(r.Body)
	err := dec.Decode(v)
	if err == nil && dec.Decode(&struct{}{}) != io.EOF {
		err = errors.New("datos después del objeto JSON")
	}
	if err != nil {
		var grande *http.MaxBytesError
		if errors.As(err, &grande) {
			escribirJSON(w, http.StatusRequestEntityTooLarge, cuerpoError{Error: "el pedido es demasiado grande",
				Codigo: "cuerpo_grande", QueHacer: "Mandá menos datos: los textos largos tienen un máximo por campo."})
			return false
		}
		ce := cuerpoError{Error: "el cuerpo no es un objeto JSON válido", Codigo: "json_invalido",
			QueHacer: "Mandá un único objeto JSON con los campos documentados."}
		var tipo *json.UnmarshalTypeError
		if errors.As(err, &tipo) {
			ce.Error, ce.Codigo, ce.Campo = "un dato tiene un tipo incorrecto", "tipo_invalido", tipo.Field
			ce.QueHacer = "Revisá el tipo del campo " + tipo.Field + " (texto, número u objeto)."
		}
		escribirJSON(w, http.StatusBadRequest, ce)
		return false
	}
	return true
}

// responder escribe v con el código ok, o el error con su código HTTP. Los
// errores internos se registran y salen genéricos (500).
func (a *api) responder(w http.ResponseWriter, r *http.Request, ok int, v any, err error) {
	if err == nil {
		escribirJSON(w, ok, v)
		return
	}
	if e := dominio.Como(err); e != nil {
		escribirJSON(w, e.HTTP(), cuerpoError{Error: e.Mensaje, Codigo: e.Codigo, Campo: e.Campo, QueHacer: siVacio(e.QueHacer, queHacerPorTipo[e.Tipo])})
		return
	}
	a.log.Error("api: error interno", "metodo", r.Method, "ruta", r.URL.Path, "error", err)
	escribirJSON(w, http.StatusInternalServerError, cuerpoError{Error: "error interno del servidor", Codigo: "error_interno",
		QueHacer: "Reintentá en unos minutos; si sigue, avisá al municipio."})
}

// queHacerPorTipo completa la indicación de los errores que no la traen.
var queHacerPorTipo = map[dominio.Tipo]string{
	dominio.Invalido:     "Revisá el dato indicado en campo y volvé a intentar.",
	dominio.NoEncontrado: "Revisá el número y la credencial (clave de seguimiento en X-Clave-Seguimiento o DNI en X-DNI) del comprobante. No pruebes combinaciones al azar.",
	dominio.Conflicto:    "Volvé a consultar el estado actual antes de reintentar.",
	dominio.Regla:        "El pedido no cumple una regla del organismo: corregilo según el mensaje.",
	dominio.Limite:       "Esperá unos minutos antes de volver a intentar.",
	dominio.NoSoportado:  "Este organismo no ofrece esta función por este canal.",
}

func escribirJSON(w http.ResponseWriter, codigo int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(codigo)
	_ = json.NewEncoder(w).Encode(v)
}
