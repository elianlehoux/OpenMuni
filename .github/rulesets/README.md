# Reglas de las ramas

Estas son las reglas de protección de `main` (producción) y `develop` (desarrollo), en el formato de *rulesets* de GitHub. Están acá para que queden versionadas y se puedan volver a aplicar.

Para aplicarlas: **Settings → Rules → Rulesets → New ruleset → Import a ruleset**, y elegir cada archivo.

| | `main` | `develop` |
|---|---|---|
| Borrar la rama | Bloqueado | Bloqueado |
| `push --force` | Bloqueado | Bloqueado |
| Cambios solo por pull request | Sí | Sí |
| Aprobaciones | 1, de CODEOWNERS | 1, de CODEOWNERS |
| Nuevos commits anulan la aprobación | Sí | Sí |
| Conversaciones resueltas | Sí | Sí |
| CI obligatoria (rama al día) | Compilar y probar, Formato, Origen del PR a main | Compilar y probar, Formato |
| Forma de unir | Merge commit | Squash |
| Historia lineal | No (los merges de versión) | Sí |

Quien administra el repositorio puede unir sus propios PR sin la aprobación de otra persona (excepción *bypass* solo para pull requests), pero igual tiene que pasar por un PR: nadie empuja directo a estas ramas.
