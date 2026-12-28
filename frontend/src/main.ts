import { createApp } from 'vue'
import { createPinia } from 'pinia'
import App from './App.vue'
import { i18n } from './i18n'
import { Events } from '@wailsio/runtime'
import { ReportFrontendError } from '../bindings/quickdock/services/diag/diagservice'
import { installA11y } from './utils/a11y'
import { isResizeObserverLoopError } from './utils/error'
import './style.css'
// 应用外壳与通用控件（页头 / 按钮 / 输入框 / 卡片）：全应用唯一实现，
// 各业务页不许再自造 xxx-header 或第 N 套按钮尺寸
import './styles/app.css'
// 设置模块公共样式（D5：从 SettingsModal.vue 抽离，供 SettingsAI/SettingsSnapshot 等无自身 style 的子组件依赖）
import './styles/settings.css'
// 工作空间三栏（场景/集合/项目）公共外观：一份类名三处共用，避免再各写一套 scoped 样式
import './styles/panels.css'
// 整页空状态引导（无场景 / 无集合两档共用）
import './styles/guide.css'

// 前端异常落盘：白屏 / 交互报错时，用户可在「设置 > 关于」的崩溃记录里看到现场，
// 不必开 DevTools（打包版根本没有 DevTools）。
// 上报经宿主绑定写入 <数据目录>/logs/crash/js-*.log；失败静默——上报本身不能再抛错。
function reportFrontendError(kind: string, message: string, stack: string) {
  try {
    ReportFrontendError(kind, message, stack || '', location.href)
  } catch {
    /* 忽略：不能因上报失败影响页面 */
  }
}

// dev 期「依赖预构建换哈希」的自愈：Vite 每次（重新）启动都会重跑 optimizeDeps 并换一个
// browserHash，而已经加载完的模块图里还留着 `/node_modules/.vite/deps/xxx.js?v=旧哈希`
// 的地址。之后第一次打开的重型页面（文件搜索 / AI / SSH）一拉懒加载 chunk 就被
// dev server 以 504（Outdated Optimize Dep）拒掉，页面半空白，只有手动刷新能救。
// 这里自动刷新：只跑 DEV、且 15 秒窗口内最多 2 次，避免「刷完还是坏」变成死循环。
// 生产没有 dep 优化器，所以整块包在 DEV 判断里。
const STALE_DEP_RELOAD_KEY = 'qd.staleDepReloadAt'
const STALE_DEP_COUNT_KEY = 'qd.staleDepReloadCount'
const STALE_DEP_WINDOW_MS = 15000
const STALE_DEP_MAX_RELOAD = 2
const STALE_DEP_RE = /Outdated Optimize Dep|Failed to fetch dynamically imported module|Importing a module script failed/i
function reloadOnStaleDep(msg: string): boolean {
  if (!STALE_DEP_RE.test(msg)) return false
  // 先留现场。下面三个调用点全是 `if (reloadOnStaleDep(msg)) return`，以前
  // 「15 秒内刚刷过」那条分支直接 return true 会被当成「已处理」——调用方既不会
  // 刷新也不会上报，结果第二次 504 就是一整块白屏、崩溃记录里却什么都没有。
  // 每次命中都落一条，排查时至少能看见它发生过几次。
  reportFrontendError('staleDep', msg, '')

  const now = Date.now()
  let last = 0
  let count = 0
  try {
    last = Number(sessionStorage.getItem(STALE_DEP_RELOAD_KEY) || 0)
    count = Number(sessionStorage.getItem(STALE_DEP_COUNT_KEY) || 0)
  } catch { /* 隐私模式：当作没刷过 */ }
  if (now - last >= STALE_DEP_WINDOW_MS) count = 0
  // 窗口内允许刷 2 次：dev 重启时预构建可能要连续两次才稳定，只给一次会把
  // 「刷新后仍白屏」变成死局；给上限则是防止真的坏了以后无限重载。
  if (count >= STALE_DEP_MAX_RELOAD) return true
  try {
    sessionStorage.setItem(STALE_DEP_RELOAD_KEY, String(now))
    sessionStorage.setItem(STALE_DEP_COUNT_KEY, String(count + 1))
  } catch { /* 记不住就退化成每次都刷，可接受 */ }
  location.reload()
  return true
}
if (import.meta.env.DEV) {
  // Vite 官方的预加载失败钩子：不 preventDefault 的话它还会再抛一次 unhandledrejection
  window.addEventListener('vite:preloadError', (e) => {
    e?.preventDefault?.()
    reloadOnStaleDep(String(e?.payload?.message || e?.payload || 'Failed to fetch dynamically imported module'))
  })
}

window.addEventListener('error', (e: ErrorEvent) => {
  const err = e.error as { stack?: string } | null | undefined
  const msg = e.message || String(err || 'unknown')
  // ResizeObserver 通知循环是规范内的良性帧内收敛提示，不是崩溃；顺手压掉控制台报错
  if (isResizeObserverLoopError(msg)) {
    e.preventDefault()
    return
  }
  // 懒加载 chunk 拉不到时，浏览器也会抛一个 error 事件（上面那条 504 就是从这里来的）
  if (import.meta.env.DEV && reloadOnStaleDep(msg)) return
  reportFrontendError('error', msg, err?.stack || '')
})

window.addEventListener('unhandledrejection', (e: PromiseRejectionEvent) => {
  const r = errOf(e.reason)
  const rawReason = e.reason
  const msg = r?.message || String(rawReason)
  // 先试自愈（会触发刷新），刷新请求发出后这次上报就不必了：页面马上就没了
  if (import.meta.env.DEV && reloadOnStaleDep(msg)) return
  reportFrontendError('unhandledrejection', msg, r?.stack || '')
})

// 文字大小在 mount 之前恢复，避免首帧先按 100% 画出来再跳到用户设定的字号。
// 设置页写的是同一个 key（qd.fontScale），读侧在这里只做区间校验，非法值回落 1。
try {
  const saved = Number(localStorage.getItem('qd.fontScale'))
  if (Number.isFinite(saved) && saved >= 1 && saved <= 1.5) {
    document.documentElement.style.setProperty('--font-scale', String(saved))
  }
} catch { /* 存储被禁：保持 100%，不影响启动 */ }

const app = createApp(App)
const pinia = createPinia()
app.use(pinia)
app.use(i18n)
// 存量内联遮罩弹窗的焦点陷阱 / aria 语义，以及 v-key-click、v-dialog 两个指令。
// 必须在 mount 之前注册，否则首屏已有弹窗时指令解析不到。
installA11y(app)

// Vue 组件渲染 / 生命周期抛错（window.onerror 不一定捕获得到）
//
// 把出错组件名并入 label：Vue 打包后的堆栈只到 vue.runtime，不含组件名，
// 否则崩溃记录只能写「vue:render function」，没法定位是哪个组件炸的。
// 从实例取 dev 阶段 SFC 编译器塞的 __name（生产构建可能被剥掉，退化为 options.name）。
function errOf(v: unknown): { message?: string; stack?: string } | null {
  if (!v || typeof v !== 'object') return null
  return v as { message?: string; stack?: string }
}
function vueComponentName(vm: unknown): string {
  const v = vm as { $?: { type?: { __name?: string; name?: string } }; $options?: { name?: string } } | null
  const t = v?.$?.type
  const name = (t && (t.__name || t.name)) || v?.$options?.name || ''
  return typeof name === 'string' && name ? name : ''
}

app.config.errorHandler = (err: unknown, vm, info: string) => {
  const e = errOf(err)
  const msg = e?.message || String(err)
  // defineAsyncComponent 的加载失败被 Vue 自己接住了（不会冒到 unhandledrejection），
  // 于是「切到某个懒加载页面时 chunk 504」只会走到这里 —— 同一个自愈入口一并处理
  if (import.meta.env.DEV && reloadOnStaleDep(msg)) return
  const name = vueComponentName(vm)
  const label = name ? `vue:${info} (${name})` : 'vue:' + info
  reportFrontendError(label, msg, e?.stack || '')
}

// 渲染进程看门狗：宿主每 5s 经 qd:heartbeat 广播一次；若可见窗口连续 ~30s 收不到心跳，
// 说明 WebView2 渲染/桥接已卡死（日志表现为 "Eval failed: not in correct state"），
// 自动重载页面自我恢复，避免"时间一长页面空白"需手动重启。
// 隐藏/最小化窗口不触发，避免误重载；启动留 20s 宽限等首个心跳到达。
let lastHeartbeat = Date.now()
const watchdogStart = Date.now()
let sshWatchdogWarned = false
Events.On('qd:heartbeat', () => {
  lastHeartbeat = Date.now()
  sshWatchdogWarned = false
})
setInterval(() => {
  if (document.visibilityState !== 'visible') return
  if (Date.now() - watchdogStart < 20000) return
  if (Date.now() - lastHeartbeat > 30000) {
    // SSH 终端窗口豁免自动重载：location.reload() 会清空 xterm 的屏幕与滚动历史，
    // 正在 tail 的日志、跑到一半的命令当场消失，而 Go 侧的会话其实还活着——
    // 「画面没了但连接还在」比卡住更难向用户解释。
    // 代价是失去自愈能力，所以这里至少把事件落进崩溃日志，便于事后定位；
    // 等 #12 的回放接进 UI（重开窗口可还原画面）后再考虑恢复重载。
    if (window.location.hash === '#/ssh') {
      if (!sshWatchdogWarned) {
        sshWatchdogWarned = true
        reportFrontendError('watchdog', 'SSH 窗口 30s 未收到心跳（已跳过自动重载）', '')
      }
      return
    }
    location.reload()
  }
}, 5000)

app.mount('#app')
