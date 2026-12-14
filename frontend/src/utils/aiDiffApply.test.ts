import { describe, expect, it } from 'vitest'
import { applyAiReverts, hunkNewLines, hunkOldLines, parseAiHunks } from './aiDiffApply'

const one = [
  'diff --git a/x.txt b/x.txt',
  '--- a/x.txt',
  '+++ b/x.txt',
  '@@ -1,3 +1,3 @@',
  ' line1',
  '-old2',
  '+new2',
  ' line3',
].join('\n')

describe('parseAiHunks', () => {
  it('忽略文件头，按 @@ 拆出 hunk 与行', () => {
    const hs = parseAiHunks(one)
    expect(hs).toHaveLength(1)
    expect(hs[0]).toMatchObject({ index: 0, oldStart: 1, oldCount: 3, newStart: 1, newCount: 3 })
    expect(hunkNewLines(hs[0])).toEqual(['line1', 'new2', 'line3'])
    expect(hunkOldLines(hs[0])).toEqual(['line1', 'old2', 'line3'])
  })

  it('空 diff 不会有 hunk', () => {
    expect(parseAiHunks('')).toEqual([])
  })
})

describe('applyAiReverts', () => {
  it('撤销一个 hunk：new 侧换回 old 侧', () => {
    const r = applyAiReverts('line1\nnew2\nline3\n', one, [0])
    expect(r.failed).toEqual([])
    expect(r.text).toBe('line1\nold2\nline3\n')
  })

  it('没有被勾选时原样返回（连尾换行也保持）', () => {
    const r = applyAiReverts('line1\nnew2\nline3\n', one, [])
    expect(r.text).toBe('line1\nnew2\nline3\n')
  })

  it('两个 hunk 从后往前改，行号不受前面的替换影响', () => {
    const base = Array.from({ length: 21 }, (_, i) => `n${i + 1}`)
    // base 是 AI 写完之后的文件：两处都已经是 + 侧的内容
    base[1] = 'N2'
    base[20] = 'CHANGED' // 第二块是「第 20 行 n20 + 第 21 行 CHANGED」
    const diff = [
      '@@ -1,3 +1,3 @@',
      ' n1',
      '-n2',
      '+N2',
      ' n3',
      '@@ -20,2 +20,2 @@',
      ' n20',
      '-changed',
      '+CHANGED',
    ].join('\n')
    const r = applyAiReverts(base.join('\n') + '\n', diff, [0, 1])
    expect(r.failed).toEqual([])
    expect(r.text.split('\n')[1]).toBe('n2')
    expect(r.text.split('\n')[20]).toBe('changed')
  })

  it('文件在 AI 之后又被人改过：行号对不上就跳过，不误改', () => {
    const r = applyAiReverts('line1\n手工改过\nline3\n', one, [0])
    expect(r.failed).toEqual([0])
    expect(r.text).toBe('line1\n手工改过\nline3\n')
  })
})
