package router

import (
	"context"
	"strings"
	"testing"

	"openmuni/internal/perfil"
)

// Toda herramienta del perfil tiene que tener plantilla propia del router (si
// no, Llamar la rechaza y el texto que ve el modelo sale del perfil), con la
// misma clase que declara el perfil y una función para "no ofrece".
func TestPlantillas_CubrenElPerfil(t *testing.T) {
	hs, err := perfil.Herramientas(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, h := range hs {
		p, ok := plantillas[h.Name]
		if !ok {
			t.Errorf("%s no tiene plantilla en el router", h.Name)
			continue
		}
		soloLee := h.Annotations != nil && h.Annotations.ReadOnlyHint
		if soloLee != (p.clase == lectura) {
			t.Errorf("%s: el perfil dice readOnlyHint=%v y la plantilla es %s", h.Name, soloLee, p.clase)
		}
		if p.titulo == "" || p.descripcion == "" || p.funcion == "" || p.queHacer == "" {
			t.Errorf("%s: plantilla incompleta", h.Name)
		}
		// Las que generan boletas tienen que decir que el vecino paga él.
		if strings.Contains(h.Name, "boleta") && !strings.Contains(p.descripcion, "Nunca pagues") {
			t.Errorf("%s: la descripción no dice que el asistente nunca paga", h.Name)
		}
	}
}
