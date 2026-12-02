import { describe, it, expect } from 'vitest'
import {
  applyMermaidNaturalWidth,
  bindMermaidPan,
  isMermaidFenceLang,
  refreshMermaidPanState,
  mermaidPlaceholder,
  setMermaidSourceMode,
  setMermaidZoom,
  stepMermaidZoom,
  type MermaidLabels,
} from './mermaidMarkdown'

// utils 层没有 i18n 上下文，文案是调用方传进来的；测试里给一份同形状的假文案即可。
const L: MermaidLabels = {
  error: 'E',
  source: 'View source',
  diagram: 'View diagram',
  fold: 'Collapse',
  expand: 'Expand',
  zoomIn: 'Zoom in',
  zoomOut: 'Zoom out',
  zoomReset: 'Reset size',
}

describe('isMermaidFenceLang', () => {
  it('认出 mermaid 与 mmd（大小写、首尾空格都算）', () => {
    expect(isMermaidFenceLang('mermaid')).toBe(true)
    expect(isMermaidFenceLang('Mermaid')).toBe(true)
    expect(isMermaidFenceLang(' mmd ')).toBe(true)
  })

  it('其它语言标注不算图', () => {
    expect(isMermaidFenceLang('graph')).toBe(false)
    expect(isMermaidFenceLang('mermaid2')).toBe(false)
    expect(isMermaidFenceLang('')).toBe(false)
    expect(isMermaidFenceLang(undefined as unknown as string)).toBe(false)
  })
})

describe('mermaidPlaceholder', () => {
  it('源码进 <pre><code>，且尖括号被转义（图的 <br> 不能当 HTML 解析）', () => {
    const html = mermaidPlaceholder('graph TD\nA[开始] --> B{头数<br>脚数}', L)
    expect(html).toContain('<pre class="md-mermaid-src"><code>')
    expect(html).toContain('&lt;br&gt;')
    expect(html).not.toContain('<br>')
  })

  it('带 data-mermaid 标记（渲染扫描的入口）与失败文案', () => {
    const html = mermaidPlaceholder('graph TD\nA-->B', { ...L, error: '图渲染失败' })
    expect(html).toContain('data-mermaid="1"')
    expect(html).toContain('data-mermaid-err="图渲染失败"')
  })

  it('加载失败与语法错分开：两种文案都落到容器上，供 draw() 各取所需', () => {
    const html = mermaidPlaceholder('graph TD\nA-->B', { ...L, error: '图渲染失败', loadError: '图库加载失败', retry: '点一下重试' })
    expect(html).toContain('data-mermaid-err="图渲染失败"')
    expect(html).toContain('data-mermaid-load-err="图库加载失败"')
    expect(html).toContain('data-mermaid-retry="点一下重试"')
  })

  it('没给 loadError 时退回通用文案，不会渲染出空提示', () => {
    const html = mermaidPlaceholder('graph TD\nA-->B', L)
    expect(html).toContain('data-mermaid-load-err="E"')
  })

  it('文案里的引号也转义，不会截断属性', () => {
    const html = mermaidPlaceholder('graph TD\nA-->B', { ...L, error: '他说"失败"了' })
    expect(html).toContain('data-mermaid-err="他说&quot;失败&quot;了"')
  })

  it('去掉结尾换行（围栏原文总带一个，留着会在 pre 里多一行空行）', () => {
    const html = mermaidPlaceholder('graph TD\nA-->B\n', L)
    expect(html).toContain('A--&gt;B</code>')
  })

  it('工具栏、源码、图形区三者同时在（draw 只替换图形区，另两个必须留着）', () => {
    const html = mermaidPlaceholder('graph TD\nA-->B', L)
    // 工具栏四个按钮（缩放两个 + 看源码 + 折叠）
    expect(html).toContain('data-mermaid-act="src"')
    expect(html).toContain('data-mermaid-act="fold"')
    expect(html).toContain('data-mermaid-act="zoom-in"')
    expect(html).toContain('data-mermaid-act="zoom-out"')
    // 百分比兼「恢复原始大小」：默认 100%，缩放过才由 CSS 放出来
    expect(html).toContain('data-mermaid-act="zoom-reset"')
    expect(html).toContain('class="md-mermaid-zoom-lv"')
    // 源码 <pre> 常驻：看图时靠 CSS 藏起来，切回源码视图不重建 DOM
    expect(html).toContain('class="md-mermaid-src"')
    // 空图形区：draw() 成功后往这里塞 SVG，不会碰到工具栏
    expect(html).toContain('<div class="md-mermaid-svg"></div>')
    // 按钮文案也存一份在容器上：paint() 拿不到 t()，靠它把按钮改回「查看源码」
    expect(html).toContain('data-mermaid-label-src="View source"')
  })

  it('按钮文案传的是「点下去会做什么」，不是当前状态', () => {
    const html = mermaidPlaceholder('graph TD\nA-->B', L)
    // 默认是看源码状态（默认显示代码）→ 源码按钮的文案是「查看图」
    expect(html).toContain('title="View diagram"')
    expect(html).toContain('title="Collapse"')
    // 「查看源码」「展开」是切换之后才用得上的文案，初始 HTML 里不该出现
    expect(html).not.toContain('title="View source"')
    expect(html).not.toContain('title="Expand"')
  })

  it('占位块默认带 data-mermaid-src（即默认显示源码而非图形）', () => {
    const html = mermaidPlaceholder('graph TD\nA-->B', L)
    expect(html).toContain('data-mermaid-src="1"')
  })
})

describe('setMermaidSourceMode', () => {  it('进入源码视图时按钮文案切到「查看图」，回到图形视图时切回「查看源码」', () => {
    // 不依赖真实 DOM：setMermaidSourceMode 只用 setAttribute / removeAttribute / querySelector
    const btnAttrs: Record<string, string> = {}
    const btn = { setAttribute: (k: string, v: string) => { btnAttrs[k] = v } }
    const wrapAttrs: Record<string, string> = { 'data-mermaid-src': '1' }
    const wrap = {
      setAttribute: (k: string, v: string) => { wrapAttrs[k] = v },
      removeAttribute: (k: string) => { delete wrapAttrs[k] },
      querySelector: () => btn,
    } as unknown as HTMLElement
    // 占位块默认已是源码视图
    expect(wrapAttrs['data-mermaid-src']).toBe('1')
    // 切到图形视图
    setMermaidSourceMode(wrap, false, L)
    expect(wrapAttrs['data-mermaid-src']).toBeUndefined()
    expect(btnAttrs['title']).toBe('View source')
    // 再切回源码视图
    setMermaidSourceMode(wrap, true, L)
    expect(wrapAttrs['data-mermaid-src']).toBe('1')
    expect(btnAttrs['title']).toBe('View diagram')
  })

  it('没传 labels 时用占位块上存的那份文案', () => {
    // paint() 画成功后自动切回图形视图走的就是这条路径：那个位置拿不到 i18n
    const btnAttrs: Record<string, string> = {}
    const btn = { setAttribute: (k: string, v: string) => { btnAttrs[k] = v } }
    const wrap = {
      dataset: { mermaidLabelSrc: '查看源码', mermaidLabelDiagram: '查看图' } as Record<string, string>,
      setAttribute: () => undefined,
      removeAttribute: () => undefined,
      querySelector: () => btn,
    } as unknown as HTMLElement
    setMermaidSourceMode(wrap, false)
    expect(btnAttrs['title']).toBe('查看源码')
    setMermaidSourceMode(wrap, true)
    expect(btnAttrs['title']).toBe('查看图')
  })
})

// —— 缩放 ——
// 单测跑在 node 环境里，没有真实 DOM：给一个最小假节点，
// 只要 querySelector 能找到 svg / 百分比按钮，外加 dataset / style / 属性读写就够。
function fakeWrap(width = 500, nativeStyle = '') {
  const svgAttrs: Record<string, string> = nativeStyle ? { style: nativeStyle } : {}
  const svg = {
    style: {} as Record<string, string>,
    getAttribute: (k: string) => svgAttrs[k] ?? null,
    setAttribute: (k: string, v: string) => {
      svgAttrs[k] = v
    },
    getBoundingClientRect: () => ({ width }),
  }
  const lv = { textContent: '100%' }
  const btn = () => ({
    attrs: {} as Record<string, string>,
    setAttribute(k: string, v: string) {
      this.attrs[k] = v
    },
    removeAttribute(k: string) {
      delete this.attrs[k]
    },
  })
  const zoomIn = btn()
  const zoomOut = btn()
  const wrap = {
    dataset: {} as Record<string, string>,
    querySelector: (sel: string) => {
      if (sel.includes('zoom-reset')) return lv
      if (sel.includes('zoom-in')) return zoomIn
      if (sel.includes('zoom-out')) return zoomOut
      if (sel.includes('svg')) return svg
      return null
    },
  }
  return { wrap: wrap as unknown as HTMLElement, svg, lv, zoomIn, zoomOut, raw: wrap }
}

describe('applyMermaidNaturalWidth', () => {
  it('按 Mermaid 写在 style.max-width 上的原生宽度定尺，绝不跟着容器缩', () => {
    // 一张 1463px 宽的图塞进 700px 的回答列：缩到 700 会变成细线，所以钉在原生宽度上
    const { wrap, svg, raw } = fakeWrap(700, 'max-width: 1463.5px;')
    applyMermaidNaturalWidth(wrap)
    expect(svg.style.width).toBe('1464px')
    expect(svg.style.maxWidth).toBe('none')
    expect(raw.dataset.mermaidBaseW).toBe('1463.5')
  })

  it('没有 style 时退到 viewBox；两样都没有就不动（别把图设成 0 宽）', () => {
    const { wrap, svg } = fakeWrap(700, '')
    // 假节点的 viewBox 是空的 → 拿不到尺寸
    applyMermaidNaturalWidth(wrap)
    expect(svg.style.width).toBeUndefined()
  })
})

describe('setMermaidZoom', () => {
  it('按原生宽度换算，并且撑开横向滚动区的是真实盒宽', () => {
    const { wrap, svg, lv, raw } = fakeWrap(700, 'max-width: 500px;')
    applyMermaidNaturalWidth(wrap)
    setMermaidZoom(wrap, 1.25)
    expect(svg.style.width).toBe('625px')
    expect(svg.style.maxWidth).toBe('none')
    expect(raw.dataset.mermaidZoom).toBe('1.25')
    expect(lv.textContent).toBe('125%')
  })

  it('回到 100% 是回原生宽度，不是退回「缩到容器宽」', () => {
    const { wrap, svg, lv, raw } = fakeWrap(700, 'max-width: 500px;')
    applyMermaidNaturalWidth(wrap)
    setMermaidZoom(wrap, 2)
    expect(svg.style.width).toBe('1000px')
    setMermaidZoom(wrap, 1)
    // 关键：宽度留着（500px），不摘 —— 摘了就退回 CSS 的 max-width:100%
    expect(svg.style.width).toBe('500px')
    expect(svg.style.maxWidth).toBe('none')
    expect(raw.dataset.mermaidZoom).toBeUndefined()
    expect(lv.textContent).toBe('100%')
  })

  it('两边界停得住：大于 300% / 小于 50% 的请求都被夹回档位端点', () => {
    const { wrap, svg, raw } = fakeWrap(700, 'max-width: 400px;')
    applyMermaidNaturalWidth(wrap)
    setMermaidZoom(wrap, 9)
    expect(raw.dataset.mermaidZoom).toBe('3')
    expect(svg.style.width).toBe('1200px')
    setMermaidZoom(wrap, 0.01)
    expect(raw.dataset.mermaidZoom).toBe('0.5')
    expect(svg.style.width).toBe('200px')
  })
})

describe('stepMermaidZoom', () => {
  it('按档位逐级走，不会在 100% 附近抖出 137% 这种数', () => {
    const { wrap, raw } = fakeWrap(700, 'max-width: 500px;')
    applyMermaidNaturalWidth(wrap)
    stepMermaidZoom(wrap, 1)
    expect(raw.dataset.mermaidZoom).toBe('1.25')
    stepMermaidZoom(wrap, 1)
    expect(raw.dataset.mermaidZoom).toBe('1.5')
    stepMermaidZoom(wrap, -1)
    expect(raw.dataset.mermaidZoom).toBe('1.25')
  })

  it('顶到头之后继续放大仍是 300%', () => {
    const { wrap, raw } = fakeWrap(700, 'max-width: 500px;')
    applyMermaidNaturalWidth(wrap)
    for (let i = 0; i < 12; i++) stepMermaidZoom(wrap, 1)
    expect(raw.dataset.mermaidZoom).toBe('3')
  })
})

// —— 拖拽平移 ——
// 假 body：记录监听器、给可写的 scrollLeft/scrollTop 与假的尺寸。
function fakePanWrap(size = { w: 1400, c: 700, h: 900, ch: 600 }) {
  const handlers: Record<string, ((e: unknown) => void)[]> = {}
  const body = {
    scrollLeft: 0,
    scrollTop: 0,
    scrollWidth: size.w,
    clientWidth: size.c,
    scrollHeight: size.h,
    clientHeight: size.ch,
    setPointerCapture: () => undefined,
    addEventListener: (t: string, fn: (e: unknown) => void) => {
      ;(handlers[t] ||= []).push(fn)
    },
  }
  const attrs: Record<string, string> = {}
  const wrap = {
    dataset: {} as Record<string, string>,
    hasAttribute: (k: string) => k in attrs,
    setAttribute: (k: string, v: string) => {
      attrs[k] = v
    },
    removeAttribute: (k: string) => {
      delete attrs[k]
    },
    querySelector: () => body,
  }
  const fire = (t: string, e: unknown) => (handlers[t] || []).forEach((fn) => fn(e))
  return { wrap: wrap as unknown as HTMLElement, body, attrs, handlers, fire }
}

const down = (x: number, y: number) => ({
  button: 0,
  clientX: x,
  clientY: y,
  pointerId: 1,
  target: { closest: () => null },
  preventDefault: () => undefined,
})

describe('refreshMermaidPanState', () => {
  it('装不下（横向或纵向任一溢出）才给抓手标记', () => {
    const wide = fakePanWrap()
    refreshMermaidPanState(wide.wrap)
    expect(wide.attrs['data-mermaid-pannable']).toBe('1')

    const fits = fakePanWrap({ w: 500, c: 700, h: 400, ch: 600 })
    refreshMermaidPanState(fits.wrap)
    expect(fits.attrs['data-mermaid-pannable']).toBeUndefined()

    // 只有纵向超出也算：那张 2690px 高的流程图就是这种
    const tall = fakePanWrap({ w: 700, c: 700, h: 2690, ch: 640 })
    refreshMermaidPanState(tall.wrap)
    expect(tall.attrs['data-mermaid-pannable']).toBe('1')
  })
})

describe('bindMermaidPan', () => {
  it('拖动按反方向改 scroll，松手摘掉拖动态', () => {
    const { wrap, body, attrs, fire } = fakePanWrap()
    refreshMermaidPanState(wrap)
    bindMermaidPan(wrap)

    fire('pointerdown', down(100, 100))
    expect(attrs['data-mermaid-panning']).toBe('1')

    // 手往左拖 40px、往上 20px → 内容跟着走，视口要往右/下移
    fire('pointermove', { clientX: 60, clientY: 80 })
    expect(body.scrollLeft).toBe(40)
    expect(body.scrollTop).toBe(20)

    fire('pointerup', {})
    expect(attrs['data-mermaid-panning']).toBeUndefined()
  })

  it('小图不进入拖动（拖不动的抓手比没有更糟）', () => {
    const { wrap, attrs, fire } = fakePanWrap({ w: 400, c: 700, h: 300, ch: 600 })
    refreshMermaidPanState(wrap)
    bindMermaidPan(wrap)
    fire('pointerdown', down(100, 100))
    expect(attrs['data-mermaid-panning']).toBeUndefined()
  })

  it('重复绑定只挂一份监听（主题重画每次都会调一次）', () => {
    const { wrap, handlers } = fakePanWrap()
    bindMermaidPan(wrap)
    bindMermaidPan(wrap)
    bindMermaidPan(wrap)
    expect(handlers['pointerdown']).toHaveLength(1)
  })
})
