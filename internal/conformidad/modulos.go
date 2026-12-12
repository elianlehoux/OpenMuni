package conformidad

import (
	"encoding/json"
	"strings"

	"openmuni/internal/perfil"
)

// Puntos de los módulos de rentas, libre deuda, faltas y habilitaciones.
// Solo aplican si el organismo publica el grupo; no dependen de los datos del
// organismo: usan partidas, patentes y números inventados, y documentos que
// no coinciden con nadie.

const (
	// CUIT de una persona jurídica inventada: no contiene dniPrueba, así el
	// control de que los resúmenes no muestren el DNI completo no confunde.
	cuitPrueba    = "30-70000100-4"
	patenteInvent = "ZZ999ZZ"
)

// partidaInventada devuelve una partida que no existe, distinta en cada
// llamada: así los intentos fallidos de una corrida no bloquean la siguiente.
func partidaInventada() string { return "NOEXISTE-" + azar() }

// sinCampos exige que una respuesta pública no traiga ninguno de esos campos
// (datos personales o el detalle que solo ve el titular).
func sinCampos(p *punto, que string, crudo json.RawMessage, campos ...string) {
	var m map[string]json.RawMessage
	_ = json.Unmarshal(crudo, &m)
	for _, c := range campos {
		if v, ok := m[c]; ok && string(v) != "null" && string(v) != `""` && string(v) != "[]" {
			p.Errorf("%s: la vista pública trae %q", que, c)
		}
	}
}

func probarRentas(s *suite, p *punto) {
	clave := partidaInventada()
	e := p.errorEsperado("consultar_deuda sin datos", p.llamar(perfil.HConsultarDeuda, map[string]any{}, nil))
	if e.Campo != "tipo" && e.Campo != "clave" {
		p.Errorf("consultar_deuda sin datos: campo %q, se esperaba tipo o clave", e.Campo)
	}
	p.errorEsperado("consultar_deuda con un tipo inexistente",
		p.llamar(perfil.HConsultarDeuda, map[string]any{"tipo": "barco", "clave": "123"}, nil))
	// Un DNI que no es el del titular no muestra nada.
	p.errorEsperado("consultar_deuda de una partida inexistente con DNI",
		p.llamar(perfil.HConsultarDeuda, map[string]any{"tipo": "inmueble", "clave": clave, "dni": dniAjeno}, nil), "no_encontrado")
	// Sin DNI ni CUIT, a lo sumo la vista pública.
	var crudo json.RawMessage
	if res := p.llamar(perfil.HConsultarDeuda, map[string]any{"tipo": "inmueble", "clave": clave}, &crudo); !res.IsError {
		var d perfil.Deuda
		_ = json.Unmarshal(crudo, &d)
		if d.Vista != perfil.VistaDeudaPublica {
			p.Errorf("consultar_deuda sin titular: vista %q, se esperaba publica", d.Vista)
		}
		sinCampos(p, "consultar_deuda sin titular", crudo, "titular", "descripcion", "cuotas", "deuda_vencida")
	}
	for _, h := range []string{perfil.HGenerarBoleta, perfil.HSimularPlan} {
		p.errorEsperado(h+" sin DNI ni CUIT",
			p.llamar(h, map[string]any{"tipo": "inmueble", "clave": clave}, nil), "credencial_faltante")
	}
	p.errorEsperado("generar_boleta con un token inventado",
		p.llamar(perfil.HGenerarBoleta, map[string]any{"tipo": "inmueble", "clave": clave, "dni": dniAjeno,
			"token_confirmacion": "token-inventado"}, nil))
}

func probarLibreDeuda(s *suite, p *punto) {
	clave := partidaInventada()
	var crudo json.RawMessage
	p.leerOK(perfil.HVerificarCertificado, map[string]any{"numero": "LD-0000-0000", "codigo": claveInventada}, &crudo)
	var v perfil.VerificacionCertificado
	_ = json.Unmarshal(crudo, &v)
	if v.Estado != perfil.CertificadoInexistente || v.Nota == "" {
		p.Errorf("verificar_certificado de un número inventado: estado %q, se esperaba inexistente con nota", v.Estado)
	}
	sinCampos(p, "verificar_certificado", crudo, "titular", "dni", "cuit", "nombre")
	p.errorEsperado("verificar_certificado sin código",
		p.llamar(perfil.HVerificarCertificado, map[string]any{"numero": "LD-0000-0000"}, nil))
	p.errorEsperado("emitir_libre_deuda sin DNI ni CUIT",
		p.llamar(perfil.HEmitirLibreDeuda, map[string]any{"tipo": "inmueble", "clave": clave}, nil), "credencial_faltante")
	p.errorEsperado("emitir_libre_deuda de una partida inexistente",
		p.llamar(perfil.HEmitirLibreDeuda, map[string]any{"tipo": "inmueble", "clave": clave, "dni": dniAjeno}, nil), "no_encontrado")
}

func probarFaltas(s *suite, p *punto) {
	p.errorEsperado("consultar_multas sin datos", p.llamar(perfil.HConsultarMultas, map[string]any{}, nil), "dato_faltante")
	var crudo json.RawMessage
	p.leerOK(perfil.HConsultarMultas, map[string]any{"patente": patenteInvent}, &crudo)
	var m perfil.Multas
	_ = json.Unmarshal(crudo, &m)
	if m.Vista != perfil.VistaDeudaPublica {
		p.Errorf("consultar_multas sin titular: vista %q, se esperaba publica", m.Vista)
	}
	sinCampos(p, "consultar_multas sin titular", crudo, "multas", "total")
	// Con solo el DNI tampoco hay detalle: un DNI no alcanza para ver multas ajenas.
	crudo = nil
	p.leerOK(perfil.HConsultarMultas, map[string]any{"dni": dniAjeno}, &crudo)
	sinCampos(p, "consultar_multas con solo DNI", crudo, "multas", "total")
	p.errorEsperado("generar_boleta_multa sin DNI ni CUIT",
		p.llamar(perfil.HGenerarBoletaMult, map[string]any{"patente": patenteInvent}, nil), "credencial_faltante")
	p.errorEsperado("presentar_descargo de un acta inexistente",
		p.llamar(perfil.HPresentarDescargo, map[string]any{"acta": numeroInexiste,
			"texto":  "El vehículo no estaba en ese lugar en ese horario, tengo cómo probarlo.",
			"vecino": map[string]any{"nombre": nombrePrueba, "dni": dniPrueba}}, nil), "no_encontrado")
}

func probarHabilitaciones(s *suite, p *punto) {
	var r perfil.RequisitosRubros
	p.leerOK(perfil.HRequisitosHabilitacion, map[string]any{"texto": ""}, &r)
	if len(r.Rubros) == 0 {
		p.Fatalf("requisitos_habilitacion con texto vacío tiene que listar los rubros y vino vacío")
	}
	for _, x := range r.Rubros {
		if x.ID == "" || x.Nombre == "" {
			p.Errorf("rubro sin id o nombre: %+v", x)
		}
	}
	var crudo json.RawMessage
	p.leerOK(perfil.HVerificarComercio, map[string]any{"texto": textoImposible}, &crudo)
	var v perfil.ComerciosVerificados
	_ = json.Unmarshal(crudo, &v)
	if len(v.Resultados) != 0 || v.Nota == "" {
		p.Errorf("verificar_comercio_habilitado de un comercio inventado: %s", compacto(v))
	}
	crudo = nil
	p.leerOK(perfil.HVerificarComercio, map[string]any{"texto": r.Rubros[0].Nombre}, &crudo)
	if strings.Contains(string(crudo), `"razon_social"`) || strings.Contains(string(crudo), `"cuit"`) {
		p.Errorf("verificar_comercio_habilitado muestra datos del titular: %s", compacto(json.RawMessage(crudo)))
	}
	p.errorEsperado("consultar_habilitacion de un número inexistente",
		p.llamar(perfil.HConsultarHabilitacion, map[string]any{"numero": numeroInexiste, "cuit": cuitPrueba}, nil), "no_encontrado")

	args := map[string]any{"rubro_id": r.Rubros[0].ID, "cuit": cuitPrueba, "razon_social": nombrePrueba,
		"domicilio": "Calle de Prueba " + azar(), "vecino": map[string]any{"nombre": nombrePrueba, "dni": dniPrueba}}
	c := p.vistaPrevia(perfil.HIniciarHabilitacion, args, hizo("habilitacion"))
	sinDNICompleto(p, perfil.HIniciarHabilitacion, c.Resumen)
	p.errorEsperado("iniciar_habilitacion con un rubro inexistente",
		p.llamar(perfil.HIniciarHabilitacion, con(args, map[string]any{"rubro_id": idInexistente}), nil))
	p.errorEsperado("iniciar_habilitacion con el token de otros datos",
		p.llamar(perfil.HIniciarHabilitacion, con(args, map[string]any{"token_confirmacion": c.TokenConfirmacion,
			"domicilio": "Otra calle " + azar()}), nil), "confirmacion_no_coincide")
	if !s.op.Escribir {
		p.Notaf("sin escrituras: iniciar_habilitacion probado hasta la vista previa")
		return
	}
	var out struct {
		Habilitacion *perfil.Habilitacion `json:"habilitacion"`
	}
	p.leerOK(perfil.HIniciarHabilitacion, con(args, map[string]any{"token_confirmacion": c.TokenConfirmacion}), &out)
	h := out.Habilitacion
	if h == nil || h.Numero == "" || h.Etapa != perfil.EtapaSolicitud {
		p.Fatalf("iniciar_habilitacion con token no devolvió la habilitación en etapa solicitud: %s", compacto(out))
	}
	var vista perfil.Habilitacion
	p.leerOK(perfil.HConsultarHabilitacion, map[string]any{"numero": h.Numero, "cuit": cuitPrueba}, &vista)
	if vista.Numero != h.Numero || vista.ClaveSeguimiento != "" {
		p.Errorf("consultar_habilitacion de la recién iniciada: %s", compacto(vista))
	}
	p.errorEsperado("consultar_habilitacion con otro CUIT",
		p.llamar(perfil.HConsultarHabilitacion, map[string]any{"numero": h.Numero, "cuit": "20-11111111-2"}, nil), "no_encontrado")
	p.Notaf("habilitación de prueba %s", h.Numero)
}
