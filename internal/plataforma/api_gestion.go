package plataforma

import (
	"bytes"
	"net/http"
	"strconv"

	"openmuni/internal/dominio"
	"openmuni/internal/perfil"
)

// API de gestión para el personal y las integraciones. Toda ruta resuelve
// el actor (acceso.exigir) y cada operación controla el permiso del caso
// concreto (área, rol, cuadrilla) y deja su fila de auditoría.

// gestion registra una ruta de gestión cuyo permiso se controla dentro de
// la operación, según el área del caso (api.porCaso). Una ruta de gestión
// que no está ahí ni en permisosRuta exige gestionar en todas las áreas.
func (a *api) gestion(m *http.ServeMux, patron string, h http.HandlerFunc) {
	if a.porCaso == nil {
		a.porCaso = map[string]bool{}
	}
	a.porCaso[patron] = true
	m.HandleFunc(patron, h)
}

// idDe lee un id numérico de la ruta.
func idDe(v, campo string) (int64, error) {
	id, err := strconv.ParseInt(v, 10, 64)
	if err != nil || id <= 0 {
		return 0, dominio.ErrInvalido("id_invalido", campo, "el "+campo+" no es válido", "Usá el número que figura en el listado.")
	}
	return id, nil
}

// quiereCSV dice si el pedido pidió la descarga en CSV.
func quiereCSV(r *http.Request) bool {
	return r.URL.Query().Get("formato") == "csv"
}

// csv responde una descarga CSV o el error en JSON.
func (a *api) csv(w http.ResponseWriter, r *http.Request, nombre string, f func(*bytes.Buffer) error, err error) {
	if err == nil {
		var buf bytes.Buffer
		if err = f(&buf); err == nil {
			w.Header().Set("Content-Type", "text/csv; charset=utf-8")
			w.Header().Set("Content-Disposition", `attachment; filename="`+nombre+`"`)
			w.Header().Set("Cache-Control", "no-store")
			_, _ = w.Write(buf.Bytes())
			return
		}
	}
	a.responder(w, r, 0, nil, err)
}

func filtroDePedido(r *http.Request) FiltroBandeja {
	q := r.URL.Query()
	return FiltroBandeja{Tipo: q.Get("tipo"), Area: q.Get("area"), Estado: q.Get("estado"), Prioridad: q.Get("prioridad"),
		Plazo: q.Get("plazo"), Responsable: q.Get("responsable"), Canal: q.Get("canal"), Texto: q.Get("texto"),
		Cerrados: q.Get("cerrados") == "1" || q.Get("cerrados") == "true", Pagina: entero(q.Get("pagina")), PorPagina: entero(q.Get("por_pagina"))}
}

func (a *api) rutasGestion(m *http.ServeMux) {
	s := a.s
	ok := map[string]bool{"ok": true}

	// ---- Quién soy ----
	a.gestion(m, "GET /api/gestion/yo", func(w http.ResponseWriter, r *http.Request) {
		act := actor(r)
		a.responder(w, r, http.StatusOK, act, nil)
	})

	// ---- Bandeja, vencidos e indicadores ----
	a.gestion(m, "GET /api/gestion/bandeja", func(w http.ResponseWriter, r *http.Request) {
		act := actor(r)
		if quiereCSV(r) {
			l, err := s.TodaLaBandeja(r.Context(), act, filtroDePedido(r))
			a.csv(w, r, "bandeja-"+s.ahora().Format(formatoDia)+".csv", func(b *bytes.Buffer) error { return CSVBandeja(b, l) }, err)
			return
		}
		p, err := s.Bandeja(r.Context(), act, filtroDePedido(r))
		a.responder(w, r, http.StatusOK, p, err)
	})
	a.gestion(m, "GET /api/gestion/vencidos", func(w http.ResponseWriter, r *http.Request) {
		l, err := s.VencidosPorArea(r.Context(), actor(r))
		a.responder(w, r, http.StatusOK, nn(l), err)
	})
	a.gestion(m, "GET /api/gestion/indicadores", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		act := actor(r)
		t, err := s.ArmarTableroGestion(r.Context(), act, q.Get("desde"), q.Get("hasta"))
		if quiereCSV(r) {
			if err == nil {
				err = act.exigir(PermExportar, "")
			}
			a.csv(w, r, "tablero-"+t.Desde+"-"+t.Hasta+".csv", func(b *bytes.Buffer) error { return CSVTablero(b, t) }, err)
			return
		}
		a.responder(w, r, http.StatusOK, t, err)
	})
	// Tablero resumido de la primera versión (cantidades por estado y área).
	a.gestion(m, "GET /api/gestion/tablero", func(w http.ResponseWriter, r *http.Request) {
		err := actor(r).exigir(PermTablero, TodasLasAreas)
		var t Tablero
		if err == nil {
			t, err = s.ArmarTablero(r.Context())
		}
		a.responder(w, r, http.StatusOK, t, err)
	})

	// ---- Reclamos ----
	// Listado de la primera versión: incluye el nombre del vecino, así que
	// exige ver contactos en el área pedida (o en todas si no se pide una).
	a.gestion(m, "GET /api/gestion/reclamos", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		err := actor(r).exigir(PermVerContacto, siVacio(q.Get("area"), TodasLasAreas))
		var l []ReclamoGestion
		if err == nil {
			l, err = s.ListarReclamos(r.Context(), q.Get("estado"), q.Get("area"))
		}
		a.responder(w, r, http.StatusOK, nn(l), err)
	})
	a.gestion(m, "POST /api/gestion/reclamos", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			perfil.NuevoReclamo
			Canal string `json:"canal"`
		}
		if !a.leer(w, r, &in) {
			return
		}
		rec, err := s.CargarReclamo(r.Context(), actor(r), in.NuevoReclamo, in.Canal)
		a.responder(w, r, http.StatusCreated, rec, err)
	})
	a.gestion(m, "GET /api/gestion/reclamos/{numero}", func(w http.ResponseWriter, r *http.Request) {
		f, err := s.VerReclamo(r.Context(), actor(r), r.PathValue("numero"))
		a.responder(w, r, http.StatusOK, f, err)
	})
	a.gestion(m, "POST /api/gestion/reclamos/{numero}/estado", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Estado  string `json:"estado"`
			Detalle string `json:"detalle"`
		}
		if !a.leer(w, r, &in) {
			return
		}
		f, err := s.CambiarEstadoReclamoComo(r.Context(), actor(r), r.PathValue("numero"), in.Estado, in.Detalle)
		a.responder(w, r, http.StatusOK, f, err)
	})
	for _, tipo := range []string{CasoReclamo, CasoExpediente} {
		base := "/api/gestion/" + tipo + "s/{numero}"
		a.gestion(m, "POST "+base+"/asignacion", func(w http.ResponseWriter, r *http.Request) {
			var in CambioAsignacion
			if !a.leer(w, r, &in) {
				return
			}
			err := s.AsignarCaso(r.Context(), actor(r), tipo, r.PathValue("numero"), in)
			a.responder(w, r, http.StatusOK, ok, err)
		})
		a.gestion(m, "POST "+base+"/notas", func(w http.ResponseWriter, r *http.Request) {
			var in struct {
				Texto string `json:"texto"`
			}
			if !a.leer(w, r, &in) {
				return
			}
			n, err := s.AgregarNota(r.Context(), actor(r), tipo, r.PathValue("numero"), in.Texto)
			a.responder(w, r, http.StatusCreated, n, err)
		})
		a.gestion(m, "POST "+base+"/respuesta", func(w http.ResponseWriter, r *http.Request) {
			var in struct {
				Texto string `json:"texto"`
			}
			if !a.leer(w, r, &in) {
				return
			}
			err := s.ResponderVecino(r.Context(), actor(r), tipo, r.PathValue("numero"), in.Texto)
			a.responder(w, r, http.StatusOK, ok, err)
		})
	}

	// ---- Órdenes de trabajo ----
	a.gestion(m, "GET /api/gestion/ordenes", func(w http.ResponseWriter, r *http.Request) {
		act, num := actor(r), r.URL.Query().Get("reclamo")
		var err error
		if num != "" {
			_, err = s.VerReclamo(r.Context(), act, num)
		} else {
			err = act.exigir(PermVer, TodasLasAreas)
		}
		var l []OrdenTrabajo
		if err == nil {
			l, err = s.ListarOrdenes(r.Context(), num)
		}
		a.responder(w, r, http.StatusOK, nn(l), err)
	})
	a.gestion(m, "GET /api/gestion/mis-ordenes", func(w http.ResponseWriter, r *http.Request) {
		l, err := s.MisOrdenes(r.Context(), actor(r), r.URL.Query().Get("cuadrilla"))
		a.responder(w, r, http.StatusOK, nn(l), err)
	})
	a.gestion(m, "POST /api/gestion/ordenes", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Reclamo   string `json:"reclamo"`
			Cuadrilla string `json:"cuadrilla"`
			Notas     string `json:"notas"`
		}
		if !a.leer(w, r, &in) {
			return
		}
		o, err := s.CrearOrdenComo(r.Context(), actor(r), in.Reclamo, in.Cuadrilla, in.Notas)
		a.responder(w, r, http.StatusCreated, o, err)
	})
	a.gestion(m, "POST /api/gestion/ordenes/{id}/reasignar", func(w http.ResponseWriter, r *http.Request) {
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
		o, err := s.ReasignarOrdenComo(r.Context(), actor(r), id, in.Cuadrilla, in.Motivo)
		a.responder(w, r, http.StatusOK, o, err)
	})
	a.gestion(m, "POST /api/gestion/ordenes/{id}/cerrar", func(w http.ResponseWriter, r *http.Request) {
		id, err := idOrden(r.PathValue("id"))
		if err != nil {
			a.responder(w, r, 0, nil, err)
			return
		}
		var in struct {
			Resultado string `json:"resultado"`
			Notas     string `json:"notas"`
			Foto      string `json:"foto"`
		}
		if !a.leer(w, r, &in) {
			return
		}
		o, err := s.CerrarOrdenComo(r.Context(), actor(r), id, in.Resultado, in.Notas, in.Foto)
		a.responder(w, r, http.StatusOK, o, err)
	})

	// ---- Agenda ----
	a.gestion(m, "GET /api/gestion/turnos/{servicio}/{fecha}", func(w http.ResponseWriter, r *http.Request) {
		act, serv, fecha := actor(r), r.PathValue("servicio"), r.PathValue("fecha")
		l, err := s.AgendaDelDiaComo(r.Context(), act, serv, fecha)
		if quiereCSV(r) {
			if err == nil {
				err = act.exigir(PermExportar, "")
			}
			a.csv(w, r, "agenda-"+serv+"-"+fecha+".csv", func(b *bytes.Buffer) error { return CSVAgenda(b, serv, fecha, l) }, err)
			return
		}
		a.responder(w, r, http.StatusOK, nn(l), err)
	})

	// ---- Administración: usuarios, tokens y auditoría ----
	a.gestion(m, "GET /api/gestion/usuarios", func(w http.ResponseWriter, r *http.Request) {
		l, err := s.ListarUsuarios(r.Context(), actor(r))
		a.responder(w, r, http.StatusOK, nn(l), err)
	})
	a.gestion(m, "POST /api/gestion/usuarios", func(w http.ResponseWriter, r *http.Request) {
		var in NuevoUsuario
		if !a.leer(w, r, &in) {
			return
		}
		in.DebeCambiarClave = true
		u, err := s.CrearUsuario(r.Context(), actor(r), in)
		a.responder(w, r, http.StatusCreated, u, err)
	})
	a.gestion(m, "PATCH /api/gestion/usuarios/{id}", func(w http.ResponseWriter, r *http.Request) {
		id, err := idDe(r.PathValue("id"), "id")
		if err != nil {
			a.responder(w, r, 0, nil, err)
			return
		}
		var in struct {
			NuevoUsuario
			Activo *bool `json:"activo"`
		}
		if !a.leer(w, r, &in) {
			return
		}
		activo := in.Activo == nil || *in.Activo
		u, err := s.ModificarUsuario(r.Context(), actor(r), id, in.NuevoUsuario, activo)
		a.responder(w, r, http.StatusOK, u, err)
	})
	a.gestion(m, "POST /api/gestion/usuarios/{id}/clave", func(w http.ResponseWriter, r *http.Request) {
		id, err := idDe(r.PathValue("id"), "id")
		if err != nil {
			a.responder(w, r, 0, nil, err)
			return
		}
		var in struct {
			Clave string `json:"clave"`
		}
		if !a.leer(w, r, &in) {
			return
		}
		err = s.RestablecerClave(r.Context(), actor(r), id, in.Clave)
		a.responder(w, r, http.StatusOK, ok, err)
	})
	a.gestion(m, "GET /api/gestion/tokens", func(w http.ResponseWriter, r *http.Request) {
		l, err := s.ListarTokensServicio(r.Context(), actor(r))
		a.responder(w, r, http.StatusOK, nn(l), err)
	})
	a.gestion(m, "POST /api/gestion/tokens", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Nombre   string    `json:"nombre"`
			Permisos []Permiso `json:"permisos"`
			Areas    []string  `json:"areas"`
			Dias     int       `json:"dias"`
		}
		if !a.leer(w, r, &in) {
			return
		}
		t, err := s.CrearTokenServicio(r.Context(), actor(r), in.Nombre, in.Permisos, in.Areas, in.Dias)
		a.responder(w, r, http.StatusCreated, t, err)
	})
	a.gestion(m, "POST /api/gestion/tokens/{id}/revocar", func(w http.ResponseWriter, r *http.Request) {
		id, err := idDe(r.PathValue("id"), "id")
		if err == nil {
			err = s.RevocarTokenServicio(r.Context(), actor(r), id)
		}
		a.responder(w, r, http.StatusOK, ok, err)
	})
	a.gestion(m, "GET /api/gestion/auditoria", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		p, err := s.ListarAuditoria(r.Context(), actor(r), FiltroAuditoria{Entidad: q.Get("entidad"), EntidadID: q.Get("entidad_id"),
			Actor: q.Get("actor"), Accion: q.Get("accion"), Desde: q.Get("desde"), Hasta: q.Get("hasta"),
			Pagina: entero(q.Get("pagina")), PorPagina: entero(q.Get("por_pagina"))})
		a.responder(w, r, http.StatusOK, p, err)
	})
	a.gestion(m, "GET /api/gestion/auditoria/verificacion", func(w http.ResponseWriter, r *http.Request) {
		v, err := s.VerificarAuditoria(r.Context(), actor(r))
		a.responder(w, r, http.StatusOK, v, err)
	})

	// Expedientes: movimiento libre de la primera versión (solo quien
	// gestiona en todas las áreas; el resto usa estado, pase y recepción).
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
		a.responder(w, r, http.StatusOK, ok, err)
	})
	m.HandleFunc("/api/gestion/", rutaInexistente)
}
