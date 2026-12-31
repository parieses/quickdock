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
import { defineAsyncComponent, ref, reactive, computed, onMounted, onUnmounted, onActivated, onDeactivated, nextTick, watch, type Component } from 'vue'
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
import { navigate, navigateTo, pendingTarget, pendingOpenTodoId, pendingCreateTodo, pendingCreateNote, pendingNewAiTask, pendingCreateScript, pendingOpenScriptId, pendingOpenNoteId } from '../composables/bridge'
import { dashPrefs, loadDashCards, DASH_CARD_TITLE_KEYS, widgetSizeOptions, SHORTCUT_PREFIX, SCENE_TEMPLATES, type DashCardId, type ShortcutConfig } from '../composables/useDashPrefs'
import { widgetMeta, type WidgetMeta, type WidgetSize } from '../pages/dashboard/widgetMeta'
import { useDashWidgets, cdView, CD_SKINS, CD_SKIN_KEYS, HOT_SOURCES, type CountdownState } from '../composables/useDashWidgets'
import { LP_GROUPS, LP_ITEMS, CONV_CATS } from '../pages/dashboard/demoData'
import { RecentNotes, CreateNoteDoc } from '../../bindings/quickdock/services/note/noteservice'
import { ListBookmarks } from '../../bindings/quickdock/services/bookmark/bookmarkservice'
import QdModal from './QdModal.vue'
import cdCatImg from '../assets/cd-cat.png'
import cdBirdImg from '../assets/cd-bird.png'
import MuyuArt from './dashboard/MuyuArt.vue'
const DashboardWidgetCenter = defineAsyncComponent(() => import('./dashboard/DashboardWidgetCenter.vue'))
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
import { GetValue, SetValue, ListScheduledTasks, LaunchInstalledApp, ScanInstalledApps, GetFileIcon } from '../../bindings/quickdock/services/appservice'
import { Snapshot as NetActivitySnapshot } from '../../bindings/quickdock/services/netactivity/netactivityservice'
import { GetResourceStats, FetchSiteFavicons } from '../../bindings/quickdock/services/system/systemservice'
import { formatBytes } from '../utils/bytes'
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
  Mail, Layers, Copy, Trash2, Plus, File, Folder, ShieldAlert,
  ExternalLink, Link,
  NotebookPen, Sparkles, FileCode2, Pencil, TrendingUp, Bookmark, Blocks,
  Clock, Globe, History, SquareCheckBig, Terminal, Flag, Utensils, Calculator, Heart,
  Target, CircleDot, Quote, Feather, Flame, Palette, Gauge, AlarmClock, Network, Cpu, AppWindow, Wallet,
  LayoutTemplate, Timer, Languages, Pause, Play, RotateCcw,
} from '@lucide/vue'
import TypeIcon from './TypeIcon.vue'
import MailDetailDialog from './MailDetailDialog.vue'
import WeeklyReviewDialog from './WeeklyReviewDialog.vue'
import TodayDialog from './TodayDialog.vue'
import type { WeeklyReview } from '../types/review'
import QdBarChart from './charts/QdBarChart.vue'
import QdSwitch from './QdSwitch.vue'
import QdMoreMenu from './QdMoreMenu.vue'
import QdDateTimePicker from './QdDateTimePicker.vue'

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
interface DashPart { data: unknown; error?: string }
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

function placeDaySettings() {
  // 锚点取今日卡头部右侧（原来的齿轮位置）；今日卡被隐藏时退到天气卡头部
  const anchor = document.querySelector<HTMLElement>('.w.daybar .db-actions')
    ?? document.querySelector<HTMLElement>('.w.is-wx .wx-acts')
  placeFloating(anchor, daySettingsPos, DAY_PANEL_W)
}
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

function placeAllFloating() { placeDaySettings(); placeMailSettings(); placeShelfMenu(); placeCardSettings(); placeScenePop() }

function closeDaySettings() { showDaySettings.value = false }
function closeMailSettings() { showMailSettings.value = false }

// 点击外部关闭：用 mousedown 而不是 click，否则面板里的按钮会在同一次事件里
// 随 DOM 一起消失、click 永远收不到（同 NotificationCenter）。
function onDayDocDown(e: MouseEvent) {
  const node = (e.target as Node | null) || document.body
  if (cardSettingsId.value) {
    if (cardSettingsEl.value?.contains(node)) return
    // 卡片右上角的设置按钮（以及天气 / 概览 / 今日卡的同功能按钮）不在这里关：
    // 由按钮的 click 自己切换开合，否则 mousedown 先关掉、click 又打开一次。
    if ((node as HTMLElement).closest?.('.gear, .wx-btn, .db-icon-btn, .qc-link')) return
    closeCardSettings()
  }
  if (showDaySettings.value) {
    if (daySettingsEl.value?.contains(node)) return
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
  if (showScenePop.value) {
    if (scenePopEl.value?.contains(node)) return
    if ((node as HTMLElement).closest?.('.scene-trigger')) return
    closeScenePop()
  }
}

// 输入法组词时的 Esc 是「取消候选」，不能拿来收起内容。
// 收起顺序固定「先弹层、后任务」：设置浮层优先，其次才是宜忌全量弹窗；
// 同一次 Esc 只做一件事，拦住冒泡，别顺手触发全局「收起任务」的快捷键。
function onDayKeydown(e: KeyboardEvent) {
  if (e.key !== 'Escape') return
  if (e.isComposing || e.keyCode === 229) return
  if (cardSettingsId.value) closeCardSettings()
  else if (showScenePop.value) closeScenePop()
  else if (showMailSettings.value) closeMailSettings()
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
  if (cardSettingsId.value) {
    if (target && cardSettingsEl.value?.contains(target)) return
    closeCardSettings()
  }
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
  if (showScenePop.value) {
    if (target && scenePopEl.value?.contains(target)) return
    closeScenePop()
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
let offItemIcon: (() => void) | null = null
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
// 卡片偏好（顺序/显隐/尺寸）读回来之前不渲染网格，否则先闪一遍全套 28 张卡
const dashLoaded = ref(false)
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
    }))

/** 服务健康：红的在最前，其次是「还没检测过」，最后才是正常的。 */
const monitorList = computed(() => {
  const rank = (m: Monitor) => (m.lastStatus === 'down' ? 0 : m.lastStatus ? 2 : 1)
  return [...monitors.value].sort((a, b) => rank(a) - rank(b))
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
  }))

/** 需要关注的仓库：有改动 / 领先落后 / 出错的排前面，干净的沉底。 */
const gitList = computed(() =>
  [...gitRepos.value]
    .sort((a, b) => {
      const wa = (a.error ? 4 : 0) + (a.changes ? 2 : 0) + (a.ahead + a.behind ? 1 : 0)
      const wb = (b.error ? 4 : 0) + (b.changes ? 2 : 0) + (b.ahead + b.behind ? 1 : 0)
      return wb - wa
    }))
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

  const part = (p: DashPart | undefined, key: string): unknown => {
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

  const todoData = part(snap.todos, 'todo') as unknown as Todo[] | null
  if (todoData) todos.value = todoData
  const scriptData = part(snap.scripts, 'scripts') as unknown as DashScript[] | null
  if (scriptData) scripts.value = scriptData

  const mon = part(snap.monitors, 'monitor') as unknown as {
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

  const env = part(snap.env, 'env') as unknown as {
    runtimes?: RuntimeInfo[]; everything?: ResidentStatus | null; dsh?: ResidentStatus | null
  } | null
  if (env) {
    runtimes.value = env.runtimes || []
    fileSearch.value = env.everything
      ? { running: !!env.everything.running, enabled: !!env.everything.enabled } : null
    dsh.value = env.dsh ? { running: !!env.dsh.running, port: env.dsh.port || 0 } : null
  }

  const portData = part(snap.ports, 'port') as unknown as PortInfo[] | null
  if (portData) ports.value = portData
  const itemData = part(snap.items, 'item') as unknown as CollectionItem[] | null
  if (itemData) items.value = itemData

  const git = part(snap.git, 'git') as unknown as {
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

  const ai = part(snap.ai, 'ai') as unknown as { configured?: boolean; usage?: AIUsageStatsResult } | null
  if (ai) {
    aiConfigured.value = !!ai.configured
    aiUsage.value = ai.usage ?? null
    aiUsageFailed.value = false
  } else {
    aiConfigured.value = false
    aiUsageFailed.value = true
  }

  const activity = part(snap.activity, 'activity') as unknown as {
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

// ---- 定时任务卡 ----
function schedTs(s: string): number {
  const ts = new Date((s || '').replace(' ', 'T')).getTime()
  return Number.isFinite(ts) ? ts : Number.MAX_SAFE_INTEGER
}
/** 非待办重复任务：启用优先、上次失败置顶，同类按下次触发时间升序。 */
const scheduleTasks = computed<ScheduledTask[]>(() => {
  const rank = (s: ScheduledTask) => (s.enabled ? 0 : 2) + (s.lastStatus === 'fail' ? 0 : 1)
  return schedules.value
    .filter(s => s.action !== 'todo')
    .sort((a, b) => rank(a) - rank(b) || schedTs(a.nextRun) - schedTs(b.nextRun))
})
const schedEnabledCount = computed(() => scheduleTasks.value.filter(s => s.enabled).length)
function schedDot(s: ScheduledTask): string {
  if (!s.enabled) return 'never'
  return s.lastStatus === 'fail' ? 'fail' : s.lastStatus === 'ok' ? 'ok' : 'never'
}
function schedRightText(s: ScheduledTask): string {
  if (!s.enabled) return t('dashScheduleOff')
  const ts = schedTs(s.nextRun)
  return ts === Number.MAX_SAFE_INTEGER ? '—' : nextTimeText(ts)
}
function openScheduleCard(s: ScheduledTask) { navigateTo('schedule', s.id) }
let schedSeq = 0
const schedFailed = ref(false)
/** 60 秒轮询只重拉任务清单，不走九路快照（不必为一张卡扫端口与 Git）。 */
async function loadSchedules() {
  const seq = ++schedSeq
  try {
    const list = (unwrap<ScheduledTask[]>(await ListScheduledTasks()) as ScheduledTask[] | null) ?? []
    if (seq !== schedSeq || disposed) return
    schedules.value = list
    schedFailed.value = false
  } catch (e) {
    if (seq !== schedSeq || disposed) return
    schedFailed.value = true
    logErr('dashboard.schedules', e)
  }
}

// ---- 网络活动卡（QuickDock 后台模块外发记录，内存快照） ----
interface NetActEntry {
  domain: string
  host: string
  count: number
  lastAt: string
  lastStatus: number
  lastError: string
  bytes: number
}
const netActs = ref<NetActEntry[]>([])
const netActFailed = ref(false)
const netActLoading = ref(false)
let netActSeq = 0
const netActList = computed(() =>
  [...netActs.value].sort((a, b) => b.count - a.count || b.bytes - a.bytes))
const NET_DOMAIN_KEYS: Record<string, string> = {
  feed: 'mod_feed', bookmarkHealth: 'mod_bookmarkHealth', monitor: 'mod_monitor', update: 'mod_update',
}
function netDomainText(d: string): string {
  const k = NET_DOMAIN_KEYS[d]
  return k ? t(k) : d
}
function netTimeText(s: string): string { return (s || '').slice(5, 16) }
async function loadNetAct() {
  if (PREVIEW) return
  const seq = ++netActSeq
  if (!netActs.value.length) netActLoading.value = true
  try {
    const res = unwrap<{ entries?: NetActEntry[] }>(await NetActivitySnapshot())
    if (seq !== netActSeq || disposed) return
    netActs.value = res?.entries ?? []
    netActFailed.value = false
  } catch (e) {
    if (seq !== netActSeq || disposed) return
    netActFailed.value = true
    logErr('dashboard.netact', e)
  } finally {
    if (seq === netActSeq) netActLoading.value = false
  }
}

// ---- 系统资源卡（宿主 CPU / 内存 / 本地磁盘，5 秒轮询） ----
interface SysResDisk {
  mount: string
  used: number
  total: number
}
interface SysResData {
  supported: boolean
  cpuPercent: number
  cpuCores: number
  memUsed: number
  memTotal: number
  disks: SysResDisk[]
  uptimeSec: number
  updatedAt: string
}
const sysres = ref<SysResData | null>(null)
const sysresFailed = ref(false)
const sysresLoading = ref(false)
let sysresSeq = 0
function pctOf(used: number, total: number): number {
  if (!(total > 0)) return 0
  return Math.max(0, Math.min(100, (used / total) * 100))
}
const sysresCpuPct = computed(() => Math.max(0, Math.min(100, sysres.value?.cpuPercent ?? 0)))
const sysresMemPct = computed(() => pctOf(sysres.value?.memUsed ?? 0, sysres.value?.memTotal ?? 0))
const sysresDisks = computed(() => (sysres.value?.disks ?? []).map(d => ({ ...d, pct: pctOf(d.used, d.total) })))
function resLevel(p: number): string { return p >= 90 ? 'hot' : p >= 70 ? 'warn' : '' }
async function loadSysRes() {
  if (PREVIEW) return
  const seq = ++sysresSeq
  if (!sysres.value) sysresLoading.value = true
  try {
    const res = unwrap<SysResData>(await GetResourceStats())
    if (seq !== sysresSeq || disposed) return
    sysres.value = res || null
    sysresFailed.value = false
  } catch (e) {
    if (seq !== sysresSeq || disposed) return
    sysresFailed.value = true
    logErr('dashboard.sysres', e)
  } finally {
    if (seq === sysresSeq) sysresLoading.value = false
  }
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
// 卡片柱高：runtime 计算值，走 inline style（R7 允许的动态数值例外）
function aiBarPct(v: number): string {
  const max = Math.max(...aiChart.value.values, 0.01)
  return `${v > 0 ? Math.max(10, Math.round((v / max) * 100)) : 0}%`
}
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
    showYiJiDetail.value = false // 昨天打开的宜忌弹窗别留在今天
  }
}

async function refreshAll(silent = false) {
  if (!silent) loading.value = true
  try {
    // 一次 IPC 取回九路；单路失败在 loadSnapshot 内就地降级，这里只兜整体异常。
    // 订阅未读 / 复盘与九路并行：它俩各走一条独立查询，串在后面只会让首屏多等一轮。
    await Promise.all([loadSnapshot(), loadDigest()])
    // 偏好未到位时 visibleCards 还是全量，别替隐藏卡白打请求
    if (dashLoaded.value) {
      if (cardVisible('netact')) void loadNetAct()
      if (cardVisible('sysres')) void loadSysRes()
      if (cardVisible('schedule')) void loadSchedules()
    }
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
watch(() => dashPrefs.visibleCards.value.includes('netact'), (on) => {
  if (on && !PREVIEW) void loadNetAct()
})
watch(() => dashPrefs.visibleCards.value.includes('sysres'), (on) => {
  if (on && !PREVIEW) void loadSysRes()
})
watch(() => dashPrefs.visibleCards.value.includes('schedule'), (on) => {
  if (on && !PREVIEW) void loadSchedules()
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

// ---- 卡片显隐 / 排序 / 尺寸 ----
const showWidgetCenter = ref(false)
function openWidgetCenter() { showWidgetCenter.value = true }
function onWidgetAdded(id: string) {
  // 自定义快捷方式常要连着加好几个，组件中心保持打开；其它卡按原习惯关闭并定位到新卡
  if (id.startsWith(SHORTCUT_PREFIX)) return
  if (id === 'launchpad') void loadBookmarkTiles()
  showWidgetCenter.value = false
  void nextTick(() => {
    const el = gridEl.value?.querySelector<HTMLElement>(`[data-id="${id}"]`)
    el?.scrollIntoView({ behavior: 'smooth', block: 'center' })
    flashCards(id, id)
  })
}
function cardVisible(id: string) { return dashPrefs.visibleCards.value.includes(id) }
function cardOrder(id: string): number {
  // 排序走 CSS order（grid item 支持），避免重排 DOM 打断各卡内部状态（展开的菜单等）。
  return dashPrefs.orderedCards.value.indexOf(id)
}
function cardTitle(id: string): string {
  if (id.startsWith(SHORTCUT_PREFIX)) return shortcutDisplay(id).label || t('dashShortcutTitle')
  return t(DASH_CARD_TITLE_KEYS[id])
}

const CARD_COLOR: Record<string, string> = {
  daybar: 'b', overview: 'c',
  weather: 'c', todo: 'b', monitor: 'g', countdown: 'v', launchpad: 'c', recent: 'b',
  next: 'a', shelf: 'c', scripts: 'v', mail: 'a', ports: 'o', resident: 'g', git: 'b',
  ai: 'v', review: 'a', notes: 'a', calendar: 'b', holiday: 'v', eats: 'r', conv: 'b',
  anniv: 'r', habit: 'g', muyu: 'o', quote: 'a', poem: 'c', hot: 'o',
  schedule: 'a', netact: 'v', sysres: 'c',
  pomodoro: 'r', worldclock: 'c', english: 'a',
}
const CARD_ICONS: Record<string, Component> = {
  daybar: Sun, overview: Gauge,
  weather: CloudSun, todo: SquareCheckBig, monitor: Activity, countdown: Clock,
  launchpad: Bookmark, recent: History, next: ListTodo, shelf: Layers, scripts: Terminal,
  mail: Mail, ports: Plug, resident: Server, git: FolderGit2, ai: Sparkles,
  review: TrendingUp, notes: NotebookPen, calendar: CalendarDays, holiday: Flag,
  eats: Utensils, conv: Calculator, anniv: Heart, habit: Target, muyu: CircleDot,
  quote: Quote, poem: Feather, hot: Flame,
  schedule: AlarmClock, netact: Network, sysres: Cpu,
  pomodoro: Timer, worldclock: Globe, english: Languages,
}
function cardColor(id: string): string { return CARD_COLOR[id] || 'b' }
function cardIcon(id: string): Component { return CARD_ICONS[id] || CloudSun }
function cardSizeClass(id: string): string {
  // 尺寸档类：宽度档 is-w{1|3|4|5|6|9} 决定列数与内部重排，高度档 is-h{1..4} 决定露出行数与密度
  const [w, h] = dashPrefs.widgetSize(id)
  return `is-w${w} is-h${h}`
}
// 响应式列数：格宽稳定在 ~80px（80~92px），列数随窗口宽度增减，格子恒为正方形
const GRID_CELL = 80
const GRID_MIN_COLS = 6
const GRID_GAP = 12
const gridCols = ref(12)
const gridCellPx = ref(GRID_CELL)
const gridLayoutStyle = computed(() => ({
  gridTemplateColumns: `repeat(${gridCols.value}, minmax(0, 1fr))`,
  gridAutoRows: `${gridCellPx.value}px`,
}))
const guideStyle = computed(() => ({
  gridTemplateColumns: `repeat(${gridCols.value}, minmax(0, 1fr))`,
  gridAutoRows: `${gridCellPx.value}px`,
}))
const guideRows = ref(0)
function cardStyle(id: string): Record<string, string> {
  const [w, h] = dashPrefs.widgetSize(id)
  return {
    order: String(cardOrder(id)), '--w': String(Math.min(w, gridCols.value)), '--h': String(h),
  }
}
function sizeBadge(id: string): string {
  const [w, h] = dashPrefs.widgetSize(id)
  return t('dashwSizeBadge', { w, h })
}

// ---- 轻量小组件（本地状态与纯前端逻辑） ----
const dw = useDashWidgets()
const {
  state: wState, now: wNow, today: wToday, cd: wCd, holidayInfo: wHoliday, holidayDemo: wHolidayDemo,
  convUnits: wConvUnits,
  convResult: wConvResult, weekDays: wWeekDays, habitDoneToday: wHabitDoneToday,
  quoteItem: wQuote, poemItem: wPoem,
  hotList: wHotList, hotDemo: wHotDemo, hotLoading: wHotLoading, hotRefresh: wHotRefresh,
  calTitle: wCalTitle, calWeekHead: wCalWeekHead, calCells: wCalCells,
  annivInfo, calMove, calToday, setHotSource, toggleHabit,
} = dw

// ---- 内容型小组件：番茄钟 / 世界时钟 / 每日英语（纯本地，无外部接口） ----
type PomoMode = 'focus' | 'short' | 'long'
const POMO_MINS: Record<PomoMode, number> = { focus: 25, short: 5, long: 15 }
const POMO_MODES: readonly PomoMode[] = ['focus', 'short', 'long']
const POMO_MODE_KEYS: Record<PomoMode, string> = {
  focus: 'dashwPomoModeFocus', short: 'dashwPomoModeShort', long: 'dashwPomoModeLong',
}
const POMO_KEY = 'qd_dash_pomodoro_v1'
const pomoMode = ref<PomoMode>('focus')
const pomoLeft = ref(POMO_MINS.focus * 60)
const pomoRunning = ref(false)
const pomoStat = ref<{ date: string; done: number; minutes: number }>({ date: '', done: 0, minutes: 0 })
function loadPomoStat() {
  const today = localISO(new Date())
  try {
    const raw = JSON.parse(localStorage.getItem(POMO_KEY) || '{}')
    pomoStat.value = raw?.date === today && typeof raw.done === 'number' && typeof raw.minutes === 'number'
      ? { date: today, done: raw.done, minutes: raw.minutes }
      : { date: today, done: 0, minutes: 0 }
  } catch {
    pomoStat.value = { date: today, done: 0, minutes: 0 }
  }
}
function savePomoStat() {
  try { localStorage.setItem(POMO_KEY, JSON.stringify(pomoStat.value)) } catch { /* 本地存储不可用时仅保留内存 */ }
}
let pomoTimer: number | null = null
function pomoTick() {
  if (!pomoRunning.value) return
  if (pomoLeft.value > 0) { pomoLeft.value--; return }
  pomoRunning.value = false
  if (pomoMode.value === 'focus') {
    const today = localISO(new Date())
    const cur = pomoStat.value.date === today ? pomoStat.value : { date: today, done: 0, minutes: 0 }
    pomoStat.value = { ...cur, done: cur.done + 1, minutes: cur.minutes + POMO_MINS.focus }
    savePomoStat()
    toast.success(t('dashwPomoDone'))
  }
  const next: PomoMode = pomoMode.value === 'focus'
    ? (pomoStat.value.done % 4 === 0 ? 'long' : 'short')
    : 'focus'
  pomoMode.value = next
  pomoLeft.value = POMO_MINS[next] * 60
}
function togglePomo() {
  pomoRunning.value = !pomoRunning.value
  if (pomoRunning.value && pomoTimer === null) pomoTimer = window.setInterval(pomoTick, 1000)
}
function resetPomo() { pomoRunning.value = false; pomoLeft.value = POMO_MINS[pomoMode.value] * 60 }
function setPomoMode(m: PomoMode) { pomoMode.value = m; pomoRunning.value = false; pomoLeft.value = POMO_MINS[m] * 60 }
const pomoClock = computed(() =>
  `${String(Math.floor(pomoLeft.value / 60)).padStart(2, '0')}:${String(pomoLeft.value % 60).padStart(2, '0')}`)
const pomoPercent = computed(() =>
  Math.round((1 - pomoLeft.value / (POMO_MINS[pomoMode.value] * 60)) * 100))
loadPomoStat()

const WORLD_ZONES = [
  { label: 'dashwZoneLocal', tz: '' },
  { label: 'dashwZoneTokyo', tz: 'Asia/Tokyo' },
  { label: 'dashwZoneLondon', tz: 'Europe/London' },
  { label: 'dashwZoneNewYork', tz: 'America/New_York' },
]
function zoneClock(tz: string, d: Date): { text: string; day: boolean } {
  try {
    const s = new Intl.DateTimeFormat('en-GB', {
      timeZone: tz || undefined, hour: '2-digit', minute: '2-digit', hour12: false,
    }).format(d)
    const h = Number(s.slice(0, 2))
    return { text: s, day: h >= 6 && h < 18 }
  } catch {
    return { text: '--:--', day: false }
  }
}
const worldRows = computed(() => WORLD_ZONES.map((z) => ({
  label: t(z.label), ...zoneClock(z.tz, wNow.value),
})))

const DAILY_ENGLISH: readonly { en: string; zh: string }[] = [
  { en: 'Small steps every day beat big plans that never start.', zh: '每天迈一小步，胜过从未开始的宏大计划。' },
  { en: 'Focus on what you can control, and let the rest settle.', zh: '专注你能掌控的事，其余的交给时间。' },
  { en: 'A clear mind is a productive mind.', zh: '头脑清爽，效率才高。' },
  { en: 'Done is better than perfect.', zh: '完成比完美更重要。' },
  { en: 'Take a breath before you reply.', zh: '回复之前，先深呼吸一次。' },
  { en: 'Good tools disappear into the work.', zh: '好工具会隐入工作本身，不抢戏。' },
  { en: 'Protect your attention like your calendar.', zh: '像守护日程一样守护注意力。' },
  { en: 'One task at a time, one step at a time.', zh: '一次只做一件事，一次只走一步。' },
  { en: 'Rest is part of the work, not a reward for it.', zh: '休息是工作的一部分，不是它的奖赏。' },
  { en: 'Measure progress, not just activity.', zh: '衡量进展，而不只是忙碌。' },
  { en: 'Write it down so your mind can let it go.', zh: '写下来，脑子才能真正放下它。' },
  { en: 'Curiosity opens doors that discipline walks through.', zh: '好奇心打开门，自律走出门。' },
  { en: 'Keep the simple things simple.', zh: '把简单的事继续保持简单。' },
  { en: 'Finish the day knowing what matters next.', zh: '收工时清楚明天最先做什么。' },
  { en: 'The best time to tidy up is before it piles up.', zh: '整理的最佳时机，是在堆积之前。' },
  { en: 'Make room for the work that actually matters.', zh: '为真正重要的事腾出位置。' },
]
const engIdx = ref(0)
const engKey = ref(0)
function pickDailyEnglish() {
  const day = Math.floor(Date.now() / 86400000)
  engIdx.value = ((day % DAILY_ENGLISH.length) + DAILY_ENGLISH.length) % DAILY_ENGLISH.length
}
function onEnglishNext() { engIdx.value = (engIdx.value + 1) % DAILY_ENGLISH.length; engKey.value++ }
const engCur = computed(() => DAILY_ENGLISH[engIdx.value])
pickDailyEnglish()

// 外部数据卡首显才请求：隐藏卡不白打外网，每张卡只拉一轮，
// 失败走内置演示表 + 角标，用户可点卡片上的刷新按钮 force 重拉。
const feedsLoaded = { holiday: false, quote: false, poem: false, hot: false }
function loadWidgetFeeds() {
  if (PREVIEW) return
  if (cardVisible('holiday') && !feedsLoaded.holiday) { feedsLoaded.holiday = true; void dw.loadHoliday() }
  if (cardVisible('quote') && !feedsLoaded.quote) { feedsLoaded.quote = true; void dw.fetchQuote(true) }
  if (cardVisible('poem') && !feedsLoaded.poem) { feedsLoaded.poem = true; void dw.fetchPoem(true) }
  if (cardVisible('hot') && !feedsLoaded.hot) { feedsLoaded.hot = true; void dw.loadHot({ silent: true }) }
}
watch(() => dashPrefs.visibleCards.value.join(','), loadWidgetFeeds)

// ---- 编辑布局：拖拽 / 点选交换 ----
const editing = ref(false)
const picked = ref<DashCardId | null>(null)
const pickedTitle = computed(() => (picked.value ? cardTitle(picked.value) : ''))
const flashIds = ref<string[]>([])
const gridEl = ref<HTMLElement | null>(null)
let flashTimer: number | null = null

function flashCards(a: string, b: string) {
  flashIds.value = [a, b]
  if (flashTimer !== null) clearTimeout(flashTimer)
  flashTimer = window.setTimeout(() => { flashIds.value = []; flashTimer = null }, 600)
}

function swapCards(a: DashCardId, b: DashCardId) {
  if (a === b) return
  if (!dashPrefs.swapCards(a, b)) return
  picked.value = null
  flashCards(a, b)
  toast.success(t('dashwSwapped', { a: cardTitle(a), b: cardTitle(b) }))
}

function handleTap(id: DashCardId) {
  if (!picked.value) {
    picked.value = id
    return
  }
  if (picked.value === id) {
    picked.value = null
    return
  }
  swapCards(picked.value, id)
}

// 响应式列数正方形格：格宽稳定 ~80px，列数随窗口宽度增减，行高 = 格宽，
// 卡片按 w/h 档跨列跨行，grid-auto-flow: dense 回填行尾空位（iTab 式布局）。
// 仅编辑态需要观察网格宽度以重算红 × 浮层位置。
function applyGridLayout() {
  const el = gridEl.value
  if (!el || !el.clientWidth) return
  const gap = parseFloat(getComputedStyle(el).columnGap) || 12
  const cols = Math.max(GRID_MIN_COLS, Math.floor((el.clientWidth + gap) / (GRID_CELL + gap)))
  const cell = (el.clientWidth - (cols - 1) * gap) / cols
  const nextCols = cols
  const nextCell = Math.round(cell * 10) / 10
  if (gridCols.value === nextCols && gridCellPx.value === nextCell) return
  gridCols.value = nextCols
  gridCellPx.value = nextCell
}
function buildGuide() {
  const el = gridEl.value
  if (!el) return
  const gap = parseFloat(getComputedStyle(el).rowGap) || 12
  guideRows.value = Math.max(1, Math.ceil((el.offsetHeight + gap) / (gridCellPx.value + gap)))
}
let gridRO: ResizeObserver | null = null
let gridResizeRaf: number | null = null
function observeGrid() {
  applyGridLayout()
  if (gridRO || typeof ResizeObserver === 'undefined') return
  const el = gridEl.value
  if (!el) return
  gridRO = new ResizeObserver(onGridResize)
  gridRO.observe(el)
}
function unobserveGrid() {
  gridRO?.disconnect()
  gridRO = null
  if (gridResizeRaf !== null) { cancelAnimationFrame(gridResizeRaf); gridResizeRaf = null }
}

// 编辑态红 X：每张卡右上角浮一个移除按钮。按钮挂在 .grid-wrap 的浮层里（不塞进 .grid，
// 否则会打断 `.grid.editing + .guide` 的相邻选择器），位置按卡片实际 rect 计算，
// 卡片重排 / 尺寸变化 / 窗口缩放后重算。
const editDelBtns = ref<{ id: DashCardId; style: Record<string, string> }[]>([])
function refreshEditDelBtns() {
  if (!editing.value || !gridEl.value) { editDelBtns.value = []; return }
  const wrap = gridEl.value.parentElement
  if (!wrap) return
  const wr = wrap.getBoundingClientRect()
  const out: { id: DashCardId; style: Record<string, string> }[] = []
  gridEl.value.querySelectorAll<HTMLElement>('.w[data-id]').forEach((el) => {
    const r = el.getBoundingClientRect()
    out.push({
      id: el.dataset.id as DashCardId,
      style: { '--dx': `${r.right - wr.left}px`, '--dy': `${r.top - wr.top}px` },
    })
  })
  editDelBtns.value = out
}
watch(editing, (on) => {
  if (on) void nextTick(() => { buildGuide(); refreshEditDelBtns() })
  else editDelBtns.value = []
}, { flush: 'post' })
watch(
  () => `${dashPrefs.visibleCards.value.join('|')}#${dashPrefs.orderedCards.value.join('|')}`,
  () => { if (editing.value) void nextTick(() => { buildGuide(); refreshEditDelBtns() }) },
)

const resetArm = ref(false)
let resetTimer: number | null = null
const clearArm = ref(false)
let clearTimer: number | null = null

function setEditing(on: boolean) {
  if (editing.value === on) return
  editing.value = on
  picked.value = null
  if (on) {
    toast.success(t('dashwEditEntered'))
  } else {
    closeScenePop()
    resetArm.value = false
    clearArm.value = false
    if (resetTimer !== null) { clearTimeout(resetTimer); resetTimer = null }
    if (clearTimer !== null) { clearTimeout(clearTimer); clearTimer = null }
  }
}
// 重置 / 清空都会改动全部卡片，不可撤销：点一次变红，4 秒内再点一次才真正执行
function armReset() {
  resetArm.value = true
  if (resetTimer !== null) clearTimeout(resetTimer)
  resetTimer = window.setTimeout(() => { resetArm.value = false; resetTimer = null }, 4000)
}
function confirmReset() {
  if (resetTimer !== null) { clearTimeout(resetTimer); resetTimer = null }
  resetArm.value = false
  if (dashPrefs.resetCards()) toast.success(t('dashCardResetDone'))
}
function armClear() {
  clearArm.value = true
  if (clearTimer !== null) clearTimeout(clearTimer)
  clearTimer = window.setTimeout(() => { clearArm.value = false; clearTimer = null }, 4000)
}
function confirmClear() {
  if (clearTimer !== null) { clearTimeout(clearTimer); clearTimer = null }
  clearArm.value = false
  if (dashPrefs.clearCards()) toast.success(t('dashCardClearDone'))
}
function onGridResize() {
  // RO 回调里同步改写 gridCols / gridCellPx 会改变 .grid 自身高度，
  // 同一帧内再次触发 RO 就可能被浏览器报 "ResizeObserver loop completed with
  // undelivered notifications"。推到下一帧并去重，切断同帧反馈。
  if (gridResizeRaf !== null) return
  gridResizeRaf = requestAnimationFrame(() => {
    gridResizeRaf = null
    if (!gridRO) return
    applyGridLayout()
    if (editing.value) void nextTick(() => { buildGuide(); refreshEditDelBtns() })
  })
}
function onEditKeydown(e: KeyboardEvent) {
  if (e.key !== 'Escape' || e.isComposing || e.keyCode === 229) return
  if (e.defaultPrevented) return  // Esc 已被上层浮层（设置面板 / 卡片浮层）消费
  if (!editing.value || anyModalOpen.value) return
  setEditing(false)
  e.preventDefault()
  e.stopPropagation()
}

interface DragState {
  id: string
  el: HTMLElement
  startX: number
  startY: number
  active: boolean
  ghost: HTMLElement | null
  target: HTMLElement | null
  /** 落点在空白网格上时的插入位置（before=null 表示插到最后）；压到卡片上时为 null */
  empty: { before: string | null } | null
  offX: number
  offY: number
  /** 拖拽期间缓存的网格与各卡几何，避免每帧 getBoundingClientRect 触发同步重排 */
  rects: Map<string, DOMRect>
  raf: number | null
  moveX: number
  moveY: number
}
let dragState: DragState | null = null
const dropEmpty = ref(false)

// 长按进入编辑态：按下 500ms 不动进编辑并接着拖；位移超 8px 或松手取消。
// 卡片里的按钮/链接/输入框不参与长按，否则长按「刷新」这类按钮会误触。
const LONG_PRESS_MS = 500
const IDLE_INTERACTIVE = 'button, a, input, textarea, select, label, [contenteditable], [role="button"]'
let longPressTimer: number | null = null
let idlePress: { card: HTMLElement; x: number; y: number } | null = null

function cancelIdlePress() {
  if (longPressTimer !== null) { clearTimeout(longPressTimer); longPressTimer = null }
  idlePress = null
  window.removeEventListener('pointermove', onIdleMove)
  window.removeEventListener('pointerup', cancelIdlePress)
  window.removeEventListener('pointercancel', cancelIdlePress)
}
function onIdleMove(e: PointerEvent) {
  if (idlePress && Math.hypot(e.clientX - idlePress.x, e.clientY - idlePress.y) > 8) cancelIdlePress()
}

function onGridPointerDown(e: PointerEvent) {
  if (e.button !== 0) return
  const grid = gridEl.value
  if (!grid) return
  const target = e.target as HTMLElement | null
  const card = target?.closest?.('.w') as HTMLElement | null
  if (!card || !grid.contains(card)) return
  if (editing.value) {
    // 编辑态里齿轮 / 卡片内操作按钮照常可点（改尺寸、隐藏、刷新），不参与拖拽
    if (target?.closest?.('.gear, .wx-btn, .db-icon-btn, .qc-link')) return
    e.preventDefault()
    trackDrag(card, e.clientX, e.clientY, false)
    return
  }
  if (target?.closest?.(IDLE_INTERACTIVE)) return
  cancelIdlePress()
  idlePress = { card, x: e.clientX, y: e.clientY }
  longPressTimer = window.setTimeout(() => {
    const p = idlePress
    cancelIdlePress()
    if (!p) return
    setEditing(true) // 只进入编辑态；按下拖动留给编辑态里的下一次按压，避免长按瞬间手抖就变拖动
  }, LONG_PRESS_MS)
  window.addEventListener('pointermove', onIdleMove)
  window.addEventListener('pointerup', cancelIdlePress)
  window.addEventListener('pointercancel', cancelIdlePress)
}

function trackDrag(card: HTMLElement, x: number, y: number, active: boolean) {
  dragState = {
    id: card.dataset.id || '', el: card, startX: x, startY: y,
    active: false, ghost: null, target: null, empty: null, offX: 0, offY: 0,
    rects: new Map(), raf: null, moveX: x, moveY: y,
  }
  window.addEventListener('pointermove', onDragMove, { passive: false })
  window.addEventListener('pointerup', onDragEnd)
  window.addEventListener('pointercancel', onDragEnd)
  if (active && dragState) activateDrag(dragState)
}

function activateDrag(d: DragState) {
  d.active = true
  const grid = gridEl.value
  if (grid) {
    d.rects.set('__grid', grid.getBoundingClientRect())
    for (const id of dashPrefs.visibleCards.value) {
      const el = grid.querySelector<HTMLElement>(`.w[data-id="${id}"]`)
      if (el) d.rects.set(id, el.getBoundingClientRect())
    }
  }
  const r = d.el.getBoundingClientRect()
  d.offX = d.startX - r.left
  d.offY = d.startY - r.top
  const g = d.el.cloneNode(true) as HTMLElement
  g.classList.add('drag-ghost')
  g.classList.remove('picked', 'drop', 'dragging', 'flash')
  g.style.left = '0'
  g.style.top = '0'
  g.style.width = r.width + 'px'
  g.style.height = r.height + 'px'
  // 起始位置先摆在原位：长按触发的拖拽没有后续 move 事件，不设会闪一下左上角
  g.style.transform = `translate(${r.left}px,${r.top}px)`
  g.style.order = ''
  const srcBodies = d.el.querySelectorAll('.body')
  g.querySelectorAll('.body').forEach((b, i) => {
    const sb = srcBodies[i] as HTMLElement | undefined
    if (sb) (b as HTMLElement).scrollTop = sb.scrollTop
  })
  document.body.appendChild(g)
  d.ghost = g
  d.el.classList.add('dragging')
  picked.value = null
}

// 空白格落点 → 插入位置：网格流式布局按 visibleCards 顺序摆放，找第一张起点落在落点之后
// （更靠下，或同一行的更靠右）的卡，把拖拽卡插到它前面；落点在最末行之下则插到最后。
// 压到空白处但顺序不会有变化时（== 原位置）返回 null，避免显示无效高亮。
function insertBeforeAt(x: number, y: number, dragId: DashCardId,
  rects?: Map<string, DOMRect>): { before: string | null } | null {
  const grid = gridEl.value
  if (!grid) return null
  const gr = rects?.get('__grid') ?? grid.getBoundingClientRect()
  if (x < gr.left || x > gr.right || y < gr.top || y > gr.bottom) return null
  const vis = dashPrefs.visibleCards.value
  let before: string | null = null
  for (const id of vis) {
    if (id === dragId) continue
    const r = rects?.get(id) ?? grid.querySelector<HTMLElement>(`.w[data-id="${id}"]`)?.getBoundingClientRect()
    if (!r) continue
    if (r.top > y || (y >= r.top && y <= r.bottom && r.left > x)) { before = id; break }
  }
  const vi = vis.indexOf(dragId)
  const rest = vis.filter((id) => id !== dragId)
  const at = before ? rest.indexOf(before) : rest.length
  if (at < 0 || at === vi) return null
  return { before }
}

// 把卡片插到 before 之前（before=null 插到最后）：只动完整顺序里的位置，隐藏卡原地不动
function moveCardBefore(id: DashCardId, before: string | null) {
  const vis = dashPrefs.visibleCards.value
  const vi = vis.indexOf(id)
  if (vi < 0) return
  const rest = vis.filter((x) => x !== id)
  const vat = before ? rest.indexOf(before) : rest.length
  if (vat < 0 || vat === vi) return
  const ids = dashPrefs.orderedCards.value.slice()
  ids.splice(ids.indexOf(id), 1)
  const at = before ? ids.indexOf(before) : ids.length
  if (at < 0) return
  ids.splice(at, 0, id)
  if (!dashPrefs.reorderCards(ids)) return
  picked.value = null
  flashCards(id, id)
  toast.success(t('dashwMoved', { name: cardTitle(id) }))
  if (editing.value) void nextTick(refreshEditDelBtns)
}

function onDragMove(e: PointerEvent) {
  const d = dragState
  if (!d) return
  if (!d.active) {
    if (Math.hypot(e.clientX - d.startX, e.clientY - d.startY) < 6) return
    activateDrag(d)
  }
  e.preventDefault()
  d.moveX = e.clientX
  d.moveY = e.clientY
  if (d.raf !== null) return
  d.raf = requestAnimationFrame(() => {
    d.raf = null
    const s = dragState
    if (!s || !s.active) return
    if (s.ghost) s.ghost.style.transform = `translate(${s.moveX - s.offX}px,${s.moveY - s.offY}px)`
    const hit = document.elementFromPoint(s.moveX, s.moveY)
    const over = hit?.closest?.('.w') as HTMLElement | null
    const target = (over && over !== s.el && gridEl.value?.contains(over)) ? over : null
    if (target !== s.target) {
      s.target?.classList.remove('drop')
      s.target = target
      target?.classList.add('drop')
    }
    s.empty = target ? null : insertBeforeAt(s.moveX, s.moveY, s.id as DashCardId, s.rects)
    dropEmpty.value = !!s.empty
  })
}

function onDragEnd() {
  window.removeEventListener('pointermove', onDragMove)
  window.removeEventListener('pointerup', onDragEnd)
  window.removeEventListener('pointercancel', onDragEnd)
  const d = dragState
  dragState = null
  if (d && d.raf !== null) cancelAnimationFrame(d.raf)
  dropEmpty.value = false
  if (!d) return
  if (d.active) {
    d.ghost?.parentNode?.removeChild(d.ghost)
    d.el.classList.remove('dragging')
    d.target?.classList.remove('drop')
    const to = d.target?.dataset.id as DashCardId | undefined
    if (to && to !== d.id) swapCards(d.id as DashCardId, to)
    else if (!d.target && d.empty) moveCardBefore(d.id as DashCardId, d.empty.before)
    return
  }
  handleTap(d.id as DashCardId)
}

// ---- 卡片设置 / 专属设置弹框 ----
const cardSettingsId = ref<string | null>(null)
const cardSettingsOpen = computed<boolean>({
  get: () => !!cardSettingsId.value,
  set: (v) => { if (!v) cardSettingsId.value = null },
})
const cardSettingsMeta = computed(() => {
  if (!cardSettingsId.value) return undefined
  if (isShortcutCard(cardSettingsId.value)) {
    return { id: 'shortcut', titleKey: 'dashShortcutTitle', descKey: 'dashShortcutDesc' } as WidgetMeta
  }
  return widgetMeta(cardSettingsId.value)
})
const cardSettingsSizes = computed<readonly WidgetSize[]>(() =>
  (cardSettingsId.value ? widgetSizeOptions(cardSettingsId.value) : [[5, 3]]))
const cardSettingsCur = computed<WidgetSize>(() =>
  (cardSettingsId.value ? dashPrefs.widgetSize(cardSettingsId.value) : [5, 3]))

// 设置浮层锚到「卡片」而不是齿轮：默认摆在卡片下方（不遮正在改的卡），
// 下方放不下再由 placeFloating 翻到卡片上方；改尺寸后卡片下缘变了要重摆一次。
const CARD_SETTINGS_W = 340
const cardSettingsEl = ref<HTMLElement | null>(null)
const cardSettingsPos = ref<Record<string, string>>({})
let cardSettingsAnchor: HTMLElement | null = null
function placeCardSettings() {
  if (!cardSettingsId.value) return
  const anchor = cardSettingsAnchor
    ?? gridEl.value?.querySelector<HTMLElement>(`.w[data-id="${cardSettingsId.value}"]`)
  if (anchor) placeFloating(anchor, cardSettingsPos, CARD_SETTINGS_W)
}
function closeCardSettings() { cardSettingsId.value = null }
watch(cardSettingsId, (v) => {
  if (!v) return
  placeCardSettings()
  void nextTick(placeCardSettings)
})

function sizeTag(id: string, sz: WidgetSize): string {
  const def = widgetSizeOptions(id)[0] || [5, 3]
  const dw = sz[0] - def[0]
  const dh = sz[1] - def[1]
  if (!dw && !dh) return t('dashwSizeDefault')
  if (dw > 0 && dh > 0) return t('dashwSizeBigger')
  if (dw > 0 && dh === 0) return t('dashwSizeWide')
  if (dw === 0 && dh > 0) return t('dashwSizeTall')
  if (dw > 0 && dh < 0) return t('dashwSizeWideLow')
  if (dw < 0 && dh === 0) return t('dashwSizeCompact')
  if (dw === 0 && dh < 0) return t('dashwSizeShort')
  if (dw < 0 && dh > 0) return t('dashwSizeHalfTall')
  return t('dashwSizeCompact')
}
function openCardSettings(id: string) {
  if (cardSettingsId.value === id) { closeCardSettings(); return }
  cardSettingsAnchor = gridEl.value?.querySelector<HTMLElement>(`.w[data-id="${id}"]`)
    ?? document.querySelector<HTMLElement>(`.w[data-id="${id}"]`)
  cardSettingsId.value = id
  placeCardSettings()
  void nextTick(placeCardSettings)
}
function changeCardSize(w: number, h: number) {
  const id = cardSettingsId.value
  if (!id) return
  if (dashPrefs.setWidgetSize(id, w, h)) {
    toast.success(t('dashwSizeChanged', { name: cardTitle(id), w, h }))
    void nextTick(() => {
      placeCardSettings()
      if (editing.value) { buildGuide(); refreshEditDelBtns() }
    })
  }
}
function hideCardFromSettings() {
  const id = cardSettingsId.value
  if (!id) return
  if (!dashPrefs.hideCard(id)) {
    toast.error(t('dashCardKeepOne'))
    return
  }
  toast.success(t('dashwHiddenToast', { name: cardTitle(id) }))
  cardSettingsId.value = null
  void nextTick(() => { if (editing.value) { buildGuide(); refreshEditDelBtns() } })
}
/** 编辑态点卡片右上角红 X：从总览移除（落进隐藏，可在组件中心重新添加） */
function removeCard(id: string) {
  if (!cardVisible(id)) return
  if (!dashPrefs.hideCard(id)) {
    toast.error(t('dashCardKeepOne'))
    return
  }
  if (cardSettingsId.value === id) closeCardSettings()
  toast.success(t('dashwHiddenToast', { name: cardTitle(id) }))
  void nextTick(() => { if (editing.value) { buildGuide(); refreshEditDelBtns() } })
}

// ---- 场景预设 ----
const showScenePop = ref(false)
const scenePopEl = ref<HTMLElement | null>(null)
const scenePopPos = ref<Record<string, string>>({})
const sceneName = ref('')
const sceneRename = ref<{ id: string; name: string } | null>(null)
const SCENE_POP_W = 316
let sceneAnchor: HTMLElement | null = null

function placeScenePop() {
  if (sceneAnchor) placeFloating(sceneAnchor, scenePopPos, SCENE_POP_W)
}
function toggleScenePop(e?: MouseEvent) {
  showScenePop.value = !showScenePop.value
  if (showScenePop.value) {
    sceneAnchor = (e?.currentTarget as HTMLElement | null) || null
    sceneRename.value = null
    void nextTick(placeScenePop)
  }
}
function closeScenePop() { showScenePop.value = false; sceneRename.value = null }
function saveCurrentScene() {
  const s = dashPrefs.saveScene(sceneName.value)
  if (!s) { toast.error(t('dashwSceneNameEmpty')); return }
  sceneName.value = ''
  toast.success(t('dashwSceneSaved', { name: s.name }))
}
function applySceneById(id: string) {
  if (dashPrefs.applyScene(id)) {
    toast.success(t('dashwSceneApplied'))
    closeScenePop()
    void nextTick(() => { buildGuide(); refreshEditDelBtns() })
  }
}
function overwriteSceneById(id: string) {
  if (dashPrefs.overwriteScene(id)) toast.success(t('dashwSceneSaved', { name: t('dashwSceneCurrent') }))
}
function startSceneRename(id: string, name: string) { sceneRename.value = { id, name } }
function commitSceneRename() {
  const r = sceneRename.value
  if (r && dashPrefs.renameScene(r.id, r.name)) toast.success(t('dashwSceneRenamed'))
  sceneRename.value = null
}
function deleteSceneById(id: string) {
  if (dashPrefs.deleteScene(id)) toast.success(t('dashwSceneDeleted'))
}
function createTemplateScene(key: 'work' | 'leisure') {
  const s = dashPrefs.createTemplateScene(key)
  if (s) {
    toast.success(t('dashwSceneApplied'))
    closeScenePop()
    void nextTick(() => { buildGuide(); refreshEditDelBtns() })
  }
}

const cardSettingsTitle = computed(() => (cardSettingsId.value
  ? t('dashwCardSettingsTitle', { name: cardTitle(cardSettingsId.value) }) : ''))
const cardSettingsDesc = computed(() => (cardSettingsMeta.value ? t(cardSettingsMeta.value.descKey) : ''))
const cardSettingsColor = computed(() => (cardSettingsMeta.value ? cardColor(cardSettingsMeta.value.id) : 'b'))
const cardSettingsIcon = computed<Component | null>(() => (cardSettingsMeta.value
  ? CARD_ICONS[cardSettingsMeta.value.id] ?? null : null))
const cardSettingsResizable = computed(() => cardSettingsSizes.value.length > 1)
function openCardOwnSettings() {
  const id = cardSettingsId.value
  cardSettingsId.value = null
  if (id && isShortcutCard(id)) openShortcutEdit(id)
  else if (id === 'countdown') openCdSettings()
  else if (id === 'launchpad') openLpSettings()
  else if (id === 'weather' || id === 'daybar') showDaySettings.value = true
  else if (id === 'mail') openMailSettings()
}

// ---- 倒计时 ----
const cdShowItems: { k: 'payday' | 'rest' | 'holiday' | 'earned'; key: string }[] = [
  { k: 'payday', key: 'dashwCdPayday' }, { k: 'rest', key: 'dashwCdRest' },
  { k: 'holiday', key: 'dashwCdHoliday' }, { k: 'earned', key: 'dashwCdEarned' },
]
const cdFontColors: { k: CountdownState['fontColor']; key: string }[] = [
  { k: 'auto', key: 'dashwCdFontAuto' }, { k: 'white', key: 'dashwCdFontWhite' },
  { k: 'purple', key: 'dashwCdFontPurple' }, { k: 'blue', key: 'dashwCdFontBlue' },
  { k: 'pink', key: 'dashwCdFontPink' }, { k: 'orange', key: 'dashwCdFontOrange' },
  { k: 'green', key: 'dashwCdFontGreen' },
]
function cloneCd(st: CountdownState): CountdownState {
  return { ...st, items: { ...st.items } }
}
const cdSkin = computed(() => {
  const st = wState.cd
  return st.bg === 'color' ? ((CD_SKINS as readonly string[]).includes(st.preset) ? st.preset : 's1')
    : st.bg === 'photo' ? 'photo' : 'theme'
})
const cdCardClass = computed(() => {
  const st = wState.cd
  const arr = ['is-cd', `skin-${cdSkin.value}`]
  if (st.mascot === 'none') arr.push('no-mascot')
  if (st.fontColor !== 'auto') arr.push(`fcol-${st.fontColor}`)
  return arr
})
const cdStyle = computed(() => ({ '--cd-mask': ((Number(wState.cd.mask) || 0) / 100).toFixed(2) }))
const cdMiniCount = computed(() => cdShowItems.filter((x) => wState.cd.items[x.k]).length)

const cdSettingsOpen = ref(false)
const cdTab = ref<'basic' | 'look'>('basic')
const cdDraft = ref<CountdownState>(cloneCd(wState.cd))
const cdDraftSkin = computed(() => {
  const st = cdDraft.value
  return st.bg === 'color' ? ((CD_SKINS as readonly string[]).includes(st.preset) ? st.preset : 's1')
    : st.bg === 'photo' ? 'photo' : 'theme'
})
const cdDraftView = computed(() => cdView(cdDraft.value, dw.now.value, t, wHoliday.value))
// 卡片与预览弹框共用的小读数列表（只含用户勾选的项）
const CD_MINI_ICONS: Record<string, Component> = {
  payday: Wallet, rest: CalendarDays, holiday: Sparkles, earned: TrendingUp,
}
type CdMiniItem = { k: string; label: string; val: string; sub: string; icon: Component }
const cdDraftMinis = computed<CdMiniItem[]>(() => {
  const v = cdDraftView.value
  const it = cdDraft.value.items
  const out: CdMiniItem[] = []
  if (it.payday) out.push({ k: 'payday', label: t('dashwCdPayday'), val: v.payVal, sub: v.paySub, icon: CD_MINI_ICONS.payday })
  if (it.rest) out.push({ k: 'rest', label: t('dashwCdRest'), val: v.restVal, sub: v.restSub, icon: CD_MINI_ICONS.rest })
  if (it.holiday) out.push({ k: 'holiday', label: t('dashwCdHoliday'), val: v.holName, sub: v.holSub, icon: CD_MINI_ICONS.holiday })
  if (it.earned) out.push({ k: 'earned', label: t('dashwCdEarned'), val: v.earnVal, sub: v.earnSub, icon: CD_MINI_ICONS.earned })
  if (!out.length) out.push({ k: 'offwork', label: t('dashwCdOffWork'), val: v.timeText, sub: '', icon: Clock })
  return out
})
const cdMinis = computed(() => {
  const v = wCd.value
  const it = wState.cd.items
  const out: { k: string; label: string; val: string; sub: string; icon: Component }[] = []
  if (it.payday) out.push({ k: 'payday', label: t('dashwCdPayday'), val: v.payVal, sub: v.paySub, icon: CD_MINI_ICONS.payday })
  if (it.rest) out.push({ k: 'rest', label: t('dashwCdRest'), val: v.restVal, sub: v.restSub, icon: CD_MINI_ICONS.rest })
  if (it.holiday) out.push({ k: 'holiday', label: t('dashwCdHoliday'), val: v.holName, sub: v.holSub, icon: CD_MINI_ICONS.holiday })
  if (it.earned) out.push({ k: 'earned', label: t('dashwCdEarned'), val: v.earnVal, sub: v.earnSub, icon: CD_MINI_ICONS.earned })
  return out
})
const cdDraftStyle = computed(() => ({ '--cd-mask': ((Number(cdDraft.value.mask) || 0) / 100).toFixed(2) }))
function openCdSettings() {
  cdDraft.value = cloneCd(wState.cd)
  cdTab.value = 'basic'
  cdSettingsOpen.value = true
}
function saveCdSettings() {
  const d = cdDraft.value
  if (d.start >= d.end) { toast.error(t('dashwCdTimeInvalid')); return }
  if (d.lunch && d.lunchStart >= d.lunchEnd) { toast.error(t('dashwCdLunchInvalid')); return }
  d.payday = Math.min(31, Math.max(1, parseInt(String(d.payday), 10) || 15))
  d.income = Math.max(0, Number(d.income) || 0)
  d.mask = Math.min(70, Math.max(0, Number(d.mask) || 0))
  wState.cd = cloneCd(d)
  cdSettingsOpen.value = false
  toast.success(t('dashwCdSaved'))
}

// ---- 天气 ----
const WX_TONE_LIST = ['sunny', 'cloudy', 'overcast', 'haze', 'rain', 'snow', 'thunder', 'haze']
const wxTone = computed(() => WX_TONE_LIST[weatherGroup(weather.value?.code ?? -1)] ?? 'haze')
// 未来几天预报：后端只填充 open-meteo / wttr 两个免 key 源；其余源 daily 为空、
// 整行隐藏。6 格卡放 4 天，9 格加宽卡放满 6 天。
const wxDaily = computed(() => {
  const arr = weather.value?.daily
  if (!arr || arr.length < 2) return []
  const wide = dashPrefs.widgetWidth('weather') >= 9
  return arr.slice(1, wide ? 7 : 5).map((d, i) => ({
    date: d.date,
    label: i === 0 ? t('dashwWeatherTomorrow') : new Date(d.date + 'T12:00:00')
      .toLocaleDateString(locale.value === 'en-US' ? 'en-US' : 'zh-CN', { weekday: 'short' }),
    icon: WEATHER_ICONS[weatherGroup(d.code)] ?? CloudOff,
    max: Math.round(d.max),
    min: Math.round(d.min),
  }))
})

// ---- 书签卡（原网址导航：数据源改为书签页同一张 items 表） ----
type BookmarkTile = {
  id: string
  name: string
  url: string
  icon: string
  letter: string
  cls: string
  scene: string
  collection: string
}
const lpSettingsOpen = ref(false)
const lpAllOpen = ref(false)
const lpEditGroup = ref('all')
const bmTiles = ref<BookmarkTile[]>([])
// 导航图标每行个数：卡片最大 5 宽（约 473px），4 列与 .lp-grid 列数一致
const LP_COLS = 4
function bmColor(name: string) {
  let h = 0
  for (let i = 0; i < name.length; i++) h = (h * 31 + name.charCodeAt(i)) >>> 0
  return 'g' + ((h % 8) + 1)
}
interface BookmarkRow {
  id?: string; name?: string; value?: string; icon?: string
  scene_name?: string; collection_name?: string; group_name?: string
}
function toTile(r: BookmarkRow): BookmarkTile {
  const name = String(r?.name || r?.value || '').trim() || '书签'
  return {
    id: String(r?.id || ''),
    name,
    url: String(r?.value || ''),
    icon: typeof r?.icon === 'string' && r.icon.startsWith('data:image/') ? r.icon : '',
    letter: name.charAt(0).toUpperCase(),
    cls: bmColor(name),
    scene: String(r?.scene_name || '默认场景'),
    collection: String(r?.collection_name || r?.group_name || '未分组'),
  }
}
async function loadBookmarkTiles() {
  if (PREVIEW) {
    bmTiles.value = LP_ITEMS.map((x) => ({
      id: x.id, name: x.name, url: x.url, icon: '', letter: x.letter, cls: x.cls,
      scene: t(LP_GROUPS.find((g) => g[0] === x.group)?.[1] || 'dashwLpCommon'),
      collection: x.group || 'common',
    }))
    return
  }
  try {
    const rows = unwrap<BookmarkRow[]>(await ListBookmarks('')) ?? []
    bmTiles.value = rows.filter((x) => x && typeof x.value === 'string' && /^https?:\/\//i.test(x.value))
      .map(toTile).filter((x) => x.url)
  } catch (e) {
    logErr('dashboard.bookmarks.load', e)
  }
}
/** 分组维度：场景 / 集合，可在书签卡设置里切换 */
const lpGroupKey = computed(() => wState.lp.groupBy === 'collection' ? 'collection' : 'scene')
const lpGroups = computed(() => {
  const k = lpGroupKey.value
  return [...new Set(bmTiles.value.map((b) => b[k]))].map((g) => [g, g] as [string, string])
})
const lpFilterTabs = computed<[string, string][]>(() => [['all', 'dashwLpAll'], ...lpGroups.value])
const lpGroupItems = (g: string) => g === 'all' ? bmTiles.value : bmTiles.value.filter((b) => b[lpGroupKey.value] === g)
const wLpVisible = computed(() => lpGroupItems(wState.lp.group || 'all'))
const lpShown = computed(() => {
  const items = wLpVisible.value
  const max = wState.lp.rows * LP_COLS
  const more = items.length > max
  return {
    items: more ? items.slice(0, max - 1) : items.slice(0, max),
    more,
    hidden: more ? items.length - max + 1 : 0,
  }
})
function openLpSettings() {
  lpEditGroup.value = wState.lp.group || 'all'
  lpSettingsOpen.value = true
}
async function openLpUrl(url: string) {
  const raw = (url || '').trim()
  if (!raw) return
  const target = /^https?:\/\//i.test(raw) ? raw : 'https://' + raw
  try { await openExternal(target) } catch (e) { logErr('dashboard.launchpad.open', e); toast.error(t('dashwLpOpenFailed')) }
}
const lpEditGroupLabel = computed(() => lpEditGroup.value === 'all' ? t('dashwLpAll') : lpEditGroup.value)
function setLpGroupBy(v: 'scene' | 'collection') {
  wState.lp.groupBy = v
  // 维度变了，旧分组名大概率不存在，回到「全部」
  wState.lp.group = 'all'
  lpEditGroup.value = 'all'
}

// ---- 自定义 1×1 快捷方式卡（网页 / 本地软件 / 书签，可重复添加） ----
interface InstalledAppItem { name: string; path: string; iconBase64: string }
const shortcutIds = computed(() => dashPrefs.shortcutOrderIds.value)
const shortcutApps = ref<InstalledAppItem[]>([])
const shortcutEditOpen = ref(false)
const shortcutEditId = ref('')
const shortcutForm = reactive<ShortcutConfig>({ kind: 'web', label: '', url: '', path: '', bookmarkId: '' })
const isShortcutCard = (id: string | null) => !!id && id.startsWith(SHORTCUT_PREFIX)

function normWebUrl(raw: string): string {
  const u = (raw || '').trim()
  if (!u) return ''
  return /^https?:\/\//i.test(u) ? u : 'https://' + u
}
function hostOfUrl(raw: string): string {
  try { return new URL(normWebUrl(raw)).hostname.replace(/^www\./, '') } catch { return '' }
}
function baseOfPath(raw: string): string {
  const s = (raw || '').trim().replace(/[\\/]+$/, '')
  const p = s.split(/[\\/]/).pop() || ''
  return p.replace(/\.(lnk|exe|bat|cmd|msc|app)$/i, '')
}
/** 卡片展示用解析结果：书签来源按 id 实时解析，书签改名/删除自动跟随 */
function shortcutDisplay(id: string) {
  const cfg = dashPrefs.shortcutConfig(id)
  if (!cfg) return { label: t('dashShortcutTitle'), icon: '', kind: 'web' as ShortcutConfig['kind'], url: '', path: '', configured: false, missing: false }
  let url = '', icon = '', autoLabel = '', missing = false
  if (cfg.kind === 'web') {
    url = normWebUrl(cfg.url)
    autoLabel = hostOfUrl(cfg.url)
    icon = shortcutIcons.value[shortcutIconKey('web', url)] || ''
  } else if (cfg.kind === 'app') {
    const app = shortcutApps.value.find((a) => a.path.toLowerCase() === cfg.path.toLowerCase())
    icon = shortcutIcons.value[shortcutIconKey('app', cfg.path)] || app?.iconBase64 || ''
    autoLabel = app?.name || baseOfPath(cfg.path)
  } else {
    const bm = bmTiles.value.find((b) => b.id === cfg.bookmarkId)
    url = normWebUrl(bm?.url || '')
    icon = bm?.icon || shortcutIcons.value[shortcutIconKey('web', url)] || ''
    autoLabel = bm?.name || ''
    missing = !!cfg.bookmarkId && !bm
  }
  return {
    label: cfg.label.trim() || autoLabel || t('dashShortcutTitle'),
    icon, kind: cfg.kind, url, path: cfg.path,
    configured: cfg.kind === 'app' ? !!cfg.path.trim() : cfg.kind === 'bookmark' ? !!url : !!url,
    missing,
  }
}
// 快捷方式图标缓存：网页走 FetchSiteFavicons（按 host 落盘缓存），软件走 GetFileIcon（按路径缓存）。
// 路径/URL 都是用户自选的，不一定在开始菜单扫描列表里，所以按需独立提取，不依赖 shortcutApps。
const shortcutIcons = ref<Record<string, string>>({})
const shortcutIconKey = (kind: string, v: string): string => `${kind}:${v}`
const shortcutIconRequested = new Set<string>()
async function loadShortcutIcons() {
  if (PREVIEW) return
  const appPaths: string[] = []
  const webUrls: string[] = []
  let needBookmarks = false
  for (const sid of shortcutIds.value) {
    const id = SHORTCUT_PREFIX + sid
    if (!dashPrefs.visibleCards.value.includes(id as DashCardId)) continue
    const cfg = dashPrefs.shortcutConfig(id)
    if (!cfg) continue
    if (cfg.kind === 'app' && cfg.path) {
      const k = shortcutIconKey('app', cfg.path)
      if (!shortcutIcons.value[k] && !shortcutIconRequested.has(k)) appPaths.push(cfg.path)
    } else if (cfg.kind === 'web') {
      const u = normWebUrl(cfg.url)
      const k = shortcutIconKey('web', u)
      if (u && !shortcutIcons.value[k] && !shortcutIconRequested.has(k)) webUrls.push(u)
    } else if (cfg.kind === 'bookmark') {
      needBookmarks = true
    }
  }
  if (needBookmarks && !bmTiles.value.length) await loadBookmarkTiles()
  // 书签型网页：库里无图标时按 URL 补抓 favicon
  if (needBookmarks) {
    for (const sid of shortcutIds.value) {
      const cfg = dashPrefs.shortcutConfig(SHORTCUT_PREFIX + sid)
      if (cfg?.kind !== 'bookmark') continue
      const bm = bmTiles.value.find((b) => b.id === cfg.bookmarkId)
      const u = normWebUrl(bm?.url || '')
      const k = shortcutIconKey('web', u)
      if (!bm?.icon && u && !shortcutIcons.value[k] && !shortcutIconRequested.has(k)) webUrls.push(u)
    }
  }
  if (appPaths.length) {
    await Promise.all(appPaths.map(async (p) => {
      const k = shortcutIconKey('app', p)
      shortcutIconRequested.add(k)
      try {
        const icon = unwrap<string>(await GetFileIcon(p)) || ''
        if (icon) shortcutIcons.value = { ...shortcutIcons.value, [k]: icon }
        else shortcutIconRequested.delete(k) // 瞬时失败留待下次重试
      } catch (e) { logErr('dashboard.shortcut.icon', e); shortcutIconRequested.delete(k) }
    }))
  }
  if (webUrls.length) {
    const batch = [...new Set(webUrls)].slice(0, 24) // 与后端 maxFaviconsPerBatch 对齐
    for (const u of batch) shortcutIconRequested.add(shortcutIconKey('web', u))
    try {
      const data = unwrap<Record<string, string>>(await FetchSiteFavicons(batch)) || {}
      const next = { ...shortcutIcons.value }
      for (const [u, icon] of Object.entries(data)) if (icon) next[shortcutIconKey('web', u)] = icon
      shortcutIcons.value = next
      // 抓不到的站点不永久封死，下次打开总览/改配置时可重试（后端按 host 落盘缓存，重复请求很轻）
      for (const u of batch) if (!data[u]) shortcutIconRequested.delete(shortcutIconKey('web', u))
    } catch (e) { logErr('dashboard.shortcut.icon', e); for (const u of batch) shortcutIconRequested.delete(shortcutIconKey('web', u)) }
  }
}
// 可见快捷方式卡变化（新增 / 改配置 / 切显隐）时补拉图标
const visibleShortcutSig = computed(() => dashPrefs.visibleCards.value
  .filter((id) => id.startsWith(SHORTCUT_PREFIX))
  .map((id) => {
    const c = dashPrefs.shortcutConfig(id)
    return c ? `${id}|${c.kind}|${c.url || ''}|${c.path || ''}|${c.bookmarkId || ''}` : ''
  }).join(','))
watch(visibleShortcutSig, (sig) => { if (sig) void loadShortcutIcons() }, { immediate: true })
async function ensureShortcutSources() {
  if (!PREVIEW && !shortcutApps.value.length) {
    try { shortcutApps.value = unwrap<InstalledAppItem[]>(await ScanInstalledApps()) ?? [] }
    catch (e) { logErr('dashboard.shortcut.apps', e) }
  }
  if (!bmTiles.value.length) await loadBookmarkTiles()
}
function openShortcutEdit(id: string) {
  shortcutEditId.value = id.slice(SHORTCUT_PREFIX.length)
  const cfg = dashPrefs.shortcutConfig(id)
  shortcutForm.kind = cfg?.kind || 'web'
  shortcutForm.label = cfg?.label || ''
  shortcutForm.url = cfg?.url || ''
  shortcutForm.path = cfg?.path || ''
  shortcutForm.bookmarkId = cfg?.bookmarkId || ''
  void ensureShortcutSources()
  shortcutEditOpen.value = true
}
function saveShortcutEdit() {
  const kind = shortcutForm.kind
  if (kind === 'web' && !normWebUrl(shortcutForm.url)) { toast.error(t('dashShortcutNeedUrl')); return }
  if (kind === 'app' && !shortcutForm.path.trim()) { toast.error(t('dashShortcutNeedPath')); return }
  if (kind === 'bookmark' && !shortcutForm.bookmarkId) { toast.error(t('dashShortcutNeedBookmark')); return }
  dashPrefs.updateShortcut(shortcutEditId.value, {
    kind, label: shortcutForm.label.trim().slice(0, 40),
    url: normWebUrl(shortcutForm.url), path: shortcutForm.path.trim(),
    bookmarkId: shortcutForm.bookmarkId,
  })
  shortcutEditOpen.value = false
  toast.success(t('dashShortcutSaved'))
}
async function pickShortcutApp() {
  try {
    const res = await Dialogs.OpenFile({ Title: t('dashShortcutPickApp'), AllowsMultipleSelection: false })
    const p = Array.isArray(res) ? res[0] : res
    if (typeof p === 'string' && p) {
      shortcutForm.path = p
      if (!shortcutForm.label.trim()) shortcutForm.label = baseOfPath(p).slice(0, 40)
    }
  } catch (e) { logErr('dashboard.shortcut.pickApp', e) }
}
async function launchShortcut(id: string) {
  const d = shortcutDisplay(id)
  if (!d.configured) { openShortcutEdit(id); return }
  if (d.missing) { toast.error(t('dashShortcutBmMissing')); openShortcutEdit(id); return }
  if (d.kind === 'app') {
    try { unwrap(await LaunchInstalledApp(d.path)) }
    catch (e) { logErr('dashboard.shortcut.launch', e); toast.error(t('dashShortcutLaunchFailed')) }
    return
  }
  await openLpUrl(d.url)
}
function deleteShortcutCard(id: string) {
  dashPrefs.removeShortcut(id.slice(SHORTCUT_PREFIX.length))
  closeCardSettings()
  toast.success(t('dashShortcutDeleted'))
}

// ---- 换算器 ----
const convCatKeys = computed(() => Object.keys(CONV_CATS))
const convUnitKeys = computed(() => Object.keys(wConvUnits.value))
const convOutText = computed(() => (wConvResult.value.ok ? wConvResult.value.text : '—'))
const convEq = computed(() => {
  if (!wConvResult.value.ok) return t('dashwConvNoInput')
  return `${wState.conv.val.trim()} ${dw.convUnitName(wState.conv.from)} = ${wConvResult.value.text} ${dw.convUnitName(wState.conv.to)}`
})

// ---- 电子木鱼 ----
const muyuHit = ref(false)
const muyuBursts = ref<number[]>([])
let muyuBurstSeq = 0
let muyuHitTimer: number | null = null
function onMuyuHit() {
  dw.hitMuyu()
  // 每次敲击独立生成 +1 与涟漪，旧动画不打断；650ms 后移除，避免连点堆 DOM
  const id = ++muyuBurstSeq
  muyuBursts.value.push(id)
  if (muyuBursts.value.length > 8) muyuBursts.value.shift()
  window.setTimeout(() => {
    const i = muyuBursts.value.indexOf(id)
    if (i >= 0) muyuBursts.value.splice(i, 1)
  }, 650)
  if (muyuHitTimer !== null) clearTimeout(muyuHitTimer)
  muyuHit.value = false
  void nextTick(() => { muyuHit.value = true })
  muyuHitTimer = window.setTimeout(() => { muyuHit.value = false }, 360)
}

// ---- 今天吃什么 / 一言 / 诗词 ----
const eatsModalOpen = ref(false)
const eatsKey = ref(0)
const eatsNew = ref('')
function onEatsRoll() {
  if (!wState.eats.items.length) { eatsModalOpen.value = true; return }
  dw.rollEats()
  eatsKey.value++
}
function submitEat() {
  const name = eatsNew.value.trim()
  if (!name) { toast.error(t('dashwEatsNeedName')); return }
  if (wState.eats.items.includes(name)) { toast.error(t('dashwEatsDuplicate')); return }
  if (dw.addEat(name)) eatsNew.value = ''
}
function deleteEat(name: string) {
  dw.removeEat(name)
  toast.success(t('dashwEatsDeleted', { name }))
}
function resetEatsMenu() {
  dw.resetEats()
  toast.success(t('dashwEatsMenuRestored'))
}
const quoteKey = ref(0)
const poemKey = ref(0)
const eatsCur = computed(() => {
  const cur = wState.eats.cur
  if (cur && wState.eats.items.includes(cur)) return cur
  return wState.eats.items[0] || '—'
})
async function onQuoteNext() { if (await dw.nextQuote()) quoteKey.value++ }
async function onPoemNext() { if (await dw.nextPoem()) poemKey.value++ }
function onHotRefresh() { void wHotRefresh() }
function onHotOpen(row: { title: string; url: string }) {
  if (!row.url) {
    // 演示数据没有真实链接，提示一句而不是静默无响应。
    toast.success(t('dashwHotDemo'))
    return
  }
  void openExternal(row.url).catch((e: unknown) => logErr('dashboard.hotOpen', e))
}

// ---- 纪念日 / 习惯 ----
const annivModalOpen = ref(false)
const annivNewName = ref('')
const annivNewDate = ref('')
const habitModalOpen = ref(false)
const habitNew = ref('')
function openAnnivManage() {
  annivNewName.value = ''
  annivNewDate.value = dw.today.value
  annivModalOpen.value = true
}
function submitAnniv() {
  if (!annivNewName.value.trim() || !annivNewDate.value) { toast.error(t('dashwAnnivNeedBoth')); return }
  if (dw.addAnniv(annivNewName.value, annivNewDate.value)) annivNewName.value = ''
}
function deleteAnniv(id: string, name: string) {
  dw.removeAnniv(id)
  toast.success(t('dashwAnnivDeleted', { name }))
}
function openHabitManage() {
  habitNew.value = ''
  habitModalOpen.value = true
}
function submitHabit() {
  if (!habitNew.value.trim()) { toast.error(t('dashwHabitNeedName')); return }
  if (dw.addHabit(habitNew.value)) habitNew.value = ''
}
function deleteHabit(id: string, name: string) {
  dw.removeHabit(id)
  toast.success(t('dashwHabitDeleted', { name }))
}

// ---- 日历 ----
// ---- 万年历：格子副行（节气/节日/农历）+ 点选日期详情（宜忌/干支） ----
// 副行优先级：节气名 > 节日名（传统+公历）> 农历日（初一改显月名，如「正月」）。
// describeDay 按年缓存节气扫描，翻月 42 格重算的成本可忽略；宜忌只算选中那天。
interface CalCellBase { key: string; day: number; date: string; out: boolean; today: boolean; wk: boolean }
const calSel = ref(localISO(new Date()))
const calRich = computed(() => wCalCells.value.map((c: CalCellBase) => {
  const [y, m, d] = c.date.split('-').map(Number)
  const info = describeDay(new Date(y, m - 1, d))
  let sub = ''
  let fest = false
  if (info.term >= 0) {
    sub = nameAt('lunarTermNames', info.term)
    fest = true
  } else if (info.festivals.length) {
    sub = info.festivals.map(k => t('festival' + k)).join(' · ')
    fest = true
  } else if (info.day === 1 && info.month > 0) {
    sub = (info.leap ? t('daybarLunarLeap') : '') + nameAt('lunarMonthNames', info.month - 1)
  } else if (info.day > 0) {
    sub = nameAt('lunarDayNames', info.day - 1)
  }
  return { ...c, sub, fest }
}))
function onCalDay(cell: { date: string }) {
  calSel.value = cell.date
}
function onCalBackToday() {
  calToday()
  calSel.value = localISO(new Date(nowTick.value))
}
const calDetail = computed(() => {
  const [y, m, d] = calSel.value.split('-').map(Number)
  const dt = new Date(y, m - 1, d)
  const loc = dateLocale.value
  const info = describeDay(dt)
  const hl = describeHuangLi(dt)
  return {
    md: dt.toLocaleDateString(loc, { month: 'long', day: 'numeric' }),
    weekday: dt.toLocaleDateString(loc, { weekday: 'long' }),
    lunarLine: info.month && info.day
      ? t('daybarLunarLine', {
          ganzhi: info.ganzhiYear,
          leap: info.leap ? t('daybarLunarLeap') : '',
          month: nameAt('lunarMonthNames', info.month - 1),
          day: nameAt('lunarDayNames', info.day - 1),
        })
      : '',
    term: info.term >= 0 ? nameAt('lunarTermNames', info.term) : '',
    festivals: info.festivals.map(k => t('festival' + k)).join(' · '),
    yi: hl?.yi.slice(0, YI_BRIEF).join(' ') ?? '',
    ji: hl?.ji.slice(0, JI_BRIEF).join(' ') ?? '',
    yiRest: Math.max(0, (hl?.yi.length ?? 0) - YI_BRIEF),
    jiRest: Math.max(0, (hl?.ji.length ?? 0) - JI_BRIEF),
    ganzhi: hl?.ganzhi ?? '',
    naYin: hl?.naYin ?? '',
    zhiXing: hl?.zhiXing ?? '',
    chong: hl?.chong ?? '',
    sha: hl?.sha ?? '',
  }
})

// ---- 备忘录（最近笔记 + 快速记一条） ----
interface DashNoteLite { id: string; name: string; updatedAt: string }
const recentNotes = ref<DashNoteLite[]>([])
const notesLoading = ref(false)
const notesFailed = ref(false)
const noteTitle = ref('')
const noteBusy = ref(false)
async function loadRecentNotes() {
  notesLoading.value = true
  notesFailed.value = false
  try {
    recentNotes.value = (unwrap<DashNoteLite[]>(await RecentNotes(6)) || []).slice(0, 6)
  } catch (e) {
    notesFailed.value = true
    logErr('dashboard.notes', e)
  } finally {
    notesLoading.value = false
  }
}
async function addNoteQuick() {
  const name = noteTitle.value.trim().slice(0, 40)
  if (!name) { toast.error(t('dashwNotesNeedTitle')); return }
  if (noteBusy.value) return
  noteBusy.value = true
  try {
    unwrap(await CreateNoteDoc('', name, '', 'markdown'))
    noteTitle.value = ''
    toast.success(t('dashwNotesAdded', { name }))
    await loadRecentNotes()
  } catch (e) {
    reportError(e, 'dashboard.noteCreate')
  } finally {
    noteBusy.value = false
  }
}
function openRecentNote(n: DashNoteLite) {
  pendingOpenNoteId.value = n.id
  navigate('notes')
}
function noteTimeText(s: string): string {
  if (!s) return ''
  const d = new Date(s.replace(' ', 'T'))
  if (!Number.isFinite(d.getTime())) return s.slice(5, 16)
  const diff = Date.now() - d.getTime()
  if (diff >= 0 && diff < 60000) return t('dashwNotesJustNow')
  const now = new Date()
  const sameDay = d.getFullYear() === now.getFullYear() && d.getMonth() === now.getMonth() && d.getDate() === now.getDate()
  return sameDay
    ? d.toLocaleTimeString(locale.value === 'en-US' ? 'en-US' : 'zh-CN', { hour: '2-digit', minute: '2-digit' })
    : d.toLocaleDateString(locale.value === 'en-US' ? 'en-US' : 'zh-CN', { month: 'numeric', day: 'numeric' })
}
watch(() => dashPrefs.visibleCards.value.includes('notes'), (on) => {
  if (on && !recentNotes.value.length && !notesLoading.value) void loadRecentNotes()
})

const anyModalOpen = computed(() => !!(
  cardSettingsId.value || cdSettingsOpen.value || lpSettingsOpen.value || lpAllOpen.value ||
  eatsModalOpen.value || annivModalOpen.value || habitModalOpen.value || showWidgetCenter.value ||
  showScenePop.value
))

async function toggleTodo(x: Todo) {
  try {
    unwrap(await ToggleTodo(x.id))
    await loadSnapshot()
  } catch (e) {
    reportError(e, 'dashboard.toggleTodo')
  }
}

/** 点待办标题直达该条（复用「逾期读数 / 接下来」的 pendingOpenTodoId 定位通道）。 */
function openTodo(x: Todo) {
  if (editing.value) return
  pendingOpenTodoId.value = x.id
  navigate('todo')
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
    // 多日预报：后端 open-meteo / wttr 才填的字段，预览里种 7 天以便调预报行样式
    daily: [0, 1, 2, 3, 4, 5, 6].map((i) => {
      const x = new Date(d.getTime() + i * 86400000)
      const codes = [2, 0, 3, 61, 71, 1, 2]
      return {
        date: `${x.getFullYear()}-${String(x.getMonth() + 1).padStart(2, '0')}-${String(x.getDate()).padStart(2, '0')}`,
        code: codes[i], max: 17 - i, min: 6 - i,
      }
    }),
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
  recentNotes.value = [
    { id: 'n1', name: '周会纪要', updatedAt: new Date().toISOString() },
    { id: 'n2', name: '发布检查清单', updatedAt: new Date(Date.now() - 3600000).toISOString() },
    { id: 'n3', name: '想法收集', updatedAt: new Date(Date.now() - 86400000).toISOString() },
  ]
}
// ===== PREVIEW-ONLY END =====

// 监控状态是高变动数据，60 秒静默刷一次（静默=不显示 loading，免得用户正在看
// 这一页时整块内容闪一下）。只刷监控：待办变化由用户自己操作触发，
// 而端口与运行时清单要枚举系统进程/扫目录，每分钟跑一遍不值当。
// 同一轮顺带读一次天气快照：纯本地 IPC，后端 30 分钟换新后最多 1 分钟就能看到，
// 但不会因此产生任何外网请求。
let timer: ReturnType<typeof setInterval> | null = null
let resTimer: ReturnType<typeof setInterval> | null = null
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
  dw.attachClock()
  window.addEventListener('resize', placeAllFloating)
  window.addEventListener('resize', onGridResize)
  void nextTick(observeGrid)
  window.addEventListener('scroll', onDayScroll, true)
  document.addEventListener('mousedown', onDayDocDown, true)
  document.addEventListener('keydown', onDayKeydown)
  document.addEventListener('keydown', onEditKeydown)
  // 后端换快照 / 拖入文件后主动推事件，前端不必轮询外网。
  offItemIcon = Events.On('quickdock:item:icon', (ev) => {
    const p = ev?.data ?? ev
    const it = items.value.find((i) => i.id === p?.id)
    if (it && p?.icon) it.icon = p.icon
  })
  offMailChanged = Events.On('mailbox:changed', () => { void loadMailCodes() })
  offShelfChanged = Events.On('shelf:changed', () => { void loadShelf() })
  offDshExited = Events.On('quickdock:dsh:exited', () => { if (!disposed) void loadDshOnly() })
  offDshStarted = Events.On('quickdock:dsh:started', () => { if (!disposed) void loadDshOnly() })
  offScriptChanged = Events.On('quickdock:script:changed', () => { if (!disposed) void loadSnapshot() })
  offScriptRun = Events.On('quickdock:script:run', () => { if (!disposed) void loadSnapshot() })
  if (!PREVIEW && timer === null) {
    timer = setInterval(() => {
      if (cardVisible('monitor')) void loadMonitors()
      void loadDigest()               // 订阅未读读数 / 复盘数字跟着走，不必手动刷新
      refreshDayIfNeeded()            // 内含 nowTick 推进：验证码过期/问候/今日口径一起走动
      if (cardVisible('weather')) void loadWeather()
      if (cardVisible('mail')) void loadMailCodes()  // 纯本地 IPC，兼作事件丢失时的兜底
      if (cardVisible('schedule')) void loadSchedules()
      if (cardVisible('netact')) void loadNetAct()
    }, 60000)
  }
  if (!PREVIEW && resTimer === null) {
    resTimer = setInterval(() => {
      if (cardVisible('sysres')) void loadSysRes()
    }, 5000)
  }
}
function detachGlobal() {
  if (!attached) return
  attached = false
  dw.detachClock()
  window.removeEventListener('resize', placeAllFloating)
  window.removeEventListener('resize', onGridResize)
  unobserveGrid()
  window.removeEventListener('scroll', onDayScroll, true)
  document.removeEventListener('mousedown', onDayDocDown, true)
  document.removeEventListener('keydown', onDayKeydown)
  document.removeEventListener('keydown', onEditKeydown)
  offItemIcon?.(); offItemIcon = null
  offMailChanged?.(); offMailChanged = null
  offShelfChanged?.(); offShelfChanged = null
  offDshExited?.(); offDshExited = null
  offDshStarted?.(); offDshStarted = null
  offScriptChanged?.(); offScriptChanged = null
  offScriptRun?.(); offScriptRun = null
  if (timer !== null) { clearInterval(timer); timer = null }
  if (resTimer !== null) { clearInterval(resTimer); resTimer = null }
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
  lastRefresh.value = new Date()
  // 卡片顺序与显隐从 app_state 读一次（与总览齿轮共用同一份单例偏好），
  // 偏好到位后再按可见卡拉外部数据，避免隐藏卡白打请求。
  void loadDashCards().then(async () => {
    dashLoaded.value = true
    await nextTick()
    observeGrid()
    loadWidgetFeeds()
    if (cardVisible('launchpad')) void loadBookmarkTiles()
    if (!PREVIEW) {
      if (cardVisible('netact')) void loadNetAct()
      if (cardVisible('sysres')) void loadSysRes()
      if (cardVisible('schedule')) void loadSchedules()
    }
  })
  if (PREVIEW) { seedPreview(); loading.value = false; startPage(); return }
  void refreshAll()
  void loadRecentNotes()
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
  if (pomoTimer !== null) { clearInterval(pomoTimer); pomoTimer = null }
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
          <button class="qd-btn" :title="t('widgetCenterEntryTitle')" @aria-label="t('dashAddWidget')"
                  @click="openWidgetCenter()">
            <Blocks :size="13" />{{ t('dashAddWidget') }}
          </button>
          <button class="qd-btn" :title="t('dash_refresh')"
                  :disabled="loading" @click="refreshAll()">
            <RefreshCw :size="14" :class="{ spin: loading }" />{{ t('dash_refresh') }}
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
        <!-- 响应式正方形格：格宽 ~80px，列数随画布宽度增减，卡片按 w×h 跨格并 dense 回填。
             场景预设保存整组卡片组合；卡片显隐/顺序/尺寸都来自 dashPrefs，缺省沿用 widgetMeta 的默认值。 -->
        <!-- 编辑布局提示条：长按任意卡片进入，拖拽 / 点选交换的规则写在这里 -->
        <div v-if="editing" class="edit-bar">
          <Pencil :size="13" />
          <span class="edit-hint">{{ pickedTitle ? t('dashwPicked', { name: pickedTitle }) : t('dashwEditHint') }}</span>
          <span class="edit-tools">
            <button class="btn sm scene-trigger" type="button" @click="toggleScenePop($event)">
              <LayoutTemplate :size="12" />{{ t('dashwScenes') }}
            </button>
            <button v-if="!clearArm" class="btn sm" type="button" @click="armClear()">{{ t('dashCardClear') }}</button>
            <button v-else class="btn sm btn-danger" type="button" @click="confirmClear()">{{ t('dashCardClearConfirm') }}</button>
            <button v-if="!resetArm" class="btn sm" type="button" @click="armReset()">{{ t('dashCardReset') }}</button>
            <button v-else class="btn sm btn-danger" type="button" @click="confirmReset()">{{ t('dashCardResetConfirm') }}</button>
            <span class="esc">{{ t('dashwEscHint') }}</span>
            <button class="btn btn-primary sm" type="button" @click="setEditing(false)">{{ t('dashwEditDone') }}</button>
          </span>
        </div>
        <div v-if="dashLoaded" class="grid-wrap">
          <div ref="gridEl" class="grid" :class="{ editing, 'drop-empty': dropEmpty }" :style="gridLayoutStyle" @pointerdown="onGridPointerDown">

        <!-- 今日卡与系统概览：作为整行卡纳入网格，可隐藏、可调尺寸与排序 -->
        <section
          v-if="cardVisible('daybar')" class="w daybar"
          :class="[cardSizeClass('daybar'), { picked: picked === 'daybar', flash: flashIds.includes('daybar') }]"
          data-id="daybar" :data-size="sizeBadge('daybar')" :style="cardStyle('daybar')">
          <div class="db-head">
            <span class="db-greeting">{{ greeting }}</span>
            <span class="db-note">{{ dayNote }}</span>
            <!-- 只留一枚卡片设置按钮（与其余卡一致）；日期/天气设置走弹窗里的专属入口 -->
            <div class="db-actions">
              <button class="db-icon-btn" type="button" :title="t('dashCardSettingsTitle')"
                      :aria-label="t('dashCardSettingsTitle')"
                      @click.stop="openCardSettings('daybar')"><Settings2 :size="12" /></button>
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

              <!-- 宜忌默认只给一行摘要，点开在弹窗里看全量，不撑高卡片、不动网格。
                   词条是规则库返回的中文术语，英文界面也保留汉字（见 utils/huangli.ts）。 -->
              <div v-if="dayPrefs.showYiJi" class="db-yiji">
                <template v-if="huangli">
                  <button class="db-yiji-toggle"
                          :title="t('daybarYiJiExpand')"
                          aria-haspopup="dialog"
                          @click="showYiJiDetail = true">
                    <span class="yj-tag yi">{{ t('daybarYi') }}</span>
                    <span class="yj-words">{{ yiBrief }}<span v-if="yiRest" class="yj-more">{{ t('daybarYiJiMore', { n: yiRest }) }}</span></span>
                    <span class="yj-tag ji">{{ t('daybarJi') }}</span>
                    <span class="yj-words">{{ jiBrief }}<span v-if="jiRest" class="yj-more">{{ t('daybarYiJiMore', { n: jiRest }) }}</span></span>
                    <ChevronRight :size="12" class="yj-chev" />
                  </button>
                </template>
                <span v-else class="yj-empty">{{ t('daybarYiJiEmpty') }}</span>
              </div>
            </div>


          </div>
        </section>

        <!-- 概览带下移：问候搬走后第一列会整块空掉，所以补一行卡头（状态点 +
             更新时间 + 跳转提示），并把四个读数扩成六个。新增两项取本页已有的
             items / gitRepos，不新增请求、不新增后端方法。 -->
        <section
          v-if="cardVisible('overview')" class="w band"
          :class="[cardSizeClass('overview'), { picked: picked === 'overview', flash: flashIds.includes('overview') }]"
          data-id="overview" :data-size="sizeBadge('overview')" :style="cardStyle('overview')">
          <div class="band-head">
            <span class="band-head-dot" :class="{ alert: overviewAlert }"></span>
            <span class="band-head-title">{{ t('dash_overview_title') }}</span>
            <span class="band-head-hint">{{ t('dash_overview_hint') }}</span>
            <span class="band-head-meta" :class="dataFreshness"
                  :title="t('dash_freshness_hint')">{{ t('dash_overview_updated', { time: lastRefreshText }) }}</span>
            <button v-if="dataFreshness === 'stale' || dataFreshness === 'old'" class="qc-link band-refresh"
                    :title="t('dash_refresh')" @click="() => refreshAll()">{{ t('retry') }}</button>
            <button class="db-icon-btn" type="button" :title="t('dashCardSettingsTitle')"
                    :aria-label="t('dashCardSettingsTitle')"
                    @click.stop="openCardSettings('overview')"><Settings2 :size="12" /></button>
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

            <!-- 天气：整卡皮肤，点城市名打开日期/天气设置，右上角可刷新与卡片设置 -->
            <section
              v-if="cardVisible('weather')" class="w is-wx"
              :class="[cardSizeClass('weather'), 'wx-' + wxTone, { picked: picked === 'weather', flash: flashIds.includes('weather') }]"
              data-id="weather" :data-size="sizeBadge('weather')" :style="cardStyle('weather')">
              <div class="wx-glow"></div>
              <div class="wx-inner">
                <div class="wx-top">
                  <button class="wx-city" type="button" :title="t('daybarSettingsTitle')" @click="showDaySettings = true">
                    {{ weather?.city || t('daybarCity') }}<MapPin :size="12" />
                  </button>
                  <span class="wx-acts">
                    <button class="wx-btn" type="button" :title="t('dashwWeatherRefresh')" :aria-label="t('dashwWeatherRefresh')"
                            @click.stop="loadWeather(true)">
                      <RefreshCw :size="12" :class="{ spin: weatherBusy }" />
                    </button>
                    <button class="wx-btn" type="button" :title="t('dashCardSettingsTitle')" :aria-label="t('dashCardSettingsTitle')"
                            @click.stop="openCardSettings('weather')">
                      <Settings2 :size="12" />
                    </button>
                  </span>
                </div>
                <template v-if="!weatherCfg.enabled">
                  <div class="wx-empty">{{ t('dashwWeatherOff') }}</div>
                  <button class="wx-more" type="button" @click="openWeatherSettings(true)">{{ t('dashwWeatherEnable') }}</button>
                </template>
                <template v-else-if="!weatherCfg.city">
                  <div class="wx-empty">{{ t('daybarNoCity') }}</div>
                  <button class="wx-more" type="button" @click="showDaySettings = true">{{ t('dashwSetCity') }}</button>
                </template>
                <template v-else-if="!weather && weatherBusy">
                  <div class="wx-empty">{{ t('dashwWeatherLoading') }}</div>
                </template>
                <template v-else-if="!weather && weatherError">
                  <div class="wx-empty">{{ t('dashwWeatherFailed') }}</div>
                  <button class="wx-more" type="button" @click="loadWeather(true)">{{ t('dashwWeatherRetry') }}</button>
                </template>
                <template v-else-if="weather">
                  <div class="wx-main">
                    <component :is="weatherIcon" :size="30" class="wx-ic" />
                    <span class="wx-temp">{{ Math.round(weather.temp) }}°</span>
                    <span class="wx-range">
                      <span>{{ t('daybarWeatherHighLow', { max: Math.round(weather.max), min: Math.round(weather.min) }) }}</span>
                    </span>
                  </div>
                  <div class="wx-kind-row">
                    <span class="wx-kind">{{ weatherKind }}</span>
                    <span class="wx-foot">{{ t('dashwWeatherUpdated', { time: weatherTime }) }}</span>
                  </div>
                  <div class="wx-extra">
                    <span>{{ t('dashwWeatherFeels', { n: Math.round(weather.apparent) }) }}</span>
                    <span>{{ t('dashwWeatherHumidity', { n: Math.round(weather.humidity) }) }}</span>
                    <span>{{ t('dashwWeatherWind', { n: Math.round(weather.wind) }) }}</span>
                  </div>
                  <!-- 未来几天预报：open-meteo / wttr 两个免 key 源才有，和风 / 彩云
                       未接入时 daily 为空，整行隐藏不画空壳。加宽 9 格展示全部 6 天，
                       普通 6 格只放 4 天，塞不下就少放。 -->
                  <div v-if="wxDaily.length" class="wx-days">
                    <div v-for="d in wxDaily" :key="d.date" class="wx-day">
                      <span class="wx-day-n">{{ d.label }}</span>
                      <component :is="d.icon" :size="13" class="wx-day-ic" />
                      <span class="wx-day-r">{{ d.max }}° {{ d.min }}°</span>
                    </div>
                  </div>
                </template>
              </div>
            </section>

            <!-- 今日待办 -->
            <section
              v-if="cardVisible('todo')" class="w"
              :class="[cardSizeClass('todo'), { picked: picked === 'todo', flash: flashIds.includes('todo') }]"
              data-id="todo" :data-size="sizeBadge('todo')" :style="cardStyle('todo')">
              <div class="head">
                <span class="chip-ic b"><component :is="cardIcon('todo')" :size="12" /></span>
                <span class="title">{{ cardTitle('todo') }}</span>
                <span v-if="overdue" class="badge bad">{{ t('dash_stat_overdue', { n: overdue }) }}</span>
                <button class="link" type="button" @click="go('todo')">{{ t('dash_view_all') }} ›</button>
                <button class="gear" type="button" :title="t('dashCardSettingsTitle')" :aria-label="t('dashCardSettingsTitle')"
                        @click.stop="openCardSettings('todo')"><Settings2 :size="12" /></button>
              </div>
              <div class="body">
                <div v-if="failed.todo" class="empty">
                  {{ t('dash_load_failed') }}<button class="qc-link" type="button" @click="loadSnapshot()">{{ t('retry') }}</button>
                </div>
                <div v-else-if="!todoList.length" class="empty">{{ t('dash_todo_empty') }}</div>
                <template v-else>
                  <div v-for="x in todoList" :key="x.id" class="todo">
                    <button class="box" type="button" :title="t('dash_mark_done')" :aria-label="t('dash_mark_done')"
                            @click="toggleTodo(x)"><Check :size="10" /></button>
                    <button class="t" type="button" :title="x.title" @click="openTodo(x)">{{ x.title }}</button>
                    <span v-if="x.dueDate && x.dueDate < todayStr" class="tag red">{{ t('dash_overdue') }}</span>
                    <span v-else-if="x.dueDate === todayStr" class="tag amber">{{ t('dash_due_today') }}</span>
                  </div>
                </template>
              </div>
            </section>

            <!-- 服务健康 -->
            <section
              v-if="cardVisible('monitor')" class="w"
              :class="[cardSizeClass('monitor'), { picked: picked === 'monitor', flash: flashIds.includes('monitor') }]"
              data-id="monitor" :data-size="sizeBadge('monitor')" :style="cardStyle('monitor')">
              <div class="head">
                <span class="chip-ic g"><component :is="cardIcon('monitor')" :size="12" /></span>
                <span class="title">{{ cardTitle('monitor') }}</span>
                <span v-if="downMonitors.length" class="badge bad">{{ t('dash_down_n', { n: downMonitors.length }) }}</span>
                <button class="link" type="button" :disabled="loading" @click="loadMonitors()">{{ t('dash_refresh') }}</button>
                <button class="gear" type="button" :title="t('dashCardSettingsTitle')" :aria-label="t('dashCardSettingsTitle')"
                        @click.stop="openCardSettings('monitor')"><Settings2 :size="12" /></button>
              </div>
              <div class="body">
                <div v-if="failed.monitor" class="empty">
                  {{ t('dash_load_failed') }}<button class="qc-link" type="button" @click="loadMonitors()">{{ t('retry') }}</button>
                </div>
                <div v-else-if="!monitorList.length" class="empty">{{ t('dash_health_empty') }}</div>
                <template v-else>
                  <button v-for="m in monitorList" :key="m.id" class="svc" type="button" :title="m.name"
                          @click="go('monitor', m.id)">
                    <span class="dot" :class="m.lastStatus === 'up' ? 'g' : 'a'"></span>
                    <span class="sname">{{ m.name }}</span>
                    <span class="n">{{ m.lastStatus === 'down' ? t('dash_down') : (m.lastStatus ? upPct(m.id) : t('dash_never_checked')) }}</span>
                  </button>
                </template>
              </div>
            </section>

            <!-- 定时任务：启用的任务按下次触发排序，上次失败置顶 -->
            <section
              v-if="cardVisible('schedule')" class="w"
              :class="[cardSizeClass('schedule'), { picked: picked === 'schedule', flash: flashIds.includes('schedule') }]"
              data-id="schedule" :data-size="sizeBadge('schedule')" :style="cardStyle('schedule')">
              <div class="head">
                <span class="chip-ic a"><component :is="cardIcon('schedule')" :size="12" /></span>
                <span class="title">{{ cardTitle('schedule') }}</span>
                <span v-if="schedEnabledCount" class="badge">{{ schedEnabledCount }}</span>
                <button class="link" type="button" @click="go('schedule')">{{ t('dash_view_all') }} ›</button>
                <button class="gear" type="button" :title="t('dashCardSettingsTitle')" :aria-label="t('dashCardSettingsTitle')"
                        @click.stop="openCardSettings('schedule')"><Settings2 :size="12" /></button>
              </div>
              <div class="body">
                <div v-if="schedFailed && !scheduleTasks.length" class="empty">
                  {{ t('dash_load_failed') }}<button class="qc-link" type="button" @click="loadSchedules()">{{ t('retry') }}</button>
                </div>
                <div v-else-if="!scheduleTasks.length" class="empty">{{ t('dashScheduleEmpty') }}</div>
                <template v-else>
                  <button v-for="s in scheduleTasks" :key="s.id" class="qrow sched-row" type="button"
                          :class="{ off: !s.enabled }" :title="s.name" @click="openScheduleCard(s)">
                    <span class="q-dot" :class="schedDot(s)"></span>
                    <span class="q-t">{{ s.name }}</span>
                    <span class="q-s">{{ schedRightText(s) }}</span>
                  </button>
                </template>
              </div>
            </section>

            <!-- 网络活动：QuickDock 后台模块的外发记录（只在内存，重启清空） -->
            <section
              v-if="cardVisible('netact')" class="w"
              :class="[cardSizeClass('netact'), { picked: picked === 'netact', flash: flashIds.includes('netact') }]"
              data-id="netact" :data-size="sizeBadge('netact')" :style="cardStyle('netact')">
              <div class="head">
                <span class="chip-ic v"><component :is="cardIcon('netact')" :size="12" /></span>
                <span class="title">{{ cardTitle('netact') }}</span>
                <span v-if="netActList.length" class="badge">{{ netActList.length }}</span>
                <button class="link" type="button" @click="emit('open-settings', 'network')">{{ t('dash_view_all') }} ›</button>
                <button class="gear" type="button" :title="t('dashCardSettingsTitle')" :aria-label="t('dashCardSettingsTitle')"
                        @click.stop="openCardSettings('netact')"><Settings2 :size="12" /></button>
              </div>
              <div class="body">
                <div v-if="netActFailed && !netActList.length" class="empty">
                  {{ t('dash_load_failed') }}<button class="qc-link" type="button" @click="loadNetAct()">{{ t('retry') }}</button>
                </div>
                <div v-else-if="netActLoading && !netActList.length" class="empty">{{ t('loading') }}</div>
                <div v-else-if="!netActList.length" class="empty">{{ t('dashNetActEmpty') }}</div>
                <template v-else>
                  <button v-for="e in netActList" :key="e.domain + '|' + e.host" class="qrow net-row" type="button"
                          :title="e.host + ' · ' + netTimeText(e.lastAt)" @click="emit('open-settings', 'network')">
                    <span class="q-dot" :class="e.lastError || e.lastStatus >= 400 ? 'fail' : 'ok'"></span>
                    <span class="q-meta">
                      <span class="q-name">{{ e.host }}</span>
                      <span class="q-sub">{{ t('dashNetActRow', { domain: netDomainText(e.domain), n: e.count }) }}</span>
                    </span>
                    <span class="q-s">{{ e.bytes ? formatBytes(e.bytes, '—') : '—' }}</span>
                  </button>
                </template>
              </div>
            </section>

            <!-- 系统资源：宿主 CPU / 内存 / 系统盘，5 秒轮询 -->
            <section
              v-if="cardVisible('sysres')" class="w"
              :class="[cardSizeClass('sysres'), { picked: picked === 'sysres', flash: flashIds.includes('sysres') }]"
              data-id="sysres" :data-size="sizeBadge('sysres')" :style="cardStyle('sysres')">
              <div class="head">
                <span class="chip-ic c"><component :is="cardIcon('sysres')" :size="12" /></span>
                <span class="title">{{ cardTitle('sysres') }}</span>
                <button class="gear" type="button" :title="t('dashCardSettingsTitle')" :aria-label="t('dashCardSettingsTitle')"
                        @click.stop="openCardSettings('sysres')"><Settings2 :size="12" /></button>
              </div>
              <div class="body">
                <div v-if="sysresFailed && !sysres" class="empty">
                  {{ t('dash_load_failed') }}<button class="qc-link" type="button" @click="loadSysRes()">{{ t('retry') }}</button>
                </div>
                <div v-else-if="sysresLoading && !sysres" class="empty">{{ t('loading') }}</div>
                <div v-else-if="sysres && !sysres.supported" class="empty">{{ t('dashResUnsupported') }}</div>
                <div v-else-if="!sysres" class="empty">{{ t('loading') }}</div>
                <div v-else class="res-grid">
                  <div class="res-cell">
                    <div class="res-top">
                      <span class="res-k">{{ t('dashResCpu') }}</span>
                      <span class="res-sub">{{ t('dashResCores', { n: sysres.cpuCores }) }}</span>
                      <span class="res-v">{{ sysresCpuPct.toFixed(0) }}%</span>
                    </div>
                    <div class="res-bar" :class="resLevel(sysresCpuPct)"><i :style="{ width: sysresCpuPct.toFixed(1) + '%' }"></i></div>
                  </div>
                  <div class="res-cell">
                    <div class="res-top">
                      <span class="res-k">{{ t('dashResMem') }}</span>
                      <span class="res-sub">{{ formatBytes(sysres.memUsed, '—') }} / {{ formatBytes(sysres.memTotal, '—') }}</span>
                      <span class="res-v">{{ sysresMemPct.toFixed(0) }}%</span>
                    </div>
                    <div class="res-bar" :class="resLevel(sysresMemPct)"><i :style="{ width: sysresMemPct.toFixed(1) + '%' }"></i></div>
                  </div>
                  <div v-for="d in sysresDisks" :key="d.mount" class="res-cell" :title="d.mount">
                    <div class="res-top">
                      <span class="res-k">{{ t('dashResDisk') }}<span class="res-mount">{{ d.mount }}</span></span>
                      <span class="res-sub">{{ formatBytes(d.used, '—') }} / {{ formatBytes(d.total, '—') }}</span>
                      <span class="res-v">{{ d.pct.toFixed(0) }}%</span>
                    </div>
                    <div class="res-bar" :class="resLevel(d.pct)"><i :style="{ width: d.pct.toFixed(1) + '%' }"></i></div>
                  </div>
                </div>
              </div>
            </section>

            <!-- 下班倒计时：整卡皮肤（8 套配色 / 跟随主题 / 图片蒙版），设置进专属弹框 -->
            <section
              v-if="cardVisible('countdown')" class="w"
              :class="[cardSizeClass('countdown'), cdCardClass, { picked: picked === 'countdown', flash: flashIds.includes('countdown') }]"
              data-id="countdown" :data-size="sizeBadge('countdown')" :style="[cardStyle('countdown'), cdStyle]">
              <div class="cd-orn"></div>
              <div class="cd-inner">
                <div class="cd-top">
                  <span class="chip-ic v"><component :is="cardIcon('countdown')" :size="12" /></span>
                  <span class="cd-label">{{ t('dashwCdOffWork') }}</span>
                  <button class="link" type="button" @click="openCdSettings">{{ t('dashwCdSettings') }}</button>
                  <button class="gear" type="button" :title="t('dashCardSettingsTitle')" :aria-label="t('dashCardSettingsTitle')"
                          @click.stop="openCardSettings('countdown')"><Settings2 :size="12" /></button>
                </div>
                <div class="cd-time">{{ wCd.timeText }}</div>
                <div class="cd-bar-row">
                  <div class="cd-bar"><i :style="{ width: (wCd.pct * 100).toFixed(1) + '%' }"></i></div>
                  <div class="cd-meta">
                    <span>{{ t('dashwCdWorkStart', { time: wState.cd.start }) }}</span>
                    <span>{{ t('dashwCdTodayProgress', { n: Math.round(wCd.pct * 100) }) }}</span>
                    <span>{{ t('dashwCdWorkEnd', { time: wState.cd.end }) }}</span>
                  </div>
                </div>
                <div v-if="cdMinis.length" class="cd-minis" :class="'n' + cdMinis.length">
                  <div v-for="m in cdMinis" :key="m.k" class="cd-mini">
                    <span class="m1"><component :is="m.icon" :size="11" />{{ m.label }}</span>
                    <span class="m2">{{ m.val }}</span>
                    <span class="m3">{{ m.sub }}</span>
                  </div>
                </div>
              </div>
              <div v-if="wState.cd.mascot !== 'none'" class="cd-mascot">
                <img v-if="wState.cd.mascot === 'cat'" :src="cdCatImg" alt="" />
                <img v-else :src="cdBirdImg" alt="" />
              </div>
            </section>

            <!-- 接下来 -->
            <section
              v-if="cardVisible('next')" class="w"
              :class="[cardSizeClass('next'), { picked: picked === 'next', flash: flashIds.includes('next') }]"
              data-id="next" :data-size="sizeBadge('next')" :style="cardStyle('next')">
              <div class="head">
                <span class="chip-ic a"><component :is="cardIcon('next')" :size="12" /></span>
                <span class="title">{{ cardTitle('next') }}</span>
                <span v-if="!activityFailed && !nextItems.length" class="badge">{{ t('dashNextEmptyCount') }}</span>
                <button class="link" type="button" @click="todayOpen = true">{{ t('dashTodayViewAll') }} ›</button>
                <button class="gear" type="button" :title="t('dashCardSettingsTitle')" :aria-label="t('dashCardSettingsTitle')"
                        @click.stop="openCardSettings('next')"><Settings2 :size="12" /></button>
              </div>
              <div class="body">
                <div v-if="activityFailed" class="empty">
                  {{ t('dash_load_failed') }}<button class="qc-link" type="button" @click="loadSnapshot()">{{ t('retry') }}</button>
                </div>
                <div v-else-if="!nextItems.length" class="empty">{{ t('dashNextEmpty') }}</div>
                <div v-else class="next-grid">
                  <button v-for="n in nextItems" :key="n.id" class="next-item" type="button" @click="openNext(n)">
                    <span class="next-time">{{ nextTimeText(n.ts) }}</span>
                    <span class="next-label">{{ n.label }}</span>
                    <span class="next-sub">{{ n.sub }}</span>
                  </button>
                </div>
              </div>
            </section>

            <!-- 最近使用（整行） -->
            <section
              v-if="cardVisible('recent')" class="w"
              :class="[cardSizeClass('recent'), { picked: picked === 'recent', flash: flashIds.includes('recent') }]"
              data-id="recent" :data-size="sizeBadge('recent')" :style="cardStyle('recent')">
              <div class="head">
                <span class="chip-ic b"><component :is="cardIcon('recent')" :size="12" /></span>
                <span class="title">{{ cardTitle('recent') }}</span>
                <button class="link" type="button" @click="go('workspace')">{{ t('dash_view_all') }} ›</button>
                <button class="gear" type="button" :title="t('dashCardSettingsTitle')" :aria-label="t('dashCardSettingsTitle')"
                        @click.stop="openCardSettings('recent')"><Settings2 :size="12" /></button>
              </div>
              <div class="body">
                <div v-if="failed.item" class="empty">
                  {{ t('dash_load_failed') }}<button class="qc-link" type="button" @click="loadSnapshot()">{{ t('retry') }}</button>
                </div>
                <div v-else-if="!items.length" class="empty">{{ t('dash_recent_empty') }}</div>
                <!-- 命中带 {query} 的项时切到内联输入态（与命令面板同款），回车提交、Esc 取消 -->
                <div v-else-if="inlineQuicklink" class="dash-inline-bar">
                  <span class="inline-prefix">
                    <Link :size="14" />
                    <span class="inline-name">{{ inlineQuicklink.name }}</span>
                    <ChevronRight :size="12" class="inline-sep" />
                  </span>
                  <input ref="inlineInputRef" v-model="inlineQuery" class="dash-inline-input"
                         :placeholder="t('enterQueryParam')"
                         @keydown.enter.prevent="commitInlineQuicklink"
                         @keydown.esc.prevent="cancelInlineQuicklink" />
                  <button class="inline-cancel" type="button" :title="t('cancel')" @click="cancelInlineQuicklink">
                    <X :size="13" />
                  </button>
                </div>
                <div v-else class="recent-row">
                  <button v-for="it in items.slice(0, 8)" :key="it.id" class="recent-item" type="button"
                          :title="it.value" @click="openItem(it)">
                    <span class="f">
                      <img v-if="it.icon" :src="it.icon" class="recent-ic-img" alt="" />
                      <TypeIcon v-else :type="it.type" :size="12" />
                    </span>
                    <span class="tx">{{ it.name }}</span>
                  </button>
                </div>
              </div>
            </section>

            <!-- 备忘录：最近笔记 + 快速记一条（后端 services/note） -->
            <section
              v-if="cardVisible('notes')" class="w"
              :class="[cardSizeClass('notes'), { picked: picked === 'notes', flash: flashIds.includes('notes') }]"
              data-id="notes" :data-size="sizeBadge('notes')" :style="cardStyle('notes')">
              <div class="head">
                <span class="chip-ic a"><component :is="cardIcon('notes')" :size="12" /></span>
                <span class="title">{{ cardTitle('notes') }}</span>
                <span class="badge">{{ t('dashwNotesBadge') }}</span>
                <button class="gear" type="button" :title="t('dashCardSettingsTitle')" :aria-label="t('dashCardSettingsTitle')"
                        @click.stop="openCardSettings('notes')"><Settings2 :size="12" /></button>
              </div>
              <div class="body">
                <div class="note-add">
                  <input v-model="noteTitle" class="input" :placeholder="t('dashwNotesPlaceholder')" maxlength="40"
                         @keydown.enter.prevent="addNoteQuick" />
                  <button class="btn sm" type="button" :disabled="noteBusy" @click="addNoteQuick">{{ t('dashwNotesAdd') }}</button>
                </div>
                <div class="notes">
                  <div v-if="notesLoading" class="empty">{{ t('loading') }}</div>
                  <div v-else-if="notesFailed" class="empty">
                    {{ t('dashwNotesLoadFailed') }}
                    <button class="qc-link" type="button" @click="loadRecentNotes()">{{ t('retry') }}</button>
                  </div>
                  <div v-else-if="!recentNotes.length" class="empty">{{ t('dashwNotesEmpty') }}</div>
                  <template v-else>
                    <button v-for="n in recentNotes" :key="n.id" class="qrow note-row" type="button"
                            :title="t('dashwNotesOpen', { name: n.name })" @click="openRecentNote(n)">
                      <span class="q-ic"><NotebookPen :size="11" /></span>
                      <span class="nt-meta">
                        <span class="nt-title">{{ n.name }}</span>
                        <span class="nt-time">{{ noteTimeText(n.updatedAt) }}</span>
                      </span>
                    </button>
                  </template>
                </div>
              </div>
            </section>

            <!-- 文件置物架：拖入走 Wails WindowFilesDropped（data-file-drop-target 是投递目标） -->
            <section
              v-if="cardVisible('shelf')" class="w"
              :class="[cardSizeClass('shelf'), { picked: picked === 'shelf', flash: flashIds.includes('shelf') }]"
              data-id="shelf" :data-size="sizeBadge('shelf')" :style="cardStyle('shelf')">
              <div class="head">
                <span class="chip-ic c"><component :is="cardIcon('shelf')" :size="12" /></span>
                <span class="title">{{ cardTitle('shelf') }}</span>
                <span v-if="shelfItems.length" class="badge">{{ shelfItems.length }}</span>
                <button ref="shelfAddEl" class="link" type="button" @click="toggleShelfMenu()"><Plus :size="11" />{{ t('shelfAdd') }}</button>
                <button class="gear" type="button" :title="t('dashCardSettingsTitle')" :aria-label="t('dashCardSettingsTitle')"
                        @click.stop="openCardSettings('shelf')"><Settings2 :size="12" /></button>
              </div>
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
              <div id="qd-shelf-drop" data-file-drop-target class="body"
                   :class="{ over: shelfDragOver }"
                   @dragenter="onShelfDrag" @dragover="onShelfDrag" @dragleave="onShelfLeave" @drop="onShelfLeave">
                <div v-if="!shelfItems.length" class="empty">{{ t('shelfEmpty') }}</div>
                <template v-else>
                  <div v-for="b in shelfItems" :key="b.id" class="qrow sh-row" role="button" tabindex="0"
                       :title="b.path" @click="openShelfItem(b)" @keydown.enter.prevent="openShelfItem(b)">
                    <span class="q-ic"><component :is="b.kind === 'dir' ? Folder : File" :size="11" /></span>
                    <span class="q-meta">
                      <span class="q-name">{{ b.name }}</span>
                      <span class="q-sub">{{ b.exists ? b.path : t('shelfMissing') }}</span>
                    </span>
                    <button class="q-btn" type="button" :title="t('shelfReveal')" @click.stop="revealShelfItem(b)">
                      <FolderOpen :size="11" />
                    </button>
                    <button class="q-btn del" type="button" :title="t('shelfRemove')" @click.stop="removeShelfItem(b)">
                      <Trash2 :size="11" />
                    </button>
                  </div>
                </template>
              </div>
            </section>

            <!-- 脚本任务 -->
            <section
              v-if="cardVisible('scripts')" class="w"
              :class="[cardSizeClass('scripts'), { picked: picked === 'scripts', flash: flashIds.includes('scripts') }]"
              data-id="scripts" :data-size="sizeBadge('scripts')" :style="cardStyle('scripts')">
              <div class="head">
                <span class="chip-ic v"><component :is="cardIcon('scripts')" :size="12" /></span>
                <span class="title">{{ cardTitle('scripts') }}</span>
                <span v-if="scripts.length" class="badge">{{ scripts.length }}</span>
                <button class="link" type="button" @click="quickNewScript()"><Plus :size="11" />{{ t('dashQuickNewScript') }}</button>
                <button class="gear" type="button" :title="t('dashCardSettingsTitle')" :aria-label="t('dashCardSettingsTitle')"
                        @click.stop="openCardSettings('scripts')"><Settings2 :size="12" /></button>
              </div>
              <div class="body">
                <div v-if="!scriptList.length" class="empty">{{ t('dash_scripts_empty') }}</div>
                <template v-else>
                  <button v-for="x in scriptList" :key="x.id" class="qrow" type="button" :title="x.name"
                          @click="openScriptCard(x.id)">
                    <span class="q-dot" :class="scriptDot(x.lastStatus) === 'up' ? 'ok' : (x.lastStatus ? 'fail' : 'never')"></span>
                    <span class="q-t">{{ x.name }}</span>
                    <span class="scr-tag">{{ langTag(x.lang) }}</span>
                    <span class="q-s">{{ lastRunText(x.lastRun) }}</span>
                  </button>
                </template>
              </div>
            </section>

            <!-- 邮件验证码 -->
            <section
              v-if="cardVisible('mail')" class="w"
              :class="[cardSizeClass('mail'), { picked: picked === 'mail', flash: flashIds.includes('mail') }]"
              data-id="mail" :data-size="sizeBadge('mail')" :style="cardStyle('mail')">
              <div class="head">
                <span class="chip-ic a"><component :is="cardIcon('mail')" :size="12" /></span>
                <span class="title">{{ cardTitle('mail') }}</span>
                <span v-if="mailEnabled && mailCodes.length" class="badge">{{ mailCodes.length }}</span>
                <button class="link" type="button" :disabled="mailBusy" @click="refreshMailCodes()">
                  <RefreshCw :size="11" :class="{ spin: mailBusy }" />{{ t('dash_refresh') }}
                </button>
                <button class="gear" type="button" :title="t('dashCardSettingsTitle')" :aria-label="t('dashCardSettingsTitle')"
                        @click.stop="openCardSettings('mail')"><Settings2 :size="12" /></button>
              </div>
              <div class="body">
                <div v-if="!mailEnabled" class="empty">
                  {{ t('mailDisabled') }}
                  <button class="qc-link" type="button" @click="openMailSettings()">{{ t('mailSetup') }}</button>
                </div>
                <div v-else-if="mailError" class="empty">
                  {{ mailError }}<button class="qc-link" type="button" @click="refreshMailCodes()">{{ t('mailRetry') }}</button>
                </div>
                <div v-else-if="!mailCodes.length" class="empty">
                  <template v-if="mailCfg.lastErr">
                    {{ t('mailSyncError', { error: mailCfg.lastErr }) }}
                    <button class="qc-link" type="button" @click="refreshMailCodes()">{{ t('mailRetry') }}</button>
                  </template>
                  <template v-else>{{ t('mailEmpty') }}</template>
                </div>
                <template v-else>
                  <div v-for="m in mailCodes" :key="m.id" class="qrow ml-row" role="button" tabindex="0"
                       :title="m.subject" @click="openMailDetail(m)" @keydown.enter.prevent="openMailDetail(m)">
                    <span v-if="isSecurityMail(m)" class="ml-warn"><ShieldAlert :size="10" />{{ t('mailSecurityTag') }}</span>
                    <span v-else class="ml-code">{{ m.code }}</span>
                    <span class="q-meta">
                      <span class="q-name">{{ isSecurityMail(m) ? mailKindText(m.kind) : (m.from || m.account) }}</span>
                      <span class="q-sub">{{ m.subject }} · {{ mailTimeText(m.received) }}</span>
                    </span>
                    <button v-if="!isSecurityMail(m) && m.code" class="q-btn" type="button" :title="t('dashQuickCopyCode')"
                            @click.stop="copyCode(m)"><Copy :size="11" /></button>
                    <button class="q-btn del" type="button" :title="t('mailDismiss')" @click.stop="dismissCode(m.id)">
                      <X :size="11" />
                    </button>
                  </div>
                </template>
              </div>
            </section>

            <!-- 端口占用 -->
            <section
              v-if="cardVisible('ports')" class="w"
              :class="[cardSizeClass('ports'), { picked: picked === 'ports', flash: flashIds.includes('ports') }]"
              data-id="ports" :data-size="sizeBadge('ports')" :style="cardStyle('ports')">
              <div class="head">
                <span class="chip-ic o"><component :is="cardIcon('ports')" :size="12" /></span>
                <span class="title">{{ cardTitle('ports') }}</span>
                <span v-if="portList.length" class="badge">{{ portList.length }}</span>
                <button class="link" type="button" @click="go('environments', 'ports')">{{ t('dash_view_all') }} ›</button>
                <button class="gear" type="button" :title="t('dashCardSettingsTitle')" :aria-label="t('dashCardSettingsTitle')"
                        @click.stop="openCardSettings('ports')"><Settings2 :size="12" /></button>
              </div>
              <div class="body">
                <div v-if="failed.port" class="empty">
                  {{ t('dash_load_failed') }}<button class="qc-link" type="button" @click="loadSnapshot()">{{ t('retry') }}</button>
                </div>
                <div v-else-if="!portList.length" class="empty">{{ t('dash_ports_empty') }}</div>
                <template v-else>
                  <button v-for="p in portList" :key="`${p.protocol}-${p.port}`" class="qrow" type="button"
                          :title="p.path" @click="go('environments', 'ports')">
                    <span class="pt-no">{{ p.port }}</span>
                    <span class="pt-proc">{{ p.process || t('dash_unknown_proc') }}</span>
                    <span v-if="p.self" class="pt-self">{{ t('dash_self') }}</span>
                  </button>
                </template>
              </div>
            </section>

            <!-- 常驻服务 -->
            <section
              v-if="cardVisible('resident')" class="w"
              :class="[cardSizeClass('resident'), { picked: picked === 'resident', flash: flashIds.includes('resident') }]"
              data-id="resident" :data-size="sizeBadge('resident')" :style="cardStyle('resident')">
              <div class="head">
                <span class="chip-ic g"><component :is="cardIcon('resident')" :size="12" /></span>
                <span class="title">{{ cardTitle('resident') }}</span>
                <span v-if="residentServices.length" class="badge">{{ residentServices.length }}</span>
                <button class="link" type="button" @click="go('environments')">{{ t('dash_view_all') }} ›</button>
                <button class="gear" type="button" :title="t('dashCardSettingsTitle')" :aria-label="t('dashCardSettingsTitle')"
                        @click.stop="openCardSettings('resident')"><Settings2 :size="12" /></button>
              </div>
              <div class="body">
                <div v-if="failed.env" class="empty">
                  {{ t('dash_load_failed') }}<button class="qc-link" type="button" @click="loadSnapshot()">{{ t('retry') }}</button>
                </div>
                <div v-else-if="!residentServices.length" class="empty">{{ t('dash_env_empty') }}</div>
                <template v-else>
                  <button v-for="r in residentServices" :key="r.id" class="qrow" type="button"
                          @click="go(r.page, r.target)">
                    <span class="q-dot ok"></span>
                    <span class="q-t">{{ r.name }}</span>
                    <span class="q-s">{{ r.meta }}</span>
                  </button>
                </template>
              </div>
            </section>

            <!-- Git 仓库 -->
            <section
              v-if="cardVisible('git')" class="w"
              :class="[cardSizeClass('git'), { picked: picked === 'git', flash: flashIds.includes('git') }]"
              data-id="git" :data-size="sizeBadge('git')" :style="cardStyle('git')">
              <div class="head">
                <span class="chip-ic b"><component :is="cardIcon('git')" :size="12" /></span>
                <span class="title">{{ cardTitle('git') }}</span>
                <span v-if="gitBusyCount" class="badge bad">{{ t('dash_git_dirty', { n: gitBusyCount }) }}</span>
                <button class="link" type="button" @click="go('git')">{{ t('dash_view_all') }} ›</button>
                <button class="gear" type="button" :title="t('dashCardSettingsTitle')" :aria-label="t('dashCardSettingsTitle')"
                        @click.stop="openCardSettings('git')"><Settings2 :size="12" /></button>
              </div>
              <div class="body">
                <div v-if="failed.git" class="empty">
                  {{ t('dash_load_failed') }}<button class="qc-link" type="button" @click="loadSnapshot()">{{ t('retry') }}</button>
                </div>
                <div v-else-if="!gitList.length" class="empty">{{ t('dash_git_empty') }}</div>
                <template v-else>
                  <button v-for="r in gitList" :key="r.path" class="qrow" type="button" :title="r.error || r.path"
                          @click="go('git', r.path)">
                    <span class="q-ic"><FolderGit2 :size="11" /></span>
                    <span class="q-t">{{ r.name }}</span>
                    <span v-if="r.changes" class="git-chg">{{ t('git_changes', { n: r.changes }) }}</span>
                    <span v-if="r.ahead" class="git-ab">↑{{ r.ahead }}</span>
                    <span v-if="r.behind" class="git-ab d">↓{{ r.behind }}</span>
                    <span v-if="!r.changes && !r.ahead && !r.behind && !r.error" class="git-ok"><Check :size="12" /></span>
                    <span v-if="r.error" class="q-dot fail"></span>
                    <span v-if="r.branch" class="git-br">{{ r.branch }}</span>
                  </button>
                </template>
              </div>
            </section>

            <!-- AI 用量 -->
            <section
              v-if="cardVisible('ai')" class="w"
              :class="[cardSizeClass('ai'), { picked: picked === 'ai', flash: flashIds.includes('ai') }]"
              data-id="ai" :data-size="sizeBadge('ai')" :style="cardStyle('ai')">
              <div class="head">
                <span class="chip-ic v"><component :is="cardIcon('ai')" :size="12" /></span>
                <span class="title">{{ cardTitle('ai') }}</span>
                <button class="link" type="button" @click="emit('open-settings', 'ai:usage')">{{ t('dash_view_all') }} ›</button>
                <button class="gear" type="button" :title="t('dashCardSettingsTitle')" :aria-label="t('dashCardSettingsTitle')"
                        @click.stop="openCardSettings('ai')"><Settings2 :size="12" /></button>
              </div>
              <div class="body">
                <div v-if="aiUsageFailed" class="empty">{{ t('dash_load_failed') }}</div>
                <div v-else-if="!aiConfigured || !aiWeekCalls" class="empty">{{ t('dash_ai_empty') }}</div>
                <div v-else class="ai-body">
                  <div class="ai-side">
                    <div class="ai-stat">
                      <span class="ai-label">{{ t('dash_ai_today') }}</span>
                      <span class="ai-num">¥{{ moneyText(aiToday?.estimatedCost ?? 0) }}</span>
                      <span class="ai-sub">{{ t('dash_ai_calls', { calls: aiTodayCalls, tokens: tokensText(aiTodayTokens) }) }}</span>
                    </div>
                    <div class="ai-stat">
                      <span class="ai-label">{{ t('dash_ai_window', { n: AI_USAGE_DAYS }) }}</span>
                      <span class="ai-num">¥{{ moneyText(aiWeekCost) }}</span>
                      <span class="ai-sub">{{ t('dash_ai_week_calls', { n: aiWeekCalls }) }}</span>
                    </div>
                  </div>
                  <div class="ai-chart">
                    <!-- 柱高是运行时计算值（占卡片高度百分比），允许 inline style（R7 例外） -->
                    <div class="ai-bars">
                      <span v-for="d in aiChart.items" :key="d.key" class="ai-bar" :class="{ zero: !d.tokens }"
                            :title="`${d.key} · ¥${d.cost.toFixed(2)}`"><i :style="{ height: aiBarPct(d.tokens) }"></i></span>
                    </div>
                    <ul class="ai-models">
                      <li v-for="m in aiTopModels" :key="m.name" class="ai-model">
                        <span :title="m.name">{{ m.name }}</span><b>{{ m.pct }}%</b>
                      </li>
                    </ul>
                  </div>
                </div>
              </div>
            </section>

            <!-- 本周复盘 -->
            <section
              v-if="cardVisible('review')" class="w"
              :class="[cardSizeClass('review'), { picked: picked === 'review', flash: flashIds.includes('review') }]"
              data-id="review" :data-size="sizeBadge('review')" :style="cardStyle('review')">
              <div class="head">
                <span class="chip-ic a"><component :is="cardIcon('review')" :size="12" /></span>
                <span class="title">{{ cardTitle('review') }}</span>
                <button v-if="review" class="link" type="button" @click="reviewOpen = true">{{ t('reviewOpen') }} ›</button>
                <button class="gear" type="button" :title="t('dashCardSettingsTitle')" :aria-label="t('dashCardSettingsTitle')"
                        @click.stop="openCardSettings('review')"><Settings2 :size="12" /></button>
              </div>
              <div class="body">
                <div v-if="reviewFailed" class="empty">
                  {{ t('dash_load_failed') }}<button class="qc-link" type="button" @click="loadDigest()">{{ t('retry') }}</button>
                </div>
                <div v-else-if="!review" class="empty">{{ t('reviewLoading') }}</div>
                <template v-else>
                  <div class="rv-grid" role="button" tabindex="0" @click="reviewOpen = true" @keydown.enter.prevent="reviewOpen = true">
                    <div class="rv-cell">
                      <span class="rv-k">{{ t('reviewStatTodosDone') }}</span>
                      <span class="rv-v">{{ review.todosDone }}</span>
                    </div>
                    <div class="rv-cell">
                      <span class="rv-k">{{ t('reviewStatFocus') }}</span>
                      <span class="rv-v">{{ review.focusMinutes }}<em>{{ t('reviewUnitMinute') }}</em></span>
                    </div>
                    <div class="rv-cell">
                      <span class="rv-k">{{ t('reviewStatAI') }}</span>
                      <span class="rv-v">¥{{ review.aiCost.toFixed(2) }}</span>
                    </div>
                    <div class="rv-cell">
                      <span class="rv-k">{{ t('reviewStatContent') }}</span>
                      <span class="rv-v">{{ review.feedNew + review.notesNew + review.linksNew }}</span>
                    </div>
                  </div>
                  <div class="rv-foot">{{ t('reviewCardFoot', { from: review.from, to: review.to }) }}</div>
                </template>
              </div>
            </section>

            <!-- 书签卡（读书签页数据，按场景/集合分组） -->
            <section
              v-if="cardVisible('launchpad')" class="w"
              :class="[cardSizeClass('launchpad'), { picked: picked === 'launchpad', flash: flashIds.includes('launchpad') }]"
              data-id="launchpad" :data-size="sizeBadge('launchpad')" :style="cardStyle('launchpad')">
              <div class="head">
                <span class="chip-ic c"><component :is="cardIcon('launchpad')" :size="12" /></span>
                <span class="title">{{ cardTitle('launchpad') }}</span>
                <span class="lp-gtabs" role="tablist">
                  <button v-for="f in lpFilterTabs" :key="f[0]" class="lp-gtab" type="button"
                          :class="{ on: (wState.lp.group || 'all') === f[0] }" @click="wState.lp.group = f[0]">{{ f[0] === 'all' ? t(f[1]) : f[1] }}</button>
                </span>
                <button class="link" type="button" @click="openLpSettings()">{{ t('dashwLpSettings') }}</button>
                <button class="gear" type="button" :title="t('dashCardSettingsTitle')" :aria-label="t('dashCardSettingsTitle')"
                        @click.stop="openCardSettings('launchpad')"><Settings2 :size="12" /></button>
              </div>
              <div class="body">
                <template v-if="wLpVisible.length">
                  <div class="lp-grid" :class="{ 'no-name': !wState.lp.showName }">
                    <button v-for="b in lpShown.items" :key="b.id" class="lp-tile" type="button"
                            :title="b.name + ' · ' + b.url" @click="openLpUrl(b.url)">
                      <span class="lp-ico" :class="b.cls">
                        <img v-if="b.icon" :src="b.icon" class="lp-fav" :alt="b.name" />
                        <template v-else>{{ b.letter }}</template>
                      </span>
                      <span v-if="wState.lp.showName" class="lp-name">{{ b.name }}</span>
                    </button>
                    <button v-if="lpShown.more" class="lp-tile" type="button" :title="t('dashwLpAllTitle')"
                            @click="lpAllOpen = true">
                      <span class="lp-ico lp-more-ico">+{{ lpShown.hidden }}</span>
                      <span v-if="wState.lp.showName" class="lp-name">{{ t('dashwLpMore') }}</span>
                    </button>
                  </div>
                </template>
                <div v-else class="empty">{{ (wState.lp.group || 'all') === 'all' ? t('dashwLpEmpty') : t('dashwLpEmptyGroup', { name: wState.lp.group }) }}</div>
              </div>
            </section>

            <!-- 换算器 -->
            <section
              v-if="cardVisible('conv')" class="w"
              :class="[cardSizeClass('conv'), { picked: picked === 'conv', flash: flashIds.includes('conv') }]"
              data-id="conv" :data-size="sizeBadge('conv')" :style="cardStyle('conv')">
              <div class="head">
                <span class="chip-ic b"><component :is="cardIcon('conv')" :size="12" /></span>
                <span class="title">{{ cardTitle('conv') }}</span>
                <button class="link" type="button" @click="dw.clearConv()">{{ t('dashwConvClear') }}</button>
                <button class="gear" type="button" :title="t('dashCardSettingsTitle')" :aria-label="t('dashCardSettingsTitle')"
                        @click.stop="openCardSettings('conv')"><Settings2 :size="12" /></button>
              </div>
              <div class="body">
                <div class="cv-cats">
                  <button v-for="k in convCatKeys" :key="k" class="cv-cat" type="button"
                          :class="{ on: wState.conv.cat === k }" @click="dw.setConvCat(k)">{{ t(CONV_CATS[k].labelKey) }}</button>
                </div>
                <div class="cv-row">
                  <input v-model="wState.conv.val" class="input cv-val" inputmode="decimal" maxlength="16"
                         :placeholder="t('dashwConvInputPh')" autocomplete="off" />
                  <select v-model="wState.conv.from" class="select cv-unit" :aria-label="t('dashwConvSwap')">
                    <option v-for="k in convUnitKeys" :key="k" :value="k">{{ dw.convUnitName(k) }}</option>
                  </select>
                </div>
                <div class="cv-mid">
                  <span class="cv-line"></span>
                  <button class="cv-swap" type="button" :title="t('dashwConvSwap')" :aria-label="t('dashwConvSwap')"
                          @click="dw.swapConv()"><RefreshCw :size="12" /></button>
                  <span class="cv-line"></span>
                </div>
                <div class="cv-row">
                  <span class="cv-out">{{ convOutText }}</span>
                  <select v-model="wState.conv.to" class="select cv-unit" :aria-label="t('dashwConvSwap')">
                    <option v-for="k in convUnitKeys" :key="k" :value="k">{{ dw.convUnitName(k) }}</option>
                  </select>
                </div>
                <div class="cv-eq">{{ convEq }}</div>
              </div>
            </section>

            <!-- 电子木鱼 -->
            <section
              v-if="cardVisible('muyu')" class="w"
              :class="[cardSizeClass('muyu'), { picked: picked === 'muyu', flash: flashIds.includes('muyu') }]"
              data-id="muyu" :data-size="sizeBadge('muyu')" :style="cardStyle('muyu')">
              <div class="head">
                <span class="chip-ic o"><component :is="cardIcon('muyu')" :size="12" /></span>
                <span class="title">{{ cardTitle('muyu') }}</span>
                <button class="link" type="button" @click="dw.resetMuyu()">{{ t('dashwMuyuReset') }}</button>
                <button class="gear" type="button" :title="t('dashCardSettingsTitle')" :aria-label="t('dashCardSettingsTitle')"
                        @click.stop="openCardSettings('muyu')"><Settings2 :size="12" /></button>
              </div>
              <div class="body muyu-body">
                <div class="muyu-stage">
                  <button class="muyu-btn" type="button" :class="{ hit: muyuHit }" :aria-label="t('dashwMuyuMerit', { n: wState.muyu.merit })"
                          @pointerdown="onMuyuHit" @keydown.enter.prevent="onMuyuHit" @keydown.space.prevent="onMuyuHit">
                    <MuyuArt :hit="muyuHit" />
                    <span v-for="id in muyuBursts" :key="id" class="muyu-ripple go" aria-hidden="true"></span>
                  </button>
                  <span v-for="id in muyuBursts" :key="id" class="muyu-pop go" aria-hidden="true">+1</span>
                </div>
                <div class="muyu-side">
                  <div class="muyu-count">
                    <span>{{ t('dashwMuyuMeritLabel') }}</span><b :class="{ bump: muyuHit }">{{ wState.muyu.merit }}</b>
                  </div>
                  <div class="muyu-tip">{{ t('dashwMuyuTip') }}</div>
                </div>
              </div>
            </section>

            <!-- 今天吃什么 -->
            <section
              v-if="cardVisible('eats')" class="w"
              :class="[cardSizeClass('eats'), { picked: picked === 'eats', flash: flashIds.includes('eats') }]"
              data-id="eats" :data-size="sizeBadge('eats')" :style="cardStyle('eats')">
              <div class="head">
                <span class="chip-ic r"><component :is="cardIcon('eats')" :size="12" /></span>
                <span class="title">{{ cardTitle('eats') }}</span>
                <button class="link" type="button" @click="eatsModalOpen = true">{{ t('dashwEatsMenu') }}</button>
                <button class="gear" type="button" :title="t('dashCardSettingsTitle')" :aria-label="t('dashCardSettingsTitle')"
                        @click.stop="openCardSettings('eats')"><Settings2 :size="12" /></button>
              </div>
              <div class="body eats-body">
                <template v-if="wState.eats.items.length">
                  <div class="eats-plate"><Utensils :size="24" /></div>
                  <div class="eats-side">
                    <div :key="eatsKey" class="eats-name swap">{{ eatsCur }}</div>
                    <div class="eats-sub">{{ t('dashwEatsSub') }}</div>
                    <button class="btn btn-primary eats-btn" type="button" @click="onEatsRoll()">{{ t('dashwEatsRoll') }}</button>
                  </div>
                </template>
                <div v-else class="eats-side">
                  <div class="eats-empty">{{ t('dashwEatsEmpty') }}</div>
                  <button class="btn btn-primary eats-btn" type="button" @click="eatsModalOpen = true">{{ t('dashwEatsMenu') }}</button>
                </div>
              </div>
            </section>

            <!-- 每日一言 -->
            <section
              v-if="cardVisible('quote')" class="w"
              :class="[cardSizeClass('quote'), { picked: picked === 'quote', flash: flashIds.includes('quote') }]"
              data-id="quote" :data-size="sizeBadge('quote')" :style="cardStyle('quote')">
              <div class="head">
                <span class="chip-ic a"><component :is="cardIcon('quote')" :size="12" /></span>
                <span class="title">{{ cardTitle('quote') }}</span>
                <button class="link" type="button" @click="onQuoteNext()">{{ t('dashwQuoteNext') }}</button>
                <button class="gear" type="button" :title="t('dashCardSettingsTitle')" :aria-label="t('dashCardSettingsTitle')"
                        @click.stop="openCardSettings('quote')"><Settings2 :size="12" /></button>
              </div>
              <div class="body">
                <div class="quote-wrap">
                  <span class="quote-mark" aria-hidden="true">“</span>
                  <div :key="quoteKey" class="quote-text swap">{{ wQuote.t }}</div>
                  <div class="quote-from">— {{ wQuote.f }}</div>
                </div>
                <div v-if="wQuote.demo" class="hot-demo-line">{{ t('dashwHotDemo') }}</div>
              </div>
            </section>

            <!-- 下一个假期 -->
            <section
              v-if="cardVisible('holiday')" class="w"
              :class="[cardSizeClass('holiday'), { picked: picked === 'holiday', flash: flashIds.includes('holiday') }]"
              data-id="holiday" :data-size="sizeBadge('holiday')" :style="cardStyle('holiday')">
              <div class="head">
                <span class="chip-ic v"><component :is="cardIcon('holiday')" :size="12" /></span>
                <span class="title">{{ cardTitle('holiday') }}</span>
                <button class="gear" type="button" :title="t('dashCardSettingsTitle')" :aria-label="t('dashCardSettingsTitle')"
                        @click.stop="openCardSettings('holiday')"><Settings2 :size="12" /></button>
              </div>
              <div class="body">
                <template v-if="wHoliday">
                  <div class="hol-hero">
                    <template v-if="wHoliday.inProgress">
                      <div class="hol-kicker">{{ t('dashwHolidayInProgress') }} · <b>{{ wHoliday.name }}</b></div>
                      <div class="hol-days"><b>{{ t('dashwHolidayLeft', { n: wHoliday.left }) }}</b></div>
                      <div class="hol-sub">{{ wHoliday.rangeText }}</div>
                    </template>
                    <template v-else>
                      <div class="hol-kicker">{{ t('dashwHolidayDistance', { name: wHoliday.name }) }}</div>
                      <div class="hol-days"><b>{{ wHoliday.startIn }}</b><span>{{ t('dashwDayUnit') }}</span></div>
                      <div class="hol-sub">{{ wHoliday.rangeText }}</div>
                    </template>
                  </div>
                  <div v-if="wHoliday.more.length" class="hol-list">
                    <button v-for="h in wHoliday.more" :key="h.name" class="hol-row" type="button">
                      <span class="hol-rn">{{ h.name }}</span>
                      <span class="hol-rdate">{{ h.date }}</span>
                      <span class="hol-rdays">{{ t('dashwCdDays', { n: h.days }) }}</span>
                    </button>
                  </div>
                </template>
                <div v-else class="empty">{{ t('dashwHolidayEmpty') }}</div>
                <div v-if="wHolidayDemo" class="hot-demo-line">{{ t('dashwHotDemo') }}</div>
              </div>
            </section>

            <!-- 纪念日 -->
            <section
              v-if="cardVisible('anniv')" class="w"
              :class="[cardSizeClass('anniv'), { picked: picked === 'anniv', flash: flashIds.includes('anniv') }]"
              data-id="anniv" :data-size="sizeBadge('anniv')" :style="cardStyle('anniv')">
              <div class="head">
                <span class="chip-ic r"><component :is="cardIcon('anniv')" :size="12" /></span>
                <span class="title">{{ cardTitle('anniv') }}</span>
                <span v-if="wState.anniv.items.length" class="badge">{{ wState.anniv.items.length }}</span>
                <button class="link" type="button" @click="openAnnivManage()">{{ t('dashwAnnivManage') }}</button>
                <button class="gear" type="button" :title="t('dashCardSettingsTitle')" :aria-label="t('dashCardSettingsTitle')"
                        @click.stop="openCardSettings('anniv')"><Settings2 :size="12" /></button>
              </div>
              <div class="body">
                <div v-if="!wState.anniv.items.length" class="empty">{{ t('dashwAnnivEmpty') }}</div>
                <div v-else class="an-list">
                  <div v-for="a in wState.anniv.items" :key="a.id" class="an-item"
                       :class="{ soon: annivInfo(a).soon && !annivInfo(a).today, today: annivInfo(a).today }">
                    <div class="an-top">
                      <span class="an-name">{{ a.name }}</span>
                      <span class="an-date">{{ a.date.slice(5) }} · {{ a.date.slice(0, 4) }}</span>
                    </div>
                    <div class="an-mid">
                      <b class="an-days">{{ annivInfo(a).big }}</b>
                      <span class="an-sub">{{ annivInfo(a).sub }}</span>
                    </div>
                  </div>
                </div>
              </div>
            </section>

            <!-- 今日诗词 -->
            <section
              v-if="cardVisible('poem')" class="w"
              :class="[cardSizeClass('poem'), { picked: picked === 'poem', flash: flashIds.includes('poem') }]"
              data-id="poem" :data-size="sizeBadge('poem')" :style="cardStyle('poem')">
              <div class="head">
                <span class="chip-ic c"><component :is="cardIcon('poem')" :size="12" /></span>
                <span class="title">{{ cardTitle('poem') }}</span>
                <button class="link" type="button" @click="onPoemNext()">{{ t('dashwPoemNext') }}</button>
                <button class="gear" type="button" :title="t('dashCardSettingsTitle')" :aria-label="t('dashCardSettingsTitle')"
                        @click.stop="openCardSettings('poem')"><Settings2 :size="12" /></button>
              </div>
              <div class="body">
                <div class="pm-wrap">
                  <div class="pm-title">{{ wPoem.title }}</div>
                  <div class="pm-author">{{ wPoem.author }}</div>
                  <div :key="poemKey" class="pm-lines swap">
                    <span v-for="l in wPoem.lines" :key="l">{{ l }}</span>
                  </div>
                </div>
                <div v-if="wPoem.demo" class="hot-demo-line">{{ t('dashwHotDemo') }}</div>
              </div>
            </section>

            <!-- 番茄钟 -->
            <section
              v-if="cardVisible('pomodoro')" class="w"
              :class="[cardSizeClass('pomodoro'), { picked: picked === 'pomodoro', flash: flashIds.includes('pomodoro') }]"
              data-id="pomodoro" :data-size="sizeBadge('pomodoro')" :style="cardStyle('pomodoro')">
              <div class="head">
                <span class="chip-ic r"><component :is="cardIcon('pomodoro')" :size="12" /></span>
                <span class="title">{{ cardTitle('pomodoro') }}</span>
                <span class="badge">{{ t('dashwPomoToday', { n: pomoStat.done }) }}</span>
                <button class="gear" type="button" :title="t('dashCardSettingsTitle')" :aria-label="t('dashCardSettingsTitle')"
                        @click.stop="openCardSettings('pomodoro')"><Settings2 :size="12" /></button>
              </div>
              <div class="body pomo-body">
                <div class="pomo-modes">
                  <button v-for="m in POMO_MODES" :key="m" class="pomo-mode" type="button"
                          :class="{ on: pomoMode === m }" @click="setPomoMode(m)">
                    {{ t(POMO_MODE_KEYS[m]) }}
                  </button>
                </div>
                <div class="pomo-clock">{{ pomoClock }}</div>
                <div class="pomo-bar"><i :style="{ width: pomoPercent + '%' }" /></div>
                <div class="pomo-acts">
                  <button class="btn btn-primary sm" type="button" @click="togglePomo()">
                    <Pause v-if="pomoRunning" :size="11" /><Play v-else :size="11" />
                    {{ pomoRunning ? t('dashwPomoPause') : t('dashwPomoStart') }}
                  </button>
                  <button class="btn sm" type="button" :title="t('dashwPomoReset')" @click="resetPomo()"><RotateCcw :size="11" /></button>
                </div>
              </div>
            </section>

            <!-- 世界时钟 -->
            <section
              v-if="cardVisible('worldclock')" class="w"
              :class="[cardSizeClass('worldclock'), { picked: picked === 'worldclock', flash: flashIds.includes('worldclock') }]"
              data-id="worldclock" :data-size="sizeBadge('worldclock')" :style="cardStyle('worldclock')">
              <div class="head">
                <span class="chip-ic c"><component :is="cardIcon('worldclock')" :size="12" /></span>
                <span class="title">{{ cardTitle('worldclock') }}</span>
                <button class="gear" type="button" :title="t('dashCardSettingsTitle')" :aria-label="t('dashCardSettingsTitle')"
                        @click.stop="openCardSettings('worldclock')"><Settings2 :size="12" /></button>
              </div>
              <div class="body wc-body">
                <div v-for="r in worldRows" :key="r.label" class="wc-row">
                  <span class="wc-zone"><i class="wc-dot" :class="{ day: r.day }" />{{ r.label }}</span>
                  <span class="wc-time">{{ r.text }}</span>
                </div>
              </div>
            </section>

            <!-- 每日英语 -->
            <section
              v-if="cardVisible('english')" class="w"
              :class="[cardSizeClass('english'), { picked: picked === 'english', flash: flashIds.includes('english') }]"
              data-id="english" :data-size="sizeBadge('english')" :style="cardStyle('english')">
              <div class="head">
                <span class="chip-ic a"><component :is="cardIcon('english')" :size="12" /></span>
                <span class="title">{{ cardTitle('english') }}</span>
                <button class="link" type="button" @click="onEnglishNext()">{{ t('dashwEnglishNext') }}</button>
                <button class="gear" type="button" :title="t('dashCardSettingsTitle')" :aria-label="t('dashCardSettingsTitle')"
                        @click.stop="openCardSettings('english')"><Settings2 :size="12" /></button>
              </div>
              <div class="body">
                <div :key="engKey" class="en-wrap swap">
                  <div class="en-sentence">{{ engCur.en }}</div>
                  <div class="en-zh">{{ engCur.zh }}</div>
                </div>
              </div>
            </section>

            <!-- 日历 -->
            <section
              v-if="cardVisible('calendar')" class="w"
              :class="[cardSizeClass('calendar'), { picked: picked === 'calendar', flash: flashIds.includes('calendar') }]"
              data-id="calendar" :data-size="sizeBadge('calendar')" :style="cardStyle('calendar')">
              <div class="head">
                <span class="chip-ic b"><component :is="cardIcon('calendar')" :size="12" /></span>
                <span class="title">{{ cardTitle('calendar') }}</span>
                <span class="cal-ctl">
                  <button class="cal-nav" type="button" :title="t('dashwCalPrev')" :aria-label="t('dashwCalPrev')"
                          @click="calMove(-1)">‹</button>
                  <span class="cal-ym">{{ wCalTitle }}</span>
                  <button class="cal-nav" type="button" :title="t('dashwCalNext')" :aria-label="t('dashwCalNext')"
                          @click="calMove(1)">›</button>
                  <button class="cal-nav cal-now" type="button" :title="t('dashwCalToday')" :aria-label="t('dashwCalToday')"
                          @click="onCalBackToday()"><CircleDot :size="11" /></button>
                </span>
                <button class="gear" type="button" :title="t('dashCardSettingsTitle')" :aria-label="t('dashCardSettingsTitle')"
                        @click.stop="openCardSettings('calendar')"><Settings2 :size="12" /></button>
              </div>
              <div class="body">
                <div class="cal-wk">
                  <span v-for="(w, i) in wCalWeekHead" :key="i">{{ w }}</span>
                </div>
                <div class="cal-grid">
                  <button v-for="c in calRich" :key="c.key" class="cal-d" type="button"
                          :class="{ out: c.out, today: c.today, wk: c.wk, sel: c.date === calSel }"
                          :title="c.date + (c.sub ? ' · ' + c.sub : '')"
                          @click="onCalDay(c)">
                    <b>{{ c.day }}</b>
                    <i v-if="c.sub" :class="{ fest: c.fest }">{{ c.sub }}</i>
                  </button>
                </div>
                <div class="cal-detail">
                  <div class="cal-dt-head">
                    <span class="cal-dt-date">{{ calDetail.md }} {{ calDetail.weekday }}</span>
                    <span v-if="calDetail.term" class="cal-dt-term">{{ calDetail.term }}</span>
                    <span v-if="calDetail.festivals" class="cal-dt-fest">{{ calDetail.festivals }}</span>
                  </div>
                  <div class="cal-dt-lunar">{{ calDetail.lunarLine }}</div>
                  <div class="cal-dt-yiji">
                    <span class="cal-yi"><em>{{ t('daybarYi') }}</em>{{ calDetail.yi }}<i v-if="calDetail.yiRest">{{ t('daybarYiJiMore', { n: calDetail.yiRest }) }}</i></span>
                    <span class="cal-ji"><em>{{ t('daybarJi') }}</em>{{ calDetail.ji }}<i v-if="calDetail.jiRest">{{ t('daybarYiJiMore', { n: calDetail.jiRest }) }}</i></span>
                  </div>
                  <div v-if="calDetail.ganzhi" class="cal-dt-meta">
                    {{ calDetail.ganzhi }}{{ calDetail.naYin ? ' · ' + calDetail.naYin : '' }}
                    <template v-if="calDetail.zhiXing"> · {{ t('daybarYiJiZhiXing') }} {{ calDetail.zhiXing }}</template>
                    <template v-if="calDetail.chong"> · {{ t('daybarYiJiChong') }} {{ calDetail.chong }}<template v-if="calDetail.sha"> · {{ t('daybarYiJiSha', { n: calDetail.sha }) }}</template></template>
                  </div>
                  <div v-else class="cal-dt-meta cal-dt-none">{{ t('daybarYiJiEmpty') }}</div>
                </div>
              </div>
            </section>

            <!-- 热搜榜 -->
            <section
              v-if="cardVisible('hot')" class="w"
              :class="[cardSizeClass('hot'), { picked: picked === 'hot', flash: flashIds.includes('hot') }]"
              data-id="hot" :data-size="sizeBadge('hot')" :style="cardStyle('hot')">
              <div class="head">
                <span class="chip-ic o"><component :is="cardIcon('hot')" :size="12" /></span>
                <span class="title">{{ cardTitle('hot') }}</span>
                <span class="hot-srcs">
                  <button v-for="s in HOT_SOURCES" :key="s.id" class="hot-src" type="button"
                          :class="{ on: wState.hot.source === s.id }" @click="setHotSource(s.id)">{{ t(s.key) }}</button>
                </span>
                <button class="link" type="button" :disabled="wHotLoading" @click="onHotRefresh()">
                  {{ wHotLoading ? '…' : t('dashwHotRefresh') }}</button>
                <button class="gear" type="button" :title="t('dashCardSettingsTitle')" :aria-label="t('dashCardSettingsTitle')"
                        @click.stop="openCardSettings('hot')"><Settings2 :size="12" /></button>
              </div>
              <div class="body">
                <button v-for="(row, i) in wHotList" :key="i" class="hot-item" type="button"
                        :title="row.url ? row.title : t('dashwHotDemo')" @click="onHotOpen(row)">
                  <span class="hot-no" :class="{ top: i < 3 }">{{ i + 1 }}</span>
                  <span class="hot-t">{{ row.title }}</span>
                  <span v-if="row.hot" class="hot-h">{{ row.hot }}</span>
                </button>
                <!-- 演示数据提示放卡体底部：卡头已经挤着源切换/刷新/齿轮，再加角标
                     会把标题挤成「热..」；底部一行小字既不抢位又能说清楚 -->
                <div v-if="wHotDemo" class="hot-demo-line">{{ t('dashwHotDemo') }}</div>
              </div>
            </section>

            <!-- 习惯养成 -->
            <section
              v-if="cardVisible('habit')" class="w"
              :class="[cardSizeClass('habit'), { picked: picked === 'habit', flash: flashIds.includes('habit') }]"
              data-id="habit" :data-size="sizeBadge('habit')" :style="cardStyle('habit')">
              <div class="head">
                <span class="chip-ic g"><component :is="cardIcon('habit')" :size="12" /></span>
                <span class="title">{{ cardTitle('habit') }}</span>
                <span v-if="wState.habit.items.length" class="badge">{{ t('dashwHabitDoneToday', { done: wHabitDoneToday, total: wState.habit.items.length }) }}</span>
                <button class="link" type="button" @click="openHabitManage()">{{ t('dashwHabitManage') }}</button>
                <button class="gear" type="button" :title="t('dashCardSettingsTitle')" :aria-label="t('dashCardSettingsTitle')"
                        @click.stop="openCardSettings('habit')"><Settings2 :size="12" /></button>
              </div>
              <div class="body">
                <div v-if="!wState.habit.items.length" class="empty">{{ t('dashwHabitEmpty') }}</div>
                <div v-else class="hb-list">
                  <div v-for="h in wState.habit.items" :key="h.id" class="hb-row">
                    <span class="hb-name">{{ h.name }}</span>
                    <span class="hb-dots">
                      <button v-for="d in wWeekDays" :key="d.date" class="hb-dot" type="button"
                              :class="{ on: !!h.done[d.date], today: d.date === wToday, future: d.date > wToday }"
                              :title="d.date" @click="toggleHabit(h, d.date)">{{ d.label }}</button>
                    </span>
                  </div>
                </div>
              </div>
            </section>

            <!-- 自定义 1×1 快捷方式卡：组件中心每点一次添加生成一个实例 -->
            <template v-for="sid in shortcutIds" :key="'sc-' + sid">
              <section
                v-if="cardVisible(SHORTCUT_PREFIX + sid)" class="w is-w1 is-h1 sc-card"
                :class="{ picked: picked === SHORTCUT_PREFIX + sid, flash: flashIds.includes(SHORTCUT_PREFIX + sid) }"
                :data-id="SHORTCUT_PREFIX + sid" :data-size="sizeBadge(SHORTCUT_PREFIX + sid)"
                :style="cardStyle(SHORTCUT_PREFIX + sid)">
                <button class="sc-btn" type="button" :title="shortcutDisplay(SHORTCUT_PREFIX + sid).label"
                        @click.stop="!editing && launchShortcut(SHORTCUT_PREFIX + sid)">
                  <span v-if="shortcutDisplay(SHORTCUT_PREFIX + sid).icon" class="sc-ic">
                    <img :src="shortcutDisplay(SHORTCUT_PREFIX + sid).icon" :alt="shortcutDisplay(SHORTCUT_PREFIX + sid).label" />
                  </span>
                  <Plus v-else-if="!shortcutDisplay(SHORTCUT_PREFIX + sid).configured" :size="16" />
                  <AppWindow v-else-if="shortcutDisplay(SHORTCUT_PREFIX + sid).kind === 'app'" :size="16" />
                  <Bookmark v-else-if="shortcutDisplay(SHORTCUT_PREFIX + sid).kind === 'bookmark'" :size="16" />
                  <Globe v-else :size="16" />
                  <span class="sc-label">{{ shortcutDisplay(SHORTCUT_PREFIX + sid).label }}</span>
                </button>
                <button class="gear sc-gear" type="button" :title="t('dashCardSettingsTitle')" :aria-label="t('dashCardSettingsTitle')"
                        @click.stop="openCardSettings(SHORTCUT_PREFIX + sid)"><Settings2 :size="11" /></button>
              </section>
            </template>

            <div v-if="dashLoaded && !dashPrefs.visibleCards.value.length" class="dash-empty">
              {{ t('dashwEmptyCards') }}
            </div>
          </div>
          <!-- 编辑态虚线坐标格：与 .grid 同列宽/行高/间距，只作空白格参考 -->
          <div v-if="editing" class="guide" :style="guideStyle" aria-hidden="true">
            <div v-for="i in guideRows * gridCols" :key="i" class="gcell"></div>
          </div>
          <!-- 编辑态红 X：每张卡右上角，点击移除卡片（位置运行时按卡片 rect 算，见 refreshEditDelBtns） -->
          <div v-if="editing" class="edit-del-layer">
            <button
              v-for="b in editDelBtns"
              :key="b.id"
              class="edit-del"
              type="button"
              :style="b.style"
              :title="t('dashwHideCard')"
              :aria-label="t('dashwHideCard')"
              @click.stop="removeCard(b.id)"
              @pointerdown.stop
            ><X :size="12" /></button>
          </div>
        </div>

        <!-- 卡片设置：锚在卡片旁的浮层（信息 + 尺寸档 + 隐藏），不遮正在调的卡，专属设置走各自入口 -->
        <Teleport to="body">
          <div v-if="cardSettingsOpen" ref="cardSettingsEl" class="cs-pop" :style="cardSettingsPos"
               role="dialog" :aria-label="cardSettingsTitle" @click.stop @pointerdown.stop>
          <div class="cs-pop-head">
            <span class="cs-pop-title">{{ cardSettingsTitle }}</span>
            <button class="db-icon-btn" type="button" :aria-label="t('dashwCancel')" @click="closeCardSettings()">
              <X :size="13" />
            </button>
          </div>
          <div class="set-info">
            <span class="wc-ico" :class="cardSettingsColor">
              <component v-if="cardSettingsIcon" :is="cardSettingsIcon" :size="14" />
            </span>
            <div class="wc-info">
              <div class="wc-name">{{ cardSettingsMeta ? t(cardSettingsMeta.titleKey) : '' }}</div>
              <div class="wc-desc">{{ cardSettingsDesc }}</div>
              <div class="wc-meta">
                {{ t(cardSettingsResizable ? 'dashwCurSizeEdit' : 'dashwCurSizeFixed', { w: cardSettingsCur[0], h: cardSettingsCur[1] }) }}
              </div>
            </div>
          </div>
          <div v-if="cardSettingsResizable" class="set-size">
            <div class="sz-hd">{{ t('dashwCardSize') }}</div>
            <div class="sz-opts">
              <button v-for="sz in cardSettingsSizes" :key="sz[0] + 'x' + sz[1]" class="sz-opt" type="button"
                      :class="{ on: sz[0] === cardSettingsCur[0] && sz[1] === cardSettingsCur[1] }"
                      @click="changeCardSize(sz[0], sz[1])">
                <span class="sz-wh">{{ sz[0] }}×{{ sz[1] }}</span>
                <span class="sz-tag">{{ sizeTag(cardSettingsId || '', sz) }}</span>
              </button>
            </div>
            <div class="sz-hint">{{ t('dashwSizeHint') }}</div>
          </div>
          <div class="set-note">
            {{ t(cardSettingsResizable ? 'dashwHideNote' : 'dashwHideNoteFixed') }}
          </div>
          <div class="cs-pop-foot">
            <template v-if="isShortcutCard(cardSettingsId)">
              <button class="qd-btn" type="button" @click="openCardOwnSettings()">{{ t('dashShortcutEdit') }}</button>
              <button class="qd-btn qd-btn-danger" type="button" @click="deleteShortcutCard(cardSettingsId!)">{{ t('dashShortcutDelete') }}</button>
            </template>
            <template v-else>
              <button v-if="cardSettingsId === 'countdown' || cardSettingsId === 'launchpad' || cardSettingsId === 'weather' || cardSettingsId === 'mail' || cardSettingsId === 'daybar'"
                      class="qd-btn" type="button" @click="openCardOwnSettings()">
                {{ cardSettingsId === 'countdown' ? t('dashwCdSettingsTitle')
                  : cardSettingsId === 'launchpad' ? t('dashwLpSettings')
                    : cardSettingsId === 'weather' ? t('dashwWeatherSettingsBtn')
                      : cardSettingsId === 'daybar' ? t('daybarSettingsTitle') : t('mailSettings') }}
              </button>
              <button class="qd-btn qd-btn-danger" type="button" @click="hideCardFromSettings()">{{ t('dashwHideCard') }}</button>
            </template>
          </div>
          </div>
        </Teleport>

        <!-- 场景预设浮层：保存 / 切换整组卡片组合，另有「上班 / 摸鱼」一键模板 -->
        <Teleport to="body">
          <div v-if="showScenePop" ref="scenePopEl" class="scene-pop" :style="scenePopPos"
               role="dialog" :aria-label="t('dashwScenes')" @click.stop @pointerdown.stop>
            <div class="cs-pop-head">
              <span class="cs-pop-title">{{ t('dashwScenes') }}</span>
              <button class="db-icon-btn" type="button" :aria-label="t('dashwCancel')" @click="closeScenePop()">
                <X :size="13" />
              </button>
            </div>
            <div class="scene-save">
              <input v-model="sceneName" class="scene-input" type="text" maxlength="24"
                     :placeholder="t('dashwSceneNamePh')" @keydown.enter="saveCurrentScene()" />
              <button class="btn btn-primary sm" type="button" @click="saveCurrentScene()">{{ t('dashwSceneSave') }}</button>
            </div>
            <div class="scene-tpls">
              <button v-for="tpl in SCENE_TEMPLATES" :key="tpl.key" class="btn sm" type="button"
                      @click="createTemplateScene(tpl.key)">{{ t('dashwSceneTpl', { name: tpl.name }) }}</button>
            </div>
            <div v-if="dashPrefs.scenes.value.length" class="scene-list">
              <div v-for="s in dashPrefs.scenes.value" :key="s.id" class="scene-row">
                <template v-if="sceneRename?.id === s.id">
                  <input v-model="sceneRename.name" class="scene-input" type="text" maxlength="24"
                         @keydown.enter="commitSceneRename()" @keydown.esc="sceneRename = null" />
                  <button class="btn sm" type="button" @click="commitSceneRename()">{{ t('dashwEditDone') }}</button>
                </template>
                <template v-else>
                  <button class="scene-name" type="button" @click="applySceneById(s.id)">{{ s.name }}</button>
                  <span class="scene-acts">
                    <button class="scene-act" type="button" :title="t('dashwSceneOverwrite')" @click="overwriteSceneById(s.id)">{{ t('dashwSceneOverwriteShort') }}</button>
                    <button class="scene-act" type="button" :title="t('dashwSceneRename')" @click="startSceneRename(s.id, s.name)">{{ t('dashwSceneRenameShort') }}</button>
                    <button class="scene-act danger" type="button" :title="t('dashwSceneDelete')" @click="deleteSceneById(s.id)">{{ t('dashwSceneDeleteShort') }}</button>
                  </span>
                </template>
              </div>
            </div>
            <div v-else class="scene-empty">{{ t('dashwSceneEmpty') }}</div>
          </div>
        </Teleport>

        <!-- 今日宜忌全量：弹框展示，卡片本身不放大、不占额外行 -->
        <QdModal v-if="showYiJiDetail" v-model="showYiJiDetail" :title="t('daybarYiJiFullTitle')" width="min(620px, 92vw)">
          <div v-if="huangli" class="yj-m">
            <div class="yj-m-meta">
              <span class="yj-m-date">{{ solarMonthYear }} {{ solarDay }} · {{ weekdayText }}</span>
              <span v-if="lunarLine" class="yj-m-lunar">{{ lunarLine }}</span>
            </div>
            <div class="yj-m-row">
              <span class="yj-label yi">{{ t('daybarYi') }}</span>
              <span class="yj-m-words">{{ huangli.yi.join(' · ') }}</span>
            </div>
            <div class="yj-m-row">
              <span class="yj-label ji">{{ t('daybarJi') }}</span>
              <span class="yj-m-words">{{ huangli.ji.join(' · ') }}</span>
            </div>
            <div class="yj-m-facts">
              <span><b>{{ t('daybarYiJiGanZhi') }}</b>{{ huangli.ganzhi }} · {{ huangli.naYin }}</span>
              <span><b>{{ t('daybarYiJiZhiXing') }}</b>{{ huangli.zhiXing }}</span>
              <span><b>{{ t('daybarYiJiChong') }}</b>{{ huangli.chong }} · {{ t('daybarYiJiSha', { n: huangli.sha }) }}</span>
              <span><b>{{ t('daybarYiJiJiShen') }}</b>{{ huangli.jiShen.join(' ') }}</span>
              <span><b>{{ t('daybarYiJiXiongSha') }}</b>{{ huangli.xiongSha.join(' ') }}</span>
              <span><b>{{ t('daybarYiJiPengZu') }}</b>{{ huangli.pengZuGan }} · {{ huangli.pengZuZhi }}</span>
            </div>
            <span class="yj-m-note">{{ t('daybarYiJiHint') }}</span>
          </div>
          <span v-else class="yj-empty">{{ t('daybarYiJiEmpty') }}</span>
        </QdModal>

        <!-- 下班倒计时设置：左预览 · 右 tab（基础设置 / 外观） -->
        <QdModal v-if="cdSettingsOpen" v-model="cdSettingsOpen" :title="t('dashwCdSettingsTitle')" width="min(940px, 94vw)">
          <div class="cs">
            <div class="cs-left">
              <div class="cs-cap">
                <span class="pill"><Clock :size="12" />{{ t('dashwCdPreview') }}</span>
              </div>
              <div class="pv">
                <div class="pvcd" :class="[
                  'skin-' + cdDraftSkin,
                  { 'has-mascot': cdDraft.mascot !== 'none' },
                  cdDraft.fontColor !== 'auto' ? 'fcol-' + cdDraft.fontColor : '',
                ]" :style="cdDraftStyle">
                  <div class="pvcd-head">
                    <span class="pvcd-label">{{ t('dashwCdOffWork') }}</span>
                    <span class="pvcd-date">{{ solarMonthYear }} {{ solarDay }} · {{ weekdayText }}</span>
                  </div>
                  <div class="pvcd-hero">
                    <div class="pvcd-hero-tx">
                      <div class="pvcd-time">{{ cdDraftView.timeText }}</div>
                      <div class="pvcd-bar"><i :style="{ width: (cdDraftView.pct * 100).toFixed(1) + '%' }"></i></div>
                      <div class="pvcd-meta">
                        <span>{{ t('dashwCdWorkStart', { time: cdDraft.start }) }}</span>
                        <span class="pvcd-pct">{{ t('dashwCdTodayProgress', { n: Math.round(cdDraftView.pct * 100) }) }}</span>
                        <span>{{ t('dashwCdWorkEnd', { time: cdDraft.end }) }}</span>
                      </div>
                    </div>
                    <span v-if="cdDraft.mascot !== 'none'" class="pvcd-mascot">
                      <img v-if="cdDraft.mascot === 'cat'" :src="cdCatImg" alt="" />
                      <img v-else :src="cdBirdImg" alt="" />
                    </span>
                  </div>
                  <div class="pvcd-minis">
                    <div v-for="m in cdDraftMinis" :key="m.k" class="pvcd-mini">
                      <span class="pm1"><component :is="m.icon" :size="12" />{{ m.label }}</span>
                      <span class="pm2">{{ m.val }}</span>
                      <span v-if="m.sub" class="pm3">{{ m.sub }}</span>
                    </div>
                  </div>
                </div>
              </div>
              <div class="cs-tip">{{ t('dashwCdPreviewTip') }}</div>
            </div>
            <div class="cs-right">
              <div class="cs-tabs">
                <button class="cs-tab" type="button" :class="{ on: cdTab === 'basic' }" @click="cdTab = 'basic'">
                  <ListTodo :size="13" />{{ t('dashwCdTabBasic') }}
                </button>
                <button class="cs-tab" type="button" :class="{ on: cdTab === 'look' }" @click="cdTab = 'look'">
                  <Palette :size="13" />{{ t('dashwCdTabLook') }}
                </button>
              </div>
              <div class="cs-body">
                <template v-if="cdTab === 'basic'">
                  <div class="cs-group">
                    <div class="frow">
                      <span class="fl">{{ t('dashwCdWorkMode') }}</span>
                      <span class="fc">
                        <select v-model="cdDraft.workMode" class="select">
                          <option value="statutory">{{ t('dashwCdWorkModeStatutory') }}</option>
                          <option value="weekday">{{ t('dashwCdWorkModeWeekday') }}</option>
                        </select>
                      </span>
                    </div>
                    <div class="fnote">{{ t('dashwCdWorkModeNote') }}</div>
                  </div>
                  <div class="cs-group">
                    <div class="frow">
                      <span class="fl">{{ t('dashwCdWorkTime') }}</span>
                      <span class="fc">
                        <QdDateTimePicker mode="time" v-model="cdDraft.start" class="input time" />
                        <span class="sep">{{ t('dashwCdTo') }}</span>
                        <QdDateTimePicker mode="time" v-model="cdDraft.end" class="input time" />
                      </span>
                    </div>
                    <div class="frow">
                      <span class="fl">{{ t('dashwCdLunch') }}</span>
                      <span class="fc">
                        <template v-if="cdDraft.lunch">
                          <QdDateTimePicker mode="time" v-model="cdDraft.lunchStart" class="input time" :aria-label="t('dashwCdLunchStart')" />
                          <span class="sep">{{ t('dashwCdTo') }}</span>
                          <QdDateTimePicker mode="time" v-model="cdDraft.lunchEnd" class="input time" :aria-label="t('dashwCdLunchEnd')" />
                        </template>
                        <QdSwitch :model-value="cdDraft.lunch" :label="t('dashwCdLunch')"
                                  @update:model-value="cdDraft.lunch = $event" />
                      </span>
                    </div>
                    <div class="fnote">{{ t('dashwCdLunchNote') }}</div>
                  </div>
                  <div class="cs-group">
                    <div class="frow">
                      <span class="fl">{{ t('dashwCdPayday') }}</span>
                      <span class="fc">
                        <input v-model.number="cdDraft.payday" class="input num" type="number" min="1" max="31" />
                        <span class="fnote">{{ t('dashwCdDayUnit') }}</span>
                      </span>
                    </div>
                    <div class="frow">
                      <span class="fl">{{ t('dashwCdIncome') }}</span>
                      <span class="fc">
                        <select v-model="cdDraft.incomeType" class="select">
                          <option value="month">{{ t('dashwCdIncomeMonth') }}</option>
                          <option value="day">{{ t('dashwCdIncomeDay') }}</option>
                        </select>
                        <span class="money"><span>¥</span><input v-model.number="cdDraft.income" class="input num" type="number" min="0" step="100" /></span>
                      </span>
                    </div>
                    <div class="fnote">{{ t(cdDraft.incomeType === 'day' ? 'dashwCdIncomeNoteDay' : 'dashwCdIncomeNoteMonth') }}</div>
                  </div>
                </template>
                <template v-else>
                  <div class="cs-group">
                    <div class="frow">
                      <span class="fl">{{ t('dashwCdDisplay') }}</span>
                      <span class="fc">
                        <span class="chips">
                          <button v-for="x in cdShowItems" :key="x.k" class="pickchip" type="button"
                                  :class="{ on: cdDraft.items[x.k] }" @click="cdDraft.items[x.k] = !cdDraft.items[x.k]">{{ t(x.key) }}</button>
                        </span>
                      </span>
                    </div>
                    <div class="frow">
                      <span class="fl">{{ t('dashwCdMascot') }}</span>
                      <span class="fc">
                        <span class="avatars">
                          <button class="avatar" type="button" :class="{ on: cdDraft.mascot === 'cat' }" @click="cdDraft.mascot = 'cat'">
                            <span class="dot">
                              <img :src="cdCatImg" alt="" />
                            </span>{{ t('dashwCdMascotCat') }}
                          </button>
                          <button class="avatar" type="button" :class="{ on: cdDraft.mascot === 'bird' }" @click="cdDraft.mascot = 'bird'">
                            <span class="dot">
                              <img :src="cdBirdImg" alt="" />
                            </span>{{ t('dashwCdMascotBird') }}
                          </button>
                          <button class="avatar" type="button" :class="{ on: cdDraft.mascot === 'none' }" @click="cdDraft.mascot = 'none'">
                            <span class="dot none">—</span>{{ t('dashwCdMascotNone') }}
                          </button>
                        </span>
                      </span>
                    </div>
                  </div>
                  <div class="cs-group">
                    <div class="frow">
                      <span class="fl">{{ t('dashwCdBg') }}</span>
                      <span class="fc">
                        <span class="seg">
                          <button class="seg-btn" type="button" :class="{ on: cdDraft.bg === 'theme' }" @click="cdDraft.bg = 'theme'">{{ t('dashwCdBgTheme') }}</button>
                          <button class="seg-btn" type="button" :class="{ on: cdDraft.bg === 'color' }" @click="cdDraft.bg = 'color'">{{ t('dashwCdBgColor') }}</button>
                          <button class="seg-btn" type="button" :class="{ on: cdDraft.bg === 'photo' }" @click="cdDraft.bg = 'photo'">{{ t('dashwCdBgPhoto') }}</button>
                        </span>
                      </span>
                    </div>
                    <div v-if="cdDraft.bg === 'color'" class="frow">
                      <span class="fl"></span>
                      <span class="fc start">
                        <span class="swatches">
                          <button v-for="k in CD_SKINS" :key="k" class="swatch" type="button" :class="[k, { on: cdDraft.preset === k }]"
                                  :title="t(CD_SKIN_KEYS[k])" @click="cdDraft.preset = k"></button>
                        </span>
                      </span>
                    </div>
                    <div v-if="cdDraft.bg === 'photo'" class="frow">
                      <span class="fl">{{ t('dashwCdMask') }}</span>
                      <span class="fc">
                        <input v-model.number="cdDraft.mask" class="rng" type="range" min="0" max="70" step="5" />
                        <span class="rng-val">{{ cdDraft.mask }}%</span>
                      </span>
                    </div>
                    <div class="fnote">{{ t(cdDraft.bg === 'theme' ? 'dashwCdBgThemeNote' : cdDraft.bg === 'photo' ? 'dashwCdBgPhotoNote' : 'dashwCdBgColorNote') }}</div>
                  </div>
                  <div class="cs-group">
                    <div class="frow">
                      <span class="fl">{{ t('dashwCdFontColor') }}</span>
                      <span class="fc start">
                        <span class="dots">
                          <button v-for="x in cdFontColors" :key="x.k" class="dotc" type="button" :class="['c-' + x.k, { on: cdDraft.fontColor === x.k }]"
                                  :title="t(x.key)" @click="cdDraft.fontColor = x.k"></button>
                        </span>
                      </span>
                    </div>
                    <div class="fnote">{{ t('dashwCdFontNote') }}</div>
                  </div>
                </template>
              </div>
            </div>
          </div>
          <template #footer>
            <button class="cs-done" type="button" @click="saveCdSettings()">{{ t('dashwDone') }}</button>
          </template>
        </QdModal>

        <!-- 书签卡设置：行数 / 显示名称 / 分组维度（场景·集合），数据只读来自书签页 -->
        <QdModal v-if="lpSettingsOpen" v-model="lpSettingsOpen" :title="t('dashwLpManageTitle')" width="min(720px, 94vw)">
          <div class="set-rows">
            <div class="frow-lite">
              <span class="fl">{{ t('dashwLpRows') }}</span>
              <span class="seg">
                <button v-for="r in [2, 3]" :key="r" class="seg-btn" type="button"
                        :class="{ on: wState.lp.rows === r }" @click="wState.lp.rows = r">{{ t('dashwLpRowsFmt', { n: r }) }}</button>
              </span>
              <span class="fnote fnote-inline">{{ t('dashwLpRowsNote') }}</span>
            </div>
            <div class="frow-lite">
              <span class="fl">{{ t('dashwLpShowName') }}</span>
              <QdSwitch :model-value="wState.lp.showName" :label="t('dashwLpShowName')"
                        @update:model-value="wState.lp.showName = $event" />
            </div>
            <div class="frow-lite">
              <span class="fl">{{ t('dashwLpGroupBy') }}</span>
              <span class="seg">
                <button class="seg-btn" type="button" :class="{ on: wState.lp.groupBy === 'scene' }"
                        @click="setLpGroupBy('scene')">{{ t('dashwLpByScene') }}</button>
                <button class="seg-btn" type="button" :class="{ on: wState.lp.groupBy === 'collection' }"
                        @click="setLpGroupBy('collection')">{{ t('dashwLpByCollection') }}</button>
              </span>
            </div>
          </div>
          <div class="lp-edit-hd">
            <span class="fl">{{ t('dashwLpEditing') }}</span>
            <span class="lp-gtabs lp-edit-tabs">
              <button v-for="f in lpFilterTabs" :key="f[0]" class="lp-gtab" type="button"
                      :class="{ on: lpEditGroup === f[0] }" @click="lpEditGroup = f[0]; wState.lp.group = f[0]">{{ f[0] === 'all' ? t(f[1]) : f[1] }}</button>
            </span>
          </div>
          <div class="bm-list">
            <template v-if="lpGroupItems(lpEditGroup).length">
              <div v-for="b in lpGroupItems(lpEditGroup)" :key="b.id" class="bm-row">
                <span class="bm-ico sm" :class="b.cls">
                  <img v-if="b.icon" :src="b.icon" class="lp-fav" :alt="b.name" />
                  <template v-else>{{ b.letter }}</template>
                </span>
                <span class="bm-row-tx"><b>{{ b.name }}</b><span>{{ b.url }}</span></span>
              </div>
            </template>
            <div v-else class="empty">{{ t('dashwLpListEmpty', { name: lpEditGroupLabel }) }}</div>
          </div>
          <div class="lp-bm-note">
            <span>{{ t('dashwLpFromBookmarks', { n: bmTiles.length }) }}</span>
            <button class="link" type="button" @click="lpSettingsOpen = false; navigate('bookmarks')">{{ t('dashwLpGoBookmarks') }}</button>
          </div>
          <template #footer>
            <button class="qd-btn" type="button" @click="lpSettingsOpen = false">{{ t('dashwDone') }}</button>
          </template>
        </QdModal>

        <!-- 全部书签：按当前分组维度平铺 -->
        <QdModal v-if="lpAllOpen" v-model="lpAllOpen" :title="t('dashwLpAllTitle')" width="min(620px, 94vw)">
          <template v-if="bmTiles.length">
            <div v-for="g in lpGroups" :key="g[0]" class="lp-all-group">
              <template v-if="lpGroupItems(g[0]).length">
                <div class="lp-all-hd">{{ g[1] }}<span>{{ lpGroupItems(g[0]).length }}</span></div>
                <div class="lp-all">
                  <button v-for="b in lpGroupItems(g[0])" :key="b.id"
                          class="lp-all-item" type="button" @click="openLpUrl(b.url)">
                    <span class="bm-ico sm" :class="b.cls">
                      <img v-if="b.icon" :src="b.icon" class="lp-fav" :alt="b.name" />
                      <template v-else>{{ b.letter }}</template>
                    </span>
                    <span class="tx"><b>{{ b.name }}</b><span>{{ b.url }}</span></span>
                  </button>
                </div>
              </template>
            </div>
          </template>
          <div v-else class="empty">{{ t('dashwLpAllEmpty') }}</div>
          <template #footer>
            <button class="qd-btn" type="button" @click="lpAllOpen = false">{{ t('dashwDone') }}</button>
          </template>
        </QdModal>

        <!-- 自定义 1×1 快捷方式设置：网页 / 本地软件 / 书签 -->
        <QdModal v-if="shortcutEditOpen" v-model="shortcutEditOpen" :title="t('dashShortcutEditTitle')" width="min(540px, 94vw)">
          <div class="sc-form">
            <div class="frow-lite">
              <span class="fl">{{ t('dashShortcutKind') }}</span>
              <span class="seg">
                <button class="seg-btn" type="button" :class="{ on: shortcutForm.kind === 'web' }"
                        @click="shortcutForm.kind = 'web'">{{ t('dashShortcutWeb') }}</button>
                <button class="seg-btn" type="button" :class="{ on: shortcutForm.kind === 'app' }"
                        @click="shortcutForm.kind = 'app'">{{ t('dashShortcutApp') }}</button>
                <button class="seg-btn" type="button" :class="{ on: shortcutForm.kind === 'bookmark' }"
                        @click="shortcutForm.kind = 'bookmark'">{{ t('dashShortcutBookmark') }}</button>
              </span>
            </div>
            <label v-if="shortcutForm.kind === 'web'" class="sc-field">
              <span>{{ t('dashShortcutUrl') }}</span>
              <input v-model="shortcutForm.url" class="input" maxlength="2000" placeholder="https://example.com"
                     @keydown.enter.prevent="saveShortcutEdit" />
            </label>
            <div v-else-if="shortcutForm.kind === 'app'" class="sc-field">
              <span>{{ t('dashShortcutAppPath') }}</span>
              <div class="sc-path-row">
                <input v-model="shortcutForm.path" class="input" maxlength="2000" placeholder="C:\...\app.exe 或 .lnk" />
                <button class="qd-btn" type="button" @click="pickShortcutApp">{{ t('dashShortcutBrowse') }}</button>
              </div>
              <select v-if="shortcutApps.length" v-model="shortcutForm.path" class="input sc-app-sel">
                <option value="">{{ t('dashShortcutPickInstalled') }}</option>
                <option v-for="a in shortcutApps" :key="a.path" :value="a.path">{{ a.name }}</option>
              </select>
            </div>
            <label v-else class="sc-field">
              <span>{{ t('dashShortcutPickBookmark') }}</span>
              <select v-model="shortcutForm.bookmarkId" class="input">
                <option value="">{{ t('dashShortcutPickBookmarkPh') }}</option>
                <option v-for="b in bmTiles" :key="b.id" :value="b.id">{{ b.name }} · {{ b.url }}</option>
              </select>
            </label>
            <label class="sc-field">
              <span>{{ t('dashShortcutLabel') }}</span>
              <input v-model="shortcutForm.label" class="input" maxlength="40" :placeholder="t('dashShortcutLabelPh')"
                     @keydown.enter.prevent="saveShortcutEdit" />
            </label>
          </div>
          <template #footer>
            <button class="qd-btn" type="button" @click="shortcutEditOpen = false">{{ t('dashwCancel') }}</button>
            <button class="qd-btn qd-btn-primary" type="button" @click="saveShortcutEdit">{{ t('save') }}</button>
          </template>
        </QdModal>

        <!-- 今天吃什么 · 菜单管理 -->
        <QdModal v-if="eatsModalOpen" v-model="eatsModalOpen" :title="t('dashwEatsManageTitle')" width="480px">
          <div class="bm-list">
            <template v-if="wState.eats.items.length">
              <div v-for="(name, i) in wState.eats.items" :key="name" class="bm-row">
                <span class="eats-dot">{{ i + 1 }}</span>
                <span class="bm-row-tx">
                  <b>{{ name }}</b>
                  <em v-if="name === eatsCur" class="lp-tag">{{ t('dashwCurrent') }}</em>
                </span>
                <button class="icon-x" type="button" :title="t('dashwDelete')" :aria-label="t('dashwDelete')"
                        @click="deleteEat(name)"><Trash2 :size="12" /></button>
              </div>
            </template>
            <div v-else class="empty">{{ t('dashwEatsEmpty') }}</div>
          </div>
          <div class="add-row">
            <input v-model="eatsNew" class="input" maxlength="16" :placeholder="t('dashwEatsAddPh')"
                   @keydown.enter.prevent="submitEat" />
            <button class="qd-btn qd-btn-primary" type="button" @click="submitEat()">{{ t('dashwEatsAdd') }}</button>
          </div>
          <div class="fnote">{{ t('dashwEatsCount', { n: wState.eats.items.length }) }}</div>
          <template #footer>
            <button class="qd-btn" type="button" @click="resetEatsMenu()">{{ t('dashwEatsReset') }}</button>
            <button class="qd-btn" type="button" @click="eatsModalOpen = false">{{ t('dashwDone') }}</button>
          </template>
        </QdModal>

        <!-- 纪念日管理 -->
        <QdModal v-if="annivModalOpen" v-model="annivModalOpen" :title="t('dashwAnnivManageTitle')" width="520px">
          <div class="bm-list">
            <template v-if="wState.anniv.items.length">
              <div v-for="a in wState.anniv.items" :key="a.id" class="bm-row">
                <span class="an-dot"><Heart :size="12" /></span>
                <span class="bm-row-tx"><b>{{ a.name }}</b><span>{{ a.date }} · {{ annivInfo(a).big }}</span></span>
                <button class="icon-x" type="button" :title="t('dashwDelete')" :aria-label="t('dashwDelete')"
                        @click="deleteAnniv(a.id, a.name)"><Trash2 :size="12" /></button>
              </div>
            </template>
            <div v-else class="empty">{{ t('dashwAnnivListEmpty') }}</div>
          </div>
          <div class="an-add">
            <input v-model="annivNewName" class="input" maxlength="16" :placeholder="t('dashwAnnivAddPh')"
                   @keydown.enter.prevent="submitAnniv" />
            <QdDateTimePicker mode="date" v-model="annivNewDate" class="input" :aria-label="t('dashwAnnivDate')" />
            <button class="qd-btn qd-btn-primary" type="button" @click="submitAnniv()">{{ t('dashwAnnivAdd') }}</button>
          </div>
          <div class="fnote">{{ t('dashwAnnivNote') }}</div>
          <template #footer>
            <button class="qd-btn" type="button" @click="annivModalOpen = false">{{ t('dashwDone') }}</button>
          </template>
        </QdModal>

        <!-- 习惯养成 · 管理 -->
        <QdModal v-if="habitModalOpen" v-model="habitModalOpen" :title="t('dashwHabitManageTitle')" width="480px">
          <div class="bm-list">
            <template v-if="wState.habit.items.length">
              <div v-for="h in wState.habit.items" :key="h.id" class="bm-row">
                <span class="hb-ico"><Target :size="12" /></span>
                <span class="bm-row-tx">
                  <b>{{ h.name }}</b>
                  <span>{{ h.done[wToday] ? t('dashwHabitDoneShort') : t('dashwHabitUndoneShort') }}</span>
                </span>
                <button class="icon-x" type="button" :title="t('dashwDelete')" :aria-label="t('dashwDelete')"
                        @click="deleteHabit(h.id, h.name)"><Trash2 :size="12" /></button>
              </div>
            </template>
            <div v-else class="empty">{{ t('dashwHabitListEmpty') }}</div>
          </div>
          <div class="add-row">
            <input v-model="habitNew" class="input" maxlength="12" :placeholder="t('dashwHabitAddPh')"
                   @keydown.enter.prevent="submitHabit" />
            <button class="qd-btn qd-btn-primary" type="button" @click="submitHabit()">{{ t('dashwHabitAdd') }}</button>
          </div>
          <div class="fnote">{{ t('dashwHabitNote') }}</div>
          <template #footer>
            <button class="qd-btn" type="button" @click="habitModalOpen = false">{{ t('dashwDone') }}</button>
          </template>
        </QdModal>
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

    <!-- 组件中心：页头「组件」按钮与设置浮层底部入口打开 -->
    <DashboardWidgetCenter v-model="showWidgetCenter" @added="onWidgetAdded" />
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
/* 外壳沿用 .w 统一背景/边框/圆角/阴影。读数带 9×2 / 4×2 / 4×3，高度随格宽变：
   纵向余量由 .band-grid 撑开、读数自身居中，高卡时放大数字，矮卡时收紧内边距。 */
.w.band { container-type: size; }
.band-head {
  display: flex; align-items: center; gap: var(--space-3);
  flex-shrink: 0;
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
.band-head .qc-link { display: inline-flex; align-items: center; flex-shrink: 0; }
/* 七格读数：前六格是「现在」，末格是订阅未读。窄屏两列时末格跨两列，
   否则右下角会空一格、还缺一条横线。 */
.band-grid { display: grid; grid-template-columns: repeat(7, minmax(0, 1fr)); flex: 1; }
.band-grid > * + * { border-left: 1px solid var(--color-border); }
/* 7 格宽（半行，约 514~834px）或窄窗口下 7 列并排每格只剩 ~70px：改 4×2 两行，
   末格跨两列把右下角补满；第 5 项是第二行首格，去掉左竖线改加上横线 */
@container (max-width: 860px) {
  .band-grid { grid-template-columns: repeat(4, minmax(0, 1fr)); }
  .band-grid > :nth-child(5) { border-left: 0; }
  .band-grid > :nth-child(n+5) { border-top: 1px solid var(--color-border); }
  .band-grid > :last-child { grid-column: span 2; }
}

/* 读数三行全部左对齐：数字是主角，foot 只是注脚，右对齐的对角线留白反而显得散 */
.readout {
  display: flex; flex-direction: column; justify-content: center; gap: var(--space-1); min-width: 0;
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
/* 读数带高卡（14×2 等）：放大数字、拉开行距；矮卡（窄窗 9×1）收紧内边距 */
@container (min-height: 150px) {
  .r-num { font-size: var(--text-3xl); }
  .readout { gap: var(--space-2); }
}
/* 高且宽的读数带：数字再放大一档，别让读数带上下空半截；
   4×2 折成两行读数，不能用这条放大规则，否则大格宽下会撑出卡底 */
@container (min-width: 600px) and (min-height: 230px) {
  .r-num { font-size: var(--text-4xl); }
  .readout { gap: var(--space-3); padding-block: var(--space-5); }
  .r-label { font-size: var(--text-sm); }
}
@container (max-height: 110px) {
  .readout { padding: var(--space-2) var(--space-4); gap: 0; }
  .r-label, .r-foot { line-height: 1.3; }
  .r-num { font-size: var(--text-xl); }
}
/* 窄窗压宽后七读数折成 4 列两行：收紧数字与内边距，矮卡内不裁切 */
@container (max-width: 860px) and (max-height: 220px) {
  .band-head { padding: 4px 10px; }
  .readout { padding: var(--space-1) var(--space-3); gap: 0; }
  .r-num { font-size: var(--text-2xl); }
}
/* 4×2 / 5×2 这类窄卡：卡头单行（隐藏长提示），两行读数三行内容全部留出空间，
   不再把第二行的数字与注脚裁掉 */
.band-grid { min-height: 0; }
@container (max-width: 520px) {
  .band-head { padding: 5px 8px; gap: 6px; }
  .band-head-title { white-space: nowrap; flex-shrink: 0; }
  .band-head-hint { display: none; }
  .band-head-meta { font-size: var(--text-2xs); }
}
@container (max-width: 860px) and (min-height: 111px) and (max-height: 220px) {
  .readout { padding: 4px 8px; gap: 1px; }
  .r-label { font-size: var(--text-2xs); gap: 3px; }
  .r-label svg { width: 10px; height: 10px; }
  .r-num { font-size: var(--text-xl); line-height: 1.12; }
  .r-foot { font-size: var(--text-2xs); line-height: 1.25; }
}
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
.shelf-group-input:focus { outline: none; border-color: var(--color-border-focus-soft); }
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
.dash-inline-input:focus { border-color: var(--color-border-focus-soft); }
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
  height: 28px; padding: 0 var(--space-4); border-radius: var(--radius-xs);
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
.row-target {
  max-width: 46%; flex-shrink: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap;
  font-family: var(--font-mono); font-size: var(--text-caption); color: var(--color-text-caption);
}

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

@media (max-width: 1360px) {
  .ribbon.mini { width: 96px; }
}


/* ---- 今日卡：头部是问候 + 实时状态，主体靠竖线分三段 ---- */
.w.daybar {
  container-type: size;
}
.db-head {
  display: flex; align-items: center; gap: var(--space-4);
  flex-shrink: 0;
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
  flex: 1; min-height: 0;
  padding: var(--space-4) var(--card-pad);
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
.yj-chev { flex-shrink: 0; margin-left: auto; color: var(--color-text-muted); }
.yj-empty { font-size: var(--text-caption); color: var(--color-text-caption); }

/* 宜忌全量弹窗内容：卡内只留一行摘要，详情不再撑高卡片 */
.yj-m { display: flex; flex-direction: column; gap: var(--space-4); }
.yj-m-meta { display: flex; flex-wrap: wrap; align-items: baseline; gap: var(--space-2) var(--space-4); }
.yj-m-date { font-size: var(--text-sm); font-weight: 600; color: var(--color-text-primary); }
.yj-m-lunar { font-size: var(--text-caption); color: var(--color-text-caption); }
.yj-m-row { display: flex; align-items: flex-start; gap: var(--space-3); }
.yj-m .yj-label { padding: 0 7px; margin-top: 1px; font-size: var(--text-xs); line-height: 20px; }
.yj-m-words { flex: 1; min-width: 0; font-size: var(--text-sm); line-height: 1.8; color: var(--color-text-secondary); }
.yj-m-facts {
  display: grid; grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: var(--space-3) var(--space-5);
  padding: var(--space-4);
  background: var(--color-bg-tertiary);
  border: 1px solid var(--color-border);
  border-radius: var(--radius-md);
  font-size: var(--text-xs); line-height: 1.7; color: var(--color-text-secondary);
}
.yj-m-facts > span { min-width: 0; }
.yj-m-facts b { margin-right: var(--space-2); font-weight: 600; color: var(--color-text-muted); }
.yj-m-note { font-size: var(--text-caption); color: var(--color-text-caption); }
.db-pref-hint { font-size: var(--text-caption); line-height: 1.5; color: var(--color-text-caption); }
/* 当前生效的数据源：单独一行，不然会和上面的说明挤成一条长句 */
.db-src-now { display: block; margin-top: var(--space-1); color: var(--color-text-secondary); }
/* 需要 key 的源：输入区与上面的下拉拉开一点，否则会被读成同一组控件 */
.db-key-field { margin-top: var(--space-4); }
.db-key-row { display: flex; align-items: center; gap: var(--space-4); margin-top: var(--space-3); }
.db-key-row .btn { flex-shrink: 0; }
.db-key-row .db-pref-hint { margin: 0; }
.db-key-warn { display: block; margin-top: var(--space-1); color: var(--color-warning-ink); }

/* 今日卡高度分档（写在基础规则之后，同特异性才压得住）：
   矮卡（14×1）收掉问候副文案、收紧头尾，避免内容被裁；
   高卡（14×2 等）内容已在 .db-body 垂直居中，再放大日期与间距，别让下半截全空。 */
@container (max-height: 150px) {
  .db-head { min-height: 32px; padding: 4px var(--space-4); }
  .db-note { display: none; }
  .db-body { min-height: 48px; padding: 6px var(--space-4); gap: var(--space-4); }
  .db-day { font-size: var(--text-3xl); }
}
@container (min-height: 200px) {
  .db-greeting { font-size: var(--text-2xl); }
  .db-body { gap: var(--space-8); }
  .db-day { font-size: var(--text-5xl); }
  .db-lunar { gap: var(--space-3); }
  .db-yiji { gap: var(--space-3); }
}
/* 窄窗口（今日卡恒为 9 格通栏，宽度照样会变窄）：农历段折到第二行，优先保日期与宜忌完整；
   14×1 矮卡不折行（卡高放不下两行，硬折会被裁） */
@container (max-width: 860px) and (min-height: 170px) {
  .db-body { flex-wrap: wrap; gap: var(--space-4); }
  .db-note { display: none; }
  .db-lunar { border-left: 0; padding-left: 0; flex-basis: 100%; order: 2; }
}
/* 7 格宽且高（7×3）或窄窗高卡：宽度并排不下，上下两段整体居中（不再 space-evenly 摊开，避免留白显得空） */
@container (max-width: 860px) and (min-height: 260px) {
  .db-body { align-content: center; gap: var(--space-5); }
  .db-lunar { gap: var(--space-4); }
}
/* 14×1 矮条：整卡压成一行信息条（问候 | 日期 | 农历/节气 | 宜忌），
   横向铺满，不再照搬 14×2 把农历竖堆三行挤在左半截。展开宜忌时仍是竖排。 */
.w.daybar.is-h1 { flex-direction: row; align-items: center; }
.w.daybar.is-h1 .db-head {
  min-height: 0; padding: var(--space-2) var(--space-4);
  border-bottom: 0; gap: var(--space-3);
}
.w.daybar.is-h1 .db-greeting { font-size: var(--text-md); }
.w.daybar.is-h1 .db-note { display: none; }
.w.daybar.is-h1 .db-actions {
  position: absolute; top: 50%; right: var(--space-4); transform: translateY(-50%); margin-left: 0;
}
.w.daybar.is-h1 .db-body {
  flex: 1; min-width: 0; min-height: 0; flex-wrap: nowrap;
  align-items: center; gap: var(--space-5);
  padding: var(--space-2) 42px var(--space-2) 0;
  overflow: hidden;
}
.w.daybar.is-h1 .db-date { gap: var(--space-3); }
.w.daybar.is-h1 .db-day { font-size: var(--text-3xl); }
.w.daybar.is-h1 .db-date-meta { gap: 0; }
.w.daybar.is-h1 .db-lunar {
  flex: 0 1 auto; min-width: 0; flex-wrap: nowrap;
  flex-direction: row; align-items: center; gap: var(--space-4);
  padding-left: var(--space-5);
}
.w.daybar.is-h1 .db-lunar-main { flex-wrap: nowrap; min-width: 0; overflow: hidden; }
.w.daybar.is-h1 .db-lunar-sub { flex-wrap: nowrap; }
.w.daybar.is-h1 .db-yiji { flex: 1 1 auto; min-width: 0; }
/* 一行装不下时优先收掉节气/节日徽章，保日期与宜忌 */
@container (max-width: 900px) {
  .w.daybar.is-h1 .db-lunar-sub { display: none; }
}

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
  .db-settings { width: min(340px, calc(100vw - 24px)); }
}
@media (max-width: 640px) {
  .yj-m-facts { grid-template-columns: minmax(0, 1fr); } /* 窄屏详情改单列，别把词条挤断 */
}

/* ===================================================================
   总览画布：响应式列数正方形格（格宽 ≈80px，列数随窗口宽度增减，行高=格宽，
   卡片按 w/h 档跨列跨行并 dense 回填行尾空位）
   卡片皮肤配色全部来自 style.css 的 --dash-* / --color-* 令牌，
   组件内不写硬编码色值。
   =================================================================== */

/* 编辑态提示条 */
.edit-bar {
  position: sticky; top: 0; z-index: 40;
  display: flex; align-items: center; gap: var(--space-4); flex-wrap: wrap;
  padding: var(--space-4) var(--space-5); border-radius: var(--radius-md);
  background: var(--color-accent-bg); border: 1px dashed var(--color-accent-border);
  color: var(--color-text-secondary); font-size: var(--text-sm);
}
.edit-bar > svg { color: var(--color-accent-light); flex-shrink: 0; }
.edit-tools { margin-left: auto; display: flex; align-items: center; gap: var(--space-4); }
.edit-bar .esc { color: var(--color-text-disabled); font-size: var(--text-xs); }

/* ---- 响应式列数画布 ---- */
.grid-wrap { position: relative; }
.dash-empty {
  grid-column: 1 / -1; min-height: 180px; display: flex; align-items: center; justify-content: center;
  border: 1px dashed var(--color-border); border-radius: var(--radius-lg);
  color: var(--color-text-disabled); font-size: var(--text-sm);
}
.grid {
  position: relative; z-index: 1;
  display: grid; grid-template-columns: repeat(12, minmax(0, 1fr));
  grid-auto-rows: 80px; grid-auto-flow: row dense;
  gap: var(--space-3);
}
/* 拖到空白网格上松手会插入到该位置：整块网格给一圈虚线提示 */
.grid.drop-empty { outline: 2px dashed var(--color-accent); outline-offset: 4px; border-radius: var(--radius-lg); }
.edit-bar .btn.sm { display: inline-flex; align-items: center; gap: 4px; }
.scene-pop {
  position: fixed; z-index: 1200; width: 316px; max-height: 70vh; overflow: auto;
  background: var(--color-popover-bg); border: 1px solid var(--color-border);
  border-radius: var(--radius-lg); box-shadow: var(--dash-shadow-pop); padding: 10px;
}
.scene-save { display: flex; gap: 6px; margin: 8px 0; }
.scene-input {
  flex: 1; min-width: 0; height: 28px; padding: 0 8px; font-size: var(--text-sm);
  color: var(--color-text-primary); background: var(--color-bg-tertiary);
  border: 1px solid var(--color-border); border-radius: var(--radius-md); outline: none;
}
.scene-input:focus { border-color: var(--color-border-focus-soft); }
.scene-tpls { display: flex; flex-wrap: wrap; gap: 6px; margin-bottom: 8px; }
.scene-list { display: flex; flex-direction: column; gap: 4px; border-top: 1px solid var(--color-border); padding-top: 8px; }
.scene-row { display: flex; align-items: center; gap: 6px; min-height: 30px; }
.scene-name {
  flex: 1; min-width: 0; text-align: left; padding: 4px 6px; font-size: var(--text-sm);
  color: var(--color-text-primary); background: transparent; border: 0; border-radius: var(--radius-md);
  cursor: pointer; overflow: hidden; text-overflow: ellipsis; white-space: nowrap;
}
.scene-name:hover { background: var(--color-bg-hover); }
.scene-acts { display: inline-flex; gap: 2px; flex-shrink: 0; }
.scene-act {
  padding: 2px 5px; font-size: var(--text-xs); color: var(--color-text-muted);
  background: transparent; border: 0; border-radius: var(--radius-sm); cursor: pointer;
}
.scene-act:hover { color: var(--color-text-primary); background: var(--color-bg-hover); }
.scene-act.danger:hover { color: var(--color-danger-ink); background: var(--color-danger-bg); }
.scene-empty { padding: 10px 4px 4px; font-size: var(--text-xs); color: var(--color-text-disabled); text-align: center; }
.guide {
  position: absolute; inset: 0; z-index: 0; pointer-events: none;
  display: grid; grid-auto-flow: row; gap: var(--space-5);
  opacity: 0; transition: opacity .15s ease;
}
.grid.editing + .guide { opacity: 1; }
.guide .gcell {
  border: 1px dashed var(--color-accent-border); border-radius: var(--radius-md);
  background: var(--dash-tint-3);
}

/* ---- 卡片外壳 ---- */
.w {
  position: relative; min-width: 0; overflow: hidden;
  display: flex; flex-direction: column;
  grid-column: span var(--w); grid-row: span var(--h);
  background: var(--color-card-bg); border: 1px solid var(--dash-card-border);
  border-radius: var(--radius-lg);
  box-shadow: var(--card-highlight), var(--dash-shadow-card);
  transition: box-shadow .15s ease, border-color .15s ease, transform .15s ease, opacity .12s ease;
}
.w .head {
  display: flex; align-items: center; gap: var(--space-4);
  padding: 8px 10px 6px; flex-shrink: 0; min-width: 0;
}
.chip-ic {
  width: 24px; height: 24px; border-radius: 8px; display: inline-flex;
  align-items: center; justify-content: center; flex-shrink: 0;
}
.chip-ic.b, .wc-ico.b { background: var(--color-accent-bg); color: var(--color-accent-light); }
.chip-ic.g, .wc-ico.g { background: var(--color-success-bg); color: var(--color-success-ink); }
.chip-ic.a, .wc-ico.a { background: var(--color-warning-bg); color: var(--color-warning-ink); }
.chip-ic.v, .wc-ico.v { background: var(--color-violet-bg); color: var(--color-violet-ink); }
.chip-ic.c, .wc-ico.c { background: var(--color-cyan-bg); color: var(--color-cyan-ink); }
.chip-ic.o, .wc-ico.o { background: var(--color-orange-bg); color: var(--color-orange-ink); }
.chip-ic.r, .wc-ico.r { background: var(--color-danger-bg); color: var(--color-danger-ink); }
.w .title {
  font-size: var(--text-md); font-weight: 600; color: var(--color-text-primary);
  white-space: nowrap; overflow: hidden; text-overflow: ellipsis; min-width: 0; flex: 0 1 auto;
}
.w .badge {
  font-family: var(--font-mono); font-size: var(--text-2xs); line-height: 15px; padding: 0 6px;
  border-radius: var(--radius-full); color: var(--color-text-muted); background: var(--dash-tint-6); flex-shrink: 0;
  white-space: nowrap;
}
.w .badge.bad { color: var(--color-danger-ink); background: var(--color-danger-bg); }
.w .link {
  margin-left: auto; flex-shrink: 0; font-size: var(--text-xs); color: var(--color-text-secondary);
  background: none; border: 0; padding: 2px 5px; border-radius: 5px; cursor: pointer;
  white-space: nowrap; display: inline-flex; align-items: center; gap: 3px;
  transition: color .12s, background .12s;
}
.w .link:hover { color: var(--color-text-primary); background: var(--color-bg-hover); }
.w .link:disabled { opacity: var(--opacity-disabled); cursor: default; }
.w .gear {
  margin-left: auto; /* 卡头没有 .link 时（下一个假期/备忘录）齿轮仍贴最右 */
  width: 26px; height: 26px; flex-shrink: 0; display: inline-flex; align-items: center; justify-content: center;
  border: 0; background: none; padding: 0; border-radius: 6px; color: var(--color-text-muted); cursor: pointer;
  transition: color .12s, background .12s;
}
.w .gear:hover { color: var(--color-text-primary); background: var(--color-bg-hover); }
/* 有 .link 时由 .link 的 auto 边距把整组推到最右，齿轮不再抢剩余空间（否则空白会均分成两半） */
.w .link + .gear { margin-left: 0; }
.w .link:focus-visible, .w .gear:focus-visible { outline: 2px solid var(--color-accent); outline-offset: 1px; }

/* 卡高固定 → 内容放不下时只在卡内纵向滚动 */
.w .body {
  padding: 2px 4px 6px 10px; display: flex; flex-direction: column; gap: 4px;
  min-height: 0; flex: 1; overflow-y: auto; scrollbar-gutter: stable;
  overscroll-behavior: auto;
}
.w .body > * { flex-shrink: 0; }
.w .body::-webkit-scrollbar,
.cs-body::-webkit-scrollbar,
.bm-list::-webkit-scrollbar { width: 10px; height: 10px; }
.w .body::-webkit-scrollbar-track,
.cs-body::-webkit-scrollbar-track,
.bm-list::-webkit-scrollbar-track { background: transparent; }
.w .body::-webkit-scrollbar-thumb,
.cs-body::-webkit-scrollbar-thumb,
.bm-list::-webkit-scrollbar-thumb {
  background-color: var(--color-scrollbar-thumb); border: 3px solid transparent; border-radius: 999px;
  background-clip: padding-box;
}
.w .body::-webkit-scrollbar-thumb:hover {
  background-color: var(--color-scrollbar-hover);
}
.w .body.over { outline: 2px dashed var(--color-accent); outline-offset: -4px; background: var(--color-accent-bg); }

.w .empty { color: var(--color-text-caption); font-size: var(--text-xs); line-height: 1.65; padding: 4px 0; margin: 0; }
.w .empty .qc-link { margin-left: 6px; }

/* ---- 通用紧凑行（脚本 / 邮件 / 端口 / 常驻 / Git / 置物架 / 备忘录） ---- */
.qrow {
  display: flex; align-items: center; gap: var(--space-4); width: calc(100% + 8px); margin: 0 -4px;
  padding: 3px 6px; border: 0; border-radius: 7px; background: none; color: var(--color-text-secondary);
  font: inherit; font-size: var(--text-sm); text-align: left; cursor: pointer; min-width: 0;
  transition: background .12s;
}
.qrow:hover { background: var(--color-bg-hover); }
.q-dot { width: 7px; height: 7px; border-radius: 50%; flex-shrink: 0; }
.q-dot.ok { background: var(--color-success); box-shadow: 0 0 0 3px var(--color-success-bg); }
.q-dot.fail { background: var(--color-orange-ink); }
.q-dot.never { background: var(--color-text-disabled); opacity: .55; }
.q-ic {
  width: 20px; height: 20px; border-radius: 6px; background: var(--color-bg-tertiary); color: var(--color-text-muted);
  display: inline-flex; align-items: center; justify-content: center; flex-shrink: 0;
}
.q-t { flex: 1; min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.q-s { flex-shrink: 0; font-size: var(--text-xs); color: var(--color-text-caption); white-space: nowrap; font-family: var(--font-mono); }
.q-meta { flex: 1; min-width: 0; display: flex; flex-direction: column; gap: 1px; }
.q-name { font-size: var(--text-sm); color: var(--color-text-secondary); overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.q-sub { font-size: var(--text-2xs); color: var(--color-text-caption); overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.qrow:hover .q-name { color: var(--color-text-primary); }
.q-btn {
  flex-shrink: 0; width: 20px; height: 20px; border: 0; background: none; border-radius: 5px;
  color: var(--color-text-muted); display: inline-flex; align-items: center; justify-content: center; cursor: pointer; padding: 0;
}
.q-btn:hover { color: var(--color-text-primary); background: var(--color-bg-hover); }
.q-btn.del:hover { color: var(--color-danger-ink); background: var(--color-danger-bg); }

/* ---- 待办 ---- */
.todo { display: flex; align-items: center; gap: var(--space-4); font-size: var(--text-sm); color: var(--color-text-secondary); min-width: 0; }
.todo .box {
  width: 16px; height: 16px; border-radius: 5px; border: 1.5px solid var(--color-check-border);
  flex-shrink: 0; padding: 0; background: var(--color-check-bg); color: var(--color-bg-primary);
  display: inline-flex; align-items: center; justify-content: center; cursor: pointer;
  transition: background .12s, border-color .12s;
}
.todo:hover .box { border-color: var(--color-accent); }
.todo .t {
  flex: 1; min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap;
  padding: 0; border: 0; background: none; font: inherit; color: inherit; text-align: left; cursor: pointer;
}
.todo .t:hover { color: var(--color-text-primary); }
.todo .t:focus-visible { outline: 2px solid var(--color-accent); outline-offset: 1px; border-radius: 3px; }
.todo .tag { font-size: var(--text-2xs); padding: 0 6px; border-radius: var(--radius-full); flex-shrink: 0; white-space: nowrap; }
.tag.red { color: var(--color-danger-ink); background: var(--color-danger-bg); }
.tag.amber { color: var(--color-warning-ink); background: var(--color-warning-bg); }

/* ---- 服务健康 ---- */
.svc {
  display: flex; align-items: center; gap: 7px; font-size: var(--text-sm); color: var(--color-text-secondary); min-width: 0;
  width: calc(100% + 8px); margin: -2px -4px; padding: 2px 4px; border: 0; border-radius: 6px;
  background: none; text-align: left; cursor: pointer; transition: background .12s;
}
.svc:hover { background: var(--color-bg-hover); }
.svc .dot { width: 7px; height: 7px; border-radius: 50%; flex-shrink: 0; }
.svc .dot.g { background: var(--color-success); box-shadow: 0 0 0 3px var(--color-success-bg); }
.svc .dot.a { background: var(--color-warning-ink); }
.svc .sname { min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.svc .n { margin-left: auto; font-family: var(--font-mono); font-size: var(--text-2xs); color: var(--color-text-caption); flex-shrink: 0; }

/* ---- 图标底座（书签 / 网址共用） ---- */
.bm-ico {
  width: 28px; height: 28px; border-radius: 9px; display: flex; align-items: center; justify-content: center;
  font-size: var(--text-sm); font-weight: 700; color: var(--color-accent-text); flex-shrink: 0;
  box-shadow: 0 3px 8px var(--dash-shadow-card), inset 0 1px 0 var(--dash-tint-16);
  transition: transform .14s ease;
}
.bm-ico.sm { width: 24px; height: 24px; border-radius: 7px; font-size: var(--text-xs); box-shadow: none; }
.g1 { background: var(--dash-ico-g1); }
.g2 { background: var(--dash-ico-g2); }
.g3 { background: var(--dash-ico-g3); }
.g4 { background: var(--dash-ico-g4); }
.g5 { background: var(--dash-ico-g5); }
.g6 { background: var(--dash-ico-g6); }
.g7 { background: var(--dash-ico-g7); }
.g8 { background: var(--dash-ico-g8); }

/* ---- 下班倒计时 ---- */
.skin-theme { --cd-bg: var(--color-card-bg); --cd-ink: var(--color-text-primary); --cd-bar: var(--color-border); --cd-accent: var(--color-accent); --cd-mini: var(--dash-tint-6); }
.skin-s1 { --cd-bg: var(--dash-skin-s1-bg); --cd-ink: var(--dash-skin-s1-ink); --cd-bar: var(--dash-skin-s1-bar); --cd-accent: var(--dash-skin-s1-accent); --cd-mini: var(--dash-skin-s1-mini); }
.skin-s8 { --cd-bg: var(--dash-skin-s8-bg); --cd-ink: var(--dash-skin-s8-ink); --cd-bar: var(--dash-skin-s8-bar); --cd-accent: var(--dash-skin-s8-accent); --cd-mini: var(--dash-skin-s8-mini); }
.skin-s2 { --cd-bg: var(--dash-skin-s2-bg); --cd-ink: var(--dash-skin-s2-ink); --cd-bar: var(--dash-skin-s2-bar); --cd-accent: var(--dash-skin-s2-accent); --cd-mini: var(--dash-skin-s2-mini); }
.skin-s3 { --cd-bg: var(--dash-skin-s3-bg); --cd-ink: var(--dash-skin-s3-ink); --cd-bar: var(--dash-skin-s3-bar); --cd-accent: var(--dash-skin-s3-accent); --cd-mini: var(--dash-skin-s3-mini); }
.skin-s4 { --cd-bg: var(--dash-skin-s4-bg); --cd-ink: var(--dash-skin-s4-ink); --cd-bar: var(--dash-skin-s4-bar); --cd-accent: var(--dash-skin-s4-accent); --cd-mini: var(--dash-skin-s4-mini); }
.skin-s5 { --cd-bg: var(--dash-skin-s5-bg); --cd-ink: var(--dash-skin-s5-ink); --cd-bar: var(--dash-skin-s5-bar); --cd-accent: var(--dash-skin-s5-accent); --cd-mini: var(--dash-skin-s5-mini); }
.skin-s6 { --cd-bg: var(--dash-skin-s6-bg); --cd-ink: var(--dash-skin-s6-ink); --cd-bar: var(--dash-skin-s6-bar); --cd-accent: var(--dash-skin-s6-accent); --cd-mini: var(--dash-skin-s6-mini); }
.skin-s7 { --cd-bg: var(--dash-skin-s7-bg); --cd-ink: var(--dash-skin-s7-ink); --cd-bar: var(--dash-skin-s7-bar); --cd-accent: var(--dash-skin-s7-accent); --cd-mini: var(--dash-skin-s7-mini); }
.skin-photo {
  --cd-bg: linear-gradient(rgba(var(--dash-cd-mask-rgb), var(--cd-mask, .25)), rgba(var(--dash-cd-mask-rgb), var(--cd-mask, .25))), var(--dash-skin-photo-bg);
  --cd-ink: var(--dash-skin-photo-ink); --cd-bar: var(--dash-skin-photo-bar); --cd-accent: var(--dash-skin-photo-accent); --cd-mini: var(--dash-skin-photo-mini);
}
.fcol-white { --cd-font: var(--dash-cd-fcol-white); }
.fcol-purple { --cd-font: var(--dash-cd-fcol-purple); }
.fcol-blue { --cd-font: var(--dash-cd-fcol-blue); }
.fcol-pink { --cd-font: var(--dash-cd-fcol-pink); }
.fcol-orange { --cd-font: var(--dash-cd-fcol-orange); }
.fcol-green { --cd-font: var(--dash-cd-fcol-green); }

.w.is-cd {
  display: flex; flex-direction: column; position: relative; overflow: hidden;
  container-type: size;
  background: var(--cd-bg, var(--color-card-bg)); color: var(--cd-font, var(--cd-ink, var(--color-text-primary)));
  border: 1px solid var(--color-hairline);
  transition: box-shadow .15s ease, border-color .15s ease, opacity .12s ease;
}
/* 默认皮肤：通透粉紫磨砂玻璃 + 亮边 + 柔光，贴近参考卡片质感 */
.w.is-cd.skin-s1 {
  border-color: var(--dash-skin-s1-edge, rgba(255, 255, 255, .42));
  box-shadow: 0 10px 28px rgba(118, 60, 138, .20), inset 0 1px 0 rgba(255, 255, 255, .34);
  backdrop-filter: blur(16px) saturate(135%);
  -webkit-backdrop-filter: blur(16px) saturate(135%);
}
.w.is-cd.skin-s1 .cd-orn {
  right: -18px; bottom: -42px; width: 210px; height: 160px;
  background: radial-gradient(closest-side, rgba(255, 255, 255, .24), transparent 72%);
}
.w.is-cd.skin-s1 .cd-time { text-shadow: 0 2px 10px rgba(96, 44, 112, .18); }
.w.is-cd.skin-s1 .chip-ic { background: rgba(255, 255, 255, .24); }
.w.is-cd.skin-s1 .cd-bar i {
  background: linear-gradient(90deg, #60a5fa, var(--cd-accent, #3b82f6));
  box-shadow: 0 0 10px rgba(59, 130, 246, .45);
}
.w.is-cd.skin-s1 .cd-mini {
  border: 1px solid rgba(255, 255, 255, .20);
  box-shadow: inset 0 1px 0 rgba(255, 255, 255, .16);
  backdrop-filter: blur(8px); -webkit-backdrop-filter: blur(8px);
}
.w.is-cd .cd-orn {
  position: absolute; right: -36px; bottom: -52px; width: 210px; height: 150px;
  background: radial-gradient(closest-side, var(--dash-tint-25), transparent 72%);
  pointer-events: none; z-index: 0;
}
.w.is-cd.skin-theme .cd-orn, .w.is-cd.skin-photo .cd-orn,
.w.is-cd.skin-s6 .cd-orn, .w.is-cd.skin-s7 .cd-orn { display: none; }
.w.is-cd .cd-inner {
  position: relative; z-index: 1; flex: 1; min-height: 0; overflow: clip;
  padding: 10px 13px 11px; display: flex; flex-direction: column; gap: 3px;
}
.w.is-cd .cd-inner > * { flex-shrink: 0; }
.cd-top { display: flex; align-items: center; gap: var(--space-4); }
.cd-label { font-size: var(--text-xs); font-weight: 600; letter-spacing: .3px; opacity: .92; white-space: nowrap; }
.w.is-cd .chip-ic { background: var(--dash-tint-25); color: inherit; }
.w.is-cd.skin-theme .chip-ic { background: var(--color-violet-bg); color: var(--color-violet-ink); }
.w.is-cd.skin-photo .chip-ic { background: var(--dash-tint-16); }
.w.is-cd.skin-s6 .chip-ic, .w.is-cd.skin-s7 .chip-ic { background: var(--dash-tint-10); }
.w.is-cd .link { color: inherit; opacity: .78; margin-left: auto; }
.w.is-cd .gear { color: inherit; opacity: .78; }
.w.is-cd .link:hover, .w.is-cd .gear:hover { color: inherit; opacity: 1; background: var(--dash-tint-16); }
.cd-time {
  font-family: var(--font-mono); font-variant-numeric: tabular-nums;
  font-size: var(--text-4xl); font-weight: 800; letter-spacing: -1px; line-height: 1.08; margin-top: 1px;
}
.cd-bar-row { display: flex; flex-direction: column; gap: 4px; margin-top: 3px; max-width: calc(100% - 108px); }
.w.is-cd.no-mascot .cd-bar-row { max-width: 100%; }
.cd-bar { height: 6px; border-radius: var(--radius-full); background: var(--cd-bar, var(--dash-tint-10)); overflow: hidden; }
.cd-bar i { display: block; height: 100%; border-radius: inherit; background: var(--cd-accent, var(--color-accent)); transition: width .3s linear; }
.cd-meta { display: flex; justify-content: space-between; align-items: center; gap: 6px; font-size: var(--text-2xs); opacity: .88; white-space: nowrap; }
.cd-meta span:nth-child(2) {
  padding: 1px 8px; border-radius: var(--radius-full); background: var(--cd-accent, var(--color-accent));
  color: #fff; opacity: 1; font-weight: 600; box-shadow: 0 2px 8px rgba(59, 130, 246, .25);
}
.cd-minis { display: grid; grid-template-columns: repeat(4, minmax(0, 1fr)); gap: 4px; margin-top: 7px; max-width: calc(100% - 90px); }
.w.is-cd.no-mascot .cd-minis { max-width: 100%; }
.cd-minis.n1 { grid-template-columns: 1fr; }
.cd-minis.n2 { grid-template-columns: repeat(2, minmax(0, 1fr)); }
.cd-minis.n3 { grid-template-columns: repeat(3, minmax(0, 1fr)); }
.cd-mini { background: var(--cd-mini, var(--color-bg-tertiary)); border-radius: 10px; padding: 5px 4px 4px; display: flex; flex-direction: column; justify-content: center; gap: 1px; min-width: 0; }
.cd-mini .m1 { font-size: calc(9px * var(--font-scale)); opacity: .85; display: inline-flex; align-items: center; gap: 2px; white-space: nowrap; overflow: hidden; text-overflow: ellipsis; }
.cd-mini .m1 svg { display: none; flex-shrink: 0; opacity: .9; }
.cd-mini .m2 { font-size: calc(11px * var(--font-scale)); font-weight: 800; font-variant-numeric: tabular-nums; white-space: nowrap; overflow: hidden; text-overflow: ellipsis; line-height: 1.2; }
.cd-mini .m3 { font-size: calc(9px * var(--font-scale)); opacity: .74; white-space: nowrap; overflow: hidden; text-overflow: ellipsis; }
.cd-mascot { position: absolute; right: 0; bottom: 0; width: 92px; height: 104px; pointer-events: none; z-index: 1; filter: drop-shadow(0 6px 10px rgba(94, 45, 88, .22)); }
.cd-mascot svg, .cd-mascot img { width: 100%; height: 100%; object-fit: contain; display: block; }

/* 倒计时卡高度固定 3 行，按容器高度收缩内容，避免出滚动条或裁掉底部指标小格。
   阈值用 em 而不是 px：容器 font-size = body = --text-md（随「文字大小」设置放大），
   em 阈值跟着一起放大，字体调大时 2 行卡（≤212px）会自动落进紧凑档而不溢出。 */
/* 临界区（小屏行高 80~92px 时的 6×2 / 9×2 卡）：只收掉小格第三行，四格与数值留全 */
@container (max-height: 13.2em) {
  .cd-mini .m3 { display: none; }
}
@container (max-height: 12.4em) {
  .w.is-cd .cd-inner { padding: 6px 12px; }
  .cd-time { font-size: var(--text-2xl); margin-top: 0; }
  .cd-bar-row { gap: 2px; margin-top: 0; }
  .cd-minis { margin-top: 2px; }
  .cd-mini { padding: 3px 4px 2px; gap: 0; }
  .cd-mini .m2 { font-size: calc(11px * var(--font-scale)); }
  .cd-mini .m3 { display: none; }
  .cd-mascot { width: 76px; height: 86px; }
}
/* 极小卡体（行高落到下限 64px 且字体有放大）：紧凑档仍放不下时再收掉进度条下的小字，四格数值保底 */
@container (max-height: 10.2em) {
  .cd-meta { display: none; }
}
@container (max-height: 9.5em) {
  .cd-bar-row { display: none; }
  .cd-minis { margin-top: 0; }
}
/* 宽窗口/全屏（卡高富余）：时间与指标放大、吉祥物跟着长，宽卡（6 档）再给吉祥物让更多位 */
@container (min-height: 19.2em) {
  .w.is-cd .cd-time { font-size: var(--text-5xl); }
  .w.is-cd .cd-minis { margin-top: 12px; gap: 8px; }
  .w.is-cd .cd-mini { padding: 7px 9px 6px; }
  .w.is-cd .cd-mini .m1, .w.is-cd .cd-mini .m3 { font-size: var(--text-2xs); }
  .w.is-cd .cd-mini .m1 svg { display: inline-block; }
  .w.is-cd .cd-mini .m2 { font-size: var(--text-xl); }
  .w.is-cd .cd-mascot { width: 142px; height: 160px; }
  .w.is-cd:not(.no-mascot) .cd-minis { max-width: calc(100% - 148px); }
  .w.is-w9.is-cd .cd-mascot { width: 164px; height: 184px; }
  .w.is-w9.is-cd:not(.no-mascot) .cd-minis { max-width: calc(100% - 154px); }
  .w.is-w9.is-cd .cd-bar-row { max-width: 42%; }
}

/* ---- 天气卡（整卡皮肤） ----
   卡体高度固定 3 行（窗口窄时行高最低 44px），内容必须自己收敛：
   1) 排版按最小可读压紧，常见行高（56px 上下）下整卡刚好放下、不出卡内滚动；
   2) .w.is-wx 声明 container-type: size，用容器查询按卡体实际高度再收缩——
      行高更矮时先隐藏体感/湿度/风速行，再矮隐藏预报行，行高富余时温度放大字号。 */
.w.is-wx {
  --wx-bg: var(--dash-wx-haze-bg);
  --wx-ink: var(--dash-wx-ink);
  --wx-dim: var(--dash-wx-dim);
  container-type: size;
  position: relative; overflow: hidden;
  background: var(--wx-bg); color: var(--wx-ink);
  border: 1px solid var(--color-hairline);
}
.w.is-wx.wx-sunny { --wx-bg: var(--dash-wx-sunny-bg); }
.w.is-wx.wx-cloudy { --wx-bg: var(--dash-wx-cloudy-bg); }
.w.is-wx.wx-overcast { --wx-bg: var(--dash-wx-overcast-bg); }
.w.is-wx.wx-rain { --wx-bg: var(--dash-wx-rain-bg); }
.w.is-wx.wx-snow { --wx-bg: var(--dash-wx-snow-bg); }
.w.is-wx.wx-thunder { --wx-bg: var(--dash-wx-thunder-bg); }
.w.is-wx.wx-haze { --wx-bg: var(--dash-wx-haze-bg); }
.w.is-wx .wx-glow {
  position: absolute; right: -40px; top: -56px; width: 210px; height: 190px;
  background: radial-gradient(closest-side, var(--dash-wx-glow), transparent 72%);
  pointer-events: none; z-index: 0;
}
.w.is-wx .wx-inner {
  position: relative; z-index: 1; flex: 1; min-height: 0;
  overflow: clip; /* 天气卡高度固定，不出滚动条；clip 不创建滚动容器，不会残留滚动位置 */
  display: flex; flex-direction: column; padding: 11px 14px;
}
.wx-top { display: flex; align-items: flex-start; gap: var(--space-4); }
.wx-city {
  display: inline-flex; align-items: center; gap: 4px; padding: 0; border: 0; background: none;
  color: inherit; font-size: var(--text-md); font-weight: 600; letter-spacing: .2px; cursor: pointer;
  border-radius: 5px;
}
.wx-city:hover { opacity: .85; }
.wx-acts { margin-left: auto; display: flex; gap: 2px; }
.wx-btn {
  width: 22px; height: 22px; padding: 0; border: 0; border-radius: 6px; background: none;
  color: inherit; opacity: .78; display: inline-flex; align-items: center; justify-content: center; cursor: pointer;
}
.wx-btn:hover { opacity: 1; background: var(--dash-tint-16); }
.wx-main { display: flex; align-items: flex-end; gap: 10px; margin-top: 4px; }
.wx-ic { flex-shrink: 0; opacity: .92; }
.wx-temp {
  font-size: var(--text-4xl); font-weight: 700; line-height: 1; letter-spacing: -1px;
  font-variant-numeric: tabular-nums;
}
.wx-range { margin-left: auto; display: flex; align-items: center; gap: 10px; padding-bottom: 5px; font-size: var(--text-xs); color: var(--wx-dim); white-space: nowrap; }
.wx-kind-row { display: flex; align-items: baseline; gap: var(--space-3); margin-top: 2px; min-width: 0; }
.wx-kind { font-size: var(--text-sm); color: var(--wx-dim); min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.wx-extra { display: flex; flex-wrap: wrap; gap: 4px 10px; font-size: var(--text-xs); color: var(--wx-dim); margin-top: 4px; padding-top: 4px; }
.wx-foot { font-size: var(--text-2xs); color: var(--wx-dim); opacity: .8; margin-left: auto; white-space: nowrap; }

/* 未来几天预报行：一列一天（名字 / 图标 / 高低温）。来源没有预报时整行隐藏。
   副行文字行高压到 1.2——3 行高的卡是全站最挤的容器，这里每像素都要省。 */
.wx-days {
  display: grid; grid-template-columns: repeat(4, minmax(0, 1fr));
  gap: var(--space-2); margin-top: auto;
  padding-top: var(--space-2);
  border-top: 1px solid var(--wx-dim);
}
.wx-day { display: flex; flex-direction: column; align-items: center; gap: 2px; min-width: 0; }
.wx-day-n { font-size: var(--text-2xs); line-height: 1.2; color: var(--wx-dim); white-space: nowrap; }
.wx-day-ic { color: var(--wx-ink); opacity: .85; }
.wx-day-r { font-family: var(--font-mono); font-variant-numeric: tabular-nums; font-size: var(--text-2xs); line-height: 1.2; color: var(--wx-ink); white-space: nowrap; }
.wx-empty { font-size: var(--text-xs); color: var(--wx-dim); line-height: 1.6; margin-top: 10px; }
.wx-more {
  align-self: flex-start; margin-top: 6px; height: 26px; padding: 0 12px; border-radius: var(--radius-full);
  border: 1px solid var(--dash-tint-25); background: var(--dash-tint-16); color: inherit;
  font-size: var(--text-xs); cursor: pointer;
}
.wx-more:hover { background: var(--dash-tint-25); }

/* 容器查询按卡体实际高度分档（3 行高 = 3×行高 + 2×间距，行高最低 44px → 卡体最低 156px）：
   卡体 ≤178px（行高 ≲52px）时收掉体感/湿度/风速行并再压内边距，预报行保留；
   卡体 ≤152px（理论到不了，兜底）时预报行也保不住，只留大温度 + 天气描述；
   卡体 ≥250px（宽窗口/全屏）时温度恢复大字号。 */
@container (max-height: 178px) {
  .w.is-wx .wx-inner { padding: 8px 12px; }
  .wx-extra { display: none; }
  .wx-days { margin-top: 4px; padding-top: 4px; }
}
@container (max-height: 152px) {
  .wx-days { display: none; }
}
@container (min-height: 250px) {
  .wx-temp { font-size: var(--text-5xl); letter-spacing: -1.5px; }
}
/* 宽窗口/全屏：预报行跟着拉开，卡体不显得上密下空 */
@container (min-height: 320px) {
  .w.is-wx .wx-days { gap: var(--space-3); margin-top: var(--space-3); padding-top: var(--space-3); }
  .wx-day { gap: 3px; }
}

/* ---- 书签卡 ---- */
.lp-gtabs { display: flex; align-items: center; gap: 1px; min-width: 0; max-width: 46%; overflow-x: auto; scrollbar-width: none; margin-left: 2px; }
.lp-gtabs::-webkit-scrollbar { display: none; }
.lp-fav { width: 100%; height: 100%; object-fit: contain; border-radius: inherit; }
.lp-bm-note { display: flex; align-items: center; justify-content: space-between; gap: var(--space-3); margin-top: 10px; padding-top: 8px; border-top: 1px solid var(--color-hairline); font-size: var(--text-xs); color: var(--color-text-muted); }

/* ---- 自定义 1×1 快捷方式卡 ---- */
/* 格子本身是正方形（行高=列宽），1×1 卡自然方整填满 */
.w.sc-card { padding: 0; }
.sc-btn {
  flex: 1; min-height: 0; display: flex; flex-direction: column; align-items: center; justify-content: center;
  gap: 3px; padding: 4px; background: none; border: 0; color: var(--color-text-secondary); cursor: pointer;
  border-radius: inherit; min-width: 0;
}
.sc-btn:hover { color: var(--color-text-primary); background: var(--color-bg-hover); }
.sc-btn:focus-visible { outline: 2px solid var(--color-accent); outline-offset: -2px; }
.sc-ic { width: 22px; height: 22px; display: flex; align-items: center; justify-content: center; flex-shrink: 0; }
.sc-ic img { width: 100%; height: 100%; object-fit: contain; }
.sc-label { font-size: var(--text-2xs); line-height: 1.15; max-width: 100%; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.sc-gear { position: absolute; top: 2px; right: 2px; opacity: 0; padding: 2px; }
.sc-card:hover .sc-gear, .sc-card:focus-within .sc-gear { opacity: 1; }
.sc-form { display: flex; flex-direction: column; gap: var(--space-4); }
.sc-field { display: flex; flex-direction: column; gap: 6px; font-size: var(--text-sm); color: var(--color-text-muted); }
.sc-path-row { display: flex; gap: var(--space-2); }
.sc-path-row .input { flex: 1; min-width: 0; }
.sc-app-sel { max-height: 150px; }
.lp-gtab {
  border: 0; background: none; padding: 2px 6px; border-radius: 6px; font-size: var(--text-xs);
  color: var(--color-text-disabled); cursor: pointer; white-space: nowrap; flex-shrink: 0;
  transition: color .12s, background .12s;
}
.lp-gtab:hover { color: var(--color-text-primary); }
.lp-gtab.on { color: var(--color-text-primary); background: var(--color-bg-hover); }
.lp-grid { display: grid; grid-template-columns: repeat(4, minmax(0, 1fr)); gap: 8px 6px; }
.lp-tile {
  display: flex; flex-direction: column; align-items: center; gap: 3px; min-width: 0;
  background: none; border: 0; padding: 0; color: inherit; cursor: pointer;
}
.lp-ico {
  width: 32px; height: 32px; border-radius: 9px; display: flex; align-items: center; justify-content: center;
  font-size: var(--text-sm); font-weight: 700; color: var(--color-accent-text); flex-shrink: 0;
  box-shadow: 0 3px 8px var(--dash-shadow-card), inset 0 1px 0 var(--dash-tint-16);
  transition: transform .14s ease;
}
.lp-tile:hover .lp-ico { transform: translateY(-1px); }
.lp-name { font-size: var(--text-2xs); color: var(--color-text-muted); max-width: 100%; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.lp-tile:hover .lp-name { color: var(--color-text-primary); }
.lp-tile:focus-visible { outline: 2px solid var(--color-accent); outline-offset: 2px; border-radius: 8px; }
.lp-grid.no-name .lp-tile { gap: 0; }
.lp-more-ico { background: var(--dash-tint-8); color: var(--color-text-muted); font-size: var(--text-2xs); font-weight: 600; font-family: var(--font-mono); }
.lp-all-group + .lp-all-group { margin-top: 12px; }
.lp-all-hd { display: flex; align-items: center; gap: 6px; font-size: var(--text-sm); font-weight: 600; color: var(--color-text-secondary); margin-bottom: 6px; }
.lp-all-hd span { font-family: var(--font-mono); font-size: var(--text-2xs); font-weight: 500; color: var(--color-text-disabled); }
.lp-all { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 6px; }
.lp-edit-hd { display: flex; align-items: center; gap: var(--space-4); margin: 14px 0 8px; }
.lp-edit-hd .fl { font-size: var(--text-sm); color: var(--color-text-muted); flex-shrink: 0; }
.lp-edit-tabs { margin-left: 0; overflow: visible; max-width: none; flex-wrap: wrap; gap: 2px; background: var(--dash-tint-3); padding: 2px; border-radius: 8px; }
.lp-tag { font-style: normal; font-size: var(--text-2xs); font-weight: 500; color: var(--color-text-disabled); background: var(--dash-tint-8); padding: 0 5px; border-radius: var(--radius-full); margin-left: 4px; }
.lp-all-item {
  display: flex; align-items: center; gap: var(--space-4); padding: 6px 8px; border: 1px solid var(--color-border);
  border-radius: 9px; background: var(--dash-tint-3); color: inherit; font: inherit; font-size: var(--text-sm);
  text-align: left; cursor: pointer; min-width: 0;
}
.lp-all-item:hover { border-color: var(--color-border-light); background: var(--color-bg-tertiary); }
.lp-all-item .tx { min-width: 0; flex: 1; display: flex; flex-direction: column; gap: 1px; }
.lp-all-item .tx b { font-size: var(--text-sm); font-weight: 600; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.lp-all-item .tx span { font-size: var(--text-xs); color: var(--color-text-disabled); overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }

/* ---- 接下来 ---- */
.next-grid { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 8px; }
.next-item {
  display: flex; flex-direction: column; gap: 1px; padding: 6px 8px; border-radius: 9px;
  background: var(--dash-tint-3); border: 1px solid var(--dash-card-border); min-width: 0;
  text-align: left; color: inherit; cursor: pointer; transition: border-color .12s, background .12s;
}
.next-item:hover { border-color: var(--color-border-light); background: var(--color-bg-hover); }
.next-time { font-size: var(--text-2xs); color: var(--color-text-caption); font-family: var(--font-mono); }
.next-label { font-size: var(--text-sm); font-weight: 600; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; color: var(--color-text-primary); }
.next-sub { font-size: var(--text-2xs); color: var(--color-text-muted); overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }

/* ---- 最近使用（整行） ---- */
.recent-row { display: flex; flex-wrap: wrap; gap: 8px; overflow: hidden; }
.recent-item {
  flex: 1 1 150px; min-width: 0; display: flex; align-items: center; gap: 8px; padding: 6px 8px; border-radius: 9px;
  background: var(--dash-tint-3); border: 1px solid var(--dash-card-border);
  text-align: left; color: inherit; cursor: pointer; transition: border-color .12s, background .12s;
}
.recent-item:hover { border-color: var(--color-border-light); background: var(--color-bg-hover); }
.recent-item .f {
  width: 24px; height: 24px; border-radius: 7px; background: var(--color-bg-tertiary);
  border: 1px solid var(--dash-tint-8); flex-shrink: 0; display: flex; align-items: center; justify-content: center;
  color: var(--color-text-muted); overflow: hidden;
}
.recent-item .tx { min-width: 0; font-size: var(--text-xs); color: var(--color-text-secondary); overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.recent-ic-img { width: 16px; height: 16px; object-fit: contain; }
/* 4/5 宽卡两列：3 行卡 6 项、2 行卡 4 项，多余的隐藏防撑出卡底 */
.w[data-id="recent"] .recent-item:nth-child(n+7) { display: none; }
.w.is-h2[data-id="recent"] .recent-item:nth-child(n+5) { display: none; }

/* ---- 备忘录 ---- */
.notes { display: flex; flex-direction: column; gap: 4px; }
.note-add { display: flex; gap: 6px; margin-bottom: 2px; flex-shrink: 0; }
.note-add .input { height: 28px; font-size: var(--text-sm); flex: 1; min-width: 0; }
.note-add .btn { height: 28px; flex-shrink: 0; }
.note-row { align-items: stretch; }
.nt-meta { flex: 1; min-width: 0; display: flex; flex-direction: column; gap: 1px; }
.nt-title { font-size: var(--text-sm); color: var(--color-text-secondary); overflow: hidden; text-overflow: ellipsis; white-space: nowrap; text-align: left; }
.nt-time { font-size: var(--text-2xs); color: var(--color-text-caption); white-space: nowrap; text-align: left; }
.note-row:hover .nt-title { color: var(--color-text-primary); }

/* ---- 置物架 / 脚本 ---- */
.scr-tag { font-family: var(--font-mono); font-size: var(--text-2xs); padding: 0 5px; border-radius: 4px; background: var(--color-bg-tertiary); color: var(--color-text-muted); flex-shrink: 0; }

/* ---- 邮件验证码 ---- */
.ml-row { padding: 1px 6px; }
.ml-code {
  flex-shrink: 0; font-family: var(--font-mono); font-size: var(--text-md); font-weight: 600; letter-spacing: .8px;
  color: var(--color-accent-light); padding: 1px 6px; border-radius: 6px; background: var(--color-accent-bg);
  border: 1px solid var(--color-accent-border); line-height: 1.5;
}
.ml-warn {
  display: inline-flex; align-items: center; gap: 3px; flex-shrink: 0;
  padding: 1px 6px; border-radius: var(--radius-full); background: var(--color-warning-bg); color: var(--color-warning-ink);
  font-size: var(--text-2xs); font-weight: 600; line-height: 1.5;
}

/* ---- 端口占用 ---- */
.pt-no { font-family: var(--font-mono); font-size: var(--text-xs); font-weight: 600; color: var(--color-cyan-ink); min-width: 36px; flex-shrink: 0; }
.pt-proc { flex: 1; min-width: 0; font-family: var(--font-mono); font-size: var(--text-xs); color: var(--color-text-secondary); overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.pt-self { font-size: var(--text-2xs); padding: 0 5px; border-radius: var(--radius-full); background: var(--color-accent-bg); color: var(--color-accent-light); flex-shrink: 0; line-height: 1.6; }

/* ---- Git 仓库 ---- */
.git-chg { font-size: var(--text-2xs); color: var(--color-warning-ink); flex-shrink: 0; white-space: nowrap; }
.git-ab { font-family: var(--font-mono); font-size: var(--text-2xs); color: var(--color-accent-light); flex-shrink: 0; }
.git-ab.d { color: var(--color-cyan-ink); }
.git-ok { color: var(--color-success-ink); display: inline-flex; flex-shrink: 0; }
.git-br { font-size: var(--text-2xs); color: var(--color-text-disabled); font-family: var(--font-mono); flex-shrink: 0; max-width: 64px; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }

/* ---- AI 用量 ----
 * 左「今日 / 近 N 天」两个钱数、右柱状条与模型占比。
 * 柱区吃满剩余高度（3 行卡矮一些、4 行卡更高），模型行单行省略，避免纵向滚动条。 */
.ai-body { display: flex; gap: 12px; flex: 1; min-height: 0; }
.ai-side { display: flex; flex-direction: column; justify-content: center; gap: 9px; flex-shrink: 0; min-width: 0; }
.ai-stat { display: flex; flex-direction: column; gap: 1px; min-width: 0; }
.ai-label { font-size: var(--text-2xs); color: var(--color-text-disabled); }
.ai-num { font-family: var(--font-mono); font-size: var(--text-xl); font-weight: 600; color: var(--color-text-primary); line-height: 1.25; font-variant-numeric: tabular-nums; }
.ai-sub { font-size: var(--text-2xs); color: var(--color-text-disabled); white-space: nowrap; overflow: hidden; text-overflow: ellipsis; }
.ai-chart { flex: 1; min-width: 0; min-height: 0; display: flex; flex-direction: column; gap: 7px; }
.ai-bars { display: flex; align-items: stretch; gap: 4px; flex: 1 1 0; min-height: 44px; padding-bottom: 3px; border-bottom: 1px solid var(--dash-tint-8); }
.ai-bar { position: relative; flex: 1; min-width: 0; }
.ai-bar i { position: absolute; left: 0; right: 0; bottom: 0; max-width: 18px; margin: 0 auto; border-radius: 4px 4px 2px 2px; background: var(--color-accent-border); transition: background .12s; }
.ai-bar:hover i { background: var(--color-accent-light); }
.ai-bar.zero i { background: var(--dash-tint-10); }
.ai-models { display: flex; flex-direction: column; gap: 3px; margin: 0; padding: 0; list-style: none; flex-shrink: 0; min-height: 0; overflow: hidden; }
.ai-model { display: flex; align-items: center; justify-content: space-between; gap: 6px; font-size: var(--text-2xs); color: var(--color-text-muted); min-width: 0; }
.ai-model span { flex: 1; min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.ai-model b { font-family: var(--font-mono); font-weight: 500; color: var(--color-text-secondary); flex-shrink: 0; }

/* ---- 本周复盘 ---- */
.rv-grid { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 7px; cursor: pointer; }
.rv-cell { display: flex; flex-direction: column; gap: 2px; padding: 7px 9px; border-radius: 9px; background: var(--dash-tint-3); border: 1px solid var(--dash-card-border); min-width: 0; }
.rv-k { font-size: var(--text-2xs); color: var(--color-text-disabled); white-space: nowrap; overflow: hidden; text-overflow: ellipsis; }
.rv-v { font-family: var(--font-mono); font-size: var(--text-xl); font-weight: 600; color: var(--color-text-primary); line-height: 1.2; font-variant-numeric: tabular-nums; }
.rv-v em { font-style: normal; font-size: var(--text-2xs); color: var(--color-text-disabled); font-weight: 500; margin-left: 2px; }
.rv-foot { font-size: var(--text-2xs); color: var(--color-text-disabled); margin-top: 1px; }

/* ---- 换算器 ---- */
.cv-cats { display: flex; gap: 4px; flex-wrap: wrap; }
.cv-cat {
  height: 24px; padding: 0 9px; border-radius: var(--radius-full); border: 1px solid var(--color-border);
  background: transparent; color: var(--color-text-muted); font-size: var(--text-xs); cursor: pointer; font-family: inherit;
}
.cv-cat:hover { color: var(--color-text-primary); background: var(--color-bg-hover); }
.cv-cat.on { background: var(--color-accent-bg); border-color: var(--color-accent-border); color: var(--color-accent-light); font-weight: 600; }
.cv-row { display: flex; gap: 6px; align-items: center; }
.cv-row .cv-val { flex: 1; min-width: 0; height: 34px; font-family: var(--font-mono); font-size: var(--text-lg); }
.cv-row .cv-unit { width: 82px; flex-shrink: 0; height: 34px; }
.cv-out {
  flex: 1; min-width: 0; height: 34px; padding: 0 10px; border-radius: var(--radius-sm);
  border: 1px solid var(--color-accent-border); background: var(--color-accent-bg); color: var(--color-accent-light);
  font-family: var(--font-mono); font-size: var(--text-lg); font-weight: 600; display: flex; align-items: center;
  overflow: hidden; white-space: nowrap; text-overflow: ellipsis;
}
.cv-mid { display: flex; align-items: center; gap: 8px; }
.cv-line { flex: 1; height: 1px; background: var(--dash-tint-8); }
.cv-swap {
  width: 24px; height: 24px; border-radius: 50%; border: 1px solid var(--color-border-light);
  background: var(--color-bg-tertiary); color: var(--color-text-muted); display: inline-flex; align-items: center;
  justify-content: center; cursor: pointer; padding: 0; flex-shrink: 0; transform: rotate(90deg);
}
.cv-swap:hover { color: var(--color-text-primary); border-color: var(--color-text-disabled); background: var(--color-bg-hover); }
.cv-eq { font-size: var(--text-2xs); color: var(--color-text-disabled); font-family: var(--font-mono); white-space: nowrap; overflow: hidden; text-overflow: ellipsis; }

/* ---- 电子木鱼 ---- */
.muyu-body { align-items: center; justify-content: center; gap: 4px; padding-bottom: 10px; }
.muyu-side { display: flex; flex-direction: column; align-items: center; gap: 4px; }
.muyu-stage { position: relative; display: flex; align-items: center; justify-content: center; width: 100%; }
.muyu-btn { position: relative; width: 92px; height: 80px; border: 0; background: none; padding: 0; cursor: pointer; color: inherit; -webkit-tap-highlight-color: transparent; }
.muyu-btn :deep(svg) { width: 100%; height: 100%; display: block; filter: drop-shadow(0 6px 10px var(--dash-shadow-card)); }
.muyu-btn:active :deep(svg) { transform: scale(.97); }
.muyu-ripple { position: absolute; left: 44%; top: 56%; width: 56px; height: 56px; margin: -28px 0 0 -28px; border-radius: 50%; border: 2px solid var(--color-orange-ink); opacity: 0; pointer-events: none; }
.muyu-ripple.go { animation: muyuRipple .38s ease-out; }
@keyframes muyuRipple { 0% { transform: scale(.55); opacity: .8; } 100% { transform: scale(1.5); opacity: 0; } }
.muyu-pop { position: absolute; left: 50%; top: 4px; margin-left: 26px; font-size: var(--text-sm); font-weight: 700; color: var(--color-warning-ink); opacity: 0; pointer-events: none; }
.muyu-pop.go { animation: muyuPop .6s ease-out; }
@keyframes muyuPop { 0% { opacity: 0; transform: translateY(10px); } 25% { opacity: 1; } 100% { opacity: 0; transform: translateY(-18px); } }
.muyu-count { display: flex; align-items: baseline; gap: 6px; }
.muyu-count span { font-size: var(--text-xs); color: var(--color-text-caption); }
.muyu-count b { display: inline-block; font-family: var(--font-mono); font-size: var(--text-3xl); font-weight: 600; line-height: 1.1; font-variant-numeric: tabular-nums; color: var(--color-orange-ink); }
.muyu-count b.bump { animation: bump .18s ease; }
@keyframes bump { 0% { transform: scale(1); } 45% { transform: scale(1.16); } 100% { transform: scale(1); } }
.muyu-tip { font-size: var(--text-2xs); color: var(--color-text-caption); }
/* 敲一下的 +1/涟漪/数字弹跳是点击结果反馈，不是装饰：Windows 关掉系统动画效果时
   WebView2 上报 prefers-reduced-motion，style.css 的全局兜底会压到 0.01ms 让 +1 直接消失。
   与 spinner、编辑态抖动同样豁免，保证任何系统设置下点击都有反馈。 */
@media (prefers-reduced-motion: reduce) {
  .muyu-pop.go { animation-duration: .6s !important; }
  .muyu-ripple.go { animation-duration: .38s !important; }
  .muyu-count b.bump { animation-duration: .18s !important; }
}

/* ---- 今天吃什么 ---- */
.eats-body { align-items: center; justify-content: center; gap: 5px; padding-bottom: 10px; text-align: center; }
.eats-side { display: flex; flex-direction: column; align-items: center; gap: 5px; min-width: 0; max-width: 100%; }
.eats-plate {
  width: 52px; height: 52px; border-radius: 50%; background: var(--color-warning-bg); color: var(--color-warning-ink);
  display: flex; align-items: center; justify-content: center; box-shadow: 0 0 0 6px var(--dash-tint-5);
}
.eats-name { font-size: var(--text-xl); font-weight: 700; line-height: 1.3; max-width: 100%; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; color: var(--color-text-primary); }
.eats-name.swap { animation: swapIn .24s ease; }
.eats-sub { font-size: var(--text-xs); color: var(--color-text-disabled); }
.eats-empty { font-size: var(--text-sm); color: var(--color-text-muted); line-height: 1.5; max-width: 100%; text-align: center; }
.eats-btn { height: 28px; padding: 0 16px; margin-top: 3px; font-size: var(--text-sm); }
@keyframes swapIn { 0% { opacity: 0; transform: translateY(4px) scale(.96); } 100% { opacity: 1; transform: none; } }

/* ---- 每日一言 ---- */
.quote-wrap { display: flex; flex-direction: column; justify-content: center; gap: 6px; flex: 1; padding: 4px 6px 4px 2px; }
.quote-mark { font-size: var(--text-3xl); line-height: .7; font-family: Georgia, serif; color: var(--color-accent-light); opacity: .55; height: 16px; }
.quote-text { font-size: var(--text-base); line-height: 1.8; color: var(--color-text-primary); word-break: break-word; }
.quote-text.swap { animation: swapIn .26s ease; }
.quote-from { font-size: var(--text-xs); color: var(--color-text-disabled); text-align: right; }

/* ---- 下一个假期 ---- */
.hol-hero {
  flex: none;
  display: flex; flex-direction: column; align-items: flex-start; gap: 1px; padding: 8px 10px; border-radius: var(--radius-md);
  background: var(--color-violet-bg); border: 1px solid var(--dash-card-border);
}
.hol-kicker { font-size: var(--text-xs); color: var(--color-text-secondary); }
.hol-kicker b { color: var(--color-violet-ink); font-weight: 700; }
.hol-days { display: flex; align-items: baseline; gap: 4px; }
.hol-days b { font-family: var(--font-mono); font-size: var(--text-3xl); font-weight: 700; line-height: 1.15; font-variant-numeric: tabular-nums; color: var(--color-text-primary); }
.hol-days span { font-size: var(--text-xs); color: var(--color-text-muted); }
.hol-sub { font-size: var(--text-2xs); color: var(--color-text-disabled); }
.hol-list { display: flex; flex-direction: column; gap: 2px; flex: 1; justify-content: space-evenly; margin-top: 6px; }
.hol-row {
  display: flex; align-items: center; gap: 7px; width: calc(100% + 8px); margin: 0 -4px; padding: 3px 6px;
  border: 0; border-radius: 7px; background: none; color: inherit; font: inherit; font-size: var(--text-xs);
  text-align: left; cursor: pointer;
}
.hol-row:hover { background: var(--color-bg-hover); }
.hol-rn { font-weight: 600; flex-shrink: 0; color: var(--color-text-primary); }
.hol-rdate { flex: 1; min-width: 0; color: var(--color-text-disabled); font-size: var(--text-2xs); white-space: nowrap; overflow: hidden; text-overflow: ellipsis; }
.hol-rdays { flex-shrink: 0; font-family: var(--font-mono); font-size: var(--text-2xs); color: var(--color-violet-ink); }

/* ---- 纪念日 ---- */
.an-list { display: flex; flex-direction: column; gap: 7px; }
.an-item { padding: 6px 8px; border-radius: 9px; background: var(--dash-tint-3); border: 1px solid var(--dash-card-border); display: flex; flex-direction: column; gap: 2px; }
.an-top { display: flex; align-items: center; gap: 7px; }
.an-name { font-size: var(--text-sm); font-weight: 600; flex: 1; min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; color: var(--color-text-primary); }
.an-date { font-size: var(--text-2xs); color: var(--color-text-disabled); font-family: var(--font-mono); flex-shrink: 0; }
.an-mid { display: flex; align-items: baseline; gap: 8px; flex-wrap: wrap; }
.an-days { font-size: var(--text-md); font-weight: 600; color: var(--color-accent-light); font-variant-numeric: tabular-nums; }
.an-sub { font-size: var(--text-2xs); color: var(--color-text-disabled); }
.an-item.soon { border-color: var(--color-accent-border); }
.an-item.today { background: var(--color-accent-bg); border-color: var(--color-accent-border); }

/* ---- 今日诗词 ---- */
.pm-wrap { display: flex; flex-direction: column; align-items: center; justify-content: center; gap: 3px; flex: 1; padding: 4px; text-align: center; }
.pm-title { font-size: var(--text-base); font-weight: 700; font-family: "KaiTi", "楷体", "STKaiti", "Kaiti SC", serif; color: var(--color-text-primary); }
.pm-author { font-size: var(--text-2xs); color: var(--color-text-disabled); margin-bottom: 4px; }
.pm-lines { display: flex; flex-direction: column; gap: 4px; font-family: "KaiTi", "楷体", "STKaiti", "Kaiti SC", serif; font-size: var(--text-base); line-height: 1.7; color: var(--color-text-secondary); }
.pm-lines.swap { animation: swapIn .26s ease; }

/* ---- 番茄钟 / 世界时钟 / 每日英语 ---- */
.pomo-body { justify-content: center; gap: 5px; padding: 2px 10px 6px; }
.pomo-modes { display: flex; gap: 4px; }
.pomo-mode { flex: 1; padding: 2px 4px; font-size: var(--text-2xs); color: var(--color-text-muted); background: var(--dash-tint-5); border: 0; border-radius: var(--radius-sm); cursor: pointer; white-space: nowrap; }
.pomo-mode.on { color: var(--color-text-primary); background: var(--color-danger-bg); }
.pomo-clock { font-family: var(--font-mono); font-size: 26px; font-weight: 600; line-height: 1.15; color: var(--color-text-primary); text-align: center; letter-spacing: 1px; }
.is-w3 .pomo-clock { font-size: 22px; }
.is-h3 .pomo-clock { font-size: 32px; }
.pomo-bar { height: 3px; border-radius: 3px; background: var(--dash-tint-10); overflow: hidden; }
.pomo-bar i { display: block; height: 100%; background: var(--color-danger-ink); transition: width .3s linear; }
.pomo-acts { display: flex; gap: 4px; justify-content: center; }
.pomo-acts .btn.sm { display: inline-flex; align-items: center; gap: 3px; }
.wc-body { display: flex; flex-direction: column; justify-content: center; gap: 2px; padding: 2px 10px 6px; flex: 1; }
.wc-row { display: flex; align-items: center; justify-content: space-between; padding: 3px 4px; border-radius: var(--radius-sm); font-size: var(--text-xs); }
.wc-row:nth-child(odd) { background: var(--dash-tint-3); }
.wc-zone { display: inline-flex; align-items: center; gap: 6px; color: var(--color-text-secondary); }
.wc-dot { width: 6px; height: 6px; border-radius: 50%; background: var(--color-text-disabled); }
.wc-dot.day { background: var(--color-warning-ink); }
.wc-time { font-family: var(--font-mono); color: var(--color-text-primary); font-size: var(--text-sm); }
.en-wrap { display: flex; flex-direction: column; justify-content: center; gap: 8px; flex: 1; padding: 4px 8px; }
.en-sentence { font-size: var(--text-base); line-height: 1.5; color: var(--color-text-primary); }
.en-zh { font-size: var(--text-xs); line-height: 1.5; color: var(--color-text-muted); }
.en-wrap.swap { animation: swapIn .26s ease; }

/* ---- 日历 ---- */
.cal-ctl { margin-left: auto; display: inline-flex; align-items: center; gap: 2px; }
.cal-ym { font-size: var(--text-xs); color: var(--color-text-secondary); font-family: var(--font-mono); min-width: 86px; text-align: center; white-space: nowrap; }
.cal-nav { width: 20px; height: 22px; border: 0; background: none; color: var(--color-text-muted); font-size: var(--text-lg); line-height: 1; padding: 0; border-radius: 5px; cursor: pointer; }
.cal-nav:hover { background: var(--color-bg-hover); color: var(--color-text-primary); }
.cal-nav.cal-now { display: inline-flex; align-items: center; justify-content: center; color: var(--color-accent); }
.cal-nav.cal-now:hover { color: var(--color-accent); }
.cal-wk { display: grid; grid-template-columns: repeat(7, minmax(0, 1fr)); gap: 2px; padding: 0 2px; margin-bottom: 2px; }
.cal-wk span { text-align: center; font-size: var(--text-2xs); color: var(--color-text-disabled); }
.cal-grid { display: grid; grid-template-columns: repeat(7, minmax(0, 1fr)); gap: 1px 2px; flex: 1; align-content: stretch; }
/* 万年历格子：主行公历日 + 副行（节气/节日/农历日），副行 9px 不喧宾夺主 */
.cal-d {
  min-height: 32px; border: 0; background: none; color: var(--color-text-secondary);
  font-family: var(--font-mono); font-size: var(--text-xs); border-radius: 7px;
  cursor: pointer; padding: 1px 0 2px; font-variant-numeric: tabular-nums;
  display: flex; flex-direction: column; align-items: center; gap: 1px; line-height: 1.25;
}
.cal-d b { font-weight: 400; }
.cal-d i {
  font-style: normal; font-size: 9px; line-height: 1.2; color: var(--color-text-disabled);
  font-family: inherit; max-width: 100%; overflow: hidden; text-overflow: ellipsis; white-space: nowrap;
}
.cal-d i.fest { color: var(--color-accent-light); font-weight: 600; }
.cal-d:hover { background: var(--color-bg-hover); color: var(--color-text-primary); }
.cal-d.wk { color: var(--color-text-muted); }
.cal-d.wk i { color: var(--color-text-muted); opacity: .75; }
.cal-d.out { color: var(--color-text-disabled); opacity: .45; }
.cal-d.today { background: var(--color-accent-fill); color: var(--color-accent-text); font-weight: 700; opacity: 1; }
.cal-d.today i { color: var(--color-accent-text); opacity: .8; }
.cal-d.today:hover { background: var(--color-accent-fill-hover); color: var(--color-accent-text); }
.cal-d.sel { background: var(--color-accent-bg); box-shadow: inset 0 0 0 1px var(--color-accent-border); }
.cal-d.today.sel { box-shadow: inset 0 0 0 1px var(--color-accent-border-strong); }

/* 选中日期详情：农历/宜忌/干支，紧凑三行，超出随卡体滚动 */
.cal-detail {
  margin-top: var(--space-3); padding-top: var(--space-3);
  border-top: 1px dashed var(--color-hairline);
  display: flex; flex-direction: column; gap: 4px; padding-inline: 2px;
}
.cal-dt-head { display: flex; align-items: baseline; gap: 6px; flex-wrap: wrap; min-width: 0; }
.cal-dt-date { font-size: var(--text-xs); font-weight: 600; color: var(--color-text-primary); }
.cal-dt-term { font-size: var(--text-2xs); color: var(--color-accent-light); font-weight: 600; }
.cal-dt-fest { font-size: var(--text-2xs); color: var(--color-accent-light); }
.cal-dt-lunar { font-size: var(--text-2xs); color: var(--color-text-muted); white-space: nowrap; overflow: hidden; text-overflow: ellipsis; }
.cal-dt-yiji { display: flex; flex-direction: column; gap: 2px; }
.cal-dt-yiji span { display: flex; align-items: baseline; gap: 5px; font-size: var(--text-2xs); color: var(--color-text-secondary); min-width: 0; }
.cal-dt-yiji em {
  flex-shrink: 0; font-style: normal; width: 16px; height: 16px; border-radius: 5px;
  display: inline-flex; align-items: center; justify-content: center;
  font-size: var(--text-2xs); font-weight: 700;
}
.cal-yi em { color: var(--color-success-ink); background: var(--color-success-bg); }
.cal-ji em { color: var(--color-danger-ink); background: var(--color-danger-bg); }
.cal-dt-yiji span i { font-style: normal; flex-shrink: 0; color: var(--color-text-disabled); }
.cal-dt-meta {
  font-size: var(--text-2xs); color: var(--color-text-disabled);
  white-space: nowrap; overflow: hidden; text-overflow: ellipsis;
}
.cal-dt-none { color: var(--color-text-disabled); }

/* ---- 热搜榜 ---- */
.hot-srcs { display: inline-flex; align-items: center; gap: 1px; min-width: 0; overflow: hidden; }
.hot-src { height: 22px; padding: 0 7px; border-radius: 6px; border: 0; background: transparent; color: var(--color-text-muted); font-size: var(--text-xs); cursor: pointer; white-space: nowrap; font-family: inherit; }
.hot-src:hover { color: var(--color-text-primary); }
.hot-src.on { background: var(--color-bg-hover); color: var(--color-text-primary); font-weight: 600; }
.hot-item {
  display: flex; align-items: center; gap: 8px; width: calc(100% + 8px); margin: 0 -4px; padding: 4px 6px;
  border: 0; border-radius: 7px; background: none; color: inherit; font: inherit; font-size: var(--text-sm);
  text-align: left; cursor: pointer; min-width: 0;
}
.hot-item:hover { background: var(--color-bg-hover); }
.hot-no { width: 16px; flex-shrink: 0; text-align: center; font-family: var(--font-mono); font-size: var(--text-xs); font-weight: 600; color: var(--color-text-disabled); }
.hot-item:nth-child(1) .hot-no { color: var(--color-danger-ink); }
.hot-item:nth-child(2) .hot-no { color: var(--color-orange-ink); }
.hot-item:nth-child(3) .hot-no { color: var(--color-warning-ink); }
.hot-t { flex: 1; min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; color: var(--color-text-secondary); }
.hot-item:hover .hot-t { color: var(--color-text-primary); }
.hot-h { flex-shrink: 0; font-family: var(--font-mono); font-size: var(--text-2xs); color: var(--color-text-disabled); }
/* 演示数据提示：热搜/一言/诗词/假期接口不可用回退内置表时出现在卡体底部 */
.hot-demo-line {
  padding: var(--space-2) 0 0; text-align: center;
  font-size: var(--text-2xs); color: var(--color-text-caption);
}

/* ---- 定时任务 / 网络活动 ---- */
.sched-row.off .q-t { color: var(--color-text-disabled); }
.sched-row.off .q-dot { opacity: .45; }
.net-row .q-meta { gap: 0; }

/* ---- 系统资源 ---- */
.res-grid { display: flex; flex-direction: column; gap: 10px; min-width: 0; margin-block: auto; }
.res-cell { display: flex; flex-direction: column; gap: 5px; min-width: 0; }
.res-top { display: flex; align-items: baseline; gap: 6px; min-width: 0; }
.res-k { flex-shrink: 0; font-size: var(--text-sm); color: var(--color-text-secondary); }
.res-mount { margin-left: 2px; font-family: var(--font-mono); font-size: var(--text-2xs); color: var(--color-text-disabled); }
.res-sub {
  flex: 1; min-width: 0; font-family: var(--font-mono); font-size: var(--text-2xs);
  color: var(--color-text-disabled); overflow: hidden; text-overflow: ellipsis; white-space: nowrap;
}
.res-v {
  flex-shrink: 0; font-family: var(--font-mono); font-size: var(--text-sm); font-weight: 600;
  color: var(--color-text-primary); font-variant-numeric: tabular-nums;
}
.res-bar { height: 5px; border-radius: var(--radius-full); background: var(--dash-tint-8); overflow: hidden; }
.res-bar i {
  display: block; height: 100%; border-radius: inherit; background: var(--color-accent);
  transition: width .4s ease;
}
.res-bar.warn i { background: var(--color-warning-ink); }
.res-bar.hot i { background: var(--color-danger-ink); }

/* ---- 习惯养成 ---- */
.hb-list { display: flex; flex-direction: column; gap: 4px; }
.hb-row { display: flex; align-items: center; gap: 8px; min-width: 0; }
.hb-name { flex: 1; min-width: 0; font-size: var(--text-sm); color: var(--color-text-secondary); overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.hb-dots { display: inline-flex; gap: 3px; flex-shrink: 0; }
.hb-dot {
  width: 22px; height: 22px; border-radius: 7px; border: 1px solid var(--dash-tint-8);
  background: var(--dash-tint-3); color: var(--color-text-disabled); font-size: var(--text-2xs); padding: 0;
  cursor: pointer; display: inline-flex; align-items: center; justify-content: center; font-family: inherit;
}
.hb-dot:hover { border-color: var(--color-text-disabled); color: var(--color-text-primary); }
.hb-dot.on { background: var(--color-success-bg); border-color: var(--color-success-border); color: var(--color-success-ink); font-weight: 700; }
.hb-dot.today { box-shadow: 0 0 0 1.5px var(--color-accent); }
.hb-dot.future { opacity: .45; cursor: default; }

/* ---- 编辑态 ---- */
.grid.editing .w {
  overflow: visible; cursor: grab;
  outline: 1px dashed var(--color-accent-border-strong); outline-offset: 2px;
  box-shadow: var(--dash-shadow-card);
  touch-action: none; user-select: none; -webkit-user-select: none;
  /* 只动 transform + will-change 提层：拖拽卡顿已由 rAF 合帧与 rect 缓存解决 */
  animation: wJiggle .34s ease-in-out infinite alternate;
  will-change: transform;
}
.grid.editing .w:nth-child(3n) { animation-delay: -.11s; }
.grid.editing .w:nth-child(3n + 2) { animation-delay: -.22s; }
@keyframes wJiggle {
  0% { transform: translate3d(0, 0, 0) rotate(-0.8deg); }
  100% { transform: translate3d(0, -1.5px, 0) rotate(0.8deg); }
}
/* 全局 reduced-motion 兜底会把动画压成 0.01ms 单次；编辑态抖动是「可拖拽」的
   模式状态信号，与 spinner 一样豁免（Windows 关掉系统动画效果时 WebView2 会上报 reduce）。 */
@media (prefers-reduced-motion: reduce) {
  .grid.editing .w {
    animation-duration: .34s !important;
    animation-iteration-count: infinite !important;
  }
}
.grid.editing .w > * { pointer-events: none; }
/* 编辑态也要能改尺寸 / 隐藏：卡头齿轮与同功能按钮保持可点，其余仍交给拖拽 */
.grid.editing .w .gear,
.grid.editing .w .wx-btn,
.grid.editing .w .db-icon-btn,
.grid.editing .w[data-id="overview"] .qc-link { pointer-events: auto; }
.grid.editing .w .body { overflow-y: hidden; }
.grid.editing .w::after {
  content: attr(data-size);
  position: absolute; top: -10px; left: 10px; z-index: 3;
  font-family: var(--font-mono); font-size: var(--text-2xs); line-height: 18px; padding: 0 7px;
  border-radius: var(--radius-full); color: var(--color-accent-text); background: var(--color-accent-fill);
  box-shadow: 0 3px 8px var(--dash-shadow-card); white-space: nowrap; pointer-events: none;
}
.grid.editing .w.picked {
  outline: 2px solid var(--color-accent); border-color: var(--color-accent);
  box-shadow: 0 0 0 4px var(--color-accent-flash), var(--dash-shadow-drag);
}
.grid.editing .w.dragging { opacity: 0.30; animation: none; }
.grid.editing .w.drop {
  outline: 2px solid var(--color-accent); border-color: var(--color-accent);
  box-shadow: 0 0 0 4px var(--color-accent-flash), var(--dash-shadow-drag);
}
/* 编辑态红 X：浮层不参与拖拽（pointer-events: none），只有按钮本身可点 */
.edit-del-layer {
  position: absolute; inset: 0; z-index: 4; pointer-events: none;
}
.edit-del {
  position: absolute; top: var(--dy); left: var(--dx);
  transform: translate(-50%, -50%);
  width: 24px; height: 24px; padding: 0;
  display: inline-flex; align-items: center; justify-content: center;
  border: 2px solid var(--color-bg-primary); border-radius: var(--radius-full);
  background: var(--color-danger); color: var(--color-danger-text);
  box-shadow: var(--dash-shadow-drag); cursor: pointer; pointer-events: auto;
  transition: transform .12s ease, background-color .12s ease;
}
.edit-del:hover { transform: translate(-50%, -50%) scale(1.12); background: var(--color-danger-hover); }
.edit-del:focus-visible { outline: 2px solid var(--color-accent); outline-offset: 2px; }
.w.drag-ghost {
  position: fixed; z-index: 900; pointer-events: none; margin: 0;
  overflow: hidden; transition: none; cursor: grabbing;
  outline: 2px solid var(--color-accent); border-color: var(--color-accent);
  background: var(--dash-ghost-bg);
  box-shadow: var(--dash-shadow-drag);
  will-change: transform;
}
.w.drag-ghost.is-cd { background: var(--cd-bg, var(--color-bg-tertiary)); color: var(--cd-font, var(--cd-ink, var(--color-text-primary))); }
.w.drag-ghost::after {
  content: attr(data-size);
  position: absolute; top: -10px; left: 10px; z-index: 3;
  font-family: var(--font-mono); font-size: var(--text-2xs); line-height: 18px; padding: 0 7px;
  border-radius: var(--radius-full); color: var(--color-accent-text); background: var(--color-accent-fill);
  box-shadow: 0 3px 8px var(--dash-shadow-card); white-space: nowrap;
}
.w.flash { animation: wFlash .55s ease; }
@keyframes wFlash {
  0% { box-shadow: 0 0 0 2px var(--color-accent), 0 0 0 6px var(--color-accent-flash); }
  100% { box-shadow: var(--dash-shadow-card); }
}

/* ===================================================================
   分档布局（响应式列数正方形格，格宽 ≈80px，间距 12px）
   宽度档：is-w3 / is-w4 标准 / is-w5 宽 / is-w6 舒展 / is-w9 双列
   高度档：is-h2 / is-h3，决定露出行数与纵向密度。
   每张卡的每个可用档位都是独立排版，不是同一套 CSS 拉宽缩小。
   =================================================================== */

/* ---- 待办 ---- */
:is(.w.is-w4, .w.is-w5)[data-id="todo"] .todo { padding: 2px 0; }
.w.is-h2[data-id="todo"] .body > .todo:nth-child(n+5) { display: none; }         /* 5×2：4 条 */
:is(.w.is-w4, .w.is-w5).is-h3[data-id="todo"] .body > .todo:nth-child(n+9) { display: none; }   /* 5×3：8 条 */
.w.is-w9[data-id="todo"] .body { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 5px 16px; align-content: start; }
.w.is-w9[data-id="todo"] .body > .empty { grid-column: 1 / -1; }
.w.is-w9.is-h2[data-id="todo"] .body > .todo:nth-child(n+11) { display: none; }  /* 9×2：每列 5 条（共 10） */
.w.is-w9.is-h3[data-id="todo"] .body > .todo:nth-child(n+17) { display: none; }  /* 9×3：每列 8 条（共 16） */

/* ---- 服务健康 ---- */
.w.is-h2[data-id="monitor"] .body > .svc:nth-child(n+5) { display: none; }
:is(.w.is-w4, .w.is-w5).is-h3[data-id="monitor"] .body > .svc:nth-child(n+9) { display: none; }
.w.is-w9[data-id="monitor"] .body { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 5px 16px; align-content: start; }
.w.is-w9[data-id="monitor"] .body > .empty { grid-column: 1 / -1; }
.w.is-w9[data-id="monitor"] .svc { width: auto; margin: 0; }
.w.is-w9.is-h2[data-id="monitor"] .body > .svc:nth-child(n+11) { display: none; }  /* 9×2：每列 5 条 */
.w.is-w9.is-h3[data-id="monitor"] .body > .svc:nth-child(n+17) { display: none; }  /* 9×3：每列 8 条 */

/* ---- 接下来：单项约 72px（时间 + 标题 + 副行） ---- */
:is(.w.is-w4, .w.is-w5)[data-id="next"] .next-grid { grid-template-columns: 1fr; }   /* 4/5 宽：单列 */
:is(.w.is-w4, .w.is-w5).is-h3[data-id="next"] .next-item:nth-child(n+4) { display: none; } /* 4/5×3：3 项 */
.w.is-h2[data-id="next"] .next-item:nth-child(n+3) { display: none; }            /* 5×2：2 项 */
.w.is-w9[data-id="next"] .next-grid { grid-template-columns: repeat(4, 1fr); }   /* 9×2：一行 4 项 */
.w.is-w9.is-h2[data-id="next"] .next-item:nth-child(n+9) { display: none; }      /* 9×2：4 列 × 2 行 = 8 项 */
.w.is-w9.is-h3[data-id="next"] .next-grid { grid-template-columns: repeat(2, minmax(0, 1fr)); } /* 9×3：两列舒展 */
.w.is-w9.is-h3[data-id="next"] .next-item:nth-child(n+7) { display: none; }      /* 9×3：2 列 × 3 行 = 6 项 */

/* ---- 紧凑列表卡 ----
   行高按内容分两类（5×2 内高 ≈156px / 5×3 ≈268px / 5×4 ≈380px）：
   - 两行卡（q-meta：名称 + 副行）单行 ≈46.5px，加 7px 行距 → 3 / 5 / 7 条；9 宽双列行距 4px → 6 / 10 条
   - 单行卡（q-t / q-s 一排）≈30px → 4 / 7 / 10 条；9 宽双列 → 8 / 14 条 */
/* 4/5 宽下 2 行条目略高，纵向 padding 收 1px 消除 2~6px 溢出 */
:is(.w.is-w4, .w.is-w5)[data-id="shelf"] .qrow,
:is(.w.is-w4, .w.is-w5)[data-id="netact"] .qrow { padding-block: 2px; }
.w.is-h2[data-id="shelf"] .body > .qrow:nth-child(n+4),
.w.is-h2[data-id="mail"] .body > .qrow:nth-child(n+4),
.w.is-h2[data-id="netact"] .body > .qrow:nth-child(n+4) { display: none; }                 /* 5×2：3 条 */
:is(.w.is-w4, .w.is-w5).is-h3[data-id="shelf"] .body > .qrow:nth-child(n+6),
:is(.w.is-w4, .w.is-w5).is-h3[data-id="mail"] .body > .qrow:nth-child(n+6),
:is(.w.is-w4, .w.is-w5).is-h3[data-id="netact"] .body > .qrow:nth-child(n+6) { display: none; }           /* 5×3：5 条 */
.w.is-w9.is-h2[data-id="shelf"] .body > .qrow:nth-child(n+7),
.w.is-w9.is-h2[data-id="mail"] .body > .qrow:nth-child(n+7),
.w.is-w9.is-h2[data-id="netact"] .body > .qrow:nth-child(n+7) { display: none; }           /* 9×2：3 行 × 2 列 = 6 条 */
.w.is-w9.is-h3[data-id="shelf"] .body > .qrow:nth-child(n+11),
.w.is-w9.is-h3[data-id="mail"] .body > .qrow:nth-child(n+11),
.w.is-w9.is-h3[data-id="netact"] .body > .qrow:nth-child(n+11) { display: none; }          /* 9×3：5 行 × 2 列 = 10 条 */

.w.is-h2[data-id="scripts"] .body > .qrow:nth-child(n+5),
.w.is-h2[data-id="ports"] .body > .qrow:nth-child(n+5),
.w.is-h2[data-id="resident"] .body > .qrow:nth-child(n+5),
.w.is-h2[data-id="git"] .body > .qrow:nth-child(n+5),
.w.is-h2[data-id="schedule"] .body > .qrow:nth-child(n+5) { display: none; }               /* 5×2：4 条 */
:is(.w.is-w4, .w.is-w5).is-h3[data-id="scripts"] .body > .qrow:nth-child(n+8),
:is(.w.is-w4, .w.is-w5).is-h3[data-id="ports"] .body > .qrow:nth-child(n+8),
:is(.w.is-w4, .w.is-w5).is-h3[data-id="resident"] .body > .qrow:nth-child(n+8),
:is(.w.is-w4, .w.is-w5).is-h3[data-id="git"] .body > .qrow:nth-child(n+8),
:is(.w.is-w4, .w.is-w5).is-h3[data-id="schedule"] .body > .qrow:nth-child(n+8) { display: none; }         /* 5×3：7 条 */
.w.is-w9.is-h2[data-id="scripts"] .body > .qrow:nth-child(n+9),
.w.is-w9.is-h2[data-id="ports"] .body > .qrow:nth-child(n+9),
.w.is-w9.is-h2[data-id="resident"] .body > .qrow:nth-child(n+9),
.w.is-w9.is-h2[data-id="git"] .body > .qrow:nth-child(n+9),
.w.is-w9.is-h2[data-id="schedule"] .body > .qrow:nth-child(n+9) { display: none; }         /* 9×2：4 行 × 2 列 = 8 条 */
/* 9×2 双列需覆写 is-h2 的 n+5 / n+4 单列上限（特异度更高） */
.w.is-w9.is-h2[data-id="schedule"] .body > .qrow:nth-child(-n+8) { display: flex; }
.w.is-w9.is-h2[data-id="netact"] .body > .qrow:nth-child(-n+6) { display: flex; }
.w.is-w9.is-h3[data-id="scripts"] .body > .qrow:nth-child(n+15),
.w.is-w9.is-h3[data-id="ports"] .body > .qrow:nth-child(n+15),
.w.is-w9.is-h3[data-id="resident"] .body > .qrow:nth-child(n+15),
.w.is-w9.is-h3[data-id="git"] .body > .qrow:nth-child(n+15),
.w.is-w9.is-h3[data-id="schedule"] .body > .qrow:nth-child(n+15) { display: none; }        /* 9×3：7 行 × 2 列 = 14 条 */
.w.is-w9[data-id="shelf"] .body,
.w.is-w9[data-id="scripts"] .body,
.w.is-w9[data-id="mail"] .body,
.w.is-w9[data-id="ports"] .body,
.w.is-w9[data-id="resident"] .body,
.w.is-w9[data-id="git"] .body,
.w.is-w9[data-id="schedule"] .body,
.w.is-w9[data-id="netact"] .body { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 4px 16px; align-content: start; }
.w.is-w9 .qrow { width: auto; margin: 0; }
.w.is-w9 .qrow > .empty, .w.is-w9 .body > .empty { grid-column: 1 / -1; }

/* ---- 备忘录：体部上方固定一条输入框（约 47px），余下给列表 ---- */
:is(.w.is-w4, .w.is-w5).is-h2[data-id="notes"] .notes > .qrow:nth-child(n+3) { display: none; }   /* 5×2：2 条 */
:is(.w.is-w4, .w.is-w5).is-h3[data-id="notes"] .notes > .qrow:nth-child(n+5) { display: none; }   /* 5×3：4 条 */
.w.is-w9.is-h2[data-id="notes"] .notes > .qrow:nth-child(n+5) { display: none; }   /* 9×2：2 行 × 2 列 = 4 条 */
.w.is-w9.is-h3[data-id="notes"] .notes > .qrow:nth-child(n+9) { display: none; }   /* 9×3：4 行 × 2 列 = 8 条 */
.w.is-w9[data-id="notes"] .notes { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 6px 10px; }
.w.is-w9[data-id="notes"] .notes > .empty { grid-column: 1 / -1; }

/* ---- AI 用量 ---- */
:is(.w.is-w4, .w.is-w5)[data-id="ai"] .ai-body { flex-direction: column; gap: 8px; }
:is(.w.is-w4, .w.is-w5)[data-id="ai"] .ai-side { flex-direction: row; gap: 18px; justify-content: flex-start; }
:is(.w.is-w4, .w.is-w5)[data-id="ai"] .ai-side .ai-stat { flex: 1; }
:is(.w.is-w4, .w.is-w5).is-h2[data-id="ai"] .ai-models { display: none; }
:is(.w.is-w4, .w.is-w5).is-h2[data-id="ai"] .ai-bars { min-height: 26px; }
.w.is-w9[data-id="ai"] .ai-bar i { max-width: 34px; }

/* ---- 系统资源 ---- */
:is(.w.is-w4, .w.is-w5).is-h3[data-id="sysres"] .res-grid { gap: 8px; }
:is(.w.is-w4, .w.is-w5).is-h3[data-id="sysres"] .res-cell { gap: 4px; }
.w.is-w9[data-id="sysres"] .res-grid {
  display: grid; grid-template-columns: repeat(3, minmax(0, 1fr)); gap: 10px 18px; align-content: center;
}

/* ---- 本周复盘 ---- */
:is(.w.is-w4, .w.is-w5).is-h2[data-id="review"] .rv-foot { display: none; }
.w.is-w9[data-id="review"] .rv-grid { grid-template-columns: repeat(4, minmax(0, 1fr)); }

/* ---- 纪念日 ---- */
:is(.w.is-w4, .w.is-w5)[data-id="anniv"] .an-item { padding: 6px 8px; gap: 1px; }
:is(.w.is-w4, .w.is-w5)[data-id="anniv"] .an-date { display: none; }
.w.is-h2[data-id="anniv"] .an-list > .an-item:nth-child(n+3) { display: none; }
:is(.w.is-w4, .w.is-w5).is-h3[data-id="anniv"] .an-list > .an-item:nth-child(n+4) { display: none; }   /* 4/5×3：3 条 */
.w.is-w9[data-id="anniv"] .an-list { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 7px 10px; align-content: start; }
.w.is-w9.is-h2[data-id="anniv"] .an-list > .an-item:nth-child(n+5) { display: none; }
.w.is-w9.is-h3[data-id="anniv"] .an-list > .an-item:nth-child(n+9) { display: none; }   /* 9×3：4 行 × 2 列 = 8 条 */

/* ---- 习惯养成：每行约 21px，行距 7 → 5 宽 5×2 五条 / 5×3 九条；9 宽双列行距 6 ---- */
:is(.w.is-w4, .w.is-w5)[data-id="habit"] .hb-row { gap: 6px; }
:is(.w.is-w4, .w.is-w5)[data-id="habit"] .hb-dot { width: 19px; height: 19px; font-size: 10px; }
:is(.w.is-w4, .w.is-w5).is-h2[data-id="habit"] .hb-list > .hb-row:nth-child(n+6) { display: none; }
:is(.w.is-w4, .w.is-w5).is-h3[data-id="habit"] .hb-list > .hb-row:nth-child(n+10) { display: none; }
.w.is-w9.is-h2[data-id="habit"] .hb-list > .hb-row:nth-child(n+9) { display: none; }
.w.is-w9.is-h3[data-id="habit"] .hb-list > .hb-row:nth-child(n+17) { display: none; }
.w.is-w9[data-id="habit"] .hb-list { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 6px 16px; }

/* ---- 热搜榜 ---- */
:is(.w.is-w4, .w.is-w5)[data-id="hot"] .hot-srcs { display: none; }   /* 5 格卡头放不下切源按钮 */
:is(.w.is-w4, .w.is-w5)[data-id="hot"] .hot-h { display: none; }
:is(.w.is-w4, .w.is-w5).is-h3[data-id="hot"] .body > .hot-item:nth-child(n+7) { display: none; }
.w.is-w9[data-id="hot"] .body { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 5px 16px; align-content: start; }
.w.is-w9[data-id="hot"] .body > .empty { grid-column: 1 / -1; }
.w.is-w9[data-id="hot"] .hot-item { width: auto; margin: 0; }
.w.is-w9.is-h3[data-id="hot"] .body > .hot-item:nth-child(n+11) { display: none; }   /* 9×3：5 行 × 2 列 = 10 条 */
.w.is-w9.is-h4[data-id="hot"] .body > .hot-item:nth-child(n+15) { display: none; }   /* 9×4：7 行 × 2 列 = 14 条 */
.w.is-w9 .hot-demo-line { grid-column: 1 / -1; }

/* ---- 紧凑正方形档：3 格 ≈208px × 2 行 ≈212px（列宽≈行高的一半时是真方形），
       只给单一主体的卡；卡头保留主操作（换一条 / 刷新 / 查看全部），过长时标题先省略 ---- */
.w.is-w3 .head { gap: var(--space-2); }   /* 208px 卡头：收紧间距给标题 / 主操作留位 */
.w.is-w3[data-id="holiday"] .hol-list { margin-top: 4px; }
.w.is-w3[data-id="holiday"] .hol-hero { padding: 5px 8px; gap: 0; }
.w.is-w3[data-id="holiday"] .hol-days b { font-size: var(--text-2xl); }
.w.is-w3[data-id="holiday"] .hol-row { padding: 1px 4px; font-size: var(--text-2xs); }
.w.is-w3[data-id="eats"] .eats-plate { display: none; }
.w.is-w3[data-id="eats"] .eats-body { gap: 3px; padding-bottom: 4px; }
.w.is-w3[data-id="eats"] .eats-name { font-size: var(--text-lg); }
.w.is-w3[data-id="eats"] .eats-sub { font-size: var(--text-2xs); }
.w.is-w3[data-id="eats"] .eats-btn { height: 26px; padding: 0 12px; }
.w.is-w3[data-id="muyu"] .muyu-body { gap: 2px; padding-bottom: 6px; }
.w.is-w3[data-id="muyu"] .muyu-btn { width: 62px; height: 54px; }
.w.is-w3[data-id="muyu"] .muyu-tip { display: none; }
.w.is-w3[data-id="muyu"] .muyu-count b { font-size: var(--text-2xl); }
.w.is-w3[data-id="quote"] .quote-mark,
.w.is-w3[data-id="quote"] .quote-from { display: none; }
.w.is-w3[data-id="quote"] .quote-wrap { padding: 0; }
.w.is-w3[data-id="quote"] .quote-text {
  font-size: var(--text-sm); line-height: 1.7;
  display: -webkit-box; -webkit-line-clamp: 2; -webkit-box-orient: vertical; overflow: hidden;
}
.w.is-w3[data-id="anniv"] .badge { display: none; }
.w.is-w3[data-id="anniv"] .an-item { padding: 7px 9px; }
.w.is-w3[data-id="anniv"] .an-list > .an-item:nth-child(n+2) { display: none; }
.w.is-w3[data-id="anniv"] .an-date { display: none; }

/* 3×2 扩展：常用卡各给一个最小正方形档，内容只保留单一主体，便于与 6/5/4 格拼满一行 */
/* 天气：只留当天（图标 + 温度 + 高低温 + 天气描述），去掉预报 / 体感 / 更新时间 */
.w.is-w3[data-id="weather"] .wx-inner { padding: 9px 11px; }
.w.is-w3[data-id="weather"] .wx-city { font-size: var(--text-sm); }
.w.is-w3[data-id="weather"] .wx-main { margin-top: auto; gap: 6px; }
.w.is-w3[data-id="weather"] .wx-ic { width: 26px; height: 26px; }
.w.is-w3[data-id="weather"] .wx-temp { font-size: var(--text-4xl); letter-spacing: -.5px; }
.w.is-w3[data-id="weather"] .wx-range { padding-bottom: 3px; font-size: var(--text-2xs); }
.w.is-w3[data-id="weather"] .wx-kind-row { margin-top: 2px; margin-bottom: auto; }
.w.is-w3[data-id="weather"] .wx-extra,
.w.is-w3[data-id="weather"] .wx-days,
.w.is-w3[data-id="weather"] .wx-foot { display: none; }
/* 服务健康：小方格放 6 项（覆盖 is-h2 的 n+5 上限） */
.w.is-w3[data-id="monitor"] .body { padding: 2px 4px 10px 11px; gap: 2px; }
.w.is-w3[data-id="monitor"] .svc { padding: 3px 4px; }
.w.is-w3[data-id="monitor"] .body > .svc:nth-child(-n+6) { display: flex; }   /* 矮卡上限 4 → 小方格放 6 项 */

/* 定时任务 / 网络活动：小方格压紧行距、隐藏 badge，给标题与操作留位 */
.w.is-w3[data-id="schedule"] .body,
.w.is-w3[data-id="netact"] .body { gap: 2px; padding: 2px 4px 10px 11px; }
.w.is-w3[data-id="schedule"] .qrow,
.w.is-w3[data-id="netact"] .qrow { padding: 2px 4px; }
.w.is-w3[data-id="schedule"] .badge,
.w.is-w3[data-id="netact"] .badge { display: none; }
/* 系统资源：小方格只留指标名 + 盘符 + 百分比 + 细条，数值细节收掉 */
.w.is-w3[data-id="sysres"] .head { gap: 4px; }
.w.is-w3[data-id="sysres"] .res-grid { gap: 8px; }
.w.is-w3[data-id="sysres"] .res-cell { gap: 3px; }
.w.is-w3[data-id="sysres"] .res-sub { display: none; }
/* 矮卡（h2）多块磁盘时压紧行距并收起数值，避免非编辑态还要滚动；9 宽三列放得下，不压 */
.w.is-h2:not(.is-w9)[data-id="sysres"] .res-grid { gap: 2px; }
.w.is-h2:not(.is-w9)[data-id="sysres"] .res-cell { gap: 2px; }
.w.is-h2:not(.is-w9)[data-id="sysres"] .res-sub { display: none; }
.w.is-h2:not(.is-w9)[data-id="sysres"] .res-k,
.w.is-h2:not(.is-w9)[data-id="sysres"] .res-v { font-size: var(--text-xs); line-height: 1.25; }
.w.is-h2:not(.is-w9)[data-id="sysres"] .res-bar { height: 3px; }

/* 待办：6 条，行距压紧 */
.w.is-w3[data-id="todo"] .body { padding: 2px 4px 10px 11px; gap: 5px; }
.w.is-w3[data-id="todo"] .todo { gap: 7px; }
.w.is-w3[data-id="todo"] .body > .todo:nth-child(-n+5) { display: flex; }      /* 矮卡上限 4 → 小方格放 5 条 */
/* 接下来：只露最近 1 项，竖直居中 */
.w.is-w3[data-id="next"] .next-grid { grid-template-columns: 1fr; }
.w.is-w3[data-id="next"] .next-item:nth-child(n+2) { display: none; }
.w.is-w3[data-id="next"] .body { justify-content: center; gap: 0; }
.w.is-w3[data-id="next"] .next-item { padding: 10px; gap: 2px; }
/* 下班倒计时：只留时间 + 进度条（角色 / 指标小格收起），时间贴中段 */
.w.is-w3[data-id="countdown"] .cd-inner { padding: 9px 11px; }
.w.is-w3[data-id="countdown"] .cd-top { gap: 6px; }
.w.is-w3[data-id="countdown"] .cd-label { font-size: var(--text-sm); }
.w.is-w3[data-id="countdown"] .cd-time { font-size: var(--text-3xl); margin-top: auto; }
.w.is-w3[data-id="countdown"] .cd-bar-row { margin-top: 2px; margin-bottom: auto; max-width: 100%; }
.w.is-w3[data-id="countdown"] .cd-mascot,
.w.is-w3[data-id="countdown"] .cd-minis { display: none; }
/* 换算器：收掉分类与等式，只留两行输入输出 + 交换按钮 */
.w.is-w3[data-id="conv"] .body { justify-content: center; gap: 6px; padding: 2px 10px 10px 11px; }
.w.is-w3[data-id="conv"] .cv-cats,
.w.is-w3[data-id="conv"] .cv-eq { display: none; }
.w.is-w3[data-id="conv"] .cv-row { gap: 4px; }
.w.is-w3[data-id="conv"] .cv-row .cv-val,
.w.is-w3[data-id="conv"] .cv-row .cv-out { height: 30px; font-size: var(--text-md); }
.w.is-w3[data-id="conv"] .cv-row .cv-unit { width: 58px; height: 30px; padding: 0 16px 0 6px; font-size: var(--text-xs); background-position: calc(100% - 9px) 11px, calc(100% - 5px) 11px; }
/* 日历：迷你月历（去掉图标 / 农历副行 / 详情 / 回到今天），只留月份切换与日期网格 */
.w.is-w3[data-id="calendar"] .head { gap: 4px; padding: 9px 8px 4px 10px; }
.w.is-w3[data-id="calendar"] .head .chip-ic { display: none; }
.w.is-w3[data-id="calendar"] .cal-now { display: none; }
.w.is-w3[data-id="calendar"] .cal-ctl { gap: 0; }
.w.is-w3[data-id="calendar"] .cal-ym { min-width: 0; }
.w.is-w3[data-id="calendar"] .cal-nav { width: 18px; }
.w.is-w3[data-id="calendar"] .gear { margin-left: 0; }
.w.is-w3[data-id="calendar"] .body { padding: 0 6px 6px; gap: 0; overflow: hidden; }
.w.is-w3[data-id="calendar"] .cal-detail,
.w.is-w3[data-id="calendar"] .cal-d i { display: none; }
.w.is-w3[data-id="calendar"] .cal-wk { margin-bottom: 0; }
.w.is-w3[data-id="calendar"] .cal-grid { gap: 0; }
.w.is-w3[data-id="calendar"] .cal-d { min-height: 0; padding: 0; font-size: var(--text-2xs); border-radius: 4px; }

/* ---- 万年历 ---- */
/* 4/5/6 格：月历 + 农历/节气/节日副行；选中日详情（宜忌/干支）空间不足时收起 */
:is(.w.is-w4, .w.is-w5, .w.is-w6)[data-id="calendar"] .cal-detail { display: none; }
:is(.w.is-w4, .w.is-w5)[data-id="calendar"] .cal-d { min-height: 32px; font-size: var(--text-xs); }
.w.is-w6[data-id="calendar"] .cal-d { min-height: 36px; font-size: var(--text-sm); }
/* 9 格：左月历 + 右选中日详情（两栏） */
.w.is-w9[data-id="calendar"] .body {
  display: grid; grid-template-columns: minmax(0, 1fr) 224px;
  grid-template-rows: auto 1fr; column-gap: 16px; align-content: start;
}
.w.is-w9[data-id="calendar"] .cal-wk { grid-column: 1; grid-row: 1; }
.w.is-w9[data-id="calendar"] .cal-grid { grid-column: 1; grid-row: 2; }
.w.is-w9[data-id="calendar"] .cal-detail {
  grid-column: 2; grid-row: 1 / span 2; margin-top: 0; padding: 0 0 0 14px;
  border-top: 0; border-left: 1px dashed var(--color-hairline); justify-content: center;
}
.w.is-w9[data-id="calendar"] .cal-d { min-height: 38px; font-size: var(--text-sm); }
.w.is-w9.is-h4[data-id="calendar"] .cal-d { min-height: 46px; }

/* ---- 下一个假期 ---- */
.w.is-w4[data-id="holiday"] .hol-hero { padding: 8px 10px; }
.w.is-h2[data-id="holiday"] .hol-row:nth-child(n+3) { display: none; }
.w.is-h3[data-id="holiday"] .hol-row:nth-child(n+4) { display: none; }

/* ---- 今天吃什么 ---- */
.w.is-w4[data-id="eats"] .eats-body { gap: 5px; padding-bottom: 8px; }
.w.is-w4[data-id="eats"] .eats-name { font-size: var(--text-lg); }
.w.is-w6[data-id="eats"] .eats-body { flex-direction: row; justify-content: flex-start; gap: 16px; padding-inline: 14px; text-align: left; }
.w.is-w6[data-id="eats"] .eats-side { align-items: flex-start; }
.w.is-w6[data-id="eats"] .eats-name { font-size: var(--text-2xl); }

/* ---- 电子木鱼 ---- */
.w.is-w4[data-id="muyu"] .muyu-btn { width: 68px; height: 60px; }
.w.is-w4[data-id="muyu"] .muyu-tip { display: none; }
.w.is-w4[data-id="muyu"] .muyu-count b { font-size: var(--text-2xl); }

/* ---- 换算器 ---- */
.w.is-w4[data-id="conv"] .cv-cats { display: none; }
.w.is-w4[data-id="conv"] .cv-row .cv-unit { width: 68px; }
.w.is-w4[data-id="conv"] .cv-eq { display: none; }
.w.is-w6[data-id="conv"] .cv-row .cv-unit { width: 104px; }

/* ---- 每日一言 ---- */
.w.is-w4[data-id="quote"] .quote-mark,
.w.is-w4[data-id="quote"] .quote-from { display: none; }
.w.is-w4[data-id="quote"] .quote-wrap { padding: 0; }
.w.is-w4[data-id="quote"] .quote-text {
  font-size: var(--text-sm); line-height: 1.7;
  display: -webkit-box; -webkit-line-clamp: 2; -webkit-box-orient: vertical; overflow: hidden;
}
.w.is-w9[data-id="quote"] .quote-wrap { width: 100%; max-width: 640px; margin-inline: auto; align-items: center; text-align: center; }
.w.is-w9[data-id="quote"] .quote-mark { display: none; }
.w.is-w9[data-id="quote"] .quote-text { font-size: var(--text-xl); line-height: 2; }
.w.is-w9[data-id="quote"] .quote-from { text-align: center; }
.w.is-w9.is-h2[data-id="quote"] .quote-text {
  font-size: var(--text-lg); line-height: 1.8;
  display: -webkit-box; -webkit-line-clamp: 3; -webkit-box-orient: vertical; overflow: hidden;
}

/* ---- 今日诗词 ---- */
:is(.w.is-w4, .w.is-w5).is-h3[data-id="poem"] .pm-lines span:nth-child(n+7) { display: none; }   /* 5×3：最多 6 句（4 句诗能整首放下） */
.w.is-w6[data-id="poem"] .pm-title { font-size: var(--text-lg); }
.w.is-w6[data-id="poem"] .pm-lines { font-size: var(--text-lg); line-height: 1.85; }
.w.is-w9[data-id="poem"] .pm-wrap { width: 100%; max-width: 640px; margin-inline: auto; }
.w.is-w9[data-id="poem"] .pm-lines { display: block; column-count: 2; column-gap: 28px; text-align: center; font-size: var(--text-lg); }
.w.is-w9[data-id="poem"] .pm-lines span { display: block; break-inside: avoid; }

/* ---- 最近使用 ---- */
.w.is-w14[data-id="recent"] .recent-row { display: grid; grid-template-columns: repeat(4, minmax(0, 1fr)); gap: 8px; }
.w.is-w14[data-id="recent"] .recent-item { flex: none; }
.w.is-w9[data-id="recent"] .recent-row { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 7px 8px; }
.w.is-w9[data-id="recent"] .recent-item { flex: none; }
.w.is-w9.is-h2[data-id="recent"] .recent-item:nth-child(n+7) { display: none; }   /* 9×2：2 列 × 3 行 = 6 项 */
.w.is-w9.is-h3[data-id="recent"] .recent-item:nth-child(n+11) { display: none; }  /* 9×3：2 列 × 5 行 = 10 项 */

/* ---- 天气 ---- */
/* 6 格：单列标准排版；6×2 矮卡三行铺开——城市 / 温度+描述 / 体感湿度风 */
.w.is-w6.is-h2[data-id="weather"] .wx-days { display: none; }
.w.is-w6.is-h2[data-id="weather"] .wx-temp { font-size: var(--text-5xl); }
.w.is-w6.is-h2[data-id="weather"] .wx-inner {
  display: grid; grid-template-columns: 1fr auto; grid-template-rows: auto 1fr auto; align-items: center;
}
.w.is-w6.is-h2[data-id="weather"] .wx-top { grid-column: 1 / -1; grid-row: 1; }
.w.is-w6.is-h2[data-id="weather"] .wx-main { grid-column: 1; grid-row: 2; margin: 0; }
.w.is-w6.is-h2[data-id="weather"] .wx-range { margin-left: 12px; }
.w.is-w6.is-h2[data-id="weather"] .wx-kind-row { grid-column: 2; grid-row: 2; margin: 0; }
.w.is-w6.is-h2[data-id="weather"] .wx-foot { margin-left: var(--space-3); }
.w.is-w6.is-h2[data-id="weather"] .wx-extra {
  grid-column: 1 / -1; grid-row: 3; display: flex; margin: 0; padding-top: 6px;
  border-top: 1px solid var(--wx-dim);
}
/* 9 格：左右分栏——左当天（温度/描述/体感），右 6 天预报纵列 */
.w.is-w9[data-id="weather"] .wx-inner {
  display: grid; grid-template-columns: minmax(0, 1fr) 204px;
  grid-template-rows: auto auto auto 1fr; column-gap: 18px; padding-inline: 22px;
}
.w.is-w9[data-id="weather"] .wx-top { grid-column: 1 / -1; }
.w.is-w9[data-id="weather"] .wx-main { grid-column: 1; grid-row: 2; }
.w.is-w9[data-id="weather"] .wx-kind-row { grid-column: 1; grid-row: 3; }
.w.is-w9[data-id="weather"] .wx-extra { grid-column: 1; grid-row: 4; align-self: end; margin-top: 0; }
.w.is-w9[data-id="weather"] .wx-days {
  grid-column: 2; grid-row: 2 / -1; align-self: stretch;
  display: flex; flex-direction: column; justify-content: center; gap: 5px;
  margin-top: 0; padding: 0 0 0 16px; border-top: 0; border-left: 1px solid var(--dash-tint-16);
}
.w.is-w9[data-id="weather"] .wx-day { flex-direction: row; justify-content: space-between; gap: 8px; }
.w.is-w9[data-id="weather"] .wx-day-n { flex: 1; text-align: left; font-size: var(--text-xs); }
.w.is-w9[data-id="weather"] .wx-day-r { font-size: var(--text-xs); }
.w.is-w9[data-id="weather"] .wx-empty,
.w.is-w9[data-id="weather"] .wx-more { grid-column: 1 / -1; }
.w.is-w9[data-id="weather"] .wx-temp { font-size: var(--text-5xl); letter-spacing: -1.5px; }
.w.is-w9[data-id="weather"] .wx-range { font-size: var(--text-md); padding-bottom: 8px; }
/* 9×2：矮卡右列只露 4 天，左列收掉体感行 */
.w.is-w9.is-h2[data-id="weather"] .wx-day:nth-child(n+5) { display: none; }
.w.is-w9.is-h2[data-id="weather"] .wx-extra { display: none; }

/* ---- 下班倒计时：9 格宽卡放大时间、进度条与吉祥物（h2 卡 212px 内生效） ---- */
.w.is-w9.is-cd .cd-time { font-size: var(--text-5xl); }
.w.is-w9.is-cd .cd-mascot { width: 112px; height: 140px; }
.w.is-w9.is-cd:not(.no-mascot) .cd-minis { max-width: calc(100% - 122px); }
.w.is-w9.is-cd .cd-bar-row { max-width: 48%; }

/* 加高但内容行数固定时（习惯/复盘/换算/假期）竖直居中，避免下半截空着；
   用首尾 auto margin 而非 justify-content:center，内容超高时 margin 归零，滚动仍能到顶。
   纪念日单独处理：只有一条时铺满卡体做成主视觉，多条时顶部对齐，不再上下各留一大片空白。 */
.w[data-id="habit"] .hb-list { margin-block: auto; }
.w[data-id="anniv"] .body > .an-list { flex: 1 1 auto; min-height: 0; }
.w[data-id="anniv"] .an-item:only-child {
  height: 100%;
  justify-content: center;
  gap: 6px;
  padding: 14px 16px;
}
.w[data-id="anniv"] .an-item:only-child .an-name { font-size: var(--text-lg); }
.w[data-id="anniv"] .an-item:only-child .an-days { font-size: var(--text-2xl); }
.w[data-id="anniv"] .an-item:only-child .an-sub { font-size: var(--text-xs); }
.w[data-id="anniv"] .an-mid { flex-direction: column; align-items: flex-start; gap: 2px; }
.w[data-id="anniv"] .an-days { font-size: var(--text-lg); }
.w[data-id="review"] .body > :first-child,
.w[data-id="conv"] .body > :first-child { margin-top: auto; }
.w[data-id="review"] .body > :last-child,
.w[data-id="conv"] .body > :last-child { margin-bottom: auto; }


/* ===================================================================
   弹框内样式（QdModal 插槽内容，scoped 仍生效）
   =================================================================== */
.input, .select {
  width: 100%; height: 32px; padding: 0 10px; border-radius: var(--radius-sm);
  border: 1px solid var(--color-border-light); background: var(--color-bg-secondary); color: var(--color-text-primary);
  font-family: inherit; font-size: var(--text-sm); outline: none;
  transition: border-color .12s, box-shadow .12s;
}
.input::placeholder { color: var(--color-text-muted); }
.input:focus, .select:focus { border-color: var(--color-border-focus-soft); }
.select {
  appearance: none; padding-right: 26px;
  background-image: linear-gradient(45deg, transparent 50%, var(--color-text-disabled) 50%), linear-gradient(135deg, var(--color-text-disabled) 50%, transparent 50%);
  background-position: calc(100% - 14px) 13px, calc(100% - 10px) 13px;
  background-size: 4px 4px, 4px 4px; background-repeat: no-repeat;
}
.two-col { display: grid; grid-template-columns: 1fr 1fr; gap: 10px; }
.add-row { display: flex; gap: 8px; margin-top: 10px; }
.add-row .input { flex: 1; min-width: 0; }
.an-add { display: flex; gap: 6px; flex-wrap: wrap; margin-top: 10px; }
.an-add .input { flex: 1; min-width: 120px; height: 32px; }
.an-add .qd-date-picker { flex: 0 0 132px; min-width: 0; }
.an-add .qd-btn { flex-shrink: 0; }

.seg { display: inline-flex; background: var(--color-bg-tertiary); border-radius: var(--radius-full); padding: 2px; gap: 2px; }
.seg-btn { height: 24px; padding: 0 11px; border-radius: var(--radius-full); border: 0; background: transparent; color: var(--color-text-muted); font-size: var(--text-xs); cursor: pointer; font-family: inherit; }
.seg-btn.on { background: var(--color-select-bg); color: var(--color-text-primary); font-weight: 600; box-shadow: inset 0 0 0 1px var(--color-accent-border); }
.frow { display: flex; align-items: center; gap: 10px; min-height: 28px; }
.frow .fl, .frow-lite .fl { width: 64px; flex-shrink: 0; color: var(--color-text-muted); font-size: var(--text-sm); }
.frow .fc { flex: 1; min-width: 0; display: flex; align-items: center; gap: 8px; justify-content: flex-end; flex-wrap: wrap; }
.frow .fc.start { justify-content: flex-start; }
.frow-lite { display: flex; align-items: center; gap: 10px; min-height: 28px; }
.set-rows { display: flex; flex-direction: column; gap: 8px; background: var(--dash-tint-3); border: 1px solid var(--color-border); border-radius: 10px; padding: 10px 12px; }
.fnote { font-size: var(--text-2xs); color: var(--color-text-disabled); line-height: 1.6; }
.fnote-inline { margin-left: 4px; }
.money { display: inline-flex; align-items: center; gap: 4px; color: var(--color-text-disabled); font-size: var(--text-sm); }
.modal-hint { margin-right: auto; font-size: var(--text-xs); color: var(--color-text-disabled); align-self: center; }

.eats-dot { width: 24px; height: 24px; border-radius: 7px; background: var(--color-warning-bg); color: var(--color-warning-ink); font-family: var(--font-mono); font-size: var(--text-2xs); display: inline-flex; align-items: center; justify-content: center; flex-shrink: 0; }
.an-dot, .hb-ico { width: 24px; height: 24px; border-radius: 7px; display: inline-flex; align-items: center; justify-content: center; flex-shrink: 0; }
.an-dot { background: var(--color-danger-bg); color: var(--color-danger-ink); }
.hb-ico { background: var(--color-success-bg); color: var(--color-success-ink); }

.bm-list { display: flex; flex-direction: column; gap: 6px; max-height: 252px; overflow-y: auto; padding-right: 4px; margin-bottom: 4px; }
.bm-row { display: flex; align-items: center; gap: 9px; padding: 7px 8px; border: 1px solid var(--color-border); border-radius: 9px; background: var(--dash-tint-3); }
.bm-row-tx { min-width: 0; flex: 1; display: flex; flex-direction: column; gap: 1px; }
.bm-row-tx b { font-size: var(--text-sm); font-weight: 600; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; color: var(--color-text-primary); }
.bm-row-tx span { font-size: var(--text-xs); color: var(--color-text-disabled); overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.icon-x {
  width: 26px; height: 26px; flex-shrink: 0; border: 0; border-radius: 6px; background: none; color: var(--color-text-disabled);
  display: inline-flex; align-items: center; justify-content: center; cursor: pointer;
}
.icon-x:hover { background: var(--color-danger-bg); color: var(--color-danger-ink); }

/* 卡片设置 */
/* 卡片设置浮层：Teleport 到 body + fixed 锚定卡片（复用 placeFloating） */
.cs-pop {
  position: fixed; z-index: var(--z-settings);
  display: flex; flex-direction: column; gap: var(--space-3);
  width: min(340px, calc(100vw - 24px)); padding: var(--space-5);
  max-height: calc(100vh - 24px); overflow-y: auto;
  background: var(--color-popover-bg); border: 1px solid var(--popover-border-color);
  border-radius: var(--radius-md); box-shadow: var(--shadow-lg);
  color: var(--color-text-primary);
}
.cs-pop > * { flex-shrink: 0; }
.cs-pop-head { display: flex; align-items: center; justify-content: space-between; gap: var(--space-3); }
.cs-pop-title { font-size: var(--text-md); font-weight: 600; color: var(--color-text-primary); min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.cs-pop-foot { display: flex; align-items: center; justify-content: flex-end; gap: var(--space-3); flex-wrap: wrap; }
.set-info { display: flex; gap: 10px; align-items: flex-start; }
.wc-ico { width: 30px; height: 30px; border-radius: 9px; display: inline-flex; align-items: center; justify-content: center; flex-shrink: 0; }
.wc-info { min-width: 0; flex: 1; }
.wc-name { font-size: var(--text-md); font-weight: 600; color: var(--color-text-primary); overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.wc-desc { font-size: var(--text-xs); color: var(--color-text-disabled); line-height: 1.45; margin-top: 2px; }
.wc-meta { font-size: var(--text-2xs); color: var(--color-text-disabled); font-family: var(--font-mono); margin-top: 4px; }
.set-note { font-size: var(--text-xs); color: var(--color-text-disabled); line-height: 1.7; margin-top: 12px; }
.set-size { margin-top: 12px; }
.sz-hd { font-size: var(--text-xs); color: var(--color-text-muted); margin-bottom: 6px; }
.sz-opts { display: flex; flex-wrap: wrap; gap: 8px; }
.sz-opt {
  display: flex; flex-direction: column; align-items: center; gap: 1px;
  min-width: 78px; padding: 7px 12px; border-radius: 9px;
  border: 1px solid var(--color-border); background: transparent; color: var(--color-text-secondary);
  font: inherit; cursor: pointer; transition: border-color .12s, background .12s, color .12s;
}
.sz-opt:hover { border-color: var(--color-border-light); color: var(--color-text-primary); }
.sz-opt.on { border-color: var(--color-accent-border); background: var(--color-accent-bg); color: var(--color-accent-light); }
.sz-wh { font-family: var(--font-mono); font-size: var(--text-md); font-weight: 600; line-height: 1.3; }
.sz-tag { font-size: var(--text-2xs); color: var(--color-text-disabled); }
.sz-opt.on .sz-tag { color: inherit; opacity: .8; }
.sz-hint { font-size: var(--text-xs); color: var(--color-text-disabled); margin-top: 6px; line-height: 1.6; }

/* 倒计时设置弹窗：左预览 · 右 tab（贴近参考编辑面板的深色左右分栏） */
.cs { display: flex; min-height: 470px; }
.cs-left {
  width: 44%; flex-shrink: 0; padding: 2px 18px 2px 0; display: flex; flex-direction: column; gap: 12px;
  border-right: 1px solid var(--dash-tint-6);
}
.cs-cap { display: flex; align-items: center; gap: 6px; font-size: var(--text-xs); color: var(--color-text-muted); }
.cs-cap .pill {
  border: 1px solid var(--color-accent-border); border-radius: var(--radius-full); padding: 4px 12px;
  background: var(--color-accent-bg); color: var(--color-accent-light); display: inline-flex; align-items: center; gap: 5px;
}
.cs-left .pv { margin: auto 0; display: flex; justify-content: center; }
.cs-tip { font-size: var(--text-2xs); color: var(--color-text-disabled); line-height: 1.65; }
.cs-right { flex: 1; min-width: 0; display: flex; flex-direction: column; min-height: 0; padding-left: 20px; }
.cs-tabs { display: flex; gap: 8px; padding: 2px 0 14px; flex-shrink: 0; }
.cs-tab {
  display: inline-flex; align-items: center; gap: 6px; height: 30px; padding: 0 14px; border-radius: var(--radius-full);
  font-size: var(--text-sm); color: var(--color-text-secondary); border: 1px solid var(--color-border); background: transparent; cursor: pointer; font-family: inherit;
}
.cs-tab.on { color: #fff; border-color: var(--color-accent); background: var(--color-accent); font-weight: 600; }
.cs-body { flex: 1; min-height: 0; overflow-y: auto; padding: 0 2px 4px 0; display: flex; flex-direction: column; gap: 10px; }
.cs-group { background: var(--dash-tint-3); border: 1px solid var(--color-border); border-radius: 12px; padding: 12px 14px; display: flex; flex-direction: column; gap: 10px; }
.cs-done {
  flex: 1; height: 38px; border: 0; border-radius: 10px;
  background: var(--color-accent); color: #fff; font-family: inherit; font-size: var(--text-md); font-weight: 600; cursor: pointer;
  transition: filter .12s ease;
}
.cs-done:hover { filter: brightness(1.08); }
.cs-done:active { filter: brightness(.95); }
.cs .input, .cs .select { height: 28px; font-size: var(--text-sm); }
.cs .select { width: auto; min-width: 104px; padding-right: 26px; background-position: calc(100% - 14px) 11px, calc(100% - 10px) 11px; }
.cs .input.time { width: 96px; text-align: center; padding: 0 6px; font-family: var(--font-mono); }
.cs .input.num { width: 62px; text-align: center; padding: 0 6px; font-variant-numeric: tabular-nums; }
.sep { color: var(--color-text-disabled); font-size: var(--text-xs); }
.chips { display: flex; gap: 6px; flex-wrap: wrap; }
.pickchip {
  font-size: var(--text-xs); padding: 3px 10px; border-radius: var(--radius-full);
  background: var(--dash-tint-5); color: var(--color-text-secondary); border: 1px solid transparent; cursor: pointer; font-family: inherit;
}
.pickchip.on { background: var(--color-accent-bg); color: var(--color-accent-light); border-color: var(--color-accent-border); }
.avatars { display: flex; gap: 8px; flex-wrap: wrap; }
.avatar {
  display: inline-flex; align-items: center; gap: 6px; height: 28px; padding: 0 10px 0 4px; border-radius: var(--radius-full);
  background: var(--dash-tint-5); font-size: var(--text-xs); color: var(--color-text-secondary);
  border: 1px solid transparent; cursor: pointer; font-family: inherit;
}
.avatar.on { border-color: var(--color-accent); background: var(--color-accent-bg); color: var(--color-text-primary); }
.avatar .dot { width: 22px; height: 22px; border-radius: 50%; background: var(--color-bg-tertiary); display: inline-flex; align-items: center; justify-content: center; overflow: hidden; flex-shrink: 0; }
.avatar .dot svg, .avatar .dot img { width: 18px; height: 18px; object-fit: contain; display: block; }
.avatar .dot.none { color: var(--color-text-disabled); font-size: var(--text-xs); }
.swatches { display: flex; gap: 6px; flex-wrap: wrap; }
.swatch { width: 28px; height: 28px; border-radius: 8px; position: relative; border: 2px solid transparent; padding: 0; cursor: pointer; }
.swatch.on { border-color: var(--color-accent); }
.swatch.on::after { content: "✓"; position: absolute; inset: 0; display: flex; align-items: center; justify-content: center; color: var(--color-accent-text); font-size: var(--text-sm); font-weight: 700; }
.swatch.s1 { background: var(--dash-skin-s1-bg); }
.swatch.s2 { background: var(--dash-skin-s2-bg); }
.swatch.s3 { background: var(--dash-skin-s3-bg); }
.swatch.s4 { background: var(--dash-skin-s4-bg); }
.swatch.s5 { background: var(--dash-skin-s5-bg); }
.swatch.s6 { background: var(--dash-skin-s6-bg); }
.swatch.s7 { background: var(--dash-skin-s7-bg); }
.swatch.s8 { background: var(--dash-skin-s8-bg); }
.rng { flex: 1; accent-color: var(--color-accent); height: 16px; min-width: 80px; }
.rng-val { width: 34px; text-align: right; font-size: var(--text-xs); color: var(--color-text-muted); font-variant-numeric: tabular-nums; }
.dots { display: flex; gap: 8px; align-items: center; flex-wrap: wrap; }
.dotc { width: 17px; height: 17px; border-radius: 50%; border: 2px solid transparent; padding: 0; cursor: pointer; flex-shrink: 0; }
.dotc.on { box-shadow: 0 0 0 2px var(--color-accent); }
.dotc.c-auto { background: conic-gradient(var(--dash-cd-fcol-white) 0 25%, var(--dash-cd-fcol-purple) 0 50%, var(--dash-skin-s1-bg) 0 75%, var(--color-accent) 0); border-color: var(--dash-tint-25); }
.dotc.c-white { background: var(--dash-cd-fcol-white); }
.dotc.c-purple { background: var(--color-violet-ink); }
.dotc.c-blue { background: var(--color-accent); }
.dotc.c-pink { background: var(--color-git-lane-5); }
.dotc.c-orange { background: var(--color-orange-ink); }
.dotc.c-green { background: var(--color-success); }

/* 倒计时预览卡（组件设置弹窗） */
.pvcd {
  position: relative; width: 100%; max-width: 380px; border-radius: 16px; padding: 14px 15px 15px;
  overflow: hidden; background: var(--cd-bg, var(--color-card-bg));
  color: var(--cd-font, var(--cd-ink, var(--color-text-primary)));
  border: 1px solid var(--color-hairline); text-align: left;
  box-shadow: 0 12px 30px rgba(0, 0, 0, .22);
}
.pvcd.skin-s1 {
  border-color: var(--dash-skin-s1-edge, rgba(255, 255, 255, .42));
  backdrop-filter: blur(14px); -webkit-backdrop-filter: blur(14px);
}
.pvcd-head { display: flex; align-items: center; justify-content: space-between; gap: 8px; }
.pvcd-label { font-size: var(--text-xs); font-weight: 600; opacity: .94; }
.pvcd-date { font-size: var(--text-2xs); opacity: .8; }
.pvcd-hero { position: relative; display: flex; align-items: flex-start; min-height: 124px; margin-top: 6px; }
.pvcd-hero-tx { flex: 1; min-width: 0; padding-top: 6px; }
.pvcd.has-mascot .pvcd-hero-tx { max-width: calc(100% - 110px); }
.pvcd-time {
  font-family: var(--font-mono); font-size: var(--text-4xl); font-weight: 800;
  letter-spacing: -1px; line-height: 1.08; font-variant-numeric: tabular-nums;
  text-shadow: 0 2px 10px rgba(96, 44, 112, .18);
}
.pvcd-bar { height: 6px; border-radius: var(--radius-full); background: var(--cd-bar, var(--dash-tint-10)); overflow: hidden; margin-top: 8px; }
.pvcd-bar i { display: block; height: 100%; border-radius: inherit; background: linear-gradient(90deg, #60a5fa, var(--cd-accent, #3b82f6)); }
.pvcd-meta { display: flex; align-items: center; justify-content: space-between; gap: 4px; font-size: var(--text-2xs); opacity: .88; margin-top: 6px; white-space: nowrap; }
.pvcd-pct { padding: 1px 8px; border-radius: var(--radius-full); background: var(--cd-accent, var(--color-accent)); color: #fff; opacity: 1; font-weight: 600; }
.pvcd-mascot {
  position: absolute; right: -2px; top: 2px; width: 108px; height: 122px;
  filter: drop-shadow(0 6px 10px rgba(94, 45, 88, .22));
}
.pvcd-mascot svg, .pvcd-mascot img { width: 100%; height: 100%; object-fit: contain; display: block; }
.pvcd-minis { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 7px; margin-top: 10px; }
.pvcd-mini {
  background: var(--cd-mini, var(--color-bg-tertiary)); border-radius: 10px; padding: 8px 10px 7px;
  display: flex; flex-direction: column; gap: 2px; min-width: 0;
  border: 1px solid rgba(255, 255, 255, .18); backdrop-filter: blur(8px); -webkit-backdrop-filter: blur(8px);
}
.pvcd-mini .pm1 { font-size: var(--text-2xs); opacity: .88; display: inline-flex; align-items: center; gap: 5px; white-space: nowrap; }
.pvcd-mini .pm2 { font-size: var(--text-xl); font-weight: 800; font-variant-numeric: tabular-nums; white-space: nowrap; overflow: hidden; text-overflow: ellipsis; line-height: 1.25; }
.pvcd-mini .pm3 { font-size: var(--text-2xs); opacity: .72; white-space: nowrap; overflow: hidden; text-overflow: ellipsis; }

/* ---- 响应式：只调弹框与卡内列数；总览列数与格宽随窗口动态计算 ---- */
@media (max-width: 900px) {
  .next-grid { grid-template-columns: 1fr; }
  .cs { flex-direction: column; }
  .cs-left { width: auto; padding: 0 0 14px; border-right: 0; border-bottom: 1px solid var(--dash-tint-6); }
  .cs-right { min-height: 320px; padding-left: 0; }
  .two-col { grid-template-columns: 1fr; }
  .lp-all { grid-template-columns: 1fr; }
}
@media (max-width: 640px) {
  .lp-grid { grid-template-columns: repeat(4, minmax(0, 1fr)); }
  .w.is-w9[data-id="todo"] .body,
  .w.is-w9[data-id="monitor"] .body,
  .w.is-w9[data-id="hot"] .body,
  .w.is-w9[data-id="notes"] .notes,
  .w.is-w9[data-id="shelf"] .body,
  .w.is-w9[data-id="scripts"] .body,
  .w.is-w9[data-id="mail"] .body,
  .w.is-w9[data-id="ports"] .body,
  .w.is-w9[data-id="resident"] .body,
  .w.is-w9[data-id="git"] .body,
  .w.is-w9[data-id="schedule"] .body,
  .w.is-w9[data-id="netact"] .body,
  .w.is-w9[data-id="sysres"] .res-grid,
  .w.is-w9[data-id="habit"] .hb-list,
  .w.is-w9[data-id="anniv"] .an-list { grid-template-columns: 1fr; }
  .w.is-w9[data-id="review"] .rv-grid { grid-template-columns: repeat(2, minmax(0, 1fr)); }
  .w.is-w9[data-id="next"] .next-grid { grid-template-columns: 1fr; }
  .cd-minis { max-width: 100%; }
  .cd-mascot { display: none; }
  .cd-bar-row { max-width: 100%; }
}
</style>
