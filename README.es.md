# amnesia

[![CI](https://github.com/antoniojosev/amnesia/actions/workflows/ci.yml/badge.svg)](https://github.com/antoniojosev/amnesia/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/antoniojosev/amnesia)](https://github.com/antoniojosev/amnesia/releases/latest)
[![License: AGPL-3.0](https://img.shields.io/badge/license-AGPL--3.0-blue)](LICENSE)

**Reparte el trabajo entre agentes. Atiende solo cuando te llamen.**

amnesia es un tablero para agentes de código que trabajan en paralelo. Cada tarea es una tarjeta con
su propia rama de git (en su propio worktree), su propia terminal real y la sesión de su agente:
Claude Code u OpenCode. Lanza varias a la vez, en un proyecto o en varios, sin perder de vista
ninguna.

Corre en tu máquina: un solo binario con la interfaz web dentro. Nada va a un servidor de amnesia;
cada agente habla con su proveedor con tu propia cuenta.

[English](README.md) · Alpha · Linux, y Windows con WSL2 · [AGPL-3.0](LICENSE)

![Crear una tarjeta en amnesia y pulsar «Trabajar»: la tarjeta recibe su rama y su terminal, y Claude Code empieza en ella](.github/assets/demo.webp)

<sub>En tiempo real, con el tablero de ejemplo.</sub>

## Qué hace

- **Una tarjeta por tarea.** Un título, el repo y una spec corta con las casillas de «Hecho cuando».
  La spec tiene versiones; si la cambias, la sesión que trabaja en ella recibe la nueva.
- **Trabajarla en su propia rama.** «Trabajar» crea el worktree y la rama, abre una terminal real en
  esa carpeta y arranca el agente con el contexto de la tarjeta. Las terminales siguen vivas aunque
  cierres la ventana.
- **Atender solo cuando te llaman.** Cuando un agente pide permiso, su tarjeta sube arriba y ves el
  cambio exacto antes de que toque nada. amnesia nunca aprueba por ti, y una regla
  «siempre» nunca cubre los comandos destructivos (`rm -rf`, `push --force`, `reset --hard`,
  `DROP`…). Lo que ya permitas en Claude Code sigue mandando.
- **Revisar y fusionar desde la tarjeta.** Una pestaña Git con el diff, donde un comentario en una
  línea le llega al agente, y una pestaña PR para abrirlo, ver los checks y fusionarlo (necesita
  `gh`).
- **El agente mantiene el tablero al día.** Por MCP marca las casillas de la spec, anota sus
  decisiones y problemas en la bitácora de la tarjeta y cambia su estado.
- **Pasar el relevo y recordar.** «Seguir con…» arma una hoja de relevo editable para la siguiente
  sesión o el siguiente agente. Cuando una sesión termina, amnesia la resume en la tarjeta, y la
  memoria del workspace entra en cada sesión nueva.
- **Varios proyectos, separados.** Un workspace por proyecto o por cliente, cada uno con sus repos,
  su carpeta de contexto y, si quieres, sus propias credenciales de Claude y GitHub. Los workspaces
  pueden vivir en otros usuarios o distros WSL de la misma máquina; una sola interfaz los ve todos.
- **Todo también desde la terminal.** `amnesia card`, `thread`, `handoff`, `term attach`, `desk`…

![Una tarjeta abierta: Claude Code trabaja en la terminal de la tarjeta, con su rama, su sesión y su spec a la derecha](.github/assets/card-terminal.webp)

## Requisitos

- **Linux** (x86_64 o arm64) con systemd, o **Windows 10/11 con WSL2**. macOS aún no está soportado.
- **git**.
- **Claude Code** (`claude`) y/u **OpenCode** (`opencode`), instalados y con sesión iniciada.
  amnesia usa tu instalación y tu cuenta, sin tocar su configuración.
- Opcional: **GitHub CLI** (`gh`) con sesión, para la pestaña PR. Todo lo demás funciona con
  cualquier repo de git, local o alojado donde sea.
- Una ventana de navegador de al menos 1024×720. No hay app móvil.

## Instalar en Linux

Una línea, sin root:

```sh
curl -fsSL https://raw.githubusercontent.com/antoniojosev/amnesia/main/install.sh | sh
```

Baja la última versión para tu arquitectura, la comprueba contra `SHA256SUMS`, la instala en
`~/.local/bin`, activa el servicio de usuario de systemd y termina con `amnesia doctor`. Si prefieres,
lee antes [`install.sh`](install.sh); ejecutarlo otra vez actualiza amnesia.

<details>
<summary>O paso a paso</summary>

Descarga el binario de tu arquitectura (`amd64` o `arm64`) de la
[última release](https://github.com/antoniojosev/amnesia/releases/latest) y ponlo en tu `PATH`:

```sh
curl -fsSL https://github.com/antoniojosev/amnesia/releases/latest/download/amnesia-linux-amd64.tar.gz | tar -xz
install -m 755 amnesia-linux-amd64/amnesia ~/.local/bin/amnesia
amnesia version
```

Corre el daemon como servicio de usuario de systemd. `amnesia setup systemd` escribe el unit
(apuntando al binario que acabas de instalar) y te dice los comandos para activarlo; no los corre
por ti:

```sh
amnesia setup systemd
systemctl --user daemon-reload
systemctl --user enable --now amnesia.service
loginctl enable-linger "$USER"   # opcional: que siga corriendo al cerrar sesión
```

</details>

Después abre la interfaz:

```sh
amnesia open
```

La API pide credencial: `amnesia open` le pide al daemon un enlace de un solo uso y lo abre en el
navegador, que queda con sesión. Úsalo otra vez cuando un navegador te pida entrar.

Para probarlo sin servicio, corre `amnesia serve` en una terminal.

## Instalar en Windows (WSL2)

En Windows, amnesia funciona como VS Code con WSL: la app de Windows lista tus distros WSL2,
instala el binario de Linux en la que elijas al crear un workspace y la despierta o la actualiza
desde la interfaz. Cada distro es un host, y todas sus tarjetas se ven en un mismo sitio.

1. Descarga `amnesia-windows-amd64.exe` de la
   [última release](https://github.com/antoniojosev/amnesia/releases/latest), renómbralo a
   `amnesia.exe` y ponlo en una carpeta de tu `PATH`.
2. En PowerShell, crea la tarea de inicio de sesión que arranca el daemon. `amnesia setup task` la
   escribe y te dice los dos comandos `schtasks` para registrarla y arrancarla:

   ```powershell
   amnesia setup task
   ```

3. Abre la interfaz con `amnesia open`.

## Primeros pasos

1. La primera vez, amnesia te pregunta tu nombre (es opcional). Con él firma tarjetas, movimientos y
   notas de la bitácora, para distinguir lo tuyo de lo de tus agentes.
2. Crea un workspace: **Nuevo workspace** en Inicio (o la tecla `n`). Elige dónde vive (esta
   máquina, un host vinculado o una distro WSL), su carpeta raíz y los repos que entran.
3. Crea una tarjeta (`n`), escribe qué hay que hacer y pulsa **Trabajar**.
4. Sigue con otra cosa. Una tarjeta que te necesita aparece en **Esperan tu decisión** y en la
   Bandeja (`b`). Con `⌘K` / `Ctrl+K` encuentras cualquier tarjeta, repo u orden.

amnesia guarda sus datos en `~/.amnesia` (`%LOCALAPPDATA%\amnesia` en Windows): `config.yaml`, el
registro de eventos de los tableros, los workspaces y los tokens de acceso.

## Actualizar y desinstalar

Una vez al día el daemon pregunta a GitHub por la última versión publicada y, si hay una más nueva,
lo avisa en la Bandeja de la interfaz (indicando si es de seguridad). Es la única petición que amnesia
hace por su cuenta y no lleva datos tuyos. Se apaga con `updates.check: false` en `config.yaml` o en
Configuración.

Para actualizar, ejecuta `amnesia update` (desde la v0.2.0). Baja la última versión para tu sistema,
la comprueba contra `SHA256SUMS`, verifica que arranca, reemplaza el binario y reinicia el daemon
(eso corta las terminales vivas, así que pregunta antes). `amnesia update --check` solo dice si hay
una versión nueva; `--version v0.2.0` instala una concreta.

También se puede a mano: reemplaza el binario y reinicia el daemon
(`systemctl --user restart amnesia`). Los ajustes que solo se aplican al reiniciar ofrecen el botón
**Reiniciar ahora** en Configuración.

Para desinstalar en Linux:

```sh
systemctl --user disable --now amnesia.service
rm ~/.config/systemd/user/amnesia.service ~/.local/bin/amnesia
rm -rf ~/.amnesia   # borra tus tableros y ajustes
```

## Problemas comunes

Empieza por `amnesia doctor`: revisa el daemon, el servicio, las herramientas que usa amnesia y la
carpeta de datos, y dice cómo arreglar lo que encuentre. Pega su salida en los reportes de fallos.

| Problema | Qué hacer |
|---|---|
| `amnesia open` no hace nada o no conecta | El daemon no está corriendo: `systemctl --user status amnesia`, y el motivo en `journalctl --user -u amnesia -n 50`. |
| «El puerto 9810 está en uso» | Lo tiene otro programa. Ciérralo, o cambia `listen` en `~/.amnesia/config.yaml` y reinicia. |
| El navegador pide entrar | Ejecuta `amnesia open` otra vez: abre un enlace nuevo de un solo uso. |
| amnesia se para al cerrar sesión | Activa el linger: `loginctl enable-linger "$USER"`. |
| Una tarjeta no encuentra `claude`, `opencode` o `gh` | El servicio guarda el `PATH` de la terminal donde se configuró. Desde una terminal donde la herramienta funcione: `amnesia setup systemd && systemctl --user daemon-reload && systemctl --user restart amnesia`. |
| Una distro WSL no aparece en Windows | Tiene que ser WSL 2 (`wsl -l -v`); conviértela con `wsl --set-version <distro> 2`. |

Si se rompe otra cosa, [abre un issue](https://github.com/antoniojosev/amnesia/issues/new/choose)
con la salida de `amnesia doctor`.

## Seguridad

El daemon escucha en loopback (`127.0.0.1:9810` por defecto) y **toda la API pide credencial**: la
CLI y los agentes usan un token de `~/.amnesia/run/token`, el navegador una cookie que da
`amnesia open`, y los daemons vinculados su propio token. Un agente nunca puede cambiar la
configuración, el acceso ni el ciclo de vida del daemon. `allow_network: true` expone la API en tu
red por HTTP sin cifrar: úsalo solo en una red de confianza o detrás de un túnel.

Qué se protege y cómo separar entornos (otro usuario, otra distro) está en
[SECURITY.md](SECURITY.md). Para avisar de una vulnerabilidad, usa el
[reporte privado de vulnerabilidades](https://github.com/antoniojosev/amnesia/security/advisories/new)
o escribe a antoniovila.dev@gmail.com en vez de abrir un issue público.

Los archivos de las releases desde la v0.2.0 llevan una procedencia firmada. Para comprobar que una
descarga la construyó el flujo de release de este repositorio:
`gh attestation verify <archivo> --repo antoniojosev/amnesia`.

## Compilar desde el código

Necesitas Go 1.26 y Node 22 o más nuevo.

```sh
git clone https://github.com/antoniojosev/amnesia.git
cd amnesia
make build        # compila la interfaz y bin/amnesia
make test vet     # pruebas de Go
make dist         # archivos de la release en dist/: Linux amd64/arm64, el .exe de Windows, SHA256SUMS
```

Las pruebas de la interfaz se corren con `npm run test:e2e` en `web/` (necesitan Chromium; fija
`AMNESIA_CHROMIUM` si no lo encuentra).

- `cmd/amnesia` — daemon y CLI.
- `internal/domain` — entidades y reglas puras.
- `internal/hub` — registro de eventos por tablero y proyección de tarjetas.
- `web/` — interfaz (SolidJS + xterm.js), embebida en el binario.

## Contribuir

amnesia está en alpha y cambia rápido: abre un issue antes de un cambio grande. Tu primer pull
request necesita el [Contributor License Agreement](CLA.md) firmado una vez; un bot comenta en el PR
con el enlace. Detalles en [CONTRIBUTING.md](CONTRIBUTING.md). Las preguntas e ideas van a
[Discussions](https://github.com/antoniojosev/amnesia/discussions). Quien participa sigue el
[código de conducta](CODE_OF_CONDUCT.md) (en inglés).

Si amnesia te sirve, una ⭐ en el repositorio ayuda a que más gente lo encuentre.

## Licencia


[GNU Affero General Public License v3.0](LICENSE).
