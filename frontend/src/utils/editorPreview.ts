/**
 * 「这个文件该用预览标签还是文本编辑器打开」。
 *
 * 必须先看扩展名、再决定走哪条路：如果先 EditorRead 再由内容判 kind，等于先把
 * 一个几十 MB 的二进制搬进 WebView，而且 EditorRead 对二进制直接拒绝——标签就
 * 变成用户现在看到的那句「这是二进制文件，请用系统默认程序打开」，一条死路。
 *
 * 后缀表与 internal/fsview/kind.go 的 kindByExt 一一对应。**扩展名只决定入口，
 * 内容类型仍由后端 fsview 判定**（比如 .svg 有时是代码、.pdf 有时损坏），
 * 前端这张表只回答「要不要先问后端」。
 */

const IMAGE = new Set(['png', 'jpg', 'jpeg', 'gif', 'bmp', 'webp', 'ico', 'avif', 'svg'])
const VIDEO = new Set(['mp4', 'webm', 'mov', 'm4v', 'mkv', 'avi', 'wmv', 'flv', 'm2ts'])
const AUDIO = new Set(['mp3', 'wav', 'flac', 'ogg', 'm4a', 'aac', 'opus', 'wma'])
const MARKDOWN = new Set(['md', 'markdown', 'mdx'])

export type PreviewKind = 'image' | 'video' | 'audio' | 'pdf' | 'markdown' | ''

/** 小写扩展名，不含点。没扩展名（含 `.bashrc` 这种「点开头无扩展名」）返回空串 */
export function extOf(p: string): string {
  const base = p.slice(Math.max(p.lastIndexOf('/'), p.lastIndexOf('\\')) + 1)
  const i = base.lastIndexOf('.')
  // i <= 0：`.` 在首位说明整段是文件名而不是扩展名（.gitignore / .env）
  if (i <= 0) return ''
  return base.slice(i + 1).toLowerCase()
}

export function isMarkdownPath(p: string): boolean {
  return MARKDOWN.has(extOf(p))
}

/** 空串 = 用文本编辑器；其余 = 用预览标签，值只用于提示文案 */
export function previewKindOf(p: string): PreviewKind {
  const ext = extOf(p)
  if (IMAGE.has(ext)) return 'image'
  if (VIDEO.has(ext)) return 'video'
  if (AUDIO.has(ext)) return 'audio'
  if (ext === 'pdf') return 'pdf'
  if (MARKDOWN.has(ext)) return 'markdown'
  return ''
}
