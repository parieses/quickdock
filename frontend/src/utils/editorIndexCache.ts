/**
 * QuickOpen 的文件名索引缓存。
 *
 * 放在模块级而不是组件里：浮层关掉就销毁，缓存若挂在组件上等于每次都重新遍历
 * 整个目录；反过来，缓存挂在模块上之后，文件树的新建/改名/删除又碰不到它，
 * 于是会出现「刚新建的文件 Ctrl+P 搜不到」。所以这里配一个全局版本号：
 * 任何一次文件系统变动都 bump 一次，版本不符的缓存直接作废。
 */
export interface IndexEntry {
  at: number
  files: string[]
  truncated: boolean
  version: number
}

/** 60 秒：一次递归遍历的代价比打开文件本身大得多，而文件列表在这段时间里几乎不变 */
export const INDEX_TTL_MS = 60_000

const cache = new Map<string, IndexEntry>()
let version = 0

/** 文件系统变动后调用。不传 root 就全局失效：跨目录改名也可能影响别的根。 */
export function bumpIndexVersion(): void {
  version += 1
}

export function getCachedIndex(root: string): IndexEntry | null {
  const hit = cache.get(root)
  if (!hit) return null
  if (hit.version !== version) {
    cache.delete(root)
    return null
  }
  if (Date.now() - hit.at >= INDEX_TTL_MS) return null
  return hit
}

export function setCachedIndex(root: string, files: string[], truncated: boolean): void {
  cache.set(root, { at: Date.now(), files, truncated, version })
}

/** 最近打开：存绝对路径，按打开顺序倒排（最近的在前面）。 */
const RECENT_KEY = 'qd_editor_recent'
const RECENT_MAX = 20

export function readRecent(): string[] {
  try {
    const raw = localStorage.getItem(RECENT_KEY)
    if (!raw) return []
    const arr = JSON.parse(raw)
    if (!Array.isArray(arr)) return []
    return arr.filter((x): x is string => typeof x === 'string').slice(0, RECENT_MAX)
  } catch {
    return []
  }
}

/**
 * 记一次打开。
 *
 * 存 localStorage 而不是后端设置表：这是「这台机器上刚看过哪些文件」，
 * 跟着会话同步反而会让另一台电脑的 QuickOpen 冒出一堆本地根本不存在的路径。
 */
export function markRecent(path: string): void {
  if (!path) return
  const list = readRecent().filter((p) => p !== path)
  list.unshift(path)
  try {
    localStorage.setItem(RECENT_KEY, JSON.stringify(list.slice(0, RECENT_MAX)))
  } catch {
    // 隐私模式写不进去：本次会话内的排序仍然有效，不为此报错
  }
}
