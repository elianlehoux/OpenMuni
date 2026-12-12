package perfil

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"openmuni/internal/dominio"
)

// Validación única de las entradas del perfil. La usan el servidor MCP (para
// cualquier backend), la API REST y el Store de la plataforma, así todos los
// canales aceptan y rechazan exactamente lo mismo. Normalizar dos veces da lo
// mismo que normalizar una.

// Normalizar valida los datos de contacto. Si obligatorio es true, nombre y
// DNI son necesarios; si no, solo se validan los que vinieron.
func (v Vecino) Normalizar(obligatorio bool) (Vecino, error) {
	var err error
	if v.Nombre, err = dominio.Linea("vecino.nombre", v.Nombre, obligatorio, dominio.MaxNombre); err != nil {
		return v, err
	}
	if obligatorio || strings.TrimSpace(v.DNI) != "" {
		if v.DNI, err = dominio.NormalizarDNI("vecino.dni", v.DNI); err != nil {
			return v, err
		}
	} else {
		v.DNI = ""
	}
	if v.Email, err = dominio.NormalizarEmail("vecino.email", v.Email); err != nil {
		return v, err
	}
	if v.Telefono, err = dominio.NormalizarTelefono("vecino.telefono", v.Telefono); err != nil {
		return v, err
	}
	if v.AceptaAvisos && v.Email == "" && v.Telefono == "" {
		return v, dominio.ErrInvalido("contacto_faltante", "vecino.acepta_avisos", "para recibir avisos hace falta un email o un teléfono",
			"Preguntale al vecino a qué email o teléfono quiere los avisos; si no quiere darlo, mandá acepta_avisos en false.")
	}
	return v, nil
}

func normalizarClaveIdem(s string) (string, error) {
	return dominio.Linea("clave_idempotencia", s, false, 100)
}

// Normalizar valida un reclamo nuevo.
func (r NuevoReclamo) Normalizar() (NuevoReclamo, error) {
	var err error
	if r.Categoria, err = dominio.ID("categoria", r.Categoria, HCategorias); err != nil {
		return r, err
	}
	if r.Descripcion, err = dominio.Parrafo("descripcion", r.Descripcion, true, dominio.MaxDescripcion); err != nil {
		return r, err
	}
	if r.Direccion, err = dominio.Linea("direccion", r.Direccion, true, dominio.MaxDireccion); err != nil {
		return r, err
	}
	if err = dominio.Coordenadas(r.Lat, r.Lon); err != nil {
		return r, err
	}
	if r.Vecino, err = r.Vecino.Normalizar(false); err != nil {
		return r, err
	}
	if r.Fotos, err = dominio.NormalizarURLs("fotos", r.Fotos, MaxFotosReclamo); err != nil {
		return r, err
	}
	r.ClaveIdempotencia, err = normalizarClaveIdem(r.ClaveIdempotencia)
	return r, err
}

// Normalizar valida una reserva de turno.
func (r NuevaReserva) Normalizar() (NuevaReserva, error) {
	var err error
	if r.ServicioID, err = dominio.ID("servicio_id", r.ServicioID, HServicios); err != nil {
		return r, err
	}
	if r.Inicio, err = dominio.Linea("inicio", r.Inicio, true, 40); err != nil {
		e := dominio.Como(err)
		e.QueHacer = "Usá turnos_disponibles y copiá el valor de inicio del cupo que eligió el vecino."
		return r, e.Con(HTurnosDisponibles)
	}
	if r.Vecino, err = r.Vecino.Normalizar(true); err != nil {
		return r, err
	}
	if r.Para, err = r.Para.Normalizar(); err != nil {
		return r, err
	}
	if r.Accesibilidad, err = dominio.Linea("accesibilidad", r.Accesibilidad, false, dominio.MaxDato); err != nil {
		return r, err
	}
	r.ClaveIdempotencia, err = normalizarClaveIdem(r.ClaveIdempotencia)
	return r, err
}

// Normalizar valida un trámite nuevo, sin mirar su formulario (eso lo hace
// ValidarDatos con la ficha del trámite).
func (t NuevoTramite) Normalizar() (NuevoTramite, error) {
	var err error
	if t.TramiteID, err = dominio.ID("tramite_id", t.TramiteID, HBuscarTramites); err != nil {
		return t, err
	}
	if t.Vecino, err = t.Vecino.Normalizar(true); err != nil {
		return t, err
	}
	if len(t.Datos) > dominio.MaxDatos {
		return t, dominio.ErrInvalido("datos_demasiados", "datos", "el formulario trae demasiados datos",
			"Mandá solo los campos que pide ver_tramite.")
	}
	t.ClaveIdempotencia, err = normalizarClaveIdem(t.ClaveIdempotencia)
	return t, err
}

// ValidarDatos controla las respuestas del formulario contra la ficha del
// trámite: exige las obligatorias, valida y normaliza según el tipo de cada
// campo y descarta lo que el formulario no pide (minimización de datos).
func ValidarDatos(t Tramite, datos map[string]string) (map[string]string, error) {
	out := map[string]string{}
	for _, f := range t.Campos {
		campo := "datos." + f.Nombre
		v := strings.TrimSpace(datos[f.Nombre])
		if v == "" {
			if f.Obligatorio {
				return nil, dominio.ErrInvalido("dato_faltante", campo,
					fmt.Sprintf("falta el dato %q (%s)", f.Nombre, f.Etiqueta),
					fmt.Sprintf("Pedile al vecino: %s.", f.Etiqueta))
			}
			continue
		}
		var err error
		switch tipoCampo(f) {
		case "dni":
			v, err = dominio.NormalizarDNI(campo, v)
		case "cuit":
			v, err = dominio.NormalizarCUIT(campo, v)
		case "email":
			v, err = dominio.NormalizarEmail(campo, v)
		case "telefono":
			v, err = dominio.NormalizarTelefono(campo, v)
		case "patente":
			v, err = dominio.NormalizarPatente(campo, v)
		case "fecha":
			v, err = dominio.NormalizarFecha(campo, v)
		case "numero":
			v, err = dominio.NormalizarEntero(campo, v, valorO(f.Min, 0), valorO(f.Max, 1_000_000_000))
		case "opcion":
			v, err = dominio.NormalizarOpcion(campo, v, f.Opciones)
		default:
			v, err = dominio.Linea(campo, v, f.Obligatorio, dominio.MaxDato)
		}
		if err != nil {
			return nil, err
		}
		out[f.Nombre] = v
	}
	return out, nil
}

// tipoCampo usa el tipo declarado o lo deduce del nombre en los catálogos
// viejos que no lo declaran.
func tipoCampo(f Campo) string {
	if f.Tipo != "" {
		return strings.ToLower(f.Tipo)
	}
	switch strings.ToLower(f.Nombre) {
	case "cuit", "cuil", "cuit_cuil":
		return "cuit"
	case "dni":
		return "dni"
	case "email", "correo":
		return "email"
	case "telefono":
		return "telefono"
	case "patente", "dominio":
		return "patente"
	}
	return "texto"
}

// camposOrdenados lista las respuestas en el orden del formulario, para el resumen.
func camposOrdenados(t Tramite, datos map[string]string) []string {
	var out []string
	vistos := map[string]bool{}
	for _, f := range t.Campos {
		if v, ok := datos[f.Nombre]; ok {
			out = append(out, fmt.Sprintf("%s: %s", siVacio(f.Etiqueta, f.Nombre), v))
			vistos[f.Nombre] = true
		}
	}
	for _, k := range slices.Sorted(maps.Keys(datos)) {
		if !vistos[k] {
			out = append(out, k+": "+datos[k])
		}
	}
	return out
}
