// 命令面板结果的分组编排：最佳匹配置顶、跨组去重、分组动态排序。
//
// 这三件事都必须拿到「所有分组的并集」才能做对，所以留在编排侧而不进 matcher：
// 去重要跨组删重复项，排序要同时看到所有 type。

import type { ResultGroup, SearchResult } from './types'

/** 组内统一权重：命中分 + 封顶频次（matcher 已把封顶频次算进 rankScore，缺省回退裸分）。
 *  与 matchers.ts 的 unifiedScore 同口径——那里给 matcher 排序用，这里给跨组比较用。 */
function unifiedWeight(r: SearchResult): number {
  return (r.rankScore ?? (r.score || 0)) + Math.min(20, r.frecencyScore || 0)
}

// 同一实体的稳定标识：最佳匹配置顶后，要把这些条目从原分组里摘掉，
// 否则同一条目会同时出现在「最佳匹配」和它自己的分组里。
function dedupKey(r: SearchResult): string {
  // AI 兜底项的 label 就是用户输入本身，可能与其它结果的 label 撞车；
  // 固定键保证它不会被「最佳匹配去重」从自己的分组里误删。
  if (r.type === 'ai-ask') return 'ai-ask'
  if (r.pluginId && r.pluginCommandId) return 'plugin:' + r.pluginId + '.' + r.pluginCommandId
  if (r.item?.id) return 'item:' + r.item.id
  if (r.note?.id) return 'note:' + r.note.id
  if (r.todo?.id) return 'todo:' + r.todo.id
  if (r.cmd?.id) return 'cmd:' + r.cmd.id
  if (r.appPath) return 'app:' + r.appPath
  // 场景 / 集合用「类型 + 条目 id」，新建动作用 kind：否则同名场景只能留一条，
  // 且 best match 会把两条新建动作按 label 之外的键算成重复。
  if (r.navTarget) return r.type + ':' + r.navTarget
  if (r.createKind) return 'create:' + r.createKind
  return r.label
}

/**
 * 把「用户明确指了它」的高相关结果提到最前面的「最佳匹配」分组，并原地把被提走的
 * 条目从各自原分组里删掉。无命中时不动 groups。
 *
 * 资格判定不能只看裸分数（2026-11-03）：
 *   - 72 分的内容嗅探命中减去插件惩罚 3 就掉到 70 以下，等于把「粘 JSON 命中插件」
 *     这条通道整个关掉；
 *   - 反过来，75 分的「标题前缀」是顺手扫到的命中，敲单字母时能把最佳匹配塞满
 *     一堆不相干的插件。
 * 所以插件（带 matchType 的结果）按**命中类型**取资格，非插件结果仍按分数。
 *
 * 刻意排除 clipboard-action：它是同一件事的旁路动作（打开/存为/编码），进最佳匹配
 * 反而把「打开链接」重复三遍。
 *
 * calculator 不排除：`=1+1` 那条走 stop 提前返回，压根到不了这里；能到这里的只有
 * 单位换算（94 分）—— 用户敲「10km to mi」要的就是这个现算出来的结果，它必须排在
 * 插件的同类命令之前。
 */
const BEST_MATCH_PENALTY: Record<string, number> = { plugin: 3 }

// 有资格进「最佳匹配」的命中类型：都是「用户明确指了这条」的口径。
// 没列的（prefix 标题前缀 / contains 标题包含 / pinyin / fuzzy / desc …）留在各自分组里。
const BEST_MATCH_TYPES = new Set([
  'exact', 'keyword', 'alias', 'match pattern', 'pattern short', 'slash', 'content',
])

// 插件排序轻惩罚只影响最佳匹配**内部**的先后（保住「应用/条目排在插件之前」的体感），
// 不参与资格判定 —— 否则 72 分的 content 命中永远进不来。
//
// 排序基准优先取 matcher 算好的 rankScore（含频次加权），没有再回退裸分：
// 否则「组内按加权排、best 按裸分排」会让同一条命令在两处的位次不一致。
function bestMatchWeight(r: SearchResult): number {
  return (r.rankScore ?? (r.score || 0)) - (BEST_MATCH_PENALTY[r.type] ?? 0)
}

function bestMatchEligible(r: SearchResult): boolean {
  if ((r.score || 0) < 70) return false
  if (r.matchType) return BEST_MATCH_TYPES.has(r.matchType)
  return true
}

export function injectBestMatch(groups: ResultGroup[], t: (k: string, n?: Record<string, unknown> | number | string) => string): void {
  const bestMatch: SearchResult[] = []
  for (const g of groups) {
    if (g.type === 'clipboard-action') continue
    for (const r of g.results) {
      if (bestMatchEligible(r)) bestMatch.push(r)
    }
  }
  if (bestMatch.length === 0) return

  bestMatch.sort((a, b) => bestMatchWeight(b) - bestMatchWeight(a))
  const show = bestMatch.slice(0, 6)
  const dedupIds = new Set(show.map(dedupKey))
  // 去重作用于所有分组：app/note/system/url 命中 ≥70 时也会进入最佳匹配，
  // 若只在 plugin/item 分组里过滤，它们仍会同时出现在两组中造成重复。
  for (const g of groups) {
    g.results = g.results.filter(r => !dedupIds.has(dedupKey(r)))
  }
  groups.unshift({ type: 'best', label: t('cmdBestMatch'), results: show })
}

// 组间静态优先级：只做动态组序的**同分 tiebreak**，不再决定主顺序。
//
// 2026-12-09 统一检索层：原来组间顺序完全由这张表硬编码（文件恒最后、导航在
// 应用前……），「按相关度合并排序」无从谈起——一个 100 分的文件命中永远排在
// 一组 55 分的弱命中后面。现在组权重 = 组内最高统一分，最相关的组整体浮到顶；
// 这张表退到「两组最高分相同」时保留原有的语义偏好（应用 > 条目 > 待办 > 笔记…）。
//
// 每组内部的排序统一为统一权重口径（matchers.ts 逐 matcher 已改），这里不再
// 重排组内——es.exe 的文件序、剪贴板动作的 100/99/98/97 都是有语义的次序。
const GROUP_PRIORITY: Record<string, number> = {
  best: 0,
  'clipboard-action': 1,
  calculator: 2,
  url: 3,
  // 「快速导航」排在应用之前：Ctrl+K 里敲页面名时，用户要的是软件内部的那一个页，
  // 而不是同名的已安装应用。
  nav: 3.5,
  app: 4,
  item: 5,
  // 场景 / 集合紧跟项目条目：同属工作空间，敲名字时该挨在一起
  scene: 5.2,
  collection: 5.4,
  'quicklink-inline': 6,
  todo: 6.5,
  note: 7,
  'clipboard-entry': 7.2,
  kb: 7.4,
  system: 8,
  env: 8.5,
  // 新建动作是明确的动作，排在实体结果之后、插件之前
  create: 8.7,
  plugin: 9,
  file: 9.5,
  // 两条兜底动作恒在最后：先「存成笔记」，再「问问 AI」。
  // 两者得分都是 1（不抢任何类别的位次），同分时靠这张表定先后——顺序改了
  // 「没搜到」时的默认落点就变了（默认选中项在第一条兜底上）。
  'note-save': 9.7,
  'ai-ask': 9.9,
}

/** 组权重 = 组内最高统一分。空组不会被排到（dropEmptyGroups 在前），
 *  防御性给 -1 让空组沉底而不是 NaN 打乱比较。 */
function groupWeight(g: ResultGroup): number {
  let w = -1
  for (const r of g.results) {
    const v = unifiedWeight(r)
    if (v > w) w = v
  }
  return w
}

/**
 * 丢掉空分组。
 *
 * 必须放在 injectBestMatch 之后：唯一命中的那一条被提到「最佳匹配」后，
 * 原分组会留下一个空壳，渲染出来就是「应用程序 0」这种看起来像坏了的标题。
 */
export function dropEmptyGroups(groups: ResultGroup[]): void {
  for (let i = groups.length - 1; i >= 0; i--) {
    if (groups[i].results.length === 0) groups.splice(i, 1)
  }
}

/**
 * 动态组序：组权重（组内最高统一分）降序，同分回退 GROUP_PRIORITY 静态表；
 * 「最佳匹配」恒第一（它是合并流的头部，不该被任何单组压下去）。
 * JS sort 稳定，同权重同优先级保持入列顺序。
 */
export function sortGroups(groups: ResultGroup[]): void {
  groups.sort((a, b) => {
    if (a.type === 'best') return -1
    if (b.type === 'best') return 1
    const wa = groupWeight(a)
    const wb = groupWeight(b)
    if (wa !== wb) return wb - wa
    return (GROUP_PRIORITY[a.type] ?? 99) - (GROUP_PRIORITY[b.type] ?? 99)
  })
}
