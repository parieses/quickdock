// 编辑器「源代码管理」用的 unified diff 解析 + 并排配对。
//
// 与 GitPage 内的同名逻辑口径一致（同一套 class 名、同一套配对规则），但抽成
// 纯函数放在 utils：这里要单测，而 GitPage 那块嵌在 3000 行的组件里没法单测。
// 两边刻意不合并——GitPage 的 diff 与文件树、提交详情深度耦合，抽出来给它用
// 会牵动一大片模板；编辑器这边只需要「一个文件的 diff → 左右两栏」。
//
// 纯字符串处理，不碰 DOM，也不执行任何用户内容。

/** unified diff 的一行。cls 与 GitPage 的样式类同名，便于两边对照。 */
export interface DiffLine {
  cls: 'meta' | 'hunk' | 'add' | 'del' | 'ctx'
  text: string
}

export interface DiffBlock {
  path: string
  lines: DiffLine[]
}

/** 并排视图一行：左边旧文件、右边新文件，各自带行号 */
export interface SideRow {
  ln?: number
  text?: string
  cls: 'del' | 'add' | 'ctx' | 'blank' | 'hunk'
  rn?: number
  rtext?: string
  rcls: 'del' | 'add' | 'ctx' | 'blank' | 'hunk'
}

/** 一屏双列比单列更容易把渲染压垮，与 GitPage 的上限一致 */
export const MAX_DIFF_LINES = 3000

/**
 * 按 `diff --git` 切块：一块 = 一个文件的改动。
 * 只认最外层前缀，不解析 hunk 内容，避免把代码里的 + 当成增行。
 */
export function parseDiffBlocks(text: string): DiffBlock[] {
  if (!text) return []
  const blocks: DiffBlock[] = []
  let cur: DiffBlock | null = null
  for (const raw of text.split('\n')) {
    if (raw.startsWith('diff --git ')) {
      const m = / b\/(.*)$/.exec(raw)
      cur = { path: m ? m[1] : raw.slice(11), lines: [{ cls: 'meta', text: raw }] }
      blocks.push(cur)
      continue
    }
    if (!cur) continue
    let cls: DiffLine['cls'] = 'ctx'
    if (/^(index |--- |\+\+\+ |new file|deleted file|old mode|new mode|similarity |rename |Binary files)/.test(raw)) cls = 'meta'
    else if (raw.startsWith('@@')) cls = 'hunk'
    else if (raw.startsWith('+')) cls = 'add'
    else if (raw.startsWith('-')) cls = 'del'
    cur.lines.push({ cls, text: raw })
  }
  // 末尾多切一行空串（diff 以 \n 结尾），去掉免得底部长出一条空行
  const last = blocks[blocks.length - 1]
  if (last && last.lines.length && last.lines[last.lines.length - 1].text === '') last.lines.pop()
  return blocks
}

/** 去掉 unified diff 每行开头的 + / - / 空格标记 */
function stripSign(s: string): string {
  return s.replace(/\r?\n$/, '').slice(1)
}

/**
 * 把 unified 的 -/+ 行配成左右两栏。
 *
 * 配对规则与 GitPage 的 sideRows 相同：连续的 del 行与 add 行按位置一一对应，
 * 多出来的一侧补空行；遇到上下文行或新 hunk 就截断当前配对。这不是「真正的
 * 行级 diff」（那要跑 Myers 算法），但 git 的 hunk 本来就把相关改动放在一起，
 * 按位置配对已经能对上九成场景。
 */
export function sideRows(lines: DiffLine[]): SideRow[] {
  const out: SideRow[] = []
  let ln = 0
  let rn = 0
  let dels: string[] = []
  let adds: string[] = []
  let dStart = 0
  let aStart = 0
  const flush = () => {
    const n = Math.max(dels.length, adds.length)
    for (let i = 0; i < n; i++) {
      const d = dels[i]
      const a = adds[i]
      out.push({
        ln: d !== undefined ? dStart + i : undefined,
        text: d ?? '',
        cls: d !== undefined ? 'del' : 'blank',
        rn: a !== undefined ? aStart + i : undefined,
        rtext: a ?? '',
        rcls: a !== undefined ? 'add' : 'blank',
      })
    }
    dels = []
    adds = []
  }
  for (const l of lines) {
    if (l.cls === 'meta') {
      flush()
      continue
    }
    if (l.cls === 'hunk') {
      flush()
      const m = /^@@ -(\d+)(?:,\d+)? \+(\d+)(?:,\d+)? @@/.exec(l.text)
      if (m) {
        ln = Number(m[1])
        rn = Number(m[2])
      }
      out.push({ cls: 'hunk', text: l.text.trimEnd(), rcls: 'hunk' })
      continue
    }
    if (l.cls === 'del') {
      if (!dels.length) dStart = ln
      dels.push(stripSign(l.text))
      ln++
      continue
    }
    if (l.cls === 'add') {
      if (!adds.length) aStart = rn
      adds.push(stripSign(l.text))
      rn++
      continue
    }
    flush()
    // 上下文行在 unified diff 里也带一个前导空格，跟 + / - 一样是标记，不是正文。
    // GitPage 那边没剥（显示时整体多缩进一格），这里崭新写就别把同一个毛病带过来。
    const text = stripSign(l.text)
    out.push({ ln: ln++, text, cls: 'ctx', rn: rn++, rtext: text, rcls: 'ctx' })
  }
  flush()
  return out
}

/** 单文件 diff → 并排行（多块时依次拼接，并截断到 MAX_DIFF_LINES） */
export function diffSideRows(text: string): { rows: SideRow[]; truncated: boolean } {
  const blocks = parseDiffBlocks(text)
  const rows: SideRow[] = []
  let truncated = false
  for (const b of blocks) {
    const part = sideRows(b.lines)
    if (rows.length + part.length > MAX_DIFF_LINES) {
      rows.push(...part.slice(0, MAX_DIFF_LINES - rows.length))
      truncated = true
      break
    }
    rows.push(...part)
  }
  return { rows, truncated }
}

/** 统一视图：按整份 diff 原样展示，同样截断超长内容 */
export function diffUnifiedLines(text: string): { lines: string[]; truncated: boolean } {
  const all = (text || '').split('\n')
  if (all.length && all[all.length - 1] === '') all.pop()
  return {
    lines: all.slice(0, MAX_DIFF_LINES),
    truncated: all.length > MAX_DIFF_LINES,
  }
}
