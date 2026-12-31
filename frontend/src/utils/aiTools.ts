// AI 工具调用的解析与展示辅助。
//
// 这一层只有纯函数（唯一的额外依赖是 i18n 的 t，按参数传入）：
// 从 AIMessage 的 tool_calls JSON 解析、给卡片挑图标/动词/目标摘要、
// 聚合出「这条回答写了哪些文件」。抽出来是因为 AIPage 里这部分与
// 页面状态无关，留在 5000 行文件里既难找也难测。
import type { Component } from 'vue'
import {
  Bell, Bot, Braces, Bug, Camera, Clock, FilePlus, FileSearch, FileText, FolderTree, GitBranch, Globe, HelpCircle,
  LayoutList, Link as LinkIcon, ListChecks, MousePointerClick, Network, PackagePlus, PenLine, Play, Plus, Search, Sparkles, Square,
  StickyNote, Terminal, Wrench,
  Server,
} from '@lucide/vue'
import type { AIArtifact, AIMessage, AIRuleFile, AISource, AIToolCall } from '../types/ai'
import { i18n } from '../i18n'

const tt = (key: string, named?: Record<string, unknown>): string =>
  (i18n.global.t as (k: string, p?: Record<string, unknown>) => string)(key, named)
import { compactPastedBlocks } from './aiPaste'

// toolList 把消息里的 tool_calls 解析成数组。
//
// 用 try/catch 兜住：这是历史数据，可能来自旧版本、也可能被手工改过库；
// 解析失败就不显示卡片，而不是让整条消息渲染崩掉（一个坏 JSON 不该白屏）。
//
// 结果按「消息对象 + 原始 JSON 字符串」缓存：模板里同一条消息会被读好几次
// （摘要 / 轮次 / 卡片 / key），AIPage 的 convArtifacts 每次重算又要遍历全部历史
// 消息，流式期间每个工具事件都会触发一遍。没有缓存就是每条消息每帧一次
// JSON.parse，长会话里这笔开销随消息数线性放大。WeakMap 保证消息被换掉后缓存
// 自动回收；同时校验 raw，避免消息对象被原地改写（tool_calls 变了）还命中旧值。
const toolListCache = new WeakMap<object, { raw: string; list: AIToolCall[] }>()
const NO_TOOLS: AIToolCall[] = []

export function toolList(m: AIMessage): AIToolCall[] {
  const raw = m.tool_calls || ''
  if (!raw) return NO_TOOLS
  const hit = toolListCache.get(m)
  if (hit && hit.raw === raw) return hit.list
  let list: AIToolCall[] = NO_TOOLS
  try {
    const arr = JSON.parse(raw)
    if (Array.isArray(arr)) list = arr as AIToolCall[]
  } catch {
    list = NO_TOOLS
  }
  // 坏 JSON 也缓存结果（仍是 []），但 raw 一变就会失效重新解析，
  // 不会把后来修好的数据永久钉死。调用方一律只读，不修改返回的数组。
  toolListCache.set(m, { raw, list })
  return list
}

// runIDOf 取这条回复所属的编排 run（同一条回复里派了多个子任务时它们同属一个 run，
// 所以取第一条带 run_id 的调用即可）。
// 为空的回复（绝大多数）不渲染 run 树面板——不能对每句普通回答都挂一个空面板。
export function runIDOf(m: AIMessage): string {
  if (m.role !== 'assistant') return ''
  for (const tc of toolList(m)) {
    if (tc.run_id) return tc.run_id
  }
  return ''
}

// rulesOf 取这条回复生效过的规则文件。只有本次会话里收到的回复有（见 runRules），
// 刷新后重新从库里读的消息没有这个字段——规则是执行时事实，不落库。
export function rulesOf(m: object): AIRuleFile[] {
  const v = (m as { rules?: unknown })?.rules
  return Array.isArray(v) ? (v as AIRuleFile[]) : []
}

// rulesTitle 悬停时列出文件名与字节数：截断过的一定要标出来，
// 否则「我写了 30KB 的规则，AI 只记住一半」这件事永远查不出来。
export function rulesTitle(files: AIRuleFile[]): string {
  return files.map((f) => `${f.name} · ${f.bytes} B${f.truncated ? ` · ${tt('aiRuleTruncated')}` : ''}`).join('\n')
}

// serializeTools 把流式期收集的记录转成落库/展示同构的 JSON。
// 丢掉 running：库里存的是「发生过什么」，不是「界面此刻什么样」。
export function serializeTools(list: AIToolCall[]): string {
  return JSON.stringify(list.map((t) => ({
    id: t.id, name: t.name, args: t.args || '',
    result: t.result || '', error: t.error || '',
    ms: t.ms || 0, round: t.round || 0,
    // 用途短句随卡片一起落库/展示，否则流结束从 tool_calls 重建时标题退回命令原文。
    ...(t.form ? { form: t.form } : {}),
    ...(t.dedup ? { dedup: true } : {}),
    // 拒绝是结果不是瞬时态：刷新后卡片还要显示「已拒绝」，所以必须落库。
    // approval 状态本身不落——pending 在这条消息进库时早已有结论。
    ...(t.denied ? { denied: true } : {}),
    ...(t.added ? { added: t.added } : {}),
    ...(t.removed ? { removed: t.removed } : {}),
    // diff 要落库：刷新后卡片还能展开看到「这一步改了什么」，
    // 而这正是用户回看历史时最需要的信息。
    ...(t.diff ? { diff: t.diff } : {}),
    // 产物路径落库：刷新后产物条还在（预览读的是磁盘现状，不需要存更多东西）。
    ...(t.path ? { path: t.path } : {}),
    // 人看的输出也要落库：刷新后卡片上仍是那几行命令输出，而不是退回原始 JSON。
    ...(t.output ? { output: t.output } : {}),
    // run/node 必须一起落库：刷新后 run 树面板靠它才知道该拉哪棵树。
    ...(t.run_id ? { run_id: t.run_id, node_id: t.node_id || '' } : {}),
    // 澄清卡的「跳过 / 超时」是用户的结论，不是瞬时态：待答卡会悬在输入框上方，
    // 不落库的话刷新一次被跳过的问题又冒回来，用户以为点了没用。
    ...(t.clarifySkipped ? { clarifySkipped: true } : {}),
    ...(t.clarifyTimedOut ? { clarifyTimedOut: true } : {}),
    // 已回答：挂起式链路里答案写在工具结果里，但卡片要靠这个标记才画成终态
    // ——刷新后「后面有没有 user 消息」已经不再是判据。
    ...(t.clarifyAnswered ? { clarifyAnswered: true } : {}),
  })))
}

// countToolRounds 数轮次而不是数条数：一轮可以并发调多个工具。
// 结果写进消息的 tool_rounds 供用量统计 / 排障使用；界面已不再展示轮数。
export function countToolRounds(list: AIToolCall[]): number {
  return new Set(list.filter((t) => t.round).map((t) => t.round)).size
}

// isMemoryPath 记忆系统文件：MEMORY.md（常青记忆）、memory/ 下的按日日志
// 与 _distill/ 专题分册。模型用 file_write 维护记忆时也会留下写类调用，
// 但这些是记忆系统的基建，不是这单任务的交付物——列进产物会让人以为
// 「MEMORY.md 已写入」是要交的文件。只认记忆文件的特征形态（固定的
// MEMORY.md 名、memory/ 下的日期文件与 _distill 分册），用户项目里
// 自己的 src/memory/xxx.md 之类不受影响。
function isMemoryPath(p: string): boolean {
  const norm = p.replace(/\\/g, '/').toLowerCase()
  if ((norm.split('/').pop() || '') === 'memory.md') return true
  return /(^|\/)memory\/(\d{4}-\d{2}-\d{2}\.md|_distill\/)/.test(norm)
}

// artifactsFromCalls 聚合一条回复里写过 / 改过的文件。
//
// 数据来源刻意选 tool_calls 记录而不是单独的事件/表：写类调用本来就一条条
// 落库了，再开一张「产物表」只会引入第二份需要保持同步的状态。同一文件被
// 改多次只留一条（预览读的是磁盘现状，列五条重复项没有意义）；
// 失败 / 被拒 / 去重跳过的调用没有产生文件，不算产物。
export function artifactsFromCalls(list: AIToolCall[]): AIArtifact[] {
  const map = new Map<string, AIArtifact>()
  for (const tc of list) {
    if (tc.dedup || tc.denied || tc.error) continue
    if ((tc.name === 'file_write' || tc.name === 'file_edit' || tc.name === 'doc_write' || tc.name === 'zip_pack') && tc.path && !isMemoryPath(tc.path)) {
      map.set(tc.path, {
        path: tc.path,
        name: tc.path.replace(/\\/g, '/').split('/').pop() || tc.path,
        op: tc.name === 'file_edit' ? 'edit' : 'write',
        // 带上「哪一次调用写的、写完没有」：侧栏据此判断已打开的文件该不该重读。
        callId: tc.id,
        done: !tc.running,
      })
    }
  }
  return [...map.values()]
}

// artifactsOf 历史消息的产物。v-memo 的依赖里已有 m.tool_calls，
// 派生量不需要再进依赖数组。
export function artifactsOf(m: AIMessage): AIArtifact[] {
  if (m.role !== 'assistant') return []
  return artifactsFromCalls(toolList(m))
}

// —— 来源徽标：从 web 类工具的结果里提取 URL ——
//
// 数据就在 tool_calls 里（同 artifacts），不另开表、不发事件。两个坑：
//  1. 后端把工具结果截到 2000 字，截断后通常不是合法 JSON，不能 JSON.parse；
//     用宽松正则扫（同 jobIdOf 的写法）。
//  2. 只从「网络类」调用取，别把 file_read 的 path 当 URL；外部 MCP 搜索工具
//     以 mcp_ 开头，结果被包成 {"text":"...\"url\":..."}，正则同样能扫到。

const WEB_TOOLS = new Set(['web_fetch', 'web_links', 'web_head'])
function isWebTool(name: string): boolean {
  return WEB_TOOLS.has(name) || name.startsWith('mcp_')
}

// JSON 字符串值里的转义还原（URL 里的 \/ 和 \u0026 等）。
function unescapeJSON(s: string): string {
  return s.replace(/\\\//g, '/').replace(/\\"/g, '"').replace(/\\n/g, ' ')
}

// 扫一个字符串里所有 "url"/"finalUrl"/"link"/"href" 键的 http(s) 值。
function scanURLs(s: string): string[] {
  const out: string[] = []
  const re = /"(?:finalUrl|url|link|href)"\s*:\s*"(https?:\/\/[^"\\]+)"/g
  let m: RegExpExecArray | null
  while ((m = re.exec(s)) !== null) out.push(unescapeJSON(m[1]))
  return out
}

// 去重键：同站点只留第一条。
// 列表里没有标题时每一条都显示成同一个域名（一排 github.com 完全看不出
// 区别），所以按去掉 www 的域名去重，而不是按完整 URL。
function sourceKey(url: string): string {
  try {
    return new URL(url).hostname.replace(/^www\./, '').toLowerCase()
  } catch {
    return url
  }
}

export function sourcesFromCalls(list: AIToolCall[]): AISource[] {
  const map = new Map<string, AISource>()
  // 同站点已收录过：只补标题，不换 URL（保留最开始指向的那一页）
  const add = (url: string, title?: string) => {
    const key = sourceKey(url)
    const hit = map.get(key)
    if (!hit) {
      map.set(key, { url, title })
      return
    }
    if (!hit.title && title) hit.title = title
  }
  for (const tc of list) {
    if (tc.dedup || tc.denied || tc.error || !isWebTool(tc.name) || !tc.result) continue
    const r = tc.result
    // web_links 的 links 数组里每条是 {"text":链接文字,"url":...}（字母序 text 在前）。
    // 先把这种「标题 + URL」配对抓出来，标题就是链接文字。
    const pairRe = /"text"\s*:\s*"([^"\\]{0,120})"\s*,\s*"url"\s*:\s*"(https?:\/\/[^"\\]+)"/g
    let pm: RegExpExecArray | null
    let paired = false
    while ((pm = pairRe.exec(r)) !== null) {
      paired = true
      add(unescapeJSON(pm[2]), unescapeJSON(pm[1]) || undefined)
    }
    if (paired) continue

    // 单 URL（web_fetch / web_head / 外部 MCP 搜索）：finalUrl 与 url 可能重复，
    // 靠 map 去重。标题只取 title 字段——text 是正文，抓它会把文章开头当标题。
    const urls = scanURLs(r)
    if (!urls.length) continue
    const titleM = /"title"\s*:\s*"([^"\\]{1,120})"/.exec(r)
    const title = titleM ? unescapeJSON(titleM[1]) : undefined
    for (const url of urls) add(url, title)
  }
  return [...map.values()]
}

// sourcesOf 历史消息的来源。v-memo 依赖里已有 m.tool_calls，派生量不用再进依赖数组。
export function sourcesOf(m: AIMessage): AISource[] {
  if (m.role !== 'assistant') return []
  return sourcesFromCalls(toolList(m))
}

// hostOf 来源没有标题时的兜底显示：取域名，比甩一长串 URL 好认。
export function hostOf(url: string): string {
  try {
    return new URL(url).hostname.replace(/^www\./, '')
  } catch {
    return url.slice(0, 40)
  }
}

const TOOL_ICON: Record<string, Component> = {
  file_edit: PenLine, file_write: FilePlus, doc_write: FilePlus, zip_pack: PackagePlus, file_read: FileText, file_search: FileSearch, file_find: FileSearch, file_grep: FileSearch, code_symbols: Braces,
  dir_list: FolderTree, git_status: GitBranch, git_diff: GitBranch,
  web_fetch: Globe, web_links: LinkIcon, web_head: Globe, web_search: Search,
  run_command: Terminal, check_workdir: FolderTree,
  // 派活：树状分叉的图示比扳手更能说明「这里分出去了几路子任务」。
  spawn_agent: Network,
  plugin_execute: Play, plugin_open: LayoutList, plugin_list: LayoutList,
  env_list: ListChecks, env_start: Play, env_stop: Square, env_status: Bug,
  // env_control（内置 AI 的服务启停）：扳手系里用「播放/方块」都不准——它是
  // start/stop/restart 三合一，用拨杆开关的语义（Gauge 在环境页指仪表盘）。
  env_control: Server,
  // 配置读写：读是「打开配置文件」，写回是「改文件」，与 file_read/file_edit 同族。
  env_config_read: FileText, env_config_write: PenLine,
  port_list: LayoutList, log_list: FileText, log_read: FileText,
  monitor_list: Clock, monitor_check_now: Clock, monitor_logs: Clock,
  schedule_list: Clock, schedule_runs: Clock, schedule_run_now: Play,
  schedule_create: FilePlus, schedule_update: PenLine,
  // 脚本任务：建/写用「新建文件」「改文件」的图标，读用文件/目录，装依赖用包，
  // 一眼能看出这一步是在动代码还是在装东西。
  script_list: ListChecks, script_files: FolderTree, script_read_file: FileText,
  script_create: FilePlus, script_write_file: PenLine, script_install_deps: PackagePlus,
  script_run: Play, script_log: FileText,
  todo_list: ListChecks, todo_add: Plus, todo_done: ListChecks,
  note_search: FileText, note_create: FileText,
  clipboard_list: LayoutList, clipboard_search: Search,
  robot_notify: Bell, app_info: Bot, diag_run: Bug,
  // 屏幕操作：截图用相机、窗口列表用布局、点击/输入/按键/滚动用鼠标，
  // 一眼能看出这一步在动用户的屏幕。
  screen_capture: Camera, window_list: LayoutList,
  computer_click: MousePointerClick, computer_type: PenLine, computer_key: Terminal, computer_scroll: MousePointerClick,
  // 浏览器自动化：打开/读内容用地球，截图用相机，执行 JS 用终端，关闭用方块，
  // 列出标签页用布局（和窗口列表同一眼的语义）。DOM 操作用鼠标指针。
  browser_open: Globe, browser_content: FileText, browser_screenshot: Camera,
  browser_eval: Terminal, browser_dom: MousePointerClick, browser_close: Square, browser_tabs: LayoutList,
  // 澄清卡：有自己的专属卡片，图标/动词只在摘要等场景兜底用。
  clarify: HelpCircle,
  // 工作日志：便签本比扳手/文件更能说明「这是记事，不是改代码」。
  memory_log: StickyNote,
}

// toolIcon 按工具名挑图标；未登记的新工具按名字前缀兜底，
// 至少能看出它是读文件、动 git 还是跑命令。
export function toolIcon(name: string): Component {
  if (TOOL_ICON[name]) return TOOL_ICON[name]
  if (name.startsWith('file_')) return FileText
  if (name.startsWith('git_')) return GitBranch
  if (name.startsWith('web_')) return Globe
  if (name.startsWith('env_')) return ListChecks
  if (name.startsWith('monitor_') || name.startsWith('schedule_')) return Clock
  if (name.startsWith('plugin_')) return Play
  if (name.startsWith('todo_')) return ListChecks
  if (name.startsWith('note_')) return FileText
  if (name.startsWith('clipboard_')) return LayoutList
  if (name.startsWith('log_')) return FileText
  return Wrench
}

const TOOL_VERB: Record<string, string> = {
  file_edit: 'aiToolVerbEdit', file_write: 'aiToolVerbWrite', doc_write: 'aiToolVerbWrite', zip_pack: 'aiToolVerbWrite', file_read: 'aiToolVerbRead', file_search: 'aiToolVerbSearch',
  file_grep: 'aiToolVerbSearch', file_find: 'aiToolVerbSearch', dir_list: 'aiToolVerbList', code_symbols: 'aiToolVerbSymbols',
  git_status: 'aiToolVerbGitStatus', git_diff: 'aiToolVerbGitDiff',
  web_fetch: 'aiToolVerbFetch', web_links: 'aiToolVerbLinks', web_head: 'aiToolVerbHead', web_search: 'aiToolVerbSearch',
  run_command: 'aiToolVerbRun', check_workdir: 'aiToolVerbProbe',
  spawn_agent: 'aiToolVerbSpawn',
  plugin_execute: 'aiToolVerbPlugin', plugin_open: 'aiToolVerbOpen', plugin_list: 'aiToolVerbList',
  env_list: 'aiToolVerbQuery', env_start: 'aiToolVerbStart', env_stop: 'aiToolVerbStop',
  env_status: 'aiToolVerbQuery', port_list: 'aiToolVerbQuery',
  // env_control 是 start/stop/restart 三合一，动词用「运行」而不是某个具体动作。
  env_control: 'aiToolVerbRun',
  env_config_read: 'aiToolVerbRead', env_config_write: 'aiToolVerbWrite',
  log_list: 'aiToolVerbQuery', log_read: 'aiToolVerbRead',
  monitor_list: 'aiToolVerbQuery', monitor_check_now: 'aiToolVerbCheck', monitor_logs: 'aiToolVerbQuery',
  schedule_list: 'aiToolVerbQuery', schedule_runs: 'aiToolVerbQuery', schedule_run_now: 'aiToolVerbRun',
  schedule_create: 'aiToolVerbAdd', schedule_update: 'aiToolVerbUpdate',
  script_list: 'aiToolVerbQuery', script_files: 'aiToolVerbList', script_read_file: 'aiToolVerbRead',
  script_runs: 'aiToolVerbQuery', script_log: 'aiToolVerbRead', script_run: 'aiToolVerbRun',
  script_create: 'aiToolVerbScriptCreate', script_write_file: 'aiToolVerbScriptWrite',
  script_install_deps: 'aiToolVerbScriptDeps',
  todo_list: 'aiToolVerbQuery', todo_add: 'aiToolVerbAdd', todo_done: 'aiToolVerbUpdate',
  note_search: 'aiToolVerbSearch', note_create: 'aiToolVerbAdd',
  clipboard_list: 'aiToolVerbQuery', clipboard_search: 'aiToolVerbSearch',
  robot_notify: 'aiToolVerbNotify', app_info: 'aiToolVerbQuery', diag_run: 'aiToolVerbCheck',
  // 屏幕操作
  screen_capture: 'aiToolVerbCapture', window_list: 'aiToolVerbList',
  computer_click: 'aiToolVerbClick', computer_type: 'aiToolVerbInputText', computer_key: 'aiToolVerbKeyPress', computer_scroll: 'aiToolVerbScroll',
  // 浏览器自动化
  browser_open: 'aiToolVerbFetch', browser_content: 'aiToolVerbRead', browser_screenshot: 'aiToolVerbCapture',
  browser_eval: 'aiToolVerbRun', browser_dom: 'aiToolVerbRun', browser_close: 'aiToolVerbStop', browser_tabs: 'aiToolVerbList',
  // 编排清单是运行轨迹里最常见的一步：没映射的话二十多个步骤全写「调用」，
  // 等于什么都没说。plan（事件）与 plan_update（工具）在下面各自有中文名。
  plan_update: 'aiToolVerbPlan',
  clarify: 'aiToolVerbClarify',
  memory_log: 'aiToolVerbLog',
}

// toolVerb 按工具名前缀兜底：新工具没登记时至少能看出它是读、改、跑还是查。
// t 由调用方传入：本文件不引 useI18n，保持可在测试里裸调。
export function toolVerb(name: string, t: (key: string) => string): string {
  const k = TOOL_VERB[name]
  return k ? t(k) : t('aiToolVerbCall')
}

// —— 技能：把「读 SKILL.md」显示成「使用技能 <名字>」 ——
//
// 模型打开技能的那一步，工具上确实是 file_read，但对用户来说它的含义是
// 「这次回答动用了哪个技能」。按原样渲染就是一行
// 「读取 \...\.quickdock\ai\skills\visualization\SKILL.md」——路径占满摘要行、
// 还让人以为它在翻本地文件。识别出来以后动词、图标、目标三处一起换掉。
//
// 只认 skills/<名字>/SKILL.md 这个形状：技能安装位置由宿主固定（见
// services/ai/skills.go 的 skillsRoot），别的 SKILL.md 不是本机技能。
// 分隔符先统一成 `/` 再匹配：库里存的可能是 JSON 转义后的双反斜杠、正斜杠，
// 或者模型手写的单反斜杠（那会让 JSON.parse 整段失败），三种都得认。
// 结尾不能锚 `$`：JSON.parse 失败时是在参数原文上匹配的，后面还跟着 `"}`。
const SKILL_FILE_RE = /(?:^|\/)skills\/([^/"\s]+)\/SKILL\.md\b/i

/** skillOfCall 这次调用是不是「打开某个技能」；是则返回技能名，否则空串。 */
export function skillOfCall(tc: AIToolCall): string {
  if (tc.name !== 'file_read') return ''
  const raw = (tc.args || '').trim()
  if (!raw) return ''
  // 优先按 JSON 取 path；模型把 Windows 路径写成单反斜杠时（`\p` 是非法转义）
  // JSON.parse 会整段失败，这时直接在原文上匹配——两种写法统一分隔符后都能认。
  let path = ''
  try {
    const obj = JSON.parse(raw) as Record<string, unknown>
    if (typeof obj.path === 'string') path = obj.path
  } catch {
    path = ''
  }
  const m = SKILL_FILE_RE.exec((path || raw).replace(/[\\/]+/g, '/'))
  return m ? m[1] : ''
}

/** callIcon 工具卡图标：技能用 Sparkles（与输入框里的技能胶囊同一个符号）。 */
export function callIcon(tc: AIToolCall): Component {
  return skillOfCall(tc) ? Sparkles : toolIcon(tc.name)
}

// memoryCallKind 记忆维护调用：模型用通用文件工具读写记忆系统文件
// （MEMORY.md / 每日日志 / _distill 分册）的那一步。对用户来说它的含义是
// 「AI 在维护自己的记忆」，不是「在读/改某个文件」——路径没有定位价值
// （不在项目里、也不是要交的产物，.quickdock/MEMORY.md 铺在摘要行上
// 只是占地方），+N/-N 修改计数更是文件编辑的语境，不该跟着出现。
// 识别出来后动词换成「读取记忆 / 更新记忆」，目标路径与修改计数由卡片藏掉。
// file_read 的 path 不进 tc.path（只有写类才有），从 args 里取——
// 与 skillOfCall 同一姿势（含模型把 Windows 路径写成单反斜杠导致
// JSON.parse 失败时取不到、退回 tc.path 的兜底）。
export function memoryCallKind(tc: AIToolCall): 'read' | 'write' | '' {
  const write = tc.name === 'file_write' || tc.name === 'file_edit' || tc.name === 'doc_write'
  if (tc.name !== 'file_read' && !write) return ''
  let p = tc.path || ''
  if (!p) {
    const raw = (tc.args || '').trim()
    if (raw) {
      try {
        const obj = JSON.parse(raw) as Record<string, unknown>
        if (typeof obj.path === 'string') p = obj.path
      } catch {
        p = ''
      }
    }
  }
  if (!p || !isMemoryPath(p)) return ''
  return write ? 'write' : 'read'
}

/** callVerb 工具卡动词：技能说「使用技能」，记忆维护说「读取/更新记忆」，其余走工具名映射。 */
export function callVerb(tc: AIToolCall, t: (key: string) => string): string {
  if (skillOfCall(tc)) return t('aiToolVerbSkill')
  const mem = memoryCallKind(tc)
  if (mem) return t(mem === 'read' ? 'aiToolVerbMemoryRead' : 'aiToolVerbMemoryUpdate')
  return toolVerb(tc.name, t)
}

/** callTarget 工具卡目标：技能的「目标」就是技能名，记忆维护不显示路径。 */
export function callTarget(tc: AIToolCall): string {
  const sk = skillOfCall(tc)
  if (sk) return sk
  if (memoryCallKind(tc)) return ''
  return toolTarget(tc)
}

// 子 agent 角色的职能说明：成员行只显示角色名（Explore/Code），用户看不出
// 这个角色到底能干什么。角色表与后端 agentRoleSpecs 一一对应，另有 lead
// 是编排树里的主 agent；未知角色返回空串（卡片上就不显示这一行，不硬塞「未知」）。
const AGENT_ROLE_VERB: Record<string, string> = {
  lead: 'aiAgentRoleLead',
  explore: 'aiAgentRoleExplore',
  review: 'aiAgentRoleReview',
  auditor: 'aiAgentRoleAuditor',
  desk: 'aiAgentRoleDesk',
  remote: 'aiAgentRoleRemote',
  tester: 'aiAgentRoleTester',
  ops: 'aiAgentRoleOps',
  writer: 'aiAgentRoleWriter',
  code: 'aiAgentRoleCode',
}

export function agentRoleLabel(role: string, t: (key: string) => string): string {
  const k = AGENT_ROLE_VERB[(role || '').trim().toLowerCase()]
  return k ? t(k) : ''
}

// 目标：从参数里挑一个「这条卡片在说谁」的值。
//
// 只挑 path / url / command / pattern / query / name / id 这几个键 ——
// 全参数铺开的话，一条 file_edit 的摘要会有三行，而用户真正想确认的只是
// 「它动的是不是我那个文件」。
const TOOL_TARGET_KEYS = ['path', 'url', 'command', 'pattern', 'query', 'keyword', 'name', 'id', 'plugin', 'runtime', 'dir']

// 路径只留末尾两段：绝对路径在卡片上是噪音，用户要确认的是「哪个文件」，
// 而 `E:\pp\quickdock\services\ai\tools\code.go` 里有用的只有后两截。
export function shortPath(p: string): string {
  const sep = p.includes('\\') ? '\\' : '/'
  const parts = p.split(/[\\/]/).filter(Boolean)
  if (parts.length <= 2) return p
  return '…' + sep + parts.slice(-2).join(sep)
}

export interface SpawnArgs {
  role: string
  task: string
}

// spawn_agent 的参数解析：按字段名把值抠出来，而不是先 JSON.parse。
//
// 模型写 task 时经常直接把 Windows 路径塞进字符串（`"task":"… D:\project\app"`），
// 而 `\p` 在 JSON 里是非法转义——严格解析整段失败，卡片就只能显示参数原文。
// 这个函数对坏转义是宽容的：抠不到就返回 null，调用方退回原来的兜底路径。
export function spawnArgs(raw?: string): SpawnArgs | null {
  const s = (raw || '').trim()
  if (!s) return null
  const role = looseJSONString(s, 'role')
  const task = looseJSONString(s, 'task')
  if (!role && !task) return null
  return { role: role || 'agent', task }
}

/** 摘要行用的任务短句：取第一个非空行、压掉多余空白，超过 48 字截断。 */
export function spawnTaskBrief(task: string): string {
  // 用户粘的长文在 task 里是 <pasted_text> 块；先压掉再取首行，
  // 否则派活摘要变成「lead = // Package kb ...」一整行代码片段。
  const line = compactPastedBlocks(task || '').split(/\r?\n/).map((l) => l.trim()).find(Boolean) || ''
  const flat = line.replace(/\s+/g, ' ')
  return flat.length > 48 ? flat.slice(0, 48) + '…' : flat
}

/** 从（可能带非法转义的）JSON 文本里抠一个字符串字段值。 */
function looseJSONString(raw: string, key: string): string {
  const re = new RegExp(`"${key}"\\s*:\\s*"((?:[^"\\\\]|\\\\.)*)"`)
  const m = re.exec(raw)
  if (!m) return ''
  try {
    return JSON.parse(`"${m[1]}"`)
  } catch {
    // \p、\u 之类非法转义连 JSON.parse 都救不回来，就按原样交出去：
    // 反斜杠在 Windows 路径里本来就是用户想看到的字符。
    return m[1].replace(/\\"/g, '"')
  }
}

// 子 agent 的结论：spawn_agent 的结果是 {run_id,node_id,role,tokens,result}，
// 卡片上只想要 result 那段人看的文本。解析不出来（结果被截断成半截 JSON）时
// 返回空串，让调用方退回原文，而不是显示一段假的空白。
export function spawnResultText(tc: AIToolCall): string {
  const raw = (tc.result || '').trim()
  if (!raw) return ''
  const text = looseJSONString(raw, 'result')
  // 结论可能被截断到 2000 字且末尾没有闭合引号——那种情况下正则匹配不到，
  // 但用户更需要看到「它到底说了什么」，所以退回原文而不是空串。
  return text || raw
}

/**
 * spawnPartial 这份结论是不是「残本」（子任务超时 / 被停 / 报错，只跑了一半）。
 *
 * 扫文本而不是 JSON.parse：结果会被截断成半截 JSON，严格解析必失败，而
 * partial 字段被刻意排在 result 之前（见后端 spawnAgentResult 的字段顺序），
 * 所以扫字符串一定能命中。命中就要在卡片上明写「未完成」——否则用户会把
 * 半截结论当成完整答案。
 */
export function spawnPartial(tc: AIToolCall): boolean {
  return /"partial"\s*:\s*true/.test(tc.result || '')
}

export function toolTarget(tc: AIToolCall): string {
  const raw = (tc.args || '').trim()
  if (!raw) return ''
  // 派活单独走一条：它的参数是 {role, task}，没有 path/command 这类目标，
  // 而且 task 里常夹着 Windows 路径（`D:\project\app`）——`\p` 是非法 JSON
  // 转义，严格 JSON.parse 会整段失败，最后把整坨参数原文铺在摘要行上，
  // 变成「派活 {"role":"explore","task":"项目：D:\project\…」这种读不出重点的行。
  if (tc.name === 'spawn_agent') {
    const s = spawnArgs(tc.args)
    if (s) {
      const brief = spawnTaskBrief(s.task)
      return brief ? `${s.role} · ${brief}` : s.role
    }
    const brief = compactPastedBlocks(raw)
    return brief.length > 80 ? brief.slice(0, 80) + '…' : brief
  }
  let obj: Record<string, unknown> | null = null
  try { obj = JSON.parse(raw) } catch { obj = null }
  if (!obj) {
    // 参数解析失败时至少给原文的前一段：模型写坏了 JSON 也要能看出它想动谁。
    const brief = compactPastedBlocks(raw)
    return brief.length > 80 ? brief.slice(0, 80) + '…' : brief
  }
  // file_find：用户关心的是「找什么」（name），path 只是搜索范围。
  // 不特判的话会按 TOOL_TARGET_KEYS 的顺序命中 path，卡片上只剩一个目录名。
  if (tc.name === 'file_find' && typeof obj.name === 'string' && obj.name.trim()) {
    const want = obj.name.trim()
    const where = typeof obj.path === 'string' && obj.path.trim() ? shortPath(obj.path.trim()) : ''
    return where ? `${want} · ${where}` : want
  }
  for (const k of TOOL_TARGET_KEYS) {
    const v = obj[k]
    if (typeof v === 'string' && v.trim()) return shortPath(v.trim())
    if (typeof v === 'number') return String(v)
  }
  // 没命中已知键就退回第一个字符串值，比整段 JSON 可读得多。
  for (const [, v] of Object.entries(obj)) {
    if (typeof v === 'string' && v.trim()) return shortPath(v.trim())
  }
  return ''
}

// toolOutput 卡片正文：优先显示「人看的输出」，没有再退回结果原文。
//
// run_command 的结果是给模型的 JSON（stdout/stderr/exitCode 装在一个对象里），
// 直接铺在卡片上是一团转义字符，截断后还是半截 JSON。后端另外给一份 output
// 纯文本，这里只在它缺失时（老数据、其它工具）才退回 result。
export function toolOutput(tc: AIToolCall): string {
  if (tc.output) return tc.output
  // 流式期：命令还在跑，output 还没到，先铺「已确认的行 + 当前正在刷新的那一行」。
  // liveTail 单独拼而不是并进 live：进度条用 \r 重写它，拼接会越滚越长。
  // 第一个事件常常只有 tail（pip 一上来就画进度条，还没换过行），
  // 所以判断条件必须带上 liveTail——只看 live 的话卡片会空着不动。
  if (tc.live || tc.liveTail) return (tc.live || '') + (tc.liveTail || '')
  return tc.result || ''
}

// toolResultLang 工具结果该按什么语言高亮（喂给 highlight.js）：
// 只认「结果本身有固定语法」的三类，其余返回空 → 不高亮，按纯文本显示。
// 判错比不判更糟：给一段普通输出套上 bash 高亮，颜色会盖过语义。
export function toolResultLang(tc: AIToolCall): string {
  if (tc.name === 'run_command') return 'bash'
  if (tc.name.startsWith('git_')) return 'diff'
  if (tc.name === 'file_edit') return 'diff'
  return ''
}

// 截图工具的回显引用。后端 screen_capture / browser_screenshot 把图落到
// <data>/ai/images/ 并把相对路径放进结果的 _image_ref（见 services/ai/ai_imageref.go）。
// 卡片只把这段引用交给 AILoadImage 读盘，绝不把 result 原文拼进 <img src>。
const SHOT_TOOLS = new Set(['screen_capture', 'browser_screenshot'])

export function shotRefOf(tc: AIToolCall): string {
  if (tc.error || tc.dedup || tc.denied || !SHOT_TOOLS.has(tc.name)) return ''
  // 结果可能被截断成半截 JSON，JSON.parse 必失败——用宽松正则，和后端同款。
  const m = /"_image_ref"\s*:\s*"([^"]+)"/.exec(tc.result || '')
  const ref = m ? m[1] : ''
  if (!ref) return ''
  // 只接受 ai/images 下的相对路径；拒绝绝对路径、盘符、abs: 前缀与 .. 逃逸。
  if (/^[a-zA-Z]:/.test(ref) || ref.startsWith('/') || ref.startsWith('abs:') || /(^|[\\/])\.\.([\\/]|$)/.test(ref)) return ''
  return ref.replace(/\\/g, '/')
}

// 后台任务 id：run_command 以 background 方式跑时，结果串里会带 jobId。
// 卡片上要靠它显式提醒「关掉应用后这个进程就没了」——用户看的是卡片，
// 工具描述里写过的同一句话他不会记得。
export function jobIdOf(tc: AIToolCall): string {
  if (tc.name !== 'run_command' || !tc.result) return ''
  const m = /"jobId"\s*:\s*"([^"]+)"/.exec(tc.result)
  return m ? m[1] : ''
}

// diffHunks 数 unified diff 的 hunk（@@ 行）：一次 file_edit 可以带多处不相邻的
// 修改，+/− 行数回答的是「改了多少行」，回答不了「动了几刀」。摘要行上的
// 「N 处修改」用它。
export function diffHunks(diff: string | undefined): number {
  if (!diff) return 0
  let n = 0
  for (const line of diff.split('\n')) {
    if (line.startsWith('@@')) n++
  }
  return n
}
