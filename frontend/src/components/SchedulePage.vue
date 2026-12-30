<script setup lang="ts">
import PageHeader from './PageHeader.vue'
import QdTabs from './QdTabs.vue'
import QdSwitch from './QdSwitch.vue'
import QdSearchBox from './QdSearchBox.vue'
import QdModal from './QdModal.vue'
import { ref, computed, onMounted, onBeforeUnmount, onActivated, onDeactivated, watch, nextTick, type Ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { KEEP_ALIVE } from '../pages/keepAlive'
defineOptions({ name: KEEP_ALIVE.schedule })
import { unwrap } from '../utils/api'
import { getErrorMessage } from '../utils/error'
import { logErr } from '../utils/logger'
import { reportError } from '../utils/reportError'
import { useToast } from '../composables/useToast'
import { writeStored } from '../utils/storage'
import { matchesTextOrPinyin } from '../utils/pinyin'
// 通知中心「点通知 → 落到具体定时任务」：深链目标由 bridge 的 pendingTarget 带过来
import { pendingTarget } from '../composables/bridge'
import {
  CreateScheduledTask, ListScheduledTasks, ListAllItems, UpdateScheduledTask,
  DeleteScheduledTask, SetScheduledTaskEnabled, RunScheduledTaskNowAsync, CancelScheduledRun,
  SetScheduledTaskSort, GetAllScheduleRuns, SetAllScheduledTasksEnabled,
  DuplicateScheduledTask, GetScheduleStats,
} from '../../bindings/quickdock/services/appservice'
import type { ScheduledTask } from '../../bindings/quickdock/internal/db/models'
import type { CollectionItem } from '../types'
import { ITEM_TYPE } from '../constants/itemTypes'
import SceneItemPicker from './SceneItemPicker.vue'
import EmptyState from './EmptyState.vue'
import { ListScripts } from '../../bindings/quickdock/services/script/scriptservice'
import UnifiedCalendar from './UnifiedCalendar.vue'

import { Events } from '@wailsio/runtime'
import ConfirmDialog from './ConfirmDialog.vue'
import ScheduleRunHistoryDialog from './ScheduleRunHistoryDialog.vue'
// 「打开软件」的目标输入复用应用选择器：支持手输自定义路径 / 浏览文件 / 系统扫描的已装应用
import AppTargetPicker from './AppTargetPicker.vue'
import PathTargetPicker from './PathTargetPicker.vue'
import QdBarChart from './charts/QdBarChart.vue'
import {
  Plus, Play, Pause, Pencil, Trash2, AlarmClock, AppWindow, FolderOpen,
  Globe, TerminalSquare, Zap, CheckCircle2, XCircle, History,
  Search, LoaderCircle, GripVertical, Bell, BarChart3, FolderSearch, Bot, MessagesSquare, CalendarDays,
  FileCode2, ChevronDown, Copy,
} from '@lucide/vue'

const { t, locale } = useI18n()
const toast = useToast()

// 视图 tab：列表 / 统一日历。日历作为本页的一个 tab，不占侧栏导航项（铁律 6）。
// 偏好落 localStorage，与其他页的视图选择保持同一口径。
const SCHED_VIEW_KEY = 'qd.schedule.viewMode'
function readSchedView(): 'list' | 'calendar' | 'stats' {
  try {
    const v = localStorage.getItem(SCHED_VIEW_KEY)
    if (v === 'list' || v === 'calendar' || v === 'stats') return v
  } catch {
    /* 存储被禁用时回落默认 */
  }
  return 'list'
}
const viewMode = ref<'list' | 'calendar' | 'stats'>(readSchedView())
watch(viewMode, (v) => writeStored(SCHED_VIEW_KEY, v))
// 日历自带一份数据（它同时拉待办与定时任务），本页 refresh 触不到它：
// 新建/保存后要显式让它重拉，否则日历上刚建的任务不出现。
const calendarRef = ref<InstanceType<typeof UnifiedCalendar> | null>(null)

const tasks = ref<ScheduledTask[]>([])
const loading = ref(false)
const error = ref('')
// 弹窗内的校验/保存错误：不能复用 error——它渲染在页面里，弹窗盖着完全看不见，
// 用户只看到「点保存没反应」。
const formErr = ref('')

// ---- 动作类型元信息 ----
const ACTIONS = ['app', 'dir', 'url', 'command', 'script', 'http', 'ai'] as const
const actionIcon: Record<string, unknown> = {
  app: AppWindow, dir: FolderOpen, url: Globe, command: TerminalSquare, script: FileCode2, http: Zap, ai: Bot,
}
function actionLabel(a: string) { return t('sched_action_' + a) }

// ---- 调度类型 ----
// monthly 以前后端有分支、前端没入口，且「每月几号」是创建日隐式决定的；
// 现在 dayOfMonth 显式可选（含月末），并补上标准 5 段 cron。
const KINDS = ['once', 'interval', 'daily', 'weekly', 'monthly', 'cron'] as const
// 常用表达式做成可点选的预设：五段语法不常用的人记不住，空输入框最容易
// 直接填一个四段或六段表达式然后被后端拒绝。
const CRON_PRESETS = ['*/5 * * * *', '0 9 * * 1-5', '0 0 1 * *', '0 2 * * 0'] as const
// 两组分段选择的数据；图标是内容不是皮肤，用 #tab 插槽放。
const actionTabs = computed(() => ACTIONS.map((a) => ({ id: a as string, label: actionLabel(a) })))
const kindTabs = computed(() => KINDS.map((k) => ({ id: k as string, label: t('sched_kind_' + k) })))
const iconOf = (id: string) => actionIcon[id]
const MONTH_DAYS = Array.from({ length: 31 }, (_, i) => i + 1)
// 周一为首列展示；v 使用 JS 星期编号（0=周日..6=周六）
const WEEKDAYS = computed(() => {
  const zh = ['一', '二', '三', '四', '五', '六', '日']
  const en = ['Mo', 'Tu', 'We', 'Th', 'Fr', 'Sa', 'Su']
  const labels = locale.value === 'en-US' ? en : zh
  return [1, 2, 3, 4, 5, 6, 0].map((v, i) => ({ v, l: labels[i] }))
})

// 目标输入框的标签/占位随动作变化
function targetLabel(a: string) { return t('sched_target_' + a) }
function targetPlaceholder(a: string) {
  switch (a) {
    case 'app': return 'C:\\Program Files\\App\\app.exe'
    case 'dir': return 'D:\\project\\quickdock'
    case 'url': return 'https://example.com'
    case 'command': return 'ping -n 1 example.com'
    case 'script': return t('sched_script_ph')
    case 'http': return 'https://api.example.com/webhook'
    case 'ai': return t('sched_ai_prompt_ph')
  }
  return ''
}

// ---- 脚本任务（action='script'）----
// target 存脚本 id：改脚本不用改任务。下拉里只给「有名字的东西」，
// 绝不让用户手填 id——填错了要等到下次到点才报错。
const scriptOptions = ref<{ id: string; name: string; lang: string }[]>([])
async function loadScriptOptions() {
  try {
    const list = unwrap<{ id: string; name: string; lang: string }[]>(await ListScripts()) || []
    scriptOptions.value = list.map(s => ({ id: s.id, name: s.name, lang: s.lang }))
  } catch (e) {
    // 脚本服务没就绪时任务表单仍可用，只是没有可选脚本；留日志方便定位绑定缺失。
    scriptOptions.value = []
    logErr('schedule.loadScriptOptions', e)
  }
}
function scriptName(id: string) {
  return scriptOptions.value.find(s => s.id === id)?.name || ''
}

// ---- 展示辅助 ----

function scheduleDesc(t0: ScheduledTask): string {
  // 重试次数拼在描述末尾：它改变了「失败了会怎样」的语义，属于该一眼看到的信息，
  // 不该只藏在编辑弹窗里。不重试（0）时不加，避免每条任务都拖一条尾巴。
  const retry = t0.retryCount ? ' · ' + t('sched_retry_short', { n: t0.retryCount }) : ''
  switch (t0.scheduleKind) {
    case 'once': return t('sched_kind_once') + (t0.runAt ? ' · ' + t0.runAt.slice(5, 16) : '')
    case 'interval': return t('sched_kind_interval') + ' · ' + humanInterval(t0.intervalSec) + retry
    case 'daily': return t('sched_kind_daily') + ' · ' + (t0.timeOfDay || '') + retry
    case 'weekly': return t('sched_kind_weekly') + ' · ' + weekdayText(t0.weekdays) + ' ' + (t0.timeOfDay || '') + retry
    case 'monthly': return t('sched_kind_monthly') + ' · ' + monthDayText(t0.dayOfMonth) + ' ' + (t0.timeOfDay || '') + retry
    case 'cron': return t('sched_kind_cron') + ' · ' + (t0.cronExpr || '') + retry
  }
  return ''
}
// dayOfMonth: -1=月末，0=老数据（创建日口径），1..31=指定日
function monthDayText(n: number): string {
  if (n === -1) return t('sched_month_day_last')
  if (!n) return t('sched_month_day_auto')
  return t('sched_month_day_n', { n })
}
function humanInterval(sec: number): string {
  const [v, u] = splitInterval(sec)
  return v + ' ' + t('sched_unit_' + u)
}
function weekdayText(csv: string): string {
  if (!csv) return ''
  return csv.split(',').filter(Boolean).map(n => {
    const w = WEEKDAYS.value.find(x => x.v === Number(n))
    return w ? w.l : ''
  }).join('')
}

// ---- 加载 ----
async function refresh() {
  loading.value = true
  error.value = ''
  try {
    const list = unwrap<ScheduledTask[]>(await ListScheduledTasks()) ?? []
    // action='todo' 是「待办重复」在调度层的内部实现，入口与展示都在待办页。
    // 让它混进本页的代价：图标找不到、文案显示原始 key，而且一编辑保存就被后端
    // 以「未知的动作类型: todo」拒绝——看起来就像本页坏了。
    tasks.value = list.filter(x => x.action !== 'todo')
  } catch (e) {
    error.value = getErrorMessage(e)
  } finally {
    loading.value = false
  }
  // 统计与列表解耦：拉历史失败不该让整页报错，也不阻塞列表渲染
  void loadRuns()
}

// ---- 运行统计（近 7 天）----
// 单任务历史只能回答「这条最近怎么样」，看不到「过去一周一共失败了几次」。
// 一次拉全量（上限 1000 条，后端按任务保留 500 条）在前端按天聚合。
interface RunItem {
  id: string; taskId: string; taskName: string; runAt: string
  status: string; result: string; durationMs: number; createdTs: number
}
const runs = ref<RunItem[]>([])
// 拉历史失败时统计条会显示全 0，与「真没跑过」无法区分——记下失败态给明确提示。
const runsFailed = ref(false)
async function loadRuns() {
  runsFailed.value = false
  try {
    runs.value = unwrap<RunItem[]>(await GetAllScheduleRuns(1000)) ?? []
  } catch (e) {
    // 统计失败不影响主列表，但要让用户知道数字不可信，而不是当成「0 次运行」
    runsFailed.value = true
    logErr('schedule.loadRuns', e)
  }
}
const stats = computed(() => {
  const days: { date: string; total: number; fail: number; dur: number; durN: number }[] = []
  const today = new Date(); today.setHours(0, 0, 0, 0)
  for (let i = 6; i >= 0; i--) {
    const d = new Date(today); d.setDate(d.getDate() - i)
    days.push({
      date: `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, '0')}-${String(d.getDate()).padStart(2, '0')}`,
      total: 0, fail: 0, dur: 0, durN: 0,
    })
  }
  const idx = new Map(days.map((x, i) => [x.date, i]))
  let total = 0, fail = 0
  for (const r of runs.value) {
    // skipped 不是一次执行（关机错过 / 未到生效时间 / 已过有效期），
    // 留痕归运行历史，但不该把「近 7 天成功率」拉低——那会让人以为任务坏了。
    if (r.status === 'skipped') continue
    const i = idx.get((r.runAt || '').slice(0, 10))
    if (i === undefined) continue
    days[i].total++
    total++
    if (r.durationMs > 0) { days[i].dur += r.durationMs; days[i].durN++ }
    if (r.status === 'fail') { days[i].fail++; fail++ }
  }
  return { days, total, fail, rate: total ? Math.round((fail / total) * 100) : 0 }
})
/** 近 7 天成功/失败配色：有失败的那天整根染 danger，其余 accent。归一交给图形库。 */
const weekChart = computed(() => ({
  labels: stats.value.days.map((d) => dayLabel(d.date)),
  values: stats.value.days.map((d) => d.total),
  pointColors: stats.value.days.map((d) => (d.fail > 0 ? 'danger' as const : 'accent' as const)),
}))
const weekChartSeries = computed(() => [{
  name: t('chartDailyUsage'),
  values: weekChart.value.values,
  pointColors: weekChart.value.pointColors,
}])
function weekTooltipExtra(index: number): string {
  const d = stats.value.days[index]
  if (!d) return ''
  // 只报「几次失败 / 平均多久」不够定位——补上执行次数，才能判断这根柱子是不是
  // 一条每 5 分钟跑一次的任务刷出来的。
  const rows = [
    `<div>${t('sched_stats_runs_n', { n: d.total })}</div>`,
    `<div>${t('sched_stats_fail', { n: d.fail })}</div>`,
  ]
  if (d.durN) rows.push(`<div>${t('sched_stats_avg_dur', { ms: Math.round(d.dur / d.durN) })}</div>`)
  return rows.join('')
}
/** 轴标签只放得下 MM-DD，悬停时把完整年月日补回 tooltip 标题 */
function weekTooltipTitle(index: number): string {
  return stats.value.days[index]?.date || ''
}
function dayLabel(ds: string): string {
  return ds.slice(5) // MM-DD，tooltip 用
}

// ---- 搜索与筛选 ----
// 任务攒到十几条之后，「找那个每 5 分钟拉的」只能靠肉眼扫列表，
// 而每条又有 name/target 两段可搜文本、四种状态 —— 这两样都补上。
const query = ref('')
const statusFilter = ref<'all' | 'fail' | 'on' | 'off'>('all')

const STATUS_FILTERS = computed(() => [
  { v: 'all' as const, l: t('sched_filter_all') },
  { v: 'fail' as const, l: t('sched_filter_fail') },
  { v: 'on' as const, l: t('sched_filter_on') },
  { v: 'off' as const, l: t('sched_filter_off') },
])

const filteredTasks = computed(() => {
  const q = query.value.trim()
  return tasks.value.filter((x) => {
    if (statusFilter.value === 'fail' && x.lastStatus !== 'fail') return false
    if (statusFilter.value === 'on' && !x.enabled) return false
    if (statusFilter.value === 'off' && x.enabled) return false
    if (!q) return true
    // 与待办/笔记/侧栏同口径：原文包含或拼音命中（名称、目标都参与）
    return matchesTextOrPinyin([x.name, x.target], q, 'sched:' + x.id)
  })
})

/** 有筛选时禁用拖拽：此时列表是任务全集的子集，拖出来的顺序没法映射回全量 sort。 */
const canDrag = computed(() => !query.value.trim() && statusFilter.value === 'all')

// ---- 倒计时 ----
// next_run 是后端算好的绝对时间（'YYYY-MM-DD HH:MM:SS' 本地时区），前端只做差。
// 30 秒一跳：够看清「还有几分钟」，又不至于像秒表那样整页重渲染。
const nowTs = ref(Date.now())
// 本页在 KeepAlive 白名单里：切走只触发 onDeactivated，不卸载，原来挂在
// onBeforeUnmount 上的清理不会执行 → 倒计时定时器会在后台一直跑。
// 按 MonitorPage / PluginManagerPage 的范式做成幂等启停。
let tickTimer: ReturnType<typeof setInterval> | null = null
function startTick() {
  if (tickTimer !== null) return
  nowTs.value = Date.now() // 切回来先校准一次，别让「还有 3 分钟」停在离开那一刻
  tickTimer = setInterval(() => { nowTs.value = Date.now() }, 30_000)
}
function stopTick() {
  if (tickTimer !== null) { clearInterval(tickTimer); tickTimer = null }
}
onBeforeUnmount(stopTick)

function parseLocal(s: string): number {
  if (!s) return 0
  // 'YYYY-MM-DD HH:MM:SS' → 'YYYY-MM-DDTHH:MM:SS'（WebView2 与各浏览器都按本地时区解）
  const ms = Date.parse(s.replace(' ', 'T'))
  return Number.isFinite(ms) ? ms : 0
}

/** 超过一周就不再报「400 天前 / 400 天后」：这个量级的天数没人能换算，
 *  直接给日期更有用。今年省略年份，跨年才带 YYYY。 */
function absDate(ms: number): string {
  const d = new Date(ms)
  const pad = (n: number) => String(n).padStart(2, '0')
  const md = `${pad(d.getMonth() + 1)}-${pad(d.getDate())}`
  return d.getFullYear() === new Date(nowTs.value).getFullYear() ? md : `${d.getFullYear()}-${md}`
}

/** 返回「还有 X」这类相对时间；已到期返回空串（由调用方显示「即将执行」）。 */
function leftText(task: ScheduledTask): string {
  const ts = parseLocal(task.nextRun)
  if (!ts) return ''
  const diff = ts - nowTs.value
  if (diff <= 0) return t('sched_due_now')
  const sec = Math.round(diff / 1000)
  if (sec < 60) return t('sched_left_sec', { n: sec })
  const min = Math.round(sec / 60)
  if (min < 60) return t('sched_left_min', { n: min })
  const hour = Math.floor(min / 60)
  if (hour < 24) return t('sched_left_hr', { n: hour })
  const day = Math.round(hour / 24)
  if (day <= 7) return t('sched_left_day', { n: day })
  return absDate(ts)
}

/** 「2 小时前」：上次执行结果旁边必须带时间，否则「✅ 已完成」永远像刚刚完成的。 */
function agoText(when: string): string {
  const ts = parseLocal(when)
  if (!ts) return ''
  const diff = nowTs.value - ts
  if (diff < 60_000) return t('sched_ago_just')
  const min = Math.round(diff / 60_000)
  if (min < 60) return t('sched_ago_min', { n: min })
  const hr = Math.floor(min / 60)
  if (hr < 24) return t('sched_ago_hr', { n: hr })
  const day = Math.round(hr / 24)
  if (day <= 7) return t('sched_ago_day', { n: day })
  return absDate(ts)
}

// ---- 拖拽排序 ----
// db 早有 sort 列，列表也按 sort ASC 排，但一直没有任何 UI 能写它 ——
// 加了任务就只能按创建时间排。拖拽走 SetScheduledTaskSort（只改 sort 列），
// 不经过 UpdateScheduledTask，所以不会重算 next_run。
const dragId = ref('')
const dragOverId = ref('')

function onDragStart(e: DragEvent, task: ScheduledTask) {
  if (!canDrag.value) return
  dragId.value = task.id
  e.dataTransfer?.setData('text/plain', task.id)
  if (e.dataTransfer) e.dataTransfer.effectAllowed = 'move'
}

function onDragOver(task: ScheduledTask) {
  if (!dragId.value || dragId.value === task.id) return
  dragOverId.value = task.id
}

async function onDrop(task: ScheduledTask) {
  const from = dragId.value
  dragId.value = ''
  dragOverId.value = ''
  if (!from || from === task.id) return
  const list = [...filteredTasks.value]
  const fi = list.findIndex((x) => x.id === from)
  const ti = list.findIndex((x) => x.id === task.id)
  if (fi < 0 || ti < 0) return
  const [moved] = list.splice(fi, 1)
  list.splice(ti, 0, moved)
  // 乐观更新：先改本地顺序，失败再拉回来（不然要等 N 次 IPC 才看到变化）
  tasks.value = list
  try {
    // 步长 10：以后要在中间插一条，改一个数就够，不用整段重排。
    for (let i = 0; i < list.length; i++) {
      if ((list[i].sort || 0) === i * 10) continue
      await unwrap(await SetScheduledTaskSort(list[i].id, i * 10))
      list[i].sort = i * 10
    }
  } catch (e) {
    error.value = getErrorMessage(e)
    reportError(e, 'SchedulePage.onDrop', { fallback: t('schedSortFailed') })
    await refresh()
  }
}

function onDragEnd() {
  dragId.value = ''
  dragOverId.value = ''
}

// ---- 表单模型（新增 / 编辑共用） ----
const showModal = ref(false)
const showPicker = ref(false)        // 「从场景/集合选择项目」弹层
const editingId = ref('')            // '' = 新增
const modalTitle = computed(() => editingId.value ? t('sched_edit') : t('sched_add'))

const fName = ref('')
const fAction = ref<string>('app')
const fTarget = ref('')
const fWorkingDir = ref('')
const fHttpMethod = ref('GET')
const fHttpHeaders = ref('')
const fHttpBody = ref('')
const fKind = ref<string>('once')
const fRunAt = ref('')               // datetime-local
const fIntervalVal = ref(5)           // 数值，配合 fIntervalUnit 换算成秒
const fIntervalUnit = ref<'sec' | 'min' | 'hour' | 'day'>('min')
const fTimeOfDay = ref('09:00')
const fWeekdays = ref<number[]>([1, 2, 3, 4, 5])
const fCron = ref('0 9 * * 1-5')
const fDayOfMonth = ref(new Date().getDate())
const fEnabled = ref(true)
const fNotify = ref(true)
// 通知渠道：与后端 notify_channels 的 system/webhook 一一对应。
// 是「总开关 + 分渠道」不是三选一：fNotify 关掉时两个渠道都不发。
const fNotifySystem = ref(true)
const fNotifyWebhook = ref(true)
// 失败重试次数（0 = 不重试）。只在定时任务上有意义，once 任务后端会归零。
const fRetry = ref(0)
// action='ai' 的执行权限 / 有效期 / 通知策略：老任务没有这些字段，编辑时按默认值回填
const fAIMode = ref('chat')
const fValidFrom = ref('')        // datetime-local
const fValidUntil = ref('')       // datetime-local
const fNotifyPolicy = ref('always')

function toInput(s: string): string { return s ? s.replace(' ', 'T') : '' }
function fromInput(s: string): string { return s ? s.replace('T', ' ') : '' }

/** 一次性任务的时间必须完整到分钟。半截值（'YYYY-MM-DDT'）后端解析失败只会回
 *  「执行时间已过」，看起来像刚填的时间莫名过期——前端先按格式挡住。 */
const RUNAT_RE = /^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}/
function runAtComplete(s: string): boolean { return RUNAT_RE.test(s) }

// 三个时间字段仍以单一字符串为源（YYYY-MM-DDTHH:MM:SS），拆成 date + time 两个原生框
// 只是输入方式；buildPayload / openEdit / 有效期比较的口径都不变。
// 原生 datetime-local 在中文 WebView 下占位符是 "yyyy/mm/日 --:--:--"，改 CSS 改不掉，
// 拆开后 date 框只显示 yyyy-mm-dd、time 框只显示 --:--，不再中英混排。
function todayStr(): string {
  const d = new Date()
  const pad = (n: number) => String(n).padStart(2, '0')
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}`
}
/** 下一个整点或半点：一次性任务默认是「最近的将来」，填过去时刻必被后端拒。 */
function nextRunSlot(): string {
  const d = new Date()
  d.setSeconds(0, 0)
  const m = d.getMinutes()
  if (m < 30) d.setMinutes(30)
  else { d.setMinutes(0); d.setHours(d.getHours() + 1) }
  const pad = (n: number) => String(n).padStart(2, '0')
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}T${pad(d.getHours())}:${pad(d.getMinutes())}:00`
}
function splitDateTime(source: Ref<string>) {
  const date = computed({
    get: () => source.value.slice(0, 10),
    set: (d: string) => {
      // 只选日期时补一个默认时间，避免拼出 'YYYY-MM-DDT' 这种半截值交给后端
      source.value = d ? `${d}T${source.value.slice(11) || '09:00:00'}` : ''
    },
  })
  const time = computed({
    get: () => source.value.slice(11),
    set: (t: string) => {
      // 清空时间就整串清空，别拼出 'YYYY-MM-DDT' 这种半截值：后端解析失败
      // 只会统一报「执行时间已过」，用户会以为自己填的是将来时间却被拒。
      if (!t) { source.value = ''; return }
      // 用户先填了时间、日期还空着时补今天，别把时间丢掉
      source.value = `${source.value.slice(0, 10) || todayStr()}T${t}`
    },
  })
  return { date, time }
}
const runAtParts = splitDateTime(fRunAt)
const validFromParts = splitDateTime(fValidFrom)
const validUntilParts = splitDateTime(fValidUntil)

/** 机器人 Webhook 是全局配置，跳设置页去改（本页不重复实现一份表单）。 */
function openNotifySettings() {
  try { Events.Emit('app:open-settings', 'notify') } catch { /* 事件通道未就绪时静默，不阻塞新建任务 */ }
}

// 从场景/集合/项目选择器中选中的项目，固化进任务的 target + action：
// 定时任务执行时只需 action+target（executeTask 对 app/dir/url 走 ShellOpen、
// command 走命令执行），不保留对 item 的引用 —— 避免 item 被改/删后任务悬空，也无需后端感知场景概念。
// 文件类型没有对应动作，映射到 'app' 同样经 ShellOpen 打开（系统关联打开文件）。
function mapItemTypeToAction(item: CollectionItem): string {
  const ty = item.type || ''
  if (ty.includes(ITEM_TYPE.CMD)) return 'command'
  if (ty.includes(ITEM_TYPE.URL) || ty.includes(ITEM_TYPE.LINK)) return 'url'
  if (ty.includes(ITEM_TYPE.DIR)) return 'dir'
  return 'app'
}
function onPickItem(item: CollectionItem) {
  fTarget.value = item.value || ''
  fAction.value = mapItemTypeToAction(item)
  fWorkingDir.value = item.workingDirectory || ''
  showPicker.value = false
}

function openCreate() {
  formErr.value = ''
  editingId.value = ''
  fName.value = ''
  fAction.value = 'app'
  fTarget.value = ''
  fWorkingDir.value = ''
  fHttpMethod.value = 'GET'
  fHttpHeaders.value = ''
  fHttpBody.value = ''
  fKind.value = 'once'
  // 默认「最近的将来」整点/半点：写死今天 09:00 的话，下午新建必被后端以「执行时间已过」拒掉。
  fRunAt.value = nextRunSlot()
  fIntervalVal.value = 5
  fIntervalUnit.value = 'min'
  fTimeOfDay.value = '09:00'
  fWeekdays.value = [1, 2, 3, 4, 5]
  fCron.value = '0 9 * * 1-5'
  fDayOfMonth.value = new Date().getDate()
  fEnabled.value = true
  fNotify.value = true
  fNotifySystem.value = true
  fNotifyWebhook.value = true
  fRetry.value = 0
  fAIMode.value = 'chat'
  fValidFrom.value = ''
  fValidUntil.value = ''
  fNotifyPolicy.value = 'always'
  showModal.value = true
}

function openEdit(t0: ScheduledTask) {
  formErr.value = ''
  editingId.value = t0.id
  fName.value = t0.name
  fAction.value = t0.action
  fTarget.value = t0.target
  fWorkingDir.value = t0.workingDir
  fHttpMethod.value = t0.httpMethod || 'GET'
  fHttpHeaders.value = t0.httpHeaders
  fHttpBody.value = t0.httpBody
  fKind.value = t0.scheduleKind
  fRunAt.value = toInput(t0.runAt)
  // 反解间隔：优先落到能整除的最大单位，避免 86400 秒显示成 86400
  const [v, u] = splitInterval(t0.intervalSec || 1800)
  fIntervalVal.value = v
  fIntervalUnit.value = u
  fTimeOfDay.value = (t0.timeOfDay || '09:00').slice(0, 5)
  fWeekdays.value = t0.weekdays ? t0.weekdays.split(',').filter(Boolean).map(Number) : []
  fCron.value = t0.cronExpr || '0 9 * * 1-5'
  // 老 monthly 任务没有存日号（0）：从 next_run 里取回「本来该跑的那天」，
  // 否则一编辑保存就悄悄改成今天。取不到才退回今天的日号。
  const legacyDay = Number((t0.nextRun || '').slice(8, 10))
  fDayOfMonth.value = t0.dayOfMonth || (legacyDay >= 1 && legacyDay <= 31 ? legacyDay : new Date().getDate())
  fEnabled.value = t0.enabled
  fNotify.value = t0.notify
  // 空值视为「两个都要」，与 db 层归一化同口径
  const chans = t0.notifyChannels || 'system,webhook'
  fNotifySystem.value = chans.includes('system')
  fNotifyWebhook.value = chans.includes('webhook')
  fRetry.value = t0.retryCount || 0
  fAIMode.value = t0.aiMode || 'chat'
  fValidFrom.value = toInput(t0.validFrom)
  fValidUntil.value = toInput(t0.validUntil)
  fNotifyPolicy.value = t0.notifyPolicy || 'always'
  showModal.value = true
}

function toggleWeekday(v: number) {
  const i = fWeekdays.value.indexOf(v)
  if (i >= 0) fWeekdays.value.splice(i, 1)
  else fWeekdays.value.push(v)
}

const INTERVAL_UNITS = [
  { v: 'sec', mul: 1, min: 5 },
  { v: 'min', mul: 60, min: 1 },
  { v: 'hour', mul: 3600, min: 1 },
  { v: 'day', mul: 86400, min: 1 },
] as const

// splitInterval 把秒拆成 (数值, 单位)：优先取能整除的最大单位
function splitInterval(sec: number): [number, 'sec' | 'min' | 'hour' | 'day'] {
  const s = Math.max(5, Math.floor(sec || 300))
  for (let i = INTERVAL_UNITS.length - 1; i >= 0; i--) {
    const u = INTERVAL_UNITS[i]
    if (s % u.mul === 0) return [s / u.mul, u.v]
  }
  return [s, 'sec']
}

function unitMeta() {
  return INTERVAL_UNITS.find(u => u.v === fIntervalUnit.value) ?? INTERVAL_UNITS[0]
}

function intervalVal(): number {
  const n = Math.floor(fIntervalVal.value || 1)
  const u = unitMeta()
  return Math.max(5, n * u.mul)
}

function buildChannels(): string {
  if (!fNotify.value) return 'system,webhook' // 总开关关着，渠道值无所谓，保持满值不误导
  const picked = [fNotifySystem.value ? 'system' : '', fNotifyWebhook.value ? 'webhook' : ''].filter(Boolean)
  return picked.length ? picked.join(',') : 'system'
}

function buildPayload(): ScheduledTask {
  return {
    id: editingId.value,
    name: fName.value.trim(),
    action: fAction.value,
    target: fTarget.value.trim(),
    workingDir: fWorkingDir.value.trim(),
    httpMethod: fHttpMethod.value,
    httpHeaders: fHttpHeaders.value,
    httpBody: fHttpBody.value,
    scheduleKind: fKind.value,
    runAt: fromInput(fRunAt.value),
    intervalSec: intervalVal(),
    timeOfDay: fKind.value === 'daily' || fKind.value === 'weekly' || fKind.value === 'monthly' ? fTimeOfDay.value + ':00' : '',
    weekdays: fKind.value === 'weekly' ? [...fWeekdays.value].sort((a, b) => a - b).join(',') : '',
    cronExpr: fKind.value === 'cron' ? fCron.value.trim() : '',
    dayOfMonth: fKind.value === 'monthly' ? Number(fDayOfMonth.value) : 0,
    enabled: fEnabled.value,
    notify: fNotify.value,
    // 开了通知却一个渠道都没勾，等于「静默不通知」——这种组合用户多半是误操作，
    // 兜底成系统通知（本机一定能送达到），而不是让后端归一成"两个都要"往上推机器人。
    notifyChannels: buildChannels(),
    // once 任务没有「下一次调度」，重试次数无意义：后端会归零，这里也置 0，
    // 免得切回其他调度类型时又冒出一个用户没设过的数字。
    retryCount: fKind.value === 'once' ? 0 : fRetry.value,
    aiMode: fAIMode.value,
    // 会话作用域目前只有一种：每次执行追加到任务那条会话（后端也会强制归一）。
    aiScope: 'continue',
    validFrom: fromInput(fValidFrom.value),
    validUntil: fromInput(fValidUntil.value),
    notifyPolicy: fNotifyPolicy.value,
    nextRun: '', lastRun: '', lastStatus: '', lastResult: '', sort: 0, createdAt: '',
  } as ScheduledTask
}

const saving = ref(false)
async function save() {
  const p = buildPayload()
  formErr.value = ''
  if (!p.name) { formErr.value = t('sched_err_name'); return }
  if (!p.target) { formErr.value = t('sched_err_target'); return }
  // 一次性任务：日期或时间任一处为空、或拼出来不是完整时刻，都直接拦下。
  // 之前只判非空，半截值漏到后端被解析失败，统一回「执行时间已过」，方向完全误导。
  if (p.scheduleKind === 'once' && !runAtComplete(fRunAt.value)) {
    formErr.value = t('sched_err_runat'); return
  }
  if (p.scheduleKind === 'weekly' && !p.weekdays) { formErr.value = t('sched_err_weekday'); return }
  // 完整语法交给后端校验（前端只挡空值）：两边各写一份解析器迟早会不一致。
  if (p.scheduleKind === 'cron' && !p.cronExpr) { formErr.value = t('sched_err_cron'); return }
  // 有效期两端都填了才比较：datetime-local 经 fromInput 后同为 'YYYY-MM-DD HH:MM(:SS)'，字符串序即时间序
  if (p.validFrom && p.validUntil && p.validUntil <= p.validFrom) {
    formErr.value = t('sched_err_valid_range'); return
  }
  saving.value = true
  try {
    if (editingId.value) {
      await unwrap(await UpdateScheduledTask(p))
    } else {
      await unwrap(await CreateScheduledTask(p))
    }
    showModal.value = false
    await refresh()
    if (viewMode.value === 'calendar') void calendarRef.value?.reload()
    toast.success(t('schedSaveOk'))
  } catch (e) {
    formErr.value = getErrorMessage(e)
    reportError(e, 'SchedulePage.save', { fallback: t('schedSaveFailed') })
  } finally {
    saving.value = false
  }
}

async function toggleEnabled(t0: ScheduledTask) {
  try {
    await unwrap(await SetScheduledTaskEnabled(t0.id, !t0.enabled))
    await refresh()
    toast.success(t('schedToggled'))
  } catch (e) {
    error.value = getErrorMessage(e)
    reportError(e, 'SchedulePage.toggleEnabled', { fallback: t('schedToggleFailed') })
  }
}

// ---- 批量启停 ----
// 临时全停（会议投屏等）不该一条条点。后端只处理普通任务，待办派生任务不受影响。
const bulkBusy = ref(false)
// 按钮语义看「是否还有启用任务」，不是 every(enabled)：混合启用态下 every() 为 false，
// 页头会显示「恢复所有」，想全停反而得先恢复再暂停。只要有一条启用就显示「暂停所有」，
// 点击目标是全停；只有全停（hasEnabled=false）时才「恢复所有」。
const hasEnabled = computed(() => tasks.value.some(x => x.enabled))
async function toggleAllEnabled() {
  bulkBusy.value = true
  error.value = ''
  try {
    await unwrap(await SetAllScheduledTasksEnabled(!hasEnabled.value))
    await refresh()
    toast.success(t('schedToggled'))
  } catch (e) {
    error.value = getErrorMessage(e)
    reportError(e, 'SchedulePage.toggleAllEnabled', { fallback: t('schedBulkToggleFailed') })
  } finally {
    bulkBusy.value = false
  }
}

const runningId = ref('')
const runningTask = computed(() => tasks.value.find(x => x.id === runningId.value) || null)
// 后台执行状态：runningId 靠 schedule:run-updated 事件清除（不再是同步 await）。
// runProgress 显示最近一步（命令/HTTP 只有 start + 收尾，AI 会推更多工具步骤）。
const runNotice = ref('')
const runProgress = ref('')
const cancelingId = ref('')
// 收尾只靠 schedule:run-updated 事件：后端重启或事件通道没建起来时它不会来，
// 「运行」按钮就永久禁用。到点强制收尾，真实状态以运行历史为准。
let runGuardTimer: number | null = null
function armRunGuard() {
  if (runGuardTimer) clearTimeout(runGuardTimer)
  runGuardTimer = window.setTimeout(() => { finishRun() }, 30 * 60 * 1000)
}
async function runNow(t0: ScheduledTask) {
  error.value = ''
  runNotice.value = ''
  runProgress.value = ''
  try {
    // 异步 binding 立即返回：不再把 RPC 挂满 30 秒，进度靠事件推。
    const r = await RunScheduledTaskNowAsync(t0.id)
    if (r && r.code !== 0) {
      error.value = r.msg
      reportError(new Error(r.msg), 'SchedulePage.runNow', { fallback: t('schedRunFailed') })
      return
    }
    runningId.value = t0.id
    armRunGuard()
    runNotice.value = t('sched_run_started', { name: t0.name })
    runProgress.value = t('sched_run_progress_start')
    toast.success(t('sched_run_progress_start'))
  } catch (e) {
    error.value = getErrorMessage(e)
    reportError(e, 'SchedulePage.runNow', { fallback: t('schedRunFailed') })
  }
}
async function cancelRun() {
  if (!runningId.value || cancelingId.value) return
  cancelingId.value = runningId.value
  try {
    const r = await CancelScheduledRun(runningId.value)
    if (r && r.code !== 0) {
      error.value = r.msg
      reportError(new Error(r.msg), 'SchedulePage.cancelRun', { fallback: t('schedCancelFailed') })
    } else {
      runProgress.value = t('sched_run_canceling')
      toast.success(t('schedCancelled'))
    }
  } catch (e) {
    error.value = getErrorMessage(e)
    reportError(e, 'SchedulePage.cancelRun', { fallback: t('schedCancelFailed') })
  } finally {
    cancelingId.value = ''
  }
}

// 收尾：清运行态并刷新（这样运行历史/结果立刻可见）。error 不在这里写——
// 失败结果进运行历史与通知，UI 不抢它的语义。
function finishRun() {
  if (runGuardTimer) { clearTimeout(runGuardTimer); runGuardTimer = null }
  if (!runningId.value) return
  runningId.value = ''
  runNotice.value = ''
  runProgress.value = ''
  void refresh()
}

// ---- 执行控制台 ----
// 运行结果此前只活在「运行历史」弹窗里，得专门点进去看；而列表下面本来就有
// 一大片空白。这里把最近 40 条真实运行记录铺成等宽时间线；默认收起，点标题
// 展开，不用开弹窗确认「刚才到底跑成没有」。
const consoleOpen = ref(false)
const consoleBody = ref<HTMLElement | null>(null)
interface ConsoleLine { key: string; time: string; text: string; status: string }
const consoleLines = computed<ConsoleLine[]>(() => {
  // runs 是后端倒序（新→旧），控制台按时间正序读（旧→新），最新的永远在最后一行。
  return [...runs.value].slice(0, 40).reverse().map(r => ({
    key: r.id || `${r.taskId}-${r.runAt}-${r.createdTs}`,
    time: (r.runAt || '').slice(5, 19),
    text: `${r.taskName} · ${r.result || r.status}${r.durationMs > 0 ? ` · ${r.durationMs}ms` : ''}`,
    status: r.status,
  }))
})
// 运行中的那一行是「活的」：不落库，直接从进度事件拼，收尾 refresh 后自然消失。
const consoleLive = computed(() => {
  if (!runningTask.value) return ''
  return `${runningTask.value.name} · ${runProgress.value || runNotice.value}`
})
async function scrollConsoleToEnd() {
  await nextTick()
  const el = consoleBody.value
  if (el) el.scrollTop = el.scrollHeight
}
watch([consoleLines, consoleLive], () => { void scrollConsoleToEnd() })

// 定时任务页看不到「空间」这层：AI 任务的产出全在它的专属空间里。
// 从这里直接跳过去，省得绕「运行历史 → 查看会话」（那条还得先有一次运行）。
// 只带 taskId：任务可能一次都没跑过、没有会话，但空间在建任务时就建好了。
function openAISpace(t0: ScheduledTask) {
  try { Events.Emit('ai:open-space', { id: t0.id }) } catch { /* 事件通道未就绪时静默 */ }
}

async function remove(t0: ScheduledTask) {
  delTask.value = t0
  showDelConfirm.value = true
}

const delTask = ref<ScheduledTask | null>(null)
const showDelConfirm = ref(false)

// 删除确认语按动作分支：AI 任务的对话落在专属空间里，删任务不会带走它们。
// 沿用通用的「删除任务?」会让人以为历史一起没了，删完才发现空间还在。
const delConfirmMsg = computed(() => {
  const t0 = delTask.value
  if (!t0) return ''
  return t0.action === 'ai'
    ? t('sched_delete_ai_confirm', { name: t0.name })
    : t('sched_delete') + '?'
})

// ---- 运行历史 ----
const historyTask = ref<ScheduledTask | null>(null)
const showHistory = ref(false)
function openHistory(t0: ScheduledTask) {
  historyTask.value = t0
  showHistory.value = true
}

// ---- 复制任务 ----
// 复制走后端一条只在库内复制的接口（不经过本页的表单状态）：配置字段永远与源任务
// 一致，本地表单少认一个字段也不会让副本静默丢设置。
const duplicatingId = ref('')
async function duplicate(task: ScheduledTask) {
  if (duplicatingId.value) return
  duplicatingId.value = task.id
  try {
    const created = unwrap<ScheduledTask | null>(await DuplicateScheduledTask(task.id))
    await refresh()
    if (created && created.enabled === false) toast.success(t('schedDupOkDisabled'))
    else toast.success(t('schedDupOk'))
    if (created?.id) {
      // 副本排在列表末尾，闪一下比「已复制」更能说明「复制出来的是哪一条」
      flashTaskId.value = created.id
      if (flashTimer) clearTimeout(flashTimer)
      flashTimer = window.setTimeout(() => { flashTaskId.value = '' }, 1800)
    }
  } catch (e) {
    reportError(e, 'SchedulePage.duplicate', { fallback: t('schedDupFailed') })
  } finally {
    duplicatingId.value = ''
  }
}

// ---- 统计视图：按任务聚合执行次数 / 成功率 / p50 耗时 ----
// 数据来自 schedule_runs 的聚合（后端一条查询算完分位），不是前端拿全部历史现算：
// 历史有保留期，前端只拉最近 200 条的话，跑得少的任务会被算成「没数据」。
interface ScheduleTaskStat {
  taskId: string; taskName: string; runs: number; ok: number; fail: number
  successRate: number; avgMs: number; p50Ms: number; p95Ms: number; maxMs: number; lastRunAt: string
}
const schedStats = ref<ScheduleTaskStat[]>([])
const statsLoading = ref(false)
const statsFailed = ref(false)
const STATS_DAYS = 30
async function loadStats() {
  statsLoading.value = true
  statsFailed.value = false
  try {
    const r = unwrap<{ days: number; tasks: ScheduleTaskStat[] }>(await GetScheduleStats(STATS_DAYS))
    schedStats.value = r?.tasks ?? []
  } catch (e) {
    statsFailed.value = true
    reportError(e, 'SchedulePage.loadStats', { silent: true })
  } finally {
    statsLoading.value = false
  }
}
watch(viewMode, (v) => { if (v === 'stats') void loadStats() })
// 耗时统一按毫秒展示（超过 1 分钟才换成秒），与运行历史里的口径一致
function fmtMs(ms: number): string {
  if (!ms) return '—'
  if (ms < 1000) return `${ms}ms`
  if (ms < 60000) return `${(ms / 1000).toFixed(1)}s`
  return `${Math.round(ms / 60000)}min`
}
function statName(s: ScheduleTaskStat): string {
  return tasks.value.find(x => x.id === s.taskId)?.name || s.taskName || s.taskId
}

async function confirmDel() {
  // 变量名不能用 t：会遮蔽 i18n 的 t()，下面 toast.success(t(...)) 就成了调用对象。
  const task = delTask.value
  if (!task) return
  showDelConfirm.value = false
  delTask.value = null
  try {
    await unwrap(await DeleteScheduledTask(task.id))
    await refresh()
    toast.success(t('schedDeleted'))
  } catch (e) {
    error.value = getErrorMessage(e)
    reportError(e, 'SchedulePage.confirmDel', { fallback: t('schedDeleteFailed') })
  }
}

// stale-while-revalidate：切回来先让 KeepAlive 把上次的列表整块还回来（不空白），
// 再静默补一次。refresh() 只覆盖 tasks.value、不清空，所以加载期间旧数据照常可见。
let pageActive = false
let needsRefresh = false
function startPage() {
  if (pageActive) return // 首次挂载时 onMounted 已 refresh 过，紧随的 onActivated 不再重复
  pageActive = true
  startTick()
  if (needsRefresh) { needsRefresh = false; void refresh() }
}
function stopPage() {
  pageActive = false
  needsRefresh = true
  stopTick()
}
// 首次挂载紧随的 onActivated 跳过：onMounted 里已经同时拉过任务和脚本选项。
let scriptOptionsInited = false
onMounted(() => { void refresh(); startPage(); void loadScriptOptions() })
onActivated(() => {
  startPage()
  // 切回来时补一次脚本选项：用户可能刚在脚本页新建/改名，
  // 只这一次轻量请求即可，不必整页 refresh（那会清掉列表滚动位置）。
  if (scriptOptionsInited) void loadScriptOptions()
  else scriptOptionsInited = true
})
onDeactivated(stopPage)

// 后端每次运行收尾都会广播一次。异步 AI 任务常常是在用户看着列表/历史时才结束，
// 不刷新就一直停在旧快照，看起来像「没跑过」或「只跑了一次」。
// 用 On 返回的 off 单独注销：Events.Off(事件名) 是按名字整体移除的，历史弹窗
// 和 AI 页也监听同一事件，这里卸一次会把它们的监听一起清掉。
const offRunUpdated = Events.On('schedule:run-updated', (payload) => {
  const d = payload?.data ?? payload
  // 只对当前手动触发的那条任务收尾；定时触发的不动 UI 运行态。
  if (runningId.value && d?.taskId && d.taskId !== runningId.value) return
  finishRun()
})
const offRunProgress = Events.On('schedule:run-progress', (payload) => {
  const d = payload?.data ?? payload
  if (!runningId.value || (d?.taskId && d.taskId !== runningId.value)) return
  const tool = String(d?.tool || '').trim()
  if (tool && tool !== 'start') runProgress.value = t('sched_run_progress_step', { tool })
})
onBeforeUnmount(() => { offRunUpdated?.(); offRunProgress?.(); if (runGuardTimer) { clearTimeout(runGuardTimer); runGuardTimer = null } })

// ---- 通知中心深链定位 ----
// 点一条定时任务通知后停在对应那条上，而不是回到列表顶部。
const flashTaskId = ref('')
let flashTimer: number | null = null

async function focusTask(id: string) {
  // 目标可能先于数据到位：切页时 refresh() 还没跑完，tasks 是空的
  let task = tasks.value.find(x => x.id === id)
  if (!task) { await refresh(); task = tasks.value.find(x => x.id === id) }
  // 任务已被删除：静默忽略，不弹 toast、不落到空白页
  if (!task) return
  // 搜索 / 状态筛选会把它藏起来，DOM 里没这一行；先放回可见集合
  if (query.value) query.value = ''
  if (statusFilter.value !== 'all') statusFilter.value = 'all'
  await nextTick()
  const el = document.querySelector<HTMLElement>(`[data-task-id="${id.replace(/"/g, '\\"')}"]`)
  if (!el) return
  el.scrollIntoView({ block: 'center', behavior: 'smooth' })
  flashTaskId.value = id
  if (flashTimer) clearTimeout(flashTimer)
  flashTimer = window.setTimeout(() => { flashTaskId.value = '' }, 1800)
}

// 工作空间「发送到 → 定时任务」：只预填目标，不替用户猜调度时间，由本页弹窗完成
async function createFromItem(itemId: string) {
  const all = unwrap<CollectionItem[]>(await ListAllItems()) || []
  const item = all.find(x => x.id === itemId)
  if (!item) return
  openCreate()
  fName.value = item.name
  onPickItem(item)
}

function consumePendingTarget() {
  const p = pendingTarget.value
  if (!p || p.page !== 'schedule' || !p.target) return
  const id = p.target
  // 取走即清空：下次从侧栏正常进来不会重复定位到旧条目
  pendingTarget.value = null
  if (id.startsWith('new-from-item:')) {
    void createFromItem(id.slice('new-from-item:'.length))
    return
  }
  void focusTask(id)
}
watch(pendingTarget, consumePendingTarget, { immediate: true })
// 双重兜底：immediate 那次若撞上数据未就绪，挂载后再补一次（已消费则是 no-op）
onMounted(consumePendingTarget)
onBeforeUnmount(() => { if (flashTimer) clearTimeout(flashTimer) })

// ---- 日历 → 列表联动 ----
// 在日历里点某个任务，用户想知道的是「它到底怎么配的」。让他回列表自己找，
// 等于把刚才那次点击作废。这里直接切到列表、滚到那一行并高亮，再展开编辑。
async function openTaskFromCalendar(id: string) {
  viewMode.value = 'list'
  // 筛选/搜索会把目标行藏起来，先放回可见集合
  query.value = ''
  statusFilter.value = 'all'
  await nextTick()
  await focusTask(id)
  const task = tasks.value.find(x => x.id === id)
  if (!task) return
  // 留一拍让用户看见自己落在哪一行；立刻弹窗会把刚跳过来的位置整个盖住。
  window.setTimeout(() => { openEdit(task) }, 320)
}
</script>

<template>
  <div class="sched-page">
    <!-- 顶部栏 -->
    <PageHeader>
      <template #titles>
        <h2 class="qd-page-title">{{ t('sched_title') }}</h2>
        <span class="qd-page-sub">{{ t('sched_subtitle') }}</span>
      </template>
      <div class="qd-page-actions">
        <div class="qd-action-group">
          <!-- 临时全停（会议投屏等）不该一条条点：只要还有启用任务就显示「暂停所有」，全停才是「恢复所有」 -->
          <button class="qd-btn" :disabled="bulkBusy || tasks.length === 0" @click="toggleAllEnabled"
                  :title="hasEnabled ? t('sched_pause_all') : t('sched_resume_all')">
            <Pause v-if="hasEnabled" :size="13" />
            <Play v-else :size="13" />
            {{ hasEnabled ? t('sched_pause_all') : t('sched_resume_all') }}
          </button>
          <!-- 机器人地址是全局一份，配置入口统一收在设置里；这里只做跳转，避免两个入口改同一份数据 -->
          <button class="qd-btn" :title="t('notifyGoSettings')" @click="openNotifySettings">
            <Bell :size="13" /> {{ t('sched_nf_title') }}
          </button>
        </div>
        <span class="qd-action-sep"></span>
        <button class="qd-btn qd-btn-primary" @click="openCreate"><Plus :size="13" /> {{ t('sched_add') }}</button>
      </div>
    </PageHeader>

    <!-- 视图 tab：列表 / 日历。属于内容区、不属于页头骨架 —— 它跟的是
         「这份数据怎么看」，所以走页头正下方的 .qd-viewtabs 独立一行。 -->
    <div class="qd-viewtabs">
      <button class="qt-btn" :class="{ active: viewMode === 'list' }" @click="viewMode = 'list'">{{ t('schedViewList') }}</button>
      <button class="qt-btn" :class="{ active: viewMode === 'calendar' }" @click="viewMode = 'calendar'"><CalendarDays :size="13" />{{ t('schedViewCalendar') }}</button>
      <button class="qt-btn" :class="{ active: viewMode === 'stats' }" @click="viewMode = 'stats'"><BarChart3 :size="13" />{{ t('schedViewStats') }}</button>
    </div>

    <div v-if="error" class="sched-error">
      <span class="sched-error-text">{{ error }}</span>
      <button class="qd-btn qd-btn-sm" @click="refresh()">{{ t('retry') }}</button>
    </div>
    <div v-if="runNotice" class="sched-run-notice" role="status">
      <LoaderCircle :size="14" class="spin" />
      <span class="sched-run-text">{{ runNotice }}<span v-if="runProgress" class="sched-run-step"> · {{ runProgress }}</span></span>
      <!-- AI 动作在 services/ai 自己的链路里跑，取消只断等待不中断工具调用，不显示按钮 -->
      <button v-if="runningTask && runningTask.action !== 'ai'" class="sched-run-cancel"
              :disabled="!!cancelingId" @click="cancelRun">
        {{ cancelingId ? t('sched_run_canceling') : t('sched_run_cancel') }}
      </button>
    </div>

    <!-- 搜索 / 状态筛选 -->
    <div v-if="tasks.length && viewMode === 'list'" class="sched-toolbar">
      <QdSearchBox class="sched-search" v-model="query" :placeholder="t('sched_search_ph')" :clearable="false" />
      <div class="sched-filters">
        <button v-for="f in STATUS_FILTERS" :key="f.v" type="button"
                :class="['qd-btn', 'qd-btn-sm', { 'is-on': statusFilter === f.v }]"
                @click="statusFilter = f.v">{{ f.l }}</button>
      </div>
      <span class="sched-count">{{ t('sched_count', { n: filteredTasks.length, total: tasks.length }) }}</span>
    </div>

    <!-- 运行统计（近 7 天）：失败次数与失败率一眼可见，不用逐条点历史 -->
    <div v-if="tasks.length && viewMode === 'list'" class="sched-stats">
      <div v-if="runsFailed" class="stat-unavailable">
        <BarChart3 :size="13" class="stat-ico" />
        <span>{{ t('sched_stats_unavailable') }}</span>
        <button class="qd-btn qd-btn-sm" @click="loadRuns">{{ t('retry') }}</button>
      </div>
      <template v-else>
      <div class="stat-sum">
        <BarChart3 :size="13" class="stat-ico" />
        <span class="stat-label">{{ t('sched_stats_week') }}</span>
        <span class="stat-num">{{ stats.total }}</span>
        <span class="stat-unit">{{ t('sched_stats_runs') }}</span>
        <span class="stat-sep">·</span>
        <span class="stat-fail" :class="{ zero: stats.fail === 0 }">{{ t('sched_stats_fail', { n: stats.fail }) }}</span>
        <span v-if="stats.total" class="stat-rate" :class="{ bad: stats.rate >= 20 }">{{ stats.rate }}%</span>
      </div>
      <div class="stat-bars">
        <!-- 红蓝两色不写图例就只是装饰：蓝=当天全部成功，红=当天有失败 -->
        <div class="stat-legend">
          <span class="lg-item"><i class="lg-swatch ok"></i>{{ t('sched_legend_ok') }}</span>
          <span class="lg-item"><i class="lg-swatch bad"></i>{{ t('sched_legend_fail') }}</span>
        </div>
        <QdBarChart
          :labels="weekChart.labels"
          :series="weekChartSeries"
          :height="24"
          minimal
          :tooltip-extra="weekTooltipExtra"
          :tooltip-title="weekTooltipTitle"
        />
      </div>
      </template>
    </div>

    <!-- 列表 -->
    <div v-if="viewMode === 'list'" class="sched-list">
      <!-- 冷启动先出加载占位：此前任务列表还是空的，「没有找到匹配的任务」
           会在真实数据回来前闪一下（空载态那条分支是靠 !loading 挡住的）。 -->
      <div v-if="loading" class="sched-empty">
        <p>{{ t('loading') }}</p>
      </div>

      <!-- 空态直接给按钮：之前只有一句「点击右上角新建任务」，把用户推回
           页头再找一次。页头按钮留着（它一直可见），空态这里不再靠文字指路。 -->
      <EmptyState
        v-else-if="tasks.length === 0"
        tall
        :icon="AlarmClock"
        :title="t('sched_empty')"
        :desc="t('sched_empty_hint')"
        :cta="t('sched_add')"
        :cta-icon="Plus"
        @action="openCreate"
      />

      <div v-else-if="!loading && filteredTasks.length === 0" class="sched-empty">
        <Search :size="20" class="empty-icon qd-empty-box" />
        <p>{{ t('sched_no_match') }}</p>
      </div>

      <div v-for="task in filteredTasks" :key="task.id"
           :data-task-id="task.id"
           :class="['sched-item', { disabled: !task.enabled, dragging: dragId === task.id, 'drag-over': dragOverId === task.id, 'sched-flash': flashTaskId === task.id }]"
           :draggable="canDrag"
           @dragstart="onDragStart($event, task)"
           @dragover.prevent="onDragOver(task)"
           @drop.prevent="onDrop(task)"
           @dragend="onDragEnd">
        <!-- 手柄只是提示：整行都可拖，但给个抓取点用户才知道能拖 -->
        <GripVertical v-if="canDrag" :size="13" class="drag-handle" />
        <div class="item-icon" :class="'a-' + task.action">
          <component :is="actionIcon[task.action]" :size="16" />
        </div>

        <div class="item-main">
          <div class="item-line1">
            <span class="item-name">{{ task.name }}</span>
            <!-- 类型标签跟着图标同色：色点 + 文字一起出现，色弱用户也能读 -->
            <span :class="['item-kind', 'a-' + task.action]">{{ actionLabel(task.action) }}</span>
            <span v-if="!task.enabled" class="item-off">{{ t('sched_disabled') }}</span>
          </div>
          <div class="item-target" :title="task.target">{{ task.target }}</div>
          <div class="item-meta">
            <span class="meta-left-group">
              <span class="meta-sched">{{ scheduleDesc(task) }}</span>
              <span v-if="task.action === 'ai'" class="meta-ai-mode">{{ t('sched_ai_mode_' + (task.aiMode || 'chat')) }}</span>
              <span v-if="task.validFrom || task.validUntil" class="meta-valid">
                {{ t('sched_valid_badge', {
                  from: (task.validFrom || '').slice(5, 16) || '…',
                  until: (task.validUntil || '').slice(5, 16) || '…',
                }) }}
              </span>
              <span v-if="task.enabled && task.nextRun" class="meta-next">
                {{ t('sched_next') }} {{ task.nextRun.slice(5, 16) }}
                <span v-if="leftText(task)" class="meta-left">({{ leftText(task) }})</span>
              </span>
            </span>
            <span class="meta-fill"></span>
            <!-- 上次结果靠右：右对齐才有「列」的感觉，扫一列就能看出谁在报错 -->
            <span v-if="task.lastRun" class="meta-last" :class="task.lastStatus">
              <CheckCircle2 v-if="task.lastStatus === 'ok'" :size="11" />
              <XCircle v-else :size="11" />
              <span class="ml-text">{{ task.lastResult || task.lastStatus }}</span>
              <span class="ml-ago">{{ agoText(task.lastRun) }}</span>
            </span>
          </div>
        </div>

        <div class="item-actions">
          <!-- 启用开关 -->
          <QdSwitch :model-value="task.enabled" @update:model-value="() => toggleEnabled(task)"
                    :label="task.enabled ? t('sched_enabled') : t('sched_disabled')"
                    :title="task.enabled ? t('sched_enabled') : t('sched_disabled')" />
          <!-- 立即执行走后台：转圈期间顶部状态条显示进度，命令/HTTP 可点取消 -->
          <button class="act" :disabled="runningId === task.id" @click="runNow(task)"
                  :title="runningId === task.id ? t('sched_running') : t('sched_run_now')">
            <LoaderCircle v-if="runningId === task.id" :size="14" class="spin" />
            <Play v-else :size="14" />
          </button>
          <button class="act" @click="openHistory(task)" :title="t('sched_history')"><History :size="14" /></button>
          <!-- 只有 AI 任务有空间：命令/HTTP/应用都没有「产出落哪儿」这回事 -->
          <button v-if="task.action === 'ai'" class="act" @click="openAISpace(task)" :title="t('sched_open_space')">
            <MessagesSquare :size="14" />
          </button>
          <button class="act" @click="openEdit(task)" :title="t('sched_edit')"><Pencil :size="14" /></button>
          <button class="act" :disabled="!!duplicatingId" @click="duplicate(task)" :title="t('sched_duplicate')">
            <LoaderCircle v-if="duplicatingId === task.id" :size="14" class="spin" />
            <Copy v-else :size="14" />
          </button>
          <button class="act danger" @click="remove(task)" :title="t('sched_delete')"><Trash2 :size="14" /></button>
        </div>
      </div>
    </div>

    <!-- 执行控制台：贴在列表下方，把最近运行记录铺成等宽日志。
         收起后只留一条标题栏，空出来的高度还给列表。 -->
    <section v-if="viewMode === 'list' && tasks.length" :class="['sched-console', { collapsed: !consoleOpen }]">
      <header class="console-head">
        <TerminalSquare :size="13" class="console-ico" />
        <span class="console-title">{{ t('sched_console_title') }}</span>
        <span v-if="runningId" class="console-live"><i class="live-dot"></i>{{ t('sched_console_running') }}</span>
        <span class="console-count">{{ t('sched_console_count', { n: consoleLines.length }) }}</span>
        <button class="console-toggle" :title="consoleOpen ? t('sched_console_collapse') : t('sched_console_expand')"
                :aria-expanded="consoleOpen" @click="consoleOpen = !consoleOpen">
          <ChevronDown :size="14" :class="{ up: !consoleOpen }" />
        </button>
      </header>
      <div v-show="consoleOpen" ref="consoleBody" class="console-body">
        <div v-if="!consoleLines.length && !consoleLive" class="console-empty">{{ t('sched_console_empty') }}</div>
        <div v-for="ln in consoleLines" :key="ln.key" :class="['console-line', ln.status]">
          <span class="cl-time">{{ ln.time }}</span>
          <span class="cl-mark">{{ ln.status === 'fail' ? '✕' : ln.status === 'skipped' ? '–' : '✓' }}</span>
          <span class="cl-text">{{ ln.text }}</span>
        </div>
        <div v-if="consoleLive" class="console-line live">
          <span class="cl-time">{{ t('sched_console_now') }}</span>
          <span class="cl-mark"><LoaderCircle :size="11" class="spin" /></span>
          <span class="cl-text">{{ consoleLive }}</span>
        </div>
      </div>
    </section>

    <!-- 统计视图：近 30 天按任务聚合。
         放在「列表 / 日历」同一层 tab 里，是因为它回答的也是「这份数据怎么看」，
         而不是一条任务的操作。 -->
    <div v-if="viewMode === 'stats'" class="sched-statview">
      <div class="sv-head">
        <span class="sv-title">{{ t('schedStatsTitle', { days: STATS_DAYS }) }}</span>
        <span class="sv-hint">{{ t('schedStatsHint') }}</span>
        <button class="qd-btn qd-btn-sm" :disabled="statsLoading" @click="loadStats()">{{ t('refresh') }}</button>
      </div>
      <div v-if="statsLoading && !schedStats.length" class="sv-empty">{{ t('loading') }}</div>
      <div v-else-if="statsFailed" class="sv-empty">
        <span>{{ t('schedStatsUnavailable') }}</span>
        <button class="qd-btn qd-btn-sm" @click="loadStats()">{{ t('retry') }}</button>
      </div>
      <div v-else-if="!schedStats.length" class="sv-empty">{{ t('schedStatsEmpty') }}</div>
      <div v-else class="sv-table">
        <div class="sv-row sv-row--head">
          <span class="sv-c-task">{{ t('sched_name') }}</span>
          <span class="sv-c-num">{{ t('schedStatsRuns') }}</span>
          <span class="sv-c-num">{{ t('schedStatsRate') }}</span>
          <span class="sv-c-num">p50</span>
          <span class="sv-c-num">p95</span>
          <span class="sv-c-num">{{ t('schedStatsLast') }}</span>
        </div>
        <div v-for="s in schedStats" :key="s.taskId" class="sv-row">
          <span class="sv-c-task" :title="s.taskId">{{ statName(s) }}</span>
          <span class="sv-c-num">
            {{ s.runs }}<i v-if="s.fail" class="sv-fail"> ×{{ s.fail }}</i>
          </span>
          <span class="sv-c-num" :class="{ bad: s.successRate < 90 }">{{ s.successRate.toFixed(1) }}%</span>
          <span class="sv-c-num">{{ fmtMs(s.p50Ms) }}</span>
          <span class="sv-c-num">{{ fmtMs(s.p95Ms) }}</span>
          <span class="sv-c-num sv-c-time">{{ (s.lastRunAt || '').slice(5, 16) || '—' }}</span>
        </div>
      </div>
    </div>

    <!-- 统一日历：与列表互斥的视图，数据源与列表无关（组件内部自己拉两个 binding）。
         日历里点任务 → 回到列表定位并展开编辑；空月份 → 直接开新建弹窗。 -->
    <UnifiedCalendar
      v-if="viewMode === 'calendar'"
      ref="calendarRef"
      @open-task="openTaskFromCalendar"
      @create="openCreate"
    />

    <!-- 新增/编辑弹窗 -->
    <QdModal v-model="showModal" :title="modalTitle" width="440px">
        <label>{{ t('sched_name') }}</label>
        <input v-model="fName" class="modal-input" :placeholder="t('sched_name_ph')" />

        <!-- 动作类型 -->
        <label>{{ t('sched_action') }}</label>
        <QdTabs
          class="sched-action-tabs"
          :model-value="fAction"
          :tabs="actionTabs"
          @update:model-value="(v: string) => (fAction = v)"
        >
          <template #tab="{ tab }">
            <component :is="iconOf(tab.id)" :size="13" />
            <span>{{ tab.label }}</span>
          </template>
        </QdTabs>

        <!-- 目标：ai 动作存的是多行提示词，用 textarea；路径类动作才显示应用/场景选择器 -->
        <label>{{ targetLabel(fAction) }}</label>
        <AppTargetPicker v-if="fAction === 'app'" v-model="fTarget" :placeholder="targetPlaceholder(fAction)" />
        <select v-else-if="fAction === 'script'" v-model="fTarget" class="modal-input">
          <option value="">{{ scriptOptions.length ? t('sched_script_ph') : t('sched_script_empty') }}</option>
          <!-- 脚本被删了但任务还在：不额外给一项的话下拉会显示成空白，
               用户以为「没配」，保存一次就把 target 悄悄清掉了。 -->
          <option v-if="fTarget && !scriptOptions.some(s => s.id === fTarget)" :value="fTarget">
            {{ t('sched_script_missing') }}
          </option>
          <option v-for="sc in scriptOptions" :key="sc.id" :value="sc.id">{{ sc.name }} · {{ sc.lang }}</option>
        </select>
        <textarea v-else-if="fAction === 'ai'" v-model="fTarget" class="modal-input modal-area" rows="4"
                  :placeholder="targetPlaceholder(fAction)"></textarea>
        <input v-else v-model="fTarget" class="modal-input" :placeholder="targetPlaceholder(fAction)" />
        <!-- 不必手填路径：从已有的场景/集合/项目里挑一个，自动带出 target 与对应动作类型 -->
        <button v-if="fAction !== 'ai' && fAction !== 'script'" type="button" class="qd-btn qd-btn-sm sched-pick-btn" @click="showPicker = true">
          <FolderSearch :size="12" /> {{ t('sched_pick_scene_item') }}
        </button>

        <!-- 执行权限（仅 ai）：chat / readonly / agent -->
        <template v-if="fAction === 'ai'">
          <p class="form-hint sched-ai-scope-hint">{{ t('sched_ai_scope_hint') }}</p>
          <label>{{ t('sched_ai_mode') }}</label>
          <select v-model="fAIMode" class="modal-input">
            <option value="chat">{{ t('sched_ai_mode_chat') }}</option>
            <option value="readonly">{{ t('sched_ai_mode_readonly') }}</option>
            <option value="agent">{{ t('sched_ai_mode_agent') }}</option>
          </select>
          <p class="form-hint">{{ t('sched_ai_mode_hint') }}</p>
        </template>

        <!-- 工作目录（app/command/ai） -->
        <template v-if="fAction === 'app' || fAction === 'command' || fAction === 'ai'">
          <label>{{ t('sched_working_dir') }}</label>
          <PathTargetPicker v-model="fWorkingDir" mode="dir" :placeholder="t('sched_working_dir_ph')" />
        </template>

        <!-- HTTP 选项 -->
        <template v-if="fAction === 'http'">
          <div class="modal-grid">
            <div>
              <label>{{ t('sched_http_method') }}</label>
              <select v-model="fHttpMethod" class="modal-input">
                <option>GET</option><option>POST</option><option>PUT</option>
                <option>DELETE</option><option>PATCH</option><option>HEAD</option>
              </select>
            </div>
          </div>
          <label>{{ t('sched_http_headers') }}</label>
          <textarea v-model="fHttpHeaders" class="modal-input modal-area" rows="2"
                    :placeholder="'Content-Type: application/json'"></textarea>
          <label>{{ t('sched_http_body') }}</label>
          <textarea v-model="fHttpBody" class="modal-input modal-area" rows="2"
                    :placeholder="'{&quot;key&quot;:&quot;value&quot;}'"></textarea>
        </template>

        <!-- 调度类型 -->
        <label>{{ t('sched_kind') }}</label>
        <QdTabs
          :model-value="fKind"
          :tabs="kindTabs"
          @update:model-value="(v: string) => (fKind = v)"
        />

        <!-- once -->
        <template v-if="fKind === 'once'">
          <label>{{ t('sched_runat') }}</label>
          <div class="sched-dt">
            <input v-model="runAtParts.date" type="date" class="modal-input" />
            <input v-model="runAtParts.time" type="time" step="1" class="modal-input" />
          </div>
        </template>

        <!-- interval -->
        <template v-else-if="fKind === 'interval'">
          <label>{{ t('sched_interval') }}</label>
          <div class="interval-row">
            <input v-model.number="fIntervalVal" type="number" :min="unitMeta().min" class="modal-input interval-num" />
            <select v-model="fIntervalUnit" class="modal-input interval-unit">
              <option v-for="u in INTERVAL_UNITS" :key="u.v" :value="u.v">{{ t('sched_unit_' + u.v) }}</option>
            </select>
          </div>
        </template>

        <!-- daily -->
        <template v-else-if="fKind === 'daily'">
          <label>{{ t('sched_time_of_day') }}</label>
          <input v-model="fTimeOfDay" type="time" class="modal-input" />
        </template>

        <!-- weekly -->
        <template v-else-if="fKind === 'weekly'">
          <label>{{ t('sched_weekdays') }}</label>
          <div class="wd-row">
            <button v-for="w in WEEKDAYS" :key="w.v" type="button"
                    :class="['wd-btn', { active: fWeekdays.includes(w.v) }]" @click="toggleWeekday(w.v)">
              {{ w.l }}
            </button>
          </div>
          <label>{{ t('sched_time_of_day') }}</label>
          <input v-model="fTimeOfDay" type="time" class="modal-input" />
        </template>

        <!-- monthly：几号是显式字段。后端按所选日号算，小月自动钳到月末，
             不再像旧实现那样由「创建当天是几号」隐式决定、跑过一次月末就漂移 -->
        <template v-else-if="fKind === 'monthly'">
          <label>{{ t('sched_month_day') }}</label>
          <select v-model.number="fDayOfMonth" class="modal-input">
            <option v-for="d in MONTH_DAYS" :key="d" :value="d">{{ t('sched_month_day_n', { n: d }) }}</option>
            <option :value="-1">{{ t('sched_month_day_last') }}</option>
          </select>
          <p class="form-hint">{{ t('sched_month_hint') }}</p>
          <label>{{ t('sched_time_of_day') }}</label>
          <input v-model="fTimeOfDay" type="time" class="modal-input" />
        </template>

        <!-- cron：五段标准表达式。预设只是帮忙填值，真正生效的始终是输入框内容；
             完整语法由后端校验，前端只挡空值，避免两份解析器口径不一致 -->
        <template v-else-if="fKind === 'cron'">
          <label>{{ t('sched_cron_expr') }}</label>
          <input v-model="fCron" class="modal-input cron-input" spellcheck="false" placeholder="0 9 * * 1-5" />
          <p class="form-hint">{{ t('sched_cron_hint') }}</p>
          <div class="cron-presets">
            <span class="cron-presets-label">{{ t('sched_cron_presets') }}</span>
            <button v-for="p in CRON_PRESETS" :key="p" type="button" class="cron-preset" @click="fCron = p">{{ p }}</button>
          </div>
        </template>

        <!-- 有效期：留空 = 不限，对所有动作通用 -->
        <label>{{ t('sched_valid_from') }}</label>
        <div class="sched-dt">
          <input v-model="validFromParts.date" type="date" class="modal-input" />
          <input v-model="validFromParts.time" type="time" step="1" class="modal-input" />
        </div>
        <label>{{ t('sched_valid_until') }}</label>
        <div class="sched-dt">
          <input v-model="validUntilParts.date" type="date" class="modal-input" />
          <input v-model="validUntilParts.time" type="time" step="1" class="modal-input" />
        </div>
        <p class="form-hint">{{ t('sched_valid_hint') }}</p>

        <!-- 开关 -->
        <div class="toggle-row">
          <label class="toggle-label">
            <input type="checkbox" v-model="fEnabled" /> {{ t('sched_enable_now') }}
          </label>
          <label class="toggle-label">
            <input type="checkbox" v-model="fNotify" /> {{ t('sched_notify') }}
          </label>
          <!-- 渠道只在总开关打开时出现：关着还显示两个灰框，只会让人以为哪里坏了 -->
          <template v-if="fNotify">
            <label class="toggle-label toggle-sub">
              <input type="checkbox" v-model="fNotifySystem" /> {{ t('sched_notify_system') }}
            </label>
            <label class="toggle-label toggle-sub">
              <input type="checkbox" v-model="fNotifyWebhook" /> {{ t('sched_notify_webhook') }}
            </label>
            <!-- 勾了机器人渠道但一个地址都没配，任务不会报错、只是静默发不出去——
                 这里就地给一条去向，省得用户去翻设置菜单。 -->
            <span v-key-click class="nf-link" @click="openNotifySettings">{{ t('notifyGoSettings') }}</span>
          </template>
        </div>

        <!-- 通知策略：与总开关/渠道叠加，决定「什么时候发」 -->
        <label>{{ t('sched_notify_policy') }}</label>
        <select v-model="fNotifyPolicy" class="modal-input">
          <option value="always">{{ t('sched_notify_policy_always') }}</option>
          <option value="failed">{{ t('sched_notify_policy_failed') }}</option>
          <option value="never">{{ t('sched_notify_policy_never') }}</option>
        </select>
        <p class="form-hint">{{ t('sched_notify_policy_hint') }}</p>

        <!-- 失败重试：只在非一次性任务上出现——once 没有「下一次调度」，
             重试与「已经跑完了、失败了就结束了」这个语义冲突（后端也会归零）。 -->
        <template v-if="fKind !== 'once'">
          <label>{{ t('sched_retry') }}</label>
          <select v-model.number="fRetry" class="modal-input">
            <option :value="0">{{ t('sched_retry_off') }}</option>
            <option v-for="n in 3" :key="n" :value="n">{{ t('sched_retry_n', { n }) }}</option>
          </select>
          <p class="form-hint">{{ t('sched_retry_hint') }}</p>
        </template>

        <!-- 校验提示必须画在弹窗里：页面级 error 被遮罩盖住，等于没提示 -->
        <p v-if="formErr" class="form-err">{{ formErr }}</p>

        <!-- 用 qd-btn 这套（app.css）而不是设置页的 .btn/.btn-primary：
             .btn-primary 只定义颜色，盒子尺寸靠 .btn 基类，漏了基类就是「浏览器默认
             按钮 + 主题色文字」——正是保存按钮看起来不对的原因。 -->
      <template #footer>
        <button class="qd-btn" @click="showModal = false">{{ t('cancel') }}</button>
        <button class="qd-btn qd-btn-primary" :disabled="saving" @click="save">{{ t('save') }}</button>
      </template>
    </QdModal>

    <ConfirmDialog
      :visible="showDelConfirm"
      :message="delConfirmMsg"
      @confirm="confirmDel"
      @cancel="showDelConfirm = false"
    />

    <ScheduleRunHistoryDialog
      :visible="showHistory"
      :task="historyTask"
      @cancel="showHistory = false"
    />

    <SceneItemPicker :visible="showPicker" @select="onPickItem" @cancel="showPicker = false" />
  </div>
</template>

<style scoped>
.sched-page {
  display: flex; flex-direction: column; height: 100%;
  overflow: hidden; background: var(--color-bg-primary);
}
/* 页头已统一为 .qd-page-header（通栏），内边距下放到内容块 */
.sched-pick-btn { margin-top: var(--space-2); }
.interval-row { display: flex; align-items: center; gap: var(--space-2); }
.interval-num { flex: 1 1 auto; min-width: 0; }
.interval-unit { flex: 0 0 96px; width: 96px; }
/* cron 表达式等宽显示：* 与 / 挤在比例字体里很容易看错列 */
.cron-input { font-family: var(--font-mono); letter-spacing: .5px; }
.cron-presets { display: flex; align-items: center; flex-wrap: wrap; gap: var(--space-3); margin: var(--space-4) 0 var(--space-1); }
.cron-presets-label { font-size: var(--text-caption); color: var(--color-text-caption); margin-right: var(--space-1); }
.cron-preset {
  padding: 3px var(--space-4); border: 1px solid var(--color-border); border-radius: var(--radius-sm);
  background: var(--color-bg-tertiary); color: var(--color-text-secondary);
  font-family: var(--font-mono); font-size: var(--text-xs); cursor: pointer;
}
.cron-preset:hover { color: var(--color-accent-ink); border-color: var(--color-accent-border); }

/* 搜索 / 状态筛选条：跟着页头一起通栏，内边距与列表对齐 */
.sched-toolbar {
  display: flex; align-items: center; gap: var(--space-3);
  padding: 10px var(--page-gutter) 0; flex-shrink: 0; flex-wrap: wrap;
}
.sched-search {
  display: flex; align-items: center; gap: var(--space-3); height: 28px; padding: 0 9px;
  background: var(--color-bg-tertiary); border: 1px solid var(--color-border);
  border-radius: var(--radius-sm); flex: 1 1 180px; max-width: 320px;
}
.sched-search:focus-within { border-color: var(--color-border-focus-soft); }
.sched-filters { display: flex; align-items: center; gap: var(--space-2); }
.sched-count { margin-left: auto; font-size: var(--text-xs); color: var(--color-text-muted); font-variant-numeric: tabular-nums; }

/* 运行统计条（近 7 天） */
.sched-stats {
  display: flex; align-items: center; gap: var(--space-4);
  padding: var(--space-4) var(--page-gutter) 0; flex-shrink: 0;
}
.stat-sum { display: flex; align-items: center; gap: var(--space-3); font-size: var(--text-caption); color: var(--color-text-caption); }
.stat-ico { color: var(--color-text-muted); flex-shrink: 0; }
.stat-label { color: var(--color-text-secondary); }
.stat-num { font-size: var(--text-md); font-weight: 600; color: var(--color-text-primary); font-variant-numeric: tabular-nums; }
.stat-unit { color: var(--color-text-muted); }
.stat-sep { color: var(--color-text-muted); }
.stat-fail { color: var(--color-danger-ink); }
.stat-fail.zero { color: var(--color-text-muted); }
.stat-rate {
  font-size: var(--text-caption); padding: 0 5px; border-radius: var(--radius-md);
  background: var(--color-bg-tertiary); color: var(--color-text-caption);
  font-variant-numeric: tabular-nums;
}
.stat-rate.bad { background: var(--color-danger-bg); color: var(--color-danger-ink); }
.stat-bars { margin-left: auto; display: flex; flex-direction: column; align-items: stretch; gap: 2px; width: 184px; flex-shrink: 0; }
/* 图表两色必须有图例：蓝=当天没有失败，红=当天出现过失败 */
.stat-legend { display: flex; align-items: center; justify-content: flex-end; gap: var(--space-3); font-size: var(--text-caption); color: var(--color-text-caption); }
.lg-item { display: inline-flex; align-items: center; gap: 3px; }
.lg-swatch { width: 7px; height: 7px; border-radius: 2px; display: inline-block; }
.lg-swatch.ok { background: var(--color-accent); }
.lg-swatch.bad { background: var(--color-danger); }
/* 统计拉取失败：明确告知数字不可用，不拿全 0 冒充「没跑过」 */
.stat-unavailable {
  display: flex; align-items: center; gap: var(--space-3); font-size: var(--text-caption);
  color: var(--color-text-caption);
}

.sched-error {
  display: flex; align-items: center; gap: var(--space-3);
  margin: var(--space-5) var(--page-gutter) 0; padding: var(--space-4) var(--space-5); font-size: var(--text-sm);
  color: var(--color-danger-ink); background: var(--color-danger-bg);
  border: 1px solid var(--color-danger-border); border-radius: var(--radius-md); flex-shrink: 0;
}
/* 错误文案占满剩余宽度，重试按钮始终贴在行尾 */
.sched-error-text { flex: 1; min-width: 0; }
/* 立即运行同步等待提示：把「最长 30 秒」提到眼前，别让用户对着转圈干等 */
.sched-run-notice {
  display: flex; align-items: center; gap: var(--space-2);
  margin: var(--space-5) var(--page-gutter) 0; padding: var(--space-3) var(--space-5); font-size: var(--text-sm);
  color: var(--color-text-secondary); background: var(--color-accent-bg);
  border: 1px solid var(--color-accent-border); border-radius: var(--radius-md); flex-shrink: 0;
}
.sched-run-text { flex: 1; min-width: 0; }
.sched-run-step { color: var(--color-accent-ink); }
.sched-run-cancel {
  flex-shrink: 0; padding: var(--space-1) var(--space-3); font-size: var(--text-xs);
  color: var(--color-text-secondary); background: var(--color-surface);
  border: 1px solid var(--color-border); border-radius: var(--radius-sm); cursor: pointer;
}
.sched-run-cancel:hover:not(:disabled) { color: var(--color-danger-ink); border-color: var(--color-danger); }
.sched-run-cancel:disabled { color: var(--color-text-disabled); cursor: default; }

/* 弹窗内校验提示：与页面级 .sched-error 同色系，但去掉外边距（弹窗有自己的内边距） */
.form-err {
  margin: var(--space-3) 0 0; padding: 7px 10px; font-size: var(--text-sm);
  color: var(--color-danger-ink); background: var(--color-danger-bg);
  border: 1px solid var(--color-danger-border); border-radius: var(--radius-md);
}

/* 表单里的说明文字（如重试的代价说明）。比标签小一号、不用危险色：
   它是解释而不是错误，染红会让人以为填错了。 */
.form-hint {
  margin: var(--space-2) 0 0; font-size: var(--text-caption); line-height: 1.5; color: var(--color-text-caption);
}

.sched-list { flex: 1; overflow-y: auto; display: flex; flex-direction: column; gap: var(--space-2); padding: 10px var(--page-gutter) var(--space-6); }
/* 空态 flex:1 撑高后，其余行是 flex 子项，默认 shrink:1 会把长列表压扁。 */
.sched-list > * { flex-shrink: 0; }
/* 空态在整页高度里落到上 1/3 处：贴着页头会显得"这块是空的"，沉到底部又找不到 */
.sched-empty { text-align: center; padding: 72px var(--space-4); color: var(--color-text-muted); }
/* 空状态图标：一根细线图标直接浮在深底上，容易被读成「没加载出来」。
   给一层方底 + 细边，它才是一个完整的标识。
   盒子固定 44（= .qd-empty-icon），图标一律 20：早先靠 padding + content-box
   "适配任意尺寸"，结果 28/30/36/48 各自撑成 48~68，同屏不同页的图标底托大小不一。 */
.empty-icon {
  margin-bottom: var(--space-5);
}
.empty-hint { font-size: var(--text-sm); color: var(--color-text-muted); margin-top: var(--space-3); }

/* 执行控制台：占据列表下方那块原本空着的高度。深一档的底 + 等宽字体，
   和上面的卡片列明确分层——它是「终端」，不是又一张卡片。 */
.sched-console {
  flex-shrink: 0; display: flex; flex-direction: column;
  margin: 0 var(--page-gutter) var(--space-5);
  background: var(--color-surface); border: 1px solid var(--color-border);
  border-radius: var(--radius-md); overflow: hidden;
}
.console-head {
  display: flex; align-items: center; gap: var(--space-3);
  padding: 5px var(--space-4); font-size: var(--text-xs); color: var(--color-text-secondary);
  background: var(--color-bg-secondary); border-bottom: 1px solid var(--color-border);
  flex-shrink: 0;
}
.console-ico { color: var(--color-cat-command); flex-shrink: 0; }
.console-title { font-weight: 500; }
.console-live { display: inline-flex; align-items: center; gap: 4px; color: var(--color-success-ink); }
.live-dot { width: 6px; height: 6px; border-radius: 50%; background: var(--color-success); animation: live-pulse 1.4s ease-in-out infinite; }
@keyframes live-pulse { 0%, 100% { opacity: 1; } 50% { opacity: 0.35; } }
.console-count { margin-left: auto; color: var(--color-text-muted); font-variant-numeric: tabular-nums; }
.console-toggle {
  display: flex; align-items: center; justify-content: center; width: 22px; height: 22px;
  border: none; background: transparent; color: var(--color-text-muted); cursor: pointer;
  border-radius: var(--radius-xs);
}
.console-toggle:hover { color: var(--color-text-primary); background: var(--color-bg-hover); }
.console-toggle .up { transform: rotate(180deg); }
.console-body {
  height: 118px; overflow-y: auto; padding: var(--space-2) var(--space-4) var(--space-3);
  font-family: var(--font-mono); font-size: var(--text-2xs); line-height: 1.75;
}
.console-line { display: flex; gap: var(--space-3); white-space: nowrap; color: var(--color-text-secondary); }
.cl-time { flex-shrink: 0; color: var(--color-text-muted); }
.cl-mark { flex-shrink: 0; width: 12px; text-align: center; }
.console-line.ok .cl-mark { color: var(--color-success-ink); }
.console-line.fail .cl-mark,
.console-line.fail .cl-text { color: var(--color-danger-ink); }
.console-line.skipped { color: var(--color-text-muted); }
.cl-text { min-width: 0; overflow: hidden; text-overflow: ellipsis; }
.console-line.live .cl-text { color: var(--color-accent-ink); }
.console-empty { color: var(--color-text-muted); }
@media (prefers-reduced-motion: reduce) {
  .live-dot { animation: none; }
}

.sched-item {
  display: flex; align-items: center; gap: var(--space-3); padding: var(--space-4) 12px;
  background: var(--color-card-bg); border: 1px solid var(--card-border-color);
  border-radius: var(--radius-md); transition: background var(--transition-fast);
}
.sched-item:hover { background: var(--color-bg-hover); }
.sched-item.disabled { color: var(--color-text-disabled); }
/* 拖拽：抓起来的半透明、落点给一条左侧高亮 */
.sched-item.dragging { opacity: 0.45; }
.sched-item.drag-over { border-color: var(--color-accent); box-shadow: inset 0 2px 0 var(--color-accent); }
/* 通知深链定位后的短暂高亮：任务一多，不给个落点找不到滚到了哪 */
.sched-item.sched-flash {
  border-color: var(--color-accent);
  animation: sched-flash 1.8s ease-out 1;
}
@keyframes sched-flash {
  0%, 55% { background: var(--color-bg-hover); }
  100% { background: var(--color-bg-secondary); }
}
.drag-handle { flex-shrink: 0; color: var(--color-text-muted); cursor: grab; margin-right: -6px; }
.sched-item:active .drag-handle { cursor: grabbing; }

/* 类型身份色：整套色只在这里定义一次，徽标、日历事件都从这里取同一组。
   蓝=打开应用/网页，琥珀=目录，紫=命令/脚本，玫红=Webhook，青=AI。 */
.item-icon {
  flex-shrink: 0; width: 34px; height: 34px; display: flex; align-items: center; justify-content: center;
  border-radius: var(--radius-md); color: var(--color-accent-text); background: var(--color-accent-fill);
}
.item-icon.a-app,
.item-icon.a-url { background: var(--color-accent); }
.item-icon.a-dir { background: var(--color-cat-dir); }
.item-icon.a-command,
.item-icon.a-script { background: var(--color-cat-command); }
.item-icon.a-http { background: var(--color-cat-http); }
.item-icon.a-ai { background: var(--color-cat-ai); color: var(--color-cat-ai-text); }

.item-main { flex: 1; min-width: 0; }
.item-line1 { display: flex; align-items: center; gap: var(--space-3); min-width: 0; }
.item-name { font-size: var(--text-md); font-weight: 600; color: var(--color-text-primary); white-space: nowrap; overflow: hidden; text-overflow: ellipsis; }
/* 类型徽标跟着图标同色：颜色只是辅助，信息仍在文字上，色弱用户也读得懂 */
.item-kind {
  flex-shrink: 0; font-size: var(--text-caption); padding: 1px 7px; border-radius: var(--radius-md);
  background: var(--color-bg-tertiary); border: 1px solid var(--color-border);
  color: var(--color-text-caption);
}
.item-kind.a-app,
.item-kind.a-url { color: var(--color-accent-ink); }
.item-kind.a-dir { color: var(--color-cat-dir); }
.item-kind.a-command,
.item-kind.a-script { color: var(--color-cat-command); }
.item-kind.a-http { color: var(--color-cat-http); }
.item-kind.a-ai { color: var(--color-cat-ai); }
.item-off { flex-shrink: 0; font-size: var(--text-caption); color: var(--color-text-caption); }
/* 执行目标用等宽：路径与命令行里的空格、斜杠、参数在比例字体里很容易看错，
   单行截断 + title 兜全量，行高不被长命令撑开。 */
.item-target {
  font-family: var(--font-mono); font-size: var(--text-xs); color: var(--color-text-secondary);
  margin-top: 2px; line-height: 1.35;
  white-space: nowrap; overflow: hidden; text-overflow: ellipsis; max-width: 100%;
}
.item-meta {
  font-size: var(--text-caption); color: var(--color-text-caption); margin-top: var(--space-1);
  display: flex; align-items: center; gap: var(--space-3); min-width: 0;
}
.meta-left-group { display: flex; align-items: center; gap: 10px; flex-wrap: wrap; min-width: 0; }
/* 中间那段空白把「规则」和「上次结果」推到两端：左对齐一列、右对齐一列，
   扫视时不用在一长串文字里找结果。 */
.meta-fill { flex: 1 1 auto; min-width: 0; }
.meta-next { color: var(--color-accent-ink); }
.meta-left { color: var(--color-text-muted); }
.meta-last {
  display: inline-flex; align-items: center; gap: 4px; flex-shrink: 1; min-width: 0;
  max-width: 340px; white-space: nowrap;
}
.meta-last .ml-text { overflow: hidden; text-overflow: ellipsis; }
.meta-last .ml-ago { flex-shrink: 0; color: var(--color-text-muted); font-variant-numeric: tabular-nums; }
.meta-last.ok { color: var(--color-success-ink); }
.meta-last.fail { color: var(--color-danger-ink); }
.meta-last.ok .ml-ago,
.meta-last.fail .ml-ago { color: var(--color-text-muted); }
.meta-ai-mode { color: var(--color-cat-ai); font-weight: 500; }
.meta-valid { color: var(--color-text-muted); }

.item-actions { display: flex; align-items: center; gap: 3px; flex-shrink: 0; }
.act {
  width: 28px; height: 28px; display: flex; align-items: center; justify-content: center;
  border: none; background: transparent; color: var(--color-text-muted);
  border-radius: var(--radius-sm); cursor: pointer; transition: background-color var(--transition-fast), color var(--transition-fast), border-color var(--transition-fast), opacity var(--transition-fast), box-shadow var(--transition-fast);
}
.act:hover:not(:disabled) { color: var(--color-text-primary); background: var(--color-bg-active); }
.act:disabled { color: var(--color-text-disabled); cursor: default; }
.act.danger:hover { color: var(--color-danger-ink); background: var(--color-danger-bg); }
/* 行操作默认收起，只留启用开关（状态信号）。
   disabled 的「立即执行」常驻可见，同步阻塞期间的转圈才有落点。 */
.item-actions .act { opacity: 0; transition: opacity var(--transition-fast); }
.sched-item:hover .item-actions .act,
.item-actions:focus-within .act,
.item-actions .act:disabled { opacity: 1; }

/* 同步执行中的转圈 */
.spin { animation: sched-spin 1s linear infinite; }
@keyframes sched-spin { to { transform: rotate(360deg); } }

/* 弹窗 */
.modal-area { height: auto; padding: var(--space-4) 10px; resize: vertical; line-height: 1.5; }
.modal-grid { display: grid; grid-template-columns: 1fr 1fr; gap: var(--space-3); }
.modal-grid > * { min-width: 0; }

/* 动作类型 6 项在 440px 弹窗里一行放不下（最后两个被裁掉）：
   改 3 列 2 行等宽铺排。注意 class 透传后 .sched-action-tabs 与 .qd-tabs 是同一个根元素，
   所以这里不能用 `.sched-action-tabs :deep(.qd-tabs)`——那会编译成后代选择器而失效。 */
.sched-action-tabs.qd-tabs {
  display: grid;
  grid-template-columns: repeat(3, minmax(0, 1fr));
  width: 100%;
  gap: var(--space-1);
}
.sched-action-tabs :deep(.qd-tab) {
  justify-content: center;
  padding: 0 var(--space-2);
}

/* 日期+时间拆成两个原生框：日期要宽一点放 yyyy-mm-dd，时间固定够放 HH:MM:SS。
   用 grid 而非 flex 是为了让两框严格对齐、日期框被挤压时时间框不被推走。 */
.sched-dt {
  display: grid;
  grid-template-columns: minmax(0, 1fr) 104px;
  gap: var(--space-2);
}

.wd-row { display: flex; gap: 5px; }
.wd-btn {
  width: 34px; height: 32px; border: 1px solid var(--color-border); background: var(--color-bg-tertiary);
  color: var(--color-text-secondary); border-radius: var(--radius-sm); font-size: var(--text-sm);
  cursor: pointer; font-family: inherit; transition: background-color var(--transition-fast), color var(--transition-fast), border-color var(--transition-fast), opacity var(--transition-fast), box-shadow var(--transition-fast);
}
.wd-btn:hover { color: var(--color-text-primary); }
.wd-btn.active { background: var(--color-accent-bg); color: var(--color-accent-ink); border-color: var(--color-accent-border); }

.toggle-row { display: flex; flex-wrap: wrap; align-items: center; gap: var(--space-3) var(--space-5); margin-top: var(--space-4); }
/* 渠道从属于总开关：左移一点 + 略小，视觉上挂在它下面 */
.toggle-sub { padding-left: var(--space-3); font-size: var(--text-caption); color: var(--color-text-caption); }
.toggle-label { display: flex; align-items: center; gap: var(--space-3); font-size: var(--text-sm); color: var(--color-text-secondary); cursor: pointer; margin: 0; }
.toggle-label input { cursor: pointer; }
/* 「机器人地址去设置配」的跳转链接：做成手型+下划线虚线，别用按钮——
   它不是本次操作的动作，只是一条注记。 */
.nf-link { font-size: var(--text-xs); color: var(--color-accent-ink); cursor: pointer; text-decoration: underline dotted; }
.nf-link:hover { color: var(--color-accent-hover); }

/* 900px 窄窗（含 125%/150% 高 DPI 缩放）：统计条原本是「不换行的统计文字 +
   固定 184px 图表」，再叠加 .sched-page 的 overflow:hidden，右端会被直接裁掉。
   这里让统计条可换行、图表让位，同时收紧行内边距与图标，操作按钮才不会跑出可视区。 */
@media (max-width: 900px) {
  .sched-stats { flex-wrap: wrap; row-gap: var(--space-2); padding-left: var(--page-gutter-tight); padding-right: var(--page-gutter-tight); }
  .stat-sum { flex-wrap: wrap; row-gap: var(--space-1); }
  .stat-bars { display: none; }
  .sched-toolbar,
  .sched-list { padding-left: var(--page-gutter-tight); padding-right: var(--page-gutter-tight); }
  .sched-error,
  .sched-run-notice { margin-left: var(--page-gutter-tight); margin-right: var(--page-gutter-tight); }
  .sched-item { gap: var(--space-2); padding: var(--space-4) var(--space-3); }
  .item-icon { width: 30px; height: 30px; }
  .item-meta { gap: var(--space-2); }
  .meta-left-group { gap: var(--space-2); }
  .meta-last { max-width: 160px; }
}
/* ---- 统计视图 ----
   用 CSS grid 而不是 <table>：行之间要能整行 hover 高亮、列宽由内容自动分配，
   table 的 border-collapse 与项目里其它列表的视觉不一致。 */
/* 与列表视图同一套内边距：统计视图原来没有左右 padding，内容直接顶到页面
   左边，与上方 tab 栏 / 列表行错开一截（用户报「文字和上面没对齐」）。 */
.sched-statview {
  flex: 1; min-height: 0; display: flex; flex-direction: column; gap: var(--space-2);
  overflow-y: auto; padding: 14px var(--page-gutter) var(--space-6);
}
/* 标题（13px 半粗）与说明（11px 常规）按基线对齐：center 对齐会让小字浮在
   大字行盒中间，看上去比标题高半行——这正是「不协调」的来源。
   右侧刷新按钮不参与基线，单独居中，否则会被大标题的基线拽偏。 */
.sv-head { display: flex; align-items: baseline; gap: var(--space-3); flex-wrap: wrap; }
.sv-head .qd-btn { align-self: center; }
.sv-title { font-size: var(--text-sm); font-weight: 600; color: var(--color-text-primary); }
.sv-hint { font-size: var(--text-caption); color: var(--color-text-caption); flex: 1; }
.sv-empty { flex: 1; display: flex; flex-direction: column; align-items: center; justify-content: center; gap: var(--space-3); color: var(--color-text-muted); font-size: var(--text-sm); }
.sv-table { display: flex; flex-direction: column; }
.sv-row {
  display: grid; grid-template-columns: minmax(0, 1fr) 92px 84px 74px 74px 96px;
  align-items: center; gap: var(--space-2);
  padding: 7px var(--space-3); border-bottom: 1px solid var(--color-border);
  font-size: var(--text-xs); color: var(--color-text-secondary);
}
.sv-row:hover { background: var(--color-bg-hover); }
.sv-row--head { color: var(--color-text-caption); font-size: var(--text-caption); position: sticky; top: 0; background: var(--color-bg-primary); z-index: 1; }
.sv-c-task { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; color: var(--color-text-primary); }
.sv-c-num { text-align: right; font-variant-numeric: tabular-nums; }
.sv-c-num.bad { color: var(--color-danger-ink); }
.sv-c-time { color: var(--color-text-caption); }
.sv-fail { font-style: normal; color: var(--color-danger-ink); }

</style>
