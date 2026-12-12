package plataforma

import (
	"bytes"
	"context"
	"embed"
	"fmt"
	"html/template"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"openmuni/internal/dominio"
	"openmuni/internal/perfil"
)

// Panel web de gestión: HTML generado en el servidor con html/template, sin
// frameworks, sin CDN y sin JavaScript (la política de contenido no permite
// scripts). Cada formulario lleva el token CSRF de la sesión; cada acción
// pasa por las mismas operaciones con permisos y auditoría que la API y el
// MCP de gestión. Pensado para usarse también desde el celular.

//go:embed panel/*.html
var archivosPanel embed.FS

var funcionesPanel = template.FuncMap{
	"fecha": func(v string) string {
		if t, err := time.Parse(time.RFC3339, v); err == nil {
			return t.Format("02/01/2006 15:04")
		}
		return v
	},
	"dia": func(v string) string {
		if t, err := time.Parse(formatoDia, v); err == nil {
			return t.Format("02/01/2006")
		}
		return v
	},
	"texto":   func(v string) string { return strings.ReplaceAll(v, "_", " ") },
	"tiene":   func(l []string, v string) bool { return slices.Contains(l, v) },
	"decimal": numeroCSV,
	"plazo": func(p string) string {
		return map[string]string{PlazoVencido: "Vencido", PlazoPorVencer: "Vence pronto", PlazoEnTermino: "En plazo",
			PlazoSinPlazo: "Sin plazo", PlazoEsperando: "Espera al vecino"}[p]
	},
	"entero": func(p *int) int {
		if p == nil {
			return 0
		}
		return *p
	},
	"roles":            func() []string { return Roles },
	"prioridades":      func() []string { return Prioridades },
	"permisosServicio": func() []Permiso { return PermisosOperativos },
	"suma":             func(a, b int) int { return a + b },
	"resta":            func(a, b int) int { return a - b },
	"lista":            func(v ...string) []string { return v },
	"mapaCalor":        mapaDeCalor,
	"filaRol": func(l []RolArea, i int) RolArea {
		if i < len(l) {
			return l[i]
		}
		return RolArea{}
	},
	"coord": func(v *float64) string {
		if v == nil {
			return ""
		}
		return strconv.FormatFloat(*v, 'f', 6, 64)
	},
	"dict": func(kv ...any) map[string]any {
		m := map[string]any{}
		for i := 0; i+1 < len(kv); i += 2 {
			if k, ok := kv[i].(string); ok {
				m[k] = kv[i+1]
			}
		}
		return m
	},
	// campo lee un valor de un formulario anterior (para no perder lo escrito).
	"campo": func(v any, k string) string {
		if f, ok := v.(url.Values); ok {
			return f.Get(k)
		}
		return ""
	},
}

// paginasPanel: cada página se arma con la base y su propio archivo.
var paginasPanel = func() map[string]*template.Template {
	m := map[string]*template.Template{}
	for _, p := range []string{"ingreso", "bandeja", "reclamo", "expediente", "nuevo_reclamo", "reclamo_cargado", "agenda", "avisos",
		"tablero", "cuadrilla", "usuarios", "auditoria", "clave", "asistente", "token"} {
		m[p] = template.Must(template.New("base").Funcs(funcionesPanel).ParseFS(archivosPanel, "panel/base.html", "panel/"+p+".html"))
	}
	return m
}()

// vistaPanel son los datos comunes de toda página.
type vistaPanel struct {
	Muni   string
	Titulo string
	Actor  Actor
	CSRF   string
	Nav    []itemNav
	Activo string
	Error  string
	OK     string
	Datos  any
}

type itemNav struct {
	Ruta, Texto string
}

type panel struct {
	acc *acceso
	s   *Store
}

func navDe(a Actor) []itemNav {
	var n []itemNav
	if todas, areas := areasBandeja(a); todas || len(areas) > 0 {
		n = append(n, itemNav{"/panel/bandeja", "Bandeja"})
	}
	if a.Cuadrilla != "" {
		n = append(n, itemNav{"/panel/cuadrilla", "Mis órdenes"})
	}
	if a.Puede(PermAlta, "") {
		n = append(n, itemNav{"/panel/nuevo-reclamo", "Cargar reclamo"})
	}
	if a.Puede(PermVer, "") && !soloCuadrilla(a) {
		n = append(n, itemNav{"/panel/agenda", "Agenda"})
	}
	if a.Puede(PermAvisos, "") {
		n = append(n, itemNav{"/panel/avisos", "Avisos"})
	}
	if a.Puede(PermTablero, "") {
		n = append(n, itemNav{"/panel/tablero", "Tablero"})
	}
	if a.Puede(PermUsuarios, "") {
		n = append(n, itemNav{"/panel/usuarios", "Usuarios"})
	}
	if a.Puede(PermAuditoria, "") {
		n = append(n, itemNav{"/panel/auditoria", "Auditoría"})
	}
	return append(n, itemNav{"/panel/asistente", "Asistente"}, itemNav{"/panel/clave", "Mi cuenta"})
}

// soloCuadrilla dice si todo lo que tiene el actor es rol cuadrilla.
func soloCuadrilla(a Actor) bool {
	if a.Tipo != ActorUsuario || len(a.Roles) == 0 {
		return false
	}
	for _, r := range a.Roles {
		if r != RolCuadrilla {
			return false
		}
	}
	return true
}

// render muestra una página. Un error de dominio se muestra arriba con el
// código HTTP que corresponde; uno interno se registra y sale genérico.
func (p *panel) render(w http.ResponseWriter, r *http.Request, a Actor, pagina, titulo string, datos any, err error) {
	v := vistaPanel{Muni: p.s.muni.Nombre, Titulo: titulo, Actor: a, CSRF: csrfDe(a), Nav: navDe(a), Activo: r.URL.Path, Datos: datos,
		OK: mensajeOK[r.URL.Query().Get("ok")]}
	codigo := http.StatusOK
	if err != nil {
		v.Error, codigo = p.mensajeError(r, err)
	}
	var buf bytes.Buffer
	if e := paginasPanel[pagina].ExecuteTemplate(&buf, "base", v); e != nil {
		p.acc.log.Error("panel: plantilla", "pagina", pagina, "error", e)
		http.Error(w, "error interno", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(codigo)
	_, _ = w.Write(buf.Bytes())
}

func (p *panel) mensajeError(r *http.Request, err error) (string, int) {
	if e := dominio.Como(err); e != nil {
		msg := e.Mensaje
		if e.QueHacer != "" {
			msg += ". " + e.QueHacer
		}
		return strings.ToUpper(msg[:1]) + msg[1:], e.HTTP()
	}
	p.acc.log.Error("panel: error interno", "ruta", r.URL.Path, "error", err)
	return "Hubo un error interno. Reintentá en unos minutos; si sigue, avisá a quien administra OpenMuni.", http.StatusInternalServerError
}

// mensajeOK: confirmaciones después de redirigir (nunca texto del pedido).
var mensajeOK = map[string]string{
	"estado": "Listo: se cambió el estado.", "asignado": "Listo: se actualizó la asignación.", "nota": "Listo: se guardó la nota interna.",
	"respuesta": "Listo: la respuesta quedó en el historial que ve el vecino.", "orden": "Listo: se creó la orden de trabajo.",
	"cerrada": "Listo: se cerró la orden.", "pase": "Listo: se envió el pase.", "recibido": "Listo: se recibió el expediente.",
	"asistencia": "Listo: se marcó la asistencia.", "aviso": "Listo: se publicó el aviso.", "usuario": "Listo: se guardó el usuario.",
	"clave": "Listo: se cambió la contraseña.", "revocado": "Listo: se revocó el acceso.", "unido": "Listo: se unió el duplicado.",
	"temporal": "Listo: la persona tiene que cambiar la contraseña temporal al entrar.",
}

func volver(w http.ResponseWriter, r *http.Request, ruta, ok string) {
	http.Redirect(w, r, ruta+"?ok="+url.QueryEscape(ok), http.StatusSeeOther)
}

// enviarCSV escribe una descarga CSV.
func enviarCSV(w http.ResponseWriter, nombre string, f func(*bytes.Buffer) error) error {
	var buf bytes.Buffer
	if err := f(&buf); err != nil {
		return err
	}
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="`+nombre+`"`)
	w.Header().Set("Cache-Control", "no-store")
	_, err := w.Write(buf.Bytes())
	return err
}

func (p *panel) get(m *http.ServeMux, ruta string, h func(w http.ResponseWriter, r *http.Request, a Actor)) {
	m.HandleFunc("GET "+ruta, func(w http.ResponseWriter, r *http.Request) {
		if a, ok := p.acc.sesionPanel(w, r, false); ok {
			h(w, r, a)
		}
	})
}

func (p *panel) post(m *http.ServeMux, ruta string, h func(w http.ResponseWriter, r *http.Request, a Actor)) {
	m.Handle("POST "+ruta, p.acc.cruzado.Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if a, ok := p.acc.postPanel(w, r, false); ok {
			h(w, r, a)
		}
	})))
}

func entero(v string) int {
	n, _ := strconv.Atoi(v)
	return n
}

// rutas registra las páginas del panel.
func (p *panel) rutas(m *http.ServeMux) {
	s := p.s
	m.HandleFunc("GET /panel", func(w http.ResponseWriter, r *http.Request) {
		a, ok := p.acc.sesionPanel(w, r, false)
		if !ok {
			return
		}
		destino := "/panel/bandeja"
		if todas, areas := areasBandeja(a); !todas && len(areas) == 0 {
			destino = "/panel/asistente"
			if a.Cuadrilla != "" {
				destino = "/panel/cuadrilla"
			} else if a.Puede(PermTablero, "") {
				destino = "/panel/tablero"
			}
		}
		http.Redirect(w, r, destino, http.StatusSeeOther)
	})

	// ---- Bandeja ----
	filtro := func(r *http.Request) FiltroBandeja {
		q := r.URL.Query()
		return FiltroBandeja{Tipo: q.Get("tipo"), Area: q.Get("area"), Estado: q.Get("estado"), Prioridad: q.Get("prioridad"),
			Plazo: q.Get("plazo"), Responsable: q.Get("responsable"), Canal: q.Get("canal"), Texto: q.Get("texto"),
			Cerrados: q.Get("cerrados") != "", Pagina: entero(q.Get("pagina"))}
	}
	p.get(m, "/panel/bandeja", func(w http.ResponseWriter, r *http.Request, a Actor) {
		f := filtro(r)
		b, err := s.Bandeja(r.Context(), a, f)
		var res []ResumenArea
		if err == nil {
			res, err = s.VencidosPorArea(r.Context(), a)
		}
		q := r.URL.Query()
		q.Del("pagina")
		q.Del("ok")
		p.render(w, r, a, "bandeja", "Bandeja", map[string]any{"B": b, "F": f, "Resumen": res, "Consulta": q.Encode(),
			"PuedeExportar": a.Puede(PermExportar, "")}, err)
	})
	p.get(m, "/panel/bandeja.csv", func(w http.ResponseWriter, r *http.Request, a Actor) {
		l, err := s.TodaLaBandeja(r.Context(), a, filtro(r))
		if err == nil {
			err = enviarCSV(w, "bandeja-"+s.ahora().Format(formatoDia)+".csv", func(b *bytes.Buffer) error { return CSVBandeja(b, l) })
		}
		if err != nil {
			p.render(w, r, a, "bandeja", "Bandeja", map[string]any{"B": PaginaBandeja{}}, err)
		}
	})

	// ---- Reclamos ----
	fichaReclamo := func(w http.ResponseWriter, r *http.Request, a Actor, num string, errAccion error) {
		f, err := s.VerReclamo(r.Context(), a, num)
		if err != nil {
			p.render(w, r, a, "reclamo", "Reclamo", nil, err)
			return
		}
		d := map[string]any{"F": f}
		if slices.Contains(f.Acciones, AccionAsignar) {
			d["Responsables"], _ = s.Responsables(r.Context(), a, f.Area)
		}
		if slices.Contains(f.Acciones, AccionOrden) {
			d["Cuadrillas"], _ = s.Cuadrillas(r.Context(), f.Area)
		}
		p.render(w, r, a, "reclamo", "Reclamo "+f.Numero, d, errAccion)
	}
	p.get(m, "/panel/reclamos/{numero}", func(w http.ResponseWriter, r *http.Request, a Actor) {
		fichaReclamo(w, r, a, r.PathValue("numero"), nil)
	})
	p.post(m, "/panel/reclamos/{numero}/{accion}", func(w http.ResponseWriter, r *http.Request, a Actor) {
		num, f, ctx := r.PathValue("numero"), r.PostForm, r.Context()
		var err error
		ok := ""
		switch r.PathValue("accion") {
		case "estado":
			_, err = s.CambiarEstadoReclamoComo(ctx, a, num, f.Get("estado"), f.Get("detalle"))
			ok = "estado"
		case "asignar":
			err = s.AsignarCaso(ctx, a, CasoReclamo, num, cambioDeFormulario(f))
			ok = "asignado"
		case "tomar":
			id := a.ID
			err = s.AsignarCaso(ctx, a, CasoReclamo, num, CambioAsignacion{ResponsableID: &id})
			ok = "asignado"
		case "nota":
			_, err = s.AgregarNota(ctx, a, CasoReclamo, num, f.Get("texto"))
			ok = "nota"
		case "respuesta":
			err = s.ResponderVecino(ctx, a, CasoReclamo, num, f.Get("texto"))
			ok = "respuesta"
		case "orden":
			_, err = s.CrearOrdenComo(ctx, a, num, f.Get("cuadrilla"), f.Get("notas"))
			ok = "orden"
		case "unir":
			_, err = s.UnirReclamosComo(ctx, a, f.Get("principal"), num)
			ok = "unido"
			if err == nil {
				num = f.Get("principal")
			}
		default:
			http.NotFound(w, r)
			return
		}
		if err != nil {
			fichaReclamo(w, r, a, num, err)
			return
		}
		n, _ := numeroCaso(CasoReclamo, num)
		volver(w, r, "/panel/reclamos/"+n, ok)
	})
	p.post(m, "/panel/ordenes/{id}/cerrar", func(w http.ResponseWriter, r *http.Request, a Actor) {
		id, err := idOrden(r.PathValue("id"))
		if err == nil {
			_, err = s.CerrarOrdenComo(r.Context(), a, id, r.PostForm.Get("resultado"), r.PostForm.Get("notas"), r.PostForm.Get("foto"))
		}
		desde := r.PostForm.Get("desde")
		if err != nil {
			if desde == "cuadrilla" {
				p.cuadrilla(w, r, a, err)
				return
			}
			o, _ := leerOrden(r.Context(), s.db, id)
			fichaReclamo(w, r, a, o.Reclamo, err)
			return
		}
		if desde == "cuadrilla" {
			volver(w, r, "/panel/cuadrilla", "cerrada")
			return
		}
		o, _ := leerOrden(r.Context(), s.db, id)
		volver(w, r, "/panel/reclamos/"+o.Reclamo, "cerrada")
	})

	// ---- Expedientes ----
	fichaExpediente := func(w http.ResponseWriter, r *http.Request, a Actor, num string, errAccion error) {
		f, err := s.VerExpediente(r.Context(), a, num)
		if err != nil {
			p.render(w, r, a, "expediente", "Expediente", nil, err)
			return
		}
		d := map[string]any{"F": f}
		if slices.Contains(f.Acciones, AccionAsignar) {
			d["Responsables"], _ = s.Responsables(r.Context(), a, f.AreaActual)
		}
		if slices.Contains(f.Acciones, AccionPase) {
			m, _ := areasValidas(r.Context(), s.db)
			var l []string
			for _, v := range m {
				if v != f.AreaActual {
					l = append(l, v)
				}
			}
			slices.Sort(l)
			d["Areas"] = l
		}
		p.render(w, r, a, "expediente", "Expediente "+f.Numero, d, errAccion)
	}
	p.get(m, "/panel/expedientes/{numero}", func(w http.ResponseWriter, r *http.Request, a Actor) {
		fichaExpediente(w, r, a, r.PathValue("numero"), nil)
	})
	p.post(m, "/panel/expedientes/{numero}/{accion}", func(w http.ResponseWriter, r *http.Request, a Actor) {
		num, f, ctx := r.PathValue("numero"), r.PostForm, r.Context()
		var err error
		ok := ""
		switch r.PathValue("accion") {
		case "estado":
			_, err = s.CambiarEstadoExpedienteComo(ctx, a, num, f.Get("estado"), f.Get("detalle"))
			ok = "estado"
		case "asignar":
			err = s.AsignarCaso(ctx, a, CasoExpediente, num, cambioDeFormulario(f))
			ok = "asignado"
		case "tomar":
			id := a.ID
			err = s.AsignarCaso(ctx, a, CasoExpediente, num, CambioAsignacion{ResponsableID: &id})
			ok = "asignado"
		case "nota":
			_, err = s.AgregarNota(ctx, a, CasoExpediente, num, f.Get("texto"))
			ok = "nota"
		case "respuesta":
			err = s.ResponderVecino(ctx, a, CasoExpediente, num, f.Get("texto"))
			ok = "respuesta"
		case "pase":
			_, err = s.PaseExpedienteComo(ctx, a, num, f.Get("hacia"), f.Get("detalle"))
			ok = "pase"
		case "recibir":
			_, err = s.RecibirPaseComo(ctx, a, num)
			ok = "recibido"
		default:
			http.NotFound(w, r)
			return
		}
		if err != nil {
			fichaExpediente(w, r, a, num, err)
			return
		}
		n, _ := numeroCaso(CasoExpediente, num)
		volver(w, r, "/panel/expedientes/"+n, ok)
	})

	// ---- Alta en ventanilla ----
	categoriasAlta := func(ctx context.Context, a Actor) []perfil.Categoria {
		l, _ := s.CategoriasReclamo(ctx)
		return slices.DeleteFunc(l, func(c perfil.Categoria) bool { return c.DerivaA != nil || !a.Puede(PermAlta, c.Area) })
	}
	p.get(m, "/panel/nuevo-reclamo", func(w http.ResponseWriter, r *http.Request, a Actor) {
		var err error
		if !a.Puede(PermAlta, "") {
			err = errSinPermiso(PermAlta, "")
		}
		p.render(w, r, a, "nuevo_reclamo", "Cargar reclamo", map[string]any{"Categorias": categoriasAlta(r.Context(), a),
			"Canales": []string{CanalVentanilla, CanalTelefono}}, err)
	})
	p.post(m, "/panel/nuevo-reclamo", func(w http.ResponseWriter, r *http.Request, a Actor) {
		f := r.PostForm
		n := perfil.NuevoReclamo{Categoria: f.Get("categoria"), Descripcion: f.Get("descripcion"), Direccion: f.Get("direccion"),
			Vecino: perfil.Vecino{Nombre: f.Get("nombre"), DNI: f.Get("dni"), Email: f.Get("email"), Telefono: f.Get("telefono"),
				AceptaAvisos: f.Get("acepta_avisos") != ""}}
		rec, err := s.CargarReclamo(r.Context(), a, n, f.Get("canal"))
		if err != nil {
			p.render(w, r, a, "nuevo_reclamo", "Cargar reclamo", map[string]any{"Categorias": categoriasAlta(r.Context(), a),
				"Canales": []string{CanalVentanilla, CanalTelefono}, "Previo": f}, err)
			return
		}
		// La clave de seguimiento se muestra una sola vez, para dársela al
		// vecino (impresa o dictada); no se guarda en claro.
		p.render(w, r, a, "reclamo_cargado", "Reclamo cargado", map[string]any{"R": rec}, nil)
	})

	// ---- Agenda ----
	agenda := func(w http.ResponseWriter, r *http.Request, a Actor, errAccion error) {
		q := r.URL.Query()
		if r.Method == http.MethodPost {
			q = r.PostForm
		}
		servs, err := s.ServiciosVisibles(r.Context(), a)
		servicio, fecha := q.Get("servicio"), siVacio(q.Get("fecha"), s.ahora().Format(formatoDia))
		if servicio == "" && len(servs) > 0 {
			servicio = servs[0].ID
		}
		var turnos []TurnoDelDia
		if err == nil && servicio != "" {
			turnos, err = s.AgendaDelDiaComo(r.Context(), a, servicio, fecha)
		}
		if errAccion != nil {
			err = errAccion
		}
		var area string
		for _, x := range servs {
			if x.ID == servicio {
				area = x.Area
			}
		}
		p.render(w, r, a, "agenda", "Agenda del día", map[string]any{"Servicios": servs, "Servicio": servicio, "Fecha": fecha,
			"Turnos": turnos, "Marcar": a.Puede(PermAgenda, area), "PuedeExportar": a.Puede(PermExportar, area)}, err)
	}
	p.get(m, "/panel/agenda", func(w http.ResponseWriter, r *http.Request, a Actor) { agenda(w, r, a, nil) })
	p.get(m, "/panel/agenda.csv", func(w http.ResponseWriter, r *http.Request, a Actor) {
		q := r.URL.Query()
		err := a.exigir(PermExportar, "")
		var l []TurnoDelDia
		if err == nil {
			l, err = s.AgendaDelDiaComo(r.Context(), a, q.Get("servicio"), q.Get("fecha"))
		}
		if err == nil {
			err = enviarCSV(w, "agenda-"+q.Get("servicio")+"-"+q.Get("fecha")+".csv", func(b *bytes.Buffer) error {
				return CSVAgenda(b, q.Get("servicio"), q.Get("fecha"), l)
			})
		}
		if err != nil {
			agenda(w, r, a, err)
		}
	})
	p.post(m, "/panel/agenda/asistencia", func(w http.ResponseWriter, r *http.Request, a Actor) {
		f := r.PostForm
		if _, err := s.MarcarAsistenciaComo(r.Context(), a, f.Get("codigo"), f.Get("asistencia")); err != nil {
			agenda(w, r, a, err)
			return
		}
		http.Redirect(w, r, "/panel/agenda?ok=asistencia&servicio="+url.QueryEscape(f.Get("servicio"))+"&fecha="+url.QueryEscape(f.Get("fecha")),
			http.StatusSeeOther)
	})

	// ---- Avisos a la comunidad ----
	avisos := func(w http.ResponseWriter, r *http.Request, a Actor, previo url.Values, errAccion error) {
		err := a.exigir(PermAvisos, "")
		var l []perfil.Aviso
		if err == nil {
			l, err = s.ListarAvisos(r.Context(), false)
		}
		if errAccion != nil {
			err = errAccion
		}
		p.render(w, r, a, "avisos", "Avisos", map[string]any{"Avisos": l, "Previo": previo,
			"Tipos": []string{"corte", "recoleccion", "emergencia", "transito", "otro"}}, err)
	}
	p.get(m, "/panel/avisos", func(w http.ResponseWriter, r *http.Request, a Actor) { avisos(w, r, a, nil, nil) })
	p.post(m, "/panel/avisos", func(w http.ResponseWriter, r *http.Request, a Actor) {
		f := r.PostForm
		if err := a.exigir(PermAvisos, ""); err != nil {
			avisos(w, r, a, f, err)
			return
		}
		ctx := conOperacion(r.Context(), &operacion{actor: a, accion: "publicar_aviso", entidad: "aviso", id: f.Get("titulo")})
		_, err := s.GuardarAviso(ctx, perfil.Aviso{Tipo: f.Get("tipo"), Titulo: f.Get("titulo"), Detalle: f.Get("detalle"),
			Zona: f.Get("zona"), Desde: f.Get("desde"), Hasta: f.Get("hasta"), Fuente: p.s.muni.Nombre})
		if err != nil {
			avisos(w, r, a, f, err)
			return
		}
		volver(w, r, "/panel/avisos", "aviso")
	})

	// ---- Tablero ----
	p.get(m, "/panel/tablero", func(w http.ResponseWriter, r *http.Request, a Actor) {
		q := r.URL.Query()
		t, err := s.ArmarTableroGestion(r.Context(), a, q.Get("desde"), q.Get("hasta"))
		d := map[string]any{"T": t, "PuedeExportar": a.Puede(PermExportar, ""), "Desde": q.Get("desde"), "Hasta": q.Get("hasta")}
		if a.Puede(PermModulos, AreaRentas) && a.Puede(PermExportar, AreaRentas) {
			d["Tasas"], _ = s.tasasGestion(r.Context())
		}
		p.render(w, r, a, "tablero", "Tablero", d, err)
	})
	p.get(m, "/panel/tablero.csv", func(w http.ResponseWriter, r *http.Request, a Actor) {
		q := r.URL.Query()
		err := a.exigir(PermExportar, "")
		var t TableroGestion
		if err == nil {
			t, err = s.ArmarTableroGestion(r.Context(), a, q.Get("desde"), q.Get("hasta"))
		}
		if err == nil {
			err = enviarCSV(w, "tablero-"+t.Desde+"-"+t.Hasta+".csv", func(b *bytes.Buffer) error { return CSVTablero(b, t) })
		}
		if err != nil {
			p.render(w, r, a, "tablero", "Tablero", map[string]any{"T": t}, err)
		}
	})
	p.get(m, "/panel/morosos.csv", func(w http.ResponseWriter, r *http.Request, a Actor) {
		tasa := r.URL.Query().Get("tasa")
		err := a.exigir(PermModulos, AreaRentas)
		if err == nil {
			err = a.exigir(PermExportar, AreaRentas)
		}
		var l []Moroso
		if err == nil {
			l, err = s.Morosos(r.Context(), tasa)
		}
		if err == nil {
			err = enviarCSV(w, "morosos-"+tasa+".csv", func(b *bytes.Buffer) error { return EscribirMorososCSV(b, l) })
		}
		if err != nil {
			p.render(w, r, a, "tablero", "Tablero", map[string]any{"T": TableroGestion{}}, err)
		}
	})

	// ---- Cuadrilla ----
	p.get(m, "/panel/cuadrilla", func(w http.ResponseWriter, r *http.Request, a Actor) { p.cuadrilla(w, r, a, nil) })

	// ---- Usuarios y tokens (administrador) ----
	usuarios := func(w http.ResponseWriter, r *http.Request, a Actor, extra map[string]any, errAccion error) {
		us, err := s.ListarUsuarios(r.Context(), a)
		var toks []TokenServicio
		if err == nil {
			toks, err = s.ListarTokensServicio(r.Context(), a)
		}
		if errAccion != nil {
			err = errAccion
		}
		ar, _ := areasValidas(r.Context(), s.db)
		areas := []string{TodasLasAreas}
		for _, v := range ar {
			areas = append(areas, v)
		}
		slices.Sort(areas[1:])
		cuads, _ := s.Cuadrillas(r.Context(), "")
		d := map[string]any{"Usuarios": us, "Tokens": toks, "Areas": areas, "Cuadrillas": cuads}
		for k, v := range extra {
			d[k] = v
		}
		p.render(w, r, a, "usuarios", "Usuarios", d, err)
	}
	p.get(m, "/panel/usuarios", func(w http.ResponseWriter, r *http.Request, a Actor) { usuarios(w, r, a, nil, nil) })
	p.post(m, "/panel/usuarios", func(w http.ResponseWriter, r *http.Request, a Actor) {
		f := r.PostForm
		_, err := s.CrearUsuario(r.Context(), a, NuevoUsuario{Email: f.Get("email"), Nombre: f.Get("nombre"), Clave: f.Get("clave"),
			Roles: rolesDeFormulario(f), Cuadrilla: f.Get("cuadrilla"), DebeCambiarClave: true})
		if err != nil {
			usuarios(w, r, a, map[string]any{"Previo": f}, err)
			return
		}
		volver(w, r, "/panel/usuarios", "temporal")
	})
	p.post(m, "/panel/usuarios/{id}", func(w http.ResponseWriter, r *http.Request, a Actor) {
		f := r.PostForm
		id, err := idDe(r.PathValue("id"), "id")
		if err == nil {
			_, err = s.ModificarUsuario(r.Context(), a, id, NuevoUsuario{Nombre: f.Get("nombre"), Roles: rolesDeFormulario(f),
				Cuadrilla: f.Get("cuadrilla")}, f.Get("activo") != "")
		}
		if err != nil {
			usuarios(w, r, a, nil, err)
			return
		}
		volver(w, r, "/panel/usuarios", "usuario")
	})
	p.post(m, "/panel/usuarios/{id}/clave", func(w http.ResponseWriter, r *http.Request, a Actor) {
		id, err := idDe(r.PathValue("id"), "id")
		if err == nil {
			err = s.RestablecerClave(r.Context(), a, id, r.PostForm.Get("clave"))
		}
		if err != nil {
			usuarios(w, r, a, nil, err)
			return
		}
		volver(w, r, "/panel/usuarios", "temporal")
	})
	p.post(m, "/panel/tokens", func(w http.ResponseWriter, r *http.Request, a Actor) {
		f := r.PostForm
		var perms []Permiso
		for _, x := range f["permisos"] {
			perms = append(perms, Permiso(x))
		}
		t, err := s.CrearTokenServicio(r.Context(), a, f.Get("nombre"), perms, f["areas"], entero(f.Get("dias")))
		if err != nil {
			usuarios(w, r, a, nil, err)
			return
		}
		p.render(w, r, a, "token", "Token creado", map[string]any{"Token": t.Token, "Nombre": t.Nombre, "Tipo": "servicio",
			"Volver": "/panel/usuarios"}, nil)
	})
	p.post(m, "/panel/tokens/{id}/revocar", func(w http.ResponseWriter, r *http.Request, a Actor) {
		id, err := idDe(r.PathValue("id"), "id")
		if err == nil {
			err = s.RevocarTokenServicio(r.Context(), a, id)
		}
		if err != nil {
			usuarios(w, r, a, nil, err)
			return
		}
		volver(w, r, "/panel/usuarios", "revocado")
	})

	// ---- Auditoría (administrador) ----
	p.get(m, "/panel/auditoria", func(w http.ResponseWriter, r *http.Request, a Actor) {
		q := r.URL.Query()
		f := FiltroAuditoria{Entidad: q.Get("entidad"), EntidadID: q.Get("entidad_id"), Actor: q.Get("actor"), Accion: q.Get("accion"),
			Desde: q.Get("desde"), Hasta: q.Get("hasta"), Pagina: entero(q.Get("pagina")), PorPagina: 50}
		pag, err := s.ListarAuditoria(r.Context(), a, f)
		d := map[string]any{"P": pag, "F": f}
		if err == nil && q.Get("verificar") != "" {
			v, e := s.VerificarAuditoria(r.Context(), a)
			d["V"], err = v, e
		}
		q.Del("pagina")
		q.Del("verificar")
		d["Consulta"] = q.Encode()
		p.render(w, r, a, "auditoria", "Auditoría", d, err)
	})

	// ---- Cuenta propia ----
	m.HandleFunc("GET /panel/clave", func(w http.ResponseWriter, r *http.Request) {
		if a, ok := p.acc.sesionPanel(w, r, true); ok {
			p.render(w, r, a, "clave", "Mi cuenta", nil, nil)
		}
	})
	m.Handle("POST /panel/clave", p.acc.cruzado.Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a, ok := p.acc.postPanel(w, r, true)
		if !ok {
			return
		}
		f := r.PostForm
		var err error
		if f.Get("nueva") != f.Get("repetir") {
			err = dominio.ErrInvalido("claves_distintas", "repetir", "las dos contraseñas nuevas no coinciden", "Escribilas de nuevo.")
		} else {
			err = s.CambiarClave(r.Context(), a, f.Get("actual"), f.Get("nueva"))
		}
		if err != nil {
			p.render(w, r, a, "clave", "Mi cuenta", nil, err)
			return
		}
		volver(w, r, "/panel/clave", "clave")
	})))

	// ---- Asistente de IA ----
	asistente := func(w http.ResponseWriter, r *http.Request, a Actor, err error) {
		l, e := s.AccesosAsistente(r.Context(), a)
		if err == nil {
			err = e
		}
		p.render(w, r, a, "asistente", "Asistente de IA", map[string]any{"Accesos": l, "URL": urlMCPGestion(r, p.acc.proxy)}, err)
	}
	p.get(m, "/panel/asistente", func(w http.ResponseWriter, r *http.Request, a Actor) { asistente(w, r, a, nil) })
	p.post(m, "/panel/asistente", func(w http.ResponseWriter, r *http.Request, a Actor) {
		acc, err := s.CrearAccesoAsistente(r.Context(), a, r.PostForm.Get("nombre"), entero(r.PostForm.Get("dias")))
		if err != nil {
			asistente(w, r, a, err)
			return
		}
		p.render(w, r, a, "token", "Asistente conectado", map[string]any{"Token": acc.Token, "Nombre": acc.Nombre, "Tipo": "asistente",
			"URL": urlMCPGestion(r, p.acc.proxy), "Vence": acc.Vence, "Volver": "/panel/asistente"}, nil)
	})
	p.post(m, "/panel/asistente/{id}/revocar", func(w http.ResponseWriter, r *http.Request, a Actor) {
		if err := s.RevocarAccesoAsistente(r.Context(), a, r.PathValue("id")); err != nil {
			asistente(w, r, a, err)
			return
		}
		volver(w, r, "/panel/asistente", "revocado")
	})
}

func (p *panel) cuadrilla(w http.ResponseWriter, r *http.Request, a Actor, errAccion error) {
	l, err := p.s.MisOrdenes(r.Context(), a, "")
	if errAccion != nil {
		err = errAccion
	}
	p.render(w, r, a, "cuadrilla", "Mis órdenes", map[string]any{"Ordenes": l, "Hoy": p.s.ahora().Format(formatoDia)}, err)
}

// urlMCPGestion arma la dirección del MCP de gestión para mostrarla.
func urlMCPGestion(r *http.Request, proxy bool) string {
	esquema := "http"
	if r.TLS != nil || (proxy && r.Header.Get("X-Forwarded-Proto") == "https") {
		esquema = "https"
	}
	return esquema + "://" + r.Host + "/mcp/gestion"
}

// cambioDeFormulario lee responsable y prioridad de un formulario.
func cambioDeFormulario(f url.Values) CambioAsignacion {
	var c CambioAsignacion
	if v, ok := f["responsable"]; ok && len(v) > 0 {
		id, _ := strconv.ParseInt(v[0], 10, 64)
		c.ResponsableID = &id
	}
	c.Prioridad = f.Get("prioridad")
	return c
}

// rolesDeFormulario lee las filas area_N / rol_N del formulario de usuario.
func rolesDeFormulario(f url.Values) []RolArea {
	var out []RolArea
	for i := range 8 {
		area, rol := f.Get(fmt.Sprintf("area_%d", i)), f.Get(fmt.Sprintf("rol_%d", i))
		if area != "" && rol != "" {
			out = append(out, RolArea{Area: area, Rol: rol})
		}
	}
	return out
}

// tasasGestion lista las tasas (para exportar morosos).
func (s *Store) tasasGestion(ctx context.Context) ([]opcionLista, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, nombre FROM tasas ORDER BY nombre`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []opcionLista{}
	for rows.Next() {
		var c opcionLista
		if err := rows.Scan(&c.ID, &c.Nombre); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// opcionLista es un id y su nombre para un desplegable.
type opcionLista struct{ ID, Nombre string }

// celdaSVG es un cuadrado del mapa de calor ya ubicado en el dibujo.
type celdaSVG struct {
	X, Y, Lado int
	Opacidad   string
	Cantidad   int
	Lat, Lon   float64
}

// mapaSVG es el mapa de calor como dibujo SVG simple (sin mapa de fondo ni
// servicios externos): norte arriba, cada cuadrado de unos 500 m.
type mapaSVG struct {
	Ancho, Alto int
	Celdas      []celdaSVG
}

func mapaDeCalor(l []CeldaCalor) mapaSVG {
	if len(l) == 0 {
		return mapaSVG{}
	}
	const lado = 18
	minLat, maxLat, minLon, maxLon, maxN := l[0].Lat, l[0].Lat, l[0].Lon, l[0].Lon, 0
	for _, c := range l {
		minLat, maxLat = min(minLat, c.Lat), max(maxLat, c.Lat)
		minLon, maxLon = min(minLon, c.Lon), max(maxLon, c.Lon)
		maxN = max(maxN, c.Cantidad)
	}
	pos := func(v, base float64) int { return int((v-base)/tamCelda + 0.5) }
	m := mapaSVG{Ancho: (pos(maxLon, minLon) + 1) * lado, Alto: (pos(maxLat, minLat) + 1) * lado}
	for _, c := range l {
		op := 0.2 + 0.8*float64(c.Cantidad)/float64(maxN)
		m.Celdas = append(m.Celdas, celdaSVG{X: pos(c.Lon, minLon) * lado, Y: (pos(maxLat, minLat) - pos(c.Lat, minLat)) * lado, Lado: lado,
			Opacidad: strconv.FormatFloat(op, 'f', 2, 64), Cantidad: c.Cantidad, Lat: c.Lat, Lon: c.Lon})
	}
	return m
}
