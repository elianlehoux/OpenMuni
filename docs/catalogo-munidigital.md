# Relevamiento de MuniDigital: módulos y funciones

Relevado el 12 de diciembre de 2026, solo desde páginas públicas. Las descripciones están en palabras propias; no se copió código, textos, diseño, logos ni marca. Sirve como mapa de funciones para diseñar una plataforma municipal open source independiente.

## Fuentes

- Sitio actual: https://www.munidigital.tech (Inicio, Soluciones, GovTech, CivicTech, Muni AI Data, Casos de éxito)
- Página de productos de la demo: https://demo-preview.munidigital.net/
- Sitio anterior: https://munidigitales.wixsite.com/munidigital (Inicio, Aplicativos, Sistemas)
- Caso Laboulaye: https://www.munidigital.tech/copia-de-municipalidad-de-ca%C3%B1ada-de-g

## Cómo se organiza

Tres líneas comerciales:

1. **GovTech (gestión interna):** app web y móvil para empleados municipales, con tableros, coordinación entre áreas y operaciones.
2. **CivicTech (vecino):** portal web y app ciudadana con la marca del municipio, para trámites, reclamos, participación y comunicación.
3. **Muni AI Data:** productos de IA y datos sobre lo anterior.

Características que declaran: plataforma modular, en la nube, "plug and play" (solo requiere internet), multi-tenant (un mismo sistema para municipios de 10.000 a 2.000.000 habitantes), permisos por usuario y área, geolocalización de todo, y "emisor y receptor de API" para integrarse con otros sistemas y sensores. No encontramos API pública documentada ni servidor MCP.

## Catálogo de módulos

| # | Módulo (nombre comercial) | Qué hace | Quién lo usa | Prioridad en nuestro prototipo |
|---|---|---|---|---|
| 1 | MuniGestión | Recepción de reclamos, órdenes de trabajo para cuadrillas, stock de materiales, todo geolocalizado; tableros por área y tipo | Empleados | **Hecho: reclamos + órdenes de trabajo** |
| 2 | MuniCiudadano / app ciudadana | Portal y app del vecino con marca propia: trámites, reclamos, turnos, alertas, noticias, ideas y votación de proyectos barriales, notificaciones segmentadas | Vecinos | **Hecho vía MCP (el asistente es la "app")**; votación: pendiente |
| 3 | MuniTurnero | Turnos por web o móvil, backoffice de agendas, avisos por mail y SMS, pago en línea | Vecinos y empleados | **Hecho: servicios, agendas, cupos, reservas, cancelación**; pago: pendiente |
| 4 | Trámites digitales | Formularios de trámites (ejemplo publicado: licencia de conducir, trámites de bromatología, formularios de salud) | Vecinos | **Hecho: catálogo con requisitos, costo, dónde y cómo; inicio de trámite que abre expediente** |
| 5 | Mesa de entrada / seguimiento | Áreas listadas como "Mesa de entrada"; seguimiento de solicitudes | Empleados y vecinos | **Hecho: expedientes con historial de movimientos** |
| 6 | MuniObras | Gestión integral de obras: seguimiento, inspección, avance, certificaciones, notas de pedido, curva de inversión | Empleados | Modelo de datos listo; sin herramientas aún |
| 7 | Gobierno Abierto | Publicar avance de obras y datos para el vecino (caso Córdoba) | Vecinos | Pendiente (lectura pública de obras) |
| 8 | MuniInspección | Inspecciones de comercios, terrenos y obras con informes geolocalizados | Inspectores | Pendiente |
| 9 | MuniMultas | Labrado de infracciones en la calle e integración con el juzgado de faltas | Inspectores | Pendiente |
| 10 | MuniArbolado | Censo georreferenciado de árboles y mantenimiento | Empleados | Pendiente |
| 11 | MuniVial | Relevamiento de incidencias en caminos, planificación y auditoría de trabajos | Empleados | Cubierto en parte por reclamos + órdenes de trabajo |
| 12 | MuniSocial | Registro geolocalizado de asistencia social, estadísticas de necesidades | Empleados | Fuera de alcance (datos sensibles) |
| 13 | MuniSeguridad | Alertas de seguridad de vecinos centralizadas | Vecinos y centro de monitoreo | Fuera de alcance (no apto para un asistente de IA) |
| 14 | MuniDefensoría | Casos de defensorías (consumidor, niñez, género) | Empleados | Fuera de alcance (datos sensibles) |
| 15 | MuniMascota | Registro de mascotas, castraciones y vacunas, auto-registro del vecino | Vecinos y protectoras | Pendiente (buen candidato siguiente) |
| 16 | MuniEspectáculos / MuniTurismo | Eventos, atracciones, alojamiento, gastronomía, encuestas, geolocalizado | Vecinos y turistas | Pendiente (lectura pública simple) |
| 17 | MuniIoT | Datos de GPS, sensores ambientales y seguridad | Sistemas | Fuera de alcance |
| 18 | IA: generador de documentos y trámites | Arma documentos de trámites a partir de la solicitud | Empleados | Lo resuelve el asistente del vecino con el MCP |
| 19 | IA: asistente del portal ciudadano | Responde consultas y guía solicitudes 24/7 | Vecinos | **Lo reemplaza el router MCP (Claude, ChatGPT u otro)** |
| 20 | IA: asistente del empleado | Responde procedimientos y automatiza tareas | Empleados | Posible con el mismo MCP y permisos de empleado |
| 21 | IA: tablero con capa semántica, asistente de voz, motor predictivo | Análisis de datos, voz, predicción | Funcionarios | Fuera de alcance |

## Qué nos dice para el diseño

- El núcleo que más usa el vecino es chico: **trámites, reclamos, turnos y seguimiento**. Eso es lo que construimos primero.
- Su "asistente para el vecino" es un chatbot propio. Nuestra apuesta es distinta: exponer la plataforma por **MCP** para que el vecino use el asistente que ya tiene, y que un solo **router** cubra muchos municipios.
- Declaran integración por API, pero no la publican. Por eso armamos un **adaptador configurable** que se acopla a lo que el municipio ya tenga (API REST, base de datos o el portal web) sin tocarlo.
- Módulos con datos sensibles (social, defensoría, seguridad) quedan afuera a propósito: no conviene exponerlos a un asistente de IA en esta etapa.
