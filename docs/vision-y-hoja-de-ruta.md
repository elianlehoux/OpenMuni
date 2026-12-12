# Visión y hoja de ruta

## La idea

> **No importa en qué municipio del país estés ni qué trámite de gobierno quieras hacer: conectás un solo conector a tu asistente de IA y desde ahí podés hacer todo.**

OpenMuni no es un marketplace de conectores. Es un **router interno gigante** para el Estado: un único servidor MCP que el vecino conecta una vez (en Claude, ChatGPT o el asistente que use) y que por detrás sabe a qué organismo mandar cada pedido: su municipio, su provincia o un organismo nacional.

Para que eso escale a todo el país, el router no puede depender de que cada municipio cambie de sistema. Por eso hay tres formas de sumarse, de menor a mayor esfuerzo:

1. **Solo la capa MCP** (lo más común): el municipio sigue con su sistema y se enchufa con el **adaptador**. El conector se genera con `openmuni-mapear`, que mira su API, su base y su portal y propone el YAML; un técnico del municipio lo revisa y lo publica.
2. **Módulos sueltos**: usa la plataforma OpenMuni solo para lo que no tiene (por ejemplo turnos o reclamos) y el adaptador para el resto.
3. **Plataforma completa**: adopta OpenMuni entero (trámites, expedientes, reclamos con cuadrillas, turnos, panel de gestión).

Las tres hablan el mismo **perfil MCP municipal**, así que para el router (y para el vecino) son iguales.

## Cómo crece el router

| Pieza | Hoy (prototipo) | Hacia dónde va |
|---|---|---|
| Registro de organismos | Archivo YAML con municipio, provincia y nación | Registro federado: cada provincia publica el suyo; el nacional los agrega. Firmado, con versión y estado de salud de cada organismo |
| Jurisdicción | Cascada por localidad: municipio → provincia → nación | Geolocalización por dirección (también para comunas, juntas de gobierno y organismos con varias sedes) |
| Búsqueda | En paralelo en todos los organismos que corresponden, con tiempo máximo por organismo; los que no responden no frenan a los demás | Índice de trámites precalculado para responder al instante, con refresco periódico |
| Permisos | El registro puede bloquear herramientas por organismo (ej. la nación no habilita iniciar trámites por este canal) | Políticas por organismo, por herramienta y por tipo de usuario; auditoría de cada llamada |
| Identidad del vecino | Nombre y DNI declarados, con confirmación antes de cada acción | OAuth con Mi Argentina u otros proveedores de identidad provinciales; el router pasa una identidad verificada al organismo |
| Terceros autorizados | No | Que un vecino actúe por otro con autorización (por ejemplo, un hijo por sus padres), con registro de la delegación |
| Conectores | Generados por heurística, con revisión opcional por IA | Biblioteca de conectores para los sistemas municipales más usados; validación automática contra el perfil antes de publicar |

## Pendiente

- **Módulos de la plataforma**: obras para el vecino (lectura pública), mascotas, inspecciones, multas y juzgado de faltas, arbolado, turismo y eventos, votación de proyectos barriales. El relevamiento completo está en [catalogo-munidigital.md](catalogo-munidigital.md).
- **Pagos**: tasas, multas y turnos con pago en línea, siempre con confirmación explícita del vecino.
- **Avisos**: mail, SMS o WhatsApp cuando cambia un reclamo o un expediente.
- **Adaptador**: drivers para PostgreSQL, MySQL, SQL Server y Oracle (hoy solo SQLite); autenticación OAuth y por certificado contra APIs municipales; formularios web con sesión.
- **Generador de conectores**: más fuentes (WSDL/SOAP, exportaciones CSV), mapeo de turnos e inicio de trámites, y pruebas automáticas de escritura contra un entorno de prueba del municipio.
- **Operación**: imagen de contenedor, métricas, panel del router para la provincia.
- **Licencia**: GPL-3.0. Si más adelante se ofrece como servicio alojado, conviene evaluar AGPL-3.0 para que las mejoras hechas en servidores también vuelvan a la comunidad.

## Qué no hace (a propósito)

- No guarda datos de los vecinos en el router: el router solo rutea.
- No toca los sistemas de los municipios: el adaptador lee y llama a sus APIs; las consultas SQL son solo de lectura.
- No ejecuta acciones sin confirmación: toda acción que cambia algo devuelve primero un resumen para que el vecino diga que sí.
