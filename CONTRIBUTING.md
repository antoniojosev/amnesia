# Contribuir a amnesia

Gracias por querer aportar. amnesia está en **alpha**: las piezas cambian rápido, así que antes de un
cambio grande abre un issue y lo hablamos.

Quien participa en el proyecto sigue el [código de conducta](CODE_OF_CONDUCT.md).

## Licencia y CLA

amnesia se distribuye bajo la **GNU Affero General Public License v3.0** (`LICENSE`).

Para aceptar tu primer pull request hace falta que firmes el **Contributor License Agreement**
(`CLA.md`). Se firma una sola vez: el bot comenta en tu PR con un enlace y lo aceptas con tu cuenta
de GitHub. En resumen:

- **Sigues siendo dueño** de lo que aportas.
- Das permiso permanente para usar y distribuir tu aporte bajo la AGPL-3.0 **o bajo otra licencia**,
  también comercial. Eso es lo que permite ofrecer, más adelante, licencias comerciales a empresas
  que no pueden usar la AGPL, y mantener el proyecto con eso.
- Declaras que el aporte es tuyo o que tienes permiso para darlo (si tu empresa tiene derechos sobre
  lo que programas, pide su permiso antes).

El texto que vale es el de `CLA.md`.

## Cómo trabajar

- Requisitos: Go 1.26 y Node 22 o más nuevo. `make build` compila la interfaz y el binario (`bin/amnesia`);
  `make test` y `make vet` corren las pruebas de Go; las de la interfaz, `npm run test:e2e` en `web/`.
- Idioma: lo que una persona escribe como código va en inglés (claves de `config.yaml`, comandos y
  banderas de la CLI, herramientas MCP, roles de columna). Lo que se lee en pantalla va en español.
  El código fuente (identificadores, comentarios) sigue en español.
- Reglas de seguridad y de plataforma que todo cambio debe respetar: `CLAUDE.md` § «amnesia va a
  salir al público».
- Un PR por cambio, con lo que hace y cómo se probó.

## Seguridad

Si encuentras un fallo de seguridad, no abras un issue público: usa el
[reporte privado de vulnerabilidades](https://github.com/antoniojosev/amnesia/security/advisories/new)
de GitHub o escribe a antoniovila.dev@gmail.com.
