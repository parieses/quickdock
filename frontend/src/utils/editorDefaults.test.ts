import { describe, expect, it } from 'vitest'
import { defaultEolFor } from './editorDefaults'

describe('defaultEolFor', () => {
  it('Windows 解析器读的几类文件用 CRLF', () => {
    expect(defaultEolFor('a.bat')).toBe('crlf')
    expect(defaultEolFor('run.CMD')).toBe('crlf')
    expect(defaultEolFor('build.ps1')).toBe('crlf')
    expect(defaultEolFor('desktop.ini')).toBe('crlf')
  })

  it('其余文本一律 LF', () => {
    expect(defaultEolFor('a.ts')).toBe('lf')
    expect(defaultEolFor('Makefile')).toBe('lf')
    expect(defaultEolFor('')).toBe('lf')
  })

  it('扩展名判断要落在最后一段，路径里的点不算', () => {
    expect(defaultEolFor('/w/v1.2/readme')).toBe('lf')
    expect(defaultEolFor('C:\\a.b\\c.bat')).toBe('crlf')
  })

  it('大小写不敏感', () => {
    expect(defaultEolFor('A.BaT')).toBe('crlf')
  })
})
