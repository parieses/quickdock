# 快启坞 QuickDock

**Windows 桌面效率工具箱 · 本地开发环境管理器 · AI Agent 与 MCP 中枢**

`Resource tree` · `Global hotkeys` · `Runtimes` · `AI agent` · `Plugin ecosystem`

![Platform](https://img.shields.io/badge/Platform-Windows%2010%2F11-4a9eff?style=flat-square)
![Version](https://img.shields.io/badge/Version-v0.0.78-4a9eff?style=flat-square)
![License](https://img.shields.io/badge/License-MIT-4a9eff?style=flat-square)
![Built with](https://img.shields.io/badge/Built%20with-Go%20%2B%20Vue-4a9eff?style=flat-square)
![Framework](https://img.shields.io/badge/Framework-Wails%20v3-4a9eff?style=flat-square)

[中文](README.md) · **English**

[Website](https://parieses.github.io/quickdock/) · [Guide](https://parieses.github.io/quickdock/guide.html) · [Issues](https://github.com/parieses/quickdock/issues) · [Plugin marketplace](https://github.com/parieses/quickdock-plugins)

<p align="center">
  <img src="image/main-ui.png" alt="QuickDock main window" width="920" />
</p>

## Quick start in 30 seconds

1. Press `Ctrl+Space` to open the main window. On first launch a lightweight guide lets you pick a workflow (Developer / Office / Student / Everything) and trims the sidebar right away; change it any time in Settings → Navigation.
2. Press `Ctrl+K` to find projects, notes, todos and files — and to jump to any page by name, even one hidden from the sidebar.
3. To use the AI, configure a model first (any provider key, or a local Ollama / LM Studio / vLLM endpoint), then ask right in the AI page without switching windows.

> Moving to another PC? Read the "Machine migration" checklist in Feature details first: the credential vault is deliberately excluded from sync and needs its own `.qdvault` export.

---

## Contents

- [Why QuickDock](#why-quickdock) · [What is this](#what-is-this)
- [Features at a glance](#features-at-a-glance) · [Installation](#installation)
- [Feature details](#feature-details)
- [Architecture](#architecture) · [Tech stack](#tech-stack) · [Development](#development)
- [UI design](#ui-design) · [Plugins](#plugins) · [License](#license) · [Third-party components](#third-party-components)

---

## Why QuickDock

A developer's desktop usually has project folders, frequently used commands, API docs, todos, monitoring dashboards and several versions of runtimes open at once. Each is light on its own, but you switch between them dozens of times a day.

QuickDock puts them in one window, organized around a resource tree and global hotkeys, with screenshots, window tiling, local HTTPS sites, an AI assistant and a plugin system on the side.

- **Resource tree** — scene → collection → item, with drag sorting, FTS5 full-text search and variable expansion
- **Hotkeys** — `Ctrl+Space` main window, `Ctrl+K` command palette, `` Ctrl+` `` clipboard, `F1` screenshot; all rebindable
- **Runtimes** — languages, databases, middleware, network services and AI tools: install, switch versions, start/stop and read logs in-app
- **AI** — a local agent that can edit files and run commands (per-step approval and rollback), multi-model chat, SSH sidebar, clipboard/note quick asks, plus an MCP server
- **Scripts** — a local script station for JS / Python / Shell / Go / PHP with per-script dependencies, logs and AI-assisted editing
- **Netdrive** — a self-hosted browser for aggregated gateways; online preview/play and batch downloads go to the downloader
- **Machine migration** — export a full zip, or select only the features you need by navigation menu; import and merge on another PC, with the credential vault carried in a password-encrypted package
- **Vault** — one place for SSH / website / API credentials, AES-256-GCM with a DPAPI-wrapped key, optional browser extension autofill; no cloud, no telemetry
- **Install** — single-file, per-user installation, no admin rights, in-place updates
- **Lock** — `Ctrl+Alt+L` locks the UI while background jobs keep running; typo auto-unlock and a one-time recovery code

---

## What is this

| | |
|---|---|
| **Category** | Windows desktop launcher · local development environment manager · productivity toolbox |
| **Platform** | Windows 10 / 11 desktop app (Go + Wails v3 + Vue 3), single file, per-user install, in-place update |
| **Data** | Local SQLite + FTS5; optional WebDAV sync and machine zip migration; no account required |
| **AI** | Bring your own key for OpenAI / DeepSeek / Kimi / Qwen / Ollama / custom compatible APIs; a local agent that edits files and runs commands with per-step approval/rollback; MCP server included |
| **Runtimes** | Node.js, Go, PHP, Python, Bun, JDK, Erlang, MySQL, MariaDB, PostgreSQL, MongoDB, Redis, Memcached, RabbitMQ, MinIO, Nginx, Apache, Caddy, Traefik, Git, GitHub CLI, Composer, FFmpeg, aria2 and more — install / switch / start-stop / logs all in-app |
| **Extensions** | Plugin marketplace; pure-frontend, embedded JS sandbox and native subprocess runtimes with declarative Host API permissions |
| **License** | MIT, free, no ads, no paywall |

In one line: **one window for desktop shortcuts, global hotkeys, runtime installation and control, an AI agent and a stack of small tools** — no desktop full of icons, no separate manager per runtime.

Find it by these terms:

- **Productivity**: Windows launcher, desktop launcher, app launcher, command palette, clipboard manager (text / image / files / cleaning rules), window manager and screen tiling, screenshot annotation and desktop sticky notes, screen lock
- **Development**: local dev environment manager, runtime and SDK version manager with coexistence and per-project activation, local dev sites and HTTPS certs (mkcert; QuickDock itself never listens on a port), PATH visualizer, project directory health check, SSH / SFTP terminal, Git panel, aria2 download manager, OpenList / WebDAV netdrive
- **Tasks & monitoring**: todo list / kanban / four-quadrants / Pomodoro, cron and interval scheduler (once / every N / daily / weekly / monthly / cron), local script automation, uptime and port monitor, notification center, IMAP verification-code mailbox
- **Data & security**: local knowledge base (FTS5 trigram + vector recall fusion), quick notes with wiki links, local password manager (AES-256-GCM + DPAPI, browser extension autofill), migration and backup
- **AI**: local AI assistant, AI coding agent (edit files, run commands, stepwise rollback), run traces and usage stats, MCP server at `http://127.0.0.1:9230/mcp`, plugin ecosystem

---

## Features at a glance

<details open>
<summary><b>Core productivity</b></summary>

| Feature | Default hotkey | Notes |
|---------|----------------|-------|
| Scene / collection / item | — | Three-level resource tree, 6 item types, drag sorting, FTS5 search. Scenes are the outermost level; data from older multi-workspace builds was merged into scenes on upgrade (same-named scenes combine, no items lost). Scenes / collections / items can each be marked "exclude from Ctrl+K search", hiding them across the resource tree, command palette, AI and MCP (with a settings toggle to reveal hidden entries). Scenes and collections can be named into collapsible groups; batch delete / move across collections, color flags and custom icons; scenes export / import as JSON — import can create a new scene (duplicate names get a suffix), merge by name, or create renamed copies, so moving to another machine or repo does not mean rebuilding the tree |
| Command palette | `Ctrl+K` | One unified search: scenes, collections, items, notes, todos, **clipboard history, knowledge base**, apps, files, plugin commands and system commands — all resolved in a single IPC pass. The per-source caps are gone; results are scored by relevance + usage and groups are ordered dynamically by their best hit. Each group header offers "show all". A clipboard hit copies straight back to the system clipboard; a knowledge-base hit opens the KB page and runs the original query there. Type "new note / new todo" to create inline; URLs are saved as items; file results preview inline (images, code, Markdown, PDF, audio/video, archives, folders). Arrow keys stay with the text cursor while the input has focus |
| Clipboard history | `` Ctrl+` `` | Text, images and files; pinning, backend search, expiry cleanup, bulk clear, reveal in Explorer, save images, "paste as plain text / Markdown / JSON", multi-item paste queue, ignore by source window, pause capture. Screenshots and pasted images are OCR'd in the background and the text is written back onto the entry, so words inside a picture become searchable. Each opening refreshes to the newest entries; long text expands into a scrollable area with "Collapse" above it. The popover is larger and remembers its size, with saved phrases and presets in the toolbar for one-click pasting |
| Clipboard rules | — | Clean copied content by condition: trim blanks, drop empty/duplicate lines, sort, JSON format, strip ANSI, URL decode, case conversion; priority ordering and dry-run with a simulated source window |
| Quick notes | `Ctrl+Alt+N` | Tree-shaped Markdown notes, autosave, hide on blur; `[[wiki]]` links with backlinks, cross-links between notes / todos / items, graph view and block outline; left rail groups by recently edited; palette jumps to any note.Voice input with the microphone transcribes as you speak and inserts the text at the cursor
| Bookmarks | — | Read local Chrome / Edge / Brave / Chromium / Vivaldi / Firefox bookmarks directly (Chromium `Bookmarks` JSON, Firefox copies `places.sqlite`), or import an exported HTML file. Folders become collections, multi-level paths become group names, bookmarks become "web page" items; normalized URL dedupe makes re-import idempotent. Then fill icons, check dead links (404 / blocked / moved / content changed), merge duplicates and see curation insights (never opened, stale > 30 days, added this week); the whole set can also be exported back to Netscape HTML for a browser to re-import |
| Hotkey cheat sheet | — | Type `cheatsheet` in the palette, or use the button on Settings → Hotkeys. Shows currently effective bindings |
| Recent activity | — | Settings → History: usage heat on the left, operation timeline on the right, with the recycle bin on the same page |
| Log viewer | — | Settings → Logs: per-day app logs and crash records, level filters, cleanup, and one-click "ask AI about this log"; static logs load the latest 300 lines by default with a "Load 300 earlier lines" button at the top, and rows have no copy button — drag-select text and press Ctrl+C. "Export diagnostics" packs version, system, plugins, hotkeys, module switches and the tail of the last 7 days of logs (512KB each, including updater rollback logs) into a zip for an issue — no database, no keys. Error toasts carry a "Diagnose" action that hands the version and recent logs to the AI; Settings → About can file the problem on GitHub Issues with a prefilled title and diagnostics summary; there are also three diagnostic buttons — "Capture CPU profile" (60s sample while you reproduce a slowdown), "Capture heap profile" (one-shot Go heap profile for tracing memory objects), and "Capture execution trace" (10s of goroutine blocking / scheduling / GC events for "stuttered but CPU was idle" problems; high overhead, stops automatically) — answering where time is spent, where memory is allocated, and what a goroutine was waiting on, all saved to the diagnostics folder |
| Live log tail | — | Type `logtail` in the palette to run `tail -f` on any local file, pause and highlight keywords; the top status bar shows following / paused and lines read |
| Notification center | — | Bell at the sidebar bottom: monitor state, scheduler results, mail codes and AI completion, unread badges; filter and search by type, jump to the source; webhook bots can send a test message |
| Dashboard | — | A responsive square-tile widget wall (80px target cell, column count adapts to window width, dense fill): five cards appear by default (today card with lunar date / solar terms / do's and don'ts / weather, system overview, up next, ports, mail codes); the rest are added from the widget center with a large-card size carousel and 3D corner tilt. Long-press a card to enter layout mode: drag or click to swap, or save named Scene presets (with Work / Leisure templates); click the red × to remove a card; the gear resizes or hides it. Stale readings turn yellow after 5 min and red after 30 min; failures are marked in place instead of showing old values. Also adds a bookmark card and custom 1×1 shortcut cards |
| File shelf | — | Drag files or folders onto the dashboard card, or use "Add"; double-click to open, reveal in Explorer or remove. Stores paths only, max 200 |
| Mail codes | — | Multiple IMAP mailboxes (inbox read-only); new codes merge by account on the dashboard, click to copy and push a notification; opens the raw mail (HTML rendered as cards); security alerts land there too. Never marks read, sends or deletes mail |
| Weather & almanac | — | Open-Meteo / HeFeng / CaiYun / wttr.in with pinning and automatic fallback; keeps the last successful result so the card never blanks. Day/night derived from local sunrise/sunset. Offline lunar calendar and solar terms; taboos computed locally from the traditional Jianchu system, labeled as folklore reference. City search supports Chinese / English names and provinces |
| Window material | — | Win11 Mica / Acrylic / Mica Alt across the main window, four floating windows, SSH and plugin windows. Cards, popovers and input areas are translucent too, with each layer's alpha back-solved from "how much wallpaper is left underneath" so the sidebar and the cards never end up at different depths. Settings states which mode is "active this session" — material is fixed when the window is created and a restart is required, and that line exists so a saved-but-inactive choice does not look like a broken feature. Win10 or "Off" falls back to solid color |
| Startup lock | `Ctrl+Alt+L` | Lock the main and all standalone windows with one unlock box; floating hotkeys wake the main window with a hint. Monitoring, schedulers, IMAP, weather, clipboard capture, SSH sessions and MCP keep running. Auto-unlock after enough correct digits; one-time recovery code resets a forgotten password. Optional "lock after N minutes idle" times the last keyboard / mouse input, so watching a video still counts as idle |

</details>

<details open>
<summary><b>Tasks & monitoring</b></summary>

| Feature | Notes |
|---------|-------|
| Todos | List / kanban / four-quadrant views, subtasks, tags, recurrence, due reminders; subtasks can have their own due date, in-page search, calendar drag to reschedule; recurring tasks leave a completion trace instead of resetting in place, "this time only" or "all", snooze; recurring todos advance the original entry instead of spawning a new instance, weekly plans advance by calendar day so daylight-saving switches do not skip a slot; Pomodoro duration configurable with history, system notification and optional bot push; select several rows and a bulk bar completes / restates / deletes them in one go |
| Scheduled tasks | 7 action types × 6 schedules (once / interval / daily / weekly / monthly / cron), pinyin search and batch enable/disable, next-run countdown, cross-task history stats and CSV export, manual run. Actions can run an AI prompt or an existing script; AI results append to the same conversation by execution time; tasks can expire and auto-disable, missed slots are caught up within a window; manual runs are async with visible progress and cancellation; notifications are "every time / failures only / none", with a permanent archive in the notification center |
| Scripts | Browser-style local script manager: JS / Python / Shell / Go / PHP run directly; code, dependency files and variables editable in-page; auto-install requirements / npm / go mod / composer, interpreter resolution from script → env manager → PATH; manual / timer / file-change / local HTTP triggers, concurrency gate, timeout, logs and run history; scripts export as zip for machine migration; file watching can be switched off in one click (no cascading runs while editing dependencies), and new Go scripts get a go.mod automatically |
| Website monitoring | Six probe types (HTTP / TCP / DNS / Ping / local process / custom command), status code and latency, SSL expiry warnings, keyword and regex matching, trend chart, uptime doughnut, 24h p95 / p99 percentiles; read-only status page with static HTML export. Ping and command output is decoded from the system console encoding, so Chinese errors are no longer garbled; a transiently closed keep-alive connection is retried once on a fresh connection, so a healthy site is not reported down. State changes push notifications via 6 built-in bots plus Bark / Discord / Slack / Ntfy / Gotify / custom webhooks. Search, batch start/stop, drag sorting, global recycle bin (Settings → History, 30-day cleanup), maintenance and silence windows; deleted sites can be restored right on the page without digging through settings |

</details>

<details open>
<summary><b>AI & development</b></summary>

| Feature | Notes |
|---------|-------|
| AI assistant | OpenAI / DeepSeek / Kimi / Qwen / Ollama / Azure / custom compatible APIs; one endpoint can carry several models with a two-level model chip; SSE streaming, thinking and tool calls collapsed by default, multiple sessions with rename / search / star / summarize / Markdown export, segmented history and continuation; keys encrypted with DPAPI, plaintext viewable and copyable while editing |
| Prompt library | 13 built-in prompts, editable under Settings → AI Assistant; the `+` panel expands by category, variables like `{{date}}` are substituted on insert, and current conversation output or workspace files can be attached as reference chips |
| AI agent | Edits files and runs commands: per-step approval (remember by command family; chained commands do not false-match), or approve a whole plan at once — the AI submits the files it will touch and commands it will run, and nothing inside that plan interrupts again (anything outside it still asks); pre-write snapshots and stepwise rollback, line-level diff, project rule files and hooks, `@` file references and history, external MCP servers; three permission tiers (read-only / default / full access) — read-only does not even mount write tools, full access requires risk confirmation; selected skills expose their `SKILL.md` without extra confirmation and are marked on the message bubble; long commands go to background with a log panel and terminate button; tools can start/stop runtimes in the environment manager and read/write the frpc config; you can interject while an answer streams, and a waiting-to-send interjection can be withdrawn back into the composer for editing; when it needs a direction from you it renders a question card (whole-row checkboxes, an optional one-line note per option, paging, free-form addition) and the turn actually stops until you answer instead of assuming a direction; every answer ends with "AI-generated content — verify important information" |
| Run traces | The "Traces" drawer splits an answer into a run tree: which tool each step ran, its duration, lines changed and what subagents were assigned, layered by depth. Replayable after completion; 1s refresh while running, auto-stop at terminal state. "Subtasks" summarizes delegated agents and their steps. Context compression is recorded in both traces and the answer, with before/after sizes |
| Context usage | A toolbar dialog shows tokens used, distance to the model window and budget, and compression count; windows are recognized by model name, with manual compression available |
| Answer rendering | LaTeX, Mermaid, syntax highlighting, sortable tables with CSV export, sandboxed preview of `html` code blocks; figures and formulas copy as images; files written by the answer appear as "Artifacts", with preview and an inline CodeMirror 6 editor for config files |
| AI usage stats | Estimated cost, question count and tokens over 7 / 30 / all days, split by model and entry point, with cache hits listed separately |
| Image understanding | Paste, pick or drop images into a conversation; input mode configured per model capability |
| AI in terminal | SSH sidebar asks with the current screen attached, selected output as context; commands can be filled in or executed |
| AI on clipboard | "Ask AI" on a clipboard entry opens an inline panel with translate, summarize, format and free-form prompts |
| AI on notes | Embedded panel in the note floating window: summarize, polish, continue, translate |
| DeepSeek Harness | Full agent coding entry with auto-installed portable Node, native window on port 3080; WebView2 version checked before launch and the process auto-restarts on crash |
| MCP service | `http://127.0.0.1:9230/mcp`, tools in read-only / low-risk write / high-risk tiers (read-only + low-risk write open by default); downloader tools (list tasks and progress, pause / resume / delete), SSH tools (list hosts, SFTP read, restricted exec — no host authorized by default and per-host `mcpAllowed` opt-in; file-write and upload tools are deliberately absent), script tools (list scripts / source / logs, AI creates scripts and code/dependency files, running still requires per-script opt-in); high-risk process kill and raw system commands are never registered — they do not exist as tools |
| Git panel | SourceTree-like repository view: branches / tags / remotes / submodules, stash, file history and blame, amend, cherry-pick, revert, branch comparison and side-by-side diff, one-click SSH key setup for GitHub / GitLab, multi-select batch actions and archive export. The commit graph lays out lanes from each commit's parents (no `git log --graph` ASCII, so branch lines never break), history switches between "current branch" and "all", and the repo / worktree / detail columns plus the staged and unstaged panes are all draggable; conflicted files get a three-way view (ours / base / theirs) where you pick a side, write it and stage it in place, then continue or abort the rebase / merge |
| Environment manager | Install, switch, start/stop, configure and read logs for runtimes, all inside the user directory; upstream version lists cached in memory and on disk, refreshed in background; each runtime has a "?" info card (group, what this page does, hints, live status and official links), including special items like DSH; read-only project health check compares version declarations to installed/active versions and snapshots dependency manifests; PATH panel lists every runtime's bin directory with per-version enable/disable instead of wholesale overwrite. Built-in OCR lives here too: switch between the system engine and PaddleOCR ONNX, prepare or delete the model, and run a real test recognition in place. The "⋯" on each version row is the entry to everyday actions — view logs, open the data folder, run a five-point self-check (binary / PATH / ports / config / logs) — plus per-runtime operations (Python's site-packages and Scripts, Node's global packages and npm registry, Git's SSH key and global identity, Go's GOBIN, aria2's RPC and download folder, Redis info and flush, OpenList admin reset, Nginx / Apache reload). A service that fails to start has the reason shown from its log tail a few seconds later, and service ports are clickable to jump to the port page. Strata (a local-LLM runtime) is hosted here as well: control service start/stop, status, logs, config, API key, doctor and model folder, auto-registered as an AI provider once running, including an instance you started yourself in a terminal |
| Downloader | aria2 engine: links, batches, magnet, torrent, Metalink; status pages and seven-tab details, multi-select, speed chart, pre-download disk check, retry, completion notifications, per-task directory and per-file folder; retries carry the task's original auth options, and pasting multiple links switches to batch mode automatically; disk guard and engine self-heal on full disk; BT and remote engines; progress queryable through MCP |
| Netdrive | OpenList as aggregation gateway (Baidu / Quark → WebDAV + web UI) with a self-built browser instead of an embedded vendor page: directory browsing, online preview for images / video / audio / PDF / text (local proxy bound to loopback with a random token, Range passed through for video seeking), create / rename / delete / deep search / sort, batch downloads handed to the downloader with explicit file names. Gateway managed by the environment manager, password synced with its database on startup. You can also point it at an OpenList you already run yourself (Docker or another machine) — no second copy, and no fight over port 5244; transfers can be cancelled one at a time |
| Knowledge base | Import local docs (Word / Excel / PDF / Markdown / plain text / images) for Q&A and retrieval: scanned PDFs and images are OCR'd on import; Chinese uses FTS5 trigram, vector recall runs in parallel when an embedding model is configured, and the two are fused with RRF. Results include source snippets that link back to the original; documents are grouped into libraries and imported only once; AI answers, note bodies and clipboard entries can be added with one click |

</details>

<details open>
<summary><b>Toolbox</b></summary>

| Feature | Default hotkey | Notes |
|---------|----------------|-------|
| Screenshot | `F1` | Native layered overlay: region select, annotate, color picker, numbered markers, copy, save and sticky notes (transform, click-through, zoom) |
| Window management | `Ctrl+Alt+W` | 15 snap hotkeys and a nine-grid tiling overlay, leaving `Win+Arrow` alone |
| Local dev sites | — | Three-step wizard "directory → domain → certificate"; bind a custom domain and auto-issue an HTTPS certificate (mkcert). QuickDock itself never listens on a port |
| SSH terminal | `Ctrl+Alt+S` | Multi-tab terminal and SFTP (multi-select, atomic replace on write with remote hash check before overwrite), fingerprint trust, multi-host batch exec with live per-host output streaming and broadcast input (send one by one, confirm each), CSV export of results and retry only failed hosts, connectivity test, one-shot commands with risk confirmation. Port forwarding (local / remote / SOCKS5) with fill-in examples in the panel, auto-reconnect, and failed forwards can be restarted. Clickable URLs, keyword search/jump, draggable tabs; ProxyCommand, login commands, one-shot sudo and keyboard-interactive multi-round auth; OSC 7 syncs the local directory. Hosts support tags / colors / icons and one-way import of OpenSSH config (read-only, never writes back). Screen shares are sanitized before reaching a model: PEM blocks, key assignments, CLI arguments, credentials in URLs, Bearer and vendor tokens are stripped. The page also adds a "This PC" tab for local connections
| Vault | — | Web / SSH / database / Git / WebDAV / API keys in one place, AES-256-GCM with DPAPI-wrapped key, local only and excluded from sync; Chrome / Edge extension for autofill and save prompts; SSH asks inline when no password is stored. Editing an entry updates only the submitted fields, so existing notes / tags / favorites are never wiped. After a machine swap, reinstall or Windows account change an unreadable key is reported with a prompt to import a backup instead of just an empty list; the one-time recovery code requires an explicit confirmation before it can be dismissed |
| File search | — | Everything-backed page: four-state probe (missing / stopped / indexing / ready) with install guidance, on-page syntax cheat sheet, one-click presets (changed today / code files / large files / archives), recent searches, sort and limit, multi-select copy paths, inline file preview |
| OCR | — | Built-in, no plugin needed. Two engines: **system native** (Windows `Windows.Media.Ocr`, zero download, follows the system language packs) and **PaddleOCR ONNX** (offline, better on mixed Chinese/English and busy screenshots, ~180 MB model prepared once). Engine, model download, deletion and memory release all live in the environment manager; the knowledge base, clipboard screenshots and the AI assistant share the same engine |
| Offline speech-to-text | — | Prepared once in Environment Manager, then fully on-device: live word-by-word preview with punctuated final text. Background tasks convert multiple audio files into matching `.txt` files with a custom output folder, cancel and open-result actions. Notes and quick notes support microphone voice input; the AI assistant keeps read-aloud with preview, voice and speed controls |
| WebDAV sync & snapshots | — | Full JSON backup/restore, multiple versions, any WebDAV server |
| Data directory move | — | Settings → Storage & Sync changes the storage location and migrates the whole directory; takes effect after restart |
| Machine migration | — | On PC A export a zip (DB consistency snapshot + manifest): full machine or **select features by navigation menu** so only their tables and data-directory files are packed. On PC B import from Settings: rows are merged, not replaced — local records win and only missing ones are added, no directory switch, no restart. The vault is sealed with a user password for cross-machine restore. The package is inspected read-only before import (including its scope) and progress is reported throughout |
| UI zoom | — | Main window and all standalone windows scale together in six steps (100% / 110% / 115% / 120% / 125% / 150%, restart to apply). A separate "Text size" control scales only font sizes, applies instantly without restart, and is independent of UI zoom |

</details>

<details open>
<summary><b>Plugins</b></summary>

- Three runtimes: **none** (pure frontend), **goja** (embedded JS sandbox), **native** (separate subprocess), communicating over JSON-RPC 2.0
- 34 Host APIs in 14 capability groups, with declarative permission checks (filesystem scope, network allowlist, clipboard, processes, etc.)
- Host AI exposed to plugins: `host.ai.ask` reuses the user's configured profile, credentials never leave the backend; pass a `streamId` for streaming
- Official plugins install and upgrade from the online marketplace; manifests and development docs live in the [quickdock-plugins](https://github.com/parieses/quickdock-plugins) repository

</details>

---

## Installation

### Requirements

- Windows 10 1809+ or Windows 11
- WebView2 Runtime (bundled with Windows; 119+ recommended — older versions make the DeepSeek Harness window repeatedly show `connection lost`)
- About 50 MB on disk; runtimes are downloaded on demand

### Steps

1. Download `quickdock-amd64-installer.exe` from [Releases](https://github.com/parieses/quickdock/releases)
2. Run it; default install location is `%LOCALAPPDATA%\Programs\快启坞`, no admin rights needed
3. Launch `QuickDock.exe`; a tray icon means startup finished

Read the [guide](https://parieses.github.io/quickdock/guide.html) first if this is your first run; the same link is on the last Settings page (快启坞 QuickDock) and in the resource-tree empty state.

Keep the default install path. In-place updates need write access; moving to `C:\Program Files\...` means UAC on every update and automatic updates will fail, leaving only a manual overwrite.

A portable `quickdock-amd64.exe` is also available — put it in any user-writable directory; in-place updates work there too.

### Hotkeys

| Feature | Default |
|---------|---------|
| Toggle main window | `Ctrl+Space` |
| Command palette | `Ctrl+K` |
| Clipboard history | `` Ctrl+` `` |
| Quick note | `Ctrl+Alt+N` |
| Region screenshot | `F1`, falls back to `Ctrl+Shift+A` |
| Quick-save screenshot | `Shift+F1` (press `Enter` after capturing to save straight to disk) |
| Scrolling capture | `Ctrl+Alt+J` |
| GIF recording | `Ctrl+Alt+Shift+R` |
| MP4 recording | `Ctrl+Alt+Shift+M` |
| Window tiling overlay | `Ctrl+Alt+W` |
| SSH terminal | `Ctrl+Alt+S` |
| Lock UI | `Ctrl+Alt+L` |

All of these can be changed under Settings → Hotkeys (Common / Window Tiling tabs), with live re-registration. Type `cheatsheet` in the palette to see the effective bindings.

---

## Feature details

<details>
<summary><b>Scenes & resources</b></summary>

- **Scene**: the outermost level of the resource tree, with tags, icons and colors
- **Group**: scenes and collections can have a group name shown as a collapsible section; unnamed groups sink to the bottom. Scene exports keep groups intact across machines
- **Collection**: a concrete resource folder; default tool, open strategy and plugin binding can be set per collection
- **Item**: 6 types (web page, directory, app, command, tool, plugin); variables like `%WORKDIR%` expand on open
- **Search**: FTS5 over items plus pinyin initials and substring matching in the command palette; scenes, collections and items can individually opt out of `Ctrl+K` search. Hidden entries are filtered from the resource tree, command palette, AI tools and MCP results alike (Settings → Search scope), with a "show hidden items" escape hatch for editing
- **Bookmarks**: imported bookmarks land under a scene of type "Bookmark" and collections of type "Web page collection"; the folder path is kept as the collection group name

</details>

<details>
<summary><b>Command palette & search</b></summary>

- `Ctrl+K` opens a frameless palette with grouped results and keyboard-only navigation
- Backend resolves items / notes / todos in one pass; the remaining groups come from their own services
- File results preview inline; URL results can be saved as items without leaving the palette
- Typing a page name jumps straight to it (workspace, notes, todos, schedules, monitors, clipboard, runtimes, AI, plugins, scripts, bookmarks, downloads, netdrive, credentials); Git repos and SSH hosts get their own groups, and picking a host wakes the SSH window already connected to it
- New-note / new-todo actions create the entry inline and open it anchored
- Search exclusions and the `no_search` flag are honored by the palette, resource tree, AI tools and MCP tools alike

</details>

<details>
<summary><b>Dashboard & notifications</b></summary>

- The dashboard aggregates nine IPC sources and keeps them alive with KeepAlive, refreshing silently on activation
- **Widget wall**: responsive square grid (80px target cell, 12px gap, column count adapts to width, dense fill); default five cards (today, system overview, up next, ports, mail codes) out of 35; the rest live in the widget center by category as a large-card size carousel with 3D corner tilt — add directly at the previewed size. Size tiers are 1×1 shortcuts, 3×2 compact, 4×2, 4×3 default, with 5/6-wide options; oversized 14×1 / 14×2 / 7×3 / 9×2 tiers were removed
- **Long-press layout**: press and hold a card for about half a second — cards jiggle and show the dashed grid guide; drag a card onto another to swap (or click one, then another); a red × appears at each card's top-right to remove it (at least one stays); Esc or Done exits, Reset / Clear take two steps
- **Scene presets**: save the current card set (visibility / order / sizes) under a name and switch in one click; supports overwrite, rename and delete, plus one-click Work / Leisure templates
- **Content widgets**: Pomodoro (25/5/15 min, today's count kept locally), World clock (Local / Tokyo / London / New York with day-night indicator), Daily English (offline daily sentence with translation); alongside hot list, poems, quote, eats and wooden fish
- **New cards**: uptime monitor (renamed from "site health"), scheduled tasks (enabled first, failures pinned, sorted by next run; clicking a row jumps to that task), network activity (background module fetches grouped by domain), system resources (CPU / memory / every local disk, polled every 5 s, warn ≥70%, alert ≥90%; Windows and Linux only)
- **Today card**: the date bar is now a resizable, hideable card; do's and don'ts show a one-line summary and open a dialog for the full list instead of stretching the card
- Each row links to its page anchored on the underlying record
- The notification center archives status changes, scheduled results, mail codes and AI completion with per-type filters and search

</details>

<details>
<summary><b>AI, scripts & scheduling</b></summary>

- AI spaces separate normal chat from scheduled-task and SSH conversations; messages, tool rounds, reasoning and attachments are persisted
- Scheduled tasks share the MCP tool surface with the AI assistant; tasks without tools get a corrective retry
- Scripts store their body under `dataDir/scripts/<id>/` (disk is the source of truth); `script_envs` hold variables, secret ones marked
- Manual scheduler runs are asynchronous, with progress events and cancellation from the task list
- **Clarify before guessing**: at a fork the assistant shows up to four questions, each with two to four mutually exclusive options plus a free-text line; a finished card is locked
- **Model fallback**: candidates in one profile are tried on zero output or temporary upstream errors only; auth failures, a user stop and errors after output has begun never switch. The reply notes which model took over
- **Several models per endpoint**: tick more than one model under the same base URL and key and the composer chip expands as endpoint → model; the ticked order doubles as the fallback chain, and a single tick behaves exactly as before
- **Enhance prompt**: the button beside the composer rewrites half a sentence into a complete task — goals, steps and expected output made explicit, intent and details kept, nothing invented; the result stays in the box so you can edit before sending
- **Global instructions split into sections**: persona, standing rules and reply style each get their own budget, so a long persona no longer swallows the sections after it. Reply style ships with professional, friendly, blunt, creative, efficient, snarky and Socratic presets, or you can write your own
- **Round-by-round progress**: each round's thinking is grouped with the tools it called, the title reports round, characters and tool count live, and a second line says what it is doing right now — switching to subtask progress while waiting on members. "N edits" on a tool summary opens that diff, and finished answers show wall-clock time
- **Context broken down**: the context dialog splits usage into system prompt, tools and sub-agents, messages, connectors and skills, and a task can pick its own context size without changing the profile for other conversations
- **Artifacts you can read**: PDF, Word and Excel files render in the side panel alongside text, images and Markdown; config files stay editable in place
- **Memory upkeep**: dated running notes move out of MEMORY.md and daily logs older than 30 days are archived into topic files, all in the background; the AI can also append what a round did to the day's work log
- **Task lists follow their reply**: a plan produced while breaking down a task is stored on the reply that created it instead of piling onto the last answer, and expanding a member in the team card shows that sub-agent's own steps
- **Fork a reply**: "Fork" on a past answer copies messages up to that point into a new conversation, keeping directory, mode, skills and permissions; the original is untouched
- **Checkpoints with before / after**: every timeline step offers diff, before and after; "after" is the next snapshot touching the same file, or the current disk. A rollback restores files only and can itself be undone
- **Per-hunk approval**: edits touching several places list each hunk in the approval card; unticked hunks are skipped, skipping all rejects the edit, and a 90-second timeout rejects too
- **Browser control**: `browser_open` / `browser_tabs` / `screenshot` / `dom` / `eval` / `content` / `close`. With browser integration enabled and the extension installed, the vault reads "extension connected — AI can drive your browser" and uses your real browser with its login state; `browser_tabs` lists the tabs you already have open. Saving the connection key in the extension options reconnects immediately, without restarting the browser. Otherwise a headless Edge or Chrome is used and reclaimed after 10 minutes idle. `dom` clicks, fills and reads elements by CSS selector and works in live mode too; `eval` is headless-only (extension CSP blocks arbitrary scripts). Live mode opens only a new tab; `browser_close` closes only tabs the AI opened. If the extension drops while taking a screenshot, the shot falls back to the headless browser's current page and the result says so
- **Computer use**: `screen_capture` / `window_list` / `computer_click` / `computer_type` / `computer_key` / `computer_scroll` add screenshots, clicking, typing, key combos and scrolling. Coordinates come from the latest screenshot's width and height. Windows only, writes approved separately, unavailable to sub-agents
- **Code symbols and the web**: `code_symbols` finds definitions and references by exact identifier. Go files use a real AST: definitions carry the full signature and doc comment, references are tagged `call` / `assign` / `type` / `other`, and `kind=callers` returns only real calls. Pass `symbols[]` to scan several names in one pass, `file` to target one file, `outline=true` to list every top-level symbol, and `renameTo` to get a `{path,line,old,new}` preview without changing anything. The per-hit type is `symbolType`; the top-level `kind` is still the query scope (definitions / references / both). Other languages use regex, with limits of 60 definitions / 150 references / 4000 files / 6 seconds. `web_search` searches Bing first and falls back to DuckDuckGo's html / lite endpoints, and `web_fetch` resumes long pages with `offset`. `html` / `svg` blocks render inline in a sandbox without `allow-same-origin`; project hooks now cover six events, and built-in skills ship with the app
- **Delegation board**: the trace drawer switches between list and board views; the board has in-progress / done / failed-or-cancelled columns, and any single subtask can be stopped

</details>

<details>
<summary><b>Sites, certificates & local servers</b></summary>

- The site wizard binds a custom domain to a project directory and issues a local HTTPS certificate via mkcert
- QuickDock generates nginx / Caddy configuration but never rewrites their main config files and never listens on port 80 or 443 itself; 443 is the site port and 80 issues a 301 redirect

</details>

<details>
<summary><b>OCR</b></summary>

- **Built in, not a plugin**: OCR used to exist only in the ocr-tool plugin — delete the plugin and the capability was gone, while the knowledge base, clipboard and AI assistant were all waiting on it
- **System native**: Windows `Windows.Media.Ocr` (WinRT), zero download, follows the system language packs. Windows only — macOS Vision needs a Swift bridge and Linux needs tesseract, so both point at Paddle instead of pretending to work
- **PaddleOCR ONNX**: go-ocr + onnxruntime (purego bindings, no CGO, builds for win/mac/linux), ~180 MB of models downloaded once from ModelScope, then fully offline
- **Engine memory is returned on demand**: one recognition session (not one per CPU core); idle 10 minutes or 30 seconds after the clipboard OCR queue drains destroys the session, and Environment Manager has a "Free engine memory" button — model files stay, the next recognition reloads in a few seconds
- **Downloads are background jobs** on the environment manager's progress channel, and a file that is already on disk is never fetched twice — a loaded `onnxruntime.dll` cannot be replaced on Windows, so re-downloading would only fail at the rename step with `Access is denied`
- **Where it is used**: knowledge base (images and scanned PDFs), clipboard (screenshots OCR'd in the background and written back as searchable text), AI assistant (`ocr_image`, plus `file_read` OCR on scanned files)
- **Limits**: plain text only — table layout is lost, so verify numbers and proper nouns against the original; scanned PDFs are recognised page by page and truncated past 60 pages

</details>

<details>
<summary><b>Data, backup & migration</b></summary>

- **Snapshots**: JSON snapshots stored in the DB, with daily / weekly automatic retention under Settings → Snapshots
- **WebDAV sync**: full JSON backup to any WebDAV server, with password-protected configuration
- **Vault package**: `.qdvault` portable credential package sealed with a user password (the DB copy is DPAPI-bound and cannot be moved as-is)
- **Machine migration zip**: a `VACUUM INTO` database snapshot, a `quickdock-transfer.json` manifest and the data-directory files; select full machine or individual navigation features at export time, then merge on the target machine without switching directories or restarting
- **Data directory move**: repack the whole directory into a new location; effective after restart

**Before switching machines (the vault is deliberately excluded)**: ① on the old PC use Credentials → ⋯ → Export with a password (8+ characters) and carry the `.qdvault` file separately; ② if you set a startup password, make sure the one-time recovery code shown when you set it was saved — it is not synced either; ③ after restoring on the new PC, if the credentials page says "This PC cannot open the vault", click "Import encrypted backup" and enter the same password. Skipping these leaves an empty vault on the new machine — that is the security boundary, not a sync failure.

</details>

---

## Architecture

```
main.go  → Wails services (binding layer)  → internal engines
                                             env / dsh / plugin / db / platform /
                                             sync / webdav / dl / logger / sysutil /
                                             mcp / sites / winmgr / screenshot / migration
```

- **Facade layering**: domain capabilities live in 38 subpackages; the host core stays in `AppService`. `wails3 generate bindings` generates 38 service classes / 1013 binding methods (counted from exported binding functions; see the project tree below)
- **Platform differences** live only in `_windows` / `_unix` files; business code never imports `w32` / `windows` / `syscall` directly
- **Child processes** go through `internal/sysutil`; hidden consoles use `InitHiddenConsole()` and detached restart uses `sysutil.Command(...).StartDetached()`
- **Plugins** never pop system dialogs through the backend: use `host.dialog.*` / `qdPickFile` / `qdPickFolder`
- **Deletion** goes through `platform.MoveToTrash`, never `os.Remove`

---

## Tech stack

| Layer | Choice |
|-------|--------|
| Desktop shell | Wails v3 (Go + WebView2) |
| Backend | Go, modernc.org/sqlite, goja, dsh |
| Frontend | Vue 3 + Pinia + TypeScript, Vite |
| Search | SQLite FTS5 (unicode61 for items, trigram for notes and knowledge chunks) |
| AI | SSE streaming, MCP server, pluggable OpenAI-compatible profiles |
| Packaging | Single-file installer and portable exe, Windows-only releases |

---

## Development

### Prerequisites

- Go (see `go.mod` for the exact version) and Node.js with npm
- The Wails v3 CLI must match the Wails module version in `go.mod`

```bash
# Install the Wails CLI at the exact version from go.mod
go install github.com/wailsapp/wails/v3/cmd/wails3@<version>

# Frontend dependencies
cd frontend && npm install

# Regenerate bindings after changing Go services
wails3 generate bindings -clean=true -ts -i
```

### Common commands

```bash
wails3 dev                       # development build with hot reload
wails3 build                     # production build (includes vue-tsc)
go test ./internal/... ./services/...
npm --prefix frontend run check:i18n
npm --prefix frontend run check:css
npm --prefix frontend run check:bridge
```

### Data storage

The data directory defaults to `%APPDATA%\.quickdock` and can be relocated from Settings → Storage & Sync; `%APPDATA%\QuickDock\quickdock.json` records the override. The SQLite database, icons, clipboard images, plugins, scripts, AI checkpoints and portable runtimes all live there. `app_state` holds global settings; some UI-only preferences live in browser `localStorage` and are intentionally not migrated.

### Project structure

```
├── main.go                      # Wails app and service registration
├── internal/                    # Engine packages (no Wails dependency)
│   ├── env/ dsh/ plugin/ db/ platform/ sync/ webdav/ dl/
│   ├── mcp/ sites/ winmgr/ screenshot/ sysutil/ logger/
│   ├── bookmark/ linkcheck/ migration/ ocr/ ...
│   └── ...
├── services/                    # Wails facade layer, host + 38 domain packages, 1013 binding methods
├── frontend/
│   ├── src/components/          # Pages and shared UI
│   ├── src/composables/         # Reusable state and logic
│   ├── src/stores/              # Pinia stores
│   ├── src/styles/              # Design tokens and shared styles
│   └── bindings/                # Generated Wails bindings (do not edit by hand)
├── website/                     # Project site and guide
└── README.md / README.en.md     # Chinese (default) / English
```

---

## UI design

The UI follows a small set of conventions documented in `docs/conventions/ui.md`:

- One page header component (`.qd-page-header`, 46px) and one panel header (`.qd-panel-header`, 38px) — no ad-hoc headers
- Three button styles only: `.qd-btn`, `.qd-btn-primary`, `.qd-icon-btn`
- Optional window material (Mica / Acrylic): cards, popovers and input areas are translucent and carry `backdrop-filter`; at material level the three alphas are re-balanced from "wallpaper left = (1 − window) × (1 − card)" — raising a single layer does nothing, because a card always sits on top of the content area's own wash. With material off the backdrop is solid, so the blur is a no-op and the UI matches the old rendering. Opaque slabs at L3/L4 are opted out per page by an allow-by-name list (`html.qd-backdrop .app-content .xxx`); miss one and it stays a dead plate. Inputs, code blocks, badges and popovers deliberately keep a solid fill
- Frameless floating windows are hidden through services (`HidePaletteWindow`, `HideWinmgrWindow`), never `window.close()`
- Sidebar navigation can be reordered and hidden, and dashboard cards are reordered / resized / removed from the dashboard itself (long-press to edit, gear to resize or hide) or re-added from the widget center

---

## Plugins

Plugins are installed from the marketplace and launched immediately; closing the main window does not kill plugin backends. States are `running / registered / stopped / crashed`, with a 30-second idle degradation loop and a 10-minute destroy timer for hidden plugin windows. The Host API uses declarative capability checks and per-plugin filesystem scopes.

Capabilities are also gated at runtime: anything declared in the manifest is allowed, but a single category (files, clipboard, …) can be revoked without uninstalling the whole plugin. Revocation only accepts categories the plugin actually declared, and the revocation table is restored into the engine before plugins load — otherwise an already-started plugin could still call what you just switched off. See [quickdock-plugins](https://github.com/parieses/quickdock-plugins) for the manifest schema and development guide.

---

## License

[MIT](LICENSE) — free, no ads, no paywall.

## Third-party components

QuickDock builds on Wails, Vue, Go, SQLite (modernc), goja, aria2, mkcert, OpenList and many open-source libraries. Their licenses and notices are listed in the repository and in the in-app About page.
