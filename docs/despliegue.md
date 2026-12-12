# Despliegue de OpenMuni

Esta guía es para quien pone OpenMuni en producción en un organismo: una
plataforma municipal, un adaptador sobre un sistema existente o el router que
reúne a varios organismos. Todo corre como binarios Go estáticos, sin
dependencias del sistema, con SQLite como única base.

## Piezas

| Binario               | Qué hace                                                        | Puerto por defecto | Estado              |
|-----------------------|-----------------------------------------------------------------|--------------------|---------------------|
| `openmuni-plataforma` | API REST, panel de gestión, MCP (`/mcp`), Open311, datos abiertos, calendarios | 8080 | archivo SQLite      |
| `openmuni-adaptador`  | MCP sobre el sistema que el organismo ya tiene (conector YAML u Open311) | 8084       | ninguno             |
| `openmuni-router`     | MCP único que deriva a cada organismo según el registro         | 8090               | caché en memoria    |
| `sistema-legado`      | sistema municipal simulado, **solo para la demo**               | 8085               | archivo SQLite      |

Las tres piezas principales exponen además:

- `GET /salud`: el proceso responde (para el *liveness* del orquestador).
- `GET /listo`: puede atender (la base abre y tiene todas las migraciones;
  el adaptador alcanza sus fuentes; el router tiene registro). Devuelve 503
  con el detalle en JSON si algo falta. Usarlo como *readiness*.
- `GET /metricas`: métricas en formato de texto de Prometheus
  (`openmuni_http_pedidos_total`, `openmuni_http_duracion_segundos`,
  `openmuni_mcp_llamadas_total`, `openmuni_mcp_duracion_segundos`,
  `openmuni_errores_total`, `openmuni_router_cache_consultas`, ...). Con
  `OPENMUNI_CLAVE_METRICAS` exige `Authorization: Bearer <clave>`; sin ella
  queda abierto, así que en ese caso no lo publiquen fuera de la red interna.

Los registros salen en JSON por la salida de errores, una línea por evento,
con `servicio`, `version` y el id de `pedido` (se respeta el `X-Request-Id`
que llega si tiene un formato válido, si no se genera uno; se devuelve en la
respuesta, así se cruza con los registros del proxy). Los
DNI, CUIT, emails, teléfonos y claves se enmascaran antes de escribir.

## Configuración

Cada bandera se puede dar como variable de entorno `OPENMUNI_` + el nombre en
mayúsculas con `_` en lugar de `-`: `-url-publica` es `OPENMUNI_URL_PUBLICA`,
`-detras-de-proxy` es `OPENMUNI_DETRAS_DE_PROXY`. Si se dan las dos, gana la
línea de comandos. `openmuni-plataforma -h` lista todas.

Plataforma:

| Variable                       | Para qué                                                                 |
|--------------------------------|--------------------------------------------------------------------------|
| `OPENMUNI_DB`                  | archivo SQLite (en la imagen, `/datos/openmuni.db`)                      |
| `OPENMUNI_SEMILLA`             | contenido inicial del organismo (solo se carga si la base está vacía)    |
| `OPENMUNI_URL_PUBLICA`         | `https://...` con la que la ven los vecinos: links de pago, certificados, calendarios, Open311 |
| `OPENMUNI_DETRAS_DE_PROXY`     | `true` si hay un proxy delante (ver TLS)                                  |
| `OPENMUNI_CONTACTO`            | email institucional que se publica en Open311, datos abiertos y el descriptor |
| `OPENMUNI_CLAVE_GESTION`       | clave de la API de gestión y del panel (vacía: cerrados)                 |
| `OPENMUNI_CLAVE_CONFIRMACION`  | firma los tokens de confirmación del MCP; 32+ caracteres; la misma en todas las réplicas |
| `OPENMUNI_CLAVE_CERTIFICADOS`  | HMAC de los códigos de verificación de certificados; 32+ caracteres      |
| `OPENMUNI_OPEN311_CLAVES`      | integraciones Open311 que pueden cargar reclamos: `nombre:clave,...` (claves de 24+ caracteres) |
| `OPENMUNI_CLAVE_METRICAS`      | protege `/metricas`                                                      |
| `OPENMUNI_NIVEL_LOG`           | `debug`, `info`, `warn` o `error`                                        |

Adaptador: `OPENMUNI_CONECTOR` (YAML) o `OPENMUNI_OPEN311` (+ `OPENMUNI_ID`,
`OPENMUNI_NOMBRE`, `OPENMUNI_PROVINCIA`, `OPENMUNI_CONECTOR_OPEN311_API_KEY`).
Los secretos del conector van siempre como `${VARIABLE}` en el YAML, nunca
escritos en el archivo.

Router: `OPENMUNI_REGISTRO`, `OPENMUNI_TIMEOUT`, `OPENMUNI_TIMEOUT_ESCRITURA`,
`OPENMUNI_CACHE` (vida de la caché de lecturas no personales; negativo la
apaga), `OPENMUNI_MAX_CONCURRENCIA`, `OPENMUNI_MAX_POR_HOST`.

Las claves se generan con algo como `openssl rand -base64 36` y se guardan en
el gestor de secretos del organismo, no en el repositorio ni en el compose.

## Contenedores

`deploy/Dockerfile` arma una sola imagen (etapa de compilación con Go,
etapa final `distroless/static` sin shell, usuario 65532, certificados raíz y
zona horaria incluidos). Por defecto arranca la plataforma; las otras piezas se
eligen con `--entrypoint`:

```sh
docker build -f deploy/Dockerfile -t openmuni .
docker run --rm -p 127.0.0.1:8080:8080 -v openmuni-datos:/datos \
  -e OPENMUNI_CLAVE_GESTION -e OPENMUNI_CLAVE_CONFIRMACION openmuni
```

`deploy/docker-compose.yml` levanta la demo completa (plataforma de
Libertador San Martín, sistema legado simulado con su adaptador y el router):

```sh
docker compose -f deploy/docker-compose.yml up --build
# router en http://127.0.0.1:8090/mcp
```

Los contenedores corren con raíz de solo lectura, sin capacidades y con
`no-new-privileges`; solo escriben en el volumen `/datos` y en `/tmp`. Los
puertos se publican en `127.0.0.1`: hacia afuera se sale por el proxy.
`go test ./deploy` verifica que el Dockerfile y el compose sigan apuntando a
binarios, banderas, variables y archivos que existen.

Sin contenedores, `go build -o bin/ ./cmd/...` deja los binarios; con systemd
alcanza una unidad por pieza con `User=` propio, `ReadWritePaths=` a la
carpeta de datos y `EnvironmentFile=` para las claves.

## TLS y proxy

OpenMuni no termina TLS: se pone detrás de un proxy (Caddy, nginx, el balanceador
del proveedor) que sirve `https://` y reenvía a `127.0.0.1:8080`. Entonces:

- `OPENMUNI_DETRAS_DE_PROXY=true`: toma la IP del vecino de la última entrada
  de `X-Forwarded-For` (para los límites por IP) y marca la cookie del panel
  como `Secure`. Sin proxy delante **no** lo activen: cualquiera podría
  falsear su IP.
- `OPENMUNI_URL_PUBLICA=https://muni.example.gob.ar`: los links que se le dan
  al vecino (pago, certificado, calendario, descriptor) usan esta dirección.
- El proxy tiene que pasar `X-Forwarded-For` y `X-Request-Id`, no recortar
  `/mcp` (usa streaming HTTP: desactivar el *buffering* de respuestas). La
  plataforma ya corta los cuerpos demasiado grandes.
- `/metricas` y la gestión (`/api/gestion/`, `/panel`) conviene
  restringirlos por red en el proxy además de la clave.

Ejemplo mínimo con Caddy:

```
muni.example.gob.ar {
	reverse_proxy 127.0.0.1:8080 {
		flush_interval -1
	}
}
```

El router valida que cada organismo del registro use `https://` salvo que
esté en la red propia, y nunca sigue redirecciones hacia otro servidor.

## Respaldo

La plataforma es un archivo SQLite en modo WAL. No copien el archivo con `cp`
mientras corre (quedaría inconsistente sin el `-wal`). Usen el respaldo en
caliente, que hace `VACUUM INTO` (copia consistente y compactada, sin frenar a
la plataforma) y verifica la copia con `PRAGMA integrity_check`:

```sh
openmuni-plataforma respaldo -db /datos/openmuni.db -destino /datos/respaldo-$(date +%F).db
# en contenedor:
docker compose -f deploy/docker-compose.yml exec plataforma \
  /usr/local/bin/openmuni-plataforma respaldo -destino /datos/respaldo-2026-12-12.db
```

Con `sqlite3` a mano es equivalente `sqlite3 openmuni.db "VACUUM INTO '/ruta/respaldo.db'"`.
Después llévense la copia fuera del servidor (cifrada: tiene datos personales
de vecinos) y bórrenla de `/datos`. Recomendado: diario, con 30 días de
retención, y una prueba de restauración por trimestre (levantar una plataforma
con `-db` apuntando a la copia y mirar `/listo`).

Restaurar: detener la plataforma, reemplazar `openmuni.db` por la copia,
borrar `openmuni.db-wal` y `openmuni.db-shm` si quedaron, y arrancar.

## Actualizar

1. Respaldar (arriba).
2. Leer las notas de la versión: el perfil MCP versiona sus capacidades, y el
   router y los asistentes las negocian, así que una plataforma nueva convive
   con routers viejos.
3. Reemplazar el binario o la imagen y reiniciar. Las migraciones
   (`internal/plataforma/migraciones/`) se aplican solas al abrir la base, en
   una transacción: o entran todas o ninguna. Quedan anotadas en
   `migraciones_aplicadas`, y `/listo` responde 503 hasta que estén todas.
4. Volver atrás: un binario viejo se niega a abrir una base migrada por uno
   más nuevo (para no romper datos). Para volver, restaurar el respaldo del
   paso 1.

Con varias réplicas sobre la misma base (mismo disco), actualizar de a una: la
primera que arranca migra; las otras esperan el lock (`busy_timeout`).
Todas tienen que compartir `OPENMUNI_CLAVE_CONFIRMACION`.

## Recursos mínimos

En reposo, con la semilla de ejemplo, la plataforma ocupa unos 30 MB de RAM y
casi nada de CPU; el router y el adaptador, menos. Para un municipio chico o mediano (hasta ~50.000 habitantes):

- Plataforma: 1 vCPU, 512 MB de RAM, 5 GB de disco (base, respaldos locales
  transitorios y registros). La base crece sobre todo con reclamos y
  expedientes: unos pocos KB por trámite.
- Router: 1 vCPU, 256 MB; sin disco propio.
- Adaptador: 0,5 vCPU, 128 MB; su carga la limita el `max_por_segundo` del
  conector para no tumbar el sistema existente.

Todo entra en una sola máquina chica. Lo que sí conviene separar es el
respaldo: siempre fuera de esa máquina.

## Lista de control antes de abrir

- [ ] `OPENMUNI_URL_PUBLICA` con `https://` y el proxy con TLS válido.
- [ ] `OPENMUNI_CLAVE_GESTION`, `OPENMUNI_CLAVE_CONFIRMACION` y
      `OPENMUNI_CLAVE_CERTIFICADOS` definidas y guardadas en el gestor de secretos.
- [ ] `/listo` en 200 y conectado al orquestador o al monitoreo.
- [ ] `/metricas` con clave o cerrado por red.
- [ ] Respaldo diario fuera del servidor y una restauración probada.
- [ ] `openmuni-conformidad -url https://muni.example.gob.ar/mcp` sin FALLA.
