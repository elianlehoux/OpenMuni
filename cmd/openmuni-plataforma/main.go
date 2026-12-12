// openmuni-plataforma levanta la plataforma municipal de un municipio:
// API REST, panel de gestión y servidor MCP en /mcp.
package main

import (
	"context"
	"flag"
	"log"
	"net/http"
	"os"
	"time"

	"openmuni/internal/plataforma"
)

func main() {
	semilla := flag.String("semilla", "semillas/libertador-san-martin.json", "archivo JSON con el contenido inicial del municipio")
	base := flag.String("db", "openmuni.db", "archivo SQLite (':memory:' para no guardar nada)")
	dir := flag.String("addr", ":8080", "dirección donde escuchar")
	zona := flag.String("zona", "America/Argentina/Cordoba", "zona horaria del municipio")
	flag.Parse()

	clave := os.Getenv("OPENMUNI_CLAVE_GESTION")
	if clave == "" {
		log.Print("aviso: OPENMUNI_CLAVE_GESTION vacía; la API de gestión y el panel quedan cerrados")
	}
	sem, err := plataforma.LeerSemilla(*semilla)
	if err != nil {
		log.Fatalf("leyendo semilla: %v", err)
	}
	s, err := plataforma.Abrir(*base, sem.Municipio, *zona)
	if err != nil {
		log.Fatal(err)
	}
	defer s.Cerrar()
	if err := s.Cargar(context.Background(), sem); err != nil {
		log.Fatalf("cargando semilla: %v", err)
	}
	srv := &http.Server{Addr: *dir, Handler: plataforma.API(s, clave), ReadHeaderTimeout: 10 * time.Second}
	log.Printf("OpenMuni plataforma de %q en %s (MCP en /mcp)", sem.Municipio.Nombre, *dir)
	log.Fatal(srv.ListenAndServe())
}
