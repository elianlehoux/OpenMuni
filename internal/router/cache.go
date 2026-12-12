package router

import (
	"encoding/json"
	"sync"
	"sync/atomic"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"openmuni/internal/perfil"
)

// Caché de lecturas no personales (pasada 4).
//
// Algunas lecturas dan la misma respuesta a cualquier vecino (el catálogo de
// trámites, la información útil, las farmacias de turno): el router las
// recuerda unos minutos para no pegarle al organismo en cada pregunta. Nunca
// se guardan respuestas que dependen de quién pregunta ni de un dato del
// vecino (expedientes, reclamos, turnos, deudas), ni errores.

// herramientasCacheables son las lecturas que se pueden recordar.
var herramientasCacheables = map[string]bool{
	perfil.HInfo: true, perfil.HBuscarTramites: true, perfil.HVerTramite: true, perfil.HCategorias: true,
	perfil.HServicios: true, perfil.HAvisos: true, perfil.HDondeHago: true, perfil.HContactoArea: true,
	perfil.HFarmacias: true, perfil.HRecoleccion: true, perfil.HRequisitosHabilitacion: true,
}

// maxArgsCache: argumentos más largos que esto no se usan como clave (un
// texto largo es más probable que tenga algo personal y no se repite).
const maxArgsCache = 200

type entradaCache struct {
	json  []byte
	vence time.Time
}

type cacheLecturas struct {
	vida  time.Duration
	max   int
	reloj func() time.Time

	mu    sync.Mutex
	datos map[string]entradaCache

	aciertos, fallos atomic.Int64
}

func nuevaCache(vida time.Duration, max int, reloj func() time.Time) *cacheLecturas {
	return &cacheLecturas{vida: vida, max: max, reloj: reloj, datos: map[string]entradaCache{}}
}

// clave arma la clave de una llamada, o dice que no se puede recordar.
func (c *cacheLecturas) clave(organismo, herramienta string, args map[string]any) (string, bool) {
	if c == nil || c.vida <= 0 || !herramientasCacheables[herramienta] {
		return "", false
	}
	// que_dia_pasa_la_basura con la dirección del vecino es un dato
	// personal: solo se recuerda la consulta por barrio o zona.
	if herramienta == perfil.HRecoleccion {
		if d, _ := args["direccion"].(string); d != "" {
			return "", false
		}
	}
	b, err := json.Marshal(args) // las claves de un map salen ordenadas
	if err != nil || len(b) > maxArgsCache {
		return "", false
	}
	return organismo + "\x00" + herramienta + "\x00" + string(b), true
}

// leer devuelve una copia del resultado recordado.
func (c *cacheLecturas) leer(clave string) (*mcp.CallToolResult, bool) {
	c.mu.Lock()
	e, ok := c.datos[clave]
	if ok && !c.reloj().Before(e.vence) {
		delete(c.datos, clave)
		ok = false
	}
	c.mu.Unlock()
	if !ok {
		c.fallos.Add(1)
		return nil, false
	}
	var res mcp.CallToolResult
	if err := json.Unmarshal(e.json, &res); err != nil {
		c.fallos.Add(1)
		return nil, false
	}
	c.aciertos.Add(1)
	return &res, true
}

// guardar recuerda un resultado correcto.
func (c *cacheLecturas) guardar(clave string, res *mcp.CallToolResult) {
	if res == nil || res.IsError {
		return
	}
	b, err := json.Marshal(res)
	if err != nil {
		return
	}
	ahora := c.reloj()
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.datos) >= c.max {
		for k, e := range c.datos {
			if !ahora.Before(e.vence) {
				delete(c.datos, k)
			}
		}
		// Sigue lleno: se descarta una entrada cualquiera (el orden de un map
		// es aleatorio, así que en promedio se reparte).
		for k := range c.datos {
			if len(c.datos) < c.max {
				break
			}
			delete(c.datos, k)
		}
	}
	c.datos[clave] = entradaCache{json: b, vence: ahora.Add(c.vida)}
}

// EstadisticasCache devuelve aciertos y fallos de la caché de lecturas.
func (r *Router) EstadisticasCache() (aciertos, fallos int64) {
	if r.cache == nil {
		return 0, 0
	}
	return r.cache.aciertos.Load(), r.cache.fallos.Load()
}
