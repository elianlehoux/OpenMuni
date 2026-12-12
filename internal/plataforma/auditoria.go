package plataforma

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"time"
	"unicode"

	"openmuni/internal/dominio"
)

// Auditoría de solo agregar. Toda escritura de gestión deja una fila con
// quién (actor y canal), qué (acción, entidad y número), cuándo, desde qué IP
// y un resumen de antes y después, en la misma transacción que el cambio: si
// el cambio se deshace, la fila también. Cada fila guarda la huella de la
// anterior, así que borrar o editar una rompe la cadena (VerificarAuditoria).
// Los triggers de la migración impiden UPDATE y DELETE. Los datos personales
// del vecino (DNI, email, teléfono, nombre) se guardan enmascarados.

// operacion es una escritura de gestión auditada. Viaja en el contexto hasta
// Store.escribir, que dentro de la misma transacción: verifica el permiso
// (autorizar, con los datos ya bloqueados), lee el estado anterior, corre la
// escritura, agrega lo que haga falta (luego), lee el estado posterior y
// registra la fila de auditoría.
type operacion struct {
	actor     Actor
	accion    string
	entidad   string
	id        string
	area      string
	autorizar func(ctx context.Context, c consultor) error
	antes     func(ctx context.Context, c consultor) (any, error)
	luego     func(ctx context.Context, tx *sql.Tx) error
	despues   func(ctx context.Context, c consultor) (any, error)
	usada     bool
}

type claveOperacion struct{}

func conOperacion(ctx context.Context, op *operacion) context.Context {
	return context.WithValue(ctx, claveOperacion{}, op)
}

func operacionDe(ctx context.Context) *operacion {
	op, _ := ctx.Value(claveOperacion{}).(*operacion)
	return op
}

// correrOperacion es la parte de escribir que corresponde a una operación
// auditada (s.mu ya está tomado y tx abierta).
func (s *Store) correrOperacion(ctx context.Context, tx *sql.Tx, op *operacion, f func(tx *sql.Tx) error) error {
	if op.autorizar != nil {
		if err := op.autorizar(ctx, tx); err != nil {
			return err
		}
	}
	var antes, despues any
	var err error
	if op.antes != nil {
		if antes, err = op.antes(ctx, tx); err != nil {
			return err
		}
	}
	if err := f(tx); err != nil {
		return err
	}
	if op.luego != nil {
		if err := op.luego(ctx, tx); err != nil {
			return err
		}
	}
	if op.despues != nil {
		if despues, err = op.despues(ctx, tx); err != nil {
			return err
		}
	}
	return s.auditar(ctx, tx, op.actor, op.accion, op.entidad, op.id, op.area, antes, despues)
}

// hashInicial es el "anterior" de la primera fila.
var hashInicial = strings.Repeat("0", 64)

// auditar agrega una fila a la auditoría dentro de tx.
func (s *Store) auditar(ctx context.Context, tx *sql.Tx, a Actor, accion, entidad, id, area string, antes, despues any) error {
	fila := FilaAuditoria{
		Fecha: s.marcaTiempo(), ActorTipo: a.Tipo, ActorID: a.IDAuditoria(), ActorNombre: recortar(a.Nombre, 120),
		Canal: siVacio(a.Canal, CanalAuditAPI), Accion: accion, Entidad: entidad, EntidadID: id, Area: area,
		Antes: resumenAuditoria(antes), Despues: resumenAuditoria(despues), IP: recortar(a.IP, 64),
	}
	if fila.ActorTipo == "" {
		fila.ActorTipo = ActorSistema
	}
	err := tx.QueryRowContext(ctx, `SELECT hash FROM auditoria ORDER BY id DESC LIMIT 1`).Scan(&fila.HashAnterior)
	if errors.Is(err, sql.ErrNoRows) {
		fila.HashAnterior, err = hashInicial, nil
	}
	if err != nil {
		return err
	}
	fila.Hash = fila.calcularHash()
	_, err = tx.ExecContext(ctx, `INSERT INTO auditoria(fecha,actor_tipo,actor_id,actor_nombre,canal,accion,entidad,entidad_id,area,
		antes,despues,ip,hash_anterior,hash) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		fila.Fecha, fila.ActorTipo, fila.ActorID, fila.ActorNombre, fila.Canal, fila.Accion, fila.Entidad, fila.EntidadID, fila.Area,
		fila.Antes, fila.Despues, fila.IP, fila.HashAnterior, fila.Hash)
	return err
}

// FilaAuditoria es una entrada de la auditoría.
type FilaAuditoria struct {
	ID           int64  `json:"id"`
	Fecha        string `json:"fecha"`
	ActorTipo    string `json:"actor_tipo"`
	ActorID      string `json:"actor_id"`
	ActorNombre  string `json:"actor_nombre"`
	Canal        string `json:"canal"`
	Accion       string `json:"accion"`
	Entidad      string `json:"entidad"`
	EntidadID    string `json:"entidad_id"`
	Area         string `json:"area,omitempty"`
	Antes        string `json:"antes,omitempty"`
	Despues      string `json:"despues,omitempty"`
	IP           string `json:"ip,omitempty"`
	HashAnterior string `json:"hash_anterior"`
	Hash         string `json:"hash"`
}

// calcularHash: SHA-256 de la huella anterior y de todos los campos, con un
// separador que no puede aparecer en ellos.
func (f FilaAuditoria) calcularHash() string {
	h := sha256.New()
	for _, c := range []string{"openmuni-auditoria-v1", f.HashAnterior, f.Fecha, f.ActorTipo, f.ActorID, f.ActorNombre, f.Canal,
		f.Accion, f.Entidad, f.EntidadID, f.Area, f.Antes, f.Despues, f.IP} {
		h.Write([]byte(strings.ReplaceAll(c, "\x1f", " ")))
		h.Write([]byte{0x1f})
	}
	return hex.EncodeToString(h.Sum(nil))
}

// ---- Resumen enmascarado ----

var (
	reEmail   = regexp.MustCompile(`[A-Za-z0-9._%+\-]+@[A-Za-z0-9.\-]+\.[A-Za-z]{2,}`)
	reNumeros = regexp.MustCompile(`\b\d[\d.\- ]{5,13}\d\b`)
)

// EnmascararTexto tapa emails y números largos (DNI, teléfonos, CUIT) dentro
// de un texto libre.
func EnmascararTexto(t string) string {
	t = reEmail.ReplaceAllStringFunc(t, EnmascararDestino)
	return reNumeros.ReplaceAllStringFunc(t, func(m string) string {
		d := dominio.Digitos(m)
		if len(d) < 7 {
			return m
		}
		return strings.Repeat("*", len(d)-3) + d[len(d)-3:]
	})
}

// Iniciales deja solo las iniciales de un nombre ("Ana Pérez" → "A. P.").
func Iniciales(nombre string) string {
	var out []string
	for _, p := range strings.Fields(nombre) {
		r := []rune(p)
		if !unicode.IsLetter(r[0]) {
			continue
		}
		out = append(out, strings.ToUpper(string(r[0]))+".")
	}
	return strings.Join(out, " ")
}

// claves de los resúmenes que llevan datos del vecino.
var (
	clavesDocumento = map[string]bool{"dni": true, "cuit": true}
	clavesContacto  = map[string]bool{"email": true, "telefono": true, "destino": true}
	clavesNombre    = map[string]bool{"vecino": true, "titular": true, "solicitante": true}
	clavesTexto     = map[string]bool{"texto": true, "detalle": true, "descripcion": true, "respuesta": true, "nota": true,
		"notas": true, "motivo": true, "direccion": true}
)

// enmascararValor recorre un JSON genérico y tapa los datos personales.
func enmascararValor(clave string, v any) any {
	switch x := v.(type) {
	case map[string]any:
		for k, w := range x {
			x[k] = enmascararValor(k, w)
		}
		return x
	case []any:
		for i, w := range x {
			x[i] = enmascararValor(clave, w)
		}
		return x
	case string:
		switch {
		case clavesDocumento[clave]:
			return dominio.EnmascararDNI(x)
		case clavesContacto[clave]:
			if x == "" {
				return x
			}
			return EnmascararDestino(x)
		case clavesNombre[clave]:
			return Iniciales(x)
		case clavesTexto[clave]:
			return recortar(EnmascararTexto(x), 300)
		}
	}
	return v
}

// resumenAuditoria pasa un resumen a JSON con los datos personales tapados.
func resumenAuditoria(v any) string {
	if v == nil {
		return ""
	}
	b, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	var g any
	if err := json.Unmarshal(b, &g); err != nil {
		return ""
	}
	if s, ok := g.(string); ok {
		return recortar(EnmascararTexto(s), 300)
	}
	b, _ = json.Marshal(enmascararValor("", g))
	return string(b)
}

// ---- Consulta y verificación ----

// FiltroAuditoria acota la consulta de la auditoría.
type FiltroAuditoria struct {
	Entidad   string
	EntidadID string
	Actor     string // id de auditoría (u12, s3) o parte del nombre
	Accion    string
	Desde     string // AAAA-MM-DD
	Hasta     string // AAAA-MM-DD (inclusive)
	Pagina    int
	PorPagina int
}

// PaginaAuditoria es una página de la auditoría, de la más nueva a la más vieja.
type PaginaAuditoria struct {
	Filas   []FilaAuditoria `json:"filas"`
	Total   int             `json:"total"`
	Pagina  int             `json:"pagina"`
	Paginas int             `json:"paginas"`
}

// ListarAuditoria devuelve la auditoría filtrada (solo administrador).
func (s *Store) ListarAuditoria(ctx context.Context, a Actor, f FiltroAuditoria) (PaginaAuditoria, error) {
	out := PaginaAuditoria{Filas: []FilaAuditoria{}}
	if err := a.exigir(PermAuditoria, ""); err != nil {
		return out, err
	}
	cond, args := []string{"1=1"}, []any{}
	agregar := func(c string, v ...any) { cond = append(cond, c); args = append(args, v...) }
	for campo, valor := range map[string]string{"entidad": f.Entidad, "entidad_id": f.EntidadID, "accion": f.Accion} {
		v, err := dominio.Linea(campo, valor, false, dominio.MaxNombre)
		if err != nil {
			return out, err
		}
		if v != "" {
			agregar(campo+"=?", v)
		}
	}
	if v, err := dominio.Linea("actor", f.Actor, false, dominio.MaxNombre); err != nil {
		return out, err
	} else if v != "" {
		agregar("(actor_id=? OR actor_nombre LIKE ? ESCAPE '\\')", v, "%"+escaparLike(v)+"%")
	}
	d0, d1, err := s.rango(f.Desde, f.Hasta, 3650)
	if err != nil {
		return out, err
	}
	if !d0.IsZero() {
		agregar("fecha >= ?", d0.Format(time.RFC3339))
	}
	if !d1.IsZero() {
		agregar("fecha < ?", d1.Format(time.RFC3339))
	}
	where := strings.Join(cond, " AND ")
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM auditoria WHERE `+where, args...).Scan(&out.Total); err != nil {
		return out, err
	}
	pag := paginar(f.Pagina, f.PorPagina, out.Total)
	out.Pagina, out.Paginas = pag.pagina, pag.paginas
	rows, err := s.db.QueryContext(ctx, `SELECT id,fecha,actor_tipo,actor_id,actor_nombre,canal,accion,entidad,entidad_id,area,antes,despues,ip,
		hash_anterior,hash FROM auditoria WHERE `+where+` ORDER BY id DESC LIMIT ? OFFSET ?`, append(args, pag.limite, pag.desde)...)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var x FilaAuditoria
		if err := rows.Scan(&x.ID, &x.Fecha, &x.ActorTipo, &x.ActorID, &x.ActorNombre, &x.Canal, &x.Accion, &x.Entidad, &x.EntidadID,
			&x.Area, &x.Antes, &x.Despues, &x.IP, &x.HashAnterior, &x.Hash); err != nil {
			return out, err
		}
		out.Filas = append(out.Filas, x)
	}
	return out, rows.Err()
}

// VerificacionAuditoria es el resultado de recorrer la cadena.
type VerificacionAuditoria struct {
	Integra    bool   `json:"integra"`
	Filas      int    `json:"filas"`
	RotaEn     int64  `json:"rota_en,omitempty"`
	Detalle    string `json:"detalle"`
	UltimoHash string `json:"ultimo_hash,omitempty"`
}

// VerificarAuditoria recorre toda la cadena y dice si alguna fila se cambió,
// se borró o se insertó por fuera de la aplicación. Guardar UltimoHash fuera
// del servidor (por ejemplo, en el acta diaria) permite detectar además que
// se truncó el final.
func (s *Store) VerificarAuditoria(ctx context.Context, a Actor) (VerificacionAuditoria, error) {
	var v VerificacionAuditoria
	if err := a.exigir(PermAuditoria, ""); err != nil {
		return v, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id,fecha,actor_tipo,actor_id,actor_nombre,canal,accion,entidad,entidad_id,area,antes,despues,ip,
		hash_anterior,hash FROM auditoria ORDER BY id`)
	if err != nil {
		return v, err
	}
	defer rows.Close()
	anterior := hashInicial
	for rows.Next() {
		var x FilaAuditoria
		if err := rows.Scan(&x.ID, &x.Fecha, &x.ActorTipo, &x.ActorID, &x.ActorNombre, &x.Canal, &x.Accion, &x.Entidad, &x.EntidadID,
			&x.Area, &x.Antes, &x.Despues, &x.IP, &x.HashAnterior, &x.Hash); err != nil {
			return v, err
		}
		v.Filas++
		switch {
		case x.HashAnterior != anterior:
			v.RotaEn, v.Detalle = x.ID, "falta una fila o se reordenaron antes de esta"
		case x.calcularHash() != x.Hash:
			v.RotaEn, v.Detalle = x.ID, "esta fila se modificó después de escribirse"
		}
		if v.RotaEn != 0 {
			return v, rows.Err()
		}
		anterior = x.Hash
	}
	if err := rows.Err(); err != nil {
		return v, err
	}
	v.Integra, v.UltimoHash = true, anterior
	v.Detalle = "la cadena está completa y ninguna fila se modificó"
	if v.Filas == 0 {
		v.UltimoHash = ""
		v.Detalle = "la auditoría está vacía"
	}
	return v, nil
}

// escaparLike escapa los comodines de LIKE.
func escaparLike(v string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return r.Replace(v)
}
