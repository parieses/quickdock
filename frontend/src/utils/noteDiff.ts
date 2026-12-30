// 笔记修订历史「当前 vs 旧版本」的行级 unified diff，供 AiDiffView 渲染。
// 不引第三方 diff 库：这里只做逐行比较，前缀/后缀裁剪 + LCS 对齐即可，
// 超大改动（>150 万格）退化为单个整块 hunk，避免长文输入时卡住主线程。

function splitLines(s: string): string[] {
  const t = (s || '').replace(/\r\n/g, '\n').replace(/\r/g, '\n')
  const arr = t.split('\n')
  if (arr.length && arr[arr.length - 1] === '') arr.pop()
  return arr
}

type Op = { kind: 'ctx' | 'del' | 'add'; text: string }

/** 生成标准 unified diff（无 ---/+++ 文件头，AiDiffView 的 parseAiHunks 只认 @@）。 */
export function noteUnifiedDiff(oldText: string, newText: string, context = 3): string {
  const a = splitLines(oldText)
  const b = splitLines(newText)
  let prefix = 0
  while (prefix < a.length && prefix < b.length && a[prefix] === b[prefix]) prefix++
  let suffix = 0
  while (suffix < a.length - prefix && suffix < b.length - prefix &&
         a[a.length - 1 - suffix] === b[b.length - 1 - suffix]) suffix++
  if (prefix === a.length && prefix === b.length) return ''

  const aMid = a.slice(prefix, a.length - suffix)
  const bMid = b.slice(prefix, b.length - suffix)
  const ops: Op[] = []
  for (let i = 0; i < prefix; i++) ops.push({ kind: 'ctx', text: a[i] })

  const big = aMid.length * bMid.length > 1_500_000
  if (big) {
    for (const l of aMid) ops.push({ kind: 'del', text: l })
    for (const l of bMid) ops.push({ kind: 'add', text: l })
  } else {
    const n = aMid.length, m = bMid.length
    const dp: Uint32Array[] = Array.from({ length: n + 1 }, () => new Uint32Array(m + 1))
    for (let i = n - 1; i >= 0; i--) {
      for (let j = m - 1; j >= 0; j--) {
        dp[i][j] = aMid[i] === bMid[j] ? dp[i + 1][j + 1] + 1 : Math.max(dp[i + 1][j], dp[i][j + 1])
      }
    }
    let i = 0, j = 0
    while (i < n && j < m) {
      if (aMid[i] === bMid[j]) { ops.push({ kind: 'ctx', text: aMid[i] }); i++; j++ }
      else if (dp[i + 1][j] >= dp[i][j + 1]) { ops.push({ kind: 'del', text: aMid[i] }); i++ }
      else { ops.push({ kind: 'add', text: bMid[j] }); j++ }
    }
    while (i < n) ops.push({ kind: 'del', text: aMid[i++] })
    while (j < m) ops.push({ kind: 'add', text: bMid[j++] })
  }
  for (let i = a.length - suffix; i < a.length; i++) ops.push({ kind: 'ctx', text: a[i] })

  // 找出变更区间，按 context 行向两侧扩展后合并成 hunk。
  const ranges: [number, number][] = []
  for (let idx = 0; idx < ops.length; idx++) {
    if (ops[idx].kind === 'ctx') continue
    const start = Math.max(0, idx - context)
    const end = Math.min(ops.length - 1, idx + context)
    const last = ranges[ranges.length - 1]
    if (last && start <= last[1] + 1) last[1] = Math.max(last[1], end)
    else ranges.push([start, end])
  }
  if (!ranges.length) return ''

  const out: string[] = []
  for (const [start, end] of ranges) {
    let oldLine = 1, newLine = 1
    for (let i = 0; i < start; i++) {
      if (ops[i].kind !== 'add') oldLine++
      if (ops[i].kind !== 'del') newLine++
    }
    let oldCount = 0, newCount = 0
    for (let i = start; i <= end; i++) {
      if (ops[i].kind !== 'add') oldCount++
      if (ops[i].kind !== 'del') newCount++
    }
    out.push(`@@ -${oldLine},${oldCount} +${newLine},${newCount} @@`)
    for (let i = start; i <= end; i++) {
      const op = ops[i]
      out.push((op.kind === 'add' ? '+' : op.kind === 'del' ? '-' : ' ') + op.text)
    }
  }
  return out.join('\n')
}
