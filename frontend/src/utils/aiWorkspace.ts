// 会话工作区分组 / 筛选的共用口径。
//
// 侧栏按 cwd 给普通任务分层，头部下拉再按同一口径过滤整个侧栏；两边如果各写一份
// 大小写、斜杠、尾部斜杠的规范化，Windows 上很容易出现「选了工作区却一条都看不到」。
export const WORKSPACE_ALL = ''
export const WORKSPACE_NONE = '__none__'

/** 规范化目录用于比较/分组：统一斜杠、去尾部斜杠、小写（Windows 路径大小写不敏感）。 */
export function workspaceKey(dir: string | null | undefined): string {
  return String(dir || '').trim().replace(/\\/g, '/').replace(/\/+$/, '').toLowerCase()
}

/** 目录展示名：取最后一段；空目录回退到调用方给的未分组文案。 */
export function workspaceBaseName(dir: string, ungrouped: string): string {
  const norm = String(dir || '').trim().replace(/\\/g, '/').replace(/\/+$/, '')
  if (!norm) return ungrouped
  const parts = norm.split('/')
  return parts[parts.length - 1] || norm
}

/** 当前选中的工作区过滤值是否放行给定目录。 */
export function workspaceMatches(dir: string | null | undefined, filter: string): boolean {
  const d = workspaceKey(dir)
  const f = String(filter || '').trim()
  if (f === WORKSPACE_ALL) return true
  if (f === WORKSPACE_NONE) return !d
  return !!d && d === workspaceKey(f)
}

/**
 * 判断目录是不是后端给「无目录任务」自动分配的内部目录（数据目录下 ai/tasks/<任务 id 前 8 位>，
 * 见 services/ai/ai_workdir.go 的 taskDirOf）。这种目录一条任务一个、名字是随机短码，
 * 拿它当「工作区」分组只会得到一串看不懂的哈希文件夹，汇总进「未分组」才符合用户认知。
 * 用目录尾段与任务 id 前缀双重匹配，避免把用户自己的真目录误判成内部目录。
 */
export function isScratchTaskDir(dir: string | null | undefined, convId: string | null | undefined): boolean {
  const d = workspaceKey(dir)
  const id = String(convId || '').trim().toLowerCase()
  if (!d || !id) return false
  const short = id.slice(0, 8)
  return d.endsWith('/ai/tasks/' + short)
}

/** 用于分组/筛选的「有效工作区目录」：内部任务目录按没有目录处理（归入未分组）。 */
export function effectiveWorkspaceDir(dir: string | null | undefined, convId: string | null | undefined): string {
  const raw = String(dir || '').trim()
  if (!raw || isScratchTaskDir(raw, convId)) return ''
  return raw
}

export interface WorkspaceGroup<T> {
  key: string
  dir: string
  label: string
  tasks: T[]
}

/** 按有效目录把会话分组（保持传入顺序，首次出现的目录决定组顺序）。 */
export function groupByWorkspace<T>(
  items: readonly T[],
  dirOf: (item: T) => string,
  ungrouped: string,
): WorkspaceGroup<T>[] {
  const groups = new Map<string, WorkspaceGroup<T>>()
  for (const item of items) {
    const dir = String(dirOf(item) || '').trim()
    const key = dir ? workspaceKey(dir) : WORKSPACE_NONE
    let g = groups.get(key)
    if (!g) {
      g = { key, dir, label: workspaceBaseName(dir, ungrouped), tasks: [] }
      groups.set(key, g)
    }
    g.tasks.push(item)
  }
  return Array.from(groups.values())
}
