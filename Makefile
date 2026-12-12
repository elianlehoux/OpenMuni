.PHONY: test demo build levantar mapear-ejemplo

test:
	go vet ./... && go test ./...

demo:
	go run ./cmd/openmuni-demo

build:
	go build -o bin/ ./cmd/...

levantar:
	bash scripts/levantar-todo.sh

# Vuelve a generar la propuesta de conector para el sistema simulado.
mapear-ejemplo: build
	@d=$$(mktemp -d); ./bin/sistema-legado -addr 127.0.0.1:8085 -db $$d/legado.db & pid=$$!; sleep 1; \
	VILLA_EJEMPLO_API=http://127.0.0.1:8085 VILLA_EJEMPLO_DB=$$d/legado.db ./bin/openmuni-mapear \
	  -openapi http://127.0.0.1:8085/openapi.json -sqlite $$d/legado.db -html http://127.0.0.1:8085/portal/municipio \
	  -id villa-ejemplo -nombre "Municipalidad de Villa Ejemplo (sistema existente, simulado)" -provincia "Entre Ríos" \
	  -base '$${VILLA_EJEMPLO_API}' -dsn 'file:$${VILLA_EJEMPLO_DB}?mode=ro' \
	  -salida conectores/villa-ejemplo.propuesto.yaml -probar; kill $$pid
