import { ref, computed, watch, onScopeDispose } from 'vue'
import type { Component } from 'vue'
import type { Ref, ComputedRef } from 'vue'
import { useI18n } from 'vue-i18n'
import type { CollectionItem, EnvRuntimeInfo, EnvServiceStatus, FileSearchResult } from '../types'
import type { PluginCmdIndex, PluginScore } from './usePluginIndex'
import { commandTitle, pluginName } from '../utils/localize'
import { getPluginLastResult } from '../utils/pluginLastResult'
import { Puzzle, File, Rss } from '@lucide/vue'
import { EnvEverythingSearch } from '../../bindings/quickdock/services/env/environmentservice'
import { SearchPalette } from '../../bindings/quickdock/services/appservice'
import { unwrap } from '../utils/api'
// 导航项唯一真相源：新增页面只改 registry，侧边栏 / 内容区 / 面板「快速导航」三处同时生效
import { navEntries } from '../pages/registry'
import { MATCHERS, matchClipboard, type MatchCtx } from './commandSearch/matchers'
import { dropEmptyGroups, injectBestMatch, sortGroups } from './commandSearch/ranking'
import { ITEM_TYPE } from '../constants/itemTypes'
import type {
  CmdNote, CmdTodo, CmdRepo, CmdSshHost, CmdScene, CmdCollection, InstalledApp, LcIndex, NavSearchItem, RecentEntry, ResultGroup, SearchResult, SystemCmd,
  CmdClipboardHit, CmdKBHit,
} from './commandSearch/types'

// 类型转发：调用方一直从本文件 import 这些类型，拆到 commandSearch/types 后
// 在这里继续 re-export，避免改动所有引用点。
export type {
  CmdNote, CmdTodo, CmdRepo, CmdSshHost, CmdScene, CmdCollection, InstalledApp, NavSearchItem, RecentEntry, ResultGroup, ResultType, SearchResult, SystemCmd,
} from './commandSearch/types'

// SearchPalette 的合并载荷。后端 `Services.PaletteSearchResult` 字段名固定
// （items/notes/todos/clipboard/kbHits），但 bindings 只给到 ApiResult —— notes/todos
// 的元素结构按 CmdNote/CmdTodo 断言（后端用的就是同一批行）；clipboard/kbHits
// 只留展示与跳转字段（CmdClipboardHit / CmdKBHit）。
interface PaletteSearchPayload {
  items?: CollectionItem[]
  notes?: CmdNote[]
  todos?: CmdTodo[]
  clipboard?: CmdClipboardHit[]
  kbHits?: CmdKBHit[]
}

// 空载荷：后端对空查询返回五个空切片，调用前也要有一份兜底，
// 别让 null 一路传到模板的 `.length` 上。
function emptyPalettePayload(): PaletteSearchPayload {
  return { items: [], notes: [], todos: [], clipboard: [], kbHits: [] }
}

// ---- Dependencies type ----
export interface SearchDeps {
  items: Ref<CollectionItem[]>
  installedApps: Ref<InstalledApp[]>
  notes: Ref<CmdNote[]>
  // 场景 / 集合全量池：面板浮窗与主窗口不共享 Pinia，故由 usePaletteData 单独拉一份
  scenes: Ref<CmdScene[]>
  collections: Ref<CmdCollection[]>
  // Git 仓库池：数据量小（几十个），随面板唤起一次性拉齐，之后纯本地过滤
  repos: Ref<CmdRepo[]>
  // SSH 主机池：同理，几十条
  sshHosts: Ref<CmdSshHost[]>
  systemCommands: ComputedRef<SystemCmd[]>
  query: Ref<string>
  selectedIndex: Ref<number>
  pluginCmdIndex: Ref<PluginCmdIndex[]>
  clipboardUrlSource: Ref<string>
  frecencyScore: (key: string) => number
  frecencyTick: Ref<number>
  calcPluginScore: (idx: PluginCmdIndex, q: string, qLC: string) => PluginScore
  pinyinMatch: (text: string, queryLC: string, cacheKey?: string) => boolean
  appIcon: (name: string) => Component
  getAppAliases: (name: string) => string[]
  itemIcon: (item: CollectionItem) => Component
  t: (key: string) => string
  pluginIcons: Ref<Record<string, string>>
  envRuntimes: Ref<EnvRuntimeInfo[]>
  envStatuses: Ref<Record<string, EnvServiceStatus>>
  envMgmt: Ref<Record<string, boolean>> // RabbitMQ 各版本管理后台启用状态（version → enabled）
}

export function useCommandSearch(deps: SearchDeps) {
  const { locale, tm } = useI18n()
  const { items, installedApps, notes, scenes, collections, repos, sshHosts, systemCommands, query, selectedIndex,
          pluginCmdIndex, clipboardUrlSource,
          frecencyScore, frecencyTick, calcPluginScore,
          pinyinMatch, appIcon, getAppAliases, itemIcon, t, pluginIcons, envRuntimes, envStatuses, envMgmt } = deps

  const recentCache = ref<RecentEntry[]>([])

  // 预计算索引：小写化与应用别名展开都与 query 无关，只随底层数据变化。
  //
  // 这是本轮唯一的真实性能改动。原先每个 query 变化（防抖后每 80ms 一次）都要对
  // 全部 items / notes / apps / systemCommands 重跑 toLowerCase()，items 上限 5000 条，
  // 纯属白烧；apps 那条还要再跑一遍 getAppAliases()（30 条正则逐条匹配）。
  // 现在这些只在数据变动时算一次。
  //
  // 顺带修掉一个隐性浪费：matchApps 里别名分支原来调 pinyinMatch(a, qLC) 没给
  // cacheKey，等于每轮都把别名重新转拼音 —— 见 matchers.ts 的注释。
  const lcIndex = computed<LcIndex>(() => ({
    items: items.value.map(it => ({
      item: it,
      nameLC: (it.name || '').toLowerCase(),
      valueLC: (it.value || '').toLowerCase(),
    })),
    notes: notes.value.map(n => ({
      note: n,
      nameLC: (n.name || n.keyword || '').toLowerCase(),
      contentLC: (n.content || '').toLowerCase(),
    })),
    apps: installedApps.value.map(a => ({
      app: a,
      nameLC: a.name.toLowerCase(),
      aliases: getAppAliases(a.name).map(raw => ({ raw, lc: raw.toLowerCase() })),
    })),
    sys: systemCommands.value.map(c => ({ cmd: c, labelLC: c.label.toLowerCase() })),
    scenes: scenes.value.map(s => ({
      scene: s,
      nameLC: (s.name || '').toLowerCase(),
      descLC: (s.description || '').toLowerCase(),
    })),
    collections: collections.value.map(c => ({
      collection: c,
      nameLC: (c.name || '').toLowerCase(),
      descLC: (c.description || '').toLowerCase(),
    })),
    repos: repos.value.map(r => ({
      repo: r,
      nameLC: (r.name || '').toLowerCase(),
      pathLC: (r.path || '').toLowerCase(),
    })),
    sshHosts: sshHosts.value.map(h => ({
      host: h,
      nameLC: (h.name || '').toLowerCase(),
      targetLC: `${h.user || ''}@${h.host}:${h.port}`.toLowerCase(),
    })),
  }))

  // 搜索防抖：逐键触发全量扫描（含 pinyinMatch/Levenshtein）在数据量大时卡顿，
  // 80ms 内停顿才真正重算，键盘快速打字时结果滞后几乎不可感知
  const debouncedQuery = ref(query.value)
  let debounceTimer: ReturnType<typeof setTimeout> | null = null

  // Everything 文件搜索：Ctrl+K 输入经 130ms 防抖后才打后端 es.exe（外部进程，比本地扫描重），
  // 命中的文件路径 merge 进独立的 file 分组（排在资源结果之后）。后端在「未启用 / es 缺失 / 未运行」
  // 时静默返回空，绝不会阻塞 QuickDock 自身的检索。
  const fileResults = ref<SearchResult[]>([])
  let fileDebounce: ReturnType<typeof setTimeout> | null = null
  let fileReqId = 0

  // 合并 query 的两个监听：本地全量扫描防抖（轻，80ms）与 Everything 文件搜索防抖（外部进程，130ms）
  // 共用同一个 watcher，避免对同一个 query 注册两个独立 watch、重复求值。
  const QUERY_DEBOUNCE_MS = 80
  const FILE_SEARCH_DEBOUNCE_MS = 130
  watch(query, (v) => {
    if (debounceTimer) clearTimeout(debounceTimer)
    debounceTimer = setTimeout(() => { debouncedQuery.value = v }, QUERY_DEBOUNCE_MS)
    const q = v.trim()
    if (fileDebounce) clearTimeout(fileDebounce)
    if (!q) { fileResults.value = []; return }
    fileDebounce = setTimeout(() => {
      const reqId = ++fileReqId
      ;(async () => {
        try {
          const res = unwrap<FileSearchResult[]>(await EnvEverythingSearch(q, 30, 'name'))
          if (reqId !== fileReqId) return // 已被更新的输入取代
          if (res && res.length) {
            fileResults.value = res.map((f) => ({
              type: 'file' as const,
              label: f.name ?? '',
              desc: f.dir ?? '',
              icon: File,
              filePath: f.path ?? '',
              fileDir: f.dir ?? '',
              fileName: f.name ?? '',
              score: 50,
            }))
          } else {
            fileResults.value = []
          }
        } catch {
          fileResults.value = []
        }
      })()
    }, FILE_SEARCH_DEBOUNCE_MS)
  }, { immediate: true })
  onScopeDispose(() => {
    if (debounceTimer) clearTimeout(debounceTimer)
    if (fileDebounce) clearTimeout(fileDebounce)
    if (backendTimer) clearTimeout(backendTimer)
  })

  // 后端全文检索兜底（仅空查询跳过，140ms 防抖 + 请求代次守卫）：
  // 一次 SearchPalette 拿三类结果，省掉面板每敲一个字打 3 次 IPC、各查一遍库：
  // - items（FTS5）：兜住 ListAllItems 的 5000 上限之外的条目——超限条目在
  //   本地全量池里根本不存在，前端扫得再快也找不到它们。
  // - notes（LIKE 全文）：内容/标签匹配交给 SQLite，前端只保留名称 + 拼音的
  //   快速通道。笔记量大时逐篇 contains 全文是面板可感知的卡顿源，而标签
  //   匹配前端本来就做不到。
  // - todos（LIKE）：待办没有本地池，这一路是唯一来源。
  // 门槛原来卡在 q.length ≥ 2：单个汉字被拦在门外，而待办只有这一条来路，
  // 表现就是「Ctrl+K 敲一个汉字永远搜不到待办标题」。后端两路 FTS 对单字
  // 查询都有安全的 query 构造与失败回退，LIKE 一路天然支持；140ms 防抖 +
  // 30s 结果缓存也兜住了单字符高频触发的成本。后端三段各自独立（单段失败
  // 留空），整条链路失败也静默：本地匹配仍是权威路径，后端只是补充。
  const backendItems = ref<CollectionItem[]>([])
  const backendNotes = ref<CmdNote[]>([])
  // 待办没有本地常驻池：items/notes 在 App.vue 有一份列表喂进来，待办没有，
  // 所以这一个区 100% 依赖后端检索（否则 Ctrl+K 永远搜不到待办）。
  const backendTodos = ref<CmdTodo[]>([])
  // 统一检索层新增两路（剪贴板历史 / 知识库块）：同样没有本地池，全靠后端。
  const backendClipboard = ref<CmdClipboardHit[]>([])
  const backendKb = ref<CmdKBHit[]>([])
  let backendReqId = 0
  let backendTimer: ReturnType<typeof setTimeout> | null = null

  // 后端全文检索结果缓存（按 query）：TTL 30s + 容量上限，本质是个小型 LRU。
  // 命令面板连续输入同一词（删字重打）不再重复打一次 IPC；
  // 后端只是本地匹配的补充，TTL 自然失效不影响权威路径。
  //
  // 必须带容量上限：原先只判断 TTL、从不删除，Map 会随「这次会话里敲过的每个前缀」一路长下去
  // —— TTL 只在读的时候比较，过期条目永远留在内存里。40 条足够覆盖来回删字的场景，
  // 超了按最久未用淘汰。
  interface BackendHit { ts: number; items: CollectionItem[]; notes: CmdNote[]; todos: CmdTodo[]; clipboard: CmdClipboardHit[]; kb: CmdKBHit[] }
  const backendSearchCache = new Map<string, BackendHit>()
  const BACKEND_SEARCH_TTL = 30_000
  const BACKEND_SEARCH_MAX = 40

  function cacheGetBackend(q: string): BackendHit | null {
    const hit = backendSearchCache.get(q)
    if (!hit) return null
    if (Date.now() - hit.ts >= BACKEND_SEARCH_TTL) {
      backendSearchCache.delete(q)
      return null
    }
    // 命中后挪到队尾：Map 保持插入序，淘汰时才是真的「最久未用」
    backendSearchCache.delete(q)
    backendSearchCache.set(q, hit)
    return hit
  }

  function cacheSetBackend(q: string, hit: BackendHit) {
    backendSearchCache.delete(q)
    backendSearchCache.set(q, hit)
    while (backendSearchCache.size > BACKEND_SEARCH_MAX) {
      const oldest = backendSearchCache.keys().next().value
      if (oldest === undefined) break
      backendSearchCache.delete(oldest)
    }
  }

  watch(query, (v) => {
    if (backendTimer) clearTimeout(backendTimer)
    const reqId = ++backendReqId
    const q = v.trim()
    if (!q) {
      backendItems.value = []
      backendNotes.value = []
      backendTodos.value = []
      backendClipboard.value = []
      backendKb.value = []
      return
    }
    // 命中缓存直接填，省一次 IPC 往返
    const cached = cacheGetBackend(q)
    if (cached) {
      backendItems.value = cached.items
      backendNotes.value = cached.notes
      backendTodos.value = cached.todos
      backendClipboard.value = cached.clipboard
      backendKb.value = cached.kb
      return
    }
    backendTimer = setTimeout(() => {
      if (reqId !== backendReqId) return // 已被更新的输入取代
      void (async () => {
        try {
          // 一次 IPC 拿五类结果（后端 SearchPalette 内部各自独立执行，
          // 单段 SQL 失败只让那一类为空，不拖垮整块）。
          const res = await SearchPalette(q)
          if (reqId !== backendReqId) return
          const payload = unwrap<PaletteSearchPayload>(res) || emptyPalettePayload()
          const items_ = payload.items || []
          const notes_ = (payload.notes || []) as CmdNote[]
          const todos_ = (payload.todos || []) as CmdTodo[]
          const clip_ = payload.clipboard || []
          const kb_ = payload.kbHits || []
          cacheSetBackend(q, { ts: Date.now(), items: items_, notes: notes_, todos: todos_, clipboard: clip_, kb: kb_ })
          backendItems.value = items_
          backendNotes.value = notes_
          backendTodos.value = todos_
          backendClipboard.value = clip_
          backendKb.value = kb_
        } catch {
          if (reqId !== backendReqId) return
          backendItems.value = []
          backendNotes.value = []
          backendTodos.value = []
          backendClipboard.value = []
          backendKb.value = []
        }
      })()
    }, 140)
  }, { immediate: true })

  // 结果分组的编排层：准备上下文 → 按顺序跑 matcher → 插剪贴板动作 → 最佳匹配置顶 → 排序。
  //
  // 12 个类别的匹配逻辑都在 commandSearch/matchers.ts 里，这里只负责顺序与收尾。
  // 顺序有语义（matcher 共享 seen 去重集），改 MATCHERS 的数组顺序等于改归属规则。
  // 「快速导航」候选：registry 里的内容页 + 独立窗口入口（ssh / dsh）。
  // 后两者只有 activate、没有 component，但同样应该能被搜到：执行时走
  // NavigateMainWindow → 主窗口 setPage → activate，与点侧栏是同一条链路。
  // settingsOnly 页（网络活动）不在这里出现：它是「设置 → 网络活动」的专属页，
  // 在快速导航里再露一面用户会当成没挪干净；要找它就在设置弹窗里搜。
  // 图标与文案 key 是静态的，不需要 computed；本地化在 matcher 里做（跟着语言变）。
  //
  // 末尾那条是补位：RSS 订阅并进书签页后没有自己的 NavEntry，不补的话
  // 「Ctrl+K 搜订阅」会一条都不出（而侧栏里也确实看不到它了）。
  // id 仍写 feed —— setPage 经 PAGE_REDIRECTS 会翻成 bookmarks + 订阅 tab。
  const navSearchItems: NavSearchItem[] = [
    ...navEntries
      .filter((e) => !e.settingsOnly && (!!e.component || !!e.activate))
      .map((e) => ({ id: e.id, labelKey: e.labelKey, icon: e.icon })),
    { id: 'feed', labelKey: 'navFeed', icon: Rss },
  ]

  const groupedResults = computed<ResultGroup[]>(() => {
    void frecencyTick.value
    const q = debouncedQuery.value.trim()
    if (!q) return []

    const ctx: MatchCtx = {
      q,
      qLC: q.toLowerCase(),
      seen: new Set<string>(),
      t,
      // locale 取值同时建立响应式依赖：切语言后结果文案跟着重建
      locale: locale.value,
      lc: lcIndex.value,
      backendItems: backendItems.value,
      backendNotes: backendNotes.value,
      backendTodos: backendTodos.value,
      backendClipboard: backendClipboard.value,
      backendKb: backendKb.value,
      fileResults: fileResults.value,
      clipboardUrlSource: clipboardUrlSource.value,
      navItems: navSearchItems,
      pluginCmdIndex: pluginCmdIndex.value,
      envRuntimes: envRuntimes.value,
      envStatuses: envStatuses.value,
      envMgmt: envMgmt.value,
      pluginIcons: pluginIcons.value,
      frecencyScore,
      pinyinMatch,
      itemIcon,
      appIcon,
      calcPluginScore,
    }

    const groups: ResultGroup[] = []
    for (const match of MATCHERS) {
      const out = match(ctx)
      if (!out) continue
      if (out.groups.length) groups.push(...out.groups)
      // `=1+1` 算出来了就到此为止：不再往下搜条目/应用/插件（原实现的 return 语义）
      if (out.stop) return groups
    }

    // 剪贴板动作要插在最前面，且不受「最佳匹配」去重影响（它被 injectBestMatch 显式排除）
    const clip = matchClipboard(ctx)
    if (clip.length) groups.unshift(...clip)

    injectBestMatch(groups, t)
    dropEmptyGroups(groups)
    sortGroups(groups)
    return groups
  })

  const recentResults = computed<SearchResult[]>(() => {
    if (debouncedQuery.value.trim()) return []
    const raw = recentCache.value
    if (!raw || raw.length === 0) return []

    // 插件命令 O(1) 索引：recentResults 里每条 plugin 记录都要回查命令实体，
    // 原先是「每条 × 全部插件命令」的线性扫描（200+ 命令 × 十几条最近使用），
    // 只在空查询时重算，量不大但没必要 N×M。一次性建 Map，命中即取。
    const pluginCmdMap = new Map<string, PluginCmdIndex>()
    for (const c of pluginCmdIndex.value) pluginCmdMap.set(c.plugin.id + '.' + c.cmd.id, c)

    const itemByKey: Record<string, CollectionItem> = {}
    for (const it of items.value) itemByKey['item:' + it.id] = it
    const noteByKey: Record<string, CmdNote> = {}
    for (const n of notes.value) noteByKey['note:' + n.id] = n
    const cmdByKey: Record<string, SystemCmd> = {}
    for (const c of systemCommands.value) cmdByKey['system:' + c.id] = c

    const results: SearchResult[] = []
    for (const entry of raw) {
      if (entry.type === 'item' || entry.type === 'quicklink') {
        const item = itemByKey[entry.key]
        if (!item) continue
        results.push({
          type: item.value?.includes('{query}') ? 'quicklink' : 'item',
          label: entry.label,
          desc: entry.description,
          icon: itemIcon(item),
          iconBase64: item.icon || undefined,
          item,
          frecencyScore: entry.count,
        })
      } else if (entry.type === 'note') {
        const note = noteByKey[entry.key]
        if (!note) continue
        results.push({
          type: 'note',
          label: entry.label,
          desc: entry.description,
          note,
          frecencyScore: entry.count,
        })
      } else if (entry.type === 'plugin') {
        const keyWithoutPrefix = entry.key.replace(/^plugin:/, '')
        const idx = pluginCmdMap.get(keyWithoutPrefix)
        if (!idx) continue
        const matchedPluginId = idx.plugin.id
        const matchedCmdId = idx.cmd.id
        // 仅当命令声明 acceptsInput 时，才把参数带回插件；否则不传（符合"不设置就不带"的意图）
        let recentInput: string | undefined
        let recentMatchType: string | undefined
        if (idx.cmd.acceptsInput) {
          recentInput = entry.input || undefined
          recentMatchType = entry.input ? 'match pattern' : undefined
          if (!recentInput) {
            const prefix = commandTitle(idx.cmd, locale) + ': '
            if (entry.label.startsWith(prefix)) {
              recentInput = entry.label.slice(prefix.length)
              recentMatchType = 'match pattern'
            }
          }
        }
        results.push({
          type: 'plugin',
          // label/desc 空兜底：某些路径写入的 plugin 记录 label 为空，
          // 用命令标题 / 插件名补上，保证「最近使用」可读可执行
          label: entry.label || commandTitle(idx.cmd, locale),
          desc: entry.description || pluginName(idx.plugin, locale),
          icon: Puzzle,
          iconBase64: pluginIcons.value[matchedPluginId],
          pluginId: matchedPluginId,
          pluginCommandId: matchedCmdId,
          pluginHasFrontend: idx.plugin.hasFrontend,
          acceptsInput: idx.cmd.acceptsInput,
          inlineInput: recentInput,
          matchType: recentMatchType,
          frecencyScore: entry.count,
        })
      } else if (entry.type === 'system') {
        const cmd = cmdByKey[entry.key.replace(/^system:/, '')]
        if (!cmd) continue
        results.push({
          type: 'system',
          label: entry.label,
          desc: entry.description,
          icon: cmd.icon,
          cmd,
          frecencyScore: entry.count,
        })
      } else if (entry.type === 'app') {
        const installed = installedApps.value.find(a => a.name === entry.label)
        results.push({
          type: 'app',
          label: entry.label,
          desc: entry.description,
          icon: appIcon(entry.label),
          iconBase64: installed?.iconBase64 || '',
          appPath: installed?.path || entry.description,
          appCategory: installed?.category,
          frecencyScore: entry.count,
        })
      }
    }
    return results
  })

  // 「最近使用」默认只显示前 15 条，其余通过展开/收起按钮切换查看
  const RECENT_VISIBLE = 15
  const recentExpanded = ref(false)
  function toggleRecentExpanded() { recentExpanded.value = !recentExpanded.value }

  // ---- 查询分组的「查看全部」折叠（统一检索层，2026-12-09）----
  //
  // 上限治理的正确形状：不是放开到一次渲染全部命中（一次查询命中几百条会把
  // 面板渲染打爆），也不是硬截断（截掉的就是「永远看不见」），而是每组默认
  // 展示头部 N 条、组头给「查看全部」展开。displayFlat 从这里拍平，列表游标、
  // 回车执行、预览面板拿到的都是截断后的同一份，不需要各处再对齐。
  //
  // 折叠状态按查询重置：换一个词，上一轮的展开意图没有意义，还回来只会让
  // 新结果一上来就全部铺开。
  const GROUP_SHOWN = 8
  const expandedGroups = ref<Set<string>>(new Set())
  function toggleGroupExpand(type: string) {
    const next = new Set(expandedGroups.value)
    if (next.has(type)) next.delete(type)
    else next.add(type)
    expandedGroups.value = next
  }
  watch(debouncedQuery, () => { expandedGroups.value = new Set() })

  const displayGroups = computed<ResultGroup[]>(() => {
    if (debouncedQuery.value.trim()) {
      // 折叠投影：每组只留头部 N 条，totalCount 保留全量数供组头按钮展示。
      // best 组最多 6 条、永不触发折叠；slice 不改原数组（groupedResults 是
      // computed 缓存，原地 splice 会污染下一轮）。
      return groupedResults.value.map(g => {
        if (g.results.length <= GROUP_SHOWN) return g
        if (expandedGroups.value.has(g.type)) return { ...g, totalCount: g.results.length }
        return { ...g, results: g.results.slice(0, GROUP_SHOWN), totalCount: g.results.length }
      })
    }
    const all = recentResults.value
    if (all.length > 0) {
      const shown = recentExpanded.value ? all : all.slice(0, RECENT_VISIBLE)
      return [{ type: 'item', label: t('cmdRecent'), results: shown, totalCount: all.length }]
    }
    return []
  })

  const displayFlat = computed<SearchResult[]>(() => {
    return displayGroups.value.flatMap(g => g.results)
  })

  /**
   * 把挂起的输入立刻落到结果上。
   *
   * 本地全量扫描有 80ms 防抖：打完字**立刻**回车时，debouncedQuery 还停在上一轮，
   * displayFlat 也就是上一轮的列表 —— 执行的是「旧列表的第 0 条」，而用户眼里
   * 高亮的是新一轮的第 0 条。回车/开动作菜单前先调一次，把这一跳补齐。
   *
   * 顺带夹住 selectedIndex：新列表可能比旧列表短，越界的下标会让回车变成空操作。
   */
  function flushSearch() {
    if (debounceTimer) { clearTimeout(debounceTimer); debounceTimer = null }
    if (debouncedQuery.value !== query.value) debouncedQuery.value = query.value
    const len = displayFlat.value.length
    if (selectedIndex.value >= len) selectedIndex.value = Math.max(0, len - 1)
  }

  // 预览面板只吃 title / subtitle / lines。早先还带一个 kind 字段，但从来没被读过
  // （模板直接按 result.type 分支），是纯粹的负担，故删掉。
  // 副标题原本把中文规范值直接当展示文案吐给用户；改走 i18n 的 itemTypes 显示名
  // （字典 key 就是这些中文值），取不到时 fallback 到原值，规范值本身一个字都不改。
  function itemTypeSubtitle(rawType: string): string {
    const labels = tm('itemTypes') as Record<string, string> | undefined
    return (labels && labels[rawType]) || rawType
  }
  const previewResult = computed<{ title: string; subtitle?: string; lines: string[] } | null>(() => {
    const r = displayFlat.value[selectedIndex.value]
    if (!r) return null
    if (r.type === 'item' && r.item) {
      const lines = [r.item.value || '']
      if (r.item.type === ITEM_TYPE.DIR || r.item.type === ITEM_TYPE.FILE) {
        const v = r.item.value || ''
        const idx = Math.max(v.lastIndexOf('/'), v.lastIndexOf('\\'))
        if (idx > 0) lines.push(t('previewParent') + ': ' + v.slice(0, idx))
      }
      return { title: r.label, subtitle: itemTypeSubtitle(r.item.type), lines }
    }
    if (r.type === 'note' && r.note) {
      return { title: r.label, subtitle: r.note.isFolder ? '📁' : '', lines: [r.note.content] }
    }
    if (r.type === 'todo' && r.todo) {
      return { title: r.label, subtitle: t('cmdGroupTodos'), lines: [r.desc || ''] }
    }
    // 场景 / 集合 / 新建动作没有实体正文，预览只显示分组归属与说明
    if (r.type === 'scene' || r.type === 'collection' || r.type === 'create') {
      const subtitle = r.type === 'scene' ? t('cmdGroupScenes')
        : r.type === 'collection' ? t('cmdGroupCollections') : t('cmdGroupCreate')
      return { title: r.label, subtitle, lines: [r.desc || ''] }
    }
    if (r.type === 'plugin') {
      const last = r.pluginId && r.pluginCommandId ? getPluginLastResult(r.pluginId, r.pluginCommandId) : null
      return {
        title: r.label,
        subtitle: last ? t('previewLast') : (r.desc || ''),
        // 结果正文进右侧 preview 面板，列表只留命令本体
        lines: last ? [last.result] : [r.desc || ''],
      }
    }
    if (r.type === 'url' && r.url) return { title: r.label, subtitle: t('previewUrl'), lines: [r.url] }
    if (r.type === 'app' && r.appPath) return { title: r.label, subtitle: t('previewPath'), lines: [r.appPath] }
    if (r.type === 'file' && r.filePath) return { title: r.fileName || r.label, subtitle: t('cmdGroupFiles'), lines: [r.filePath] }
    if (r.type === 'clipboard-action' && r.url) return { title: r.label, subtitle: t('previewUrl'), lines: [r.url] }
    // 剪贴板历史：预览给完整正文（desc 只截 80 字，正文可能很长），回车即复制
    if (r.type === 'clipboard-entry') return { title: r.label, subtitle: t('cmdGroupClipboard'), lines: [r.clipboardText || r.desc || ''] }
    // 知识库块：预览给块的来源与正文，回车跳知识库页检索
    if (r.type === 'kb') return { title: r.label, subtitle: r.kbSourceName || t('cmdGroupKb'), lines: [r.desc || ''] }
    return null
  })

  return { groupedResults, recentResults, displayGroups, displayFlat, previewResult, recentCache,
           flushSearch, RECENT_VISIBLE, recentExpanded, toggleRecentExpanded,
           GROUP_SHOWN, expandedGroups, toggleGroupExpand }
}
