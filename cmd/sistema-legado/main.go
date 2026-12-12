// sistema-legado levanta el sistema municipal simulado de "Villa Ejemplo"
// (API REST propia, base de expedientes y portal), para probar el adaptador.
package main

import (
	"flag"
	"log"
	"net/http"
	"time"

	"openmuni/internal/legado"
)

func main() {
	addr := flag.String("addr", ":8085", "dirección HTTP")
	db := flag.String("db", "legado.db", "base SQLite de expedientes (se crea con datos de ejemplo)")
	flag.Parse()
	s, err := legado.Abrir(*db)
	if err != nil {
		log.Fatal(err)
	}
	defer s.Cerrar()
	log.Printf("sistema legado de Villa Ejemplo en %s (API /api/v2, portal /portal/municipio, /openapi.json)", *addr)
	srv := &http.Server{Addr: *addr, Handler: s.Handler(), ReadHeaderTimeout: 10 * time.Second}
	log.Fatal(srv.ListenAndServe())
}
