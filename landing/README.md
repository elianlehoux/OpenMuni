# Landing de OpenMuni

Sitio estático (HTML y CSS, sin paso de compilación) que presenta el proyecto.

- `index.html` y `estilos.css`: la página.
- `img/`: copias de los archivos de [`assets/`](../assets/) que usa la página. Si cambia la marca, actualizalas también acá.
- `vercel.json`: encabezados y URLs limpias para Vercel.

Para verla en tu máquina alcanza con abrir `index.html`, o con un servidor cualquiera:

```sh
cd landing && python3 -m http.server 8000
```

Vercel publica la rama `main` en producción y cada rama o pull request en una vista previa (proyecto con directorio raíz `landing/`).
