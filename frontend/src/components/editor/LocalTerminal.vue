<script setup lang="ts">
/**
 * 本机终端视图：xterm.js 壳 + services/terminal 本地 PTY。
 *
 * 与 SshTerminal 的关系：渲染与输入输出这一层相似，但后端通道完全不同——
 * 本组件连的是本机 shell（Wails 绑定 StartSession / WriteSession / ResizeSession /
 * CloseSession），不是 SSH 连接池；事件是 terminal:data / terminal:exit。
 *
 * 两处复用：编辑器侧栏/底部面板（EditorPage / EditorTerminalPanel），以及 SSH
 * 独立窗口的「本机」标签（SshPage）。两端都用「首次出现后常驻 + v-show 显隐」
 * 保活，切视图不杀 shell；后端按 sessionId 分发事件，多实例不串台。
 */
import { eventData } from '../../utils/eventData'
import { nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { Terminal, type ITheme } from '@xterm/xterm'
import { FitAddon } from '@xterm/addon-fit'
import { Unicode11Addon } from '@xterm/addon-unicode11'
import { Events } from '@wailsio/runtime'
import '@xterm/xterm/css/xterm.css'
import {
  CloseSession,
  ResizeSession,
  StartSession,
  WriteSession,
} from '../../../bindings/quickdock/services/terminal/terminalservice'
import { base64ToBytes, bytesToBase64, textToBytes } from '../../utils/base64'
import { unwrap } from '../../utils/api'
import { getErrorMessage } from '../../utils/error'
import { logErr } from '../../utils/logger'
import { reportError } from '../../utils/reportError'
import { createWriteQueue, type WriteQueue } from '../../utils/termWriteQueue'
import { debounce, type Debounced } from '../../utils/debounce'
import { useThemeName } from '../../composables/useThemeName'

/** 与 services/terminal/service.go 的事件名一一对应。 */
const EVENT_DATA = 'terminal:data'
const EVENT_EXIT = 'terminal:exit'

interface SessionResult {
  sessionId: string
  cwd: string
}

interface DataEvent {
  id: string
  /** base64 编码的原始字节 */
  data: string
}

interface ExitEvent {
  id: string
  exitCode: number
  error?: string
}

const props = defineProps<{
  /** 起始工作目录；空则后端落到用户主目录 */
  root: string
  /** 当前是否在界面上可见（隐藏时不抢焦点，再显示时重新 fit） */
  active: boolean
  /** 字号；SSH 窗口复用时与 SSH 终端共用同一份字号偏好 */
  fontSize?: number
}>()

const { t } = useI18n()
const hostEl = ref<HTMLElement | null>(null)
const status = ref<'starting' | 'running' | 'exited' | 'error'>('starting')
const errorText = ref('')

let term: Terminal | null = null
let fitAddon: FitAddon | null = null
let writeQueue: WriteQueue | null = null
let observer: ResizeObserver | null = null
let resizeFit: Debounced<() => void> | null = null
let offData: (() => void) | null = null
let offExit: (() => void) | null = null

let sessionId = ''
let lastSize = ''
let resizeChain: Promise<void> = Promise.resolve()
let inputChain: Promise<void> = Promise.resolve()
let disposed = false
let writeErrorNotified = false

// 启动窗口期（StartSession 返回前）到达的输出帧：shell 的 banner / 提示符
// 往往在这时就已经吐出来了，先按顺序缓冲，拿到 sessionId 后补写。
const PENDING_LIMIT = 2 << 20
let pendingFrames: DataEvent[] = []
let pendingBytes = 0
let pendingExit: ExitEvent | null = null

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
watch(themeName, async () => {
  if (!term) return
  // 等一拍再读 token，避免切换瞬间读到中间态旧值
  await nextTick()
  term.options.theme = readTermTheme()
  term.refresh(0, term.rows - 1)
})

watch(
  () => props.fontSize,
  (size) => {
    if (!term || !size || size <= 0) return
    term.options.fontSize = size
    doFit()
  },
)

function doFit() {
  if (!fitAddon || !hostEl.value) return
  // 隐藏（v-show=false）时容器宽高为 0，fit 会把列数算成 1 甚至抛错；跳过即可，
  // 重新显示时 watch(active) 会再 fit 一次。
  if (hostEl.value.clientWidth < 2 || hostEl.value.clientHeight < 2) return
  try {
    fitAddon.fit()
  } catch (e) {
    logErr('LocalTerminal.fit', e)
  }
}

function syncResize() {
  if (!sessionId || !term || status.value !== 'running') return
  const cols = term.cols
  const rows = term.rows
  if (cols < 1 || rows < 1) return
  const sig = `${cols}x${rows}`
  if (sig === lastSize) return
  lastSize = sig
  const sid = sessionId
  resizeChain = resizeChain.then(async () => {
    try {
      unwrap(await ResizeSession(sid, cols, rows))
    } catch (e) {
      if (disposed || status.value !== 'running') return
      lastSize = ''
      reportError(e, 'LocalTerminal.resize', { silent: true })
    }
  })
}

function sendInput(data: string) {
  if (!sessionId || !data || status.value !== 'running') return
  const sid = sessionId
  const b64 = bytesToBase64(textToBytes(data))
  inputChain = inputChain.then(async () => {
    try {
      unwrap(await WriteSession(sid, b64))
    } catch (e) {
      if (disposed) return
      // 会话刚退出时用户可能还在敲字：只弹一次错误，避免连击刷屏
      if (!writeErrorNotified) {
        writeErrorNotified = true
        reportError(e, 'LocalTerminal.write')
      } else {
        reportError(e, 'LocalTerminal.write', { silent: true })
      }
    }
  })
}

function finishExit(e: ExitEvent) {
  if (disposed || status.value === 'exited' || status.value === 'error') return
  status.value = 'exited'
  if (e.error) logErr('LocalTerminal.exit', e.error)
  const msg = e.error
    ? `${t('editorTerminalEmpty')} (${e.exitCode})`
    : t('editorTerminalExited', { code: e.exitCode })
  writeQueue?.enqueue(textToBytes(`\r\n\x1b[90m${msg}\x1b[0m\r\n`))
}

function handleData(ev: unknown) {
  const frame = eventData<DataEvent>(ev)
  if (!frame?.id || !frame.data) return
  if (!sessionId) {
    if (pendingBytes + frame.data.length > PENDING_LIMIT) return
    pendingFrames.push(frame)
    pendingBytes += frame.data.length
    return
  }
  if (frame.id !== sessionId) return
  writeQueue?.enqueue(base64ToBytes(frame.data))
}

function handleExit(ev: unknown) {
  const e = eventData<ExitEvent>(ev)
  if (!e?.id) return
  if (!sessionId) {
    pendingExit = e
    return
  }
  if (e.id !== sessionId) return
  finishExit(e)
}

async function start() {
  try {
    const res = unwrap<SessionResult>(await StartSession(props.root || ''))
    if (disposed) {
      if (res?.sessionId) void closeSession(res.sessionId)
      return
    }
    if (!res?.sessionId) throw new Error(t('editorTerminalStartFailed'))
    sessionId = res.sessionId
    status.value = 'running'
    errorText.value = ''
    writeErrorNotified = false

    const queued = pendingFrames
    pendingFrames = []
    pendingBytes = 0
    for (const f of queued) {
      if (f.id === sessionId) writeQueue?.enqueue(base64ToBytes(f.data))
    }
    const exited = pendingExit
    pendingExit = null
    if (exited && exited.id === sessionId) {
      finishExit(exited)
    }

    // 等布局稳定后 fit，再把真实行列数同步给 PTY（StartSession 的 80×24 只是占位）
    await nextTick()
    doFit()
    syncResize()
    if (props.active) term?.focus()
  } catch (e) {
    if (disposed) return
    status.value = 'error'
    errorText.value = getErrorMessage(e) || t('editorTerminalStartFailed')
    reportError(e, 'LocalTerminal.start')
  }
}

async function closeSession(sid: string) {
  try {
    unwrap(await CloseSession(sid))
  } catch (e) {
    // 卸载路径：不再弹 toast，只留日志
    reportError(e, 'LocalTerminal.close', { silent: true })
  }
}

onMounted(async () => {
  if (!hostEl.value) return
  term = new Terminal({
    fontFamily: "Consolas, 'Cascadia Mono', 'Microsoft YaHei Mono', 'Noto Sans Mono CJK SC', monospace",
    fontSize: props.fontSize || 12,
    lineHeight: 1.2,
    cursorBlink: true,
    scrollback: 2000,
    allowProposedApi: true,
    theme: readTermTheme(),
  })
  fitAddon = new FitAddon()
  term.loadAddon(fitAddon)
  try {
    term.loadAddon(new Unicode11Addon())
    term.unicode.activeVersion = '11'
  } catch (e) {
    logErr('LocalTerminal.unicode11', e)
  }
  term.open(hostEl.value)
  writeQueue = createWriteQueue((chunk) => term?.write(chunk))

  // 订阅必须先于 StartSession：shell 启动后的首批输出可能在绑定返回之前就到达
  offData = Events.On(EVENT_DATA, handleData)
  offExit = Events.On(EVENT_EXIT, handleExit)
  term.onData((data) => sendInput(data))
  term.onResize(() => syncResize())

  resizeFit = debounce(() => doFit(), 100)
  observer = new ResizeObserver(resizeFit)
  observer.observe(hostEl.value)

  doFit()
  await start()
})

watch(
  () => props.active,
  (on) => {
    if (!on) return
    void nextTick(() => {
      doFit()
      syncResize()
      if (status.value === 'running') term?.focus()
    })
  },
)

onBeforeUnmount(() => {
  disposed = true
  offData?.()
  offData = null
  offExit?.()
  offExit = null
  resizeFit?.cancel()
  resizeFit = null
  observer?.disconnect()
  observer = null
  writeQueue?.dispose()
  writeQueue = null
  pendingFrames = []
  pendingBytes = 0
  pendingExit = null
  const sid = sessionId
  sessionId = ''
  if (sid) void closeSession(sid)
  term?.dispose()
  term = null
  fitAddon = null
})
</script>

<template>
  <div class="lt">
    <div
      ref="hostEl"
      class="lt-host"
      role="application"
      :aria-label="t('editorTerminalTitle')"
    ></div>
    <div v-if="status === 'error'" class="lt-error" role="alert">{{ errorText }}</div>
  </div>
</template>

<style scoped>
.lt {
  position: relative;
  flex: 1;
  min-width: 0;
  min-height: 0;
  display: flex;
  flex-direction: column;
  padding: var(--space-3);
  overflow: hidden;
  background: var(--color-terminal-bg);
}

.lt-host {
  flex: 1 1 auto;
  min-width: 0;
  min-height: 0;
  overflow: hidden;
}

.lt :deep(.xterm-viewport) {
  background: transparent !important;
  scrollbar-width: thin;
}

.lt-error {
  position: absolute;
  left: var(--space-3);
  right: var(--space-3);
  bottom: var(--space-3);
  padding: var(--space-2) var(--space-3);
  border-radius: var(--radius-sm);
  background: var(--color-danger-bg);
  color: var(--color-danger-ink);
  font-size: var(--text-xs);
  line-height: 1.5;
}
</style>
