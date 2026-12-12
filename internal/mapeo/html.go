package mapeo

import (
	"fmt"
	"io"
	"net/url"
	"strings"

	"github.com/PuerkitoBio/goquery"
)

// DatoPortal es un dato de contacto encontrado en una página del portal.
type DatoPortal struct {
	Campo     string  `json:"campo"`
	Selector  string  `json:"selector"`
	Ejemplo   string  `json:"ejemplo"`
	Confianza float64 `json:"confianza"`
}

// Pagina es una página del portal ya analizada.
type Pagina struct {
	Ruta  string       `json:"ruta"`
	Datos []DatoPortal `json:"datos"`
}

// LeerPagina busca teléfono, dirección y horario de atención en una página.
func LeerPagina(direccion string, r io.Reader) (Pagina, error) {
	u, err := url.Parse(direccion)
	if err != nil {
		return Pagina{}, err
	}
	doc, err := goquery.NewDocumentFromReader(io.LimitReader(r, 4<<20))
	if err != nil {
		return Pagina{}, err
	}
	p := Pagina{Ruta: u.Path}
	mejor := map[string]DatoPortal{}
	doc.Find("body *").Each(func(_ int, s *goquery.Selection) {
		if s.Children().Length() > 0 {
			return
		}
		txt := strings.Join(strings.Fields(s.Text()), " ")
		if txt == "" || len(txt) > 120 {
			return
		}
		id, _ := s.Attr("id")
		clase, _ := s.Attr("class")
		contexto := strings.ToLower(acentos.Replace(id + " " + clase + " " + s.Parent().Text()))
		cand := func(campo string, conf float64) {
			sel := selector(doc, s)
			if sel == "" {
				conf *= 0.5
			}
			if conf > mejor[campo].Confianza {
				mejor[campo] = DatoPortal{campo, sel, txt, conf}
			}
		}
		if telefono.MatchString(txt) && strings.Contains(contexto, "tel") {
			cand("telefono", 0.9)
		}
		if strings.ContainsAny(txt, "0123456789") && (strings.Contains(contexto, "direcc") || strings.Contains(contexto, "domicilio")) && !telefono.MatchString(txt) {
			cand("direccion", 0.85)
		}
		l := strings.ToLower(acentos.Replace(txt))
		if strings.Contains(l, "lunes") || strings.Contains(l, "a viernes") || strings.Contains(contexto, "horario") {
			cand("horario", 0.85)
		}
	})
	for _, c := range []string{"telefono", "direccion", "horario"} {
		if d, ok := mejor[c]; ok {
			p.Datos = append(p.Datos, d)
		}
	}
	return p, nil
}

// selector arma un selector CSS que encuentre ese elemento y solo ese.
func selector(doc *goquery.Document, s *goquery.Selection) string {
	if id, ok := s.Attr("id"); ok && id != "" {
		return "#" + id
	}
	if clase, ok := s.Attr("class"); ok && clase != "" {
		sel := "." + strings.Fields(clase)[0]
		if doc.Find(sel).Length() == 1 {
			return sel
		}
	}
	if id, ok := s.Parent().Attr("id"); ok && id != "" {
		sel := fmt.Sprintf("#%s > %s", id, goquery.NodeName(s))
		if doc.Find(sel).Length() == 1 {
			return sel
		}
	}
	return ""
}
