package open311

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"openmuni/internal/dominio"
)

// Cliente habla con un servidor Open311 GeoReport v2 en JSON.
type Cliente struct {
	// Base es la URL de la API, por ejemplo https://muni.example/open311/v2.
	Base string
	// APIKey para las altas (puede quedar vacía si solo se lee).
	APIKey string
	// Jurisdiccion es el jurisdiction_id, si el servidor atiende varias.
	Jurisdiccion string
	// HTTP es el cliente a usar (con sus límites de tiempo y tamaño).
	HTTP *http.Client
}

// maxRespuestaCliente acota lo que se lee de una respuesta.
const maxRespuestaCliente = 4 << 20

// ErrRespuesta: el servidor contestó algo que no es Open311.
var ErrRespuesta = errors.New("la respuesta del servidor Open311 no tiene la forma esperada")

func (c *Cliente) url(ruta string, q url.Values) (string, error) {
	u, err := url.Parse(strings.TrimRight(c.Base, "/") + ruta)
	if err != nil {
		return "", err
	}
	if c.Jurisdiccion != "" {
		if q == nil {
			q = url.Values{}
		}
		q.Set("jurisdiction_id", c.Jurisdiccion)
	}
	if len(q) > 0 {
		u.RawQuery = q.Encode()
	}
	return u.String(), nil
}

// pedir hace el pedido y decodifica la respuesta en dst. Traduce los
// errores de Open311 a errores de dominio: 404 → no encontrado, 400 →
// dato inválido (con la descripción del servidor, recortada).
func (c *Cliente) pedir(ctx context.Context, metodo, ruta string, q url.Values, cuerpo url.Values, cabeceras map[string]string, dst any) error {
	u, err := c.url(ruta, q)
	if err != nil {
		return err
	}
	var body io.Reader
	if cuerpo != nil {
		body = strings.NewReader(cuerpo.Encode())
	}
	req, err := http.NewRequestWithContext(ctx, metodo, u, body)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	if cuerpo != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	for k, v := range cabeceras {
		req.Header.Set(k, v)
	}
	hc := c.HTTP
	if hc == nil {
		hc = http.DefaultClient
	}
	res, err := hc.Do(req)
	if err != nil {
		return fmt.Errorf("el servidor Open311 no respondió: %w", err)
	}
	defer res.Body.Close()
	b, err := io.ReadAll(io.LimitReader(res.Body, maxRespuestaCliente+1))
	if err != nil {
		return err
	}
	if len(b) > maxRespuestaCliente {
		return errors.New("la respuesta del servidor Open311 es demasiado grande")
	}
	if res.StatusCode >= 300 {
		desc := descripcionError(b)
		switch {
		case res.StatusCode == http.StatusNotFound:
			return dominio.ErrNoEncontrado
		case res.StatusCode == http.StatusTooManyRequests:
			return dominio.ErrLimite("el sistema de reclamos del municipio pide esperar", "Esperá unos minutos antes de volver a intentar.")
		case res.StatusCode == http.StatusBadRequest:
			return dominio.ErrInvalido("rechazado_open311", "", "el sistema de reclamos del municipio rechazó el pedido: "+desc,
				"Revisá los datos con el vecino (categoría, dirección, descripción) y volvé a intentar.")
		}
		return fmt.Errorf("el servidor Open311 contestó %d: %s", res.StatusCode, desc)
	}
	return decodificar(b, dst)
}

// decodificar lee una respuesta tolerando lo que hacen muchos servidores
// Open311 reales (y los ejemplos de la especificación): números en lugar de
// textos (service_request_id: 293944, zipcode: 94122), null en campos de
// texto y "true" como texto en metadata.
func decodificar(b []byte, dst any) error {
	dec := json.NewDecoder(bytes.NewReader(bytes.TrimSpace(b)))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return fmt.Errorf("%w: %v", ErrRespuesta, err)
	}
	limpio, err := json.Marshal(normalizar("", v))
	if err != nil {
		return err
	}
	if err := json.Unmarshal(limpio, dst); err != nil {
		return fmt.Errorf("%w: %v", ErrRespuesta, err)
	}
	return nil
}

// camposNumericos y camposLogicos son los únicos que no son texto.
var (
	camposNumericos = map[string]bool{"lat": true, "long": true, "code": true, "order": true}
	camposLogicos   = map[string]bool{"metadata": true, "variable": true, "required": true}
)

func normalizar(clave string, v any) any {
	switch x := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, w := range x {
			if w == nil {
				continue // null: el campo queda vacío
			}
			out[k] = normalizar(k, w)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, w := range x {
			out[i] = normalizar(clave, w)
		}
		return out
	case json.Number:
		if camposNumericos[clave] {
			return x
		}
		return x.String()
	case string:
		if camposLogicos[clave] {
			return strings.EqualFold(strings.TrimSpace(x), "true")
		}
		if camposNumericos[clave] {
			if strings.TrimSpace(x) == "" {
				return nil
			}
			return json.Number(strings.TrimSpace(x))
		}
		return x
	case bool:
		if camposLogicos[clave] {
			return x
		}
		if x {
			return "true"
		}
		return "false"
	}
	return v
}

// descripcionError saca la descripción de [{code, description}], recortada
// y sin caracteres de control (es texto de un tercero).
func descripcionError(b []byte) string {
	var es []Error
	if json.Unmarshal(b, &es) == nil && len(es) > 0 {
		return limpiar(es[0].Descripcion, 200)
	}
	return "sin detalle"
}

func limpiar(s string, n int) string {
	s = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return ' '
		}
		return r
	}, s)
	return recortar(strings.TrimSpace(s), n)
}

// Servicios lista los servicios (categorías de reclamo).
func (c *Cliente) Servicios(ctx context.Context) ([]Servicio, error) {
	var l []Servicio
	err := c.pedir(ctx, http.MethodGet, "/services.json", nil, nil, nil, &l)
	return l, err
}

// Pedido busca un pedido por número.
func (c *Cliente) Pedido(ctx context.Context, id string) (Pedido, error) {
	if !idValido.MatchString(id) {
		return Pedido{}, dominio.ErrNoEncontrado
	}
	var l []Pedido
	if err := c.pedir(ctx, http.MethodGet, "/requests/"+url.PathEscape(id)+".json", nil, nil, nil, &l); err != nil {
		return Pedido{}, err
	}
	if len(l) == 0 {
		return Pedido{}, dominio.ErrNoEncontrado
	}
	return l[0], nil
}

// Token resuelve el número de un pedido a partir del token de alta.
func (c *Cliente) Token(ctx context.Context, token string) (RespuestaToken, error) {
	if !idValido.MatchString(token) {
		return RespuestaToken{}, dominio.ErrNoEncontrado
	}
	var l []RespuestaToken
	if err := c.pedir(ctx, http.MethodGet, "/tokens/"+url.PathEscape(token)+".json", nil, nil, nil, &l); err != nil {
		return RespuestaToken{}, err
	}
	if len(l) == 0 {
		return RespuestaToken{}, dominio.ErrNoEncontrado
	}
	return l[0], nil
}

// Crear carga un pedido. claveIdempotencia, si viene, va en la cabecera
// Idempotency-Key (los servidores que no la conocen la ignoran).
func (c *Cliente) Crear(ctx context.Context, a Alta, claveIdempotencia string) (RespuestaAlta, error) {
	var cab map[string]string
	if claveIdempotencia != "" {
		cab = map[string]string{"Idempotency-Key": claveIdempotencia}
	}
	var l []RespuestaAlta
	if err := c.pedir(ctx, http.MethodPost, "/requests.json", nil, valoresDe(a, c.APIKey, ""), cab, &l); err != nil {
		return RespuestaAlta{}, err
	}
	if len(l) == 0 || (l[0].ID == "" && l[0].Token == "") {
		return RespuestaAlta{}, ErrRespuesta
	}
	return l[0], nil
}
