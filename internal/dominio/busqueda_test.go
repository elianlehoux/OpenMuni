package dominio

import "testing"

func docsPrueba() []Documento {
	return []Documento{
		{Nombre: "Renovación de licencia de conducir", Area: "Tránsito", Palabras: []string{"carnet", "renovar", "licencia"}},
		{Nombre: "Habilitación comercial", Area: "Comercio", Palabras: []string{"negocio", "local", "habilitar"}},
		{Nombre: "Boleta y pago de tasas municipales", Area: "Rentas", Palabras: []string{"tasa", "boleta"}},
		{Nombre: "Castración gratuita de mascotas", Area: "Zoonosis", Descripcion: "Para perros y gatos."},
	}
}

func TestPuntuar_SinonimosPluralesYAcentos(t *testing.T) {
	docs := docsPrueba()
	for q, want := range map[string]int{
		"se me venció el carnet": 0,
		"quiero abrir un kiosco": 1,
		"pagar la tasa":          2,
		"BOLETAS":                2,
		"perros":                 3,
		"castracion":             3,
		"LICENCIAS":              0,
	} {
		r := Puntuar(q, docs)
		if len(r) == 0 || r[0].Indice != want {
			t.Errorf("%q → %+v, esperaba primero %d", q, r, want)
		}
		for i := 1; i < len(r); i++ {
			if r[i].Puntaje > r[i-1].Puntaje {
				t.Errorf("%q: resultados desordenados %+v", q, r)
			}
		}
	}
	if r := Puntuar("de la", docs); r != nil {
		t.Errorf("sin términos significativos no puntúa: %+v", r)
	}
	if r := Puntuar("xyzzy", docs); len(r) != 0 {
		t.Errorf("sin coincidencias: %+v", r)
	}
}

func TestConsultaGeneral(t *testing.T) {
	for q, want := range map[string]bool{"": true, "  ": true, "de la": true, "quiero hacer un tramite": true,
		"___": false, "a_c": false, "%%%": false, "licencia": false, "😀": false} {
		if got := ConsultaGeneral(q); got != want {
			t.Errorf("ConsultaGeneral(%q) = %v", q, got)
		}
	}
}
