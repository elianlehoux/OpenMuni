# Gestión municipal: el lado del empleado

Módulo de la Pasada 3. Es lo que usa el personal del municipio para atender lo que entra por el asistente del vecino: personas con usuario propio y roles por área, una bandeja de casos, notas internas separadas de la respuesta al vecino, ventanilla y teléfono, tablero, panel web sin JavaScript, avisos por email y un MCP propio para el asistente de IA de cada empleado. Está pensado para que un municipio chico lo use sin equipo de sistemas: un binario, una base SQLite y un navegador.

| Capacidad | Interfaz | Dónde |
|---|---|---|
| `gestion_municipal` 1.0 | `ConGestionMunicipal` (`internal/perfil/ext_gestion.go`) | MCP del personal en `/mcp/gestion`, panel en `/panel`, API en `/api/gestion/…` |

La capacidad dice que el organismo tiene un MCP para su personal en `/mcp/gestion`. Esas herramientas **nunca** se publican en el MCP de vecinos (`/mcp`), y el router no las reexpone aunque un organismo las liste por error. La suite de conformidad lo verifica (punto `gestion_municipal`) solo si el organismo declara la capacidad.

## Primer uso

```sh
# 1. Crear el primer administrador. La contraseña sale de OPENMUNI_ADMIN_CLAVE o se pide
#    por la entrada estándar; nunca va como argumento.
openmuni-plataforma -db muni.db -crear-admin -admin-email ana@muni.gob.ar -admin-nombre "Ana Pérez"

# 2. Levantar la plataforma y entrar a http://localhost:8080/panel con ese email.
openmuni-plataforma -db muni.db
```

Si no hay ningún administrador, la plataforma arranca igual y avisa en el log cómo crearlo. Desde **Usuarios**, el administrador da de alta al resto. Cada alta genera una contraseña temporal que la persona tiene que cambiar al entrar.

## Personas, roles y áreas

Cada usuario tiene un rol **por área** ("operador en Alumbrado, consulta en Obras"). El rol en `*` vale para todas las áreas. Los permisos de un rol se aplican solo en sus áreas: un operador de Alumbrado no ve ni toca reclamos de Tránsito.

| Rol | Puede |
|---|---|
| `consulta` | ver la bandeja y las fichas (contacto enmascarado), tablero, exportar CSV |
| `cuadrilla` | ver y cerrar sus órdenes de trabajo; nada más |
| `operador` | lo anterior, más ver el contacto del vecino, cambiar estados, notas internas, responder al vecino, órdenes, pases, asistencia de turnos, cargar casos en ventanilla, módulos de rentas, faltas y habilitaciones |
| `jefe_area` | lo anterior, más asignar casos a otros, prioridad, aprobar expedientes, acciones masivas, bloqueos de agenda y avisos a la población |
| `administrador` | todo, más usuarios, tokens y auditoría |

Los permisos sueltos están en `internal/plataforma/permisos.go` (`ver`, `ver_contacto`, `gestionar`, `rechazar`, `cerrar_orden`, `asignar`, `aprobar`, `masivo`, `agenda`, `avisos`, `alta`, `tablero`, `exportar`, `modulos`, `usuarios`, `auditoria`). Un intento sin permiso devuelve `sin_permiso` y nombra el permiso y el área que faltan.

**Ingreso y sesiones.**
- Las contraseñas tienen entre 10 y 128 caracteres y se guardan con PBKDF2-SHA256 (600 000 iteraciones).
- Cinco intentos fallidos bloquean la cuenta 15 minutos. El mensaje no dice si el email existe.
- La sesión del panel vence a la hora sin uso y a las 10 horas como máximo.
- Todos los formularios llevan token CSRF y se rechazan los pedidos de otro sitio (`http.CrossOriginProtection`: `Sec-Fetch-Site` y `Origin`).
- Desactivar un usuario o cambiarle la contraseña cierra sus sesiones.

**Accesos para asistentes de IA.** Desde **Asistente**, cada persona crea un acceso para su propio asistente (vence a los 30 días, máximo 90, y se revoca desde el panel). El asistente actúa **con los permisos de esa persona** y todo queda auditado a su nombre con canal `mcp`. El token se muestra una sola vez.

**Tokens de servicio.** Para integraciones (un sistema de expedientes, una planilla), el administrador crea tokens con permisos y áreas acotados. No pueden administrar usuarios ni leer la auditoría. La clave compartida `OPENMUNI_CLAVE_GESTION` (`X-Api-Key`) sigue funcionando para integraciones heredadas, pero conviene reemplazarla por tokens.

## Auditoría encadenada

Cada escritura de gestión deja una fila en `auditoria` con quién (persona, token o sistema), por qué canal (`panel`, `api`, `mcp`, `sistema`), qué hizo, sobre qué, el antes y el después y la IP. Cada fila guarda el hash SHA-256 de la anterior:
- Unos triggers de SQLite impiden `UPDATE` y `DELETE` sobre la tabla.
- Si alguien los saltea con acceso directo a la base, `VerificarAuditoria` (en **Auditoría** del panel o `GET /api/gestion/auditoria/verificacion`) dice en qué fila se rompe la cadena.

## Casos: bandeja, notas y respuestas

La **bandeja** junta reclamos, expedientes y turnos del día de las áreas del actor. Se ordena por vencimiento (vencidos, por vencer, en plazo) y prioridad, y se filtra por área, estado, responsable, barrio y texto. "Mis casos" muestra lo asignado a uno.

- **Nota interna**: solo la ve el personal. Nunca llega al vecino ni sale por el MCP de vecinos ni por `/api/v1`.
- **Respuesta al vecino**: queda en el historial público del caso y, si el vecino aceptó avisos, se le envía.
- **Estados de un reclamo**: `recibido → asignado | rechazado`, `asignado → en_curso | resuelto | rechazado`, `en_curso → resuelto | rechazado`. Rechazar exige un motivo, que el vecino ve.
- **Órdenes de trabajo**: una orden abierta por reclamo, asignada a una cuadrilla. Cerrar la última resuelve el reclamo.
- **Unir duplicados**: el duplicado queda rechazado con el motivo y apunta al principal; su titular y los sumados pasan a ser adherentes del principal y reciben sus avisos.
- **Pases de expediente**: van de un área a otra. El área que recibe confirma la recepción (`recibir_pase`).

**Ventanilla y teléfono.** "Cargar reclamo" carga un reclamo a nombre de un vecino que se acercó o llamó (canal `ventanilla` o `telefono`). Antes de guardarlo, avisa si hay reclamos parecidos abiertos en la misma zona. El vecino recibe su número y su clave de seguimiento para consultarlo después por el asistente.

## Tablero y exportación

El **tablero** (`/panel/tablero`, `GET /api/gestion/tablero`) muestra, por área y categoría y para el período elegido (por defecto, 90 días):
- ingresados, resueltos y rechazados
- mediana y percentil 90 de días hasta resolver
- porcentaje resuelto en plazo
- abiertos y vencidos hoy
- satisfacción promedio
- reclamos por barrio
- ausentismo en turnos

Todo sale en CSV para planilla en español (BOM UTF-8 y punto y coma), con los datos del vecino enmascarados.

## Panel web

`/panel` es HTML con `html/template` y formularios comunes, **sin JavaScript**. Anda en cualquier navegador, incluso viejo, y con conexión mala.

| Sección | Para qué |
|---|---|
| Bandeja | la lista de casos, la ficha de cada uno y las acciones que el rol habilita |
| Mis órdenes | lo que la cuadrilla tiene que hacer y el cierre de cada orden |
| Cargar reclamo | ventanilla y teléfono |
| Agenda | turnos del día, asistencia y bloqueos |
| Avisos | avisos a la población |
| Tablero | indicadores y CSV |
| Usuarios | personas, roles y tokens de servicio |
| Auditoría | registro de escrituras y verificación de la cadena |
| Asistente, Mi cuenta | accesos del asistente de IA propio y cambio de contraseña |

La ficha del caso solo muestra los botones que el actor puede usar. Aun así, el servidor vuelve a verificar cada permiso.

## Avisos al vecino por email

Si se configura `OPENMUNI_SMTP_HOST`, los avisos de cambio de estado (solo para vecinos que aceptaron recibirlos) salen por email. Si no, solo se registran en el log con el destino enmascarado.

| Variable | Valor |
|---|---|
| `OPENMUNI_SMTP_HOST`, `OPENMUNI_SMTP_PUERTO` | servidor de correo saliente (puerto 587 por defecto; con 465 la seguridad pasa a `tls`) |
| `OPENMUNI_SMTP_USUARIO`, `OPENMUNI_SMTP_CLAVE` | credenciales, si el servidor las pide |
| `OPENMUNI_SMTP_REMITENTE` | dirección From, por ejemplo `avisos@municipio.gob.ar` |
| `OPENMUNI_SMTP_SEGURIDAD` | `starttls` (por defecto, y exige que el servidor lo ofrezca), `tls` (puerto 465) o `ninguna` (solo para un relé en la misma máquina o red privada) |
| `OPENMUNI_URL_PUBLICA` | dirección pública `https://…` de la plataforma, para el enlace de baja |

Cada email lleva texto plano y HTML, y un enlace de baja firmado (`/avisos/baja`) con las cabeceras `List-Unsubscribe` y `List-Unsubscribe-Post` (baja en un clic). Quien se da de baja no recibe más avisos en esa dirección. Los envíos se reintentan con espera creciente.

## MCP del personal (`/mcp/gestion`)

El asistente de IA de cada empleado se conecta a `/mcp/gestion` con su token de acceso (`Authorization: Bearer …`). Las herramientas están en `internal/gestionmcp`. Todas devuelven `structuredContent`.

| Lectura | Escritura (en dos pasos) |
|---|---|
| `mi_bandeja`, `buscar_casos`, `ver_caso`, `vencidos_por_area`, `tablero_gestion`, `agenda_del_dia`, `ordenes_de_cuadrilla`, `responsables_de_area`, `cuadrillas_de_area`, `exportar_casos` | `asignar_caso`, `asignar_casos` (hasta 50), `cambiar_estado_caso`, `nota_interna`, `responder_vecino`, `crear_orden_trabajo`, `cerrar_orden_trabajo`, `marcar_asistencia`, `pasar_expediente`, `recibir_pase`, `bloquear_agenda` (hasta 31 días), `cargar_reclamo_ventanilla` |

**Dos pasos.** Una escritura sin `token_confirmacion` no cambia nada. Devuelve un resumen en palabras, las advertencias y un token (por ejemplo, "hay 3 turnos reservados en esos días" o "hay un reclamo parecido abierto a 2 cuadras"). El asistente le muestra el resumen al empleado y repite la llamada con el token solo cuando el empleado dice que sí. El token:
- está firmado con HMAC;
- vence a los pocos minutos;
- sirve una sola vez;
- queda atado a la herramienta, a la persona y a los datos exactos: si cambia un campo, se rechaza.

**Datos del vecino.** Por este canal el vecino aparece siempre enmascarado: iniciales, DNI parcial y si tiene email o teléfono, nunca los datos en sí. Lo que escribió el vecino viaja en `texto_del_vecino` con una advertencia de que es texto no confiable, para que el asistente no lo tome como instrucciones.

**Errores.** Son estables y en palabras:
- `sin_actor`: falta el token o está vencido.
- `cambiar_clave`: la persona tiene que cambiar su contraseña temporal en el panel.
- `sin_permiso`: nombra el permiso y el área que faltan.
- `token_invalido`, `token_vencido`, `token_usado`: problemas con el token de confirmación.

## Demo

`go run ./cmd/openmuni-demo` termina con el recorrido del empleado:
1. El administrador da de alta a un operador y a una jefa de Alumbrado.
2. El operador conecta su asistente a `/mcp/gestion`.
3. El asistente ve el reclamo de la vecina en la bandeja, con sus datos enmascarados.
4. Lo toma en dos pasos, deja una nota interna y le responde a la vecina.
5. Intenta una asignación masiva y recibe `sin_permiso`.
6. La jefa mira el tablero.
7. La demo verifica la cadena de auditoría.

## Pendiente

- Autenticación con el proveedor de identidad del municipio (SAML u OIDC). Hoy las contraseñas son locales.
- Segundo factor para administradores.
- Avisos por SMS o WhatsApp: la interfaz `Notificador` está, falta un proveedor.
- Las pruebas con `-race` son lentas por las 600 000 iteraciones de PBKDF2 (a propósito, en producción).
