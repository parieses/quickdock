/**
 * Markdown 里的 Mermaid 图渲染。
 *
 * 为什么不能用「同步 marked renderer 直接出 HTML」：Mermaid 只有异步 API
 * （`mermaid.render()` 返回 Promise），而整条渲染链路（marked → DOMPurify → v-html）
 * 是同步的。因此这里采用两段式：
 *
 *   1. 同步阶段（marked 的 code renderer）只吐一个占位块，里面是源码 `<pre>`；
 *   2. 渲染阶段（DOM 已经挂上之后）扫描占位块，异步渲染成 SVG 替换进去。
 *
 * 三条硬约束：
 *
 * 1. 流式期间每帧都会失败。回答逐字到达，`graph TD\nA[开` 这种半截定义必然解析失败。
 *    失败时保留源码（占位块本来就是源码），只在前面加一行提示，绝不抛错、绝不显示红框错误图
 *    （`suppressErrorRendering` 关掉 Mermaid 自己往 body 里塞错误图的默认行为）。
 *
 * 2. 同一容器不能重复渲染。流式期间会反复扫描；用 `data-mermaid-done` 标记已完成，
 *    用 `data-mermaid-failed`（源码哈希）记住「这段源码已经失败过」，避免每帧重试。
 *    源码变化时 v-html 会重建这些节点，标记自然消失 → 自动重试，无需额外失效逻辑。
 *
 * 3. 主题跟随应用。SVG 里的颜色是渲染时定死的，CSS 变量进不去。所以每次渲染前把
 *    当前主题的 CSS 变量值读出来喂给 Mermaid 的 `themeVariables`（base 主题），并在
 *    `data-theme` 变化时把已渲染的图按保存的源码重画一遍。
 *
 * 首次加载 Mermaid 走动态 import：它体积大（含多种图的解析器），只有回答里真的出现了
 * ```mermaid 才值得付这笔下载。vite.config.ts 的 optimizeDeps.include 必须列出 mermaid，
 * 否则运行时发现新依赖会触发二次预构建（本项目的已知坑，见该文件里的说明）。
 */

/** 围栏语言标注命中这些时按图渲染（`mmd` 是 Mermaid 圈的常用缩写） */
const MERMAID_FENCE_LANGS = new Set(['mermaid', 'mmd'])

/** 待渲染容器的选择器：没标 done 的都算没画出来 */
const PENDING_SELECTOR = '.md-mermaid:not([data-mermaid-done])'

export function isMermaidFenceLang(lang: string): boolean {
  return MERMAID_FENCE_LANGS.has(String(lang || '').trim().toLowerCase())
}

function escapeHtml(s: string): string {
  return String(s ?? '')
    .replace(/&/g, '&amp;')
    .replace(/</g, '&lt;')
    .replace(/>/g, '&gt;')
    .replace(/"/g, '&quot;')
    .replace(/'/g, '&#39;')
}

/** djb2。只需要「同源码 → 同值」，不需要抗碰撞 */
function hash(s: string): string {
  let h = 5381
  for (let i = 0; i < s.length; i++) h = ((h << 5) + h + s.charCodeAt(i)) | 0
  return (h >>> 0).toString(36)
}

/** 源码块的统一形态：占位时是内容，绘图失败时是降级产物，平时藏在图形区后面 */
function sourceHtml(code: string): string {
  return `<pre class="md-mermaid-src"><code>${escapeHtml(code)}</code></pre>`
}

/**
 * 工具栏按钮的文案。
 *
 * utils 层拿不到 i18n 的 `t()`（这里是纯函数，不该依赖组件上下文），所以文案必须由调用方传。
 * `source` / `diagram` / `fold` / `expand` 描述的都是点下去会发生什么，与代码块的
 * 「复制代码」保持同一种语义 —— 按钮说动作，不说当前状态。
 */
export interface MermaidLabels {
  /** 渲染失败的提示（图本身画不出来：语法错、图表类型不支持） */
  error: string
  /** 图库没加载上的提示（与 error 分开：这种会自动重试，不是图有问题） */
  loadError?: string
  /** 失败框的 title：点一下重新渲染 */
  retry?: string
  /** 当前在看图 → 按钮「查看源码」 */
  source: string
  /** 当前在看源码 → 按钮「查看图」 */
  diagram: string
  fold: string
  expand: string
  /** 放大 / 缩小（百分比按钮点一下就是回到这里写的大小） */
  zoomIn: string
  zoomOut: string
  zoomReset: string
}

/** 图标都放两个，靠容器属性切换显示（JS 只改属性，不改 DOM 结构） */
const ICONS = {
  code:
    `<svg class="md-mermaid-i-code" viewbox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round">` +
    `<polyline points="16 18 22 12 16 6"></polyline><polyline points="8 6 2 12 8 18"></polyline></svg>`,
  eye:
    `<svg class="md-mermaid-i-eye" viewbox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round">` +
    `<path d="M2 12s3.6-7 10-7 10 7 10 7-3.6 7-10 7-10-7-10-7z"></path><circle cx="12" cy="12" r="3"></circle></svg>`,
  up:
    `<svg class="md-mermaid-i-up" viewbox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round">` +
    `<polyline points="18 15 12 9 6 15"></polyline></svg>`,
  down:
    `<svg class="md-mermaid-i-down" viewbox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round">` +
    `<polyline points="6 9 12 15 18 9"></polyline></svg>`,
  zoomIn:
    `<svg viewbox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round">` +
    `<circle cx="11" cy="11" r="7"></circle><line x1="20" y1="20" x2="16.2" y2="16.2"></line>` +
    `<line x1="7.5" y1="11" x2="14.5" y2="11"></line><line x1="11" y1="7.5" x2="11" y2="14.5"></line></svg>`,
  zoomOut:
    `<svg viewbox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round">` +
    `<circle cx="11" cy="11" r="7"></circle><line x1="20" y1="20" x2="16.2" y2="16.2"></line>` +
    `<line x1="7.5" y1="11" x2="14.5" y2="11"></line></svg>`,
}

/**
 * 生成占位块（工具栏 + 源码 + 空的图形区）。
 *
 * 为什么一开始就把工具栏和源码都写进 DOM：
 *
 * - 源码不能丢。图渲染成功后 DOM 里只剩 SVG，「看源码」「切换主题重画」都得再找回来。
 *   留着 `<pre>` 用 CSS 隐藏，切换是零成本的，也省掉一份 `data-mermaid-code` 拷贝。
 * - 工具栏不能被 `innerHTML` 冲掉。所以 `draw()` 只替换 `.md-mermaid-svg` 的内容，
 *   折叠 / 看源码这些状态都挂在容器属性上，主题切换重画也不会丢。
 */
export function mermaidPlaceholder(code: string, labels: MermaidLabels): string {
  const txt = String(code ?? '').replace(/\n$/, '')
  const add = (v: string) => escapeHtml(v)
  return (
    `<div class="md-mermaid" data-mermaid="1" data-mermaid-src="1" data-mermaid-err="${add(labels.error)}" data-mermaid-load-err="${add(labels.loadError || labels.error)}" data-mermaid-retry="${add(labels.retry || '')}"` +
      ` data-mermaid-label-src="${add(labels.source)}" data-mermaid-label-diagram="${add(labels.diagram)}"` +
      ` data-mermaid-label-fold="${add(labels.fold)}" data-mermaid-label-expand="${add(labels.expand)}">` +
      `<div class="md-mermaid-bar">` +
        `<span class="md-mermaid-lang">mermaid</span>` +
        `<span class="md-mermaid-acts">` +
          // 缩放整组只在「图画出来了」时才露出来（见 AiMessageList 的样式）：
          // 占位 / 失败 / 源码视图里都没有 SVG，按钮留着点了不会有任何变化。
          `<span class="md-mermaid-zoom-group">` +
            `<button type="button" class="md-mermaid-act" data-mermaid-act="zoom-in" title="${add(labels.zoomIn)}" aria-label="${add(labels.zoomIn)}">` +
              ICONS.zoomIn +
            `</button>` +
            `<button type="button" class="md-mermaid-act" data-mermaid-act="zoom-out" title="${add(labels.zoomOut)}" aria-label="${add(labels.zoomOut)}">` +
              ICONS.zoomOut +
            `</button>` +
            // 百分比兼「恢复原始大小」：只在缩放后出现，平时不占位
            `<button type="button" class="md-mermaid-zoom-lv" data-mermaid-act="zoom-reset" title="${add(labels.zoomReset)}" aria-label="${add(labels.zoomReset)}">100%</button>` +
            `<span class="md-mermaid-sep" aria-hidden="true"></span>` +
          `</span>` +
          `<button type="button" class="md-mermaid-act" data-mermaid-act="src" title="${add(labels.diagram)}" aria-label="${add(labels.diagram)}">` +
            ICONS.code + ICONS.eye +
          `</button>` +
          `<button type="button" class="md-mermaid-act" data-mermaid-act="fold" title="${add(labels.fold)}" aria-label="${add(labels.fold)}">` +
            ICONS.up + ICONS.down +
          `</button>` +
        `</span>` +
      `</div>` +
      `<div class="md-mermaid-body">` +
        sourceHtml(txt) +
        `<div class="md-mermaid-svg"></div>` +
      `</div>` +
    `</div>`
  )
}

/**
 * 把一块容器切到「看源码 / 看图」。
 *
 * 状态就存在容器的 `data-mermaid-src` 属性上 —— 不改 DOM 结构，所以不必重渲染，
 * v-html 重建之前一直有效；也便于 CSS 用一条选择器接管显示。
 */
/** 按钮文案的来源：优先用调用方传的（能跟着切语言），没传就退回占位块上存的那份 */
function labelOf(el: HTMLElement, which: 'src' | 'diagram' | 'fold' | 'expand', labels?: MermaidLabels): string {
  if (labels) {
    if (which === 'src') return labels.source
    if (which === 'diagram') return labels.diagram
    if (which === 'fold') return labels.fold
    return labels.expand
  }
  const d = el.dataset
  if (which === 'src') return d.mermaidLabelSrc || ''
  if (which === 'diagram') return d.mermaidLabelDiagram || ''
  if (which === 'fold') return d.mermaidLabelFold || ''
  return d.mermaidLabelExpand || ''
}

export function setMermaidSourceMode(el: HTMLElement, on: boolean, labels?: MermaidLabels): void {
  if (on) el.setAttribute('data-mermaid-src', '1')
  else el.removeAttribute('data-mermaid-src')
  // 切回图形视图：此时才量得到「装不装得下」，抓手状态得补一次
  // （藏起来的时候 clientWidth 是 0，量出来永远是「不溢出」）。
  if (!on) refreshMermaidPanState(el)
  const btn = el.querySelector<HTMLElement>('[data-mermaid-act="src"]')
  // on=true 进入源码视图 → 按钮下一步动作是「查看图」（labels.diagram）；
  // on=false 回到图形视图 → 按钮下一步动作是「查看源码」（labels.source）。
  const label = on ? labelOf(el, 'diagram', labels) : labelOf(el, 'src', labels)
  if (!btn || !label) return
  btn.setAttribute('title', label)
  btn.setAttribute('aria-label', label)
}

/**
 * 折叠 / 展开图形区。
 *
 * 一个刻意的联动：折叠状态下点「看源码」会先展开（见 handleMermaidToolbarClick），
 * 否则点了整块没有任何变化，用户会以为按钮坏了。
 */
export function setMermaidFolded(el: HTMLElement, folded: boolean, labels?: MermaidLabels): void {
  if (folded) el.setAttribute('data-mermaid-folded', '1')
  else el.removeAttribute('data-mermaid-folded')
  // 同 setMermaidSourceMode：展开之后才量得到真实尺寸
  if (!folded) refreshMermaidPanState(el)
  const btn = el.querySelector<HTMLElement>('[data-mermaid-act="fold"]')
  const label = folded ? labelOf(el, 'expand', labels) : labelOf(el, 'fold', labels)
  if (!btn || !label) return
  btn.setAttribute('title', label)
  btn.setAttribute('aria-label', label)
}

/**
 * 工具栏点击（事件委托的落点）。返回 true 表示这次点击已经被处理，调用方不用再判断。
 *
 * 之所以放在 utils 而不是留在组件里：这段判断有两个容易写错的细节（点「看源码」前
 * 要先展开、icon 与文案要跟着状态翻），组件太大进不了单测，抽出来至少能在
 * 预览页里跑真实点击路径。
 */
export function handleMermaidToolbarClick(target: HTMLElement | null, labels: MermaidLabels): boolean {
  const btn = target?.closest?.('[data-mermaid-act]') as HTMLElement | null
  if (!btn) return false
  const wrap = btn.closest('.md-mermaid') as HTMLElement | null
  if (!wrap) return false
  const act = btn.dataset.mermaidAct
  if (act === 'src') {
    const showingSrc = wrap.hasAttribute('data-mermaid-src')
    // 先展开再切源码：折叠着的时候点这个按钮，两件事都得发生，否则没有任何可见变化
    if (!showingSrc) setMermaidFolded(wrap, false, labels)
    setMermaidSourceMode(wrap, !showingSrc, labels)
    // 记一笔「是用户自己要看的源码」：主题切换会重画，重画不该把人从源码视图里踢出去
    if (showingSrc) delete wrap.dataset.mermaidSrcManual
    else wrap.dataset.mermaidSrcManual = '1'
  } else if (act === 'zoom-in' || act === 'zoom-out') {
    stepMermaidZoom(wrap, act === 'zoom-in' ? 1 : -1)
  } else if (act === 'zoom-reset') {
    setMermaidZoom(wrap, 1)
  } else {
    setMermaidFolded(wrap, !wrap.hasAttribute('data-mermaid-folded'), labels)
  }
  return true
}

/**
 * 缩放档位。
 *
 * 为什么不用「每次乘 1.2」：连点几次之后宽度会落到 137% 这种数上，用户看不出
 * 现在到底多大，想回到原样也只能瞎点。档位是离散的整数比，200% 就是两倍宽，
 * 每一档都好认，点到头也停得住（不会一路缩到看不见）。
 */
const ZOOM_STEPS = [0.5, 0.67, 0.8, 1, 1.25, 1.5, 1.75, 2, 2.5, 3]

const ZOOM_MIN = ZOOM_STEPS[0]
const ZOOM_MAX = ZOOM_STEPS[ZOOM_STEPS.length - 1]

/**
 * 图的原生宽度：Mermaid 把「不缩水的尺寸」写在 `style="max-width: 1463.5px"` 上，
 * 没有 style 时退到 viewBox。拿不到就返回 0，调用方按「量多少算多少」处理。
 */
function naturalWidthOf(svg: SVGSVGElement): number {
  const m = /max-width:\s*([\d.]+)px/i.exec(svg.getAttribute('style') || '')
  if (m) return Number(m[1])
  const w = Number((svg.getAttribute('viewBox') || '').split(/[\s,]+/)[2])
  return Number.isFinite(w) && w > 0 ? w : 0
}

/**
 * 把图钉在原生宽度上，**不按容器等比缩小**。
 *
 * 为什么不做 `max-width: 100%` 的「自适应」：节点一多，Mermaid 横向铺得很开
 * （一张 30 节点的登录流程图原生 1463px），塞进 700px 的回答列就等于把 13px 的字
 * 压到 6px —— 整张图变成一排看不懂的细线，比装不下更糟。宁可横向滚动、
 * 让用户用缩放按钮自己调，也不牺牲字号。
 */
export function applyMermaidNaturalWidth(el: HTMLElement): void {
  const svg = el.querySelector<SVGSVGElement>('.md-mermaid-svg svg')
  if (!svg) return
  const nat = naturalWidthOf(svg)
  if (!nat) return
  el.dataset.mermaidBaseW = String(nat)
  svg.style.maxWidth = 'none'
  svg.style.width = `${Math.round(nat)}px`
}

/**
 * 图比可视区大时打上 `data-mermaid-pannable`：光标变抓手，且允许拖动平移。
 *
 * 为什么不在拖拽开始时现量：pointerdown 那一刻再量也行，但光标形状必须提前变
 * （用户是看到抓手才知道能拖），所以这里画完/缩放完就量一次，挂在属性上给 CSS 用。
 */
export function refreshMermaidPanState(el: HTMLElement): void {
  const body = el.querySelector<HTMLElement>('.md-mermaid-body')
  if (!body) return
  const over = body.scrollWidth > body.clientWidth + 1 || body.scrollHeight > body.clientHeight + 1
  if (over) el.setAttribute('data-mermaid-pannable', '1')
  else el.removeAttribute('data-mermaid-pannable')
}

/**
 * 拖动平移（抓住图往左/右/上/下拖，看被挡住的部分）。
 *
 * 拖的是 `.md-mermaid-body` 的 scrollLeft / scrollTop，不是 transform：
 * 图和滚动条始终一致，松手后还能接着用滚轮/滚动条，不会出现「拖完位置变了、
 * 滚轮又跳回去」这种两份偏移互相打架的状态。
 *
 * 绑定一次即可（挂在 body 上，图形区的 innerHTML 怎么换都不影响），
 * 用 dataset 标记防重复绑定 —— paint() 每换一次主题就会再调一次。
 */
export function bindMermaidPan(el: HTMLElement): void {
  if (el.dataset.mermaidPanBound) return
  const body = el.querySelector<HTMLElement>('.md-mermaid-body')
  if (!body) return
  el.dataset.mermaidPanBound = '1'
  let active = false
  let sx = 0
  let sy = 0
  let sl = 0
  let st = 0
  body.addEventListener('pointerdown', (e) => {
    if (e.button !== 0) return
    // 工具栏按钮、图里的链接照旧点击，别被拖拽吃掉
    if ((e.target as HTMLElement | null)?.closest?.('button,a')) return
    // 小图拖不动（本来就没得看）：不打标记硬拖一次只会让人以为卡了
    if (!el.hasAttribute('data-mermaid-pannable')) return
    active = true
    sx = e.clientX
    sy = e.clientY
    sl = body.scrollLeft
    st = body.scrollTop
    el.setAttribute('data-mermaid-panning', '1')
    body.setPointerCapture?.(e.pointerId)
    // 不加这一句，拖动会变成「选中一片文字」，松手后整块图都是蓝的
    e.preventDefault()
  })
  body.addEventListener('pointermove', (e) => {
    if (!active) return
    // 反向：手往右拖，内容跟着往右走 → 视口要往左移
    body.scrollLeft = sl - (e.clientX - sx)
    body.scrollTop = st - (e.clientY - sy)
  })
  const stop = () => {
    if (!active) return
    active = false
    el.removeAttribute('data-mermaid-panning')
  }
  body.addEventListener('pointerup', stop)
  body.addEventListener('pointercancel', stop)
  body.addEventListener('lostpointercapture', stop)
}

function currentZoom(el: HTMLElement): number {
  const v = Number(el.dataset.mermaidZoom || 1)
  return Number.isFinite(v) && v > 0 ? v : 1
}

/** 把百分比与两端按钮的可用状态刷成当前档位的样子（纯展示，不影响图） */
function syncZoomUi(el: HTMLElement, z: number): void {
  const lv = el.querySelector<HTMLElement>('[data-mermaid-act="zoom-reset"]')
  if (lv) lv.textContent = `${Math.round(z * 100)}%`
  const pairs: [string, boolean][] = [
    ['zoom-in', z < ZOOM_MAX],
    ['zoom-out', z > ZOOM_MIN],
  ]
  for (const [act, enabled] of pairs) {
    const btn = el.querySelector<HTMLElement>(`[data-mermaid-act="${act}"]`)
    if (!btn) continue
    if (enabled) btn.removeAttribute('disabled')
    else btn.setAttribute('disabled', '')
  }
}

/**
 * 把图缩放到 factor（1 = 原生大小）。
 *
 * 为什么改宽度而不是 `transform: scale()`：transform 不参与布局，放大后图会溢出
 * 容器却被外层 `overflow: hidden` 裁掉，而且 `.md-mermaid-body` 的横向滚动条不会出现
 * ——用户看到的是「右下角被切了一块」。改宽度是真实撑开滚动区，这正是
 * 那张宽图（节点多、一行排不下）需要的行为。
 *
 * 基准宽度（`dataset.mermaidBaseW`）由 `applyMermaidNaturalWidth` 在画完时就写下；
 * 主题切换会把 SVG 整个换掉，paint() 会重写一次基准再按档位重设。
 */
export function setMermaidZoom(el: HTMLElement, factor: number): void {
  const svg = el.querySelector<SVGSVGElement>('.md-mermaid-svg svg')
  if (!svg) return
  const z = Math.min(Math.max(factor, ZOOM_MIN), ZOOM_MAX)
  let base = Number(el.dataset.mermaidBaseW || 0)
  if (!base) {
    // 兜底：没走过 applyMermaidNaturalWidth（老 DOM / 单测）时自己量一次。
    // 量不到（折叠着、还没进布局）就先不动：拿 0 当基准会把图算成 0 宽。
    base = naturalWidthOf(svg) || svg.getBoundingClientRect().width
    if (!base) return
    el.dataset.mermaidBaseW = String(base)
  }
  svg.style.maxWidth = 'none'
  svg.style.width = `${Math.round(base * z)}px`
  // 1x 就是原生大小：属性删掉（工具栏的百分比只在非 100% 时出现），宽度保留不摘——
  // 摘了就退回 CSS 的 max-width:100%，宽图又被压成细线了。
  if (z === 1) delete el.dataset.mermaidZoom
  else el.dataset.mermaidZoom = String(z)
  syncZoomUi(el, z)
  // 缩放会改变「装不装得下」：缩到 50% 可能就整张图都能看见了，抓手该收起来
  refreshMermaidPanState(el)
}

/** 按档位挪一级（dir=1 放大 / -1 缩小） */
export function stepMermaidZoom(el: HTMLElement, dir: 1 | -1): void {
  const cur = currentZoom(el)
  const at = ZOOM_STEPS.findIndex((s) => Math.abs(s - cur) < 0.001)
  let next: number
  if (at >= 0) {
    next = ZOOM_STEPS[Math.min(ZOOM_STEPS.length - 1, Math.max(0, at + dir))]
  } else {
    // 档位表里没有当前值（老版本写过的比例）：往上找第一个更大的，往下找最后一个更小的
    const pool = dir > 0 ? ZOOM_STEPS.filter((s) => s > cur) : ZOOM_STEPS.filter((s) => s < cur)
    next = pool.length ? (dir > 0 ? pool[0] : pool[pool.length - 1]) : cur
  }
  setMermaidZoom(el, next)
}

interface MermaidApi {
  initialize: (config: Record<string, unknown>) => void
  render: (id: string, text: string) => Promise<{ svg: string; bindFunctions?: (el: Element) => void }>
}

let loading: Promise<MermaidApi> | null = null

/** 上次加载 mermaid 失败的时间戳（0 = 从没失败过）。用来做重试退避，见 draw() */
let loadFailedAt = 0

function loadMermaid(): Promise<MermaidApi> {
  // 失败不缓存：dev 期首次加载 mermaid 可能撞上 vite 预构建重排拿到 504，
  // 把 rejected promise 留在 loading 里，这张图到下次整页刷新前都画不出来。
  if (!loading) {
    loading = import('mermaid')
      .then((mod) => ((mod as { default?: MermaidApi }).default ?? mod) as MermaidApi)
      .catch((e) => { loading = null; throw e })
  }
  return loading
}

function cssVar(name: string, fallback: string): string {
  if (typeof document === 'undefined') return fallback
  const v = getComputedStyle(document.documentElement).getPropertyValue(name).trim()
  return v || fallback
}

/** 当前主题的「指纹」：主题属性 + 实际取到的底色。任一变化都说明要重配并重画 */
function themeKey(): string {
  if (typeof document === 'undefined') return 'ssr'
  return `${document.documentElement.getAttribute('data-theme') || ''}|${cssVar('--color-bg-primary', '')}`
}

function isDark(): boolean {
  if (typeof document === 'undefined') return true
  // `data-theme` 是主题的唯一真相（App.vue 把 system 解析成具体值后写入），
  // 与 useThemeName 保持同一判据：非 light 即深色。
  return document.documentElement.getAttribute('data-theme') !== 'light'
}

let configuredFor = ''

/**
 * Mermaid 配置。
 *
 * 为什么变量给这么多：base 主题里有一批值是**按浅色写死**的（`altSectionBkgColor:
 * "white"`、`doneTaskBkgColor: "lightgrey"`、note 的 `#fff5ad`、`edgeLabelBackground`
 * 派生自 secondaryColor……）。只覆盖 primary/text/line 那几个，深色主题下就会到处露出
 * 白块——时序图的 note、flowchart 的边标签、甘特图的任务条、多图并排时的 cluster。
 * 所以这里按「一类图形一组变量」全部映射到宿主的 token，深色浅色同一套代码。
 *
 * 同时把 theme 切成 dark/base：`darkMode` 决定 Mermaid 内部对**未覆盖变量**的取值分支，
 * 只改 themeVariables 而不切 theme 的话，那些 calculated 变量仍走浅色。
 */
function buildConfig(): Record<string, unknown> {
  const dark = isDark()
  const v = (name: string, fallback: string) => cssVar(name, fallback)
  const bg = v('--color-bg-primary', dark ? '#0c0e13' : '#ffffff')
  const card = v('--color-bg-secondary', dark ? '#14171f' : '#fafbfc')
  const raised = v('--color-bg-tertiary', dark ? '#1b202a' : '#f1f3f6')
  const text = v('--color-text-primary', dark ? '#e8ecf4' : '#232933')
  const sub = v('--color-text-secondary', dark ? '#bfc9d6' : '#5b6270')
  const line = v('--color-border', dark ? '#232936' : '#dde1e8')
  const accent = v('--color-accent', '#5b8cff')
  // 饼图 / 象限图这类靠色相区分的图：默认由 primaryColor 旋出色相，而我们的 primary
  // 是近乎中性的面板底，旋出来是一圈灰。直接给一组品牌色，深浅主题共用。
  const scale = [
    accent,
    v('--color-success', '#22c55e'),
    v('--color-warning', '#f59e0b'),
    v('--color-cat-command', '#9b6dff'),
    v('--color-cat-http', '#e0556b'),
    v('--color-cat-ai', '#22d3ee'),
    v('--color-cat-dir', '#f59e0b'),
    v('--color-danger', '#ef4444'),
  ]
  const cScale: Record<string, string> = {}
  for (let i = 0; i < 12; i++) cScale[`cScale${i}`] = scale[i % scale.length]
  return {
    startOnLoad: false,
    theme: dark ? 'dark' : 'base',
    // strict：禁用 click 交互与 label 内的 HTML 标签。
    // 这里的 SVG 是直接 innerHTML 注入的（不经过 DOMPurify），必须让 Mermaid 自己兜住。
    securityLevel: 'strict',
    // 解析失败时不要往 body 里塞一个红色错误图（流式期间每帧都会走到失败分支）
    suppressErrorRendering: true,
    fontFamily: cssVar('--font-family', 'system-ui, -apple-system, sans-serif'),
    themeVariables: {
      background: bg,
      fontFamily: cssVar('--font-family', 'system-ui, -apple-system, sans-serif'),
      fontSize: '13px',
      // 节点 / 容器
      primaryColor: card,
      primaryTextColor: text,
      primaryBorderColor: line,
      secondaryColor: raised,
      secondaryTextColor: text,
      secondaryBorderColor: line,
      tertiaryColor: bg,
      tertiaryTextColor: text,
      tertiaryBorderColor: line,
      mainBkg: card,
      nodeBkg: card,
      nodeBorder: line,
      nodeTextColor: text,
      clusterBkg: card,
      clusterBorder: line,
      titleColor: text,
      // 连线与边标签（edgeLabelBackground 默认派生自 secondaryColor，深色下是亮块）
      lineColor: sub,
      defaultLinkColor: sub,
      arrowheadColor: sub,
      textColor: text,
      edgeLabelBackground: bg,
      // 时序图
      actorBkg: card,
      actorBorder: line,
      actorTextColor: text,
      actorLineColor: line,
      signalColor: sub,
      signalTextColor: text,
      labelBoxBkgColor: card,
      labelBoxBorderColor: line,
      labelTextColor: text,
      loopTextColor: text,
      activationBkgColor: raised,
      activationBorderColor: line,
      sequenceNumberColor: bg,
      noteBkgColor: raised,
      noteTextColor: text,
      noteBorderColor: line,
      // 分段框：altSectionBkgColor 在 base 主题里写死 "white"
      altSectionBkgColor: bg,
      sectionBkgColor: card,
      sectionBkgColor2: raised,
      // 状态图 / 类图
      labelColor: text,
      labelBackgroundColor: card,
      altBackground: bg,
      compositeBackground: card,
      compositeTitleBackground: card,
      compositeBorder: line,
      stateBkg: card,
      stateLabelColor: text,
      transitionColor: sub,
      transitionLabelColor: text,
      specialStateColor: sub,
      classText: text,
      // 甘特图：done/active/exclude 三档默认是 lightgrey
      taskBkgColor: card,
      taskBorderColor: line,
      taskTextColor: text,
      taskTextOutsideColor: text,
      taskTextLightColor: text,
      taskTextDarkColor: text,
      gridColor: line,
      doneTaskBkgColor: raised,
      doneTaskBorderColor: line,
      activeTaskBkgColor: raised,
      activeTaskBorderColor: accent,
      critBkgColor: v('--color-danger', '#ef4444'),
      critBorderColor: v('--color-danger', '#ef4444'),
      todayLineColor: accent,
      excludeBkgColor: raised,
      ...cScale,
    },
  }
}

async function applyConfig(api: MermaidApi): Promise<void> {
  const key = themeKey()
  if (configuredFor === key) return
  api.initialize(buildConfig())
  configuredFor = key
}

// 串行渲染：Mermaid 内部有全局状态（当前图类型、id 计数），并发 render 会互相串。
let queue: Promise<void> = Promise.resolve()

function enqueue(task: () => Promise<void>): void {
  queue = queue.then(task).catch(() => undefined)
}

let seq = 0

/** 失败时 Mermaid 可能在 body 上留下临时容器，清掉以免污染布局 */
function cleanupTemp(id: string): void {
  for (const sel of [`#${id}`, `#d${id}`]) {
    try {
      document.querySelector(sel)?.remove()
    } catch {
      // 选择器非法只可能出现在 id 被改写时，忽略即可
    }
  }
}

function readSource(el: HTMLElement): string {
  const fromDom = el.querySelector('.md-mermaid-src code')?.textContent
  if (fromDom) return fromDom
  return el.dataset.mermaidCode || ''
}

/**
 * 从 render 抛出的异常里抠一句能定位的摘要。
 *
 * mermaid 的语法错统一是 `Parse error on line N: … Expecting 'X', got 'Y'`，
 * 后面的文法推导对用户没有意义，行号才是有用的——他能据此指着某一行让模型改。
 * 其它异常（例如图表类型不支持）原样截断，至少比「渲染失败」多一条线索。
 */
function errorDetail(e: unknown): string {
  const msg = String((e as { message?: unknown })?.message ?? e ?? '')
    .replace(/\s+/g, ' ')
    .trim()
  if (!msg) return ''
  const m = /parse error on line (\d+)/i.exec(msg)
  if (m) return `line ${m[1]}`
  return msg.length > 96 ? msg.slice(0, 96) + '…' : msg
}

function showError(el: HTMLElement, detail = '', text = ''): void {
  const msg = text || el.dataset.mermaidErr || 'Mermaid'
  const sig = `${msg}|${detail}`
  const existing = el.querySelector<HTMLElement>('.md-mermaid-err')
  if (existing) {
    // 同一段文案 + 同一个细节就不动 DOM（流式期间会被反复扫到）；
    // 从「加载失败」升级成「语法错」时要换掉，所以按签名比对而不是只看有没有。
    if (existing.dataset.sig === sig) return
    existing.remove()
  }
  const box = document.createElement('div')
  box.className = 'md-mermaid-err'
  box.dataset.sig = sig
  box.textContent = msg
  // title 里放「点一下重试」：失败态记在容器上（同源码不重复尝试），
  // 不给入口的话，AI 页在 KeepAlive 里 DOM 不重建，用户只能刷新整个应用。
  box.title = el.dataset.mermaidRetry || ''
  if (detail) {
    const sub = document.createElement('span')
    sub.className = 'md-mermaid-err-detail'
    sub.textContent = detail
    box.appendChild(sub)
  }
  // 压在图形区（此时是空的）上方，别跑到工具栏上面去
  const body = el.querySelector('.md-mermaid-body')
  if (body) body.prepend(box)
  else el.prepend(box)
}

/** 把渲染结果画进容器（只动图形区，工具栏与源码 <pre> 保持原样） */
function paint(el: HTMLElement, out: { svg: string; bindFunctions?: (el: Element) => void }): void {
  const box = el.querySelector<HTMLElement>('.md-mermaid-svg')
  if (box) {
    box.innerHTML = out.svg
    try {
      out.bindFunctions?.(box)
    } catch {
      // 交互绑定失败不影响图本身
    }
  } else {
    // 兜底：没有图形区（理论上不会发生）时才整块替换
    el.innerHTML = out.svg
  }
  el.setAttribute('data-mermaid-done', '1')
  // 画出来了就该看图。占位阶段挂 `data-mermaid-src` 是为了流式没写完时先显示源码，
  // 但成功后**必须摘掉**：CSS 里 `[data-mermaid-src]` 优先级高于 `[data-mermaid-done]`，
  // 留着它整块就永远停在源码上——用户看到的「默认源码、得自己点眼睛」就是这么来的。
  // 失败分支不会走到这里，所以语法错时仍然是源码 + 错误提示，这是有意保留的。
  if (el.hasAttribute('data-mermaid-src') && !el.dataset.mermaidSrcManual) {
    setMermaidSourceMode(el, false)
  }
  delete el.dataset.mermaidFailed
  // 重试成功：把上一次留下的错误框摘掉，否则图上面会一直挂着「图渲染失败」
  el.querySelector('.md-mermaid-err')?.remove()
  // 先钉成原生尺寸（宽图横向滚动，而不是缩成细线），再按记下的档位重设一次：
  // 主题切换会把图形区换成新 SVG，缩放宽度内联在旧节点上，会一起丢掉。
  applyMermaidNaturalWidth(el)
  bindMermaidPan(el)
  const z = Number(el.dataset.mermaidZoom || 0)
  if (z && z !== 1) setMermaidZoom(el, z)
  refreshMermaidPanState(el)
}

// 按「主题 + 源码 hash」缓存渲染好的 SVG。重进同一会话、主题切回来、
// 流式尾块补全这些场景里源码一模一样，没必要再跑一次 mermaid 布局。
// 上限 128 张：长会话里图再多也不该无限吃内存。
const SVG_CACHE_MAX = 128
const svgCache = new Map<string, string>()
function mermaidCacheKey(code: string): string {
  return `${themeKey()}|${hash(code)}`
}
function cachedSvg(code: string): { svg: string } | null {
  const svg = svgCache.get(mermaidCacheKey(code))
  if (!svg) return null
  // SVG 内部 marker/clipPath 的 id 带渲染时的序号。直接复用会让同源码的
  // 多张图 id 撞车（箭头/填充引用串图），按当前容器重编一次。
  const id = `qd-mmd-${++seq}`
  return { svg: svg.replace(/qd-mmd-\d+/g, id) }
}
function rememberSvg(code: string, svg: string): void {
  const key = mermaidCacheKey(code)
  svgCache.delete(key)
  svgCache.set(key, svg)
  while (svgCache.size > SVG_CACHE_MAX) {
    const oldest = svgCache.keys().next().value
    if (oldest === undefined) break
    svgCache.delete(oldest)
  }
}

async function draw(el: HTMLElement, code: string): Promise<void> {
  if (!el.isConnected) return
  const id = `qd-mmd-${++seq}`
  let api: MermaidApi
  // 命中缓存时连 loadMermaid / applyConfig 都不用做：paint 只操作 DOM，
  // 但缩放/折叠/平移状态要照常恢复（paint 后半段做这些）。
  const hit = cachedSvg(code)
  if (hit) {
    try { paint(el, hit) } catch { /* 坏缓存不阻塞：下面走正常渲染重建 */ }
    return
  }
  // 加载失败后的退避：不写 failed 标记意味着「下次扫描还会重试」，而扫描是每帧级的，
  // 图库真挂了的话（网络/预构建失败）会变成每帧一次 import。5 秒一次足够。
  if (Date.now() - loadFailedAt < 5000) {
    showError(el, '', el.dataset.mermaidLoadErr || '')
    el.removeAttribute('data-mermaid-queued')
    return
  }
  try {
    api = await loadMermaid()
  } catch {
    // 图库本体没加载上（dev 期 vite 二次预构建返回 504 是最常见的）：
    // 这不是图的问题，**不能**写 failed 标记 —— 源码没变也该在下次扫描时重试。
    // 生产包里 mermaid 是打进 bundle 的，这条路基本只有开发期会走到。
    loadFailedAt = Date.now()
    showError(el, '', el.dataset.mermaidLoadErr || '')
    el.removeAttribute('data-mermaid-queued')
    return
  }
  try {
    await applyConfig(api)
    if (!el.isConnected) return
    const out = await api.render(id, code)
    rememberSvg(code, out.svg)
    paint(el, out)
  } catch (e) {
    cleanupTemp(id)
    if (!el.isConnected) return
    el.dataset.mermaidFailed = hash(code)
    // 语法错会把错误行带出来（`line 12`），比笼统的「定义可能不完整」有用得多：
    // 用户能指着那一行让模型改。
    showError(el, errorDetail(e))
  } finally {
    el.removeAttribute('data-mermaid-queued')
  }
}

export interface MermaidRenderOptions {
  /** 返回 true 的容器本轮跳过（流式尾块：源码还没写完，每帧都会失败） */
  skip?: (el: HTMLElement) => boolean
  /** 只扫这些新出现的容器（流式每帧不再 querySelectorAll 整棵消息树） */
  roots?: Iterable<Element>
}

/**
 * 扫描并渲染 root 下所有还没画出来的占位块。
 *
 * 可以随便重复调用：已完成 / 已失败（同源码）/ 被 skip 的都会被跳过。
 * 真正的开销都在 `draw()` 里，且只发生一次。
 */
export function renderMermaidIn(root: ParentNode | null, options: MermaidRenderOptions = {}): void {
  // 增量扫描只传 roots、不传 root：这时 root 为空是合法的，不能提前 return。
  if ((!root && !options.roots) || typeof document === 'undefined') return
  // querySelectorAll 只找后代，root 自己必须单独判一次——「点失败框重试」就是
  // 直接把这个容器传进来（见 AIPage.onMsgClick），不判自身会一次都扫不到。
  let nodes: Element[]
  if (options.roots) {
    // 调用方已经知道这一帧新增了哪些块，只处理它们；每个 root 自身也要判一次。
    nodes = []
    for (const r of options.roots) {
      const el = r as Element
      if (typeof el?.matches === 'function' && el.matches(PENDING_SELECTOR)) nodes.push(el)
      nodes.push(...Array.from(el?.querySelectorAll?.(PENDING_SELECTOR) || []))
    }
  } else {
    nodes = Array.from((root as ParentNode).querySelectorAll?.(PENDING_SELECTOR) || [])
    const self = root as unknown as Element
    if (typeof self?.matches === 'function' && self.matches(PENDING_SELECTOR)) nodes.unshift(self)
  }
  if (nodes.length === 0) return
  watchTheme()
  for (const node of nodes) {
    const el = node as HTMLElement
    const code = readSource(el)
    if (!code.trim()) {
      el.setAttribute('data-mermaid-done', 'empty')
      continue
    }
    if (el.dataset.mermaidFailed === hash(code)) continue
    if (options.skip?.(el)) continue
    // 已在队列里等渲染（异步还没返回）：同一帧内被多次扫到也不重复入队。
    // 少了这一步，流式期间每帧的扫描会为同一张图排 6 次渲染，白烧几百毫秒。
    if (el.hasAttribute('data-mermaid-queued')) continue
    // 存一份源码：图形区被清空（主题切换）时要靠它重画。
    // 源码 <pre> 也一直在 DOM 里，这里只是不依赖它的兜底。
    el.dataset.mermaidCode = code
    el.setAttribute('data-mermaid-queued', '1')
    enqueue(() => draw(el, code))
  }
}

/** 主题变化后把已画出来的图按保存的源码重画（SVG 颜色是渲染时固定的） */
function rerenderAll(): void {
  if (typeof document === 'undefined') return
  const done = document.querySelectorAll<HTMLElement>('.md-mermaid[data-mermaid-done="1"]')
  for (const el of Array.from(done)) {
    // 只清图形区：源码 <pre> 与工具栏留着，折叠 / 看源码的状态不受主题切换影响
    const box = el.querySelector<HTMLElement>('.md-mermaid-svg')
    if (box) box.innerHTML = ''
    else el.innerHTML = sourceHtml(el.dataset.mermaidCode || '')
    el.removeAttribute('data-mermaid-done')
    delete el.dataset.mermaidFailed
  }
  renderMermaidIn(document)
}

let themeWatcher: MutationObserver | null = null

function watchTheme(): void {
  if (themeWatcher || typeof MutationObserver === 'undefined') return
  themeWatcher = new MutationObserver(() => {
    if (themeKey() === configuredFor) return
    rerenderAll()
  })
  themeWatcher.observe(document.documentElement, { attributes: true, attributeFilter: ['data-theme'] })
}
