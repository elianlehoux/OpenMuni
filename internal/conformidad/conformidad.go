// Package conformidad tiene la suite de CONTRATO del perfil MCP municipal:
// el mismo conjunto de pruebas corre de punta a punta por MCP, contra la URL
// de cualquier servidor que diga hablar el perfil (la plataforma propia, el
// adaptador sobre un sistema viejo o una implementación de terceros).
//
// Se usa de dos maneras:
//
//   - En pruebas de Go: ProbarContrato(t, urlMCP).
//   - Desde la terminal: cmd/openmuni-conformidad, que llama a Correr y
//     muestra OK, FALLA u OMITIDO por punto.
//
// Las escrituras (crear un reclamo, iniciar un trámite, reservar y cancelar
// un turno) cambian datos del organismo. Con Opciones.Escribir en false la
// suite prueba esas herramientas solo hasta la vista previa y con tokens
// inválidos, que no escriben nada.
package conformidad

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"openmuni/internal/perfil"
)

// Opciones de una corrida.
type Opciones struct {
	// Escribir habilita las escrituras reales. Sin esto no se crea nada.
	Escribir bool
	// Expediente y DNIExpediente son un expediente que el organismo ya tiene
	// y el DNI de su titular. Si el organismo permite iniciar trámites y
	// Escribir está activo, la suite crea uno propio y no hacen falta.
	Expediente, DNIExpediente string
	// HTTPClient para hablar con el servidor (por defecto, uno con timeout).
	HTTPClient *http.Client
	// TiempoPorPunto limita cada punto (por defecto 30 segundos).
	TiempoPorPunto time.Duration
}

// Estado de un punto del contrato.
type Estado string

// Estados posibles.
const (
	OK      Estado = "OK"
	Falla   Estado = "FALLA"
	Omitido Estado = "OMITIDO"
)

// Resultado de un punto del contrato.
type Resultado struct {
	Punto       string   `json:"punto"`
	Descripcion string   `json:"descripcion"`
	Estado      Estado   `json:"estado"`
	Detalles    []string `json:"detalles,omitempty"`
}

// ProbarContrato corre la suite completa (con escrituras) contra urlMCP y
// marca como error de t cada punto que falla.
func ProbarContrato(t testing.TB, urlMCP string) {
	t.Helper()
	ProbarContratoCon(t, urlMCP, Opciones{Escribir: true})
}

// ProbarContratoCon es ProbarContrato con opciones.
func ProbarContratoCon(t testing.TB, urlMCP string, op Opciones) {
	t.Helper()
	res, err := Correr(context.Background(), urlMCP, op)
	if err != nil {
		t.Fatalf("conformidad: %v", err)
	}
	for _, r := range res {
		switch r.Estado {
		case Falla:
			t.Errorf("FALLA %s (%s):\n  - %s", r.Punto, r.Descripcion, strings.Join(r.Detalles, "\n  - "))
		case Omitido:
			t.Logf("OMITIDO %s: %s", r.Punto, strings.Join(r.Detalles, "; "))
		default:
			t.Logf("OK %s", r.Punto)
		}
	}
}

// Correr conecta con el servidor MCP de urlMCP y prueba cada punto del
// contrato. Devuelve error solo si no se pudo conectar.
func Correr(ctx context.Context, urlMCP string, op Opciones) ([]Resultado, error) {
	if op.HTTPClient == nil {
		op.HTTPClient = &http.Client{Timeout: 30 * time.Second,
			Transport: conEspera{base: http.DefaultTransport, intentos: 4, maxEspera: 5 * time.Second}}
	}
	if op.TiempoPorPunto <= 0 {
		op.TiempoPorPunto = 30 * time.Second
	}
	cli := mcp.NewClient(&mcp.Implementation{Name: "openmuni-conformidad", Version: "1"}, nil)
	cs, err := cli.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: urlMCP, HTTPClient: op.HTTPClient,
		MaxRetries: -1, DisableStandaloneSSE: true}, nil)
	if err != nil {
		return nil, fmt.Errorf("no se pudo conectar con %s: %w", urlMCP, err)
	}
	defer cs.Close()

	s := &suite{cs: cs, op: op, caps: map[string]bool{}, url: urlMCP}
	var out []Resultado
	for _, p := range puntos {
		r := Resultado{Punto: p.nombre, Descripcion: p.descripcion, Estado: OK}
		if p.requiere != "" && !s.caps[p.requiere] {
			r.Estado, r.Detalles = Omitido, []string{"el organismo no ofrece " + p.requiere}
			out = append(out, r)
			continue
		}
		pctx, cancel := context.WithTimeout(ctx, op.TiempoPorPunto)
		pp := &punto{ctx: pctx, cs: cs}
		func() {
			defer func() {
				if v := recover(); v != nil {
					if _, ok := v.(detener); !ok {
						pp.errores = append(pp.errores, fmt.Sprintf("pánico: %v", v))
					}
				}
			}()
			p.correr(s, pp)
		}()
		cancel()
		switch {
		case len(pp.errores) > 0:
			r.Estado, r.Detalles = Falla, pp.errores
		case pp.omitido != "":
			r.Estado, r.Detalles = Omitido, []string{pp.omitido}
		default:
			r.Detalles = pp.notas
		}
		out = append(out, r)
	}
	return out, nil
}

// Fallas cuenta los puntos que fallaron.
func Fallas(rs []Resultado) int {
	n := 0
	for _, r := range rs {
		if r.Estado == Falla {
			n++
		}
	}
	return n
}

// ---- Infraestructura de cada punto ----

// suite guarda lo que un punto le deja a los siguientes.
type suite struct {
	cs   *mcp.ClientSession
	op   Opciones
	url  string          // dirección del MCP (los servicios HTTP cuelgan de la misma base)
	caps map[string]bool // grupos de herramientas publicados
	info perfil.Municipio
	// expediente propio (si se pudo iniciar un trámite) o el de Opciones.
	expediente, dniExpediente, claveExpediente string
	// reclamo creado en reclamos_escritura (solo con Escribir).
	reclamo, claveReclamo string
}

type punto struct {
	ctx     context.Context
	cs      *mcp.ClientSession
	errores []string
	notas   []string
	omitido string
}

// detener corta un punto después de un error fatal.
type detener struct{}

func (p *punto) Errorf(f string, a ...any) { p.errores = append(p.errores, fmt.Sprintf(f, a...)) }
func (p *punto) Fatalf(f string, a ...any) { p.Errorf(f, a...); panic(detener{}) }
func (p *punto) Notaf(f string, a ...any)  { p.notas = append(p.notas, fmt.Sprintf(f, a...)) }
func (p *punto) Omitir(motivo string)      { p.omitido = motivo; panic(detener{}) }

// llamar invoca una herramienta. Si out no es nil y la llamada no dio error,
// decodifica el contenido estructurado en out.
func (p *punto) llamar(nombre string, args map[string]any, out any) *mcp.CallToolResult {
	res, err := p.cs.CallTool(p.ctx, &mcp.CallToolParams{Name: nombre, Arguments: args})
	// Un servidor con límite de pedidos por IP (la plataforma lo tiene) puede
	// contestar 429: se espera y se reintenta, sin contarlo como falla.
	for espera := 250 * time.Millisecond; err != nil && demasiadosPedidos(err) && espera <= 8*time.Second; espera *= 2 {
		select {
		case <-p.ctx.Done():
		case <-time.After(espera):
			res, err = p.cs.CallTool(p.ctx, &mcp.CallToolParams{Name: nombre, Arguments: args})
		}
	}
	if err != nil {
		p.Fatalf("%s: error de protocolo: %v", nombre, err)
	}
	if out != nil && !res.IsError {
		b, _ := json.Marshal(res.StructuredContent)
		if err := json.Unmarshal(b, out); err != nil {
			p.Fatalf("%s: el contenido estructurado no tiene la forma del perfil: %v", nombre, err)
		}
	}
	return res
}

func demasiadosPedidos(err error) bool {
	m := err.Error()
	return strings.Contains(m, "Too Many Requests") || strings.Contains(m, "429")
}

// leerOK llama y exige que no haya error.
func (p *punto) leerOK(nombre string, args map[string]any, out any) {
	if res := p.llamar(nombre, args, out); res.IsError {
		p.Fatalf("%s %s: error inesperado: %s", nombre, compacto(args), textoDe(res))
	}
}

// errorEsperado exige que la llamada dé error con el formato del perfil
// ({error, codigo, campo, que_hacer}) y, si se indica, con ese código.
func (p *punto) errorEsperado(que string, res *mcp.CallToolResult, codigos ...string) perfil.ErrorHerramienta {
	var e perfil.ErrorHerramienta
	if !res.IsError {
		p.Errorf("%s: tendría que dar error y no lo dio", que)
		return e
	}
	b, _ := json.Marshal(res.StructuredContent)
	if res.StructuredContent == nil || json.Unmarshal(b, &e) != nil {
		p.Errorf("%s: el error no trae contenido estructurado {error, codigo, campo, que_hacer}: %s", que, textoDe(res))
		return e
	}
	if e.Error == "" || e.Codigo == "" || e.QueHacer == "" {
		p.Errorf("%s: al error le falta error, codigo o que_hacer: %s", que, b)
	}
	if len(codigos) > 0 && !slices.Contains(codigos, e.Codigo) {
		p.Errorf("%s: código %q, se esperaba %s", que, e.Codigo, strings.Join(codigos, " o "))
	}
	return e
}

// confirmacion es la parte común de la respuesta de una escritura.
type confirmacion struct {
	RequiereConfirmacion bool   `json:"requiere_confirmacion"`
	Resumen              string `json:"resumen"`
	TokenConfirmacion    string `json:"token_confirmacion"`
	VenceConfirmacion    string `json:"vence_confirmacion"`
	QueHacer             string `json:"que_hacer"`
}

// vistaPrevia hace la primera llamada de una escritura y exige un resumen con
// token, sin haber hecho nada.
func (p *punto) vistaPrevia(herramienta string, args map[string]any, hecho func(json.RawMessage) bool) confirmacion {
	var c confirmacion
	var crudo json.RawMessage
	res := p.llamar(herramienta, args, &crudo)
	if res.IsError {
		p.Fatalf("%s (vista previa): error inesperado: %s", herramienta, textoDe(res))
	}
	_ = json.Unmarshal(crudo, &c)
	if !c.RequiereConfirmacion || c.TokenConfirmacion == "" || c.Resumen == "" || c.QueHacer == "" {
		p.Fatalf("%s (vista previa): tiene que devolver requiere_confirmacion, resumen, que_hacer y token_confirmacion: %s", herramienta, crudo)
	}
	if hecho != nil && hecho(crudo) {
		p.Fatalf("%s (vista previa): sin token no tiene que ejecutar nada: %s", herramienta, crudo)
	}
	return c
}

func con(args map[string]any, extra map[string]any) map[string]any {
	out := make(map[string]any, len(args)+len(extra))
	for k, v := range args {
		out[k] = v
	}
	for k, v := range extra {
		out[k] = v
	}
	return out
}

func textoDe(res *mcp.CallToolResult) string {
	var b strings.Builder
	for _, c := range res.Content {
		if t, ok := c.(*mcp.TextContent); ok {
			b.WriteString(t.Text)
		}
	}
	return b.String()
}

func compacto(v any) string {
	b, _ := json.Marshal(v)
	if len(b) > 160 {
		return string(b[:160]) + "…"
	}
	return string(b)
}

// DNI de prueba: siempre con puntos al cargar, sin puntos al consultar.
const (
	dniPrueba       = "27.000.111"
	dniPruebaPlano  = "27000111"
	dniAjeno        = "11.111.111"
	nombrePrueba    = "Prueba de Conformidad"
	textoImposible  = "zzzqqq xyzzy"
	idInexistente   = "no-existe-xyz"
	numeroInexiste  = "NO-EXISTE-1"
	claveInventada  = "7KQ4-M2XP-9HTD"
	estadoCancelado = "cancelado"
)

var estadosReclamo = []string{"recibido", "asignado", "en_curso", "resuelto", "rechazado"}
