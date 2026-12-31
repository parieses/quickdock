# Changelog (English)

> English twin of `CHANGELOG.md` — **section headings, order and item counts must stay in sync** with the Chinese file. CI update notes only read the Chinese file; this one feeds the in-app version history (Settings → About) when the UI language is English.
>
> Release convention: add a `## vX.Y.Z` section per release (heading exactly matches the tag), optional `YYYY-MM-DD` date line, then `- ` bullets written as user-facing feature descriptions. Historical sections are append-only.

## v0.0.80

2026-12-31

- Phone access arrives in the runtimes page: set a password of at least 6 characters to enable a LAN AI chat page (port 9231 by default) and continue from a phone on the same Wi-Fi. Session grouping, collapsed-by-default lists with Show more, running-state sync, thinking and tool traces, Chinese tool verbs, current conversation title and per-turn usage dialog all match the desktop; changing the password immediately invalidates logged-in phones
- The AI side panel becomes multi-tab: artifact previews (including clickable image paths in replies), a workspace folder tree, a working-tree diff and ephemeral chats. Ephemeral chats inherit the main conversation's context, never store message content, disappear when the tab closes and keep only usage records; secondary toolbar actions move into the More menu and panel width is remembered as a share of the window
- `schedule_create` now supports every action except scripts — open an app, folder or URL, run a command, send an HTTP request or run an AI prompt — and `schedule_update` edits existing tasks incrementally by task ID; both show an approval card and can remember grants by task name or ID
- All native date and time inputs are replaced by one custom picker supporting datetime / date / time modes with optional seconds, clickable or typed; migrated across schedules, todos, the dashboard and snapshot settings
- Draggable column widths in Mail Center, Workspace, Notes, Git and the AI side panel are now persisted as a share of the window, with double-click on a divider restoring the default so narrow windows no longer get oversized panes
- Raised the token budget tiers for 1M-context models: main loop plus sub-agents stays under 10 million tokens, reducing repeated budget hits on long tasks
- Fixed AI auto-memory not generating: the distillation `<挪>` example now meets the minimum line count, and truncated output is automatically retried with the raw text logged
- Further tightened the settings system and residual blue-purple focus rings, synced plugin fallback styles with the new theme, and slimmed the READMEs to a business-card overview with full details in docs

## v0.0.79

2026-12-30

- Modern minimalist visual refresh across the app: neutral graphite palette, unified 12px spacing and card / button / tab treatment, top-centered symmetric ambient glow with softer card highlights, and better dark / light theme and title-bar coordination
- Tuned dark backdrop contrast: control surfaces, placeholders, secondary text and badges are now legible on bright wallpapers; removed solid blue-purple buttons from the plugin marketplace and unified all selection states to a neutral style
- Workspace three-column layout follows the new design, and an item's open count updates immediately on launch; notification center actions stay right-aligned
- Dashboard wooden fish feels responsive: "+1" and ripple fire on pointer down, rapid taps each float independently, and click feedback remains even with Windows animation effects disabled
- Simplified crash rows in the log viewer with raw-text copying, refined SSH toolbar and tab bar, and moved the file search bar and AI progress bar to cleaner positions
- Website and browser extension adopt the matching desktop palette; design conventions and docs updated

## v0.0.78

2026-12-28

- Dashboard moves to a dynamic square-tile grid with tightened size tiers: 1×1 tiles stay perfectly square with real shortcut icons, columns adapt to window width, 4×2 system overview no longer clips its readouts, and layout editing regains its jiggle / dashed grid guide plus a one-click Clear all cards action
- Widget Center becomes a large-card size carousel (dots / wheel / drag / arrows with 3D corner tilt) and adds cards directly at the previewed size; the wooden fish gets a hand-drawn SVG with a strike animation, and the off-work card gains new 3D cat / bird artwork
- Dashboard Scene presets (save / overwrite / rename / delete, with one-click Work / Leisure templates) and three offline content cards — Pomodoro, World clock and Daily English — are now live
- Window Manager overlay (Ctrl+Alt+W) moves to a FluidUI GPU-native window: real app icons, per-app saved tiling bindings, click a cell to snap, plus fixes for the overlay closing after a right-click binding and stale bindings leaking across apps
- Clipboard probing pauses while the session is locked or remote-disconnected and resumes on unlock, instead of flooding failure logs
- Upgraded Wails and @wailsio/runtime to v3.2.0
- Fixed a startup crash where App.vue called useI18n inside mounted, interrupting deep-link, theme and language initialization
- Fixed functional spinners freezing when Windows "Animation effects" is off, while decorative animations still respect the system setting
- Restored text selection and copying in Git diffs, commit subjects and file paths, with line numbers excluded from copied text
- Shortcut cards now fetch site favicons and app icons, and the SSH tab bar's "This PC" entry moves after the "+" new-tab button
- Fixed desktop notifications containing emoji failing to send on Windows (Toast XML truncated by UTF-16 code-unit mismatch); system toasts now strip unsupported characters while the in-app notification center keeps the original text
- Fixed benign ResizeObserver layout notification loops being logged as frontend crashes; layout callbacks are coalesced into the next frame so crash logs stay clean

## v0.0.77

2026-12-27

- Offline speech-to-text in Environment Manager: prepare once, then transcribe fully on your PC with live word-by-word preview and punctuated final text
- Background transcription tasks: pick multiple audio files and convert each into a matching .txt file, with a custom output folder, cancel and open-result actions
- Voice input in notes and quick notes: words appear as you speak and land at the cursor when you stop; the AI assistant keeps read-aloud with preview, voice and speed controls
- Fixed silent read-aloud: preview and message playback now produce sound, with a clear message if playback fails
- Larger clipboard popover that remembers its size, rearranged toolbar, saved phrases with presets for one-click pasting, and faster history search
- New bookmark card and custom 1×1 shortcut cards on the dashboard
- Local terminal opens in its own window, and the SSH page adds a "This PC" tab
- RSS feeds now keep a bounded number of entries; downloads follow your system proxy, and speech assets resume cleanly after interruptions
- Dashboard moves to a responsive square-tile grid (80px target cell, dense fill) with tightened size tiers (1×1 / 3×2 / 4×2 / 4×3 plus 5/6-wide options); the Widget Center becomes a large-card size carousel with wheel / drag / arrow switching and 3D corner tilt
- Dashboard adds Scene presets: save, overwrite, rename, delete and switch whole card sets in one click, with one-click Work / Leisure templates
- Three offline content cards join the dashboard: Pomodoro, World clock and Daily English, available from the Widget Center

## v0.0.76

2026-12-25

- The dashboard is rebuilt as a customizable widget wall: 31 cards with multiple size tiers, add cards by category in the Widget Center and pick a size first; the gear at each card's top-right resizes, hides or configures it; overview readouts and quick actions stay on top
- Long-press any card to enter layout editing: cards jiggle with a reference grid, drag a card onto another or click two cards to swap, the red x at the top-right removes a card, and Reset (two-step) restores the default layout
- Four new cards: Scheduled Tasks (enabled first, failures on top, click a row to jump to that task), Network Activity (outbound domains and hit counts), System Resources (CPU / memory / local disks, refreshes every 5 seconds, Windows and Linux), and Uptime Monitor (renamed from Service Health)
- Dashboard widgets now pull real data: trending lists, daily quote / poem, Chinese public holidays (three-source fallback, monthly refresh) and 7-day weather; the calendar becomes a full almanac (solar terms / festivals / lunar date, click for do's and don'ts), and the Today card collapses the almanac to one summary line that opens a full dialog
- Dark theme switches from cold blue to neutral graphite gray, with solid accent and semantic text colors separated for clearer hierarchy
- Use the ↑ / ↓ arrow keys in the main window to switch sidebar pages
- AI chat: queued messages waiting to be sent can be edited before insertion, and a message is now inserted right after the turn that produced it; when a run ends with unfinished checklist items you can click Continue to pick them up in one go
- AI auto-detects model context windows, runs conservatively on unknown models with manual override, and lowers the window when an overflow error comes back; built-in model price list and context windows updated, unpriced models are itemized in settings, and rolling back a conversation reminds the model to re-read it
- AI Settings adds Reasoning Levels: configure off / low / medium / high per model and send them as parameter = value, with reasoning_effort / enable_thinking presets; consecutive all-failed tool rounds in a reply now converge and wrap up
- AI memory notes are now one fact per line, and expired daily memories are marked pending distillation before archiving
- Fixed GPU desktop duplication output going black without being flagged and retried forever; removed the discontinued Notes floating window from the Window modules diagnostics list; fixed the right edge of AI chat messages being covered by the message navigator

## v0.0.75

2026-12-24

- Fixed F1 screenshots crashing the app on some PCs: when a capture method is unavailable on that machine it now switches to a compatible one automatically, so screenshots work again
- Shortcut Settings and Window Management are merged into one Shortcut Settings page with Common and Window Tiling tabs, keeping all hotkey changes in one place; hotkeys are checked together and no longer clash
- GIF / MP4 recording hotkeys are now rebindable in settings; defaults moved to Ctrl+Alt+Shift+R / Ctrl+Alt+Shift+M so they no longer clash with Window Tiling's Restore and Minimize

## v0.0.74

2026-12-23

- New MP4 screen recording (Ctrl+Alt+Shift+M): H.264 with accurate colors and roughly one tenth the size of the same GIF, using the same select-and-record flow; GIF output width is raised to 1440px with better downscaling and color mapping so tutorial text stays sharp
- Faster, more reliable captures: desktop duplication via the GPU is now preferred, so hardware overlay areas such as video no longer turn black; it falls back to the original path automatically if unavailable
- Knowledge base and AI attachments now accept legacy .doc / .wps Word files: when Word or WPS is installed locally, text is extracted after automatic conversion, and MCP file_read supports them too
- Better OCR for scanned PDFs: when embedded page images cannot be extracted (CCITT / JBIG2 and similar encodings), the page is rasterized in full before recognition
- Copying the same clipboard item again now updates its copy count, timestamp and list position together instead of leaving it in the old spot
- Fixed Windows frpc updates failing with "being used by another process"; the Git sidebar badge no longer counts the system and managed copies as two versions, and the Git status table warns about PATH conflicts
- AI Settings now separates enabling models (checkboxes) from picking the active one (dropdown lists checked models only, closes on outside click or Esc); "Ask AI to continue" moves into the background jobs panel, and the sidebar dropdown no longer renders a white popup in dark mode

## v0.0.73

2026-12-22

- New GIF screen recording (Ctrl+Alt+Shift+R): select a region and it starts the moment you release the mouse; click the status bar or press the hotkey again to stop and auto-encode, with a live frame showing the capture area
- New scrolling capture (Ctrl+Alt+J): select a region, scroll with your own mouse wheel, and new content is stitched into one long image with dedup — works on browsers, chat apps, anything
- Major annotation upgrade: new pen, highlighter and spotlight tools; selected shapes get resize handles, Ctrl+[ ] reorders layers, arrows can be dragged into curves; font sizes up to 9 steps, color and size remembered across sessions, plus JPG export
- Capture efficiency trio: Shift+F1 saves straight to disk without a dialog, F3 pins the clipboard image onto the screen, PageUp/PageDown reviews the last 8 shots for one-click re-selection
- Color picker supports Ctrl+arrow keys for 1px adjustments; the scroll wheel drills through window layers during region selection
- Fixed all loading spinners freezing when Windows "animation effects" are turned off

## v0.0.72

2026-12-21

- The editor terminal moves from the left sidebar to a bottom panel: multiple tabs, side-by-side split per tab, a draggable panel height, and shells stay alive when the panel is collapsed or tabs are switched; the menu bar gains a Terminal group with Ctrl+` to toggle, Ctrl+Shift+` for a new terminal and Ctrl+Shift+5 to split
- SSH batch execution streams output live: expand a host while the command is running to watch it, and the final result replaces it when done; Stop now takes effect immediately instead of sticking in the running state
- Port forwarding is easier to get right: a failed forward can be started again, editing a stopped rule no longer silently starts it, and a new rule with auto-start enabled starts right away; the panel header has a "?" button with fill-in examples for local, remote and SOCKS5 forwards
- OCR uses far less memory: fixed the first recognition loading multiple weight sets and spiking memory by about 1 GB; the engine is released after 10 idle minutes or 30 seconds after clipboard image recognition finishes, and Environment Manager has a "Free engine memory" button
- Fixed apps and files in Ctrl+K opening in the editor after another tool was set as default in Settings; "Set as default" now only picks the preset open method for new items
- Memory diagnostics add a Window modules list that maps the repeated same-name WebView2 processes in Task Manager; AI sources are deduplicated per site and collapsed by default, the model dropdown shows the full provider/model name, and the installer ships gzipped frontend assets (about 12 MB smaller)

## v0.0.71

2026-12-20

- The log page adds "Capture execution trace": one click records goroutine blocking, scheduling and GC events for 10 seconds, aimed at "the UI stuttered but CPU was idle" problems. It has a high overhead and stops automatically when time is up
- Together with the existing CPU profile and heap snapshot buttons, diagnostics now cover three angles — where time is spent, where memory is allocated, and what a goroutine was waiting on. Open the exported trace with Go's built-in go tool trace to replay it step by step
- Fixed the lost styling on the OCR / MCP / WebDAV panels in Environment Manager: an earlier page split left their styles on the parent component, making the three panels render incorrectly; they are restored now
- AI task durations are now consistent: the same task shows one duration across the job bar, timer bar, stats row and completion card, with millisecond precision for short tasks and minute/second or hour/minute display for long ones
- Fixed scrambled worksheet order when reading xlsx files, and reused compiled regular expressions in version probes and symbol search to cut resource use during long-running sessions

## v0.0.70

2026-12-19

- Closing Settings or switching pages from the log page no longer hitches: it loads the latest 300 lines by default with a "Load 300 earlier lines" button at the top, and the per-line hover copy button is gone — drag-select log text and press Ctrl+C instead
- The memory diagnostics panel stops polling while collapsed, and refreshing memory readings no longer pauses the backend; the log toolbar adds "Capture heap profile" to save a one-shot heap profile for tracing where memory objects come from
- Bookmark dead-link checks use much less memory and CPU: content comparison runs in a single pass and HTTPS certificate validation results are cached per host, so leaving the app running no longer keeps costing resources
- Background loops are lighter: process monitoring uses the native snapshot API with a 5-second cache, DNS lookups get a short-lived cache, and SSH idles without allocating; one-off AI questions can override the model per request, and SSH session events / batch dialog display issues are fixed

## v0.0.69

2026-12-18

- Explorer context menu: enable it in Settings, then right-click a file or the empty area of a folder to "Open with QuickDock Editor"; right-clicking a folder loads it as a workspace root. It writes to the current user hive, needs no admin rights, and the uninstaller clears the keys
- The AI conversation sidebar groups tasks by their working directory with a filter at the top, and no longer presents internal random task folders as workspaces; a new always-on message list on the right jumps back to an earlier question and highlights the one you are reading
- The log page can capture a 60-second CPU profile: reproduce the slowdown while it records, then stop it. The profile is saved in the diagnostics folder alongside your diagnostic bundle
- "Network activity" now lives only in Settings: it is gone from the sidebar, its "hidden" group, the Settings → Navigation toggles and Ctrl+K quick navigation. Deep links still open it
- The editor and long documents feel snappier: the file tree only re-lists folders that actually changed, note word counts / tag parsing / log highlighting no longer repeat the same work, and the Git file tree keeps every directory level instead of collapsing single-child chains
- Fix: creating a skill no longer fails when the SKILL.md goes into the skills folder outside the current task directory; that folder is allowed only when skill_creator is active for the session

## v0.0.68

2026-12-14

- A brand-new built-in editor: Ctrl+Alt+E opens an independent borderless window; the file tree and tab set restore on reopen, and the file being edited gets periodic recovery snapshots so unsaved work survives a crash; in-file find plus VS Code-style cross-file search &amp; replace (dry run first, confirm entry by entry, files with unsaved edits skipped); "Open in editor" works from every page.
- Git and AI live inside the editor: the SCM panel handles stage / commit / branches / push-pull / stash / discard (inline confirmation), AI drafts commit messages from the current diff, and the commit graph shares the main Git panel's lane algorithm; the AI workspace panel shares the main window's session system, Ctrl+\ completes inline (ghost preview, lands only on confirm), AI changes render as a diff you can apply per hunk or revert entirely; plus an outline pane, inline blame, local history snapshots and four editor color presets.
- AI packing gains the zip_pack tool: zip files and folders inside the working directory in one step, credential files (.env, keys) and symlinks skipped by default, overwriting requires an explicit flag — no more throwaway packing scripts.
- Finished background jobs deliver their result card back to the session that started them, ready to resume with one click even after you switched away; the AI jobs panel gains "stop all" to end every running job across sessions.
- Model choice is remembered per session: different tasks under the same profile keep their own model instead of bleeding into each other.
- SSH and editor windows hidden for 30 minutes straight are destroyed to free memory, with instant recall afterwards and SSH sessions staying connected; editor windows with unsaved tabs are never destroyed.
- Fixes: the two MCP tool registries are deduplicated by name when merged (no more duplicate env_status), and the "Network activity" nav entry is hidden by default for existing users too.

## v0.0.67

2026-12-10

- AI approval gains plan mode: before touching anything the agent submits the full plan — files it will change and commands it will run — and a single approval covers everything inside it, while anything outside still asks step by step.
- The command palette is now a unified search: clipboard history and the knowledge base join Ctrl+K, per-source caps are gone, results are scored by relevance plus usage and groups are ordered by their best hit, and every group offers "show all". A clipboard hit copies back to the system clipboard; a knowledge-base hit opens the KB page with your query already searched.
- An interjection waiting to be sent can be withdrawn back into the composer for editing; the skill list shown when picking a skill is refreshed every time it opens.
- The AI can manage runtimes through tools: start/stop environment-manager runtimes and read/write the frpc config; the context-window slider now takes effect after dragging.
- The environment manager now hosts Strata: its control service (a private Python runtime, installed and updated with the app) gets start/stop, status, logs, config, API key, a doctor check and its model folder right in the page. A successful start registers the local model as an AI provider, and an instance you launched yourself in a terminal is picked up and registered too.
- Every runtime's "⋯" menu fills in the everyday actions: view logs, open the data folder, run an environment self-check (binary / PATH / ports / config / logs), plus per-runtime entries — Python's site-packages and Scripts, Node's global packages and npm registry, Git's SSH key and global identity, Go's GOBIN, OCR language-pack usage, aria2's RPC address and download folder, Redis info / key count / flush, OpenList admin password reset, Nginx / Apache config reload, and Strata's plan and doctor.
- Services that fail to start now say why: if the port is still closed a few seconds after launch, the tail of the log is scanned and the offending line is shown (Strata's "no model fits this computer" comes with a workaround). Service ports in the version row are clickable and jump to the port page filtered to that port.
- Error toasts gain "Diagnose": version and recent logs are collected and pre-filled for the AI; Settings → About gains a feedback entry that files the problem on GitHub Issues with an auto-filled diagnostics summary.
- First launch adds a 30-second onboarding guide and role-based navigation presets (developer / office / student / everything — visibility only, sort order untouched); the Today view moves into the Overview card; the Bookmarks and Feeds pages now let window material through like the knowledge base.
- Fixes: the DSH autostart switch and sync-config saves no longer fail with "setting key not allowed", tab restore survives restarts, web search works on mainland networks again (Bing first, then DuckDuckGo), and OCR text on images is marked so the paste queue no longer treats it as the content to paste.

## v0.0.66

2026-12-08

- New RSS / Atom subscriptions: per-source fetch intervals, conditional requests to save bandwidth, keyword-triggered notifications for new entries, everything stored locally. Subscriptions and bookmarks share one Reading page with two tabs.
- New Today view: todos, reminders, scheduled tasks and focus sessions on one timeline, day or week range, click a date on the calendar to see that day. The dashboard gains a Weekly Review card rolling up the last 7 days — todos completed, focus time, AI spend, script and schedule runs, site alerts — as numbers you can have AI turn into a paragraph and save as a note.
- Settings gains a background-module master switch: eight resident loops (feed fetching, bookmark health, site monitoring, runtime version checks, update checks, schedules, todo reminders, script triggers) can be disabled individually, with the consequences spelled out before you confirm, and a "re-open right here" banner on affected pages. It is a different switch from sidebar visibility — hiding an icon doesn't stop the loop.
- New Network activity page (hosted in Settings): "Background modules" lists the domains QuickDock itself connected to (feed fetching, dead-link probes, monitoring, update checks — the last 512 entries in memory only, cleared on restart); "Other programs" is a snapshot of the whole machine's connections, with IP and port only.
- New browser deep links (quickdock://): click a link to open a page, create a todo or note, run a script, or pre-fill an AI question (pre-fill only, never auto-sent). Page ids go through a whitelist, and the actions share one implementation with MCP's action_dispatch.
- Script triggers are authorized per script now: each script gets its own trigger URL, the credential belongs to that one script and can be rotated anytime; "allow external HTTP trigger" and "allow MCP calls" are separate switches. Script variables can reference the vault with {{cred:entry}} — decrypted at run time, output redacted automatically.
- Environment manager: the project check matches versions by range semantics (^20.11 / >=18 / 20.x), so declaring 8.1.0 no longer matches an installed 8.3.4; unsatisfied requirements install a matching version in one click, upstream lists refresh before installing, and a version you typed by hand is never overwritten.
- Bookmark health and site monitoring gain a "content changed" check: bodies are hashed with scripts and styles stripped, so CSRF tokens on announcement pages stop firing alerts every round, and each sweep sends at most one notification. Background outbound requests (monitor probes, feed fetching and more) are visible in the network activity page.
- Settings → Logs can export a diagnostic bundle (version, OS, plugins, hotkeys, module switches and the last 7 days of log tails) for bug reports; SSH wheel scrolling in vim / less now moves by lines; the AI side panel's tabs follow the conversation, so a new chat no longer shows the previous chat's files.

## v0.0.65

2026-12-06

- Built-in OCR: two engines — the one Windows already ships (nothing to download, follows the system language packs) and PaddleOCR ONNX (offline, steadier on mixed Chinese/English and busy layouts, ~180 MB model prepared once). Switch, download and delete them from the environment manager; the knowledge base, clipboard and AI assistant share the same engine, so the OCR plugin is no longer needed. Downloads run in the background and files already on disk are never fetched twice.
- Screenshots are recognised in the background and the text is written back onto the entry, so searching a word that only appears inside the picture finds it. The knowledge base now imports images and scanned PDFs too — scans are recognised page by page from their embedded images, while PDFs with a real text layer pay nothing extra. `file_read` OCRs scanned files the same way and marks the result as OCR.
- The launcher drops the workspace layer: scenarios sit at the top, data from older multi-workspace setups merges on upgrade, imports can merge or rename, and items can be moved or deleted in bulk with the final name reported back.
- The dashboard loads as one aggregated snapshot: nine first-screen blocks fetch concurrently and whatever arrives within 800 ms is rendered, unwrapped once on the frontend. Cards reorder and hide, and the monitor card switches between 1h / 24h / 7d.
- AI questionnaires require every question to have an answer (option, note, or "not this question") before sending, so missed questions are no longer silently dropped. Markdown artifacts render by default with the source one click away. Mid-run messages queue by default and only interrupt on "Send now", then replay in order into the same conversation.
- The shelf gains groups and dedupe, bookmarks export to html / json / md, todos support bulk rescheduling and clearing due dates, schedules can be duplicated with p50 / p95 stats, monitors import and export their list, and the knowledge base can ingest a web page. The Git panel adds three reset modes (hard keeps a snapshot ref first), and netdisk items can be moved between directories.

## v0.0.64

2026-12-03

- Cards, popovers and input areas are now translucent, with per-layer alpha re-balanced at material level: a card was already sitting under the content area's own wash, so barely a tenth of the wallpaper came through and cards read as solid. Sidebar and cards now sit at the same depth, and Mica / Acrylic actually shows the wallpaper moving underneath. The full-width slabs across pages opted out too — page headers, toolbars, view tabs, calendar cells, the note editor column and the page-loading skeleton no longer leave dead plates on a glass UI.
- The last Settings page gained a version history: a timeline of what changed in each release, newest 5 expanded by default and a link to GitHub Releases for the rest, in your interface language.
- When the AI needs a decision it now stops and waits: a question card floats above the composer with one or more questions, paging, whole-row checkboxes, a one-line note per option and room to write your own. Answering resumes the very same turn instead of starting a fresh conversation. Skipping lets it continue on a reasonable path and say which assumption it made.
- Git conflicts get a three-way view: ours, base and theirs side by side, pick a side, write and stage it, then continue or abort the rebase / merge without dropping to a terminal.
- Todos support multi-select with a bulk bar to complete, restate or delete in one go.
- A single netdrive transfer can be cancelled without tearing down the whole connection.
- The monitor page has its own recycle bin, so a deleted site can be restored on the spot instead of digging through settings.
- Script file-watching can be switched off in one click (no cascading runs while editing dependencies), and new Go scripts get a go.mod automatically so the first run no longer fails on a missing module file.
- Scenes import from JSON: an import always creates new scenes and clashes get a suffix, so moving to another machine or repo does not mean rebuilding the tree.
- A single declared plugin capability (files, clipboard, …) can be revoked without uninstalling the whole plugin.

## v0.0.63

2026-12-03

- The AI now reads its memory booklet before starting work: past pitfalls and conclusions for the current task get read first instead of rediscovered the hard way; when MEMORY.md nears its cap, entries clustered on one topic are distilled into the booklet automatically, leaving a one-line pointer behind.
- Fixed end-of-task memory updates silently failing: the summarizer call had its whole output budget burned by reasoning, so nothing got written; reasoning is now disabled for that call and the budget is raised once on failure.
- The live process panel and archived answers now share one skeleton: round headers show how many subtasks were spawned, sub-agent members appear as waves under the round that spawned them, and nothing changes shape after archiving; cards for reading or writing memory files say Read memory / Update memory instead of showing paths and edit counts.
- The AI now knows today's date: instructions like today / tomorrow / this week are no longer guessed from training-data dates.
- No more first-frame theme flicker; fixed dead black panes and squashed lists under material windows; bundled PDF preview assets and upgraded xlsx to fix a CVE.

## v0.0.62

2026-12-02

- An endpoint in settings can now enable several models. The model chip in the composer becomes a two-level picker: switch between the checked models on the spot, and fallback still walks the checked list when the main model is temporarily unavailable.
- The composer gained "Enhance prompt": half a sentence is rewritten into a task with clear goals, steps and output, keeping your intent and details without inventing requirements.
- The progress strip binds each round's thinking to the tools it called, and its title reports rounds, characters and tool count as they happen, plus a live "what is it doing now" line; while waiting on subtasks it shows each member's round and tool. "N edits" on a tool summary opens the diff, and finished answers show wall-clock time.
- The context dialog now breaks usage down by source — system prompt, tools and sub-agents, messages, connectors and skills — and each task can pick its own context size, defaulting to the profile's.
- PDF, Word and Excel files the AI wrote render right in the side panel; encrypted or broken files fall back to the "cannot preview" notice instead of a blank page.
- "Persona / standing rules / reply style" now have separate budgets, so writing a long persona no longer swallows the sections after it. Reply style ships with professional, friendly, blunt, creative, efficient, snarky and Socratic presets, and you can write your own.
- Memory upkeep moved to the background: dated running notes are moved out of MEMORY.md and daily logs older than 30 days are archived into topic files. The AI can also append "what this round did" to the day's work log.
- A task list now follows the reply that created it instead of piling onto the last answer after a restart, and expanding a member in the team card shows that sub-agent's own steps.

## v0.0.61

2026-12-01

- At a fork in the road the assistant now asks first: two to four mutually exclusive options, with your answer typed below. A temporary upstream failure switches to the next model in the same profile, but failures after output has started and auth errors do not switch.
- Fork any assistant reply into a new conversation and continue from there — the original stays untouched. The checkpoint timeline gained "view changes": diff, before and after for each file. File-edit approval now works per hunk: untick the ones to skip, the rest are applied.
- Project hooks grew from after-edit and before-command to six events: session start, before and after each tool, edit and stop. A directory must be explicitly approved before any hook runs. code_symbols finds definitions and references by identifier; built-in skills ship with the binary, survive upgrades and cannot be deleted.
- Browser tools pick between two backends: with the extension connected they drive your real browser with your login state; otherwise they run headless in system Edge or Chrome. The vault page shows which route is live. Six computer-use tools add screenshot, clicking, typing, key combos and scrolling — Windows only, with writes behind a separate approval.
- The delegation drawer now has a board view with in-progress / done / failed-or-cancelled columns and a stop button per subtask. web_search searches the web, web_fetch resumes with offset, and html / svg code blocks can render inline.
- code_symbols now shows what a symbol looks like, not just where it is: Go definitions carry the full signature and doc comment, references are tagged as calls, assignments or type uses, and you can filter to callers, scan several symbols at once, outline a file or get a rename preview — a list only, never an edit.
- The browser collaboration channel now handshakes and reconnects properly: the extension connects as soon as you save the key, and browser_tabs lists tabs you already have open. If the extension drops during a screenshot, the shot falls back to the headless browser and the result says so. Clipboard history refreshes on every opening, with "Collapse" above expanded long text; monitor errors in Chinese are no longer garbled, and a dropped keep-alive connection no longer looks like an outage.

## v0.0.60

2026-11-30

- We went through the whole app from a user's seat and fixed 40 rough edges. Error states are now separate from empty states: when AI, the knowledge base, notifications, sites or snapshots fail to load, you get the reason and a Retry button right there — no full reload. Places that used to go blank, or pretended there was no data, now tell you which one it is.
- Risky actions now confirm first: deleting a site, deregistering a runtime from PATH, deleting a plugin, changing the port QuickDock itself uses, deleting an MCP server. Each tells you exactly what it will touch before you confirm. Recording a hotkey no longer freezes on punctuation like commas and full stops, and closing a window with unsaved settings asks first. A webhook that fails to load can no longer be saved, so one click cannot wipe your bot configuration.
- Recurring todos now advance the original entry instead of spawning a new instance every cycle — weekly plans advance by calendar day, so a daylight-saving switch no longer shifts the schedule. Note import is idempotent and handles paths with spaces. Editing a credential updates only the fields you changed, so notes, tags and favorites stop disappearing. Bookmarks can be exported as Netscape HTML for a browser to re-import. Scene fields are no longer dropped, and todo deletion confirms the exact item and count.
- The clipboard list switched to thumbnails with pagination instead of pulling every entry's base64 at once, so long histories stay scrollable. Failed downloads retry with the task's original auth options — no re-entering — and pasting several links switches to batch mode. Mail verification codes now recognize password-reset requests, and dates follow the original RFC timezone offset instead of being rewritten.
- Settings layout reworked: theme switching is a compact segmented control, display zoom has six labeled steps, and a separate Text size control changes only font sizes — instant, no restart, independent of window zoom. Search scope moved to the bottom of the page. Muted text and category / status colors in the light theme were darkened past the contrast threshold, and the log list loads in parallel and skips rendering off-screen rows, so long logs stay responsive.
