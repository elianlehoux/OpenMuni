<p align="center">
  <img src="assets/banner.svg" alt="OpenMuni: un solo conector MCP para todos los trámites de gobierno" width="100%">
</p>

<p align="center">
  <a href="LICENSE"><img alt="Licencia AGPL-3.0" src="https://img.shields.io/badge/licencia-AGPL--3.0-1A4C96"></a>
  <img alt="Go 1.26" src="https://img.shields.io/badge/Go-1.26-2B7BCB?logo=go&logoColor=white">
  <img alt="Perfil MCP municipal 0.3" src="https://img.shields.io/badge/MCP-perfil_municipal_0.3-74B9F0">
  <img alt="46 herramientas MCP" src="https://img.shields.io/badge/herramientas_MCP-46-0B2545">
  <img alt="Estado: prototipo" src="https://img.shields.io/badge/estado-prototipo-F6B40E">
  <a href="https://github.com/elianlehoux/OpenMuni/actions/workflows/ci.yml"><img alt="CI" src="https://github.com/elianlehoux/OpenMuni/actions/workflows/ci.yml/badge.svg?branch=develop"></a>
</p>

<p align="center">
  <b>No importa en qué municipio del país estés ni qué trámite de gobierno quieras hacer:<br>
  conectás un solo conector a tu asistente de IA y desde ahí podés hacer todo.</b>
</p>

<p align="center">
  <a href="https://openmuni.vercel.app"><b>openmuni.vercel.app</b></a> ·
  <a href="#probalo-en-un-minuto">Probalo</a> ·
  <a href="#cómo-está-armado">Cómo está armado</a> ·
  <a href="#sumar-un-municipio-que-ya-tiene-sistema">Sumar un municipio</a> ·
  <a href="#documentación">Documentación</a> ·
  <a href="#contribuir">Contribuir</a>
</p>

---

OpenMuni es una plataforma municipal open source pensada para la era de los asistentes de IA. Tiene tres piezas que se pueden usar juntas o por separado:

<table>
  <tr>
    <td width="33%" valign="top">
      <h3>🔌 Router MCP</h3>
      El único conector que necesita el vecino. Sabe a qué organismo mandar cada pedido (su municipio, su provincia o la nación), busca en todos a la vez y aplica los permisos de cada organismo.
    </td>
    <td width="33%" valign="top">
      <h3>🧩 Adaptador</h3>
      Enchufa el sistema que el municipio ya tiene (API REST, base de datos o portal web) sin tocarlo. <code>openmuni-mapear</code> lo releva y genera el conector solo; un técnico lo revisa.
    </td>
    <td width="33%" valign="top">
      <h3>🏛️ Plataforma municipal</h3>
      Para el municipio que quiere sistema nuevo: trámites, expedientes, reclamos con cuadrillas, turnos, rentas, faltas y habilitaciones, y un panel con roles por área, auditoría y un MCP para el asistente de cada empleado.
    </td>
  </tr>
</table>

> [!NOTE]
> Prototipo. Todos los datos de los municipios, la provincia y la nación son **de ejemplo**: no son información oficial.

## Probalo en un minuto

Necesitás [Go 1.26](https://go.dev/dl/) o más nuevo.

```sh
make demo        # o: go run ./cmd/openmuni-demo
```

Levanta cuatro organismos y el router en un solo proceso y recorre lo que haría un asistente por una vecina de Puiggari:

<p align="center"><img src="assets/demo.svg" alt="Salida de make demo: la vecina ubica sus organismos, busca un trámite, carga un reclamo con confirmación y lo sigue con el número" width="860"></p>

<details>
<summary><b>Los 13 pasos del recorrido</b></summary>

```
1. Una vecina de Puiggari pregunta dónde hace sus trámites
   municipal  Municipalidad de Libertador San Martín (ejemplo)
   provincial Gobierno de Entre Ríos (ejemplo)
   nacional   Trámites nacionales (ejemplo)
2. Busca "licencia" en todos sus organismos a la vez
3. Reclama por una luminaria en su municipio (primero ve el resumen, después confirma)
4. Más tarde pregunta "¿cómo va mi reclamo?" solo con el número
5. Pregunta qué día pasa la basura y qué farmacia está de turno
6. Busca si alguien encontró un perro (el contacto solo aparece si quien reportó lo autorizó)
7. Consulta la deuda de tasas de su casa y genera la boleta (el pago lo hace ella, con el código o el link)
8. Pide el libre deuda de la casa y el escribano lo verifica con el número y el código
9. Consulta las multas de su auto y genera la boleta con el descuento por pago voluntario
10. Quiere abrir una panadería: mira los requisitos e inicia la habilitación
11. Consulta un expediente en Villa Ejemplo, que tiene un sistema viejo enchufado con un conector generado
12. Saca turno para renovar el DNI en el organismo nacional
13. Intenta iniciar un trámite nacional online, que el registro deja bloqueado para el router
```

</details>

Después, del otro lado del mostrador: el operador de Alumbrado conecta su propio asistente al MCP del personal (`/mcp/gestion`), ve el reclamo de la vecina con sus datos enmascarados, lo toma en dos pasos, deja una nota interna y le responde. Una asignación masiva sin permiso se rechaza, la jefa del área mira el tablero y la demo verifica la cadena de auditoría. Ver [Gestión municipal](docs/modulos/gestion-municipal.md).

`make test` corre todas las pruebas, incluida una de punta a punta con el mismo recorrido.

## Conectarlo a Claude u otro asistente

```sh
make levantar    # cada pieza en su proceso; router en http://127.0.0.1:8090/mcp
```

Para Claude Desktop, compilá (`make build`) y usá [ejemplos/claude-desktop.json](ejemplos/claude-desktop.json) con las rutas de tu máquina. El router también acepta conexiones MCP por HTTP en `/mcp`.

## Cómo está armado

<p align="center"><img src="assets/arquitectura.svg" alt="El asistente del vecino se conecta al router OpenMuni, que habla el perfil MCP municipal con la plataforma, otros organismos y el adaptador de sistemas existentes" width="100%"></p>

El **perfil MCP municipal** (versión 0.3) es el mismo contrato para todos los organismos. Tiene un núcleo de doce herramientas: `info_municipio`, `buscar_tramites`, `ver_tramite`, `iniciar_tramite`, `consultar_expediente`, `listar_categorias_reclamo`, `crear_reclamo`, `consultar_reclamo`, `listar_servicios_turnos`, `turnos_disponibles`, `reservar_turno` y `cancelar_turno`. Encima, cada organismo puede ofrecer módulos opcionales, que declara como capacidades en el descriptor de `info_municipio` (28 herramientas más, 40 en total):

| Módulo | Herramientas | Documentación |
|---|---|---|
| Información y avisos | `donde_hago`, `contacto_de_area`, `farmacias_de_turno`, `que_dia_pasa_la_basura`, `avisos_vigentes` | [servicios al vecino](docs/modulos/servicios-al-vecino.md) |
| Reclamos, turnos y expedientes a fondo | `sumarse_a_reclamo`, `reabrir_reclamo`, `calificar_reclamo`, `consultar_turno`, `buscar_turnos`, `reprogramar_turno`, `responder_observacion` | [servicios al vecino](docs/modulos/servicios-al-vecino.md) |
| Mascotas | `registrar_mascota`, `reportar_mascota_perdida`, `reportar_mascota_encontrada`, `buscar_mascotas_perdidas` | [servicios al vecino](docs/modulos/servicios-al-vecino.md) |
| Rentas y libre deuda | `consultar_deuda`, `generar_boleta`, `simular_plan_de_pago`, `emitir_libre_deuda`, `verificar_certificado` | [rentas, faltas y habilitaciones](docs/modulos/rentas-faltas-habilitaciones.md) |
| Faltas | `consultar_multas`, `generar_boleta_multa`, `presentar_descargo` | [rentas, faltas y habilitaciones](docs/modulos/rentas-faltas-habilitaciones.md) |
| Habilitaciones | `requisitos_habilitacion`, `consultar_habilitacion`, `verificar_comercio_habilitado`, `iniciar_habilitacion` | [rentas, faltas y habilitaciones](docs/modulos/rentas-faltas-habilitaciones.md) |

Las que cambian algo van en dos pasos: la primera llamada devuelve un resumen y un `token_confirmacion`, y solo actúan cuando se repite con ese token, después de que el vecino dice que sí (`confirmado=true` quedó obsoleto y no ejecuta nada). Ninguna paga ni firma por el vecino: una boleta da el código y el link para que pague él. El router publica las 40 y suma las suyas (`ubicar_vecino`, `listar_organismos`, `que_puedo_hacer`, `herramientas_de_organismo`, `usar_herramienta` y `consultar_seguimiento`, que encuentra un reclamo, turno o expediente solo con su número): 46 en total.

Además del MCP, la plataforma habla estándares abiertos ([interoperabilidad](docs/interoperabilidad.md)): reclamos por **Open311 GeoReport v2** para otras aplicaciones, **datos abiertos** (catálogo DCAT, CSV y JSON con licencia CC-BY 4.0, sin datos personales), **calendarios iCal** de recolección y de cada turno reservado, y un descriptor en `/.well-known/openmuni.json` con el que un router arma su registro (`openmuni-router registro importar`). Un municipio que ya tiene Open311 entra con `openmuni-adaptador -open311`. Para ponerlo en producción (contenedores, TLS, respaldo, métricas en `/metricas`, `/salud` y `/listo`) está la [guía de despliegue](docs/despliegue.md).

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
| `openmuni-router` | El conector único del vecino (`-stdio` o HTTP en `/mcp`); `registro importar\|validar` arma su registro desde los descriptores |
| `openmuni-plataforma` | Plataforma de un municipio: API REST, panel de gestión, MCP de vecinos (`/mcp`) y del personal (`/mcp/gestion`), Open311 y datos abiertos. `-crear-admin` da de alta el primer administrador; `respaldo` copia la base en caliente |
| `openmuni-adaptador` | Expone un sistema existente con el perfil MCP a partir de un conector YAML o de una API Open311 |
| `openmuni-mapear` | Genera el conector de un sistema existente |
| `openmuni-conformidad` | Prueba si un servidor MCP cumple el perfil municipal |
| `openmuni-demo` | Todo junto, con el recorrido de ejemplo |
| `sistema-legado` | Sistema municipal "viejo" simulado, para probar el adaptador |

## Documentación

- [Visión y hoja de ruta](docs/vision-y-hoja-de-ruta.md): escala provincial y nacional, identidad del vecino, permisos y lo que falta.
- [Decisión de stack](docs/decision-stack.md): por qué Go (comparado con Rust, TypeScript y Python).
- [Servicios al vecino](docs/modulos/servicios-al-vecino.md): información útil, avisos, reclamos, turnos y expedientes a fondo, y mascotas.
- [Gestión municipal](docs/modulos/gestion-municipal.md): el lado del empleado, con usuarios y roles por área, auditoría encadenada, bandeja, ventanilla, tablero, panel sin JavaScript, avisos por email y MCP del personal en `/mcp/gestion`.
- [Rentas, libre deuda, faltas y habilitaciones](docs/modulos/rentas-faltas-habilitaciones.md): deuda y boletas con código de pago, certificados verificables, multas con descuento y descargo, habilitaciones por etapas.
- [Interoperabilidad](docs/interoperabilidad.md): Open311, datos abiertos, calendarios, descubrimiento y registro federado; identidad (Mi Argentina, OIDC) como trabajo futuro.
- [Despliegue](docs/despliegue.md): contenedores, configuración `OPENMUNI_*`, TLS detrás de un proxy, respaldo con `VACUUM INTO`, actualización y recursos mínimos.
- [Relevamiento de funciones municipales](docs/catalogo-munidigital.md): los módulos que ofrece hoy el mercado y cuáles cubre OpenMuni.

OpenMuni es un proyecto independiente, escrito desde cero. No usa código, textos ni diseño de ningún producto comercial; el relevamiento solo describe funciones públicas.

## Contribuir

El repositorio tiene dos ramas largas: `main` es **producción** (la última versión publicada) y `develop` es **desarrollo** (la próxima versión, y la rama por defecto). Cualquier aporte sale de `develop` en una rama propia y vuelve a `develop` por pull request, con la CI en verde y una revisión. A `main` solo entran versiones desde `develop` y arreglos urgentes desde `hotfix/*`.

Los pasos, las convenciones y cómo se publica una versión están en [CONTRIBUTING.md](CONTRIBUTING.md). Leé también el [código de conducta](CODE_OF_CONDUCT.md); las vulnerabilidades se reportan en privado, como dice [SECURITY.md](SECURITY.md).

La landing del proyecto, [openmuni.vercel.app](https://openmuni.vercel.app), vive en [`landing/`](landing/) y se publica sola desde `main`.

## Licencia

OpenMuni es software libre bajo la [GNU AGPL v3.0](LICENSE): podés usarlo, estudiarlo, modificarlo y redistribuirlo. Quien distribuya una versión modificada, o la ofrezca como servicio web, tiene que publicar su código con la misma licencia.

---

<p align="center">
  <img src="assets/logo.svg" width="56" alt=""><br>
  <sub>Hecho en Argentina, para cualquier municipio del país.</sub>
</p>
