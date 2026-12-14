import { describe, expect, it } from 'vitest'
import { extOf, isMarkdownPath, previewKindOf } from './editorPreview'

describe('editorPreview', () => {
  it('取扩展名：点开头的文件没有扩展名', () => {
    expect(extOf('/w/a.md')).toBe('md')
    expect(extOf('C:\\w\\a.PNG')).toBe('png')
    // .gitignore / .env 整段是文件名：`.` 在首位时不能再当成扩展名分隔符
    expect(extOf('/w/.gitignore')).toBe('')
    expect(extOf('/w/.env')).toBe('')
    expect(extOf('/w/Makefile')).toBe('')
    // 多段取最后一段
    expect(extOf('/w/x.tar.gz')).toBe('gz')
  })

  it('预览类型按扩展名分派', () => {
    expect(previewKindOf('/w/logo.PNG')).toBe('image')
    expect(previewKindOf('/w/clip.mkv')).toBe('video')
    expect(previewKindOf('/w/bgm.flac')).toBe('audio')
    expect(previewKindOf('/w/spec.pdf')).toBe('pdf')
    expect(previewKindOf('/w/README.md')).toBe('markdown')
  })

  it('文本类一律走编辑器', () => {
    // go.mod / go.sum 是文本，只是没有官方语言包（着色规则写在 aiCodeEditor 里）
    expect(previewKindOf('/w/go.mod')).toBe('')
    expect(previewKindOf('/w/go.sum')).toBe('')
    expect(previewKindOf('/w/app.ts')).toBe('')
    expect(previewKindOf('/w/.gitignore')).toBe('')
    expect(previewKindOf('/w/Makefile')).toBe('')
  })

  it('Markdown 判定只认 md/markdown/mdx', () => {
    expect(isMarkdownPath('/w/a.md')).toBe(true)
    expect(isMarkdownPath('/w/a.MDX')).toBe(true)
    expect(isMarkdownPath('/w/a.txt')).toBe(false)
    // 「.markdown 目录下的文件」不能被误判
    expect(isMarkdownPath('/w/markdown/a.ts')).toBe(false)
  })
})
