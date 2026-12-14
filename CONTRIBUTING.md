# Cómo contribuir a OpenMuni

Gracias por querer sumarte. OpenMuni es software libre y cualquier persona puede proponer cambios: código, conectores para municipios, documentación, pruebas o ideas.

Antes de empezar, leé el [código de conducta](CODE_OF_CONDUCT.md). Si encontraste una vulnerabilidad, no abras un issue público: seguí [SECURITY.md](SECURITY.md).

## Ramas y entornos

| Rama | Entorno | Qué hay | Cómo entra un cambio |
|---|---|---|---|
| `main` | Producción | La última versión publicada. La landing de producción se despliega desde acá. | Solo por PR desde `develop` (una versión) o desde `hotfix/*` (un arreglo urgente). |
| `develop` | Desarrollo | Lo que va a salir en la próxima versión. Es la rama por defecto del repositorio. | Por PR desde una rama de trabajo. |
| `feature/*`, `fix/*`, `docs/*`, `conector/*` | Tu trabajo | Un cambio por rama. | Salen de `develop` y vuelven a `develop`. |
| `hotfix/*` | Arreglo urgente | Un error grave que ya está en producción. | Sale de `main`, entra a `main` y después se lleva a `develop`. |

Nadie empuja directo a `main` ni a `develop`: todo pasa por un pull request con la CI en verde. Las dos ramas están protegidas contra borrado y contra `push --force`; las reglas exactas están en [`.github/rulesets/`](.github/rulesets/).

```
feature/mi-cambio ──PR──▶ develop ──PR de versión──▶ main ──▶ etiqueta vX.Y.Z
                                ▲                      │
                                └──── hotfix/* ◀───────┘
```

## Paso a paso

1. Hacé un fork del repositorio (o, si sos parte del equipo, trabajá en el repositorio principal).
2. Creá tu rama desde `develop` con un nombre que diga qué hace:

   ```sh
   git switch develop
   git pull
   git switch -c feature/turnos-recurrentes
   ```

3. Prepará el entorno. Necesitás [Go 1.26](https://go.dev/dl/) o más nuevo; las dependencias se bajan solas.

   ```sh
   make test   # go vet y todas las pruebas
   make demo   # el recorrido completo de ejemplo
   ```

4. Hacé tu cambio con sus pruebas. Antes de subirlo:

   ```sh
   gofmt -w .
   make test
   ```

5. Abrí el pull request **contra `develop`** y completá la plantilla.

## Qué revisa un pull request

Para que se pueda unir a `develop`:

- La CI pasa: compila, `go vet`, todas las pruebas y `gofmt`.
- Una persona del equipo lo aprueba ([CODEOWNERS](.github/CODEOWNERS)). Si subís cambios después de la aprobación, hay que volver a revisarlo.
- Todas las conversaciones de la revisión quedan resueltas.
- La rama está al día con `develop`.

Los PR a `develop` se unen con **squash**: cada PR queda como un solo commit, así que el título del PR es el mensaje que queda en la historia. Escribilo en castellano y que diga qué cambia, por ejemplo: `Router: buscar trámites en paralelo en todos los organismos`.

Mantené cada PR chico y sobre un solo tema. Si cambia el perfil MCP municipal (herramientas, parámetros o respuestas), actualizá la documentación de `docs/` y la suite de `internal/conformidad` en el mismo PR.

## Publicar una versión

Lo hace una persona del equipo mantenedor:

1. Abre un PR de `develop` a `main` titulado `Versión vX.Y.Z`, con la lista de cambios.
2. La CI tiene que pasar, incluido el control que verifica que el PR sale de `develop` o de `hotfix/*`.
3. Se une con **merge commit** (no squash), para que `main` y `develop` compartan la historia.
4. Se crea la etiqueta y la publicación en GitHub:

   ```sh
   git switch main && git pull
   git tag -a vX.Y.Z -m "Versión vX.Y.Z"
   git push origin vX.Y.Z
   ```

Las versiones siguen [versionado semántico](https://semver.org/lang/es/). Mientras el proyecto esté en `0.x`, una versión menor puede traer cambios incompatibles; se avisan en las notas.

## Arreglos urgentes

1. Rama `hotfix/descripcion` desde `main`.
2. PR a `main`, con la misma revisión y la misma CI.
3. Después de unirlo, un PR de `main` a `develop` (o de la misma rama `hotfix/*` a `develop`) para que el arreglo no se pierda en la próxima versión.

## La landing

El sitio del proyecto está en [`landing/`](landing/): HTML y CSS estáticos, sin paso de compilación. Vercel publica `main` en producción y cada rama o PR en una vista previa propia, así que podés ver tu cambio antes de que llegue a producción.

## Sumar un municipio

Si querés conectar el sistema que ya usa un municipio, mirá la sección [Sumar un municipio que ya tiene sistema](README.md#sumar-un-municipio-que-ya-tiene-sistema). Un conector nuevo va en `conectores/` en una rama `conector/<municipio>`, con la salida de `openmuni-conformidad` en la descripción del PR. No subas credenciales, direcciones internas ni datos personales de vecinos: los conectores usan variables de entorno.

## Licencia de tus aportes

OpenMuni se publica bajo la [GNU AGPL v3.0](LICENSE). Al abrir un pull request aceptás que tu aporte se publique bajo esa misma licencia.
