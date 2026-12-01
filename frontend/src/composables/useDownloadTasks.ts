// useDownloadTasks.ts — 下载页的数据与动作。
//
// 前端只跟 Wails 绑定打交道：不知道 aria2 的端口、secret，也不碰 JSON-RPC。
// 进度走后端 1s 一次的 quickdock:dl:tasks 整表快照（活跃任务快路径）；
// 页面切回来时再用 DlList() 兜底拉一次，避免「事件在页面卸载期间丢了」。
import { ref, watch, onMounted, onUnmounted } from 'vue'
import { useI18n } from 'vue-i18n'
import { Events } from '@wailsio/runtime'
import { unwrap } from '../utils/api'
import { formatBytes } from '../utils/bytes'
import { getErrorMessage } from '../utils/error'
import { logErr } from '../utils/logger'
import { useToast } from './useToast'
import { usePollScheduler } from './usePollScheduler'
import {
  DlStatus, DlEnable, DlDisable, DlAdd, DlBatch, DlBatchAdd, DlList,
  DlPause, DlForcePause, DlResume, DlRemove,
  DlPauseAll, DlResumeAll, DlPurgeResults,
  DlAddTorrent, DlAddMetalink, DlOptions, DlSetOptions,
  DlDetail, DlSetTaskOption, DlSetFileSelection,
  DlGlobalStat, DlGlobalOptions, DlSetGlobalOption,
  DlEngineInfo, DlShutdown, DlReveal, DlDiskSpace, DlProbeUrl,
  DlImportScan, DlImportCommit,
  DlChangePosition, DlChangeUri, DlForgetHistoryMany, DlFetchTrackers,
} from '../../bindings/quickdock/services/download/downloadservice'
import { SelectLocalFile, SelectLocalDirectory } from '../../bindings/quickdock/services/appservice'

import { reportError } from '../utils/reportError'
import { i18n } from '../i18n'
// DlBatch 的返回结构：ApiResult.data 是 any，Wails 不会为它生成模型，
// 与 DlDiskSpace 一样由前端手写，字段名与 Go 的 json tag 对齐。
export interface DlBatchAction {
  gid: string
  ok: boolean
  error: string
}

export interface DlBatchResult {
  succeeded: number
  failed: number
  actions: DlBatchAction[]
}

export interface DlTask {
  gid: string
  name: string
  url: string
  status: string
  total: number
  completed: number
  speed: number
  progress: number
  dir: string
  path: string
  source: string
  error: string
  createdAt: number
  // stale = 历史记录：aria2 里已经没有这个 gid（daemon 重启过 / 结果被清除），
  // 数据来自本机 dl_tasks。没有任何实时进度，所有控制类操作都会失败。
  stale?: boolean
  // 添加时的高级选项原文（鉴权 / 请求头 / 限速等）。aria2 的任务快照不含它，
  // 由本地 taskOpts 按 URL 回填，供「一键重试」原样回传给 DlAdd。
  options?: string
  uploadSpeed: number
  uploaded: number
  seeders: number
  connections: number
  infoHash: string
  isTorrent: boolean
  torrentName: string
  shareRatio: number
  numPieces: number
  pieceLength: number
  fileCount: number
}

export interface DlEngineStatus {
  installed: boolean
  running: boolean
  port: number
  version: string
  downloadDir: string
  maxConcurrent: number
  split: number
  downloadLimit: string
  uploadLimit: string
  remote: boolean
  host: string
  wsConnected: boolean
}

export interface DlDiskSpace {
  path: string
  total: number
  free: number
  used: number
}

// DlProbeUrl 的返回结构：ApiResult.data 是 any，Wails 不生成模型，字段与 Go 的 json tag 对齐。
// size 为 -1 表示源站没给出长度，此时不计入 total。
export interface DlProbeItem {
  url: string
  name: string
  size: number
  method: string
  ranges: boolean
  error: string
}

export interface DlProbeResult {
  items: DlProbeItem[]
  total: number
  unknown: number
}

// 换电脑续传：扫描结果里 state 是本机文件状态，reason 是 i18n key（后端给）。
export interface DlImportItem {
  // 行标识（仅前端用）：表格行可编辑可过滤移除，v-for 不能用 index 作 key
  // （删除中间行会错位复用输入框内容）。后端不认识此字段，序列化过去会被忽略。
  rowId: string
  name: string
  uris: string[]
  dir: string
  size: number
  hasControl: boolean
  hasData: boolean
  state: string
  reason: string
  gid: string
  options: Record<string, string>
  checked: boolean
}

export interface DlImportPreview {
  items: DlImportItem[]
  rootDir: string
  sessionPath: string
  localSession: string
  remote: boolean
  controls: number
  sessionTasks: number
}

export interface DlImportAction {
  name: string
  gid: string
  ok: boolean
  error: string
}

export interface DlImportResult {
  added: number
  skipped: number
  actions: DlImportAction[]
}

export interface DlSchedule {
  enabled: boolean
  start: string
  end: string
  downloadLimit: string
  uploadLimit: string
}

export interface DlOptionsView {
  downloadDir: string
  maxConcurrent: number
  split: number
  downloadLimit: string
  uploadLimit: string
  fileAllocation: string
  listenPort: number
  dhtListenPort: number
  btTracker: string
  btMaxPeers: number
  seedRatio: string
  seedTime: string
  minSplitSize: string
  userAgent: string
  proxy: string
  disableDht: boolean
  disableDht6: boolean
  disablePeerExchange: boolean
  disableSaveMetadata: boolean
  disableFollowTorrent: boolean
  btForceEncryption: boolean
  btRequireCrypto: boolean
  btRemoveUnselected: boolean
  checkIntegrity: boolean
  autoOpenFolder: boolean
  autoCategory: boolean
  perTaskFolder: boolean
  categoryRules: Record<string, string>
  schedule: DlSchedule
  remoteEnabled: boolean
  remoteHost: string
  remotePort: number
  remoteSecret: string
  remoteSecretSet: boolean
  remoteSecretClear: string
  remoteSecure: boolean
  remotePath: string
  notifyDisabled: boolean
}

export interface DlGlobalStat {
  downloadSpeed: number
  uploadSpeed: number
  active: number
  waiting: number
  stopped: number
  stoppedTotal: number
}

export interface DlUriView { uri: string; status: string }
export interface DlFileView {
  index: number
  path: string
  length: number
  completed: number
  selected: boolean
  uris: DlUriView[]
}
export interface DlPeerView {
  peerId: string
  ip: string
  port: number
  downloadSpeed: number
  uploadSpeed: number
  seeder: boolean
  amChoking: boolean
  peerChoking: boolean
}
export interface DlServerView {
  index: number
  uri: string
  currentUri: string
  status: string
  speed: number
  error: string
}
export interface DlDetail {
  gid: string
  options: Record<string, string>
  files: DlFileView[]
  uris: DlUriView[]
  peers: DlPeerView[]
  servers: DlServerView[]
  announceList: string[][]
  torrentComment: string
  torrentMode: string
  torrentCreationDate: number
}
export interface DlEngineInfo {
  version: string
  features: string[]
  sessionId: string
  methods: string[]
  options: Record<string, string>
}

export function formatSpeed(n: number): string {
  return `${formatBytes(n)}/s`
}

export function formatEta(bytesLeft: number, speed: number): string {
  if (speed <= 0 || bytesLeft <= 0) return '--:--'
  const sec = Math.ceil(bytesLeft / speed)
  if (sec >= 3600) {
    const h = Math.floor(sec / 3600)
    return `${h}:${String(Math.floor((sec % 3600) / 60)).padStart(2, '0')}:${String(sec % 60).padStart(2, '0')}`
  }
  return `${Math.floor(sec / 60)}:${String(sec % 60).padStart(2, '0')}`
}

export function formatTime(ms: number): string {
  if (!ms) return '-'
  return new Date(ms).toLocaleString()
}

export function formatRatio(r: number): string {
  return `${(r || 0).toFixed(2)}`
}

const EMPTY_GLOBAL: DlGlobalStat = {
  downloadSpeed: 0, uploadSpeed: 0, active: 0, waiting: 0, stopped: 0, stoppedTotal: 0,
}

// 下载页刻意不进 KeepAlive 白名单（切走要停 8s 兜底轮询省电），组件会被销毁重建。
// 这几个 ref 提到模块级做 stale-while-revalidate：切回来先显示上次的真实状态，
// 再静默刷新，避免组件刚挂载、DlStatus() 还没回来时先渲染出「引擎未安装」。
// 目前只有 DownloadPage.vue 一个调用方，共享不会串实例；事件订阅与 poll 仍是组件级。
const status = ref<DlEngineStatus>({
  installed: false, running: false, port: 0, version: '',
  downloadDir: '', maxConcurrent: 5, split: 8, downloadLimit: '', uploadLimit: '',
  remote: false, host: '', wsConnected: false,
})
const options = ref<DlOptionsView>({
  downloadDir: '', maxConcurrent: 5, split: 8, downloadLimit: '', uploadLimit: '',
  fileAllocation: 'none',
  listenPort: 6881, dhtListenPort: 6881, btTracker: '', btMaxPeers: 55,
  seedRatio: '0.0', seedTime: '0', minSplitSize: '', userAgent: '', proxy: '',
  disableDht: false, disableDht6: false, disablePeerExchange: false,
  disableSaveMetadata: false, disableFollowTorrent: false,
  btForceEncryption: false, btRequireCrypto: false, btRemoveUnselected: false,
  checkIntegrity: false, autoOpenFolder: false, autoCategory: false,
  perTaskFolder: false,
  categoryRules: {}, schedule: { enabled: false, start: '23:00', end: '07:00', downloadLimit: '', uploadLimit: '' },
  remoteEnabled: false, remoteHost: '', remotePort: 6800, remoteSecret: '',
  remoteSecretSet: false, remoteSecretClear: '', remoteSecure: false, remotePath: '/jsonrpc', notifyDisabled: false,
})
const tasks = ref<DlTask[]>([])
const global = ref<DlGlobalStat>({ ...EMPTY_GLOBAL })

// aria2 的 DlList / task 事件不会带回添加时的 optsJSON（鉴权、请求头、限速等）。
// 想在「一键重试」里原样回传，只能在前端添加成功时自己记住：按规范化 URL 存一份。
// 提到模块级是为了跨组件重建仍可用（下载页不进 KeepAlive，切走即销毁）。
const taskOpts = new Map<string, string>()

function rememberOpts(uri: string, optsJSON: string) {
  const key = uri.trim()
  if (key) taskOpts.set(key, optsJSON)
}

function optsFor(uri: string): string {
  return taskOpts.get(uri.trim()) || ''
}

// 把记住的选项回填到任务模型：快照每次都会换掉任务对象，
// 不回填的话 retryTask 拿到的 task.options 会随下一次刷新丢失。
function hydrateOpts(t: DlTask): DlTask {
  const opts = optsFor(t.url)
  return opts ? { ...t, options: opts } : t
}
// statusReady：至少成功拿到过一次 DlStatus()。首次结果回来前不显示未安装引导卡片，
// 否则一次普通切页会被误报成「引擎没装」；失败时保持 false，由 error 文案 + 重试承接。
const statusReady = ref(false)

// ---- 下载终态通知：App 级常驻 ----
// 原来 quickdock:dl:notice 绑在 useDownloadTasks 的 onMounted 上，切到别的页时
// 随组件卸载解绑——用户离开下载页期间下完的任务，回来前没有任何应用内提示。
// 这里在模块级只注册一次，不随页面生命周期摘除；toast 与 i18n 都是全局单例，
// 页面不在也能正常弹。idempotent 守卫避免多次调用重复挂监听。
const noticeToast = useToast()
let noticeOff: (() => void) | null = null

function ensureNoticeListener() {
  if (noticeOff) return
  const off = Events.On('quickdock:dl:notice', (ev: any) => {
    const data = ev?.data ?? ev
    const t = i18n.global.t
    // Go 侧现在推 { ok, name, error }；旧版裸字符串也兼容，免得 dev 热重载期间报错。
    if (data && typeof data === 'object') {
      if (data.ok) noticeToast.success(t('dlNoticeDone', { name: String(data.name || '') }))
      else noticeToast.error(t('dlNoticeFailed', { name: String(data.name || ''), error: String(data.error || '') }))
    } else {
      noticeToast.success(t('dlNoticeDone', { name: String(data || '') }))
    }
  })
  noticeOff = typeof off === 'function' ? (off as () => void) : null
}

export function useDownloadTasks() {
  const { t } = useI18n()
  const toast = useToast()

  const busy = ref(false)
  const error = ref('')
  const speedHistory = ref<number[]>([])
  const uploadHistory = ref<number[]>([])

  let offTasks: (() => void) | null = null
  let offGlobal: (() => void) | null = null
  let offWs: (() => void) | null = null
  let offEngine: (() => void) | null = null

  async function refreshStatus() {
    try {
      const s = unwrap<DlEngineStatus>(await DlStatus())
      if (s) {
        status.value = { ...s, uploadLimit: s.uploadLimit || '' }
        statusReady.value = true
        error.value = ''
      }
    } catch (e) {
      error.value = getErrorMessage(e)
      logErr('download/status', e)
      // 刷新失败时不能把上次成功的状态抹成「未安装」；statusReady 保持原值，
      // 首次就失败则停在检测态，由页面显示错误文案和重试按钮。
    }
  }

  async function refreshOptions() {
    try {
      const o = unwrap<DlOptionsView>(await DlOptions())
      if (o) options.value = o
    } catch (e) {
      logErr('download/options', e)
    }
  }

  // 引擎没跑时也拉一次列表：里面是本机保存的历史记录（后端会降级返回），
  // 否则「重启后不启用下载器就完全看不到之前下过什么」。
  // 失败按 60s 节流，别让停用的引擎每 8s 往日志里塞一条 RPC 失败。
  let historyRetryAt = 0
  async function refreshTasks() {
    if (!status.value.running) {
      if (Date.now() < historyRetryAt) return
      try {
        const list = unwrap<DlTask[]>(await DlList())
        tasks.value = Array.isArray(list) ? list.map(hydrateOpts) : []
      } catch (e) {
        historyRetryAt = Date.now() + 60_000
        logErr('download/history', e)
      }
      return
    }
    historyRetryAt = 0
    try {
      const list = unwrap<DlTask[]>(await DlList())
      tasks.value = Array.isArray(list) ? list.map(hydrateOpts) : []
    } catch (e) {
      logErr('download/list', e)
    }
  }

  async function refreshGlobal() {
    try {
      const g = unwrap<DlGlobalStat>(await DlGlobalStat())
      if (g) global.value = g
    } catch (e) {
      logErr('download/global', e)
    }
  }

  // 远程引擎把文件写在远端，本机磁盘容量没有意义，直接跳过预检。
  async function checkDisk(dir: string): Promise<DlDiskSpace | null> {
    if (status.value.remote) return null
    try {
      return unwrap<DlDiskSpace>(await DlDiskSpace(dir))
    } catch (e) {
      logErr('download/disk', e)
      return null
    }
  }

  // 下载前探测远端文件大小。错误向上抛，由页面按 R9 统一 toast + logErr。
  async function probeUrls(uris: string[]): Promise<DlProbeResult | null> {
    return unwrap<DlProbeResult>(await DlProbeUrl(JSON.stringify(uris)))
  }

  // 换电脑续传：扫描旧会话 + 本机下载目录；错误向上抛给导入弹框。
  async function scanImport(rootDir: string, sessionPath: string): Promise<DlImportPreview | null> {
    return unwrap<DlImportPreview>(await DlImportScan(rootDir, sessionPath))
  }

  async function commitImport(items: DlImportItem[], paused: boolean, checkIntegrity: boolean): Promise<DlImportResult | null> {
    return unwrap<DlImportResult>(await DlImportCommit(JSON.stringify({ items, paused, checkIntegrity })))
  }

  // 事件 1s 一次；兜底放到 8s，别和后端 ticker 一起挤 aria2 的单线程 RPC 队列。
  const poll = usePollScheduler(refreshTasks, { interval: 8000 })

  let lastSample = 0
  watch(tasks, (list) => {
    const now = Date.now()
    if (now - lastSample < 700) return
    lastSample = now
    const down = (list || []).reduce((sum, x) => sum + (x.status === 'active' ? x.speed || 0 : 0), 0)
    const up = (list || []).reduce((sum, x) => sum + (x.status === 'active' ? x.uploadSpeed || 0 : 0), 0)
    speedHistory.value = [...speedHistory.value, down].slice(-60)
    uploadHistory.value = [...uploadHistory.value, up].slice(-60)
  })

  async function enable() {
    busy.value = true
    try {
      unwrap(await DlEnable())
      toast.success(t('dlEnabled'))
      await refreshStatus()
      await refreshTasks()
      poll.start()
    } catch (e) {
      reportError(e, 'download/enable')
    } finally {
      busy.value = false
    }
  }

  async function disable() {
    busy.value = true
    try {
      unwrap(await DlDisable())
      toast.success(t('dlDisabled'))
      await refreshStatus()
      poll.stop()
    } catch (e) {
      reportError(e, 'download/disable')
    } finally {
      busy.value = false
    }
  }

  async function add(uri: string, dir = '', optsJSON = ''): Promise<boolean> {
    if (!uri.trim()) return false
    try {
      unwrap(await DlAdd(uri.trim(), dir, optsJSON))
      // 添加成功才记：失败的那次选项不该覆盖同一 URL 上一次成功的配置。
      rememberOpts(uri, optsJSON)
      toast.success(t('dlAdded'))
      await refreshTasks()
      return true
    } catch (e) {
      reportError(e, 'download/add')
      return false
    }
  }

  // silent 供「每行单独目录」的多分组提交用：分组逐批调后端，
  // 但成功提示和任务刷新只在最后统一做一次，避免弹 N 条 toast。
  async function addBatch(uris: string[], dir = '', silent = false): Promise<boolean> {
    if (!uris.length) return false
    try {
      unwrap(await DlBatchAdd(JSON.stringify(uris), dir))
      if (!silent) {
        toast.success(t('dlAdded'))
        await refreshTasks()
      }
      return true
    } catch (e) {
      // silent 由调用方（多行按目录分组）汇总失败组名统一提示，这里不再逐组弹 toast；
      // 日志仍要留，否则多行添加整组失败时无处可查。
      reportError(e, 'download/batch', { silent })
      return false
    }
  }

  // 新建任务里给单个下载挑保存目录，复用宿主的原生「选择目录」对话框。
  async function pickDir(title: string): Promise<string> {
    try {
      const p = unwrap<string>(await SelectLocalDirectory(title))
      return typeof p === 'string' ? p : ''
    } catch (e) {
      reportError(e, 'download/pickDir')
      return ''
    }
  }

  // 种子/Metalink 走本地文件对话框：前端只拿到路径，文件内容由 Go 读取并 base64 给 RPC。
  async function pickFile(title: string): Promise<string> {
    try {
      const p = unwrap<string>(await SelectLocalFile(title))
      return typeof p === 'string' ? p : ''
    } catch (e) {
      logErr('download/pickFile', e)
      return ''
    }
  }

  async function addTorrent(path: string, dir = '', optsJSON = ''): Promise<boolean> {
    if (!path) return false
    try {
      unwrap(await DlAddTorrent(path, dir, optsJSON))
      toast.success(t('dlAdded'))
      await refreshTasks()
      return true
    } catch (e) {
      reportError(e, 'download/addTorrent')
      return false
    }
  }

  async function addMetalink(path: string, dir = '', optsJSON = ''): Promise<boolean> {
    if (!path) return false
    try {
      unwrap(await DlAddMetalink(path, dir, optsJSON))
      toast.success(t('dlAdded'))
      await refreshTasks()
      return true
    } catch (e) {
      reportError(e, 'download/addMetalink')
      return false
    }
  }

  async function pause(gid: string) {
    try {
      unwrap(await DlPause(gid))
      await refreshTasks()
    } catch (e) {
      reportError(e, 'download/pause')
    }
  }

  async function forcePause(gid: string) {
    try {
      unwrap(await DlForcePause(gid))
      await refreshTasks()
    } catch (e) {
      reportError(e, 'download/forcePause')
    }
  }

  async function resume(gid: string) {
    try {
      unwrap(await DlResume(gid))
      await refreshTasks()
    } catch (e) {
      reportError(e, 'download/resume')
    }
  }

  async function remove(gid: string, force = false, deleteFiles = false) {
    try {
      unwrap(await DlRemove(gid, force, deleteFiles))
      toast.success(t('dlRemoved'))
      await refreshTasks()
    } catch (e) {
      reportError(e, 'download/remove')
    }
  }

  // DlBatch 单次 multicall 上限 200（后端硬限制）：超选时自动分批，
  // 全部循环完再汇总成功数，中途某批失败不影响后面的批次。
  const DL_BATCH_MAX = 200
  async function batchAction(action: 'pause' | 'resume' | 'remove', gids: string[], force = false, deleteFiles = false): Promise<number> {
    if (gids.length === 0) return 0
    let ok = 0
    let called = false
    let firstFail: DlBatchResult | null = null
    for (let i = 0; i < gids.length; i += DL_BATCH_MAX) {
      const chunk = gids.slice(i, i + DL_BATCH_MAX)
      try {
        const r = unwrap<DlBatchResult>(await DlBatch(action, JSON.stringify(chunk), force, deleteFiles))
        if (!r) continue
        called = true
        ok += r.succeeded
        if (r.failed > 0 && !firstFail) firstFail = r
      } catch (e) {
        reportError(e, 'download/batch')
      }
    }
    if (called) {
      await refreshTasks()
      if (firstFail) {
        const first = firstFail.actions.find((a) => !a.ok)
        toast.error(t('dlBatchPartial', { failed: String(firstFail.failed), reason: first?.error || '' }))
      }
    }
    return ok
  }

  async function pauseMany(gids: string[]): Promise<number> {
    return batchAction('pause', gids)
  }

  async function resumeMany(gids: string[]): Promise<number> {
    return batchAction('resume', gids)
  }

  // 历史记录只有本机 dl_tasks 里那一行，aria2 已不认识这个 gid——
  // 走 DlRemove 只会拿到 "GID not found"，所以单独一条通道。
  // 批量版走后端一次调用，替代旧的逐 gid 串行 await。
  async function forgetHistory(gids: string[]): Promise<number> {
    if (!gids.length) return 0
    try {
      const n = unwrap<number>(await DlForgetHistoryMany(JSON.stringify(gids)))
      await refreshTasks()
      return typeof n === 'number' ? n : gids.length
    } catch (e) {
      reportError(e, 'download/forget')
      return 0
    }
  }

  async function removeMany(items: Array<{ gid: string; force: boolean; stale?: boolean }>, deleteFiles = false): Promise<number> {
    // 历史项与真实任务必须分开：前者只删本机记录，后者才动 aria2。
    const history = items.filter((x) => x.stale).map((x) => x.gid)
    const live = items.filter((x) => !x.stale)
    let ok = history.length ? await forgetHistory(history) : 0
    // force 是批级参数，强制移除与普通移除要分两批，否则语义会被整批统一掉。
    const normal = live.filter((x) => !x.force).map((x) => x.gid)
    const forced = live.filter((x) => x.force).map((x) => x.gid)
    if (normal.length) ok += await batchAction('remove', normal, false, deleteFiles)
    if (forced.length) ok += await batchAction('remove', forced, true, deleteFiles)
    return ok
  }

  // 拉社区维护的 tracker 列表（纯文本按行拆好）。只返回列表，
  // 合并去重由调用方做——它知道自己输入框里已有什么。
  async function fetchTrackers(): Promise<string[]> {
    const list = unwrap<string[]>(await DlFetchTrackers())
    return Array.isArray(list) ? list : []
  }

  // 原生批量：一次 RPC 完成，不再串行 N 次。
  async function pauseAll(force = false): Promise<boolean> {
    try {
      unwrap(await DlPauseAll(force))
      await refreshTasks()
      return true
    } catch (e) {
      reportError(e, 'download/pauseAll')
      return false
    }
  }

  async function resumeAll(): Promise<boolean> {
    try {
      unwrap(await DlResumeAll())
      await refreshTasks()
      return true
    } catch (e) {
      reportError(e, 'download/resumeAll')
      return false
    }
  }

  async function purgeResults(): Promise<boolean> {
    try {
      unwrap(await DlPurgeResults())
      await refreshTasks()
      return true
    } catch (e) {
      reportError(e, 'download/purge')
      return false
    }
  }

  async function changePosition(gid: string, pos: number, how: string): Promise<boolean> {
    try {
      unwrap(await DlChangePosition(gid, pos, how))
      await refreshTasks()
      return true
    } catch (e) {
      reportError(e, 'download/position')
      return false
    }
  }

  async function changeUri(gid: string, fileIndex: number, del: string[], addUris: string[]): Promise<boolean> {
    try {
      unwrap(await DlChangeUri(gid, fileIndex, JSON.stringify(del), JSON.stringify(addUris)))
      await refreshTasks()
      return true
    } catch (e) {
      reportError(e, 'download/changeUri')
      return false
    }
  }

  async function detailOf(gid: string): Promise<DlDetail | null> {
    try {
      const d = unwrap<DlDetail>(await DlDetail(gid))
      return d || null
    } catch (e) {
      logErr('download/detail', e)
      return null
    }
  }

  async function setTaskOption(gid: string, opts: Record<string, string>): Promise<boolean> {
    try {
      unwrap(await DlSetTaskOption(gid, JSON.stringify(opts)))
      toast.success(t('dlSaved'))
      await refreshTasks()
      return true
    } catch (e) {
      reportError(e, 'download/setTaskOption')
      return false
    }
  }

  async function setFileSelection(gid: string, indexes: number[]): Promise<boolean> {
    try {
      unwrap(await DlSetFileSelection(gid, JSON.stringify(indexes)))
      toast.success(t('dlSaved'))
      await refreshTasks()
      return true
    } catch (e) {
      reportError(e, 'download/selectFile')
      return false
    }
  }

  async function globalOptions(): Promise<Record<string, string>> {
    try {
      const o = unwrap<Record<string, string>>(await DlGlobalOptions())
      return o || {}
    } catch (e) {
      logErr('download/globalOptions', e)
      return {}
    }
  }

  async function setGlobalOption(opts: Record<string, string>): Promise<boolean> {
    try {
      unwrap(await DlSetGlobalOption(JSON.stringify(opts)))
      toast.success(t('dlSaved'))
      return true
    } catch (e) {
      reportError(e, 'download/setGlobalOption')
      return false
    }
  }

  async function engineInfo(): Promise<DlEngineInfo | null> {
    try {
      return unwrap<DlEngineInfo>(await DlEngineInfo()) || null
    } catch (e) {
      logErr('download/engineInfo', e)
      return null
    }
  }

  async function shutdown(force: boolean): Promise<boolean> {
    try {
      unwrap(await DlShutdown(force))
      await refreshStatus()
      return true
    } catch (e) {
      reportError(e, 'download/shutdown')
      return false
    }
  }

  async function reveal(target: string) {
    try {
      unwrap(await DlReveal(target))
    } catch (e) {
      reportError(e, 'download/reveal')
    }
  }

  async function saveOptions(next: DlOptionsView): Promise<boolean> {
    try {
      unwrap(await DlSetOptions(JSON.stringify(next)))
      toast.success(t('dlSaved'))
      await refreshOptions()
      await refreshStatus()
      return true
    } catch (e) {
      reportError(e, 'download/saveOptions')
      return false
    }
  }

  onMounted(async () => {
    // 终态通知独立于本组件生命周期：模块级常驻，页面卸载后仍能提示。
    ensureNoticeListener()
    // Wails3 的 Events.On 回调收到的是 WailsEvent { name, data }，不是裸数据；
    // 项目里其它页面统一用 `ev?.data ?? ev` 解包，这里必须一致，否则整表快照进不来。
    // 后端推的是 dlTaskDelta 增量对象 { changed, removed, full }（service.go 的
    // emitSnapshot）：只带变化项与被移除的 gid，整表只在首轮基线与每分钟重同步
    // 时出现。旧版按 Array.isArray 整表替换——增量事件永远进不来，进度条只能
    // 靠 8s 兜底轮询更新（停在旧值），删除的任务也永远残留在列表里。
    // 这里按 gid 合并：changed 逐条 upsert（替换已有项保留原位），removed 逐个剔除。
    const off1 = Events.On('quickdock:dl:tasks', (ev: any) => {
      const data = ev?.data ?? ev
      if (Array.isArray(data)) { tasks.value = (data as DlTask[]).map(hydrateOpts); return }
      if (!data || typeof data !== 'object' || !Array.isArray(data.changed)) return
      const removed: string[] = Array.isArray(data.removed) ? data.removed : []
      if (!data.changed.length && !removed.length) return
      const map = new Map(tasks.value.map((x) => [x.gid, x]))
      for (const t of data.changed as DlTask[]) map.set(t.gid, hydrateOpts(t))
      for (const gid of removed) map.delete(gid)
      tasks.value = [...map.values()]
    })
    offTasks = typeof off1 === 'function' ? (off1 as () => void) : null
    const off3 = Events.On('quickdock:dl:global', (ev: any) => {
      const data = ev?.data ?? ev
      if (data && typeof data === 'object' && typeof data.downloadSpeed === 'number') {
        global.value = data as DlGlobalStat
      }
    })
    offGlobal = typeof off3 === 'function' ? (off3 as () => void) : null
    const off4 = Events.On('quickdock:dl:ws', (ev: any) => {
      const data = ev?.data ?? ev
      status.value = { ...status.value, wsConnected: data === true }
    })
    offWs = typeof off4 === 'function' ? (off4 as () => void) : null
    const off5 = Events.On('quickdock:dl:engine', (ev: any) => {
      const data = ev?.data ?? ev
      const phase = data && typeof data === 'object' ? String(data.phase || '') : ''
      if (phase === 'recovering') toast.error(t('dlEngineRecovering'))
      else if (phase === 'recovered') toast.success(t('dlEngineRecovered'))
      else if (phase === 'failed') {
        // 自愈失败后引擎已停，但页头还挂在旧的「运行中」快照上：必须重新拉状态，
        // 让 status.running 变 false，页面进「引擎未运行」引导态、新建下载压灰。
        toast.error(t('dlEngineRecoverFailed'))
        void refreshStatus()
      }
    })
    offEngine = typeof off5 === 'function' ? (off5 as () => void) : null
    await refreshStatus()
    await refreshOptions()
    if (status.value.installed) {
      await refreshTasks()
      await refreshGlobal()
      poll.start()
    }
  })

  onUnmounted(() => {
    offTasks?.(); offTasks = null
    offGlobal?.(); offGlobal = null
    offWs?.(); offWs = null
    offEngine?.(); offEngine = null
    poll.stop()
    // 注意：noticeOff 故意不在这里摘除，见 ensureNoticeListener 的说明。
  })

  return {
    status, statusReady, options, tasks, busy, error, speedHistory, uploadHistory, global,
    refreshStatus, refreshOptions, refreshTasks, refreshGlobal, checkDisk, probeUrls,
    scanImport, commitImport,
    enable, disable, add, addBatch, addTorrent, addMetalink, pickFile, pickDir, optsFor,
    pause, forcePause, resume, remove, forgetHistory, pauseMany, resumeMany, removeMany, fetchTrackers,
    pauseAll, resumeAll, purgeResults, changePosition, changeUri,
    detailOf, setTaskOption, setFileSelection,
    globalOptions, setGlobalOption, engineInfo, shutdown, reveal, saveOptions,
  }
}
