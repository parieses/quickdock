import { describe, expect, it } from 'vitest'
import { scmRelInRoot, scmRepoRel } from './editorScm'

describe('editorScm', () => {
  it('改名只取新路径', () => {
    expect(scmRepoRel('old/a.go -> new/b.go')).toBe('new/b.go')
    expect(scmRepoRel('src/a.go')).toBe('src/a.go')
    // 文件名里本身带箭头：按第一处切，保证新路径不被再切碎
    expect(scmRepoRel('a -> b/c -> d.go')).toBe('b/c -> d.go')
    expect(scmRepoRel('src\\a.go')).toBe('src/a.go')
  })

  it('树根就是仓库顶层：原样返回', () => {
    expect(scmRelInRoot('/w/repo', '/w/repo', 'src/a.go')).toBe('src/a.go')
    expect(scmRelInRoot('/w/repo', '/w/repo', 'a.go')).toBe('a.go')
  })

  it('树根是仓库子目录：切掉仓库前缀', () => {
    // 树根 E:/r/src，git 给的仍是仓库相对路径 src/a/b.go
    expect(scmRelInRoot('E:/r/src', 'E:/r', 'src/a/b.go')).toBe('a/b.go')
    expect(scmRelInRoot('E:/r/src', 'E:/r', 'src/a.go')).toBe('a.go')
    // 反斜杠混用、末尾斜杠都要归一
    expect(scmRelInRoot('E:\\r\\src\\', 'E:\\r', 'src\\a.go')).toBe('a.go')
  })

  it('不在树根之下的改动不列', () => {
    // 大仓库里改的是兄弟目录：编辑器只列自己树里的文件
    expect(scmRelInRoot('E:/r/src', 'E:/r', 'docs/x.md')).toBe('')
    // 前缀相同但不是子目录（/r/src 与 /r/srca）
    expect(scmRelInRoot('E:/r/src', 'E:/r', 'srca/x.go')).toBe('')
    expect(scmRelInRoot('', 'E:/r', 'src/a.go')).toBe('')
  })
})
