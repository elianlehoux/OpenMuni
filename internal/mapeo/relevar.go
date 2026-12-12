package mapeo

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
)

// Origenes indica dónde mirar el sistema existente. Todo es de solo lectura:
// el generador lee la descripción de la API, el esquema de la base y páginas
// públicas; nunca escribe en el sistema.
type Origenes struct {
	OpenAPI string   // URL o archivo
	SQLite  string   // ruta a la base
	HTML    []string // URLs o archivos de páginas del portal
}

// Relevamiento es lo encontrado.
type Relevamiento struct {
	API     *API     `json:"api,omitempty"`
	Tablas  []Tabla  `json:"tablas,omitempty"`
	Paginas []Pagina `json:"paginas,omitempty"`
}

// Relevar lee todos los orígenes.
func Relevar(ctx context.Context, o Origenes, cli *http.Client) (Relevamiento, error) {
	if cli == nil {
		cli = http.DefaultClient
	}
	var r Relevamiento
	if o.OpenAPI != "" {
		b, err := leer(ctx, cli, o.OpenAPI)
		if err != nil {
			return r, fmt.Errorf("openapi: %w", err)
		}
		if r.API, err = LeerOpenAPI(b); err != nil {
			return r, err
		}
	}
	if o.SQLite != "" {
		t, err := LeerSQLite(o.SQLite)
		if err != nil {
			return r, fmt.Errorf("sqlite: %w", err)
		}
		r.Tablas = t
	}
	for _, h := range o.HTML {
		b, err := leer(ctx, cli, h)
		if err != nil {
			return r, fmt.Errorf("html %s: %w", h, err)
		}
		p, err := LeerPagina(h, bytes.NewReader(b))
		if err != nil {
			return r, err
		}
		r.Paginas = append(r.Paginas, p)
	}
	return r, nil
}

func esURL(s string) bool { return strings.HasPrefix(s, "http://") || strings.HasPrefix(s, "https://") }

// RaizURL devuelve esquema y host de una URL ("" si no es URL).
func RaizURL(s string) string {
	if !esURL(s) {
		return ""
	}
	u, err := url.Parse(s)
	if err != nil {
		return ""
	}
	return u.Scheme + "://" + u.Host
}

func leer(ctx context.Context, cli *http.Client, origen string) ([]byte, error) {
	if !esURL(origen) {
		return os.ReadFile(origen)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, origen, nil)
	if err != nil {
		return nil, err
	}
	res, err := cli.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("respondió %s", res.Status)
	}
	return io.ReadAll(io.LimitReader(res.Body, 8<<20))
}
