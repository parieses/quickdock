// 源代码管理面板的路径换算。
//
// 坑在这里：`git status --porcelain` 给出的路径**相对仓库顶层**，不是相对当前目录
// ——在 repo 的子目录里跑，输出照样是 `src/a/b.go`（含顶层以下的完整相对路径）。
// 编辑器的树根常常是「某个文件所在的目录」，也就是仓库的子目录；拿树根直接拼
// status 里的路径会拼出一个不存在的路径（点开就是「文件不存在」）。
//
// 所以先问后端要一次仓库顶层（services/git.GitRepoRoot），再用这里两个函数
// 把「仓库相对路径」和平铺成「树根相对路径」。
import { normPath, pathCovers, relUnder } from './editorPath'

/**
 * 一条改动在仓库里的相对路径。
 *
 * 改名在 porcelain v1 里写成 `旧 -> 新`：只取新路径——旧路径已经不存在了，
 * 点开一个已删掉的名字只会弹「文件不存在」。
 *
 * 按**第一处** ` -> ` 切：porcelain v1 没有转义，文件名里带箭头时本来就有歧义
 * （要不要 -z 才能精确分开）。选第一处是因为它至少保证「新路径不被再切碎」，
 * 而旧名带箭头的情况极少，且此时留下的残片也只是路径不对、不是打开别人的文件。
 */
export function scmRepoRel(statusPath: string): string {
  const raw = (statusPath || '').replace(/\\/g, '/')
  const arrow = raw.indexOf(' -> ')
  return (arrow >= 0 ? raw.slice(arrow + 4) : raw).replace(/^\/+/, '')
}

/**
 * 一条改动 → 树根下的相对路径。不在树根之下返回空串。
 *
 * 不在树根之下就不列：编辑器只打开自己树里的文件（授权也按树根算），
 * 列一个点开必然报「未授权」的路径没有意义。
 */
export function scmRelInRoot(root: string, repoRoot: string, statusPath: string): string {
  const rel = scmRepoRel(statusPath)
  if (!rel) return ''
  const abs = `${normPath(repoRoot)}/${rel}`
  if (!pathCovers(root, abs)) return ''
  return relUnder(root, abs)
}

/**
 * porcelain v1 的冲突码（未合并路径）：DD / AU / UD / UA / DU / AA / UU。
 * 更新记录（status 两位都被 TrimSpace 过）里两字符且在此集合内才算冲突——
 * 普通改动是一位字母，不能拿 `includes('U')` 之类的子串判断。
 */
const SCM_CONFLICT_CODES = new Set(['DD', 'AU', 'UD', 'UA', 'DU', 'AA', 'UU'])

export function isScmConflictCode(code: string): boolean {
  return SCM_CONFLICT_CODES.has((code || '').trim())
}

/** status 里有未合并路径？调用方据此决定要不要再问一次 GitConflictState */
export function scmHasConflicts(changes: { status: string }[] | undefined): boolean {
  return !!changes?.some((c) => isScmConflictCode(c.status))
}
