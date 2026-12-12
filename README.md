# OpenMuni

**No importa en qué municipio del país estés ni qué trámite de gobierno quieras hacer: conectás un solo conector a tu asistente de IA y desde ahí podés hacer todo.**

OpenMuni es una plataforma municipal open source pensada para la era de los asistentes de IA. Tiene tres piezas que se pueden usar juntas o por separado:

- **Router MCP**: el único conector que necesita el vecino. Sabe a qué organismo mandar cada pedido (su municipio, su provincia o la nación), busca en todos a la vez y aplica los permisos de cada organismo.
- **Adaptador + generador de conectores**: enchufa el sistema que el municipio ya tiene (API REST, base de datos o portal web) sin tocarlo. `openmuni-mapear` lo releva y genera el conector solo; un técnico lo revisa.
- **Plataforma municipal**: para el municipio que quiere sistema nuevo: trámites, expedientes, reclamos con cuadrillas y órdenes de trabajo, turnos y panel de gestión.

> ⚠️ Prototipo. Todos los datos de los municipios, la provincia y la nación son **de ejemplo**: no son información oficial.

## Probalo en un minuto

Necesitás [Go 1.26](https://go.dev/dl/) o más nuevo.

```sh
make demo        # o: go run ./cmd/openmuni-demo
```

Levanta cuatro organismos y el router en un solo proceso y recorre lo que haría un asistente por una vecina de Puiggari:

```
1. Una vecina de Puiggari pregunta dónde hace sus trámites
   municipal  Municipalidad de Libertador San Martín (ejemplo)
   provincial Gobierno de Entre Ríos (ejemplo)
   nacional   Trámites nacionales (ejemplo)
2. Busca "licencia" en todos sus organismos a la vez
3. Reclama por una luminaria en su municipio (primero ve el resumen, después confirma)
4. Consulta un expediente en Villa Ejemplo, que tiene un sistema viejo enchufado con un conector generado
5. Saca turno para renovar el DNI en el organismo nacional
6. Intenta iniciar un trámite nacional que el registro deja bloqueado para el router
```

`make test` corre todas las pruebas, incluida una de punta a punta con el mismo recorrido.

## Conectarlo a Claude u otro asistente

```sh
make levantar    # cada pieza en su proceso; router en http://127.0.0.1:8090/mcp
```

Para Claude Desktop, compilá (`make build`) y usá [ejemplos/claude-desktop.json](ejemplos/claude-desktop.json) con las rutas de tu máquina. El router también acepta conexiones MCP por HTTP en `/mcp`.

## Cómo está armado

```
             Asistente de IA del vecino (Claude, ChatGPT, ...)
                               │  un solo conector MCP
                        ┌──────┴──────┐
                        │   Router    │  registro de organismos, jurisdicción,
                        │  OpenMuni   │  búsqueda en paralelo, permisos
                        └──┬───┬───┬──┘
        perfil MCP municipal (el mismo contrato para todos)
           ┌───────────────┘   │   └────────────────┐
   ┌───────┴───────┐   ┌───────┴───────┐    ┌───────┴────────┐
   │  Plataforma   │   │  Plataforma   │    │   Adaptador    │◄── conector YAML
   │  (municipio)  │   │ (provincia,   │    │                │    generado por
   └───────────────┘   │   nación)     │    └───────┬────────┘    openmuni-mapear
                       └───────────────┘     API · base · portal
                                             del sistema existente
```

El **perfil MCP municipal** son doce herramientas comunes: `info_municipio`, `buscar_tramites`, `ver_tramite`, `iniciar_tramite`, `consultar_expediente`, `listar_categorias_reclamo`, `crear_reclamo`, `consultar_reclamo`, `listar_servicios_turnos`, `turnos_disponibles`, `reservar_turno` y `cancelar_turno`. Las que cambian algo devuelven primero un resumen y solo actúan con `confirmado=true`, después de que el vecino dice que sí.

## Sumar un municipio que ya tiene sistema

```sh
openmuni-mapear \
  -openapi https://sistema.municipio.gob.ar/openapi.json \
  -sqlite expedientes.db \
  -html https://municipio.gob.ar/contacto \
  -id mi-municipio -nombre "Municipalidad de ..." -provincia "..." \
  -salida conectores/mi-municipio.yaml -probar
```

El generador solo lee. Propone cada operación con su nivel de confianza y lo que conviene revisar, y con `-probar` ejecuta las que no cambian nada:

```
  info_municipio              87%  página /portal/municipio
  buscar_tramites             95%  GET /api/v2/catalogo
  ver_tramite                 95%  GET /api/v2/catalogo/{codigo}
                                   ↳ requisitos viene como texto; lo separo por ";" (revisar)
  consultar_expediente        95%  tabla EXPTE + PASES
  crear_reclamo               89%  POST /api/v2/incidencias
  ...
  sin equivalente: iniciar_tramite, listar_servicios_turnos, ...
```

Con `-ia`, además le pide a Claude que revise la propuesta (necesita `ant auth login` o `ANTHROPIC_API_KEY`). Se envía a la API de Anthropic la descripción técnica relevada (endpoints, nombres de tablas y columnas, valores de las columnas de estado y los datos de contacto del portal), nunca filas de la base. Si el modelo declina el pedido, la API reintenta con otro modelo (fallback del lado del servidor). Si lo que devuelve no es un conector válido, o si cambia el organismo, las fuentes (`base`, `dsn`, cabeceras, límites) o agrega variables de entorno que no diste, se descarta entera y queda la propuesta heurística. Un conector revisado por la IA no se ejecuta con `-probar`: hay que leerlo y pedirlo explícitamente con `-probar-ia`.

El ejemplo completo está en [conectores/](conectores/): la propuesta generada para el sistema simulado de Villa Ejemplo y la versión revisada. Con `make mapear-ejemplo` se vuelve a generar.

## Conformidad

`openmuni-conformidad` prueba si un servidor MCP cumple el perfil municipal: la plataforma, un adaptador con su conector o una implementación propia. Corre por MCP la misma suite de contrato que usan las pruebas (`internal/conformidad`) y muestra OK, FALLA u OMITIDO por punto (un punto se omite si el organismo no ofrece esa función).

```bash
# Solo lectura y vistas previas: no cambia nada en el organismo.
go run ./cmd/openmuni-conformidad -url http://localhost:8080/mcp

# Circuito completo: crea un reclamo de prueba, inicia un trámite y reserva y
# cancela un turno. Solo contra un entorno de prueba.
go run ./cmd/openmuni-conformidad -url http://localhost:8080/mcp -escribir

# Si el organismo no permite iniciar trámites, un expediente existente y su DNI
# sirven para probar consultar_expediente.
go run ./cmd/openmuni-conformidad -url http://localhost:8084/mcp -expediente 2026-0815 -dni 28111222
```

Sale con 0 si no hubo fallas y con 1 si algún punto falló, así que sirve en CI. Desde Go: `conformidad.ProbarContrato(t, urlMCP)`.

## Programas

| Comando | Qué hace |
|---|---|
| `openmuni-router` | El conector único del vecino (`-stdio` o HTTP en `/mcp`) |
| `openmuni-plataforma` | Plataforma de un municipio: API REST, panel de gestión y MCP |
| `openmuni-adaptador` | Expone un sistema existente con el perfil MCP a partir de un conector YAML |
| `openmuni-mapear` | Genera el conector de un sistema existente |
| `openmuni-conformidad` | Prueba si un servidor MCP cumple el perfil municipal |
| `openmuni-demo` | Todo junto, con el recorrido de ejemplo |
| `sistema-legado` | Sistema municipal "viejo" simulado, para probar el adaptador |

## Documentación

- [Visión y hoja de ruta](docs/vision-y-hoja-de-ruta.md): escala provincial y nacional, identidad del vecino, permisos y lo que falta.
- [Decisión de stack](docs/decision-stack.md): por qué Go (comparado con Rust, TypeScript y Python).
- [Relevamiento de funciones municipales](docs/catalogo-munidigital.md): los módulos que ofrece hoy el mercado y cuáles cubre OpenMuni.
- [Rentas, libre deuda, faltas y habilitaciones](docs/modulos/rentas-faltas-habilitaciones.md): deuda y boletas con código de pago, certificados verificables, multas con descuento y descargo, habilitaciones por etapas.

OpenMuni es un proyecto independiente, escrito desde cero. No usa código, textos ni diseño de ningún producto comercial; el relevamiento solo describe funciones públicas.

## Licencia

OpenMuni es software libre bajo la [GNU AGPL v3.0](LICENSE): podés usarlo, estudiarlo, modificarlo y redistribuirlo. Quien distribuya una versión modificada, o la ofrezca como servicio web, tiene que publicar su código con la misma licencia.
