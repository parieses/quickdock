import { describe, expect, it } from 'vitest'
import { diffSideRows } from './editorDiff'
import { historyUnifiedDiff } from './editorHistory'

describe('historyUnifiedDiff', () => {
  it('两版一致时不产生 diff', () => {
    expect(historyUnifiedDiff('a\nb\n', 'a\nb\n').diff).toBe('')
  })

  it('行尾换行差异不算改动', () => {
    expect(historyUnifiedDiff('a\nb\n', 'a\nb').diff).toBe('')
  })

  it('中间插入一行：产出 + 行且不误删上下文', () => {
    const { diff, degraded } = historyUnifiedDiff('a\nc\n', 'a\nb\nc\n')
    expect(degraded).toBe(false)
    expect(diff).toContain('+b')
    expect(diff).toContain(' a')
    expect(diff).not.toContain('-a')
    expect(diff).not.toContain('-c')
  })

  it('替换一行：同时有 - 和 +', () => {
    const { diff } = historyUnifiedDiff('a\nold\nc\n', 'a\nnew\nc\n')
    expect(diff).toContain('-old')
    expect(diff).toContain('+new')
  })

  it('删除一行：只有 - 行', () => {
    const { diff } = historyUnifiedDiff('a\nb\nc\n', 'a\nc\n')
    expect(diff).toContain('-b')
    expect(diff).not.toContain('+b')
  })

  it('结果能被 editorDiff 的并排解析器直接消费', () => {
    const { diff } = historyUnifiedDiff('a\nold\nc\n', 'a\nnew\nc\n', 'x.txt')
    const { rows } = diffSideRows(diff)
    expect(rows.length).toBeGreaterThan(0)
    expect(rows.some((r) => r.cls === 'del' && r.text === 'old')).toBe(true)
    expect(rows.some((r) => r.rcls === 'add' && r.rtext === 'new')).toBe(true)
    expect(rows.some((r) => r.cls === 'hunk')).toBe(true)
  })

  it('空文件 → 有内容：整文件新增', () => {
    const { diff } = historyUnifiedDiff('', 'x\ny\n', 'f')
    expect(diff).toContain('+x')
    expect(diff).toContain('+y')
  })

  it('超大输入降级为整段替换，不硬算 LCS', () => {
    const big = Array.from({ length: 2000 }, (_, i) => 'line ' + i).join('\n')
    const { diff, degraded } = historyUnifiedDiff(big, big + '\nextra', 'big')
    expect(degraded).toBe(true)
    expect(diff).toContain('@@')
  })
})
