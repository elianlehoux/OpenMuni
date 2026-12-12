package plataforma

import (
	"net/http"

	"openmuni/internal/dominio"
	"openmuni/internal/perfil"
)

// Rutas REST de los servicios al vecino (perfil 0.3). Las públicas son de
// solo lectura y no piden identidad; las escrituras del vecino van por MCP o
// por las rutas de reclamos y turnos que ya existían. Las de gestión son el
// ABM de avisos y las acciones de los empleados.

// rutasServicios: API pública.
func (a *api) rutasServicios(m *http.ServeMux) {
	s := a.s
	m.HandleFunc("GET /api/v1/avisos", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		zona, err := dominio.Linea("zona", q.Get("zona"), false, dominio.MaxDireccion)
		if err != nil {
			a.responder(w, r, 0, nil, err)
			return
		}
		l, err := s.AvisosVigentes(r.Context())
		a.responder(w, r, http.StatusOK, nn(perfil.FiltrarAvisos(l, zona, q.Get("tipo"))), err)
	})
	m.HandleFunc("GET /api/v1/donde", func(w http.ResponseWriter, r *http.Request) {
		q, err := dominio.Linea("q", r.URL.Query().Get("q"), true, dominio.MaxBusqueda)
		if err != nil {
			a.responder(w, r, 0, nil, err)
			return
		}
		d, err := s.DondeHago(r.Context(), q)
		a.responder(w, r, http.StatusOK, d, err)
	})
	m.HandleFunc("GET /api/v1/contactos", func(w http.ResponseWriter, r *http.Request) {
		area, err := dominio.Linea("area", r.URL.Query().Get("area"), false, dominio.MaxNombre)
		if err != nil {
			a.responder(w, r, 0, nil, err)
			return
		}
		c, err := s.ContactoDeArea(r.Context(), area)
		a.responder(w, r, http.StatusOK, c, err)
	})
	m.HandleFunc("GET /api/v1/farmacias", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		fecha, err := dominio.NormalizarFecha("fecha", q.Get("fecha"))
		if err != nil {
			a.responder(w, r, 0, nil, err)
			return
		}
		loc, err := dominio.Linea("localidad", q.Get("localidad"), false, dominio.MaxNombre)
		if err != nil {
			a.responder(w, r, 0, nil, err)
			return
		}
		l, err := s.FarmaciasDeTurno(r.Context(), fecha, loc)
		a.responder(w, r, http.StatusOK, nn(l), err)
	})
	m.HandleFunc("GET /api/v1/recoleccion", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		dir, err := dominio.Linea("direccion", q.Get("direccion"), false, dominio.MaxDireccion)
		if err != nil {
			a.responder(w, r, 0, nil, err)
			return
		}
		barrio, err := dominio.Linea("barrio", q.Get("barrio"), false, dominio.MaxNombre)
		if err != nil {
			a.responder(w, r, 0, nil, err)
			return
		}
		if dir == "" && barrio == "" {
			a.responder(w, r, 0, nil, dominio.ErrInvalido("dato_faltante", "direccion", "hace falta la dirección o el barrio",
				"Mandá direccion (calle y altura) o barrio."))
			return
		}
		rec, err := s.Recoleccion(r.Context(), dir, barrio)
		a.responder(w, r, http.StatusOK, rec, err)
	})
	m.HandleFunc("GET /api/v1/mascotas/perdidas", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		var f perfil.FiltroMascotas
		var err error
		if f.Tipo, err = dominio.NormalizarOpcion("tipo", q.Get("tipo"), []string{perfil.ReportePerdida, perfil.ReporteEncontrada}); err == nil {
			if f.Especie, err = dominio.NormalizarOpcion("especie", q.Get("especie"), perfil.EspeciesMascota); err == nil {
				if f.Zona, err = dominio.Linea("zona", q.Get("zona"), false, dominio.MaxDireccion); err == nil {
					f.Texto, err = dominio.Linea("texto", q.Get("texto"), false, dominio.MaxBusqueda)
				}
			}
		}
		if err != nil {
			a.responder(w, r, 0, nil, err)
			return
		}
		l, err := s.BuscarMascotasPerdidas(r.Context(), f)
		a.responder(w, r, http.StatusOK, nn(l), err)
	})
}

// manejarICal: GET /ical/recoleccion?zona=ID o ?barrio=nombre. El
// calendario se puede suscribir desde cualquier aplicación de calendario.
func (a *api) manejarICal(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	zona, err := dominio.Linea("zona", q.Get("zona"), false, 60)
	if err == nil {
		var barrio string
		if barrio, err = dominio.Linea("barrio", q.Get("barrio"), false, dominio.MaxNombre); err == nil {
			if zona == "" && barrio == "" {
				err = dominio.ErrInvalido("dato_faltante", "barrio", "hace falta la zona o el barrio", "Agregá ?barrio=NOMBRE o ?zona=ID a la dirección.")
			} else {
				var cal []byte
				if cal, err = a.s.ICalRecoleccion(r.Context(), zona, barrio); err == nil {
					w.Header().Set("Content-Type", "text/calendar; charset=utf-8")
					w.Header().Set("Content-Disposition", `inline; filename="recoleccion.ics"`)
					w.Header().Set("Cache-Control", "public, max-age=3600")
					_, _ = w.Write(cal)
					return
				}
			}
		}
	}
	a.responder(w, r, 0, nil, err)
}

// rutasGestionServicios: API interna (con la clave o la sesión de gestión).
func (a *api) rutasGestionServicios(m *http.ServeMux) {
	s := a.s
	// ABM de avisos.
	m.HandleFunc("GET /api/gestion/avisos", func(w http.ResponseWriter, r *http.Request) {
		l, err := s.ListarAvisos(r.Context(), r.URL.Query().Get("vencidos") != "")
		a.responder(w, r, http.StatusOK, nn(l), err)
	})
	m.HandleFunc("POST /api/gestion/avisos", func(w http.ResponseWriter, r *http.Request) {
		var in perfil.Aviso
		if !a.leer(w, r, &in) {
			return
		}
		in.ID = ""
		av, err := s.GuardarAviso(r.Context(), in)
		a.responder(w, r, http.StatusCreated, av, err)
	})
	m.HandleFunc("PUT /api/gestion/avisos/{id}", func(w http.ResponseWriter, r *http.Request) {
		var in perfil.Aviso
		if !a.leer(w, r, &in) {
			return
		}
		in.ID = r.PathValue("id")
		av, err := s.GuardarAviso(r.Context(), in)
		a.responder(w, r, http.StatusOK, av, err)
	})
	m.HandleFunc("DELETE /api/gestion/avisos/{id}", func(w http.ResponseWriter, r *http.Request) {
		err := s.BorrarAviso(r.Context(), r.PathValue("id"))
		a.responder(w, r, http.StatusOK, map[string]bool{"ok": true}, err)
	})
	// Reclamos: unir un duplicado al principal.
	m.HandleFunc("POST /api/gestion/reclamos/{numero}/unir", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Duplicado string `json:"duplicado"`
			Oficina   string `json:"oficina"`
		}
		if !a.leer(w, r, &in) {
			return
		}
		rec, err := s.UnirReclamos(r.Context(), r.PathValue("numero"), in.Duplicado, in.Oficina)
		a.responder(w, r, http.StatusOK, rec, err)
	})
	// Turnos: asistencia y bloqueo de franjas (con reprogramación masiva).
	m.HandleFunc("POST /api/gestion/turnos/{codigo}/asistencia", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Asistencia string `json:"asistencia"`
		}
		if !a.leer(w, r, &in) {
			return
		}
		t, err := s.MarcarAsistencia(r.Context(), r.PathValue("codigo"), in.Asistencia)
		a.responder(w, r, http.StatusOK, t, err)
	})
	m.HandleFunc("POST /api/gestion/bloqueos", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Servicio    string `json:"servicio"`
			Desde       string `json:"desde"`
			Hasta       string `json:"hasta"`
			Motivo      string `json:"motivo"`
			Reprogramar bool   `json:"reprogramar"`
		}
		if !a.leer(w, r, &in) {
			return
		}
		res, err := s.BloquearFranja(r.Context(), in.Servicio, in.Desde, in.Hasta, in.Motivo, in.Reprogramar)
		a.responder(w, r, http.StatusCreated, res, err)
	})
	// Expedientes: ver, cambiar de estado (observar, aprobar, rechazar...),
	// pase a otra área y recepción del pase.
	m.HandleFunc("GET /api/gestion/expedientes/{numero}", func(w http.ResponseWriter, r *http.Request) {
		e, err := s.ExpedienteInterno(r.Context(), r.PathValue("numero"))
		a.responder(w, r, http.StatusOK, e, err)
	})
	m.HandleFunc("POST /api/gestion/expedientes/{numero}/estado", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Estado  string `json:"estado"`
			Oficina string `json:"oficina"`
			Detalle string `json:"detalle"`
		}
		if !a.leer(w, r, &in) {
			return
		}
		e, err := s.CambiarEstadoExpediente(r.Context(), r.PathValue("numero"), in.Estado, in.Oficina, in.Detalle)
		a.responder(w, r, http.StatusOK, e, err)
	})
	m.HandleFunc("POST /api/gestion/expedientes/{numero}/pase", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Hacia   string `json:"hacia"`
			Detalle string `json:"detalle"`
		}
		if !a.leer(w, r, &in) {
			return
		}
		e, err := s.PaseExpediente(r.Context(), r.PathValue("numero"), in.Hacia, in.Detalle)
		a.responder(w, r, http.StatusOK, e, err)
	})
	m.HandleFunc("POST /api/gestion/expedientes/{numero}/recepcion", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Area  string `json:"area"`
			Quien string `json:"quien"`
		}
		if !a.leer(w, r, &in) {
			return
		}
		e, err := s.RecibirPase(r.Context(), r.PathValue("numero"), in.Area, in.Quien)
		a.responder(w, r, http.StatusOK, e, err)
	})
	// Mascotas: dar por resuelto un reporte (apareció, se entregó).
	m.HandleFunc("POST /api/gestion/mascotas/reportes/{numero}/resolver", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Detalle string `json:"detalle"`
		}
		if !a.leer(w, r, &in) {
			return
		}
		rep, err := s.ResolverReporteMascota(r.Context(), r.PathValue("numero"), in.Detalle)
		a.responder(w, r, http.StatusOK, rep, err)
	})
	// Cola de avisos a vecinos de un reclamo, turno o expediente.
	m.HandleFunc("GET /api/gestion/avisos-vecinos", func(w http.ResponseWriter, r *http.Request) {
		ref, err := dominio.Linea("referencia", r.URL.Query().Get("referencia"), true, 60)
		if err != nil {
			a.responder(w, r, 0, nil, err)
			return
		}
		l, err := s.AvisosDe(r.Context(), ref)
		for i := range l {
			l[i].Destino = EnmascararDestino(l[i].Destino)
		}
		a.responder(w, r, http.StatusOK, nn(l), err)
	})
}
