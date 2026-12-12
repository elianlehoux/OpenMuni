// Package legado simula el sistema que ya tiene un municipio ("Villa Ejemplo"):
// una API REST con nombres propios, una base de expedientes heredada y un
// portal web. No sabe nada de MCP. Sirve para probar el adaptador y el
// generador de conectores sin tocar sistemas reales.
package legado

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"html/template"
	"net/http"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"
)

type tramite struct {
	Codigo      string `json:"codigo"`
	Titulo      string `json:"titulo"`
	Dependencia string `json:"dependencia"`
	Detalle     string `json:"detalle"`
	Requisitos  string `json:"requisitos_txt"`
	Arancel     string `json:"arancel"`
	Demora      string `json:"demora"`
	Lugar       string `json:"lugar"`
	Web         bool   `json:"web"`
}

type incidencia struct {
	Nro         string      `json:"nro_incidencia"`
	Tipo        string      `json:"tipo"`
	Texto       string      `json:"texto"`
	Ubicacion   string      `json:"ubicacion"`
	Solicitante solicitante `json:"solicitante"`
	Estado      string      `json:"estado_desc"`
	Alta        string      `json:"fecha_alta"`
}

type solicitante struct {
	Nom string `json:"nom"`
	Doc string `json:"doc"`
}

var catalogo = []tramite{
	{"T-010", "Licencia de conducir - renovación", "Dirección de Tránsito", "Renovación de la licencia de conducir vencida o por vencer.", "DNI; Licencia anterior; Libre deuda de multas", "(ejemplo) $30.000", "En el día", "Tránsito, Av. Central 500", false},
	{"T-022", "Habilitación de comercio", "Secretaría de Producción", "Habilitar un local comercial nuevo.", "DNI; Contrato de alquiler o escritura; Plano del local; Constancia de CUIT", "(ejemplo) $25.000", "30 días", "Online", true},
	{"T-031", "Certificado de libre deuda de tasas", "Rentas", "Constancia de que un inmueble no debe tasas municipales.", "Número de partida", "Sin costo", "Inmediato", "Online", true},
	{"T-045", "Solicitud de poda de árbol", "Espacios Verdes", "Pedir la poda o extracción de un árbol en la vereda.", "Domicilio del árbol", "Sin costo", "60 días", "Online", true},
}

var tipos = []map[string]string{
	{"cod": "BAC", "desc": "Bache o calle rota"},
	{"cod": "LUM", "desc": "Luminaria apagada"},
	{"cod": "RES", "desc": "Residuos sin recolectar"},
}

// Sistema es el sistema heredado simulado.
type Sistema struct {
	db *sql.DB
	mu sync.Mutex
	in map[string]*incidencia
	n  int
}

// Abrir crea (si hace falta) la base de expedientes en ruta y devuelve el sistema.
func Abrir(ruta string) (*Sistema, error) {
	db, err := sql.Open("sqlite", ruta)
	if err != nil {
		return nil, err
	}
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS EXPTE (NRO_EXPTE TEXT PRIMARY KEY, ASUNTO TEXT, INICIADOR TEXT, DOC_INICIADOR TEXT, ESTADO TEXT, OFICINA_ACTUAL TEXT, F_INICIO TEXT)`,
		`CREATE TABLE IF NOT EXISTS PASES (ID INTEGER PRIMARY KEY, NRO_EXPTE TEXT, FECHA TEXT, OFICINA TEXT, OBS TEXT)`,
		`INSERT OR IGNORE INTO EXPTE VALUES ('2026-0815', 'Habilitación de comercio - Almacén Los Pinos', 'Juan Gómez', '28111222', 'EN TRAMITE', 'Bromatología', '2026-11-03')`,
		`INSERT OR IGNORE INTO EXPTE VALUES ('2026-0902', 'Certificado de libre deuda', 'María López', '33444555', 'FINALIZADO', 'Archivo', '2026-11-20')`,
		`INSERT OR IGNORE INTO PASES VALUES (1, '2026-0815', '2026-11-03', 'Mesa de Entradas', 'Ingreso del expediente')`,
		`INSERT OR IGNORE INTO PASES VALUES (2, '2026-0815', '2026-11-10', 'Secretaría de Producción', 'Revisión de documentación')`,
		`INSERT OR IGNORE INTO PASES VALUES (3, '2026-0815', '2026-12-01', 'Bromatología', 'Inspección del local pendiente')`,
		`INSERT OR IGNORE INTO PASES VALUES (4, '2026-0902', '2026-11-20', 'Rentas', 'Emitido')`,
	}
	for _, s := range stmts {
		if _, err := db.Exec(s); err != nil {
			db.Close()
			return nil, err
		}
	}
	return &Sistema{db: db, in: map[string]*incidencia{}}, nil
}

// Cerrar cierra la base.
func (s *Sistema) Cerrar() error { return s.db.Close() }

// Handler expone la API REST (/api/v2), el portal (/portal) y /openapi.json.
func (s *Sistema) Handler() http.Handler {
	m := http.NewServeMux()
	m.HandleFunc("GET /api/v2/catalogo", func(w http.ResponseWriter, r *http.Request) {
		q := strings.ToLower(r.URL.Query().Get("q"))
		out := []tramite{}
		for _, t := range catalogo {
			txt := strings.ToLower(t.Titulo + " " + t.Detalle + " " + t.Dependencia)
			ok := true
			for _, p := range strings.Fields(q) {
				if !strings.Contains(sinAcentos(txt), sinAcentos(strings.TrimSuffix(p, "s"))) {
					ok = false
				}
			}
			if ok {
				out = append(out, t)
			}
		}
		escribir(w, 200, map[string]any{"total": len(out), "items": out})
	})
	m.HandleFunc("GET /api/v2/catalogo/{codigo}", func(w http.ResponseWriter, r *http.Request) {
		for _, t := range catalogo {
			if t.Codigo == r.PathValue("codigo") {
				escribir(w, 200, t)
				return
			}
		}
		escribir(w, 404, map[string]string{"error": "no existe"})
	})
	m.HandleFunc("GET /api/v2/tipos-incidencia", func(w http.ResponseWriter, _ *http.Request) { escribir(w, 200, tipos) })
	m.HandleFunc("POST /api/v2/incidencias", func(w http.ResponseWriter, r *http.Request) {
		var in incidencia
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&in); err != nil || in.Tipo == "" || in.Texto == "" {
			escribir(w, 400, map[string]string{"error": "faltan datos"})
			return
		}
		s.mu.Lock()
		s.n++
		in.Nro = fmt.Sprintf("INC-%05d", s.n)
		in.Estado = "PENDIENTE"
		in.Alta = time.Now().Format("2006-01-02 15:04")
		s.in[in.Nro] = &in
		s.mu.Unlock()
		escribir(w, 201, in)
	})
	m.HandleFunc("GET /api/v2/incidencias/{nro}", func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		in, ok := s.in[r.PathValue("nro")]
		s.mu.Unlock()
		if !ok {
			escribir(w, 404, map[string]string{"error": "no existe"})
			return
		}
		escribir(w, 200, in)
	})
	m.HandleFunc("GET /portal/municipio", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		portal.Execute(w, nil)
	})
	m.HandleFunc("GET /openapi.json", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(OpenAPI))
	})
	return m
}

var portal = template.Must(template.New("p").Parse(`<!doctype html><html lang="es"><head><meta charset="utf-8"><title>Villa Ejemplo - Municipio</title></head>
<body><header><h1>Municipalidad de Villa Ejemplo</h1></header>
<main><section class="contacto">
<p>Teléfono: <span id="tel">(ejemplo) 0343 555-0100</span></p>
<p>Dirección: <span id="domicilio">(ejemplo) San Martín 250</span></p>
<p class="horario">Lunes a viernes de 7:30 a 13:30</p>
</section></main></body></html>`))

func escribir(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v)
}

var acentos = strings.NewReplacer("á", "a", "é", "e", "í", "i", "ó", "o", "ú", "u")

func sinAcentos(s string) string { return acentos.Replace(s) }

// OpenAPI describe la API heredada, tal como la publicaría el proveedor.
const OpenAPI = `{
  "openapi": "3.0.3",
  "info": {"title": "Sistema de Gestión Villa Ejemplo", "version": "2.4"},
  "paths": {
    "/api/v2/catalogo": {"get": {"operationId": "listarCatalogo", "summary": "Busca en el catálogo de trámites",
      "parameters": [{"name": "q", "in": "query", "schema": {"type": "string"}}],
      "responses": {"200": {"content": {"application/json": {"schema": {"type": "object", "properties": {
        "total": {"type": "integer"}, "items": {"type": "array", "items": {"$ref": "#/components/schemas/Tramite"}}}}}}}}}},
    "/api/v2/catalogo/{codigo}": {"get": {"operationId": "verTramiteCatalogo", "summary": "Detalle de un trámite del catálogo",
      "parameters": [{"name": "codigo", "in": "path", "required": true, "schema": {"type": "string"}}],
      "responses": {"200": {"content": {"application/json": {"schema": {"$ref": "#/components/schemas/Tramite"}}}}}}},
    "/api/v2/tipos-incidencia": {"get": {"operationId": "tiposIncidencia", "summary": "Tipos de incidencia que puede cargar un vecino",
      "responses": {"200": {"content": {"application/json": {"schema": {"type": "array", "items": {"type": "object", "properties": {
        "cod": {"type": "string"}, "desc": {"type": "string"}}}}}}}}}},
    "/api/v2/incidencias": {"post": {"operationId": "altaIncidencia", "summary": "Alta de una incidencia o reclamo vecinal",
      "requestBody": {"content": {"application/json": {"schema": {"$ref": "#/components/schemas/Incidencia"}}}},
      "responses": {"201": {"content": {"application/json": {"schema": {"$ref": "#/components/schemas/Incidencia"}}}}}}},
    "/api/v2/incidencias/{nro}": {"get": {"operationId": "verIncidencia", "summary": "Estado de una incidencia",
      "parameters": [{"name": "nro", "in": "path", "required": true, "schema": {"type": "string"}}],
      "responses": {"200": {"content": {"application/json": {"schema": {"$ref": "#/components/schemas/Incidencia"}}}}}}}
  },
  "components": {"schemas": {
    "Tramite": {"type": "object", "properties": {
      "codigo": {"type": "string"}, "titulo": {"type": "string"}, "dependencia": {"type": "string"}, "detalle": {"type": "string"},
      "requisitos_txt": {"type": "string", "description": "requisitos separados por punto y coma"},
      "arancel": {"type": "string"}, "demora": {"type": "string"}, "lugar": {"type": "string"}, "web": {"type": "boolean"}}},
    "Incidencia": {"type": "object", "properties": {
      "nro_incidencia": {"type": "string"}, "tipo": {"type": "string"}, "texto": {"type": "string"}, "ubicacion": {"type": "string"},
      "solicitante": {"type": "object", "properties": {"nom": {"type": "string"}, "doc": {"type": "string"}}},
      "estado_desc": {"type": "string", "enum": ["PENDIENTE", "EN PROCESO", "CERRADO", "ANULADO"]},
      "fecha_alta": {"type": "string"}}}
  }}
}`
