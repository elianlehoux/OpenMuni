package conformidad

import (
	"slices"
	"strings"

	"openmuni/internal/perfil"
)

// Gestión municipal: las herramientas del personal viven en un MCP aparte
// (/mcp/gestion, con token del municipio). El perfil del vecino nunca las
// publica, declare o no el organismo la capacidad.

func init() {
	puntos = append(puntos, definicion{"gestion_municipal",
		"las herramientas del personal no aparecen en el perfil del vecino; si se declara gestion_municipal, con versión conocida", "", probarGestionMunicipal})
}

func probarGestionMunicipal(s *suite, p *punto) {
	res, err := s.cs.ListTools(p.ctx, nil)
	if err != nil {
		p.Fatalf("no se pudieron listar las herramientas: %v", err)
	}
	var filtradas []string
	for _, t := range res.Tools {
		if _, ok := perfil.HerramientasGestion[t.Name]; ok {
			filtradas = append(filtradas, t.Name)
		}
	}
	slices.Sort(filtradas)
	if len(filtradas) > 0 {
		p.Errorf("el perfil del vecino publica herramientas del personal (%s): van solo en %s, con token del municipio",
			strings.Join(filtradas, ", "), perfil.RutaMCPGestion)
	}
	v := ""
	if s.info.Descriptor != nil {
		v = s.info.Descriptor.Capacidades[perfil.CapGestionMunicipal]
	}
	switch v {
	case "":
		p.Notaf("no declara gestión municipal")
	case perfil.VersionGestionMunicipal:
		p.Notaf("declara %s %s (el MCP del personal se prueba aparte, con un token del municipio)", perfil.CapGestionMunicipal, v)
	default:
		p.Errorf("declara %s con una versión desconocida: %q", perfil.CapGestionMunicipal, v)
	}
}
