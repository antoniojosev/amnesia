# amnesia

[![CI](https://github.com/antoniojosev/amnesia/actions/workflows/ci.yml/badge.svg)](https://github.com/antoniojosev/amnesia/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/antoniojosev/amnesia)](https://github.com/antoniojosev/amnesia/releases/latest)
[![License: AGPL-3.0](https://img.shields.io/badge/license-AGPL--3.0-blue)](LICENSE)

**Split the work across agents. Step in only when they call.**

amnesia is a board for coding agents running in parallel. Every task is a card with its own git
branch (in its own worktree), its own real terminal and its own agent session — Claude Code or
OpenCode. Run several at once, in one project or many, without losing track of any of them.

It runs on your machine: a single binary with the web interface built in. Nothing goes to an
amnesia server; each agent talks to its provider with your own account.

[Español](README.es.md) · Alpha · Linux, and Windows with WSL2 · [AGPL-3.0](LICENSE)

> **The interface is in Spanish for now.** English is coming. Commands, flags and `config.yaml`
> keys are already in English.

![Creating a card in amnesia and pressing “Trabajar”: the card gets its branch and terminal, and Claude Code starts on it](.github/assets/demo.webp)

<sub>Real time, sample board. The interface is in Spanish for now.</sub>

## What it does

- **A card per task.** A title, the repo and a short spec with “done when” checkboxes. The spec is
  versioned; if you change it, the session working on it gets the new one.
- **Work it on its own branch.** “Trabajar” creates the worktree and the branch, opens a real
  terminal in that folder and starts the agent with the card’s context. Terminals stay alive when
  you close the window.
- **Respond only when called.** When an agent asks for permission, its card moves to the top and
  you see the exact change before it touches anything. amnesia never approves for you, and an
  “always” rule never covers destructive commands (`rm -rf`, `push --force`, `reset --hard`,
  `DROP`…). Whatever you already allow in Claude Code still applies.
- **Review and merge from the card.** A Git tab with the diff, where a comment on a line goes
  straight to the agent, and a PR tab to open, check and merge (needs `gh`).
- **The agent keeps the board up to date.** Over MCP it ticks the spec’s checkboxes, records its
  decisions and problems in the card’s log and changes the card’s status.
- **Hand off and remember.** “Seguir con…” builds an editable handoff sheet for the next session or
  agent. When a session ends, amnesia summarizes it on the card, and the workspace memory goes into
  every new session.
- **Several projects, isolated.** One workspace per project or client, each with its own repos,
  context folder and, if you want, its own Claude and GitHub credentials. Workspaces can live on
  other users or WSL distros of the same machine; one interface sees them all.
- **Everything from the terminal too.** `amnesia card`, `thread`, `handoff`, `term attach`, `desk`…

![A card open: Claude Code working in the card’s terminal, with its branch, session and spec on the right](.github/assets/card-terminal.webp)

## Requirements

- **Linux** (x86_64 or arm64) with systemd, or **Windows 10/11 with WSL2**. macOS isn’t supported yet.
- **git**.
- **Claude Code** (`claude`) and/or **OpenCode** (`opencode`), installed and signed in. amnesia uses
  your install and your account, without touching their configuration.
- Optional: **GitHub CLI** (`gh`) with an active session, for the PR tab. Everything else works with
  any git repo, local or hosted anywhere.
- A browser window of at least 1024×720. There is no mobile app.

## Install on Linux

One line, no root:

```sh
curl -fsSL https://raw.githubusercontent.com/antoniojosev/amnesia/main/install.sh | sh
```

It downloads the latest release for your architecture, verifies it against `SHA256SUMS`, installs
it to `~/.local/bin`, enables the systemd user service and ends with `amnesia doctor`. Read
[`install.sh`](install.sh) first if you prefer; running it again updates amnesia.

<details>
<summary>Or step by step</summary>

Download the binary for your architecture (`amd64` or `arm64`) from the
[latest release](https://github.com/antoniojosev/amnesia/releases/latest) and put it on your `PATH`:

```sh
curl -fsSL https://github.com/antoniojosev/amnesia/releases/latest/download/amnesia-linux-amd64.tar.gz | tar -xz
install -m 755 amnesia-linux-amd64/amnesia ~/.local/bin/amnesia
amnesia version
```

Run the daemon as a systemd user service. `amnesia setup systemd` writes the unit (pointing at the
binary you just installed) and prints the commands to enable it; it doesn’t run them for you:

```sh
amnesia setup systemd
systemctl --user daemon-reload
systemctl --user enable --now amnesia.service
loginctl enable-linger "$USER"   # optional: keep it running after you log out
```

</details>

Then open the interface:

```sh
amnesia open
```

The API requires a credential, so `amnesia open` asks the daemon for a one-time link and opens it in
your browser, which stays signed in. Use it again whenever a browser asks you to sign in.

To try it without a service, run `amnesia serve` in a terminal instead.

## Install on Windows (WSL2)

On Windows, amnesia works like VS Code with WSL: the Windows app lists your WSL2 distros, installs
the Linux binary in the one you choose when you create a workspace, and wakes it up or updates it
from the interface. Each distro is a host, and all their cards show up in one place.

1. Download `amnesia-windows-amd64.exe` from the
   [latest release](https://github.com/antoniojosev/amnesia/releases/latest), rename it to
   `amnesia.exe` and put it in a folder on your `PATH`.
2. In PowerShell, create the logon task that starts the daemon. `amnesia setup task` writes it and
   prints the two `schtasks` commands to register and start it:

   ```powershell
   amnesia setup task
   ```

3. Open the interface with `amnesia open`.

## First steps

1. The first time, amnesia asks for your name (optional). It signs cards, moves and log notes with
   it, so your work is told apart from your agents’.
2. Create a workspace: **Nuevo workspace** on the home screen (or press `n`). Pick where it lives
   (this machine, a linked host or a WSL distro), its root folder and the repos to include.
3. Create a card (`n`), write what needs doing, and press **Trabajar**.
4. Keep working on something else. A card that needs you shows up in **Esperan tu decisión** and in
   the inbox (`b`). Press `⌘K` / `Ctrl+K` to find any card, repo or command.

amnesia keeps its data in `~/.amnesia` (`%LOCALAPPDATA%\amnesia` on Windows): `config.yaml`, the
boards’ event logs, the workspaces and the access tokens.

## Update and uninstall

Once a day the daemon asks GitHub for the latest release, and when there is a newer one it shows up
in the interface’s inbox (marked when it’s a security update). That request is the only one amnesia
makes on its own; it carries no data about you. Turn it off with `updates.check: false` in
`config.yaml` or in Configuración.

To update, run `amnesia update` (from v0.2.0 on). It downloads the latest release for your system,
checks it against `SHA256SUMS`, makes sure it runs, replaces the binary and restarts the daemon —
which cuts live terminals, so it asks first. `amnesia update --check` only tells you whether there is
a new version; `--version v0.2.0` installs a specific one.

You can also do it by hand: replace the binary and restart the daemon
(`systemctl --user restart amnesia`). Settings that only apply on restart offer a
**Reiniciar ahora** button in Configuración.

To uninstall on Linux:

```sh
systemctl --user disable --now amnesia.service
rm ~/.config/systemd/user/amnesia.service ~/.local/bin/amnesia
rm -rf ~/.amnesia   # deletes your boards and settings
```

## Troubleshooting

Start with `amnesia doctor`: it checks the daemon, the service, the tools amnesia uses and the data
folder, and says how to fix what it finds. Paste its output in bug reports.

| Problem | What to do |
|---|---|
| `amnesia open` does nothing or can’t connect | The daemon isn’t running: `systemctl --user status amnesia`, and the reason in `journalctl --user -u amnesia -n 50`. |
| “Port 9810 is in use” | Another program has it. Close it, or set `listen` in `~/.amnesia/config.yaml` and restart. |
| The browser asks you to sign in | Run `amnesia open` again: it opens a fresh one-time link. |
| amnesia stops when you log out | Enable lingering: `loginctl enable-linger "$USER"`. |
| A card can’t find `claude`, `opencode` or `gh` | The service keeps the `PATH` of the terminal where it was set up. From a terminal where the tool works: `amnesia setup systemd && systemctl --user daemon-reload && systemctl --user restart amnesia`. |
| A WSL distro doesn’t show up on Windows | It must be WSL 2 (`wsl -l -v`); convert it with `wsl --set-version <distro> 2`. |

If something else breaks, [open an issue](https://github.com/antoniojosev/amnesia/issues/new/choose)
with the output of `amnesia doctor`.

## Security

The daemon listens on loopback (`127.0.0.1:9810` by default) and **every API call requires a
credential**: the CLI and agents use a token from `~/.amnesia/run/token`, the browser a cookie from
`amnesia open`, and linked daemons their own token. Agents can never change the configuration,
access or lifecycle of the daemon. `allow_network: true` exposes the API to your network over
plain HTTP: only use it on a trusted network or behind a tunnel.

What is protected and how to separate environments (another user, another distro) is in
[SECURITY.md](SECURITY.md) (in Spanish). To report a vulnerability, use
[private vulnerability reporting](https://github.com/antoniojosev/amnesia/security/advisories/new)
or email antoniovila.dev@gmail.com instead of opening a public issue.

Release files from v0.2.0 on carry a signed build provenance attestation. To check that a download
was built by this repository’s release workflow: `gh attestation verify <file> --repo antoniojosev/amnesia`.

## Build from source

You need Go 1.26 and Node 22 or newer.

```sh
git clone https://github.com/antoniojosev/amnesia.git
cd amnesia
make build        # builds the interface and bin/amnesia
make test vet     # Go tests
make dist         # release files in dist/: Linux amd64/arm64, Windows .exe, SHA256SUMS
```

The interface tests run with `npm run test:e2e` in `web/` (they need Chromium; set
`AMNESIA_CHROMIUM` if it isn’t found).

- `cmd/amnesia` — daemon and CLI.
- `internal/domain` — entities and pure rules.
- `internal/hub` — per-board event log and card projection.
- `web/` — interface (SolidJS + xterm.js), embedded in the binary.

## Contributing

amnesia is in alpha and changes quickly: open an issue before a big change. Your first pull request
needs the [Contributor License Agreement](CLA.md) signed once; a bot will comment on the PR with a
link. Details in [CONTRIBUTING.md](CONTRIBUTING.md) (in Spanish). Questions and ideas go to
[Discussions](https://github.com/antoniojosev/amnesia/discussions). Everyone taking part follows the
[Code of Conduct](CODE_OF_CONDUCT.md).

If amnesia is useful to you, a ⭐ on the repository helps more people find it.

## License


[GNU Affero General Public License v3.0](LICENSE).
