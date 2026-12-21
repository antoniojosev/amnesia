# Seguridad en amnesia

amnesia maneja terminales, git y archivos con las credenciales de quien corre el daemon. Esta página
dice qué protege, qué no y cómo configurarlo. Para avisar de un fallo, mira «Seguridad» en
[CONTRIBUTING.md](CONTRIBUTING.md).

## Lo que puede llegar al daemon

El daemon escucha en loopback (`127.0.0.1`). Loopback no es «solo tú»: llegan también los otros
usuarios del equipo, las distros WSL, los contenedores con red del host y cualquier proceso tuyo (un
agente, un script de npm). Por eso **toda la API pide credencial**:

| Credencial | Quién la usa | Dónde vive |
|---|---|---|
| Token del daemon | La CLI, los hooks y los agentes que lanza el daemon (variable `AMNESIA_TOKEN`) | `<home>/run/token`, permisos 0600 |
| Cookie del navegador | La interfaz | Se obtiene con `amnesia open` (enlace de un uso, 2 min); dura 30 días y se renueva sola |
| Token de un vínculo | Otro daemon (el orquestador) | Este daemon guarda solo su huella; el orquestador, el token en `<home>/acceso/vinculos.json` (0600) |

Sin credencial solo se sirven `/healthz`, los archivos de la interfaz (que sin cookie no pueden pedir
datos) y el canje del enlace. Las configuraciones de Claude Code (hooks, MCP) leen el token de
`${AMNESIA_TOKEN}`: nunca va escrito en ellas.

`auth` en `config.yaml`:

- `enforce` (por defecto): sin credencial, 401.
- `permissive`: deja pasar lo que llega sin credencial y lo anota en el log. Sirve para detectar
  clientes viejos al actualizar; no es para quedarse.

`allow_network: true` expone la API en la red. Sigue pidiendo credencial, pero va por HTTP sin
cifrar: úsalo en una red de confianza o detrás de un túnel.

## Separar entornos

Un **entorno** es el límite del sistema operativo donde corre un daemon: tu usuario, otro usuario
del equipo, una distro WSL, un contenedor. Un **workspace** vive dentro de un entorno.

| Separación | Cómo | Protege de |
|---|---|---|
| Ligera | Varios workspaces en un entorno, cada uno con su identidad (`claude_config_dir`, `gh_config_dir`, `git_name`/`git_email`, `ssh_key`, variables) | Mezclar cuentas, contexto y firmas. No impide que un proceso del mismo usuario lea otro workspace |
| Fuerte | Un entorno aparte (p. ej. otro usuario de Linux para el trabajo de la empresa) | Además, archivos, llaves y procesos, hasta donde lo garantice el sistema |

Para ver los entornos en una sola interfaz se **vinculan**:

```sh
# en el entorno que se deja ver (p. ej. como el usuario de la empresa)
amnesia link create --scope control     # o --scope view: solo tableros, tarjetas y estado
# en el orquestador
amnesia link add <código>
# para cortar el acceso, en el entorno que lo dio
amnesia link revoke <id|nombre>
```

Un vínculo nunca gestiona el acceso del daemon que lo dio. Ni la cookie ni el token de un daemon
salen hacia otro: el proxy del orquestador (`/h/<host>/…`) pone el token del vínculo.

**Límite:** el token de un vínculo vive en el home del usuario del orquestador. Cualquier proceso de
ese usuario puede leerlo y actuar con su alcance. Si un entorno no debe poder ser manejado desde
otro de ninguna forma, no lo vincules, o vincúlalo con `--scope view`.

## El asistente de la Terminal general

`general_access` (por workspace, o por defecto para todo el host en `config.yaml`) dice qué puede
hacer en cada workspace el asistente de la Terminal general y todo agente que hable por el MCP de la
interfaz:

| Valor | Puede |
|---|---|
| `full` (por defecto) | Leer código y memoria, ejecutar y escribir en los worktrees de sus tarjetas, delegar |
| `delegate` | Crear, mover y lanzar tarjetas, y leer su resultado. No lee código ni memoria |
| `view` | Ver tableros y tarjetas |
| `none` | Nada: el workspace no aparece |

Lo aplica el daemon dueño del workspace. Ningún agente cambia la configuración ni el acceso, tenga el
nivel que tenga. Es una barrera para agentes que cooperan: un proceso de tu mismo usuario puede
llamar a la API sin declararse agente. Tú, desde la interfaz, no quedas limitado.

Lo que el asistente lee de un workspace entra en el contexto de la cuenta de Claude con que corre.
Si el código de un workspace no debe pasar por esa cuenta, usa `delegate`: el trabajo lo hace un agente
del propio workspace, con su cuenta, y al asistente le llega el resultado (texto libre: puede traer
fragmentos).

## Revisión de aislamiento

Configuración › Entornos avisa, para cada entorno, de lo que deja que un proceso alcance más de lo
que amnesia separa:

- **Grupo `docker`**: equivale a root (montar el disco en un contenedor). Usa Docker sin root
  (rootless) por usuario.
- **sudo**: comprueba con `sudo -l` que no haya `NOPASSWD`.
- **Home legible por otros**: `chmod 750` (o 700).
- **`auth: permissive`** y **`allow_network`**.
- **Rangos de puertos que se pisan** entre workspaces de la misma máquina (el loopback es compartido).

amnesia solo mira: no cambia nada del sistema ni ejecuta sudo.
