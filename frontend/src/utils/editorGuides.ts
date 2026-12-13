// 折叠列标记 + 缩进参考线（两个都是「看清代码块结构」的辅助，放一个文件）。
//
// 为什么不用 CM 自带的 foldGutter 默认标记：那是 10px 的 `⌄` / `›` 纯文本字形，
// 颜色继承 gutter 的 muted 灰，深色主题下肉眼基本找不到（用户原话「函数 类 不能折叠」
// ——折叠机制一直在，是箭头看不见、点不中）。这里换成 SVG chevron，展开态朝下、
// 折叠态朝右，鼠标悬停折叠列时提亮。
//
// 缩进参考线（VS Code 的 indentation guides）：每个缩进层级画一条竖线，光标所在
// 代码块的那条加亮——成对括号的起止一眼可见。没有用 @replit 的现成包：它不管
// active 高亮，而且我们反正要按项目 token 配色。
//
// 两个扩展都只依赖 @codemirror/view + @codemirror/language（aiCodeEditor 的静态
// 依赖，不新增懒加载 chunk）。

import { Decoration, EditorView, ViewPlugin } from '@codemirror/view'
import { indentUnit } from '@codemirror/language'
import type { DecorationSet, ViewUpdate } from '@codemirror/view'
import type { Extension, Range } from '@codemirror/state'

/**
 * 折叠列的标记 DOM。open = 这行可以折叠（块是展开的）→ chevron 朝下；
 * 折叠中的行 → chevron 朝右。点击行为由 foldGutter 自带的 handler 处理。
 */
export function foldMarkerDOM(open: boolean): HTMLElement {
  const el = document.createElement('span')
  el.className = 'qd-foldmark' + (open ? ' is-open' : ' is-folded')
  el.innerHTML =
    '<svg viewBox="0 0 16 16" width="12" height="12" aria-hidden="true">' +
    '<path d="M5.5 3.5 10 8l-4.5 4.5" fill="none" stroke="currentColor" stroke-width="1.6' +
    '" stroke-linecap="round" stroke-linejoin="round"/></svg>'
  return el
}

/** 参考线颜色挂在 .cm-line 上，主题切换跟着 token 走 */
const guideTheme = EditorView.theme({
  // ---- 折叠列 ----
  '.cm-foldGutter .cm-gutterElement': {
    display: 'flex',
    alignItems: 'center',
    justifyContent: 'center',
    padding: '0 2px',
  },
  '.qd-foldmark': {
    display: 'flex',
    alignItems: 'center',
    justifyContent: 'center',
    width: '13px',
    height: '100%',
    minHeight: '15px',
    borderRadius: 'var(--radius-sm)',
    color: 'var(--color-text-muted)',
    opacity: '0.55',
    cursor: 'pointer',
  },
  // 折叠列整体 hover 时提亮所有箭头（VS Code 的 hover 显隐折中：常驻但淡，
  // 不让用户先猜「这里能不能折叠」）
  '.cm-foldGutter:hover .qd-foldmark': { opacity: '0.95' },
  '.qd-foldmark:hover': { color: 'var(--color-text-primary)' },
  // 展开态（is-open）chevron 朝下；折叠态朝右
  '.qd-foldmark svg': { transform: 'rotate(90deg)', transition: 'transform 100ms' },
  '.qd-foldmark.is-folded': { color: 'var(--color-text-secondary)', opacity: '0.9' },
  '.qd-foldmark.is-folded svg': { transform: 'rotate(0deg)' },
  // 折叠后的占位徽章：CM baseTheme 是浅灰底，压在深色编辑器上扎眼
  '.cm-foldPlaceholder': {
    backgroundColor: 'var(--color-popover-bg)',
    border: '1px solid var(--color-border)',
    color: 'var(--color-text-caption)',
    borderRadius: 'var(--radius-sm)',
    padding: '0 6px',
    margin: '0 3px',
    cursor: 'pointer',
  },
  // ---- 缩进参考线（颜色由行内联样式引用这两个变量） ----
  '.cm-line': {
    '--iq-color': 'var(--color-border)',
    '--iq-color-active': 'var(--color-border-focus-soft)',
  },
})

/**
 * 缩进参考线扩展。
 *
 * 每个缩进层级在行上画一条 1px 竖线（line decoration + 内联 background-image，
 * 位置用 ch 单位——编辑器是等宽字体，ch 正好一格）。空行取上下最近非空行里
 * 较大的缩进（VS Code 同款启发式），参考线在空行上连续。
 *
 * 活动块高亮：光标所在行向上找第一个缩进更浅的行作为块头（光标行自己有子块时
 * 就是块头），块体延伸到下一行缩进 ≤ 块头为止；这段行在「块头+1」列画加亮竖线，
 * 跟成对括号的起止对得上。
 */
export function indentGuides(): Extension {
  const plugin = ViewPlugin.fromClass(
    class {
      decorations: DecorationSet = Decoration.none

      private lastCursorLine = -1

      constructor(private view: EditorView) {
        this.decorations = this.build(view)
      }

      update(u: ViewUpdate) {
        if (u.docChanged || u.viewportChanged) {
          this.decorations = this.build(u.view)
          return
        }
        if (u.selectionSet) {
          // 光标还在同一行内（打字、列移动）不重算：块头只跟「行号」有关
          const line = u.state.doc.lineAt(u.state.selection.main.head).number
          if (line !== this.lastCursorLine) this.decorations = this.build(u.view)
        }
      }

      private build(view: EditorView): DecorationSet {
        const st = view.state
        const doc = st.doc
        this.lastCursorLine = doc.lineAt(st.selection.main.head).number
        if (!doc.length || doc.lines < 2) return Decoration.none

        // 缩进单位：indentUnit 是 tab 就按 state.tabSize 列宽算（CM 会把 CSS
        // tab-size 同步成这个值，视觉宽度一致）；空格串按其长度算
        const iu = st.facet(indentUnit) || '  '
        const u = iu.includes('\t') ? Math.max(1, st.tabSize) : Math.max(1, iu.length)
        // .cm-line 的左 padding（CM baseTheme：0 2px 0 6px）
        const pad = 6

        const blankAt = (n: number) => doc.line(n).text.trim() === ''
        const depthCache = new Map<number, number>()
        /** 行首缩进折算成「单位数」：tab 记 1，连续 u 个空格记 1 */
        const depthAt = (n: number): number => {
          const got = depthCache.get(n)
          if (got !== undefined) return got
          const text = doc.line(n).text
          let units = 0
          let col = 0
          for (let i = 0; i < text.length; i++) {
            const c = text[i]
            if (c === '\t') {
              units++
              col = 0
            } else if (c === ' ') {
              col++
              if (col >= u) {
                units++
                col = 0
              }
            } else break
          }
          depthCache.set(n, units)
          return units
        }
        /** 有效缩进：空行取上下最近非空行的较大者，参考线才能在空行上连续 */
        const effAt = (n: number): number => {
          if (!blankAt(n)) return depthAt(n)
          let up = n - 1
          while (up >= 1 && blankAt(up)) up--
          let dn = n + 1
          while (dn <= doc.lines && blankAt(dn)) dn++
          return Math.max(up >= 1 ? depthAt(up) : 0, dn <= doc.lines ? depthAt(dn) : 0)
        }

        // ---- 活动块：光标所在块的行范围 + 要加亮的列 ----
        let headN = -1
        let headDepth = 0
        const curN = this.lastCursorLine
        const curDepth = effAt(curN)
        // 光标行下面第一个非空行更深 → 光标行自己是块头（函数/类定义行）
        let nextD = -1
        for (let i = curN + 1; i <= doc.lines; i++) {
          if (!blankAt(i)) {
            nextD = depthAt(i)
            break
          }
        }
        if (nextD > curDepth) {
          headN = curN
          headDepth = curDepth
        } else {
          // 向上找第一个更浅的非空行；4000 行封顶，超深嵌套直接放弃高亮
          for (let i = curN - 1; i >= 1 && curN - i <= 4000; i--) {
            if (blankAt(i)) continue
            const d = depthAt(i)
            if (d < curDepth) {
              headN = i
              headDepth = d
              break
            }
          }
        }
        // 块体：从块头往下到第一个缩进 ≤ 块头的非空行为止（空行不打断）
        let blockEnd = headN
        if (headN >= 0) {
          for (let i = headN + 1; i <= doc.lines && i - headN <= 20000; i++) {
            if (blankAt(i)) continue
            if (depthAt(i) <= headDepth) break
            blockEnd = i
          }
        }
        const activeCol = headN >= 0 ? headDepth + 1 : -1

        // ---- 渐变串 ----
        // 参考线画在 k = 1..depth-1 层：x = padpx + k*u ch，1px 宽。
        // gradient 的 stop 必须是单个 <length>（calc 整体包裹），整串位置严格递增
        // ——中间任何一段用了 100% 会被后续 stop 钳制回去，参考线会全部挤到行尾。
        const xs = (k: number) => `calc(${pad}px + ${k * u}ch)`
        const xe = (k: number) => `calc(${pad}px + ${k * u}ch - 1px)`
        const gradientFor = (depth: number, active: number): string => {
          const imgs: string[] = []
          if (active >= 1) {
            imgs.push(
              'linear-gradient(to right, ' +
                [
                  `transparent 0 ${xe(active)}`,
                  `var(--iq-color-active) ${xe(active)} ${xs(active)}`,
                  `transparent ${xs(active)} 100%`,
                ].join(', ') +
                ')',
            )
          }
          if (depth >= 2) {
            const stops: string[] = [`transparent 0 ${xe(1)}`]
            for (let k = 1; k < depth; k++) {
              stops.push(`var(--iq-color) ${xe(k)} ${xs(k)}`)
              stops.push(`transparent ${xs(k)} ${k + 1 < depth ? xe(k + 1) : '100%'}`)
            }
            imgs.push(`linear-gradient(to right, ${stops.join(', ')})`)
          }
          return imgs.join(', ')
        }

        // ---- 视口内逐行出 decoration ----
        const out: Range<Decoration>[] = []
        const seen = new Set<number>()
        for (const block of view.viewportLineBlocks) {
          const n = doc.lineAt(block.from).number
          if (seen.has(n)) continue // 软换行时同一文档行会有多个视觉块
          seen.add(n)
          const depth = effAt(n)
          const isActive =
            activeCol >= 0 && n >= headN && n <= blockEnd && (blankAt(n) || depthAt(n) > headDepth)
          const img = gradientFor(depth, isActive ? activeCol : -1)
          if (!img) continue
          out.push(
            Decoration.line({
              class: 'cm-iq',
              attributes: { style: `background-image: ${img}; background-repeat: no-repeat;` },
            }).range(block.from),
          )
        }
        return Decoration.set(out, true)
      }
    },
    { decorations: (v) => v.decorations },
  )

  return [guideTheme, plugin]
}
