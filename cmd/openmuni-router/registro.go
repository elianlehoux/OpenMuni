package main

import (
	"bufio"
	"bytes"
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"openmuni/internal/router"
)

// comandoRegistro implementa "openmuni-router registro importar|validar".
// Devuelve el código de salida.
func comandoRegistro(args []string, out, errw io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(errw, "uso: openmuni-router registro importar [-registro r.yaml] [-salida r.yaml] [-lista urls.txt] URL...\n     openmuni-router registro validar [-registro r.yaml] [-en-linea]")
		return 2
	}
	switch args[0] {
	case "importar":
		return importar(args[1:], out, errw)
	case "validar":
		return validar(args[1:], out, errw)
	}
	fmt.Fprintf(errw, "subcomando %q desconocido (importar o validar)\n", args[0])
	return 2
}

func importar(args []string, out, errw io.Writer) int {
	fs := flag.NewFlagSet("registro importar", flag.ContinueOnError)
	fs.SetOutput(errw)
	actual := fs.String("registro", "", "registro actual a completar (opcional; conserva bloqueadas, extensiones y temas)")
	salida := fs.String("salida", "-", "dónde escribir el registro resultante (- es la salida estándar)")
	lista := fs.String("lista", "", "archivo con una dirección de organismo por línea (# comenta)")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	bases := fs.Args()
	if *lista != "" {
		b, err := os.ReadFile(*lista)
		if err != nil {
			fmt.Fprintln(errw, err)
			return 1
		}
		sc := bufio.NewScanner(bytes.NewReader(b))
		for sc.Scan() {
			if l := strings.TrimSpace(sc.Text()); l != "" && !strings.HasPrefix(l, "#") {
				bases = append(bases, l)
			}
		}
	}
	if len(bases) == 0 {
		fmt.Fprintln(errw, "faltan las direcciones de los organismos (https://municipio.gob.ar)")
		return 2
	}
	var reg *router.Registro
	if *actual != "" {
		r, err := router.LeerRegistro(*actual)
		if err != nil {
			fmt.Fprintln(errw, err)
			return 1
		}
		reg = r
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(len(bases))*15*time.Second)
	defer cancel()
	nuevo, res := router.Importar(ctx, router.ClienteDescubrimiento(), reg, bases)
	fallas := 0
	for _, r := range res {
		switch {
		case r.Error != nil:
			fallas++
			fmt.Fprintf(errw, "ERROR  %s: %v\n", r.Base, r.Error)
		case r.Nuevo:
			fmt.Fprintf(errw, "nuevo  %s (%s)\n", r.ID, r.Base)
		case len(r.Cambio) > 0:
			fmt.Fprintf(errw, "cambió %s: %s\n", r.ID, strings.Join(r.Cambio, ", "))
		default:
			fmt.Fprintf(errw, "igual  %s\n", r.ID)
		}
	}
	if nuevo == nil {
		fmt.Fprintln(errw, "no se importó ningún organismo")
		return 1
	}
	var b bytes.Buffer
	if err := router.EscribirRegistro(&b, nuevo, time.Now().UTC().Format(time.DateOnly)); err != nil {
		fmt.Fprintln(errw, err)
		return 1
	}
	if *salida == "-" {
		_, _ = out.Write(b.Bytes())
	} else if err := os.WriteFile(*salida, b.Bytes(), 0o644); err != nil {
		fmt.Fprintln(errw, err)
		return 1
	}
	if fallas > 0 {
		return 1
	}
	return 0
}

func validar(args []string, out, errw io.Writer) int {
	fs := flag.NewFlagSet("registro validar", flag.ContinueOnError)
	fs.SetOutput(errw)
	ruta := fs.String("registro", "config/registro.yaml", "registro a validar")
	enLinea := fs.Bool("en-linea", false, "leer además el descriptor publicado de cada organismo y avisar diferencias")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	reg, err := router.LeerRegistro(*ruta)
	if err != nil {
		fmt.Fprintf(errw, "%s: %v\n", *ruta, err)
		return 1
	}
	fmt.Fprintf(out, "%s: %d organismos, válido\n", *ruta, len(reg.Organismos))
	if !*enLinea {
		return 0
	}
	codigo := 0
	ctx := context.Background()
	for _, o := range reg.Organismos {
		base := strings.TrimSuffix(o.MCP, "/mcp")
		_, res := router.Importar(ctx, router.ClienteDescubrimiento(), reg, []string{base})
		switch r := res[0]; {
		case r.Error != nil:
			codigo = 1
			fmt.Fprintf(out, "  %s: sin descriptor válido: %v\n", o.ID, r.Error)
		case r.ID != o.ID:
			codigo = 1
			fmt.Fprintf(out, "  %s: el descriptor publicado dice ser %q\n", o.ID, r.ID)
		case len(r.Cambio) > 0:
			codigo = 1
			fmt.Fprintf(out, "  %s: difiere en %s\n", o.ID, strings.Join(r.Cambio, ", "))
		default:
			fmt.Fprintf(out, "  %s: al día\n", o.ID)
		}
	}
	return codigo
}
