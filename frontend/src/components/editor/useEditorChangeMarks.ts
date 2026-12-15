// 编辑器 gutter 上的「git 未提交改动」行标记。
//
// 从 EditorPage.vue 抽出来的：这段逻辑只依赖一个「要不要显示」的开关和一个标签的
// 路径/摘要，与标签管理、保存、SCM 面板都不耦合，也因此带来一整套难缠的并发问题
// （缓存、在飞合并、按标签判新旧）—— 放在 4000 行的页面里没人敢改。
import { ref, type Ref } from 'vue'
import { GitFileDiff, GitRepoRoot } from '../../../bindings/quickdock/services/git/gitservice'
import { unwrap } from '../../utils/api'
import { changeMarksFromDiff, type ChangeMark } from '../../utils/editorChangeMarks'
import { relUnder } from '../../utils/editorPath'

/** 只需要标签上这几个字段；页面里的 Tab 结构上满足它，不必为此搬 Tab 定义 */
export interface ChangeMarkTarget {
  path: string
  digest: string
  modTime: string
  size: number
  preview: boolean
  diff: unknown
  aiDiff: unknown
  untitled: boolean
  loading: boolean
  error: string
}

/**
 * Git 未提交改动的行标记：走 GitFileDiff 的 head 维度（与 SCM 列表、diff 标签
 * 同一口径），只把 unified diff 的 + 侧行号翻译成 gutter 上的一条竖线。
 * 每次打开/保存/切回标签各算一次，按内容摘要缓存；非 git 文件静默跳过。
 */
export function useEditorChangeMarks(showChangeMarks: Ref<boolean>) {
  /** 空数组（共享同一个引用）：表示「这个文件没有标记」 */
  const NO_MARKS: ChangeMark[] = []
  const changeMarks = ref<Record<string, ChangeMark[]>>({})
  /**
   * 改动行标记的缓存，key 带 digest/modTime/size —— 每存一次盘就是一条新记录。
   * 不设上限的话，一个开着一天的会话会随保存次数一路涨（每条是这一整个文件的
   * ChangeMark 数组）。按插入顺序淘汰旧条目：最近用到的 key 会被后面的命中刷新
   * 到队尾，被挤掉的永远是「早就不再看的老版本」。
   */
  const changeMarkCache = new Map<string, ChangeMark[]>()
  const CHANGE_MARK_CACHE_MAX = 200
  /**
   * 每个标签自己的请求序号。
   *
   * 早先是一个全局计数器：A 的请求发出后切到 B，B 又把计数器加一，于是 A 的结果
   * 落地时「序号对不上」被整条丢掉——A 切回来才有标记，而且切回来那次还得再算一遍。
   * 现在按 path 判新旧，只和自己较劲：后发的同标签请求覆盖先发的，别的标签互不干扰。
   */
  const changeSeqByPath = new Map<string, number>()
  /**
   * 同一个 key 正在飞的请求。
   *
   * 打开一个文件的同一瞬间会由三条路各调一次 refreshChangeMarks（load 读完、
   * watch(active) 切过去、onPaneReady 内核就绪），三条都在缓存被填之前出发，
   * 于是同一个文件并发 spawn 三组 `git rev-parse` + `git diff`。这里按 key 合并：
   * 后到的直接等前一个的 Promise。
   */
  const changeMarkInflight = new Map<string, Promise<ChangeMark[]>>()

  /** 只更新单个 key，避免每次展开新对象触发所有依赖 changeMarks 的子组件重渲染 */
  function setChangeMarks(path: string, marks: ChangeMark[]) {
    changeMarks.value[path] = marks
  }

  /** 关掉标签时把它的标记一起摘掉，别让已关闭文件的数组一直挂在响应式对象上 */
  function dropChangeMarks(path: string) {
    delete changeMarks.value[path]
    changeSeqByPath.delete(path)
  }

  /** 真正去问 git 的那一趟（仓库探测 + diff），结果进缓存 */
  async function fetchChangeMarks(path: string, key: string): Promise<ChangeMark[]> {
    const rr = unwrap<{ root: string; inside: boolean }>(await GitRepoRoot(path))
    if (!rr?.inside || !rr.root) return NO_MARKS
    const rel = relUnder(rr.root, path).replace(/\\/g, '/')
    if (!rel) return NO_MARKS
    const d = unwrap<{ diff: string }>(await GitFileDiff(rr.root, rel, 'head'))
    const marks = changeMarksFromDiff(d?.diff ?? '')
    // Map 保插入序：已有的 key 先删再塞，才能让「刚用到的那条」落到队尾
    changeMarkCache.delete(key)
    changeMarkCache.set(key, marks)
    if (changeMarkCache.size > CHANGE_MARK_CACHE_MAX) {
      const oldest = changeMarkCache.keys().next().value
      if (oldest !== undefined) changeMarkCache.delete(oldest)
    }
    return marks
  }

  async function refreshChangeMarks(tab: ChangeMarkTarget) {
    const clear = () => { setChangeMarks(tab.path, NO_MARKS) }
    if (!showChangeMarks.value || tab.preview || tab.diff || tab.aiDiff || tab.untitled || tab.loading || tab.error) {
      clear()
      return
    }
    const path = tab.path
    const key = `${path}|${tab.digest}|${tab.modTime}|${tab.size}`
    const cached = changeMarkCache.get(key)
    if (cached) {
      // 命中也要挪到队尾，否则「一直用着的那份」会被当成最旧的先淘汰掉
      changeMarkCache.delete(key)
      changeMarkCache.set(key, cached)
      setChangeMarks(path, cached)
      return
    }
    let inflight = changeMarkInflight.get(key)
    if (!inflight) {
      inflight = fetchChangeMarks(path, key).finally(() => changeMarkInflight.delete(key))
      changeMarkInflight.set(key, inflight)
    }
    const seq = (changeSeqByPath.get(path) ?? 0) + 1
    changeSeqByPath.set(path, seq)
    try {
      const marks = await inflight
      if (changeSeqByPath.get(path) === seq) setChangeMarks(path, marks)
    } catch {
      // 仓库探测失败 / 没装 git / 文件刚被删：与 SCM 面板同口径静默降级
      if (changeSeqByPath.get(path) === seq) clear()
    }
  }

  /** 菜单里「显示未提交改动」开关切换后：缓存与在飞请求一起作废，让所有标签重算 */
  function clearChangeMarkCache() {
    changeMarkCache.clear()
    changeMarkInflight.clear()
    changeSeqByPath.clear()
  }

  return { NO_MARKS, changeMarks, refreshChangeMarks, dropChangeMarks, clearChangeMarkCache }
}
