// 命令面板检索的「分组匹配器」。
//
// 每个 matcher 只回答一个问题：「这个类别的数据里有哪些命中一行 query」。
// 它们不持有状态、不碰 Vue ref（数据与回调都由 MatchCtx 显式传入），
// 因此可以逐条单测，也不会因为某个类别的改动牵动别的类别。
//
// 之前的形态是一个 395 行的 groupedResults computed，里面 12 段循环依次内联，
// 共用一个 seen 去重集。现在把 12 段搬到这里，编排（顺序、去重集、best-match
// 注入、分组排序）留在 useCommandSearch。
//
// 关键约束：**seen 是跨 matcher 共享的**，所以调用顺序有意义 —— 同一个条目
// 先被哪个 matcher 认领，就只出现在那个分组里。MATCHERS 的数组顺序即执行顺序，
// 与原先的内联顺序逐条对齐，不要随意重排。

import type { Component } from 'vue'
import { Puzzle, Play, Power, Gauge, ListChecks, FolderKanban, FolderOpen, FileText, GitBranch, SquareTerminal, Sparkles, ClipboardList, BookOpen, NotebookPen } from '@lucide/vue'
import { commandTitle, pluginName } from '../../utils/localize'
import { evaluate, format, convertExpression } from '../../utils/calc'
import type { CollectionItem, EnvRuntimeInfo, EnvServiceStatus } from '../../types'
import type { PluginCmdIndex, PluginScore } from '../usePluginIndex'
import { ENV_GROUP_ALIASES, ENV_RUNTIME_ALIASES, todoSubtitle } from './types'
import type { CmdNote, CmdTodo, CmdClipboardHit, CmdKBHit, LcIndex, NavSearchItem, ResultGroup, SearchResult } from './types'
import { ITEM_TYPE, APP_CATEGORY_OTHER, APP_CATEGORY_SYSTEM } from '../../constants/itemTypes'

export interface MatchCtx {
  q: string
  qLC: string
  /** 跨 matcher 共享的去重集：同一实体只归属第一个认领它的分组 */
  seen: Set<string>
  t: (key: string, n?: Record<string, unknown> | number | string) => string
  locale: string
  /** 预计算的小写化索引（与 query 无关，见 types.ts） */
  lc: LcIndex
  backendItems: CollectionItem[]
  backendNotes: CmdNote[]
  backendTodos: CmdTodo[]
  // 统一检索层新增两路：剪贴板历史文本 / 知识库命中块（均无本地池，全靠后端）
  backendClipboard: CmdClipboardHit[]
  backendKb: CmdKBHit[]
  fileResults: SearchResult[]
  clipboardUrlSource: string
  /** 「快速导航」候选（registry 里带 component 的内容页，已由编排层筛好） */
  navItems: NavSearchItem[]
  pluginCmdIndex: PluginCmdIndex[]
  envRuntimes: EnvRuntimeInfo[]
  envStatuses: Record<string, EnvServiceStatus>
  envMgmt: Record<string, boolean>
  pluginIcons: Record<string, string>
  frecencyScore: (key: string) => number
  pinyinMatch: (text: string, queryLC: string, cacheKey?: string) => boolean
  itemIcon: (item: CollectionItem) => Component
  appIcon: (name: string) => Component
  calcPluginScore: (idx: PluginCmdIndex, q: string, qLC: string) => PluginScore
}

export interface MatchOutcome {
  groups: ResultGroup[]
  /** 命中后终止后续 matcher（如 `=1+1` 算出来了就别再去搜条目） */
  stop?: boolean
}

/**
 * 查询按空白拆词，逐词 AND（所有词都命中才算命中，单字符词也参与）。
 * 标题类条目（笔记 / 待办）共用这个口径，与笔记页搜索一致；
 * 命令 / 别名类条目不拆词——它们匹配的是命令名、前缀这类短标签，整串才有意义。
 */
function queryWords(qLC: string): string[] {
  return qLC.split(/\s+/).filter(Boolean)
}

export type Matcher = (ctx: MatchCtx) => MatchOutcome | null

// ---- 统一打分（2026-12-09 统一检索层）----
//
// 之前每个 matcher 各排各的：items 按类型权重+分数、notes 纯频次、apps 纯频次、
// system 不排——同一个「相关度」在不同分组里是不同量纲，跨组比较无从谈起。
// 现在统一：rankScore = 命中分(0-100) + min(20, 频次)；组内排序、跨组比较、
// 「最佳匹配」内部排序都读这一个数（ranking.ts 的 unifiedWeight）。
//
// 频次封顶 20 而不是插件组的 30：频次是「你常用它」的加权，不是命中本身，
// 封顶后一条 60 分的包含命中加满频次也追不上 75 分的前缀命中——相关度优先，
// 这正是「默认按相关度合并排序」要的口径。
export function unifiedScore(r: SearchResult): number {
  return (r.rankScore ?? r.score ?? 0) + Math.min(20, r.frecencyScore || 0)
}

/** matcher 侧的入列权重：命中分 + 封顶频次（频次有值才加，一次算好写进 rankScore） */
function weighted(score: number, frecency?: number): number {
  return score + Math.min(20, frecency || 0)
}

/**
 * 后端检索路的位置分桶。后端（FTS5 rank / bm25 / created_at）已排好序，位置即
 * 相关度档位：头部 3 条 68（强于 60 的包含命中、弱于 75 的前缀命中），中部 10
 * 条 60，其余 55。不做 bm25 精确换算——bm25 是无上界的相对值，跨表不可比，
 * 分桶给出的档位对「合并排序」已经足够。
 */
function backendHitScore(pos: number): number {
  return pos < 3 ? 68 : pos < 10 ? 60 : 55
}

// 0. 单位换算（「10km to mi」这类），与 1 共用 calculator 分组
export function matchConvert(ctx: MatchCtx): MatchOutcome | null {
  const conv = convertExpression(ctx.q)
  if (!conv) return null
  return {
    groups: [{
      type: 'calculator',
      label: ctx.t('cmdGroupCalc'),
      // 94：内置换算比插件的同类命令（93 档）优先。用户敲「10km to mi」要的是这个
      // 现算出来的结果，不是一台要再点一次的换算器。
      results: [{ type: 'calculator', label: conv.text, desc: ctx.t('calcHint'), calcResult: conv.text, score: 94 }],
    }],
  }
}

// 1. 计算器（`=` 前缀）
export function matchCalculator(ctx: MatchCtx): MatchOutcome | null {
  if (!ctx.q.startsWith('=')) return null
  try {
    const result = evaluate(ctx.q.slice(1))
    const groups: ResultGroup[] = []
    if (result !== undefined && result !== null) {
      groups.push({
        type: 'calculator',
        label: ctx.t('cmdGroupCalc'),
        results: [{
          type: 'calculator',
          label: `${ctx.q} = ${format(result, { precision: 14 })}`,
          desc: ctx.t('calcHint'),
          calcResult: String(result),
        }],
      })
    }
    // 只要 evaluate 没抛异常就终止：`=abc` 算不出东西也不该继续去搜条目
    // （这是原实现的行为，`return groups` 在 if 之外）
    return { groups, stop: true }
  } catch {
    // 表达式非法：当作普通查询继续往下走
    return null
  }
}

// 2. URL 检测
export function matchUrl(ctx: MatchCtx): MatchOutcome | null {
  const { q } = ctx
  let isUrl = false
  let urlStr = q
  if (/^https?:\/\//i.test(q)) {
    isUrl = true
  } else if (/^[a-z0-9][-a-z0-9]*\.[a-z]{2,}(\/|$)/i.test(q) && !/^[\d+\-*/().%^, ]+$/.test(q)) {
    isUrl = true
    urlStr = 'https://' + q
  }
  if (!isUrl) return null
  return {
    groups: [{
      type: 'url',
      label: '🌐 ' + ctx.t('cmdGroupWeb'),
      // 96：粘一条链接进来，回车就该用浏览器打开它。低于标题等值（100），
      // 但要压过插件的正则内容命中（93）——否则回车打开的是某个插件，不是链接。
      results: [{ type: 'url', label: ctx.t('cmdOpenUrl'), desc: urlStr, url: urlStr, score: 96 }],
    }],
  }
}

// 2b. 快速导航（软件内部页面）：回车跳到主窗口对应页，并让它成为选中态。
//
// 候选由编排层决定（ctx.navItems）：内容页与独立窗口入口（ssh / dsh）都在内。
// 后两者执行时同样交回主窗口，由 setPage 的 activate 分发唤起窗口——面板不直接
// 调 openSsh/openDsh，那些方法只存在于主窗口的 PageContext 里。
// 过滤在编排层做（matcher 不 import registry —— 后者静态引了
// WorkspacePage.vue，会把整个 SFC 编译链拖进这个纯函数模块）。
//
// 匹配文本只有两项：本地化后的页面名 + registry 的英文 id（面板里也能敲英文）。
export function matchNav(ctx: MatchCtx): MatchOutcome | null {
  const { qLC, seen } = ctx
  const navResults: SearchResult[] = []

  for (const e of ctx.navItems) {
    const k = 'nav:' + e.id
    if (seen.has(k)) continue
    const label = ctx.t(e.labelKey)
    const labelLC = label.toLowerCase()
    const idLC = e.id.toLowerCase()
    const score =
      labelLC === qLC ? 100
        : labelLC.startsWith(qLC) || idLC.startsWith(qLC) ? 75
          : labelLC.includes(qLC) || idLC.includes(qLC) ? 60
            : ctx.pinyinMatch(label, qLC, k) ? 50 : 0
    if (!score) continue
    seen.add(k)
    navResults.push({
      type: 'nav',
      label,
      desc: ctx.t('cmdNavHint'),
      icon: e.icon,
      navPage: e.id,
      score,
    })
  }

  if (navResults.length === 0) return null
  navResults.sort((a, b) => (b.score || 0) - (a.score || 0))
  return { groups: [{ type: 'nav', label: ctx.t('cmdGroupNav'), results: navResults }] }
}

// 3. 项目条目（含后端 FTS 兜底）
export function matchItems(ctx: MatchCtx): MatchOutcome | null {
  const { qLC, seen } = ctx
  const itemResults: SearchResult[] = []

  for (const e of ctx.lc.items) {
    const item = e.item
    if (seen.has(item.id)) continue
    if (!(e.nameLC.includes(qLC) || e.valueLC.includes(qLC) || ctx.pinyinMatch(item.name, qLC, 'i:' + item.id))) continue
    seen.add(item.id)
    const isQuicklink = !!item.value && item.value.includes('{query}')
    const itemScore =
      e.nameLC === qLC ? 100
        : e.nameLC.startsWith(qLC) ? 75
          : e.nameLC.includes(qLC) ? 60
            : e.valueLC.includes(qLC) ? 55 : 0
    const frec = ctx.frecencyScore('item:' + item.id)
    itemResults.push({
      type: isQuicklink ? 'quicklink' : 'item',
      label: item.name,
      desc: item.value || '',
      icon: ctx.itemIcon(item),
      iconBase64: item.icon || undefined,
      item,
      frecencyScore: frec,
      score: itemScore,
      rankScore: weighted(itemScore, frec),
    })
  }

  // 3a. 后端 FTS 兜底：本地池上限之外的条目（见 useCommandSearch 里 backendItems 注释）。
  // 后端已按 rank 排好序，相关度用位置分桶（backendHitScore），不再一律 55——
  // 头部命中应该和本地的前缀命中（75）掰手腕，尾巴命中排到包含命中（60）之后。
  for (const [i, item] of ctx.backendItems.entries()) {
    if (seen.has(item.id)) continue
    seen.add(item.id)
    const isQuicklink = !!item.value && item.value.includes('{query}')
    const frec = ctx.frecencyScore('item:' + item.id)
    itemResults.push({
      type: isQuicklink ? 'quicklink' : 'item',
      label: item.name,
      desc: item.value || '',
      icon: ctx.itemIcon(item),
      iconBase64: item.icon || undefined,
      item,
      frecencyScore: frec,
      score: backendHitScore(i),
      rankScore: weighted(backendHitScore(i), frec),
    })
  }

  // 应用类型条目小幅优先（+8，原 +1000 会把应用顶到跨组比较的另一个量纲上，
  // 让 item 组在动态组序里恒压过其它组——组序要的是可比的相关度，不是类别特权）；
  // 同权重时按统一权重（命中分 + 封顶频次）排。
  itemResults.sort((a, b) => {
    const wa = (a.item?.type === ITEM_TYPE.APP ? 8 : 0) + (a.rankScore || a.score || 0)
    const wb = (b.item?.type === ITEM_TYPE.APP ? 8 : 0) + (b.rankScore || b.score || 0)
    return wb - wa
  })
  if (itemResults.length === 0) return null
  return { groups: [{ type: 'item', label: ctx.t('cmdGroupItems'), results: itemResults }] }
}

// 3b. Quicklink 内联（把 query 灌进 {query} 占位符直接执行）
/** 超过这个长度的 query 不再往快速链接模板里灌：它本来只服务「敲个关键词去搜」。 */
const QUICKLINK_INLINE_MAX_QUERY = 60

export function matchQuicklinkInline(ctx: MatchCtx): MatchOutcome | null {
  const { qLC, seen } = ctx
  if (qLC.length <= 1 || /^\d+$/.test(qLC)) return null
  // 粘进来的一整段 JSON / SQL 也走不到这里：那类内容由插件的内容通道接，
  // 而这条通道会把原文塞进每个快速链接的 URL 模板 —— 一屏全是没人会点的候选。
  if (qLC.length > QUICKLINK_INLINE_MAX_QUERY) return null

  const qlResults: SearchResult[] = []
  for (const e of ctx.lc.items) {
    const item = e.item
    if (!item.value || !item.value.includes('{query}')) continue
    // 注意：这里**不**往 seen 里写。条目分组若已认领就跳过；若没命中（query 不匹配
    // 条目名），它仍可以以「把 query 填进模板」的形式出现。
    if (seen.has(item.id)) continue
    const resolved = item.value.replace(/\{query\}/g, qLC)
    qlResults.push({
      type: 'quicklink-inline',
      label: item.name,
      desc: resolved,
      icon: ctx.itemIcon(item),
      iconBase64: item.icon || undefined,
      item,
      inlineQuery: qLC,
    })
  }
  if (qlResults.length === 0) return null
  return { groups: [{ type: 'quicklink-inline', label: ctx.t('cmdGroupQuicklink'), results: qlResults.slice(0, 3) }] }
}

// 4. 笔记（含后端全文兜底）
export function matchNotes(ctx: MatchCtx): MatchOutcome | null {
  const { qLC, seen } = ctx
  // 空格拆词、逐词 AND（单字符词也参与）：以前整串当一个子串，
  // 「周报 周五」这类词组合在标题里不会有完整的那一串，恒 0 结果。
  const words = queryWords(qLC)
  const noteResults: SearchResult[] = []

  for (const e of ctx.lc.notes) {
    const n = e.note
    // 词级命中：一个词命中 名称 / 正文 / 拼音 之一即可，词与词之间 AND
    const wordHit = (w: string) =>
      e.nameLC.includes(w) || e.contentLC.includes(w) || ctx.pinyinMatch(n.name || n.keyword || '', w, 'n:' + n.id)
    if (!words.every(wordHit)) continue
    if (seen.has('note-' + n.id)) continue
    seen.add('note-' + n.id)
    const nameHasAll = words.every(w => e.nameLC.includes(w))
    const namePrefixAll = words.every(w => e.nameLC.startsWith(w))
    const score =
      e.nameLC === qLC ? 100
        : namePrefixAll ? 75
          : nameHasAll ? 60
            : words.every(w => e.contentLC.includes(w)) ? 55 : 50
    const frec = ctx.frecencyScore('note:' + n.id)
    noteResults.push({
      type: 'note',
      label: n.name || n.keyword,
      desc: (n.content || '').slice(0, 80),
      note: n,
      frecencyScore: frec,
      score,
      rankScore: weighted(score, frec),
    })
  }

  // 4a. 后端全文兜底：内容/标签命中而本地扫描漏掉的笔记（本地只扫名称 + 拼音）。
  // 同 items 的兜底口径：位置分桶而不是一律 60/55。
  for (const [i, n] of ctx.backendNotes.entries()) {
    if (seen.has('note-' + n.id)) continue
    seen.add('note-' + n.id)
    const frec = ctx.frecencyScore('note:' + n.id)
    noteResults.push({
      type: 'note',
      label: n.name || n.keyword,
      desc: (n.content || '').slice(0, 80),
      note: n,
      frecencyScore: frec,
      score: backendHitScore(i),
      rankScore: weighted(backendHitScore(i), frec),
    })
  }

  // 原来纯按频次排：一条 100 分的标题等值命中会被三条常打开的 60 分命中压到
  // 底下——相关度优先，频次只做封顶加权（unifiedScore 口径）。
  noteResults.sort((a, b) => (b.rankScore || b.score || 0) - (a.rankScore || a.score || 0))
  if (noteResults.length === 0) return null
  return { groups: [{ type: 'note', label: ctx.t('cmdGroupNotes'), results: noteResults }] }
}

// 4b. 待办（唯一来源就是后端检索：本地没有待办池）
export function matchTodos(ctx: MatchCtx): MatchOutcome | null {
  const { qLC, seen } = ctx
  // 与笔记同口径：空格拆词、逐词 AND，全部命中标题才展示，单字符词也参与。
  // 以前整串比对且带 50 分兜底——后端返回的行即使标题一个词都不含
  // （只是 note/tags 命中）也照列；词组合「买 年货」则恒空。
  const words = queryWords(qLC)
  const todoResults: SearchResult[] = []
  for (const td of ctx.backendTodos) {
    if (seen.has('todo-' + td.id)) continue
    const titleLC = (td.title || '').toLowerCase()
    if (!words.every(w => titleLC.includes(w))) continue
    seen.add('todo-' + td.id)
    const score = titleLC === qLC ? 100 : words.every(w => titleLC.startsWith(w)) ? 75 : 60
    todoResults.push({
      type: 'todo',
      label: td.title,
      icon: ListChecks,
      desc: todoSubtitle(td, ctx.t),
      todo: td,
      score,
      rankScore: score,
    })
  }
  todoResults.sort((a, b) => (b.rankScore || 0) - (a.rankScore || 0))
  if (todoResults.length === 0) return null
  return { groups: [{ type: 'todo', label: ctx.t('cmdGroupTodos'), results: todoResults }] }
}

// 4.5 Git 仓库：按仓库名 / 路径命中，回车切到 Git 页并停在该仓库。
//
// 与 notes / todos 同级：这类结果的意义是「跳到一个具体对象」，不是启动程序。
// 去重键用 path 而不是 name —— 两个不同目录可以有同名项目，按名字做键会让
// 后一个仓库在搜索里彻底消失；展示仍用 name，用户记的是项目名不是绝对路径。
export function matchRepos(ctx: MatchCtx): MatchOutcome | null {
  const { qLC, seen } = ctx
  const rows: SearchResult[] = []

  for (const e of ctx.lc.repos || []) {
    const r = e.repo
    const key = 'repo:' + r.path
    if (seen.has(key)) continue
    const score =
      e.nameLC === qLC ? 100
        : e.nameLC.startsWith(qLC) ? 75
          : e.nameLC.includes(qLC) || e.pathLC.includes(qLC) ? 60
            : ctx.pinyinMatch(r.name, qLC, key) ? 50 : 0
    if (!score) continue
    seen.add(key)
    rows.push({
      type: 'repo',
      label: r.name,
      desc: r.path,
      icon: GitBranch,
      repoPath: r.path,
      score,
      rankScore: score,
    })
  }

  rows.sort((a, b) => (b.score || 0) - (a.score || 0))
  if (rows.length === 0) return null
  return { groups: [{ type: 'repo', label: ctx.t('cmdGroupRepos'), results: rows }] }
}

// 4.6 SSH 主机：按主机名 / user@host:port 命中，回车打开终端并直连。
//
// 副标题用 user@host:port 而不是一句固定说明：同名主机（测试/生产各一台）只能
// 靠地址区分，用户自己也是这么认的。
export function matchSshHosts(ctx: MatchCtx): MatchOutcome | null {
  const { qLC, seen } = ctx
  const rows: SearchResult[] = []

  for (const e of ctx.lc.sshHosts || []) {
    const h = e.host
    const key = 'ssh:' + h.id
    if (seen.has(key)) continue
    const score =
      e.nameLC === qLC ? 100
        : e.nameLC.startsWith(qLC) ? 75
          : e.nameLC.includes(qLC) || e.targetLC.includes(qLC) ? 60
            : ctx.pinyinMatch(h.name, qLC, key) ? 50 : 0
    if (!score) continue
    seen.add(key)
    rows.push({
      type: 'ssh',
      label: h.name,
      desc: h.user ? `${h.user}@${h.host}:${h.port}` : `${h.host}:${h.port}`,
      icon: SquareTerminal,
      sshHostId: h.id,
      score,
      rankScore: score,
    })
  }

  rows.sort((a, b) => (b.score || 0) - (a.score || 0))
  if (rows.length === 0) return null
  return { groups: [{ type: 'ssh', label: ctx.t('cmdGroupSsh'), results: rows }] }
}

// 5. 已安装应用
export function matchApps(ctx: MatchCtx): MatchOutcome | null {
  const { qLC } = ctx
  const appResults: SearchResult[] = []

  for (const e of ctx.lc.apps) {
    const app = e.app
    // 别名的拼音必须给 cacheKey：原先这里裸调 pinyinMatch(a, qLC)，等于每次
    // query 变化都把所有应用的别名重新转一遍拼音 —— 别名是静态的，白烧。
    const aliasMatch = e.aliases.some((al, i) => al.lc.includes(qLC) || ctx.pinyinMatch(al.raw, qLC, 'alias:' + app.name + '#' + i))
    if (!(e.nameLC.includes(qLC) || ctx.pinyinMatch(app.name, qLC, 'a:' + app.name) || aliasMatch)) continue
    const appScore =
      e.nameLC === qLC ? 100
        : e.nameLC.startsWith(qLC) ? 75
          : aliasMatch ? 60
            : e.nameLC.includes(qLC) ? 60 : 0
    const frec = ctx.frecencyScore('app:' + app.name)
    appResults.push({
      type: 'app',
      label: app.name,
      desc: app.category !== APP_CATEGORY_OTHER && app.category !== APP_CATEGORY_SYSTEM ? app.category : app.path,
      icon: ctx.appIcon(app.name),
      iconBase64: app.iconBase64,
      appPath: app.path,
      appCategory: app.category,
      frecencyScore: frec,
      score: appScore,
      rankScore: weighted(appScore, frec),
    })
  }

  // 原来纯按频次排（命中分被无视）：敲全名「chrome」时 100 分的等值命中反而排
  // 在三条 60 分的常开应用后面。统一权重口径：命中分优先、频次封顶加权。
  appResults.sort((a, b) => (b.rankScore || b.score || 0) - (a.rankScore || a.score || 0))
  if (appResults.length === 0) return null
  // 30 条兜底（原来 8）：折叠交给每组「查看全部」，这里是防极端情况的硬顶。
  return { groups: [{ type: 'app', label: ctx.t('cmdGroupApps'), results: appResults.slice(0, 30) }] }
}

// 6. 系统命令
export function matchSystem(ctx: MatchCtx): MatchOutcome | null {
  const { qLC } = ctx
  const sysResults: SearchResult[] = []

  for (const e of ctx.lc.sys) {
    const cmd = e.cmd
    if (!(cmd.keywords.some(k => k.includes(qLC)) || e.labelLC.includes(qLC) || ctx.pinyinMatch(cmd.label, qLC, 'sys:' + cmd.id))) continue
    const sysScore =
      e.labelLC === qLC ? 100
        : e.labelLC.startsWith(qLC) ? 75
          : cmd.keywords.some(k => k === qLC) ? 90
            : cmd.keywords.some(k => k.startsWith(qLC)) ? 65
              : e.labelLC.includes(qLC) ? 60 : 0
    sysResults.push({ type: 'system', label: cmd.label, desc: cmd.desc, icon: cmd.icon, cmd, score: sysScore, rankScore: sysScore })
  }

  if (sysResults.length === 0) return null
  // 原来不排序（按系统命令声明顺序出列）：命中分没有参与位次，「设置」里三条
  // 同时命中时谁是前缀命中谁是包含命中全凭运气。统一权重口径。
  sysResults.sort((a, b) => (b.rankScore || 0) - (a.rankScore || 0))
  return { groups: [{ type: 'system', label: ctx.t('cmdGroupSystem'), results: sysResults }] }
}

// 7. 插件命令
/** 插件分组的展示上限：单字母查询下命中数能到 90+，不截断就是把整个面板铺满。 */
const MAX_PLUGIN_RESULTS = 30
/** 单字母查询的最低分：40/35/30（关键字包含 / 插件名 / 命令 id）这类弱命中一律不列。 */
const PLUGIN_MIN_SCORE_SINGLE_CHAR = 60
/** 斜杠发现通道的固定分：高于最佳匹配门槛（70），低于 keyword 等值（90）。 */
const SLASH_DISCOVERY_SCORE = 72
/** 斜杠浏览时的条数上限：前缀本来就是人工声明的少量入口，全列出来才有「可发现性」。 */
const SLASH_DISCOVERY_MAX = 80

/**
 * 插件组的排序权重：命中分 + 频次加权（频次封顶 30，权重 0.2，最多 +6 分）。
 *
 * 这个权重**同时**决定两件事：组内先后，以及「最佳匹配」内部的先后
 * （injectBestMatch 读的就是这个字段，见 ranking.ts）。原先 best 按裸分排、
 * 组内按 `score×0.7 + 频次×0.3` 排，同一个命令在两处的位次能对不上。
 *
 * 为什么写成「加」而不是原来的加权平均：加权平均把 93 分压成 65，和别的分组的
 * 裸分（应用 75 / 标题等值 100）不同量纲，best 里会莫名其妙沉底。加法的上限是
 * +6，正好压不过等值命中（100），频次再高也抢不走「用户就是敲了这个名字」那条。
 */
function pluginRankScore(score: number, frecency: number): number {
  return score + Math.min(30, frecency) * 0.2
}

export function matchPlugins(ctx: MatchCtx): MatchOutcome | null {
  const { q, qLC } = ctx
  const pluginResults: SearchResult[] = []
  // 内容嗅探命中共振抑制：一段 JSON 会让所有 keywords 含 json 的命令同分冒出来，
  // 按插件去重、每插件只留 1 条，避免一次粘贴铺满十几行同名命令。
  const seenContentPlugin = new Set<string>()

  const push = (
    idx: PluginCmdIndex, score: number, matchType: string,
    inlineInput?: string, hitText?: string,
  ) => {
    // 命中的输入太长时不拼进 label（长 SQL / 代码会把列表行撑爆，且内容已在
    // inlineInput 里完整带着）。这类命中只展示命令名，回车由执行器把文本交给插件。
    const showInline = !!inlineInput && inlineInput.length < 40
    const frecency = ctx.frecencyScore('plugin:' + idx.plugin.id + '.' + idx.cmd.id)
    pluginResults.push({
      type: 'plugin',
      label: showInline ? `${commandTitle(idx.cmd, ctx.locale)}: ${inlineInput}` : commandTitle(idx.cmd, ctx.locale),
      desc: pluginName(idx.plugin, ctx.locale)
        + (idx.cmd.hotkey ? `  ${idx.cmd.hotkey}` : '')
        + (idx.notRunning ? `  · ${ctx.t('pluginNotRunning')}` : ''),
      icon: Puzzle,
      iconBase64: ctx.pluginIcons[idx.plugin.id],
      pluginId: idx.plugin.id,
      pluginCommandId: idx.cmd.id,
      pluginHasFrontend: idx.plugin.hasFrontend,
      pluginNotRunning: idx.notRunning,
      acceptsInput: idx.cmd.acceptsInput,
      inlineInput,
      hitText,
      score,
      rankScore: pluginRankScore(score, frecency),
      matchType,
      frecencyScore: frecency,
    })
  }

  for (const idx of ctx.pluginCmdIndex) {
    const { score, matchType, inlineInput, hitText } = ctx.calcPluginScore(idx, q, qLC)
    if (score <= 0) continue
    // 敲一个字母时，几乎每条命令都能在某个字段里「包含」它：这些 40/35/30 分的
    // 弱命中没有指向性，只会把真正相关的结果挤出可见区。
    if (q.length <= 1 && score < PLUGIN_MIN_SCORE_SINGLE_CHAR) continue
    // 斜杠是「调命令」的显式语法：只认前缀通道（真命中 88/95/98 与发现通道 72）。
    // 别的通道在斜杠查询下全是噪声 —— disk-analyzer 的 keywords 里就有一个 '/'、
    // calcsheet 的正则也能匹配一个孤零零的 '/'，敲斜杠时它们反而排在真命令前面。
    if (q.startsWith('/') && matchType !== 'slash') continue
    if (matchType === 'content') {
      if (seenContentPlugin.has(idx.plugin.id)) continue
      seenContentPlugin.add(idx.plugin.id)
    }
    push(idx, score, matchType, inlineInput, hitText)
  }

  // 斜杠发现通道：prefix 本是插件侧声明的「可发现入口」，但原来只有把前缀敲全
  // （`/sql`）才命中，敲 `/` 或 `/s` 全是空列表 —— 用户根本不知道存在这些命令。
  // 这里把「prefix 以输入开头」的命令补进来；q 只有一个 `/` 时列出全部。
  // 已经进列表的（敲全前缀那条 95/98 分）不重复添加。
  if (q.startsWith('/')) {
    const added = new Set(pluginResults.map(r => r.pluginId + '.' + r.pluginCommandId))
    for (const idx of ctx.pluginCmdIndex) {
      const px = idx.cmd.prefix
      if (!px || !px.toLowerCase().startsWith(qLC)) continue
      const key = idx.plugin.id + '.' + idx.cmd.id
      if (added.has(key)) continue
      added.add(key)
      push(idx, SLASH_DISCOVERY_SCORE, 'slash')
    }
  }

  if (pluginResults.length === 0) return null
  // 组内按统一权重（含频次）排序：与「最佳匹配」用同一个数，两处位次不会打架
  pluginResults.sort((a, b) => (b.rankScore || 0) - (a.rankScore || 0))
  // 截断在排序之后：留下的是分数最高（+频次加权）的那批，被丢掉的本来就在底部。
  // 斜杠查询是例外：敲 `/` 就是来看「有哪些斜杠命令」的，37 条全列出来才有意义，
  // 截到 30 意味着有 7 条永远看不见（而且被截掉的正是频次低的那些，最需要被发现）。
  // 不填 totalCount —— 那个字段只服务「最近使用」的展开按钮，填在这里会给出一个
  // 点了没反应的展开箭头。
  const limit = q.startsWith('/') ? SLASH_DISCOVERY_MAX : MAX_PLUGIN_RESULTS
  return { groups: [{ type: 'plugin', label: ctx.t('cmdGroupPlugins'), results: pluginResults.slice(0, limit) }] }
}

// 7.5 环境管理运行时服务（启动 / 停止 / 启用管理后台 15672）
// 仅在 query 命中时展示：避免面板一开就铺满服务项（空 query 时编排层已提前返回）。
export function matchEnv(ctx: MatchCtx): MatchOutcome | null {
  const { qLC, t } = ctx
  const envKeyOf = (id: string, v: string) => id + ':' + v
  const statuses = ctx.envStatuses
  const envResults: SearchResult[] = []
  const startVerb = /启动|start|运行|开服|拉起/.test(qLC)
  const stopVerb = /停止|stop|停服|关停|关掉/.test(qLC)
  const mgmtVerb = /15672|管理后台|management|mgmt|管理面板/.test(qLC)

  for (const r of ctx.envRuntimes) {
    if (!r.hasService || r.installed.length === 0) continue
    // 运行中的版本（按已装版本逐一比对状态）
    const running = r.installed.find(ins => (ins.scope === 'linked' && r.id !== 'php') ? false : statuses[envKeyOf(r.id, ins.version)]?.running)
    const runningVersion = running?.version
    const startVersion = r.installed.find(i => i.active)?.version || r.installed[0].version
    const nameLC = r.name.toLowerCase()
    const idLC = r.id.toLowerCase()
    const aliasHit = (ENV_RUNTIME_ALIASES[r.id] || []).concat(ENV_GROUP_ALIASES[r.group] || []).some(a => {
      const aLC = a.toLowerCase()
      return aLC.includes(qLC) || ctx.pinyinMatch(a, qLC)
    })
    const nameHit = nameLC.includes(qLC) || idLC.includes(qLC) || ctx.pinyinMatch(r.name, qLC) || aliasHit
    if (!nameHit && !startVerb && !stopVerb && !mgmtVerb) continue

    const baseScore = nameLC === qLC ? 100 : idLC === qLC ? 95
      : nameLC.startsWith(qLC) ? 80 : idLC.startsWith(qLC) ? 75 : nameHit ? 60 : 50

    if (!runningVersion && (nameHit || startVerb)) {
      envResults.push({
        type: 'env',
        label: t('envStart') + ' ' + r.name,
        desc: startVersion + ' · ' + t('envNotRunning'),
        icon: Play,
        envRuntimeId: r.id,
        envVersion: startVersion,
        envAction: 'start',
        score: baseScore,
      })
    }
    if (runningVersion && (nameHit || stopVerb)) {
      envResults.push({
        type: 'env',
        label: t('envStop') + ' ' + r.name,
        desc: runningVersion + ' · ' + t('envRunning'),
        icon: Power,
        envRuntimeId: r.id,
        envVersion: runningVersion,
        envAction: 'stop',
        score: baseScore,
      })
    }
    // RabbitMQ 专属：运行中对节点启用/关闭管理后台插件（rabbitmq_management，端口 15672）
    if (r.id === 'rabbitmq' && runningVersion && (nameHit || mgmtVerb || (idLC === 'rabbitmq' && startVerb))) {
      const mgmtOn = ctx.envMgmt[runningVersion] === true
      envResults.push({
        type: 'env',
        label: mgmtOn ? t('rabbitmqDisableMgmt') : t('envEnableMgmt'),
        desc: runningVersion + ' · http://127.0.0.1:15672/',
        icon: Gauge,
        envRuntimeId: r.id,
        envVersion: runningVersion,
        envAction: 'mgmt',
        score: baseScore + 5,
      })
    }
  }

  if (envResults.length === 0) return null
  return { groups: [{ type: 'env', label: ctx.t('cmdGroupEnv'), results: envResults }] }
}

// 7.6 Everything 文件搜索（效率工具）
// fileResults 由 useCommandSearch 的 130ms 防抖异步填充，命中后编排层随 ref 变化自动重算。
// es.exe 已按文件名相关度排好序：位置分桶给分（原 50 分一刀切），让命中的文件组
// 也能参与动态组序——头部文件命中（68）会浮到弱相关分组之前，弱命中留在后段。
export function matchFiles(ctx: MatchCtx): MatchOutcome | null {
  const { seen } = ctx
  const hits = ctx.fileResults.filter((r) => {
    const k = 'file:' + (r.filePath || r.label)
    if (seen.has(k)) return false
    seen.add(k)
    return true
  }).map((r, i) => ({ ...r, score: backendHitScore(i), rankScore: backendHitScore(i) }))
  if (hits.length === 0) return null
  return { groups: [{ type: 'file', label: ctx.t('cmdGroupFiles'), results: hits }] }
}

// 7.7 场景 / 工作空间集合（侧栏能搜到、命令面板此前搜不到）。
//
// 与 items/notes 同构：面板唤起时拉一份全量本地池（见 usePaletteData.loadWorkspaceNodes），
// 匹配名称 / 描述 / 拼音，逐键输入不重复 toLowerCase。选中后由执行器切到 workspace 页
// 并定位到该条目（navTarget 带的是条目 id）—— 页面 id 复用 registry 里已有的 'workspace'，
// 后端 navigablePages 白名单因此无需改动。
//
// seen 用 'scene:' / 'collection:' 前缀，与 item / note 的键不冲突：同一个名字可能既是
// 场景又是条目，两条都应能出现在各自分组里。
export function matchScenes(ctx: MatchCtx): MatchOutcome | null {
  const { qLC, seen } = ctx
  const results: SearchResult[] = []
  for (const e of ctx.lc.scenes || []) {
    const s = e.scene
    const k = 'scene:' + s.id
    if (seen.has(k)) continue
    if (!(e.nameLC.includes(qLC) || e.descLC.includes(qLC) || ctx.pinyinMatch(s.name, qLC, k))) continue
    seen.add(k)
    const score =
      e.nameLC === qLC ? 100
        : e.nameLC.startsWith(qLC) ? 75
          : e.nameLC.includes(qLC) ? 60
            : e.descLC.includes(qLC) ? 55 : 50
    results.push({
      type: 'scene',
      label: s.name,
      desc: s.description || ctx.t('cmdNavHint'),
      icon: FolderKanban,
      navPage: 'workspace',
      navTarget: s.id,
      scene: s,
      score,
    })
  }
  results.sort((a, b) => (b.score || 0) - (a.score || 0))
  if (results.length === 0) return null
  return { groups: [{ type: 'scene', label: ctx.t('cmdGroupScenes'), results }] }
}

export function matchCollections(ctx: MatchCtx): MatchOutcome | null {
  const { qLC, seen } = ctx
  const results: SearchResult[] = []
  for (const e of ctx.lc.collections || []) {
    const c = e.collection
    const k = 'collection:' + c.id
    if (seen.has(k)) continue
    if (!(e.nameLC.includes(qLC) || e.descLC.includes(qLC) || ctx.pinyinMatch(c.name, qLC, k))) continue
    seen.add(k)
    const score =
      e.nameLC === qLC ? 100
        : e.nameLC.startsWith(qLC) ? 75
          : e.nameLC.includes(qLC) ? 60
            : e.descLC.includes(qLC) ? 55 : 50
    // 副标题补上所属场景名：同名集合挂在不同场景下时，光看名字分不清是哪一条。
    const sceneName = (ctx.lc.scenes || []).find(x => x.scene.id === c.sceneId)?.scene.name
    results.push({
      type: 'collection',
      label: c.name,
      desc: sceneName || c.description || ctx.t('cmdNavHint'),
      icon: FolderOpen,
      navPage: 'workspace',
      navTarget: c.id,
      collection: c,
      score,
    })
  }
  results.sort((a, b) => (b.score || 0) - (a.score || 0))
  if (results.length === 0) return null
  return { groups: [{ type: 'collection', label: ctx.t('cmdGroupCollections'), results }] }
}

// 7.8 新建动作：敲「新建笔记 / new note …」时给两条可执行项，回车进内联标题输入态。
//
// 触发用「别名以输入开头」或「输入以别名开头」，而不是裸 includes：
// 只敲「笔记」时该出现的是已有笔记列表，不该被「新建笔记」动作占住。
// 不写 seen：这两条是动作而非实体，与任何检索结果都不构成重复。
const NEW_ACTION_ALIASES: Record<'note' | 'todo', string[]> = {
  note: ['新建笔记', '新建文档', 'new note', 'add note', 'create note'],
  todo: ['新建待办', '新建任务', 'new todo', 'add todo', 'create todo'],
}

export function matchCreate(ctx: MatchCtx): MatchOutcome | null {
  const { qLC } = ctx
  if (qLC.length < 2) return null
  const results: SearchResult[] = []
  for (const kind of ['note', 'todo'] as const) {
    if (!NEW_ACTION_ALIASES[kind].some(a => a.startsWith(qLC) || qLC.startsWith(a))) continue
    results.push({
      type: 'create',
      createKind: kind,
      label: ctx.t(kind === 'note' ? 'cmdNewNote' : 'cmdNewTodo'),
      desc: ctx.t(kind === 'note' ? 'cmdNewNoteDesc' : 'cmdNewTodoDesc'),
      icon: kind === 'note' ? FileText : ListChecks,
      score: 78,
    })
  }
  if (results.length === 0) return null
  return { groups: [{ type: 'create', label: ctx.t('cmdGroupCreate'), results }] }
}

// 剪贴板智能路由：剪贴板里是 URL 且用户原样敲了它 → 给四个动作。
// 不进 MATCHERS：它要插到列表最前面（unshift），由编排层单独调用。
export function matchClipboard(ctx: MatchCtx): ResultGroup[] {
  const src = ctx.clipboardUrlSource
  if (!src || ctx.q !== src) return []
  const suggest: SearchResult[] = [
    { type: 'clipboard-action', clipAction: 'open-url', label: ctx.t('cmdOpenUrl'), desc: src, url: src, score: 100 },
    { type: 'clipboard-action', clipAction: 'save-url', label: ctx.t('cmdSaveAsItem'), desc: src, url: src, score: 99 },
    { type: 'clipboard-action', clipAction: 'encode-url', label: ctx.t('cmdEncodeUrl'), desc: ctx.t('cmdEncodeUrlDesc'), url: src, score: 98 },
    // 用户主动选这个动作才发任务，不做「复制链接就自动下载」。
    { type: 'clipboard-action', clipAction: 'download-url', label: ctx.t('cmdDownloadUrl'), desc: src, url: src, score: 97 },
  ]
  return [{ type: 'clipboard-action', label: ctx.t('cmdGroupClipboard'), results: suggest }]
}

// 7.9 剪贴板历史文本（统一检索层新增）。
//
// 后端 LIKE 已按置顶 + 时间排好序：位置分桶给分，再叠加封顶频次——经常复制回
// 来的那几条会浮到同档命中之前。desc 截 80 字供列表行，完整正文在 clipboardText
// （预览面板与回车复制要用原文，不能跟着截）。
// 回车动作是「复制回剪贴板」（usePaletteExecutor），与剪贴板浮窗的点击语义一致；
// 只搜文本条目：image/file 条目的 text_content 为空，LIKE 天然不会命中。
export function matchClipboardEntries(ctx: MatchCtx): MatchOutcome | null {
  const { seen } = ctx
  const rows: SearchResult[] = []
  for (const [i, e] of (ctx.backendClipboard || []).entries()) {
    const key = 'clip:' + e.id
    if (seen.has(key)) continue
    seen.add(key)
    const text = e.textContent || ''
    if (!text) continue
    const frec = ctx.frecencyScore('clip:' + e.id)
    const s = backendHitScore(i)
    rows.push({
      type: 'clipboard-entry',
      label: text.split(/\r?\n/, 1)[0].slice(0, 80) || '(空)',
      desc: text.slice(0, 80),
      icon: ClipboardList,
      clipboardId: e.id,
      clipboardText: text,
      frecencyScore: frec,
      score: s,
      rankScore: weighted(s, frec),
    })
  }
  rows.sort((a, b) => (b.rankScore || 0) - (a.rankScore || 0))
  if (rows.length === 0) return null
  return { groups: [{ type: 'clipboard-entry', label: ctx.t('cmdGroupClipboardHistory'), results: rows }] }
}

// 7.10 知识库命中块（统一检索层新增）。
//
// 只走 FTS 关键词路（后端 SearchChunksFTS，bm25 已排序）：位置分桶给分。命中是
// 「段落」不是文档，回车跳知识库页用原查询词检索（kbQuery）——面板里看片段只是
// 信号，精确阅读与追问都在知识库页完成。分组名刻意用「知识库」与 kb 导航命令一致。
export function matchKb(ctx: MatchCtx): MatchOutcome | null {
  const { seen } = ctx
  const rows: SearchResult[] = []
  for (const [i, h] of (ctx.backendKb || []).entries()) {
    const key = 'kb:' + h.chunkId
    if (seen.has(key)) continue
    seen.add(key)
    const s = backendHitScore(i)
    // label = 文档名（+ 标题路径）：同一文档命中多块时归拢成可读的一行；
    // 正文摘要在 desc，块全文由知识库页展示，这里不拖整段。
    const heading = h.heading ? ' · ' + h.heading : ''
    rows.push({
      type: 'kb',
      label: (h.sourceName || 'KB') + heading,
      desc: (h.text || '').slice(0, 80),
      icon: BookOpen,
      kbQuery: ctx.q,
      kbSourceName: h.sourceName,
      score: s,
      rankScore: s,
    })
  }
  if (rows.length === 0) return null
  return { groups: [{ type: 'kb', label: ctx.t('cmdGroupKb'), results: rows }] }
}

// 笔记兜底：**一点都没搜到**时，给一条「把这段输入存成一篇笔记」。
//
// 只在 seen 为空（前面所有 matcher 都没认领任何东西）时出现：有命中时用户的
// 注意力在那些结果上，多一行「加入笔记」纯属噪音；而「复制一段话 → Ctrl+K →
// 什么都没有」正是需要落点的时候（原来只剩「问问 AI」一条出路）。
// 居 ai-ask 之前（MATCHERS 顺序 + ranking 的组优先级），先存再问。
// 不写 seen：同 ai-ask，它是动作不是实体。
export function matchNoteSave(ctx: MatchCtx): MatchOutcome | null {
  const text = (ctx.q || '').trim()
  if (!text || ctx.seen.size > 0) return null
  return {
    groups: [{
      type: 'note-save',
      label: ctx.t('cmdGroupNoteSave'),
      results: [{
        type: 'note-save',
        label: ctx.t('cmdNoteSave'),
        desc: ctx.t('cmdNoteSaveDesc'),
        icon: NotebookPen,
        noteSaveText: text,
        score: 1,
      }],
    }],
  }
}

// AI 兜底：任何非空输入都给一条「交给 AI 处理」的保底项。
//
// 恒在 MATCHERS 末尾、分数压到 1（进不了「最佳匹配」）：它是「搜不到想要的
// 也能问 AI」的出路，不是要抢其它类别的位置 —— 有精准命中时用户根本不用看它。
// 不写 seen：它与任何检索结果都不构成重复（别的 matcher 认领的是实体，这是动作）。
export function matchAiFallback(ctx: MatchCtx): MatchOutcome | null {
  return {
    groups: [{
      type: 'ai-ask',
      label: ctx.t('cmdAiAsk'),
      results: [{
        type: 'ai-ask',
        label: ctx.q,
        desc: ctx.t('cmdAiAskDesc'),
        icon: Sparkles,
        aiAskText: ctx.q,
        score: 1,
      }],
    }],
  }
}

// 执行顺序 = 原 groupedResults 内联顺序。**共享 seen 使其有语义**，勿随意重排。
export const MATCHERS: Matcher[] = [
  matchConvert,
  matchCalculator,
  matchUrl,
  matchNav,
  matchScenes,
  matchCollections,
  matchItems,
  matchQuicklinkInline,
  matchNotes,
  matchTodos,
  matchRepos,
  matchSshHosts,
  matchApps,
  matchSystem,
  matchCreate,
  matchPlugins,
  matchEnv,
  matchFiles,
  matchClipboardEntries,
  matchKb,
  matchNoteSave,
  matchAiFallback,
]
