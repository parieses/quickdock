// 把 GitFileDiff 给出的 unified diff 翻译成编辑器 gutter 上的行标记。
//
// 为什么不在后端另开一条 `git diff --unified=0`：SCM 列表和 diff 标签已经走
// GitFileDiff 的 head 维度，再开一条命令就是第二套口径——暂存区/工作区的边界、
// 二进制降级、截断规则都会慢慢漂开。这里只解析现成 diff 的 `+` 侧行号，
// 那正是工作区里的行号，与编辑器内容一一对应。

export interface ChangeMark {
  /** 1-based 行号（工作区/编辑器里的行号） */
  line: number
  /** add = 新增行；del = 这一行附近删掉了内容 */
  kind: 'add' | 'del'
}

/**
 * 解析 unified diff 里的改动行。
 *
 * `@@ -old +new @@` 的 new 起点就是当前文件行号；随后每读一行 ` ` / `+` 前进一行，
 * `-` 不前进——被删掉的内容在编辑器里没有对应行，标在它原本所在的位置（即下一行）。
 * 文件头（`diff --git` / `---` / `+++`）在第一个 hunk 之前，全部忽略，否则 `+++ b/x`
 * 会被当成新增行。
 */
export function changeMarksFromDiff(diff: string): ChangeMark[] {
  const found = new Map<number, ChangeMark>()
  let newLine = 0
  let inHunk = false
  for (const raw of (diff || '').split('\n')) {
    if (raw.startsWith('@@')) {
      const m = /^@@ -\d+(?:,\d+)? \+(\d+)(?:,\d+)? @@/.exec(raw)
      newLine = m ? Number(m[1]) : 0
      inHunk = newLine > 0
      continue
    }
    if (!inHunk || newLine <= 0) continue
    if (raw.startsWith('\\')) continue // "\ No newline at end of file"
    if (raw.startsWith('+')) {
      setMark(found, newLine, 'add')
      newLine++
    } else if (raw.startsWith('-')) {
      setMark(found, newLine, 'del')
    } else if (raw.startsWith(' ')) {
      newLine++
    } else {
      // hunk 之后出现非 diff 行：这一块结束了（例如截断说明）
      inHunk = false
    }
  }
  return [...found.values()].sort((a, b) => a.line - b.line)
}

/** 同一行既新增又删除（替换）时算 add：用户更关心「这行现在是新的」 */
function setMark(found: Map<number, ChangeMark>, line: number, kind: ChangeMark['kind']) {
  const prev = found.get(line)
  if (!prev || kind === 'add') found.set(line, { line, kind })
}
