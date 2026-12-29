<script setup lang="ts">
/**
 * 右侧缩略图（minimap）—— 按真实 token 绘制，且是「固定行高 + 滚动窗口」。
 *
 * 两条都不能省：
 *  1. **按 token 画**：数据来自内核（`CodeEditorHandle.minimapData`），每行给出若干
 *     「起始列 / 结束列 / token 类型」，这里只做坐标换算与上色。只按行长画横条的话，
 *     缩略图就是一张跟内容无关的条形码（用户原话：「小地图是假的」）。
 *  2. **固定行高**：以前是「把整篇压进面板高度」，12 行文件会变成 12 道稀稀拉拉的
 *     虚线（行距 59px）、三千行文件又糊成一片。现在每行固定 2.6px，面板只显示
 *     跟着滚动走的一窗（VS Code 也是这个模型），短文件是一小块真代码、长文件也
 *     始终看得清结构。
 *
 * 颜色不在本文件写死：拿 cm-tok-* 往隐藏探针里挂一下、读 computed color，色板仍然
 * 只有 cm-theme.css 一份，切亮暗主题时通过 MutationObserver 重探。
 *
 * 兜底：没语法（纯文本 / 语言包没加载）或行数过多时按行长画横条，窗口与行高不变。
 */
import { onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'

const { t } = useI18n()

type Span = { line: number; c0: number; c1: number; cls: string }
type Data = { lines: number; spans: Span[]; texts?: string[]; ready?: boolean }
/** 取一段行（0 基，含两端）的 token */
type Provider = (fromLine: number, toLine: number) => Data

const props = defineProps<{ text: string }>()

const host = ref<HTMLElement | null>(null)
const canvas = ref<HTMLCanvasElement | null>(null)
const viewport = ref<HTMLElement | null>(null)

/** 每行的固定高度（CSS px）。2.6 ≈ 可视口每屏约 275 行，与常见编辑器缩略图一致 */
const PITCH = 2.6
/** 缩略图横向固定显示多少列（VS Code 同样固定，长行截断而不压缩，滚动时列宽才不会跳） */
const COLS = 70
/**
 * 逐 token 绘制的行数上限；超过就用横条。
 * 缩略图是整篇 parse 一次（见 aiCodeEditor 的 minimapTree），3000 行约 60ms，
 * 4000 行是「停下来喘口气能接受」的上限；再大的文件逐 token 画也不值得。
 */
const MAX_SPAN_LINES = 4000
/** 单窗 token 数上限，防一段超长压缩文本把一帧拖到几百毫秒 */
const MAX_SPANS = 40000
const TOK_CLASSES = [
  'cm-tok-comment', 'cm-tok-keyword', 'cm-tok-string', 'cm-tok-number',
  'cm-tok-func', 'cm-tok-type', 'cm-tok-prop', 'cm-tok-var',
  'cm-tok-tag', 'cm-tok-meta', 'cm-tok-invalid',
]

let scroller: HTMLElement | null = null
let provider: Provider | null = null
let resizeObs: ResizeObserver | null = null
let themeObs: MutationObserver | null = null
let drawTimer = 0
let rafId = 0
let dragging = false
/** 语法还没解析完时的补画次数（长文件增量解析，第一帧常常只有半截） */
let parseRetries = 0

/** 上一次绘制用的几何，点/拖定位要用它把像素反算成滚动位置 */
let geom: Geometry | null = null
/** 横条兜底时缓存的 split 结果（滚动每帧都 split 几万行会卡） */
let barCache: { text: string; lines: string[] } | null = null
/** class → 实际颜色；按主题缓存（切主题时丢掉重探） */
let palette: { theme: string; map: Record<string, string> } | null = null
/** 色板还没探到（cm-theme.css 还没加载完）时的补画次数 */
let cssRetries = 0

type Geometry = {
  /** 全文在缩略图坐标系里的总高度 */
  contentH: number
  /** 当前窗口顶端在全文里的位置 */
  windowTop: number
  /** 视口框相对面板顶部的偏移 */
  boxTop: number
  boxH: number
}

/**
 * 读 cm-tok-* 的实际颜色。返回 null 表示样式表还没生效（第一次打开时
 * cm-theme.css 是动态 import 的，可能晚于缩略图首帧）——那种一次都探不到的
 * 结果绝对不能进缓存，否则整张缩略图会永远停在「全是同一个灰色」。
 */
function tokenColors(): Record<string, string> | null {
  const theme = document.documentElement.getAttribute('data-theme') || 'dark'
  if (palette && palette.theme === theme) return palette.map
  const map: Record<string, string> = {}
  // 探针必须真的挂进文档：脱离文档的节点拿不到样式表里的规则
  const probe = document.createElement('div')
  probe.setAttribute('aria-hidden', 'true')
  probe.style.cssText =
    'position:absolute;left:-9999px;top:0;width:0;height:0;overflow:hidden;pointer-events:none'
  document.body.appendChild(probe)
  try {
    for (const c of TOK_CLASSES) {
      const s = document.createElement('span')
      s.className = c
      probe.appendChild(s)
      const col = getComputedStyle(s).color
      if (col) map[c] = col
    }
  } finally {
    probe.remove()
  }
  if (!Object.keys(map).length) return null
  palette = { theme, map }
  return map
}

/** 由 ConfigEditor 在内核就绪后调用；传 null 表示解绑 */
function attach(el: HTMLElement | null, data?: Provider | null) {
  provider = data ?? null
  parseRetries = 0
  cssRetries = 0
  const same = scroller === el
  if (!same) {
    scroller?.removeEventListener('scroll', onScroll)
    scroller = el
    if (el) el.addEventListener('scroll', onScroll, { passive: true })
  }
  requestDraw()
}

function requestDraw() {
  if (rafId) return
  rafId = requestAnimationFrame(() => {
    rafId = 0
    draw()
  })
}

/** 行数：有内核就以内核为准（不必 split 整篇），否则数换行 */
function totalLines(): number {
  if (provider) {
    try {
      const n = provider(0, 0)?.lines ?? 0
      if (n > 0) return n
    } catch {
      /* 内核刚销毁时可能抛，退回数文本 */
    }
  }
  if (!props.text) return 0
  if (!barCache || barCache.text !== props.text) {
    barCache = { text: props.text, lines: props.text.split('\n') }
  }
  return barCache.lines.length
}

function computeGeometry(total: number, h: number): Geometry {
  const contentH = Math.max(PITCH, total * PITCH)
  const sh = scroller?.scrollHeight ?? 0
  const ch = scroller?.clientHeight ?? 0
  const st = scroller?.scrollTop ?? 0
  const boxH = sh > 0 ? Math.min(h, Math.max(6, (ch / sh) * contentH)) : contentH
  const boxAbs = sh > 0 ? (st / sh) * contentH : 0
  const maxTop = Math.max(0, contentH - h)
  // 视口框尽量居中，到文档两端就贴边（否则滚到顶/底时框会跑到画布外面）
  const windowTop = Math.min(maxTop, Math.max(0, boxAbs - (h - boxH) / 2))
  return { contentH, windowTop, boxTop: boxAbs - windowTop, boxH }
}

function syncViewport(g: Geometry) {
  const vp = viewport.value
  const box = host.value
  if (!vp || !box) return
  if (!scroller || box.clientHeight <= 0) {
    vp.style.display = 'none'
    return
  }
  vp.style.display = 'block'
  vp.style.top = Math.round(Math.max(0, Math.min(box.clientHeight - g.boxH, g.boxTop))) + 'px'
  vp.style.height = Math.max(6, Math.round(g.boxH)) + 'px'
}

function drawSpans(
  ctx: CanvasRenderingContext2D, spans: Span[], texts: string[] | undefined, from: number,
  g: Geometry, w: number, h: number,
): boolean {
  const cw = w / COLS
  const colors = tokenColors()
  if (!colors) return false
  const fallback = themeInk()
  if (!texts || !texts.length) {
    // 降级路径（无行文本）：按 token span 画 2px 色块
    ctx.globalAlpha = 0.92
    for (const s of spans) {
      const y = s.line * PITCH - g.windowTop
      if (y < -PITCH || y > h) continue
      const x = Math.min(w - 1, s.c0 * cw)
      const x2 = Math.min(w, s.c1 * cw)
      if (x2 <= x) continue
      ctx.fillStyle = colors[s.cls] || colors['cm-tok-var'] || fallback
      ctx.fillRect(x, y, Math.max(1, x2 - x), 2)
    }
    ctx.globalAlpha = 1
    return true
  }
  // 按真实字符画迷你文字（VS Code 缩略图的观感）：每行先铺一层弱化底字，
  // 再按 token span 把对应片段覆盖成语法色。横向按「字符宽 → 列宽」缩放对齐。
  ctx.save()
  ctx.beginPath()
  ctx.rect(0, 0, w, h)
  ctx.clip()
  ctx.font = '2px "Cascadia Mono", Consolas, "SF Mono", Menlo, monospace'
  ctx.textBaseline = 'top'
  const charW = Math.max(0.5, ctx.measureText('M').width || 1)
  const sx = cw / charW
  ctx.scale(sx, 1)
  let si = 0
  for (let i = from; i < from + texts.length; i++) {
    const raw = texts[i - from] || ''
    const y = i * PITCH - g.windowTop + 0.2
    // span 列表按行有序；先推进到当前行
    while (si < spans.length && spans[si].line < i) si++
    let sj = si
    while (sj < spans.length && spans[sj].line === i) sj++
    if (raw && y >= -PITCH && y <= h) {
      const line = raw.slice(0, COLS)
      ctx.globalAlpha = 0.55
      ctx.fillStyle = fallback
      ctx.fillText(line, 0, y)
      for (let k = si; k < sj; k++) {
        const s = spans[k]
        const a = Math.max(0, Math.min(COLS, s.c0))
        const b = Math.max(a, Math.min(COLS, s.c1))
        if (b <= a) continue
        const piece = raw.slice(a, b)
        if (!piece) continue
        ctx.globalAlpha = 0.88
        ctx.fillStyle = colors[s.cls] || colors['cm-tok-var'] || fallback
        ctx.fillText(piece, a * charW, y)
      }
    }
    si = sj
  }
  ctx.restore()
  ctx.globalAlpha = 1
  return true
}

/** Canvas 兜底色：从当前元素的 computed color 取，不写死色值（R4） */
function themeInk(): string {
  const el = host.value
  if (el) {
    const c = getComputedStyle(el).color
    if (c) return c
  }
  return getComputedStyle(document.body).color || 'CanvasText'
}

/** 兜底：按行长画横条（纯文本 / 行数过多） */
function drawBars(ctx: CanvasRenderingContext2D, total: number, g: Geometry, w: number, h: number) {
  if (!barCache || barCache.text !== props.text) {
    barCache = { text: props.text, lines: props.text ? props.text.split('\n') : [] }
  }
  const lines = barCache.lines
  const style = getComputedStyle(document.documentElement)
  const ink = style.getPropertyValue('--color-text-muted').trim() || themeInk()
  ctx.fillStyle = ink
  ctx.globalAlpha = 0.55
  const cw = w / COLS
  const from = Math.max(0, Math.floor(g.windowTop / PITCH))
  const to = Math.min(total - 1, Math.ceil((g.windowTop + h) / PITCH))
  for (let i = from; i <= to; i++) {
    const len = (lines[i] || '').trimEnd().length
    if (!len) continue
    ctx.fillRect(0, i * PITCH - g.windowTop, Math.min(w, Math.max(1, Math.min(COLS, len) * cw)), 2)
  }
  ctx.globalAlpha = 1
}

function draw() {
  const cv = canvas.value
  const box = host.value
  if (!cv || !box) return
  const w = box.clientWidth
  const h = box.clientHeight
  if (w <= 0 || h <= 0) return
  const dpr = Math.min(2, window.devicePixelRatio || 1)
  const pw = Math.max(1, Math.round(w * dpr))
  const ph = Math.max(1, Math.round(h * dpr))
  if (cv.width !== pw || cv.height !== ph) {
    cv.width = pw
    cv.height = ph
  }
  const ctx = cv.getContext('2d')
  if (!ctx) return
  ctx.setTransform(dpr, 0, 0, dpr, 0, 0)
  ctx.clearRect(0, 0, w, h)

  const total = totalLines()
  const g = computeGeometry(total, h)
  geom = g

  if (total > 0) {
    const from = Math.max(0, Math.floor(g.windowTop / PITCH))
    const to = Math.min(total - 1, Math.ceil((g.windowTop + h) / PITCH))
    let painted = false
    if (provider && total <= MAX_SPAN_LINES) {
      try {
        const d = provider(from, to)
        if (d && (d.spans.length || d.texts?.length) && d.spans.length <= MAX_SPANS) {
          painted = drawSpans(ctx, d.spans, d.texts, from, g, w, h)
          if (!painted && cssRetries < 10) {
            // 色板没探到（样式表还没就绪）：先按横条画着，稍后再试一次
            cssRetries++
            window.setTimeout(requestDraw, 250)
          }
        }
        if (d && d.ready === false && parseRetries < 8) {
          // 增量解析还没覆盖到窗口末尾：隔一会儿再要一次（长文件大约 1 秒内能补齐）
          parseRetries++
          window.setTimeout(requestDraw, 150)
        }
      } catch {
        painted = false
      }
    }
    if (!painted) drawBars(ctx, total, g, w, h)
  }
  syncViewport(g)
}

function onScroll() {
  // 现在重绘只处理「一窗」的行，滚动时跟着滚才是真缩略图该有的行为
  requestDraw()
}

function jumpTo(clientY: number) {
  const box = host.value
  const sc = scroller
  const g = geom
  if (!box || !sc || !g || g.contentH <= 0) return
  const rect = box.getBoundingClientRect()
  if (rect.height <= 0) return
  const y = Math.min(rect.height, Math.max(0, clientY - rect.top))
  // 像素 → 全文坐标 → 滚动比例
  const ratio = (y + g.windowTop) / g.contentH
  const target = ratio * sc.scrollHeight - sc.clientHeight / 2
  sc.scrollTop = Math.max(0, Math.min(sc.scrollHeight - sc.clientHeight, target))
}

function onPointerDown(e: PointerEvent) {
  dragging = true
  const el = e.currentTarget as HTMLElement
  try {
    el.setPointerCapture(e.pointerId)
  } catch {
    /* 老内核没有 pointer capture，退化成普通拖拽即可 */
  }
  jumpTo(e.clientY)
}
function onPointerMove(e: PointerEvent) {
  if (dragging) jumpTo(e.clientY)
}
function onPointerUp(e: PointerEvent) {
  dragging = false
  try {
    ;(e.currentTarget as HTMLElement).releasePointerCapture(e.pointerId)
  } catch {
    /* 同上 */
  }
}

// 内容变化：防抖 200ms。每次击键都重绘，长文件上会明显拖慢输入。
watch(
  () => props.text,
  () => {
    parseRetries = 0
    window.clearTimeout(drawTimer)
    drawTimer = window.setTimeout(requestDraw, 200)
  },
)

onMounted(() => {
  if (host.value && typeof ResizeObserver !== 'undefined') {
    resizeObs = new ResizeObserver(requestDraw)
    resizeObs.observe(host.value)
  }
  // 切亮暗主题：颜色得重探一次，否则缩略图停在上一套色板上
  if (typeof MutationObserver !== 'undefined') {
    themeObs = new MutationObserver(() => {
      palette = null
      requestDraw()
    })
    themeObs.observe(document.documentElement, { attributes: true, attributeFilter: ['data-theme'] })
  }
  requestDraw()
})

onBeforeUnmount(() => {
  window.clearTimeout(drawTimer)
  if (rafId) cancelAnimationFrame(rafId)
  resizeObs?.disconnect()
  resizeObs = null
  themeObs?.disconnect()
  themeObs = null
  scroller?.removeEventListener('scroll', onScroll)
  scroller = null
  provider = null
  geom = null
})

defineExpose({ attach })
</script>

<template>
  <div
    ref="host"
    class="mm"
    :title="t('editorMinimapTitle')"
    @pointerdown="onPointerDown"
    @pointermove="onPointerMove"
    @pointerup="onPointerUp"
    @pointercancel="onPointerUp"
  >
    <canvas ref="canvas" class="mm-canvas"></canvas>
    <div ref="viewport" class="mm-viewport"></div>
  </div>
</template>

<style scoped>
.mm {
  position: relative;
  flex: none;
  width: 82px;
  overflow: hidden;
  border-left: 1px solid var(--color-border);
  background: var(--color-bg-primary);
  cursor: pointer;
  user-select: none;
  touch-action: none;
}

.mm-canvas {
  display: block;
  width: 100%;
  height: 100%;
}

/* 视口框：半透明填充 + 描边。填充必须够淡，否则压住底下的 token 就看不出结构了 */
.mm-viewport {
  position: absolute;
  left: 0;
  right: 0;
  display: none;
  background: var(--color-text-selection-dim);
  border-top: 1px solid var(--color-accent);
  border-bottom: 1px solid var(--color-accent);
  pointer-events: none;
}
</style>
