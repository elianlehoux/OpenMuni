#!/usr/bin/env bash
# Levanta cada pieza de OpenMuni como un proceso aparte, en los puertos de
# config/registro.yaml, para conectar el router a un asistente de IA.
# Datos de ejemplo. Ctrl+C apaga todo.
set -euo pipefail
cd "$(dirname "$0")/.."
BIN=${BIN:-./bin}
DATOS=${DATOS:-$(mktemp -d)}
go build -o "$BIN/" ./cmd/...

pids=()
trap 'kill "${pids[@]}" 2>/dev/null' EXIT

"$BIN/openmuni-plataforma" -semilla semillas/libertador-san-martin.json -db "$DATOS/lsm.db" -addr 127.0.0.1:8081 & pids+=($!)
"$BIN/openmuni-plataforma" -semilla semillas/provincia-entre-rios.json -db "$DATOS/prov.db" -addr 127.0.0.1:8082 & pids+=($!)
"$BIN/openmuni-plataforma" -semilla semillas/nacional.json -db "$DATOS/nac.db" -addr 127.0.0.1:8083 & pids+=($!)
"$BIN/sistema-legado" -addr 127.0.0.1:8085 -db "$DATOS/legado.db" & pids+=($!)
sleep 1
VILLA_EJEMPLO_API=http://127.0.0.1:8085 VILLA_EJEMPLO_DB="$DATOS/legado.db" \
  "$BIN/openmuni-adaptador" -conector conectores/villa-ejemplo.yaml -addr 127.0.0.1:8084 & pids+=($!)
"$BIN/openmuni-router" -registro config/registro.yaml -addr 127.0.0.1:8090 & pids+=($!)

echo
echo "Router OpenMuni en http://127.0.0.1:8090/mcp (datos en $DATOS). Ctrl+C para salir."
wait
