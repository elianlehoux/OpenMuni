# Rentas, libre deuda, faltas y habilitaciones

Cuatro módulos opcionales de la plataforma. Cada uno es una capacidad versionada del perfil (`rentas`, `libre_deuda`, `faltas`, `habilitaciones`, versión 1.0) y una interfaz Go opcional que el organismo implementa si quiere ofrecerla: `perfil.ConRentas`, `perfil.ConLibreDeuda`, `perfil.ConFaltas` y `perfil.ConHabilitaciones`. Un organismo que no declara un módulo no publica sus herramientas, y la conformidad lo da por OMITIDO.

En la plataforma propia, cada módulo se enciende con su sección en la semilla (`"rentas"`, `"faltas"` y `"habilitaciones"`). El libre deuda viene con rentas. Las tablas están en la migración `0003_rentas.sql`.

> Todos los datos de la semilla de Libertador San Martín son de ejemplo.

## Reglas que valen para los cuatro

- **El asistente nunca paga ni firma por el vecino.** Una boleta da un código de pago electrónico y, si hay pasarela, un link. El vecino paga él mismo. La documentación, las declaraciones juradas y el pago del derecho de habilitación se hacen en el organismo.
- **Toda escritura va en dos pasos.** La primera llamada valida y devuelve un resumen y un `token_confirmacion`. La segunda repite los datos con el token, y solo se hace después del sí del vecino. También aceptan `clave_idempotencia`. Las escrituras son `generar_boleta`, `generar_boleta_multa`, `emitir_libre_deuda`, `presentar_descargo` e `iniciar_habilitacion`.
- **Privacidad.** Sin DNI o CUIT del titular, deuda y multas devuelven solo la vista pública: si hay deuda y un total redondeado hacia arriba a $ 1.000. Las consultas con credencial cuentan los intentos fallidos y bloquean el recurso un rato. Las verificaciones públicas (certificados y comercios) nunca muestran titular, DNI, CUIT ni razón social.
- **Fechas.** Los vencimientos que caen en un día inhábil pasan al hábil siguiente, según los feriados del calendario del organismo. Los importes van en centavos (`Importe{centavos, texto}`).

## Rentas

| Herramienta | Qué hace |
|---|---|
| `consultar_deuda` | Cuotas de un inmueble (partida), comercio (cuenta) o automotor (patente), con su estado: `a_vencer`, `vencida`, `en_plan`, `en_apremio` o `exenta`. |
| `generar_boleta` | Liquida los períodos pedidos, o toda la deuda vencida, o la próxima cuota si no hay deuda. Deja fuera lo que está en plan, en apremio o exento, y dice por qué. |
| `simular_plan_de_pago` | Opciones de plan con anticipo, cuotas (sistema francés) y total financiado. Solo simula: no adhiere. |

**Cálculo.** Hasta el primer vencimiento se paga el monto 1. Hasta el segundo vencimiento se paga el monto 2 (el monto 1 más el recargo de segundo vencimiento). Después se paga el monto 1 más el interés diario por cada día desde el último vencimiento. Las cuotas en plan no tienen recargo, y las cuotas en apremio cuentan como vencidas pero no entran en una boleta común. La boleta vale `dias_validez_boleta` días hábiles (3 por defecto), sin pasar el próximo vencimiento. Una boleta nueva por lo mismo reemplaza a la anterior pendiente. Si la liquidación cambia entre la vista previa y la confirmación, la confirmación falla con `liquidacion_cambio`.

**Código de pago electrónico (44 dígitos).**

```
ente(4) concepto(2) secuencia(12) importe en centavos(12) vencimiento AAAAMMDD(8) reservado 00000(5) DV(1)
```

El concepto es `01` para tasas y `02` para multas. El dígito verificador es módulo 10 con pesos 3 y 1 alternados desde la derecha. Ver `plataforma.CodigoPagoElectronico`, `DigitoVerificador` y `CodigoPagoValido`.

**Pasarela.** `plataforma.PasarelaPago` (`CrearCobro` y `ConsultarCobro`) separa el cobro de la plataforma. Por defecto se usa `PasarelaSimulada`, que no mueve dinero, y su página `/pagos/simulada/{id}` lo dice. La conciliación entra por `POST /api/v1/pagos/notificacion` con `{"cobro_id": ...}`. La plataforma no confía en el cuerpo: consulta el estado a la pasarela y registra el pago una sola vez. Un municipio conecta su procesador real con `Store.FijarPasarela`.

## Libre deuda

| Herramienta | Qué hace |
|---|---|
| `emitir_libre_deuda` | Emite el certificado si no hay deuda vencida, en plan ni en apremio. Si no, falla con `tiene_deuda`, `deuda_en_plan` o `deuda_en_apremio`. Vence a los 30 días. Los comercios no tienen libre deuda (`tipo_sin_libre_deuda`). |
| `verificar_certificado` | Pública. Con el número y el código devuelve `valido`, `vencido`, `anulado` o `inexistente`, sin datos personales. |

El código de verificación es un HMAC-SHA256 del certificado, en 12 caracteres Crockford (`XXXX-XXXX-XXXX`). La clave sale de `OPENMUNI_CLAVE_CERTIFICADOS`, de al menos 32 caracteres. Sin ella, la plataforma genera una y la guarda en la base, así los certificados siguen verificando entre reinicios. `GET /verificar/{numero}?codigo=` es la página imprimible de verificación: HTML sin scripts, con límite de pedidos y sin datos del titular. Con `-url-publica` el certificado trae el link completo.

## Faltas

| Herramienta | Qué hace |
|---|---|
| `consultar_multas` | Actas por patente, número de acta o DNI. Con solo el DNI da la vista pública, porque un DNI no alcanza para ver el detalle de otro. Muestra estado (`pendiente`, `en_juzgado`, `resuelta`, `pagada` o `anulada`), monto, y descuento por pago voluntario con su fecha límite. |
| `generar_boleta_multa` | Boleta de las actas que se pueden pagar, con el descuento vigente (el 50% de `perfil.DescuentoFalta`). La validez no pasa del último día de descuento. Un acta en el juzgado no se paga hasta que se resuelva. |
| `presentar_descargo` | El acta pasa al juzgado y pierde el descuento para siempre. Las boletas pendientes de esa acta quedan reemplazadas. El DNI tiene que ser el del titular del acta. El texto es del vecino. |

## Habilitaciones comerciales

| Herramienta | Qué hace |
|---|---|
| `requisitos_habilitacion` | Rubros con requisitos, inspecciones, derecho, vigencia y etapas. Busca por texto libre ("bar", "verdulería"). |
| `consultar_habilitacion` | Etapa, qué falta e inspecciones. Pide el número y el CUIT del titular, que tienen que coincidir. |
| `verificar_comercio_habilitado` | Pública, por número del cartel, nombre de fantasía o domicilio. Nunca busca ni muestra razón social ni CUIT. |
| `iniciar_habilitacion` | Abre el expediente (con clave de seguimiento) y la habilitación en etapa `solicitud`. Rechaza un duplicado en curso para el mismo CUIT, rubro y domicilio (`habilitacion_en_curso`). |

Las etapas son `solicitud`, `documentacion`, `inspeccion`, `pago_derecho` y `aprobada`, y desde cualquiera se puede ir a `rechazada`. No se pasa de `inspeccion` mientras falte aprobar una inspección del rubro. `aprobada` fija la fecha de otorgamiento y el vencimiento según la vigencia del rubro. Cada paso se registra también como movimiento del expediente.

## API de gestión

Con la clave de gestión, igual que el resto de `/api/gestion`:

| Pedido | Cuerpo / parámetros |
|---|---|
| `POST /api/gestion/pagos` | `{boleta, importe_centavos, fecha?, referencia?, nota?}`. Solo pagos totales, dentro de la validez de la boleta. |
| `GET /api/gestion/boletas/{numero}` | |
| `GET /api/gestion/morosos?tasa=&formato=csv` | Deudores de una tasa, de mayor a menor deuda. Con `formato=csv` devuelve la planilla. |
| `POST /api/gestion/certificados/{numero}/anular` | `{motivo}` |
| `GET /api/gestion/actas?patente=&estado=&numero=` | |
| `POST /api/gestion/actas` | `{fecha, infraccion, patente?, dni?, cuit?, nombre?, lugar?, inspector?}` |
| `POST /api/gestion/actas/{numero}/resolucion` | `{texto, anular?, monto_centavos?}` |
| `GET /api/gestion/habilitaciones?etapa=` y `GET .../{numero}` | |
| `POST /api/gestion/habilitaciones/{numero}/etapa` | `{etapa, detalle}`. `detalle` es obligatorio para `rechazada`. |
| `POST /api/gestion/habilitaciones/{numero}/inspecciones` | `{tipo, resultado, fecha?, inspector?, observaciones?}`. Solo en la etapa `inspeccion`. Las observaciones son obligatorias si no está aprobada. |

Las rutas públicas sin MCP son `GET /api/v1/deuda/{tipo}/{clave}` (titularidad por los encabezados `X-DNI` o `X-CUIT`), `GET /api/v1/certificados/{numero}?codigo=`, `GET /api/v1/comercios?numero=&q=` y `GET /api/v1/habilitaciones/rubros?q=`.

## Semilla

```jsonc
"rentas": {
  "config": {"ente": "0473", "donde_pagar": "...", "donde_adherir": "...", "dias_validez_boleta": 3},
  "tasas": [{"id", "nombre", "objeto", "interes_diario", "recargo_segundo_vencimiento", "norma", "periodos": [...]}],
  "objetos": [{"tipo", "clave", "descripcion", "titular", "dni" | "cuit", "tasas": [{"tasa", "monto", "pagadas_hasta", ...}]}],
  "planes_pago": [{"id", "nombre", "cuotas": [3, 6, 12], "interes_mensual", "anticipo", "cuota_minima"}]
},
"faltas": {"config": {"donde", "dias_descuento"}, "infracciones": [...], "actas": [...]},
"habilitaciones": {"config": {"donde", "tramite"}, "rubros": [...], "comercios": [...]}
```

`Semilla.Validar` revisa CUIT y DNI, fechas, tasas y rubros referidos, y que no haya claves repetidas. El ejemplo completo está en `semillas/libertador-san-martin.json`.

## Conformidad

`internal/conformidad` prueba cada módulo solo si el organismo lo publica:

- Vista pública sin datos personales.
- `credencial_faltante` sin titular.
- Verificación de un certificado inventado (`inexistente`).
- Comercio inexistente con nota, sin razón social ni CUIT.
- `iniciar_habilitacion` en dos pasos, con un token que no corresponde a los datos.

Con `Escribir`, además confirma una habilitación de prueba y la consulta con el CUIT.
