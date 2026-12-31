<!-- README layout: overview → core capabilities → installation → hotkeys → docs → architecture → development → license.
     Full feature reference: docs/features.md (Chinese); getting started: docs/first-use-tutorial.md (Chinese). -->

<div align="center">

# 快启坞 QuickDock

**Windows productivity toolbox · local development environment manager · AI agent & MCP hub**

`Resource tree` · `Global hotkeys` · `Runtimes` · `AI agent` · `Plugin ecosystem`

![Platform](https://img.shields.io/badge/Platform-Windows%2010%2F11-4a9eff?style=flat-square)
![Version](https://img.shields.io/badge/Version-v0.0.80-4a9eff?style=flat-square)
![License](https://img.shields.io/badge/License-MIT-4a9eff?style=flat-square)
![Built with](https://img.shields.io/badge/Built%20with-Go%20%2B%20Vue-4a9eff?style=flat-square)
![Framework](https://img.shields.io/badge/Framework-Wails%20v3-4a9eff?style=flat-square)

[中文](README.md) · **English**

[Website](https://parieses.github.io/quickdock/) · [Guide](https://parieses.github.io/quickdock/guide.html) · [Issues](https://github.com/parieses/quickdock/issues) · [Plugin marketplace](https://github.com/parieses/quickdock-plugins)

</div>

<p align="center">
  <img src="image/main-ui.png" alt="QuickDock main window" width="920" />
</p>

One window for desktop shortcuts, global hotkeys, runtime installation and control, an AI agent and everyday tools. Local storage, no account, free and open source.

## Quick start in 30 seconds

1. Press `Ctrl+Space` to open the main window and pick a workflow on first launch.
2. Press `Ctrl+K` to find projects, notes, todos and files — or jump to any page by name.
3. Configure a model key (or a local Ollama endpoint), then ask right in the AI page.

## Core capabilities

| Capability | Notes |
|------------|-------|
| Resource tree & palette | Scene → collection → item hierarchy; `Ctrl+K` unified search and jump |
| Clipboard & notes | Text / image / file history with cleaning rules; tree-shaped Markdown notes with wiki links |
| Todos & schedules | List / kanban / four-quadrant views, Pomodoro; scheduled tasks with 7 actions and 6 schedules |
| AI assistant & agent | Multi-model streaming chat, edits files and runs commands with per-step approval and rollback; multi-tab right panel, temporary chat and LAN phone access |
| Environment manager & sites | Install, switch and start/stop language, database, middleware and server runtimes; local sites with automatic HTTPS |
| Scripts, monitors & notifications | Local scripts with per-script triggers; site and port monitoring, bot notifications and a notification center |
| SSH, Git & editor | Multi-tab SSH / SFTP, Git repository panel, built-in code editor |
| Downloads, netdrive & knowledge base | aria2 downloader, OpenList browser, local document search and Q&A |
| Screenshots & window management | Region capture and annotation, nine-grid tiling, one-key screen lock |
| Vault & plugins | Local encrypted credential vault with browser extension; plugin marketplace with declarative permissions |
| MCP & integrations | Local MCP service exposes host capabilities; `quickdock://` deep links and script trigger URLs |

Full feature reference (Chinese): [docs/features.md](./docs/features.md).

## Installation

- **Requirements**: Windows 10 1809+ / 11, WebView2 Runtime (≥ 119 recommended), ~50 MB disk
- **Steps**: download `quickdock-amd64-installer.exe` from [Releases](https://github.com/parieses/quickdock/releases), install per-user (no admin rights), and run it — the tray icon appears when ready
- **Portable**: download `quickdock-amd64.exe` into any user-writable folder; in-place updates work there too
- Keep the default install path; installing under `C:\Program Files\...` requires UAC on every update and breaks auto-update

## Hotkeys

| Action | Default |
|--------|---------|
| Toggle main window | `Ctrl+Space` |
| Command palette | `Ctrl+K` |
| Clipboard history | `` Ctrl+` `` |
| Region screenshot | `F1` (falls back to `Ctrl+Shift+A`) |
| Window tiling overlay | `Ctrl+Alt+W` |
| SSH terminal | `Ctrl+Alt+S` |
| Lock screen | `Ctrl+Alt+L` |

All can be rebound; type `cheatsheet` in the palette to see active bindings.

## Docs

- [Getting started tutorial (Chinese)](./docs/first-use-tutorial.md) · [Feature details (Chinese)](./docs/features.md)
- [Website](https://parieses.github.io/quickdock/) · [Guide](https://parieses.github.io/quickdock/guide.html)
- [Conventions](./AGENTS.md) · [UI design](./docs/conventions/ui.md) · [Design system](./DESIGN.md)
- [Plugin marketplace](https://github.com/parieses/quickdock-plugins) · [Issues](https://github.com/parieses/quickdock/issues)

## Architecture & stack

`main` → `services` (Wails facade) → `internal` (engine layer), one-way dependencies; the frontend talks to the backend over Wails IPC.

Go 1.26 + Wails v3 + Vue 3 / TypeScript + Vite + SQLite (WAL / FTS5), with a built-in MCP service and local AI streaming service. Data lives in a configurable local directory (Settings → Storage & Sync).

## Development

Prerequisites: Go 1.26+, Node.js 22+, and the Wails3 CLI matching `go.mod`.

```bash
go install github.com/wailsapp/wails/v3/cmd/wails3@v3.2.0
cd frontend && npm install
wails3 generate bindings -ts -i -clean   # after changing Go bindings
wails3 dev                               # development mode
wails3 build                             # production build
```

Formatting, checks and pre-commit rules: [AGENTS.md](./AGENTS.md).

## Plugins

Official plugins live in [quickdock-plugins](https://github.com/parieses/quickdock-plugins) and support pure-frontend, embedded JS sandbox and native subprocess runtimes, with runtime permission checks against the manifest.

## License

[MIT License](./LICENSE) © 2025–2026 王亮亮

## Third-party components

[Wails](https://wails.io/) · [Vue.js](https://vuejs.org/) · [Floating UI](https://floating-ui.com/) · [Lucide](https://lucide.dev/) · [modernc.org/sqlite](https://modernc.org/sqlite) · [marked](https://marked.js.org/) · [DOMPurify](https://github.com/cure53/DOMPurify) · [KaTeX](https://katex.org/) · [Mermaid](https://mermaid.js.org/) · [highlight.js](https://highlightjs.org/)
