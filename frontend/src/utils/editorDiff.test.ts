import { describe, expect, it } from 'vitest'
import { diffSideRows, diffUnifiedLines, parseDiffBlocks, sideRows, type DiffLine } from './editorDiff'

const diff = (s: string) => s.split('\n').map((text) => {
  let cls: DiffLine['cls'] = 'ctx'
  if (/^(index |--- |\+\+\+ |new file|deleted file)/.test(text)) cls = 'meta'
  else if (text.startsWith('@@')) cls = 'hunk'
  else if (text.startsWith('+')) cls = 'add'
  else if (text.startsWith('-')) cls = 'del'
  return { cls, text }
})

describe('parseDiffBlocks', () => {
  it('按 diff --git 切块，取新路径', () => {
    const text = [
      'diff --git a/src/a.go b/src/a.go',
      'index 123..456 100644',
      '--- a/src/a.go',
      '+++ b/src/a.go',
      '@@ -1,2 +1,2 @@',
      '-old',
      '+new',
      ' keep',
    ].join('\n')
    const blocks = parseDiffBlocks(text)
    expect(blocks).toHaveLength(1)
    expect(blocks[0].path).toBe('src/a.go')
    expect(blocks[0].lines.map((l) => l.cls)).toEqual(['meta', 'meta', 'meta', 'meta', 'hunk', 'del', 'add', 'ctx'])
  })

  it('代码里的加号不会被当成增行', () => {
    const blocks = parseDiffBlocks('diff --git a/a b/a\n@@ -1 +1 @@\n +a+b\n')
    expect(blocks[0].lines[2].cls).toBe('ctx')
  })

  it('空文本返回空数组', () => {
    expect(parseDiffBlocks('')).toEqual([])
  })
})

describe('sideRows', () => {
  it('一删一增配成同一行，左右行号各自递增', () => {
    const rows = sideRows(diff([
      '@@ -1,2 +1,2 @@',
      '-old',
      '+new',
      ' same',
    ].join('\n')))
    expect(rows[0].cls).toBe('hunk')
    expect(rows[1]).toMatchObject({ ln: 1, text: 'old', rn: 1, rtext: 'new' })
    expect(rows[2]).toMatchObject({ ln: 2, text: 'same', rn: 2, rtext: 'same', cls: 'ctx' })
  })

  it('删多行、增一行时多出的删除行右侧补空', () => {
    const rows = sideRows(diff([
      '@@ -1,3 +1,1 @@',
      '-a',
      '-b',
      '-c',
      '+x',
    ].join('\n')))
    expect(rows).toHaveLength(4) // 1 条 hunk 头 + 3 条内容
    expect(rows[2]).toMatchObject({ ln: 2, text: 'b', rtext: '', rcls: 'blank' })
    expect(rows[3]).toMatchObject({ ln: 3, text: 'c', rtext: '', rcls: 'blank' })
  })

  it('新增文件左侧全空，行号从 1 开始', () => {
    const rows = sideRows(diff([
      '@@ -0,0 +1,2 @@',
      '+one',
      '+two',
    ].join('\n')))
    expect(rows[1]).toMatchObject({ ln: undefined, text: '', cls: 'blank', rn: 1, rtext: 'one', rcls: 'add' })
    expect(rows[2]).toMatchObject({ rn: 2, rtext: 'two' })
  })

  it('删除文件右侧全空', () => {
    const rows = sideRows(diff([
      '@@ -1,2 +0,0 @@',
      '-one',
      '-two',
    ].join('\n')))
    expect(rows[1]).toMatchObject({ ln: 1, text: 'one', cls: 'del', rn: undefined, rtext: '', rcls: 'blank' })
  })

  it('空上下文行不会丢，且不会被当成增行', () => {
    const rows = sideRows(diff([
      '@@ -1 +1 @@',
      '-a',
      '+b',
      ' ',
    ].join('\n')))
    expect(rows[2]).toMatchObject({ cls: 'ctx', text: '', rcls: 'ctx', rtext: '' })
  })
})

describe('diffSideRows / diffUnifiedLines', () => {
  it('多文件块拼接并截断', () => {
    const text = [
      'diff --git a/a b/a',
      '@@ -1 +1 @@',
      '-a',
      '+b',
      'diff --git a/c b/c',
      '@@ -1 +1 @@',
      '-c',
      '+d',
    ].join('\n')
    const { rows, truncated } = diffSideRows(text)
    expect(rows.filter((r) => r.cls === 'hunk')).toHaveLength(2)
    expect(truncated).toBe(false)
  })

  it('统一视图保留 diff 头与 hunk 行', () => {
    const { lines, truncated } = diffUnifiedLines('diff --git a/a b/a\n@@ -1 +1 @@\n-a\n+b\n')
    expect(lines[0]).toBe('diff --git a/a b/a')
    expect(lines).toHaveLength(4)
    expect(truncated).toBe(false)
  })
})
