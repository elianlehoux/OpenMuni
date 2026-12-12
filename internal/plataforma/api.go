package plataforma

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"html/template"
	"net/http"
	"strconv"

	"openmuni/internal/perfil"
)

// API arma el servidor HTTP de la plataforma:
//
//	/mcp            servidor MCP (perfil municipal) para asistentes y el router
//	/api/v1/...     API pública REST para la web o la app del vecino
//	/api/gestion/... API interna para empleados (header X-Api-Key)
//	/panel          tablero HTML simple para empleados (?clave=...)
//	/salud          chequeo de vida
func API(s *Store, claveGestion string) http.Handler {
	m := http.NewServeMux()
	m.Handle("/mcp", perfil.Handler(perfil.NuevoServidor(s, "openmuni-"+s.muni.ID)))
	m.HandleFunc("GET /salud", func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte("ok")) })

	// Pública
	m.HandleFunc("GET /api/v1/municipio", func(w http.ResponseWriter, r *http.Request) {
		i, err := s.Info(r.Context())
		i.Funciones = s.Capacidades().Lista()
		responder(w, i, err)
	})
	m.HandleFunc("GET /api/v1/tramites", func(w http.ResponseWriter, r *http.Request) {
		l, err := s.BuscarTramites(r.Context(), r.URL.Query().Get("q"))
		responder(w, l, err)
	})
	m.HandleFunc("GET /api/v1/tramites/{id}", func(w http.ResponseWriter, r *http.Request) {
		t, err := s.VerTramite(r.Context(), r.PathValue("id"))
		responder(w, t, err)
	})
	m.HandleFunc("GET /api/v1/reclamos/categorias", func(w http.ResponseWriter, r *http.Request) {
		l, err := s.CategoriasReclamo(r.Context())
		responder(w, l, err)
	})
	m.HandleFunc("POST /api/v1/reclamos", func(w http.ResponseWriter, r *http.Request) {
		var in perfil.NuevoReclamo
		if !leer(w, r, &in) {
			return
		}
		rec, err := s.CrearReclamo(r.Context(), in)
		responder(w, rec, err)
	})
	m.HandleFunc("GET /api/v1/reclamos/{numero}", func(w http.ResponseWriter, r *http.Request) {
		rec, err := s.ConsultarReclamo(r.Context(), r.PathValue("numero"))
		responder(w, rec, err)
	})
	m.HandleFunc("GET /api/v1/turnos/servicios", func(w http.ResponseWriter, r *http.Request) {
		l, err := s.ServiciosTurnos(r.Context())
		responder(w, l, err)
	})
	m.HandleFunc("GET /api/v1/turnos/servicios/{id}/cupos", func(w http.ResponseWriter, r *http.Request) {
		l, err := s.TurnosDisponibles(r.Context(), r.PathValue("id"), r.URL.Query().Get("desde"), r.URL.Query().Get("hasta"))
		responder(w, l, err)
	})
	m.HandleFunc("POST /api/v1/turnos", func(w http.ResponseWriter, r *http.Request) {
		var in perfil.NuevaReserva
		if !leer(w, r, &in) {
			return
		}
		t, err := s.ReservarTurno(r.Context(), in)
		responder(w, t, err)
	})
	m.HandleFunc("GET /api/v1/expedientes/{numero}", func(w http.ResponseWriter, r *http.Request) {
		e, err := s.ConsultarExpediente(r.Context(), r.PathValue("numero"), r.URL.Query().Get("dni"))
		responder(w, e, err)
	})
	m.HandleFunc("GET /api/v1/obras", func(w http.ResponseWriter, r *http.Request) {
		l, err := s.Obras(r.Context())
		responder(w, l, err)
	})

	// Gestión interna
	g := http.NewServeMux()
	g.HandleFunc("GET /api/gestion/tablero", func(w http.ResponseWriter, r *http.Request) {
		t, err := s.ArmarTablero(r.Context())
		responder(w, t, err)
	})
	g.HandleFunc("GET /api/gestion/reclamos", func(w http.ResponseWriter, r *http.Request) {
		l, err := s.ListarReclamos(r.Context(), r.URL.Query().Get("estado"), r.URL.Query().Get("area"))
		responder(w, l, err)
	})
	g.HandleFunc("POST /api/gestion/reclamos/{numero}/estado", func(w http.ResponseWriter, r *http.Request) {
		var in struct{ Estado, Oficina, Detalle string }
		if !leer(w, r, &in) {
			return
		}
		rec, err := s.CambiarEstadoReclamo(r.Context(), r.PathValue("numero"), in.Estado, in.Oficina, in.Detalle)
		responder(w, rec, err)
	})
	g.HandleFunc("POST /api/gestion/ordenes", func(w http.ResponseWriter, r *http.Request) {
		var in struct{ Reclamo, Cuadrilla, Notas string }
		if !leer(w, r, &in) {
			return
		}
		o, err := s.CrearOrden(r.Context(), in.Reclamo, in.Cuadrilla, in.Notas)
		responder(w, o, err)
	})
	g.HandleFunc("POST /api/gestion/ordenes/{id}/cerrar", func(w http.ResponseWriter, r *http.Request) {
		id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
		var in struct{ Notas string }
		if !leer(w, r, &in) {
			return
		}
		o, err := s.CerrarOrden(r.Context(), id, in.Notas)
		responder(w, o, err)
	})
	g.HandleFunc("POST /api/gestion/expedientes/{numero}/movimientos", func(w http.ResponseWriter, r *http.Request) {
		var in struct{ Area, Estado, Detalle string }
		if !leer(w, r, &in) {
			return
		}
		err := s.MoverExpediente(r.Context(), r.PathValue("numero"), in.Area, in.Estado, in.Detalle)
		responder(w, map[string]bool{"ok": err == nil}, err)
	})
	g.HandleFunc("GET /api/gestion/turnos/{servicio}/{fecha}", func(w http.ResponseWriter, r *http.Request) {
		l, err := s.AgendaDelDia(r.Context(), r.PathValue("servicio"), r.PathValue("fecha"))
		responder(w, l, err)
	})
	m.Handle("/api/gestion/", conClave(claveGestion, "header", g))
	m.Handle("GET /panel", conClave(claveGestion, "query", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t, err := s.ArmarTablero(r.Context())
		if err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		recs, _ := s.ListarReclamos(r.Context(), "", "")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_ = panel.Execute(w, map[string]any{"Muni": s.muni, "T": t, "Reclamos": recs})
	})))
	return m
}

func conClave(clave, donde string, h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		dada := r.Header.Get("X-Api-Key")
		if donde == "query" {
			dada = r.URL.Query().Get("clave")
		}
		if clave == "" || subtle.ConstantTimeCompare([]byte(dada), []byte(clave)) != 1 {
			http.Error(w, "clave de gestión inválida", http.StatusUnauthorized)
			return
		}
		h.ServeHTTP(w, r)
	})
}

func leer(w http.ResponseWriter, r *http.Request, v any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	if err := json.NewDecoder(r.Body).Decode(v); err != nil {
		http.Error(w, `{"error":"JSON inválido"}`, http.StatusBadRequest)
		return false
	}
	return true
}

func responder(w http.ResponseWriter, v any, err error) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	if err != nil {
		code := http.StatusBadRequest
		if errors.Is(err, perfil.ErrNoEncontrado) {
			code = http.StatusNotFound
		}
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
		return
	}
	_ = json.NewEncoder(w).Encode(v)
}

var panel = template.Must(template.New("panel").Parse(`<!doctype html><html lang="es"><head><meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1"><title>OpenMuni · {{.Muni.Nombre}}</title>
<style>
body{font-family:system-ui,sans-serif;margin:0;background:#f6f7f9;color:#1d2430}
header{background:#1d4ed8;color:#fff;padding:16px 24px}header h1{margin:0;font-size:20px}
main{padding:24px;max-width:1100px;margin:auto}.kpis{display:flex;gap:12px;flex-wrap:wrap}
.kpi{background:#fff;border-radius:10px;padding:14px 18px;min-width:150px;box-shadow:0 1px 2px #0001}
.kpi b{display:block;font-size:26px}table{width:100%;border-collapse:collapse;background:#fff;margin-top:20px;border-radius:10px;overflow:hidden}
th,td{padding:8px 10px;border-bottom:1px solid #eee;text-align:left;font-size:14px}th{background:#eef2ff}
.e{padding:2px 8px;border-radius:99px;font-size:12px;background:#e5e7eb}.recibido{background:#fde68a}.asignado{background:#bfdbfe}.resuelto{background:#bbf7d0}
</style></head><body><header><h1>OpenMuni · {{.Muni.Nombre}}</h1></header><main>
<div class="kpis">
{{range $k,$v := .T.ReclamosPorEstado}}<div class="kpi">Reclamos {{$k}}<b>{{$v}}</b></div>{{end}}
<div class="kpi">Órdenes abiertas<b>{{.T.OrdenesAbiertas}}</b></div>
<div class="kpi">Turnos próximos<b>{{.T.TurnosProximos}}</b></div>
</div>
<table><tr><th>Número</th><th>Tipo</th><th>Dirección</th><th>Área</th><th>Estado</th></tr>
{{range .Reclamos}}<tr><td>{{.Numero}}</td><td>{{.Categoria}}</td><td>{{.Direccion}}</td><td>{{.Area}}</td><td><span class="e {{.Estado}}">{{.Estado}}</span></td></tr>{{else}}<tr><td colspan="5">Sin reclamos todavía</td></tr>{{end}}
</table></main></body></html>`))
