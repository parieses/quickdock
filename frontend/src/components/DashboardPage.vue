<script setup lang="ts">
import PageHeader from './PageHeader.vue'
/**
 * 总览仪表盘：一屏看清「今天要做什么 / 服务有没有挂 / 环境在跑什么 / 端口被谁占」。
 *
 * 为什么需要这一页：首屏是工作空间启动台，它回答的是「我要打开哪个项目」；
 * 而每天开工的第一分钟真正要回答的是另外几个问题——待办有没有到期、昨晚的
 * 服务是不是还活着、哪个端口被人占了。这些信息散在 4 个页面里，逐个翻一遍才
 * 能拼出来，于是有了这块聚合页。
 *
 * 版式：页头沿用全应用的 .qd-page-header（与监控/笔记同高，切页不跳）；
 * 「今日」卡在最上（问候 + 日期农历节气 + 天气），概览带在其下：指标不做成
 * 四张并排卡片，而是一条通栏刻度带——卡片是「并列的模块」，刻度带是「同一条
 * 状态线上的读数」，后者才符合这一页「扫一眼」的用途。问候原本独占刻度带第一列，
 * 只剩一行大字、下面整片空白，所以挪进「今日」卡头部并配一句实时状态副句。
 *
 * 九路卡片数据由 services.DashboardSnapshot 一次取回：后端并发 fan-out、800ms
 * 到点即回，前端只解一次 unwrap，再按各路的 error 独立降级——某一块失败只让
 * 那块区域显示「加载失败」，不该因为端口枚举失败把整页拖成空白。
 * 「今日」卡是例外：农历/节气前端本地算，宜忌走离线规则库 lunar-typescript（民俗
 * 数据，不是天文数据，见 utils/huangli.ts）；天气由 Go 后台每 30 分钟自行刷新并持有
 * 唯一快照（Go 直连 Open-Meteo），前端只在挂载/每分钟读一次快照、配置变更时报给
 * 后端，不再自己起 30 分钟定时器。它独立于 refreshAll 的并发，失败只让天气区降级。
 */
import { ref, reactive, computed, onMounted, onUnmounted, onActivated, onDeactivated, nextTick, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { KEEP_ALIVE } from '../pages/keepAlive'
defineOptions({ name: KEEP_ALIVE.dashboard })
import { Events, Dialogs } from '@wailsio/runtime'
import { unwrap } from '../utils/api'
import { copyToClipboard } from '../utils/clipboard'
import { getErrorMessage } from '../utils/error'
import { logErr } from '../utils/logger'
import { reportError } from '../utils/reportError'
import { openExternal } from '../utils/externalLinks'
import { navigate, navigateTo, pendingTarget, pendingOpenTodoId, pendingCreateTodo, pendingCreateNote, pendingNewAiTask, pendingCreateScript, pendingOpenScriptId } from '../composables/bridge'
import { dashPrefs, loadDashCards, DASH_CARD_TITLE_KEYS, type DashCardId } from '../composables/useDashPrefs'
import { useDragSort } from '../composables/useDragSort'
import { useToast } from '../composables/useToast'
import { describeDay, localISO } from '../utils/lunar'
import type { LunarDay } from '../utils/lunar'
import { describeHuangLi } from '../utils/huangli'
import type { HuangLiDay } from '../utils/huangli'
import {
  DEFAULT_WEATHER, WEATHER_SOURCES, WEATHER_SOURCE_META, normalizeSource, actualSource,
  readWeatherCache, writeWeatherCache,
  fetchWeather, refreshWeather, setWeatherConfig, searchCities, weatherGroup,
} from '../utils/weather'
import type { WeatherConfig, WeatherData, CityHit, WeatherSource } from '../utils/weather'
import { ToggleTodo } from '../../bindings/quickdock/services/todo/todoservice'
import { ListMonitors, ListMonitorStats, GetMonitorLogsSince } from '../../bindings/quickdock/services/monitor/monitorservice'
import { DSHStatus } from '../../bindings/quickdock/services/dsh/dshservice'
// 首屏九路一次取回；下面保留的 ListMonitors/GetMonitorLogsSince 只服务 60s
// 状态轮询与时间档切换，不再参与 refreshAll。
import { DashboardSnapshot, ReviewWeek } from '../../bindings/quickdock/services/dashboard/dashboardservice'
import { FeedCounts } from '../../bindings/quickdock/services/feed/feedservice'
import { GetValue, SetValue } from '../../bindings/quickdock/services/appservice'
import { OpenItem, OpenItemWithQuery } from '../../bindings/quickdock/services/collection/collectionservice'
import {
  GetConfig, SetConfig, TestConnection, GetCodes, Refresh as RefreshMail, Dismiss, RemoveAccount,
} from '../../bindings/quickdock/services/mailbox/mailboxservice'
import {
  List as ListShelf, AddPaths, Remove as RemoveShelf, Reorder as ReorderShelf,
  Open as OpenShelf, Reveal as RevealShelf, SetGroup as SetShelfGroup,
  RenameGroup as RenameShelfGroup, Clear as ClearShelf, Dedupe as DedupeShelf,
} from '../../bindings/quickdock/services/shelf/shelfservice'
import type { Todo, Monitor, ScheduledTask } from '../../bindings/quickdock/internal/db/models'
import type { CollectionItem } from '../types'
import type { AIUsageStatsResult, AICostEntry } from '../types/ai'
import {
  RefreshCw, ListTodo, Activity, Server, Plug, ChevronRight, ChevronDown, FolderOpen, Check,
  FolderGit2, CalendarDays, Settings2, MapPin, X,
  Sun, CloudSun, Cloud, CloudFog, CloudRain, CloudSnow, CloudLightning, CloudOff,
  Mail, Layers, Copy, Trash2, Plus, File, Folder, AlertCircle, ShieldAlert,
  Coins, ExternalLink, LayoutGrid, Eye, EyeOff, GripVertical, RotateCcw, Link,
  NotebookPen, Sparkles, FileCode2, Pencil, Tags, FolderTree, TrendingUp, Bookmark,
} from '@lucide/vue'
import TypeIcon from './TypeIcon.vue'
import MailDetailDialog from './MailDetailDialog.vue'
import WeeklyReviewDialog from './WeeklyReviewDialog.vue'
import TodayDialog from './TodayDialog.vue'
import type { WeeklyReview } from '../types/review'
import QdBarChart from './charts/QdBarChart.vue'
import QdSwitch from './QdSwitch.vue'
import QdMoreMenu from './QdMoreMenu.vue'

// 以下两个结构只在返回值里出现，Wails 绑定生成器不会单独生成类型（与 MonitorPage 的
// MonitorLog/MonitorStat 同一处理方式），故本地声明，字段与后端 json tag 一致。
interface RuntimeInfo {
  id: string
  name: string
  group: string
  installed: unknown[] | null
  enabled: boolean
  hasService: boolean
}
interface PortInfo {
  port: number
  protocol: string
  pid: number
  process: string
  path: string
  self: boolean
}
interface GitRepoRef { path: string; name: string; addedAt: string }

/** ListMonitorStats 的行：近 24h 每个监控的在线率汇总（字段与后端 json tag 一致）。 */
interface MonitorStat {
  monitorId: string
  totalChecks: number
  upChecks: number
  uptimeRatio: number // 0..100
  avgLatencyMs: number
  lastDownAt: string
}
/** 热力条只需要时间与结果两个字段，其余不取。 */
interface CheckPoint { checkedTs: number; status: string }

/** DashboardSnapshot 的单路结果：error 非空时该路 data 为 null */
interface DashPart { data: any; error?: string }
interface DashSnapshotData {
  todos: DashPart; scripts: DashPart; monitors: DashPart; env: DashPart
  ports: DashPart; items: DashPart; git: DashPart; ai: DashPart; activity: DashPart
}
interface GitStatusLite {
  branch: string; ahead: number; behind: number; changes: unknown[] | null; error: string
}
interface ResidentStatus { running?: boolean; enabled?: boolean; port?: number }

/** 常驻服务卡的一行：不仅 env 运行时，Everything / DSH 也按同一形状并进来。
 *  page + target 决定点进去落在哪：target 是目标页里的区块 id（空 = 只切页不定位）。 */
interface ResidentRow {
  id: string
  name: string
  meta: string
  page: string // 点击后去哪一页
  target: string
}
interface GitRepoRow {
  name: string
  path: string
  branch: string
  ahead: number
  behind: number
  changes: number
  error: string
}

// 跳设置页（日志查看器 / AI 用量面板都在设置里）：由 App 经注册表 listeners 注入，
// 与 WorkspacePage / AIPage 同一套 open-settings 约定，不直接 import 设置弹窗。
const emit = defineEmits<{ (e: 'open-settings', page?: string): void }>()

const { t, locale } = useI18n()
const toast = useToast()

// ---- 顶部信息条：公历 / 农历 / 节气 / 宜忌 / 天气 ----
// 农历、节气、宜忌都是本地离线计算，天气走 Go 后台快照。四者都不进 refreshAll
// 的 Promise.all：网络慢或断网时，下面六张卡片该多久刷还是多久刷。
const dayInfo = ref<LunarDay>(describeDay())
const weatherCfg = ref<WeatherConfig>({ ...DEFAULT_WEATHER })
const weather = ref<WeatherData | null>(null)
const weatherBusy = ref(false)
const weatherError = ref(false)
const showDaySettings = ref(false)
const cityQuery = ref('')
const cityHits = ref<CityHit[]>([])
const cityBusy = ref(false)
const citySearched = ref(false)

// ---- 今日宜忌：纯本地偏好，不报给 Go（后端只管天气快照） ----
interface DayPrefs { showYiJi: boolean }
const DEFAULT_DAY_PREFS: DayPrefs = { showYiJi: true }
// 默认显示、可在设置里关掉；关掉时连展开态一起收起，别留个半开的详情块。
const dayPrefs = ref<DayPrefs>({ ...DEFAULT_DAY_PREFS })
const showYiJiDetail = ref(false)

// ---- 设置浮层 ----
// .qd-page-body 是 overflow-y:auto，绝对定位浮层会被它裁掉；放在 .dash 里做流式块
// 又会把下面六张卡片整体推下去。所以 Teleport 到 body + position:fixed 锚定齿轮：
// 不占文档流、不受任何祖先裁剪。定位范式与 NotificationCenter 一致。
const DAY_PANEL_W = 340
const MAIL_PANEL_W = 340
const dayGearEl = ref<HTMLElement | null>(null)
const daySettingsEl = ref<HTMLElement | null>(null)
const daySettingsPos = ref<Record<string, string>>({})
// 邮件账号设置与「日期/天气」是两个独立浮层，共用同一套定位算法。
const showMailSettings = ref(false)
const mailGearEl = ref<HTMLElement | null>(null)
const mailSettingsEl = ref<HTMLElement | null>(null)
const mailBodyEl = ref<HTMLElement | null>(null)
const mailSettingsPos = ref<Record<string, string>>({})

// 两个浮层只差锚点、宽度和位置 ref，定位逻辑必须只有一份：右边沿对齐锚点、
// 下方空间不足时翻到锚点上方、面板超高时自己滚（不撑破视口）。
function placeFloating(anchor: HTMLElement | null, pos: { value: Record<string, string> }, width: number) {
  if (!anchor) return
  const r = anchor.getBoundingClientRect()
  const gap = 8
  const w = Math.min(width, window.innerWidth - 24)
  const left = Math.max(12, Math.min(r.right - w, window.innerWidth - w - 12))
  const below = window.innerHeight - r.bottom - gap
  if (below < 360 && r.top - gap > below) {
    const bottom = window.innerHeight - r.top + gap
    pos.value = {
      left: `${Math.round(left)}px`,
      bottom: `${Math.round(bottom)}px`,
      maxHeight: `calc(100vh - ${Math.round(bottom)}px - 12px)`,
    }
    return
  }
  const top = r.bottom + gap
  pos.value = {
    left: `${Math.round(left)}px`,
    top: `${Math.round(top)}px`,
    maxHeight: `calc(100vh - ${Math.round(top)}px - 12px)`,
  }
}

function placeDaySettings() { placeFloating(dayGearEl.value, daySettingsPos, DAY_PANEL_W) }
function placeMailSettings() { placeFloating(mailGearEl.value, mailSettingsPos, MAIL_PANEL_W) }

// 置物架的「添加」菜单：文件与文件夹只能分两次选（对话框互斥），但入口可以收成
// 一个按钮 + 两项菜单 —— 卡头上常驻两个链接，会让人以为它们是两个并列功能。
const SHELF_MENU_W = 156
const showShelfMenu = ref(false)
const shelfAddEl = ref<HTMLElement | null>(null)
const shelfMenuEl = ref<HTMLElement | null>(null)
const shelfMenuPos = ref<Record<string, string>>({})

function placeShelfMenu() {
  if (!showShelfMenu.value) return
  placeFloating(shelfAddEl.value, shelfMenuPos, SHELF_MENU_W)
}
function toggleShelfMenu() {
  if (showShelfMenu.value) {
    showShelfMenu.value = false
    return
  }
  placeFloating(shelfAddEl.value, shelfMenuPos, SHELF_MENU_W)
  showShelfMenu.value = true
}
function closeShelfMenu() { showShelfMenu.value = false }

function placeAllFloating() { placeDaySettings(); placeMailSettings(); placeShelfMenu() }

function closeDaySettings() { showDaySettings.value = false }
function closeMailSettings() { showMailSettings.value = false }

// 点击外部关闭：用 mousedown 而不是 click，否则面板里的按钮会在同一次事件里
// 随 DOM 一起消失、click 永远收不到（同 NotificationCenter）。
function onDayDocDown(e: MouseEvent) {
  const node = (e.target as Node | null) || document.body
  if (showDaySettings.value) {
    if (daySettingsEl.value?.contains(node)) return
    if (dayGearEl.value?.contains(node)) return
    closeDaySettings()
  }
  if (showMailSettings.value) {
    if (mailSettingsEl.value?.contains(node)) return
    if (mailGearEl.value?.contains(node)) return
    closeMailSettings()
  }
  // 菜单的锚点按钮要排除：它的 toggle 走 click，若 mousedown 先把它关掉，
  // 随后的 click 又打开一次 —— 表现就是「点按钮关不掉菜单」。
  if (showShelfMenu.value) {
    if (shelfMenuEl.value?.contains(node)) return
    if (shelfAddEl.value?.contains(node)) return
    closeShelfMenu()
  }
}

// 输入法组词时的 Esc 是「取消候选」，不能拿来收起内容。
// 收起顺序固定「先弹层、后任务」：设置浮层优先，其次才是内联的宜忌详情；
// 同一次 Esc 只做一件事，拦住冒泡，别顺手触发全局「收起任务」的快捷键。
function onDayKeydown(e: KeyboardEvent) {
  if (e.key !== 'Escape') return
  if (e.isComposing || e.keyCode === 229) return
  if (showMailSettings.value) closeMailSettings()
  else if (showShelfMenu.value) closeShelfMenu()
  else if (showDaySettings.value) closeDaySettings()
  else if (showYiJiDetail.value) showYiJiDetail.value = false
  else return
  e.preventDefault()
  e.stopPropagation()
}

// 页面滚动直接收起：fixed 浮层不会跟着齿轮走，边滚边重定位又会让整页每帧重渲染。
// 面板内部自己的滚动（城市结果列表 / 面板超高）不算，否则一滚列表就把设置关了。
function onDayScroll(e: Event) {
  const target = e.target as Node | null
  if (showDaySettings.value) {
    if (target && daySettingsEl.value?.contains(target)) return
    closeDaySettings()
  }
  if (showMailSettings.value) {
    if (target && mailSettingsEl.value?.contains(target)) return
    closeMailSettings()
  }
  if (showShelfMenu.value) {
    if (target && shelfMenuEl.value?.contains(target)) return
    closeShelfMenu()
  }
}

watch(showDaySettings, (v) => {
  if (!v) return
  placeDaySettings()               // 先算好，避免首帧 :style 为空、浮层闪在 body 左上角
  void nextTick(placeDaySettings)  // 面板插入后布局稳定了再校正一次
})
watch(showMailSettings, (v) => {
  if (!v) return
  placeMailSettings()
  void nextTick(placeMailSettings)
})
watch(showShelfMenu, (v) => {
  if (!v) return
  placeShelfMenu()
  void nextTick(placeShelfMenu)
})

// ---- 邮件验证码 / 安全提醒卡片 ----
// 后端持有 IMAP 长连接与唯一快照，这里只做「读快照 / 报配置 / 点一下复制」。
// 前端绝不碰外网：WebView2 跟随系统代理时外部请求会全超时，这条坑已经踩过一次。
interface MailCode {
  id: string; uid: number; account: string; from: string
  subject: string; code: string; preview: string; received: number
  /** code | password | login；旧构建没有这个字段，按 code 处理 */
  kind?: string
}
interface MailAccount {
  id: string; host: string; port: number; email: string; enabled: boolean
  connected: boolean; lastErr?: string
}
interface MailConfig {
  host: string; port: number; email: string; enabled: boolean; connected: boolean
  /** 最近一次后台抓取失败的原因，空串表示没错误 */
  lastErr?: string
  /** 多账号列表；后端为旧构建时缺失，按空数组处理 */
  accounts?: MailAccount[]
}
const MAIL_EXPIRE_MS = 10 * 60 * 1000
const MAIL_PREVIEW_COUNT = 3
const mailCodes = ref<MailCode[]>([])
// 卡片默认只展开前 3 条，多的收在「另有 N 条」后面——验证码卡是扫一眼就走的卡，
// 不该被十几封安全提醒撑成一张长列表。展开态同时被深链定位使用（见 focusMailCode）。
const mailCodesExpanded = ref(false)
const visibleMailCodes = computed(() => mailCodesExpanded.value
  ? mailCodes.value
  : mailCodes.value.slice(0, MAIL_PREVIEW_COUNT))
const mailCfg = ref<MailConfig>({ host: '', port: 993, email: '', enabled: false, connected: false })
const mailBusy = ref(false)
const mailError = ref('')
const mailCopied = ref('')
/**
 * 全页统一时钟：验证码 10 分钟过期、问候语与「今日」口径都挂在它上面，由 60 秒定时器推进。
 * 原先 todayStr/greeting 裸读 new Date() 没有响应式依赖——跨零点后日期栏换了新的一天，
 * 问候和逾期判断却停在昨天；统一到这个 ref 后，定时器一拍就一起重算。
 */
const nowTick = ref(Date.now())
const mailTestBusy = ref(false)
const mailTestMsg = ref('')
const mailTestOk = ref(false)
const mailForm = reactive({ id: '', email: '', host: '', port: 993, password: '', enabled: true })
// 后端旧构建没有 accounts 字段时退化为「单账号」展示，避免整块卡片空白。
const mailAccounts = computed<MailAccount[]>(() => mailCfg.value.accounts || [])
const mailEnabled = computed(() => mailAccounts.value.length
  ? mailAccounts.value.some(a => a.enabled)
  : mailCfg.value.enabled)
const mailAccountSummary = computed(() => mailAccounts.value
  .map(a => `${a.email} ${a.connected ? '✓' : a.lastErr ? '✗' : '…'}`)
  .join('\n') || mailCfg.value.email)

// 第一次配 IMAP 几乎都卡在同两步：网页端没开启 IMAP 服务、或把网页登录密码
// 当成了授权码。所以设置浮层里直接给可展开的步骤 + 官方图文教程入口。
// 链接只收已核对过的服务商官方帮助页；认不出的域名只显示内置步骤，不猜 URL
// （编一个 404 的帮助页比没有链接更糟）。
const MAIL_GUIDE_URLS: Record<string, string> = {
  'qq.com': 'https://help.mail.qq.com/detail/106/985',
  'foxmail.com': 'https://help.mail.qq.com/detail/106/985',
  'exmail.qq.com': 'https://help.mail.qq.com/detail/106/985',
  '163.com': 'https://help.mail.163.com/',
  '126.com': 'https://help.mail.163.com/',
  'yeah.net': 'https://help.mail.163.com/',
  'gmail.com': 'https://support.google.com/accounts/answer/185833',
}
const showMailGuide = ref(false)
const mailGuideUrl = computed(() => {
  const at = mailForm.email.lastIndexOf('@')
  if (at < 0) return ''
  return MAIL_GUIDE_URLS[mailForm.email.slice(at + 1).trim().toLowerCase()] || ''
})
function openMailGuide() {
  if (!mailGuideUrl.value) return
  // 走系统默认浏览器：裸 <a> 在 WebView 里会把整个应用界面导航走（见 externalLinks.ts）。
  void openExternal(mailGuideUrl.value).catch((e: unknown) => logErr('dashboard.mailGuide', e))
}

function isMailExpired(received: number) { return nowTick.value - received > MAIL_EXPIRE_MS }
// 安全提醒没有验证码，也不受 10 分钟时效约束；它只是「发生过的一件事」。
function isSecurityMail(m: MailCode) { return m.kind === 'password' || m.kind === 'login' || m.kind === 'reset' }
function mailKindText(kind?: string) {
  return kind === 'password' ? t('mailSecurityPassword')
    : kind === 'login' ? t('mailSecurityLogin')
    : kind === 'reset' ? t('mailSecurityReset') : ''
}
function mailTimeText(received: number) {
  return new Date(received).toLocaleTimeString(locale.value === 'en-US' ? 'en-US' : 'zh-CN', {
    hour: '2-digit', minute: '2-digit',
  })
}

async function loadMailConfig() {
  try {
    const cfg = unwrap<MailConfig>(await GetConfig())
    if (cfg) mailCfg.value = cfg
    // 刻意不回写 mailForm：设置浮层可能正开着、用户正在填第二个账号的授权码，
    // 后台轮询触发的一次 GetConfig 不该把他填了一半的内容冲掉。
  } catch (e) { logErr('dashboard.mailConfig', e) }
}

async function loadMailCodes() {
  try {
    // 顺带读一次配置：连接状态点要跟着后台重连结果变，但绝不能在这里重置
    // mailForm（用户可能正开着设置浮层填授权码）。
    const [listRaw, cfgRaw] = await Promise.all([GetCodes(), GetConfig()])
    const list = unwrap<MailCode[]>(listRaw)
    const cfg = unwrap<MailConfig>(cfgRaw)
    mailCodes.value = Array.isArray(list) ? list : []
    if (cfg) mailCfg.value = cfg
  } catch (e) { logErr('dashboard.mailCodes', e) }
}

async function refreshMailCodes() {
  if (mailBusy.value || !mailEnabled.value) return
  mailBusy.value = true
  try {
    unwrap(await RefreshMail())
    mailError.value = ''
    await loadMailCodes()
  } catch (e) {
    mailError.value = getErrorMessage(e)
    logErr('dashboard.mailRefresh', e)
  } finally { mailBusy.value = false }
}

async function copyCode(m: MailCode) {
  if (await copyToClipboard(m.code)) {
    mailCopied.value = m.id
    setTimeout(() => { if (mailCopied.value === m.id) mailCopied.value = '' }, 1600)
  } else {
    toast.error(t('mailCopyFailed'))
  }
}

/** 快捷复制只认「真有验证码的验证码邮件」：安全提醒（password/login/reset）没有 code，
 *  旧构建没有 kind 字段按 code 处理；取列表里第一条符合的（loadMailCodes 已按时间倒序）。 */
function isValidMailCode(m: MailCode) { return (m.kind || 'code') === 'code' && !!m.code.trim() }
const latestValidMailCode = computed(() => mailCodes.value.find(isValidMailCode) || null)
async function quickCopyCode() {
  const first = latestValidMailCode.value
  if (first) await copyCode(first)
}

/** 快捷新建待办：写标志切到待办页，由 TodoPage 打开新建弹窗（复用同一套桥接）。 */
function quickNewTodo() {
  pendingCreateTodo.value = true
  navigate('todo')
}

/** 总览的三个「新建」快捷动作走同一套跨页桥：写标志 → 切页 → 目标页消费即清。
 *  这样从总览点一下就能直接落到「正在新建」的状态，而不是先到页面再找按钮。 */
function quickNewNote() {
  pendingCreateNote.value = true
  navigate('notes')
}
function quickNewAiTask() {
  pendingNewAiTask.value = true
  navigate('ai')
}
/** 新建脚本要在脚本页弹窗里填名字/语言，所以只是挂个标志再跳过去。 */
function quickNewScript() {
  pendingCreateScript.value = true
  navigate('script')
}
/** 点脚本卡某一行：带上 id，让脚本页直接选中它而不是回到列表第一项。 */
function openScriptCard(id: string) {
  pendingOpenScriptId.value = id
  navigate('script')
}

async function dismissCode(id: string) {
  try {
    unwrap(await Dismiss(id))
    await loadMailCodes()
  } catch (e) { reportError(e, 'dashboard.mailDismiss') }
}

// ---- 邮件原文查看（单击整行打开，不占操作列）----
// 只把 id 和卡片快照传给弹窗；正文由弹窗按需 FETCH，拉完即弃，
// 不进 GetCodes 的内存快照（见 internal/mailbox 的包约定）。
// 行内按钮用 @click.stop 挡住冒泡（点复制/忽略不会顺带打开弹框），
// 另保留 @dblclick.stop 防连点时的第二次点击冒泡。
const mailDetailId = ref('')
const mailDetailFallback = ref<{ subject: string; from: string; account: string; received: number } | null>(null)
function openMailDetail(m: MailCode) {
  mailDetailFallback.value = { subject: m.subject, from: m.from, account: m.account, received: m.received }
  mailDetailId.value = m.id
}

// ---- 通知中心深链定位（imap）----
// 邮件通知的 refType 是 page:dashboard、refId 是那封邮件的 id：总览没有独立邮件页，
// 落点就是上面这张验证码卡里的对应行。验证码 10 分钟过期、也可能已被用户 dismiss，
// 所以「找不到」是常态——静默忽略即可，绝不硬造一张卡片或弹 toast。
const flashMailId = ref('')
let mailFlashTimer: number | null = null

async function focusMailCode(id: string) {
  // 目标可能先于快照到位：切页时 loadMailCodes() 还没跑完
  let hit = mailCodes.value.find(c => c.id === id)
  if (!hit) { await loadMailCodes(); hit = mailCodes.value.find(c => c.id === id) }
  if (!hit) return
  // 目标落在折叠区就先展开，再定位——否则「另有 N 条」深链过来的通知永远静默失败
  if (!mailCodesExpanded.value && mailCodes.value.indexOf(hit) >= MAIL_PREVIEW_COUNT) {
    mailCodesExpanded.value = true
  }
  await nextTick()
  const el = document.querySelector<HTMLElement>(`[data-mail-id="${id.replace(/"/g, '\\"')}"]`)
  if (!el) return
  el.scrollIntoView({ block: 'center', behavior: 'smooth' })
  flashMailId.value = id
  if (mailFlashTimer) clearTimeout(mailFlashTimer)
  mailFlashTimer = window.setTimeout(() => { flashMailId.value = '' }, 1800)
}

function consumePendingTarget() {
  const p = pendingTarget.value
  if (!p || p.page !== 'dashboard' || !p.target) return
  const id = p.target
  // 取走即清空：总览每次挂载都会重拉数据，留着会重复定位到一封已过期的邮件
  pendingTarget.value = null
  void focusMailCode(id)
}
watch(pendingTarget, consumePendingTarget, { immediate: true })
// 双重兜底：immediate 那次若撞上快照未就绪，挂载后再补一次（已消费则是 no-op）
onMounted(consumePendingTarget)
onUnmounted(() => { if (mailFlashTimer) clearTimeout(mailFlashTimer) })

function openMailSettings() {
  showDaySettings.value = false
  mailTestMsg.value = ''
  showMailSettings.value = !showMailSettings.value
  if (!showMailSettings.value) return
  // 先拉一次最新配置再初始化表单：组件刚挂载、GetConfig 还没回来时点齿轮，
  // 否则会拿空账号列表把表单清成「新增」态，看起来像之前一个邮箱都没配过。
  void loadMailConfig().then(() => {
    if (!showMailSettings.value) return
    const list = mailAccounts.value
    if (!list.length) resetMailForm()
    else if (!list.some(a => a.id === mailForm.id)) editMailAccount(list[0])
  })
}

// 切换编辑对象 / 保存后都把滚动区带回顶部：新账号出现在上方列表里，
// 停在表单中部就看不见它，填新账号时也会从半截字段开始。
function scrollMailBodyTop() {
  void nextTick(() => { if (mailBodyEl.value) mailBodyEl.value.scrollTop = 0 })
}

function resetMailForm() {
  Object.assign(mailForm, { id: '', email: '', host: '', port: 993, password: '', enabled: true })
  mailTestMsg.value = ''
  scrollMailBodyTop()
}

function editMailAccount(a: MailAccount) {
  Object.assign(mailForm, {
    id: a.id, email: a.email, host: a.host, port: a.port || 993,
    password: '', enabled: a.enabled,
  })
  mailTestMsg.value = ''
  scrollMailBodyTop()
}

// 列表里的圆点与状态文字必须同口径：lastErr 优先于 connected（同步失败时
// connected 可能还留着上一次的 true），禁用态单独走中性灰。
function mailAccountDot(a: MailAccount) {
  if (!a.enabled) return 'pending'
  if (a.lastErr) return 'down'
  return a.connected ? 'up' : 'pending'
}
// 卡头圆点与账号列表同一聚合口径：用逐账号判定，而不是 mailCfg 的单账号字段。
// 多账号下任一账号报错即 down，否则任一连上即 up；没账号的旧构建退回单账号字段。
const mailHeadDot = computed(() => {
  const list = mailAccounts.value
  if (!list.length) return mailCfg.value.connected ? 'up' : (mailCfg.value.lastErr ? 'down' : 'pending')
  const dots = list.map(mailAccountDot)
  if (dots.includes('down')) return 'down'
  if (dots.includes('up')) return 'up'
  return 'pending'
})
function mailAccountStateClass(a: MailAccount) {
  if (!a.enabled) return 'off'
  if (a.lastErr) return 'bad'
  return a.connected ? 'ok' : 'pending'
}
function mailAccountState(a: MailAccount) {
  if (!a.enabled) return t('mailDisabledShort')
  if (a.lastErr) return t('mailAcctError')
  return a.connected ? t('mailAcctConnected') : t('mailAcctSyncing')
}

async function removeMailAccount(a: MailAccount) {
  if (!(await toast.confirm(t('mailRemoveConfirm', { email: a.email })))) return
  try {
    unwrap(await RemoveAccount(a.id))
    if (mailForm.id === a.id) resetMailForm()
    await loadMailConfig()
    await loadMailCodes()
    toast.success(t('mailRemoved'))
  } catch (e) { reportError(e, 'dashboard.mailRemove') }
}

async function saveMailConfig() {
  const savedEmail = mailForm.email.trim()
  try {
    unwrap(await SetConfig(
      mailForm.id, mailForm.host.trim(), Number(mailForm.port) || 993,
      savedEmail, mailForm.password, mailForm.enabled,
    ))
    await loadMailConfig()
    // 保留浮层：多账号下用户常常要连着加第二个。保存后选中刚保存的账号，
    // 既能看到它的连接状态，也不会把授权码留在输入框里。
    const saved = mailAccounts.value.find(a => a.email.toLowerCase() === savedEmail.toLowerCase())
    if (saved) editMailAccount(saved)
    else resetMailForm()
    scrollMailBodyTop()
    toast.success(t('mailSaved'))
    if (mailEnabled.value) void refreshMailCodes()
  } catch (e) { reportError(e, 'dashboard.mailSave') }
}

async function testMailConfig() {
  if (mailTestBusy.value) return
  mailTestBusy.value = true
  mailTestMsg.value = ''
  try {
    unwrap(await TestConnection(
      mailForm.host.trim(), Number(mailForm.port) || 993,
      mailForm.email.trim(), mailForm.password,
    ))
    mailTestOk.value = true
    mailTestMsg.value = t('mailTestOk')
  } catch (e) {
    mailTestOk.value = false
    mailTestMsg.value = getErrorMessage(e)
    logErr('dashboard.mailTest', e)
  } finally { mailTestBusy.value = false }
}

// ---- 文件置物架 ----
// 只记路径，永不搬动用户文件。拖入走 Wails 的 WindowFilesDropped 宿主事件
// （WebView2 的 dataTransfer.files 只有文件名、拿不到绝对路径），后端入库后广播事件。
interface ShelfItem {
  id: string; path: string; name: string; kind: string; group: string
  sort: number; createdTs: number; lastOpenedTs: number; exists: boolean
}
const shelfItems = ref<ShelfItem[]>([])
const shelfDragOver = ref(false)
let offShelfChanged: (() => void) | null = null
let offMailChanged: (() => void) | null = null
// dsh 进程生命周期：常驻服务卡上那一行原来只在整页刷新时更新，
// 服务崩了（或 reaper 自动重拉成功）卡片会一直显示旧状态。
let offDshExited: (() => void) | null = null
let offDshStarted: (() => void) | null = null
// 脚本卡：脚本新建/改动/跑完都走事件刷新，不再为它加一条轮询——
// 定时脚本跑完的那一刻正是这张卡最该变的时候。
let offScriptChanged: (() => void) | null = null
let offScriptRun: (() => void) | null = null

async function loadShelf() {
  try {
    const list = unwrap<ShelfItem[]>(await ListShelf())
    shelfItems.value = Array.isArray(list) ? list : []
  } catch (e) { logErr('dashboard.shelfList', e) }
}

/**
 * 添加文件或文件夹。
 *
 * Windows 的文件对话框里「选文件」与「选目录」互斥（FOS_PICKFOLDERS 一开就选不了
 * 文件，见 pkg/application/dialogs_windows.go 的 openDialogKindFor），所以只能是
 * 两次对话框 —— 但入口可以合成一个按钮 + 两项菜单，不必让卡头常驻两个链接。
 *
 * CanChooseFiles 故意不传：两者都为 false 时 Wails 会默认回落到只选文件。
 */
async function addShelf(dir: boolean) {
  closeShelfMenu()
  try {
    const result = await Dialogs.OpenFile({
      Title: dir ? t('shelfPickDirTitle') : t('shelfPickTitle'),
      CanChooseDirectories: dir,
      AllowsMultipleSelection: true,
    })
    const paths = Array.isArray(result) ? result : result ? [result] : []
    if (!paths.length) return
    unwrap(await AddPaths(paths))
    await loadShelf()
  } catch (e) {
    // 用户点取消不是失败：Wails 会把它当错误抛出来，这里吞掉。
    reportError(e, 'dashboard.shelfAdd', { suppressCancel: true })
  }
}

async function openShelfItem(it: ShelfItem) {
  try {
    unwrap(await OpenShelf(it.id))
    void loadShelf()
  } catch (e) { reportError(e, 'dashboard.shelfOpen') }
}

async function revealShelfItem(it: ShelfItem) {
  try { unwrap(await RevealShelf(it.id)) }
  catch (e) { reportError(e, 'dashboard.shelfReveal') }
}

async function removeShelfItem(it: ShelfItem) {
  try {
    unwrap(await RemoveShelf(it.id))
    await loadShelf()
  } catch (e) { reportError(e, 'dashboard.shelfRemove') }
}

function dragHasFiles(e: DragEvent) {
  const types = e.dataTransfer?.types
  return !!types && Array.from(types).includes('Files')
}
function onShelfDrag(e: DragEvent) {
  if (!dragHasFiles(e)) return      // 内部拖拽排序照常走，不抢事件
  e.preventDefault()
  shelfDragOver.value = true
}
function onShelfLeave() { shelfDragOver.value = false }

// ---- 置物架分组 ----
// 分组只是归类标签，不存在独立的组表：组名由条目自己带着走，组空了自然消失
// （也就没有「删空组」这个动作）。未分组(group='')永远排最前，等价于升级前的
// 单层清单——老库补列后全部落在这一组，用户看到的顺序与以前一致。
interface ShelfGroup { name: string; items: ShelfItem[] }

function shelfSortKey(a: ShelfItem, b: ShelfItem): number {
  if (a.group !== b.group) return a.group === '' ? -1 : b.group === '' ? 1 : a.group.localeCompare(b.group, 'zh-Hans-CN')
  if (a.sort !== b.sort) return a.sort - b.sort
  return a.createdTs - b.createdTs
}

const shelfGroups = computed<ShelfGroup[]>(() => {
  const map = new Map<string, ShelfItem[]>()
  for (const it of [...shelfItems.value].sort(shelfSortKey)) {
    const g = it.group || ''
    const arr = map.get(g)
    if (arr) arr.push(it)
    else map.set(g, [it])
  }
  return [...map.entries()].map(([name, items]) => ({ name, items }))
})

/** 行内编辑：mode=item 改某条属于哪个组；mode=group 改组名（组内条目一起改名）。 */
const groupEdit = ref<{ mode: 'item' | 'group'; key: string; value: string } | null>(null)

function startItemGroupEdit(it: ShelfItem) {
  groupEdit.value = { mode: 'item', key: it.id, value: it.group || '' }
}
function startGroupRename(name: string) {
  // 未分组没有名字可改：想让条目离开某个组，用行内的「改归组」逐条移出
  if (!name) return
  groupEdit.value = { mode: 'group', key: name, value: name }
}
function cancelGroupEdit() { groupEdit.value = null }

async function commitGroupEdit() {
  const st = groupEdit.value
  if (!st) return
  groupEdit.value = null
  const v = st.value.trim()
  try {
    if (st.mode === 'item') {
      const it = shelfItems.value.find(x => x.id === st.key)
      if (!it || (it.group || '') === v) return
      unwrap(await SetShelfGroup(it.id, v))
    } else {
      // 组名留空 = 取消（后端也拒绝空组名）：把一个组「解散」得靠逐条改归组，
      // 否则一次误清空输入就把整组条目推进未分组，撤销不了。
      if (!v || v === st.key) return
      unwrap(await RenameShelfGroup(st.key, v))
    }
    await loadShelf()
  } catch (e) { reportError(e, 'dashboard.shelfGroup') }
}

/** 组内拖拽排序：只在本组内重排，跨组改归类走「分组」按钮——误拖不该动数据归属。 */
const shelfDragGroup = ref('')
const shelfSort = useDragSort({
  ids: () => (shelfGroups.value.find(g => g.name === shelfDragGroup.value)?.items || []).map(i => i.id),
  onReorder: (ids) => { void reorderShelf(ids) },
})

function onShelfRowDragStart(group: string, id: string, e: DragEvent, index: number) {
  shelfDragGroup.value = group
  shelfSort.onDragStart(id, e, index)
}
function onShelfRowDragOver(group: string, index: number, e: DragEvent) {
  if (group !== shelfDragGroup.value) return
  shelfSort.onDragOver(index, e)
}
function onShelfRowDrop(group: string, id: string, e: DragEvent) {
  if (group !== shelfDragGroup.value) { shelfSort.onDragEnd(); return }
  shelfSort.onDrop(id, e)
}

/**
 * 组内重排：先本地落顺序再发 IPC。
 * 后端 ReorderShelf 把传入 id 的 sort 依次改成 0..n-1，只影响这一组；
 * 不整表 reload 是因为 reload 会让整卡闪一下，而这条路径本来就是乐观更新。
 */
async function reorderShelf(ids: string[]) {
  const pos = new Map(ids.map((id, i) => [id, i]))
  for (const it of shelfItems.value) {
    const p = pos.get(it.id)
    if (p !== undefined) it.sort = p
  }
  shelfItems.value = [...shelfItems.value].sort(shelfSortKey)
  try { unwrap(await ReorderShelf(ids)) } catch (e) { reportError(e, 'dashboard.shelfReorder') }
}

async function clearShelf() {
  closeShelfMenu()
  if (!(await toast.confirm(t('shelfClearConfirm')))) return
  try {
    unwrap(await ClearShelf())
    await loadShelf()
    toast.success(t('shelfCleared'))
  } catch (e) { reportError(e, 'dashboard.shelfClear') }
}

/** 去重按 realpath 算，同一文件的不同写法（短路径 / 符号链接）合成一条。 */
async function dedupeShelf() {
  closeShelfMenu()
  try {
    const n = unwrap<number>(await DedupeShelf()) ?? 0
    await loadShelf()
    toast.success(n > 0 ? t('shelfDeduped', { n }) : t('shelfDedupeNone'))
  } catch (e) { reportError(e, 'dashboard.shelfDedupe') }
}

/** 天气图标按 weatherGroup 的 8 类一一对应，不随主题存色值（颜色全用 token）。 */
const WEATHER_ICONS = [Sun, CloudSun, Cloud, CloudFog, CloudRain, CloudSnow, CloudLightning, CloudOff]
/** app_state 的前端 key 白名单只放行 qd_ 前缀（internal/db/db.go:validateAppStateKey）。
 *  宜忌偏好与天气配置分开存：后者要整个对象报给 Go 后台，多塞字段只会污染那边的类型。 */
const WEATHER_CFG_KEY = 'qd_weather_config'
const DAY_PREFS_KEY = 'qd_day_prefs'

/** i18n 里的名称表用逗号分隔，取第 n 项；越界退回空串而不是 undefined 渲染出来。 */
function nameAt(key: string, index: number): string {
  if (index < 0) return ''
  return String(t(key)).split(',')[index] ?? ''
}

/**
 * 日期展示统一以 dayInfo.date 为真源：computed 里裸写 new Date() 没有响应式依赖，
 * 跨天后 refreshDayIfNeeded 换掉 dayInfo 也不会重算，数字会永远停在打开页面那天。
 */
const baseDate = computed(() => {
  const [y, m, d] = dayInfo.value.date.split('-').map(Number)
  return new Date(y, m - 1, d)
})
const dateLocale = computed(() => locale.value === 'en-US' ? 'en-US' : 'zh-CN')
const solarDay = computed(() => String(baseDate.value.getDate()).padStart(2, '0'))
const solarMonthYear = computed(() =>
  baseDate.value.toLocaleDateString(dateLocale.value, { year: 'numeric', month: 'long' }))
const weekdayText = computed(() =>
  baseDate.value.toLocaleDateString(dateLocale.value, { weekday: 'long' }))

const lunarLine = computed(() => {
  const d = dayInfo.value
  if (!d.month || !d.day) return ''
  return t('daybarLunarLine', {
    ganzhi: d.ganzhiYear,
    leap: d.leap ? t('daybarLunarLeap') : '',
    month: nameAt('lunarMonthNames', d.month - 1),
    day: nameAt('lunarDayNames', d.day - 1),
  })
})
const zodiacText = computed(() => {
  const z = nameAt('lunarZodiacNames', dayInfo.value.zodiac)
  return z ? t('daybarZodiac', { z }) : ''
})
const termLine = computed(() => {
  const d = dayInfo.value
  const today = nameAt('lunarTermNames', d.term)
  if (today) return t('daybarTermToday', { term: today })
  const next = nameAt('lunarTermNames', d.nextTerm)
  if (!next) return ''
  return d.nextTermIn <= 1
    ? t('daybarTermNextTomorrow', { term: next })
    : t('daybarTermNext', { term: next, n: d.nextTermIn })
})
const festivalText = computed(() =>
  dayInfo.value.festivals.map(k => t('festival' + k)).join(' · '))

// ---- 今日宜忌：默认只露一行摘要（宜 4 / 忌 3），全量与神煞要点开才铺开 ----
// computed 挂 dayInfo.date，跨天自动重算；describeHuangLi 内部按日期缓存，
// 同一天里组件反复挂载也不会重复解析规则表。
const YI_BRIEF = 4
const JI_BRIEF = 3
const huangli = computed<HuangLiDay | null>(() => {
  const [y, m, d] = dayInfo.value.date.split('-').map(Number)
  return describeHuangLi(new Date(y, m - 1, d))
})
const yiBrief = computed(() => huangli.value?.yi.slice(0, YI_BRIEF).join(' ') ?? '')
const jiBrief = computed(() => huangli.value?.ji.slice(0, JI_BRIEF).join(' ') ?? '')
const yiRest = computed(() => Math.max(0, (huangli.value?.yi.length ?? 0) - YI_BRIEF))
const jiRest = computed(() => Math.max(0, (huangli.value?.ji.length ?? 0) - JI_BRIEF))

const weatherIcon = computed(() => WEATHER_ICONS[weatherGroup(weather.value?.code ?? -1)] ?? CloudOff)
const weatherKind = computed(() => nameAt('weatherKinds', weatherGroup(weather.value?.code ?? -1)))
const weatherTime = computed(() => weather.value
  ? new Date(weather.value.updatedAt).toLocaleTimeString(
      locale.value === 'en-US' ? 'en-US' : 'zh-CN', { hour: '2-digit', minute: '2-digit' })
  : '')

const todos = ref<Todo[]>([])
const monitors = ref<Monitor[]>([])
// 脚本卡只要「名字 / 语言 / 上次跑成没」四五个字段，不必把整个 Script 结构搬过来。
interface DashScript {
  id: string; name: string; lang: string
  lastRun: string; lastStatus: string; failCount: number
}
const scripts = ref<DashScript[]>([])
const runtimes = ref<RuntimeInfo[]>([])
// 两个不归 env 监督器管的常驻进程：只取「跑没跑 / 端口」，其余字段这里用不上
const fileSearch = ref<{ running: boolean; enabled: boolean } | null>(null)
const dsh = ref<{ running: boolean; port: number } | null>(null)
const ports = ref<PortInfo[]>([])
const items = ref<CollectionItem[]>([])
const gitRepos = ref<GitRepoRow[]>([])
// 24h 可用率：stats 是后端聚合好的汇总，logs 用来画逐时段热力条
const monStats = ref<Record<string, MonitorStat>>({})
const monLogs = ref<Record<string, CheckPoint[]>>({})

// 首次加载从 true 起：六块读数在数据到位前必须显示占位符，不能先摆一排 0
// 冒充真实值（0 个待办 / 0 个端口和「还没读」在视觉上无法区分）。
const loading = ref(true)
const failed = ref<Record<string, boolean>>({})
// 后端 800ms 没回来但仍在后台补数据的路：显示「加载中」而不是「加载失败」。
const pending = ref<Record<string, boolean>>({})

// ---- 周复盘 / 订阅未读 ----
// 复盘要扫 7 天历史表，不在首屏九路里；订阅未读属于订阅域，九路当初也刻意没带上
// （见 services/dashboard/service.go），所以这两项各自一条查询、和九路并行。
const review = ref<WeeklyReview | null>(null)
const reviewLoading = ref(false)
const reviewFailed = ref(false)
const reviewOpen = ref(false)
// 今日时间线弹框：原侧栏「今日视图」页的内容，12-09 起收进总览，
// 从「接下来」卡片的「查看今日全部」进入。数据由弹框自己拉，不与九路快照耦合。
const todayOpen = ref(false)
// 未读订阅数与源数量只服务读数带那一格；订阅模块被关掉时保持 0，不弹错。
const feedUnread = ref(0)
const feedSources = ref(0)
const feedFailed = ref(false)

// 挂在 nowTick 上：60 秒定时器跨零点后这里会跟着重算，待办到期分布与逾期数
// （todayStr 的消费方）不会再停在昨天。格式直接复用 lunar.ts 的 localISO。
const todayStr = computed(() => localISO(new Date(nowTick.value)))

// 问候归到最上面那张「今日」卡的头部：它和日期、农历、天气同属「开工第一眼」。
// 公历/星期的唯一展示位仍是 db-date，别再往问候旁边挂小字日期。
const greeting = computed(() => {
  const h = new Date(nowTick.value).getHours()
  if (h < 6) return t('dash_greet_night')
  if (h < 12) return t('dash_greet_morning')
  if (h < 18) return t('dash_greet_afternoon')
  return t('dash_greet_evening')
})

// ---- 指标 ----
const openTodos = computed(() => todos.value.filter(x => x.status !== 'done'))
const todayDue = computed(() => openTodos.value.filter(x => x.dueDate === todayStr.value).length)
const overdueTodos = computed(() => openTodos.value.filter(x => x.dueDate && x.dueDate < todayStr.value))
const overdue = computed(() => overdueTodos.value.length)
const enabledMonitors = computed(() => monitors.value.filter(m => m.enabled))
const downMonitors = computed(() => enabledMonitors.value.filter(m => m.lastStatus === 'down'))
const residentRuntimes = computed(() => runtimes.value.filter(r => r.enabled))
const installedRuntimes = computed(() => runtimes.value.filter(r => (r.installed?.length || 0) > 0))

// 「今日」卡头部的副句：让大字问候后面跟一句有内容的状态，而不是一片空白。
// 全部复用上面算好的指标，不额外发请求；没异常时给一句轻的收尾。
const dayNote = computed(() => {
  if (overdue.value > 0 || downMonitors.value.length > 0) {
    return t('dash_day_note_busy', { overdue: overdue.value, down: downMonitors.value.length })
  }
  if (todayDue.value > 0) return t('dash_day_note_due', { n: todayDue.value })
  return t('dash_day_note_calm')
})
const overviewAlert = computed(() => overdue.value > 0 || downMonitors.value.length > 0)
const dirtyRepos = computed(() => gitRepos.value.filter(r => r.changes > 0 || r.ahead > 0 || !!r.error).length)
const firstDirtyRepoPath = computed(() => gitRepos.value.find(r => r.changes > 0 || r.ahead > 0 || !!r.error)?.path || '')
const lastRefresh = ref<Date | null>(null)
const lastRefreshText = computed(() => lastRefresh.value
  ? lastRefresh.value.toLocaleTimeString(locale.value === 'en-US' ? 'en-US' : 'zh-CN', {
      hour: '2-digit', minute: '2-digit',
    })
  : '--')
// 数据新鲜度：读数带只显示数字+更新时间，过期的数字会被当成实时状态。
// nowTick 由 60s 轮询推进，5/30 分钟两档对应「稍旧」和「明显过期」。
const DASH_DATA_STALE_MS = 5 * 60 * 1000
const DASH_DATA_OLD_MS = 30 * 60 * 1000
const dataFreshness = computed<'fresh' | 'stale' | 'old' | 'unknown'>(() => {
  if (!lastRefresh.value) return 'unknown'
  const age = nowTick.value - lastRefresh.value.getTime()
  if (age >= DASH_DATA_OLD_MS) return 'old'
  if (age >= DASH_DATA_STALE_MS) return 'stale'
  return 'fresh'
})
// 哪些读数块本次拉取失败：读数本身仍显示上次的值，必须就地标注，
// 否则「加载失败」只写在下面的卡片里，用户扫读数时看不到。
const readoutFailed = computed(() => ({
  todo: !!failed.value.todo,
  monitor: !!failed.value.monitor,
  env: !!failed.value.env,
  item: !!failed.value.item,
  git: !!failed.value.git,
  port: !!failed.value.port,
}))
const readoutPending = computed(() => ({
  todo: !!pending.value.todo,
  monitor: !!pending.value.monitor,
  env: !!pending.value.env,
  item: !!pending.value.item,
  git: !!pending.value.git,
  port: !!pending.value.port,
}))

// ---- 可用率热力条（纯 CSS，不引图表库：桌面端无外网，CDN 图表库不可用）----
/** 48 格固定不变，格宽随范围换算：1h=75s / 24h=30min / 7d=3.5h。 */
const RIBBON_CELLS = 48
const DAY_SEC = 86400
const MONITOR_RANGES = [
  { value: 3600, labelKey: 'dashRange1h' },
  { value: DAY_SEC, labelKey: 'dashRange24h' },
  { value: 7 * DAY_SEC, labelKey: 'dashRange7d' },
] as const
type MonitorRange = (typeof MONITOR_RANGES)[number]['value']
const monitorRange = ref<MonitorRange>(DAY_SEC)
const monitorRangeLabel = computed(() =>
  t(MONITOR_RANGES.find((r) => r.value === monitorRange.value)!.labelKey))
let monitorReqSeq = 0

/** 一条监控在当前时间窗内的热力格；某格挂过一次就算 down（宁可红多不漏报）。 */
function bucketsOf(id: string): ('up' | 'down' | 'none')[] {
  const logs = monLogs.value[id]
  const out: ('up' | 'down' | 'none')[] = Array(RIBBON_CELLS).fill('none')
  if (!logs?.length) return out
  const windowSec = monitorRange.value
  const start = Math.floor(Date.now() / 1000) - windowSec
  for (const l of logs) {
    const idx = Math.floor(((l.checkedTs - start) / windowSec) * RIBBON_CELLS)
    if (idx < 0 || idx >= RIBBON_CELLS) continue
    if (l.status === 'down') out[idx] = 'down'
    else if (out[idx] === 'none') out[idx] = 'up'
  }
  return out
}

/** 全部启用监控的热力格，一次算完存 Map：模板 v-for 与 globalRibbon 共用同一份结果。
 *  原来是模板里直接调 bucketsOf(m.id)，页面任何 ref 变化（时钟/天气/加载态）都触发
 *  O(监控数×日志量) 的全量重扫，且 globalRibbon 再算一遍。 */
const bucketMap = computed<Map<string, ('up' | 'down' | 'none')[]>>(() => {
  const map = new Map<string, ('up' | 'down' | 'none')[]>()
  for (const m of monitors.value) {
    if (!m.enabled) continue
    map.set(m.id, bucketsOf(m.id))
  }
  return map
})

/** 模板入口：启用监控取缓存结果，停用的监控显示全 none。 */
function bucketsFor(id: string): ('up' | 'down' | 'none')[] {
  return bucketMap.value.get(id) ?? Array(RIBBON_CELLS).fill('none')
}

/** 全局条：启用中的监控一起聚合——一格红 = 这一格里至少有一个服务挂过。 */
const globalRibbon = computed<( 'up' | 'down' | 'none' )[]>(() => {
  const ids = monitors.value.filter(m => m.enabled).map(m => m.id)
  if (!ids.length) return Array(RIBBON_CELLS).fill('none')
  const per: ('up' | 'down' | 'none')[][] = []
  for (const id of ids) {
    const b = bucketMap.value.get(id)
    if (b) per.push(b)
  }
  return Array.from({ length: RIBBON_CELLS }, (_, i) =>
    per.some(b => b[i] === 'down') ? 'down' : per.some(b => b[i] === 'up') ? 'up' : 'none')
})

/** 整体可用率 = 启用监控的 up 次数总和 / 检测总次数（后端已按 24h 窗口算好）。 */
const globalUptime = computed(() => {
  const ids = new Set(monitors.value.filter(m => m.enabled).map(m => m.id))
  let total = 0, up = 0
  for (const s of Object.values(monStats.value)) {
    if (!ids.has(s.monitorId)) continue
    total += s.totalChecks
    up += s.upChecks
  }
  return total ? (up / total) * 100 : -1
})

const globalUptimeText = computed(() =>
  globalUptime.value < 0 ? '—' : globalUptime.value.toFixed(1) + '%')

/** 单项可用率文案；没有检测记录显示占位。 */
function upPct(id: string): string {
  const s = monStats.value[id]
  return s && s.totalChecks ? s.uptimeRatio.toFixed(1) + '%' : '—'
}

/** 今日待办的到期分布条：三段各占的数量比例，颜色即语义（红=逾期、琥珀=今天、蓝=以后）。 */
const todoDist = computed(() => {
  const later = Math.max(0, openTodos.value.length - overdue.value - todayDue.value)
  return [
    { k: 'overdue', n: overdue.value, cls: 'danger' },
    { k: 'today', n: todayDue.value, cls: 'warn' },
    { k: 'later', n: later, cls: 'ok' },
  ].filter(x => x.n > 0)
})

/**
 * 常驻服务清单 = 环境的「常驻运行时」+ 两个自带常驻进程（Everything / DSH）。
 *
 * 为什么不只数 EnvList：Everything 与 DSH 不归 env 的监督器管——Everything 的开关是
 * 「文件搜索」总开关 + 自己的进程，DSH 是独立 web 服务（有自己的 running/端口）。
 * 只统计 env 的话，这两样明明在后台吃内存却不出现在这张卡上，排查「谁在跑」时漏人。
 */
const residentServices = computed<ResidentRow[]>(() => {
  const rows: ResidentRow[] = residentRuntimes.value.map(r => ({
    id: 'env:' + r.id,
    // 这一行只有「名字 + 版本数」两列，没有图标也没有说明。aria2 在后端的展示名
    // 可能被写成「下载引擎」这类功能名，摆在这里看不出是哪个程序，所以技术名优先；
    // 其余运行时的展示名本身就是技术名（Node.js / PostgreSQL），原样用即可。
    name: r.id === 'aria2' ? 'aria2' : r.name,
    meta: t('dash_env_versions', { n: r.installed?.length || 0 }),
    page: 'environments',
    // env 的区块 id 就是运行时 id：点哪一行就定位到那个运行时的面板
    target: r.id,
  }))
  // 进程在跑就算常驻：文件搜索总开关关掉时它仍是常驻进程，只是不参与检索。
  // 但 env 的运行时列表里本来就有一条 Everything（带版本数）——同一个程序再 push 一行，
  // 卡片上就会出现两条「Everything」，一条写「1 个版本」、一条写「文件搜索」，
  // 看起来像重复渲染。已有那行时把搜索状态并进它的 meta，不再新增行。
  if (fileSearch.value?.running) {
    const ev = rows.find(r => r.id === 'env:everything')
    if (ev) {
      ev.meta = `${ev.meta} · ${t('dash_svc_filesearch')}`
    } else {
      rows.push({ id: 'everything', name: 'Everything', meta: t('dash_svc_filesearch'), page: 'environments', target: 'everything' })
    }
  }
  // DSH 也进常驻卡，但落点是环境管理的 harness 区块而不是唤起窗口：
  // 这张卡回答的是「谁在后台占着资源 / 它现在什么状态」，点进去看状态比弹一个终端更贴题。
  if (dsh.value?.running) {
    rows.push({ id: 'dsh', name: 'DSH', meta: dsh.value.port ? `:${dsh.value.port}` : '', page: 'environments', target: 'harness' })
  }
  return rows.sort((a, b) => a.name.localeCompare(b.name))
})

/** 卡片里最多列 6 条：再多就成了一张要滚动的表，而仪表盘只负责「先看见」。 */
const residentList = computed(() => residentServices.value.slice(0, 6))

// ---- 列表 ----
/** 今日待办：逾期的最靠前，其次今天到期，再按创建顺序兜底。 */
const todoList = computed(() =>
  [...openTodos.value]
    .sort((a, b) => {
      const ad = a.dueDate || '9999-12-31'
      const bd = b.dueDate || '9999-12-31'
      return ad === bd ? 0 : ad < bd ? -1 : 1
    })
    .slice(0, 6))

/** 服务健康：红的在最前，其次是「还没检测过」，最后才是正常的。 */
const monitorList = computed(() => {
  const rank = (m: Monitor) => (m.lastStatus === 'down' ? 0 : m.lastStatus ? 2 : 1)
  return [...monitors.value].sort((a, b) => rank(a) - rank(b)).slice(0, 6)
})

/** 脚本任务：失败的排最前——总览上「哪些挂了」比「最近跑了什么」更值得先看见。 */
const scriptList = computed(() => {
  const rank = (s: DashScript) => (s.lastStatus === 'running' ? 0 : s.lastStatus && s.lastStatus !== 'ok' ? 1 : 2)
  return [...scripts.value]
    .sort((a, b) => rank(a) - rank(b) || (b.lastRun || '').localeCompare(a.lastRun || ''))
    .slice(0, 5)
})

// 常用开发端口：只看前 6 条时它们不该被系统进程的上百个端口挤出去。
const COMMON_DEV_PORTS = [3000, 5173, 8080, 8000, 8888, 4200]
const portList = computed(() =>
  [...ports.value].sort((a, b) => {
    // 本应用自己的端口最优先，其次常用开发端口，其余按端口号升序。
    const rank = (p: (typeof ports.value)[number]) =>
      p.self ? 0 : (COMMON_DEV_PORTS.includes(p.port) ? 1 : 2)
    return rank(a) - rank(b) || a.port - b.port
  }).slice(0, 6))

/** 需要关注的仓库：有改动 / 领先落后 / 出错的排前面，干净的沉底。 */
const gitList = computed(() =>
  [...gitRepos.value]
    .sort((a, b) => {
      const wa = (a.error ? 4 : 0) + (a.changes ? 2 : 0) + (a.ahead + a.behind ? 1 : 0)
      const wb = (b.error ? 4 : 0) + (b.changes ? 2 : 0) + (b.ahead + b.behind ? 1 : 0)
      return wb - wa
    })
    .slice(0, 6))
const gitBusyCount = computed(() =>
  gitRepos.value.reduce((n, r) => n + (r.changes ? 1 : 0), 0))

function dueText(x: Todo): string {
  if (!x.dueDate) return ''
  if (x.dueDate < todayStr.value) return t('dash_overdue')
  if (x.dueDate === todayStr.value) return t('dash_due_today')
  return x.dueDate.slice(5)
}

/** 逾期或今天到期都算「要紧张一下」，列表里标红提醒。 */
function isUrgent(x: Todo): boolean {
  return !!x.dueDate && x.dueDate <= todayStr.value
}

/** 脚本卡三点色：跑着的用警告色（中性偏「进行中」），失败红、成功绿、没跑过灰。 */
function scriptDot(st: string): string {
  if (st === 'ok') return 'up'
  if (st === 'running') return 'run'
  if (!st) return 'idle'
  return 'down'
}
/** 语言短标签：总览一行放不下 "javascript"，统一压成两三个字符。 */
function langTag(lang: string): string {
  switch (lang) {
    case 'python': return 'PY'
    case 'javascript': return 'JS'
    case 'shell': return 'SH'
    case 'go': return 'GO'
    case 'php': return 'PHP'
  }
  return '·'
}
/** 上次运行时间：只留到分钟。总览要的是「刚刚 / 21:40 / 11-22」这种一眼量级。 */
function lastRunText(s: string): string {
  if (!s) return t('dash_scripts_never')
  const t2 = s.replace('T', ' ').slice(0, 16)
  return t2.slice(0, 10) === todayStr.value ? t2.slice(11) : t2.slice(5)
}

// ---- 首屏聚合 ----
// 九路一次 IPC、一次 unwrap。后端 800ms 到点即回：
// error='loading' = 后台还在补（稍后重试，不算失败）；stale = 用上次成功值照常显示；
// 其余 error 才是真失败，只置那块的 failed 位，保留上次数据。
const AI_USAGE_DAYS = 7
const aiUsage = ref<AIUsageStatsResult | null>(null)
const aiUsageFailed = ref(false)
// 整张卡跟着「有没有配模型」显隐：没配 AI 的人看到一张「¥0.00 · 0 次」的卡，
// 只会以为它坏了；而它本该回答的问题（我花了多少）对这个人根本不存在。
const aiConfigured = ref(false)

interface DashScheduleRun { taskId: string; runAt: string; status: string }
const schedules = ref<ScheduledTask[]>([])
const scheduleRuns = ref<DashScheduleRun[]>([])
const activityFailed = ref(false)
let snapshotSeq = 0
let snapshotRetryTimer: ReturnType<typeof setTimeout> | null = null

/** 有路还在后台补数据时稍后再取一次：热缓存到位后就不用再走慢路径。 */
function scheduleSnapshotRetry() {
  if (snapshotRetryTimer !== null || disposed) return
  snapshotRetryTimer = setTimeout(() => {
    snapshotRetryTimer = null
    if (!disposed) void loadSnapshot()
  }, 1200)
}

async function loadSnapshot() {
  const seq = ++snapshotSeq
  let snap: DashSnapshotData | null = null
  try {
    snap = unwrap<DashSnapshotData>(await DashboardSnapshot())
  } catch (e) {
    logErr('dashboard.snapshot', e)
    // 整次 IPC 失败：所有读数标注失败但不清空旧值，loading 仍由 refreshAll 收尾。
    for (const key of ['todo', 'monitor', 'env', 'item', 'git', 'port', 'scripts', 'activity']) {
      failed.value[key] = true
      pending.value[key] = false
    }
    aiUsageFailed.value = true
    lastRefresh.value = new Date()
    return
  }
  if (!snap || seq !== snapshotSeq || disposed) return

  const part = (p: DashPart | undefined, key: string): any => {
    if (!p) {
      failed.value[key] = true
      logErr(`dashboard.${key}`, 'no data')
      return null
    }
    if (p.error === 'loading') {
      pending.value[key] = true
      delete failed.value[key]
      scheduleSnapshotRetry()
      return null
    }
    if (p.error) {
      pending.value[key] = false
      failed.value[key] = true
      logErr(`dashboard.${key}`, p.error)
      return null
    }
    pending.value[key] = false
    delete failed.value[key]
    return p.data
  }

  const todoData = part(snap.todos, 'todo') as Todo[] | null
  if (todoData) todos.value = todoData
  const scriptData = part(snap.scripts, 'scripts') as DashScript[] | null
  if (scriptData) scripts.value = scriptData

  const mon = part(snap.monitors, 'monitor') as {
    monitors?: Monitor[]; stats?: MonitorStat[]; logs?: Record<string, CheckPoint[]>
  } | null
  if (mon) {
    monitors.value = mon.monitors || []
    const map: Record<string, MonitorStat> = {}
    for (const s of mon.stats || []) map[s.monitorId] = s
    monStats.value = map
    // 快照固定 24h；用户切过档就别用 24h 日志覆盖当前档的条。
    if (monitorRange.value === DAY_SEC) monLogs.value = mon.logs || {}
  }

  const env = part(snap.env, 'env') as {
    runtimes?: RuntimeInfo[]; everything?: ResidentStatus | null; dsh?: ResidentStatus | null
  } | null
  if (env) {
    runtimes.value = env.runtimes || []
    fileSearch.value = env.everything
      ? { running: !!env.everything.running, enabled: !!env.everything.enabled } : null
    dsh.value = env.dsh ? { running: !!env.dsh.running, port: env.dsh.port || 0 } : null
  }

  const portData = part(snap.ports, 'port') as PortInfo[] | null
  if (portData) ports.value = portData
  const itemData = part(snap.items, 'item') as CollectionItem[] | null
  if (itemData) items.value = itemData

  const git = part(snap.git, 'git') as {
    repos?: GitRepoRef[]; statuses?: Record<string, GitStatusLite>
  } | null
  if (git) {
    gitRepos.value = (git.repos || []).map((r) => {
      const st = git.statuses?.[r.path]
      return {
        name: r.name, path: r.path, branch: st?.branch || '',
        ahead: st?.ahead || 0, behind: st?.behind || 0,
        changes: st?.changes?.length || 0, error: st?.error || '',
      } as GitRepoRow
    })
  }

  const ai = part(snap.ai, 'ai') as { configured?: boolean; usage?: AIUsageStatsResult } | null
  if (ai) {
    aiConfigured.value = !!ai.configured
    aiUsage.value = ai.usage ?? null
    aiUsageFailed.value = false
  } else {
    aiConfigured.value = false
    aiUsageFailed.value = true
  }

  const activity = part(snap.activity, 'activity') as {
    tasks?: ScheduledTask[]; runs?: DashScheduleRun[]
  } | null
  if (activity) {
    schedules.value = activity.tasks || []
    scheduleRuns.value = activity.runs || []
    activityFailed.value = false
  } else {
    activityFailed.value = true
  }
  lastRefresh.value = new Date()
}

/** 60s 状态轮询只走监控域：端口/运行时/端口枚举不值当每分钟刷一遍。 */
async function loadMonitors() {
  try {
    monitors.value = (unwrap(await ListMonitors()) as Monitor[] | null) || []
    delete failed.value.monitor
  } catch (e) {
    failed.value.monitor = true
    logErr('dashboard.monitors', e)
    return
  }
  try {
    const st = (unwrap(await ListMonitorStats()) as MonitorStat[] | null) || []
    const map: Record<string, MonitorStat> = {}
    for (const s of st) map[s.monitorId] = s
    monStats.value = map
  } catch (e) {
    logErr('dashboard.monStats', e)
  }
  await loadMonitorLogs()
}

/** 时间档切换直接复用已有的 sinceTs 参数，不另起后端接口。 */
async function loadMonitorLogs() {
  const seq = ++monitorReqSeq
  const enabled = monitors.value.filter(m => m.enabled).slice(0, 8)
  const since = Math.floor(Date.now() / 1000) - monitorRange.value
  const pairs = await Promise.all(enabled.map(async m => {
    try {
      const logs = (unwrap(await GetMonitorLogsSince(m.id, since, 1000)) as CheckPoint[] | null) || []
      return [m.id, logs] as const
    } catch (e) {
      logErr('dashboard.monLogs', e)
      return [m.id, [] as CheckPoint[]] as const
    }
  }))
  if (seq !== monitorReqSeq || disposed) return // 快速连切时旧响应作废
  monLogs.value = Object.fromEntries(pairs)
}

async function setMonitorRange(v: MonitorRange) {
  if (monitorRange.value === v) return
  monitorRange.value = v
  await loadMonitorLogs()
}

/** 只刷 DSH 那一行：进程被杀 / 自动重拉时由事件触发，不值得整页重拉。 */
async function loadDshOnly() {
  try {
    const v = unwrap<{ running?: boolean; port?: number }>(await DSHStatus())
    dsh.value = v ? { running: !!v.running, port: v.port || 0 } : null
  } catch (e) {
    logErr('dashboard.dsh', e)
  }
}

/** action='todo' 是「待办重复」在调度层的内部实现，入口与展示都在待办页（SchedulePage
 *  也做同样的过滤）。它不是可跳转的日程，也不是用户眼里的定时任务：混进「接下来」
 *  会点出一条死链，执行次数算进「近 7 天」还会让数字对不上可见的日程。 */
const todoDerivedIds = computed(() => new Set(
  schedules.value.filter(s => s.action === 'todo').map(s => s.id),
))

/** 近 7 天定时任务执行次数（skipped 不算执行，与 SchedulePage 统计口径一致）。 */
const schedRuns7d = computed(() => {
  const cutoff = new Date(nowTick.value)
  cutoff.setDate(cutoff.getDate() - 7)
  const cut = cutoff.getTime()
  return scheduleRuns.value.filter(r => {
    if (r.status === 'skipped' || todoDerivedIds.value.has(r.taskId)) return false
    const ts = new Date(r.runAt.replace(' ', 'T')).getTime()
    return ts >= cut
  }).length
})

interface NextItem { id: string; label: string; sub: string; ts: number; page: string; target: string }
/** 接下来要做的事：启用的定时任务下次触发 + 今日/逾期待办（有时刻的排前面）。 */
const nextItems = computed<NextItem[]>(() => {
  const out: NextItem[] = []
  for (const s of schedules.value) {
    if (s.action === 'todo') continue
    if (!s.enabled || !s.nextRun) continue
    const ts = new Date(s.nextRun.replace(' ', 'T')).getTime()
    if (!Number.isFinite(ts) || ts < nowTick.value) continue
    out.push({ id: 'sched-' + s.id, label: s.name, sub: t('dashNextSchedule'), ts, page: 'schedule', target: s.id })
  }
  for (const x of overdueTodos.value.slice(0, 3)) {
    out.push({
      id: 'todo-' + x.id, label: x.title, sub: t('dash_overdue'),
      ts: new Date(x.dueDate + 'T00:00:00').getTime(), page: 'todo', target: x.id,
    })
  }
  for (const x of openTodos.value.filter(x => x.dueDate === todayStr.value && x.startTime).slice(0, 3)) {
    const ts = new Date((x.dueDate + ' ' + x.startTime.slice(11)).replace(' ', 'T')).getTime()
    if (!Number.isFinite(ts)) continue
    out.push({ id: 'todo-today-' + x.id, label: x.title, sub: t('dash_due_today'), ts, page: 'todo', target: x.id })
  }
  return out.sort((a, b) => a.ts - b.ts).slice(0, 5)
})
function openNext(item: NextItem) {
  if (item.page === 'todo') { pendingOpenTodoId.value = item.target; navigate('todo') }
  else navigateTo(item.page, item.target)
}
function nextTimeText(ts: number): string {
  const d = new Date(ts)
  return d.toLocaleString(locale.value === 'en-US' ? 'en-US' : 'zh-CN', {
    month: 'numeric', day: 'numeric', hour: '2-digit', minute: '2-digit',
  })
}

/** 今日那一行（daily 的 key 是 YYYY-MM-DD，与 todayStr 同一口径，可直接查）。 */
const aiToday = computed<AICostEntry | null>(
  () => aiUsage.value?.daily.find(d => d.key === todayStr.value) ?? null,
)
const aiTodayCalls = computed(() => aiToday.value?.requests ?? 0)
const aiTodayTokens = computed(() => aiToday.value?.totalTokens ?? 0)
/** 七日合计：今日可能还没开张，周量才说明「最近的节奏」。 */
const aiWeekCost = computed(() => aiUsage.value?.estimatedCost ?? 0)
const aiWeekCalls = computed(() => aiUsage.value?.requests ?? 0)
/**
 * 七日柱按 token 计（不是按钱）：钱受单价影响，视觉上会变成「贵模型那根特别高」。
 *
 * 后端 daily 只含有调用记录的日期，直接铺出来柱数会少于 7 根、横轴还会跳日。
 * 这里按本地日期补齐窗口内每一天，没调用的那天就是一根 0 高的柱——
 * 「哪天闲了」本身也是这张图要回答的。归一与柱高交给 QdBarChart。
 */
interface AiBarDay {
  key: string
  tokens: number
  requests: number
  cost: number
}
const aiChart = computed(() => {
  const byDay = new Map((aiUsage.value?.daily ?? []).map((d) => [d.key, d]))
  const now = new Date()
  const labels: string[] = []
  const values: number[] = []
  const items: AiBarDay[] = []
  for (let i = AI_USAGE_DAYS - 1; i >= 0; i--) {
    const key = localISO(new Date(now.getFullYear(), now.getMonth(), now.getDate() - i))
    const d = byDay.get(key)
    labels.push(key.slice(5))
    values.push(d?.totalTokens ?? 0)
    items.push({
      key,
      tokens: d?.totalTokens ?? 0,
      requests: d?.requests ?? 0,
      cost: d?.estimatedCost ?? 0,
    })
  }
  return { labels, values, items }
})
const aiChartSeries = computed(() => [{
  name: t('chartLegendTokens'),
  values: aiChart.value.values,
  color: 'accent' as const,
}])
// 轴标签只有 MM-DD，tooltip 首行给完整日期（跨年时不会看不出年份）。
function aiTooltipTitle(index: number): string {
  return aiChart.value.items[index]?.key ?? ''
}
function aiTooltipExtra(index: number): string {
  const d = aiChart.value.items[index]
  if (!d) return ''
  // 请求数与费用压成一行。这张图的 tooltip 本来就比柱子高，四行叠上去会顶出
  // 卡片、第一行日期先被裁掉；「柱高代表 token 量」是图的说明，不该每次悬停
  // 都重复一遍，已挪到卡片头的 title 上。
  // 费用要转义：moneyText 在不足一分时返回「<0.01」，直接拼进 innerHTML
  // 会被当成标签开头，那一段连同后面的文字一起消失。
  const cost = moneyText(d.cost).replace(/</g, '&lt;')
  return `<div>${t('chartTooltipRequests')}: ${d.requests}`
    + ` · ${t('chartTooltipCost')}: ${cost}</div>`
}
const aiTopModels = computed(() => {
  const total = aiUsage.value?.totalTokens ?? 0
  return (aiUsage.value?.models ?? []).slice(0, 3).map(m => ({
    name: m.key || '—',
    pct: total ? Math.round((m.totalTokens / total) * 100) : 0,
    cost: m.estimatedCost,
  }))
})

/** 金额一律两位小数；不足一分显示 <0.01，避免「¥0.00」被读成没花钱。 */
function moneyText(v: number): string {
  if (!v) return '0.00'
  if (v < 0.01) return '<0.01'
  return v.toFixed(2)
}
/** token 数按 k/M 收敛：满屏六位数没人去数，量级才是要看的。 */
function tokensText(n: number): string {
  if (n >= 1000000) return (n / 1000000).toFixed(1) + 'M'
  if (n >= 1000) return (n / 1000).toFixed(1) + 'k'
  return String(n)
}

// ---- 顶部信息条的数据 ----
async function loadDayPrefs() {
  try {
    const raw = unwrap<string>(await GetValue(DAY_PREFS_KEY))
    if (raw) dayPrefs.value = { ...DEFAULT_DAY_PREFS, ...(JSON.parse(raw) as Partial<DayPrefs>) }
  } catch (e) {
    // 读失败退回默认（显示宜忌）；纯本地偏好，静默降级即可
    logErr('dashboard.dayPrefs', e)
  }
}

async function saveDayPrefs() {
  try {
    unwrap(await SetValue(DAY_PREFS_KEY, JSON.stringify(dayPrefs.value)))
  } catch (e) {
    reportError(e, 'dashboard.dayPrefsSave')
  }
}

async function toggleYiJi() {
  dayPrefs.value = { ...dayPrefs.value, showYiJi: !dayPrefs.value.showYiJi }
  if (!dayPrefs.value.showYiJi) showYiJiDetail.value = false
  await saveDayPrefs()
}

async function loadWeatherCfg() {
  try {
    const raw = unwrap<string>(await GetValue(WEATHER_CFG_KEY))
    if (raw) {
      const parsed = JSON.parse(raw) as Partial<WeatherConfig>
      // 老配置没有 source 字段、或用户手改过 JSON：一律按 auto 认，
      // 否则 select 的 value 匹配不到任何 option 会显示空白。
      weatherCfg.value = { ...DEFAULT_WEATHER, ...parsed, source: normalizeSource(parsed.source) }
    }
    // 后台刷新要知道坐标与开关；配置没变时后端不会清快照，切页回来是秒回。
    await setWeatherConfig(weatherCfg.value)
  } catch (e) {
    // 配置读失败退回默认（天气关闭）；与其余卡片一致，静默降级只记日志
    logErr('dashboard.weatherCfg', e)
  }
}

async function saveWeatherCfg() {
  try {
    unwrap(await SetValue(WEATHER_CFG_KEY, JSON.stringify(weatherCfg.value)))
    await setWeatherConfig(weatherCfg.value)
  } catch (e) {
    reportError(e, 'dashboard.weatherCfgSave')
  }
}

/**
 * 读后端快照（不发外网请求）。force 只给手动刷新 / 改城市 / 改数据源后的重试：
 * 那几个场景用户明确要「现在就要新数据」，才值得让 Go 立刻打一次外网。
 * 后台 30 分钟轮询由 services/weather 自己负责，这里不要再加任何定时器。
 *
 * 返回是否取到了新数据——「失败时保留旧快照」在界面上是看不出来的，
 * 调它的地方（改源、手动刷新）得能自己决定要不要提示。
 */
async function loadWeather(force = false): Promise<boolean> {
  const cfg = weatherCfg.value
  if (!cfg.enabled || !cfg.city) {
    weather.value = null
    weatherError.value = false
    return false
  }
  if (!force) {
    const cached = readWeatherCache(cfg.latitude, cfg.longitude)
    if (cached) weather.value = cached
  }
  if (weatherBusy.value) return false
  weatherBusy.value = true
  try {
    const data = force ? await refreshWeather() : await fetchWeather()
    weather.value = data
    weatherError.value = false
    writeWeatherCache(cfg.latitude, cfg.longitude, data)
    return true
  } catch (e) {
    // 后台失败不弹 toast；有旧数据时连日志都省了——否则失败冷却那 5 分钟里
    // 每分钟读一次快照会刷出 5 条一模一样的错误。手动刷新失败仍要留痕。
    if (!weather.value) weatherError.value = true
    if (force || !weather.value) logErr('dashboard.weather', e)
    return false
  } finally {
    weatherBusy.value = false
  }
}

async function toggleWeather() {
  weatherCfg.value = { ...weatherCfg.value, enabled: !weatherCfg.value.enabled }
  await saveWeatherCfg()
  if (weatherCfg.value.enabled) await loadWeather()
  else {
    weather.value = null
    weatherError.value = false
  }
}

/** 「开启天气」一步到位：打开设置的同时先把开关打开，用户只剩选城市。 */
async function openWeatherSettings(enable: boolean) {
  showDaySettings.value = true
  if (enable && !weatherCfg.value.enabled) await toggleWeather()
}

async function doSearchCity() {
  const q = cityQuery.value.trim()
  if (!q || cityBusy.value) return
  cityBusy.value = true
  citySearched.value = false
  try {
    cityHits.value = await searchCities(q, locale.value === 'en-US' ? 'en' : 'zh')
    citySearched.value = true
  } catch (e) {
    reportError(e, 'dashboard.citySearch')
  } finally {
    cityBusy.value = false
  }
}

async function pickCity(c: CityHit) {
  weatherCfg.value = {
    ...weatherCfg.value,
    enabled: true, city: c.name, latitude: c.latitude, longitude: c.longitude,
  }
  cityHits.value = []
  cityQuery.value = ''
  await saveWeatherCfg()
  await loadWeather(true)
}

/** 设置面板里数据源下拉的显示名。需要 key 的两项带后缀，选之前就知道要准备什么。 */
function sourceLabel(s: WeatherSource): string {
  if (s === 'open-meteo') return t('daybarWeatherSourceOpenMeteo')
  if (s === 'wttr') return t('daybarWeatherSourceWttr')
  if (s === 'qweather') return t('daybarWeatherSourceQWeather')
  if (s === 'caiyun') return t('daybarWeatherSourceCaiyun')
  return t('daybarWeatherSourceAuto')
}

/** 当前源要用的 key：两个收费源字段不同，但界面同一时间只显示其中一个。 */
const apiKeyModel = computed({
  get: () => (weatherCfg.value.source === 'caiyun' ? weatherCfg.value.caiyunToken : weatherCfg.value.qweatherKey),
  set: (v: string) => {
    weatherCfg.value = weatherCfg.value.source === 'caiyun'
      ? { ...weatherCfg.value, caiyunToken: v }
      : { ...weatherCfg.value, qweatherKey: v }
  },
})

/** 「去申请 key」：走系统浏览器，不用裸 <a>（WebView 会把应用界面导航走）。 */
function openWeatherConsole() {
  const url = WEATHER_SOURCE_META[weatherCfg.value.source].consoleUrl
  if (!url) return
  void openExternal(url).catch((e: unknown) => logErr('dashboard.weatherConsole', e))
}

/**
 * 改数据源 / 改 key：立刻存盘并强制重取一次。
 * 不强制的话用户改完看到的是旧源的快照，最长要等 30 分钟才换过来。
 */
async function applyWeatherChange() {
  await saveWeatherCfg()
  const src = weatherCfg.value.source
  if (WEATHER_SOURCE_META[src].needsKey && !apiKeyModel.value.trim()) {
    // 配置照样存下（否则下次进页面又回到旧源），但不打外网：后端只会回
    // 「需要 key」。提示就地面板里显示（见模板里的 db-key-warn），不弹 toast——
    // 用户正把光标放在那个空输入框上，再弹一条浮层是噪音。
    return
  }
  if (!weatherCfg.value.enabled || !weatherCfg.value.city) return
  const ok = await loadWeather(true)
  // 取不到时界面会继续显示上一份数据（旧源），看着像「换成功了」。明说一句，
  // 并指向上面那行「当前数据来自 …」，用户能看到实际还停在哪个源。
  if (!ok) toast.error(t('daybarWeatherSourceFailed', { source: sourceLabel(src) }))
}

/** 跨天重算农历/节气/宜忌，并推进全页时钟：搭 60 秒轮询的便车，不另起定时器。
 *  切回页面（startPage）也会调它，所以 nowTick 必须在这里推进而不是只在定时器里——
 *  否则跨零点后从别的页切回来，要再等最多 60 秒问候和到期分布才翻篇。 */
function refreshDayIfNeeded() {
  nowTick.value = Date.now()
  if (dayInfo.value.date !== localISO(new Date(nowTick.value))) {
    dayInfo.value = describeDay()
    showYiJiDetail.value = false // 昨天展开的全量宜忌别留在今天
  }
}

async function refreshAll(silent = false) {
  if (!silent) loading.value = true
  try {
    // 一次 IPC 取回九路；单路失败在 loadSnapshot 内就地降级，这里只兜整体异常。
    // 订阅未读 / 复盘与九路并行：它俩各走一条独立查询，串在后面只会让首屏多等一轮。
    await Promise.all([loadSnapshot(), loadDigest()])
  } catch (e) {
    logErr('dashboard.refreshAll', e)
  } finally {
    loading.value = false
    lastRefresh.value = new Date()
  }
}

/**
 * 订阅未读 + 复盘：未读数是读数带的一格，复盘只在卡片可见时才拉。
 *
 * 卡片隐藏时还去扫一遍 7 天历史表等于白花 IO，所以这里先问 cardVisible；
 * 用户从设置里把卡片打开后，下一次刷新（进入本页 / 刷新按钮 / 60 秒轮询）就会补上。
 */
async function loadDigest() {
  try {
    const c = unwrap<{ sources: number; unread: number }>(await FeedCounts())
    feedUnread.value = c?.unread ?? 0
    feedSources.value = c?.sources ?? 0
    feedFailed.value = false
  } catch (e) {
    // 读数带上的「加载失败」比一个假的 0 有用：0 条未读和「没读到」是两件事。
    feedUnread.value = 0
    feedSources.value = 0
    feedFailed.value = true
    logErr('dashboard.feedCounts', e)
  }
  if (!cardVisible('review')) return
  reviewLoading.value = true
  reviewFailed.value = false
  try {
    review.value = unwrap<WeeklyReview>(await ReviewWeek()) ?? null
  } catch (e) {
    reviewFailed.value = true
    logErr('dashboard.review', e)
  } finally {
    reviewLoading.value = false
  }
}

// 卡片显隐是异步读回来的（app_state 一次 IPC），首屏 refreshAll 很可能跑在偏好到位之前，
// 那一轮会被判成「卡片隐藏」而跳过。偏好一落地就补一次，否则卡片会一直停在「正在汇总」，
// 要等 60 秒轮询才有数。
watch(() => dashPrefs.visibleCards.value.includes('review'), (on) => {
  if (on && !review.value && !reviewLoading.value) void loadDigest()
})

// ---- 交互 ----
/** 切到某个页面。target 非空时要求目标页定位到那一项（仓库 / 端口区块 / 运行时）。 */
function go(page: string, target = '') {
  if (target) navigateTo(page, target)
  else navigate(page)
}

/** 逾期读数：落到第一条逾期待办并高亮，而不是只切到待办页的默认「今天」。
 *  复用命令面板同一条 pendingOpenTodoId 通道，目标页已有滚动定位与取消高亮逻辑。 */
function goOverdue() {
  const first = overdueTodos.value[0]
  if (first) pendingOpenTodoId.value = first.id
  navigate('todo')
}

// ---- 卡片显隐/排序 ----
const showCardSettings = ref(false)
const cardSettingsEl = ref<HTMLElement | null>(null)
const cardGearEl = ref<HTMLElement | null>(null)
function cardVisible(id: DashCardId) { return dashPrefs.visibleCards.value.includes(id) }
function cardOrder(id: DashCardId): number {
  // 排序走 CSS order（grid item 支持），避免重排 DOM 打断各卡内部状态（展开的菜单等）。
  return dashPrefs.orderedCards.value.indexOf(id)
}
function cardTitle(id: DashCardId): string { return t(DASH_CARD_TITLE_KEYS[id]) }

function toggleCard(id: DashCardId) {
  if (cardVisible(id)) {
    if (!dashPrefs.hideCard(id)) toast.error(t('dashCardKeepOne'))
  } else {
    dashPrefs.showCard(id)
  }
}

// 与 SettingsNav 同一条拖拽管道：ids() 给完整顺序（含隐藏项），
// onReorder 落回 useDashPrefs（app_state KV），隐藏项恢复时仍在原位。
const { dragId, dragOverIndex, onDragStart, onDragOver, onDrop, onDragEnd, moveByKey } = useDragSort({
  ids: () => dashPrefs.orderedCards.value.slice(),
  onReorder: (ids) => { dashPrefs.reorderCards(ids) },
})

function closeCardSettings() { showCardSettings.value = false }
function onCardSettingsDocDown(e: MouseEvent) {
  if (!showCardSettings.value) return
  const el = e.target as HTMLElement
  if (el.closest?.('.dash-card-settings') || el.closest?.('.dash-card-gear')) return
  closeCardSettings()
}
function onCardSettingsKeydown(e: KeyboardEvent) {
  if (e.key === 'Escape') closeCardSettings()
}

async function toggleTodo(x: Todo) {
  try {
    unwrap(await ToggleTodo(x.id))
    await loadSnapshot()
  } catch (e) {
    reportError(e, 'dashboard.toggleTodo')
  }
}

// 带 {query} 的 quicklink 不能直接打开原始模板：先弹同款内联输入框收一个 q，
// 再由后端把 {query} 替换掉。条目内容以库为准，前端只回传 id + query。
const inlineQuicklink = ref<CollectionItem | null>(null)
const inlineQuery = ref('')
const inlineInputRef = ref<HTMLInputElement | null>(null)

async function beginInlineQuicklink(it: CollectionItem) {
  inlineQuicklink.value = it
  inlineQuery.value = ''
  await nextTick()
  inlineInputRef.value?.focus()
}

function cancelInlineQuicklink() {
  inlineQuicklink.value = null
  inlineQuery.value = ''
}

async function commitInlineQuicklink() {
  const it = inlineQuicklink.value
  if (!it) return
  const q = inlineQuery.value || ''
  try {
    unwrap(await OpenItemWithQuery(it.id, q))
  } catch (e) {
    reportError(e, 'dashboard.openItem')
  }
  inlineQuicklink.value = null
  inlineQuery.value = ''
}

async function openItemDirect(it: CollectionItem) {
  try {
    unwrap(await OpenItem(it.id))
  } catch (e) {
    // 「全局最近使用」可能含别的工作空间的条目，但后端按 id 直接打开、不切空间也不跳转，
    // 所以不存在「被踢回另一个空间」。这里只需保证失败一定有说明：
    // 条目被删（后端回「条目不存在或已被删除」）照常透出，消息为空时兜一句「打开失败」。
    reportError(e, 'dashboard.openItem', { fallback: t('ltOpenFailed') })
  }
}

function openItem(it: CollectionItem) {
  if ((it.value || '').includes('{query}')) {
    void beginInlineQuicklink(it)
    return
  }
  void openItemDirect(it)
}

// ===== PREVIEW-ONLY（截图预览用：浏览器里没有 Wails 桥，加 ?preview=1 注入假数据以便 chrome headless 截图调样式；仅 DEV 生效，保留供后续视觉迭代）=====
const PREVIEW = import.meta.env.DEV && window.location.search.includes('preview=1')
function seedPreview() {
  const d = new Date()
  const day = (n: number) => {
    const x = new Date(d.getTime() + n * 86400000)
    return `${x.getFullYear()}-${String(x.getMonth() + 1).padStart(2, '0')}-${String(x.getDate()).padStart(2, '0')}`
  }
  todos.value = [
    { id: '1', title: '修 composer 在中文输入法下的回车误发送', status: 'open', priority: 'high', dueDate: day(-2) },
    { id: '2', title: '梳理 notes 重命名后遗留的接口字段', status: 'open', priority: 'normal', dueDate: day(-1) },
    { id: '3', title: '给 MCP 补 logs 工具', status: 'open', priority: 'normal', dueDate: day(0) },
    { id: '4', title: '复盘端口扫描插件的内存占用', status: 'open', priority: 'normal', dueDate: day(0) },
    { id: '5', title: '把 Git 面板的 diff 加行号', status: 'open', priority: 'normal', dueDate: day(2) },
    { id: '6', title: '整理数据目录迁移的验收清单', status: 'open', priority: 'normal', dueDate: '' },
  ] as unknown as Todo[]
  monitors.value = [
    { id: '1', name: '博客', kind: 'http', url: 'https://blog.example.dev', target: '', enabled: true, lastStatus: 'down' },
    { id: '2', name: 'MySQL', kind: 'tcp', url: '', target: '127.0.0.1:3306', enabled: true, lastStatus: 'down' },
    { id: '3', name: 'API 网关', kind: 'http', url: 'https://api.example.dev/health', target: '', enabled: true, lastStatus: 'up' },
    { id: '4', name: 'nginx', kind: 'process', url: '', target: 'nginx.exe', enabled: true, lastStatus: 'up' },
    { id: '5', name: 'Redis', kind: 'tcp', url: '', target: '6379', enabled: true, lastStatus: 'up' },
    { id: '6', name: '备份脚本', kind: 'cmd', url: '', target: 'backup.cmd --check', enabled: true, lastStatus: '' },
  ] as unknown as Monitor[]
  runtimes.value = [
    { id: 'nginx', name: 'Nginx', group: 'web', installed: [1, 2], enabled: true, hasService: true },
    { id: 'mysql', name: 'MySQL', group: 'db', installed: [1, 2, 3], enabled: true, hasService: true },
    { id: 'redis', name: 'Redis', group: 'db', installed: [1], enabled: true, hasService: true },
    { id: 'php', name: 'PHP', group: 'lang', installed: [1, 2], enabled: false, hasService: false },
    { id: 'node', name: 'Node.js', group: 'lang', installed: [1, 2, 3, 4], enabled: false, hasService: false },
    { id: 'go', name: 'Go', group: 'lang', installed: [1], enabled: false, hasService: false },
    { id: 'postgresql', name: 'PostgreSQL', group: 'db', installed: [], enabled: false, hasService: true },
    { id: 'mongo', name: 'MongoDB', group: 'db', installed: [1], enabled: false, hasService: true },
    { id: 'traefik', name: 'Traefik', group: 'web', installed: [1], enabled: false, hasService: true },
  ] as unknown as RuntimeInfo[]
  fileSearch.value = { running: true, enabled: true }
  dsh.value = { running: true, port: 8123 }
  // 热力条种子：给每个监控造一份 5 分钟间隔的 24h 检测记录，down 窗口用确定性
  // 区间（不用随机数，保证每次截图布局一致）；id 1/2 各挂两段、其余全绿。
  const nowSec = Math.floor(Date.now() / 1000)
  const badWindows: Record<string, number[][]> = {
    '1': [[nowSec - 3600 * 20, nowSec - 3600 * 19.4], [nowSec - 3600 * 6, nowSec - 3600 * 5.4]],
    '2': [[nowSec - 3600 * 11, nowSec - 3600 * 10.3]],
    '3': [[nowSec - 3600 * 2, nowSec - 3600 * 1.8]],
  }
  const seedLogs = (id: string): CheckPoint[] => {
    const arr: CheckPoint[] = []
    for (let t = nowSec - DAY_SEC; t <= nowSec; t += 300) {
      const bad = (badWindows[id] || []).some(([a, b]) => t >= a && t <= b)
      arr.push({ checkedTs: t, status: bad ? 'down' : 'up' })
    }
    return arr
  }
  // 「备份脚本」(id 6) 是待检测状态，不给它造数据——保持「无检测记录」的真实形态
  const seededIds = ['1', '2', '3', '4', '5']
  monStats.value = Object.fromEntries(seededIds.map(id => {
    const logs = seedLogs(id)
    const up = logs.filter(l => l.status === 'up').length
    return [id, {
      monitorId: id, totalChecks: logs.length, upChecks: up,
      uptimeRatio: (up / logs.length) * 100, avgLatencyMs: 42, lastDownAt: '',
    }]
  }))
  monLogs.value = Object.fromEntries(seededIds.map(id => [id, seedLogs(id)]))
  ports.value = [
    { port: 3306, protocol: 'TCP', pid: 4412, process: 'mysqld.exe', path: '', self: false },
    { port: 6379, protocol: 'TCP', pid: 8104, process: 'redis-server.exe', path: '', self: false },
    { port: 9245, protocol: 'TCP', pid: 22164, process: 'quickdock.exe', path: '', self: true },
    { port: 9230, protocol: 'TCP', pid: 22164, process: 'quickdock.exe', path: '', self: true },
    { port: 5173, protocol: 'TCP', pid: 15092, process: 'node.exe', path: '', self: false },
    { port: 8080, protocol: 'TCP', pid: 7712, process: 'nginx.exe', path: '', self: false },
  ]
  items.value = [
    { id: '1', name: 'quickdock', value: 'E:\\pp\\quickdock', type: 'folder' },
    { id: '2', name: 'hnwf', value: 'E:\\pp\\hnwf', type: 'folder' },
    { id: '3', name: '设计稿', value: 'https://figma.com/x', type: 'url' },
    { id: '4', name: '常用命令', value: 'git status --short', type: 'command' },
    { id: '5', name: 'release.md', value: 'E:\\pp\\quickdock\\docs\\release.md', type: 'file' },
  ] as unknown as CollectionItem[]
  gitRepos.value = [
    { name: 'quickdock', path: 'E:\\pp\\quickdock', branch: 'dev', ahead: 2, behind: 0, changes: 7, error: '' },
    { name: 'hnwf', path: 'E:\\pp\\hnwf', branch: 'main', ahead: 0, behind: 3, changes: 0, error: '' },
    { name: 'env-runtime', path: 'E:\\pp\\env-runtime', branch: 'feat/wsl', ahead: 1, behind: 0, changes: 0, error: '' },
    { name: 'docs', path: 'E:\\pp\\docs', branch: 'main', ahead: 0, behind: 0, changes: 0, error: '' },
  ]
  weatherCfg.value = {
    enabled: true, city: '北京', latitude: 39.9075, longitude: 116.39723, source: 'auto',
    qweatherKey: '', qweatherHost: '', caiyunToken: '',
  }
  weather.value = {
    temp: 14, apparent: 12, humidity: 48, wind: 9, code: 2, isDay: true,
    max: 17, min: 6, updatedAt: Date.now(), city: '北京', source: 'open-meteo',
  }
  // 复盘卡与订阅读数也要有值：它们不在九路里（各自一条查询），预览模式下不种就会
  // 一直停在「正在汇总近 7 天…」，调整这一块的版式时看不到真实形态。
  review.value = {
    from: day(-6), to: day(0),
    todosDone: 12, todosNew: 18, focusMinutes: 320, focusSessions: 9,
    aiCalls: 2416, aiCost: 22.19,
    scriptRuns: 36, scriptFailed: 2, scheduleRuns: 21, scheduleFailed: 0,
    alerts: 3, feedNew: 44, feedUnread: 42, notesNew: 6, linksNew: 3,
    topTasks: [{ title: '修 composer 回车误发送', minutes: 120 }],
  } as unknown as WeeklyReview
  feedUnread.value = 42
  feedSources.value = 18
}
// ===== PREVIEW-ONLY END =====

// 监控状态是高变动数据，60 秒静默刷一次（静默=不显示 loading，免得用户正在看
// 这一页时整块内容闪一下）。只刷监控：待办变化由用户自己操作触发，
// 而端口与运行时清单要枚举系统进程/扫目录，每分钟跑一遍不值当。
// 同一轮顺带读一次天气快照：纯本地 IPC，后端 30 分钟换新后最多 1 分钟就能看到，
// 但不会因此产生任何外网请求。
let timer: ReturnType<typeof setInterval> | null = null
// onMounted 是 async：HMR 换模块时旧组件已卸载，但它的 await 链可能还在往下跑。
// 卸载即置位，每个 await 之后都判一次，别让旧模块继续写状态、发 IPC，
// 更别在卸载钩子里碰到「上一次热更新已经删掉」的变量。
// 注意：只有真正卸载才置 true。KeepAlive 的 deactivate 不算卸载，置了会掐断
// 正在跑的 await 链，切回来反而少加载几块。
let disposed = false

// 本页在 KeepAlive 白名单里：切走只触发 onDeactivated，不卸载。原来全部挂在
// onUnmounted 上清理的 4 个全局 DOM 监听 + 4 个事件订阅 + 60s 轮询，会一直在
// 后台跑，且用户在别的页面按键/点鼠标还会命中 onDayKeydown / onDayDocDown。
// 按 MonitorPage 的范式把注册与注销抽成幂等的一对，跟着激活态挂/摘。
// 用独立的 attached 标记而不是拿 timer 判空：预览模式（PREVIEW）故意不起
// 定时器，拿它当哨兵会重复注册监听。
let attached = false
function attachGlobal() {
  if (attached) return
  attached = true
  window.addEventListener('resize', placeAllFloating)
  window.addEventListener('scroll', onDayScroll, true)
  document.addEventListener('mousedown', onDayDocDown, true)
  document.addEventListener('keydown', onDayKeydown)
  document.addEventListener('mousedown', onCardSettingsDocDown, true)
  document.addEventListener('keydown', onCardSettingsKeydown)
  // 后端换快照 / 拖入文件后主动推事件，前端不必轮询外网。
  offMailChanged = Events.On('mailbox:changed', () => { void loadMailCodes() })
  offShelfChanged = Events.On('shelf:changed', () => { void loadShelf() })
  offDshExited = Events.On('quickdock:dsh:exited', () => { if (!disposed) void loadDshOnly() })
  offDshStarted = Events.On('quickdock:dsh:started', () => { if (!disposed) void loadDshOnly() })
  offScriptChanged = Events.On('quickdock:script:changed', () => { if (!disposed) void loadSnapshot() })
  offScriptRun = Events.On('quickdock:script:run', () => { if (!disposed) void loadSnapshot() })
  if (!PREVIEW && timer === null) {
    timer = setInterval(() => {
      void loadMonitors()
      void loadDigest()               // 订阅未读读数 / 复盘数字跟着走，不必手动刷新
      refreshDayIfNeeded()            // 内含 nowTick 推进：验证码过期/问候/今日口径一起走动
      void loadWeather()
      void loadMailCodes()            // 纯本地 IPC，兼作事件丢失时的兜底
    }, 60000)
  }
}
function detachGlobal() {
  if (!attached) return
  attached = false
  window.removeEventListener('resize', placeAllFloating)
  window.removeEventListener('scroll', onDayScroll, true)
  document.removeEventListener('mousedown', onDayDocDown, true)
  document.removeEventListener('keydown', onDayKeydown)
  document.removeEventListener('mousedown', onCardSettingsDocDown, true)
  document.removeEventListener('keydown', onCardSettingsKeydown)
  offMailChanged?.(); offMailChanged = null
  offShelfChanged?.(); offShelfChanged = null
  offDshExited?.(); offDshExited = null
  offDshStarted?.(); offDshStarted = null
  offScriptChanged?.(); offScriptChanged = null
  offScriptRun?.(); offScriptRun = null
  if (timer !== null) { clearInterval(timer); timer = null }
}

// stale-while-revalidate：切回来先整块显示上次的卡片，再静默补一次。
// refreshAll(true) 不置 loading、不清空任何 ref，所以补数据期间不会闪白。
let pageActive = false
let needsRefresh = false
function startPage() {
  if (pageActive) return // 首次挂载时 onMounted 已 refreshAll，紧随的 onActivated 不重复
  pageActive = true
  attachGlobal()
  if (needsRefresh) {
    needsRefresh = false
    refreshDayIfNeeded()
    if (!PREVIEW) void refreshAll(true)
    else lastRefresh.value = new Date()
  }
}
function stopPage() {
  pageActive = false
  needsRefresh = true
  detachGlobal()
}

onMounted(async () => {
  // 浮层监听要先注册：预览模式下面也要能开设置面板，不能被下面的 return 跳过。
  attachGlobal()
  // 网页图标由后端后台抓取，回来后只补这一格的图标，不重拉整张卡片。
  Events.On('quickdock:item:icon', (p: any) => {
    const it = items.value.find((i) => i.id === p?.id)
    if (it && p?.icon) it.icon = p.icon
  })
  lastRefresh.value = new Date()
  // 卡片顺序与显隐从 app_state 读一次（与总览齿轮共用同一份单例偏好）
  void loadDashCards()
  if (PREVIEW) { seedPreview(); loading.value = false; startPage(); return }
  void refreshAll()
  startPage()
  await loadDayPrefs()
  if (disposed) return
  await loadWeatherCfg()
  if (disposed) return
  void loadWeather()
  void loadMailConfig()
  void loadMailCodes()
  void loadShelf()
})
onActivated(startPage)
onDeactivated(stopPage)
onUnmounted(() => {
  disposed = true
  if (snapshotRetryTimer !== null) { clearTimeout(snapshotRetryTimer); snapshotRetryTimer = null }
  detachGlobal()
})
</script>

<template>
  <div class="qd-page">
    <PageHeader>
      <template #titles>
        <h2 class="qd-page-title">{{ t('navDashboard') }}</h2>
        <span class="qd-page-sub">{{ t('dash_subtitle') }}</span>
      </template>
      <div class="qd-page-actions">
        <!-- 按 ui.md §3.1 只留一组次级动作：最高频的「新建待办」常驻，新建笔记/新建 AI
             任务/新建脚本/复制验证码进 ⋯。原来 6 枚平铺在 1000px 宽时右端溢出
             （刷新按钮完全不可见），所以收进菜单，但那把「刷新」也一起埋了——
             它不是「新建」这类低频内容动作，而是随时要按一次的页面动作，藏在
             ⋯ 里要点两下才够得着。现在它单独留一枚图标按钮，组宽约 150px 仍放得下。 -->
        <div class="qd-action-group">
          <button class="qd-btn" :title="t('dashQuickNewTodo')" @click="quickNewTodo">
            <ListTodo :size="13" />{{ t('dashQuickNewTodo') }}
          </button>
          <button class="qd-icon-btn" :title="t('dash_refresh')" :aria-label="t('dash_refresh')"
                  :disabled="loading" @click="refreshAll()">
            <RefreshCw :size="14" :class="{ spin: loading }" />
          </button>
          <QdMoreMenu :title="t('moreActions')">
            <button class="qd-more-item" @click="quickNewNote">
              <NotebookPen :size="13" />{{ t('dashQuickNewNote') }}
            </button>
            <button class="qd-more-item" @click="quickNewAiTask">
              <Sparkles :size="13" />{{ t('dashQuickNewAiTask') }}
            </button>
            <button class="qd-more-item" @click="quickNewScript">
              <FileCode2 :size="13" />{{ t('dashQuickNewScript') }}
            </button>
            <button class="qd-more-item" :disabled="!latestValidMailCode"
                    :title="latestValidMailCode ? t('dashQuickCopyCode') : t('dashQuickCopyCodeEmpty')"
                    @click="quickCopyCode">
              <Copy :size="13" />{{ latestValidMailCode ? t('dashQuickCopyCode') : t('dashQuickCopyCodeEmpty') }}
            </button>
          </QdMoreMenu>
        </div>
      </div>
    </PageHeader>

    <div class="qd-page-body">
      <div class="dash">
        <!-- 「今日」卡放在最上：问候 + 公历/农历/节气/天气都是「开工第一眼」的信息。
             问候原本是下面概览带的第一列，只有一行大字、下面整片空白；挪到这里当
             卡片头部，后面跟一句实时状态副句，层次和密度都更合理。
             做成通栏而不是第七张卡片：插进 6 列网格会让某行只剩 2 格、空 4 格。 -->
        <section class="daybar">
          <div class="db-head">
            <span class="db-greeting">{{ greeting }}</span>
            <span class="db-note">{{ dayNote }}</span>
            <!-- 刷新与设置归到头部右侧成一组：不再压在天气文字里，降级态也留着齿轮 -->
            <div class="db-actions">
              <button v-if="weather" class="db-icon-btn" :title="t('dash_refresh')" :disabled="weatherBusy"
                      @click="loadWeather(true)">
                <RefreshCw :size="14" :class="{ spin: weatherBusy }" />
              </button>
              <button ref="dayGearEl" class="db-icon-btn" :title="t('daybarSettingsTitle')"
                      @click="showDaySettings = !showDaySettings">
                <Settings2 :size="14" />
              </button>
            </div>
          </div>

          <div class="db-body">
            <div class="db-date">
              <span class="db-day">{{ solarDay }}</span>
              <div class="db-date-meta">
                <span class="db-ym">{{ solarMonthYear }}</span>
                <span class="db-week">{{ weekdayText }}</span>
              </div>
            </div>

            <div class="db-lunar">
              <div class="db-lunar-main">
                <CalendarDays :size="12" class="db-ic" />
                <span class="db-title">{{ t('daybarTitle') }}</span>
                <span v-if="lunarLine">{{ lunarLine }}</span>
                <span v-if="zodiacText" class="db-zodiac">{{ zodiacText }}</span>
              </div>
              <div class="db-lunar-sub">
                <span v-if="termLine" class="db-term">{{ termLine }}</span>
                <span v-if="festivalText" class="db-festival">{{ festivalText }}</span>
              </div>

              <!-- 宜忌默认只给一行摘要，全量与神煞要点开才铺开，别把信息条撑爆。
                   词条是规则库返回的中文术语，英文界面也保留汉字（见 utils/huangli.ts）。 -->
              <div v-if="dayPrefs.showYiJi" class="db-yiji">
                <template v-if="huangli">
                  <button class="db-yiji-toggle"
                          :title="showYiJiDetail ? t('daybarYiJiCollapse') : t('daybarYiJiExpand')"
                          :aria-expanded="showYiJiDetail"
                          @click="showYiJiDetail = !showYiJiDetail">
                    <span class="yj-tag yi">{{ t('daybarYi') }}</span>
                    <span class="yj-words">{{ yiBrief }}<span v-if="yiRest" class="yj-more">{{ t('daybarYiJiMore', { n: yiRest }) }}</span></span>
                    <span class="yj-tag ji">{{ t('daybarJi') }}</span>
                    <span class="yj-words">{{ jiBrief }}<span v-if="jiRest" class="yj-more">{{ t('daybarYiJiMore', { n: jiRest }) }}</span></span>
                    <ChevronDown :size="12" class="yj-chev" :class="{ open: showYiJiDetail }" />
                  </button>
                  <div v-if="showYiJiDetail" class="db-yiji-detail">
                    <div class="yj-row">
                      <span class="yj-label yi">{{ t('daybarYi') }}</span>
                      <span class="yj-full">{{ huangli.yi.join(' · ') }}</span>
                    </div>
                    <div class="yj-row">
                      <span class="yj-label ji">{{ t('daybarJi') }}</span>
                      <span class="yj-full">{{ huangli.ji.join(' · ') }}</span>
                    </div>
                    <div class="yj-facts">
                      <span><b>{{ t('daybarYiJiGanZhi') }}</b>{{ huangli.ganzhi }} · {{ huangli.naYin }}</span>
                      <span><b>{{ t('daybarYiJiZhiXing') }}</b>{{ huangli.zhiXing }}</span>
                      <span><b>{{ t('daybarYiJiChong') }}</b>{{ huangli.chong }} · {{ t('daybarYiJiSha', { n: huangli.sha }) }}</span>
                      <span><b>{{ t('daybarYiJiJiShen') }}</b>{{ huangli.jiShen.join(' ') }}</span>
                      <span><b>{{ t('daybarYiJiXiongSha') }}</b>{{ huangli.xiongSha.join(' ') }}</span>
                      <span><b>{{ t('daybarYiJiPengZu') }}</b>{{ huangli.pengZuGan }} · {{ huangli.pengZuZhi }}</span>
                    </div>
                    <span class="yj-disclaimer">{{ t('daybarYiJiHint') }}</span>
                  </div>
                </template>
                <span v-else class="yj-empty">{{ t('daybarYiJiEmpty') }}</span>
              </div>
            </div>

            <div class="db-weather">
              <template v-if="!weatherCfg.enabled">
                <span class="db-weather-off">{{ t('daybarWeatherOff') }}</span>
                <button class="db-text-btn" @click="openWeatherSettings(true)">{{ t('daybarWeatherEnable') }}</button>
              </template>
              <!-- 只在没配城市时出现。以前这里是个光秃秃的「城市」文字，
                   看着像一个标签、旁边又没有箭头，用户不知道点了会开设置。
                   现在写明动作 + 带箭头，点击目标一眼可见。 -->
              <template v-else-if="!weatherCfg.city">
                <span class="db-weather-off">{{ t('daybarNoCity') }}</span>
                <button
                  class="db-text-btn db-text-btn-arrow"
                  :title="t('daybarSettingsTitle')"
                  @click="showDaySettings = true"
                >
                  {{ t('daybarSetCity') }}<ChevronDown :size="11" />
                </button>
              </template>
              <template v-else-if="!weather && weatherBusy">
                <span class="db-weather-off">{{ t('daybarWeatherLoading') }}</span>
              </template>
              <template v-else-if="!weather && weatherError">
                <span class="db-weather-off">{{ t('daybarWeatherFailed') }}</span>
                <button class="db-text-btn" @click="loadWeather(true)">{{ t('daybarWeatherRetry') }}</button>
              </template>
              <template v-else-if="weather">
                <component :is="weatherIcon" :size="22" class="db-w-ic" />
                <div class="db-w-main">
                  <div class="db-w-line">
                    <span class="db-w-temp">{{ Math.round(weather.temp) }}°</span>
                    <span class="db-w-kind">{{ weatherKind }}</span>
                    <span v-if="weather.city" class="db-w-city">{{ weather.city }}</span>
                  </div>
                  <div class="db-w-meta">
                    <span>{{ t('daybarWeatherHighLow', { max: Math.round(weather.max), min: Math.round(weather.min) }) }}</span>
                    <span>{{ t('daybarWeatherHumidity', { n: Math.round(weather.humidity) }) }}</span>
                    <span>{{ t('daybarWeatherWind', { n: Math.round(weather.wind) }) }}</span>
                    <span class="db-w-time">{{ t('daybarWeatherUpdated', { time: weatherTime }) }}</span>
                  </div>
                </div>
              </template>
            </div>

          </div>
        </section>

        <!-- 概览带下移：问候搬走后第一列会整块空掉，所以补一行卡头（状态点 +
             更新时间 + 跳转提示），并把四个读数扩成六个。新增两项取本页已有的
             items / gitRepos，不新增请求、不新增后端方法。 -->
        <section class="band">
          <div class="band-head">
            <span class="band-head-dot" :class="{ alert: overviewAlert }"></span>
            <span class="band-head-title">{{ t('dash_overview_title') }}</span>
            <span class="band-head-hint">{{ t('dash_overview_hint') }}</span>
            <span class="band-head-meta" :class="dataFreshness"
                  :title="t('dash_freshness_hint')">{{ t('dash_overview_updated', { time: lastRefreshText }) }}</span>
            <button v-if="dataFreshness === 'stale' || dataFreshness === 'old'" class="qc-link band-refresh"
                    :title="t('dash_refresh')" @click="() => refreshAll()">{{ t('retry') }}</button>
            <button ref="cardGearEl" class="db-icon-btn dash-card-gear" :title="t('dashCardSettingsTitle')"
                    :aria-expanded="showCardSettings" @click="showCardSettings = !showCardSettings">
              <LayoutGrid :size="14" />
            </button>
          </div>
          <div class="band-grid">
            <button class="readout" :class="{ 'is-failed': readoutFailed.todo }" @click="goOverdue">
              <span class="r-label"><ListTodo :size="12" />{{ t('dash_stat_todo') }}</span>
              <span class="r-num">{{ loading || readoutPending.todo || readoutFailed.todo ? '—' : openTodos.length }}</span>
              <span v-if="loading || readoutPending.todo" class="r-foot">{{ t('loading') }}</span>
              <span v-else-if="readoutFailed.todo" class="r-foot danger">{{ t('dash_load_failed') }}</span>
              <span v-else class="r-foot" :class="{ danger: overdue > 0 }">
                <template v-if="overdue">{{ t('dash_stat_overdue', { n: overdue }) }}</template>
                <template v-else>{{ t('dash_stat_due_today', { n: todayDue }) }}</template>
              </span>
            </button>

            <button class="readout" :class="{ alert: downMonitors.length > 0, 'is-failed': readoutFailed.monitor }"
                    @click="go('monitor', downMonitors.length ? downMonitors[0].id : '')">
              <span class="r-label"><Activity :size="12" />{{ t('dash_stat_monitor') }}</span>
              <span class="r-num">{{ loading || readoutPending.monitor || readoutFailed.monitor ? '—' : downMonitors.length }}</span>
              <span v-if="loading || readoutPending.monitor" class="r-foot">{{ t('loading') }}</span>
              <span v-else-if="readoutFailed.monitor" class="r-foot danger">{{ t('dash_load_failed') }}</span>
              <span v-else class="r-foot">{{ t('dash_stat_monitor_foot', { n: enabledMonitors.length }) }}</span>
            </button>

            <button class="readout" :class="{ 'is-failed': readoutFailed.env }" @click="go('environments')">
              <span class="r-label"><Server :size="12" />{{ t('dash_stat_env') }}</span>
              <span class="r-num">{{ loading || readoutPending.env || readoutFailed.env ? '—' : residentServices.length }}</span>
              <span v-if="loading || readoutPending.env" class="r-foot">{{ t('loading') }}</span>
              <span v-else-if="readoutFailed.env" class="r-foot danger">{{ t('dash_load_failed') }}</span>
              <span v-else class="r-foot">{{ t('dash_stat_env_foot', { n: installedRuntimes.length }) }}</span>
            </button>

            <button class="readout" :class="{ 'is-failed': readoutFailed.port }" @click="go('environments', 'ports')">
              <span class="r-label"><Plug :size="12" />{{ t('dash_stat_port') }}</span>
              <span class="r-num">{{ loading || readoutPending.port || readoutFailed.port ? '—' : ports.length }}</span>
              <span v-if="loading || readoutPending.port" class="r-foot">{{ t('loading') }}</span>
              <span v-else-if="readoutFailed.port" class="r-foot danger">{{ t('dash_load_failed') }}</span>
              <span v-else class="r-foot">{{ t('dash_stat_port_foot') }}</span>
            </button>

            <button class="readout" :class="{ 'is-failed': readoutFailed.item }" @click="go('workspace')">
              <span class="r-label"><FolderOpen :size="12" />{{ t('dash_stat_items') }}</span>
              <span class="r-num">{{ loading || readoutPending.item || readoutFailed.item ? '—' : items.length }}</span>
              <span v-if="loading || readoutPending.item" class="r-foot">{{ t('loading') }}</span>
              <span v-else-if="readoutFailed.item" class="r-foot danger">{{ t('dash_load_failed') }}</span>
              <span v-else class="r-foot">{{ t('dash_stat_items_foot') }}</span>
            </button>

            <button class="readout" :class="{ 'is-failed': readoutFailed.git }"
                    @click="go('git', firstDirtyRepoPath)">
              <span class="r-label"><FolderGit2 :size="12" />{{ t('dash_git') }}</span>
              <span class="r-num">{{ loading || readoutPending.git || readoutFailed.git ? '—' : gitRepos.length }}</span>
              <span v-if="loading || readoutPending.git" class="r-foot">{{ t('loading') }}</span>
              <span v-else-if="readoutFailed.git" class="r-foot danger">{{ t('dash_load_failed') }}</span>
              <span v-else class="r-foot">{{ t('dash_git_dirty', { n: dirtyRepos }) }}</span>
            </button>

            <!-- 订阅未读：原来单独一条「早间简报」细带，只有一格时那块色跟上下卡片都不同，
                 看着像凭空多出来的控件。读数带本来就是「一眼扫全站状态」的地方，
                 未读数塞进来即可，右侧不再多一条带。 -->
            <button class="readout" :class="{ 'is-failed': feedFailed }" @click="go('bookmarks')">
              <span class="r-label"><Bookmark :size="12" />{{ t('dash_stat_feed') }}</span>
              <span class="r-num">{{ loading || feedFailed ? '—' : feedUnread }}</span>
              <span v-if="loading" class="r-foot">{{ t('loading') }}</span>
              <span v-else-if="feedFailed" class="r-foot danger">{{ t('dash_load_failed') }}</span>
              <span v-else class="r-foot">{{ t('dash_stat_feed_foot', { n: feedSources }) }}</span>
            </button>
          </div>
        </section>

        <!-- 卡片显隐/排序：展开在读数带与卡片网格之间，改完即时生效。
             隐藏的卡片整块 v-if 移除，span 网格自动补位，不留空格。 -->
        <section v-if="showCardSettings" class="dash-card-settings">
          <div class="dcs-head">
            <span>{{ t('dashCardSettingsTitle') }}</span>
            <span class="dcs-hint">{{ t('dashCardSettingsHint') }}</span>
            <button class="qc-link" @click="dashPrefs.resetCards(); showCardSettings = false">
              <RotateCcw :size="11" />{{ t('dashCardReset') }}
            </button>
            <button class="db-icon-btn" :title="t('daybarClose')" @click="closeCardSettings"><X :size="13" /></button>
          </div>
          <div class="dcs-list">
            <div v-for="(id, i) in dashPrefs.orderedCards.value" :key="id" class="dcs-row"
                 draggable="true" tabindex="0" :title="t('navDragHint')"
                 :class="{ 'is-hidden': !cardVisible(id), dragging: dragId === id, 'drop-before': dragOverIndex === i && dragId && dragId !== id }"
                 @dragstart="onDragStart(id, $event, i)"
                 @dragover="onDragOver(i, $event)"
                 @drop="onDrop(id, $event)"
                 @dragend="onDragEnd"
                 @keydown.alt.up.prevent="moveByKey(id, -1)"
                 @keydown.alt.down.prevent="moveByKey(id, 1)">
              <GripVertical :size="12" class="dcs-grip" />
              <span class="dcs-name">{{ cardTitle(id) }}</span>
              <div class="dcs-actions">
                <button v-if="cardVisible(id)" class="db-icon-btn" :title="t('dashCardHide')"
                        @click.stop="toggleCard(id)"><EyeOff :size="12" /></button>
                <button v-else class="db-icon-btn" :title="t('dashCardShow')"
                        @click.stop="toggleCard(id)"><Eye :size="12" /></button>
              </div>
            </div>
          </div>
        </section>

        <!-- 设置浮层：Teleport 到 body + fixed 锚定齿轮。.qd-page-body 是 overflow-y:auto，
             绝对定位会被内容盒裁掉；留在 .dash 里做流式块又会把下面六张卡片推下去。 -->
        <Teleport to="body">
          <div v-if="showDaySettings" ref="daySettingsEl" class="db-settings" :style="daySettingsPos">
            <div class="db-settings-head">
              <span>{{ t('daybarSettingsTitle') }}</span>
              <button class="db-icon-btn" @click="closeDaySettings"><X :size="13" /></button>
            </div>
            <label class="field toggle-field">
              <span class="field-label">{{ t('daybarShowYiJi') }}</span>
              <QdSwitch :model-value="dayPrefs.showYiJi" :label="t('daybarShowYiJi')" @update:model-value="toggleYiJi" />
            </label>
            <span class="db-pref-hint">{{ t('daybarYiJiHint') }}</span>
            <label class="field toggle-field">
              <span class="field-label">{{ t('daybarShowWeather') }}</span>
              <QdSwitch :model-value="weatherCfg.enabled" :label="t('daybarShowWeather')" @update:model-value="toggleWeather" />
            </label>
            <div class="field">
              <span class="field-label">{{ t('daybarWeatherSource') }}</span>
              <!-- 原生 select 够用：这三个选项没有图标，也就没有 AiHero 那种
                   「选项里放不了 SVG」的问题，不值得为它写一套自定义下拉。 -->
              <select
                v-model="weatherCfg.source"
                class="field-input"
                :title="t('daybarWeatherSourceHint')"
                @change="applyWeatherChange"
              >
                <option v-for="s in WEATHER_SOURCES" :key="s" :value="s">{{ sourceLabel(s) }}</option>
              </select>
              <span class="db-pref-hint">{{ t('daybarWeatherSourceHint') }}</span>
              <!-- 需要 key 的源就地摊开输入框：选中后再去别处找地方填 key，
                   用户会以为「切完就生效了」，然后盯着没变化的天气发愣。 -->
              <template v-if="WEATHER_SOURCE_META[weatherCfg.source].needsKey">
                <div v-if="weatherCfg.source === 'qweather'" class="field db-key-field">
                  <span class="field-label">{{ t('daybarWeatherHost') }}</span>
                  <input
                    v-model="weatherCfg.qweatherHost"
                    class="field-input"
                    placeholder="abc123.xy.qweatherapi.com"
                    spellcheck="false"
                    @change="applyWeatherChange"
                  />
                  <span class="db-pref-hint">{{ t('daybarWeatherHostHint') }}</span>
                  <!-- 公共地址实际已经连不上了（实测 403 / 直接断连），不填 Host 的
                       结果就是「认证失败」——让它先在这里说清楚。 -->
                  <span v-if="!weatherCfg.qweatherHost.trim()" class="db-pref-hint db-key-warn">
                    {{ t('daybarWeatherHostRequired') }}
                  </span>
                </div>
                <div class="field db-key-field">
                  <span class="field-label">
                    {{ weatherCfg.source === 'qweather' ? t('daybarWeatherKey') : t('daybarWeatherToken') }}
                  </span>
                  <input
                    v-model="apiKeyModel"
                    type="password"
                    class="field-input"
                    spellcheck="false"
                    autocomplete="off"
                    @change="applyWeatherChange"
                  />
                  <span class="db-pref-hint">{{ t('daybarWeatherKeyHint') }}</span>
                  <!-- 没填 key 就顶到眼前：否则切完源看着一切正常，只是天气一直不更新。 -->
                  <span v-if="!apiKeyModel.trim()" class="db-pref-hint db-key-warn">
                    {{ t('daybarWeatherKeyMissing') }}
                  </span>
                </div>
                <div class="db-key-row">
                  <button type="button" class="btn btn-secondary" @click="openWeatherConsole">
                    {{ t('daybarWeatherGetKey') }} <ExternalLink :size="13" />
                  </button>
                  <span class="db-pref-hint">{{ t('daybarWeatherKeyQuota') }}</span>
                </div>
              </template>
              <!-- 当前实际生效的源：切源失败时卡片会继续显示旧源的数据，
                   用户得能从这里看出「它并没有换过去」。 -->
              <span v-if="weather?.source" class="db-pref-hint db-src-now">
                {{ t('daybarWeatherSourceNow', { source: sourceLabel(actualSource(weather.source)) }) }}
              </span>
            </div>
            <div class="field">
              <span class="field-label">{{ t('daybarCity') }}</span>
              <div class="db-city-row">
                <input v-model="cityQuery" class="field-input" :placeholder="t('daybarCityPlaceholder')"
                       spellcheck="false" @keydown.enter.prevent="doSearchCity" />
                <button class="btn btn-primary" :disabled="cityBusy" @click="doSearchCity">{{ t('daybarSearch') }}</button>
              </div>
            </div>
            <div v-if="cityBusy" class="result-hint">{{ t('daybarSearching') }}</div>
            <div v-else-if="citySearched && !cityHits.length" class="result-hint">{{ t('daybarNoResult') }}</div>
            <div v-if="cityHits.length" class="db-city-hits">
              <!-- 同名地名靠「省 · 市」才分得清；窄弹窗里路径会被省略，
                   完整路径放 title，鼠标悬停仍能看到全貌。 -->
              <button v-for="(c, i) in cityHits" :key="i" class="db-city-hit"
                      :title="[c.name, c.region, c.country].filter(Boolean).join(' · ')" @click="pickCity(c)">
                <MapPin :size="11" />
                <span class="db-city-hit-name">{{ c.name }}</span>
                <small>{{ [c.region, c.country].filter(Boolean).join(' · ') }}</small>
              </button>
            </div>
            <div class="result-hint">
              {{ weatherCfg.city ? t('daybarCurrentCity', { city: weatherCfg.city }) : t('daybarNoCity') }}
            </div>
            <div class="db-settings-foot">
              <span>{{ t('daybarWeatherHint') }}</span>
              <button class="btn btn-secondary" @click="closeDaySettings">{{ t('daybarClose') }}</button>
            </div>
          </div>
        </Teleport>

        <!-- 邮箱账号浮层：与日期/天气共用 .db-settings 外壳与定位算法。
             授权码输入框永远不回填，且从不进入任何日志或 DOM 常量。 -->
        <Teleport to="body">
          <div v-if="showMailSettings" ref="mailSettingsEl" class="db-settings qd-mail-settings" :style="mailSettingsPos">
            <div class="db-settings-head">
              <span>{{ t('mailSettingsTitle') }}</span>
              <button class="db-icon-btn" @click="closeMailSettings"><X :size="13" /></button>
            </div>
            <div ref="mailBodyEl" class="qd-mail-body">
            <!-- 账号区：标题 + 添加按钮一行，列表紧跟其下。添加过账号才出现列表，
                 没账号时给一句引导，不摆一个空框占地方。列表本身即导航，点邮箱
                 载入下方表单；每行自带独立状态，一个账号挂了不会把整张卡片说成挂了。 -->
            <div class="qc-acct-head">
              <span class="qc-acct-title">
                {{ t('mailAccountsTitle') }}<em v-if="mailAccounts.length">{{ mailAccounts.length }}</em>
              </span>
              <button type="button" class="qc-acct-add" @click="resetMailForm()">
                <Plus :size="12" /> {{ t('mailAdd') }}
              </button>
            </div>
            <div v-if="mailAccounts.length" class="qc-acct-list">
              <div v-for="a in mailAccounts" :key="a.id" class="qc-acct-row"
                   :class="{ active: mailForm.id === a.id }">
                <span class="qc-dot" :class="mailAccountDot(a)" :title="a.lastErr || a.email"></span>
                <button type="button" class="qc-acct-name" :title="a.email"
                        @click="editMailAccount(a)">{{ a.email }}</button>
                <span class="qc-acct-state" :class="mailAccountStateClass(a)">{{ mailAccountState(a) }}</span>
                <button type="button" class="db-icon-btn qc-acct-del" :title="t('mailRemove')"
                        @click="removeMailAccount(a)"><Trash2 :size="12" /></button>
              </div>
            </div>
            <p v-else class="qc-acct-empty">{{ t('mailAccountsEmpty') }}</p>
            <div class="qc-acct-form-head">
              <span>{{ mailForm.id ? t('mailEdit') : t('mailAdd') }}</span>
              <span v-if="mailForm.id" class="qc-acct-form-target">{{ mailForm.email }}</span>
            </div>
            <label class="field toggle-field">
              <span class="field-label">{{ t('mailEnable') }}</span>
              <QdSwitch :model-value="mailForm.enabled" :label="t('mailEnable')"
                        @update:model-value="(v: boolean) => (mailForm.enabled = v)" />
            </label>
            <div class="field">
              <span class="field-label">{{ t('mailEmail') }}</span>
              <input v-model="mailForm.email" class="field-input" type="email" spellcheck="false"
                     :placeholder="t('mailEmailPlaceholder')" />
            </div>
            <div class="field">
              <span class="field-label">{{ t('mailHost') }}</span>
              <div class="db-city-row">
                <input v-model="mailForm.host" class="field-input" spellcheck="false"
                       :placeholder="t('mailHostPlaceholder')" />
                <input v-model.number="mailForm.port" class="field-input qc-port" type="number"
                       min="1" max="65535" :title="t('mailPort')" />
              </div>
            </div>
            <div class="field">
              <span class="field-label">{{ t('mailPassword') }}</span>
              <input v-model="mailForm.password" class="field-input" type="password"
                     autocomplete="new-password" :placeholder="t('mailPasswordPlaceholder')" />
            </div>
            <span class="db-pref-hint">{{ t('mailPasswordHint') }}</span>
            <div v-if="mailTestMsg" class="result-hint" :class="mailTestOk ? 'qc-ok' : 'qc-error'">
              {{ mailTestMsg }}
              <button v-if="!mailTestOk" type="button" class="mail-guide-inline" @click="showMailGuide = true">{{ t('mailGuideRetryHint') }} ›</button>
            </div>
            <!-- 教程默认收起，免得挤占本来就不宽的浮层；测试失败时上面那行会把它点亮。 -->
            <div class="mail-guide">
              <button type="button" class="mail-guide-toggle" @click="showMailGuide = !showMailGuide">
                <ChevronDown :size="12" :class="{ collapsed: !showMailGuide }" />
                {{ t('mailGuideTitle') }}
              </button>
              <div v-if="showMailGuide" class="mail-guide-body">
                <p class="db-pref-hint">{{ t('mailGuideSteps') }}</p>
                <button v-if="mailGuideUrl" type="button" class="mail-guide-link" @click="openMailGuide">{{ t('mailGuideLink') }}</button>
                <p v-else class="db-pref-hint">{{ t('mailGuideFallback') }}</p>
              </div>
            </div>
            </div>
            <div class="db-settings-foot">
              <button class="btn btn-secondary" :disabled="mailTestBusy" @click="testMailConfig()">
                {{ mailTestBusy ? t('mailTesting') : t('mailTest') }}
              </button>
              <button class="btn btn-primary" @click="saveMailConfig()">{{ t('mailSave') }}</button>
            </div>
          </div>
        </Teleport>

        <!-- 卡片网格：6 列坐标系（宽屏三列视觉、中屏两列、窄屏一列）。
             原先固定两列 + 1180 上限，窗口一最大化就变成中间一条窄带、两侧大片留白，
             看着像没加载完。改成 span 拼接后卡片填满宽度，同一行的卡片等高。
             卡片顺序按「一天里会看几次」排：入口（最近使用 / 置物架）→ 取用（验证码）
             → 状态（端口 / 健康 / 常驻 / Git）→ 回顾（AI 用量）。 -->
          <div class="cards">

            <!-- 接下来：把分散在待办与定时任务里的「下一件要做的事」按时间合成一条，
                 通栏是因为它是决策入口而非状态清单，横向排布比挤在半行更易扫。 -->
            <section v-if="cardVisible('next')" class="card span-6" :style="{ order: cardOrder('next') }">
              <header class="card-head">
                <CalendarDays :size="13" class="t-ic" />
                <span class="card-title">{{ t('dashNextTitle') }}</span>
                <span v-if="!activityFailed && !nextItems.length" class="card-count">{{ t('dashNextEmptyCount') }}</span>
                <!-- 今日视图 12-09 起收进这里：卡片只给「接下来 5 件」，弹框看今天完整时间线。 -->
                <button class="card-link" @click="todayOpen = true">
                  {{ t('dashTodayViewAll') }}<ChevronRight :size="11" />
                </button>
              </header>
              <p v-if="activityFailed" class="empty">
                {{ t('dash_load_failed') }} <button class="qc-link" @click="loadSnapshot()">{{ t('retry') }}</button>
              </p>
              <p v-else-if="!nextItems.length" class="empty">{{ t('dashNextEmpty') }}</p>
              <div v-else class="next-grid">
                <button v-for="n in nextItems" :key="n.id" class="next-item" @click="openNext(n)">
                  <span class="next-time mono">{{ nextTimeText(n.ts) }}</span>
                  <span class="next-label">{{ n.label }}</span>
                  <span class="next-sub">{{ n.sub }}</span>
                </button>
              </div>
              <!-- B2 近 7 天活动：只报真实拿得到的数（定时任务执行、AI 调用、仓库待处理），
                   没有完成时间字段就不编「完成 N 项待办」。 -->
              <div class="activity-strip">
                <span class="activity-label">{{ t('dashActivity7d') }}</span>
                <span class="activity-pill">{{ t('dashActivitySched', { n: schedRuns7d }) }}</span>
                <span class="activity-pill">{{ t('dashActivityAI', { n: aiWeekCalls }) }}</span>
                <span class="activity-pill">{{ t('dashActivityGit', { n: gitBusyCount }) }}</span>
              </div>
            </section>

            <!-- 最近使用排第一：这一页被点得最多的是「把我昨天在弄的东西打开」，
                 磁贴等分铺满半行（与置物架各占一半），比竖列表少一次扫读。 -->
            <section v-if="cardVisible('recent')" class="card span-6" :style="{ order: cardOrder('recent') }">
              <header class="card-head">
                <FolderOpen :size="13" class="t-ic" />
                <!-- 后端 GetMostUsedItems 没有 workspaceId 参数，这里拿到的是全库统计；
                     标题必须写明「全局」，否则会被当成当前工作空间的最近使用。 -->
                <span class="card-title">{{ t('dash_recent_global') }}</span>
                <button class="card-link" @click="go('workspace')">
                  {{ t('dash_view_all') }}<ChevronRight :size="11" />
                </button>
              </header>
              <p v-if="failed.item" class="empty">
                {{ t('dash_load_failed') }} <button class="qc-link" @click="loadSnapshot()">{{ t('retry') }}</button>
              </p>
              <p v-else-if="!items.length" class="empty">{{ t('dash_recent_empty') }}</p>
              <!-- 命中带 {query} 的项时切到内联输入态（与命令面板同款），回车提交、Esc 取消 -->
              <div v-else-if="inlineQuicklink" class="dash-inline-bar">
                <span class="inline-prefix">
                  <Link :size="14" />
                  <span class="inline-name">{{ inlineQuicklink.name }}</span>
                  <ChevronRight :size="12" class="inline-sep" />
                </span>
                <input
                  ref="inlineInputRef"
                  v-model="inlineQuery"
                  class="dash-inline-input"
                  :placeholder="t('enterQueryParam')"
                  @keydown.enter.prevent="commitInlineQuicklink"
                  @keydown.esc.prevent="cancelInlineQuicklink"
                />
                <button class="inline-cancel" :title="t('cancel')" @click="cancelInlineQuicklink">
                  <X :size="13" />
                </button>
              </div>
              <div v-else class="tiles">
                <button v-for="it in items" :key="it.id" class="tile"
                        :title="it.value" @click="openItem(it)">
                  <!-- 真图标优先：应用/网页条目的 icon 是后端提取的 data URL（与 ItemList 同一份），
                       没有 icon 的才回落到类型图标。磁贴里常驻一个文件夹图标，会让三种完全不同的
                       条目看起来是同一类东西。 -->
                  <span class="tile-ic" :class="{ 'has-icon': !!it.icon }">
                    <img v-if="it.icon" :src="it.icon" class="tile-ic-img" alt="" />
                    <TypeIcon v-else :type="it.type" :size="14" />
                  </span>
                  <span class="tile-name">{{ it.name }}</span>
                  <span class="tile-type mono">{{ it.type }}</span>
                </button>
              </div>
            </section>

            <!-- 置物架：手边要用的文件/目录（拖进来即存路径）。与最近使用同为入口型，
                 一个按「用过」排、一个按「我放这儿」排，所以并排占据第一行。 -->
            <section v-if="cardVisible('shelf')" class="card span-3" :style="{ order: cardOrder('shelf') }">
              <header class="card-head">
                <Layers :size="13" class="t-ic" />
                <span class="card-title">{{ t('shelfTitle') }}</span>
                <!-- 一个「添加」按钮 + 两项菜单：系统对话框不能同时选文件与选目录，
                     但「先问一句」不必占两个常驻链接的宽度。 -->
                <div class="qc-actions">
                  <button ref="shelfAddEl" class="card-link" @click="toggleShelfMenu()">
                    <Plus :size="11" />{{ t('shelfAdd') }}
                  </button>
                </div>
              </header>
              <!-- 菜单本身 Teleport 到 body：.qd-page-body 是 overflow-y:auto，留在卡里会被裁 -->
              <Teleport to="body">
                <div v-if="showShelfMenu" ref="shelfMenuEl" class="db-menu" :style="shelfMenuPos">
                  <button class="db-menu-item" @click="addShelf(false)">
                    <File :size="12" />{{ t('shelfAddFile') }}
                  </button>
                  <button class="db-menu-item" @click="addShelf(true)">
                    <Folder :size="12" />{{ t('shelfAddDir') }}
                  </button>
                  <div class="db-menu-sep" />
                  <button class="db-menu-item" :disabled="!shelfItems.length" @click="dedupeShelf()">
                    <Copy :size="12" />{{ t('shelfDedupe') }}
                  </button>
                  <button class="db-menu-item" :disabled="!shelfItems.length" @click="clearShelf()">
                    <Trash2 :size="12" />{{ t('shelfClear') }}
                  </button>
                </div>
              </Teleport>
              <!-- id + data-file-drop-target 是 Wails WindowFilesDropped 的投递目标：
                   宿主事件只在拖到这个元素上时把绝对路径送进置物架。 -->
              <div id="qd-shelf-drop" data-file-drop-target class="qc-body qc-drop"
                   :class="{ over: shelfDragOver }"
                   @dragenter="onShelfDrag" @dragover="onShelfDrag"
                   @dragleave="onShelfLeave" @drop="onShelfLeave">
                <p v-if="!shelfItems.length" class="empty qc-empty">{{ t('shelfEmpty') }}</p>
                <div v-else class="shelf-groups">
                  <!-- 分组头只在「有名字」或「已经不止一组」时出现：
                       全是未分组时整块与升级前的单层清单长得一模一样。 -->
                  <div v-for="g in shelfGroups" :key="g.name || '__ungrouped'" class="shelf-group">
                    <div v-if="g.name || shelfGroups.length > 1" class="shelf-group-head">
                      <FolderTree :size="11" class="shelf-group-ic" />
                      <input v-if="groupEdit?.mode === 'group' && groupEdit.key === g.name"
                             v-model="groupEdit.value" class="shelf-group-input"
                             :placeholder="t('shelfUngrouped')"
                             @keydown.enter.prevent="commitGroupEdit()"
                             @keydown.esc.prevent="cancelGroupEdit()"
                             @blur="commitGroupEdit()" />
                      <template v-else>
                        <span class="shelf-group-name" :class="{ muted: !g.name }"
                              :title="g.name ? t('shelfGroupRename') : ''" @dblclick="startGroupRename(g.name)">
                          {{ g.name || t('shelfUngrouped') }}
                        </span>
                        <span class="shelf-group-count">{{ g.items.length }}</span>
                        <span class="shelf-group-fill" />
                        <button v-if="g.name" class="db-icon-btn" :title="t('shelfGroupRename')"
                                @click="startGroupRename(g.name)"><Pencil :size="11" /></button>
                      </template>
                    </div>
                    <ul class="qc-list">
                      <li v-for="(it, i) in g.items" :key="it.id" class="qc-row shelf-row"
                          :class="{ expired: !it.exists, dragging: shelfSort.dragId.value === it.id }"
                          draggable="true"
                          @dragstart="onShelfRowDragStart(g.name, it.id, $event, i)"
                          @dragover="onShelfRowDragOver(g.name, i, $event)"
                          @drop="onShelfRowDrop(g.name, it.id, $event)"
                          @dragend="shelfSort.onDragEnd()">
                        <span class="qc-file-ic"><Folder v-if="it.kind === 'dir'" :size="14" /><File v-else :size="14" /></span>
                        <div class="qc-meta">
                          <span class="qc-name" :title="it.path">{{ it.name }}</span>
                          <!-- 改归组：这一行临时换成输入框，回车提交、Esc 取消，
                               空白提交 = 退回未分组（组名不必先建，打了就存在）。 -->
                          <input v-if="groupEdit?.mode === 'item' && groupEdit.key === it.id"
                                 v-model="groupEdit.value" class="shelf-group-input"
                                 :placeholder="t('shelfUngrouped')"
                                 @keydown.enter.prevent="commitGroupEdit()"
                                 @keydown.esc.prevent="cancelGroupEdit()"
                                 @blur="commitGroupEdit()" />
                          <span v-else class="qc-sub" :title="it.path">{{ it.exists ? it.path : t('shelfMissing') }}</span>
                        </div>
                        <button class="db-icon-btn" :title="t('shelfMoveGroup')" @click="startItemGroupEdit(it)">
                          <Tags :size="13" />
                        </button>
                        <button class="db-icon-btn" :title="t('shelfOpen')" @click="openShelfItem(it)">
                          <FolderOpen :size="13" />
                        </button>
                        <button class="db-icon-btn" :title="t('shelfReveal')" @click="revealShelfItem(it)">
                          <MapPin :size="13" />
                        </button>
                        <button class="db-icon-btn" :title="t('shelfRemove')" @click="removeShelfItem(it)"><X :size="13" /></button>
                      </li>
                    </ul>
                  </div>
                </div>
              </div>
            </section>

            <!-- 待办：到期分布条用颜色直接回答「紧不紧张」，不必逐行读日期 -->
            <section v-if="cardVisible('todo')" class="card span-3" :style="{ order: cardOrder('todo') }">
              <header class="card-head">
                <ListTodo :size="13" class="t-ic" />
                <span class="card-title">{{ t('dash_today_todo') }}</span>
                <span v-if="todoList.length" class="card-count">{{ todoList.length }}</span>
                <button class="card-link" @click="go('todo')">
                  {{ t('dash_view_all') }}<ChevronRight :size="11" />
                </button>
              </header>
              <p v-if="failed.todo" class="empty">
                {{ t('dash_load_failed') }} <button class="qc-link" @click="loadSnapshot()">{{ t('retry') }}</button>
              </p>
              <p v-else-if="!todoList.length" class="empty">{{ t('dash_todo_empty') }}</p>
              <template v-else>
                <div v-if="todoDist.length" class="todo-dist" :title="t('dash_dist_title')">
                  <span v-for="d in todoDist" :key="d.k"
                        :class="['seg', d.cls]" :style="{ flexGrow: d.n }"
                        :title="d.k === 'overdue' ? t('dash_stat_overdue', { n: d.n }) : d.k === 'today' ? t('dash_stat_due_today', { n: d.n }) : t('dash_dist_later', { n: d.n })"></span>
                </div>
                <ul class="rows">
                  <li v-for="x in todoList" :key="x.id" class="row">
                    <button class="check" :title="t('dash_mark_done')" @click="toggleTodo(x)">
                      <Check :size="10" />
                    </button>
                    <span class="row-title" :title="x.title">{{ x.title }}</span>
                    <span v-if="x.priority === 'high'" class="pri" :title="t('dash_pri_high')"></span>
                    <span v-if="dueText(x)" :class="['due', { warn: isUrgent(x) }]">{{ dueText(x) }}</span>
                  </li>
                </ul>
              </template>
            </section>

            <!-- 脚本任务：定时脚本跑完的那条结果最容易漏——它不在待办里，
                 也不会弹窗。总览只列「失败优先 + 最近跑过的」，点进去看日志。 -->
            <section v-if="cardVisible('scripts')" class="card span-3" :style="{ order: cardOrder('scripts') }">
              <header class="card-head">
                <FileCode2 :size="13" class="t-ic" />
                <span class="card-title">{{ t('dash_scripts') }}</span>
                <span v-if="scripts.length" class="card-count">{{ scripts.length }}</span>
                <div class="qc-actions">
                  <button class="db-icon-btn" :title="t('dashQuickNewScript')" @click="quickNewScript">
                    <Plus :size="13" />
                  </button>
                  <button class="db-icon-btn" :title="t('dash_refresh')" @click="loadSnapshot()">
                    <RefreshCw :size="13" />
                  </button>
                  <!-- 「全部」和图标同在一个 auto 容器里：两个并列的 margin-left:auto
                       会把图标推到卡片中间（截图里的位置），只留这一个 auto。 -->
                  <button class="card-link" @click="go('script')">
                    {{ t('dash_view_all') }}<ChevronRight :size="11" />
                  </button>
                </div>
              </header>
              <p v-if="failed.scripts" class="empty">
                {{ t('dash_load_failed') }} <button class="qc-link" @click="loadSnapshot()">{{ t('retry') }}</button>
              </p>
              <p v-else-if="!scripts.length" class="empty">
                {{ t('dash_scripts_empty') }}
                <button class="qc-link" @click="quickNewScript">{{ t('dashQuickNewScript') }}</button>
              </p>
              <ul v-else class="rows">
                <li v-for="x in scriptList" :key="x.id" class="row clickable" :title="x.name" @click="openScriptCard(x.id)">
                  <span class="qc-dot" :class="scriptDot(x.lastStatus)"></span>
                  <span class="row-title">{{ x.name }}</span>
                  <span class="scr-tag">{{ langTag(x.lang) }}</span>
                  <span class="due">{{ lastRunText(x.lastRun) }}</span>
                </li>
              </ul>
            </section>

            <!-- 验证码：有时效、拿到就复制走，属于「扫一眼就处理」的卡，
                 所以紧跟两个入口卡，排在需要细读的状态卡之前。 -->
            <section v-if="cardVisible('mail')" class="card span-3" :style="{ order: cardOrder('mail') }">
              <header class="card-head">
                <Mail :size="13" class="t-ic" />
                <span class="card-title">{{ t('mailTitle') }}</span>
                <span v-if="mailEnabled" class="qc-dot" :class="mailHeadDot" :title="mailAccountSummary"></span>
                <div class="qc-actions">
                  <button v-if="mailEnabled" class="db-icon-btn" :title="t('dash_refresh')"
                          :disabled="mailBusy" @click="refreshMailCodes()">
                    <RefreshCw :size="13" :class="{ spin: mailBusy }" />
                  </button>
                  <button ref="mailGearEl" class="db-icon-btn" :title="t('mailSettings')" @click="openMailSettings()">
                    <Settings2 :size="13" />
                  </button>
                </div>
              </header>
              <div class="qc-body">
                <p v-if="!mailEnabled" class="empty qc-empty">
                  {{ t('mailDisabled') }}
                  <button class="qc-link" @click="openMailSettings()">{{ t('mailSetup') }}</button>
                </p>
                <p v-else-if="mailError" class="empty qc-error">
                  {{ mailError }}
                  <button class="qc-link" @click="refreshMailCodes()">{{ t('mailRetry') }}</button>
                </p>
                <p v-else-if="!mailCodes.length" class="empty qc-empty">
                  {{ t('mailEmpty') }}
                  <!-- 空卡片必须说清「连上了但没码」/「同步失败」/「首次同步中」。
                       connected 只是瞬时结果：首次抓取未完成、或后端是旧构建没这个字段时
                       它都是 false，不能据此断言「授权码错了」——那会把人引去反复改授权码。
                       只有 lastErr 非空才是真失败，且要显示具体原因。 -->
                  <span v-if="mailCfg.connected" class="qc-conn ok">
                    {{ mailAccounts.length > 1
                      ? t('mailConnectedMulti', { n: mailAccounts.length })
                      : t('mailConnected', { email: mailCfg.email }) }}
                  </span>
                  <span v-else-if="mailCfg.lastErr" class="qc-conn bad">
                    {{ t('mailSyncError', { error: mailCfg.lastErr }) }}
                    <button class="qc-link" @click="refreshMailCodes()">{{ t('mailRetry') }}</button>
                  </span>
                  <span v-else class="qc-conn">
                    {{ t('mailSyncing') }}
                    <button class="qc-link" @click="refreshMailCodes()">{{ t('mailRetry') }}</button>
                  </span>
                </p>
                <ul v-else class="qc-list">
                  <li v-key-click v-for="m in visibleMailCodes" :key="m.id" class="qc-row"
                      :data-mail-id="m.id" :title="t('mailDetailOpen')"
                      :class="{ security: isSecurityMail(m), expired: !isSecurityMail(m) && isMailExpired(m.received), 'qc-flash': flashMailId === m.id }"
                      @click="openMailDetail(m)">
                    <span v-if="isSecurityMail(m)" class="qc-alert" :title="mailKindText(m.kind)">
                      <ShieldAlert :size="13" /><span>{{ t('mailSecurityTag') }}</span>
                    </span>
                    <span v-else class="qc-code mono">{{ m.code }}</span>
                    <div class="qc-meta">
                      <span class="qc-name" :title="m.subject">{{ isSecurityMail(m) ? mailKindText(m.kind) : (m.from || m.account) }}</span>
                      <span class="qc-sub">{{ m.subject }} · {{ mailTimeText(m.received) }}</span>
                    </div>
                    <button v-if="!isSecurityMail(m)" class="db-icon-btn" :title="t('mailCopy')"
                            @click.stop="copyCode(m)" @dblclick.stop>
                      <Check v-if="mailCopied === m.id" :size="13" /><Copy v-else :size="13" />
                    </button>
                    <!-- 安全行没有复制按钮：占位让各行的操作图标严格对齐 -->
                    <span v-else class="db-icon-btn qc-slot" aria-hidden="true"></span>
                    <button class="db-icon-btn" :title="t('mailDismiss')"
                            @click.stop="dismissCode(m.id)" @dblclick.stop><X :size="13" /></button>
                  </li>
                </ul>
                <!-- 超过预览条数时给展开入口：验证码/安全提醒可能一次来好几封，
                     全铺开会撑成一长条，但也不能让第 4 条之后永远看不到。 -->
                <div v-if="mailCodes.length > MAIL_PREVIEW_COUNT" class="qc-more">
                  <button class="qc-link" @click="mailCodesExpanded = !mailCodesExpanded">
                    {{ mailCodesExpanded ? t('dashMailLess') : t('dashMailMore', { n: mailCodes.length - MAIL_PREVIEW_COUNT }) }}
                  </button>
                </div>
              </div>
            </section>

            <!-- wide-sm：端口在 2 列布局里独占一行。span-2 的卡共 5 张（奇数），
                 不留这张全宽的话，最后一张会在 2 列里落单、右边空半格。 -->
            <section v-if="cardVisible('ports')" class="card span-3" :style="{ order: cardOrder('ports') }">
              <header class="card-head">
                <Plug :size="13" class="t-ic" />
                <span class="card-title">{{ t('dash_ports') }}</span>
                <button class="card-link" @click="go('environments', 'ports')">
                  {{ t('dash_view_all') }}<ChevronRight :size="11" />
                </button>
              </header>
              <p v-if="failed.port" class="empty">
                {{ t('dash_load_failed') }} <button class="qc-link" @click="loadSnapshot()">{{ t('retry') }}</button>
              </p>
              <p v-else-if="!portList.length" class="empty">{{ t('dash_ports_empty') }}</p>
              <ul v-else class="rows">
                <li v-key-click v-for="p in portList" :key="`${p.protocol}-${p.port}`" class="row clickable"
                    :title="p.path" @click="go('environments', 'ports')">
                  <span class="port">{{ p.port }}</span>
                  <span class="row-title mono is-proc" :title="p.path">{{ p.process || t('dash_unknown_proc') }}</span>
                  <span v-if="p.self" class="due">{{ t('dash_self') }}</span>
                </li>
              </ul>
            </section>

            <!-- 常驻服务：仪表带给了数字，这里给「具体是哪几个」——
                 数字只能说明「有几个在跑」，排查时要知道是哪个在跑。
                 除了 env 的常驻运行时，Everything 与 DSH 这两个自带常驻进程也一并列出 -->
            <section v-if="cardVisible('resident')" class="card span-3" :style="{ order: cardOrder('resident') }">
              <header class="card-head">
                <Server :size="13" class="t-ic" />
                <span class="card-title">{{ t('dash_env_resident') }}</span>
                <span v-if="residentList.length" class="card-count">{{ residentList.length }}</span>
                <button class="card-link" @click="go('environments')">
                  {{ t('dash_view_all') }}<ChevronRight :size="11" />
                </button>
              </header>
              <p v-if="!residentList.length" class="empty">
                <template v-if="failed.env">
                  {{ t('dash_load_failed') }} <button class="qc-link" @click="loadSnapshot()">{{ t('retry') }}</button>
                </template>
                <template v-else>{{ t('dash_env_empty') }}</template>
              </p>
              <ul v-else class="rows">
                <li v-key-click v-for="r in residentList" :key="r.id" class="row clickable" @click="go(r.page, r.target)">
                  <span class="dot up"></span>
                  <span class="row-title">{{ r.name }}</span>
                  <span class="row-target">{{ r.meta }}</span>
                </li>
              </ul>
            </section>

            <!-- Git：有没有忘提交的、落后没拉的。属于「开工前确认」的卡，
                 排在这些状态卡的末尾、报表卡之前。 -->
            <section v-if="cardVisible('git')" class="card span-3" :style="{ order: cardOrder('git') }">
              <header class="card-head">
                <FolderGit2 :size="13" class="t-ic" />
                <span class="card-title">{{ t('dash_git') }}</span>
                <span v-if="gitBusyCount" class="card-count bad">{{ t('dash_git_dirty', { n: gitBusyCount }) }}</span>
                <button class="card-link" @click="go('git')">
                  {{ t('dash_view_all') }}<ChevronRight :size="11" />
                </button>
              </header>
              <p v-if="failed.git" class="empty">
                {{ t('dash_load_failed') }} <button class="qc-link" @click="loadSnapshot()">{{ t('retry') }}</button>
              </p>
              <p v-else-if="!gitList.length" class="empty">{{ t('dash_git_empty') }}</p>
              <ul v-else class="rows">
                <li v-key-click v-for="r in gitList" :key="r.path" class="row clickable" :title="r.error || r.path"
                    @click="go('git', r.path)">
                  <FolderGit2 :size="12" class="row-icon" />
                  <span class="row-title">{{ r.name }}</span>
                  <span v-if="r.changes" class="due warn">{{ t('git_changes', { n: r.changes }) }}</span>
                  <span v-if="r.ahead" class="git-ab">↑{{ r.ahead }}</span>
                  <span v-if="r.behind" class="git-ab down">↓{{ r.behind }}</span>
                  <span v-if="!r.changes && !r.ahead && !r.behind && !r.error" class="git-ok">
                    <Check :size="11" />
                  </span>
                  <span v-if="r.branch" class="row-target">{{ r.branch }}</span>
                </li>
              </ul>
            </section>
            <!-- 健康卡：顶部一条全局热力条（1h/24h/7d 可切，谁挂过一眼可见），
                 每行再给单项的同档条与 24h 可用率，列表就有了时间维度。
                 与 AI 卡配对占一行；AI 卡不显示（没配模型）时它独占整行，
                 否则右边会空半格。 -->
            <section v-if="cardVisible('monitor')" :class="['card', aiConfigured && cardVisible('ai') ? 'span-3' : 'span-6']"
                     :style="{ order: cardOrder('monitor') }">
              <header class="card-head">
                <Activity :size="13" class="t-ic" />
                <span class="card-title">{{ t('dash_health') }}</span>
                <span v-if="downMonitors.length" class="card-count bad">{{ t('dash_down_n', { n: downMonitors.length }) }}</span>
                <div class="qc-actions">
                  <div class="ribbon-range" :title="t('dashRangeHint')">
                    <button v-for="r in MONITOR_RANGES" :key="r.value"
                            :class="{ active: monitorRange === r.value }"
                            @click="setMonitorRange(r.value)">{{ t(r.labelKey) }}</button>
                  </div>
                  <button class="card-link" @click="go('monitor')">
                    {{ t('dash_view_all') }}<ChevronRight :size="11" />
                  </button>
                </div>
              </header>
              <p v-if="failed.monitor" class="empty">
                {{ t('dash_load_failed') }} <button class="qc-link" @click="loadMonitors()">{{ t('retry') }}</button>
              </p>
              <p v-else-if="!monitorList.length" class="empty">{{ t('dash_health_empty') }}</p>
              <template v-else>
                <div class="ribbon-wrap" :title="t('dash_uptime_24h')">
                  <div class="ribbon-meta">
                    <span class="ribbon-label">{{ t('dash_uptime_24h') }}</span>
                    <span class="ribbon-window">{{ monitorRangeLabel }}</span>
                    <span :class="['ribbon-pct', 'mono', { bad: globalUptime >= 0 && globalUptime < 99 }]">{{ globalUptimeText }}</span>
                  </div>
                  <div class="ribbon">
                    <span v-for="(b, i) in globalRibbon" :key="i" :class="['cell', b]"></span>
                  </div>
                </div>
                <ul class="rows">
                  <li v-key-click v-for="m in monitorList" :key="m.id" class="row clickable" @click="go('monitor')"
                      :title="(m.kind === 'http' ? m.url : m.target) + (upPct(m.id) === '—' ? '' : ' · ' + upPct(m.id))">
                    <span :class="['dot', m.lastStatus || 'unknown']"></span>
                    <span class="row-title" >{{ m.name }}</span>
                    <span v-if="m.lastStatus === 'down'" class="due warn">{{ t('dash_down') }}</span>
                    <span v-else-if="!m.lastStatus" class="due">{{ t('dash_never_checked') }}</span>
                    <span class="ribbon mini">
                      <span v-for="(b, i) in bucketsFor(m.id)" :key="i" :class="['cell', b]"></span>
                    </span>
                    <span class="up-pct mono">{{ upPct(m.id) }}</span>
                  </li>
                </ul>
              </template>
            </section>

            <!-- AI 用量：今日 / 七日两个钱数 + 七日柱 + 模型占比。
                 纯回顾型，放最后一行；没配模型时整张卡不出现——一张恒为 ¥0.00 的卡
                 对没在用 AI 的人是噪音。钱是估算（内置价目表线性折算），口径在设置页。 -->
            <section v-if="aiConfigured && cardVisible('ai')" class="card span-3" :style="{ order: cardOrder('ai') }">
              <header class="card-head" :title="t('dash_ai_bars_title')">
                <Coins :size="13" class="t-ic" />
                <span class="card-title">{{ t('dash_ai_usage') }}</span>
                <button class="card-link" @click="emit('open-settings', 'ai:usage')">
                  {{ t('dash_view_all') }}<ChevronRight :size="11" />
                </button>
              </header>
              <p v-if="aiUsageFailed" class="empty">{{ t('dash_load_failed') }}</p>
              <p v-else-if="!aiWeekCalls" class="empty">{{ t('dash_ai_empty') }}</p>
              <div v-else class="ai-body">
                <div class="ai-side">
                  <div class="ai-stat">
                    <span class="ai-label">{{ t('dash_ai_today') }}</span>
                    <span class="ai-num mono">{{ t('dash_ai_cost', { v: moneyText(aiToday?.estimatedCost ?? 0) }) }}</span>
                    <span class="ai-sub">{{ t('dash_ai_calls', { calls: aiTodayCalls, tokens: tokensText(aiTodayTokens) }) }}</span>
                  </div>
                  <div class="ai-stat">
                    <span class="ai-label">{{ t('dash_ai_window', { n: AI_USAGE_DAYS }) }}</span>
                    <span class="ai-num mono">{{ t('dash_ai_cost', { v: moneyText(aiWeekCost) }) }}</span>
                    <span class="ai-sub">{{ t('dash_ai_week_calls', { n: aiWeekCalls }) }}</span>
                  </div>
                </div>
                <div class="ai-chart">
                  <!-- 七日 token 柱状图：窗口补零在 aiChart，归一/柱高/tooltip 交给图形库。
                       minimal 去掉坐标轴（窄卡里几十像素塞不下 x/y 轴），barMinHeight 给空日子
                       留一条浅色短线，外层 .ai-bars 补回基线——这三点合起来才是重写前的观感。
                       高度 64 而不是先前的 52：三行 tooltip 约 56px，52 的容器放不下，
                       浮层会顶出卡片被裁掉第一行。 -->
                  <div class="ai-bars">
                    <QdBarChart
                      :labels="aiChart.labels"
                      :series="aiChartSeries"
                      :height="64"
                      minimal
                      :bar-min-height="2"
                      :bar-max-width="40"
                      :bar-opacity="0.55"
                      :tooltip-title="aiTooltipTitle"
                      :tooltip-extra="aiTooltipExtra"
                    />
                  </div>
                  <ul class="ai-models">
                    <li v-for="m in aiTopModels" :key="m.name" class="ai-model">
                      <span class="ai-model-name" :title="m.name">{{ m.name }}</span>
                      <span class="ai-model-pct mono">{{ m.pct }}%</span>
                    </li>
                  </ul>
                </div>
              </div>
            </section>

            <!-- 周复盘：本页所有卡片回答的都是「此刻」，没人回答「这周干了什么」。
                 数字按 7 个自然日滚动（和 AI 用量卡同窗口），明细与叙述在弹窗里。 -->
            <section v-if="cardVisible('review')" class="card span-3" :style="{ order: cardOrder('review') }">
              <header class="card-head">
                <TrendingUp :size="13" class="t-ic" />
                <span class="card-title">{{ t('dash_review_title') }}</span>
                <button v-if="review" class="card-link" @click="reviewOpen = true">
                  {{ t('reviewOpen') }}<ChevronRight :size="11" />
                </button>
              </header>
              <p v-if="reviewFailed" class="empty">
                {{ t('dash_load_failed') }}
                <button class="qc-link" @click="loadDigest()">{{ t('retry') }}</button>
              </p>
              <p v-else-if="!review" class="empty">{{ t('reviewLoading') }}</p>
              <template v-else>
                <!-- 卡身要自己带内边距：.card 只有 .card-head 有 padding，正文直接铺到
                     卡边会跟标题左缘错开（原来四格读数就贴在卡片左边框上）。 -->
                <div class="rv-mini-body rv-open" role="button" tabindex="0"
                     :title="t('reviewOpen')"
                     @click="reviewOpen = true"
                     @keydown.enter.prevent="reviewOpen = true"
                     @keydown.space.prevent="reviewOpen = true">
                  <div class="rv-mini">
                    <div class="rv-mini-cell">
                      <span class="rv-mini-k">{{ t('reviewStatTodosDone') }}</span>
                      <span class="rv-mini-v">{{ review.todosDone }}</span>
                    </div>
                    <div class="rv-mini-cell">
                      <span class="rv-mini-k">{{ t('reviewStatFocus') }}</span>
                      <span class="rv-mini-v">{{ review.focusMinutes }}<em>{{ t('reviewUnitMinute') }}</em></span>
                    </div>
                    <div class="rv-mini-cell">
                      <span class="rv-mini-k">{{ t('reviewStatAI') }}</span>
                      <span class="rv-mini-v">¥{{ review.aiCost.toFixed(2) }}</span>
                    </div>
                    <div class="rv-mini-cell">
                      <span class="rv-mini-k">{{ t('reviewStatContent') }}</span>
                      <span class="rv-mini-v">{{ review.feedNew + review.notesNew + review.linksNew }}</span>
                    </div>
                  </div>
                  <p class="rv-mini-foot">{{ t('reviewCardFoot', { from: review.from, to: review.to }) }}</p>
                </div>
              </template>
            </section>
          </div>
      </div>
    </div>

    <!-- 邮件原文：组件内部自己 Teleport 到 body，放在根节点内部不占文档流。
         必须待在 .qd-page 里面 —— App 的内容区是 <Transition mode="out-in">，
         它只能动画「单元素根」；多一个同级节点就成了 fragment（根不唯一），
         Vue 会报 "Component inside <Transition> renders non-element root node"，
         并且 out-in 切页时旧节点撤掉、新节点进不来，整块内容区变空白。 -->
    <MailDetailDialog
      :visible="!!mailDetailId"
      :mail-id="mailDetailId"
      :fallback="mailDetailFallback"
      @close="mailDetailId = ''"
    />

    <!-- 周复盘明细：数字已经在卡片里拉过一次，弹窗直接用，不再发一轮 IPC。 -->
    <WeeklyReviewDialog
      v-if="reviewOpen && review"
      :data="review"
      @close="reviewOpen = false"
    />

    <!-- 今日完整时间线（原侧栏「今日视图」页）。放根节点内，QdModal 自己 Teleport 到 body。 -->
    <TodayDialog :visible="todayOpen" @close="todayOpen = false" />
  </div>
</template>

<style scoped>
/* 内容最宽 1680：再宽的话六行清单会被拉成一整条，眼睛要横跨半屏才读完一行；
   1680 在 1920 的屏幕上只留 120 的边距，不会再出现「中间一条窄带、两边全是空白」。 */
.dash {
  max-width: var(--content-max); margin: 0 auto;
  display: flex; flex-direction: column; gap: var(--space-5);
}

/* ---- 概览带：卡头 + 六读数共用一根线 ----
 * 问候搬到上面的「今日」卡后，原第一列会整块空掉；改成一条窄卡头 + 六等分网格，
 * 既补上留白，也把读数从四个扩到六个（新增两项取本页已有数据，不发新请求）。 */
.band {
  display: flex; flex-direction: column;
  background: var(--color-card-bg);
  border: 1px solid var(--card-border-color);
  border-radius: var(--radius-md);
  /* 抬起来的板：否则读数和页面底色几乎同层 */
  box-shadow: var(--shadow-card);
  overflow: hidden;
}
.band-head {
  display: flex; align-items: center; gap: var(--space-3);
  padding: var(--space-4) var(--space-6);
}
.band-head-dot {
  width: 6px; height: 6px; flex-shrink: 0;
  border-radius: 50%; background: var(--color-success);
}
.band-head-dot.alert { background: var(--color-danger); }
.band-head-title { font-size: var(--text-sm); font-weight: 600; color: var(--color-text-secondary); }
.band-head-hint { font-size: var(--text-caption); color: var(--color-text-caption); min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.band-head-meta { margin-left: auto; flex-shrink: 0; font-size: var(--text-caption); color: var(--color-text-caption); white-space: nowrap; }
/* 七格读数：前六格是「现在」，末格是订阅未读。窄屏两列时末格跨两列，
   否则右下角会空一格、还缺一条横线。 */
.band-grid { display: grid; grid-template-columns: repeat(7, minmax(0, 1fr)); }
.band-grid > * + * { border-left: 1px solid var(--color-border); }

/* 读数三行全部左对齐：数字是主角，foot 只是注脚，右对齐的对角线留白反而显得散 */
.readout {
  display: flex; flex-direction: column; gap: var(--space-1); min-width: 0;
  padding: var(--space-4) var(--space-5);
  background: none; border: 0; font: inherit; text-align: left; color: inherit;
  cursor: pointer; transition: background-color var(--transition-fast);
}
.readout:hover { background: var(--color-bg-hover); }
/* 悬停时数字提成强调色：这块是按钮，但六个读数并排时看不出可点。
   异常态不动（它已经是红的，再变蓝反而丢失警示）。 */
.readout:not(.alert):hover .r-num { color: var(--color-accent-ink); }
.readout.static { cursor: default; }
.readout.static:hover { background: none; }
.r-label {
  display: flex; align-items: center; gap: 5px;
  font-size: var(--text-caption); color: var(--color-text-caption); white-space: nowrap;
}
/* 大号读数：mono 保证四位数字不跳宽，字距收一点让它更像"仪表读数"而不是代码 */
.r-num {
  font-family: var(--font-mono); font-variant-numeric: tabular-nums;
  font-size: var(--text-2xl); font-weight: 600; 
  line-height: 1.2; color: var(--color-text-primary);
}
.r-foot {
  font-size: var(--text-caption); color: var(--color-text-caption);
  overflow: hidden; text-overflow: ellipsis; white-space: nowrap;
}
.r-foot.danger { color: var(--color-danger-ink); }
/* 异常读数只染数字——一排四个数字里，颜色比符号更快被看见。
   再加一档很轻的呼吸（2.4s、opacity 1→0.55）：静止的红字在深色底上容易被当成装饰，
   动起来才会被真正读到；幅度压得很小，不是闪烁。 */
.readout.alert .r-num { color: var(--color-danger-ink); animation: dash-alert 2.4s ease-in-out infinite; }
@keyframes dash-alert { 0%, 100% { opacity: 1; } 50% { opacity: 0.55; } }
@media (prefers-reduced-motion: reduce) { .readout.alert .r-num { animation: none; } }

/* ---- 卡片网格 ----
 * 6 列基底 + 跨列：健康卡 4 格、其余 2 格，重要内容拿大位，不再是六张同构卡片平铺。
 * align-items 保持默认 stretch —— 同一行的卡片等高，底边对齐，比参差的下边缘好读。
 */
/* 数据新鲜度：过期数字不能被当成实时状态 */
.band-head-meta.stale { color: var(--color-warning-ink); }
.band-head-meta.old { color: var(--color-danger-ink); }
.band-head-meta.unknown { color: var(--color-text-muted); }
.band-refresh { margin-left: var(--space-1); }
.readout.is-failed { opacity: 0.72; }
.readout.is-failed .r-num { color: var(--color-text-muted); }
.dash-card-gear { margin-left: var(--space-2); }

/* 接下来 + 近 7 天活动 */
/* 卡身的左右内边距只能靠这里补：.card 自身没有 padding（只有 .card-head 有），
   不加的话磁贴和底部的活动条会顶到卡片边框、比标题左缘还外一截。 */
.next-grid { display: grid; grid-template-columns: repeat(auto-fill, minmax(150px, 1fr)); gap: var(--space-2); padding-inline: var(--card-pad); }
.next-item {
  display: flex; flex-direction: column; gap: 2px; text-align: left;
  padding: var(--space-2) var(--space-3);
  background: var(--color-bg-tertiary); border: 1px solid var(--color-border-light);
  border-radius: var(--radius-sm); cursor: pointer;
}
.next-item:hover { border-color: var(--color-accent); }
.next-time { font-size: var(--text-caption); color: var(--color-text-caption); }
/* 主次两级：任务名粗一档、副标签降到 muted。原来两者都是 secondary，
   全局提亮之后几乎同级，一行里读不出哪个是主角。 */
.next-label { font-size: var(--text-sm); font-weight: 600; color: var(--color-text-primary); overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.next-sub { font-size: var(--text-caption); color: var(--color-text-caption); }
.activity-strip {
  display: flex; flex-wrap: wrap; align-items: center; gap: var(--space-2);
  /* 上下留白之外还要左右缩进：这一条是整块铺到卡边的（靠 border-top 当分隔线），
     文字若也跟着贴边，就和上面的标题错开一截，看着像跑出卡片。 */
  margin-top: var(--space-3);
  padding: var(--space-3) var(--card-pad) var(--space-4);
  border-top: 1px solid var(--color-border-light);
}
.activity-label { font-size: var(--text-caption); color: var(--color-text-caption); }
.activity-pill {
  font-size: var(--text-xs); color: var(--color-text-secondary);
  padding: 2px var(--space-2); border-radius: var(--radius-sm);
  background: var(--color-bg-tertiary);
}

/* 卡片显隐/排序配置条 */
.dash-card-settings {
  background: var(--color-card-bg);
  border: 1px solid var(--card-border-color);
  border-radius: var(--radius-md);
  padding: var(--space-4) var(--space-5);
}
.dcs-head { display: flex; align-items: center; gap: var(--space-3); margin-bottom: var(--space-3); }
.dcs-hint { color: var(--color-text-caption); font-size: var(--text-caption); }
.dcs-head .qc-link { margin-left: auto; display: inline-flex; align-items: center; gap: var(--space-1); }
.dcs-list { display: grid; grid-template-columns: repeat(auto-fill, minmax(220px, 1fr)); gap: var(--space-2); }
.dcs-row {
  display: flex; align-items: center; gap: var(--space-2);
  padding: var(--space-1) var(--space-2);
  border: 1px solid var(--color-border-light); border-radius: var(--radius-sm);
  cursor: grab;
  transition: opacity var(--transition-fast), box-shadow var(--transition-fast);
}
.dcs-row:focus-visible { outline: 2px solid var(--color-accent); outline-offset: 2px; }
.dcs-row.dragging { opacity: 0.45; }
/* 落点指示线沿用 SettingsNav 的 inset 画法，不加额外 DOM */
.dcs-row.drop-before { box-shadow: inset 0 2px 0 0 var(--color-accent); }
.dcs-row.is-hidden { opacity: 0.55; }
.dcs-grip { color: var(--color-text-muted); flex-shrink: 0; }
.dcs-name { flex: 1; font-size: var(--text-sm); color: var(--color-text-primary); }
.dcs-actions { display: flex; align-items: center; gap: 2px; }

.cards {
  display: grid; gap: var(--space-5);
  grid-template-columns: repeat(6, minmax(0, 1fr));
}
/* 只有两档宽度，这样任何断点下的节奏都一样：
   span-3 = 半行（6 列里 3 列 / 2 列里 1 列）、span-6 = 整行。
   三档以上（2/3/4/6）混排时，2 列布局里会出现「半格落单」——奇数张 span-2 必然留空。 */
.span-3 { grid-column: span 3; }
.span-6 { grid-column: 1 / -1; }

.card {
  background: var(--color-card-bg);
  border: 1px solid var(--card-border-color);
  border-radius: var(--radius-md);
  box-shadow: var(--shadow-card);
  overflow: hidden;
  /* 列向 flex：卡内空态才能吃掉剩余高度并居中。同行的卡本来就由 grid stretch
     等高，但内容矮的那张底部会剩一大片毛坯白（空态），看起来像没加载完。 */
  display: flex;
  flex-direction: column;
}
.card-head {
  display: flex; align-items: center; gap: var(--space-3);
  padding: var(--space-4) var(--card-pad);
}
.t-ic { color: var(--color-text-muted); flex-shrink: 0; }
.card-title { font-size: var(--text-sm); font-weight: 600; color: var(--color-text-primary); }
.card-count {
  font-family: var(--font-mono); font-variant-numeric: tabular-nums;
  font-size: var(--text-2xs); line-height: 15px; padding: 0 var(--space-3); border-radius: var(--radius-full);
  color: var(--color-text-muted); background: var(--color-bg-tertiary);
}
.card-count.bad { color: var(--color-danger-ink); background: var(--color-danger-bg); }
.card-link {
  display: inline-flex; align-items: center; gap: 1px; margin-left: auto;
  background: none; border: 0; padding: 0; cursor: pointer;
  font: inherit; font-size: var(--text-caption); color: var(--color-text-caption);
  /* 满屏「全部 ›」是噪音：静止时压到半透明，鼠标进卡才回到正常亮度。
     不是 display:none——键盘 Tab 仍能聚焦，悬停也有 0.15s 过渡不至于突然冒出。 */
  opacity: 0.55;
  transition: color var(--transition-fast), opacity var(--transition-fast);
}
.card:hover .card-link,
.card-link:focus-visible { opacity: 1; }
.card-link:hover { color: var(--color-accent-ink); }

/* 卡片内的空态：不居中反而是对的（列表为空时上方还有热力条/分布条），
   但留白要够，否则一行灰字像被漏掉的说明。整卡只有空态时（脚本任务那种）
   让它吃掉剩余高度并垂直居中，卡不会再剩半截毛坯白。 */
.empty { margin: 0; padding: var(--space-8) var(--space-6); font-size: var(--text-sm); line-height: 1.6; color: var(--color-text-muted); }
.card > .empty { flex: 1; display: flex; align-items: center; justify-content: center; text-align: center; }

/* ---- 可用率热力条 ----
 * 48 格固定，格宽随卡头选的 1h/24h/7d 换算：绿=全程在线、红=挂过、暗=无数据。 */
.ribbon-range {
  display: inline-flex; align-items: center; gap: 2px;
  padding: 2px; border-radius: var(--radius-sm); background: var(--color-bg-tertiary);
}
.ribbon-range button {
  border: 0; background: transparent; cursor: pointer;
  padding: 2px var(--space-2); border-radius: var(--radius-sm);
  font-size: var(--text-2xs); color: var(--color-text-muted);
  font-variant-numeric: tabular-nums;
  transition: color var(--transition-fast), background-color var(--transition-fast);
}
.ribbon-range button:hover { color: var(--color-text-primary); }
.ribbon-range button.active { color: var(--color-accent-ink); background: var(--color-bg-active); }
.ribbon-range button:focus-visible { outline: 2px solid var(--color-accent); outline-offset: 1px; }

.ribbon-wrap {
  padding: var(--space-3) 14px var(--space-4);
  border-bottom: 1px solid var(--color-border);
}
.ribbon-meta {
  display: flex; align-items: baseline; gap: var(--space-3);
  margin-bottom: var(--space-3);
}
.ribbon-label { font-size: var(--text-caption); color: var(--color-text-caption); }
.ribbon-pct {
  margin-left: auto; font-size: var(--text-md); font-weight: 600;
  font-variant-numeric: tabular-nums; color: var(--color-success-ink);
}
.ribbon-pct.bad { color: var(--color-danger-ink); }

.ribbon { display: flex; gap: var(--space-1); height: 16px; }
.cell { flex: 1 1 0; min-width: 0; border-radius: var(--radius-2xs); background: var(--color-bg-tertiary); }
/* 整条全绿会炸：up 用 55% 透明度压成「在线但不刺眼」，down 保持饱和 */
.cell.up { background: var(--color-success); opacity: .5; }
.cell.down { background: var(--color-danger); opacity: .85; }

/* 行内 mini 条：宽度固定，与名称/徽章同行；格子数同全局条，密度一致才像一张图 */
.ribbon.mini { width: 132px; flex-shrink: 0; height: 12px; }
.up-pct {
  width: 52px; flex-shrink: 0; text-align: right;
  font-size: var(--text-xs); font-variant-numeric: tabular-nums;
  color: var(--color-text-secondary);
}

/* ---- 待办到期分布条：三段各按数量占比，颜色即语义 ---- */
.todo-dist { display: flex; gap: var(--space-1); height: 5px; margin: var(--space-3) 14px 0; }
.seg { min-width: 6px; border-radius: var(--radius-2xs); }
.seg.danger { background: var(--color-danger); }
.seg.warn { background: var(--color-warning); }
.seg.ok { background: var(--color-accent); opacity: .55; }

/* ---- 验证码 / 置物架：两张 span-3 的「取用型」卡片 ----
 * 与上面的读数/清单卡共用 .card/.card-head/.empty/.db-icon-btn，
 * 这里只补它们独有的行内结构，不再造第二套页头或按钮。 */
.qc-actions { display: flex; align-items: center; gap: var(--space-1); margin-left: auto; }
/* .card-link 自带 margin-left:auto（单个链接靠右），放进已经 auto 的容器里会多推一次 */
.qc-actions .card-link { margin-left: 0; }

/* ---- 卡头下拉菜单（置物架的「添加」） ----
 * Teleport 到 body + fixed，与设置浮层同一套定位（placeFloating）。
 * 只有两项且都是短词，所以不做分组、不做勾选，点完即关。 */
.db-menu {
  position: fixed; z-index: var(--z-dropdown); min-width: 148px; padding: var(--space-2);
  background: var(--color-popover-bg);
  border: 1px solid var(--color-border);
  border-radius: var(--radius-md);
  box-shadow: var(--shadow-lg);
  display: flex; flex-direction: column; gap: 1px;
}
.db-menu-item {
  display: flex; align-items: center; gap: var(--space-3);
  width: 100%; padding: var(--space-3) var(--space-4);
  background: none; border: none; border-radius: var(--radius-sm);
  color: var(--color-text-secondary);
  font-size: var(--text-sm); text-align: left; cursor: pointer;
  transition: background var(--transition-fast), color var(--transition-fast);
}
.db-menu-item:hover { background: var(--color-bg-hover); color: var(--color-text-primary); }
.db-menu-item:disabled { opacity: .45; cursor: default; background: none; color: var(--color-text-secondary); }
.db-menu-sep { height: 1px; margin: var(--space-2) var(--space-3); background: var(--color-border); }
/* ---- 置物架分组 ---- */
.shelf-group + .shelf-group { margin-top: var(--space-3); }
.shelf-group-head {
  display: flex; align-items: center; gap: var(--space-2);
  min-height: 26px; padding: var(--space-2) 0 var(--space-1);
  border-bottom: 1px solid var(--color-border);
  color: var(--color-text-caption); font-size: var(--text-caption);
}
.shelf-group-ic { flex-shrink: 0; color: var(--color-text-muted); }
.shelf-group-name { font-weight: 600; color: var(--color-text-secondary); cursor: text; }
.shelf-group-name.muted { font-weight: 400; color: var(--color-text-caption); }
.shelf-group-count {
  min-width: 16px; padding: 0 var(--space-2);
  border-radius: var(--radius-full); background: var(--color-bg-secondary);
  font-size: var(--text-caption); text-align: center;
}
.shelf-group-fill { flex: 1; }
.shelf-group-input {
  flex: 1; min-width: 0; height: 22px; padding: 0 var(--space-2);
  background: var(--color-bg-primary);
  border: 1px solid var(--color-border);
  border-radius: var(--radius-sm);
  color: var(--color-text-primary);
  font-size: var(--text-caption); font-family: inherit;
}
.shelf-group-input:focus { outline: none; border-color: var(--color-accent); }
.shelf-row { cursor: grab; }
.shelf-row.dragging { opacity: .45; }
.qc-body { padding: 0 var(--space-5) var(--space-3); min-height: 106px; }
.qc-empty {
  display: flex; flex-direction: column; align-items: center; justify-content: center;
  gap: var(--space-2); min-height: 100px;
}
.qc-link {
  background: none; border: 0; padding: 0; cursor: pointer;
  font: inherit; color: var(--color-accent-ink);
}
.qc-link:hover { text-decoration: underline; }
.qc-more { padding: var(--space-2) 0 var(--space-1); font-size: var(--text-2xs); }
.qc-error { color: var(--color-danger-ink); }
.qc-conn { display: block; margin-top: var(--space-3); font-size: var(--text-2xs); line-height: 1.4; }
.qc-conn.ok { color: var(--color-text-muted); }
.qc-conn.bad { color: var(--color-danger-ink); word-break: break-word; }
.qc-ok { color: var(--color-success-ink); }
.qc-list { list-style: none; margin: 0; padding: 0; }
.qc-row {
  display: flex; align-items: center; gap: var(--space-2);
  min-height: 46px; padding: var(--space-2) 0;
  border-top: 1px solid var(--color-border);
}
.qc-row:first-child { border-top: 0; }
.qc-row.expired { opacity: .5; }
/* 邮件通知深链定位后的短暂高亮：复用卡片里的行，不新增任何 UI */
.qc-row.qc-flash {
  background: var(--color-bg-hover);
  box-shadow: inset 2px 0 0 var(--color-accent);
  animation: qc-flash 1.8s ease-out 1;
}
@keyframes qc-flash {
  0%, 55% { background: var(--color-bg-hover); }
  100% { background: transparent; }
}
.qc-code {
  flex-shrink: 0; min-width: 78px; font-size: var(--text-lg); font-weight: 600;
  letter-spacing: .06em; color: var(--color-accent-ink);
}
/* 安全提醒没有码：同一列只留「图标 + 文字」，不套橙色背景块。
   之前带底色的胶囊 + 橙色标题，两行安全提醒会把中间的验证码行夹成一块
   突兀的补丁；标题也回到普通行的颜色，语义交给左侧小盾牌表达。 */
.qc-alert {
  flex-shrink: 0; min-width: 78px;
  display: inline-flex; align-items: center; gap: 5px;
  color: var(--color-warning-ink); font-size: var(--text-xs); font-weight: 500;
}
.qc-alert span { color: var(--color-text-secondary); font-size: var(--text-xs); font-weight: 400; }
.qc-slot { pointer-events: none; }
.qc-file-ic {
  display: grid; place-items: center; flex-shrink: 0;
  width: 24px; height: 24px; color: var(--color-text-muted);
}
.qc-meta { display: flex; flex-direction: column; gap: var(--space-1); flex: 1; min-width: 0; }
.qc-name {
  font-size: var(--text-sm); color: var(--color-text-primary);
  white-space: nowrap; overflow: hidden; text-overflow: ellipsis;
}
.qc-sub {
  font-size: var(--text-caption); color: var(--color-text-caption);
  white-space: nowrap; overflow: hidden; text-overflow: ellipsis;
}
.qc-dot { width: 6px; height: 6px; border-radius: var(--radius-full); flex-shrink: 0; }
.qc-dot.up { background: var(--color-success); }
.qc-dot.down { background: var(--color-danger); }
/* 首次同步尚未出结果：中性灰，别用红点把「正在连」说成「连不上」 */
.qc-dot.pending { background: var(--color-text-muted); }
/* 脚本卡的两档：跑着的用警告色（「进行中」既不是成功也不是失败），
   从没跑过用中性灰——新建还没跑过一次不该摆出红点。 */
.qc-dot.run { background: var(--color-warning); }
.qc-dot.idle { background: var(--color-text-muted); }
/* 邮箱设置浮层里的账号列表：选中态用 bg-hover，不要再套一层卡片面层——
   浮层里再挖一块更暗的面，看起来会像个洞。列表只用一圈描边分组。 */
.qc-acct-head {
  display: flex; align-items: center; justify-content: space-between; gap: var(--space-2);
}
.qc-acct-title { font-size: var(--text-xs); font-weight: 600; color: var(--color-text-secondary); }
.qc-acct-title em {
  margin-left: 5px; font-style: normal; font-weight: 400; color: var(--color-text-muted);
}
.qc-acct-add {
  display: inline-flex; align-items: center; gap: var(--space-2); flex-shrink: 0;
  padding: 3px var(--space-4); border: 1px solid var(--color-border); border-radius: var(--radius-sm);
  background: none; font: inherit; font-size: var(--text-xs); color: var(--color-accent-ink); cursor: pointer;
}
.qc-acct-add:hover { background: var(--color-accent-bg); border-color: var(--color-accent); }
.qc-acct-list {
  display: flex; flex-direction: column; gap: var(--space-1);
  max-height: 136px; overflow-y: auto; scrollbar-width: thin;
  padding: 3px; border: 1px solid var(--color-border); border-radius: var(--radius-sm);
}
.qc-acct-row {
  display: flex; align-items: center; gap: var(--space-2);
  padding: var(--space-3) 7px; border: 1px solid transparent; border-radius: var(--radius-xs);
}
.qc-acct-row:hover { background: var(--color-bg-hover); }
.qc-acct-row.active { background: var(--color-bg-hover); border-color: var(--color-border); }
.qc-acct-name {
  flex: 1; min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap;
  background: none; border: 0; padding: 0; text-align: left;
  font: inherit; font-size: var(--text-sm); color: var(--color-text-secondary); cursor: pointer;
}
.qc-acct-row.active .qc-acct-name { color: var(--color-text-primary); }
.qc-acct-state { font-size: var(--text-2xs); flex-shrink: 0; }
.qc-acct-state.ok { color: var(--color-success-ink); }
.qc-acct-state.bad { color: var(--color-danger-ink); }
.qc-acct-state.pending, .qc-acct-state.off { color: var(--color-text-muted); }
.qc-acct-del { opacity: .55; }
.qc-acct-row:hover .qc-acct-del, .qc-acct-row.active .qc-acct-del { opacity: 1; }
.qc-acct-row .qc-acct-del:hover { color: var(--color-danger-ink); }
.qc-acct-empty {
  margin: 0; padding: 9px 10px;
  border: 1px dashed var(--color-border); border-radius: var(--radius-sm);
  font-size: var(--text-caption); color: var(--color-text-caption);
}
.qc-acct-form-head {
  display: flex; align-items: baseline; gap: var(--space-3);
  padding-top: var(--space-2); border-top: 1px solid var(--color-border);
  font-size: var(--text-xs); font-weight: 600; color: var(--color-text-secondary);
}
.qc-acct-form-target {
  min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap;
  font-size: var(--text-caption); font-weight: 400; color: var(--color-text-caption);
}
/* 邮箱浮层比日期面板高，视口一矮内容就要滚；「测试连接 / 保存」是唯一出口，
   滚到看不见等于加不了邮箱。改成三段式：标题与操作栏固定，只有中间滚。
   不用 sticky 底栏——它会盖住还没滚到的输入框，最后一行永远点不到。 */
.db-settings.qd-mail-settings { overflow: hidden; }
.qd-mail-settings .qd-mail-body {
  display: flex; flex-direction: column; gap: var(--space-3);
  /* 面板只有 max-height、没有固定 height，flex-basis:0 会让它被算成 0 高。
     用 auto 撑内容 + 允许收缩：内容少时面板自然收拢，超高时压缩这一段并内部滚动。 */
  flex: 0 1 auto; min-height: 0; overflow-y: auto; scrollbar-width: thin;
  padding-right: var(--space-1);
}
/* 滚动区内部同样禁止收缩：否则 body 一被压缩，列表又会被挤成一条线。 */
.qd-mail-body > * { flex-shrink: 0; }
.qd-mail-settings .db-settings-foot {
  flex-shrink: 0; padding-top: var(--space-3); border-top-color: var(--color-border-light);
}
.qc-drop.over, .qc-drop.file-drop-target-active { background: var(--color-accent-bg); }
.qc-port { width: 76px; flex-shrink: 0; }

/* ---- AI 用量 ----
 * 左「今日 / 七日」两个钱数、右柱状条与模型占比：钱是结论，柱与占比是佐证，
 * 所以左边给固定窄栏（数字不会因为窗口宽度变来变去），右边吃掉剩余宽度。
 *
 * 柱宽必须封顶：flex:1 在千像素宽的卡里会让 7 根柱变成 7 个方块，看着像色块不像图。
 * 封顶后多出来的宽度交给 space-between 摊到间隙上。
 * 模型占比用「换行胶囊」而不是等分栅格——模型名长度能差一倍，栅格一定会出现两项贴合。 */
.ai-body {
  display: flex; align-items: stretch; gap: var(--space-6);
  padding: var(--space-4) var(--space-5);
}
.ai-side {
  display: flex; gap: var(--space-6); flex-shrink: 0;
  padding-right: var(--space-5); border-right: 1px solid var(--color-border);
}
.ai-stat { display: flex; flex-direction: column; gap: 1px; min-width: 84px; }
.ai-label { font-size: var(--text-caption); color: var(--color-text-caption); }
.ai-num {
  font-family: var(--font-mono); font-variant-numeric: tabular-nums;
  font-size: var(--text-2xl); font-weight: 600;  line-height: 1.25;
  color: var(--color-text-primary);
}
.ai-sub { font-size: var(--text-caption); color: var(--color-text-caption); white-space: nowrap; }
.ai-chart { flex: 1; min-width: 0; display: flex; flex-direction: column; gap: var(--space-3); }
/* 柱条基线：重写前由 .ai-bars 自己画，换成图形库后图表组件只管画布，
   基线留在外层，免得和图表内部的圆角/overflow 样式打架。 */
.ai-bars { border-bottom: 1px solid var(--color-border); }
/* 模型占比：等分整行。
 * 这里不能用固定列数或按内容自宽——前者遇到名字长短不一会挤到一起，
 * 后者（原先的胶囊流）在 1600px 宽的卡里只排到左边半行，右边一片空白。
 * flex:1 1 0 让每项等分、恰好铺满；名字给 min-width:0 + ellipsis 才不会撑破。 */
.ai-models {
  list-style: none; margin: 0; padding: 0;
  display: flex; flex-wrap: wrap; gap: var(--space-3) var(--space-3);
}
/* 基宽 130 起、可换行：半行卡里三个模型会折成两行，宽卡里仍是一行均分。
 * 底色用 bg-hover 而不是 bg-tertiary：卡片底 #171b22 与 tertiary #1b202a 只差
 * 4~5 级亮度，胶囊底等于不存在，右端那个「89%」看起来像悬在柱子下面的横轴刻度，
 * 而不是和左边模型名一组。 */
.ai-model {
  flex: 1 1 130px; min-width: 0;
  display: inline-flex; align-items: center; gap: var(--space-3);
  padding: 3px 9px; border-radius: var(--radius-sm);
  background: var(--color-bg-hover); font-size: var(--text-xs);
}
.ai-model-name {
  flex: 1; min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap;
  color: var(--color-text-secondary);
}
.ai-model-pct { flex-shrink: 0; color: var(--color-text-muted); font-variant-numeric: tabular-nums; }

/* 内联 {query} 输入条：与命令面板的 quicklink 二级态同款，仅换作用域前缀 */
.dash-inline-bar {
  display: flex; align-items: center; gap: var(--space-3);
  padding: var(--space-4) 14px;
}
.inline-prefix {
  display: flex; align-items: center; gap: var(--space-3);
  color: var(--color-accent-ink); font-size: var(--text-md);
  font-weight: 500; flex-shrink: 0;
}
.inline-name { color: var(--color-accent-ink); }
.inline-sep { color: var(--color-text-muted); }
.dash-inline-input {
  flex: 1; min-width: 0; font: inherit;
  padding: var(--space-2) var(--space-3);
  color: var(--color-text-primary); background: var(--color-bg-tertiary);
  border: 1px solid var(--color-border); border-radius: var(--radius-sm);
  font-size: var(--text-base); outline: none;
}
.dash-inline-input:focus { border-color: var(--color-accent); }
.inline-cancel {
  display: flex; align-items: center; justify-content: center;
  width: 24px; height: 24px; border: none; border-radius: var(--radius-sm);
  background: var(--color-bg-tertiary); color: var(--color-text-muted);
  cursor: pointer; flex-shrink: 0;
  transition: background 0.12s, color 0.12s;
}
.inline-cancel:hover { background: var(--color-bg-hover); color: var(--color-text-primary); }

/* ---- 最近使用磁贴 ----
 * 用等分网格而不是「按内容自宽 + 换行」：后者在宽屏下只排到左边半行，
 * 整张卡右半边空着，看起来像没加载完。auto-fit 让这一行里每个磁贴均分，
 * 项目少时也只是每块变宽，不会留出缺口。 */
.tiles {
  display: grid; gap: var(--space-3);
  grid-template-columns: repeat(auto-fit, minmax(180px, 1fr));
  padding: var(--space-4) 14px;
}
.tile {
  display: flex; align-items: center; gap: var(--space-3);
  min-width: 0;
  padding: var(--space-4) 14px var(--space-4) 10px;
  background: var(--color-bg-tertiary); border: 1px solid var(--color-border);
  border-radius: var(--radius-sm);
  font: inherit; cursor: pointer; text-align: left;
  transition: border-color var(--transition-fast), background-color var(--transition-fast);
}
.tile:hover { border-color: var(--color-accent-border-strong); background: var(--color-bg-hover); }
.tile-ic {
  display: grid; place-items: center; flex-shrink: 0;
  width: 26px; height: 26px; border-radius: var(--radius-xs);
  background: var(--color-accent-bg); color: var(--color-accent-ink);
}
/* 真图标多半自己带底色（应用图标是圆角方块、favicon 是站点色），
   再垫一层浅色底会看起来像贴了两层皮，所以只留透明底。 */
.tile-ic.has-icon { background: transparent; }
.tile-ic-img { width: 20px; height: 20px; object-fit: contain; border-radius: var(--radius-xs); }
/* 名字吃掉中间的剩余宽度，把类型徽标顶到右端——磁贴变宽后两端对齐才不散 */
.tile-name {
  flex: 1; min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap;
  font-size: var(--text-sm); font-weight: 500; color: var(--color-text-primary);
}
.tile-type {
  flex-shrink: 0; font-size: var(--text-caption); color: var(--color-text-caption);
  padding: 1px var(--space-2);
}

/* ---- 行 ---- */
.rows { list-style: none; margin: 0; padding: var(--space-2); display: flex; flex-direction: column; }
.row {
  display: flex; align-items: center; gap: var(--space-4);
  height: 32px; padding: 0 var(--space-4); border-radius: var(--radius-xs);
  font-size: var(--text-sm); min-width: 0;
}
/* WebView2 不支持 :has()，所以「这行可点」只能靠显式 class，不能靠子元素推断 */
.row.clickable { cursor: pointer; }
.row:hover { background: var(--color-bg-hover); }
.row-title {
  flex: 1; min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap;
  color: var(--color-text-primary);
}
.row-icon { color: var(--color-text-muted); flex-shrink: 0; }
/* 语言短标签（PY/JS/GO…）：等宽 + 描边，比彩色药丸安静，一行里不抢标题。 */
.scr-tag {
  flex-shrink: 0; font-family: var(--font-mono); font-size: var(--text-2xs);
  line-height: 1.6; padding: 0 4px; border-radius: var(--radius-xs);
  color: var(--color-text-muted); border: 1px solid var(--color-border);
}
.row-target {
  max-width: 46%; flex-shrink: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap;
  font-family: var(--font-mono); font-size: var(--text-caption); color: var(--color-text-caption);
}
.mono { font-family: var(--font-mono); }

/* 勾选框：常态只是一圈细线，悬停才浮出「完成」的绿色，避免六行全是花花绿绿的圆点 */
.check {
  display: grid; place-items: center; flex-shrink: 0;
  width: 16px; height: 16px; padding: 0;
  background: none; border: 1.5px solid var(--color-border-light); border-radius: 50%;
  color: transparent; cursor: pointer;
  transition: color var(--transition-fast), border-color var(--transition-fast), background-color var(--transition-fast);
}
.row:hover .check { color: var(--color-text-muted); border-color: var(--color-text-muted); }
.row .check:hover {
  color: var(--color-success-ink); border-color: var(--color-success); background: var(--color-success-bg);
}

.dot { width: 6px; height: 6px; border-radius: 50%; flex-shrink: 0; background: var(--color-text-disabled); }
.dot.up { background: var(--color-success); }
.dot.down { background: var(--color-danger); box-shadow: 0 0 0 3px var(--color-danger-bg); }

/* 优先级用一个小三角点，比再写一个「高」字省地方，也不与到期标撞色 */
.pri { width: 0; height: 0; flex-shrink: 0; border-left: 3px solid transparent; border-right: 3px solid transparent; border-bottom: 5px solid var(--color-danger); }

.due {
  flex-shrink: 0; font-size: var(--text-caption); line-height: 1.6; padding: 0 5px;
  border-radius: var(--radius-xs); color: var(--color-text-caption); background: var(--color-bg-tertiary);
}
.due.warn { color: var(--color-danger-ink); background: var(--color-danger-bg); }

.port {
  width: 44px; flex-shrink: 0;
  font-family: var(--font-mono); font-variant-numeric: tabular-nums;
  font-size: var(--text-sm); color: var(--color-text-secondary);
}
/* 端口行：端口号是主键（等宽），进程名跟在它后面做注解、不需要吃掉整行宽度。
   原来进程名是 primary 色 + flex:1，和端口号抢主角，右侧「本应用」标签被推得很远。 */
.row-title.is-proc { flex: 0 1 auto; color: var(--color-text-secondary); }
/* 进程名不再吃满整行后，「本应用」标签要自己贴到右端 */
.row-title.is-proc + .due { margin-left: auto; }
.mono { font-family: var(--font-mono); }

/* Git 行的 ↑↓ 与干净标记 */
.git-ab { font-family: var(--font-mono); font-size: var(--text-xs); color: var(--color-warning-ink); flex-shrink: 0; }
.git-ab.down { color: var(--color-accent-ink); }
.git-ok { display: flex; color: var(--color-success-ink); flex-shrink: 0; }

.spin { animation: dash-spin 900ms linear infinite; }
@keyframes dash-spin { to { transform: rotate(360deg); } }

/* 断点只改列数、不改宽度档：6 列时 span-3 是半行；2 列时它也就是一列（auto）；
 * 单列时一律整行。因为只有 3/6 两档，任何宽度下都是「整行 / 半半」的同一节奏。
 *
 * 铁律：**span 永远不要大于当前列数**。`grid-column: span 3` 落在 2 列网格里不报错，
 * 浏览器会补一条隐式列来容纳它，于是同一行的卡宽度不一致（曾表现为
 * 「全屏能铺满、默认窗口下右边空一块」）。加卡片时先想 2 列布局怎么排。 */
@media (max-width: 1360px) {
  .cards { grid-template-columns: repeat(2, minmax(0, 1fr)); }
  .span-3 { grid-column: auto; }   /* 半行：2 列里就是一列 */
  .span-6 { grid-column: 1 / -1; }
  .ribbon.mini { width: 96px; }
}

@media (max-width: 1080px) {
  .cards { grid-template-columns: minmax(0, 1fr); }
  .span-3 { grid-column: 1 / -1; }   /* 单列下没有「半行」，一律整行 */
  /* AI 卡在窄屏横排会被压扁：左栏两个钱数是固定宽，柱子只剩几十像素。
     改成上下叠，分隔线从竖线换横线。 */
  .ai-body { flex-direction: column; gap: var(--space-4); }
  .ai-side {
    padding-right: 0; padding-bottom: var(--space-4);
    border-right: 0; border-bottom: 1px solid var(--color-border);
  }
  .band-grid { grid-template-columns: repeat(2, minmax(0, 1fr)); }
  /* 七个读数两两成行：奇数在左列，右边框当列间线；第三格起补行间横线 */
  .band-grid > * + * { border-left: 0; }
  .band-grid > .readout:nth-child(odd) { border-right: 1px solid var(--color-border); }
  .band-grid > .readout:nth-child(n+3) { border-top: 1px solid var(--color-border); }
  /* 七格凑不成整行：末格（订阅未读）占满最后一行，否则右下空一格 */
  .band-grid > .readout:last-child { grid-column: span 2; border-right: 0; }
}

/* ---- 今日卡：头部是问候 + 实时状态，主体靠竖线分三段 ---- */
.daybar {
  position: relative;
  display: flex; flex-direction: column;
  background: var(--color-card-bg);
  border: 1px solid var(--card-border-color);
  border-radius: var(--radius-md);
  box-shadow: var(--shadow-card);
  overflow: hidden;
}
.db-head {
  display: flex; align-items: center; gap: var(--space-4);
  min-height: 42px; padding: var(--space-2) var(--space-6);
  border-bottom: 1px solid var(--color-border);
}
.db-greeting {
  font-size: var(--text-xl); font-weight: 600; line-height: 1.3;
  color: var(--color-text-primary); white-space: nowrap; flex-shrink: 0;
}
.db-note {
  min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap;
  font-size: var(--text-caption); color: var(--color-text-caption);
}
.db-body {
  display: flex; align-items: center; gap: var(--space-6);
  min-height: 68px; padding: var(--space-4) var(--card-pad);
}
.db-date { display: flex; align-items: center; gap: var(--space-4); flex-shrink: 0; }
.db-day {
  font-family: var(--font-mono); font-variant-numeric: tabular-nums;
  font-size: var(--text-4xl); font-weight: 600; line-height: 1; 
  color: var(--color-text-primary);
}
.db-date-meta { display: flex; flex-direction: column; gap: var(--space-1); }
.db-ym { font-size: var(--text-sm); color: var(--color-text-secondary); white-space: nowrap; }
.db-week { font-size: var(--text-caption); color: var(--color-text-caption); white-space: nowrap; }

.db-lunar {
  display: flex; flex-direction: column; gap: 5px; flex: 1 1 auto; min-width: 0;
  padding-left: var(--space-6); border-left: 1px solid var(--color-border);
}
.db-lunar-main {
  display: flex; align-items: center; gap: var(--space-3); flex-wrap: wrap;
  font-size: var(--text-sm); color: var(--color-text-primary);
}
.db-ic { color: var(--color-text-muted); flex-shrink: 0; }
.db-title { font-weight: 600; }
.db-lunar-sub { display: flex; gap: var(--space-3); flex-wrap: wrap; }
.db-zodiac, .db-term, .db-festival {
  font-size: var(--text-caption); line-height: 1.6; padding: 0 var(--space-3);
  border-radius: var(--radius-full);
  color: var(--color-text-caption); background: var(--color-bg-tertiary);
}
.db-festival { color: var(--color-accent-ink); background: var(--color-accent-bg); }

/* 宜忌摘要：一行到底、过长省略，只有点开的全量详情才允许长高（且自带高度上限）。
   宜绿忌红走语义 token，深浅两套主题都随变量走；不写死任何色值。 */
.db-yiji { display: flex; flex-direction: column; gap: var(--space-2); min-width: 0; }
.db-yiji-toggle {
  display: flex; align-items: center; gap: var(--space-2); flex-wrap: nowrap;
  width: 100%; min-width: 0; padding: 0;
  background: none; border: 0; border-radius: var(--radius-xs);
  font: inherit; font-size: var(--text-xs); color: var(--color-text-secondary);
  text-align: left; cursor: pointer;
}
.db-yiji-toggle:hover { color: var(--color-text-primary); }
.db-yiji-toggle:focus-visible { outline: 1px solid var(--color-accent-border-strong); outline-offset: 2px; }
.yj-tag, .yj-label {
  flex-shrink: 0; padding: 0 5px; border-radius: var(--radius-xs);
  background: var(--color-bg-tertiary); font-size: var(--text-2xs); font-weight: 600; line-height: 16px;
}
.yj-tag.yi, .yj-label.yi { color: var(--color-success-ink); }
.yj-tag.ji, .yj-label.ji { color: var(--color-danger-ink); }
.yj-words {
  flex: 0 1 auto; min-width: 0; white-space: nowrap;
  overflow: hidden; text-overflow: ellipsis;
}
.yj-more { margin-left: 3px; color: var(--color-text-muted); }
.yj-chev {
  flex-shrink: 0; margin-left: auto; color: var(--color-text-muted);
  transition: transform var(--transition-fast);
}
.yj-chev.open { transform: rotate(180deg); }
.yj-empty { font-size: var(--text-caption); color: var(--color-text-caption); }

.db-yiji-detail {
  display: flex; flex-direction: column; gap: var(--space-2);
  max-height: 172px; overflow-y: auto;
  padding: var(--space-3);
  background: var(--color-bg-tertiary);
  border: 1px solid var(--color-border);
  border-radius: var(--radius-sm);
}
.yj-row { display: flex; align-items: baseline; gap: var(--space-3); font-size: var(--text-xs); line-height: 1.7; }
.yj-full { min-width: 0; color: var(--color-text-secondary); }
.yj-facts {
  display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: var(--space-1) var(--space-4);
  padding-top: 5px; border-top: 1px solid var(--color-border);
  font-size: var(--text-caption); line-height: 1.7; color: var(--color-text-caption);
}
.yj-facts > span { min-width: 0; }
.yj-facts b { margin-right: var(--space-2); font-weight: 500; color: var(--color-text-muted); }
.yj-disclaimer { font-size: var(--text-caption); color: var(--color-text-caption); }
.db-pref-hint { font-size: var(--text-caption); line-height: 1.5; color: var(--color-text-caption); }
/* 当前生效的数据源：单独一行，不然会和上面的说明挤成一条长句 */
.db-src-now { display: block; margin-top: var(--space-1); color: var(--color-text-secondary); }
/* 需要 key 的源：输入区与上面的下拉拉开一点，否则会被读成同一组控件 */
.db-key-field { margin-top: var(--space-4); }
.db-key-row { display: flex; align-items: center; gap: var(--space-4); margin-top: var(--space-3); }
.db-key-row .btn { flex-shrink: 0; }
.db-key-row .db-pref-hint { margin: 0; }
.db-key-warn { display: block; margin-top: var(--space-1); color: var(--color-warning-ink); }

/* 邮箱配置教程：链接用按钮 + openExternal，不用裸 <a>（WebView 会把应用界面导航走）。 */
.mail-guide { margin-top: var(--space-3); }
.mail-guide-toggle, .mail-guide-link, .mail-guide-inline {
  padding: 0; border: 0; background: none; cursor: pointer;
  color: var(--color-accent-ink); font-family: inherit; font-size: var(--text-xs);
}
.mail-guide-toggle { display: flex; align-items: center; gap: var(--space-2); }
.mail-guide-toggle svg { transition: transform 120ms ease; }
.mail-guide-toggle svg.collapsed { transform: rotate(-90deg); }
.mail-guide-body { display: flex; flex-direction: column; gap: var(--space-3); margin-top: var(--space-3); }
.mail-guide-body p { margin: 0; }
.mail-guide-link, .mail-guide-inline { text-decoration: underline; align-self: flex-start; }
.mail-guide-inline { margin-left: var(--space-3); }

.db-weather {
  display: flex; align-items: center; gap: var(--space-4); min-width: 0;
  margin-left: auto; padding-left: var(--space-6);
  border-left: 1px solid var(--color-border);
}
.db-w-ic { color: var(--color-accent-ink); flex-shrink: 0; }
.db-w-main { display: flex; flex-direction: column; gap: var(--space-1); min-width: 0; }
.db-w-line { display: flex; align-items: baseline; gap: var(--space-3); }
.db-w-temp {
  font-family: var(--font-mono); font-variant-numeric: tabular-nums;
  /* 20px 归到 18：这颗读数和 12px 的天气描述挤在同一条横栏里，
     用 24px 数据档会把整条撑高。24 只给独立的大数字卡。 */
  font-size: var(--text-xl); font-weight: 600; line-height: 1.2; color: var(--color-text-primary);
}
.db-w-kind { font-size: var(--text-sm); color: var(--color-text-secondary); white-space: nowrap; }
.db-w-city {
  font-size: var(--text-caption); color: var(--color-text-caption); white-space: nowrap;
  overflow: hidden; text-overflow: ellipsis;
}
.db-w-meta {
  display: flex; flex-wrap: wrap; gap: var(--space-3);
  font-size: var(--text-caption); color: var(--color-text-caption); white-space: nowrap;
}
/* 更新时间只是详情行的最后一项，比其余读数更淡，用中点跟前面三个读数分开，
   不再单独挂成一列歪在刷新按钮下面 */
.db-w-time { color: var(--color-text-muted); }
.db-w-time::before { content: '· '; }
.db-weather-off { font-size: var(--text-sm); color: var(--color-text-muted); }

/* 操作按钮默认不画框：两个 1px 硬边框小方块压在文字流上太像表单控件，
   而且刷新按钮 hover / focus 后那圈亮蓝边框会常驻。改为幽灵图标按钮，
   hover 才给柔和底色，键盘 focus 用 outline（不占尺寸、不常驻）。 */
.db-actions { display: flex; align-items: center; gap: var(--space-1); flex-shrink: 0; margin-left: auto; }
/* 尺寸与全局 .qd-icon-btn 对齐（26px），只保留本页特有的 accent hover 语气 */
.db-icon-btn {
  display: grid; place-items: center; flex-shrink: 0;
  width: 26px; height: 26px; padding: 0;
  background: transparent; border: 0; border-radius: var(--radius-sm);
  color: var(--color-text-muted);
  cursor: pointer;
  transition: color var(--transition-fast), background var(--transition-fast);
}
.db-icon-btn:hover:not(:disabled) { background: var(--color-bg-hover); color: var(--color-accent-ink); }
.db-icon-btn:focus-visible { outline: 1px solid var(--color-accent-border-strong); outline-offset: 2px; }
.db-icon-btn:disabled { cursor: default; color: var(--color-text-disabled); }
.db-text-btn {
  background: none; border: 0; padding: 0; cursor: pointer;
  font: inherit; font-size: var(--text-xs); color: var(--color-accent-ink);
  transition: color var(--transition-fast);
}
.db-text-btn:hover { color: var(--color-accent-hover); }
/* 带箭头的文字按钮：箭头跟文字同一行居中，点击区仍是整块（含箭头）。 */
.db-text-btn-arrow { display: inline-flex; align-items: center; gap: 2px; }

/* 设置浮层：Teleport 到 body 后 fixed 锚定齿轮，不占文档流，也不被 .qd-page-body
   的滚动盒裁掉；maxHeight 由 placeDaySettings 按剩余视口高度算，超高时面板自己滚。
   表单复用 styles/settings.css 公共类；层级用 --z-settings，位于 --z-dropdown 之上。 */
.db-settings {
  position: fixed; z-index: var(--z-settings);
  display: flex; flex-direction: column; gap: var(--space-3);
  width: 340px; padding: var(--space-5);
  overflow-y: auto;
  background: var(--color-popover-bg);
  border: 1px solid var(--popover-border-color);
  border-radius: var(--radius-md);
  box-shadow: var(--shadow-lg);
}
/* flex 列容器的子项默认 flex-shrink:1：内容超过 maxHeight 时会被一起压缩，
   账号列表能被压成 0 高度、文字只剩半截（就是截图里「添加了却看不到列表」）。
   禁止收缩，超高统一交给容器自己滚动。 */
.db-settings > * { flex-shrink: 0; }
.db-settings-head {
  display: flex; align-items: center; justify-content: space-between;
  font-size: var(--text-md); font-weight: 600; color: var(--color-text-primary);
}
.db-city-row { display: flex; gap: var(--space-3); }
.db-city-row .field-input { flex: 1; min-width: 0; }
.db-city-hits { display: flex; flex-direction: column; gap: var(--space-1); max-height: 168px; overflow-y: auto; }
.db-city-hit {
  display: flex; align-items: center; gap: var(--space-3);
  padding: var(--space-3) var(--space-3); text-align: left;
  background: none; border: 0; border-radius: var(--radius-xs);
  font: inherit; font-size: var(--text-sm); color: var(--color-text-primary); cursor: pointer;
}
.db-city-hit:hover { background: var(--color-bg-hover); }
/* 名字不能被长路径挤掉；路径超宽时省略，完整值在按钮 title 里。 */
.db-city-hit .db-city-hit-name { flex-shrink: 0; }
.db-city-hit small {
  margin-left: auto; max-width: 62%; min-width: 0;
  overflow: hidden; text-overflow: ellipsis; white-space: nowrap;
  font-size: var(--text-caption); color: var(--color-text-caption);
}
.db-settings-foot {
  display: flex; align-items: center; justify-content: space-between; gap: var(--space-3);
  padding-top: var(--space-2); border-top: 1px solid var(--color-border);
}
.db-settings-foot > span { font-size: var(--text-caption); color: var(--color-text-caption); }

/* ---- 本周复盘卡 ---- */
.rv-mini-body { padding: var(--space-1) var(--card-pad) var(--space-4); }
/* 四格数字本身就是「看明细」的入口：卡头的「查看复盘」太靠角落，
   用户第一反应是点数字。整块可点，键盘也能进（Enter / Space）。 */
.rv-open { cursor: pointer; border-radius: var(--radius-sm); }
.rv-open:hover { background: var(--color-bg-tertiary); }
.rv-open:focus-visible { outline: 1px solid var(--color-accent-ink); outline-offset: -1px; }
.rv-mini { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: var(--space-4) var(--space-5); }
.rv-mini-cell { display: flex; flex-direction: column; gap: 1px; }
.rv-mini-k { font-size: var(--text-caption); color: var(--color-text-caption); }
.rv-mini-v { font-size: var(--text-lg); font-weight: 600; line-height: 1.2; color: var(--color-text-primary); }
.rv-mini-v em { margin-left: 2px; font-size: var(--text-caption); font-weight: 400; font-style: normal; color: var(--color-text-caption); }
.rv-mini-foot { margin-top: var(--space-4); font-family: monospace; font-size: var(--text-caption); color: var(--color-text-caption); }

@media (max-width: 1080px) {
  .db-body { flex-wrap: wrap; gap: var(--space-4); }
  .db-note { display: none; } /* 头部变窄，先让位给问候和右侧两枚按钮 */
  .db-lunar { border-left: 0; padding-left: 0; flex-basis: 100%; order: 2; }
  .db-weather { order: 3; width: 100%; margin-left: 0; padding-left: 0; border-left: 0; }
  .yj-facts { grid-template-columns: minmax(0, 1fr); } /* 窄屏详情改单列，别把词条挤断 */
  .db-settings { width: min(340px, calc(100vw - 24px)); }
}
</style>
