/**
 * 新建文件时的默认换行符。
 *
 * 只有一类文件在 Windows 上必须 CRLF：cmd.exe 的 .bat/.cmd、PowerShell 的 .ps1
 * 在行尾为 LF 时会把两行粘成一条命令（.ps1 相对宽容，但 Windows 生态里这两个
 * 编辑器都不该替用户选 LF），以及 .ini 这类被老式 INI 解析器读取的配置。
 * 其余文本一律 LF：git 友好，也是跨平台编辑器（VS Code 默认）的口径。
 *
 * 单独成文件而不是塞在某个 .vue 里：树里新建与菜单里「新建文件」两处都要用，
 * 各写一份必然漂移。
 */
export function defaultEolFor(name: string): 'lf' | 'crlf' {
  const m = /\.([^.\\/]+)$/.exec(name || '')
  const ext = (m?.[1] || '').toLowerCase()
  return ext === 'bat' || ext === 'cmd' || ext === 'ps1' || ext === 'ini' ? 'crlf' : 'lf'
}
