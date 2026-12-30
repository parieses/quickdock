import { describe, it, expect } from 'vitest'
import { noteUnifiedDiff } from './noteDiff'
import { parseAiHunks } from './aiDiffApply'

describe('noteUnifiedDiff', () => {
  it('相同文本返回空串', () => {
    expect(noteUnifiedDiff('a\nb\n', 'a\nb\n')).toBe('')
  })

  it('单处修改生成可解析的 hunk', () => {
    const diff = noteUnifiedDiff('一\n二\n三\n', '一\n二改\n三\n')
    const hunks = parseAiHunks(diff)
    expect(hunks).toHaveLength(1)
    expect(hunks[0].oldStart).toBe(1)
    expect(hunks[0].lines.filter(l => l.kind === 'del').map(l => l.text)).toEqual(['二'])
    expect(hunks[0].lines.filter(l => l.kind === 'add').map(l => l.text)).toEqual(['二改'])
  })

  it('多处修改分成多个 hunk 且行号正确', () => {
    const old = Array.from({ length: 20 }, (_, i) => `line ${i + 1}`).join('\n')
    const next = old.replace('line 3', 'LINE 3').replace('line 18', 'LINE 18')
    const hunks = parseAiHunks(noteUnifiedDiff(old, next))
    expect(hunks).toHaveLength(2)
    expect(hunks[0].oldStart).toBe(1)
    expect(hunks[1].oldStart).toBe(15)
  })

  it('整篇替换也不丢行', () => {
    const hunks = parseAiHunks(noteUnifiedDiff('a\nb', 'x\ny\nz'))
    expect(hunks).toHaveLength(1)
    expect(hunks[0].lines.filter(l => l.kind === 'del')).toHaveLength(2)
    expect(hunks[0].lines.filter(l => l.kind === 'add')).toHaveLength(3)
  })
})
