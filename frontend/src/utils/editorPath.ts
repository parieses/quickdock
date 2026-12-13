/**
 * 内置编辑器里的路径小工具。
 *
 * 前端不做真正的路径判定（谁被授权、谁和谁同一个文件，最终都由 Go 侧的
 * normalizePath 决定），这里只服务于「显示」和「树的展开/定位」这类
 * 纯 UI 判断，所以统一按 `/` 归一后比较，Windows 再折叠大小写。
 *
 * 单独抽一个模块：页面、树、面包屑三处都要 baseName / 覆盖判断，
 * 各写一份的后果是某一处改了大小写规则，另一处就飘。
 */

/** 统一分隔符并去掉末尾斜杠（不改大小写） */
export function normPath(p: string): string {
  return (p || '').replace(/\\/g, '/').replace(/\/+$/, '')
}

function isWin(): boolean {
  try {
    return navigator.platform.toLowerCase().includes('win')
  } catch {
    return true
  }
}

/** 比较用的归一形式：Windows 折叠大小写（与后端同口径） */
export function normForCompare(p: string): string {
  const s = normPath(p)
  return isWin() ? s.toLowerCase() : s
}

export function baseName(p: string): string {
  const norm = normPath(p)
  const i = norm.lastIndexOf('/')
  return i >= 0 ? norm.slice(i + 1) : norm
}

export function dirOf(p: string): string {
  const norm = normPath(p)
  const i = norm.lastIndexOf('/')
  if (i < 0) return ''
  const d = norm.slice(0, i)
  // Windows 盘根：E:/a/b.txt 的目录是 E:/，直接切会得到 "E:"
  return /^[a-zA-Z]:$/.test(d) ? d + '/' : d
}

export function samePath(a: string, b: string): boolean {
  return normForCompare(a) === normForCompare(b)
}

/** cover 是否覆盖 p（cover 自身或其子树）。用于「树根能不能看见这个文件」 */
export function pathCovers(cover: string, p: string): boolean {
  const r = normForCompare(cover)
  const q = normForCompare(p)
  return !!r && (q === r || q.startsWith(r + '/'))
}

/**
 * 把 p 里的 from 前缀换成 to（目录改名/移动之后，标签与树根要跟着走）。
 *
 * 不用字符串 replace：/work/bc 会被 /work/b 误命中。判定口径与 pathCovers 一致，
 * 真正在下面的才替换。返回统一用 `/` 归一的形式——前端所有取 basename / dirname
 * 的地方都先过 normPath，混用分隔符只会让下一次比较悄悄错开。
 */
export function replacePathPrefix(p: string, from: string, to: string): string {
  const a = normPath(p)
  const f = normPath(from)
  const t = normPath(to)
  if (!a || !f) return p
  if (normForCompare(a) === normForCompare(f)) return t
  if (!pathCovers(f, a)) return p
  // normPath 只做分隔符与末尾斜杠的归一，不改变长度，所以按 f.length 切片是安全的
  return normPath(t + a.slice(f.length))
}

/**
 * p 相对 cover 的子路径（`/` 分隔）。不在 cover 之下返回空串。
 *
 * QuickOpen 的「最近打开」存的是绝对路径，要显示成目录内的相对路径才能和索引里
 * 的条目对上；用 replacePathPrefix 那种「前缀替换成空」的写法会把 `/a/b` 与 `/a/bc`
 * 混在一起，所以判定仍走 pathCovers。
 */
export function relUnder(cover: string, p: string): string {
  const c = normPath(cover)
  const a = normPath(p)
  if (!c || !a || samePath(c, a)) return ''
  if (!pathCovers(c, a)) return ''
  return a.slice(c.length).replace(/^\/+/, '')
}

/**
 * 绝对路径 → 逐级路径列表（面包屑、树的定位都用它）。
 * `C:/a/b.txt` → `['C:', 'C:/a', 'C:/a/b.txt']`；POSIX `/a/b` → `['/a', '/a/b']`。
 */
export function splitAbsolute(p: string): string[] {
  const norm = normPath(p)
  if (!norm) return []
  const parts = norm.split('/').filter(Boolean)
  const out: string[] = []
  let acc = ''
  for (const part of parts) {
    if (!acc) {
      acc = part
      // POSIX 绝对路径的第一段要带回首斜杠
      if (norm.startsWith('/')) acc = '/' + part
    } else {
      acc += '/' + part
    }
    out.push(acc)
  }
  return out
}
