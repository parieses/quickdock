// AI 消息区的富交互：代码块按钮、HTML 预览 / 内嵌渲染、右键复制为图片、划词复制。
//
// 这一组全是「消息区 v-html 真实 DOM 上的事件委托 + 浮层」，与对话状态机无关；
// 从 AIPage.vue 抽出后页面只留传参与渲染，事件与浮层状态都在这里。
import { onUnmounted, reactive, ref, watch } from 'vue'
import DOMPurify from 'dompurify'
import { useFloatMenu } from './useFloatMenu'
import { useThemeName } from './useThemeName'
import {
  handleMermaidToolbarClick, renderMermaidIn,
  setMermaidFolded, setMermaidSourceMode,
  type MermaidLabels,
} from '../utils/mermaidMarkdown'
import { sortTableByColumn } from '../utils/tableEnhance'
import {
  copyElementAsImage, downloadBlob, resolveBackground,
  serializeSvgElement, svgToPngBlob,
} from '../utils/elementImage'
import type { ToastAPI } from '../types'

export interface AiRichInteractionsDeps {
  t: (key: string, named?: Record<string, unknown>) => string
  toast: ToastAPI
  copy: (text: string) => Promise<void> | void
  mermaidLabels: () => MermaidLabels
  /** 消息滚动容器（选区判定只在消息区内生效） */
  getMsgArea: () => HTMLElement | null
  /** 点击回复里的本地图片路径：在右侧面板打开图片标签 */
  openImagePath: (path: string) => void
}

export function useAiRichInteractions(deps: AiRichInteractionsDeps) {
  const { t, toast, copy, mermaidLabels, getMsgArea, openImagePath } = deps

  // 复制反馈的 1.2s 计时与 mouseup 后的选区检测都可能在组件卸载后才到点；
  // 统一登记，卸载时清掉，避免回调摸到已卸载的浮层 / 已移除的按钮。
  const timers = new Set<ReturnType<typeof setTimeout>>()
  function later(fn: () => void, ms: number) {
    const id = setTimeout(() => {
      timers.delete(id)
      fn()
    }, ms)
    timers.add(id)
  }
  onUnmounted(() => {
    for (const id of timers) clearTimeout(id)
    timers.clear()
  })


// —— 代码块按钮（复制 / html 预览）——
// 按钮在 v-html 里（DOMPurify 放行 button），无法直接绑 Vue 事件，
// 故在消息区做事件委托。
function onMsgClick(e: MouseEvent) {
  const target = e.target as HTMLElement | null
  if (!target) return

  // 流程图工具栏：看源码 / 折叠。状态挂在容器属性上（见 utils/mermaidMarkdown.ts），
  // 这里只做事件委托，真正的翻转逻辑与按钮文案都在 utils 里。
  if (handleMermaidToolbarClick(target, mermaidLabels())) return
  // 渲染失败的提示框：点一下重试。失败态记在容器属性上（同源码不重复尝试），
  // 而 AI 页在 KeepAlive 里 DOM 不会重建，不给这个入口就只能刷新整个应用。
  const mmErr = target.closest?.('.md-mermaid-err') as HTMLElement | null
  if (mmErr) {
    const wrap = mmErr.closest('.md-mermaid') as HTMLElement | null
    if (wrap) {
      delete wrap.dataset.mermaidFailed
      renderMermaidIn(wrap)
    }
    return
  }
  // 本地图片路径：点开在右侧面板预览（相对路径按会话 cwd 解析）
  const imgPath = target.closest?.('[data-img-path]') as HTMLElement | null
  if (imgPath?.dataset.imgPath) {
    openImagePath(imgPath.dataset.imgPath)
    return
  }
  // 表格表头点击排序（v-html 真实 DOM，原生事件委托）
  const th = target.closest?.('.md-th-sortable') as HTMLElement | null
  if (th) { sortTableByColumn(th); return }

  // html 代码块的「预览」：取源码塞进沙箱 iframe（见模板里的 ai-html-preview）
  const runBtn = target.closest?.('[data-md-run]') as HTMLElement | null
  if (runBtn) {
    const code = runBtn.closest('.md-code')?.querySelector('code')?.textContent ?? ''
    if (code.trim()) {
      // 没有 <!doctype> / <html> 的片段也当成整页渲染：浏览器本来就会补全
      openHtmlPreview(code)
    }
    return
  }
  // 内联 SVG 点击放大到全屏预览：680px 宽的流程图字太小，看细节得铺开。
  // 有文本选区时不触发，免得拖选文字想复制却弹出遮罩。
  const svgFig = target.closest?.('.md-svg-figure') as HTMLElement | null
  if (svgFig && !window.getSelection()?.toString().trim()) {
    const src = svgFig.dataset.svgSrc
    if (src) openHtmlPreview(src)
    return
  }
  // 「内嵌渲染」：把 html / svg 组件直接画在消息里（可再点收起）。
  // 历史消息走 toggle；流式期间的块每帧都在重建，插进去的 iframe 下一帧就被
  // v-html 抹掉——那种情况直接给全屏预览，看到的总是同一个东西。
  const embedBtn = target.closest?.('[data-md-embed]') as HTMLElement | null
  if (embedBtn) {
    const src = embedBtn.closest('.md-code')?.querySelector('code')?.textContent ?? ''
    if (!src.trim()) return
    if (embedBtn.closest('.ai-msg')) toggleHtmlEmbed(embedBtn, src)
    else openHtmlPreview(src)
    return
  }

  const btn = target.closest?.('[data-md-copy]') as HTMLElement | null
  if (!btn) return
  const wrap = btn.closest?.('.md-code') as HTMLElement | null
  const code = wrap?.querySelector('code')?.textContent ?? ''
  if (!code) return
  void copy(code)
  // 按钮短暂显示「已复制」反馈
  btn.classList.add('copied')
  btn.setAttribute('aria-label', t('copied'))
  later(() => {
    btn.classList.remove('copied')
    btn.setAttribute('aria-label', t('copyCode'))
  }, 1200)
}

// —— HTML 预览（沙箱 iframe，全屏遮罩）——
// sandbox 里绝对不能带 allow-same-origin：那样 iframe 与宿主同源，
// 里面的脚本就能拿到 QuickDock 的 window 与 Wails 运行时。允许 scripts /
// modals（示例页常用 alert）/ forms 就够了，opaque origin 下它连相对路径都取不到。
const htmlPreview = ref('')
// 模型给的原文：全屏预览的 srcdoc 要带主题（见 withEmbedTheme），切主题时得
// 从原文重拼，否则会把注入的 <style> 一层层叠上去。
const htmlPreviewRaw = ref('')

function openHtmlPreview(src: string) {
  // 没有 <!doctype> / <html> 的片段也当成整页渲染：浏览器本来就会补全
  htmlPreviewRaw.value = src
  htmlPreview.value = withEmbedTheme(src)
}

function closeHtmlPreview() {
  htmlPreview.value = ''
  htmlPreviewRaw.value = ''
}

// —— 内嵌页面的主题 ——
//
// iframe 是 opaque origin 的独立文档（sandbox 里故意不给 allow-same-origin），既读不到
// 宿主的 CSS 变量，也拿不到任何样式。而模型写的 html 里颜色是字面值——深色主题下
// 一张 `background:#fff` 的页面铺在消息区里就是一块刺眼的白板。
//
// 所以主题只能由宿主「注入」：拼 srcdoc 时把当前主题的关键色以 `--qd-*` 形式前置一段
// <style>，并让技能文档要求模型一律用这些变量写样式（见
// services/ai/builtin_skills/visualization/SKILL.md 的 html 段）。
// 切换主题时按原始源码重拼一次 srcdoc，内嵌页跟着变。
function embedThemeStyle(): string {
  // 只从宿主真实计算样式取 token 值：不再写死成对的深/浅色兜底（R4），
  // style.css 两套主题已保证每个变量都有定义。
  const v = (n: string) => getComputedStyle(document.documentElement).getPropertyValue(n).trim()
  const dark = document.documentElement.getAttribute('data-theme') !== 'light'
  return (
    '<style>:root{' +
    `color-scheme:${dark ? 'dark' : 'light'};` +
    `--qd-bg:${v('--color-bg-primary')};` +
    `--qd-card:${v('--color-bg-secondary')};` +
    `--qd-raised:${v('--color-bg-tertiary')};` +
    `--qd-text:${v('--color-text-primary')};` +
    `--qd-sub:${v('--color-text-secondary')};` +
    `--qd-muted:${v('--color-text-muted')};` +
    `--qd-line:${v('--color-border')};` +
    `--qd-accent:${v('--color-accent')};` +
    `--qd-success:${v('--color-success')};` +
    `--qd-warning:${v('--color-warning')};` +
    `--qd-danger:${v('--color-danger')};` +
    '}' +
    // 页面垫底：这段插在 </head> 之前，即排在模型自己的 <style> 之后，同特异性
    // （body = 0,0,1）时后者胜——模型昨天写的 `body{background:#fff}` 也会被扳回来。
    // 模型用 class / 内联 style 写死的分支救不了，那些只能靠技能文档要求用变量。
    'html,body{background:var(--qd-bg);color:var(--qd-text);}' +
    '</style>'
  )
}

/** 把主题样式塞进文档，且**不能破坏 DOCTYPE**（跑到 doctype 前面会触发怪异模式） */
function withEmbedTheme(src: string): string {
  const style = embedThemeStyle()
  const headEnd = src.search(/<\/head\s*>/i)
  if (headEnd >= 0) return src.slice(0, headEnd) + style + src.slice(headEnd)
  const doctype = /^\s*<!doctype[^>]*>/i.exec(src)
  if (doctype) return src.slice(0, doctype[0].length) + style + src.slice(doctype[0].length)
  // 裸 SVG 没有 body 布局：不给宽度会按默认 300x150 缩成一小块，
  // 全屏预览里照样看不清。铺满 iframe 宽度、高度自适应、溢出可滚。
  const svgStyle = isSvgSnippet(src)
    ? '<style>html,body{margin:0;padding:12px;}svg{display:block;width:100%;height:auto;max-width:none;}</style>'
    : ''
  return style + svgStyle + src
}

/** 主题切换后让已铺开的内嵌页与全屏预览重新取色（srcdoc 换了才重载） */
function refreshEmbedTheme() {
  for (const f of Array.from(document.querySelectorAll<HTMLIFrameElement>('.md-embed-frame'))) {
    const src = f.dataset.embedSrc
    if (src) f.setAttribute('srcdoc', withEmbedTheme(src))
  }
  if (htmlPreviewRaw.value) htmlPreview.value = withEmbedTheme(htmlPreviewRaw.value)
}

// 主题名是响应式的（useThemeName 自己挂 MutationObserver），这里只跟着重拼 iframe。
// 重载会丢内嵌页里的交互状态，但切主题是低频动作，换来的是不再有半白半黑的页面。
watch(useThemeName(), () => refreshEmbedTheme())

// —— 内嵌渲染（画中画 iframe）——
//
// 直接 DOM 插入而不是响应式状态：内嵌框挂在 v-html 块的后面，走响应式就得让
// 「哪个块展开了」进入渲染依赖，长会话每开一个内嵌框都会把 v-memo 打穿。
// 与 flashMsg 同一取舍——展开状态是临时的，重渲染（切语言、统计到账）丢了
// 就收起，按钮还在，再点一次就好。srcdoc 走 attribute 赋值，浏览器自己转义。
function toggleHtmlEmbed(btn: HTMLElement, src: string) {
  const code = btn.closest('.md-code') as HTMLElement | null
  if (!code) return
  const existing = code.querySelector<HTMLElement>(':scope > .md-svg-figure')
    || (code.nextElementSibling?.classList.contains('md-embed-frame') ? code.nextElementSibling : null)
  if (existing) {
    existing.remove()
    btn.classList.remove('is-open')
    delete code.dataset.embedShown
    // 用户主动收起的块不再自动铺开：自动渲染只能是「省一次点击」，
    // 不能变成「收不掉的弹窗」。
    code.dataset.embedClosed = '1'
    return
  }
  // 纯 SVG 直接内联：自适应高度、直接继承宿主主题变量，不受 480px 固定高 iframe 裁切。
  // 整页 HTML 仍走沙箱 iframe（无 allow-same-origin），净化只放行 SVG 标签与属性。
  const isSvg = isSvgSnippet(src)
  const box: HTMLElement = isSvg ? document.createElement('div') : document.createElement('iframe')
  box.className = isSvg ? 'md-svg-figure' : 'md-embed-frame'
  if (isSvg) {
    box.innerHTML = DOMPurify.sanitize(src, { USE_PROFILES: { svg: true, svgFilters: true } })
    // 原文留在 dataset：内联图右键「复制源码」要用，v-html 重建时随 autoEmbed 重写
    box.dataset.svgSrc = src
  } else {
    const frame = box as HTMLIFrameElement
    frame.setAttribute('sandbox', 'allow-scripts allow-modals allow-forms')
    frame.setAttribute('srcdoc', withEmbedTheme(src))
    // 原文留在 dataset 上：切主题要用它重拼，不能拿带 <style> 的 srcdoc 再拼一次
    frame.dataset.embedSrc = src
  }
  box.setAttribute('title', t('aiEmbedRender'))
  // 纯 SVG 挂进 .md-code 内部，与顶栏共用同一个卡片，不再分成两个分离的块
  if (isSvg) code.appendChild(box)
  else code.after(box)
  btn.classList.add('is-open')
  // 铺开以后源码默认收起（CSS 里按这个属性隐藏 <pre>）：一个整页 html 动辄
  // 两百行，图在上面、源码在下面刷屏，等于没有渲染。点按钮收起后源码原样回来。
  code.dataset.embedShown = '1'
}

// —— html / svg 代码块自动内嵌渲染 ——
//
// 模型的「可视化」交付物本身就是一张画好的图（整页 html 或一段 svg），
// 再让用户点一次按钮等于把成品藏在代码块里。所以回答一落定就自动铺开。
//
// 只认「像整页/整图」的块（见 looksLikeWidget）：三五行示例代码铺成 480px
// 的空框只是挡路。流式期间的块每帧被 v-html 重建，插进去的 iframe 下一帧就
// 没了，所以跳过——这一轮结束时会再扫一次。
function isSvgSnippet(src: string): boolean {
  return /^\s*(?:<\?xml[^>]*>\s*)?(?:<!--[\s\S]*?-->\s*)*<svg\b/i.test(src)
}

function looksLikeWidget(src: string): boolean {
  // 纯 SVG 是成品图，短到 100 字符也值得铺开；整页 html 仍沿用 300 字符门槛，
  // 免得三五行示例代码铺成 480px 空框
  if (src.length < (isSvgSnippet(src) ? 100 : 300)) return false
  return /<(?:!doctype|html|body|svg|style)\b/i.test(src)
}

function autoEmbedWidgets(root: HTMLElement | null) {
  if (!root) return
  for (const code of Array.from(root.querySelectorAll<HTMLElement>('.md-code'))) {
    if (code.dataset.embedShown === '1' || code.dataset.embedClosed === '1') continue
    const btn = code.querySelector<HTMLElement>('[data-md-embed]')
    if (!btn) continue
    const msg = code.closest('.ai-msg')
    if (!msg || msg.classList.contains('streaming')) continue
    const src = code.querySelector('code')?.textContent ?? ''
    if (!looksLikeWidget(src)) continue
    toggleHtmlEmbed(btn, src)
  }
}

// —— 右键：把流程图 / 公式复制成图片 ——
// 原生右键菜单只能「复制」成文本（复制到的是 LaTeX 源码或 SVG 标签），
// 而这类内容的去向通常是文档或聊天框——那里需要一张图。
interface CtxTarget {
  el: HTMLElement
  kind: 'mermaid' | 'math' | 'code' | 'svg'
}
const ctxTarget = ref<CtxTarget | null>(null)
const ctxMenu = useFloatMenu({ placement: 'right-start', offset: 4 })

function onMsgContextMenu(e: MouseEvent) {
  const target = e.target as HTMLElement | null
  if (!target) return
  // 只认已经画出来的图和公式：未渲染的 mermaid 只是一段源码，走原生菜单更合适
  const mmd = target.closest('.md-mermaid[data-mermaid-done="1"]') as HTMLElement | null
  const math = mmd ? null : (target.closest('.md-math') as HTMLElement | null)
  // 内联 SVG（.md-svg-figure）嵌在 .md-code 内，须先于代码块识别
  const svg = mmd || math ? null : (target.closest('.md-svg-figure') as HTMLElement | null)
  // 普通代码块（.md-code）：右键也能「复制为图片」，与图/公式体验统一
  const code = mmd || math || svg ? null : (target.closest('.md-code') as HTMLElement | null)
  const el = mmd || math || svg || code
  if (!el) return
  // 折叠状态的图尺寸是 0（内容 display:none），转图会得到空图 —— 先展开再弹菜单。
  // 右键本身就意味着「我要对这张图做点什么」，展开是符合预期的，也不留后遗症。
  if (mmd?.hasAttribute('data-mermaid-folded')) setMermaidFolded(mmd, false, mermaidLabels())
  // 源码视图下 SVG 也是 display:none，「复制为图片」会截到代码块而不是图。
  // 与折叠态同样处理：右键即代表要对图操作，自动切到图形视图。
  if (mmd?.hasAttribute('data-mermaid-src')) setMermaidSourceMode(mmd, false, mermaidLabels())
  e.preventDefault()
  ctxTarget.value = { el, kind: mmd ? 'mermaid' : math ? 'math' : svg ? 'svg' : 'code' }
  ctxMenu.showAt(e.clientX, e.clientY)
}

function closeCtxMenu() {
  ctxMenu.hide()
  ctxTarget.value = null
}

async function ctxCopyImage() {
  const t0 = ctxTarget.value
  closeCtxMenu()
  if (!t0) return
  try {
    const ok = await copyElementAsImage(t0.el)
    if (ok) toast.success(t('aiCopyImageOk'))
    else toast.error(t('aiCopyImageFail'))
  } catch {
    toast.error(t('aiCopyImageFail'))
  }
}

function ctxCopySource() {
  const t0 = ctxTarget.value
  closeCtxMenu()
  if (!t0) return
  let code = ''
  if (t0.kind === 'math') {
    // 公式源码存在渲染外层 span 的 data-tex（见 utils/mathMarkdown.ts renderMath）
    code = t0.el.dataset.tex || ''
  } else if (t0.kind === 'svg') {
    code = t0.el.dataset.svgSrc || ''
  } else {
    // 渲染成功后 DOM 里只剩 SVG，源码在 data-mermaid-code 上（见 utils/mermaidMarkdown.ts）
    code = t0.el.dataset.mermaidCode || t0.el.querySelector('.md-mermaid-src code')?.textContent || ''
  }
  if (code) void copy(code)
}

async function ctxDownloadSvg() {
  const t0 = ctxTarget.value
  closeCtxMenu()
  if (!t0) return
  const svg = t0.el.querySelector(t0.kind === 'svg' ? 'svg' : '.md-mermaid-svg svg') as SVGSVGElement | null
  const xml = svg ? serializeSvgElement(svg) : ''
  if (!xml) { toast.error(t('aiDownloadFail')); return }
  downloadBlob(new Blob([xml], { type: 'image/svg+xml;charset=utf-8' }), 'diagram.svg')
  toast.success(t('aiDownloadOk', { name: 'diagram.svg' }))
}

async function ctxDownloadPng() {
  const t0 = ctxTarget.value
  closeCtxMenu()
  if (!t0) return
  const svg = t0.el.querySelector(t0.kind === 'svg' ? 'svg' : '.md-mermaid-svg svg') as SVGSVGElement | null
  if (!svg) { toast.error(t('aiDownloadFail')); return }
  const blob = await svgToPngBlob(svg, resolveBackground(t0.el))
  if (blob) {
    downloadBlob(blob, 'diagram.png')
    toast.success(t('aiDownloadOk', { name: 'diagram.png' }))
  } else {
    toast.error(t('aiDownloadFail'))
  }
}

// —— 划词（选择文本）复制 ——
const selPop = reactive({ text: '' })
// floating-ui：跟随选区矩形，选区上方显示，放不下自动翻到下方，靠边自动内收
const selCtx = useFloatMenu({ placement: 'top', offset: 8 })

function hideSelPop() {
  selCtx.hide()
  selPop.text = ''
}

function checkSelection() {
  const sel = window.getSelection()
  if (!sel || sel.isCollapsed || sel.rangeCount === 0) { hideSelPop(); return }
  const text = sel.toString().trim()
  if (!text) { hideSelPop(); return }
  const range = sel.getRangeAt(0)
  const container = getMsgArea()
  if (!container || !container.contains(range.commonAncestorContainer)) { hideSelPop(); return }
  selPop.text = text
  selCtx.showRect(range.getBoundingClientRect())
}

function onMsgMouseUp() {
  // mouseup 时选区尚未定稿，推到下一轮任务再判。
  later(checkSelection, 0)
}

async function copySelection() {
  const text = selPop.text
  hideSelPop()
  const sel = window.getSelection()
  if (sel) sel.removeAllRanges()
  await copy(text)
}


function onDocMouseDown(e: MouseEvent) {
  // 这个监听挂在 document 的捕获阶段（见 onMounted），会先于目标元素执行：
  // 菜单上的 @mousedown.stop 只挡冒泡，挡不住这里。所以必须自己判断命中区域，
  // 否则点菜单项时 closeCtxMenu() 先把菜单卸载，click 就派发不到了。
  const target = e.target as Node | null
  const menu = document.querySelector('.ai-ctx')
  const inMenu = !!(menu && target && menu.contains(target))
  const pop = document.querySelector('.ai-sel-copy')
  const inPop = !!(pop && target && pop.contains(target))
  if (ctxTarget.value && !inMenu) closeCtxMenu()
  if (!inPop) hideSelPop()
}

  return {
    htmlPreview, htmlPreviewRaw, ctxTarget, ctxMenu, selPop, selCtx,
    openHtmlPreview, closeHtmlPreview, closeCtxMenu,
    onMsgClick, onMsgContextMenu, onMsgMouseUp, onDocMouseDown,
    copySelection, ctxCopyImage, ctxCopySource, ctxDownloadSvg, ctxDownloadPng,
    autoEmbedWidgets, toggleHtmlEmbed,
  }
}
