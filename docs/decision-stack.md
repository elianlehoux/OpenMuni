# Decisión de stack: Go

Escrita antes de programar: elegir por valor de ingeniería, no por costumbre.

## Qué hace el sistema (y dónde se va el tiempo)

Tres programas: la plataforma municipal (API + base de datos), el router MCP del vecino y el adaptador que habla con sistemas municipales viejos. Casi todo su trabajo es **esperar red**: el router consulta varios municipios a la vez, y el adaptador espera APIs y portales lentos. El cuello de botella son los sistemas de los municipios (cientos de milisegundos), no la CPU de nuestro código (microsegundos).

Entonces lo que más valor da es:

1. **Concurrencia simple y barata** para consultar muchos municipios en paralelo, con timeouts por municipio.
2. **Despliegue trivial** para áreas de sistemas municipales con poco personal: un binario, sin runtime ni dependencias.
3. **Ecosistema MCP oficial y estable.**
4. **Que otros puedan contribuir** (es open source y la idea es que lo adopten municipios y proveedores).
5. Bajo consumo de memoria para alojar muchos municipios en un servidor barato.

## Opciones evaluadas

| Criterio | Go | Rust | TypeScript (Node) | Python |
|---|---|---|---|---|
| Rendimiento en este caso (I/O) | Muy bueno | Excelente, pero la ganancia no se nota: el tiempo lo pone el municipio | Bueno | Aceptable |
| Concurrencia | Goroutines + `context`: fan-out con timeout en pocas líneas | `tokio` async: potente, más complejo (lifetimes, `Send`, pinning) | Event loop, bien para I/O | asyncio, más frágil |
| Despliegue | **Un binario estático** (sin cgo), compila cruzado a Windows/Linux/ARM en segundos | Binario único también, compilación lenta, cruzado más trabajoso | Necesita Node + `node_modules` | Necesita Python + virtualenv |
| SDK MCP | **Oficial** (`modelcontextprotocol/go-sdk` v1.9.1, mantenido con Google) | Oficial (`rmcp` 3.13) | Oficial, el más maduro | Oficial |
| Memoria por proceso | ~10–20 MB | ~5 MB | ~60–100 MB | ~50 MB |
| Curva para contribuir | Baja; muy usado en infraestructura en LatAm | Alta | Baja | Baja |
| Tiempo de compilación en CI | Segundos | Minutos | N/A | N/A |
| Base de datos sin dependencias | SQLite en Go puro (`modernc.org/sqlite`) | `rusqlite` (C embebido) | Módulos nativos | Incluido |

## Decisión

**Go 1.26** para los tres componentes.

- Rust daría más rendimiento bruto, pero en un sistema dominado por esperas de red ese margen no cambia lo que siente el vecino, y cuesta en velocidad de desarrollo y en cuántas personas pueden contribuir. Rust tendría sentido si algún día procesamos mucho dato en memoria (por ejemplo análisis de reclamos a gran escala); ese módulo podría escribirse aparte.
- TypeScript tiene el SDK MCP más maduro, pero obliga a cada municipio a mantener Node y dependencias, y usa varias veces más memoria por instancia.
- Python es el más lento y el más difícil de desplegar en una muni.

Go da el mejor equilibrio: concurrencia natural para el router, un binario de ~20 MB que un área de sistemas copia y ejecuta, SDK MCP oficial y una base de contribuidores grande.

## Otras decisiones de arquitectura

- **Transporte MCP:** HTTP "streamable" (el estándar actual para servidores remotos), y stdio en el router para usarlo localmente desde Claude Desktop.
- **Base de datos:** SQLite (Go puro, un archivo) para la plataforma. La capa de datos está detrás de funciones simples, así que pasar a PostgreSQL para municipios grandes es un cambio acotado.
- **Multi-municipio:** cada municipio tiene su propia instancia de plataforma (o su adaptador). El router no guarda datos de vecinos: solo sabe qué organismos existen y dónde está su MCP.
- **Contrato común ("perfil MCP municipal"):** la plataforma y el adaptador exponen las mismas herramientas con los mismos nombres. Así el router no distingue un municipio con plataforma nueva de uno con sistema viejo.
- **Adaptador declarativo:** el municipio describe en un archivo YAML cómo leer su sistema (endpoints REST, consultas SQL de solo lectura o selectores CSS de su portal). No hace falta programar para sumar un municipio.
