// 行内 blame：编辑器行尾的「作者 · 时间」小字。
//
// 从 EditorPage.vue 抽出来：只依赖「当前标签 / 要不要显示 / 仓库根 / 编辑器句柄」，
// 与标签管理、保存流程无关。它自己带着缓存与在飞合并，抽出来之后页面只剩
// 「什么时候该重算」这一句调用。
import { type ComputedRef, type Ref } from 'vue'
import { GitFileBlame } from '../../../bindings/quickdock/services/git/gitservice'
import { unwrap } from '../../utils/api'
import { blameLabel } from '../../utils/editorBlame'
import { relUnder } from '../../utils/editorPath'
import { logDebug } from '../../utils/logger'

/** 页面 Tab 的结构子集：blame 只看这几个字段 */
export interface BlameTarget {
  path: string
  digest: string
  modTime: string
  preview: boolean
  diff: unknown
  aiDiff: unknown
  untitled: boolean
  loading: boolean
  error: string
  content: string
  saved: string
}

/** 只需要句柄上的 setBlame，收窄参数好让类型不依赖整个 EditorPaneHandle */
interface BlameHost {
  setBlame?: (map: ReadonlyMap<number, string> | null) => void
}

export function useEditorBlame(deps: {
  showBlame: Ref<boolean>
  current: ComputedRef<BlameTarget | undefined>
  scmRepo: Ref<boolean>
  scmRepoRoot: Ref<string>
  paneRefs: Map<string, BlameHost>
}) {
  const { showBlame, current, scmRepo, scmRepoRoot, paneRefs } = deps
  let blameSeq = 0
  /**
   * blame 的在飞合并 + 结果缓存。
   *
   * blame 要 spawn 一次 `git blame`，而在打开一个文件的那一瞬间它同样会被叫三遍
   * （load 读完、切标签 watch、内核就绪）。合并成一次；再按「路径 + 摘要 + 仓库」
   * 缓存，切回一个没改过的标签时直接命中，不必再跑 git。
   */
  const blameInflight = new Map<string, Promise<Map<number, string>>>()
  const blameCache = new Map<string, Map<number, string>>()
  const BLAME_CACHE_MAX = 64

  function blameKey(tab: BlameTarget, repoRoot: string): string {
    return `${tab.path}|${tab.digest}|${tab.modTime}|${repoRoot}`
  }

  async function fetchBlame(repoRoot: string, rel: string, key: string): Promise<Map<number, string>> {
    const r = unwrap<{ lines?: { line: number; author: string; ts: number }[] } | null>(
      await GitFileBlame(repoRoot, rel, ''),
    )
    const map = new Map<number, string>()
    for (const l of r?.lines ?? []) {
      if (l.line > 0) map.set(l.line, blameLabel(l.author, l.ts))
    }
    blameCache.delete(key)
    blameCache.set(key, map)
    if (blameCache.size > BLAME_CACHE_MAX) {
      const oldest = blameCache.keys().next().value
      if (oldest !== undefined) blameCache.delete(oldest)
    }
    return map
  }

  async function refreshBlame() {
    const seq = ++blameSeq
    const tab = current.value
    if (!tab) return
    const inst = paneRefs.get(tab.path)
    if (!inst) return
    // 干净才画：blame 按行号归属，dirty 后行号会漂。这些条件里有任何一个不满足，
    // 就把已有的 blame 撤掉（菜单关掉、文件变脏、离开仓库……都算）。
    if (!showBlame.value || tab.preview || tab.diff || tab.aiDiff || tab.untitled
      || tab.loading || tab.error || tab.content !== tab.saved || !scmRepo.value || !scmRepoRoot.value) {
      inst.setBlame?.(null)
      return
    }
    const repoRoot = scmRepoRoot.value
    const rel = relUnder(repoRoot, tab.path)
    if (!rel) {
      inst.setBlame?.(null)
      return
    }
    const key = blameKey(tab, repoRoot)
    const cached = blameCache.get(key)
    if (cached) {
      blameCache.delete(key)
      blameCache.set(key, cached)
      inst.setBlame?.(cached)
      return
    }
    let inflight = blameInflight.get(key)
    if (!inflight) {
      inflight = fetchBlame(repoRoot, rel, key).finally(() => blameInflight.delete(key))
      blameInflight.set(key, inflight)
    }
    try {
      const map = await inflight
      if (seq !== blameSeq) return // 已经切走：别把旧文件的 blame 画到新文件上
      inst.setBlame?.(map)
    } catch (e) {
      if (seq === blameSeq) inst.setBlame?.(null)
      // 非 git 文件 / 未跟踪文件 / blame 失败是常见预期：不弹 toast 也不报 error，
      // 只留开发日志；下次保存或切回时会再试。
      logDebug('Editor', 'blame failed: ' + tab.path, e)
    }
  }

  /** 菜单里开关 blame 后清缓存，强制按新状态重画 */
  function clearBlameCache() {
    blameCache.clear()
    blameInflight.clear()
  }

  return { refreshBlame, clearBlameCache }
}
