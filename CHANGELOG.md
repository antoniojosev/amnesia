# Changelog

All notable changes to amnesia are documented here: what changes for the people who use or run it.
The format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/) and versions follow
[Semantic Versioning](https://semver.org/). While amnesia is in `0.x`, a minor version may include
breaking changes; they are always listed under **Changed**.

## [Unreleased]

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

[Unreleased]: https://github.com/antoniojosev/amnesia/compare/v0.1.0...HEAD
[0.1.0]: https://github.com/antoniojosev/amnesia/releases/tag/v0.1.0
