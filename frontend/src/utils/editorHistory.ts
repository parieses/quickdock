// 任意两份文本的行级 diff 生成：本地历史版 ↔ 磁盘当前版、保存冲突的
// 磁盘版 ↔ 我的版都用它（渲染共用 EditorDiffTable.vue）。
//
// 为什么 diff 放前端而不是后端：后端只负责「存旧版本 + 给正文」，diff 是可纯函数
// 化的字符串处理（可单测、可复用 editorDiff 的解析与并排渲染），没必要为它再加
// 一个绑定方法、再重生成一次 bindings。历史内容本来就要送进 WebView 才能对比，
// 送达后就地算，省一次往返。
//
// 用 LCS 求最长公共子序列，回溯出 unified diff 文本；超大输入降级成「整段替换」
// 而不是卡死 UI。与 Git 的 unified 格式兼容，EditorDiffPane 的解析器能直接吃。

/** 超过这个行数/格子数就降级：LCS 是 O(n*m)，几十万行的文件不能拿它硬算 */
const MAX_LCS_LINES = 1500
const MAX_LCS_CELLS = 2_000_000

export interface HistoryDiffResult {
  /** unified diff 文本（old→new），可能为空表示两版一致 */
  diff: string
  /** 是否因超限降级（此时只给出整段替换的粗粒度 diff） */
  degraded: boolean
}

function splitLines(s: string): string[] {
  const t = s.replace(/\r\n/g, '\n').replace(/\r/g, '\n')
  if (!t) return []
  const arr = t.split('\n')
  // 末尾换行产生的空串不算一行，否则 diff 底部会多出一条空行
  if (arr.length && arr[arr.length - 1] === '') arr.pop()
  return arr
}

/**
 * 生成 old→new 的 unified diff。
 *
 * 输出格式与 git 一致（---/+++/@@ + 空格/+/- 前缀），因此能直接送进
 * editorDiff.parseDiffBlocks / diffSideRows 做并排渲染，无需第二套解析。
 */
export function historyUnifiedDiff(oldText: string, newText: string, name = 'file'): HistoryDiffResult {
  const a = splitLines(oldText)
  const b = splitLines(newText)
  if (a.length === b.length && a.every((l, i) => l === b[i])) {
    return { diff: '', degraded: false }
  }
  const cells = (a.length + 1) * (b.length + 1)
  if (a.length > MAX_LCS_LINES || b.length > MAX_LCS_LINES || cells > MAX_LCS_CELLS) {
    return { diff: wholeFileReplace(a, b, name), degraded: true }
  }
  return { diff: lcsDiff(a, b, name), degraded: false }
}

/** parseDiffBlocks 认块的标志行——历史 diff 也带上，才能直接复用那套解析器 */
function diffHeader(name: string): string {
  return `diff --git a/${name} b/${name}\n`
}

/** 超限时的粗粒度 diff：整段删 + 整段增 */
function wholeFileReplace(a: string[], b: string[], name: string): string {
  const head = diffHeader(name) + `--- a/${name}\n+++ b/${name}\n`
  const hunk = `@@ -1,${a.length} +1,${b.length} @@\n`
  const del = a.map((l) => '-' + l).join('\n')
  const add = b.map((l) => '+' + l).join('\n')
  const body = [del, add].filter(Boolean).join('\n')
  return head + hunk + (body ? body + '\n' : '')
}

/** LCS 回溯 + 生成单一 hunk（历史对比只关心「这两版整体差在哪」，分多 hunk 没意义） */
function lcsDiff(a: string[], b: string[], name: string): string {
  const n = a.length
  const m = b.length
  // dp[i][j] = a[i:] 与 b[j:] 的 LCS 长度。用一维滚动不够回溯，直接开二维。
  const dp: Uint16Array[] = []
  for (let i = 0; i <= n; i++) dp.push(new Uint16Array(m + 1))
  for (let i = n - 1; i >= 0; i--) {
    for (let j = m - 1; j >= 0; j--) {
      dp[i][j] = a[i] === b[j]
        ? dp[i + 1][j + 1] + 1
        : Math.max(dp[i + 1][j], dp[i][j + 1])
    }
  }

  type Op = { k: ' ' | '-' | '+'; line: string }
  const ops: Op[] = []
  let i = 0
  let j = 0
  while (i < n && j < m) {
    if (a[i] === b[j]) {
      ops.push({ k: ' ', line: a[i] })
      i++
      j++
    } else if (dp[i + 1][j] >= dp[i][j + 1]) {
      ops.push({ k: '-', line: a[i++] })
    } else {
      ops.push({ k: '+', line: b[j++] })
    }
  }
  while (i < n) ops.push({ k: '-', line: a[i++] })
  while (j < m) ops.push({ k: '+', line: b[j++] })

  const head = diffHeader(name) + `--- a/${name}\n+++ b/${name}\n@@ -1,${n} +1,${m} @@\n`
  return head + ops.map((o) => o.k + o.line + '\n').join('')
}

/**
 * 把历史正文恢复到编辑器时用的标题：取首行，和「另存为笔记」同口径。
 * 单独一个函数是为了让恢复逻辑不必关心正文怎么截断——那是纯展示问题。
 */
export function historyLabel(savedAt: string, index: number): string {
  if (!savedAt) return `#${index + 1}`
  // RFC3339Nano 形如 2026-12-14T10:23:45.123+08:00，截到秒即可
  const t = savedAt.slice(11, 19)
  return t || `#${index + 1}`
}
