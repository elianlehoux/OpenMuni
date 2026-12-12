package demo

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"openmuni/internal/perfil"
)

// guionModulos recorre rentas, libre deuda, faltas y habilitaciones en el
// municipio de la vecina. Corre con el reloj real, así que no da por hecho
// fechas: si la casa ya tiene deuda cuando se corre, lo muestra y sigue.
func guionModulos(ctx context.Context, p *paso, vecina map[string]any) error {
	const muni = "libertador-san-martin"
	w := p.w
	casa := map[string]any{"organismo": muni, "tipo": "inmueble", "clave": "12-0345-6", "dni": vecina["dni"]}

	p.titulo("Consulta la deuda de tasas de su casa y genera la boleta (el pago lo hace ella, con el código o el link)")
	var d perfil.Deuda
	if err := p.llamar(ctx, perfil.HConsultarDeuda, casa, &d); err != nil {
		return err
	}
	fmt.Fprintf(w, "   %s: %s, %d cuotas en la consulta\n", d.Descripcion, siDeuda(d), len(d.Cuotas))
	bol := copia(casa)
	var vistaBol map[string]any
	if err := p.llamar(ctx, perfil.HGenerarBoleta, bol, &vistaBol); err != nil {
		return err
	}
	fmt.Fprintf(w, "   resumen: %v\n", vistaBol["resumen"])
	conToken(bol, vistaBol)
	var b struct {
		Boleta *perfil.Boleta `json:"boleta"`
	}
	if err := p.llamar(ctx, perfil.HGenerarBoleta, bol, &b); err != nil {
		return err
	}
	if b.Boleta == nil {
		return errors.New("no se generó la boleta")
	}
	fmt.Fprintf(w, "   boleta %s por %s, se paga hasta el %s\n   código de pago: %s\n", b.Boleta.Numero, b.Boleta.Total.Texto, b.Boleta.ValidaHasta, b.Boleta.CodigoPago)

	p.titulo("Pide el libre deuda de la casa y el escribano lo verifica con el número y el código")
	ld := copia(casa)
	var vistaLD map[string]any
	err := p.llamar(ctx, perfil.HEmitirLibreDeuda, ld, &vistaLD)
	var eh errorHerramienta
	switch {
	case errors.As(err, &eh):
		// Con el reloj real, la casa puede tener deuda el día que se corre.
		fmt.Fprintf(w, "   no se puede emitir hoy: %s\n", eh)
	case err != nil:
		return err
	default:
		fmt.Fprintf(w, "   resumen: %v\n", vistaLD["resumen"])
		conToken(ld, vistaLD)
		var c struct {
			Certificado *perfil.Certificado `json:"certificado"`
		}
		if err := p.llamar(ctx, perfil.HEmitirLibreDeuda, ld, &c); err != nil {
			return err
		}
		if c.Certificado == nil {
			return errors.New("no se emitió el certificado")
		}
		fmt.Fprintf(w, "   certificado %s, vence el %s, código %s\n", c.Certificado.Numero, c.Certificado.Vence, c.Certificado.CodigoVerificacion)
		var v perfil.VerificacionCertificado
		if err := p.llamar(ctx, perfil.HVerificarCertificado, map[string]any{"organismo": muni,
			"numero": c.Certificado.Numero, "codigo": c.Certificado.CodigoVerificacion}, &v); err != nil {
			return err
		}
		fmt.Fprintf(w, "   verificación pública (sin datos personales): %s\n", v.Estado)
	}

	p.titulo("Consulta las multas de su auto y genera la boleta con el descuento por pago voluntario")
	var m perfil.Multas
	if err := p.llamar(ctx, perfil.HConsultarMultas, map[string]any{"organismo": muni, "patente": "AB123CD", "dni": vecina["dni"]}, &m); err != nil {
		return err
	}
	for _, a := range m.Multas {
		desc := "sin descuento"
		if a.ConDescuento && a.MontoDescuento != nil {
			desc = "con descuento " + a.MontoDescuento.Texto + " hasta el " + a.DescuentoHasta
		}
		fmt.Fprintf(w, "   acta %s: %s, %s (%s)\n", a.Numero, a.Infraccion, a.Monto.Texto, desc)
	}
	if m.Cantidad > 0 {
		bm := map[string]any{"organismo": muni, "patente": "AB123CD", "dni": vecina["dni"]}
		var vistaBM map[string]any
		if err := p.llamar(ctx, perfil.HGenerarBoletaMult, bm, &vistaBM); err != nil {
			return err
		}
		conToken(bm, vistaBM)
		var bb struct {
			Boleta *perfil.Boleta `json:"boleta"`
		}
		if err := p.llamar(ctx, perfil.HGenerarBoletaMult, bm, &bb); err != nil {
			return err
		}
		if bb.Boleta == nil {
			return errors.New("no se generó la boleta de la multa")
		}
		fmt.Fprintf(w, "   boleta %s por %s, se paga hasta el %s\n", bb.Boleta.Numero, bb.Boleta.Total.Texto, bb.Boleta.ValidaHasta)
	}

	p.titulo("Quiere abrir una panadería: mira los requisitos e inicia la habilitación")
	var r perfil.RequisitosRubros
	if err := p.llamar(ctx, perfil.HRequisitosHabilitacion, map[string]any{"organismo": muni, "texto": "panadería"}, &r); err != nil {
		return err
	}
	if len(r.Rubros) == 0 {
		return errors.New("no hay rubro de panadería")
	}
	rb := r.Rubros[0]
	fmt.Fprintf(w, "   %s: %s; inspecciones: %s; derecho %s\n", rb.Nombre, strings.Join(rb.Requisitos, ", "), strings.Join(rb.Inspecciones, ", "), rb.Derecho.Texto)
	hab := map[string]any{"organismo": muni, "rubro_id": rb.ID, "cuit": "27-30111222-5", "razon_social": vecina["nombre"],
		"nombre_fantasia": "Panadería de ejemplo", "domicilio": "Calle de ejemplo 456", "vecino": vecina}
	var vistaHab map[string]any
	if err := p.llamar(ctx, perfil.HIniciarHabilitacion, hab, &vistaHab); err != nil {
		return err
	}
	fmt.Fprintf(w, "   resumen: %v\n", vistaHab["resumen"])
	conToken(hab, vistaHab)
	var h struct {
		Habilitacion *perfil.Habilitacion `json:"habilitacion"`
	}
	if err := p.llamar(ctx, perfil.HIniciarHabilitacion, hab, &h); err != nil {
		return err
	}
	if h.Habilitacion == nil {
		return errors.New("no se inició la habilitación")
	}
	fmt.Fprintf(w, "   habilitación %s en etapa %s (expediente %s); falta: %s\n", h.Habilitacion.Numero, h.Habilitacion.Etapa,
		h.Habilitacion.Expediente, h.Habilitacion.Pendiente)
	return nil
}

// conToken prepara la segunda llamada de una herramienta de los módulos: solo
// el token_confirmacion (no aceptan el confirmado obsoleto del perfil 0.1).
func conToken(args, vista map[string]any) {
	if tok, ok := vista["token_confirmacion"].(string); ok && tok != "" {
		args["token_confirmacion"] = tok
	}
}

func siDeuda(d perfil.Deuda) string {
	if d.TieneDeuda && d.DeudaVencida != nil {
		return "debe " + d.DeudaVencida.Texto
	}
	return "al día"
}

func copia(m map[string]any) map[string]any {
	out := make(map[string]any, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}
