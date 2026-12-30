<script lang="ts">
// 模块级缓存：组件卸载/重挂载时预填上次的检测结果，避免「空 → 加载」的闪烁。
// 仅缓存只读检测结果，瞬态标志（installing/settingUp/updating）由组件实例自身复位。
let cachedDshStatus: Record<string, unknown> | null = null
let cachedDshSvc: Record<string, unknown> | null = null
</script>

<script setup lang="ts">
import { eventData } from '../utils/eventData'
import { downloadBlob } from '../utils/download'
import { ref, computed, watch, inject, onMounted, onUnmounted, nextTick } from 'vue'
import { usePollScheduler } from '../composables/usePollScheduler'
import { useI18n } from 'vue-i18n'
import { Terminal, Download, ExternalLink, Plug, CheckCircle2, AlertCircle, Copy, FileDown, Trash2, RefreshCw, Loader2 } from '@lucide/vue'
import ConfirmDialog from './ConfirmDialog.vue'
import { Events, Browser } from '@wailsio/runtime'
import { unwrap } from '../utils/api'
import { copyToClipboard } from '../utils/clipboard'
import { getErrorMessage } from '../utils/error'
import { logErr } from '../utils/logger'
import { RevealInExplorer } from '../../bindings/quickdock/services/system/systemservice'
import {
  DetectNodeEnv,
  SetupDSH,
  OpenDSHWindow,
  DSHInstallPlugin,
  DSHListPlugins,
  DSHRemovePlugin,
  CheckDSHUpdate,
  UpdateDSH,
  DSHStatus,
  DSHStart,
  DSHStop,
  DSHUpdateAllPlugins,
  DSHRollbackPlugins,
  DSHCheckPluginUpdates,
  DSHUninstall,
  CheckDSHWebView2,
} from '../../bindings/quickdock/services/dsh/dshservice'
import type { ToastAPI } from '../types'

const { t } = useI18n()
const toast = inject<ToastAPI>('toast')!

const props = defineProps<{ visible: boolean; embedded?: boolean }>()
const emit = defineEmits<{ (e: 'goto', id: string): void }>()

interface NodeEnvStatus {
  nodeFound: boolean
  npxFound: boolean
  nodeSupport?: boolean
  nodeVersion: string
  npxVersion: string
  nodePath: string
  dshInstalled: boolean
  dshPath: string
  dshHome: string
  dshVersion?: string
  latestDshVersion?: string
  dshUpdateAvailable?: boolean
  installing: boolean
  message?: string
}

interface DshProgress {
  stage: string
  written: number
  total: number
  message: string
}

interface DSHStatusInfo {
  running: boolean
  autoStart: boolean
  port: number
  url: string
}

interface PluginUpdateInfo {
  name: string
  current: string
  latest: string
}

/** profile package.json 里的一条插件（后端 DSHListPlugins 的返回项）。 */
interface DSHPluginInfo {
  name: string
  version: string
  isGit: boolean
  isLocal: boolean
}

const status = ref<NodeEnvStatus | null>(cachedDshStatus as NodeEnvStatus | null)
const settingUp = ref(false)
const updating = ref(false)
const checkingUpdate = ref(false)
const dshSvc = ref<DSHStatusInfo | null>(cachedDshSvc ? { ...(cachedDshSvc as object) } as DSHStatusInfo : null)
const svcBusy = ref(false) // 启动/停止操作进行中
const uninstalling = ref(false) // 卸载进行中
const showUninstallConfirm = ref(false) // 卸载二次确认弹窗
const progress = ref<DshProgress | null>(null)
const logs = ref<{ level: string; message: string }[]>([])
const logBox = ref<HTMLElement | null>(null)
// 承载 dsh 窗口的 WebView2 运行时版本检测结果（进入面板/点击打开时校验，
// 版本过低会致 dsh 前端反复 "connection lost"，需提示用户升级内核）。
const webview2 = ref<{ ok: boolean; version: string; minVersion: string } | null>(null)
// 仅当版本「已知过低」才拦截打开；unknown（检测不到）不拦截，交由 Wails 建窗时的明确报错。
const wvTooOld = computed(() => !!webview2.value && !webview2.value.ok && webview2.value.version !== 'unknown')
const wvShowBanner = computed(() => !!webview2.value && !webview2.value.ok)
const msg = ref('')
const msgError = ref(false)
let msgTimer: ReturnType<typeof setTimeout> | null = null

interface DshLog {
  level: string
  message: string
}

const dshReady = computed(() => !!status.value?.dshInstalled && !!status.value?.nodeFound && status.value?.nodeSupport !== false)

const pluginBtnTitle = computed(() => {
  if (!dshReady.value) return t('dshNeedInstall')
  if (installingPlugin.value) return t('dshPluginInstalling')
  return ''
})

const progressPercent = computed(() => {
  if (!progress.value || progress.value.total <= 0) return 0
  return Math.min(100, Math.round((progress.value.written / progress.value.total) * 100))
})

const stageText = computed(() => {
  const s = progress.value?.stage
  if (s === 'download-node') return t('dshDownloadingNode')
  if (s === 'extract-node') return t('dshExtractingNode')
  if (s === 'install-dsh') return t('dshInstalling')
  if (s === 'update-dsh') return t('dshUpdating')
  if (s === 'done') return t('dshReady')
  if (s === 'error') return t('dshError')
  return ''
})

function showMsg(text: string, isError = false) {
  msg.value = text
  msgError.value = isError
  if (msgTimer !== null) clearTimeout(msgTimer)
  msgTimer = setTimeout(() => { msg.value = ''; msgError.value = false }, 5000)
}

// 在文件资源管理器中打开路径（目录直接打开，文件高亮选中）。
async function reveal(path: string) {
  if (!path) return
  try {
    unwrap(await RevealInExplorer(path))
  } catch (e) {
    showMsg(getErrorMessage(e), true)
  }
}

async function refresh() {
  try {
    const res = unwrap<NodeEnvStatus>(await DetectNodeEnv())
    status.value = res
    cachedDshStatus = res as unknown as Record<string, unknown>
  } catch (e) {
    showMsg(getErrorMessage(e), true)
  }
}

async function checkUpdate() {
  if (checkingUpdate.value || !status.value?.dshInstalled || updating.value || settingUp.value) return
  checkingUpdate.value = true
  try {
    const res = unwrap<NodeEnvStatus>(await CheckDSHUpdate())
    if (res && status.value) status.value = { ...status.value, ...res }
  } catch (e) {
    // 离线/超时必须给可见反馈，否则用户分不清「没有更新」和「检测失败」。
    // checkingUpdate 在 finally 里复位，按钮随即恢复可点。
    showMsg(t('dshCheckUpdateFailed'), true)
    logErr('SettingsDSH.checkUpdate', e)
  } finally {
    checkingUpdate.value = false
  }
}

async function updateDSH() {
  if (updating.value || settingUp.value) return
  updating.value = true
  progress.value = null
  logs.value = []
  try {
    unwrap(await UpdateDSH())
  } catch (e) {
    updating.value = false
    showMsg(getErrorMessage(e), true)
  }
}

async function setup() {
  if (settingUp.value || updating.value) return
  settingUp.value = true
  progress.value = null
  logs.value = []
  try {
    unwrap(await SetupDSH())
  } catch (e) {
    settingUp.value = false
    showMsg(getErrorMessage(e), true)
  }
}

async function checkWebView2() {
  if (!status.value?.dshInstalled) {
    webview2.value = null
    return
  }
  try {
    const res = unwrap<{ ok: boolean; version: string; minVersion: string }>(await CheckDSHWebView2())
    if (res) webview2.value = res
  } catch {
    // 检测失败（后端未就绪/异常）静默，不阻断其余 UI；未知版本不拦截打开
    webview2.value = null
  }
}

async function openDSH() {
  try {
    // 打开前先校验 WebView2 版本：已知过低会导致 dsh 窗口内「connection lost」无限重连，
    // 不如先拦下来给出明确升级提示，避免用户对着死页面反复重试。
    if (!webview2.value) await checkWebView2()
    if (wvTooOld.value && webview2.value) {
      showMsg(t('dshWebView2TooOld', { version: webview2.value.version, min: webview2.value.minVersion }), true)
      return
    }
    const res = unwrap<{ url: string }>(await OpenDSHWindow())
    if (!res) return
  } catch (e) {
    showMsg(getErrorMessage(e), true)
  }
}

// —— dsh web 服务运行状态 / 开关 / 自动启动 ——

async function loadDSHStatus() {
  try {
    const res = unwrap<DSHStatusInfo | null>(await DSHStatus())
    // 缓存与组件实例各持一份拷贝：避免 UI 直接改写 dshSvc.value.running 等字段时污染模块级
    // 缓存，导致离开页面再回来复用被污染的陈旧状态（见 toggleService 对 running 的即时置位）。
    if (res) { const c = { ...res }; dshSvc.value = c; cachedDshSvc = c as unknown as Record<string, unknown> }
  } catch (e) {
    // 查询失败静默（如后端未就绪），不影响其余 UI
  }
}

// 启动的兜底复位定时器：后端异步执行启动，正常经 quickdock:dsh:started 事件复位
// svcBusy；若事件丢失（极端时序），30s 后强制复位避免启动按钮永久卡「启动中…」
let startFallbackTimer: ReturnType<typeof setTimeout> | null = null
function clearStartFallbackTimer() {
  if (startFallbackTimer !== null) {
    clearTimeout(startFallbackTimer)
    startFallbackTimer = null
  }
}

async function toggleService(start: boolean) {
  if (svcBusy.value) return
  svcBusy.value = true
  try {
    if (start) {
      unwrap(await DSHStart())
      // 后端异步启动：svcBusy 保持到 quickdock:dsh:started 事件到达，期间按钮显示「启动中…」，
      // 过程与结果实时输出到下方日志面板；事件丢失由 30s 兜底定时器复位
      clearStartFallbackTimer()
      startFallbackTimer = setTimeout(() => { svcBusy.value = false }, 30000)
    } else {
      unwrap(await DSHStop())
      // 即时反馈：先置为已停止，避免后端状态刷新（1.2s 后）前仍显示"运行中"
      if (dshSvc.value) dshSvc.value.running = false
      showMsg(t('dshServiceStopped'))
      // dsh 进程停止是异步的，延迟刷新一次状态
      setTimeout(loadDSHStatus, 1200)
    }
  } catch (e) {
    showMsg(getErrorMessage(e), true)
    loadDSHStatus()
  } finally {
    if (!start) svcBusy.value = false
  }
}

// 卸载 DeepSeek Harness：先弹二次确认，确认后调后端 DSHUninstall，
// 后端停服务 + 删软件包目录 + 删数据目录（profile/会话/配置）+ 清 token，
// 结果经 quickdock:dsh:uninstall 事件回传。
function askUninstall() {
  if (uninstalling.value) return
  showUninstallConfirm.value = true
}

async function confirmUninstall() {
  showUninstallConfirm.value = false
  if (uninstalling.value) return
  uninstalling.value = true
  try {
    await DSHUninstall()
  } catch (e) {
    uninstalling.value = false
    showMsg(getErrorMessage(e), true)
  }
}

function onUninstallEvent(payload: unknown) {
  const p = eventData<{ stage: string; message?: string }>(payload)
  if (!p) return
  if (p.stage === 'done') {
    uninstalling.value = false
    showMsg(t('dshUninstalled'))
    // 卸载完成：重新检测，dshInstalled 会变 false，按钮/状态翻回未安装
    refresh().then(() => loadDSHStatus())
  } else if (p.stage === 'error') {
    uninstalling.value = false
    showMsg(p.message || t('dshUninstallFailed'), true)
  }
}

const pluginName = ref('')
const installingPlugin = ref(false)
const updatingPlugins = ref(false) // 一键更新全部插件进行中
const checkingPluginUpdates = ref(false)
const pluginUpdates = ref<PluginUpdateInfo[]>([]) // 预检：有可用更新的 registry 插件
const pluginBackup = ref('') // 最近一次更新的备份路径（非空时回滚按钮可用）
async function installPlugin() {
  if (installingPlugin.value) return
  // 兼容粘贴完整命令（`dsh plugin --profile web add <name>`）：提取末尾插件名；
  // 输入为空时默认装 dshmarket
  let name = pluginName.value.trim()
  const addIdx = name.toLowerCase().lastIndexOf('add ')
  if (addIdx >= 0) name = name.slice(addIdx + 4).trim()
  name = name.split(/\s+/)[0] || ''
  if (!name) name = 'dshmarket'
  installingPlugin.value = true
  logs.value = []
  try {
    unwrap(await DSHInstallPlugin(name))
  } catch (e) {
    installingPlugin.value = false
    showMsg(getErrorMessage(e), true)
  }
}

// ---- 已安装插件列表 ----
//
// 后端只提供了「装」与「更新」：插件装进去就再也看不见，用户想问"我到底装了哪些、
// 某个不想要了怎么删"都没有入口。列表直接读 profile 的 package.json（dsh plugin add
// 改的就是它），卸载走同一条 CLI 通路（dsh plugin --profile web remove），
// 与安装共享日志面板和完成事件。
const installedPlugins = ref<DSHPluginInfo[]>([])
const loadingPlugins = ref(false)
const removingPlugin = ref('') // 正在卸载的插件名，非空即禁用整行按钮

async function loadPlugins() {
  if (loadingPlugins.value) return
  loadingPlugins.value = true
  try {
    const list = unwrap<DSHPluginInfo[]>(await DSHListPlugins())
    installedPlugins.value = list || []
  } catch (e) {
    // 读不到不该刷红：profile 还没初始化时会返回空列表，真正的错误才记一行日志
    installedPlugins.value = []
    logErr('dsh.listPlugins', e)
  } finally {
    loadingPlugins.value = false
  }
}

async function removePlugin(name: string) {
  if (removingPlugin.value) return
  if (!(await toast.confirm(t('dshPluginRemoveConfirm', { name })))) return
  removingPlugin.value = name
  logs.value = []
  try {
    unwrap(await DSHRemovePlugin(name))
  } catch (e) {
    removingPlugin.value = ''
    showMsg(getErrorMessage(e), true)
  }
}

// 预检：查 registry 插件（git 依赖不纳入）是否有可用更新
async function checkPluginUpdates() {
  if (checkingPluginUpdates.value || !dshReady.value) return
  checkingPluginUpdates.value = true
  try {
    const list = unwrap<PluginUpdateInfo[]>(await DSHCheckPluginUpdates())
    pluginUpdates.value = list || []
    if (pluginUpdates.value.length) {
      showMsg(t('dshPluginUpdatesAvailable', { n: pluginUpdates.value.length }))
    } else {
      showMsg(t('dshNoPluginUpdates'))
    }
  } catch (e) {
    showMsg(getErrorMessage(e), true)
  } finally {
    checkingPluginUpdates.value = false
  }
}

// 一键更新全部插件（保守：按 semver 范围升级，固定版不动；升级前自动备份）
async function updateAllPlugins() {
  if (updatingPlugins.value) return
  updatingPlugins.value = true
  pluginUpdates.value = []
  logs.value = []
  try {
    unwrap(await DSHUpdateAllPlugins())
  } catch (e) {
    updatingPlugins.value = false
    showMsg(getErrorMessage(e), true)
  }
}

// 一键回滚到最近一次更新前的备份
async function rollbackPlugins() {
  if (!pluginBackup.value || updatingPlugins.value) return
  updatingPlugins.value = true
  logs.value = []
  try {
    unwrap(await DSHRollbackPlugins())
  } catch (e) {
    updatingPlugins.value = false
    showMsg(getErrorMessage(e), true)
  }
}

// 服务地址：能点开、能复制。原来只当纯文本渲染，想进管理界面只能自己
// 抄一遍 URL 到浏览器地址栏。
async function openServiceUrl() {
  const u = dshSvc.value?.url
  if (!u) return
  try {
    await Browser.OpenURL(u)
  } catch (e) {
    showMsg(getErrorMessage(e), true)
  }
}

async function copyServiceUrl() {
  const u = dshSvc.value?.url
  if (!u) return
  if (await copyToClipboard(u)) toast.success(t('copied'))
  else showMsg(t('copyFailed'), true)
}

// 日志导出：只有"复制"时，想留档排查得先粘到别处再存盘。
function exportLogs() {
  if (!logs.value.length) return
  const stamp = new Date().toISOString().slice(0, 19).replace(/[:T]/g, '-')
  const text = logs.value
    .map((l) => `[${new Date().toLocaleTimeString()}] ${l.level === 'error' ? 'ERROR' : 'INFO'} ${l.message}`)
    .join('\r\n')
  const blob = new Blob(['\uFEFF' + text], { type: 'text/plain;charset=utf-8;' })
  downloadBlob(`dsh-${stamp}.log`, blob)
}

async function copyLogs() {
  if (!logs.value.length) return
  const text = logs.value.map((l) => (l.level === 'error' ? '✗ ' : '› ') + l.message).join('\n')
  if (await copyToClipboard(text)) {
    toast.success(t('copied'))
  } else {
    showMsg(t('copyFailed'), true)
  }
}

let offProgress: (() => void) | null = null
let offLog: (() => void) | null = null
let offPlugin: (() => void) | null = null
let offRollback: (() => void) | null = null
let offExited: (() => void) | null = null
let offUninstall: (() => void) | null = null
let offStarted: (() => void) | null = null

// 运行状态轮询：dsh 进程可能被任务管理器/崩溃/其它工具的清理脚本结束，
// 只在「进页 + 操作后」查一次的话，状态会永远停在"运行中"。
// 仅在页面可见时跑，设置页关着就别占 IPC。
// 走统一调度器：窗口隐藏时自动暂停，卸载时由 stopStatusPolling 收口。
const statusPoller = usePollScheduler(() => { void loadDSHStatus() }, { interval: 5000 })
function startStatusPolling() {
  statusPoller.start()
}
function stopStatusPolling() {
  statusPoller.stop()
}
onMounted(() => {
  offProgress = Events.On('quickdock:dsh:progress', (payload) => {
    const p = (payload?.data ?? payload) as DshProgress
    progress.value = p
    if (p.stage === 'done') {
      settingUp.value = false
      updating.value = false
      progress.value = null
      showMsg(t('dshReady'))
      // 更新完成后服务可能被自动重启（新版本生效），延迟刷新运行状态
      setTimeout(loadDSHStatus, 1200)
      refresh().then(() => { if (dshReady.value) { checkUpdate(); void loadPlugins() } })
    } else if (p.stage === 'error') {
      settingUp.value = false
      updating.value = false
      showMsg(p.message || t('dshError'), true)
    }
  })
  offLog = Events.On('quickdock:dsh:log', (payload) => {
    const l = (payload?.data ?? payload) as DshLog
    logs.value.push(l)
    // 防止长时间运行的日志面板内存/DOM 无限增长：只保留最近 500 行
    if (logs.value.length > 500) logs.value.splice(0, logs.value.length - 500)
    nextTick(() => {
      if (logBox.value) logBox.value.scrollTop = logBox.value.scrollHeight
    })
  })
  offPlugin = Events.On('quickdock:dsh:plugin', (payload) => {
    const p = (payload?.data ?? payload) as { ok: boolean; backup?: string; kind?: string }
    if (p?.kind === 'update') {
      // 一键更新全部插件完成
      updatingPlugins.value = false
      if (p.ok && p.backup) pluginBackup.value = p.backup
      if (!p.ok) showMsg(t('dshPluginError'), true)
      void loadPlugins() // 版本号可能变了，列表跟着刷
    } else if (p?.kind === 'remove') {
      removingPlugin.value = ''
      if (!p?.ok) showMsg(t('dshPluginError'), true)
      else showMsg(t('dshPluginRemoved'))
      void loadPlugins()
    } else {
      // 安装单个插件完成
      installingPlugin.value = false
      if (!p?.ok) showMsg(t('dshPluginError'), true)
      else void loadPlugins()
    }
  })
  offRollback = Events.On('quickdock:dsh:plugin-rollback', (payload) => {
    const p = (payload?.data ?? payload) as { ok: boolean }
    updatingPlugins.value = false
    if (p?.ok) {
      pluginBackup.value = ''
      pluginUpdates.value = []
      showMsg(t('dshRollbackDone'))
    } else {
      showMsg(t('dshRollbackFailed'), true)
    }
  })
  // 进程意外退出：后端 reaper 已经清过内存状态，这一查必定读到 false，
  // 所以不必等下一个轮询周期，用户当场就能看到状态翻成"已停止"。
  offExited = Events.On('quickdock:dsh:exited', (payload) => {
    const p = (payload?.data ?? payload) as { message?: string } | undefined
    void loadDSHStatus()
    showMsg(p?.message || t('dshServiceCrashed'), true)
  })
  // 卸载进度：done/error 时复位按钮并刷新状态
  offUninstall = Events.On('quickdock:dsh:uninstall', onUninstallEvent)
  // 启动结果（后端 DSHStart 异步执行完毕）：复位 svcBusy 并刷新运行状态。
  // 成功/失败都已在后端写入日志面板，这里只做按钮与状态的收尾。
  offStarted = Events.On('quickdock:dsh:started', (payload) => {
    const p = (payload?.data ?? payload) as { ok: boolean; url?: string; message?: string }
    clearStartFallbackTimer()
    svcBusy.value = false
    loadDSHStatus()
    if (p.ok) showMsg(t('dshServiceRunning'))
    else showMsg(p.message || t('dshServiceCrashed'), true)
  })
})
onUnmounted(() => {
  offProgress?.(); offLog?.(); offPlugin?.(); offRollback?.(); offExited?.(); offUninstall?.(); offStarted?.()
  clearStartFallbackTimer()
  stopStatusPolling()
})

let checkRanOnce = false
/**
 * 统一复位所有「忙碌中」标志。
 *
 * 这些标志只在完成事件里收尾；后端异常退出或事件通道没建起来时事件不会来，
 * 按钮就永久禁用（而且离开再回来也不会恢复）。进入本页时一律清零，
 * 真实状态由 refresh / polling 重新取。
 */
function resetBusyFlags() {
  installingPlugin.value = false
  updatingPlugins.value = false
  settingUp.value = false
  updating.value = false
  uninstalling.value = false
  removingPlugin.value = ''
}

watch(() => props.visible, async (v) => {
  if (v) {
    // 重新进入本页时复位安装/更新/卸载状态，避免上次卡死的事件遗漏导致按钮永久禁用
    resetBusyFlags()
    await refresh()
    loadDSHStatus()
    // 已装插件列表只在进入页面时读一次 package.json（本地文件，无网络）；
    // 之后由安装/卸载/更新完成事件负责刷新，不必轮询。
    if (dshReady.value) void loadPlugins()
    if (status.value?.dshInstalled) checkWebView2()
    startStatusPolling()
    if (!checkRanOnce && dshReady.value) {
      checkRanOnce = true
      checkUpdate() // 进入页面静默自动检测一次新版本
    }
  } else {
    stopStatusPolling()
  }
}, { immediate: true })
</script>

<template>
  <div :class="['section', { embedded: !!props.embedded }]">
    <!-- 非嵌入（设置页）时只保留标题；描述文案已去掉 -->
    <h3 v-if="!props.embedded" class="section-title"><Terminal :size="16" class="qd-icon-inline" />{{ t('navDsh') }}</h3>

    <!-- 状态卡（含检测到的安装位置） -->
    <div class="dsh-status">
      <div class="dsh-status-row">
        <div class="dsh-status-left">
          <span class="dsh-status-label">Node.js</span>
          <span v-key-click v-if="status?.nodePath" class="dsh-status-path clickable" :title="t('openInExplorer') + ': ' + status.nodePath" @click="reveal(status.nodePath)">{{ status.nodePath }}</span>
        </div>
        <span :class="['dsh-badge', { ok: status?.nodeFound }]">
          <component :is="status?.nodeFound ? CheckCircle2 : AlertCircle" :size="13" />
          {{ status?.nodeFound ? t('dshInstalled') : t('dshNotInstalled') }}
        </span>
      </div>
      <div class="dsh-status-row">
        <div class="dsh-status-left">
          <span class="dsh-status-label">npx</span>
          <span v-if="status?.nodePath && status?.npxFound" class="dsh-status-path">{{ t('dshSameAsNode') }}</span>
        </div>
        <span :class="['dsh-badge', { ok: status?.npxFound }]">
          <component :is="status?.npxFound ? CheckCircle2 : AlertCircle" :size="13" />
          {{ status?.npxFound ? t('dshInstalled') : t('dshNotInstalled') }}
        </span>
      </div>
      <div class="dsh-status-row">
        <div class="dsh-status-left">
          <span class="dsh-status-label">DeepSeek Harness</span>
          <span v-key-click v-if="status?.dshPath" class="dsh-status-path clickable" :title="t('openInExplorer') + ': ' + status.dshPath" @click="reveal(status.dshPath)">{{ status.dshPath }}</span>
          <span v-key-click v-if="status?.dshHome" class="dsh-status-path dsh-status-home clickable" :title="t('openInExplorer') + ': ' + status.dshHome" @click="reveal(status.dshHome)">DSH_HOME: {{ status.dshHome }}</span>
        </div>
        <span :class="['dsh-badge', { ok: status?.dshInstalled }]">
          <component :is="status?.dshInstalled ? CheckCircle2 : AlertCircle" :size="13" />
          {{ status?.dshInstalled ? (status.dshVersion ? 'v' + status.dshVersion : t('dshInstalled')) : t('dshNotInstalled') }}
        </span>
      </div>
    </div>

    <!-- Node 未安装：引导至 Node.js 分组安装 -->
    <p v-if="!status?.nodeFound" class="dsh-node-hint">
      {{ t('dshNodeInstallHint') }}
      <a href="#" class="dsh-goto-link" @click.prevent="emit('goto', 'node')">{{ t('dshGotoNode') }}</a>
    </p>

    <!-- 检测到的问题提示 -->
    <p v-if="status?.message" class="result-hint qd-mt-2" >{{ status.message }}</p>

    <!-- WebView2 版本过低：打开 dsh 会卡在 connection lost，提前红字警示并拦截打开 -->
    <p v-if="wvShowBanner" class="result-hint error qd-mt-2 qd-lh-relaxed" >
      <template v-if="webview2?.version === 'unknown'">{{ t('dshWebView2Missing') }}</template>
      <template v-else>{{ t('dshWebView2TooOld', { version: webview2!.version, min: webview2!.minVersion }) }}</template>
    </p>

    <!-- dsh web 服务运行状态 / 启停按钮（dsh 已安装时显示）；常驻开关在环境管理页头 -->
    <div v-if="status?.dshInstalled" class="dsh-status qd-mt-3" >
      <div class="dsh-status-row">
        <div class="dsh-status-left">
          <span class="dsh-status-label">{{ t('dshLatestVersion') }}: {{ status?.latestDshVersion || '—' }}</span>
          <span
            class="qd-strong"
            :class="['dsh-update-badge', { ok: dshSvc?.running }]"
          >
            <span class="dsh-dot" :class="{ on: dshSvc?.running }" />
            {{ dshSvc && dshSvc.running ? t('dshServiceRunning') : t('dshServiceStopped') }}
          </span>
          <span v-if="dshSvc?.running && dshSvc.url" class="dsh-url">
            <a class="dsh-status-path dsh-url-link" href="#" :title="t('dshOpenInBrowser')" @click.prevent="openServiceUrl">{{ dshSvc.url }}</a>
            <button class="dsh-url-copy" :title="t('copy')" @click="copyServiceUrl"><Copy :size="11" /></button>
          </span>
        </div>
        <div class="action-row qd-shrink-0" >
          <button
            v-if="dshSvc && dshSvc.running"
            class="btn btn-secondary"
            :disabled="svcBusy || settingUp || updating"
            @click="toggleService(false)"
          >
            {{ svcBusy ? t('dshServiceStopping') : t('dshServiceStop') }}
          </button>
          <button
            v-else
            class="btn btn-secondary"
            :disabled="svcBusy || settingUp || updating || !dshReady"
            @click="toggleService(true)"
          >
            {{ svcBusy ? t('dshServiceStarting') : t('dshServiceStart') }}
          </button>
        </div>
      </div>
      <!-- 常驻开关已上移到环境管理页头（与其它运行时同构的 QdSwitch），此处不再重复 -->
    </div>

    <!-- 版本更新（dsh 已安装时显示） -->
    <div v-if="status?.dshInstalled" class="update-row qd-mt-3" >
      <div class="action-row">
        <button class="btn btn-secondary" :disabled="checkingUpdate || updating || settingUp" @click="checkUpdate">
          {{ checkingUpdate ? t('dshCheckingUpdate') : t('dshCheckUpdate') }}
        </button>
        <button v-if="status?.dshUpdateAvailable" class="btn btn-primary" :disabled="updating || settingUp" @click="updateDSH">
          <Download :size="13" />
          {{ updating ? t('dshUpdating') : t('dshUpdateNow') }}
        </button>
      </div>
    </div>

    <!-- 卸载（dsh 已安装时显示） -->
    <div v-if="status?.dshInstalled" class="update-row qd-mt-3" >
      <div class="action-row">
        <button
          class="btn btn-danger"
          :disabled="uninstalling || svcBusy || settingUp || updating"
          @click="askUninstall"
        >
          {{ uninstalling ? t('dshUninstalling') : t('dshUninstall') }}
        </button>
      </div>
      <p class="dsh-update-hint">{{ t('dshUninstallHint') }}</p>
    </div>

    <!-- 一键安装 / 打开 -->
    <div class="action-row qd-mt-4" >
      <button class="btn btn-primary" :disabled="settingUp || dshReady" @click="setup">
        <Download :size="13" />
        {{ settingUp ? (stageText || t('dshSettingUp')) : (dshReady ? t('dshInstalled') : t('dshInstall')) }}
      </button>
      <button class="btn btn-secondary" :disabled="!dshReady" @click="openDSH">
        <ExternalLink :size="13" />
        {{ t('dshOpen') }}
      </button>
    </div>

    <!-- 安装插件：输入插件名 -->
    <div class="plugin-row qd-mt-3" >
      <input
        v-model="pluginName"
        class="plugin-input"
        :placeholder="t('dshPluginPlaceholder')"
        :disabled="!dshReady || installingPlugin"
        @keyup.enter="installPlugin"
      />
      <button class="btn btn-secondary" :disabled="!dshReady || installingPlugin" @click="installPlugin" :title="pluginBtnTitle">
        <Plug :size="13" />
        {{ installingPlugin ? t('dshPluginInstalling') : t('dshInstallPlugin') }}
      </button>
    </div>

    <!-- 已装插件列表：此前插件装进去在界面上再也查不到、也删不掉（"只进不出"） -->
    <div v-if="status?.dshInstalled" class="dsh-plugin-list">
      <div class="dsh-plugin-head">
        <span class="dsh-plugin-title">{{ t('dshPluginsTitle') }}</span>
        <span v-if="installedPlugins.length" class="dsh-plugin-count">{{ installedPlugins.length }}</span>
        <button class="dsh-plugin-reload" :disabled="loadingPlugins" :title="t('refresh')" @click="loadPlugins">
          <Loader2 v-if="loadingPlugins" :size="12" class="dsh-spin" />
          <RefreshCw v-else :size="12" />
        </button>
      </div>
      <p v-if="!installedPlugins.length" class="dsh-plugin-empty">{{ t('dshPluginsEmpty') }}</p>
      <ul v-else class="dsh-plugin-items">
        <li v-for="p in installedPlugins" :key="p.name" class="dsh-plugin-item">
          <span class="dsh-plugin-name" :title="p.name">{{ p.name }}</span>
          <span class="dsh-plugin-ver" :title="p.version">{{ p.version }}</span>
          <span v-if="p.isGit" class="dsh-plugin-tag">git</span>
          <span v-if="p.isLocal" class="dsh-plugin-tag">local</span>
          <button
            class="dsh-plugin-del"
            :disabled="!!removingPlugin || installingPlugin"
            :title="t('dshPluginRemove')"
            @click="removePlugin(p.name)"
          >
            <Loader2 v-if="removingPlugin === p.name" :size="12" class="dsh-spin" />
            <Trash2 v-else :size="12" />
          </button>
        </li>
      </ul>
    </div>

    <!-- 插件批量管理：检查更新 / 一键更新全部 / 回滚 -->
    <div class="plugin-batch qd-mt-3" v-if="status?.dshInstalled">
      <div class="action-row">
        <button class="btn btn-secondary" :disabled="!dshReady || checkingPluginUpdates || updatingPlugins" @click="checkPluginUpdates">
          {{ checkingPluginUpdates ? t('dshCheckingPluginUpdates') : t('dshCheckPluginUpdates') }}
        </button>
        <button class="btn btn-primary" :disabled="!dshReady || updatingPlugins" @click="updateAllPlugins">
          <Download :size="13" />
          {{ updatingPlugins ? t('dshUpdatingPlugins') : t('dshUpdateAllPlugins') }}
        </button>
        <button class="btn btn-secondary" :disabled="!dshReady || updatingPlugins || !pluginBackup" @click="rollbackPlugins" :title="pluginBackup || ''">
          {{ t('dshRollback') }}
        </button>
      </div>
      <p class="dsh-update-hint">{{ t('dshUpdateAllHint') }}</p>
      <ul v-if="pluginUpdates.length" class="plugin-update-list">
        <li v-for="u in pluginUpdates" :key="u.name">
          <span class="pu-name">{{ u.name }}</span>
          <span class="pu-ver">{{ u.current }} → <b>{{ u.latest }}</b></span>
        </li>
      </ul>
    </div>

    <!-- 进度 -->
    <div v-if="(settingUp || updating) && progress?.stage === 'download-node'" class="dsh-progress">
      <div class="dsh-progress-bar"><div class="dsh-progress-fill" :style="{ width: progressPercent + '%' }" /></div>
      <span class="dsh-progress-text">{{ stageText }} {{ progressPercent }}%</span>
    </div>
    <p v-else-if="(settingUp || updating) && stageText" class="dsh-progress-text">{{ stageText }}</p>

    <!-- 实时日志 -->
    <div v-if="logs.length" class="dsh-log-wrap">
      <div class="dsh-log-head">
        <span>{{ t('dshLogTitle') }}</span>
        <div class="dsh-log-actions">
          <button class="dsh-log-copy" @click="exportLogs" :title="t('dshExportLog')">
            <FileDown :size="11" /> {{ t('dshExportLog') }}
          </button>
          <button class="dsh-log-copy" @click="copyLogs">{{ t('copy') }}</button>
        </div>
      </div>
      <div ref="logBox" class="dsh-log">
        <div v-for="(l, i) in logs" :key="i" :class="['dsh-log-line', l.level]">{{ l.message }}</div>
      </div>
    </div>

    <p v-if="msg" :class="['result-hint', { error: msgError }]">{{ msg }}</p>

    <p class="ai-hint">{{ t('dshHint') }}</p>

    <ConfirmDialog
      :visible="showUninstallConfirm"
      :message="t('dshUninstallConfirm')"
      :details="status?.dshHome ? [status.dshHome] : []"
      @confirm="confirmUninstall"
      @cancel="showUninstallConfirm = false"
    />
  </div>
</template>

<style scoped>
/* 嵌入环境管理页时：放开设置页 .section 的 600px 宽度限制，让内容铺满 detail 区 */
.section.embedded { max-width: none; }
/* 嵌入时状态行改为卡片内的分区行：避免「detail-block 大卡片里再套一圈带框小卡片」 */
.section.embedded .dsh-status { gap: 0; }
.section.embedded .dsh-status-row {
  border: none;
  border-radius: 0;
  background: transparent;
  padding: var(--space-3) 0;
  border-bottom: 1px solid var(--color-border);
}
.section.embedded .dsh-status-row:last-child { border-bottom: none; }
.dsh-status {
  display: flex;
  flex-direction: column;
  gap: var(--space-4);
  margin-top: var(--space-2);
}
.dsh-status-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--space-5);
  padding: var(--space-4) var(--space-5);
  border: 1px solid var(--color-border);
  border-radius: var(--radius-md);
  background: var(--color-bg-tertiary);
}
.dsh-status-left {
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
  min-width: 0;
}
.dsh-status-label {
  font-size: var(--text-md);
  color: var(--color-text-primary);
}
.dsh-status-path {
  font-size: var(--text-caption);
  color: var(--color-text-caption);
  word-break: break-all;
  line-height: 1.4;
}
/* 服务地址：可点开 + 可复制 */
.dsh-url { display: inline-flex; align-items: center; gap: var(--space-2); min-width: 0; }
.dsh-url-link {
  color: var(--color-text-secondary);
  text-decoration: none;
  cursor: pointer;
}
.dsh-url-link:hover { color: var(--color-text-primary); text-decoration: underline; }
.dsh-url-copy {
  display: flex; align-items: center; justify-content: center;
  width: 18px; height: 18px; padding: 0; flex-shrink: 0;
  border: none; border-radius: var(--radius-xs); background: none;
  color: var(--color-text-muted); cursor: pointer;
}
.dsh-url-copy:hover { color: var(--color-text-primary); background: var(--color-bg-hover); }

.dsh-status-path.clickable {
  cursor: pointer;
  color: var(--color-text-secondary);
}
.dsh-status-path.clickable:hover {
  color: var(--color-text-primary);
  text-decoration: underline;
}
.dsh-status-home {
  color: var(--color-text-muted);
}
.dsh-node-hint {
  margin-top: var(--space-4);
  font-size: var(--text-sm);
  color: var(--color-warning-ink);
  line-height: 1.5;
}
.dsh-goto-link {
  color: var(--color-text-secondary);
  text-decoration: none;
  margin-left: var(--space-2);
  cursor: pointer;
}
.dsh-goto-link:hover {
  color: var(--color-text-primary);
  text-decoration: underline;
}
.dsh-badge {
  display: inline-flex;
  align-items: center;
  gap: var(--space-2);
  font-size: var(--text-sm);
  color: var(--color-text-muted);
}
.dsh-badge.ok {
  color: var(--color-text-secondary);
}
.dsh-update-badge {
  display: inline-block;
  margin-left: var(--space-3);
  padding: 1px var(--space-4);
  border-radius: var(--radius-md);
  font-size: var(--text-xs);
  background: var(--color-warning-bg);
  color: var(--color-warning-ink);
}
.dsh-update-badge.ok {
  background: var(--color-success-bg);
  color: var(--color-success-ink);
}
.dsh-dot {
  display: inline-block;
  width: 7px;
  height: 7px;
  border-radius: 50%;
  margin-right: var(--space-2);
  vertical-align: 1px;
  background: var(--color-text-muted);
}
.dsh-dot.on {
  background: var(--color-success);
  box-shadow: var(--shadow-success);
}
.plugin-row {
  display: flex;
  align-items: center;
  gap: var(--space-4);
}
.plugin-input {
  flex: 1;
  min-width: 0;
  padding: var(--space-3) var(--space-4);
  border: 1px solid var(--color-border);
  border-radius: var(--radius-sm);
  background: var(--color-bg-tertiary);
  color: var(--color-text-primary);
  font-size: var(--text-sm);
  outline: none;
}
.plugin-input:focus {
  border-color: var(--color-border-focus-soft);
}
.plugin-input:disabled {
  color: var(--color-text-disabled);
}
.plugin-batch {
  padding-top: var(--space-4);
  border-top: 1px dashed var(--color-border);
}

/* ---- 已装插件列表 ---- */
.dsh-plugin-list {
  margin-top: var(--space-5);
  padding-top: var(--space-4);
  border-top: 1px dashed var(--color-border);
}
.dsh-plugin-head {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  font-size: var(--text-sm);
  color: var(--color-text-secondary);
}
.dsh-plugin-title {
  font-weight: 600;
}
.dsh-plugin-count {
  padding: 0 var(--space-2);
  border-radius: var(--radius-xs);
  background: var(--color-bg-tertiary);
  color: var(--color-text-muted);
  font-size: var(--text-2xs);
}
.dsh-plugin-reload {
  display: flex;
  margin-left: auto;
  padding: var(--space-2);
  border: none;
  border-radius: var(--radius-xs);
  background: none;
  color: var(--color-text-muted);
  cursor: pointer;
}
.dsh-plugin-reload:hover:not(:disabled) {
  background: var(--color-bg-hover);
  color: var(--color-text-primary);
}
.dsh-plugin-reload:disabled {
  color: var(--color-text-disabled);
  cursor: default;
}
.dsh-plugin-empty {
  margin: var(--space-4) 0 0;
  font-size: var(--text-caption);
  color: var(--color-text-caption);
}
.dsh-plugin-items {
  margin: var(--space-4) 0 0;
  padding: 0;
  list-style: none;
  display: flex;
  flex-direction: column;
  gap: var(--space-1);
}
.dsh-plugin-item {
  display: flex;
  align-items: center;
  gap: var(--space-4);
  padding: var(--space-2) var(--space-4);
  border-radius: var(--radius-sm);
  background: var(--color-bg-tertiary);
}
.dsh-plugin-item:hover {
  background: var(--color-bg-hover);
}
.dsh-plugin-name {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  font-size: var(--text-sm);
  color: var(--color-text-primary);
}
.dsh-plugin-ver {
  flex-shrink: 0;
  max-width: 140px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  font-size: var(--text-caption);
  color: var(--color-text-caption);
  font-variant-numeric: tabular-nums;
}
/* git / 本地路径依赖：能从 registry 更新的和钉死在某处的不是一回事，标出来 */
.dsh-plugin-tag {
  flex-shrink: 0;
  padding: 0 var(--space-2);
  border-radius: var(--radius-xs);
  background: var(--color-select-bg);
  color: var(--color-text-secondary);
  box-shadow: inset 0 0 0 1px var(--color-hairline);
  font-size: var(--text-2xs);
  
}
.dsh-plugin-del {
  display: flex;
  flex-shrink: 0;
  padding: var(--space-2);
  border: none;
  border-radius: var(--radius-xs);
  background: none;
  color: var(--color-text-muted);
  cursor: pointer;
}
.dsh-plugin-del:hover:not(:disabled) {
  background: var(--color-danger-bg);
  color: var(--color-danger-ink);
}
.dsh-plugin-del:disabled {
  color: var(--color-text-disabled);
  cursor: default;
}
.dsh-spin {
  animation: dsh-spin 1s linear infinite;
}
@keyframes dsh-spin {
  to { transform: rotate(360deg); }
}
.dsh-update-hint {
  margin: var(--space-4) 0 0;
  font-size: var(--text-caption);
  color: var(--color-text-caption);
  line-height: 1.5;
}
.plugin-update-list {
  margin: var(--space-4) 0 0;
  padding: 0;
  list-style: none;
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
}
.plugin-update-list li {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--space-4);
  padding: var(--space-2) var(--space-4);
  border-radius: var(--radius-sm);
  background: var(--color-bg-tertiary);
  font-size: var(--text-sm);
}
.pu-name {
  color: var(--color-text-primary);
  word-break: break-all;
}
.pu-ver {
  color: var(--color-text-muted);
  white-space: nowrap;
}
.pu-ver b {
  color: var(--color-text-primary);
}
.dsh-progress {
  margin-top: var(--space-5);
}
.dsh-progress-bar {
  height: 6px;
  border-radius: var(--radius-xs);
  background: var(--color-bg-active);
  overflow: hidden;
}
.dsh-progress-fill {
  height: 100%;
  background: var(--color-accent);
  transition: width var(--transition-base);
}
.dsh-progress-text {
  display: block;
  margin-top: var(--space-3);
  font-size: var(--text-sm);
  color: var(--color-text-muted);
}
.dsh-log-wrap {
  margin-top: var(--space-5);
}
.dsh-log-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  margin-bottom: var(--space-3);
  font-size: var(--text-sm);
  color: var(--color-text-muted);
}
/* 标题居左、导出/复制成组靠右：原先两个按钮是 head 的直接子元素，被 space-between
   拉成「标题-导出-复制」三段分布，导出按钮悬在中间看着错位 */
.dsh-log-actions {
  margin-left: auto;
  display: inline-flex;
  align-items: center;
  gap: var(--space-3);
}
.dsh-log-copy {
  display: inline-flex; align-items: center; gap: var(--space-2);
  background: var(--color-bg-tertiary);
  border: 1px solid var(--color-border);
  border-radius: var(--radius-sm);
  color: var(--color-text-primary);
  font-size: var(--text-xs);
  padding: var(--space-1) var(--space-4);
  cursor: pointer;
}
.dsh-log-copy:hover {
  border-color: var(--color-accent);
}
.dsh-log {
  max-height: 200px;
  overflow-y: auto;
  padding: var(--space-4) var(--space-5);
  border: 1px solid var(--color-border);
  border-radius: var(--radius-md);
  background: var(--color-code-bg);
  font-family: var(--font-mono);
  font-size: var(--text-sm);
  line-height: 1.6;
  user-select: text;
  -webkit-user-select: text;
  cursor: text;
}
.dsh-log-line {
  white-space: pre-wrap;
  word-break: break-all;
  color: var(--color-text-muted);
}
.dsh-log-line::before {
  content: '› ';
  color: var(--color-text-muted);
}
.dsh-log-line.error {
  color: var(--color-danger-ink);
}
.dsh-log-line.error::before {
  content: '✗ ';
  color: var(--color-danger-ink);
}
</style>
