import { getErrorMessage } from '../utils/error'
import { logErr } from '../utils/logger'
import { inject, onUnmounted, watch } from 'vue'
import { useI18n } from 'vue-i18n'

import { CopyText } from '../../bindings/quickdock/services/clipboard/clipboardservice'
import {
  CallPluginHostMethod,
  ExecutePluginCommand,
  GetAndClearPendingPluginInit,
  PickFilePath,
  PickFolderPath,
  ReadPickedFile,
} from '../../bindings/quickdock/services/plugin/pluginservice'
import { unwrap } from '../utils/api'
import { printHtmlDocument } from '../utils/printDocument'
import { Dialogs, Events } from '@wailsio/runtime'
import type { ToastAPI } from '../types'

export interface PluginHostOptions {
  /** 取当前插件 id（inline 模式会随 inlinePluginId 变化；window 模式固定） */
  pluginId: () => string | null
  /** 直接提供 init（inline 同窗口场景，避免走全局单例 pending init） */
  getInit?: () => { text: string; command: string }
  /** 走全局 pending init（跨窗口/分离场景） */
  usePendingInit?: boolean
}

/**
 * 统一的插件 iframe 宿主桥接。
 *
 * 同时承载「内联（命令面板内）」与「独立插件窗口」两种形态，收敛原先散落在
 * useInlinePlugin.ts 与 PluginPage.vue 中的重复逻辑：
 *  - postMessage 桥接（confirm / alert / copy / execute / pickfile / pickfolder / readfile / host / print）
 *  - nonce 防跨源伪造
 *  - init（含 pending init 或直接传入）+ theme 下发
 *  - 主题 MutationObserver 动态跟随（移除写死的 dark）
 */
export function usePluginHost(opts: PluginHostOptions) {
  const { t, locale } = useI18n()
  const toast = inject<ToastAPI>('toast')

  let messageHandler: ((e: MessageEvent) => void) | null = null
  let iframeWindow: Window | null = null
  let themeObserver: MutationObserver | null = null
  let backdropObserver: MutationObserver | null = null
  // 随机 nonce 防止跨源消息伪造（blob URL / srcdoc 下无法指定 targetOrigin）
  const pluginNonce = Math.random().toString(36).slice(2, 12)

  function currentThemeName(): string {
    return document.documentElement.getAttribute('data-theme') === 'light' ? 'light' : 'dark'
  }

  /** 本窗口是否**真的**套上了系统材质：入口在 GetWindowBackdrop 返回后才给 <html> 加
   *  .qd-backdrop，异步且可能比 iframe 的 onload 晚，所以不能只在 onload 时读一次。 */
  function currentBackdrop(): boolean {
    return document.documentElement.classList.contains('qd-backdrop')
  }

  /** 统一下发给插件页的主题信封。backdrop 走同一条消息，插件侧据此决定页面底色是否让开
   *  （`html[data-backdrop] body { background: transparent }`，见 utils/pluginBridge.ts）。 */
  function themePayload() {
    return { theme: currentThemeName(), locale: locale.value, backdrop: currentBackdrop() }
  }

  function iframePostMessage(data: Record<string, unknown>) {
    if (!iframeWindow) return
    iframeWindow.postMessage({ ...data, nonce: pluginNonce }, '*')
  }

  /** iframe onload：先发 theme，再发 init（含 nonce 消息） */
  async function onLoad(event: Event) {
    iframeWindow = (event.target as HTMLIFrameElement)?.contentWindow
    if (!iframeWindow) return
    const theme = currentThemeName()
    iframePostMessage({ type: 'plugin:theme', data: themePayload() })
    let text = ''
    let command = ''
    if (opts.getInit) {
      const init = opts.getInit()
      text = init.text || ''
      command = init.command || ''
    } else if (opts.usePendingInit) {
      // 带插件 id 归属取用：匹配才消费，避免跨插件错配
      try {
        const pid = opts.pluginId()
        if (pid) {
          const raw = await GetAndClearPendingPluginInit(pid)
          text = (raw && raw[0]) || ''
          command = (raw && raw[1]) || ''
        }
      } catch (e) { logErr('usePluginHost', e) }
    }
    iframePostMessage({ type: 'plugin:init', data: { text, command, theme, locale: locale.value } })
  }

  messageHandler = async (event: MessageEvent) => {
    // 只处理当前 iframe 的消息
    if (event.source !== iframeWindow) return
    const pluginId = opts.pluginId()
    if (!pluginId) return

    // 插件对话框桥接（仅校验来源，不依赖 nonce）
    if (event.data?.type === 'plugin:esc') {
      // iframe 内 Esc 经桥转发到此：iframe 抢焦点后父级收不到 keydown，
      // 用宿主级 CustomEvent 通知所在上下文（命令面板内联插件 → 关闭插件页）。
      window.dispatchEvent(new CustomEvent('qd:plugin-esc'))
      return
    }
    if (event.data?.type === 'plugin:confirm') {
      const { id, message } = event.data
      try {
        const ok = await toast?.confirm?.(message || '')
        event.source?.postMessage({ type: 'plugin:confirm-result', id, ok }, '*')
      } catch {
        event.source?.postMessage({ type: 'plugin:confirm-result', id, ok: false }, '*')
      }
      return
    }
    if (event.data?.type === 'plugin:alert') {
      const { id, message } = event.data
      toast?.success?.(message || '')
      event.source?.postMessage({ type: 'plugin:alert-result', id }, '*')
      return
    }

    // 插件原生选文件：走宿主 PickFilePath（Wails Dialog），规避 iframe 沙箱
    // 与宿主窗口失焦问题；取消或失败回传 null
    if (event.data?.type === 'plugin:pickfile') {
      const { id, title, filter, pattern } = event.data
      try {
        const path = unwrap<string>(await PickFilePath(title || '', filter || '', pattern || ''))
        event.source?.postMessage({ type: 'plugin:pickfile-result', id, path: path || null }, '*')
      } catch {
        event.source?.postMessage({ type: 'plugin:pickfile-result', id, path: null }, '*')
      }
      return
    }

    // 插件原生选目录：走宿主 PickFolderPath（Wails Dialog 目录模式，CanChooseDirectories），
    // 与 qdPickFile 同源；规避插件自行 spawn PowerShell/AppleScript 的脆弱实现；取消/失败回传 null
    if (event.data?.type === 'plugin:pickfolder') {
      const { id, title } = event.data
      try {
        const path = unwrap<string>(await PickFolderPath(title || ''))
        event.source?.postMessage({ type: 'plugin:pickfolder-result', id, path: path || null }, '*')
      } catch {
        event.source?.postMessage({ type: 'plugin:pickfolder-result', id, path: null }, '*')
      }
      return
    }

    // 插件读取选中文件内容（配合 qdPickFile；文本/图片文本自动嗅探）
    if (event.data?.type === 'plugin:readfile') {
      const { id, path } = event.data
      try {
        const payload = unwrap<{ type: string; content: string }>(await ReadPickedFile(path || ''))
        event.source?.postMessage({ type: 'plugin:readfile-result', id, payload }, '*')
      } catch {
        event.source?.postMessage({ type: 'plugin:readfile-result', id, payload: null }, '*')
      }
      return
    }

    // 插件复制：走宿主 CopyText，规避 WebView2 中 navigator.clipboard 静默失败
    if (event.data?.type === 'plugin:copy') {
      const { id, text } = event.data
      try {
        await CopyText(text || '')
        event.source?.postMessage({ type: 'plugin:copy-result', id, ok: true }, '*')
      } catch {
        event.source?.postMessage({ type: 'plugin:copy-result', id, ok: false }, '*')
      }
      return
    }

    // 插件打印：WebView2 / Chromium 的 window.print() 只作用于顶层文档，
    // 插件在 iframe 里自己调，打印的是整个 QuickDock 应用（暗色外壳 + 纸面内容
    // 不在打印上下文里）—— 表现为「打印出来是一张白纸」。故由插件把打印用 HTML
    // 交给宿主，宿主在顶层文档渲染后打印（见 utils/printDocument.ts）。
    if (event.data?.type === 'plugin:print') {
      const { id, html, page } = event.data
      try {
        await printHtmlDocument(String(html || ''), { page: page ? String(page) : undefined })
        event.source?.postMessage({ type: 'plugin:print-result', id, ok: true }, '*')
      } catch (e) {
        event.source?.postMessage(
          { type: 'plugin:print-result', id, ok: false, error: getErrorMessage(e) },
          '*'
        )
      }
      return
    }

    // 插件通用宿主代发（qdHostCall / qdHttp）：iframe 内 fetch 被 CORS 拦死，
    // 网络与宿主能力一律经此转发，宿主侧走与 native / goja 相同的 Host Method 注册表。
    // ⚠️ pluginId 取自宿主侧 opts.pluginId()（当前打开的插件），绝不可从 payload 读取，
    //    否则插件可冒充其它插件调用 db.* 越权读写。
    if (event.data?.type === 'plugin:host') {
      const { id, method, params } = event.data
      try {
        const raw = await CallPluginHostMethod(pluginId, String(method || ''), JSON.stringify(params ?? {}))
        event.source?.postMessage({ type: 'plugin:host-result', id, data: unwrap(raw) }, '*')
      } catch (e) {
        event.source?.postMessage({ type: 'plugin:host-result', id, error: getErrorMessage(e) }, '*')
      }
      return
    }

    if (event.data?.type === 'plugin:execute') {
      const { id, command, input } = event.data

      // 拦截宿主 dialog 命令，直接在 frontend 调用 Wails Dialog API
      if (command === 'host.dialog.open') {
        try {
          const p = input || {}
          const multiple = !!p.multiple
          const filters = (p.filters || []).map((f: { name?: string; pattern?: string }) => ({
            DisplayName: f.name || f.pattern,
            Pattern: f.pattern || '*.*'
          }))
          const result = await Dialogs.OpenFile({
            Title: p.title || '选择文件',
            Filters: filters.length > 0 ? filters : undefined,
            AllowsMultipleSelection: multiple
          })
          if (multiple) {
            const paths = Array.isArray(result) ? result : (result ? [result] : [])
            iframePostMessage({
              type: 'plugin:result',
              id,
              data: { canceled: paths.length === 0, multiple: true, paths }
            })
          } else {
            const paths = typeof result === 'string' ? [result] : (result || [])
            iframePostMessage({
              type: 'plugin:result',
              id,
              data: paths.length > 0 ? { canceled: false, path: paths[0] } : { canceled: true, path: '' }
            })
          }
          return
        } catch (e) {
          iframePostMessage({
            type: 'plugin:result',
            id,
            data: { canceled: true, path: '' }
          })
          return
        }
      }

      if (command === 'host.dialog.save') {
        try {
          const p = input || {}
          const filters = (p.filters || []).map((f: { name?: string; pattern?: string }) => ({
            DisplayName: f.name || f.pattern,
            Pattern: f.pattern || '*.*'
          }))
          const result = await Dialogs.SaveFile({
            Title: p.title || '保存文件',
            Filename: p.defaultName || '',
            Filters: filters.length > 0 ? filters : undefined
          })
          iframePostMessage({
            type: 'plugin:result',
            id,
            data: result ? { canceled: false, path: result } : { canceled: true, path: '' }
          })
          return
        } catch (e) {
          iframePostMessage({
            type: 'plugin:result',
            id,
            data: { canceled: true, path: '' }
          })
          return
        }
      }

      try {
        const raw = await ExecutePluginCommand(pluginId, command, input || null)
        const result = unwrap(raw)
        const src = event.source
        if (src && typeof (src as { postMessage?: unknown }).postMessage === 'function') {
          iframePostMessage({ type: 'plugin:result', id, data: result })
        }
      } catch (e) {
        const src = event.source
        if (src && typeof (src as { postMessage?: unknown }).postMessage === 'function') {
          iframePostMessage({ type: 'plugin:result', id, error: getErrorMessage(e) })
        }
      }
    }
  }
  window.addEventListener('message', messageHandler)

  // AI 流式增量：Go 侧按 pluginId 广播（含 native/goja/web 三种插件），
  // 这里只转给当前插件的 iframe。
  // 为什么必须按 pluginId 过滤：事件是全局广播的，不过滤的话任何打开的插件窗口
  // 都能收到别的插件正在生成的模型输出——跨插件数据泄露。
  let offAIDelta: (() => void) | null = null
  offAIDelta = Events.On('plugin:ai-delta', (ev) => {
    const d = ev?.data ?? ev
    if (!d || !d.streamId) return
    if (d.pluginId !== opts.pluginId()) return
    iframePostMessage({ type: 'plugin:ai-delta', streamId: d.streamId, delta: d.delta })
  })

  // 宿主主题切换时，实时重发 theme 给插件 iframe（浅色/深色跟随）
  themeObserver = new MutationObserver(() => {
    iframePostMessage({ type: 'plugin:theme', data: themePayload() })
  })
  themeObserver.observe(document.documentElement, { attributes: true, attributeFilter: ['data-theme'] })

  // 材质开关是异步确定的（GetWindowBackdrop 返回后才加 .qd-backdrop），很可能晚于
  // iframe 的 onload —— 只在 onload 发一次，插件永远收不到 backdrop=true，
  // 表现就是「窗口有材质、插件页还是没有」。这里单独盯 class，只在真的翻转时补发一次，
  // 避免把缩放手柄/语言之类的其它 class 噪声也变成消息。
  let lastBackdrop = currentBackdrop()
  backdropObserver = new MutationObserver(() => {
    const on = currentBackdrop()
    if (on === lastBackdrop) return
    lastBackdrop = on
    iframePostMessage({ type: 'plugin:theme', data: themePayload() })
  })
  backdropObserver.observe(document.documentElement, { attributes: true, attributeFilter: ['class'] })

  // 切换界面语言时同步重发 locale：语言变更不产生 DOM 属性变化，
  // MutationObserver 感知不到，已打开的插件页（如 pdf-toolkit 的 onChange 重渲染）会停留在旧语言
  const stopLocaleWatch = watch(locale, () => {
    iframePostMessage({ type: 'plugin:theme', data: themePayload() })
  })

  function cleanup() {
    stopLocaleWatch()
    if (offAIDelta) {
      offAIDelta()
      offAIDelta = null
    }
    if (messageHandler) {
      window.removeEventListener('message', messageHandler)
      messageHandler = null
    }
    if (themeObserver) {
      themeObserver.disconnect()
      themeObserver = null
    }
    if (backdropObserver) {
      backdropObserver.disconnect()
      backdropObserver = null
    }
    iframeWindow = null
  }
  onUnmounted(cleanup)

  return { onLoad, currentThemeName, cleanup }
}

