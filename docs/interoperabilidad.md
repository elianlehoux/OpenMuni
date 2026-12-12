# Interoperabilidad

OpenMuni no quiere ser una isla: además del perfil MCP para asistentes de IA,
la plataforma habla estándares abiertos que ya usan otras herramientas
(aplicaciones de reclamos, portales de datos, calendarios) y se puede sumar a
una red de organismos sin que nadie escriba su registro a mano.

Cada servicio es una capacidad opcional con versión en el `Descriptor` del
perfil (`info_municipio` → `capacidades` y `servicios`), así un router o un
cliente sabe qué ofrece cada organismo y dónde:

| Capacidad                | Versión        | Ruta                               |
|--------------------------|----------------|------------------------------------|
| `open311`                | `georeport-v2` | `/open311/v2/discovery.json`       |
| `datos_abiertos`         | `1.0`          | `/datos/`                          |
| `calendario_turnos`      | `1`            | `/ical/turno/{codigo}?clave=...`   |
| `calendario_recoleccion` | `1`            | `/ical/recoleccion?zona=...`       |
| `descubrimiento`         | `1`            | `/.well-known/openmuni.json`       |

`openmuni-conformidad` revisa estas capacidades (punto «interoperabilidad»)
solo si el organismo las declara.

La regla que atraviesa todo: **ningún servicio público de este documento
publica datos personales** (nombre, DNI, teléfono, email, descripción libre
del vecino, fotos ni domicilio exacto). Las pruebas de cada paquete lo
verifican.

## Open311 GeoReport v2

La plataforma expone sus reclamos con la
[especificación GeoReport v2](https://wiki.open311.org/GeoReport_v2/), en JSON
y XML (`.json` o `.xml` al final de la ruta), bajo `/open311/v2/`:

| Método y ruta                        | Qué hace                                                    |
|--------------------------------------|-------------------------------------------------------------|
| `GET discovery.json`                 | versión, contacto y dirección de la API                     |
| `GET services.json`                  | categorías de reclamo que se pueden cargar                  |
| `GET services/{service_code}.json`   | atributos de la categoría (por ahora, `acepta_avisos`)      |
| `POST requests.json`                 | carga un reclamo; exige `api_key`                           |
| `GET requests.json`                  | reclamos públicos; filtros `service_request_id`, `service_code`, `status`, `start_date`, `end_date` (ventana máxima de 90 días) |
| `GET requests/{id}.json`             | un reclamo                                                  |
| `GET tokens/{token}.json`            | número del reclamo que se cargó con ese token               |

Qué se publica de cada reclamo: número, categoría, estado (`open`/`closed`),
una nota de estado fija (nunca la del empleado), área, fechas, y una
ubicación aproximada: la cuadra solo si la calle está en el callejero de
recolección (si no, el barrio o la zona) y coordenadas redondeadas a tres
decimales (unos 100 m). La descripción que escribió el vecino no sale nunca.

**Cargar reclamos.** Solo integraciones autorizadas, con una clave cada una:

```sh
OPENMUNI_OPEN311_CLAVES="app-vecinal:$(openssl rand -hex 16),seclo:$(openssl rand -hex 16)"
```

Las claves se comparan por huella en tiempo constante. El alta pasa por las
mismas validaciones que el MCP (categoría, ubicación, límites, duplicados);
se guarda con canal `open311` y la integración que la hizo. La respuesta trae
el `service_request_id`, un `token` (con `GET tokens/{token}` la integración
recupera el número) y la `clave_seguimiento`, que la integración le tiene que
dar al vecino para que consulte el detalle de su reclamo. Los reintentos con
la misma cabecera `Idempotency-Key` no duplican el reclamo. Los datos de
contacto que la integración mande (`email`, `phone`, nombre) se usan para
avisarle al vecino si lo pidió, y no se vuelven a publicar.

**Sumar un municipio que ya tiene Open311.** El adaptador habla Open311 como
fuente: con eso el municipio entra al router sin escribir un conector.

```sh
OPENMUNI_CONECTOR_OPEN311_API_KEY=... openmuni-adaptador \
  -open311 https://reclamos.ejemplo.gob.ar/open311/v2 \
  -id ejemplo -nombre "Municipalidad de Ejemplo" -provincia "Entre Ríos"
```

o dentro de un conector YAML, como una fuente más:

```yaml
fuentes:
  reclamos311:
    tipo: open311
    base: https://reclamos.ejemplo.gob.ar/open311/v2
    api_key: ${OPENMUNI_CONECTOR_OPEN311_API_KEY}   # solo como variable
    jurisdiccion: ejemplo.gob.ar                    # si el servidor la pide
```

El adaptador traduce `listar_categorias_reclamo`, `crear_reclamo` (con la
misma vista previa y `token_confirmacion` del perfil) y `consultar_reclamo`,
no sigue redirecciones hacia otro servidor y limita los pedidos por segundo.
Si la conexión se corta justo después de mandar un alta, responde que no
pudo confirmar el resultado en lugar de reintentar a ciegas.

## Datos abiertos

`/datos/` publica un catálogo [DCAT](https://www.w3.org/TR/vocab-dcat-3/)
simple (`/datos/catalogo.json`) y cada conjunto en CSV (UTF-8, con
encabezado) y JSON (`/datos/{id}.csv`, `/datos/{id}.json`), con licencia
[CC-BY 4.0](https://creativecommons.org/licenses/by/4.0/deed.es):

| Conjunto          | Contenido                                                             | Actualización |
|-------------------|-----------------------------------------------------------------------|---------------|
| `reclamos`        | categoría, área, ubicación aproximada, fechas, estado, días de resolución | diaria    |
| `tramites`        | trámites con área, costo, plazo y si se inician en línea              | semanal       |
| `oficinas`        | oficinas con dirección, horario, accesibilidad y coordenadas          | mensual       |
| `recoleccion`     | días y horarios de recolección por zona y tipo de residuo             | mensual       |
| `obras`           | obras en ejecución con empresa, avance, presupuesto y fechas          | semanal       |
| `farmacias_turno` | cronograma de farmacias de turno                                      | diaria        |

Cada conjunto declara sus columnas con tipo. `internal/datosabiertos` rechaza
al arrancar cualquier columna con nombre de dato personal (`dni`, `cuit`,
`email`, `telefono`, `domicilio`, `descripcion`, `titular`, ...; los
teléfonos y direcciones de oficinas y farmacias van con nombre propio, como
`telefono_oficina`), y las
consultas nombran cada columna: una columna nueva en la base no se cuela sola
en un conjunto. Las celdas de texto se protegen contra inyección de fórmulas
al abrir el CSV en una planilla.

## Calendarios (iCal)

- **Recolección:** `/ical/recoleccion?zona=ID` (o `?barrio=nombre`), público.
- **Turno:** cuando el vecino reserva un turno, la respuesta trae un enlace
  `calendario` (`/ical/turno/{codigo}?clave=...`) para agregarlo a su
  calendario, con dirección, qué llevar y recordatorios un día y dos horas
  antes. La `clave` no es la clave de seguimiento: es un HMAC derivado que
  solo sirve para leer ese `.ics`, que no lleva nombre ni DNI. Si el turno se
  cancela, el evento pasa a `STATUS:CANCELLED` y los calendarios suscriptos
  lo tachan solos. Hace falta `OPENMUNI_URL_PUBLICA` para que se ofrezca.

Las descripciones del router le piden al asistente que le pase el enlace al
vecino tal cual, sin abrirlo ni publicarlo.

## Descubrimiento y registro federado

Cada plataforma publica `/.well-known/openmuni.json` (formato
`openmuni-descubrimiento/1`): id, nombre, nivel, provincia, código INDEC si
lo tiene, localidades, dirección MCP, versión del perfil, capacidades y
contacto institucional. Un router arma o actualiza su registro desde esas
direcciones:

```sh
openmuni-router registro importar -registro config/registro.yaml \
  -salida config/registro.yaml https://muni-a.gob.ar https://muni-b.gob.ar
openmuni-router registro importar -lista organismos.txt > registro.yaml
openmuni-router registro validar -registro config/registro.yaml -en-linea
```

Al importar se valida cada descriptor (formato, id, nivel, que el MCP sea
`https` y esté en el mismo dominio que publicó el descriptor, versión del
perfil) y se conserva lo que el operador del router decidió a mano
(herramientas bloqueadas, extensiones, temas). No se siguen redirecciones y
la respuesta se corta a 64 KiB. El registro sigue siendo un archivo revisable:
importar no conecta a nadie sin que alguien lo lea y lo despliegue.

El router además recuerda por unos minutos (`OPENMUNI_CACHE`, 2 minutos por
defecto) las lecturas que no dependen del vecino (catálogo de trámites,
información útil, farmacias de turno), nunca las que llevan DNI, número de
expediente, dirección u otro dato personal.

## Trabajo futuro: Mi Argentina y OIDC

Hoy el vecino se identifica ante cada organismo con los datos que le pide el
trámite y una clave de seguimiento. Integrarse con identidades del Estado
(Mi Argentina, o el proveedor OIDC de una provincia) permitiría que el vecino
vea todos sus trámites sin dictar su DNI al asistente. Va con cuidado, y no
está implementado:

- Requiere un convenio formal con el organismo que administra la identidad,
  registrar a OpenMuni como cliente y cumplir sus condiciones de uso; nada de
  esto se puede hacer desde el código.
- El asistente de IA **nunca** debe ver ni manejar credenciales: el flujo
  sería OAuth 2.1 con PKCE iniciado por el cliente MCP (como prevé la
  especificación de autorización de MCP), con tokens de alcance mínimo y vida
  corta, y la plataforma validando el token, no el modelo.
- El nivel de garantía de identidad tiene que alcanzar para lo que se pide:
  consultar el estado de un reclamo no es lo mismo que pedir un certificado
  de libre deuda.
- La IA sigue sin pagar ni firmar por el vecino, se identifique como se
  identifique.

Hasta que eso exista, ninguna herramienta debe pedirle al vecino la clave de
Mi Argentina ni de ningún otro servicio.
