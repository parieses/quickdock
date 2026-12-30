<script lang="ts" setup>
/**
 * SSH 批量执行弹窗：选一批主机，把同一条命令并发发下去，逐台看结果。
 *
 * 为什么是一个弹窗而不是新页面：它是一次「操作」而不是一个「场所」。
 * 用户从主机树进来、跑完就走。后端不落库（只有一条 activity 记录），
 * 但最后一批的命令与结果会存进 localStorage，重开弹窗还能看到（见 lastAt）。
 * 不做完整历史，所以也不需要一个页面去承载「历次批次」。
 *
 * 三条安全约束在这里落地（与 SSH 一键执行同一套底线）：
 *  1. 风险说明排在执行按钮之前——把「这条命令会删库」放在按钮下面，
 *     等于让用户先点了再看到，那时命令已经发出去了。
 *  2. 生产环境 / 高风险要过一次 toast.confirm——确认前不发任何字节。
 *     批量执行影响的是 N 台机器，误触的成本是线性的。
 *  3. 风险等级由后端判定（SshBatchPlan），前端不自己匹配关键词。
 *     规则表只有一份（services/sshx/ai.go 的 sshDangerRule），复制到前端
 *     必然漂移，届时界面说「低风险」而实际命中 high。
 *
 * 逐台结果是事件推来的（quickdock:ssh:batch-host），不是等接口返回：
 * 20 台主机最坏要跑几分钟，同步等就只能在界面上转圈。
 * 命令跑的过程里还有实时输出事件（quickdock:ssh:batch-host-output），
 * 展开某台就能边跑边看，结束时再由完整结果覆盖。
 */
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { Events } from '@wailsio/runtime'
import {
  AlertTriangle, Check, ChevronDown, ChevronRight, Download, Folder, Play, RotateCcw, Server,
  ShieldAlert, Square, X,
} from '@lucide/vue'
import {
  DeleteSshCommand,
  ListSshCommands,
  SaveSshCommand,
  SshBatchCancel,
  SshBatchPlan,
  SshBatchRun,
  TouchSshCommand,
} from '../../bindings/quickdock/services/sshx/sshservice'
import type { SshCommandInput } from '../../bindings/quickdock/services/sshx/models'
import type { SshCommand } from '../utils/ssh'
import { unwrap } from '../utils/api'
import { downloadCsv } from '../utils/csv'
import { getErrorMessage } from '../utils/error'
import { logErr } from '../utils/logger'
import { useToast } from '../composables/useToast'
import {
  batchRowStatus,
  sshEnvClass,
  sshEnvKey,
  sshTargetFull,
  type SshBatchHostResult,
  // 别名：绑定里导出的函数也叫 SshBatchPlan（SshBatchPlan(...)），
  // 同名类型会撞车。类型在 utils/ssh.ts，函数在 bindings，两者必须区分开。
  type SshBatchPlan as BatchPlan,
  type SshBatchStart,
  type SshBatchStatus,
  type SshBatchSummary,
  type SshHost,
} from '../utils/ssh'
import { buildSshTree, flattenSshTree } from '../utils/sshTree'

import { writeStored, removeStored } from '../utils/storage'
const props = defineProps<{
  hosts: SshHost[]
  /** 打开时要预先勾选的主机 id（从分组菜单进来时带上整个子树） */
  preselect?: string[]
}>()

const visible = defineModel<boolean>('visible', { required: true })

const { t } = useI18n()
const { confirm, error: toastError, success: toastSuccess } = useToast()

const EVENT_BATCH_HOST = 'quickdock:ssh:batch-host'
const EVENT_BATCH_OUTPUT = 'quickdock:ssh:batch-host-output'
const EVENT_BATCH_DONE = 'quickdock:ssh:batch-done'

/** 单台主机的实时输出片段（对应后端 SshBatchHostOutput） */
interface BatchHostOutput {
  batchId: string
  hostId: string
  stream: 'stdout' | 'stderr'
  data: string
}

const panelRef = ref<HTMLElement | null>(null)

const selected = ref<Set<string>>(new Set())
const command = ref('')
const timeoutSec = ref(30)
const concurrency = ref(6)

const plan = ref<BatchPlan | null>(null)
const planErr = ref('')
const running = ref(false)
const batchId = ref('')
const results = ref<Record<string, SshBatchHostResult>>({})
/** 执行中每台主机的实时输出；命令结束由 results 里的完整结果覆盖并清掉 */
const liveOutput = ref<Record<string, { stdout: string; stderr: string }>>({})
/** 实时输出的留存上限（每路）：后端已按 128KB 截断，前端再兜一道底 */
const LIVE_OUTPUT_CAP = 128 * 1024
/** 结果行的顺序（开跑那一刻确定的快照，不随勾选变化） */
const order = ref<string[]>([])
const summary = ref<SshBatchSummary | null>(null)
const expanded = ref<Set<string>>(new Set())

/** 命令片段：本弹窗自己维护列表与选中态（不做共享 composable）。 */
const commands = ref<SshCommand[]>([])
/** 选中态存片段 id，不存下标：列表刷新/重排后仍能对上。 */
const pickedCmdId = ref('')
/** 存为片段的内联输入行展开态 */
const savingCmd = ref(false)
const newCmdName = ref('')
/** 删除片段的组件内二次确认态，不用 confirm() */

/** 按 category 分组供 <optgroup> 用；空分类的不套组，避免出现一个空标签的组。 */
const cmdGrouped = computed(() => {
  const map = new Map<string, SshCommand[]>()
  for (const c of commands.value) {
    if (!c.category) continue
    const arr = map.get(c.category) || []
    arr.push(c)
    map.set(c.category, arr)
  }
  return [...map.entries()].map(([category, items]) => ({ category, items }))
})
const cmdUngrouped = computed(() => commands.value.filter(c => !c.category))

/**
 * 当前展示的是不是「上一次执行」留下的结果（非 0 = 上次执行的结束时间）。
 *
 * 结果原本关窗即失：用户跑完 20 台，关掉弹窗去别处看一眼，再回来只剩一个
 * 空表，只能重跑一遍才知道哪台失败。现在把最后一批的结果落在 localStorage
 * （见 saveLastBatch），重开弹窗就能接着看。
 *
 * 为什么只留最后一批、而不是落库做完整历史：
 *   - 单批输出上限 128KB × 100 台，落库要配套建表、清理策略和一套历史 UI，
 *     而主要诉求只是「刚才那批结果还在吗」；
 *   - localStorage 天然按窗口隔离、不需要迁移，代价是换台机器就没了——
 *     这与「临时看一眼」的定位相符。
 * 真要留存归档，用户应该把输出拷走，而不是指望这个弹窗当审计库。
 */
const lastAt = ref(0)

/** 上次执行的展示时间（本地时区，精确到分钟就够了）。 */
const lastRunTime = computed(() => {
  if (!lastAt.value) return ''
  const d = new Date(lastAt.value)
  const p = (n: number) => String(n).padStart(2, '0')
  return `${p(d.getMonth() + 1)}-${p(d.getDate())} ${p(d.getHours())}:${p(d.getMinutes())}`
})

/** 单条输出的留存上限：再长就截断，避免几条就把 localStorage 写满。 */
const LAST_OUTPUT_CAP = 8 << 10
const LAST_KEY = 'quickdock.ssh.batch.last'

interface LastBatch {
  batchId: string
  command: string
  timeoutSec: number
  finishedAt: number
  order: string[]
  summary: SshBatchSummary | null
  results: Record<string, SshBatchHostResult>
}

let offHost: (() => void) | null = null
let offOutput: (() => void) | null = null
let offDone: (() => void) | null = null
let planTimer: ReturnType<typeof setTimeout> | null = null

/** 勾选面板：复用主树的建树/展平逻辑，缩进与分组顺序和左树完全一致。 */
const allNodes = computed(() => flattenSshTree(buildSshTree(props.hosts), new Set()))

const hostTotal = computed(() => props.hosts.filter(h => !h.isFolder).length)

/** 某节点（文件夹含整棵子树）里的主机 id。 */
function hostIdsUnder(nodeId: string, isFolder: boolean): string[] {
  if (!isFolder) return [nodeId]
  const out: string[] = []
  const walk = (id: string) => {
    for (const h of props.hosts) {
      if (h.parentId !== id) continue
      if (h.isFolder) walk(h.id)
      else out.push(h.id)
    }
  }
  walk(nodeId)
  return out
}

function isChecked(hostId: string, isFolder: boolean): boolean {
  const ids = hostIdsUnder(hostId, isFolder)
  return ids.length > 0 && ids.every(id => selected.value.has(id))
}

function toggle(hostId: string, isFolder: boolean) {
  if (running.value) return
  const ids = hostIdsUnder(hostId, isFolder)
  const next = new Set(selected.value)
  const all = ids.every(id => next.has(id))
  for (const id of ids) {
    if (all) next.delete(id)
    else next.add(id)
  }
  selected.value = next
  schedulePlan()
}

function selectAll() {
  if (running.value) return
  selected.value = new Set(props.hosts.filter(h => !h.isFolder).map(h => h.id))
  schedulePlan()
}

function clearAll() {
  if (running.value) return
  selected.value = new Set()
  plan.value = null
  plannedKey = ''
}

/**
 * 预演请求去抖 250ms。
 *
 * 勾选一批主机时会连发十几个 toggle，逐个请求既浪费也会让风险提示闪烁。
 * 但不能省掉这次请求：风险等级与生产机数量都必须由后端算。
 */
function schedulePlan() {
  // 确认走点击那一刻的 toast.confirm，不存在跨命令残留的「已确认」状态：
  // 目标或命令一变，重算风险预演即可，下一次点击会重新问一遍。
  if (planTimer) clearTimeout(planTimer)
  if (selected.value.size === 0) {
    plan.value = null
    planErr.value = ''
    return
  }
  planTimer = setTimeout(() => { void loadPlan() }, 250)
}

/** 当前勾选 + 命令的指纹：用来判断预演结果是不是这一份输入的。 */
function planKey(): string {
  return [...selected.value].sort().join(',') + '\u0000' + command.value
}
// 最近一次成功预演对应的指纹。去抖窗口内点「执行」时，plan 还是上一份输入的，
// 直接拿它判风险会跳过生产机确认、也无法回填结果表。
let plannedKey = ''

async function loadPlan() {
  if (selected.value.size === 0) {
    plan.value = null
    plannedKey = ''
    return
  }
  const key = planKey()
  try {
    const p = unwrap<BatchPlan>(
      await SshBatchPlan({ hostIds: [...selected.value], command: command.value }),
    ) || null
    plan.value = p
    plannedKey = p ? key : ''
    planErr.value = ''
  } catch (e) {
    // 预演失败不挡住执行按钮之外的任何东西——但要说清楚为什么没有风险提示。
    // 拿不到风险标注时必须按最保守处理：见 canRun 里的 plan 判空。
    planErr.value = getErrorMessage(e)
    plan.value = null
    plannedKey = ''
  }
}

// ---- 命令片段 ----

/** 弹窗打开时加载；失败静默降级为空列表（R9：不空 catch，也不打扰用户）。 */
async function loadCommands() {
  try {
    commands.value = unwrap<SshCommand[]>(await ListSshCommands()) || []
  } catch (e) {
    commands.value = []
    logErr('SshBatchDialog.loadCommands', e)
  }
}

/**
 * 选中片段：填命令后必须走 schedulePlan() 重新做风险预演，
 * 否则会拿着上一条命令的风险判定放行这条新命令。
 */
function onPickCmd() {
  const c = commands.value.find(x => x.id === pickedCmdId.value)
  if (!c) return
  command.value = c.command
  schedulePlan()
}

function startSaveCmd() {
  savingCmd.value = true
  newCmdName.value = ''
}

function cancelSaveCmd() {
  savingCmd.value = false
  newCmdName.value = ''
}

async function confirmSaveCmd() {
  const name = newCmdName.value.trim()
  if (!name || !command.value.trim()) return
  // 分类/描述可选：这里留空即可，不额外造第二套文案。
  const input: SshCommandInput = {
    id: '',
    name,
    command: command.value,
    description: '',
    category: '',
    sort: 0,
  }
  try {
    const saved = unwrap<SshCommand>(await SaveSshCommand(input))
    await loadCommands()
    // 后端 data 带回新记录时直接用它的 id；否则在刷新后的列表里按内容找。
    pickedCmdId.value = saved?.id
      || commands.value.find(c => c.name === name && c.command === command.value)?.id
      || ''
    cancelSaveCmd()
  } catch (e) {
    toastError(getErrorMessage(e))
    logErr('SshBatchDialog.saveCmd', e)
  }
}

// 删除片段是不可逆操作：确认统一走全局 toast.confirm，不再用行内「点两次」。
async function requestDeleteCmd() {
  if (!pickedCmdId.value) return
  if (!(await confirm(t('sshBatchDeleteCmdConfirm')))) return
  await confirmDeleteCmd()
}

async function confirmDeleteCmd() {
  const id = pickedCmdId.value
  if (!id) return
  try {
    unwrap(await DeleteSshCommand(id))
    pickedCmdId.value = ''
    await loadCommands()
  } catch (e) {
    toastError(getErrorMessage(e))
    logErr('SshBatchDialog.deleteCmd', e)
  }
}

const canRun = computed(() =>
  !running.value
  && selected.value.size > 0
  && command.value.trim().length > 0
  && !!(plan.value && (plan.value.hosts?.length ?? 0) > 0),
)

/**
 * 是否需要执行前确认（toast.confirm）。
 *
 * 判定条件是「生产机」或「高风险命令」——普通测试机上跑 uptime 不值得
 * 打断用户，次数多了用户会养成无脑确认的习惯，那时确认就失效了。
 * 反过来，只要沾上生产机或命中 high 规则，就必须问一次。
 */
const needsConfirm = computed(() =>
  !!plan.value && (plan.value.prodCount > 0 || plan.value.riskLevel === 'high'),
)

const riskLevel = computed(() => plan.value?.riskLevel || '')
const runHint = computed(() => {
  if (running.value) return ''
  if (!selected.value.size) return t('sshBatchNoHost')
  if (!command.value.trim()) return t('sshBatchNoCommand')
  return ''
})

async function onRunClick() {
  // 去抖窗口（250ms）内改了勾选或命令就点执行时，预演还是旧输入的：
  // 先按当前输入重算一次，否则生产机确认会被跳过、命令却照发。
  if (plannedKey !== planKey()) {
    if (planTimer) { clearTimeout(planTimer); planTimer = null }
    await loadPlan()
  }
  if (!canRun.value) return
  // 生产机 / 高风险命令：执行前过一次 toast.confirm，确认前不发任何字节。
  if (needsConfirm.value && !(await confirm(t('sshBatchRunConfirm')))) return
  await startRun()
}

async function startRun() {
  // 行顺序取后端解析出的 hosts（可能已剔除刚被删掉的主机），
  // 而不是前端勾选集合——那是打开弹窗那一刻的快照。
  order.value = (plan.value?.hosts || []).map(h => h.hostId)
  results.value = {}
  liveOutput.value = {}
  expanded.value = new Set()
  summary.value = null
  // 新一批开始了，表里很快会出现本次的结果，「上次执行」的标记必须让位。
  lastAt.value = 0
  // id 由前端生成并先赋值：第一台可能在后端返回之前就跑完了，
  // 事件到达时前端必须已经有一个可比的 id，否则那条结果会被自己过滤掉。
  batchId.value = newBatchId()
  running.value = true
  try {
    const start = unwrap<SshBatchStart>(await SshBatchRun({
      batchId: batchId.value,
      hostIds: [...selected.value],
      command: command.value,
      timeoutSec: Number(timeoutSec.value) || 0,
      concurrency: Number(concurrency.value) || 0,
    }))
    // 后端兜底生成 id（正常不会发生）时以它为准，否则一条事件都收不到。
    if (start?.batchId && start.batchId !== batchId.value) batchId.value = start.batchId
    // 片段被执行一次后累加使用次数；失败静默降级，不影响批次结果。
    if (pickedCmdId.value) {
      try {
        unwrap(await TouchSshCommand(pickedCmdId.value))
      } catch (e) {
        logErr('SshBatchDialog.touchCmd', e)
      }
    }
  } catch (e) {
    running.value = false
    batchId.value = ''
    toastError(getErrorMessage(e))
  }
}

function newBatchId(): string {
  const c = globalThis.crypto
  if (c && typeof c.randomUUID === 'function') return c.randomUUID()
  return `batch-${Date.now()}-${Math.random().toString(36).slice(2, 10)}`
}

async function stop() {
  if (!running.value || !batchId.value) return
  try {
    unwrap(await SshBatchCancel(batchId.value))
  } catch (e) {
    toastError(getErrorMessage(e))
  }
  // 不在这里置 running=false：还在途中的主机要继续把结果报回来，
  // 等后端推 batch-done 才算真正结束（那时才知道有多少台没跑）。
}

/**
 * 关闭。
 *
 * 执行中关闭必须先问：关掉之后结果就没地方看了，而命令已经在机器上跑，
 * 静默关窗会让用户以为它停了。确认后取消，再关。
 */
async function requestClose() {
  if (running.value) {
    const ok = await confirm(t('sshBatchCloseConfirm'))
    if (!ok) return
    try {
      unwrap(await SshBatchCancel(batchId.value))
    } catch {
      // 取消失败不阻止关闭：用户已经决定走了，卡在这里更糟。
    }
    // 立刻解绑这个批次：后续到达的事件不该再往一个已经在关闭的窗口里写。
    batchId.value = ''
    running.value = false
  }
  // 关窗前再存一次：最后一台的 host 事件可能排在 summary 之后到，
  // 只靠 done 里存会漏掉它（漏掉的恰好是最新的一条）。
  if (summary.value) saveLastBatch()
  visible.value = false
}

function onKeydown(e: KeyboardEvent) {
  if (e.key === 'Escape') {
    void requestClose()
    return
  }
}

function rowOf(hostId: string): SshBatchHostResult | null {
  return results.value[hostId] || null
}

function statusOf(hostId: string): SshBatchStatus {
  const res = rowOf(hostId)
  if (res) return batchRowStatus(res, running.value)
  if (running.value) return 'running'
  // 已经结束但这一台没有任何结果：只可能是被取消（后端未执行的那部分）。
  return summary.value?.aborted ? 'canceled' : 'pending'
}

const STATUS_KEY: Record<SshBatchStatus, string> = {
  pending: 'sshBatchStatusPending',
  running: 'sshBatchStatusRunning',
  ok: 'sshBatchStatusOk',
  failed: 'sshBatchStatusFailed',
  errored: 'sshBatchStatusErrored',
  canceled: 'sshBatchStatusCanceled',
}

/**
 * 仅重试失败项：failed（跑了但退出码非 0）与 errored（根本没跑起来）。
 * canceled 不算——那是用户主动停掉的，自动重跑违背他的意图。
 */
const failedHostIds = computed(() =>
  order.value.filter(id => {
    const s = statusOf(id)
    return s === 'failed' || s === 'errored'
  }),
)

async function retryFailed() {
  if (!failedHostIds.value.length || running.value) return
  selected.value = new Set(failedHostIds.value)
  // canRun / needsConfirm 都依赖 plan：必须按新勾选重算，
  // 否则还拿着上一次「全部主机」的风险判定，可能漏掉生产机确认。
  await loadPlan()
  await onRunClick()
}

/** 导出前把每格截短：Excel 单元格上限 32767 字符，单台输出上限却是 128KB。 */
const CSV_CELL_CAP = 30000
function clipCsvCell(s: string): string {
  if (!s || s.length <= CSV_CELL_CAP) return s
  return s.slice(0, CSV_CELL_CAP) + '…'
}

function csvStamp(d: Date): string {
  const p = (n: number) => String(n).padStart(2, '0')
  return `${d.getFullYear()}${p(d.getMonth() + 1)}${p(d.getDate())}-${p(d.getHours())}${p(d.getMinutes())}${p(d.getSeconds())}`
}

/** 把当前这批结果导成 CSV 并触发下载。复用 utils/csv 的 BOM/CRLF/转义处理。 */
function exportResults() {
  if (!order.value.length) return
  try {
    const rows: (string | number)[][] = [[
      t('sshBatchColHost'), t('sshBatchColAddr'), t('sshBatchColEnv'), t('sshBatchColStatus'),
      t('sshBatchColExitCode'), t('sshBatchColErrorCode'), t('sshBatchColError'),
      t('sshBatchColDuration'), t('sshBatchColStdout'), t('sshBatchColStderr'),
    ]]
    for (const r of rowsOf()) {
      const res = rowOf(r.hostId)
      rows.push([
        r.name,
        r.addr,
        t(sshEnvKey(r.env)),
        t(STATUS_KEY[statusOf(r.hostId)]),
        res ? res.exitCode : '',
        res?.errorCode || '',
        res?.error || '',
        res ? res.durationMs : '',
        clipCsvCell(res?.stdout || ''),
        clipCsvCell(res?.stderr || ''),
      ])
    }
    downloadCsv(`quickdock-ssh-batch-${csvStamp(new Date())}.csv`, rows)
    toastSuccess(t('sshBatchExportDone'))
  } catch (e) {
    toastError(getErrorMessage(e))
    logErr('SshBatchDialog.exportResults', e)
  }
}

function rowsOf(): { hostId: string; name: string; addr: string; env: string }[] {
  // 结果表用 order（开跑快照），主机的展示名从 hosts 里补：
  // 后端结果里带了 name/addr/env，但还没回报的行只能靠本地数据。
  const byId = new Map(props.hosts.map(h => [h.id, h]))
  return order.value.map(id => {
    const res = results.value[id]
    const h = byId.get(id)
    return {
      hostId: id,
      name: res?.name || h?.name || h?.host || id,
      addr: res?.addr || (h ? sshTargetFull(h) : ''),
      env: res?.env || h?.env || '',
    }
  })
}

function outputOf(hostId: string): string {
  const res = results.value[hostId]
  if (res) {
    const parts: string[] = []
    if (res.stdout) parts.push(res.stdout)
    if (res.stderr) parts.push(res.stderr)
    return parts.join('\n').trim() || t('sshBatchEmptyOutput')
  }
  // 还没结束：展示实时累积的输出（同样是 stdout 在前、stderr 在后）
  const live = liveOutput.value[hostId]
  if (!live) return ''
  const parts: string[] = []
  if (live.stdout) parts.push(live.stdout)
  if (live.stderr) parts.push(live.stderr)
  return parts.join('\n').trim()
}

function toggleExpand(hostId: string) {
  const next = new Set(expanded.value)
  if (next.has(hostId)) next.delete(hostId)
  else next.add(hostId)
  expanded.value = next
}

/**
 * 每台的耗时。
 *
 * 不复用 utils/ssh 的 formatDuration：那个是终端会话存活时长，按秒取整，
 * 300ms 会显示成 "0s"——而批量执行里「哪台快哪台慢」正是要看的，
 * 毫秒级差异必须保留。
 */
function batchDuration(ms: number): string {
  if (!ms) return ''
  if (ms < 1000) return `${ms} ms`
  return `${(ms / 1000).toFixed(1)} s`
}

/** 首次打开（或有新的预选）时重置状态。 */
function reset() {
  selected.value = new Set((props.preselect || []).filter(id => {
    const h = props.hosts.find(x => x.id === id)
    return !!h && !h.isFolder
  }))
  command.value = ''
  timeoutSec.value = 30
  concurrency.value = 6
  plan.value = null
  plannedKey = ''
  planErr.value = ''
  running.value = false
  batchId.value = ''
  results.value = {}
  liveOutput.value = {}
  order.value = []
  summary.value = null
  expanded.value = new Set()
  lastAt.value = 0
  // 片段库：每次打开重新拉一遍（别处可能增删过片段），并复位选中与内联态。
  pickedCmdId.value = ''
  savingCmd.value = false
  newCmdName.value = ''
  void loadCommands()
  // 先把上一次的结果接回来，必要时再补预演：预演会按（可能已被上次命令填充的）
  // 命令重新算风险等级，顺序反了就会拿空命令算一次再算第二次。
  restoreLastBatch()
  if (selected.value.size) void loadPlan()
}

// ---- 上一次执行的留存 ----

function clipOutput(s: string): string {
  if (!s || s.length <= LAST_OUTPUT_CAP) return s
  return s.slice(0, LAST_OUTPUT_CAP) + '\n…'
}

function saveLastBatch() {
  try {
    const results: Record<string, SshBatchHostResult> = {}
    for (const [id, r] of Object.entries(results.value)) {
      results[id] = { ...r, stdout: clipOutput(r.stdout), stderr: clipOutput(r.stderr) }
    }
    const snap: LastBatch = {
      batchId: batchId.value,
      command: command.value,
      timeoutSec: timeoutSec.value,
      finishedAt: Date.now(),
      order: [...order.value],
      summary: summary.value,
      results,
    }
    writeStored(LAST_KEY, JSON.stringify(snap))
  } catch {
    // 写不进去（配额满 / 隐私模式）就算了：这是「顺手记一下」，
    // 不该因为它让一次已经执行完的批量跑看起来失败了。
    removeStored(LAST_KEY)
  }
}

/** 接回上一次的结果。返回是否真的恢复了内容。 */
function restoreLastBatch(): boolean {
  let snap: LastBatch | null = null
  try {
    const raw = localStorage.getItem(LAST_KEY)
    if (raw) snap = JSON.parse(raw) as LastBatch
  } catch {
    return false
  }
  if (!snap || !Array.isArray(snap.order) || !snap.order.length) return false
  // 只恢复「主机还在」的行：主机被删掉后没有名字可显示，留着只会是一行
  // 认不出来的 id。全部主机都没了就当没有历史。
  const alive = new Set(props.hosts.map(h => h.id))
  const order0 = snap.order.filter(id => alive.has(id))
  if (!order0.length) return false
  order.value = order0
  results.value = snap.results || {}
  summary.value = snap.summary || null
  command.value = snap.command || ''
  timeoutSec.value = snap.timeoutSec || 30
  lastAt.value = snap.finishedAt || 0
  return true
}

watch(visible, v => {
  if (v) reset()
})

onMounted(() => {
  offHost = Events.On(EVENT_BATCH_HOST, (ev: unknown) => {
    // Wails 的回调参数是事件信封 { name, data, sender? }，Go 侧负载在 .data。
    const res = ((ev as { data?: SshBatchHostResult })?.data ?? ev) as SshBatchHostResult
    // 只认自己这一批：同一时刻可能有另一批在跑（另一个窗口/另一个标签）。
    if (!res || !res.hostId || res.batchId !== batchId.value) return
    // 整体替换而不是原地改属性：results 是 ref 里的普通对象，
    // 原地赋值在深层属性上要靠 Vue 的响应式代理兜底，替换最稳。
    results.value = { ...results.value, [res.hostId]: res }
    // 完整结果已到，实时累积的那份让位并释放
    if (liveOutput.value[res.hostId]) {
      const next = { ...liveOutput.value }
      delete next[res.hostId]
      liveOutput.value = next
    }
  })
  offOutput = Events.On(EVENT_BATCH_OUTPUT, (ev: unknown) => {
    const chunk = ((ev as { data?: BatchHostOutput })?.data ?? ev) as BatchHostOutput
    if (!chunk || !chunk.hostId || !chunk.data || chunk.batchId !== batchId.value) return
    // 终态结果已到：以完整结果为准，忽略迟到的片段
    if (results.value[chunk.hostId]) return
    const cur = liveOutput.value[chunk.hostId] || { stdout: '', stderr: '' }
    const key = chunk.stream === 'stderr' ? 'stderr' : 'stdout'
    if (cur[key].length >= LIVE_OUTPUT_CAP) return
    const merged = cur[key] + chunk.data
    const clipped = merged.length > LIVE_OUTPUT_CAP ? merged.slice(0, LIVE_OUTPUT_CAP) : merged
    liveOutput.value = { ...liveOutput.value, [chunk.hostId]: { ...cur, [key]: clipped } }
  })
  offDone = Events.On(EVENT_BATCH_DONE, (ev: unknown) => {
    // 同 host 事件：负载在事件信封的 .data 里。
    const sum = ((ev as { data?: SshBatchSummary })?.data ?? ev) as SshBatchSummary
    if (!sum || sum.batchId !== batchId.value) return
    summary.value = sum
    running.value = false
    const msg = t(sum.aborted ? 'sshBatchDoneAborted' : 'sshBatchDone', {
      ok: sum.succeeded,
      fail: sum.failed,
      err: sum.errored + sum.canceled,
    })
    if (sum.aborted || sum.errored > 0) toastError(msg)
    else toastSuccess(msg)
    saveLastBatch()
  })
})

onBeforeUnmount(() => {
  // 窗口/页面被直接销毁（不是点关闭）时也留一份，否则这条路径上的结果全丢。
  if (summary.value) saveLastBatch()
  offHost?.()
  offHost = null
  offOutput?.()
  offOutput = null
  offDone?.()
  offDone = null
  if (planTimer) clearTimeout(planTimer)
})
</script>

<template>
  <Teleport to="body">
    <Transition name="batch">
      <div v-if="visible" v-dialog class="batch-overlay" @mousedown.self="requestClose" @keydown="onKeydown">
        <div ref="panelRef" class="batch-panel" role="dialog" aria-modal="true">
          <header class="batch-head">
            <div class="batch-head-text">
              <span class="batch-title">{{ t('sshBatchTitle') }}</span>
              <span class="batch-sub">{{ t('sshBatchSubtitle') }}</span>
            </div>
            <button class="batch-x" :title="running ? t('sshBatchStop') : t('close')" @click="requestClose">
              <X :size="16" />
            </button>
          </header>

          <div class="batch-body">
            <!-- 左：目标主机勾选 -->
            <aside class="batch-pick">
              <div class="batch-pick-head">
                <span class="batch-pick-title">{{ t('sshBatchHosts') }}</span>
                <em class="batch-pick-count">{{ t('sshBatchSelected', { n: selected.size }) }}</em>
              </div>
              <div class="batch-pick-tools">
                <button class="batch-mini" :disabled="running || !hostTotal" @click="selectAll">
                  {{ t('sshBatchSelectAll') }}
                </button>
                <button class="batch-mini" :disabled="running || !selected.size" @click="clearAll">
                  {{ t('sshBatchClear') }}
                </button>
              </div>
              <div class="batch-pick-list">
                <button
                  v-for="n in allNodes"
                  :key="n.host.id"
                  class="batch-pick-row"
                  :class="{ folder: n.kind === 'folder', on: isChecked(n.host.id, n.kind === 'folder') }"
                  :style="{ paddingLeft: 8 + n.depth * 14 + 'px' }"
                  :disabled="running"
                  @click="toggle(n.host.id, n.kind === 'folder')"
                >
                  <span class="batch-box" :class="{ on: isChecked(n.host.id, n.kind === 'folder') }">
                    <Check v-if="isChecked(n.host.id, n.kind === 'folder')" :size="10" />
                  </span>
                  <Folder v-if="n.kind === 'folder'" :size="12" class="batch-pick-icon" />
                  <Server v-else :size="12" class="batch-pick-icon" />
                  <span class="batch-pick-name">{{ n.host.name || n.host.host }}</span>
                  <span
                    v-if="n.kind === 'host'"
                    class="batch-env"
                    :class="sshEnvClass(n.host.env)"
                  >{{ t(sshEnvKey(n.host.env)) }}</span>
                </button>
                <p v-if="!hostTotal" class="batch-pick-empty">{{ t('sshPickHost') }}</p>
              </div>
            </aside>

            <!-- 右：命令 + 风险 + 操作 -->
            <section class="batch-cmd">
              <label class="batch-label" for="batch-cmd-input">{{ t('sshBatchCommand') }}</label>

              <!-- 片段工具条：选中后走 schedulePlan() 重新预演，绝不直接放行 -->
              <div class="batch-snips">
                <select
                  v-model="pickedCmdId"
                  class="batch-snip-select"
                  :disabled="running"
                  @change="onPickCmd"
                >
                  <option value="">{{ t('sshCmdPick') }}</option>
                  <option
                    v-for="c in cmdUngrouped"
                    :key="c.id"
                    :value="c.id"
                    :title="c.description || undefined"
                  >{{ c.name }}</option>
                  <optgroup v-for="g in cmdGrouped" :key="g.category" :label="g.category">
                    <option
                      v-for="c in g.items"
                      :key="c.id"
                      :value="c.id"
                      :title="c.description || undefined"
                    >{{ c.name }}</option>
                  </optgroup>
                </select>
                <span v-if="!commands.length" class="batch-snip-empty">{{ t('sshCmdEmpty') }}</span>
                <button
                  class="batch-snip-btn qd-btn"
                  :disabled="running || !command.trim() || savingCmd"
                  @click="startSaveCmd"
                >{{ t('sshCmdSave') }}</button>
                <button
                  class="batch-snip-btn qd-btn"
                  :disabled="running || !pickedCmdId || savingCmd"
                  @click="requestDeleteCmd"
                >{{ t('sshCmdDelete') }}</button>
              </div>

              <div v-if="savingCmd" class="batch-snip-save">
                <input
                  v-model="newCmdName"
                  class="batch-snip-input"
                  type="text"
                  :placeholder="t('sshCmdName')"
                  :disabled="running"
                />
                <button
                  class="batch-snip-btn qd-btn"
                  :disabled="running || !newCmdName.trim()"
                  @click="confirmSaveCmd"
                >{{ t('sshCmdSaveConfirm') }}</button>
                <button class="batch-snip-btn qd-btn" :disabled="running" @click="cancelSaveCmd">
                  {{ t('sshCmdCancel') }}
                </button>
              </div>

              <textarea
                id="batch-cmd-input"
                v-model="command"
                class="batch-textarea"
                rows="5"
                spellcheck="false"
                :disabled="running"
                :placeholder="t('sshBatchCommandPlaceholder')"
                @input="schedulePlan"
              />

              <div class="batch-opts">
                <label class="batch-opt">
                  <span>{{ t('sshBatchTimeout') }}</span>
                  <input v-model.number="timeoutSec" type="number" min="1" max="600" :disabled="running" />
                </label>
                <label class="batch-opt" :title="t('sshBatchConcurrencyHint')">
                  <span>{{ t('sshBatchConcurrency') }}</span>
                  <input v-model.number="concurrency" type="number" min="1" max="16" :disabled="running" />
                </label>
              </div>

              <!--
                风险与生产机提示必须在按钮**之前**。
                放在按钮下方等于让用户先点了才看到——那时命令已经发出去了。
              -->
              <div v-if="plan?.prodCount" class="batch-warn">
                <ShieldAlert :size="13" />
                <span>{{ t('sshBatchProdWarn', { n: plan.prodCount }) }}</span>
              </div>
              <div v-if="riskLevel" class="batch-risk" :data-level="riskLevel">
                <AlertTriangle :size="13" />
                <div class="batch-risk-text">
                  <strong>{{ t('sshBatchHighRisk') }}</strong>
                  <span>{{ plan?.riskNote }}</span>
                </div>
              </div>
              <div v-if="planErr" class="batch-warn">
                <AlertTriangle :size="13" />
                <span>{{ planErr }}</span>
              </div>

              <div v-if="plan?.skipped?.length" class="batch-skip">
                <div class="batch-skip-head">
                  <AlertTriangle :size="12" />
                  <span>{{ t('sshBatchSkipped', { n: plan.skipped.length }) }}</span>
                </div>
                <p class="batch-skip-hint">{{ t('sshBatchSkippedHint') }}</p>
                <ul class="batch-skip-list">
                  <li v-for="s in plan.skipped" :key="s.hostId">
                    <span class="batch-skip-name">{{ s.name || s.hostId }}</span>
                    <span class="batch-skip-why">{{ s.detail }}</span>
                  </li>
                </ul>
              </div>

              <div class="batch-actions">
                <span v-if="runHint" class="batch-run-hint">{{ runHint }}</span>
                <button
                  v-if="running"
                  class="batch-btn qd-btn batch-stop"
                  @click="stop"
                >
                  <Square :size="13" />
                  <span>{{ t('sshBatchStop') }}</span>
                </button>
                <button
                  v-else
                  class="batch-btn qd-btn batch-run"
                  :class="{ danger: needsConfirm }"
                  :disabled="!canRun"
                  @click="onRunClick"
                >
                  <Play :size="13" />
                  <span>{{ t('sshBatchRun') }}</span>
                </button>
              </div>
            </section>
          </div>

          <!-- 结果区：开跑后出现，逐台落行 -->
          <div v-if="order.length" class="batch-results">
            <div class="batch-results-head">
              <span class="batch-results-title">{{ t('sshBatchResults') }}</span>
              <span v-if="lastAt" class="batch-results-last">
                {{ t('sshBatchLastRun', { time: lastRunTime }) }}
              </span>
              <span v-if="summary" class="batch-results-sum">
                {{ t(summary.aborted ? 'sshBatchDoneAborted' : 'sshBatchDone', {
                  ok: summary.succeeded,
                  fail: summary.failed,
                  err: summary.errored + summary.canceled,
                }) }}
                <em>{{ batchDuration(summary.durationMs) }}</em>
              </span>
              <span class="batch-results-tools">
                <button
                  v-if="order.length"
                  class="batch-results-tool"
                  :title="t('sshBatchExport')"
                  @click="exportResults"
                >
                  <Download :size="11" />
                  <span>{{ t('sshBatchExport') }}</span>
                </button>
                <button
                  v-if="failedHostIds.length"
                  class="batch-results-tool"
                  :disabled="running"
                  :title="t('sshBatchRetryFailed')"
                  @click="retryFailed"
                >
                  <RotateCcw :size="11" />
                  <span>{{ t('sshBatchRetryFailedN', { n: failedHostIds.length }) }}</span>
                </button>
              </span>
            </div>
            <div class="batch-result-list">
              <div v-for="row in rowsOf()" :key="row.hostId" class="batch-result">
                <button class="batch-result-row" @click="toggleExpand(row.hostId)">
                  <ChevronDown v-if="expanded.has(row.hostId)" :size="12" />
                  <ChevronRight v-else :size="12" />
                  <span class="batch-result-name">{{ row.name }}</span>
                  <span class="batch-result-addr">{{ row.addr }}</span>
                  <span class="batch-env" :class="sshEnvClass(row.env)">{{ t(sshEnvKey(row.env)) }}</span>
                  <span class="batch-result-meta">
                    <template v-if="rowOf(row.hostId)?.errorCode">
                      <span class="batch-code">{{ rowOf(row.hostId)?.error || t(STATUS_KEY[statusOf(row.hostId)]) }}</span>
                    </template>
                    <template v-else-if="rowOf(row.hostId) && rowOf(row.hostId)!.exitCode !== 0">
                      {{ t('sshBatchExitCode', { code: rowOf(row.hostId)!.exitCode }) }}
                    </template>
                    <em>{{ batchDuration(rowOf(row.hostId)?.durationMs || 0) }}</em>
                  </span>
                  <span class="batch-badge" :data-status="statusOf(row.hostId)">
                    {{ t(STATUS_KEY[statusOf(row.hostId)]) }}
                  </span>
                </button>
                <pre v-if="expanded.has(row.hostId)" class="batch-result-out">{{ outputOf(row.hostId) }}</pre>
              </div>
            </div>
          </div>
        </div>
      </div>
    </Transition>
  </Teleport>
</template>

<style scoped>
.batch-overlay {
  position: fixed;
  inset: 0;
  z-index: var(--z-modal);
  display: flex;
  align-items: center;
  justify-content: center;
  background: var(--color-bg-overlay);
  backdrop-filter: blur(2px);
}

.batch-panel {
  display: flex;
  flex-direction: column;
  width: 780px;
  max-width: 94vw;
  max-height: 86vh;
  background: var(--color-popover-bg);
  border: 1px solid var(--popover-border-color);
  border-radius: var(--radius-md);
  box-shadow: 0 16px 56px var(--color-bg-overlay);
  overflow: hidden;
}

.batch-head {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: var(--space-4);
  flex: 0 0 auto;
  padding: var(--space-5) var(--space-6);
  border-bottom: 1px solid var(--color-border);
}

.batch-head-text {
  display: flex;
  flex-direction: column;
  gap: var(--space-1);
  min-width: 0;
}

.batch-title {
  font-size: var(--text-base);
  font-weight: 600;
  color: var(--color-text-primary);
}

.batch-sub {
  font-size: var(--text-caption);
  color: var(--color-text-caption);
}

.batch-x {
  display: flex;
  padding: var(--space-2);
  color: var(--color-text-muted);
  background: none;
  border: none;
  border-radius: var(--radius-xs);
  cursor: pointer;
}

.batch-x:hover {
  color: var(--color-text-primary);
  background: var(--color-bg-active);
}

.batch-body {
  display: flex;
  flex: 1 1 auto;
  min-height: 0;
}

/* ---- 左侧勾选 ---- */
.batch-pick {
  display: flex;
  flex-direction: column;
  flex: 0 0 264px;
  min-height: 0;
  border-right: 1px solid var(--color-border);
  background: var(--color-bg-secondary);
}

.batch-pick-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--space-2);
  padding: var(--space-4) var(--space-4) var(--space-2);
}

.batch-pick-title {
  font-size: var(--text-sm);
  font-weight: 600;
  color: var(--color-text-primary);
}

.batch-pick-count {
  font-size: var(--text-xs);
  font-style: normal;
  color: var(--color-text-muted);
}

.batch-pick-tools {
  display: flex;
  gap: var(--space-2);
  padding: 0 var(--space-4) var(--space-3);
}

.batch-mini {
  padding: var(--space-1) 7px;
  font-size: var(--text-xs);
  color: var(--color-text-secondary);
  background: var(--color-bg-tertiary);
  border: 1px solid var(--color-border);
  border-radius: var(--radius-xs);
  cursor: pointer;
}

.batch-mini:hover:not(:disabled) {
  color: var(--color-text-primary);
  background: var(--color-bg-hover);
}

.batch-mini:disabled {
  cursor: default;
  color: var(--color-text-disabled);
}

.batch-pick-list {
  flex: 1 1 auto;
  min-height: 120px;
  overflow-y: auto;
  padding-bottom: var(--space-3);
}

.batch-pick-row {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  width: 100%;
  padding: 5px var(--space-4) 5px var(--space-4);
  font-size: var(--text-sm);
  font-family: inherit;
  text-align: left;
  color: var(--color-text-secondary);
  background: transparent;
  border: none;
  cursor: pointer;
}

.batch-pick-row:hover:not(:disabled) {
  background: var(--color-bg-hover);
}

.batch-pick-row.on {
  color: var(--color-text-primary);
}

.batch-pick-row.folder {
  font-weight: 600;
  color: var(--color-text-primary);
}

.batch-pick-row:disabled {
  cursor: default;
  color: var(--color-text-disabled); background: var(--color-bg-tertiary); 
}

/* 自绘勾选框：原生 checkbox 在暗色主题下与整体风格完全脱节，
   且无法表达「分组半选」这种状态（这里用整组全选/全不选规避了半选）。 */
.batch-box {
  display: flex;
  align-items: center;
  justify-content: center;
  flex: 0 0 auto;
  width: 13px;
  height: 13px;
  color: var(--color-accent-text);
  background: var(--color-bg-primary);
  border: 1px solid var(--color-border);
  border-radius: var(--radius-xs);
}

.batch-box.on {
  background: var(--color-accent);
  border-color: var(--color-accent);
}

.batch-pick-icon {
  flex: 0 0 auto;
  color: var(--color-text-muted);
}

.batch-pick-name {
  flex: 1 1 auto;
  min-width: 0;
  overflow: hidden;
  white-space: nowrap;
  text-overflow: ellipsis;
}

.batch-pick-empty {
  margin: 0;
  padding: var(--space-4);
  font-size: var(--text-caption);
  color: var(--color-text-caption);
}

/* ---- 环境徽标（与主树同一套色）---- */
.batch-env {
  flex: 0 0 auto;
  padding: 0 5px;
  font-size: var(--text-2xs);
  line-height: 1.6;
  border-radius: var(--radius-full);
  border: 1px solid transparent;
}

.batch-env.env-prod {
  color: var(--color-danger-text);
  background: var(--color-danger-bg);
  border-color: var(--color-danger-border);
}

.batch-env.env-staging {
  color: var(--color-warning-ink);
  background: var(--color-warning-bg);
  border-color: var(--color-warning-border);
}

.batch-env.env-test {
  color: var(--color-text-muted);
  background: var(--color-bg-tertiary);
  border-color: var(--color-border);
}

/* ---- 右侧命令区 ---- */
.batch-cmd {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
  flex: 1 1 auto;
  min-width: 0;
  min-height: 0;
  padding: var(--space-4) var(--space-6) var(--space-5);
  overflow-y: auto;
}

.batch-label {
  font-size: var(--text-sm);
  font-weight: 600;
  color: var(--color-text-primary);
}

.batch-textarea {
  width: 100%;
  padding: var(--space-3);
  font-family: var(--font-mono);
  font-size: var(--text-sm);
  line-height: 1.6;
  color: var(--color-text-primary);
  background: var(--color-bg-secondary);
  border: 1px solid var(--color-border);
  border-radius: var(--radius-xs);
  outline: none;
  resize: vertical;
}

.batch-textarea:focus {
  border-color: var(--color-border-focus-soft);
}

.batch-opts {
  display: flex;
  gap: var(--space-4);
}

.batch-opt {
  display: flex;
  flex-direction: column;
  gap: 3px;
  font-size: var(--text-caption);
  color: var(--color-text-caption);
}

.batch-opt input {
  width: 76px;
  padding: 3px var(--space-3);
  font-size: var(--text-sm);
  font-family: inherit;
  color: var(--color-text-primary);
  background: var(--color-bg-secondary);
  border: 1px solid var(--color-border);
  border-radius: var(--radius-xs);
  outline: none;
}

.batch-opt input:focus {
  border-color: var(--color-border-focus-soft);
}

/* ---- 提示块 ---- */
.batch-warn,
.batch-risk,
.batch-skip {
  display: flex;
  align-items: flex-start;
  gap: var(--space-2);
  padding: var(--space-3);
  font-size: var(--text-xs);
  line-height: 1.6;
  border-radius: var(--radius-xs);
  border: 1px solid transparent;
}

.batch-warn {
  color: var(--color-warning-ink);
  background: var(--color-warning-bg);
  border-color: var(--color-warning-border);
}

.batch-risk {
  color: var(--color-text-secondary);
  background: var(--color-bg-tertiary);
  border-color: var(--color-border);
}

.batch-risk[data-level='high'] {
  color: var(--color-danger-text);
  background: var(--color-danger-bg);
  border-color: var(--color-danger-border);
}

.batch-risk-text {
  display: flex;
  flex-direction: column;
  gap: var(--space-1);
  min-width: 0;
}

.batch-risk-text strong {
  font-weight: 600;
}

.batch-skip {
  flex-direction: column;
  gap: var(--space-2);
  color: var(--color-text-secondary);
  background: var(--color-bg-secondary);
  border-color: var(--color-border);
}

.batch-skip-head {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  font-weight: 600;
  color: var(--color-warning-ink);
}

.batch-skip-hint {
  margin: 0;
  color: var(--color-text-muted);
}

.batch-skip-list {
  margin: 0;
  padding: 0;
  list-style: none;
  display: flex;
  flex-direction: column;
  gap: 3px;
}

.batch-skip-list li {
  display: flex;
  gap: var(--space-2);
}

.batch-skip-name {
  flex: 0 0 auto;
  color: var(--color-text-primary);
}

.batch-skip-why {
  min-width: 0;
  color: var(--color-text-muted);
}

/* ---- 操作按钮 ---- */
.batch-actions {
  display: flex;
  align-items: center;
  justify-content: flex-end;
  gap: var(--space-3);
  margin-top: auto;
  padding-top: var(--space-2);
}

.batch-run-hint {
  margin-right: auto;
  font-size: var(--text-caption);
  color: var(--color-text-caption);
}

.batch-btn {
  display: inline-flex;
  align-items: center;
  gap: var(--space-2);
  height: 28px; padding: 0 11px;
  font-size: var(--text-sm);
  font-family: inherit;
  border-radius: var(--radius-sm);
  border: 1px solid transparent;
  cursor: pointer;
  transition: background var(--transition-fast), color var(--transition-fast);
}

.batch-run {
  color: var(--color-text-secondary);
  background: var(--color-bg-tertiary);
  border-color: var(--color-hairline);
}

.batch-run:hover:not(:disabled) {
  color: var(--color-text-primary);
  background: var(--color-bg-hover);
  border-color: var(--color-border-light);
}

.batch-run.danger {
  color: var(--color-danger-text);
  background: var(--color-danger-bg);
  border-color: var(--color-danger-border);
}
.batch-run.danger:hover:not(:disabled) { background: var(--color-danger-hover); border-color: var(--color-danger-hover); }

.batch-run:disabled {
  cursor: default;
  background: var(--color-bg-tertiary); color: var(--color-text-disabled); border-color: var(--color-border);
}

.batch-stop {
  color: var(--color-danger-text);
  background: transparent;
  border-color: var(--color-danger-border);
}

.batch-stop:hover {
  background: var(--color-danger-bg);
}

/* ---- 结果区 ---- */
.batch-results {
  display: flex;
  flex-direction: column;
  flex: 0 0 auto;
  max-height: 42%;
  min-height: 0;
  border-top: 1px solid var(--color-border);
  background: var(--color-bg-primary);
}

.batch-results-head {
  display: flex;
  align-items: baseline;
  justify-content: space-between;
  gap: var(--space-3);
  padding: var(--space-3) var(--space-6);
}

.batch-results-title {
  font-size: var(--text-sm);
  font-weight: 600;
  color: var(--color-text-primary);
}

.batch-results-sum {
  display: inline-flex;
  gap: var(--space-2);
  font-size: var(--text-caption);
  color: var(--color-text-caption);
}

/* 「上次执行」标记：用提示色而不是正文色，一眼能看出这不是本次跑出来的 */
.batch-results-last {
  padding: 1px var(--space-2);
  font-size: var(--text-2xs);
  color: var(--color-warning-ink);
  background: var(--color-bg-secondary);
  border-radius: var(--radius-xs);
}

/* 结果头右侧工具：导出 + 仅重试失败项，跟随结果区一起出现。 */
.batch-results-tools {
  display: inline-flex;
  align-items: center;
  gap: var(--space-2);
  margin-left: auto;
}

.batch-results-tool {
  display: inline-flex;
  align-items: center;
  gap: var(--space-2);
  padding: 2px var(--space-3);
  font-size: var(--text-xs);
  font-family: inherit;
  color: var(--color-text-secondary);
  background: var(--color-bg-tertiary);
  border: 1px solid var(--color-border);
  border-radius: var(--radius-xs);
  cursor: pointer;
}

.batch-results-tool:hover:not(:disabled) {
  color: var(--color-text-primary);
  background: var(--color-bg-hover);
}

.batch-results-tool:disabled {
  color: var(--color-text-disabled);
  cursor: default;
}

.batch-result-list {
  flex: 1 1 auto;
  min-height: 0;
  overflow-y: auto;
  padding-bottom: var(--space-3);
}

.batch-result-row {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  width: 100%;
  padding: var(--space-2) var(--space-6);
  font-size: var(--text-xs);
  font-family: inherit;
  text-align: left;
  color: var(--color-text-secondary);
  background: transparent;
  border: none;
  cursor: pointer;
}

.batch-result-row:hover {
  background: var(--color-bg-hover);
}

.batch-result-name {
  flex: 0 0 auto;
  max-width: 160px;
  overflow: hidden;
  white-space: nowrap;
  text-overflow: ellipsis;
  color: var(--color-text-primary);
}

.batch-result-addr {
  flex: 0 0 auto;
  font-size: var(--text-caption);
  color: var(--color-text-caption);
}

.batch-result-meta {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  flex: 1 1 auto;
  min-width: 0;
  justify-content: flex-end;
  font-size: var(--text-caption);
  color: var(--color-text-caption);
}

.batch-result-meta em {
  font-style: normal;
  opacity: 0.75;
}

.batch-code {
  max-width: 260px;
  overflow: hidden;
  white-space: nowrap;
  text-overflow: ellipsis;
}

.batch-badge {
  flex: 0 0 auto;
  min-width: 44px;
  padding: 1px var(--space-3);
  font-size: var(--text-2xs);
  text-align: center;
  border-radius: var(--radius-full);
  border: 1px solid transparent;
}

.batch-badge[data-status='pending'] {
  color: var(--color-text-muted);
  background: var(--color-bg-tertiary);
  border-color: var(--color-border);
}

.batch-badge[data-status='running'] {
  color: var(--color-accent-ink);
  background: var(--color-accent-bg);
  border-color: var(--color-accent-border);
}

.batch-badge[data-status='ok'] {
  color: var(--color-success-ink);
  background: var(--color-success-bg);
  border-color: var(--color-success-border);
}

.batch-badge[data-status='failed'] {
  color: var(--color-warning-ink);
  background: var(--color-warning-bg);
  border-color: var(--color-warning-border);
}

.batch-badge[data-status='errored'] {
  color: var(--color-danger-text);
  background: var(--color-danger-bg);
  border-color: var(--color-danger-border);
}

.batch-badge[data-status='canceled'] {
  color: var(--color-text-muted);
  background: var(--color-bg-tertiary);
  border-color: var(--color-border);
}

.batch-result-out {
  margin: 0 var(--space-6) var(--space-2);
  padding: var(--space-3);
  max-height: 180px;
  overflow: auto;
  font-family: var(--font-mono);
  font-size: var(--text-xs);
  line-height: 1.55;
  color: var(--color-text-primary);
  background: var(--color-card-bg);
  border: 1px solid var(--card-border-color);
  border-radius: var(--radius-xs);
  white-space: pre-wrap;
  word-break: break-all;
}

/* 命令片段工具条 */
.batch-snips { display: flex; align-items: center; flex-wrap: wrap; gap: var(--space-2); }
.batch-snip-select {
  flex: 1 1 auto;
  min-width: 120px;
  padding: 3px var(--space-3);
  font-size: var(--text-xs);
  font-family: inherit;
  color: var(--color-text-primary);
  background: var(--color-bg-secondary);
  border: 1px solid var(--color-border);
  border-radius: var(--radius-xs);
  outline: none;
}
.batch-snip-select:focus { border-color: var(--color-border-focus-soft); }
.batch-snip-select:disabled { color: var(--color-text-disabled); cursor: default; }
.batch-snip-empty { font-size: var(--text-caption); color: var(--color-text-caption); }
.batch-snip-btn {
  flex: 0 0 auto;
  padding: 3px var(--space-4);
  font-size: var(--text-xs);
  font-family: inherit;
  color: var(--color-text-secondary);
  background: var(--color-bg-tertiary);
  border: 1px solid var(--color-border);
  border-radius: var(--radius-xs);
  cursor: pointer;
}
.batch-snip-btn:hover:not(:disabled) { color: var(--color-text-primary); background: var(--color-bg-hover); }
.batch-snip-btn.danger {
  color: var(--color-danger-text);
  background: var(--color-danger-bg);
  border-color: var(--color-danger-border);
}
.batch-snip-btn:disabled { color: var(--color-text-disabled); cursor: default; }
.batch-snip-save { display: flex; align-items: center; gap: var(--space-2); }
.batch-snip-input {
  flex: 1 1 auto;
  min-width: 0;
  padding: 3px var(--space-3);
  font-size: var(--text-xs);
  font-family: inherit;
  color: var(--color-text-primary);
  background: var(--color-bg-secondary);
  border: 1px solid var(--color-border);
  border-radius: var(--radius-xs);
  outline: none;
}
.batch-snip-input:focus { border-color: var(--color-border-focus-soft); }

/* 过渡 */
.batch-enter-active,
.batch-leave-active {
  transition: opacity 120ms ease;
}

.batch-enter-from,
.batch-leave-to {
  opacity: 0;
}
</style>
