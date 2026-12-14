import { describe, expect, it } from 'vitest'
import { changeMarksFromDiff } from './editorChangeMarks'

describe('changeMarksFromDiff', () => {
  it('忽略 hunk 之前的文件头，避免把 +++ 当成新增行', () => {
    const d = [
      'diff --git a/x.go b/x.go',
      '--- a/x.go',
      '+++ b/x.go',
      '@@ -1,2 +1,3 @@',
      ' pkg main',
      '+import "fmt"',
      ' func main() {}',
    ].join('\n')
    expect(changeMarksFromDiff(d)).toEqual([
      { line: 2, kind: 'add' },
    ])
  })

  it('删除行标在原本位置，不推进新文件行号', () => {
    const d = [
      '@@ -4,3 +4,2 @@',
      ' keep',
      '-old',
      '-old2',
      ' tail',
    ].join('\n')
    expect(changeMarksFromDiff(d)).toEqual([
      { line: 5, kind: 'del' },
    ])
  })

  it('替换行算 add，多个 hunk 各自按自己的起点重算', () => {
    const d = [
      '@@ -1,3 +1,3 @@',
      ' a',
      '-old',
      '+new',
      ' c',
      '@@ -20,2 +20,3 @@',
      ' x',
      '+y',
      ' z',
    ].join('\n')
    expect(changeMarksFromDiff(d)).toEqual([
      { line: 2, kind: 'add' },
      { line: 21, kind: 'add' },
    ])
  })

  it('空 diff 与非标准行不会崩', () => {
    expect(changeMarksFromDiff('')).toEqual([])
    expect(changeMarksFromDiff('not a diff\n@@ broken')).toEqual([])
  })
})
