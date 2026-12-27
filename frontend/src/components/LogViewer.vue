<script setup lang="ts">
import { eventData } from '../utils/eventData'
import { ref, computed, watch, onMounted, onUnmounted, nextTick } from 'vue'
import { useI18n } from 'vue-i18n'
import { ScrollText, FolderOpen, RefreshCw, Copy, Check, AlertTriangle, Trash2, HardDrive, Radio, Plus, X, Pause, Play, Sparkles, PackagePlus, Cpu, Activity } from '@lucide/vue'
import QdSearchBox from './QdSearchBox.vue'
import MemoryDiagPanel from './MemoryDiagPanel.vue'
import { ListLogFiles, ReadLogFile, ListCrashFiles, ClearCrashFiles, GetLogStorage, ClearLogs, ExportBundle, RevealBundleDir, StartCPUProfile, StopCPUProfile, GetCPUProfileStatus, TakeHeapProfile, StartTrace, StopTrace, GetTraceStatus } from '../../bindings/quickdock/services/diag/diagservice'
import { OpenLogsDir, GetLogsInfo } from '../../bindings/quickdock/services/system/systemservice'
import { SelectLocalFile } from '../../bindings/quickdock/services/appservice'
import { LogTailOpen, LogTailStop, LogTailPause, LogTailStats } from '../../bindings/quickdock/services/logtail/logtailservice'
import { Events } from '@wailsio/runtime'
import { unwrap } from '../utils/api'
import { escapeHtml } from '../utils/html'
import { getErrorMessage } from '../utils/error'
import { logErr } from '../utils/logger'
import { copyToClipboard } from '../utils/clipboard'
import { formatBytes } from '../utils/bytes'
import { useToast } from '../composables/useToast'
import { navigateTo, pendingAskText } from '../composables/bridge'
import { usePollScheduler } from '../composables/usePollScheduler'

const { t } = useI18n()
// 破坏性动作的确认走全局 toast.confirm（useToast 是模块级单例，不依赖注入点）。
const { confirm: toastConfirm, error: toastError, success: toastSuccess } = useToast()

// 诊断包：把版本/WebView2/插件/热键/模块开关/日志尾部打成一个 zip，
// 用户贴 issue 时不用再手工回答「你是什么系统、装的哪个版本」。
const bundleBusy = ref(false)
const bundlePath = ref('')

async function exportBundle() {
  if (bundleBusy.value) return
  bundleBusy.value = true
  try {
    const res = unwrap<{ path: string; size: number; files: number }>(await ExportBundle(3))
    bundlePath.value = res?.path ?? ''
    toastSuccess(t('diagBundleDone', { size: formatBytes(res?.size ?? 0) }))
  } catch (e) {
    toastError(getErrorMessage(e))
    logErr('LogViewer:diagBundle', e)
  } finally {
    bundleBusy.value = false
  }
}

/** 打开诊断包所在目录：诊断包在 dataDir/diag，与 logs 不是同一个地方。 */
async function openBundleDir() {
  try {
    await RevealBundleDir()
  } catch (e) {
    toastError(getErrorMessage(e))
    logErr('LogViewer:openBundleDir', e)
  }
}

interface CPUProfileStatus {
  active: boolean
  path: string
  startedAt: string
  elapsedSeconds: number
  maxSeconds: number
  lastDurationSeconds: number
  lastSize: number
}
interface CPUProfileResult { path: string; durationSeconds: number; size: number }
interface HeapProfileResult { path: string; size: number }
interface TraceStatus { active: boolean; path: string; startedAt: string; elapsedSeconds: number; maxSeconds: number; lastDurationSeconds: number; lastSize: number }
interface TraceResult { path: string; durationSeconds: number; size: number }
const cpuProfile = ref<CPUProfileStatus>({ active: false, path: '', startedAt: '', elapsedSeconds: 0, maxSeconds: 0, lastDurationSeconds: 0, lastSize: 0 })
const cpuProfileBusy = ref(false)
const heapBusy = ref(false)
const heapPath = ref('')
const trace = ref<TraceStatus>({ active: false, path: '', startedAt: '', elapsedSeconds: 0, maxSeconds: 0, lastDurationSeconds: 0, lastSize: 0 })
const traceBusy = ref(false)
let cpuProfileRefreshTimer: ReturnType<typeof setTimeout> | null = null
let traceRefreshTimer: ReturnType<typeof setTimeout> | null = null

async function loadCPUProfileStatus() {
  try {
    cpuProfile.value = unwrap<CPUProfileStatus>(await GetCPUProfileStatus())
      ?? { active: false, path: '', startedAt: '', elapsedSeconds: 0, maxSeconds: 0, lastDurationSeconds: 0, lastSize: 0 }
    if (cpuProfileRefreshTimer) clearTimeout(cpuProfileRefreshTimer)
    cpuProfileRefreshTimer = cpuProfile.value.active
      ? setTimeout(() => { void loadCPUProfileStatus() }, Math.max(1000, (cpuProfile.value.maxSeconds - cpuProfile.value.elapsedSeconds + 1) * 1000))
      : null
  } catch (e) {
    logErr('LogViewer:cpuProfileStatus', e)
  }
}

async function startCPUProfile() {
  if (cpuProfileBusy.value || cpuProfile.value.active) return
  cpuProfileBusy.value = true
  try {
    const status = unwrap<CPUProfileStatus>(await StartCPUProfile(60))
    if (!status) throw new Error(t('diagCpuUnavailable'))
    cpuProfile.value = status
    toastSuccess(t('diagCpuStarted'))
    if (cpuProfileRefreshTimer) clearTimeout(cpuProfileRefreshTimer)
    cpuProfileRefreshTimer = setTimeout(() => { void loadCPUProfileStatus() }, 61_000)
  } catch (e) {
    toastError(getErrorMessage(e))
    logErr('LogViewer:startCPUProfile', e)
  } finally {
    cpuProfileBusy.value = false
  }
}

async function stopCPUProfile() {
  if (cpuProfileBusy.value || !cpuProfile.value.active) return
  cpuProfileBusy.value = true
  try {
    const result = unwrap<CPUProfileResult>(await StopCPUProfile())
    await loadCPUProfileStatus()
    if (cpuProfileRefreshTimer) clearTimeout(cpuProfileRefreshTimer)
    cpuProfileRefreshTimer = null
    toastSuccess(t('diagCpuDone', { seconds: result?.durationSeconds ?? 0, size: formatBytes(result?.size ?? 0) }))
  } catch (e) {
    toastError(getErrorMessage(e))
    logErr('LogViewer:stopCPUProfile', e)
  } finally {
    cpuProfileBusy.value = false
  }
}

// 一次性 Go 堆快照：用于归因 HeapObjects / 堆占用（pprof heap profile），
// 与 CPU 采样不同，不需要「开始/停止」，点一下即落盘。
async function takeHeapProfile() {
  if (heapBusy.value) return
  heapBusy.value = true
  try {
    const result = unwrap<HeapProfileResult>(await TakeHeapProfile())
    heapPath.value = result?.path ?? ''
    toastSuccess(t('diagHeapDone', { size: formatBytes(result?.size ?? 0) }))
  } catch (e) {
    toastError(getErrorMessage(e))
    logErr('LogViewer:takeHeapProfile', e)
  } finally {
    heapBusy.value = false
  }
}

async function loadTraceStatus() {
  try {
    trace.value = unwrap<TraceStatus>(await GetTraceStatus())
      ?? { active: false, path: '', startedAt: '', elapsedSeconds: 0, maxSeconds: 0, lastDurationSeconds: 0, lastSize: 0 }
    if (traceRefreshTimer) clearTimeout(traceRefreshTimer)
    traceRefreshTimer = trace.value.active
      ? setTimeout(() => { void loadTraceStatus() }, Math.max(1000, (trace.value.maxSeconds - trace.value.elapsedSeconds + 1) * 1000))
      : null
  } catch (e) {
    logErr('LogViewer:traceStatus', e)
  }
}

async function startTrace() {
  if (traceBusy.value || trace.value.active) return
  traceBusy.value = true
  try {
    const status = unwrap<TraceStatus>(await StartTrace(10))
    if (!status) throw new Error(t('diagTraceUnavailable'))
    trace.value = status
    toastSuccess(t('diagTraceStarted'))
    if (traceRefreshTimer) clearTimeout(traceRefreshTimer)
    traceRefreshTimer = setTimeout(() => { void loadTraceStatus() }, 11_000)
  } catch (e) {
    toastError(getErrorMessage(e))
    logErr('LogViewer:startTrace', e)
  } finally {
    traceBusy.value = false
  }
}

async function stopTrace() {
  if (traceBusy.value || !trace.value.active) return
  traceBusy.value = true
  try {
    const result = unwrap<TraceResult>(await StopTrace())
    await loadTraceStatus()
    if (traceRefreshTimer) clearTimeout(traceRefreshTimer)
    traceRefreshTimer = null
    toastSuccess(t('diagTraceDone', { seconds: result?.durationSeconds ?? 0, size: formatBytes(result?.size ?? 0) }))
  } catch (e) {
    toastError(getErrorMessage(e))
    logErr('LogViewer:stopTrace', e)
  } finally {
    traceBusy.value = false
  }
}

// 进日志页时从侧栏角标快照下来的「新增崩溃数」：设置按钮上的红点在这里要有
// 明确落点（工具栏按钮 + 崩溃分组的「新增 N」）。已读水位在进页时就清了，
// 所以必须由父组件传快照，不能在这里现读角标。
const props = defineProps<{ newCrashCount?: number }>()
const emit = defineEmits<{ 'crash-cleared': [] }>()

interface LogFile { name: string; size: number; time: string }
interface CrashFile { name: string; size: number; time: string; kind: string }

const files = ref<LogFile[]>([])
// 崩溃记录单独取一份：ListLogFiles 里虽然也带 "crash/" 前缀的条目，
// 但只有 ListCrashFiles 给出 kind（panic / js）—— 那是后端按落盘规则判定的，
// 前端照文件名前缀猜会在命名规则变动时静默错位。
const crashFiles = ref<CrashFile[]>([])
// 三种来源互斥：应用日志 / 崩溃记录 / 实时尾随。
// 原来是 isCrash 布尔，加第三种来源后布尔不够用了（会变成两个人改同一个标志位）。
type Source = 'log' | 'crash' | 'tail'
const source = ref<Source>('log')
const isCrash = computed(() => source.value === 'crash')
const isTail = computed(() => source.value === 'tail')
const selected = ref('')
// 静态来源（日志/崩溃）读出来的行；展示统一走下面的 rawLines 计算属性
const staticLines = ref<string[]>([])
// 展示用的原始行：静态来源读全文、尾随来源读当前标签的环形缓冲。
// 后面的过滤/级别人色/复制全部建立在它之上，三种来源共用一条渲染管线。
const rawLines = computed<string[]>(() =>
  isTail.value ? (activeTab.value?.lines ?? []) : staticLines.value,
)
const keyword = ref('')
const levels = ref<Record<string, boolean>>({ I: true, W: true, E: true })
const follow = ref(false)
const loading = ref(false)
let lastCount = 0
let lastFollowContent = '' // 跟随轮询用的「上次内容」快照，避免每 2s 整段 join 比对
const LOG_FOLLOW_INTERVAL_MS = 2000
// 默认只读最新 300 行：日志页随设置页切换/关闭覆盖层会整体销毁重建，
// 每行 4 个 DOM 节点（v-html 正文），1300 行就是 5000+ 节点——切页那一下
// 的时间几乎全花在拆/建 DOM 和全量 layout 上。更早的行用「加载更早」按需补，
// 每次 +300 行，单次读盘上限 3000 行。
const LOG_DEFAULT_LINES = 300
const LOG_MORE_STEP = 300
const LOG_MAX_LINES = 3000
// 当前请求的行数上限；切文件/切来源重置回 300，加载更早时累加。
const logReadLimit = ref(LOG_DEFAULT_LINES)
const hasEarlier = ref(false)

// 跟随轮询用统一调度器：一轮读文件没结束时不叠加下一轮，窗口后台自动暂停。
const followPoll = usePollScheduler(async () => {
  if (!selected.value) return
  try {
    const res = unwrap<string[]>(await ReadLogFile(currentPath(), logReadLimit.value))
    const lines = res || []
    const joined = lines.join('\n')
    // 内容没变就什么都不做：不重绘、不抢滚动条。后端 ReadLogFile 已对未变更文件做
    // 整文件读缓存，这里只在内容真正变化时才 join 一次并决定要不要滚到底部。
    if (joined === lastFollowContent) return
    staticLines.value = lines
    lastCount = lines.length
    lastFollowContent = joined
    await nextTick()
    scrollToBottom()
  } catch (e) {
    // 【刻意静默】跟随轮询每 2s 一次，文件轮转 / 暂时不可读是常态；
    // 弹 toast 会每 2s 刷一条，也不改 follow 状态（下一轮自愈），只留日志。
    logErr('LogViewer:follow', e)
  }
}, { interval: LOG_FOLLOW_INTERVAL_MS })

const logFiles = computed(() => files.value.filter((f) => !f.name.startsWith('crash/')))

const levelOf = (line: string): string => {
  const m = line.match(/\]\s*\[([IWE])\]/)
  if (m) return m[1]
  if (/\[W\]/.test(line)) return 'W'
  if (/\[E\]/.test(line)) return 'E'
  return 'I'
}

const filteredRows = computed<LogRow[]>(() => {
  const kw = keyword.value.trim().toLowerCase()
  const out: LogRow[] = []
  for (const raw of rawLines.value) {
    const row = parseLine(raw)
    if (!levels.value[row.level]) continue
    if (kw && !raw.toLowerCase().includes(kw)) continue
    out.push(row)
  }
  return out
})

// 把一行拆成「时间戳 / 级别 / 正文」三段分别排版。
//
// 不拆就只能整行一个颜色，警告和错误埋在正文里看不出来。拆开后时间戳可以弱化，
// 级别独占一列上色，正文才是阅读主体。
//
// 匹配不上的行（Go panic 栈、第三方程序输出、插件透传的多行文本）整体进正文，
// 级别走 levelOf 的兜底判定——这类行本来就该原样呈现，不该被排版逻辑改写。
const LINE_RE = /^(\d{4}-\d{2}-\d{2}[ T]\d{2}:\d{2}:\d{2}(?:[.,]\d{1,3})?)\s+\[([IWE])\]\s?([\s\S]*)$/

interface LogRow {
  /** 原始整行，复制时用这个（带上时间戳才有上下文） */
  raw: string
  ts: string
  level: string
  msg: string
  /** 转义 + 关键字高亮后的 HTML：由 renderedLines 在渲染上限内统一算好，模板直出 */
  html: string
}

function parseLine(raw: string): LogRow {
  const m = raw.match(LINE_RE)
  if (m) return { raw, ts: m[1], level: m[2], msg: m[3], html: '' }
  return { raw, ts: '', level: levelOf(raw), msg: raw, html: '' }
}

// 崩溃文件不是「带时间戳的日志流」，而是「一次现场」：首部 time/kind/label/message
// 头块 + 其后一堆堆栈/详情行。这些行本身没有时间戳，直接套用日志的三段栅格会整列空着、
// 级别也落不到（stack 里没有 [E]/[W]），看起来就像坏了。
//
// 处置：把头块抽成 meta，整段详情共用「现场时间」与「按 kind 定的级别」
// （js→W、panic→E），这样崩溃记录也按日志的格式对齐，时间一眼可见。
interface CrashMeta { time: string; kind: string; label: string; message: string }

const crashMeta = computed<CrashMeta | null>(() => {
  if (!isCrash.value) return null
  const m: CrashMeta = { time: '', kind: '', label: '', message: '' }
  for (const l of rawLines.value) {
    let x: RegExpMatchArray | null
    if ((x = l.match(/^time:\s*(.+)$/))) m.time = x[1].trim()
    else if ((x = l.match(/^kind:\s*(.+)$/))) m.kind = x[1].trim()
    else if ((x = l.match(/^label:\s*(.+)$/))) m.label = x[1].trim()
    else if ((x = l.match(/^message:\s*(.+)$/))) m.message = x[1].trim()
    else if (l.trim() === '') break
  }
  return m
})

function crashLevel(kind: string): string {
  return kind.toLowerCase() === 'js' ? 'W' : 'E'
}

const crashDisplayLines = computed<LogRow[]>(() => {
  const meta = crashMeta.value
  if (!meta) return []
  const lvl = crashLevel(meta.kind)
  if (!levels.value[lvl]) return []
  const kw = keyword.value.trim().toLowerCase()
  // 头块（time/kind/label/message + 空行）之后才是堆栈/详情
  const blank = rawLines.value.findIndex((l) => l.trim() === '')
  const detail = blank >= 0 ? rawLines.value.slice(blank + 1) : rawLines.value
  return detail
    .filter((l) => !kw || l.toLowerCase().includes(kw))
    .map((l) => ({ raw: l, ts: meta.time, level: lvl, msg: l, html: '' }))
})

const displayLines = computed<LogRow[]>(() =>
  isCrash.value ? crashDisplayLines.value : filteredRows.value,
)

// 渲染上限：静态日志 / 崩溃日志可能几十万行，一次性建 DOM 会卡死。
// tail 模式已由 TAIL_MAX_LINES 截断；这里约束非 tail 的渲染输出，复制也只复制可见部分。
const RENDER_CAP = 5000
const renderedLines = computed<LogRow[]>(() => {
  const d = displayLines.value
  const list = d.length > RENDER_CAP ? d.slice(0, RENDER_CAP) : d
  // 高亮只在真正要渲染的行上算一次：模板此前每行渲染时都重跑转义 + 正则。
  return list.map((r) => ({ ...r, html: highlight(r.msg) }))
})
const isRenderCapped = computed(() => displayLines.value.length > RENDER_CAP)
// 静态日志默认只读最近 300 行；文件更长时在正文顶部给「加载更早」入口。
const canLoadEarlier = computed(() => hasEarlier.value && !isTail.value && !isCrash.value)

const highlightRE = computed(() => {
  const kw = keyword.value.trim()
  return kw ? new RegExp(`(${kw.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')})`, 'gi') : null
})

function highlight(line: string): string {
  const html = escapeHtml(line, 'none')
  const re = highlightRE.value
  return re ? html.replace(re, '<mark>$1</mark>') : html
}

async function loadFiles() {
  try {
    const res = unwrap<LogFile[]>(await ListLogFiles())
    files.value = res || []
    if (!selected.value && logFiles.value.length) {
      selected.value = logFiles.value[0].name
      source.value = 'log'
    }
  } catch (e) {
    // 列表读失败不能只留一张空白列表：用户会以为「今天没日志」。
    logErr('LogViewer:loadFiles', e)
    toastError(getErrorMessage(e))
  }
  try {
    crashFiles.value = unwrap<CrashFile[]>(await ListCrashFiles()) || []
  } catch (e) {
    // 崩溃列表是次要数据，读失败降级成空即可，只上报不弹窗刷屏。
    crashFiles.value = []
    logErr('LogViewer:crashFiles', e)
  }
}

// ---- 日志交给 AI ----
// 把当前日志文件的路径 + 最近 200 行塞进 AI 输入框，用户补两句上下文就能发。
// 不直接 send：日志只是素材，模型需要用户说清楚想查什么。
let askSeq = 0
async function askAIAboutLogs() {
  try {
    const info = unwrap<{ dir: string; currentFile: string; recentLines: string[] }>(await GetLogsInfo(200))
    if (!info) {
      toastError(t('logAskAIFail'))
      return
    }
    // recentLines 由新到旧，AI 读日志要按时间正序；复制一份再反转，不动 binding 返回值。
    const lines = (info.recentLines || []).slice().reverse()
    const prompt = t('logAskAIPrompt', { file: info.currentFile, n: 200, lines: lines.join('\n') })
    // seq 让连点两次也生成新对象；AI 页 watch 取走即清，不会重复注入。
    pendingAskText.value = { text: prompt, seq: ++askSeq }
    toastSuccess(t('logAskAIDone'))
    navigateTo('ai', 'new:blank')
  } catch (e) {
    logErr('LogViewer:askAI', e)
    toastError(t('logAskAIFail'))
  }
}

// 崩溃文件复用 ReadLogFile 读（它接受 "crash/x.log" 相对路径并做穿越校验，
// 还带 tail 截断）；ReadCrashFile 返回的是 []byte，过 JSON 会变成 base64，
// 前端还得再解一次，只在 MCP 那条通道上更合适。
function currentPath(): string {
  return isCrash.value ? 'crash/' + selected.value : selected.value
}

function selectFile(name: string, crash: boolean) {
  if (selected.value === name && source.value === (crash ? 'crash' : 'log')) return
  selected.value = name
  source.value = crash ? 'crash' : 'log'
  // 切文件重置回默认 300 行，避免上一个文件「加载更早」后的上限带到新文件。
  logReadLimit.value = LOG_DEFAULT_LINES
  hasEarlier.value = false
  loadContent()
}

const crashHeadRef = ref<HTMLElement | null>(null)
// 红点落地：点工具栏的「N 条新的崩溃记录」直接选中最新一条，并把左侧分组标题
// 滚进可视区（长日志列表会把崩溃分组挤到下面，不滚用户还是找不到）。
function focusCrash() {
  const first = crashFiles.value[0]
  if (!first) return
  selectFile(first.name, true)
  void nextTick(() => crashHeadRef.value?.scrollIntoView({ block: 'nearest' }))
}

async function loadContent() {
  if (!selected.value) return
  loading.value = true
  try {
    const res = unwrap<string[]>(await ReadLogFile(currentPath(), logReadLimit.value))
    const lines = res || []
    staticLines.value = lines
    hasEarlier.value =
      lines.length >= logReadLimit.value && logReadLimit.value < LOG_MAX_LINES
    lastCount = rawLines.value.length
    lastFollowContent = rawLines.value.join('\n')
    await nextTick()
    scrollToBottom()
  } catch (e) {
    staticLines.value = ['[error] ' + getErrorMessage(e)]
  } finally {
    loading.value = false
  }
}

// 加载更早：往前再要 300 行，重读后把滚动位置补偿回原来的相对位置
// （否则顶部插入新行会把视口顶走，用户找不到刚才看的那一段）。
async function loadEarlier() {
  if (loading.value || isTail.value) return
  const next = Math.min(logReadLimit.value + LOG_MORE_STEP, LOG_MAX_LINES)
  if (next <= logReadLimit.value) return
  const el = bodyEl.value
  const prevHeight = el?.scrollHeight ?? 0
  const prevTop = el?.scrollTop ?? 0
  loading.value = true
  try {
    const res = unwrap<string[]>(await ReadLogFile(currentPath(), next))
    logReadLimit.value = next
    const lines = res || []
    staticLines.value = lines
    hasEarlier.value = lines.length >= next && next < LOG_MAX_LINES
    lastCount = rawLines.value.length
    lastFollowContent = rawLines.value.join('\n')
    await nextTick()
    if (el) el.scrollTop = prevTop + (el.scrollHeight - prevHeight)
  } catch (e) {
    toastError(getErrorMessage(e))
  } finally {
    loading.value = false
  }
}

// 清空崩溃记录：不可逆，走一次 toast.confirm。
async function clearCrash() {
  if (!(await toastConfirm(t('crashClearConfirm')))) return
  try {
    unwrap(await ClearCrashFiles())
    crashFiles.value = []
    // 清空后父组件的快照也要跟着失效，否则工具栏还挂着「新增 N」
    emit('crash-cleared')
    if (isCrash.value) {
      source.value = 'log'
      selected.value = logFiles.value[0]?.name || ''
      staticLines.value = []
      if (selected.value) await loadContent()
    }
    // 崩溃记录也算在占用里，清完必须重算，否则卡片会一直显示已删掉的那部分
    await loadStorage()
  } catch (e) {
    staticLines.value = ['[error] ' + getErrorMessage(e)]
  }
}

// ---- 日志占用与清理 ----
//
// 日志目录会一直长：宿主本身只在启动时清一次 30 天前的，插件日志、崩溃记录
// 各自还有别的落盘路径。没有一个「现在占了多少」的读数，用户要么永远不会
// 注意到，要么发现时目录已经几百 MB 却不知道从哪下手。
interface LogStorageInfo {
  dir: string
  totalSize: number
  logSize: number
  crashSize: number
  logCount: number
  crashCount: number
  oldest: string
  newest: string
  removableSize: number
}
const storage = ref<LogStorageInfo | null>(null)

// 占比条按「日志 / 崩溃」两段画：两者清理入口不同（崩溃另有「清空崩溃记录」），
// 只给一个总数的话，用户看到 300MB 也不知道该点哪个按钮。
const logPercent = computed(() => {
  const s = storage.value
  if (!s || s.totalSize <= 0) return 0
  return Math.max(0, Math.min(100, (s.logSize / s.totalSize) * 100))
})

async function loadStorage() {
  try {
    storage.value = unwrap<LogStorageInfo>(await GetLogStorage())
  } catch (e) {
    // 占用卡片读不到就整块隐藏，是刻意降级；只上报，不打断页面。
    storage.value = null
    logErr('LogViewer:loadStorage', e)
  }
}

// 清理删文件不可逆：走一次 toast.confirm，与清空崩溃记录保持同一套手感。
async function runCleanup(scope: 'old' | 'all') {
  if (!(await toastConfirm(t('logCleanupConfirm')))) return
  try {
    // keepDays=30 对齐宿主的自动清理线；scope=all 时传 0，删到只剩今天。
    // 今天的永远不删（后端保证）——logger 正握着它的写句柄，删了也不真释放。
    const res = unwrap<{ removed: number; freed: number }>(await ClearLogs(scope === 'old' ? 30 : 0, true))
    if (res && res.removed > 0) {
      toastMsg.value = t('logCleanupDone', { n: res.removed, size: formatBytes(res.freed) })
    } else {
      toastMsg.value = t('logCleanupNone')
    }
    msgTimer()
    await loadFiles()
    await loadStorage()
  } catch (e) {
    toastMsg.value = t('logCleanupFailed') + ': ' + getErrorMessage(e)
    msgTimer()
  }
}

// 清理结果的提示仍用一行自带横条，位置固定在占用卡片下方、不会跑到别的实例身上；
// 确认弹窗则走全局 toast.confirm（模块级单例，不依赖注入点，与横条互不冲突）。
const toastMsg = ref('')
let toastTimer: ReturnType<typeof setTimeout> | null = null
function msgTimer() {
  if (toastTimer) clearTimeout(toastTimer)
  toastTimer = setTimeout(() => { toastMsg.value = '' }, 4000)
}

// 用 ref 而不是 document.querySelector('.log-body')：设置面板里将来若同时挂
// 两个日志视图（比如崩溃详情侧栏），全局查询会抓到另一个实例，滚动就跑到别人身上了。
const bodyEl = ref<HTMLElement | null>(null)

function scrollToBottom() {
  const el = bodyEl.value
  if (el) el.scrollTop = el.scrollHeight
}

function toggleFollow() {
  follow.value = !follow.value
  if (follow.value) {
    followPoll.start()
  } else {
    followPoll.stop()
  }
}

// 文件切换由 selectFile 显式触发加载（它同时设置 source，watch(selected)
// 会在「同名文件、不同来源」时不触发，容易读到上一个文件的内容）。
// 纯前端过滤（levels/keyword）由 computed 自动完成，无需 watch 触发。

// ==================== 实时尾随 ====================
//
// 与上面两种来源的根本区别：静态日志是「读一次」，尾随是「订阅一段增长」。
// 后端每 500ms 看一次文件，只推新增的行；这里要做的是收、攒、不超过内存预算。
//
// 不用 setInterval 在前端轮询：每次把整块文件读出来再通过 JSON 传一遍既浪费 IO 也卡主线程，
// 而后端已经握着偏移——让它来决策「有没有新东西」最省。
interface TailTab {
  id: string
  path: string
  name: string
  lines: string[]
  received: number
  paused: boolean
}

// 环形缓冲上限：一条高速滚动的日志跑一晚上能到几百万行，
// 全部留在数组里内存会失控，而用户真正会回看的永远只有最近那一段。
const TAIL_MAX_LINES = 5000

const tailTabs = ref<TailTab[]>([])
const tailId = ref('')
const activeTab = computed(() => tailTabs.value.find((x) => x.id === tailId.value) || null)

// 尾随会话的实时读数（后端权威统计，前端只展示）：
// lines 是后端累计已收行数——前端 tab.received 会在环形缓冲截断后停在 TAIL_MAX_LINES，
// 而后端记的是真实总量；size 当前文件大小；rotate 文件轮转次数。
interface LogTailStatsInfo { lines: number; size: number; rotate: number }
const tailStats = ref<LogTailStatsInfo | null>(null)
const TAIL_STATS_INTERVAL_MS = 1500
// 尾随读数轮询：非尾随来源时 run 是空转，统一调度器负责后台暂停与串行化。
const tailStatsPoll = usePollScheduler(() => {
  if (isTail.value && activeTab.value) void loadTailStats()
}, { interval: TAIL_STATS_INTERVAL_MS })

async function loadTailStats() {
  const id = activeTab.value?.id
  if (!id) return
  try {
    const res = unwrap<LogTailStatsInfo | null>(await LogTailStats(id))
    // 异步返回期间可能已切 tab / 关会话：丢弃过期结果，别把别的会话读数挂上来。
    if (activeTab.value?.id !== id) return
    tailStats.value = res
  } catch (e) {
    // 静默：轮询每 1.5s 一次，会话关闭/文件轮转是常态，弹错会刷屏；保留上一轮值。
    logErr('LogViewer:tailStats', e)
  }
}

// 切 tab 时清掉上一个会话的读数并立即拉一次，不等下个 1.5s 周期。
watch(tailId, () => {
  tailStats.value = null
  void loadTailStats()
})

// 主区顶部上下文行的标题：原来一进日志页只有一排按钮，得回左侧列表找选中项
// 才知道「现在在看哪个文件」。三种来源各取自己的可读名称。
const currentSourceLabel = computed(() => {
  if (isTail.value) return activeTab.value?.name || t('ltSection')
  if (selected.value) return selected.value
  return t('logEmpty')
})
const currentSourceKind = computed(() =>
  isTail.value ? t('ltSection') : isCrash.value ? t('crashRecords') : t('logFiles'),
)

async function pickTailFile() {
  let path = ''
  try {
    path = (unwrap<string>(await SelectLocalFile(t('ltPick'))) || '').trim()
  } catch (e) {
    setTailError(t('ltOpenFailed') + ': ' + getErrorMessage(e))
    return
  }
  if (!path) return
  if (tailTabs.value.some((x) => x.path === path)) {
    tailId.value = tailTabs.value.find((x) => x.path === path)!.id
    source.value = 'tail'
    return
  }
  try {
    const res = unwrap<{ id?: string; path?: string; name?: string; lines?: string[] }>(await LogTailOpen(path, LOG_DEFAULT_LINES))
    if (!res || !res.id) {
      setTailError(t('ltOpenFailed'))
      return
    }
    tailTabs.value.push({
      id: res.id,
      path: res.path || '',
      name: res.name || '',
      lines: res.lines || [],
      received: (res.lines || []).length,
      paused: false,
    })
    tailId.value = res.id
    source.value = 'tail'
    await nextTick()
    scrollToBottom()
  } catch (e) {
    setTailError(t('ltOpenFailed') + ': ' + getErrorMessage(e))
  }
}

async function closeTail(tab: TailTab) {
  const idx = tailTabs.value.findIndex((x) => x.id === tab.id)
  if (idx >= 0) tailTabs.value.splice(idx, 1)
  // 必须通知后端停掉轮询 goroutine：前端删掉标签只是不显示了，
  // 后端还会继续 stat 到进程退出（ServiceShutdown 才能收，那是几分钟以后的事）。
  // 停不掉会让后端轮询 goroutine 一直留到进程退出：用户看不见，但必须留下日志。
  try { unwrap(await LogTailStop(tab.id)) } catch (e) { logErr('LogViewer:closeTail.stop', e) }
  if (tailId.value === tab.id) {
    tailId.value = tailTabs.value[0]?.id || ''
    if (!tailTabs.value.length) source.value = 'log'
  }
}

async function toggleTabPause(tab: TailTab) {
  const next = !tab.paused
  tab.paused = next
  try {
    unwrap(await LogTailPause(tab.id, next))
  } catch (e) {
    // 后端没停就成了「界面显示已暂停、实际还在追」：必须回滚并给出可见反馈。
    tab.paused = !next
    logErr('LogViewer:toggleTabPause', e)
    toastError(getErrorMessage(e))
  }
}

// 清空已攒的尾随行走一次 toast.confirm：与本组件其它破坏性动作保持一致的手感。
async function clearTail() {
  if (!(await toastConfirm(t('ltClearConfirm')))) return
  const tab = activeTab.value
  if (tab) tab.lines = []
}

const tailError = ref('')
function setTailError(msg: string) {
  tailError.value = msg
  setTimeout(() => { if (tailError.value === msg) tailError.value = '' }, 5000)
}

// 自动滚动只在「用户本来就贴着底部」时执行。
// 尾随时每 500ms 就可能来一批新行，无条件滚到底会让正在往上翻的用户永远翻不上去。
const stickBottom = ref(true)
function onBodyScroll() {
  const el = bodyEl.value
  if (!el) return
  stickBottom.value = el.scrollHeight - el.scrollTop - el.clientHeight < 40
}

let offTail: (() => void) | null = null

interface TailLineBody { id?: string; rotated?: boolean; lines?: string[] }
function onTailLine(ev: unknown) {
  const p = eventData<TailLineBody>(ev)
  if (!p || !p.id) return
  const tab = tailTabs.value.find((x) => x.id === p.id)
  if (!tab) return
  if (p.rotated) {
    // 轮转：后端已经重新对齐到新文件末尾，这里跟着换掉整屏，
    // 否则用户会看到「旧文件的尾巴 + 新文件的开头」拼在一起的错误上下文。
    tab.lines = p.lines || []
    setTailError(t('ltRotated'))
    if (isTail.value) scrollToBottom()
    return
  }
  const incoming = p.lines || []
  if (!incoming.length) return
  tab.lines = tab.lines.concat(incoming)
  tab.received += incoming.length
  if (tab.lines.length > TAIL_MAX_LINES) {
    tab.lines = tab.lines.slice(tab.lines.length - TAIL_MAX_LINES)
  }
  if (isTail.value && stickBottom.value) {
    nextTick(() => scrollToBottom())
  }
}

// 卸载必须逐个 LogTailStop：设置面板反复开关，每留一个会话就多一个常驻轮询，
// 而会话只有 ServiceShutdown 才统一收——那是几小时以后的事。
async function stopAllTails() {
  if (offTail) { offTail(); offTail = null }
  for (const tab of tailTabs.value) {
    // 卸载路径不弹窗；逐个上报，失败的那个 id 才追得到。
    try { unwrap(await LogTailStop(tab.id)) } catch (e) { logErr('LogViewer:stopAllTails.stop', e) }
  }
  tailTabs.value = []
  tailId.value = ''
  if (source.value === 'tail') source.value = 'log'
}

const copied = ref(false)
let copyTimer: ReturnType<typeof setTimeout> | null = null
// 复制统一走 utils/clipboard：后端 Win32 写入，不依赖 WebView2 的焦点/激活状态。
async function copyText(text: string) {
  if (!text) return
  const ok = await copyToClipboard(text)
  if (ok) {
    copied.value = true
    if (copyTimer) clearTimeout(copyTimer)
    copyTimer = setTimeout(() => { copied.value = false }, 1500)
  }
}
function copyAll() { copyText(renderedLines.value.map((r) => r.raw).join('\n')) }

onMounted(async () => {
  offTail = Events.On('logtail:line', onTailLine)
  // 尾随读数每 1.5s 拉一次后端权威统计；非尾随来源时是廉价的空转。
  tailStatsPoll.start()
  await loadFiles()
  // 占用统计与正文互不相依，串行会白等一次 IPC 往返——进日志页那一下的卡顿
  // 有相当一部分就是这三个请求排队。正文仍必须在 loadFiles 之后（要拿 selected）。
  await Promise.all([loadStorage(), loadContent(), loadCPUProfileStatus(), loadTraceStatus()])
})
onUnmounted(() => {
  // 不用 stopAllTails：followPoll/tailStatsPoll 已先关，阻止新请求；
  // 旧的 tail 请求会自行完成，后端幂等处理。stopAllTails 内部串行调 LogTailStop，
  // 会阻塞卸载达 1-2 秒（这就是「从日志页关设置卡住」的根因）。
  followPoll.stop()
  tailStatsPoll.stop()
  // 清理 Wails 事件订阅：offTail 仅在 onMounted 里挂一次，卸载后不再调用 LogTailStart，
  // 不再收到 logtail:line，但订阅没关会持续收事件（防御性清理）。
  offTail?.()
  offTail = null
  if (toastTimer) clearTimeout(toastTimer)
  if (cpuProfileRefreshTimer) clearTimeout(cpuProfileRefreshTimer)
  if (traceRefreshTimer) clearTimeout(traceRefreshTimer)
})
</script>

<template>
  <div class="log-viewer">
    <aside class="log-side">
      <div class="log-bundle">
        <button class="btn btn-secondary log-bundle-btn" :disabled="bundleBusy" @click="exportBundle">
          <PackagePlus :size="13" />{{ bundleBusy ? t('diagBundleBusy') : t('diagBundle') }}
        </button>
        <button v-if="bundlePath" class="log-bundle-link" @click="openBundleDir">{{ t('diagBundleReveal') }}</button>
      </div>
      <div class="log-profile">
        <button class="btn btn-secondary log-bundle-btn" :disabled="cpuProfileBusy" @click="cpuProfile.active ? stopCPUProfile() : startCPUProfile()">
          <Pause v-if="cpuProfile.active" :size="13" />
          <Play v-else :size="13" />
          {{ cpuProfileBusy ? t('diagCpuBusy') : cpuProfile.active ? t('diagCpuStop') : t('diagCpuStart') }}
        </button>
        <span class="log-profile-hint">{{ cpuProfile.active ? t('diagCpuActive') : t('diagCpuHint') }}</span>
        <button v-if="cpuProfile.path && !cpuProfile.active" class="log-bundle-link" @click="openBundleDir">{{ t('diagBundleReveal') }}</button>
      </div>
      <div class="log-profile">
        <button class="btn btn-secondary log-bundle-btn" :disabled="heapBusy" @click="takeHeapProfile">
          <Cpu :size="13" /> {{ heapBusy ? t('diagHeapBusy') : t('diagHeapStart') }}
        </button>
        <span class="log-profile-hint">{{ t('diagHeapHint') }}</span>
        <button v-if="heapPath" class="log-bundle-link" @click="openBundleDir">{{ t('diagBundleReveal') }}</button>
      </div>
      <div class="log-profile">
        <button class="btn btn-secondary log-bundle-btn" :disabled="traceBusy" @click="trace.active ? stopTrace() : startTrace()">
          <Pause v-if="trace.active" :size="13" />
          <Activity v-else :size="13" />
          {{ traceBusy ? t('diagTraceBusy') : trace.active ? t('diagTraceStop') : t('diagTraceStart') }}
        </button>
        <span class="log-profile-hint">{{ trace.active ? t('diagTraceActive') : t('diagTraceHint') }}</span>
        <button v-if="trace.path && !trace.active" class="log-bundle-link" @click="openBundleDir">{{ t('diagBundleReveal') }}</button>
      </div>
      <div class="log-side-head">
        <ScrollText :size="14" />
        <span>{{ t('logFiles') }}</span>
      </div>
      <div class="log-file-list">
        <button
          v-for="f in logFiles"
          :key="f.name"
          :class="['log-file', { active: source === 'log' && f.name === selected }]"
          @click="selectFile(f.name, false)"
        >
          <span class="log-file-name" :title="f.name">{{ f.name }}</span>
          <span class="log-file-meta">{{ formatBytes(f.size) }}</span>
        </button>
        <p v-if="!logFiles.length" class="log-empty">{{ t('logEmpty') }}</p>
      </div>

      <div ref="crashHeadRef" class="log-side-head crash-head">
        <AlertTriangle :size="14" />
        <span>{{ t('crashRecords') }}</span>
        <span v-if="crashFiles.length" class="crash-num">{{ crashFiles.length }}</span>
        <span
          v-if="crashFiles.length && props.newCrashCount"
          class="crash-new"
          :title="t('crashBadgeFromHere')"
        >{{ t('crashNewCount', { n: props.newCrashCount }) }}</span>
      </div>
      <div class="crash-list">
        <button
          v-for="c in crashFiles"
          :key="c.name"
          :class="['log-file', { active: source === 'crash' && c.name === selected }]"
          @click="selectFile(c.name, true)"
        >
          <span class="log-file-name" :title="c.name">
            <span class="crash-badge" :data-kind="c.kind">{{ c.kind }}</span>{{ c.name }}
          </span>
          <span class="log-file-meta">{{ c.time }} · {{ formatBytes(c.size) }}</span>
        </button>
        <p v-if="!crashFiles.length" class="log-empty">{{ t('crashEmpty') }}</p>
      </div>
      <div v-if="crashFiles.length" class="crash-actions">
        <button class="log-btn qd-btn" @click="clearCrash">
          <Trash2 :size="13" />
          {{ t('crashClear') }}
        </button>
      </div>

      <!-- 实时尾随：与前两种来源并列的第三种来源。
           应用日志/崩溃是「读一次」，尾随是「订阅增长」，所以它有独立的
           打开入口（选任意本机文件）与会话生命周期（关闭标签要通知后端停轮询）。 -->
      <div class="log-side-head tail-head">
        <Radio :size="14" />
        <span>{{ t('ltSection') }}</span>
        <button class="tail-add" :title="t('ltPick')" @click="pickTailFile">
          <Plus :size="13" />
        </button>
      </div>
      <div class="crash-list">
        <div v-key-click
          v-for="tab in tailTabs"
          :key="tab.id"
          :class="['log-file', 'tail-tab', { active: source === 'tail' && tab.id === tailId }]"
          @click="tailId = tab.id; source = 'tail'"
        >
          <span class="log-file-name" :title="tab.path">
            <span class="tail-dot" :class="{ paused: tab.paused }" /><span class="tail-name">{{ tab.name }}</span>
          </span>
          <span class="log-file-meta">
            {{ tab.paused ? t('ltPause') : t('ltWatching') }} · {{ t('ltReceived', { n: tab.received }) }}
          </span>
          <button
            class="tail-x"
            :title="t('ltClose')"
            @click.stop="closeTail(tab)"
          >
            <X :size="12" />
          </button>
        </div>
        <p v-if="!tailTabs.length" class="log-empty">{{ t('ltEmpty') }}</p>
      </div>
    </aside>

    <section class="log-main">
      <!-- 上下文行：只放「当前在看什么」与状态提示，不放操作按钮。
           与下一行工具条拆开后，尾随/崩溃模式按钮数量变化不会再让整条工具条随机折行。 -->
      <div class="log-context">
        <div class="log-context-main">
          <AlertTriangle v-if="isCrash" :size="14" class="log-context-icon is-crash" />
          <Radio v-else-if="isTail" :size="14" class="log-context-icon" />
          <ScrollText v-else :size="14" class="log-context-icon" />
          <span class="log-context-name" :title="currentSourceLabel">{{ currentSourceLabel }}</span>
          <span class="log-context-kind">{{ currentSourceKind }}</span>
          <span v-if="isCrash && crashMeta" class="crash-badge" :data-kind="crashMeta.kind">{{ crashMeta.kind }}</span>
        </div>
        <div class="log-context-stats">
          <button
            v-if="props.newCrashCount"
            class="log-btn qd-btn crash-jump"
            :title="t('crashBadgeFromHere')"
            @click="focusCrash"
          >
            <AlertTriangle :size="13" />{{ t('badgeNewCrash', { n: props.newCrashCount }) }}
          </button>
          <template v-if="isTail && activeTab">
            <span class="log-count">
              {{ t('ltReceived', { n: tailStats?.lines ?? activeTab.received }) }}
            </span>
            <span v-if="tailStats" class="log-count">
              {{ t('ltStatsSize', { size: formatBytes(tailStats.size) }) }}
            </span>
            <span v-if="tailStats && tailStats.rotate > 0" class="log-count tail-rotate">
              {{ t('ltStatsRotate', { n: tailStats.rotate }) }}
            </span>
          </template>
          <span v-else-if="rawLines.length" class="log-count">
            {{ t('logLines', { shown: renderedLines.length, total: rawLines.length }) }}
          </span>
          <span v-if="isRenderCapped" class="log-count log-capped">
            {{ t('logRenderCapped', { max: RENDER_CAP }) }}
          </span>
        </div>
      </div>

      <div class="log-toolbar">
        <div class="log-toolbar-left">
          <div class="log-levels" role="group" :aria-label="t('logFiles')">
            <button
              v-for="lv in ['I', 'W', 'E']"
              :key="lv"
              :class="['lv', lv, { off: !levels[lv] }]"
              :aria-pressed="levels[lv]"
              @click="levels[lv] = !levels[lv]"
            >{{ lv }}</button>
          </div>
          <QdSearchBox class="log-search" v-model="keyword" :placeholder="t('logSearch')" :clearable="false" />
          <label v-if="!isTail" class="log-follow">
            <input type="checkbox" :checked="follow" @change="toggleFollow" />
            {{ t('logFollow') }}
          </label>
          <!-- 尾随模式：读取的是订阅流而不是静态文件，所以不需要「刷新/跟随」，
               换成暂停（真的停止后端读取）与清空（丢弃已攒的行） -->
          <template v-else-if="activeTab">
            <button class="log-btn qd-btn" @click="toggleTabPause(activeTab)">
              <Pause v-if="!activeTab.paused" :size="13" />
              <Play v-else :size="13" />
              {{ activeTab.paused ? t('ltResume') : t('ltPause') }}
            </button>
            <button class="log-btn qd-btn" @click="clearTail">
              <Trash2 :size="13" />
              {{ t('ltClear') }}
            </button>
          </template>
        </div>
        <div class="log-toolbar-right">
          <button v-if="!isTail" class="log-btn qd-btn" :disabled="loading" @click="loadContent">
            <RefreshCw :size="13" /> {{ t('logRefresh') }}
          </button>
          <button class="log-btn qd-btn" @click="OpenLogsDir()">
            <FolderOpen :size="13" /> {{ t('logOpenDir') }}
          </button>
          <button class="log-btn qd-btn" :title="t('logAskAI')" @click="askAIAboutLogs">
            <Sparkles :size="13" /> {{ t('logAskAI') }}
          </button>
          <button class="log-btn qd-btn" @click="copyAll" :title="t('logCopy')">
            <Copy v-if="!copied" :size="13" />
            <Check v-else :size="13" />
            {{ copied ? t('logCopied') : t('logCopy') }}
          </button>
        </div>
      </div>

      <div ref="bodyEl" class="log-body" @scroll.passive="onBodyScroll">
        <p v-if="tailError" class="log-empty tail-error">{{ tailError }}</p>
        <button
          v-if="canLoadEarlier"
          class="log-load-earlier"
          :disabled="loading"
          @click="loadEarlier"
        >
          {{ t('logLoadEarlier', { n: LOG_MORE_STEP }) }}
        </button>
        <div v-if="isCrash && crashMeta" class="crash-meta" :data-kind="crashMeta.kind">
          <div class="crash-meta-head">
            <span class="crash-badge" :data-kind="crashMeta.kind">{{ crashMeta.kind }}</span>
            <span class="crash-meta-time">{{ crashMeta.time }}</span>
            <span class="crash-meta-label">{{ crashMeta.label }}</span>
          </div>
          <div class="crash-meta-msg">{{ crashMeta.message }}</div>
        </div>
        <div
          v-for="(row, i) in renderedLines"
          :key="i"
          :class="['log-line-row', 'lv-' + row.level]"
        >
          <!-- 时间戳不做高亮：一列里出现一排小黄块会破坏对齐，
               而按时间搜（"21:06"）远少于按错误内容搜，收益不值这个代价 -->
          <span class="log-ts">{{ row.ts }}</span>
          <span class="log-lv">{{ row.level }}</span>
          <!-- 每行只留 3 个子节点（原先多一个悬浮复制按钮）：行数就是 DOM 数，
               复制改由浏览器原生选区 + Ctrl+C 完成，不再逐行挂按钮。 -->
          <pre class="log-line" v-html="row.html"></pre>
        </div>
        <p v-if="!displayLines.length" class="log-empty log-empty-body">
          {{ rawLines.length ? t('logNoMatch') : t('logEmpty') }}
        </p>
      </div>

      <!-- 内存诊断：宿主进程 / Go 堆 / WebView JS 堆 / OCR 状态 / 窗口数 / AI 缓存条目 -->
      <MemoryDiagPanel />

      <!-- 日志占用：全目录的全局读数，横排钉在主区底部。
           原来在 232px 侧栏里占一整张卡片，把三个文件分区挤成一条缝。 -->
      <div class="storage-strip">
        <div class="storage-head">
          <HardDrive :size="13" />
          <span class="storage-title">{{ t('logStorage') }}</span>
          <span v-if="storage" class="storage-total">{{ formatBytes(storage.totalSize) }}</span>
        </div>
        <template v-if="storage && storage.totalSize > 0">
          <div class="storage-bar" role="img" :aria-label="t('logStorage')">
            <div class="storage-seg storage-seg--log" :style="{ width: logPercent + '%' }" />
            <div class="storage-seg storage-seg--crash" :style="{ width: (100 - logPercent) + '%' }" />
          </div>
          <div class="storage-facts">
            <span>{{ t('logStorageFiles', { logs: storage.logCount, crashes: storage.crashCount }) }}</span>
            <span v-if="storage.oldest" class="storage-range">
              {{ storage.oldest === storage.newest ? storage.newest : storage.oldest + ' ~ ' + storage.newest }}
            </span>
          </div>
          <div class="storage-legend">
            <span class="lg lg--log">{{ t('logFiles') }} {{ formatBytes(storage.logSize) }}</span>
            <span class="lg lg--crash">{{ t('crashRecords') }} {{ formatBytes(storage.crashSize) }}</span>
          </div>
        </template>
        <div v-else class="storage-facts">{{ t('logStorageEmpty') }}</div>
        <div class="storage-actions">
          <button
            class="log-btn qd-btn"
            :title="t('logCleanupOldTitle')"
            @click="runCleanup('old')"
          >
            <Trash2 :size="13" />
            {{ t('logCleanupOld') }}
          </button>
          <button
            class="log-btn qd-btn"
            :title="t('logCleanupAllTitle')"
            @click="runCleanup('all')"
          >
            <Trash2 :size="13" />
            {{ t('logCleanupAll') }}
          </button>
        </div>
        <div v-if="toastMsg" class="storage-msg">{{ toastMsg }}</div>
      </div>
    </section>
  </div>
</template>

<style scoped>
/* 日志查看器
 *
 * 排版原则：一行三段（时间戳 / 级别 / 正文），信息密度靠对齐而不是靠颜色。
 * 时间戳弱化成参照物，级别独占一列承担信号，正文才是阅读主体——
 * 原来是整行同一个颜色，警告和错误埋在几千行里根本挑不出来。
 */
.log-viewer {
  display: flex; height: 100%; overflow: hidden;
  background: var(--color-bg-primary);
}

/* === 左侧文件列表 === */
.log-side {
  width: 232px; flex-shrink: 0;
  /* 极窄窗口下三个分区仍要都能滚到：内部列表各自滚动，外层只作兜底 */
  display: flex; flex-direction: column; overflow-y: auto; overflow-x: hidden;
  background: var(--color-bg-secondary);
  border-right: 1px solid var(--color-border);
}
/* 三个分区（应用日志 / 崩溃记录 / 实时尾随）共用一条标题语言：等高、同色、
   统一上分隔线；不再让 .crash-head / .tail-head 各自带 margin 把侧栏切成五段。 */
.log-side-head {
  display: flex; align-items: center; gap: var(--space-3); flex-shrink: 0;
  padding: 10px var(--space-5) var(--space-3);
  border-top: 1px solid var(--color-border);
  font-size: var(--text-caption); font-weight: 600; letter-spacing: 0.06em;
  color: var(--color-text-caption);
  user-select: none;
}
.log-side-head:first-child { border-top: none; padding-top: var(--space-5); }
/* 导出按钮插在头部之前，原来靠 :first-child 去掉的上边框要显式补一条：
   否则侧栏顶部会凭空多出一条横线，看起来像被切了一刀。 */
.log-bundle { padding: var(--space-4) var(--space-5) 0; display: flex; flex-direction: column; gap: var(--space-2); }
.log-bundle + .log-side-head { border-top: none; padding-top: var(--space-3); }
.log-bundle-btn { width: 100%; justify-content: center; }
.log-profile { padding: var(--space-3) var(--space-5) 0; display: flex; flex-direction: column; gap: var(--space-2); }
.log-profile-hint { color: var(--color-text-caption); font-size: var(--text-caption); }
.log-bundle-link {
  border: none; background: transparent; padding: 0; cursor: pointer;
  color: var(--color-accent-ink); font-size: var(--text-caption); font-family: inherit;
  text-align: left;
}
.log-side-head svg { opacity: 0.75; flex-shrink: 0; }
.crash-head { padding-top: 10px; }
.crash-num {
  margin-left: auto; min-width: 16px; padding: 0 5px;
  border-radius: var(--radius-full); text-align: center;
  font-size: var(--text-2xs); font-weight: 600; font-variant-numeric: tabular-nums;
  background: var(--color-danger-bg); color: var(--color-danger-text);
}
/* 侧栏设置按钮的红点对应到日志页：顶栏按钮说明来源，分组标题标出「新增 N」。
   两者共用同一份快照（进页时取、清空崩溃记录时失效）。 */
.crash-new {
  padding: 0 5px; border-radius: var(--radius-full);
  font-size: var(--text-2xs); font-weight: 600; white-space: nowrap;
  background: var(--color-danger-bg); color: var(--color-danger-ink);
}
.crash-jump {
  color: var(--color-danger-ink);
  background: var(--color-danger-bg);
  border-color: var(--color-danger-border);
}
.crash-jump:hover { color: var(--color-danger-ink); border-color: var(--color-danger); }

.log-file-list {
  flex: 1 1 auto; min-height: 72px;
  overflow-y: auto; padding: 0 var(--space-4) var(--space-4);
}
/* 崩溃 / 尾随列表给固定上限：三个分区始终同屏可见。崩溃记录是侧栏红点的
   落点，不能藏进折叠面板，也不能被主列表挤到需要额外滚动。 */
.crash-list {
  flex: 0 1 auto; min-height: 0; max-height: 140px;
  overflow-y: auto; padding: 0 var(--space-4) var(--space-4);
}

.log-file {
  display: flex; flex-direction: column; gap: 3px;
  width: 100%; padding: 7px 9px; text-align: left;
  background: transparent; color: var(--color-text-primary);
  /* 透明边框占位：选中时才加边框，避免整行高度跳动 */
  border: 1px solid transparent; border-radius: var(--radius-sm);
  cursor: pointer;
  transition: background var(--transition-fast), color var(--transition-fast),
              border-color var(--transition-fast);
}
.log-file:hover { background: var(--color-bg-hover); }
/* 选中用淡底 + 主色文字，不用实心色块：实心在暗色主题下过于抢眼，
   而且会让崩溃徽章失去对比（它只能反色成 inherit）。 */
.log-file.active {
  background: var(--color-accent-bg);
  border-color: var(--color-accent-border);
  color: var(--color-accent-ink);
}
/* 不能用 flex：徽章是行内元素，一旦容器变 flex，后面的文件名会变成匿名 flex item，
   容器的 text-overflow: ellipsis 就不再作用于它，长文件名会直接溢出。 */
.log-file-name {
  display: block;
  font-family: var(--font-mono); font-size: var(--text-sm); line-height: 1.5;
  overflow: hidden; text-overflow: ellipsis; white-space: nowrap;
}
.log-file-meta {
  font-size: var(--text-caption); line-height: 1.4;
  color: var(--color-text-caption); font-variant-numeric: tabular-nums;
}
.log-file.active .log-file-meta { color: var(--color-accent-ink); opacity: 0.7; }

.crash-badge {
  display: inline-block; flex-shrink: 0;
  margin-right: 5px; padding: 0 var(--space-2); border-radius: var(--radius-xs);
  font-family: var(--font-family); font-size: var(--text-2xs); font-weight: 600;
  line-height: 15px; letter-spacing: 0.02em; 
  background: var(--color-bg-tertiary); color: var(--color-text-muted);
}
.crash-badge[data-kind='panic'] { background: var(--color-danger-bg); color: var(--color-danger-text); }
.crash-badge[data-kind='js'] { background: var(--color-warning-bg); color: var(--color-warning-ink); }
.log-file.active .crash-badge { background: transparent; color: inherit; }

.crash-actions { padding: var(--space-4); border-top: 1px solid var(--color-border); flex-shrink: 0; }
.crash-actions .log-btn { width: 100%; justify-content: center; }
.log-empty { padding: var(--space-5) var(--space-3); font-size: var(--text-sm); color: var(--color-text-muted); }

/* === 实时尾随 ===
   状态点刻意做成「呼吸」而不是静态圆点：尾随是一个持续进行的动作，
   静止的小圆点和「已停止」分不出来。暂停时彻底停掉动画——
   还在微微呼吸的话，用户会以为它仍在读。 */
.tail-head { padding-top: 10px; }
.tail-add {
  margin-left: auto; display: inline-flex; align-items: center; justify-content: center;
  width: 20px; height: 20px; padding: 0;
  border: 1px solid var(--color-border); border-radius: var(--radius-sm);
  background: transparent; color: var(--color-text-muted); cursor: pointer;
  transition: color var(--transition-fast), border-color var(--transition-fast);
}
.tail-add:hover { color: var(--color-accent-ink); border-color: var(--color-accent); }

.tail-tab { position: relative; }
/* 名称行让出右侧 20px：关闭按钮是绝对定位的，不占栅格宽度，
   但文字必须提前避让，否则「hover 时按钮盖住文件名尾部」 */
.tail-tab .log-file-name { display: flex; align-items: center; gap: 5px; padding-right: var(--space-7); }
/* ellipsis 必须落在自己的盒子上：flex 容器里的匿名文本不吃 text-overflow */
.tail-name { flex: 1; min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.tail-dot {
  flex-shrink: 0; width: 6px; height: 6px; border-radius: 50%;
  background: var(--color-success); animation: tail-pulse 1.6s ease-in-out infinite;
}
.tail-dot.paused { background: var(--color-text-muted); animation: none; }
@keyframes tail-pulse { 0%, 100% { opacity: 1; } 50% { opacity: 0.25; } }

.tail-x {
  position: absolute; top: 5px; right: 4px;
  display: inline-flex; align-items: center; justify-content: center;
  width: 18px; height: 18px; padding: 0; border-radius: var(--radius-sm);
  background: transparent; color: var(--color-text-muted); border: none; cursor: pointer;
  opacity: 0; transition: opacity var(--transition-fast), color var(--transition-fast);
}
.tail-tab:hover .tail-x { opacity: 1; }
.tail-x:hover { color: var(--color-danger-text); }
/* 键盘可达：只用 :hover 显示关闭按钮的话，键盘用户永远摸不到它 */
.tail-x:focus-visible { opacity: 1; }

.tail-error {
  margin: 0 0 var(--space-4); padding: var(--space-3) 10px;
  border-radius: var(--radius-sm);
  background: var(--color-warning-bg); color: var(--color-warning-ink);
}

/* === 日志占用：主区底部的一行状态条 ===
   原来钉在 232px 侧栏底部做成卡片，和三个文件分区挤在一起把主列表压成一条缝。
   占用是「整个目录」的全局读数，不是某个文件的属性，横排放到主区底部层级更对。 */
.storage-strip {
  display: flex; align-items: center; gap: var(--space-5); flex-wrap: wrap;
  flex-shrink: 0; min-height: 38px;
  padding: var(--space-3) var(--space-5);
  border-top: 1px solid var(--color-border);
  background: var(--color-bg-secondary);
  font-size: var(--text-caption); color: var(--color-text-caption);
}
.storage-head { display: flex; align-items: center; gap: var(--space-3); flex-shrink: 0; }
.storage-title { font-weight: 600; letter-spacing: 0.04em; }
.storage-total {
  font-family: var(--font-mono); font-size: var(--text-sm);
  color: var(--color-text-primary);
}
.storage-bar {
  display: flex; height: 6px; width: 90px; flex-shrink: 0;
  border-radius: var(--radius-full);
  overflow: hidden; background: var(--color-bg-tertiary);
}
.storage-seg { height: 100%; }
.storage-seg--log { background: var(--color-accent); }
.storage-seg--crash { background: var(--color-danger); }
.storage-facts { display: flex; flex-direction: column; gap: var(--space-1); min-width: 0; }
.storage-range { color: var(--color-text-muted); }
.storage-legend { display: flex; gap: 10px; flex-shrink: 0; font-size: var(--text-2xs); }
.lg { display: inline-flex; align-items: center; gap: var(--space-2); color: var(--color-text-muted); }
/* 小色块用 ::before 而不是再画一个元素：这里只需要一个 6px 的点 */
.lg::before {
  content: ''; width: 6px; height: 6px; border-radius: 50%;
}
.lg--log::before { background: var(--color-accent); }
.lg--crash::before { background: var(--color-danger); }
.storage-actions { display: flex; gap: var(--space-3); margin-left: auto; flex-shrink: 0; }
.storage-actions .log-btn { height: 24px; padding: 0 var(--space-4); font-size: var(--text-xs); }
/* 清理回执出现时才占一整行（flex-basis:100%），平时不撑高状态条 */
.storage-msg {
  flex-basis: 100%; padding: 5px 7px;
  border-radius: var(--radius-sm);
  background: var(--color-bg-tertiary);
  font-size: var(--text-xs); color: var(--color-text-secondary);
  word-break: break-all;
}

/* === 右侧日志区 === */
.log-main { flex: 1; display: flex; flex-direction: column; overflow: hidden; min-width: 0; }

/* 上下文行：只回答「现在在看什么」+ 状态提示，不放操作按钮。
   与下一行工具条拆开后，工具条只剩过滤与动作，不再因为按钮增减随机折行。 */
.log-context {
  display: flex; align-items: center; gap: 10px; flex-shrink: 0;
  min-height: 38px; padding: var(--space-3) var(--space-5);
  border-bottom: 1px solid var(--color-border);
  background: var(--color-bg-secondary);
}
.log-context-main { display: flex; align-items: center; gap: var(--space-4); flex: 1 1 auto; min-width: 0; }
.log-context-icon { flex-shrink: 0; color: var(--color-accent-ink); }
.log-context-icon.is-crash { color: var(--color-danger-ink); }
.log-context-name {
  min-width: 0;
  font-family: var(--font-mono); font-size: var(--text-sm); font-weight: 600;
  color: var(--color-text-primary);
  overflow: hidden; text-overflow: ellipsis; white-space: nowrap;
}
.log-context-kind {
  flex-shrink: 0; padding: 1px var(--space-3); border-radius: var(--radius-full);
  font-size: var(--text-caption); color: var(--color-text-caption);
  background: var(--color-bg-tertiary);
}
.log-context-stats { display: flex; align-items: center; gap: var(--space-4); flex-shrink: 0; }

.log-toolbar {
  display: flex; align-items: center; gap: 10px var(--space-5); flex-wrap: wrap;
  padding: 7px var(--space-5); flex-shrink: 0;
  border-bottom: 1px solid var(--color-border);
}
/* 左侧「过滤条件」与右侧「动作」分组：中间留白把它们分开，
   否则七个控件排成一排，找按钮时得逐个读文字。 */
.log-toolbar-left { display: flex; align-items: center; gap: 10px; flex: 1 1 auto; min-width: 0; }
.log-toolbar-right { display: flex; align-items: center; gap: var(--space-4); flex-shrink: 0; margin-left: auto; }
.log-count {
  font-size: var(--text-xs); color: var(--color-text-muted);
  font-variant-numeric: tabular-nums; white-space: nowrap; padding-right: var(--space-1);
}
.log-capped { color: var(--color-warning-ink); }
/* 轮转次数是"日志被换掉过"的信号，用警示色跟普通统计区分开 */
.tail-rotate { color: var(--color-warning-ink); }

/* 级别开关：开着的按钮有淡底，关掉的透明且半透明——状态一眼可辨，
   比原来「都一样、只差 0.3 透明度」清楚 */
.log-levels {
  display: flex; gap: var(--space-1); flex-shrink: 0; padding: var(--space-1);
  border-radius: var(--radius-sm); background: var(--color-bg-secondary);
}
.lv {
  width: 22px; height: 20px; border: none; border-radius: var(--radius-xs);
  background: transparent; cursor: pointer;
  font-family: var(--font-mono); font-size: var(--text-xs); font-weight: 600;
  line-height: 1;
  transition: background var(--transition-fast), opacity var(--transition-fast);
}
.lv:not(.off) { background: var(--color-bg-tertiary); }
.lv.off { opacity: 0.32; }
.lv.I { color: var(--color-log-info); }
.lv.W { color: var(--color-warning-ink); }
.lv.E { color: var(--color-log-error); }
.lv:hover { opacity: 1; }

.log-search {
  display: flex; align-items: center; gap: var(--space-3);
  flex: 1 1 auto; min-width: 120px; max-width: 340px; height: 26px;
  padding: 0 9px;
  color: var(--color-text-muted);
  border: 1px solid var(--color-border); border-radius: var(--radius-sm);
  background: var(--color-bg-secondary);
  transition: border-color var(--transition-fast);
}
.log-search:focus-within { border-color: var(--color-border-focus-soft); }

.log-follow {
  display: flex; align-items: center; gap: 5px; flex-shrink: 0;
  font-size: var(--text-sm); color: var(--color-text-muted);
  cursor: pointer; user-select: none;
  transition: color var(--transition-fast);
}
.log-follow:hover { color: var(--color-text-primary); }
/* 勾选框外观已由 style.css 的全局 input[type=checkbox] 统一绘制，
   这里只保留「跟随」标签自身的排版。原先就地自绘一份，是全局还没统一时的临时做法。 */

.log-btn {
  display: inline-flex; align-items: center; justify-content: center; gap: var(--space-2);
  height: 28px; padding: 0 11px;
  font-family: var(--font-family); font-size: var(--text-sm); white-space: nowrap;
  border: 1px solid var(--color-border); border-radius: var(--radius-sm);
  background: var(--color-bg-secondary); color: var(--color-text-muted);
  cursor: pointer;
  transition: background var(--transition-fast), color var(--transition-fast),
              border-color var(--transition-fast);
}
.log-btn:hover:not(:disabled) { background: var(--color-bg-hover); color: var(--color-text-primary); }
.log-btn:disabled { color: var(--color-text-disabled); cursor: default; }

/* === 日志正文 === */
.log-body {
  flex: 1; overflow-y: auto; overflow-x: hidden;
  padding: var(--space-3) 0 var(--space-5);
  background: var(--color-bg-primary);
  font-family: var(--font-mono); font-size: var(--text-sm); line-height: 1.6;
}
/* 正文顶部「加载更早」：静态日志默认只挂最近 300 行，更早的按需往回翻 */
.log-load-earlier {
  display: block; margin: 0 auto var(--space-4);
  padding: 4px 14px; border-radius: 999px;
  border: 1px solid var(--color-border);
  background: var(--color-bg-secondary); color: var(--color-text-muted);
  font-family: var(--font-family); font-size: var(--text-xs);
  cursor: pointer; transition: color var(--transition-fast), background var(--transition-fast);
}
.log-load-earlier:hover { color: var(--color-text-primary); background: var(--color-bg-tertiary); }
.log-load-earlier:disabled { opacity: 0.5; cursor: default; }

.log-line-row {
  position: relative;
  display: grid;
  /* 每行 3 个子节点（时间戳 / 级别 / 正文 v-html）；行数就是 DOM 数。
     视口外的行跳过布局/绘制，滚动条高度用估计行高撑住。 */
  content-visibility: auto;
  contain-intrinsic-size: auto 20px;
  /* 时间戳列宽按 "2026-10-23 21:06:29.648" 在 11px 等宽下量出，再留一点余量；
     三列共用同一套栅格，栈追踪这类没有前缀的行也自动对齐到正文列。 */
  grid-template-columns: 154px 14px minmax(0, 1fr);
  align-items: start; column-gap: var(--space-4);
  padding: 0 var(--space-5);
  border-left: 2px solid transparent;
  transition: background var(--transition-fast);
  /* 原生选区复制：鼠标从任意位置拖选行文本，Ctrl+C 直接带走 */
  user-select: text;
  cursor: text;
}
.log-line-row:hover { background: var(--color-bg-hover); }
/* 警告/错误在左边缘留色条：滚动时余光就能看到异常位置，
   不用逐行读级别字母 */
.log-line-row.lv-W { border-left-color: var(--color-warning); }
.log-line-row.lv-E { border-left-color: var(--color-log-error); }

.log-ts {
  font-size: var(--text-caption); color: var(--color-text-caption);
  white-space: nowrap; overflow: hidden; text-overflow: ellipsis;
  font-variant-numeric: tabular-nums;
  user-select: text;
}
/* info 是基线，不上色：一旦整屏每行都带颜色，警告和错误就失去信号意义 */
.log-lv { font-size: var(--text-caption); font-weight: 600; text-align: center; color: var(--color-text-caption); }
.lv-W .log-lv { color: var(--color-warning-ink); }
.lv-E .log-lv { color: var(--color-log-error); }

.log-line {
  margin: 0;
  /* anywhere 而不是 break-all：日志里的路径、URL、堆栈符号需要在可断点处换行，
     break-all 会把整个标识符从中间劈开，反而更难读 */
  white-space: pre-wrap; overflow-wrap: anywhere;
  color: var(--color-text-primary);
}
/* 警告只染级别列和左色条，正文保持主色：
   整段黄字读起来比真正的错误还刺眼，反而抢走了「错误」的信号。
   错误行整段染红是刻意的——它就是要打断阅读。 */
.lv-E .log-line { color: var(--color-log-error); }

.log-empty-body { padding: var(--space-11) 0; text-align: center; font-size: var(--text-md); }

/* 崩溃现场头块：把 time/kind/label/message 从「正文堆」里拎出来做成卡片，
   下方堆栈每行才有统一的现场时间与级别上色。否则这些头字段会和堆栈混在一块，
   时间列要么空着要么在「time: ...」这种伪行上重复。 */
.crash-meta {
  margin: var(--space-3) var(--space-5) 10px; padding: 9px var(--space-5);
  border: 1px solid var(--card-border-color);
  border-left: 3px solid var(--color-log-error);
  border-radius: var(--radius-sm);
  background: var(--color-card-bg);
}
.crash-meta[data-kind='js'] { border-left-color: var(--color-warning); }
.crash-meta-head { display: flex; align-items: center; gap: var(--space-4); flex-wrap: wrap; }
.crash-meta-time {
  font-family: var(--font-mono); font-size: var(--text-caption); color: var(--color-text-caption);
  font-variant-numeric: tabular-nums;
}
.crash-meta-label {
  font-size: var(--text-sm); color: var(--color-text-secondary); font-weight: 600;
}
.crash-meta-msg {
  margin-top: 5px;
  font-family: var(--font-mono); font-size: var(--text-sm); line-height: 1.5;
  color: var(--color-text-primary); white-space: pre-wrap; overflow-wrap: anywhere;
}

.log-line :deep(mark) {
  background: var(--color-mark-bg); color: var(--color-mark-text);
  border-radius: var(--radius-xs); padding: 0 1px;
}
</style>
