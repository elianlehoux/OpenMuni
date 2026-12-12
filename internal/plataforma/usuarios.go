package plataforma

import (
	"context"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"openmuni/internal/dominio"
)

// Usuarios del municipio, sesiones y tokens de servicio.
//
// Las contraseñas se guardan con PBKDF2-HMAC-SHA256 (crypto/pbkdf2 de la
// biblioteca estándar) con sal aleatoria y 600.000 iteraciones; el número de
// iteraciones queda en el hash, así se puede subir sin invalidar las viejas
// (se rehashean al ingresar). Los tokens de sesión y de servicio son 256 bits
// al azar y en la base solo queda su huella SHA-256.

// Parámetros de las contraseñas.
const (
	MinLargoClave = 10
	maxLargoClave = 128
	largoSal      = 16
	prefijoHash   = "pbkdf2-sha256"
)

// iteracionesClave se baja en las pruebas para que corran rápido.
var iteracionesClave = 600_000

// Ingreso: bloqueo después de varios intentos fallidos.
const (
	maxIntentosIngreso = 5
	bloqueoIngreso     = 15 * time.Minute
)

// Tipos de sesión y su duración.
const (
	SesionPanel     = "panel"
	SesionAsistente = "asistente"

	VidaSesionPanel      = 10 * time.Hour // máximo absoluto
	InactividadPanel     = time.Hour      // sin uso, se cierra
	VidaSesionAsistente  = 30 * 24 * time.Hour
	MaxVidaAsistente     = 90 * 24 * time.Hour
	refrescoUso          = time.Minute // cada cuánto se actualiza ultimo_uso
	maxSesionesAsistente = 5
)

// hashClave calcula el hash de una contraseña con una sal nueva.
func hashClave(clave string) (string, error) {
	sal := make([]byte, largoSal)
	if _, err := rand.Read(sal); err != nil {
		return "", err
	}
	return hashConSal(clave, sal, iteracionesClave)
}

func hashConSal(clave string, sal []byte, iter int) (string, error) {
	k, err := pbkdf2.Key(sha256.New, clave, sal, iter, 32)
	if err != nil {
		return "", err
	}
	enc := base64.RawStdEncoding
	return fmt.Sprintf("%s$%d$%s$%s", prefijoHash, iter, enc.EncodeToString(sal), enc.EncodeToString(k)), nil
}

// verificarClave compara en tiempo constante. viejo=true si el hash usa
// menos iteraciones que las actuales y conviene rehashear.
func verificarClave(clave, hash string) (ok, viejo bool) {
	p := strings.Split(hash, "$")
	if len(p) != 4 || p[0] != prefijoHash {
		return false, false
	}
	iter, err := strconv.Atoi(p[1])
	enc := base64.RawStdEncoding
	sal, err1 := enc.DecodeString(p[2])
	if err != nil || err1 != nil || iter < 1 {
		return false, false
	}
	calc, err := hashConSal(clave, sal, iter)
	if err != nil {
		return false, false
	}
	return subtle.ConstantTimeCompare([]byte(calc), []byte(hash)) == 1, iter < iteracionesClave
}

// hashFalso se usa cuando el email no existe, para tardar lo mismo y no
// revelar qué emails tienen cuenta.
var hashFalso = func() string {
	h, _ := hashConSal("openmuni", []byte("openmuni-sal-fal"), iteracionesClave)
	return h
}

// validarClaveNueva aplica la política de contraseñas.
func validarClaveNueva(clave, email, nombre string) error {
	n := utf8.RuneCountInString(clave)
	if n < MinLargoClave || n > maxLargoClave {
		return dominio.ErrInvalido("clave_debil", "clave", fmt.Sprintf("la contraseña tiene que tener entre %d y %d caracteres", MinLargoClave, maxLargoClave),
			"Usá una frase fácil de recordar y difícil de adivinar, por ejemplo cuatro palabras separadas por espacios.")
	}
	p := dominio.Plegar(clave)
	usuario, _, _ := strings.Cut(strings.ToLower(email), "@")
	if strings.TrimSpace(clave) == "" || (usuario != "" && strings.Contains(p, dominio.Plegar(usuario))) ||
		slices.Contains([]string{"1234567890", "contraseña", "contrasena", "password", "municipalidad", "qwertyuiop"}, p) {
		return dominio.ErrInvalido("clave_debil", "clave", "la contraseña es demasiado fácil de adivinar",
			"No uses tu email, tu nombre ni contraseñas comunes.")
	}
	return nil
}

// tokenNuevo genera un token de 256 bits y su huella.
func tokenNuevo(prefijo string) (token, huella string, err error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", "", err
	}
	token = prefijo + base64.RawURLEncoding.EncodeToString(b)
	return token, huellaToken(token), nil
}

func huellaToken(token string) string {
	h := sha256.Sum256([]byte("openmuni-token\n" + token))
	return hex.EncodeToString(h[:])
}

// Prefijos de los tokens: ayudan a reconocerlos si se filtran (escáneres de
// secretos) y a no confundir uno de sesión con uno de servicio.
const (
	prefijoTokenPanel     = "omp_"
	prefijoTokenAsistente = "oma_"
	prefijoTokenServicio  = "oms_"
)

// ---- Usuarios ----

// RolArea es un rol en un área (TodasLasAreas para todas).
type RolArea struct {
	Area string `json:"area"`
	Rol  string `json:"rol"`
}

// Usuario del municipio (sin el hash de la contraseña).
type Usuario struct {
	ID               int64     `json:"id"`
	Email            string    `json:"email"`
	Nombre           string    `json:"nombre"`
	Roles            []RolArea `json:"roles"`
	Cuadrilla        string    `json:"cuadrilla,omitempty"`
	Activo           bool      `json:"activo"`
	DebeCambiarClave bool      `json:"debe_cambiar_clave,omitempty"`
	UltimoIngreso    string    `json:"ultimo_ingreso,omitempty"`
	BloqueadoHasta   string    `json:"bloqueado_hasta,omitempty"`
	Creado           string    `json:"creado"`
}

// NuevoUsuario son los datos de alta (o de cambio, sin Clave).
type NuevoUsuario struct {
	Email     string    `json:"email"`
	Nombre    string    `json:"nombre"`
	Clave     string    `json:"clave,omitempty"`
	Roles     []RolArea `json:"roles"`
	Cuadrilla string    `json:"cuadrilla,omitempty"`
	// DebeCambiarClave obliga a cambiarla en el primer ingreso (alta por un
	// administrador con una clave temporal).
	DebeCambiarClave bool `json:"debe_cambiar_clave,omitempty"`
}

// normalizar valida email, nombre, roles y áreas contra el organismo.
func (s *Store) normalizarUsuario(ctx context.Context, c consultor, n NuevoUsuario) (NuevoUsuario, error) {
	var err error
	if n.Email, err = dominio.NormalizarEmail("email", n.Email); err != nil {
		return n, err
	}
	if n.Email == "" {
		return n, dominio.ErrInvalido("dato_faltante", "email", "falta el email", "El email institucional es el usuario para ingresar.")
	}
	n.Email = strings.ToLower(n.Email)
	if n.Nombre, err = dominio.Linea("nombre", n.Nombre, true, dominio.MaxNombre); err != nil {
		return n, err
	}
	if len(n.Roles) == 0 {
		return n, dominio.ErrInvalido("dato_faltante", "roles", "el usuario no tiene ningún rol",
			"Dale al menos un rol en un área (por ejemplo operador en Alumbrado).")
	}
	if len(n.Roles) > 30 {
		return n, dominio.ErrInvalido("demasiados_roles", "roles", "demasiados roles", "Usá el área * para todas.")
	}
	areas, err := areasValidas(ctx, c)
	if err != nil {
		return n, err
	}
	vistos := map[string]bool{}
	var roles []RolArea
	for _, r := range n.Roles {
		if !slices.Contains(Roles, r.Rol) {
			return n, dominio.ErrInvalido("rol_invalido", "roles", fmt.Sprintf("el rol %q no existe", r.Rol),
				"Usá administrador, jefe_area, operador, cuadrilla o consulta.")
		}
		area := strings.TrimSpace(r.Area)
		if r.Rol == RolAdministrador && area != TodasLasAreas {
			return n, dominio.ErrInvalido("rol_invalido", "roles", "el rol administrador vale para todas las áreas",
				"Para el administrador usá el área *.")
		}
		if area != TodasLasAreas {
			canon, ok := areas[dominio.Plegar(area)]
			if !ok {
				return n, dominio.ErrInvalido("area_inexistente", "roles", fmt.Sprintf("el área %q no existe en el organismo", area),
					"Usá un área de las categorías, trámites, cuadrillas u oficinas, o * para todas.")
			}
			area = canon
		}
		if vistos[area] {
			return n, dominio.ErrInvalido("area_repetida", "roles", "el área "+area+" está dos veces", "Dejá un solo rol por área.")
		}
		vistos[area] = true
		roles = append(roles, RolArea{Area: area, Rol: r.Rol})
	}
	n.Roles = roles
	n.Cuadrilla = strings.TrimSpace(n.Cuadrilla)
	tieneCuadrilla := slices.ContainsFunc(roles, func(r RolArea) bool { return r.Rol == RolCuadrilla })
	if tieneCuadrilla && n.Cuadrilla == "" {
		return n, dominio.ErrInvalido("dato_faltante", "cuadrilla", "el rol cuadrilla necesita la cuadrilla",
			"Elegí la cuadrilla de la que forma parte.")
	}
	if n.Cuadrilla != "" {
		var area sql.NullString
		if err := c.QueryRowContext(ctx, `SELECT area FROM cuadrillas WHERE id=?`, n.Cuadrilla).Scan(&area); errors.Is(err, sql.ErrNoRows) {
			return n, dominio.ErrInvalido("cuadrilla_inexistente", "cuadrilla", fmt.Sprintf("no existe la cuadrilla %q", n.Cuadrilla),
				"Elegí una cuadrilla del listado.")
		} else if err != nil {
			return n, err
		}
	}
	return n, nil
}

func faltaUsuario() error {
	return dominio.ErrFaltante("usuario_inexistente", "no existe ese usuario", "Revisá el listado de usuarios.")
}

// CrearUsuario da de alta a una persona (solo administrador). La clave es
// temporal si DebeCambiarClave.
func (s *Store) CrearUsuario(ctx context.Context, a Actor, n NuevoUsuario) (Usuario, error) {
	if err := a.exigir(PermUsuarios, ""); err != nil {
		return Usuario{}, err
	}
	n, err := s.normalizarUsuario(ctx, s.db, n)
	if err != nil {
		return Usuario{}, err
	}
	if err := validarClaveNueva(n.Clave, n.Email, n.Nombre); err != nil {
		return Usuario{}, err
	}
	h, err := hashClave(n.Clave)
	if err != nil {
		return Usuario{}, err
	}
	var u Usuario
	err = s.escribir(ctx, func(tx *sql.Tx) error {
		var x int
		if err := tx.QueryRowContext(ctx, `SELECT 1 FROM usuarios WHERE email=?`, n.Email).Scan(&x); err == nil {
			return dominio.ErrConflicto("usuario_existente", "ya hay un usuario con ese email", "Buscalo en el listado y modificalo.")
		} else if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		ahora := s.marcaTiempo()
		res, err := tx.ExecContext(ctx, `INSERT INTO usuarios(email,nombre,clave_hash,cuadrilla_id,debe_cambiar_clave,creado,actualizado)
			VALUES(?,?,?,?,?,?,?)`, n.Email, n.Nombre, h, nulo(n.Cuadrilla), n.DebeCambiarClave, ahora, ahora)
		if err != nil {
			return err
		}
		id, _ := res.LastInsertId()
		if err := guardarRoles(ctx, tx, id, n.Roles); err != nil {
			return err
		}
		if u, err = leerUsuario(ctx, tx, id); err != nil {
			return err
		}
		return s.auditar(ctx, tx, a, "crear_usuario", "usuario", textoID(id), "", nil, resumenUsuario(u))
	})
	return u, err
}

func guardarRoles(ctx context.Context, tx *sql.Tx, id int64, roles []RolArea) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM usuario_areas WHERE usuario_id=?`, id); err != nil {
		return err
	}
	for _, r := range roles {
		if _, err := tx.ExecContext(ctx, `INSERT INTO usuario_areas(usuario_id,area,rol) VALUES(?,?,?)`, id, r.Area, r.Rol); err != nil {
			return err
		}
	}
	return nil
}

func resumenUsuario(u Usuario) map[string]any {
	return map[string]any{"email": u.Email, "nombre": u.Nombre, "roles": u.Roles, "cuadrilla": u.Cuadrilla, "activo": u.Activo}
}

// ModificarUsuario cambia nombre, roles, cuadrilla y si está activo (solo
// administrador). Desactivar cierra sus sesiones. Un administrador no se
// puede sacar a sí mismo el rol ni desactivarse (quedaría sin nadie).
func (s *Store) ModificarUsuario(ctx context.Context, a Actor, id int64, n NuevoUsuario, activo bool) (Usuario, error) {
	if err := a.exigir(PermUsuarios, ""); err != nil {
		return Usuario{}, err
	}
	var u Usuario
	err := s.escribir(ctx, func(tx *sql.Tx) error {
		antes, err := leerUsuario(ctx, tx, id)
		if err != nil {
			return err
		}
		n.Email = antes.Email
		if n, err = s.normalizarUsuario(ctx, tx, n); err != nil {
			return err
		}
		if a.Tipo == ActorUsuario && a.ID == id {
			sigue := slices.Contains(n.Roles, RolArea{Area: TodasLasAreas, Rol: RolAdministrador})
			if !activo || !sigue {
				return dominio.ErrRegla("autobaja", "roles", "no podés sacarte el rol de administrador ni desactivarte",
					"Pedile a otro administrador que lo haga.")
			}
		}
		if _, err := tx.ExecContext(ctx, `UPDATE usuarios SET nombre=?, cuadrilla_id=?, activo=?, actualizado=? WHERE id=?`,
			n.Nombre, nulo(n.Cuadrilla), activo, s.marcaTiempo(), id); err != nil {
			return err
		}
		if err := guardarRoles(ctx, tx, id, n.Roles); err != nil {
			return err
		}
		if !activo {
			if err := cerrarSesionesDe(ctx, tx, id, s.marcaTiempo()); err != nil {
				return err
			}
		}
		if err := quedaAdministrador(ctx, tx); err != nil {
			return err
		}
		if u, err = leerUsuario(ctx, tx, id); err != nil {
			return err
		}
		return s.auditar(ctx, tx, a, "modificar_usuario", "usuario", textoID(id), "", resumenUsuario(antes), resumenUsuario(u))
	})
	return u, err
}

// quedaAdministrador evita dejar el organismo sin ningún administrador activo.
func quedaAdministrador(ctx context.Context, tx *sql.Tx) error {
	var n int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM usuarios u JOIN usuario_areas r ON r.usuario_id=u.id
		WHERE u.activo=1 AND r.area='*' AND r.rol=?`, RolAdministrador).Scan(&n); err != nil {
		return err
	}
	if n == 0 {
		return dominio.ErrRegla("sin_administrador", "roles", "el organismo quedaría sin ningún administrador activo",
			"Antes nombrá a otra persona como administrador.")
	}
	return nil
}

// RestablecerClave pone una clave temporal (solo administrador): la persona
// la tiene que cambiar al entrar. Cierra sus sesiones y desbloquea la cuenta.
func (s *Store) RestablecerClave(ctx context.Context, a Actor, id int64, temporal string) error {
	if err := a.exigir(PermUsuarios, ""); err != nil {
		return err
	}
	return s.escribir(ctx, func(tx *sql.Tx) error {
		u, err := leerUsuario(ctx, tx, id)
		if err != nil {
			return err
		}
		if err := validarClaveNueva(temporal, u.Email, u.Nombre); err != nil {
			return err
		}
		h, err := hashClave(temporal)
		if err != nil {
			return err
		}
		ahora := s.marcaTiempo()
		if _, err := tx.ExecContext(ctx, `UPDATE usuarios SET clave_hash=?, debe_cambiar_clave=1, intentos_fallidos=0, bloqueado_hasta=NULL,
			actualizado=? WHERE id=?`, h, ahora, id); err != nil {
			return err
		}
		if err := cerrarSesionesDe(ctx, tx, id, ahora); err != nil {
			return err
		}
		return s.auditar(ctx, tx, a, "restablecer_clave", "usuario", textoID(id), "", nil, map[string]any{"email": u.Email})
	})
}

// CambiarClave: la persona cambia su propia contraseña con la actual. Cierra
// sus otras sesiones del panel y todas las del asistente.
func (s *Store) CambiarClave(ctx context.Context, a Actor, actual, nueva string) error {
	if a.Tipo != ActorUsuario {
		return dominio.ErrProhibido("sin_permiso", "solo una persona puede cambiar su contraseña", "")
	}
	return s.escribir(ctx, func(tx *sql.Tx) error {
		var h, email, nombre string
		if err := tx.QueryRowContext(ctx, `SELECT clave_hash, email, nombre FROM usuarios WHERE id=? AND activo=1`, a.ID).Scan(&h, &email, &nombre); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return faltaUsuario()
			}
			return err
		}
		if ok, _ := verificarClave(actual, h); !ok {
			return dominio.ErrInvalido("clave_incorrecta", "actual", "la contraseña actual no es correcta", "Escribila de nuevo.")
		}
		if actual == nueva {
			return dominio.ErrInvalido("clave_repetida", "clave", "la contraseña nueva es igual a la anterior", "Elegí una distinta.")
		}
		if err := validarClaveNueva(nueva, email, nombre); err != nil {
			return err
		}
		nh, err := hashClave(nueva)
		if err != nil {
			return err
		}
		ahora := s.marcaTiempo()
		if _, err := tx.ExecContext(ctx, `UPDATE usuarios SET clave_hash=?, debe_cambiar_clave=0, actualizado=? WHERE id=?`, nh, ahora, a.ID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE sesiones SET cerrada=? WHERE usuario_id=? AND cerrada IS NULL AND huella<>?`,
			ahora, a.ID, a.sesion); err != nil {
			return err
		}
		return s.auditar(ctx, tx, a, "cambiar_clave", "usuario", textoID(a.ID), "", nil, nil)
	})
}

func cerrarSesionesDe(ctx context.Context, tx *sql.Tx, id int64, ahora string) error {
	_, err := tx.ExecContext(ctx, `UPDATE sesiones SET cerrada=? WHERE usuario_id=? AND cerrada IS NULL`, ahora, id)
	return err
}

func leerUsuario(ctx context.Context, c consultor, id int64) (Usuario, error) {
	l, err := listarUsuarios(ctx, c, `u.id=?`, id)
	if err != nil {
		return Usuario{}, err
	}
	if len(l) == 0 {
		return Usuario{}, faltaUsuario()
	}
	return l[0], nil
}

func listarUsuarios(ctx context.Context, c consultor, filtro string, args ...any) ([]Usuario, error) {
	rows, err := c.QueryContext(ctx, `SELECT u.id,u.email,u.nombre,COALESCE(u.cuadrilla_id,''),u.activo,u.debe_cambiar_clave,
		COALESCE(u.ultimo_ingreso,''),COALESCE(u.bloqueado_hasta,''),u.creado,
		COALESCE((SELECT json_group_array(json_object('area',r.area,'rol',r.rol)) FROM usuario_areas r WHERE r.usuario_id=u.id),'[]')
		FROM usuarios u WHERE `+filtro+` ORDER BY u.activo DESC, u.nombre`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Usuario{}
	for rows.Next() {
		var u Usuario
		var roles string
		if err := rows.Scan(&u.ID, &u.Email, &u.Nombre, &u.Cuadrilla, &u.Activo, &u.DebeCambiarClave, &u.UltimoIngreso, &u.BloqueadoHasta,
			&u.Creado, &roles); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(roles), &u.Roles)
		slices.SortFunc(u.Roles, func(a, b RolArea) int { return strings.Compare(a.Area, b.Area) })
		out = append(out, u)
	}
	return out, rows.Err()
}

// ListarUsuarios (solo administrador).
func (s *Store) ListarUsuarios(ctx context.Context, a Actor) ([]Usuario, error) {
	if err := a.exigir(PermUsuarios, ""); err != nil {
		return nil, err
	}
	return listarUsuarios(ctx, s.db, `1=1`)
}

// Responsables lista las personas activas que pueden atender casos del área
// (para asignar un responsable).
func (s *Store) Responsables(ctx context.Context, a Actor, area string) ([]Usuario, error) {
	if err := a.exigir(PermVer, area); err != nil {
		return nil, err
	}
	l, err := listarUsuarios(ctx, s.db, `u.activo=1`)
	if err != nil {
		return nil, err
	}
	out := []Usuario{}
	for _, u := range l {
		if actorDeUsuario(u).Puede(PermGestionar, area) {
			out = append(out, u)
		}
	}
	return out, nil
}

func actorDeUsuario(u Usuario) Actor {
	a := Actor{Tipo: ActorUsuario, ID: u.ID, Nombre: u.Nombre, Email: u.Email, Roles: map[string]string{}, Cuadrilla: u.Cuadrilla,
		DebeCambiarClave: u.DebeCambiarClave}
	for _, r := range u.Roles {
		a.Roles[r.Area] = r.Rol
	}
	return a
}

// HayAdministrador dice si ya existe algún administrador activo (para el
// alta del primero por comando).
func (s *Store) HayAdministrador(ctx context.Context) (bool, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM usuarios u JOIN usuario_areas r ON r.usuario_id=u.id
		WHERE u.activo=1 AND r.area='*' AND r.rol=?`, RolAdministrador).Scan(&n)
	return n > 0, err
}

// CrearAdministrador da de alta un administrador desde la línea de comandos
// (openmuni-plataforma -crear-admin). Queda en la auditoría como hecho por
// el sistema.
func (s *Store) CrearAdministrador(ctx context.Context, email, nombre, clave string) (Usuario, error) {
	return s.CrearUsuario(ctx, ActorSistemaInterno("línea de comandos"), NuevoUsuario{Email: email, Nombre: nombre, Clave: clave,
		Roles: []RolArea{{Area: TodasLasAreas, Rol: RolAdministrador}}})
}

// ---- Ingreso y sesiones ----

var errIngreso = dominio.ErrInvalido("ingreso_invalido", "clave", "el email o la contraseña no son correctos",
	"Revisá los dos. Después de 5 intentos fallidos la cuenta se bloquea 15 minutos.")

// Ingresar verifica email y contraseña y abre una sesión del panel. No dice
// si el email existe. Cinco intentos fallidos bloquean la cuenta 15 minutos.
func (s *Store) Ingresar(ctx context.Context, email, clave, ip string) (token string, a Actor, err error) {
	email = strings.ToLower(strings.TrimSpace(email))
	if email == "" || clave == "" || len(email) > 254 || len(clave) > maxLargoClave {
		return "", a, errIngreso
	}
	var id int64
	var h, bloqueado string
	var activo bool
	err = s.db.QueryRowContext(ctx, `SELECT id, clave_hash, activo, COALESCE(bloqueado_hasta,'') FROM usuarios WHERE email=?`, email).
		Scan(&id, &h, &activo, &bloqueado)
	if errors.Is(err, sql.ErrNoRows) {
		verificarClave(clave, hashFalso())
		return "", a, errIngreso
	}
	if err != nil {
		return "", a, err
	}
	ahora := s.ahora()
	if bloqueado != "" && utc(ahora) < bloqueado {
		return "", a, dominio.ErrLimite("la cuenta está bloqueada por varios intentos fallidos",
			"Esperá 15 minutos o pedile a un administrador que restablezca la contraseña.")
	}
	ok, viejo := verificarClave(clave, h)
	if !ok || !activo {
		err := s.escribir(ctx, func(tx *sql.Tx) error {
			if _, err := tx.ExecContext(ctx, `UPDATE usuarios SET intentos_fallidos=intentos_fallidos+1,
				bloqueado_hasta=CASE WHEN intentos_fallidos+1 >= ? THEN ? ELSE bloqueado_hasta END WHERE id=?`,
				maxIntentosIngreso, utc(ahora.Add(bloqueoIngreso)), id); err != nil {
				return err
			}
			return s.auditar(ctx, tx, Actor{Tipo: ActorUsuario, ID: id, Nombre: email, Canal: CanalAuditPanel, IP: ip},
				"ingreso_fallido", "usuario", textoID(id), "", nil, nil)
		})
		if err != nil {
			return "", a, err
		}
		return "", a, errIngreso
	}
	var nuevoHash string
	if viejo {
		nuevoHash, _ = hashClave(clave)
	}
	err = s.escribir(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `UPDATE usuarios SET intentos_fallidos=0, bloqueado_hasta=NULL, ultimo_ingreso=?,
			clave_hash=CASE WHEN ?<>'' THEN ? ELSE clave_hash END WHERE id=?`, s.marcaTiempo(), nuevoHash, nuevoHash, id); err != nil {
			return err
		}
		var huella string
		token, huella, err = tokenNuevo(prefijoTokenPanel)
		if err != nil {
			return err
		}
		if err := s.guardarSesion(ctx, tx, huella, id, SesionPanel, "", ip, ahora.Add(VidaSesionPanel)); err != nil {
			return err
		}
		u, err := leerUsuario(ctx, tx, id)
		if err != nil {
			return err
		}
		a = actorDeUsuario(u)
		a.Canal, a.IP, a.sesion = CanalAuditPanel, ip, huella
		return s.auditar(ctx, tx, a, "ingreso", "usuario", textoID(id), "", nil, nil)
	})
	return token, a, err
}

func (s *Store) guardarSesion(ctx context.Context, tx *sql.Tx, huella string, usuario int64, tipo, nombre, ip string, vence time.Time) error {
	ahora := utc(s.ahora())
	_, err := tx.ExecContext(ctx, `INSERT INTO sesiones(huella,usuario_id,tipo,nombre,creada,ultimo_uso,vence,ip) VALUES(?,?,?,?,?,?,?,?)`,
		huella, usuario, tipo, nombre, ahora, ahora, utc(vence), recortar(ip, 64))
	if err != nil {
		return err
	}
	// Limpieza: sesiones vencidas o cerradas hace más de 30 días.
	_, err = tx.ExecContext(ctx, `DELETE FROM sesiones WHERE vence < ? OR cerrada < ?`,
		utc(s.ahora().AddDate(0, 0, -30)), utc(s.ahora().AddDate(0, 0, -30)))
	return err
}

var errSesion = dominio.ErrInvalido("sesion_invalida", "", "la sesión venció o no es válida", "Volvé a ingresar.")

// ResolverSesion devuelve el actor de un token de sesión vigente del tipo
// dado. Una sesión del panel se cierra después de una hora sin uso.
func (s *Store) ResolverSesion(ctx context.Context, token, tipo string) (Actor, error) {
	if token == "" || len(token) > 200 {
		return Actor{}, errSesion
	}
	huella := huellaToken(token)
	var id int64
	var t, ultimo, vence string
	var cerrada sql.NullString
	err := s.db.QueryRowContext(ctx, `SELECT usuario_id, tipo, ultimo_uso, vence, cerrada FROM sesiones WHERE huella=?`, huella).
		Scan(&id, &t, &ultimo, &vence, &cerrada)
	if errors.Is(err, sql.ErrNoRows) {
		return Actor{}, errSesion
	}
	if err != nil {
		return Actor{}, err
	}
	ahora := s.ahora()
	if t != tipo || cerrada.Valid || utc(ahora) >= vence {
		return Actor{}, errSesion
	}
	if tipo == SesionPanel && ultimo < utc(ahora.Add(-InactividadPanel)) {
		_, _ = s.db.ExecContext(ctx, `UPDATE sesiones SET cerrada=? WHERE huella=?`, utc(ahora), huella)
		return Actor{}, errSesion
	}
	u, err := leerUsuario(ctx, s.db, id)
	if err != nil || !u.Activo {
		return Actor{}, errSesion
	}
	if ultimo < utc(ahora.Add(-refrescoUso)) {
		_, _ = s.db.ExecContext(ctx, `UPDATE sesiones SET ultimo_uso=? WHERE huella=?`, utc(ahora), huella)
	}
	a := actorDeUsuario(u)
	a.sesion = huella
	return a, nil
}

// CerrarSesion cierra la sesión del token (salir del panel).
func (s *Store) CerrarSesion(ctx context.Context, a Actor) error {
	if a.sesion == "" {
		return nil
	}
	return s.escribir(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `UPDATE sesiones SET cerrada=? WHERE huella=? AND cerrada IS NULL`, utc(s.ahora()), a.sesion); err != nil {
			return err
		}
		return s.auditar(ctx, tx, a, "salida", "usuario", textoID(a.ID), "", nil, nil)
	})
}

// AccesoAsistente es un acceso del asistente de IA de una persona al MCP de
// gestión (Bearer). El token se muestra una sola vez.
type AccesoAsistente struct {
	ID     string `json:"id"` // primeros caracteres de la huella
	Nombre string `json:"nombre"`
	Creada string `json:"creada"`
	Vence  string `json:"vence"`
	Ultimo string `json:"ultimo_uso"`
	Token  string `json:"token,omitempty"`
}

// CrearAccesoAsistente da a la persona un token para conectar su asistente
// al MCP de gestión, con sus mismos permisos. Como mucho cinco vigentes.
func (s *Store) CrearAccesoAsistente(ctx context.Context, a Actor, nombre string, dias int) (AccesoAsistente, error) {
	var out AccesoAsistente
	if a.Tipo != ActorUsuario {
		return out, dominio.ErrProhibido("sin_permiso", "solo una persona puede conectar su asistente", "")
	}
	nombre, err := dominio.Linea("nombre", nombre, false, 60)
	if err != nil {
		return out, err
	}
	nombre = siVacio(nombre, "Asistente")
	vida := VidaSesionAsistente
	if dias > 0 {
		vida = min(time.Duration(dias)*24*time.Hour, MaxVidaAsistente)
	}
	err = s.escribir(ctx, func(tx *sql.Tx) error {
		var n int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM sesiones WHERE usuario_id=? AND tipo=? AND cerrada IS NULL AND vence > ?`,
			a.ID, SesionAsistente, utc(s.ahora())).Scan(&n); err != nil {
			return err
		}
		if n >= maxSesionesAsistente {
			return dominio.ErrRegla("demasiados_accesos", "", "ya tenés 5 asistentes conectados", "Revocá uno que no uses antes de crear otro.")
		}
		tok, huella, err := tokenNuevo(prefijoTokenAsistente)
		if err != nil {
			return err
		}
		vence := s.ahora().Add(vida)
		if err := s.guardarSesion(ctx, tx, huella, a.ID, SesionAsistente, nombre, a.IP, vence); err != nil {
			return err
		}
		out = AccesoAsistente{ID: huella[:12], Nombre: nombre, Creada: s.marcaTiempo(), Vence: vence.Format(time.RFC3339), Token: tok}
		return s.auditar(ctx, tx, a, "crear_acceso_asistente", "usuario", textoID(a.ID), "", nil, map[string]any{"acceso": nombre, "vence": out.Vence})
	})
	return out, err
}

// AccesosAsistente lista los accesos vigentes de la persona (sin tokens).
func (s *Store) AccesosAsistente(ctx context.Context, a Actor) ([]AccesoAsistente, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT huella,nombre,creada,vence,ultimo_uso FROM sesiones
		WHERE usuario_id=? AND tipo=? AND cerrada IS NULL AND vence > ? ORDER BY creada DESC`, a.ID, SesionAsistente, utc(s.ahora()))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []AccesoAsistente{}
	for rows.Next() {
		var x AccesoAsistente
		if err := rows.Scan(&x.ID, &x.Nombre, &x.Creada, &x.Vence, &x.Ultimo); err != nil {
			return nil, err
		}
		x.ID = x.ID[:12]
		out = append(out, x)
	}
	return out, rows.Err()
}

// RevocarAccesoAsistente cierra uno de los accesos de la persona.
func (s *Store) RevocarAccesoAsistente(ctx context.Context, a Actor, id string) error {
	if len(id) != 12 || strings.Trim(id, "0123456789abcdef") != "" {
		return dominio.ErrFaltante("acceso_inexistente", "no existe ese acceso", "")
	}
	return s.escribir(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE sesiones SET cerrada=? WHERE usuario_id=? AND tipo=? AND substr(huella,1,12)=? AND cerrada IS NULL`,
			utc(s.ahora()), a.ID, SesionAsistente, id)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return dominio.ErrFaltante("acceso_inexistente", "no existe ese acceso", "")
		}
		return s.auditar(ctx, tx, a, "revocar_acceso_asistente", "usuario", textoID(a.ID), "", nil, map[string]any{"acceso": id})
	})
}

// ---- Tokens de servicio (integraciones) ----

// TokenServicio es una integración con permisos acotados.
type TokenServicio struct {
	ID       int64     `json:"id"`
	Nombre   string    `json:"nombre"`
	Permisos []Permiso `json:"permisos"`
	Areas    []string  `json:"areas"`
	Creado   string    `json:"creado"`
	Vence    string    `json:"vence,omitempty"`
	Revocado string    `json:"revocado,omitempty"`
	Ultimo   string    `json:"ultimo_uso,omitempty"`
	Token    string    `json:"token,omitempty"` // solo al crearlo
}

// CrearTokenServicio crea un token para una integración (solo
// administrador). Nunca puede administrar usuarios ni leer la auditoría.
func (s *Store) CrearTokenServicio(ctx context.Context, a Actor, nombre string, permisos []Permiso, areas []string, dias int) (TokenServicio, error) {
	var out TokenServicio
	if err := a.exigir(PermUsuarios, ""); err != nil {
		return out, err
	}
	nombre, err := dominio.ID("nombre", nombre, "")
	if err != nil {
		return out, err
	}
	if len(permisos) == 0 {
		return out, dominio.ErrInvalido("dato_faltante", "permisos", "el token no tiene permisos", "Elegí solo los que la integración necesita.")
	}
	for _, p := range permisos {
		if !slices.Contains(PermisosOperativos, p) {
			return out, dominio.ErrInvalido("permiso_invalido", "permisos", fmt.Sprintf("el permiso %q no existe o no se puede dar a una integración", p),
				"Los permisos de usuarios y auditoría son solo de personas.")
		}
	}
	permisos = slices.Compact(slices.Sorted(slices.Values(permisos)))
	err = s.escribir(ctx, func(tx *sql.Tx) error {
		validas, err := areasValidas(ctx, tx)
		if err != nil {
			return err
		}
		var canon []string
		for _, x := range areas {
			x = strings.TrimSpace(x)
			if x != TodasLasAreas {
				c, ok := validas[dominio.Plegar(x)]
				if !ok {
					return dominio.ErrInvalido("area_inexistente", "areas", fmt.Sprintf("el área %q no existe", x), "Usá áreas del organismo o *.")
				}
				x = c
			}
			if !slices.Contains(canon, x) {
				canon = append(canon, x)
			}
		}
		if len(canon) == 0 {
			return dominio.ErrInvalido("dato_faltante", "areas", "el token no tiene áreas", "Usá * para todas.")
		}
		tok, huella, err := tokenNuevo(prefijoTokenServicio)
		if err != nil {
			return err
		}
		var vence any
		if dias > 0 {
			vence = utc(s.ahora().AddDate(0, 0, dias))
		}
		pj, _ := json.Marshal(permisos)
		aj, _ := json.Marshal(canon)
		res, err := tx.ExecContext(ctx, `INSERT INTO tokens_servicio(nombre,huella,permisos,areas,creado,creado_por,vence) VALUES(?,?,?,?,?,?,?)`,
			nombre, huella, string(pj), string(aj), s.marcaTiempo(), nuloID(a), vence)
		if err != nil {
			if strings.Contains(err.Error(), "UNIQUE") {
				return dominio.ErrConflicto("token_existente", "ya hay un token con ese nombre", "Usá otro nombre o revocá el anterior.")
			}
			return err
		}
		id, _ := res.LastInsertId()
		out = TokenServicio{ID: id, Nombre: nombre, Permisos: permisos, Areas: canon, Creado: s.marcaTiempo(), Token: tok}
		if v, ok := vence.(string); ok {
			out.Vence = v
		}
		return s.auditar(ctx, tx, a, "crear_token_servicio", "token_servicio", textoID(id), "", nil,
			map[string]any{"nombre": nombre, "permisos": permisos, "areas": canon, "vence": out.Vence})
	})
	return out, err
}

// ListarTokensServicio (solo administrador).
func (s *Store) ListarTokensServicio(ctx context.Context, a Actor) ([]TokenServicio, error) {
	if err := a.exigir(PermUsuarios, ""); err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id,nombre,permisos,areas,creado,COALESCE(vence,''),COALESCE(revocado,''),COALESCE(ultimo_uso,'')
		FROM tokens_servicio ORDER BY revocado IS NOT NULL, nombre`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []TokenServicio{}
	for rows.Next() {
		var t TokenServicio
		var p, ar string
		if err := rows.Scan(&t.ID, &t.Nombre, &p, &ar, &t.Creado, &t.Vence, &t.Revocado, &t.Ultimo); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(p), &t.Permisos)
		_ = json.Unmarshal([]byte(ar), &t.Areas)
		out = append(out, t)
	}
	return out, rows.Err()
}

// RevocarTokenServicio deja de aceptar el token (solo administrador).
func (s *Store) RevocarTokenServicio(ctx context.Context, a Actor, id int64) error {
	if err := a.exigir(PermUsuarios, ""); err != nil {
		return err
	}
	return s.escribir(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE tokens_servicio SET revocado=? WHERE id=? AND revocado IS NULL`, s.marcaTiempo(), id)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return dominio.ErrFaltante("token_inexistente", "no existe ese token o ya estaba revocado", "")
		}
		return s.auditar(ctx, tx, a, "revocar_token_servicio", "token_servicio", textoID(id), "", nil, nil)
	})
}

// ResolverTokenServicio devuelve el actor de un token de servicio vigente.
func (s *Store) ResolverTokenServicio(ctx context.Context, token string) (Actor, error) {
	if !strings.HasPrefix(token, prefijoTokenServicio) || len(token) > 200 {
		return Actor{}, errSesion
	}
	var t TokenServicio
	var p, ar string
	var vence, revocado, ultimo sql.NullString
	err := s.db.QueryRowContext(ctx, `SELECT id,nombre,permisos,areas,vence,revocado,ultimo_uso FROM tokens_servicio WHERE huella=?`,
		huellaToken(token)).Scan(&t.ID, &t.Nombre, &p, &ar, &vence, &revocado, &ultimo)
	if errors.Is(err, sql.ErrNoRows) {
		return Actor{}, errSesion
	}
	if err != nil {
		return Actor{}, err
	}
	ahora := utc(s.ahora())
	if revocado.Valid || (vence.Valid && ahora >= vence.String) {
		return Actor{}, errSesion
	}
	if ultimo.String < utc(s.ahora().Add(-refrescoUso)) {
		_, _ = s.db.ExecContext(ctx, `UPDATE tokens_servicio SET ultimo_uso=? WHERE id=?`, ahora, t.ID)
	}
	a := Actor{Tipo: ActorServicio, ID: t.ID, Nombre: "integración " + t.Nombre}
	_ = json.Unmarshal([]byte(p), &a.Permisos)
	_ = json.Unmarshal([]byte(ar), &a.Areas)
	return a, nil
}

// ActorClaveGestion es el actor de la clave compartida OPENMUNI_CLAVE_GESTION
// (header X-Api-Key): una integración heredada con los permisos operativos en
// todas las áreas. No sirve para el panel ni para administrar usuarios.
func ActorClaveGestion() Actor {
	return Actor{Tipo: ActorServicio, ID: 0, Nombre: "integración clave-gestion", Permisos: slices.Clone(PermisosOperativos),
		Areas: []string{TodasLasAreas}}
}

func nulo(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func nuloID(a Actor) any {
	if a.Tipo != ActorUsuario || a.ID == 0 {
		return nil
	}
	return a.ID
}
