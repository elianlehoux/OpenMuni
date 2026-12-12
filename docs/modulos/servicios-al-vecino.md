# Servicios al vecino

Módulos de la Pasada 2 (perfil 0.3): información útil, avisos, reclamos, turnos y expedientes a fondo, y mascotas. Cada uno es una **interfaz opcional** del perfil (`internal/perfil/ext_servicios.go`). Un organismo que no la implementa sigue funcionando y no publica esas herramientas. El que sí la implementa declara la capacidad en el `Descriptor` y la suite de conformidad la exige.

| Capacidad | Interfaz | Herramientas |
|---|---|---|
| `informacion` 1.0 | `ConInformacion` | `donde_hago`, `contacto_de_area`, `farmacias_de_turno`, `que_dia_pasa_la_basura` |
| `avisos` 1.1 | `ConAvisos` | `avisos_vigentes` (con filtro por zona y tipo) |
| `reclamos_avanzados` 1.0 | `ConReclamosAvanzados` | `sumarse_a_reclamo`, `reabrir_reclamo`, `calificar_reclamo` |
| `turnos_avanzados` 1.0 | `ConTurnosAvanzados` | `consultar_turno`, `reprogramar_turno`, `buscar_turnos` |
| `expedientes_avanzados` 1.0 | `ConExpedientesAvanzados` | `responder_observacion` |
| `mascotas` 1.0 | `ConMascotas` | `registrar_mascota`, `reportar_mascota_perdida`, `reportar_mascota_encontrada`, `buscar_mascotas_perdidas` |

El router suma `consultar_seguimiento`: con un número `REC-…`, `TUR-…` o `EXP-…` encuentra el organismo y explica el estado en palabras. La credencial (clave de seguimiento o DNI) se manda solo al organismo que tiene el número, nunca a todos.

Todas las escrituras del vecino pasan por la vista previa y el `token_confirmacion`. La IA nunca paga, firma ni publica datos de contacto sin que el vecino lo diga.

## Información útil

- **`donde_hago`**: busca en las oficinas por nombre, área y palabras clave ("carnet", "antirrábica"). Devuelve dirección, horario, teléfono y qué llevar.
- **`contacto_de_area`**: sin área, devuelve los teléfonos de emergencia y la lista de áreas.
- **`farmacias_de_turno`**: busca por fecha. Sin fecha, devuelve el turno en curso: a las 6 de la mañana sigue la farmacia de ayer, si su turno termina a las 8. Si no hay datos, devuelve una lista vacía y no inventa nada.
- **`que_dia_pasa_la_basura`**: busca por dirección (calle y altura, porque una avenida puede cruzar dos zonas) o por barrio. Para un barrio se exige que coincidan todas las palabras: "Barrio Inventado" no es "Barrio Universitario".
  - En feriado, cada horario tiene su regla: `pasa`, `no_pasa` o `dia_siguiente`. Los feriados salen de la tabla de feriados del municipio, nacionales y asuetos locales.
  - Si la zona no se encuentra, el error `zona_no_encontrada` lista las zonas que existen.
- **`/ical/recoleccion?zona=…|barrio=…`**: calendario iCal (RFC 5545) de las próximas 8 semanas. Usa CRLF, pliega las líneas a 75 octetos, da un UID estable por pasada y las horas en UTC. Se suscribe una vez desde el celular.

## Avisos

Los avisos tienen tipo (`corte`, `obra`, `evento`, `alerta`, `recoleccion`), zona, vigencia y fuente. Se administran por `/api/gestion/avisos` (GET, POST, PUT y DELETE). En `/api/v1/avisos` y en `avisos_vigentes` se publican solo los que están vigentes.

**Avisos al vecino (outbox).** Los cambios de estado de reclamos, turnos y expedientes encolan un aviso, pero solo si el vecino aceptó recibirlos (`acepta_avisos` con email o teléfono).
- `Store.EntregarAvisos` los entrega con un `Notificador` (interfaz). Reintenta con espera creciente hasta 8 veces y reserva cada aviso para que dos procesos no lo manden dos veces.
- `NotificadorLog` solo registra el aviso, con el destino enmascarado. Para email, SMS o WhatsApp, el municipio implementa su propio `Notificador`.

## Reclamos a fondo

- **Plazo por categoría**: se cuenta en días hábiles y descuenta feriados. Da una `fecha_estimada`.
- **Fotos**: hasta 3, en `data:` URL o `https`.
- **Canal de ingreso**: asistente, web, API o panel.
- **Duplicados**: la vista previa de `crear_reclamo` muestra los reclamos abiertos de la misma categoría a menos de 150 m. Se muestra solo la cuadra, nunca la dirección exacta ni los datos de otro vecino. El vecino puede **sumarse** a uno de ellos.
- **Reabrir**: se puede dentro de los 15 días de resuelto, con motivo, hasta 2 veces.
- **Calificar**: de 1 a 5, una vez por reclamo.
- **Derivados**: una categoría con `deriva_a` (por ejemplo, la luz domiciliaria, que atiende la distribuidora) no se carga. En su lugar se da el contacto del organismo que corresponde.
- **Gestión**: `POST /api/gestion/reclamos/{numero}/unir` une duplicados. El reclamo unido queda rechazado con `duplicado_de`.

## Turnos a fondo

- **Servicio**: tiene qué llevar, plazo de cancelación (`cancelar_hasta_horas`), accesibilidad y para quién es (persona, mascota o vehículo). Castraciones es para mascotas y rechaza a una mascota ya castrada.
- **Para otra persona**: el turno puede sacarse para otra persona, con su nombre y DNI.
- **`reprogramar_turno`**: es atómico. Toma el cupo nuevo y libera el viejo en la misma transacción. Si el cupo nuevo ya no está, el turno viejo queda como estaba. Se puede reprogramar hasta 3 veces.
- **Penalidad**: 3 ausencias sin avisar en 6 meses suspenden las reservas por 30 días. Se cuentan por DNI en todas las agendas y no se aplican al reprogramar un turno que ya existe.
- **`buscar_turnos`**: busca en todos los servicios por franja (mañana o tarde), día de la semana y fecha desde.
- **Gestión**:
  - `POST /api/gestion/turnos/{codigo}/asistencia` marca si el vecino fue atendido o estuvo ausente;
  - `POST /api/gestion/bloqueos` bloquea una franja de la agenda (un paro, una capacitación). Los turnos afectados se reprograman en masa al primer horario libre o se cancelan, según se pida, todo en una transacción, y se encola un aviso para cada vecino que aceptó recibirlos.

## Expedientes

- **Carátula**: "TITULAR s/ Trámite".
- **Estados cerrados**: iniciado, en_revision, observado, aprobado, rechazado, finalizado y archivado. Una transición inválida da `transicion_invalida`, con la lista de estados posibles.
- **Pases entre áreas**: el pase queda pendiente hasta que el área destino lo recibe.
- **Observaciones**: el vecino las contesta con `responder_observacion`, con texto y adjuntos. Cuando todas están respondidas, el expediente vuelve a revisión.
- **Plazo estimado**: según `plazo_dias` del trámite.
- **Campos tipados del formulario**: `texto`, `numero` (con mínimo y máximo), `fecha`, `opcion`, `email`, `telefono` y `dni`. Se validan en la vista previa.

## Mascotas

- **Registro**: con especie, castración y vacunas.
- **Perdidas y encontradas**: el contacto de quien reporta aparece en la búsqueda pública **solo si autorizó mostrarlo** (`mostrar_contacto`). Si no autorizó, la búsqueda dice a qué área avisar con el número del reporte, y el área hace de intermediaria.
- **Búsqueda**: se busca por especie, tipo, zona y texto. Los resultados se ordenan por coincidencias.
- **Castraciones**: el vecino puede sacar un turno de castración para su mascota registrada.

## Datos

- La migración es `internal/plataforma/migraciones/0004_servicios.sql`.
- Los datos de ejemplo están en `semillas/libertador-san-martin.json`: oficinas, teléfonos, farmacias, zonas de recolección (con Puiggari), avisos y mascotas. Todo está marcado como ejemplo.
- API pública: `/api/v1/avisos`, `/donde`, `/contactos`, `/farmacias`, `/recoleccion`, `/mascotas/perdidas`.
