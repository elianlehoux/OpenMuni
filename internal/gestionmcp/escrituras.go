package gestionmcp

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"openmuni/internal/dominio"
	"openmuni/internal/perfil"
	"openmuni/internal/plataforma"
)

// MaxMasivo es el tope de casos de una acción masiva.
const MaxMasivo = 50

// ---- Entradas ----

type inAsignar struct {
	Numero        string `json:"numero" jsonschema:"número del caso"`
	ResponsableID *int64 `json:"responsable_id,omitempty" jsonschema:"id de responsables_de_area; 0 lo deja sin responsable; omitido no cambia"`
	Prioridad     string `json:"prioridad,omitempty" jsonschema:"baja, normal, alta o urgente; vacío no cambia"`
	Confirmacion
}

type inAsignarVarios struct {
	Numeros       []string `json:"numeros" jsonschema:"números de los casos (hasta 50), sacados de mi_bandeja o buscar_casos"`
	ResponsableID *int64   `json:"responsable_id,omitempty" jsonschema:"id de responsables_de_area; 0 los deja sin responsable; omitido no cambia"`
	Prioridad     string   `json:"prioridad,omitempty" jsonschema:"baja, normal, alta o urgente; vacío no cambia"`
	Confirmacion
}

type inEstado struct {
	Numero  string `json:"numero" jsonschema:"número del caso"`
	Estado  string `json:"estado" jsonschema:"uno de los estados en transiciones de ver_caso"`
	Detalle string `json:"detalle,omitempty" jsonschema:"lo que lee el vecino; obligatorio para rechazar u observar"`
	Confirmacion
}

type inTexto struct {
	Numero string `json:"numero" jsonschema:"número del caso"`
	Texto  string `json:"texto" jsonschema:"hasta 1000 caracteres"`
	Confirmacion
}

type inOrden struct {
	Reclamo      string `json:"reclamo" jsonschema:"número del reclamo"`
	CuadrillaID  string `json:"cuadrilla_id" jsonschema:"id de cuadrillas_de_area"`
	Indicaciones string `json:"indicaciones,omitempty" jsonschema:"qué hacer y qué llevar, para la cuadrilla"`
	Confirmacion
}

type inCerrarOrden struct {
	Reclamo   string `json:"reclamo" jsonschema:"número del reclamo de la orden"`
	OrdenID   int64  `json:"orden_id" jsonschema:"id de la orden (ver_caso u ordenes_de_cuadrilla)"`
	Resultado string `json:"resultado,omitempty" jsonschema:"realizada (por defecto) o no_realizada"`
	Notas     string `json:"notas,omitempty" jsonschema:"qué se hizo o por qué no se pudo; obligatorio si no_realizada; no lo ve el vecino"`
	Foto      string `json:"foto,omitempty" jsonschema:"enlace https a una foto del trabajo, si hay"`
	Confirmacion
}

type inAsistencia struct {
	Codigo     string `json:"codigo" jsonschema:"código del turno (de agenda_del_dia)"`
	Asistencia string `json:"asistencia" jsonschema:"presente, ausente o atendido"`
	Confirmacion
}

type inPase struct {
	Numero string `json:"numero" jsonschema:"número del expediente"`
	Area   string `json:"area" jsonschema:"área de destino"`
	Motivo string `json:"motivo" jsonschema:"para qué se pasa; lo lee el área que lo recibe"`
	Confirmacion
}

type inRecibir struct {
	Numero string `json:"numero" jsonschema:"número del expediente"`
	Confirmacion
}

type inBloqueo struct {
	ServicioID  string `json:"servicio_id" jsonschema:"id del servicio (agenda_del_dia sin servicio lista los servicios)"`
	Desde       string `json:"desde" jsonschema:"AAAA-MM-DDTHH:MM, hora local"`
	Hasta       string `json:"hasta" jsonschema:"AAAA-MM-DDTHH:MM, hora local; después de desde"`
	Motivo      string `json:"motivo" jsonschema:"lo leen los vecinos en el aviso"`
	Reprogramar bool   `json:"reprogramar,omitempty" jsonschema:"true: los turnos tomados pasan al primer horario libre; false: se cancelan"`
	Confirmacion
}

type inCarga struct {
	Canal        string   `json:"canal" jsonschema:"ventanilla o telefono"`
	Categoria    string   `json:"categoria" jsonschema:"id de la categoría de reclamo"`
	Descripcion  string   `json:"descripcion" jsonschema:"qué pasa, en palabras del vecino"`
	Direccion    string   `json:"direccion" jsonschema:"calle y altura o una referencia clara"`
	Lat          *float64 `json:"lat,omitempty"`
	Lon          *float64 `json:"lon,omitempty"`
	Nombre       string   `json:"nombre,omitempty" jsonschema:"nombre del vecino, si lo quiere dar"`
	DNI          string   `json:"dni,omitempty" jsonschema:"DNI, si lo quiere dar"`
	Email        string   `json:"email,omitempty" jsonschema:"solo si quiere avisos por email"`
	Telefono     string   `json:"telefono,omitempty" jsonschema:"solo si quiere que lo llamen o avisos"`
	AceptaAvisos bool     `json:"acepta_avisos,omitempty" jsonschema:"true solo si el vecino dijo que quiere avisos"`
	Confirmacion
}

// ---- Ayudas ----

func exigirAccion(c Caso, accion string, p plataforma.Permiso) error {
	if slices.Contains(c.Acciones, accion) {
		return nil
	}
	return plataforma.ErrSinPermiso(p, c.Area)
}

func nombreCaso(c Caso) string {
	return fmt.Sprintf("el %s %s (%s, %s)", c.Tipo, c.Numero, c.Titulo, c.Area)
}

func avisoVecino(c Caso) string {
	if c.Vecino.AceptaAvisos && c.Vecino.TieneEmail {
		return " Al vecino le llega un aviso por email."
	}
	return " El vecino lo ve al consultar el seguimiento (no pidió avisos)."
}

func comillas(t string) string { return "«" + t + "»" }

// revisarTexto advierte si un texto que va a leer el vecino tiene algo que
// parece un dato personal.
func revisarTexto(t string) []string {
	if plataforma.EnmascararTexto(t) != t {
		return []string{"El texto tiene un email o un número largo (DNI, teléfono): revisá que no sea de otra persona antes de confirmar."}
	}
	return nil
}

func (g *servidor) responsable(ctx context.Context, a plataforma.Actor, area string, id *int64) (string, error) {
	if id == nil {
		return "", nil
	}
	if *id == 0 {
		return "nadie (sin responsable)", nil
	}
	l, err := g.s.Responsables(ctx, a, area)
	if err != nil {
		return "", err
	}
	for _, u := range l {
		if u.ID == *id {
			return u.Nombre, nil
		}
	}
	return "", dominio.ErrInvalido("responsable_invalido", "responsable_id", "esa persona no atiende casos de "+area,
		"Elegí un id de responsables_de_area.")
}

func cambioAsignacion(quien, prioridad string) string {
	var p []string
	if quien != "" {
		p = append(p, "responsable: "+quien)
	}
	if prioridad != "" {
		p = append(p, "prioridad: "+prioridad)
	}
	return strings.Join(p, "; ")
}

func validarAsignacion(id *int64, prioridad *string) error {
	*prioridad = strings.ToLower(strings.TrimSpace(*prioridad))
	if id == nil && *prioridad == "" {
		return dominio.ErrInvalido("dato_faltante", "responsable_id", "no hay nada para cambiar", "Indicá responsable_id, prioridad o ambos.")
	}
	if *prioridad != "" && !slices.Contains(plataforma.Prioridades, *prioridad) {
		return dominio.ErrInvalido("prioridad_invalida", "prioridad", "la prioridad no existe", "Usá baja, normal, alta o urgente.")
	}
	return nil
}

// permisoAsignar: asignar a cualquiera (jefe) o tomarlo uno mismo.
func permisoAsignar(a plataforma.Actor, c Caso, id *int64, prioridad string) error {
	if slices.Contains(c.Acciones, plataforma.AccionAsignar) {
		return nil
	}
	if slices.Contains(c.Acciones, plataforma.AccionTomar) && id != nil && *id == a.ID && prioridad == "" {
		return nil
	}
	return plataforma.ErrSinPermiso(plataforma.PermAsignar, c.Area)
}

// ---- Herramientas ----

func (g *servidor) escrituras(srv *mcp.Server) {
	escribir(g, srv, perfil.HGAsignar, g.prepararAsignar, func(ctx context.Context, a plataforma.Actor, in inAsignar) (any, error) {
		tipo := plataforma.TipoDeNumero(in.Numero)
		if err := g.s.AsignarCaso(ctx, a, tipo, in.Numero, plataforma.CambioAsignacion{ResponsableID: in.ResponsableID, Prioridad: in.Prioridad}); err != nil {
			return nil, err
		}
		return g.verCaso(context.WithoutCancel(ctx), a, in.Numero)
	})

	escribir(g, srv, perfil.HGAsignarVarios, g.prepararAsignarVarios, func(ctx context.Context, a plataforma.Actor, in inAsignarVarios) (any, error) {
		type resultado struct {
			Numero string `json:"numero"`
			Hecho  bool   `json:"hecho"`
			Error  string `json:"error,omitempty"`
		}
		out := []resultado{}
		hechos := 0
		for _, n := range in.Numeros {
			err := g.s.AsignarCaso(ctx, a, plataforma.TipoDeNumero(n), n, plataforma.CambioAsignacion{ResponsableID: in.ResponsableID, Prioridad: in.Prioridad})
			r := resultado{Numero: n, Hecho: err == nil}
			if err != nil {
				e := dominio.Como(err)
				if e == nil {
					g.log.Error("asignación masiva", "numero", n, "err", err)
					r.Error = "no se pudo asignar"
				} else {
					r.Error = e.Mensaje
				}
			} else {
				hechos++
			}
			out = append(out, r)
		}
		return map[string]any{"hechos": hechos, "total": len(in.Numeros), "resultados": out}, nil
	})

	escribir(g, srv, perfil.HGCambiarEstado, g.prepararEstado, func(ctx context.Context, a plataforma.Actor, in inEstado) (any, error) {
		if plataforma.TipoDeNumero(in.Numero) == plataforma.CasoReclamo {
			f, err := g.s.CambiarEstadoReclamoComo(ctx, a, in.Numero, in.Estado, in.Detalle)
			if err != nil {
				return nil, err
			}
			return casoReclamo(f), nil
		}
		f, err := g.s.CambiarEstadoExpedienteComo(ctx, a, in.Numero, in.Estado, in.Detalle)
		if err != nil {
			return nil, err
		}
		return casoExpediente(f), nil
	})

	escribir(g, srv, perfil.HGNotaInterna, func(ctx context.Context, a plataforma.Actor, in *inTexto) (previa, error) {
		c, err := g.verCaso(ctx, a, in.Numero)
		if err != nil {
			return previa{}, err
		}
		if !c.SoloCuadrilla {
			if err := exigirAccion(c, plataforma.AccionNota, plataforma.PermGestionar); err != nil {
				return previa{}, err
			}
		}
		if in.Texto, err = dominio.Parrafo("texto", in.Texto, true, dominio.MaxDetalle); err != nil {
			return previa{}, err
		}
		return previa{resumen: "Agregar en " + nombreCaso(c) + " una nota interna (la ve solo el personal y no se puede borrar): " + comillas(in.Texto)}, nil
	}, func(ctx context.Context, a plataforma.Actor, in inTexto) (any, error) {
		return g.s.AgregarNota(ctx, a, plataforma.TipoDeNumero(in.Numero), in.Numero, in.Texto)
	})

	escribir(g, srv, perfil.HGResponderVecino, func(ctx context.Context, a plataforma.Actor, in *inTexto) (previa, error) {
		c, err := g.verCaso(ctx, a, in.Numero)
		if err != nil {
			return previa{}, err
		}
		if err := exigirAccion(c, plataforma.AccionResponder, plataforma.PermGestionar); err != nil {
			return previa{}, err
		}
		if in.Texto, err = dominio.Parrafo("texto", in.Texto, true, dominio.MaxDetalle); err != nil {
			return previa{}, err
		}
		return previa{resumen: "Responder al vecino en " + nombreCaso(c) + ": " + comillas(in.Texto) + "." + avisoVecino(c),
			advertencias: revisarTexto(in.Texto)}, nil
	}, func(ctx context.Context, a plataforma.Actor, in inTexto) (any, error) {
		if err := g.s.ResponderVecino(ctx, a, plataforma.TipoDeNumero(in.Numero), in.Numero, in.Texto); err != nil {
			return nil, err
		}
		return g.verCaso(context.WithoutCancel(ctx), a, in.Numero)
	})

	escribir(g, srv, perfil.HGCrearOrden, g.prepararOrden, func(ctx context.Context, a plataforma.Actor, in inOrden) (any, error) {
		return g.s.CrearOrdenComo(ctx, a, in.Reclamo, in.CuadrillaID, in.Indicaciones)
	})

	escribir(g, srv, perfil.HGCerrarOrden, g.prepararCerrarOrden, func(ctx context.Context, a plataforma.Actor, in inCerrarOrden) (any, error) {
		return g.s.CerrarOrdenComo(ctx, a, in.OrdenID, in.Resultado, in.Notas, in.Foto)
	})

	escribir(g, srv, perfil.HGMarcarAsistencia, g.prepararAsistencia, func(ctx context.Context, a plataforma.Actor, in inAsistencia) (any, error) {
		t, err := g.s.MarcarAsistenciaComo(ctx, a, in.Codigo, in.Asistencia)
		if err != nil {
			return nil, err
		}
		return map[string]any{"codigo": t.Codigo, "estado": t.Estado, "asistencia": in.Asistencia}, nil
	})

	escribir(g, srv, perfil.HGPasarExpediente, g.prepararPase, func(ctx context.Context, a plataforma.Actor, in inPase) (any, error) {
		f, err := g.s.PaseExpedienteComo(ctx, a, in.Numero, in.Area, in.Motivo)
		if err != nil {
			return nil, err
		}
		return casoExpediente(f), nil
	})

	escribir(g, srv, perfil.HGRecibirPase, func(ctx context.Context, a plataforma.Actor, in *inRecibir) (previa, error) {
		c, err := g.verCaso(ctx, a, in.Numero)
		if err != nil {
			return previa{}, err
		}
		if c.Tipo != plataforma.CasoExpediente || c.PasePendiente == "" {
			return previa{}, dominio.ErrConflicto("sin_pase", "ese caso no tiene un pase pendiente", "Revisá el número con mi_bandeja.")
		}
		if err := exigirAccion(c, plataforma.AccionRecibirPase, plataforma.PermGestionar); err != nil {
			return previa{}, err
		}
		return previa{resumen: "Recibir en " + c.PasePendiente + " " + nombreCaso(c) + ". Desde ahí lo atiende " + c.PasePendiente + "."}, nil
	}, func(ctx context.Context, a plataforma.Actor, in inRecibir) (any, error) {
		f, err := g.s.RecibirPaseComo(ctx, a, in.Numero)
		if err != nil {
			return nil, err
		}
		return casoExpediente(f), nil
	})

	escribir(g, srv, perfil.HGBloquearAgenda, g.prepararBloqueo, func(ctx context.Context, a plataforma.Actor, in inBloqueo) (any, error) {
		r, err := g.s.BloquearFranjaComo(ctx, a, in.ServicioID, in.Desde, in.Hasta, in.Motivo, in.Reprogramar)
		if err != nil {
			return nil, err
		}
		return map[string]any{"bloqueo_id": r.ID, "reprogramados": len(r.Reprogramados), "cancelados": len(r.Cancelados), "detalle": r}, nil
	})

	escribir(g, srv, perfil.HGCargarReclamo, g.prepararCarga, func(ctx context.Context, a plataforma.Actor, in inCarga) (any, error) {
		r, err := g.s.CargarReclamo(ctx, a, in.nuevo(), in.Canal)
		if err != nil {
			return nil, err
		}
		return map[string]any{"numero": r.Numero, "clave_seguimiento": r.ClaveSeguimiento, "estado": r.Estado, "area": r.Area,
			"fecha_estimada": r.FechaEstimada,
			"que_hacer":      "Dale al vecino el número y la clave de seguimiento (se muestra una sola vez; no la guardes en otro lado)."}, nil
	})
}

func (g *servidor) prepararAsignar(ctx context.Context, a plataforma.Actor, in *inAsignar) (previa, error) {
	in.Numero = strings.TrimSpace(in.Numero)
	if err := validarAsignacion(in.ResponsableID, &in.Prioridad); err != nil {
		return previa{}, err
	}
	c, err := g.verCaso(ctx, a, in.Numero)
	if err != nil {
		return previa{}, err
	}
	if err := permisoAsignar(a, c, in.ResponsableID, in.Prioridad); err != nil {
		return previa{}, err
	}
	quien, err := g.responsable(ctx, a, c.Area, in.ResponsableID)
	if err != nil {
		return previa{}, err
	}
	p := previa{resumen: "Cambiar en " + nombreCaso(c) + " " + cambioAsignacion(quien, in.Prioridad) + "."}
	if in.ResponsableID != nil && c.ResponsableID != 0 && c.ResponsableID != *in.ResponsableID {
		p.advertencias = append(p.advertencias, "Hoy lo tiene "+c.Responsable+"; deja de ser responsable.")
	}
	return p, nil
}

func (g *servidor) prepararAsignarVarios(ctx context.Context, a plataforma.Actor, in *inAsignarVarios) (previa, error) {
	if err := validarAsignacion(in.ResponsableID, &in.Prioridad); err != nil {
		return previa{}, err
	}
	var nums []string
	for _, n := range in.Numeros {
		if n = strings.ToUpper(strings.TrimSpace(n)); n != "" && !slices.Contains(nums, n) {
			nums = append(nums, n)
		}
	}
	in.Numeros = nums
	if len(nums) == 0 || len(nums) > MaxMasivo {
		return previa{}, dominio.ErrInvalido("cantidad_invalida", "numeros", fmt.Sprintf("hacen falta entre 1 y %d casos", MaxMasivo),
			"Partí la lista en tandas.")
	}
	var quien string
	areas := map[string]bool{}
	for _, n := range nums {
		c, err := g.verCaso(ctx, a, n)
		if err != nil {
			return previa{}, fmt.Errorf("%s: %w", n, err)
		}
		if !a.Puede(plataforma.PermMasivo, c.Area) || !slices.Contains(c.Acciones, plataforma.AccionAsignar) {
			return previa{}, plataforma.ErrSinPermiso(plataforma.PermMasivo, c.Area)
		}
		if !areas[c.Area] {
			areas[c.Area] = true
			if quien, err = g.responsable(ctx, a, c.Area, in.ResponsableID); err != nil {
				return previa{}, err
			}
		}
	}
	return previa{resumen: fmt.Sprintf("Cambiar en %d casos (%s) %s.", len(nums), strings.Join(nums, ", "), cambioAsignacion(quien, in.Prioridad))}, nil
}

func (g *servidor) prepararEstado(ctx context.Context, a plataforma.Actor, in *inEstado) (previa, error) {
	in.Estado = strings.ToLower(strings.TrimSpace(in.Estado))
	c, err := g.verCaso(ctx, a, in.Numero)
	if err != nil {
		return previa{}, err
	}
	if !slices.Contains(c.Transiciones, in.Estado) {
		que := "Este caso ya no cambia de estado."
		if len(c.Transiciones) > 0 {
			que = "Desde " + c.Estado + " se puede pasar a: " + strings.Join(c.Transiciones, ", ") + "."
		}
		return previa{}, dominio.ErrConflicto("transicion_invalida", fmt.Sprintf("no se puede pasar %s de %s a %s", c.Numero, c.Estado, siVacio(in.Estado, "(vacío)")), que)
	}
	obligatorio := false
	switch {
	case c.Tipo == plataforma.CasoReclamo && in.Estado == plataforma.ReclamoRechazado:
		err, obligatorio = exigirAccion(c, plataforma.AccionRechazar, plataforma.PermRechazar), true
	case c.Tipo == plataforma.CasoExpediente && slices.Contains([]string{plataforma.ExpAprobado, plataforma.ExpRechazado, plataforma.ExpFinalizado}, in.Estado):
		err, obligatorio = exigirAccion(c, plataforma.AccionAprobar, plataforma.PermAprobar), in.Estado == plataforma.ExpRechazado
	default:
		err, obligatorio = exigirAccion(c, plataforma.AccionEstado, plataforma.PermGestionar), in.Estado == plataforma.ExpObservado
	}
	if err != nil {
		return previa{}, err
	}
	if in.Detalle, err = dominio.Parrafo("detalle", in.Detalle, obligatorio, dominio.MaxDetalle); err != nil {
		return previa{}, err
	}
	p := previa{resumen: fmt.Sprintf("Pasar %s de %s a %s.", nombreCaso(c), c.Estado, in.Estado), advertencias: revisarTexto(in.Detalle)}
	if in.Detalle != "" {
		p.resumen += " El vecino va a leer: " + comillas(in.Detalle) + "."
	}
	p.resumen += avisoVecino(c)
	abiertas := 0
	for _, o := range c.Ordenes {
		if o.Estado == plataforma.OrdenAbierta {
			abiertas++
		}
	}
	if abiertas > 0 && (in.Estado == plataforma.ReclamoResuelto || in.Estado == plataforma.ReclamoRechazado) {
		p.advertencias = append(p.advertencias, fmt.Sprintf("Tiene %d orden(es) de trabajo abierta(s).", abiertas))
	}
	return p, nil
}

func (g *servidor) prepararOrden(ctx context.Context, a plataforma.Actor, in *inOrden) (previa, error) {
	in.CuadrillaID = strings.TrimSpace(in.CuadrillaID)
	c, err := g.verCaso(ctx, a, in.Reclamo)
	if err != nil {
		return previa{}, err
	}
	if c.Tipo != plataforma.CasoReclamo {
		return previa{}, dominio.ErrInvalido("numero_invalido", "reclamo", "las órdenes de trabajo son para reclamos", "")
	}
	if err := exigirAccion(c, plataforma.AccionOrden, plataforma.PermGestionar); err != nil {
		return previa{}, err
	}
	cuadrillas, err := g.s.Cuadrillas(ctx, c.Area)
	if err != nil {
		return previa{}, err
	}
	i := slices.IndexFunc(cuadrillas, func(x plataforma.Cuadrilla) bool { return x.ID == in.CuadrillaID })
	if i < 0 {
		return previa{}, dominio.ErrInvalido("cuadrilla_invalida", "cuadrilla_id", "esa cuadrilla no trabaja para "+c.Area, "Elegí un id de cuadrillas_de_area.")
	}
	if in.Indicaciones, err = dominio.Parrafo("indicaciones", in.Indicaciones, false, dominio.MaxDetalle); err != nil {
		return previa{}, err
	}
	p := previa{resumen: "Mandar a " + cuadrillas[i].Nombre + " a " + nombreCaso(c) + " en " + c.Direccion + "."}
	if in.Indicaciones != "" {
		p.resumen += " Indicaciones: " + comillas(in.Indicaciones) + "."
	}
	for _, o := range c.Ordenes {
		if o.Estado == plataforma.OrdenAbierta {
			p.advertencias = append(p.advertencias, "Ya hay una orden abierta para "+o.Cuadrilla+".")
		}
	}
	return p, nil
}

func (g *servidor) prepararCerrarOrden(ctx context.Context, a plataforma.Actor, in *inCerrarOrden) (previa, error) {
	in.Resultado = strings.ToLower(strings.TrimSpace(siVacio(in.Resultado, plataforma.ResultadoRealizada)))
	in.Foto = strings.TrimSpace(in.Foto)
	c, err := g.verCaso(ctx, a, in.Reclamo)
	if err != nil {
		return previa{}, err
	}
	i := slices.IndexFunc(c.Ordenes, func(o plataforma.OrdenTrabajo) bool { return o.ID == in.OrdenID })
	if c.Tipo != plataforma.CasoReclamo || i < 0 {
		return previa{}, dominio.ErrFaltante("orden_inexistente", "ese reclamo no tiene esa orden de trabajo", "Revisá el id con ver_caso u ordenes_de_cuadrilla.")
	}
	o := c.Ordenes[i]
	if o.Estado != plataforma.OrdenAbierta {
		return previa{}, dominio.ErrConflicto("orden_cerrada", "esa orden ya está cerrada", "")
	}
	if err := exigirAccion(c, plataforma.AccionCerrarOrden, plataforma.PermCerrarOrden); err != nil {
		return previa{}, err
	}
	if c.SoloCuadrilla && o.CuadrillaID != a.Cuadrilla {
		return previa{}, plataforma.ErrSinPermiso(plataforma.PermCerrarOrden, c.Area)
	}
	if in.Resultado != plataforma.ResultadoRealizada && in.Resultado != plataforma.ResultadoNoRealizada {
		return previa{}, dominio.ErrInvalido("resultado_invalido", "resultado", "el resultado no existe", "Usá realizada o no_realizada.")
	}
	if in.Notas, err = dominio.Parrafo("notas", in.Notas, in.Resultado == plataforma.ResultadoNoRealizada, dominio.MaxDetalle); err != nil {
		return previa{}, err
	}
	if in.Foto != "" && !strings.HasPrefix(in.Foto, "https://") {
		return previa{}, dominio.ErrInvalido("foto_invalida", "foto", "la foto tiene que ser un enlace https", "")
	}
	return previa{resumen: fmt.Sprintf("Cerrar la orden %d de %s en %s como %s.", o.ID, o.Cuadrilla, nombreCaso(c), in.Resultado)}, nil
}

func (g *servidor) prepararAsistencia(ctx context.Context, a plataforma.Actor, in *inAsistencia) (previa, error) {
	in.Asistencia = strings.ToLower(strings.TrimSpace(in.Asistencia))
	t, _, err := g.s.VerTurnoComo(ctx, a, in.Codigo)
	if err != nil {
		return previa{}, err
	}
	if !slices.Contains([]string{"presente", "ausente", "atendido"}, in.Asistencia) {
		return previa{}, dominio.ErrInvalido("asistencia_invalida", "asistencia", "la asistencia no existe", "Usá presente, ausente o atendido.")
	}
	if t.Estado != "reservado" {
		return previa{}, dominio.ErrConflicto("turno_no_vigente", "ese turno está "+t.Estado, "Solo se marca la asistencia de turnos reservados.")
	}
	p := previa{resumen: fmt.Sprintf("Marcar el turno %s (%s %s, %s) como %s.", t.Codigo, t.Inicio[:min(10, len(t.Inicio))], t.Hora,
		plataforma.Iniciales(t.Nombre), in.Asistencia)}
	if in.Asistencia == "ausente" {
		p.advertencias = []string{"Las ausencias cuentan para la penalidad del vecino al sacar turnos."}
	}
	return p, nil
}

func (g *servidor) prepararPase(ctx context.Context, a plataforma.Actor, in *inPase) (previa, error) {
	c, err := g.verCaso(ctx, a, in.Numero)
	if err != nil {
		return previa{}, err
	}
	if c.Tipo != plataforma.CasoExpediente {
		return previa{}, dominio.ErrInvalido("numero_invalido", "numero", "los pases son para expedientes", "Para un reclamo de otra área, cambiá el estado o derivalo por nota.")
	}
	if err := exigirAccion(c, plataforma.AccionPase, plataforma.PermGestionar); err != nil {
		return previa{}, err
	}
	areas, err := g.s.Areas(ctx)
	if err != nil {
		return previa{}, err
	}
	i := slices.IndexFunc(areas, func(x string) bool { return dominio.Plegar(x) == dominio.Plegar(in.Area) })
	if i < 0 {
		return previa{}, dominio.ErrInvalido("area_inexistente", "area", "el área no existe", "Áreas: "+strings.Join(areas, ", ")+".")
	}
	in.Area = areas[i]
	if dominio.Plegar(in.Area) == dominio.Plegar(c.Area) {
		return previa{}, dominio.ErrConflicto("misma_area", "el expediente ya está en "+c.Area, "")
	}
	if in.Motivo, err = dominio.Parrafo("motivo", in.Motivo, true, dominio.MaxDetalle); err != nil {
		return previa{}, err
	}
	return previa{resumen: "Pasar " + nombreCaso(c) + " a " + in.Area + " con el motivo " + comillas(in.Motivo) +
		". Queda pendiente hasta que " + in.Area + " lo reciba; el vecino ve el movimiento."}, nil
}

func (g *servidor) prepararBloqueo(ctx context.Context, a plataforma.Actor, in *inBloqueo) (previa, error) {
	in.ServicioID, in.Desde, in.Hasta = strings.TrimSpace(in.ServicioID), strings.TrimSpace(in.Desde), strings.TrimSpace(in.Hasta)
	servicios, err := g.s.ServiciosVisibles(ctx, a)
	if err != nil {
		return previa{}, err
	}
	i := slices.IndexFunc(servicios, func(s perfil.ServicioTurno) bool { return s.ID == in.ServicioID })
	if i < 0 {
		return previa{}, dominio.ErrFaltante("servicio_inexistente", "no existe ese servicio en tus áreas", "Llamá a agenda_del_dia sin servicio para ver la lista.")
	}
	sv := servicios[i]
	if !a.Puede(plataforma.PermMasivo, sv.Area) {
		return previa{}, plataforma.ErrSinPermiso(plataforma.PermMasivo, sv.Area)
	}
	loc := g.s.Ahora().Location()
	const formato = "2006-01-02T15:04"
	d0, err1 := time.ParseInLocation(formato, in.Desde, loc)
	d1, err2 := time.ParseInLocation(formato, in.Hasta, loc)
	if err1 != nil || err2 != nil || !d1.After(d0) {
		return previa{}, dominio.ErrInvalido("franja_invalida", "desde", "desde y hasta tienen que ser AAAA-MM-DDTHH:MM, con hasta después de desde",
			"Por ejemplo desde 2026-12-15T07:30 hasta 2026-12-15T12:30.")
	}
	if d1.Sub(d0) > 31*24*time.Hour {
		return previa{}, dominio.ErrInvalido("franja_invalida", "hasta", "la franja no puede pasar de 31 días", "Bloqueá por tramos.")
	}
	if in.Motivo, err = dominio.Parrafo("motivo", in.Motivo, true, dominio.MaxDetalle); err != nil {
		return previa{}, err
	}
	tomados := 0
	for d := time.Date(d0.Year(), d0.Month(), d0.Day(), 0, 0, 0, 0, loc); d.Before(d1); d = d.AddDate(0, 0, 1) {
		l, err := g.s.AgendaDelDiaComo(ctx, a, sv.ID, d.Format("2006-01-02"))
		if err != nil {
			return previa{}, err
		}
		for _, t := range l {
			if t.Estado == "reservado" && t.Inicio >= d0.Format(formato) && t.Inicio < d1.Format(formato) {
				tomados++
			}
		}
	}
	que := "se cancelan"
	if in.Reprogramar {
		que = "se reprograman al primer horario libre"
	}
	return previa{resumen: fmt.Sprintf("Bloquear %s (%s) desde %s hasta %s, motivo %s. Hay %d turno(s) tomado(s) en la franja: %s y se avisa a los vecinos que pidieron avisos.",
		sv.Nombre, sv.Area, in.Desde, in.Hasta, comillas(in.Motivo), tomados, que), advertencias: revisarTexto(in.Motivo)}, nil
}

func (in inCarga) nuevo() perfil.NuevoReclamo {
	return perfil.NuevoReclamo{Categoria: in.Categoria, Descripcion: in.Descripcion, Direccion: in.Direccion, Lat: in.Lat, Lon: in.Lon,
		Vecino: perfil.Vecino{Nombre: in.Nombre, DNI: in.DNI, Email: in.Email, Telefono: in.Telefono, AceptaAvisos: in.AceptaAvisos}}
}

func (g *servidor) prepararCarga(ctx context.Context, a plataforma.Actor, in *inCarga) (previa, error) {
	in.Canal = strings.ToLower(strings.TrimSpace(in.Canal))
	if in.Canal != plataforma.CanalVentanilla && in.Canal != plataforma.CanalTelefono {
		return previa{}, dominio.ErrInvalido("canal_invalido", "canal", "el canal no existe", "Usá ventanilla o telefono.")
	}
	n, err := in.nuevo().Normalizar()
	if err != nil {
		return previa{}, err
	}
	cats, err := g.s.CategoriasReclamo(ctx)
	if err != nil {
		return previa{}, err
	}
	i := slices.IndexFunc(cats, func(c perfil.Categoria) bool { return c.ID == n.Categoria })
	if i < 0 {
		return previa{}, dominio.ErrInvalido("categoria_inexistente", "categoria", "no existe esa categoría", "Usá el id de una categoría de reclamo del municipio.")
	}
	cat := cats[i]
	if cat.DerivaA != nil {
		return previa{}, dominio.ErrRegla("categoria_derivada", "categoria", "eso no lo atiende el municipio", "Dale al vecino el contacto del organismo que corresponde.")
	}
	if !a.Puede(plataforma.PermAlta, cat.Area) {
		return previa{}, plataforma.ErrSinPermiso(plataforma.PermAlta, cat.Area)
	}
	quien := "sin datos del vecino"
	if n.Vecino.Nombre != "" {
		quien = "a nombre de " + plataforma.Iniciales(n.Vecino.Nombre)
	}
	aviso := "sin avisos"
	if n.Vecino.AceptaAvisos {
		aviso = "con avisos"
	}
	p := previa{resumen: fmt.Sprintf("Cargar un reclamo de %s (%s) en %s, por %s, %s, %s.", cat.Nombre, cat.Area, n.Direccion, in.Canal, quien, aviso)}
	similares, err := g.s.ReclamosSimilares(ctx, n)
	if err != nil {
		return previa{}, err
	}
	for _, s := range similares {
		p.advertencias = append(p.advertencias, fmt.Sprintf("Ya hay un reclamo abierto parecido: %s (%s, %s, %s). Si es el mismo problema, no cargues otro: ofrecele al vecino seguir ese.",
			s.Numero, s.Categoria, s.Direccion, s.Estado))
	}
	return p, nil
}
