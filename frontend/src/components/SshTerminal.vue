<script setup lang="ts">
/**
 * SSH 终端视图（xterm 封装）。
 *
 * 职责边界：只负责渲染与输入输出，不负责建连、不负责会话生命周期。
 * 父组件先挂载本组件拿到尺寸，再调 Connect，最后把 sessionId 传进来。
 *
 * 这个顺序是刻意的：Connect 一返回，远端 shell 就会吐出 banner 和提示符，
 * 如果等 Connect 回来才挂监听，第一批输出会全部丢掉（表现为黑屏，直到用户敲键）。
 * 所以本组件挂载即订阅事件，把「还没 attach」期间收到的帧先缓存，
 * 等 sessionId 到位再按到达顺序补写。
 */
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { ChevronDown, ChevronUp, Search, Sparkles, X, ZoomIn, ZoomOut } from '@lucide/vue'
import {
  Terminal,
  type ITheme,
  type ILinkHandler,
  type ILinkProvider,
  type ILink,
  type IDisposable,
} from '@xterm/xterm'
import { FitAddon } from '@xterm/addon-fit'
import { SearchAddon } from '@xterm/addon-search'
import { Unicode11Addon } from '@xterm/addon-unicode11'
import { Events } from '@wailsio/runtime'
import '@xterm/xterm/css/xterm.css'

import { ReadText } from '../../bindings/quickdock/services/clipboard/clipboardservice'
import { Replay, Resize, Write } from '../../bindings/quickdock/services/sshx/sshservice'
import { base64ToBytes, bytesToBase64, textToBytes } from '../utils/base64'
import { copyToClipboard } from '../utils/clipboard'
import { createWriteQueue } from '../utils/termWriteQueue'
import { unwrap } from '../utils/api'
import { isAppLocked } from '../utils/appLock'
import { getErrorMessage } from '../utils/error'
import { logErr } from '../utils/logger'
import { useThemeName } from '../composables/useThemeName'
import { sshFontSize, setSshFontSize, SSH_FONT_MIN, SSH_FONT_MAX, SSH_FONT_DEFAULT } from '../composables/useSshFont'
import { useToast } from '../composables/useToast'
import { debounce, type Debounced } from '../utils/debounce'
import { openExternal } from '../utils/externalLinks'
import { isMultiLinePaste } from '../utils/ssh'

/** 与 services/sshx/session.go 里的常量一一对应。 */
const EVENT_DATA = 'quickdock:ssh:data'
const EVENT_STATE = 'quickdock:ssh:state'

interface SshDataEvent {
  sessionId: string
  /** base64 编码的原始字节 */
  data: string
}

interface SshStateEvent {
  sessionId: string
  state: string
  error?: string
  errorCode?: string
}

interface ReplayResult {
  /** base64 编码的原始字节 */
  data: string
  truncated: boolean
  state: string
}

const props = withDefaults(
  defineProps<{
    /** 会话 ID。由父组件 Connect 之后传入；空串表示「终端已就绪但还没连上」。 */
    sessionId?: string
    /**
     * attach 时先拉取历史输出。
     *
     * 只用于「窗口重开、接回已有会话」的场景。首次连接必须保持 false：
     * 此时事件通道已经在推送，再回放一次会把同一段输出写两遍（提示符重复）。
     */
    replayOnAttach?: boolean
    fontSize?: number
    autoFocus?: boolean
  }>(),
  { sessionId: '', replayOnAttach: false, fontSize: 13, autoFocus: true },
)

const emit = defineEmits<{
  ready: [size: { cols: number; rows: number }]
  state: [event: SshStateEvent]
  error: [message: string]
  /** 多行粘贴待确认：数据原样带出，父组件弹窗确认后再决定是否发送 */
  paste: [data: string]
  /** 对选中内容提问 AI：带出选区文本，由父组件决定是否打开面板 */
  askAI: [selection: string]
}>()

const { t } = useI18n()
// 复制结果要当场看得见：成功/失败都给一条轻提示，否则「点了复制没反应」时
// 分不清是没选中、还是剪贴板被占用——这正是这个问题反复排查不下去的原因。
const { success: toastSuccess, error: toastError } = useToast()

// ---- 右键菜单（复制 / 粘贴 / 全选 / 清空） ----
//
// xterm.js 只负责「选中文字」，但默认不会把选区写进系统剪贴板，也没有任何
// 右键菜单——所以在 WebView 里选中一段输出后，用户既没法 Ctrl+C（那是发给远端的
// SIGINT），也没法右键复制，等于「看得见拿不走」。这里补一个轻量右键菜单 +
// 快捷键（Ctrl+Shift+C 复制 / Ctrl+Shift+V、Shift+Insert 粘贴 / Ctrl+Shift+A 问 AI），
// 与主流终端一致。
const menu = ref<{ x: number; y: number } | null>(null)

// ---- 字号（进程内共享偏好） ----
//
// xterm 要求改 `options.fontSize` 后重新 fit（列数会变，必须同步 resized 给远端），
// 所以调字号不是纯 CSS 改动，只能走这里的统一入口。
//
// 字号状态放在 composables/useSshFont.ts 的模块级 ref 里，而不是本组件私有：
// 每个终端各读一次 localStorage 快照的话，调整只会影响「当前这个」和之后新建的，
// 已经开着的其它标签页不会跟着变。现在统一下来，标签栏的 A- / A+ 与本组件右键
// 菜单的放大/缩小是同一个来源，多标签并排时字号永远一致。
const fontSizePx = ref(sshFontSize.value || props.fontSize || SSH_FONT_DEFAULT)

function applyFontSize(next: number) {
  const size = Math.min(SSH_FONT_MAX, Math.max(SSH_FONT_MIN, Math.round(next)))
  if (size === fontSizePx.value && term?.options.fontSize === size) return
  fontSizePx.value = size
  // 写共享状态：其它终端实例监听到变化后各自 fit 一次（它们各有自己的列数）
  setSshFontSize(size)
  if (!term) return
  term.options.fontSize = size
  // fit 之后再触发一次 resize 同步：只改 options 不改窗口时，远端仍按旧列数换行，
  // 表现为"字变大了但 vim 还是按窄屏排版"。
  fitAddon?.fit()
  closeMenu()
}

// 外部（标签栏按钮 / 另一个标签页）改了字号：本终端也要跟着重排。
// 自己写共享状态时这里会被反向触发一次，applyFontSize 首行的相等判断直接返回，不会成环。
watch(sshFontSize, (size) => {
  if (size && size !== fontSizePx.value) applyFontSize(size)
})

function openMenu(e: MouseEvent) {
  // 右键时兜底再快照一次：正常路径已在 onSelectionChange 捕获，这里防的是个别
  // WebView2 版本 selectionchange 时机差异、而此刻选区其实还在的情况。
  if (term && term.hasSelection()) lastSelection.value = term.getSelection()
  // 超出视口时往回收，避免菜单被屏幕边缘裁掉点不到。
  // 底部预留 260px：菜单每加一项约增高 30px，预留不足会正好压住最后一项。
  const x = Math.min(e.clientX, window.innerWidth - 180)
  const y = Math.min(e.clientY, window.innerHeight - 260)
  menu.value = { x, y }
}

function closeMenu() {
  if (!menu.value) return
  menu.value = null
  // 菜单项是 <button>，点过之后焦点会留在按钮上（按钮随后被移除，焦点掉到 body）。
  // 那样接下来的 Ctrl+V / 直接敲字都不会进到终端，表现为「关掉菜单后还得先点一下终端」。
  // 菜单一关就把焦点还给 xterm。
  term?.focus()
}

/**
 * 写系统剪贴板。
 *
 * 统一走 utils/clipboard（→ 后端 CopyText → platform 的 Win32 写入）：不依赖
 * WebView2 的安全上下文 / 文档焦点 / 用户激活，且会如实返回成败。
 * 旧实现在这里调 @wailsio/runtime 的 Clipboard.SetText，它内部把写入同步派发到
 * 主线程、失败还只能靠 navigator.clipboard 兜底，而那条兜底在 WebView2 里
 * 「选中了却复制不走」正是本函数要解决的原始问题。
 */
async function copyText(text: string): Promise<boolean> {
  return copyToClipboard(text)
}

/**
 * 读系统剪贴板。
 *
 * 主路径走后端 ReadText → platform.GetClipboardText（WithClipboardRead：打开重试
 * + owner 存活探测），与写侧 CopyText 是同一套锁策略；全站其它读路径都在这里。
 *
 * 不要再退回 @wailsio/runtime 的 Clipboard.Text()：它调 Wails 自己的
 * w32.GetClipboardText，GetClipboardData 对延迟渲染格式会同步等 owner 且没有超时，
 * owner 一卡住读线程就一直握着全局剪贴板锁——之后连「复制」都打不开剪贴板。
 * 而且 IsClipboardFormatAvailable 瞬时返回 0 时它给的是「空串 + 无错误」，
 * 旧写法 `(await Clipboard.Text()) || ''` 把空串当正常结果直接返回，
 * 连下面的 Web 兜底都不会执行：这正是「偶尔按了 Ctrl+V 什么都没发生」。
 *
 * 空串不作最终结果：剪贴板正被别的程序改写、或 owner 无响应被主动放弃读取，
 * 都值得隔一会儿再读一次；最后才交给 Web 标准兜底。
 */
async function readClipboardText(): Promise<string> {
  for (let attempt = 0; attempt < 2; attempt++) {
    try {
      const text = (unwrap(await ReadText()) as string) || ''
      if (text) return text
    } catch (e) {
      logErr('ssh.clipboard.read', e)
    }
    if (attempt === 0) await new Promise((r) => setTimeout(r, 120))
  }
  try {
    if (navigator.clipboard && window.isSecureContext) {
      return await navigator.clipboard.readText()
    }
  } catch (e) {
    logErr('ssh.clipboard.read.fallback', e)
  }
  return ''
}

/**
 * @param requireLive 快捷键（Ctrl+C / Ctrl+Shift+C / Ctrl+Insert）传 true：
 *   这些键本身就是「复制」，必须用此刻的实时选区。快照只在下一次选中时覆盖，
 *   选区取消后仍留着；若无选区也照快照复制，就会把几分钟前的旧内容塞进剪贴板，
 *   看起来像「复制失败 / 复制错了」。右键菜单传 false：右键会先清掉实时选区，
 *   只能靠快照（见 currentSelection 注释）。
 */
async function onCopy(requireLive = false) {
  const text = requireLive
    ? (term && term.hasSelection() ? term.getSelection() : '')
    : currentSelection()
  closeMenu()
  if (!text) {
    // 快捷键路径 = 此刻没有实时选区；右键路径 = 连快照都没有。都给失败反馈，
    // 别让「点了复制」静默无反应。
    toastError(t('copyFailed'))
    return
  }
  const ok = await copyText(text)
  if (ok) toastSuccess(t('copied'))
  else toastError(t('copyFailed'))
}

async function onPaste() {
  const text = await readClipboardText()
  closeMenu()
  if (!text) {
    // 读不到不能静默：用户按了 Ctrl+V 却什么都没发生，和「功能坏了」无法区分。
    toastError(t('sshPasteEmpty'))
    return
  }
  // 显式粘贴：不走 isMultiLinePaste 确认（用户主动操作），
  // 直接经与按键相同的发送路径发往远端。
  sendInput(text)
}

function onSelectAll() {
  term?.selectAll()
  closeMenu()
}

/**
 * 对选中内容提问 AI。
 *
 * 选区文本要做规整：xterm 的 getSelection 对跨行选取会保留每行的尾随空格
 * （补齐到终端宽度），并且整块包裹的长行在换行处不会补回车——直接喂给模型的话，
 * 既浪费 token，也会让日志/堆栈的行边界错位，模型因此更容易读错报错位置。
 */
function onAskAI() {
  // 优先用上次选区成立的快照（onSelectionChange 捕获，不依赖点击此刻的实时选区，
  // 否则右键/菜单交互可能已把选区清掉，拿到空串）。若快照为空但此刻确有选区，
  // 再退回读一次实时选区兜底。
  const raw = currentSelection()
  if (!raw.trim()) {
    closeMenu()
    return
  }
  const lines = raw.split('\n').map((l) => l.trimEnd())
  // 去掉首尾空行：中间的细节才是现场，边缘空白对模型没有信息量。
  while (lines.length && lines[0].trim() === '') lines.shift()
  while (lines.length && lines[lines.length - 1].trim() === '') lines.pop()
  const text = lines.join('\n')
  if (!text) {
    closeMenu()
    return
  }
  emit('askAI', text)
  closeMenu()
}

function onClear() {
  term?.clear()
  closeMenu()
}

/**
 * 宿主层快捷键 —— 只放「不影响发往远端字节流」的键。
 *
 * 复制 / 粘贴 / 问 AI 一律不在这里：它们必须赶在 xterm 之前拦，见下面
 * `term.attachCustomKeyEventHandler`（这里的 keydown 是冒泡阶段，
 * 等它跑起来 xterm 早已把 \x03、\x16 等控制码发给远端了）。
 */
function onKeydown(e: KeyboardEvent) {
  const mod = e.ctrlKey || e.metaKey
  const k = e.key
  // Ctrl/Cmd+F：终端内搜索。必须拦，否则 Ctrl+F 会发给远端
  // （readline 里它是「光标前移一格」，用户按了只会看到光标走一步，更迷惑）。
  if (mod && !e.shiftKey && (k === 'f' || k === 'F')) {
    e.preventDefault()
    openSearch()
    return
  }
  // Esc 只在搜索条开着时才归我们处理，其余情况原样发给远端（vim / less 都要它）。
  if (k === 'Escape' && searchOpen.value) {
    e.preventDefault()
    closeSearch()
    return
  }
}

// ---- 文档级监听：点菜单外 / 滚动 / Esc 关闭 ----
function onDocMouseDown(e: MouseEvent) {
  if (!menu.value) return
  const el = e.target as HTMLElement | null
  if (!el || !el.closest('.term-menu')) closeMenu()
}

function onDocKeydown(e: KeyboardEvent) {
  // 锁定期间别动终端菜单：这条是捕获阶段，会抢在锁层之前跑。
  if (isAppLocked()) return
  // 捕获阶段拦截：菜单开着时 Esc 只关菜单，别漏给终端（否则会把 Esc 发到远端）。
  if (menu.value && e.key === 'Escape') {
    e.preventDefault()
    e.stopPropagation()
    closeMenu()
  }
}

function onDocScroll() {
  if (menu.value) closeMenu()
}

const hostEl = ref<HTMLElement | null>(null)
/** 用普通变量而非 ref 持有实例：xterm 对象一旦被 Vue 代理，内部大量
 *  getter / 私有字段会变慢，也容易在响应式依赖里被误追踪。 */
let term: Terminal | null = null
let fitAddon: FitAddon | null = null
let searchAddon: SearchAddon | null = null
let linkProviderDisposable: IDisposable | null = null

// ---- 终端内链接：OSC 8（xterm core 解析）+ 可见 URL（正则 provider）----
//
// 选型理由（分两条链路，不是二选一）：
//  · OSC 8：xterm 6.0 的 core 自带解析器（OscLinkService + 内建
//    OscLinkProvider）。终端收到 `OSC 8 ;; <uri>` 后给单元格打 urlId 标记，
//    内建 provider 会逐 cell 还原链接文本与 range 并产出 ILink；默认点击走
//    core 的 window.open()（会把 WebView2 整个窗口导航走，且没有后退）。
//    因此这里用构造参数 linkHandler 接管它的 activate/hover/leave —— 这就是
//    「OSC 8 走 xterm 的 osc 链接解析」，不需要也不该自己再写一套解析器。
//  · 可见 URL：屏幕上只是被打印出来、没有 OSC 8 标记的 http(s) 文本，core
//    不会识别，用 term.registerLinkProvider + 正则逐行补上。本期这个自定义
//    provider 只覆盖可见 URL；OSC 8 的跨行与参数解析完全由 xterm core 负责，
//    不在此重复实现（也不假装做了第二套）。
//
// 两条链路的点击都汇到 openSshLink：走系统默认浏览器，绝不 window.open。
const LINK_RE = /https?:\/\/[^\s<>"']+/g
/** URL 尾部常见的句读/包裹符，不属于 URL 本身，带进浏览器会 404。 */
const LINK_TRAILING_RE = /[.,;:!?)\]}'"`]/

/** 链接 hover 提示：由 linkHandler 与自定义 ILink 的 hover 回调共同驱动。 */
const linkTip = ref<{ x: number; y: number; text: string } | null>(null)

function showLinkTip(e: MouseEvent, text: string) {
  linkTip.value = { x: e.clientX, y: e.clientY, text }
}

function hideLinkTip() {
  linkTip.value = null
}

/**
 * 用系统默认浏览器打开链接。
 *
 * 走 utils/externalLinks 的 openExternal（→ @wailsio/runtime 的
 * Browser.OpenURL），绝不在 WebView2 里 window.open：本组件是单页应用内的
 * 终端，一旦当前窗口被导航走就回不来（没有地址栏也没有后退）。
 *
 * 关于 R9：已全量 grep frontend/bindings，没有任何「打开外链」的后端
 * service；openExternal 是 Wails runtime 门面，返回 Promise<void> 而非
 * ApiResult，没有可 unwrap 的结果——对它调 unwrap() 只会恒返回 null，属于
 * 「假装解包」。因此保留 R9 的 try/catch + toast.error(getErrorMessage(e))
 * + logErr，但不做无意义的 unwrap。toast.error 在本组件里沿用既有别名
 * toastError（= useToast().error），避免无关重命名（R2）。
 */
async function openSshLink(url: string): Promise<void> {
  try {
    await openExternal(url)
  } catch (e) {
    logErr('ssh.link.open', e)
    toastError(getErrorMessage(e))
  }
}

/** 把一行的「列对齐文本」里的可见 http(s) URL 转成 ILink。 */
function visibleLinksForLine(text: string, bufferLineNumber: number): ILink[] {
  const links: ILink[] = []
  LINK_RE.lastIndex = 0
  let m: RegExpExecArray | null
  while ((m = LINK_RE.exec(text)) !== null) {
    let end = m[0].length
    while (end > 0 && LINK_TRAILING_RE.test(m[0][end - 1])) end--
    if (end === 0) continue
    const url = m[0].slice(0, end)
    links.push({
      // 坐标口径照抄 core 内建 OscLinkProvider：bufferLineNumber 与
      // range.x / range.y 都是 1-based，end.x 是「最后一个字符所在列」。
      range: {
        start: { x: m.index + 1, y: bufferLineNumber },
        end: { x: m.index + end, y: bufferLineNumber },
      },
      text: url,
      decorations: { pointerCursor: true, underline: true },
      activate: (_e, linkText) => { void openSshLink(linkText) },
      hover: (e, linkText) => showLinkTip(e, linkText),
      leave: () => hideLinkTip(),
    })
  }
  return links
}

/** OSC 8：core 内建 provider 的 activate/hover/leave 全部转到这里。 */
const linkHandler: ILinkHandler = {
  // 不设 allowNonHttpProtocols（默认 false）：core 只放行 http(s)，
  // javascript: 之类会被它先过滤掉，activate 里 openExternal 再校验一次。
  activate: (_e, text) => { void openSshLink(text) },
  hover: (e, text) => showLinkTip(e, text),
  leave: () => hideLinkTip(),
}

/** 可见 URL 的 provider：xterm 只在鼠标所在行回调 provideLinks。 */
const visibleLinkProvider: ILinkProvider = {
  provideLinks(bufferLineNumber, callback) {
    if (!term) { callback(undefined); return }
    // bufferLineNumber 是 1-based（core 内建 provider 用 lines.get(t-1) 取行）。
    const line = term.buffer.active.getLine(bufferLineNumber - 1)
    if (!line) { callback(undefined); return }
    // 逐 cell 拼「一列一字符」的串，而不是 translateToString：后者里 CJK
    // 占 1 个字符串下标却占 2 列，直接用 match.index 当列号会让链接框左移、
    // 点不中。宽字符的次单元格 getChars() 为空，补一个空格即保持下标==列号。
    const cell = term.buffer.active.getNullCell()
    let text = ''
    for (let x = 0; x < line.length; x++) {
      const c = line.getCell(x, cell)
      text += c ? (c.getChars() || ' ') : ' '
    }
    const links = visibleLinksForLine(text, bufferLineNumber)
    callback(links.length ? links : undefined)
  },
}

// ---- OSC 7：广播远端当前工作目录（本组件只广播，不驱动 SFTP 面板）----
//
// 实现路径（已到 node_modules/@xterm/xterm/typings/xterm.d.ts 核实签名）：
//   registerOscHandler 声明在 IParser 上，经 `term.parser` 访问——Terminal 上
//   并没有同名方法，写 `term.registerOscHandler(...)` 会直接编译不过。真实签名：
//     registerOscHandler(ident: number, callback: (data: string) => boolean | Promise<boolean>): IDisposable
//   返回值是 IDisposable（不是 boolean），所以注销就是调它的 dispose()。
//   （任务里担心的「返回 boolean、没有 disposer」是部分旧封装/其它库的行为，
//     本项目 xterm 6.0 不适用；但下面仍保留 cwdDisposed 标志作双保险，
//     见 onBeforeUnmount 注释。）
//
// 取舍（为什么不用「term.write 前的原始数据正则拦截 \x1b]7;file://...\x07」备选）：
//   那条路要自己在字节流里拼跨 write 分片的 OSC 序列、识别 BEL(\x07)/ST(\x1b\)
//   结尾，等于重造 xterm 已内建的 OSC 状态机，且与内建解析重复。既然 6.0 原生
//   提供 handler（回调拿到的是「已收齐的完整序列」），就直接用它。
//
// 安全：OSC 7 是远端服务器 shell 可任意伪造的输入（恶意/被控主机只要打印一段
//   假序列即可）。远端不可信，不能让它把本地文件面板指到任意位置——只广播
//   「以 / 开头、不含 ..、不含控制字符」的绝对路径，其余一律丢弃（见下）。
//
// 解耦：这里只 dispatchEvent，是否让 SFTP 面板跟随由 SshPage 的开关决定（另一组
//   实现）。把「默认关闭」这个安全默认放在页面级，组件不碰文件面板。
const CWD_EVENT = 'quickdock:ssh:cwd'

/** 远端不可信，见上方安全说明；返回可广播的安全绝对路径，否则 null。 */
function safeOsc7Path(data: string): string | null {
  // 回调 data 通常是标识符 7 之后的载荷 `file://hostname/path`；宽松处理个别
  // 实现可能把整段 `7;file://...` 或 `;file://...` 传进来的情况。
  const raw = data.replace(/^(?:7)?;/, '')
  const m = /^file:\/\/[^/]*(\/.*)?$/.exec(raw)
  if (!m) return null
  // decodeURIComponent 只解 %XX，不会把 '+' 转成空格（+ 转空格是
  // URLSearchParams / form 解码的行为），正好满足「路径里 + 是字面加号」；
  // 不要用 decodeURI 或手动 replace(/\+/g, ' ') 替代。
  let path: string
  try {
    path = decodeURIComponent(m[1] || '')
  } catch {
    // 非法 % 转义（如 %ZZ）。以前这里直接丢弃当成投毒，但我们自己的 shell
    // 集成钩子是拿 $PWD 原样拼的、不做 URL 编码，目录名里带 % (如 /var/www/50%)
    // 就会解不出来——那不是投毒，是路径真的长这样。退回原始字符串即可：
    // 不解码也就不会被 %2e%2e 之类绕过，下面「不含 ..」的校验照样在原文上生效。
    path = m[1] || ''
  }
  // 校验必须放在解码之后：%2e%2e → .. 、%0a → 换行 同样要被挡住。
  if (!path.startsWith('/')) return null
  if (path.includes('..')) return null
  if (/[\u0000-\u001f\u007f]/.test(path)) return null
  return path
}

let osc7Disposable: IDisposable | null = null
/** 卸载兜底：见 onBeforeUnmount。置 true 后 handler 直接 return——既覆盖
 *  「返回 boolean、没有 disposer」的旧封装（本版本不适用），也挡住拆卸窗口里
 *  in-flight 的 write 回调在组件销毁后再广播一次。 */
let cwdDisposed = false

function onOsc7(data: string): boolean {
  // 返回 true = 序列已处理，阻止再交给更早注册的 handler；OSC 7 在 xterm 里
  // 没有内建消费者（OSC 本就不会被当文本打印），这里就是唯一监听者，吞掉即可。
  if (cwdDisposed) return true
  const path = safeOsc7Path(data)
  if (path === null) return true // 不安全 / 非法：丢弃，不广播
  // 必须带 sessionId：页面里每个标签都有一份本组件实例，全局 DOM 事件会被所有
  // 实例发出。页面靠 sessionId 反查标签，只让「当前激活的那个」跟随，否则后台
  // 主机的一条 cd 会把用户正在看的文件面板切到别的机器的同名目录上。
  window.dispatchEvent(new CustomEvent(CWD_EVENT, { detail: { path, sessionId: props.sessionId } }))
  return true
}

// ---- 终端内搜索（Ctrl+F）----
const searchOpen = ref(false)
const searchText = ref('')
/** 第几个 / 共几个。index 从 0 起；命中数超过插件的 highlightLimit 时给 -1 */
const searchScore = ref<{ index: number; count: number }>({ index: -1, count: 0 })
const searchInputEl = ref<HTMLInputElement | null>(null)

const searchCountText = computed(() => {
  if (!searchText.value) return ''
  const { index, count } = searchScore.value
  if (count <= 0) return t('sshTermSearchNone')
  // index < 0 表示「命中了但多到不再单独计数」，此时只报总数，不编一个假序号。
  return index < 0 ? String(count) : `${index + 1}/${count}`
})

/** 高亮色从 token 读：写死色值会让浅色主题下出现一坨看不清的深色块。 */
function searchDecorations() {
  const match = cssVar('--color-terminal-search-match')
  const active = cssVar('--color-terminal-search-active')
  return {
    matchBackground: match,
    matchOverviewRuler: match,
    activeMatchBackground: active,
    activeMatchColorOverviewRuler: active,
  }
}

function runSearch(dir: 'next' | 'prev', incremental = false) {
  if (!searchAddon) return
  const kw = searchText.value
  if (!kw) {
    searchAddon.clearDecorations()
    searchScore.value = { index: -1, count: 0 }
    return
  }
  // 大小写不敏感：终端里出现宏名/路径/报错，用户不会记得当初打的是哪种大小写。
  const opts = { caseSensitive: false, incremental, decorations: searchDecorations() }
  if (dir === 'next') searchAddon.findNext(kw, opts)
  else searchAddon.findPrevious(kw, opts)
}

function openSearch() {
  searchOpen.value = true
  // 打开即全选上次的词：连着搜第二个词时，直接打字就覆盖了，不用先清空。
  void nextTick(() => {
    searchInputEl.value?.focus()
    searchInputEl.value?.select()
  })
}

function closeSearch() {
  if (!searchOpen.value) return
  searchOpen.value = false
  // 必须清装饰：否则关掉搜索条后满屏高亮还留着，看起来像选中了一大片。
  searchAddon?.clearDecorations()
  searchScore.value = { index: -1, count: 0 }
  term?.focus()
}

// ---- 关键词（退化路径：可编辑词库 + 搜索跳转）----
//
// 选型理由（为什么不做「常驻行内高亮」）：
//  1. term.registerDecoration 基于 registerMarker 定位「某一行」并挂一个
//     DOM 覆盖层，只能表达整行/矩形块，无法给一行里任意位置的多段文字上色；
//     覆盖层压在 xterm 的 DOM renderer 之上，正是 R7 明令禁止的「硬造一套
//     CSS 覆盖层」，会破坏渲染。
//  2. SearchAddon 的 decorations 一次只服务一个查询串（"highlight all
//     instances of the word"），每次 findNext 都会重建/清掉上一批高亮，
//     多个关键词互相覆盖，做不到「同时常驻高亮」；它的语义本就是
//     「搜索 + 跳转」，不是多关键词着色。
//  3. 因此退化到「关键词列表 + 搜索跳转」：关键词是可编辑词库（localStorage
//     持久化），点一下填进搜索框并走现有 runSearch → SearchAddon 高亮该词
//     的全部命中，命中数量沿用已有的 onDidChangeResults → searchScore 显示。
//     零新增渲染层，复用既有搜索能力，不碰 canvas/DOM 渲染。
const KEYWORDS_STORAGE_KEY = 'qd_ssh_keywords'
const KEYWORDS_MAX = 10

/** 解析逗号分隔的关键词：去空白/空项/重复，最多 KEYWORDS_MAX 个。 */
function parseKeywords(raw: string): string[] {
  const out: string[] = []
  for (const part of (raw || '').split(',')) {
    const kw = part.trim()
    if (kw && !out.includes(kw)) out.push(kw)
    if (out.length >= KEYWORDS_MAX) break
  }
  return out
}

function loadKeywords(): string[] {
  try {
    return parseKeywords(localStorage.getItem(KEYWORDS_STORAGE_KEY) || '')
  } catch (e) {
    // 隐私模式 / 配额满时 localStorage 会抛；不能空 catch，记录但不打扰用户。
    logErr('ssh.keywords.load', e)
    return []
  }
}

const keywords = ref<string[]>(loadKeywords())
/** 输入框原始文本：与规范后的 keywords 分开，打字过程中不粗暴回写。 */
const keywordsRaw = ref(keywords.value.join(', '))

function saveKeywords(): void {
  try {
    localStorage.setItem(KEYWORDS_STORAGE_KEY, keywords.value.join(','))
  } catch (e) {
    logErr('ssh.keywords.save', e)
  }
}

/** 输入即生效：解析 + 上限 + 落盘，chips 实时跟随。 */
function onKeywordsInput(): void {
  keywords.value = parseKeywords(keywordsRaw.value)
  saveKeywords()
}

/** 失焦时把输入框规范化为实际生效的列表，让用户看到「去重/截断」结果。 */
function onKeywordsBlur(): void {
  keywordsRaw.value = keywords.value.join(', ')
}

/** 点关键词 chip：填进搜索框并立即搜索，命中数沿用 onDidChangeResults。 */
function applyKeyword(kw: string): void {
  searchText.value = kw
  runSearch('next')
  searchInputEl.value?.focus()
}

/**
 * 最近一次「非空选区」的快照。
 *
 * 为什么需要它：xterm 的选区是实时的，`term.getSelection()` 在右键菜单被点击
 * 的那一刻经常已经是空串——xterm 会在用户点击、输入、或右键时清掉选区
 * （见 xterm 源码 `onUserInput(() => { this.hasSelection && this.clearSelection() })`），
 * 而 WebView2 里右键 contextmenu 的时机更不可控，选区说没就没。
 *
 * 所以不能「点击复制/问 AI 时再读一次 getSelection()」，而要在选区成立的瞬间
 * （onSelectionChange 回调）就把它存下来，并且选区被清除时也不清空——
 * 这样右键菜单弹出、用户点「复制」的那一刻，按钮仍能用这份快照。
 *
 * 做成 ref 是必须的：「复制 / 问 AI」按钮的 disabled 直接绑它。若按钮可用态只认
 * 实时选区（term.hasSelection()），右键一清选区按钮立刻变灰 → 用户点「复制」
 * 毫无反应，这正是「右键里复制不生效」的根因。
 */
const lastSelection = ref('')

/**
 * 当前可用的选区文本 —— 复制与问 AI 的唯一取值口径。
 *
 * 必须优先用快照：现读 `getSelection()` 在「右键菜单点下去」「Ctrl+Shift+C 按下」
 * 这些时机经常已经是空串（xterm 会在用户输入/点击终端时清选区，WebView2 的
 * contextmenu 时机更不可控）。没有快照时再退回实时选区兜底。
 */
function currentSelection(): string {
  if (lastSelection.value) return lastSelection.value
  return term && term.hasSelection() ? term.getSelection() : ''
}

/**
 * 是否存在可复制/可提问的内容。
 *
 * 读快照 ref（不是实时选区）：右键/点击会清掉实时选区，若这里读 `hasSelection()`
 * 按钮会在用户点它的瞬间变灰，表现为「复制点了没反应」。快照一经选中就保留，
 * 按钮可用态因此稳定。
 */
function canCopy(): boolean {
  return lastSelection.value !== ''
}

// ---- 写入队列（rAF 分片 + 背压） ----
//
// 具体策略在 utils/termWriteQueue.ts（可单测），这里只负责把 xterm 接上去。
const writeQueue = createWriteQueue((chunk) => term?.write(chunk))

// ---- attach 之前的帧缓存 ----
const PENDING_LIMIT = 2 << 20
let pending: Array<{ sid: string; bytes: Uint8Array }> = []
let pendingBytes = 0
let pendingOverflow = false

// ---- 回放期间到达的实时帧（必须先写回放，再写它们） ----
let replaying = false
let duringReplay: Uint8Array[] = []

let errorNotified = false

// ---- 尺寸同步 ----
let resizeChain: Promise<void> = Promise.resolve()
let lastSentSize = ''

// ---- 输入串行化（保证按键顺序） ----
let inputChain: Promise<void> = Promise.resolve()

function enqueue(bytes: Uint8Array) {
  writeQueue.enqueue(bytes)
}

function reportError(err: unknown) {
  if (errorNotified) return
  errorNotified = true
  emit('error', getErrorMessage(err))
}

// ---- 主题：从 CSS token 读实际值 ----
//
// xterm 的 theme 是 JS 对象，只认具体色值。直接写死 `#1b1b1b` 会绕开主题体系
// （浅色主题下终端仍是黑的），所以必须每次从 getComputedStyle 读 token 实际值。
// 材质档位下 background 是 rgba(...)：xterm 6 是 DOM renderer，会把它原样写成
// .xterm-scrollable-element 的内联 background-color，半透明直接生效，不需要
// allowTransparency，也不存在 canvas 每帧叠加变深的拖影；.xterm-viewport 的
// 默认黑底已在下方 CSS 清成 transparent。cursorAccent 必须用实色 token ——
// 那是光标块里的文字色，用 rgba 会发虚。
function cssVar(name: string): string {
  return getComputedStyle(document.documentElement).getPropertyValue(name).trim()
}

function readTermTheme(): ITheme {
  return {
    background: cssVar('--color-terminal-bg'),
    foreground: cssVar('--color-terminal-fg'),
    cursor: cssVar('--color-terminal-cursor'),
    cursorAccent: cssVar('--color-terminal-bg-solid'),
    selectionBackground: cssVar('--color-terminal-selection'),
    black: cssVar('--color-terminal-black'),
    red: cssVar('--color-terminal-red'),
    green: cssVar('--color-terminal-green'),
    yellow: cssVar('--color-terminal-yellow'),
    blue: cssVar('--color-terminal-blue'),
    magenta: cssVar('--color-terminal-magenta'),
    cyan: cssVar('--color-terminal-cyan'),
    white: cssVar('--color-terminal-white'),
    brightBlack: cssVar('--color-terminal-bright-black'),
    brightRed: cssVar('--color-terminal-bright-red'),
    brightGreen: cssVar('--color-terminal-bright-green'),
    brightYellow: cssVar('--color-terminal-bright-yellow'),
    brightBlue: cssVar('--color-terminal-bright-blue'),
    brightMagenta: cssVar('--color-terminal-bright-magenta'),
    brightCyan: cssVar('--color-terminal-bright-cyan'),
    brightWhite: cssVar('--color-terminal-bright-white'),
  }
}

const themeName = useThemeName()
watch(
  themeName,
  async () => {
    // 热更新，不重建终端：重建会丢掉当前画面与回滚内容。
    if (!term) return
    // 等一拍再读 token，避免切主题瞬间读到中间态的旧值
    await nextTick()
    term.options.theme = readTermTheme()
    // 强制重绘已渲染的画面，否则背景/文字会残留旧主题色（表现为「切了还是深色」）
    term.refresh(0, term.rows - 1)
  },
)

// ---- attach（拿到 sessionId 之后） ----

async function attach(sid: string) {
  if (!term) return
  errorNotified = false
  lastSentSize = ''

  // 先补写「挂载 → Connect 返回」这段窗口内到达的帧。
  // 这里是同步执行的，事件回调不可能插进来，所以顺序天然正确。
  for (const frame of pending) {
    if (frame.sid === sid) enqueue(frame.bytes)
  }
  pending = []
  pendingBytes = 0

  if (props.replayOnAttach) {
    replaying = true
    try {
      const r = unwrap<ReplayResult>(await Replay(sid))
      if (r?.data && term) {
        term.reset() // 重开窗口 / 切会话：先清屏，避免旧画面与新回放叠加
        enqueue(base64ToBytes(r.data))
      }
    } catch (e) {
      reportError(e)
    } finally {
      replaying = false
    }
    const buffered = duringReplay
    duringReplay = []
    for (const bytes of buffered) enqueue(bytes)
  }

  if (pendingOverflow) {
    // 缓冲被丢过一部分：说明这段空窗期输出太多，画面必然不完整，
    // 提示用户重新连一次比留一个残缺的屏幕更好。
    pendingOverflow = false
    emit('state', { sessionId: sid, state: 'incomplete' })
  }

  await syncResize()
  if (props.autoFocus) term.focus()
}

function syncResize(cols?: number, rows?: number) {
  const sid = props.sessionId
  if (!sid || !term) return Promise.resolve()

  const c = cols ?? term.cols
  const r = rows ?? term.rows
  if (c <= 0 || r <= 0) return Promise.resolve()
  // 尺寸没变就不发：FitAddon 会在每次 fit 时触发 onResize，
  // 无脑透传会变成每拖一下窗口都往远端发一次 window-change。
  const sig = `${c}x${r}`
  if (sig === lastSentSize) return Promise.resolve()
  lastSentSize = sig

  resizeChain = resizeChain.then(async () => {
    try {
      unwrap(await Resize(sid, c, r))
    } catch {
      // 会话已断开时必定失败，这不是异常路径（状态事件会告诉 UI），
      // 静默即可，避免每次拖窗口都弹一次错误。
      lastSentSize = ''
    }
  })
  return resizeChain
}

/** 把按键发给远端。串行链保证「快敲」和粘贴的字节顺序不会被打乱。 */
function sendInput(data: string) {
  const sid = props.sessionId
  if (!sid || !data) return
  const b64 = bytesToBase64(textToBytes(data))
  inputChain = inputChain.then(async () => {
    try {
      unwrap(await Write(sid, b64))
    } catch (e) {
      reportError(e)
    }
  })
}

/**
 * 输入分流：多行内容交回父组件确认，单行直接发。
 *
 * 必须在发送之前判断。判据见 utils/ssh.ts 的 isMultiLinePaste——
 * 终端里回车键发出的是 \r，不能简单按「含不含换行」判断，
 * 否则用户每敲一次回车都会弹确认框。
 */
function handleInput(data: string) {
  if (!data) return
  if (isMultiLinePaste(data)) {
    emit('paste', data)
    return
  }
  sendInput(data)
}

// ---- 生命周期 ----

let offData: (() => void) | null = null
let offState: (() => void) | null = null
let observer: ResizeObserver | null = null
// ResizeObserver 回调要防抖（拖窗口时每帧都会回调），但防抖的尾巴得能在卸载时掐掉，
// 否则组件销毁后 120ms 内仍会跑一次 fitAddon.fit()。
let resizeFit: Debounced<() => void> | null = null

onMounted(async () => {
  if (!hostEl.value) return

  term = new Terminal({
    // 字体名必须写真实的字体族，不能用 var(--font-mono)：
    // xterm 要在 canvas 上量字符宽度，CSS 变量在这个上下文里无效，
    // 拿不到度量就会退回默认字体，导致光标位置与渲染错位。
    fontFamily: "Consolas, 'Cascadia Mono', 'Microsoft YaHei Mono', 'Noto Sans Mono CJK SC', monospace",
    fontSize: fontSizePx.value,
    lineHeight: 1.2,
    cursorBlink: true,
    scrollback: 5000,
    // 字体连字：xterm 6.0 的 ITerminalOptions 全文没有 fontLigatures 字段
    // （typings 里仅 registerCharacterJoiner 的注释提到 ligatures，且它只被
    // webgl renderer 使用，与 xterm 6 的 DOM renderer 不匹配）。连字需
    // @xterm/addon-ligatures，本项目未安装；不擅自 npm install，故本期不
    // 提供该开关，也不引入 sshLigatures 文案。
    // OSC 8 链接：core 内建 provider 的点击/hover 全部转交这里，见上方注释。
    linkHandler,
    // Unicode11Addon 依赖 term.unicode，那是 proposed API：不开这个开关，
    // loadAddon 内部访问 unicode 会直接抛 _checkProposedApi 错误。
    // 异常发生在 mounted 里，会中断整个挂载流程——终端不渲染、事件不订阅，
    // 表现为「点了主机右侧一片空白」，而不是某个功能缺失，很难定位。
    allowProposedApi: true,
    theme: readTermTheme(),
  })

  fitAddon = new FitAddon()
  term.loadAddon(fitAddon)
  // 中文字符宽度判定：不开这个，中文会按 1 列算，整行右移错位。
  //
  // 包 try/catch 而不是让它裸奔：这是纯增强项，最坏情况只是宽字符算窄，
  // 不该因为它让整个终端起不来。加载失败时 term.open 仍要继续执行。
  try {
    term.loadAddon(new Unicode11Addon())
    term.unicode.activeVersion = '11'
  } catch (e) {
    console.warn('[SshTerminal] Unicode11 addon 不可用，中文宽字符可能错位:', e)
  }

  // 搜索插件：只在终端内找、不碰远端（Ctrl+F 在 readline 里是「前移一个字符」，
  // 用户按它几乎只是想找屏幕上的东西）。
  //
  // 用 onDidChangeResults 拿「第几个 / 共几个」的前提是开启 decorations，
  // 关掉高亮时该事件不触发，计数会永远停在 0。所以 findNext 每次都带 decorations。
  searchAddon = new SearchAddon()
  term.loadAddon(searchAddon)
  searchAddon.onDidChangeResults(({ resultIndex, resultCount }) => {
    searchScore.value = { index: resultIndex, count: resultCount }
  })

  term.open(hostEl.value)
  // 可见 URL 的 provider 在 open 之后注册：LinkProviderService 已随 Terminal
  // 构造就绪，open 后注册最稳，也确保 renderer 已挂上。
  linkProviderDisposable = term.registerLinkProvider(visibleLinkProvider)

  // ---- 备用缓冲区（vim / less / tmux）里的滚轮 ----
  //
  // xterm 自己的实现（CoreBrowserTerminal 里 `!buffer.hasScrollback` 的分支）是：
  // 先 consumeWheelEvent 把像素增量折算成「行数」，再把这个结果整个丢掉，最后
  // 无条件只发**一条** ESC[A/B。后果是鼠标滚一格（100px ≈ 6 行）在 vim 里只走 1 行；
  // 触控板的连续小增量还被乘 0.3、要走好几帧才凑够 1 行——手感就是一格一格地跳。
  //
  // 这里接管：算出几行就发几条，并且**合成一个字符串一次发出**（sendInput 走串行
  // 写链，每条都是一次 IPC，逐条发等于把卡顿换个位置）。像素模式把不足一行的
  // 余量攒进 wheelAcc 留给下一帧，连续滚动时每帧都能落到对应行数。
  //
  // 只在「备用缓冲区 + 程序没开鼠标上报」时接管：程序自己启用了 mouse
  // （vim 的 set mouse=a、htop、tmux 的 mouse on）时滚轮是 SGR 鼠标序列，
  // 必须原样交给 xterm 上报，截走会变成方向键，那些程序里就滚不动了。
  let wheelAcc = 0
  term.attachCustomWheelEventHandler((ev) => {
    if (!term || term.buffer.active.type !== 'alternate') return true
    if (term.modes.mouseTrackingMode !== 'none') return true
    if (ev.shiftKey || !ev.deltaY) return true

    // 一格滚轮按 3 行算（≈34px/行），与 Windows Terminal 的手感一致。
    let lines: number
    if (ev.deltaMode === 1) {
      lines = Math.trunc(ev.deltaY) // 行模式：deltaY 本身就是行数
    } else if (ev.deltaMode === 2) {
      lines = Math.trunc(ev.deltaY) * term.rows // 页模式
    } else {
      if (wheelAcc * ev.deltaY < 0) wheelAcc = 0 // 换方向：别把上一方向的余量带过来
      wheelAcc += ev.deltaY / 34
      lines = Math.trunc(wheelAcc)
      if (!lines) {
        // 不足一行也要吞掉：放给 xterm 它会无条件发一条方向键，等于白滚。
        ev.preventDefault()
        return false
      }
      wheelAcc -= lines
    }
    // 猛甩一次最多 10 行：别把几百条方向键塞进同一次写。
    lines = Math.max(-10, Math.min(10, lines))

    const up = term.modes.applicationCursorKeysMode ? '\x1bOA' : '\x1b[A'
    const down = term.modes.applicationCursorKeysMode ? '\x1bOB' : '\x1b[B'
    sendInput((lines < 0 ? up : down).repeat(Math.abs(lines)))
    // 自定义处理器返回 false 只表示「xterm 别再处理」，不会阻止默认行为，
    // 得自己 preventDefault，否则外层滚动容器还会跟着滚一次。
    ev.preventDefault()
    return false
  })

  // OSC 7 工作目录：必须注册在任何 term.write 之前。数据流只有两条——attach()
  // 的回放帧与 Events.On(EVENT_DATA) 的实时帧，二者都在本行之后才经 writeQueue
  // 进 term.write，所以这里注册能接住首批输出里的 OSC 7。
  cwdDisposed = false
  osc7Disposable = term.parser.registerOscHandler(7, onOsc7)
  await nextTick()
  fitAddon.fit()

  // 选区成立的瞬间就快照下来（见 lastSelection 注释）。只在「非空」时更新，
  // 选区被清除时不动它——这样右键问 AI 仍能拿到上一段被选中的内容，
  // 而不会拿到一个空值。
  term.onSelectionChange(() => {
    if (term && term.hasSelection()) {
      lastSelection.value = term.getSelection()
    }
    // 注意：这里不要在选区被清空时把 lastSelection 置空。右键菜单弹出、
    // 点击终端其它位置都会瞬间清掉实时选区，此时若把快照也清掉，「复制 / 问 AI」
    // 按钮会在用户点它的那一刻变灰——正是「右键里复制不生效」的根因。快照保留，
    // 复制随时可用，直到下一次选中覆盖它。
  })

  // 终端里的复制/粘贴/问 AI 快捷键全部在这里拦：
  // host 上的 keydown 是冒泡阶段，跑在 xterm 自己的 keydown 之后——那时 xterm 已经把
  //   Ctrl+C 当 \x03(SIGINT)、Ctrl+V 当 \x16(quoted-insert)、Ctrl+Insert 当其它控制码
  // 发给远端了，再 preventDefault 也收不回来。用户看到的正是「Ctrl+V 粘不出来，终端里
  // 反而冒出一个 ^V」。attachCustomKeyEventHandler 在 xterm 判定按键之前执行，
  // 返回 false 才能真正把键吞掉。
  //
  // 同时 stopPropagation：本键已由这里处理，别再让 host 的 onKeydown 处理第二遍
  // （否则一次 Ctrl+V 会粘贴两次）。
  term.attachCustomKeyEventHandler((e) => {
    if (e.type !== 'keydown') return true
    const mod = e.ctrlKey || e.metaKey
    const k = e.key
    const keyOf = (code: string, ...aliases: string[]) => e.code === code || aliases.includes(k)
    const swallow = () => {
      e.preventDefault()
      e.stopPropagation()
      return false
    }
    const sel = !!term && term.hasSelection()

    // 普通 Ctrl+C：有可见选区才复制，没有选区必须放行 → 照常发 SIGINT，
    // 否则「中断正在跑的命令」这个最常用的操作就没了。
    if (mod && !e.shiftKey && !e.altKey && keyOf('KeyC', 'c', 'C')) {
      if (sel) {
        void onCopy(true)
        return swallow()
      }
      return true
    }
    // Ctrl+Shift+C / Ctrl+Insert：复制（无选区时 onCopy 会给出失败提示）
    if ((mod && e.shiftKey && keyOf('KeyC', 'c', 'C')) || (mod && keyOf('Insert'))) {
      void onCopy(true)
      return swallow()
    }
    // Ctrl+V / Ctrl+Shift+V / Shift+Insert：粘贴
    if ((mod && !e.altKey && keyOf('KeyV', 'v', 'V')) || (!mod && e.shiftKey && keyOf('Insert'))) {
      void onPaste()
      return swallow()
    }
    // Ctrl+Shift+A：对选中内容提问 AI；无选区不拦，留给宿主/浏览器。
    if (mod && e.shiftKey && keyOf('KeyA', 'a', 'A') && sel) {
      onAskAI()
      return swallow()
    }
    return true
  })

  term.onData(handleInput)
  term.onResize(({ cols, rows }) => {
    void syncResize(cols, rows)
  })

  // 订阅必须在 Connect 之前完成，否则第一批输出（banner / 提示符）会丢。
  // 注意：Wails 的回调参数是事件信封 { name, data }，事件负载在 .data 里。
  offData = Events.On(EVENT_DATA, (ev: any) => {
    const frame = ev?.data as SshDataEvent | undefined
    if (!frame?.sessionId || !frame.data) return

    // 先确认这帧是本会话的，再解码。
    //
    // 每个标签一个终端实例、各订阅一次全局事件，N 个标签就是 N 个回调；
    // 若把 base64 解码放在归属判断之前，每一帧都会被所有实例各解一次
    // （每次都分配一个 Uint8Array）——实际需要量的 N 倍，GC 压力同样 N 倍。
    // 唯一例外是尚未拿到 sessionId 时（连接还没返回），那才需要入 pending。
    if (props.sessionId && frame.sessionId !== props.sessionId) return
    const bytes = base64ToBytes(frame.data)

    if (!props.sessionId) {
      if (pendingBytes + bytes.byteLength > PENDING_LIMIT) {
        pendingOverflow = true
        return
      }
      pending.push({ sid: frame.sessionId, bytes })
      pendingBytes += bytes.byteLength
      return
    }
    if (replaying) {
      duringReplay.push(bytes)
      return
    }
    enqueue(bytes)
  })

  // 状态事件全部转发，由父组件按 sessionId 过滤：
  // 会话有可能在 Connect 返回前就断开，这里若也按 props 过滤，那条通知会被丢掉。
  offState = Events.On(EVENT_STATE, (ev: any) => {
    const state = ev?.data as SshStateEvent | undefined
    if (state?.sessionId) emit('state', state)
  })

  resizeFit = debounce(() => {
    if (!term || !fitAddon) return
    fitAddon.fit()
  }, 120)
  observer = new ResizeObserver(resizeFit)
  observer.observe(hostEl.value)

  // 右键菜单的文档级关闭监听：点菜单外 / 滚动 / Esc。
  // 用捕获阶段挂 Esc，确保菜单开时 Esc 不会漏给终端。
  document.addEventListener('mousedown', onDocMouseDown)
  document.addEventListener('keydown', onDocKeydown, true)
  document.addEventListener('scroll', onDocScroll, true)

  emit('ready', { cols: term.cols, rows: term.rows })
  if (props.sessionId) await attach(props.sessionId)
  else if (props.autoFocus) term.focus()
})

watch(
  () => props.sessionId,
  async (sid, old) => {
    if (!sid || sid === old) return
    await attach(sid)
  },
)

watch(
  () => props.fontSize,
  (size) => {
    // 父组件显式传值时才跟随；内部调过的字号优先（用户刚点过"放大"，不该被默认值覆盖）。
    if (size && size !== fontSizePx.value) applyFontSize(size)
  },
)

onBeforeUnmount(() => {
  // 先置标志：拆卸窗口内若有 in-flight 的 write 回调，onOsc7 会直接 return，
  // 不会在组件销毁后再广播一次 cwd 事件。
  cwdDisposed = true
  // @xterm/xterm 6.0 的 registerOscHandler 返回 IDisposable（已核实签名），
  // 这里与注册配对 dispose；若换成「返回 boolean、没有 disposer」的旧封装，
  // 靠上面的 cwdDisposed 兜底即可，别硬调不存在的 dispose。
  osc7Disposable?.dispose()
  osc7Disposable = null
  offData?.()
  offState?.()
  observer?.disconnect()
  observer = null
  resizeFit?.cancel()
  resizeFit = null
  document.removeEventListener('mousedown', onDocMouseDown)
  document.removeEventListener('keydown', onDocKeydown, true)
  document.removeEventListener('scroll', onDocScroll, true)
  writeQueue.dispose()
  pending = []
  duringReplay = []
  linkProviderDisposable?.dispose()
  linkProviderDisposable = null
  // 只销毁渲染器，不关会话：会话常驻 Go 侧，关窗后重开要能接回来。
  term?.dispose()
  term = null
  searchAddon = null
})

// ---- 屏显取文本（供 AI 面板当上下文）----
//
// 从 xterm 的 buffer 读而不是让后端去取 Replay：Replay 是原始字节，
// 里面全是 ANSI 转义序列，直接喂模型只会得到乱码；buffer 里是已渲染的纯文本。
//
// 只取「当前视口 + 往上多留一屏」：再往上是滚动历史，对"刚才那条命令报了什么错"
// 这类问题没有帮助，却会让 token 费用与无关噪声一起翻倍。
function readScreenText(): string {
  if (!term) return ''
  const buf = term.buffer.active
  // 必须用 viewportY（视口顶行）而不是 baseY（滚到底时的视口顶行）：
  // 用户往上滚去看旧报错时，baseY 不变，按它取到的是最后两屏，不是他正看着的那一屏。
  const vtop = typeof buf.viewportY === 'number' ? buf.viewportY : buf.baseY
  // 多往上取一屏，覆盖"命令 + 输出 + 报错"完整一段。
  const top = Math.max(0, vtop - term.rows)
  const lines: string[] = []
  for (let y = top; y < vtop + term.rows; y++) {
    const line = buf.getLine(y)
    lines.push(line ? line.translateToString(true) : '')
  }
  // 去掉首尾空行：模型看到几十行空白会以为上下文被截断了，反而多问一轮。
  while (lines.length && lines[0].trim() === '') lines.shift()
  while (lines.length && lines[lines.length - 1].trim() === '') lines.pop()
  return lines.join('\n')
}

defineExpose({
  focus: () => term?.focus(),
  fit: () => fitAddon?.fit(),
  getSize: () => ({ cols: term?.cols ?? 80, rows: term?.rows ?? 24 }),
  clear: () => term?.clear(),
  /** 用户确认多行粘贴后由父组件调用，走与按键完全相同的发送路径。 */
  send: sendInput,
  /** 取当前屏幕的纯文本，供 AI 面板当作上下文。 */
  readScreen: readScreenText,
})
</script>

<template>
  <div class="ssh-term">
    <div
      ref="hostEl"
      class="ssh-term-host"
      @contextmenu.prevent="openMenu"
      @keydown="onKeydown"
    />

    <!-- 链接 hover 提示：文案走 sshLinkOpen；left/top 是鼠标运行时坐标，
         属于 R7 允许的「动态计算」内联样式，就近说明。 -->
    <div
      v-if="linkTip"
      class="term-link-tip"
      :style="{ left: linkTip.x + 'px', top: linkTip.y + 'px' }"
    >
      <span>{{ t('sshLinkOpen') }}</span>
      <span class="term-link-tip-url">{{ linkTip.text }}</span>
    </div>

    <!-- 搜索条绝对定位于右上角：不参与 flex 布局，免得把终端渲染宽度挤窄
         （挤窄会触发 fit → cols 变化 → 远端 PS1 重排，画面来回跳）。 -->
    <div v-if="searchOpen" class="term-search" @mousedown.stop>
      <div class="term-search-row">
        <Search :size="12" class="term-search-icon" />
        <input
          ref="searchInputEl"
          v-model="searchText"
          class="term-search-input"
          :placeholder="t('sshTermSearch')"
          spellcheck="false"
          @input="runSearch('next', true)"
          @keydown.enter.exact.prevent="runSearch('next')"
          @keydown.shift.enter.prevent="runSearch('prev')"
          @keydown.esc.prevent.stop="closeSearch"
        />
        <span class="term-search-count">{{ searchCountText }}</span>
        <button
          class="term-search-btn qd-icon-btn"
          :title="t('sshTermSearchPrev')"
          @click="runSearch('prev')"
        >
          <ChevronUp :size="14" />
        </button>
        <button
          class="term-search-btn qd-icon-btn"
          :title="t('sshTermSearchNext')"
          @click="runSearch('next')"
        >
          <ChevronDown :size="14" />
        </button>
        <button class="term-search-btn qd-icon-btn" :title="t('cancel')" @click="closeSearch">
          <X :size="14" />
        </button>
      </div>
      <!-- 关键词词库：点 chip 即填入上面的搜索框并搜索，命中数沿用第一行计数。 -->
      <div class="term-keywords">
        <span class="term-keywords-label" :title="t('sshKeywordsHint')">{{ t('sshKeywords') }}</span>
        <input
          v-model="keywordsRaw"
          class="term-keywords-input"
          :placeholder="t('sshKeywordsHint')"
          spellcheck="false"
          @input="onKeywordsInput"
          @blur="onKeywordsBlur"
        />
        <button
          v-for="kw in keywords"
          :key="kw"
          class="term-keyword"
          :class="{ 'is-current': kw === searchText }"
          :title="t('sshKeywordsHint')"
          @click="applyKeyword(kw)"
        >
          {{ kw }}
        </button>
      </div>
    </div>

    <Teleport to="body">
      <div v-key-click
        v-if="menu"
        class="term-menu"
        :style="{ left: menu.x + 'px', top: menu.y + 'px' }"
        @click.stop
        @contextmenu.prevent
      >
        <button class="term-menu-item" :disabled="!canCopy()" @click="onCopy()">
          <span>{{ t('sshCtxCopy') }}</span>
          <span class="term-menu-kbd">Ctrl+Shift+C</span>
        </button>
        <button class="term-menu-item ask-ai" :disabled="!canCopy()" @click="onAskAI">
          <span class="mi-lead">
            <Sparkles :size="13" />
            <span>{{ t('sshCtxAskAI') }}</span>
          </span>
          <span class="term-menu-kbd">Ctrl+Shift+A</span>
        </button>
        <button class="term-menu-item" @click="onPaste">
          <span>{{ t('sshCtxPaste') }}</span>
          <span class="term-menu-kbd">Ctrl+Shift+V</span>
        </button>
        <button class="term-menu-item" @click="onSelectAll">
          <span>{{ t('sshCtxSelectAll') }}</span>
        </button>
        <div class="term-menu-sep" />
        <button class="term-menu-item" :disabled="fontSizePx >= SSH_FONT_MAX" @click="applyFontSize(fontSizePx + 1)">
          <span class="mi-lead">
            <ZoomIn :size="13" />
            <span>{{ t('sshCtxFontLarger') }}</span>
          </span>
          <span class="term-menu-kbd">{{ fontSizePx }}</span>
        </button>
        <button class="term-menu-item" :disabled="fontSizePx <= SSH_FONT_MIN" @click="applyFontSize(fontSizePx - 1)">
          <span class="mi-lead">
            <ZoomOut :size="13" />
            <span>{{ t('sshCtxFontSmaller') }}</span>
          </span>
        </button>
        <div class="term-menu-sep" />
        <button class="term-menu-item" @click="onClear">
          <span>{{ t('sshCtxClear') }}</span>
        </button>
      </div>
    </Teleport>
  </div>
</template>

<style scoped>
.ssh-term {
  display: flex;
  position: relative;
  box-sizing: border-box;
  width: 100%;
  height: 100%;
  min-width: 0;
  min-height: 0;
  overflow: hidden;
  padding: var(--space-3);
  background: var(--color-terminal-bg);
}

/* 内边距必须加在外层、由这一层承接实际尺寸：
   FitAddon 读的是「父元素的 computed height」再减去 .xterm 自己的 padding，
   它不会扣父元素的 padding。所以如果把 padding 直接放在 xterm 的父节点上，
   可用高度会被算多 1~2 行，结果就是内容溢出、右侧/底部冒出多余的滚动条。
   这里用 flex 让父节点拿到「已扣掉 padding」的确切像素高度。 */
.ssh-term-host {
  flex: 1 1 auto;
  min-width: 0;
  min-height: 0;
  overflow: hidden;
}

/* ---- 终端内搜索条 ---- */
.term-search {
  position: absolute;
  top: var(--space-4);
  right: var(--space-5);
  z-index: 20;
  display: flex;
  flex-direction: column;
  align-items: stretch;
  gap: var(--space-2);
  max-width: calc(100% - var(--space-8));
  padding: var(--space-2) var(--space-3);
  background: var(--color-popover-bg);
  border: 1px solid var(--popover-border-color);
  border-radius: var(--radius-sm);
  box-shadow: var(--shadow-md);
}

/* 第一行：搜索输入 + 命中计数 + 上/下/关闭，沿用改前的横向布局。 */
.term-search-row {
  display: flex;
  align-items: center;
  gap: var(--space-2);
}

/* 链接 hover 提示：position:fixed 配鼠标 clientX/clientY（运行时计算），
   不拦截指针事件，免得鼠标移到提示上就触发 link 的 leave 把提示自己关掉。 */
.term-link-tip {
  position: fixed;
  z-index: var(--z-context);
  display: flex;
  flex-direction: column;
  gap: var(--space-1);
  max-width: 320px;
  margin-top: var(--space-3);
  margin-left: var(--space-3);
  padding: var(--space-2) var(--space-3);
  font-size: var(--text-xs);
  color: var(--color-text-primary);
  background: var(--color-popover-bg);
  border: 1px solid var(--popover-border-color);
  border-radius: var(--radius-sm);
  box-shadow: var(--shadow-md);
  pointer-events: none;
}

.term-link-tip-url {
  max-width: 100%;
  overflow: hidden;
  font-family: var(--font-mono);
  color: var(--color-text-muted);
  text-overflow: ellipsis;
  white-space: nowrap;
}

/* 第二行：关键词词库（可编辑输入框 + 可点 chip）。 */
.term-keywords {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: var(--space-1);
  padding-top: var(--space-2);
  border-top: 1px solid var(--color-border);
}

.term-keywords-label {
  flex: 0 0 auto;
  font-size: var(--text-caption);
  color: var(--color-text-caption);
}

.term-keywords-input {
  flex: 1 1 auto;
  min-width: 120px;
  padding: var(--space-1) 0;
  font-size: var(--text-sm);
  font-family: inherit;
  color: var(--color-text-primary);
  background: transparent;
  border: none;
  outline: none;
}

.term-keyword {
  flex: 0 0 auto;
  max-width: 120px;
  overflow: hidden;
  padding: var(--space-1) var(--space-2);
  font-size: var(--text-xs);
  font-family: inherit;
  color: var(--color-text-secondary);
  background: var(--color-bg-tertiary);
  border: 1px solid var(--color-border);
  border-radius: var(--radius-xs);
  cursor: pointer;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.term-keyword:hover {
  color: var(--color-text-primary);
  background: var(--color-bg-hover);
}

.term-keyword.is-current {
  color: var(--color-accent-ink);
  background: var(--color-accent-bg);
  border-color: var(--color-accent-border);
}

.term-search-icon {
  flex: 0 0 auto;
  color: var(--color-text-muted);
}

.term-search-input {
  flex: 1 1 auto;
  min-width: 120px;
  padding: 1px 0;
  font-size: var(--text-sm);
  font-family: inherit;
  color: var(--color-text-primary);
  background: transparent;
  border: none;
  outline: none;
}

.term-search-count {
  flex: 0 0 auto;
  min-width: 34px;
  font-family: var(--font-mono);
  font-size: var(--text-xs);
  text-align: right;
  color: var(--color-text-muted);
}

.term-search-btn {
  display: flex;
  flex: 0 0 auto;
  padding: var(--space-1);
  color: var(--color-text-secondary);
  background: transparent;
  border: none;
  border-radius: var(--radius-xs);
  cursor: pointer;
}

.term-search-btn:hover {
  color: var(--color-text-primary);
  background: var(--color-bg-hover);
}

.ssh-term :deep(.xterm-viewport) {
  background: transparent !important;
  scrollbar-width: thin;
}

/* 终端右键菜单：轻量浮层，不引入第三方菜单库。
   用 position: fixed + Teleport 到 body，避免被 .ssh-term 的 overflow:hidden 裁掉，
   也避开任意祖先的 stacking context。 */
.term-menu {
  position: fixed;
  z-index: var(--z-context);
  min-width: 160px;
  padding: var(--space-1);
  background: var(--color-popover-bg);
  border: 1px solid var(--popover-border-color);
  border-radius: var(--radius-sm);
  box-shadow: 0 8px 28px var(--color-bg-overlay);
}

.term-menu-item {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--space-6);
  width: 100%;
  padding: var(--space-3) var(--space-4);
  font-size: var(--text-sm);
  font-family: inherit;
  color: var(--color-text-primary);
  background: transparent;
  border: none;
  border-radius: var(--radius-xs);
  cursor: pointer;
  text-align: left;
}

.term-menu-item:hover:not(:disabled) {
  background: var(--color-bg-active);
}

.term-menu-item:disabled {
  color: var(--color-text-disabled);
  cursor: default;
}

/* 「问 AI」项：图标与文字成组靠左，快捷键靠右，
   与复制/粘贴项的 [内容 ... 快捷键] 结构保持一致。
   用显式 class 而不是 :has(.mi-lead) —— 后者要 Chrome 105+，
   WebView2 若停在旧版会整条样式失效。 */
.term-menu-item.ask-ai {
  color: var(--color-accent-ink);
}

.term-menu-item.ask-ai:disabled {
  color: var(--color-text-disabled);
}

.term-menu-item .mi-lead {
  display: inline-flex;
  align-items: center;
  gap: var(--space-2);
}

.term-menu-kbd {
  font-size: var(--text-caption);
  color: var(--color-text-caption);
  font-family: var(--font-mono);
}

.term-menu-sep {
  height: 1px;
  margin: var(--space-1) 0;
  background: var(--color-border);
}
</style>
