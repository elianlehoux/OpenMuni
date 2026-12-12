package plataforma

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"openmuni/internal/dominio"
	"openmuni/internal/perfil"
)

// Reclamos a fondo (perfil 0.3, reclamos_avanzados): fotos, canal de
// ingreso, plazo por categoría con fecha estimada, duplicados cercanos,
// adhesiones, reapertura, calificación, derivaciones y unión de duplicados.

var _ perfil.ConReclamosAvanzados = (*Store)(nil)

// Canales de ingreso de un reclamo.
const (
	CanalAsistente = "asistente"
	CanalWeb       = "web"
	CanalAPI       = "api"
	CanalPanel     = "panel"
)

// maxReaperturas: después de dos reaperturas el vecino tiene que ir a la
// oficina (el área ya lo revisó tres veces).
const maxReaperturas = 2

// abierto dice si un reclamo todavía está en curso.
func abierto(estado string) bool {
	return estado == ReclamoRecibido || estado == ReclamoAsignado || estado == ReclamoEnCurso
}

// leerDerivacion interpreta la columna deriva_a.
func leerDerivacion(v string) *perfil.Derivacion {
	if strings.TrimSpace(v) == "" {
		return nil
	}
	var d perfil.Derivacion
	if json.Unmarshal([]byte(v), &d) != nil || d.Organismo == "" {
		return nil
	}
	return &d
}

// errDerivado explica a quién le corresponde una categoría derivada.
func errDerivado(nombre string, d *perfil.Derivacion) error {
	que := fmt.Sprintf("No cargues el reclamo: «%s» lo atiende %s", nombre, d.Organismo)
	if d.Contacto != "" {
		que += ". Contacto: " + d.Contacto
	}
	if d.Motivo != "" {
		que += ". " + d.Motivo
	}
	return dominio.ErrRegla("reclamo_derivado", "categoria",
		fmt.Sprintf("los reclamos de «%s» no los atiende este organismo sino %s", nombre, d.Organismo), que+". Explicáselo al vecino.")
}

// fechaHabil suma n días hábiles a desde, salteando los feriados cargados.
func fechaHabil(ctx context.Context, c consultor, desde time.Time, n int) (time.Time, error) {
	fer, err := feriados(ctx, c, desde.Format(formatoDia), desde.AddDate(0, 0, n*3+30).Format(formatoDia))
	if err != nil {
		return desde, err
	}
	return dominio.SumarDiasHabiles(desde, n, func(d string) bool { _, ok := fer[d]; return ok }), nil
}

// completarReclamo guarda dentro de tx lo de reclamos_avanzados de un
// reclamo recién cargado: fotos, canal, consentimiento de avisos y fecha
// estimada según el plazo de la categoría.
func (s *Store) completarReclamo(ctx context.Context, tx *sql.Tx, numero string, n perfil.NuevoReclamo) error {
	fotos, _ := json.Marshal(nn(n.Fotos))
	var plazo sql.NullInt64
	if err := tx.QueryRowContext(ctx, `SELECT plazo_dias FROM categorias_reclamo WHERE id=?`, n.Categoria).Scan(&plazo); err != nil {
		return err
	}
	var estimada any
	if plazo.Valid && plazo.Int64 > 0 {
		f, err := fechaHabil(ctx, tx, s.ahora(), int(plazo.Int64))
		if err != nil {
			return err
		}
		estimada = f.Format(formatoDia)
	}
	acepta := n.Vecino.AceptaAvisos && (n.Vecino.Email != "" || n.Vecino.Telefono != "")
	_, err := tx.ExecContext(ctx, `UPDATE reclamos SET fotos=?, canal=?, acepta_avisos=?, fecha_estimada=? WHERE numero=?`,
		string(fotos), siVacio(n.Canal, CanalAPI), acepta, estimada, numero)
	return err
}

// extenderReclamo lee los datos de reclamos_avanzados. SePuedeReabrir queda
// con la fecha límite si el reclamo está cerrado; ajustarReapertura la borra
// si ya pasó.
func extenderReclamo(ctx context.Context, c consultor, r *perfil.Reclamo) error {
	var fotos, canal string
	var plazo, calif sql.NullInt64
	var estimada, cerrado, dup sql.NullString
	err := c.QueryRowContext(ctx, `SELECT r.fotos, r.canal, c.plazo_dias, r.fecha_estimada, r.cerrado_en, r.reaperturas, r.calificacion, r.duplicado_de,
		(SELECT COUNT(*) FROM adhesiones_reclamo a WHERE a.numero=r.numero)
		FROM reclamos r JOIN categorias_reclamo c ON c.id=r.categoria_id WHERE r.numero=?`, r.Numero).
		Scan(&fotos, &canal, &plazo, &estimada, &cerrado, &r.Reaperturas, &calif, &dup, &r.Adherentes)
	if err != nil {
		return err
	}
	_ = json.Unmarshal([]byte(fotos), &r.Fotos)
	r.Canal, r.PlazoDiasHabiles, r.FechaEstimada = canal, int(plazo.Int64), estimada.String
	r.Calificacion, r.DuplicadoDe = int(calif.Int64), dup.String
	if !abierto(r.Estado) {
		r.FechaEstimada = ""
		if t, err := time.Parse(time.RFC3339, cerrado.String); err == nil && dup.String == "" && r.Reaperturas < maxReaperturas {
			r.SePuedeReabrir = t.AddDate(0, 0, perfil.PlazoReapertura).Format(formatoDia)
		}
	}
	return nil
}

// ajustarReapertura borra la fecha límite de reapertura si ya pasó.
func (s *Store) ajustarReapertura(r *perfil.Reclamo) {
	if r.SePuedeReabrir != "" && r.SePuedeReabrir < s.ahora().Format(formatoDia) {
		r.SePuedeReabrir = ""
	}
}

// cuadra reduce una dirección a la calle y la centena ("Mitre al 300").
func cuadra(d string) string {
	campos := strings.Fields(d)
	for i := len(campos) - 1; i > 0; i-- {
		if n, err := strconv.Atoi(campos[i]); err == nil {
			return fmt.Sprintf("%s al %d", strings.Join(campos[:i], " "), n/100*100)
		}
	}
	return d
}

// plegarDireccion deja solo letras y números de una dirección, para
// comparar "Av. San Martín 250" con "san martin 250".
func plegarDireccion(d string) string {
	p := dominio.Plegar(d)
	var b strings.Builder
	for _, w := range strings.FieldsFunc(p, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }) {
		switch w {
		case "av", "avenida", "calle", "n", "nro", "numero", "al":
			continue
		}
		b.WriteString(w)
		b.WriteByte(' ')
	}
	return strings.TrimSpace(b.String())
}

// ReclamosSimilares busca reclamos abiertos de la misma categoría, de los
// últimos 30 días, a menos de 150 m (si los dos tienen coordenadas) o en la
// misma dirección. Los que ya se unieron a otro no cuentan.
func (s *Store) ReclamosSimilares(ctx context.Context, n perfil.NuevoReclamo) ([]perfil.ReclamoSimilar, error) {
	desde := s.ahora().AddDate(0, 0, -perfil.VentanaDuplicados)
	rows, err := s.db.QueryContext(ctx, `SELECT r.numero, c.nombre, r.estado, r.direccion, r.lat, r.lon, r.creado,
		(SELECT COUNT(*) FROM adhesiones_reclamo a WHERE a.numero=r.numero)
		FROM reclamos r JOIN categorias_reclamo c ON c.id=r.categoria_id
		WHERE r.categoria_id=? AND r.estado IN (?,?,?) AND r.duplicado_de IS NULL ORDER BY r.creado DESC LIMIT 500`,
		n.Categoria, ReclamoRecibido, ReclamoAsignado, ReclamoEnCurso)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	dir := plegarDireccion(n.Direccion)
	out := []perfil.ReclamoSimilar{}
	for rows.Next() {
		var r perfil.ReclamoSimilar
		var lat, lon sql.NullFloat64
		if err := rows.Scan(&r.Numero, &r.Categoria, &r.Estado, &r.Direccion, &lat, &lon, &r.Creado, &r.Adherentes); err != nil {
			return nil, err
		}
		if t, err := time.Parse(time.RFC3339, r.Creado); err != nil || t.Before(desde) {
			continue
		}
		cerca := false
		if n.Lat != nil && n.Lon != nil && lat.Valid && lon.Valid {
			d := int(dominio.DistanciaMetros(*n.Lat, *n.Lon, lat.Float64, lon.Float64) + 0.5)
			if d <= perfil.RadioDuplicadoM {
				cerca, r.DistanciaM = true, &d
			}
		}
		if !cerca && dir != "" && plegarDireccion(r.Direccion) == dir {
			cerca = true
		}
		if cerca {
			// La dirección exacta de otro vecino no se muestra: alcanza la
			// cuadra para reconocer el problema.
			r.Direccion = cuadra(r.Direccion)
			out = append(out, r)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	slices.SortStableFunc(out, func(a, b perfil.ReclamoSimilar) int {
		da, db := 0, 0
		if a.DistanciaM != nil {
			da = *a.DistanciaM
		}
		if b.DistanciaM != nil {
			db = *b.DistanciaM
		}
		return da - db
	})
	if len(out) > 5 {
		out = out[:5]
	}
	return out, nil
}

// SumarseAReclamo suma al vecino a un reclamo abierto. Si el reclamo se unió
// a otro, lo suma al principal. No cuenta dos veces a la misma persona (por
// DNI, email o teléfono), ni al titular.
func (s *Store) SumarseAReclamo(ctx context.Context, numero string, v perfil.Vecino, aplicar bool) (perfil.Reclamo, error) {
	return s.sumarse(ctx, numero, v, CanalAsistente, aplicar)
}

func (s *Store) sumarse(ctx context.Context, numero string, v perfil.Vecino, canal string, aplicar bool) (perfil.Reclamo, error) {
	num, ok := canonico(prefijoReclamo, numero)
	if !ok {
		return perfil.Reclamo{}, errNoEncontrado("el reclamo")
	}
	var out perfil.Reclamo
	err := s.escribir(ctx, func(tx *sql.Tx) error {
		var estado, dni, email, tel string
		var dup sql.NullString
		for range 2 {
			err := tx.QueryRowContext(ctx, `SELECT estado, COALESCE(dni,''), COALESCE(email,''), COALESCE(telefono,''), duplicado_de FROM reclamos WHERE numero=?`, num).
				Scan(&estado, &dni, &email, &tel, &dup)
			if errors.Is(err, sql.ErrNoRows) {
				return errNoEncontrado("el reclamo")
			}
			if err != nil {
				return err
			}
			if !dup.Valid || dup.String == "" {
				break
			}
			num = dup.String
		}
		if !abierto(estado) {
			return dominio.ErrConflicto("reclamo_cerrado", "ese reclamo ya está "+estado+" y no admite que se sumen vecinos",
				"Si el problema sigue, cargá un reclamo nuevo con crear_reclamo.")
		}
		mismo := func(a, b string) bool { return a != "" && a == b }
		if mismo(v.DNI, dni) || mismo(v.Email, email) || mismo(v.Telefono, tel) {
			return dominio.ErrConflicto("ya_sumado", "el vecino es quien cargó ese reclamo",
				"No hace falta sumarse: contale al vecino que ya es el titular y puede seguirlo con su clave.")
		}
		var x int
		err := tx.QueryRowContext(ctx, `SELECT 1 FROM adhesiones_reclamo WHERE numero=? AND ((?<>'' AND dni=?) OR (?<>'' AND email=?) OR (?<>'' AND telefono=?)) LIMIT 1`,
			num, v.DNI, v.DNI, v.Email, v.Email, v.Telefono, v.Telefono).Scan(&x)
		if err == nil {
			return dominio.ErrConflicto("ya_sumado", "el vecino ya está sumado a ese reclamo",
				"Contale al vecino que ya figura; no hace falta hacer nada más.")
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if aplicar {
			acepta := v.AceptaAvisos && (v.Email != "" || v.Telefono != "")
			ahora := s.marcaTiempo()
			if _, err := tx.ExecContext(ctx, `INSERT INTO adhesiones_reclamo(numero,nombre,dni,email,telefono,acepta_avisos,canal,creado) VALUES(?,?,?,?,?,?,?,?)`,
				num, v.Nombre, v.DNI, v.Email, v.Telefono, acepta, canal, ahora); err != nil {
				return err
			}
			if err := historial(ctx, tx, num, ahora, "", "Se sumó otro vecino con el mismo problema"); err != nil {
				return err
			}
		}
		r, err := reclamo(ctx, tx, num)
		out = perfil.Publico(r)
		return err
	})
	return out, err
}

// reclamoTitular lee dentro de tx el reclamo y controla la credencial.
func reclamoTitular(ctx context.Context, tx *sql.Tx, num string, c perfil.Credencial) (perfil.Reclamo, string, error) {
	var claveHash, dni, cerrado string
	err := tx.QueryRowContext(ctx, `SELECT clave_hash, COALESCE(dni,''), COALESCE(cerrado_en,'') FROM reclamos WHERE numero=?`, num).Scan(&claveHash, &dni, &cerrado)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && !credencialValida(claveHash, dni, c)) {
		return perfil.Reclamo{}, "", errNoEncontrado("el reclamo")
	}
	if err != nil {
		return perfil.Reclamo{}, "", err
	}
	r, err := reclamo(ctx, tx, num)
	r.Vista = perfil.VistaTitular
	return r, cerrado, err
}

// ReabrirReclamo vuelve a abrir un reclamo resuelto o rechazado dentro de
// los 15 días de cerrado: vuelve a recibido, con el motivo en el historial
// y una fecha estimada nueva.
func (s *Store) ReabrirReclamo(ctx context.Context, numero string, c perfil.Credencial, motivo string, aplicar bool) (perfil.Reclamo, error) {
	num, ok := canonico(prefijoReclamo, numero)
	if !ok {
		return perfil.Reclamo{}, errNoEncontrado("el reclamo")
	}
	motivo, err := motivoObligatorio("motivo", motivo, true, "para reabrir un reclamo hace falta el motivo",
		"Preguntale al vecino por qué no quedó resuelto.")
	if err != nil {
		return perfil.Reclamo{}, err
	}
	var out perfil.Reclamo
	err = s.acceder(ctx, "reclamo:"+num, func() error {
		return s.escribir(ctx, func(tx *sql.Tx) error {
			r, cerrado, err := reclamoTitular(ctx, tx, num, c)
			if err != nil {
				return err
			}
			if abierto(r.Estado) {
				return dominio.ErrConflicto("reclamo_abierto", "ese reclamo sigue abierto ("+r.Estado+"), no hace falta reabrirlo",
					"Contale al vecino en qué estado está; si quiere agregar algo, que llame al área.")
			}
			if r.DuplicadoDe != "" {
				return dominio.ErrRegla("reclamo_unido", "numero", "ese reclamo se unió al "+r.DuplicadoDe+", que es el que sigue el área",
					"Consultá el reclamo "+r.DuplicadoDe+"; si está cerrado y el problema sigue, cargá uno nuevo.")
			}
			if r.Reaperturas >= maxReaperturas {
				return dominio.ErrRegla("reaperturas_agotadas", "numero", "ese reclamo ya se reabrió dos veces",
					"Sugerile al vecino cargar un reclamo nuevo o acercarse al área con el número.")
			}
			t, err := time.Parse(time.RFC3339, cerrado)
			if err != nil || s.ahora().After(t.AddDate(0, 0, perfil.PlazoReapertura)) {
				return dominio.ErrRegla("fuera_de_plazo", "numero",
					fmt.Sprintf("los reclamos se pueden reabrir hasta %d días después de cerrados y ese plazo ya pasó", perfil.PlazoReapertura),
					"Si el problema sigue, cargá un reclamo nuevo con crear_reclamo y mencioná el número anterior en la descripción.")
			}
			if !aplicar {
				out = r
				return nil
			}
			var plazo sql.NullInt64
			if err := tx.QueryRowContext(ctx, `SELECT c.plazo_dias FROM reclamos r JOIN categorias_reclamo c ON c.id=r.categoria_id WHERE r.numero=?`, num).Scan(&plazo); err != nil {
				return err
			}
			var estimada any
			if plazo.Int64 > 0 {
				f, err := fechaHabil(ctx, tx, s.ahora(), int(plazo.Int64))
				if err != nil {
					return err
				}
				estimada = f.Format(formatoDia)
			}
			res, err := tx.ExecContext(ctx, `UPDATE reclamos SET estado=?, cerrado_en=NULL, reaperturas=reaperturas+1, fecha_estimada=?
				WHERE numero=? AND estado=?`, ReclamoRecibido, estimada, num, r.Estado)
			if err != nil {
				return err
			}
			if n, _ := res.RowsAffected(); n != 1 {
				return dominio.ErrConflicto("reclamo_modificado", "el reclamo cambió mientras se procesaba", "Consultalo de nuevo.")
			}
			if err := historial(ctx, tx, num, s.marcaTiempo(), r.Area, "Reabierto por el vecino: "+motivo); err != nil {
				return err
			}
			out, err = reclamo(ctx, tx, num)
			out.Vista = perfil.VistaTitular
			return err
		})
	})
	s.ajustarReapertura(&out)
	return out, err
}

// CalificarReclamo guarda de 1 a 5 cómo se resolvió un reclamo cerrado,
// una sola vez.
func (s *Store) CalificarReclamo(ctx context.Context, numero string, c perfil.Credencial, puntaje int, comentario string, aplicar bool) (perfil.Reclamo, error) {
	num, ok := canonico(prefijoReclamo, numero)
	if !ok {
		return perfil.Reclamo{}, errNoEncontrado("el reclamo")
	}
	if puntaje < 1 || puntaje > 5 {
		return perfil.Reclamo{}, dominio.ErrInvalido("puntaje_invalido", "puntaje", "el puntaje va de 1 a 5",
			"Preguntale al vecino del 1 (muy mal) al 5 (muy bien) cómo se resolvió.")
	}
	comentario, err := dominio.Parrafo("comentario", comentario, false, dominio.MaxDetalle)
	if err != nil {
		return perfil.Reclamo{}, err
	}
	var out perfil.Reclamo
	err = s.acceder(ctx, "reclamo:"+num, func() error {
		return s.escribir(ctx, func(tx *sql.Tx) error {
			r, _, err := reclamoTitular(ctx, tx, num, c)
			if err != nil {
				return err
			}
			if abierto(r.Estado) {
				return dominio.ErrRegla("reclamo_abierto", "numero", "el reclamo todavía no se cerró: se califica cuando está resuelto o rechazado",
					"Contale al vecino en qué estado está y que puede calificarlo cuando se cierre.")
			}
			if r.Calificacion > 0 {
				return dominio.ErrConflicto("ya_calificado", fmt.Sprintf("ese reclamo ya se calificó con %d de 5", r.Calificacion),
					"Se califica una sola vez; contale al vecino que su calificación ya quedó registrada.")
			}
			if !aplicar {
				out = r
				return nil
			}
			res, err := tx.ExecContext(ctx, `UPDATE reclamos SET calificacion=?, comentario_calificacion=? WHERE numero=? AND calificacion IS NULL`,
				puntaje, comentario, num)
			if err != nil {
				return err
			}
			if n, _ := res.RowsAffected(); n != 1 {
				return dominio.ErrConflicto("ya_calificado", "ese reclamo ya se calificó", "Se califica una sola vez.")
			}
			out, err = reclamo(ctx, tx, num)
			out.Vista = perfil.VistaTitular
			return err
		})
	})
	s.ajustarReapertura(&out)
	return out, err
}

// trasCambioReclamo corre dentro de la transacción de cada cambio de
// estado: marca cuándo se cerró y encola los avisos al titular y a los
// vecinos sumados que los pidieron.
func (s *Store) trasCambioReclamo(ctx context.Context, tx *sql.Tx, numero, nuevo, detalle string) error {
	if !abierto(nuevo) {
		if _, err := tx.ExecContext(ctx, `UPDATE reclamos SET cerrado_en=? WHERE numero=?`, s.marcaTiempo(), numero); err != nil {
			return err
		}
	}
	novedad := "pasó a " + textoEstado(nuevo)
	if nuevo == ReclamoRechazado && detalle != "" {
		novedad += " (" + strings.TrimPrefix(detalle, "Rechazado: ") + ")"
	}
	asunto := "Tu reclamo " + numero + ": " + strings.ReplaceAll(nuevo, "_", " ")
	cuerpo := cuerpoAviso("reclamo", numero, novedad)
	rows, err := tx.QueryContext(ctx, `SELECT COALESCE(email,''), COALESCE(telefono,''), acepta_avisos FROM reclamos WHERE numero=?
		UNION ALL SELECT email, telefono, acepta_avisos FROM adhesiones_reclamo WHERE numero=?`, numero, numero)
	if err != nil {
		return err
	}
	var destinos []contactoAviso
	for rows.Next() {
		var c contactoAviso
		if err := rows.Scan(&c.email, &c.telefono, &c.acepta); err != nil {
			rows.Close()
			return err
		}
		destinos = append(destinos, c)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, c := range destinos {
		if err := s.encolarAviso(ctx, tx, c, numero, asunto, cuerpo); err != nil {
			return err
		}
	}
	return nil
}

// UnirReclamos (gestión) une un reclamo duplicado al principal: el
// duplicado queda rechazado con el motivo, apunta al principal y sus
// vecinos (titular y sumados) pasan a ser adherentes del principal.
func (s *Store) UnirReclamos(ctx context.Context, principal, duplicado, oficina string) (perfil.Reclamo, error) {
	p, ok1 := canonico(prefijoReclamo, principal)
	d, ok2 := canonico(prefijoReclamo, duplicado)
	if !ok1 {
		return perfil.Reclamo{}, faltaReclamo(principal)
	}
	if !ok2 {
		return perfil.Reclamo{}, faltaReclamo(duplicado)
	}
	if p == d {
		return perfil.Reclamo{}, dominio.ErrInvalido("mismo_reclamo", "duplicado", "un reclamo no se puede unir consigo mismo",
			"Elegí el reclamo principal y el duplicado, que tienen que ser distintos.")
	}
	oficina, err := dominio.Linea("oficina", oficina, false, dominio.MaxNombre)
	if err != nil {
		return perfil.Reclamo{}, err
	}
	var out perfil.Reclamo
	err = s.escribir(ctx, func(tx *sql.Tx) error {
		rp, err := reclamo(ctx, tx, p)
		if err != nil {
			return faltaReclamo(principal)
		}
		rd, err := reclamo(ctx, tx, d)
		if err != nil {
			return faltaReclamo(duplicado)
		}
		if !abierto(rp.Estado) || rp.DuplicadoDe != "" {
			return dominio.ErrConflicto("principal_cerrado", "el reclamo principal tiene que estar abierto y no unido a otro",
				"Elegí como principal un reclamo abierto.")
		}
		if !abierto(rd.Estado) {
			return dominio.ErrConflicto("duplicado_cerrado", "el duplicado ya está "+rd.Estado, "Solo se unen reclamos abiertos.")
		}
		var catP, catD string
		if err := tx.QueryRowContext(ctx, `SELECT (SELECT categoria_id FROM reclamos WHERE numero=?), (SELECT categoria_id FROM reclamos WHERE numero=?)`, p, d).
			Scan(&catP, &catD); err != nil {
			return err
		}
		if catP != catD {
			return dominio.ErrRegla("categorias_distintas", "duplicado", "los reclamos son de categorías distintas",
				"Solo se unen reclamos de la misma categoría.")
		}
		ahora := s.marcaTiempo()
		// El titular del duplicado pasa a ser adherente del principal.
		if _, err := tx.ExecContext(ctx, `INSERT INTO adhesiones_reclamo(numero,nombre,dni,email,telefono,acepta_avisos,canal,creado)
			SELECT ?, COALESCE(nombre,''), COALESCE(dni,''), COALESCE(email,''), COALESCE(telefono,''), acepta_avisos, canal, ? FROM reclamos WHERE numero=?`,
			p, ahora, d); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE adhesiones_reclamo SET numero=? WHERE numero=?`, p, d); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE reclamos SET duplicado_de=? WHERE numero=?`, p, d); err != nil {
			return err
		}
		// Avisos: se encolan con el rechazo; los vecinos del duplicado ya
		// están como adherentes del principal, así que se avisa una vez, con
		// el número a seguir.
		if _, err := tx.ExecContext(ctx, `UPDATE reclamos SET estado=?, cerrado_en=? WHERE numero=?`, ReclamoRechazado, ahora, d); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE ordenes_trabajo SET estado=?, cerrada=?, resultado='cancelada' WHERE reclamo=? AND estado=?`,
			OrdenCancelada, ahora, d, OrdenAbierta); err != nil {
			return err
		}
		if err := historial(ctx, tx, d, ahora, oficina, "Unido al reclamo "+p+" (mismo problema): seguí ese número"); err != nil {
			return err
		}
		if err := historial(ctx, tx, p, ahora, oficina, "Se le unió el reclamo "+d); err != nil {
			return err
		}
		var c contactoAviso
		if err := tx.QueryRowContext(ctx, `SELECT COALESCE(email,''), COALESCE(telefono,''), acepta_avisos FROM reclamos WHERE numero=?`, d).
			Scan(&c.email, &c.telefono, &c.acepta); err != nil {
			return err
		}
		if err := s.encolarAviso(ctx, tx, c, d, "Tu reclamo "+d+" se unió a otro",
			cuerpoAviso("reclamo", d, "se unió al reclamo "+p+", que reporta el mismo problema; a partir de ahora seguí ese número")); err != nil {
			return err
		}
		out, err = reclamo(ctx, tx, p)
		return err
	})
	return out, err
}
