// openmuni-conformidad prueba si un servidor MCP cumple el perfil municipal
// de OpenMuni: corre la suite de contrato (internal/conformidad) contra una
// URL y muestra OK, FALLA u OMITIDO por punto.
//
//	openmuni-conformidad -url http://localhost:8080/mcp
//	openmuni-conformidad -url http://localhost:8080/mcp -escribir
//	openmuni-conformidad -url http://localhost:8084/mcp -expediente 2026-0815 -dni 28111222
//
// Sin -escribir no se cambia nada en el organismo: las escrituras se prueban
// hasta la vista previa y con tokens inválidos. Con -escribir se crea un
// reclamo de prueba, se inicia un trámite y se reserva y cancela un turno, si
// el organismo ofrece esas funciones: usalo contra un entorno de prueba.
//
// Sale con 0 si no hubo fallas, 1 si algún punto falló y 2 si no se pudo
// correr (argumentos o conexión).
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"openmuni/internal/conformidad"
)

func main() {
	os.Exit(ejecutar(context.Background(), os.Args[1:], os.Stdout, os.Stderr))
}

func ejecutar(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("openmuni-conformidad", flag.ContinueOnError)
	fs.SetOutput(stderr)
	url := fs.String("url", "", "URL del servidor MCP a probar, por ejemplo http://localhost:8080/mcp")
	escribir := fs.Bool("escribir", false, "hacer escrituras reales (reclamo, trámite y turno de prueba); solo contra un entorno de prueba")
	expediente := fs.String("expediente", "", "número de un expediente que ya existe, para probar consultar_expediente")
	dni := fs.String("dni", "", "DNI del titular de -expediente")
	porPunto := fs.Duration("timeout", 30*time.Second, "tiempo máximo por punto")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *url == "" && fs.NArg() == 1 {
		*url = fs.Arg(0)
	}
	if *url == "" || fs.NArg() > 1 || (*expediente == "") != (*dni == "") {
		fmt.Fprintln(stderr, "uso: openmuni-conformidad -url URL_MCP [-escribir] [-expediente NUMERO -dni DNI]")
		fs.PrintDefaults()
		return 2
	}

	fmt.Fprintf(stdout, "Conformidad con el perfil MCP municipal: %s\n", *url)
	if *escribir {
		fmt.Fprintln(stdout, "Con escrituras: se crean datos de prueba en el organismo.")
	} else {
		fmt.Fprintln(stdout, "Sin escrituras: no se cambia nada (con -escribir se prueba el circuito completo).")
	}
	fmt.Fprintln(stdout)

	res, err := conformidad.Correr(ctx, *url, conformidad.Opciones{Escribir: *escribir, Expediente: *expediente,
		DNIExpediente: *dni, TiempoPorPunto: *porPunto, HTTPClient: &http.Client{Timeout: *porPunto}})
	if err != nil {
		fmt.Fprintln(stderr, "error:", err)
		return 2
	}
	Informe(stdout, res)
	if conformidad.Fallas(res) > 0 {
		return 1
	}
	return 0
}

// Informe escribe el resultado de cada punto en texto claro.
func Informe(w io.Writer, res []conformidad.Resultado) {
	var ok, fallas, omitidos int
	for _, r := range res {
		fmt.Fprintf(w, "%-8s %-22s %s\n", r.Estado, r.Punto, r.Descripcion)
		for _, d := range r.Detalles {
			fmt.Fprintf(w, "         %s %s\n", map[bool]string{true: "✗", false: "·"}[r.Estado == conformidad.Falla],
				strings.ReplaceAll(d, "\n", " "))
		}
		switch r.Estado {
		case conformidad.OK:
			ok++
		case conformidad.Falla:
			fallas++
		default:
			omitidos++
		}
	}
	fmt.Fprintf(w, "\nResultado: %d OK, %d FALLA, %d OMITIDO.\n", ok, fallas, omitidos)
	if fallas == 0 {
		fmt.Fprintln(w, "El servidor cumple el contrato en todo lo que ofrece.")
	} else {
		fmt.Fprintln(w, "El servidor NO cumple el contrato: revisá los puntos con FALLA.")
	}
}
