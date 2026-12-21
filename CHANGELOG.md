# Cambios

Formato: lo más reciente arriba. Solo lo que cambia el comportamiento visible
para quien usa o administra amnesia.

## Sin publicar

### Primera vez y armazón

- **Bienvenida**: la primera vez, si nadie eligió la persona, amnesia pregunta solo «¿cómo te llamas?». Es
  opcional; guardar escribe `person` y reinicia el daemon. Nueva ruta `POST /api/daemon/reiniciar`.
- **Laterales**: sin workspaces se pliegan las dos (sus botones las abren igual); en el tablero el Inspector
  solo aparece con una tarjeta seleccionada; doble clic en un workspace del riel abre o cierra la lateral.
- **Configuración volvía a fallar** con un workspace: pedía los ajustes por sus claves en español.

### Windows (compila; falta verificarlo en una máquina real)

- **Tableros sin miembros con nombre.** Un tablero creado por un daemon sin persona solo tenía una persona vacía
  y rechazaba a cualquier responsable («la persona no pertenece al tablero»). Ahora acepta a cualquiera con
  nombre; los tableros con miembros siguen restringidos a ellos.
- **Persona por defecto: el usuario del sistema.** Un daemon sin `person` en `config.yaml` ni `AMNESIA_PERSON`
  rechazaba crear tarjetas («falta la cabecera X-Amnesia-Autor…»). Ahora usa el usuario del sistema operativo,
  sin dominio y en minúsculas, y las distros que instala el orquestador heredan esa misma persona.
- **Un workspace o tablero nuevo en otro host se ve al momento.** El orquestador relee ese host en cuanto pasa
  por su proxy un cambio de workspaces o tableros, en vez de esperar a la revisión de cada 10 s.
- **Nuevo workspace pide la carpeta de contexto, opcional**, con el mismo «Elegir…». Si no se puede fijar, el
  workspace se crea igual y un aviso ofrece elegir otra.
- **Nuevo workspace en Windows**: ofrece «Este equipo» además de las distros WSL. En una distro que aún no
  tiene amnesia se puede elegir la raíz con el diálogo de Windows y detectar sus repos antes de instalar. El
  diálogo de carpetas funciona también en el daemon nativo, y la raíz, el explorador y la carpeta de contexto
  aceptan rutas de Windows (antes se rechazaba cualquier carpeta por comparar con «/»).
- **Instalar en Windows es un solo archivo.** `make dist-windows` incrusta en `amnesia.exe`, comprimido, el
  binario de Linux de su arquitectura; el orquestador lo usa para instalar o actualizar amnesia en una distro
  WSL cuando no hay `AMNESIA_LINUX_BINARY` ni `amnesia-linux-<arch>` junto al `.exe`. Un incrustado que no sea
  un ELF de esa arquitectura se rechaza igual que un archivo suelto (`422`).
- **amnesia compila para Windows** (`GOOS=windows`). Las terminales usan ConPTY (por
  `charmbracelet/x/xpty`; en Linux y macOS siguen siendo PTY de Unix y se comportan igual). El home es
  `%LOCALAPPDATA%\amnesia`, el arranque con la sesión es una tarea del Programador de tareas
  (`amnesia setup task`), la Terminal general ofrece PowerShell, pwsh, cmd y Git Bash (buscados con `where.exe`)
  y el agente de «Trabajar» corre dentro de `cmd /S /V:ON /C`. Lo que supone Linux (`/proc`, systemd, grupos de
  procesos) falla en silencio.

### Cambia el comportamiento

- **Las claves de configuración, los comandos y banderas de la CLI, las herramientas MCP, los roles de
  columna y las variables de entorno `AMNESIA_*` pasan a inglés**. Los yaml con claves
  antiguas (`config.yaml`, `workspaces/<ws>.yaml`, integraciones, manifiesto) se migran solos al cargarlos:
  queda una copia `*.antes-idioma` al lado y una línea en el log; no hay que tocar nada a mano. Los
  comandos y banderas antiguos de la CLI (`amnesia hilo`, `--seco`, …) siguen funcionando **una versión
  más** como alias ocultos. Las herramientas MCP antiguas (`contexto_cambios`, `tarjetas`, …) desaparecen
  sin alias: los agentes leen la lista en cada sesión. Los roles de columna `revision`, `hecho` y
  `descartada` se leen como `review`, `done` y `discarded` (los ids de columna no cambian). Las variables
  `AMNESIA_*` que estaban en español (`AMNESIA_TARJETA`, `AMNESIA_ENTORNO`, `AMNESIA_SESION`, `AMNESIA_GESTIONADA`,
  `AMNESIA_PUERTO_N`, `AMNESIA_PERSONA`, …) pasan a inglés (`AMNESIA_CARD`, `AMNESIA_ENV`, `AMNESIA_SESSION`,
  `AMNESIA_MANAGED`, `AMNESIA_PORT_N`, `AMNESIA_PERSON`, …): amnesia exporta solo los nombres nuevos a terminales,
  agentes, recetas y bootstrap, y donde los lee (hooks, CLI, sensor, puente) **las antiguas se siguen leyendo una
  versión más**. Quien tenga scripts, recetas o archivos de inicio de shell que las usen debe pasar al nombre nuevo.
- **Se eliminó el escáner de sesiones externas.** El daemon ya no lee cada 10 minutos
  los transcripts de `~/.claude/projects` para traer a la memoria las sesiones de
  `claude` abiertas a mano fuera de amnesia, ni les crea hilo ni encola su cierre.
  Lo ya importado se conserva; `amnesia thread archive-imported [--workspace <ws>] [--dry-run]`
  archiva los hilos que había creado y `amnesia thread delete-imported` los borra
  con sus sesiones.
- **Un nombre `<algo>.localhost` propio ya no abre la interfaz.** Cualquier
  `<nombre>.localhost` (salvo `amnesia.localhost`) es ahora el nombre de la app
  de un entorno y lo atiende el proxy del daemon: si no existe ese entorno, la
  respuesta es 404. Quien abría la interfaz con un nombre propio (por ejemplo
  `mipc.localhost`) debe añadirlo a `allowed_hosts` en `config.yaml`. Un
  `Host` que no es local ni está permitido sigue respondiendo 421, como antes
  (protección contra DNS rebinding).
- **Un entorno no puede llamarse como la tarjeta de otro workspace.** Si la
  reserva de puerto de la tarjeta `T-1` es del workspace `ws1`, un entorno de
  `ws2/T-1` se rechaza (nombre en uso) en vez de tapar el puerto de esa
  tarjeta en `t-1.localhost`.

- **`amnesia mem import engram` rechaza un repo del mapa que el workspace no
  declara** (`proyecto=workspace:repo`), en vez de guardarlo tal cual en todo lo
  importado. No se escribe nada. Además, el fin de una sesión importada sube si
  un export más nuevo trae prompts posteriores, y el informe cuenta aparte las
  sesiones repetidas o ajenas al import («omitidas»).

- **El entorno ya no entra completo en el contexto de arranque.** El paquete de
  inicio de «Trabajar» y el contexto de un agente abierto a mano en una terminal
  ya no traen el estado del entorno con su URL, puertos, procesos y la lista de
  herramientas `env_*`. Traen hasta tres líneas fechadas y solo si hay algo (el
  entorno cayó, fallan los tests, hay errores nuevos desde que empezó la
  sesión); un entorno sano no deja ninguna. El detalle, con las direcciones, lo
  da `env_status` (en un agente abierto a mano, `GET
  $AMNESIA_URL/api/tableros/{t}/tarjetas/{id}/entorno`).

### Mejoras

- **PRs y despliegue de la tarjeta, detectados con `gh`.** Al abrir una tarjeta con rama, su
  daemon pregunta a GitHub (como mucho una vez por minuto y sin bloquear) por los PRs de esa rama
  y rellena las filas «PRs» y «despliegue» del panel: el PR a la rama de QA (`prs.qa_branch` del
  workspace; por defecto `qa` si existe) y los de la rama principal, con su estado. El botón ↻
  consulta en el momento. Sin `gh` instalado o sin sesión no cambia nada.
- **Integrar una subtarea en su madre.** En la madre, cada subtarea con rama tiene un botón
  **Integrar**: hace `git merge --no-ff` de la rama de la hija en el worktree de la madre. Sin
  conflictos, la hija pasa a «hecho» y las dos lo anotan en su bitácora. Con conflictos, el merge
  queda a medias en la carpeta de la madre, el panel lista los archivos y ofrece **Ver en Git**
  (la vista Git de la madre), **Pasar a un agente** (arma un relevo de la madre con los archivos en
  conflicto) e **integrar de nuevo** una vez resuelto. Solo integra una
  persona: un agente recibe 403. Nuevas rutas `POST /api/tableros/{t}/tarjetas/{id}/integrar` y
  `…/integrar/relevo`. La hoja de relevo de cualquier tarjeta con una fusión a medias ahora lista
  los archivos en conflicto.
- **Pregunta a la terminal: contexto de amnesia al otro lado de un ssh o un contenedor.** Un
  agente que corre dentro de un `ssh`, un `docker exec` o un `kubectl exec` no recibe las variables
  de la terminal; ahora puede **preguntarle por la propia terminal** (`OSC 7600`, número
  provisional) y el daemon contesta por la misma vía. En una terminal local contesta el contexto
  completo (el mismo de `/hooks/terminal/contexto`, el hilo, el MCP); con `ssh`, `mosh`, `docker`,
  `podman` o `kubectl` en primer plano pide antes **confirmación en la interfaz** («dar contexto a
  `qa-server`», con «siempre para este host», que se guarda en `<home>/contexto-hosts.json`) y solo
  entrega la tarjeta y la carpeta, sin MCP. El hook `SessionStart` del plugin del puente pregunta
  por `/dev/tty` (con DA1 detrás y un tope de 300 ms) cuando no tiene `AMNESIA_URL`. También cuenta como
  remoto un `ssh` lanzado por un script o por `gcloud compute ssh` dentro del mismo grupo en primer plano, y el
  destino nunca lleva valores de opciones (`--env TOKEN=…`) ni nada que parezca un secreto.
- **Subtareas: tarjetas hijas.** Una tarjeta puede tener hijas (`padre`), del mismo tablero y
  sin ciclos. Se crean desde la interfaz (**+ Subtarea**), con `amnesia subtask new <tablero>
  <padre> <título>`, con `POST …/tarjetas/{padre}/subtareas` o, un agente, con la herramienta
  `subtask_create` de su sesión (solo bajo su tarjeta o una subtarea suya). «Trabajar» en una
  hija hereda el repo de la madre y crea su rama **a partir de la rama de la madre** si esta ya
  tiene worktree. La tarjeta madre trae sus `hijas` con el estado del agente, el sensor de su
  terminal y los archivos que tocan (hooks `PreToolUse` y plugin de OpenCode), y marca los que dos
  hijas tocan a la vez. La interfaz las muestra dentro de la madre y, con **Ver subtareas en el
  tablero**, como tarjetas propias. Nuevo evento de tablero `tarjeta.padre`; nuevas rutas
  `POST …/tarjetas/{id}/subtareas`, `POST …/tarjetas/{id}/padre` y `POST /hooks/terminal/archivo`.
 
- **Manda la salida de una terminal a otra sesión.** Un botón «Mandar a…» (↗) en la
  pestaña de cada terminal, en cada comando fallido de la Mesa y en la tarjeta flotante
  «te necesita» abre la lista de sesiones vivas de tu mismo workspace (las que lanzó
  amnesia y los agentes abiertos a mano en otras terminales); al elegir una, la salida
  recortada y sin secretos (el comando, su código y hasta 40 líneas útiles) le llega con
  su siguiente mensaje, sin interrumpirla y sin copiar y pegar. Nuevas rutas
  `GET /api/terminales/{id}/destinos` y `POST /api/terminales/{id}/mandar`.
- **El relevo: seguir un trabajo con otra sesión.** Cada tarjeta y cada hilo abierto
  tiene un botón **Seguir con…** que lanza Claude u OpenCode en la misma carpeta (el
  worktree de la tarjeta, la carpeta del hilo) con una **hoja de relevo** como contexto
  de inicio: hasta 40 líneas con siete secciones fijas (objetivo, hecho, decisiones,
  pendiente, cómo probarlo —con el comando de tests del manifiesto del repo—, ojo y
  detalle), armada con lo que amnesia ya sabe y editable antes de lanzar. El detalle
  (diff por archivo, el porqué de cada decisión, momentos clave de la bitácora, comandos
  del sensor) va en un anexo en `<home>/relevos/<id>.md`, nunca dentro de un repo. Claude
  recibe la hoja en su `SessionStart`; OpenCode, como instrucciones de la sesión. El
  trabajador de cierre deja armado el relevo al terminar cada sesión; también se pide con
  `POST …/relevo` y `amnesia handoff <hilo|tarjeta>`. La bitácora anota «relevo de Claude
  a OpenCode». Las sesiones guardan ahora `opencode` como herramienta.
- **El trabajo suelto tiene su hilo.** Cada sesión suelta (la que abres en un
  workspace sin tarjeta, o la que abriste por tu cuenta y encuentra el escáner)
  recibe un hilo propio, con la carpeta donde se trabaja y un nombre sugerido:
  el de la carpeta y, cuando llega tu primer mensaje, la primera línea de lo que
  pediste. Si algún hilo abierto se parece (misma carpeta o palabras en común),
  amnesia lo propone y puedes unir la sesión a él («Unir a…»): el hilo que se creó
  solo se retira. El tablero muestra los hilos abiertos a su lado
  (`GET /api/workspaces/{ws}/hilos?abiertos=1`, con cuántas sesiones tiene cada
  uno, cuál sigue en curso, la última herramienta y el resumen del último cierre).
  Un hilo sin actividad durante 14 días (`threads.archive_days` en `config.yaml`)
  se archiva —sale de la lista y de lo que se sugiere, pero no se borra
  (`estado=archivado` en la API, `amnesia thread ls --archived`)— y vuelve solo al
  retomar una sesión suya o asignarle otra. Las bases de memoria existentes se
  migran solas (esquema v4).

- **Un agente puede leer las otras terminales de su workspace.** Dos herramientas nuevas en el
  servidor MCP de cada sesión: `terminales` (id, carpeta, tarjeta, agente, último comando, si falló y
  hace cuánto) y `terminal_output(id, cuanto)` (la salida del último comando, del último que falló, la
  pantalla o los últimos N). Solo ve las terminales de su workspace y de su misma persona; la salida
  llega recortada (el comando, su código y hasta 40 líneas con los errores y el resumen de las pruebas) y
  con los secretos tachados, y los programas que redibujan la pantalla se leen tal como se ven. El
  contexto de la tarjeta explica la regla de «la otra terminal» (gana el error más reciente de la misma
  tarjeta o carpeta; con dos candidatas, el agente pregunta). Nueva ruta
  `GET /api/terminales/{id}/salida?cuanto=`. `GET /api/terminales` suma `workspace` y `persona` a
  cada terminal.
- **Los tests que fallan llegan por el canal.** Si otra sesión o una persona
  corre los tests de la tarjeta y fallan, las sesiones que la siguen reciben un
  aviso con el nombre de la prueba (alta si el agente trabajaba, normal si
  esperaba); si vuelven a pasar tras avisar del fallo, también se avisa. Quien
  pidió la corrida no recibe aviso: ya tiene el resultado.
- **Decide los permisos de los agentes desde la interfaz.** Cuando Claude Code (en
  una sesión de «Trabajar» o abierto a mano en una terminal de amnesia) u OpenCode
  van a pedir un permiso y tienes amnesia abierta, una ventana te muestra el
  comando o el diff completo con **Aprobar**, **Rechazar** y **Siempre** (esa
  herramienta, solo en esa sesión). Sin la interfaz abierta, o si no decides en
  `permissions.wait_s` segundos (60), el agente pregunta en su terminal como siempre:
  amnesia nunca aprueba por su cuenta. Los comandos destructivos (`rm -rf`,
  `git push --force`, `git reset --hard`, `DROP`, `TRUNCATE`; configurable en
  `permissions.destructive`, también por workspace) siempre preguntan, aunque haya un
  «siempre». Vista **Permisos** por workspace y terminal, con las reglas vivas.
  Nuevas rutas `POST /hooks/permiso`, `GET /api/permisos`, `GET /api/permisos/ws`,
  `POST /api/permisos/{id}/decision` y `DELETE /api/permisos/reglas/{id}`.
- **Cada sesión se entera de lo que cambia mientras trabaja.** Si la spec de su
  tarjeta cambia, la tarjeta pasa de columna (a revisión o descartada es lo más
  urgente), alguien decide o comenta, el entorno cae o una terminal de su
  workspace falla o se bloquea, la sesión lo recibe con su siguiente mensaje, una
  sola vez y agrupado (dos cambios de spec seguidos son un aviso). Hay un tope de
  6 avisos con su texto por hora y ~400 tokens por entrega (`channel.max_per_hour`
  y `channel.max_tokens` en `config.yaml`); el resto llega contado en una línea y
  se pide con la herramienta `context_changes`. Funciona en las sesiones que
  lanza amnesia, en `claude` abierto a mano en una terminal de amnesia (hook
  `UserPromptSubmit` del plugin) y en OpenCode (plugin). API:
  `GET /api/sesiones/{id}/avisos?pendientes=1` y
  `POST /api/sesiones/{id}/avisos/entregados`.
- **Los avisos urgentes pueden llegar al momento a Claude (opcional).** Con
  `channel.channels: true` en `config.yaml`, las sesiones de «Trabajar» de Claude se
  abren con un servidor de canal (channels de Claude Code, vista previa) y los
  avisos de prioridad alta (la tarjeta pasa a revisión o se descarta, el entorno
  cae mientras el agente trabaja) le llegan en cuanto se producen, sin esperar al
  siguiente mensaje. Está apagado por defecto: Claude pide confirmar una pantalla
  de desarrollo al abrir cada sesión y un administrador de una organización Team o
  Enterprise debe habilitar los canales. Con `channels: false`, o si algo falla,
  el aviso llega con el siguiente mensaje como siempre. Nueva ruta
  `GET /api/sesiones/{id}/avisos/altas` (SSE, solo sesiones del daemon).
- **El plugin de OpenCode ya no gasta un aviso en una llamada que el agente no ve.**
  El hook de OpenCode también corre al generar el título, resumir o compactar la
  sesión; ahora el plugin pide los avisos sin consumirlos y los confirma cuando la
  llamada fue de un agente.
- **`amnesia mem context-usage <workspace>` cuenta qué contexto sirve.** Anota qué
  bloques de contexto (entorno, terminales, relevo, memoria) se le entregan a cada
  sesión y cuántos tokens cuestan, y cuántas veces el agente los usa después:
  llamando a la herramienta del detalle, abriendo su archivo o pidiendo el detalle
  de un aviso con `context_changes`. `--since` acepta `24h`, `7d`, una fecha o
  RFC 3339 (por omisión 7 días) y `--json` imprime los números. El registro se
  guarda 30 días en la memoria del workspace (API:
  `GET /api/workspaces/{ws}/memoria/contexto-uso`). No cambia lo que recibe el
  agente: solo lo anota. Junto a él queda escrito, y probado, el selector que
  decidirá qué bloques ofrecer (una línea y solo si algo está mal, cambió o la
  persona lo pidió) y que todavía no gobierna ninguna entrega.
- **Cada terminal informa de su estado** (`estado` en `GET /api/terminales` y en el
  WebSocket de la terminal): lo que dice el agente por OSC 7501 (idle, working,
  blocked con su motivo, done), el comando en primer plano (corriendo o terminado,
  y si fue largo; solo Linux) y el título. El daemon contesta la consulta de OSC
  7501 de los agentes y ninguna otra. El umbral de «comando largo» es
  `sensor.length_s` en `config.yaml` (30 s por defecto).
- **La interfaz muestra lo que ve el sensor de cada terminal.** Las pestañas de
  terminal se colorean por estado (azul trabajando, rojo te necesita o falló,
  verde terminado); la Mesa lista las terminales en «Te necesitan» (un agente
  bloqueado, o un comando largo que terminó con error) y en «Trabajando»; y una
  tarjeta flotante avisa de las que te necesitan y no tienes a la vista, con
  «Ver el error» que abre su pestaña. Opcionalmente, con el permiso del navegador,
  también una notificación si la pestaña del navegador no está activa. Con un
  daemon antiguo, sin `estado`, todo queda como antes. La notificación del sistema no
  lleva el detalle de lo que se pide aprobar.
- **Un agente abierto a mano en cualquier terminal de amnesia conoce amnesia.**
  `claude` (2.1.280 o más nuevo) u `opencode` que escribas en una terminal de
  amnesia —también después de cambiar de shell o de carpeta— arranca con las
  herramientas de la interfaz (hosts, Mesa, tableros, tarjetas, `ui_focus`,
  `ui_open`) y sabe dónde está: el host, la tarjeta cuyo worktree es la
  carpeta o el workspace que la contiene. No se toca la configuración de
  Claude ni de OpenCode: cada terminal lleva `CLAUDE_CODE_PLUGIN_DIRS` y
  `OPENCODE_CONFIG_CONTENT`. En un host que no es el orquestador, su daemon
  reenvía esas herramientas al orquestador.

- El escáner de sesiones externas vuelve a mirar lo que no tenía workspace cuando
  cambian los workspaces (sin reiniciar el daemon), reparte los cierres por turno
  empezando por las sesiones más recientes y ya no relee ni cuenta como
  actualizadas las sesiones cuyo cierre quedó diferido por el tope.
- Los puertos que se reservan por tarjeta se consideran ocupados también si algo
  contesta en loopback aunque el bind funcione (un servidor en `0.0.0.0` en
  macOS).
- El ejecutor propio lee USER_HZ del kernel en vez de suponer 100, identifica un
  proceso readoptado por su inicio exacto en ticks (ya no con 2 s de margen en
  Linux) y no recorre todo `/proc` en cada consulta de estado ni en cada vuelta
  de la espera de `Parar`.
