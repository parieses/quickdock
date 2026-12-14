// AI 写文件后的逐 hunk 处理：把 tool_result 里的 unified diff 拆成 hunk，
// 按用户勾选撤销其中几处，生成要写回磁盘的文本。
//
// 为什么不在 AI 审批卡里做：那边的逐块勾选发生在**写盘之前**（后端从 args.edits
// 里剔除），这里处理的是「已经写完了，才发现其中一处不想要」——是事后回滚，
// 两套语义不能混。也不另开后端命令：回滚就是一次普通的 EditorSave，摘要校验、
// 编码/EOL、本地历史快照全走已有的那条路。

export interface AiDiffLine {
  kind: 'add' | 'del' | 'ctx'
  text: string
}

export interface AiDiffHunk {
  index: number
  oldStart: number
  oldCount: number
  newStart: number
  newCount: number
  lines: AiDiffLine[]
}

/**
 * 拆出 diff 里的 hunk。文件头（diff --git / --- / +++）与截断说明会忽略。
 * index 是 0 起的展示序号，与后端 file_patch 审批的 hunk 序号是两回事。
 */
export function parseAiHunks(diff: string): AiDiffHunk[] {
  const hunks: AiDiffHunk[] = []
  let cur: AiDiffHunk | null = null
  for (const raw of (diff || '').split('\n')) {
    const head = /^@@ -(\d+)(?:,(\d+))? \+(\d+)(?:,(\d+))? @@/.exec(raw)
    if (head) {
      cur = {
        index: hunks.length,
        oldStart: Number(head[1]),
        oldCount: head[2] === undefined ? 1 : Number(head[2]),
        newStart: Number(head[3]),
        newCount: head[4] === undefined ? 1 : Number(head[4]),
        lines: [],
      }
      hunks.push(cur)
      continue
    }
    if (!cur) continue
    if (raw.startsWith('\\')) continue // "\ No newline at end of file"
    if (raw.startsWith('+')) cur.lines.push({ kind: 'add', text: raw.slice(1) })
    else if (raw.startsWith('-')) cur.lines.push({ kind: 'del', text: raw.slice(1) })
    else if (raw.startsWith(' ')) cur.lines.push({ kind: 'ctx', text: raw.slice(1) })
    else cur = null // 非 diff 行：这一块结束（例如「还有更多改动未显示」）
  }
  return hunks
}

/** hunk 的「新版本」侧行序列（AI 写进去的样子） */
export function hunkNewLines(h: AiDiffHunk): string[] {
  return h.lines.filter((l) => l.kind !== 'del').map((l) => l.text)
}

/** hunk 的「旧版本」侧行序列（撤销这一块后应该变成的样子） */
export function hunkOldLines(h: AiDiffHunk): string[] {
  return h.lines.filter((l) => l.kind !== 'add').map((l) => l.text)
}

export interface AiApplyResult {
  text: string
  /** 行号对不上的 hunk（文件在 AI 之后又被人工改过）。这些块没有动 */
  failed: number[]
}

function splitLines(s: string): string[] {
  const t = (s || '').replace(/\r\n/g, '\n').replace(/\r/g, '\n')
  if (!t) return []
  const arr = t.split('\n')
  if (arr.length && arr[arr.length - 1] === '') arr.pop()
  return arr
}

/**
 * 从 baseText（AI 刚写完时的文件）出发，撤销 rejected 里的 hunk。
 *
 * 从后往前改，前面的行号才不会被后面的替换带偏；动手前逐行比对 new 侧内容，
 * 对不上就跳过这一块并记入 failed——宁可少撤一处，也不能悄悄改错文件。
 */
export function applyAiReverts(baseText: string, diff: string, rejected: number[]): AiApplyResult {
  const lines = splitLines(baseText)
  const hunks = parseAiHunks(diff)
  const want = new Set(rejected)
  const failed: number[] = []
  // hunk 头里的行号是 1-based；行号越大越先处理
  const picked = hunks.filter((h) => want.has(h.index)).sort((a, b) => b.newStart - a.newStart)
  for (const h of picked) {
    const from = h.newStart - 1
    const newLines = hunkNewLines(h)
    if (from < 0 || from + newLines.length > lines.length) {
      failed.push(h.index)
      continue
    }
    let same = true
    for (let i = 0; i < newLines.length; i++) {
      if (lines[from + i] !== newLines[i]) { same = false; break }
    }
    if (!same) {
      failed.push(h.index)
      continue
    }
    lines.splice(from, newLines.length, ...hunkOldLines(h))
  }
  return { text: lines.join('\n') + (lines.length ? '\n' : ''), failed }
}

/** 把单个 hunk 包成 unified 文本，喂给共用的 EditorDiffTable 渲染 */
export function hunkDiffText(h: AiDiffHunk, name: string): string {
  const head = `diff --git a/${name} b/${name}\n--- a/${name}\n+++ b/${name}\n` +
    `@@ -${h.oldStart},${h.oldCount} +${h.newStart},${h.newCount} @@\n`
  return head + h.lines.map((l) => (l.kind === 'add' ? '+' : l.kind === 'del' ? '-' : ' ') + l.text).join('\n') + '\n'
}
