# Changelog

All notable changes to amnesia are documented here: what changes for the people who use or run it.
The format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/) and versions follow
[Semantic Versioning](https://semver.org/). While amnesia is in `0.x`, a minor version may include
breaking changes; they are always listed under **Changed**.

## [Unreleased]

### Changed

- Shorter install command: `curl -fsSL https://useamnesia.dev/install.sh | sh`. It redirects to the same
  script on GitHub; the previous command keeps working.

### Fixed

- The handoff sheet, the context the agent receives and the workspace memory no longer write two
  periods between a decision and its reason (“… same direction.. Por qué: …”).

## [0.2.0] - 2026-12-22

Install and update in one step, a new-version notice and `amnesia doctor`.

### Added

- **New version notice.** Once a day the daemon checks the latest GitHub release and the interface’s
  inbox shows it, with a link to its notes; security releases say so. The result is cached in
  `~/.amnesia/actualizacion.json`, so restarts don’t ask again. Turn it off with
  `updates.check: false`. Builds without a release version (`dev`, a git hash) never check.
  New route `GET /api/actualizacion`.
- **`amnesia update`.** Downloads the latest release (or `--version vX.Y.Z`) for this system, verifies
  it against `SHA256SUMS`, runs it to check it starts and reports that version, replaces the binary
  atomically and restarts the daemon, then waits until it is back on the new version. It asks before
  restarting (live terminals are cut); `--yes` skips the question and `--check` only reports.
- **`amnesia doctor`.** Checks the version, the daemon (not running, port taken by another program,
  running another version), the systemd service and lingering (or the Windows task and WSL), `git`,
  Claude Code, OpenCode and `gh` as the daemon sees them (its `PATH` can differ from your
  terminal’s), and the data folder’s permissions and free space. Each problem comes with how to fix
  it; `--json` for scripts; exit code 1 when something fails. New route `GET /api/diagnostico`.
- **One-line installer** for Linux: `curl -fsSL https://raw.githubusercontent.com/antoniojosev/amnesia/main/install.sh | sh`.
  It picks amd64 or arm64, verifies the download against `SHA256SUMS`, checks the binary runs,
  installs it to `~/.local/bin` without root, enables (or restarts) the systemd user service, asks
  before enabling lingering and ends with `amnesia doctor`. Running it again updates. CI checks it
  with shellcheck and installs it in clean Ubuntu and Alpine containers.
- Release notes now come from this changelog and say how to update.
- README: one-line install first, a troubleshooting section, badges, how to verify a download and a
  clear “macOS isn’t supported yet”.

### Fixed

- **Environment proxy could cut responses short.** When an app answered while the proxy was still
  reading the end of a large request body (an upload), the response reached the browser truncated.
  The proxy now reads and writes at the same time (HTTP/1 full duplex).

### Security

- Release binaries carry a signed build provenance attestation; verify a download with
  `gh attestation verify <file> --repo antoniojosev/amnesia`.

## [0.1.1] - 2026-12-21

Security update. All users of 0.1.0 should update: replace the binary and restart the daemon.

### Security

- Release binaries are now built with **Go 1.26.12** (0.1.0 used 1.26.1). This fixes five `net/http`
  issues in the standard library reachable from amnesia's environment proxy and HTTP clients:
  [GO-2026-7052](https://pkg.go.dev/vuln/GO-2026-7052),
  [GO-2026-7051](https://pkg.go.dev/vuln/GO-2026-7051),
  [GO-2026-7049](https://pkg.go.dev/vuln/GO-2026-7049),
  [GO-2026-7037](https://pkg.go.dev/vuln/GO-2026-7037) and
  [GO-2026-6859](https://pkg.go.dev/vuln/GO-2026-6859). They allow excessive CPU or memory use or a
  crash; the daemon only listens on loopback, which limits who can reach it.
- `golang.org/x/text` updated to 0.45.0
  ([GO-2026-6629](https://pkg.go.dev/vuln/GO-2026-6629),
  [GO-2026-5970](https://pkg.go.dev/vuln/GO-2026-5970)).
- CI now runs `govulncheck` on every push, and releases always use the latest Go 1.26 patch.

## [0.1.0] - 2026-12-21

First public release (alpha). Linux (x86_64, arm64) with systemd, and Windows 10/11 with WSL2.

### Added

- **Board of cards for coding agents.** Every card has a title, a repo and a versioned spec with
  “done when” checkboxes; the session working on a card receives spec changes.
- **One branch, one terminal, one agent per card.** “Trabajar” creates the git worktree and branch,
  opens a real terminal in that folder and starts Claude Code or OpenCode with the card’s context.
  Terminals survive closing the browser.
- **Permission requests in the interface.** Approve, reject or “always” (per session) with the full
  command or diff in view. Destructive commands always ask; amnesia never approves on its own.
- **Git and PR tabs on each card.** Diff with line comments sent to the agent; open, check and merge
  PRs with `gh`.
- **MCP tools for agents** to tick spec checkboxes, write the card’s log and move the card.
- **Handoffs and memory.** “Seguir con…” builds an editable handoff sheet for the next session or
  agent; session summaries and workspace memory are fed to new sessions.
- **Workspaces** per project or client, with their own repos, context folder and optional
  credentials; workspaces on other users or WSL distros of the same machine appear in one interface.
- **Subtasks** that branch from their parent card and merge back from it.
- **Terminal status sensor** (working, needs you, failed, done) and “send this output to another
  session”.
- **Clickable file paths and commits** in terminals.
- **First-run flow**: optional name prompt and a “create your first workspace” start screen;
  settings that need a restart offer **Reiniciar ahora**.
- **CLI** for most of the above: `amnesia card`, `thread`, `handoff`, `term attach`, `desk`,
  `setup systemd`, `setup task`, `open`…
- **Release binaries** for Linux amd64/arm64 and Windows amd64, with `SHA256SUMS`.

### Known limitations

- The interface is in Spanish; commands, flags and configuration keys are in English.
- Windows + WSL2 builds and passes CI but has not yet been verified on a real machine.
- macOS is not supported yet.

[Unreleased]: https://github.com/antoniojosev/amnesia/compare/v0.2.0...HEAD
[0.2.0]: https://github.com/antoniojosev/amnesia/compare/v0.1.1...v0.2.0
[0.1.1]: https://github.com/antoniojosev/amnesia/compare/v0.1.0...v0.1.1
[0.1.0]: https://github.com/antoniojosev/amnesia/releases/tag/v0.1.0
