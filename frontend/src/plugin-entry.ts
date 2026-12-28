import { logErr } from './utils/logger'
import { isResizeObserverLoopError } from './utils/error'
import { createApp } from 'vue'
import { i18n } from './i18n'
import PluginPage from './components/PluginPage.vue'
import { Events } from '@wailsio/runtime'
import { ReportFrontendError } from '../bindings/quickdock/services/diag/diagservice'
import { GetValue, ApplyTheme, GetWindowBackdrop } from '../bindings/quickdock/services/appservice'
import { unwrap } from './utils/api'
import { installExternalLinkGuard } from './utils/externalLinks'
import './style.css'

// 轻量入口：插件独立窗口只挂载 PluginPage（标题栏 + 插件 iframe 宿主），
// 不加载主 SPA（命令面板 / 侧边栏 / 环境页 / 各业务页面等），首次打开大幅提速。
// 复用既有 i18n 实例、全局样式与宿主桥（usePluginHost / PluginFrame 已独立于主 App）。

function reportFrontendError(kind: string, message: string, stack: string) {
  try {
    ReportFrontendError(kind, message, stack || '', location.href)
  } catch {
    /* 忽略：上报本身不能抛错 */
  }
}
window.addEventListener('error', (e: ErrorEvent) => {
  const err = e.error as { stack?: string } | null | undefined
  const msg = e.message || String(err || 'unknown')
  if (isResizeObserverLoopError(msg)) {
    e.preventDefault()
    return
  }
  reportFrontendError('error', msg, err?.stack || '')
})
window.addEventListener('unhandledrejection', (e: PromiseRejectionEvent) => {
  const r = errOf(e.reason)
  const rawReason = e.reason
  reportFrontendError('unhandledrejection', r?.message || String(rawReason), r?.stack || '')
})

// 插件 id 经窗口 URL 的 query 传入：/plugin.html?id=<id>
const params = new URLSearchParams(location.search)
const pluginId = params.get('id') || ''

// ---- 主题对齐（独立插件窗口专属）----
// 主窗口的 App.vue.applyTheme 把 <html data-theme> 写成唯一真相，并
// Events.Emit('quickdock:theme-changed') 广播给所有 WebView 窗口。但独立插件窗口
// 早先并不订阅这个广播，于是出现一个很难复现的问题：
//   usePluginHost 里的 themeObserver 观察的是本窗口的 documentElement，
//   而本窗口的 <html> 从来没人写 data-theme（主题实际写在 iframe 里，
//   由宿主 BRIDGE_SCRIPT 设置）→ observer 永远不触发 →
//   用户在主窗口切浅/深色，已经开着的插件独立窗口毫无反应。
// 这里补上两件事：启动时先对齐一次，之后订阅广播持续对齐。
const prefersDark = window.matchMedia('(prefers-color-scheme: dark)')

function applyThemeName(theme: 'dark' | 'light' | 'system') {
  const isDark = theme === 'dark' || (theme === 'system' && prefersDark.matches)
  document.documentElement.setAttribute('data-theme', isDark ? 'dark' : 'light')
  // 让原生窗口（标题栏）也跟着切；失败不影响 Web 侧主题
  try { ApplyTheme(isDark) } catch (e) { logErr('plugin-entry', e) }
}

// 启动即对齐：先读 localStorage 镜像同步落一版（plugin.html 的首帧脚本已用它定过
// 底色，这里把 data-theme 与原生标题栏一起对齐），再读后端权威值纠正并回写镜像。
// 镜像缺失时按 system 兜底。
function applyStoredTheme() {
  let saved = ''
  try { saved = localStorage.getItem('qd.theme') || '' } catch (e) { logErr('plugin-entry.theme.read', e) }
  applyThemeName(saved === 'dark' || saved === 'light' || saved === 'system' ? saved : 'system')
}
applyStoredTheme()
GetValue('theme')
  .then((r) => {
    const saved = unwrap<string>(r)
    if (saved === 'dark' || saved === 'light' || saved === 'system') {
      applyThemeName(saved)
      try { localStorage.setItem('qd.theme', saved) } catch (e) { logErr('plugin-entry.theme.write', e) }
    }
  })
  .catch((e) => logErr('plugin-entry.theme.load', e))

// 窗口材质：与 App.vue 同一套判断 —— 只有本次启动**真的**套上了系统材质
// （effective 非 off）才把根背景转透明让材质透出来。窗口建窗时已按同一档位套上
// （internal/plugin/window_manager.go 的 platform.ApplyWindowBackdrop），
// 这里只负责把 CSS 侧对上；否则透明根背景只会露出 chromium 的实色底。
GetWindowBackdrop()
  .then((r) => {
    const st = unwrap<{ effective?: string }>(r)
    document.documentElement.classList.toggle(
      'qd-backdrop', !!st?.effective && st.effective !== 'off')
  })
  .catch((e) => logErr('plugin-entry.backdrop', e))

// 订阅广播：主窗口切主题时本窗口同步，从而触发 usePluginHost 的 themeObserver，
// 把新的 theme 重新下发给插件 iframe。
Events.On('quickdock:theme-changed', (e: { data?: unknown }) => {
  const t = e?.data as string | undefined
  if (t === 'dark' || t === 'light' || t === 'system') applyThemeName(t)
})
// 系统偏好变化时（theme=system 的情况下）也要跟上
if (prefersDark.addEventListener) {
  prefersDark.addEventListener('change', () => {
    GetValue('theme')
      .then((r) => {
        const saved = unwrap<string>(r)
        if (saved === 'system' || !saved) applyThemeName('system')
      })
      .catch((e) => logErr('plugin-entry.theme.change', e))
  })
}

const app = createApp(PluginPage, { pluginId })
app.use(i18n)
// 把出错组件名并入 label（同 main.ts 的考量：Vue 打包堆栈不含组件名，
// 不带上组件名就分不清是哪个插件页的组件炸了）。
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
  const name = vueComponentName(vm)
  const label = name ? `vue:${info} (${name})` : 'vue:' + info
  const e = errOf(err)
  reportFrontendError(label, e?.message || String(err), e?.stack || '')
}

// 渲染进程看门狗（与主窗口一致）：宿主每 5s 经 qd:heartbeat 广播，连续 ~30s 收不到
// 说明 WebView2 渲染/桥接卡死，自动重载自我恢复，避免"时间一长页面空白"。
let lastHeartbeat = Date.now()
const watchdogStart = Date.now()
Events.On('qd:heartbeat', () => {
  lastHeartbeat = Date.now()
})
setInterval(() => {
  if (document.visibilityState !== 'visible') return
  if (Date.now() - watchdogStart < 20000) return
  if (Date.now() - lastHeartbeat > 30000) {
    location.reload()
  }
}, 5000)

// 独立插件窗口只挂载 PluginPage，不加载 App.vue，全局外链拦截得自己装一次：
// 这个窗口里同样可能有 markdown / 说明文档渲染出的链接，漏装就会把窗口整页导航走。
installExternalLinkGuard()

app.mount('#app')
