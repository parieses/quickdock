import { describe, expect, it } from 'vitest'
import { relUnder, replacePathPrefix } from './editorPath'

describe('replacePathPrefix', () => {
  it('路径本身命中时换成目标', () => {
    expect(replacePathPrefix('/w/a.txt', '/w/a.txt', '/w/b.txt')).toBe('/w/b.txt')
  })

  it('子树下的路径跟着换前缀', () => {
    expect(replacePathPrefix('/w/sub/x.txt', '/w/sub', '/w/other')).toBe('/w/other/x.txt')
  })

  it('只是名字前缀相同的兄弟目录不该被误伤', () => {
    // 字符串前缀会把 /w/bc 当成 /w/b 的子路径，于是移动 /w/b 把 /w/bc 一起搬走
    expect(replacePathPrefix('/w/bc/x.txt', '/w/b', '/w/z')).toBe('/w/bc/x.txt')
  })

  it('不相干的路径原样返回', () => {
    expect(replacePathPrefix('/other/a.txt', '/w/a.txt', '/w/b.txt')).toBe('/other/a.txt')
  })

  it('末尾斜杠与反斜杠都归一成 /', () => {
    expect(replacePathPrefix('E:\\work\\a.txt', 'E:\\work', 'E:\\other')).toBe('E:/other/a.txt')
    expect(replacePathPrefix('/w/a/', '/w/a', '/w/b')).toBe('/w/b')
  })

  it('目标带末尾斜杠时不产生双斜杠', () => {
    expect(replacePathPrefix('/w/a/x.txt', '/w/a', '/w/b/')).toBe('/w/b/x.txt')
  })

  it('空路径不参与替换', () => {
    expect(replacePathPrefix('', '/w/a', '/w/b')).toBe('')
    expect(replacePathPrefix('/w/a', '', '/w/b')).toBe('/w/a')
  })
})

describe('relUnder', () => {
  it('返回相对根的子路径，统一用 /', () => {
    expect(relUnder('E:\\work', 'E:\\work\\src\\a.ts')).toBe('src/a.ts')
    expect(relUnder('/w', '/w/src/a.ts')).toBe('src/a.ts')
  })

  it('名字前缀相同的兄弟目录不算在下面', () => {
    expect(relUnder('/w/b', '/w/bc/a.ts')).toBe('')
  })

  it('根自身与外部路径返回空串', () => {
    expect(relUnder('/w', '/w')).toBe('')
    expect(relUnder('/w', '/other/a.ts')).toBe('')
    expect(relUnder('', '/w/a.ts')).toBe('')
  })
})
