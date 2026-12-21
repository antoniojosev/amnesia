# amnesia — notas del proyecto

## amnesia va a salir al público

No es una herramienta personal: la va a instalar gente con otros sistemas,
otras distros, otros workspaces, otras credenciales y otras formas de trabajar.
Todo lo que se haga debe tomarlo en cuenta:

- **Nada atado a una máquina concreta.** Ni rutas, ni distros,
  ni puertos, ni herramientas externas (pm, kip, Caddy, Orca) como requisito. Si se
  integra algo así, es opcional, se detecta y degrada bien cuando falta.
- **Plataformas.** Linux y WSL2 primero, pero sin romper en macOS: lo que lea
  `/proc` o dependa de WSL debe fallar en silencio y decir qué no está disponible.
- **Seguridad por defecto.** El daemon controla terminales, git y archivos:
  - Escucha en loopback; exponerlo exige `allow_network`. Loopback no es «la misma
    persona» (otros usuarios del equipo, distros, contenedores llegan a 127.0.0.1):
    toda la API pide credencial (`internal/acceso`): token del daemon, cookie del
    navegador (`amnesia open`) o vínculo de otro daemon (`amnesia link`).
  - Toda ruta nueva de la API va bajo `/api/` (o `/hooks/`, `/mcp…`, `/h/`): lo
    demás se sirve sin credencial como archivo de la interfaz. Lo que gestiona el
    acceso va bajo `/api/acceso/`, que ningún vínculo puede tocar.
  - Ni la cookie ni el token de un daemon salen hacia otro: el proxy `/h/<host>`
    pone el token del vínculo. Los agentes reciben el token en `AMNESIA_TOKEN` y
    las configuraciones de Claude lo leen de ahí (`${AMNESIA_TOKEN}`), nunca escrito.
  - Toda ruta nueva queda detrás de `proteger` (`internal/daemon/proteger.go`):
    Host local o permitido, y Origin propio en lo que escribe. No abrir excepciones.
  - WebSockets con `OriginPatterns` restringidos.
  - Rutas de archivos validadas con `Raiz.RutaSegura`; nada de comandos armados
    con texto del usuario.
  - Secretos (contraseñas, tokens, passphrases) nunca se guardan ni se loguean.
- **Multiusuario y permisos.** Hoy el daemon actúa con las credenciales de quien
  lo corre. Lo que dependa de identidad o permisos (Git/GitHub, secrets,
  integraciones) va como integración que cada usuario habilita.
- **Configurable, no fijo.** Decisiones de flujo (`pull --ff-only`, nombres de
  rama, shells, modelos) con un default sensato y configurables por workspace.
- **Compatibilidad entre versiones.** Los daemons de distintos hosts pueden ir en
  versiones distintas: la UI tolera respuestas viejas (campos ausentes, rutas
  404) sin romperse.
- **Textos y docs** pensados para alguien que no conoce el proyecto.
