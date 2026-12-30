<script lang="ts" setup>
/**
 * 单个 SSH 会话视图：终端 + 会话头 + 连接编排。
 *
 * 连接顺序是刻意的（与 SshTerminal 的约定配套）：
 *   挂载终端 → 拿到 cols/rows → 调 Connect → 把 sessionId 交回终端。
 * 必须先挂终端再连：Connect 一返回远端就会吐 banner/提示符，若此时还没挂监听，
 * 首批输出会整段丢掉，用户看到的是一个黑屏，直到他敲了一下键才出现内容。
 *
 * 多标签下的生命周期（#13）：本组件只管连，不管断。
 * 卸载时不 Disconnect —— 切标签走 v-show 不卸载，但父级重建标签栏、
 * 删除主机等场景会卸载，那时直接断线会让其它标签之外的东西莫名断掉。
 * 断开统一由 SshPage 在「用户明确要关这个标签」时调用。
 */
import { computed, nextTick, onBeforeUnmount, onMounted, onUnmounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { Events } from '@wailsio/runtime'
import { Loader2, RotateCw, Sparkles, Unplug } from '@lucide/vue'
import { AnswerSshChallenge, Connect, Disconnect, ListSessions, Resize, SaveHost } from '../../bindings/quickdock/services/sshx/sshservice'
import { apiErrorCode, apiErrorData, unwrap } from '../utils/api'
import { getErrorMessage } from '../utils/error'
import { logErr } from '../utils/logger'
import { requestCredential } from '../composables/useCredential'
import { usePollScheduler } from '../composables/usePollScheduler'
import { SSH_ERR } from '../utils/ssh'
import { formatBytes } from '../utils/bytes'
import { useAIAvailability } from '../composables/useAIAvailability'
import { useToast } from '../composables/useToast'
import {
  formatDuration,
  isFingerprintError,
  sshErrorText,
  sshTargetFull,
  type SshConnectResult,
  type SshHost,
  type SshHostKeyInfo,
  type SshSessionInfo,
} from '../utils/ssh'
import SshTerminal from './SshTerminal.vue'
import SshAiPanel from './SshAiPanel.vue'
import SshFingerprintDialog from './SshFingerprintDialog.vue'
import SshPasteDialog from './SshPasteDialog.vue'
import SshChallengeDialog from './SshChallengeDialog.vue'

const { t } = useI18n()
const { error: toastError } = useToast()

const props = defineProps<{
  host: SshHost
  /**
   * 要接回的既有会话（#12）。
   *
   * 有值时不发起新连接，直接把 sessionId 交给终端并回放历史输出——
   * 这就是「关窗不断连」的兑现方式。单行粘贴确认等交互都照常可用，
   * 因为写路径与会话来源无关。
   */
  resume?: SshSessionInfo | null
  /**
   * 是否为当前可见的标签。由父页面在切标签时置位。
   *
   * 切标签后必须把焦点交还给终端：点击标签栏时焦点落在 <button> 上，
   * 终端没有焦点的话用户敲的键全被浏览器吃掉，看起来就是「终端卡死」。
   */
  focused?: boolean
  /**
   * 登录后是否给远端 shell 注入目录上报钩子（OSC 7）。
   *
   * 必须在 Connect 时就定下来：钩子是连接时写进会话的一行命令，
   * 连完再改这个值不会补注入，得重连才生效。缺省关闭（undefined = false），
   * 由 SshPage 显式传下来，这样单独复用本组件的地方不会被偷偷改远端 shell。
   */
  shellIntegration?: boolean
}>()
const emit = defineEmits<{
  /** 连接状态变化：标签栏据此显示转圈 / 清除忙碌态 */
  busy: [busy: boolean]
  /** 拿到 sessionId：标签栏据此在关标签时知道该断哪条会话 */
  session: [sessionId: string]
}>()

type Phase = 'idle' | 'connecting' | 'connected' | 'closed' | 'error'

const termRef = ref<InstanceType<typeof SshTerminal> | null>(null)
const sessionId = ref('')
const phase = ref<Phase>('idle')
const errMsg = ref('')
let lastSize: { cols: number; rows: number } | null = null
/** 防止 onReady 与手动重试并发进入同一次连接 */
let inFlight = false

// 指纹确认状态
const fpVisible = ref(false)
const fpMode = ref<'unknown' | 'changed'>('unknown')
const fpInfo = ref<SshHostKeyInfo>({})

// 多行粘贴确认
const pasteData = ref('')

// 会话元信息（状态条）
const meta = ref<SshSessionInfo | null>(null)
/** 断开原因：区分「用户主动断开」和「远端/网络断开」，两者给的话术不同 */
const endReason = ref<'user' | 'remote' | 'lost' | ''>('')
/** 当前秒，用于让「已连接 3m12s」自己走动 */
const now = ref(Date.now())
// 两个节奏分开走统一调度器：窗口隐藏时都暂停（终端看不见时不必每秒重渲染、也不必拉元信息），
// 切回前台补一拍，卸载/停表由 stopTicker 统一收口。
const clockTicker = usePollScheduler(() => { now.value = Date.now() }, { interval: 1000 })
const metaTicker = usePollScheduler(() => { void refreshMeta() }, { interval: 5000 })

const stateText = computed(() => {
  switch (phase.value) {
    case 'connecting':
      return t('sshConnecting')
    case 'connected':
      return t('sshConnected')
    case 'closed':
      return endReason.value === 'user' ? t('sshSessionClosedByUser') : t('sshDisconnected')
    case 'error':
      return t('sshConnectFailed')
    default:
      return ''
  }
})

/** 状态条：连接时长。没有 meta（刚建连还没回填）就不显示，避免闪一下。 */
const durationText = computed(() => {
  const started = meta.value?.started
  if (!started || phase.value !== 'connected') return ''
  return t('sshDuration', { time: formatDuration(now.value - started) })
})

/** RTT：0 表示保活还没跑过（默认 45s 一次），如实说「测量中」而不是显示 0ms。 */
const rttText = computed(() => {
  const rtt = meta.value?.rttMs ?? 0
  if (phase.value !== 'connected') return ''
  return rtt > 0 ? t('sshRtt', { ms: rtt }) : t('sshRttPending')
})

const bytesText = computed(() => {
  const n = meta.value?.received ?? 0
  if (!n) return ''
  return t('sshBytes', { size: formatBytes(n) })
})

/** 断开横幅上的解释文案：三种原因给三种说法，不混成一句「连接断开」。 */
const endHint = computed(() => {
  switch (endReason.value) {
    case 'user':
      return ''
    case 'remote':
      return t('sshSessionClosedRemote')
    case 'lost':
      return t('sshReconnectHint')
    default:
      return ''
  }
})

// ---- 意外断线自动重连 ----
//
// 只重连「网络掉线 / 服务器重启」这类带 errorCode 的断开。用户敲 exit 是
// 正常退出、主动点「断开」是明确意图，两者都不能自动把会话拉回来。
// 退避 1/2/4s，最多 3 次：SSH 断线大多是瞬时的，再多重试只会让一台
// 已经关机的机器持续弹连接失败。
const autoRetryMax = 3
const autoNotice = ref('')
const autoRetrying = ref(false)
let autoRetryCount = 0
let autoTimer: ReturnType<typeof setTimeout> | null = null
/** 每次取消/重排都自增，让在途的旧定时器失效，避免关标签后还在拨号。 */
let autoGeneration = 0

function cancelAutoReconnect() {
  autoGeneration += 1
  if (autoTimer !== null) {
    clearTimeout(autoTimer)
    autoTimer = null
  }
  autoRetryCount = 0
  autoRetrying.value = false
}

function dismissAutoNotice() {
  cancelAutoReconnect()
  autoNotice.value = ''
}

function scheduleAutoReconnect() {
  if (autoRetryCount >= autoRetryMax) {
    autoRetrying.value = false
    autoNotice.value = t('sshAutoReconnectFailed')
    return
  }
  const gen = ++autoGeneration
  const delay = 1000 * 2 ** autoRetryCount
  autoRetryCount += 1
  autoRetrying.value = true
  autoNotice.value = t('sshAutoReconnecting', { sec: delay / 1000, n: autoRetryCount, max: autoRetryMax })
  autoTimer = setTimeout(() => {
    autoTimer = null
    if (gen !== autoGeneration) return
    void runAutoReconnect()
  }, delay)
}

async function runAutoReconnect() {
  if (inFlight) return
  // 旧会话已经 disconnected，先归还：不然 Go 侧 Manager 里会一直留一条
  // 没人接的会话，窗口重开时还会被 restoreTabs 认出来。
  await dropSession()
  // 自动重连不弹密码框：它由定时器驱动，用户可能不在跟前；
  // 在这里弹会变成「每隔几秒蹦一个输入框」。
  await doConnect(false)
  // 指纹变更/未知要人工确认，自动重试只会反复弹窗。
  if (fpVisible.value) {
    cancelAutoReconnect()
    autoNotice.value = ''
    return
  }
  if (phase.value === 'connected') {
    autoRetrying.value = false
    // 重连建立的是一条全新的 TCP + 全新 shell：vim、sudo 提权、top、
    // 前台进程、当前目录都不会跟过来。静默连上等于骗用户「什么都没发生」。
    autoNotice.value = t('sshAutoReconnectedWarn')
    return
  }
  scheduleAutoReconnect()
}

function currentSize() {
  const s = termRef.value?.getSize?.()
  if (s && s.cols > 0 && s.rows > 0) return s
  return lastSize ?? { cols: 80, rows: 24 }
}

async function doConnect(allowPrompt = true) {
  if (inFlight) return
  const size = currentSize()
  inFlight = true
  phase.value = 'connecting'
  errMsg.value = ''
  endReason.value = ''
  emit('busy', true)
  // 无凭据不能当场弹层：弹层是 await，放在 try 里会占着 inFlight，
  // 用户输完再调 doConnect 会直接被上面的守卫挡回去。先出 finally 再问。
  let needPassword = false
  let askReason: 'missing' | 'failed' = 'missing'
  try {
    const res = unwrap<SshConnectResult>(await Connect(props.host.id, size.cols, size.rows, !!props.shellIntegration))
    if (!res?.sessionId) throw new Error(t('sshConnectFailed'))
    sessionId.value = res.sessionId
    // 父级要靠它才知道「关这个标签该断哪条会话」——
    // 组件内部的 sessionId 出了作用域就没了。
    emit('session', res.sessionId)
    phase.value = 'connected'
    // 立刻回填一次元信息，状态条不必等下一次轮询才有内容。
    meta.value = {
      id: res.sessionId,
      hostId: props.host.id,
      state: 'connected',
      cols: size.cols,
      rows: size.rows,
      received: 0,
      label: `${res.user}@${res.host}:${res.port}`,
      started: Date.now(),
      rttMs: 0,
    }
  } catch (e) {
    const code = apiErrorCode(e)
    const data = apiErrorData<SshHostKeyInfo>(e) || {}
    if (isFingerprintError(code)) {
      // 未知/变更的服务器身份交给弹窗处理；信任后自动重连，
      // 用户不需要「连一次失败 → 再点一次连接」。
      openFingerprint(code === SSH_ERR.HOSTKEY_CHANGED ? 'changed' : 'unknown', data)
      phase.value = 'idle'
      return
    }
    if (allowPrompt && props.host.authType !== 'key' &&
        (code === SSH_ERR.NO_CREDENTIAL || code === SSH_ERR.AUTH_FAILED)) {
      // 认证失败也问一次：服务器密码改过是常见事，让用户去主机对话框里改
      // 再回来重连，比在这里补一次密码麻烦得多。问过之后就不再问（见下面的 false）。
      askReason = code === SSH_ERR.AUTH_FAILED ? 'failed' : 'missing'
      needPassword = true
    } else {
      errMsg.value = sshErrorText(e, code, t)
      phase.value = 'error'
    }
  } finally {
    inFlight = false
    emit('busy', false)
  }
  if (needPassword) {
    phase.value = 'idle'
    await askPassword(askReason)
  }
}

/**
 * 向用户要一次密码，存好再重连。
 *
 * 存两处：主机自己那份（ssh_hosts，下次连接不再问）+ 密码库
 * （用户能在密码库页看到它、换台机器也能复用）。后端 SaveHost 一次写全，
 * 所以这里不需要额外的「顺手保存」分支。
 */
async function askPassword(reason: 'missing' | 'failed') {
  const target = `${props.host.user}@${props.host.host}:${props.host.port}`
  const r = await requestCredential({
    kind: 'ssh',
    title: t('sshAskPasswordTitle', { target }),
    hint: reason === 'failed' ? t('sshAskPasswordRetryHint') : t('sshAskPasswordHint'),
    host: props.host.host,
    port: props.host.port,
    username: props.host.user,
    // 这里不是「可选项」：不落库就没法重连，勾选框只会让人以为可以不存。
    allowSave: false,
  })
  if (!r) {
    // 用 closed 而不是 error：用户主动取消不算失败，底部横条也不会挡住终端。
    errMsg.value = t('sshAskPasswordCancelled')
    phase.value = 'closed'
    return
  }
  try {
    unwrap(await SaveHost({
      id: props.host.id,
      name: props.host.name,
      host: props.host.host,
      port: props.host.port,
      // 用户在弹层里可能改了用户名（比如从 root 换成 ubuntu），以他填的为准；
      // 不改的话存下去的是「新密码 + 旧账号」，下一次连接仍然认证失败。
      user: r.username || props.host.user,
      authType: props.host.authType || 'password',
      password: r.secret,
      clearPassword: false,
      keyPath: props.host.keyPath || '',
      keyPassphrase: '',
      legacyAlgorithms: !!props.host.legacyAlgorithms,
      env: props.host.env || '',
      jumpHostId: props.host.jumpHostId || '',
      // 这里只是「补录密码」，不是编辑主机：高级选项必须原样带回，
      // 否则 SaveHost 的整行覆盖会把用户配的 MCP 授权 / ProxyCommand /
      // 标签色全清掉。用 ?? 兜底是为了兼容老版本缓存里没有这些列的对象。
      mcpAllowed: props.host.mcpAllowed ?? false,
      tags: props.host.tags ?? '',
      color: props.host.color ?? '',
      icon: props.host.icon ?? '',
      postLoginCommand: props.host.postLoginCommand ?? '',
      autoReplySudo: props.host.autoReplySudo ?? false,
      proxyCommand: props.host.proxyCommand ?? '',
      proxyCommandEnabled: props.host.proxyCommandEnabled ?? false,
      keepaliveInterval: props.host.keepaliveInterval ?? 0,
      parentId: props.host.parentId || '',
      isFolder: false,
      sort: props.host.sort || 0,
      remark: props.host.remark || '',
    }))
  } catch (e) {
    errMsg.value = getErrorMessage(e) || t('sshErrNoCredential')
    phase.value = 'error'
    return
  }
  // 密码已落库，这次不再允许再弹（否则存进去又读不出来会无限循环）。
  void doConnect(false)
}

function openFingerprint(mode: 'unknown' | 'changed', data: SshHostKeyInfo) {
  fpMode.value = mode
  fpInfo.value = {
    host: data.host || props.host.host,
    port: data.port || props.host.port,
    keyType: data.keyType || '',
    fingerprint: data.newFingerprint || data.fingerprint || '',
    oldFingerprint: data.oldFingerprint || '',
    knownTypes: data.knownTypes || [],
  }
  fpVisible.value = true
}

function onReady(size: { cols: number; rows: number }) {
  lastSize = size
  // 接管既有会话时不能再 Connect：那条 TCP 还活着，重连会多开一条连接，
  // 旧会话变成没人管的孤儿。把 sessionId 交给终端即可，它会回放历史输出。
  if (props.resume?.id) {
    sessionId.value = props.resume.id
    emit('session', props.resume.id)
    meta.value = props.resume
    phase.value = props.resume.state === 'connected' ? 'connected' : 'closed'
    if (phase.value === 'closed') {
      endReason.value = 'lost'
      errMsg.value = t('sshRestoredDisconnected')
    }
    // 尺寸可能变了（用户把窗口拖大过），补一次同步让远端 TUI 重排。
    void syncTerminalSize()
    return
  }
  void doConnect()
}

async function syncTerminalSize() {
  const size = currentSize()
  try {
    unwrap(await Resize(sessionId.value, size.cols, size.rows))
  } catch {
    // 会话可能已经断了；状态事件会负责把 UI 切到 closed，这里静默即可。
  }
}

function onTrusted() {
  fpVisible.value = false
  void doConnect()
}

/** 用户放弃信任指纹：连接没建立，要给出明确结论而不是留一个空白终端。 */
function onFingerprintCancel() {
  fpVisible.value = false
  if (sessionId.value) return
  phase.value = 'error'
  errMsg.value = t('sshHostKeyCanceled')
}

function onState(ev: { sessionId: string; state: string; error?: string; errorCode?: string }) {
  if (!sessionId.value || ev.sessionId !== sessionId.value) return
  // 远端主动断开（用户敲 exit、网络掉线、服务器重启）都归到这里：
  // 会话还在管理器里保留着，这里只改展示，不销毁——画面留在回放缓冲里，
  // 用户可以先看最后输出再决定要不要重连。
  // 连接空窗期的输出超过待写上限（2MB）时终端会丢弃超出的部分并报这一档：
  // 不提示的话，用户拿到的是一个静默缺内容的画面，还会以为是自己看漏了。
  if (ev.state === 'incomplete') {
    toastError(t('sshScreenTruncated'))
    return
  }
  if (ev.state === 'disconnected' || ev.state === 'closed') {
    phase.value = 'closed'
    errMsg.value = ev.error || ''
    // 没有 errorCode 说明是正常的 shell 退出（用户敲了 exit / 登出），
    // 不该被当成故障来提示。
    endReason.value = ev.errorCode ? 'lost' : 'remote'
    stopTicker()
    // 只有意外断线才排自动重连；正常退出与主动断开保持原样。
    // autoRetrying 为真说明这是重连流程中又一次断开，交给 runAutoReconnect
    // 继续退避，别在这里重置计数把重试次数刷成无限。
    if (endReason.value === 'lost' && !autoRetrying.value) {
      autoRetryCount = 0
      scheduleAutoReconnect()
    }
  }
}

/**
 * 低频刷新状态条。
 *
 * RTT 与累计流量都只在服务端算得到，前端没有事件可订阅，所以只能轮询。
 * 5 秒一次足够（这两个数字的变化尺度是「分钟」，不是「秒」），
 * 调更密只是白烧 IPC。
 */
async function refreshMeta() {
  const sid = sessionId.value
  if (!sid || phase.value !== 'connected') return
  try {
    const list = unwrap<SshSessionInfo[]>(await ListSessions())
    if (!list) return
    const hit = list.find(s => s.id === sid)
    // 会话可能刚被移除（用户断开），拿不到就保持原样，不必报错。
    if (hit) meta.value = hit
  } catch {
    // 轮询失败静默：状态事件才是断线的权威来源，这里只是刷新展示数字。
  }
}

async function dropSession() {
  const sid = sessionId.value
  sessionId.value = ''
  stopTicker()
  if (!sid) return
  try {
    unwrap(await Disconnect(sid))
  } catch {
    // 会话可能已经因为断网消失，这里失败不影响用户继续操作
  }
}

async function reconnect() {
  // 用户自己点了重连，就把排队的自动重连撤掉：两条路径同时 Connect
  // 会开出两条会话，父级只认最后一条，前一条变成没人管的孤儿。
  cancelAutoReconnect()
  autoNotice.value = ''
  endReason.value = ''
  meta.value = null
  await dropSession()
  void doConnect()
}

/** 主动断开当前标签的会话。会话已关，标签留着让用户看最后的输出。 */
async function onDisconnectClick() {
  cancelAutoReconnect()
  autoNotice.value = ''
  endReason.value = 'user'
  await dropSession()
  // phase 必须自己落到 closed。
  //
  // dropSession 在 await Disconnect() 之前就把 sessionId 清空了，于是 Go 侧
  // 随后推来的 state=closed 会被 onState 开头的 sessionId 校验挡掉；少了这一句，
  // 用户点完「断开」界面还会保持绿色「已连接」，按钮也仍是「断开」
  // （再点只会空转），而「重连」入口永远不会出现——等于没有出路。
  phase.value = 'closed'
  emit('session', '')
}

function onTermError(msg: string) {
  toastError(msg)
}

// ---- 交互式问答（密码 + OTP）----

const EVENT_SSH_CHALLENGE = 'quickdock:ssh:challenge'

/** 与 Go 侧 SshChallengeEvent 的 json 字段对齐；事件负载在 Wails 信封的 data 里。 */
type ChallengeEvent = {
  id: string
  hostId: string
  name: string
  instruction: string
  questions: string[]
  echos: boolean[]
}

const challengeEvent = ref<ChallengeEvent | null>(null)
let offChallenge: (() => void) | null = null

onMounted(() => {
  offChallenge = Events.On(EVENT_SSH_CHALLENGE, (ev: unknown) => {
    // Wails 回调参数是事件信封 { name, data }，Go 侧负载在 .data。
    const payload = ((ev as { data?: ChallengeEvent })?.data ?? ev) as ChallengeEvent
    if (!payload?.id) return
    // 全局事件每个标签都会收到：按 hostId 放行本会话，避免 A 标签弹出 B 主机的验证框。
    if (payload.hostId && payload.hostId !== props.host.id) return
    challengeEvent.value = payload
  })
})

onUnmounted(() => {
  offChallenge?.()
  offChallenge = null
})

/** 提交或取消都走这一个出口：取消即 (event.id, [], true)，让后端立刻放行连接。 */
async function submitChallenge(answers: string[], canceled: boolean) {
  const id = challengeEvent.value?.id
  challengeEvent.value = null
  if (!id) return
  try {
    unwrap(await AnswerSshChallenge(id, answers, canceled))
  } catch (e) {
    toastError(getErrorMessage(e))
    logErr('SshSessionView.submitChallenge', e)
  }
}

function onChallengeSubmit(answers: string[], canceled: boolean) {
  void submitChallenge(answers, canceled)
}

function onChallengeCancel() {
  void submitChallenge([], true)
}

// ---- 多行粘贴确认 ----

function onPaste(data: string) {
  pasteData.value = data
}

function onPasteConfirm() {
  const data = pasteData.value
  pasteData.value = ''
  // 走终端暴露的 send 而不是自己调 Write：按键与粘贴必须共用同一条
  // 串行发送链，否则用户「粘完马上敲键」时两路字节会交叉，远端收到的顺序就乱了。
  termRef.value?.send?.(data)
}

function onPasteCancel() {
  pasteData.value = ''
}

// ---- AI 面板 ----

// 默认收起：300px 对小窗口是实打实的损失，而 AI 是偶发需求。
const aiOpen = ref(false)

/** 转发给 AI 面板的屏显读取：必须在调用时才取，不能缓存——
 *  用户提问前可能刚敲了新命令，缓存的旧屏显会让 AI 答非所问。 */
function readScreen(): string {
  return termRef.value?.readScreen?.() ?? ''
}

/**
 * 转发给 AI 面板的「写入终端」能力。
 *
 * 走终端暴露的 send 而不是另开一条通路：按键、粘贴、AI 发送必须共用同一条
 * 串行输入链，否则用户「发完命令马上敲键」时两路字节会交叉，远端收到的是乱序。
 *
 * execute=false 时把命令写进远端输入缓冲但不发回车：用户在屏幕上能看到这条命令，
 * 由他亲自按回车执行。这是刻意的——AI 建议的命令一旦自动跑起来，
 * 在生产机上没有撤销的机会。
 */
function sendToTerm(data: string, execute: boolean): void {
  const text = execute ? data + '\r' : data
  termRef.value?.send?.(text)
}

/**
 * 终端右键「问 AI」：把选中的输出交给 AI 面板。
 *
 * 两个动作：先开面板，再把选区推给面板。但光"顺序对"还不够，
 * 时序也必须对：两行若在同一个同步块里连续执行，Vue 要到异步 flush 才挂载
 * 面板，而面板的 watch 默认不对初始值触发——挂载时 pendingAsk 早已就位，
 * 那次赋值不构成"变化"，watch 永远不会跑。
 *
 * 表现很隐蔽：面板默认是收起的，所以用户第一次右键时面板刚被打开、
 * 选区却没进去，看到的是空输入框，只会以为右键没生效。
 * 因此这里 await nextTick() 等面板挂载完成再注入。
 *
 * 不能改用 `watch(..., { immediate: true })` 兜底：那样每次点右下角 AI 按钮
 * 重新打开面板时，都会把上一次的旧选区再挂上来。
 *
 * 选区与屏显的关系：两者都进 prompt。屏显是"整屏画面"，选区是"我圈出来的
 * 那一段"，后者权重更高，模型会优先看它（见 Ask 里的 selection）。
 */
async function askAIAbout(selection: string): Promise<void> {
  // 入口前置：没配 Key 就先带去设置页，而不是打开一个注定失败的面板。
  // 这一步必须在 aiOpen 之前——面板一旦打开，用户对着输入框发问才发现没配置。
  if (!(await ai.check())) {
    ai.goToConfig()
    return
  }
  aiOpen.value = true
  // 等这一帧渲染完（面板挂载、watch 注册完毕），再注入一次性载荷。
  await nextTick()
  pendingAsk.value = { text: selection, seq: ++askSeq }
}

/** 右下角 AI 按钮：与右键「问 AI」走同一套前置校验。 */
async function openAiPanel(): Promise<void> {
  if (!(await ai.check())) {
    ai.goToConfig()
    return
  }
  aiOpen.value = true
}

/**
 * 关闭 AI 面板。
 *
 * 必须清掉一次性载荷：面板是 v-if 挂载 + immediate watch，
 * 不清的话下次用右下角按钮打开，会把上一次右键的选区当成"本轮引用"
 * 重新挂上并预填默认问题，发问时还会把旧选区一并发给模型。
 */
function closeAiPanel() {
  aiOpen.value = false
  pendingAsk.value = null
}

const ai = useAIAvailability()

/** 待注入 AI 面板的提问（右键选中后的一次性载荷）。
 *  带 seq 是为了让用户连续两次选中不同内容时，面板能识别这是新的一次；
 *  seq 只是自增计数器，不需要响应式，故用普通变量（写成 ref 会误导后续维护者
 *  以为界面依赖它的变化）。 */
let askSeq = 0
const pendingAsk = ref<{ text: string; seq: number } | null>(null)

// ---- 状态条时钟 ----

/**
 * 状态条刷新。
 *
 * 时钟 1 秒一跳（让「已连接 3m12s」平滑走动），会话元信息 5 秒一跳
 * （RTT 保活默认 45s 才出一次值，更密地轮询没有新信息）。
 */
function startTicker() {
  now.value = Date.now()
  clockTicker.start()
  metaTicker.start()
}

function stopTicker() {
  clockTicker.stop()
  metaTicker.stop()
}

// 被切到前台时把焦点交回终端。
//
// 父页面只负责置位 focused，真正 focus 由本组件做——它才持有终端实例。
// nextTick 是必需的：切标签时 v-show 刚翻转为 true，这一帧 DOM 还不可聚焦。
watch(
  () => props.focused,
  v => {
    if (v) nextTick(() => termRef.value?.focus())
  },
)

// 时钟由 phase 驱动，不能只在 setup 里起一次：
// 断开时会 stopTicker，若不在连上时重启，重连成功后「已连接」时长与 RTT
// 就永久冻结在断开那一刻（用户只能靠关掉标签重开才能恢复）。
watch(phase, p => {
  if (p === 'connected') startTicker()
  else stopTicker()
})

onBeforeUnmount(() => {
  stopTicker()
  // 卸载后还留着定时器会去拨一条用户看不见的新连接（孤儿会话）。
  cancelAutoReconnect()
  // 刻意不断连：多标签下本组件可能因为「删除主机」「重建标签栏」被卸载，
  // 那些场景的断开由 SshPage 统一处理。这里断开会让用户毫不知情地丢掉会话。
  // 真正退出应用时 Go 侧 Shutdown 会关掉全部连接。
  sessionId.value = ''
})

// 父页面在切主机前要问一句「这会断开当前会话吗」——不暴露状态的话，
// 用户误点一下左侧列表就会静默丢掉一条正在跑的命令。
// 已经断开的会话不算「活动」：它只剩回放价值，切走不需要确认。
defineExpose({
  hasSession: () => phase.value === 'connected' || phase.value === 'connecting',
  sessionId: () => sessionId.value,
})
</script>

<template>
  <div class="sess">
    <header class="sess-head">
      <div class="sess-meta">
        <span class="sess-name">{{ host.name || host.host }}</span>
        <span class="sess-target">{{ sshTargetFull(host) }}</span>
      </div>
      <span class="sess-state" :class="`is-${phase}`">
        <i class="sess-dot" />
        {{ stateText }}
      </span>
      <button v-if="phase === 'connected'" class="sess-btn qd-btn" @click="onDisconnectClick">
        <Unplug :size="13" />
        <span>{{ t('sshDisconnect') }}</span>
      </button>
      <button v-else-if="phase === 'error' || phase === 'closed'" class="sess-btn qd-btn" @click="reconnect">
        <RotateCw :size="13" />
        <span>{{ t('sshReconnect') }}</span>
      </button>
    </header>

    <!-- 状态条：连接时长 / RTT / 累计流量。空值不渲染，
         免得刚建连时这些字段闪一下再消失。 -->
    <div v-if="durationText || rttText || bytesText" class="sess-status">
      <span v-if="durationText">{{ durationText }}</span>
      <span v-if="rttText">{{ rttText }}</span>
      <span v-if="bytesText">{{ bytesText }}</span>
    </div>

    <!-- 自动重连提示：等待中与「已重连」都要显式可见。后者尤其不能省——
         新 shell 不继承 vim/sudo/top/前台进程，静默连上等于骗用户。 -->
    <div v-if="autoNotice" class="sess-auto" :class="{ 'is-warn': !autoRetrying }">
      <span>{{ autoNotice }}</span>
      <button class="sess-btn qd-btn sess-btn--sm" @click="dismissAutoNotice">
        {{ t('sshAutoReconnectCancel') }}
      </button>
    </div>

    <!-- 终端 + AI 面板并列。面板默认收起：占掉 300px 对小窗口来说是实打实的损失，
         而 AI 是偶发需求（遇到报错、想不起来某条命令时才用），不该常驻占位。 -->
    <div class="sess-row">
      <div class="sess-body">
        <SshTerminal
          ref="termRef"
          :session-id="sessionId"
          :replay-on-attach="!!resume?.id"
          @ready="onReady"
          @state="onState"
          @error="onTermError"
          @paste="onPaste"
          @askAI="askAIAbout"
        />

        <!-- AI 入口按钮：只在会话已建立时出现 -->
        <button
          v-if="phase === 'connected' && !aiOpen"
          class="sess-ai-fab"
          :title="t('sshAiTitle')"
          @click="openAiPanel"
        >
          <Sparkles :size="15" />
        </button>

        <!-- 连接中：盖住终端，避免用户对着空白屏以为连上了 -->
        <div v-if="phase === 'connecting'" class="sess-overlay">
          <Loader2 :size="18" class="spin" />
          <span>{{ t('sshConnecting') }}</span>
        </div>

        <!-- 连接失败：给出原因，不留死路（可重试） -->
        <div v-else-if="phase === 'error'" class="sess-overlay">
          <div class="sess-card">
            <p class="sess-card-title">{{ t('sshConnectFailed') }}</p>
            <p class="sess-card-msg">{{ errMsg }}</p>
            <div class="sess-card-actions">
              <button class="sess-btn qd-btn" @click="reconnect">{{ t('sshReconnect') }}</button>
            </div>
          </div>
        </div>

        <!-- 已断开：用底部横条而不是全屏遮罩，让用户还能看到最后的输出 -->
        <div v-else-if="phase === 'closed'" class="sess-banner">
          <div class="sess-banner-text">
            <span>{{ errMsg || stateText }}</span>
            <em v-if="endHint" class="sess-banner-hint">{{ endHint }}</em>
          </div>
          <button class="sess-btn qd-btn sess-btn--sm" @click="reconnect">{{ t('sshReconnect') }}</button>
        </div>

        <SshPasteDialog
          :visible="!!pasteData"
          :data="pasteData"
          @confirm="onPasteConfirm"
          @cancel="onPasteCancel"
        />

        <SshChallengeDialog
          v-if="challengeEvent"
          :event="challengeEvent"
          @submit="onChallengeSubmit"
          @cancel="onChallengeCancel"
        />
      </div>

      <SshAiPanel
        v-if="aiOpen && phase === 'connected'"
        :session-id="sessionId"
        :host-env="host.env"
        :read-screen="readScreen"
        :send-to-term="sendToTerm"
        :pending-ask="pendingAsk"
        @close="closeAiPanel"
      />
    </div>

    <SshFingerprintDialog
      :visible="fpVisible"
      :mode="fpMode"
      :host="fpInfo.host || ''"
      :port="fpInfo.port || 22"
      :key-type="fpInfo.keyType || ''"
      :fingerprint="fpInfo.fingerprint || ''"
      :old-fingerprint="fpInfo.oldFingerprint || ''"
      :known-types="fpInfo.knownTypes || []"
      @trusted="onTrusted"
      @cancel="onFingerprintCancel"
    />
  </div>
</template>

<style scoped>
.sess {
  display: flex;
  flex-direction: column;
  height: 100%;
  min-width: 0;
  min-height: 0;
  background: var(--color-terminal-bg);
}

.sess-head {
  display: flex;
  align-items: center;
  gap: var(--space-4);
  flex: 0 0 auto;
  padding: var(--space-3) var(--page-gutter-tight);
  background: transparent;
  border-bottom: 1px solid var(--color-hairline);
}

.sess-meta {
  display: flex;
  flex-direction: column;
  gap: 1px;
  min-width: 0;
  flex: 1 1 auto;
}

.sess-name {
  font-size: var(--text-md);
  font-weight: 500;
  color: var(--color-text-primary);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.sess-target {
  font-family: var(--font-mono);
  font-size: var(--text-caption);
  color: var(--color-text-caption);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.sess-state {
  display: inline-flex;
  align-items: center;
  gap: var(--space-2);
  flex: 0 0 auto;
  font-size: var(--text-caption);
  color: var(--color-text-caption);
}

.sess-dot {
  width: 6px;
  height: 6px;
  border-radius: var(--radius-full);
  background: var(--color-text-disabled);
}

.sess-state.is-connecting .sess-dot {
  background: var(--color-warning);
  animation: sess-pulse 1.2s ease-in-out infinite;
}

.sess-state.is-connected .sess-dot {
  background: var(--color-success);
}

.sess-state.is-closed .sess-dot,
.sess-state.is-error .sess-dot {
  background: var(--color-danger);
}

@keyframes sess-pulse {
  50% {
    opacity: 0.25;
  }
}

/* 按钮对齐公共 .qd-btn：中性底 + hairline 描边，仅保留 24px 紧凑高度 */
.sess-btn {
  display: inline-flex;
  align-items: center;
  gap: var(--space-2);
  flex: 0 0 auto;
  height: 24px; padding: 0 10px;
  font-size: var(--text-xs);
  font-family: inherit;
  font-weight: 500;
  color: var(--color-text-secondary);
  background: var(--color-bg-tertiary);
  border: 1px solid var(--color-hairline);
  border-radius: var(--radius-sm);
  cursor: pointer;
  transition: color var(--transition-fast), background var(--transition-fast),
    border-color var(--transition-fast);
}

.sess-btn:hover {
  color: var(--color-text-primary);
  background: var(--color-bg-hover);
  border-color: var(--color-border-light);
}

.sess-btn--ghost {
  border-color: transparent;
}

.sess-btn--sm {
  padding: var(--space-1) var(--space-4);
}

/* 状态条紧贴会话头下沿，不占终端空间。
   字号刻意压到 10.5px：这是「参考信息」不是「当前任务」，
   跟终端正文抢注意力会让密集输出更难读。 */
.sess-status {
  display: flex;
  align-items: center;
  gap: var(--space-5);
  flex: 0 0 auto;
  padding: 3px var(--page-gutter-tight);
  font-family: var(--font-mono);
  font-size: var(--text-caption);
  color: var(--color-text-caption);
  background: transparent;
  border-bottom: 1px solid var(--color-hairline);
}

.sess-auto {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--space-4);
  flex: 0 0 auto;
  padding: var(--space-2) var(--page-gutter-tight);
  font-size: var(--text-xs);
  color: var(--color-text-secondary);
  background: transparent;
  border-bottom: 1px solid var(--color-hairline);
}

.sess-auto.is-warn {
  color: var(--color-warning-ink);
  background: var(--color-warning-bg);
  border-bottom-color: var(--color-warning-border);
}

.sess-body {
  position: relative;
  flex: 1 1 auto;
  min-height: 0;
  min-width: 0;
}

/* 终端与 AI 面板的横向容器。min-width: 0 是必需的：
   flex 子项默认 min-width:auto，终端内容过宽会把这一行撑破，
   AI 面板被挤出可视区（表现为面板"消失"而不是布局变窄）。 */
.sess-row {
  display: flex;
  flex: 1 1 auto;
  min-height: 0;
  min-width: 0;
}

/* 悬浮入口：贴在终端右下角，不占布局空间。 */
.sess-ai-fab {
  position: absolute;
  right: 14px;
  bottom: 14px;
  z-index: 5;
  display: flex;
  align-items: center;
  justify-content: center;
  width: 30px;
  height: 30px;
  border: 1px solid var(--color-border-light);
  border-radius: var(--radius-md);
  background: var(--color-popover-bg);
  color: var(--color-text-secondary);
  cursor: pointer;
}

.sess-ai-fab:hover {
  background: var(--color-bg-hover);
  color: var(--color-text-primary);
}

.sess-overlay {
  position: absolute;
  inset: 0;
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: var(--space-4);
  font-size: var(--text-sm);
  color: var(--color-text-muted);
  /* 必须实色：材质档位下 --color-terminal-bg 是半透明，用它当连接中/失败遮罩
     会漏出底下的旧终端画面。 */
  background: var(--color-terminal-bg-solid);
}

.sess-card {
  width: 340px;
  max-width: 80%;
  padding: var(--space-6);
  background: var(--color-card-bg);
  border: 1px solid var(--card-border-color);
  border-radius: var(--radius-lg);
  box-shadow: var(--card-highlight);
}

.sess-card-title {
  margin: 0 0 var(--space-3);
  font-size: var(--text-md);
  font-weight: 600;
  color: var(--color-danger-ink);
}

.sess-card-msg {
  margin: 0 0 var(--space-6);
  font-size: var(--text-sm);
  line-height: 1.6;
  color: var(--color-text-secondary);
  word-break: break-word;
  user-select: text;
}

.sess-card-actions {
  display: flex;
  gap: var(--space-4);
}

.sess-banner {
  position: absolute;
  left: 50%;
  bottom: var(--space-6);
  display: flex;
  align-items: center;
  gap: var(--space-5);
  padding: var(--space-3) var(--space-6);
  background: var(--color-bg-secondary);
  border: 1px solid var(--color-border);
  border-radius: var(--radius-full);
  box-shadow: var(--shadow-toast);
  transform: translateX(-50%);
}

.sess-banner-text {
  display: flex;
  flex-direction: column;
  gap: var(--space-1);
  font-size: var(--text-sm);
  color: var(--color-text-secondary);
}

.sess-banner-hint {
  font-size: var(--text-caption);
  font-style: normal;
  color: var(--color-text-caption);
}

/* 连接中的转圈是「还在连」的功能性信号，不是装饰动画。
   显式 transform-origin：SVG 根元素在 WebView2 下不总是绕 viewBox 中心旋转，
   缺省时图标会原地漂移甚至看着像没转。 */
.spin {
  transform-origin: center;
  animation: sess-spin 900ms linear infinite;
}

/* Windows 关掉「动画效果」后 WebView2 会报 prefers-reduced-motion，style.css 的
   全局兜底把所有动画压到 0.01ms/1 次，图标就静止了；这里按同等 !important 豁免。 */
@media (prefers-reduced-motion: reduce) {
  .spin {
    animation-duration: 900ms !important;
    animation-iteration-count: infinite !important;
  }
}

@keyframes sess-spin {
  to {
    transform: rotate(360deg);
  }
}
</style>
