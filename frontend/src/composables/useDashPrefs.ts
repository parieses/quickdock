// useDashPrefs.ts — 总览卡片的「显隐 + 排序 + 尺寸」应用级偏好
//
// 真相在代码的 WIDGET_META 清单里（pages/dashboard/widgetMeta.ts），app_state 只存偏好：
// 读出后与清单求交集，已删卡片自动丢弃、新增卡片按「前一个已存在项之后」补进默认位置。
// 顺序含隐藏项，恢复时原地回归。
// 尺寸（sizes）只存与默认值不同的 [宽, 高]；旧版本的 spans（只有宽度 3/6）读到时
// 自动折算成 sizes，其余多余字段忽略，降级打开不崩。
// v4 起同一份偏好还保存命名场景预设（旧数据里的布局模式/格坐标字段读到时忽略）。
// v3 起默认只摆 5 张卡（今日 / 系统概览 / 接下来 / 端口占用 / 邮件验证码），
// 旧版本（无 v / v2）读到一律套用新默认显隐；未拖过顺序的也换用新默认顺序。
//
// 单例：卡片区与组件中心必须看到同一份；读只做一次（两条入口共享同一个 Promise），
// 写按调用顺序串行入队，防止慢响应覆盖刚改过的顺序。

import { computed, ref } from 'vue'
import { GetValue, SetValue } from '../../bindings/quickdock/services/appservice'
import { unwrap } from '../utils/api'
import { logErr } from '../utils/logger'
import { WIDGET_META, WIDGET_META_BY_ID, widgetSizesOf, type DashCardId, type WidgetSize } from '../pages/dashboard/widgetMeta'

export type { DashCardId, WidgetSize } from '../pages/dashboard/widgetMeta'

/** 场景预设：一份完整的卡片组合快照（显隐 / 顺序 / 尺寸） */
export interface DashScene {
  id: string
  name: string
  hidden: string[]
  order: string[]
  sizes: Record<string, WidgetSize>
}

/** 一键创建的场景模板：对应 iTab 的「场景分组」，按需取用不覆盖当前布局 */
export const SCENE_TEMPLATES: readonly { key: 'work' | 'leisure'; name: string; cards: readonly string[] }[] = [
  {
    key: 'work',
    name: '上班',
    cards: ['daybar', 'overview', 'next', 'ports', 'mail', 'monitor', 'git', 'scripts'],
  },
  {
    key: 'leisure',
    name: '摸鱼',
    cards: ['daybar', 'weather', 'countdown', 'hot', 'quote', 'poem', 'eats', 'muyu'],
  },
]

/** 总览卡片 id 清单：顺序即默认顺序（模板里每张卡的 v-if 必须与此对应） */
export const DASH_CARDS: readonly DashCardId[] = WIDGET_META.map((m) => m.id as DashCardId)

/** 卡片标题的 i18n key 唯一表：总览页与设置页共用，不各写各的导致文案漂移 */
export const DASH_CARD_TITLE_KEYS: Record<string, string> = Object.fromEntries(
  WIDGET_META.map((m) => [m.id, m.titleKey]),
)

/** app_state KV 键：顺序、显隐与尺寸合在一份 JSON 里，避免两次 IPC 之间读到半成品 */
export const DASH_CARDS_KEY = 'dashboard_cards'

/** 自定义 1×1 快捷方式卡：三种来源，可重复添加多个实例 */
export interface ShortcutConfig {
  kind: 'web' | 'app' | 'bookmark'
  label: string
  url: string
  path: string
  bookmarkId: string
}

export const SHORTCUT_PREFIX = 'shortcut:'

interface DashCardPrefs {
  order: string[]
  hidden: string[]
  sizes: Record<string, WidgetSize>
  shortcuts: Record<string, ShortcutConfig>
  shortcutOrder: string[]
  scenes?: DashScene[]
}

const hiddenIds = ref<string[]>([])
const orderIds = ref<string[]>([])
const sizeMap = ref<Record<string, WidgetSize>>({})
const shortcutMap = ref<Record<string, ShortcutConfig>>({})
const shortcutOrderIds = ref<string[]>([])
const scenes = ref<DashScene[]>([])
let loadPromise: Promise<void> | null = null
let writeSeq = 0
let writeChain: Promise<void> = Promise.resolve()

function stringsOf(raw: unknown): string[] {
  return Array.isArray(raw) ? raw.filter((x): x is string => typeof x === 'string') : []
}

function isPair(raw: unknown): raw is [number, number] {
  return Array.isArray(raw) && raw.length === 2 &&
    typeof raw[0] === 'number' && typeof raw[1] === 'number'
}

/** 偏好结构版本：v2 = 14 列网格；v3 = 默认只摆 5 张卡（今日 / 概览 / 接下来 / 端口 / 邮件），
 *  旧版本数据读到时重置显隐（未拖过顺序的同时换用新默认顺序）。 */
const CARDS_VERSION = 3

/** v2 时代的清单顺序：用户没拖过卡时落盘的就是这一份，升级 v3 时据此换用新默认顺序 */
const V2_DEFAULT_ORDER: readonly string[] = [
  'daybar', 'overview', 'countdown', 'monitor', 'quote', 'weather', 'holiday', 'conv', 'launchpad',
  'recent', 'todo', 'calendar', 'eats', 'next', 'shelf', 'scripts', 'mail', 'ports', 'resident',
  'git', 'ai', 'review', 'notes', 'anniv', 'habit', 'muyu', 'poem', 'hot',
]

function defaultHiddenIds(): string[] {
  return WIDGET_META.filter((m) => m.defaultHidden).map((m) => m.id)
}

/** 旧 9 列网格宽度档 → 14 列像素等价档（3→5、4→6、6→9、9→14） */
const LEGACY_WIDTH_9_TO_14: Record<number, number> = { 3: 5, 4: 6, 6: 9, 9: 14 }

/** 旧宽度折算到该卡现存的尺寸档：先找同高，找不到就取同位宽的首档；不存在返回 null */
function migrateLegacySize(id: string, oldW: number, oldH: number): WidgetSize | null {
  const meta = WIDGET_META_BY_ID[id]
  const w = LEGACY_WIDTH_9_TO_14[oldW]
  if (!meta || !w) return null
  const hit = meta.sizes.find((s) => s[0] === w && s[1] === oldH) ||
    meta.sizes.find((s) => s[0] === w)
  return hit ? [hit[0], hit[1]] : null
}

function defaultPrefs(): DashCardPrefs {
  return {
    order: [], hidden: defaultHiddenIds(), sizes: {}, shortcuts: {}, shortcutOrder: [], scenes: [],
  }
}

function parseScenes(raw: unknown): DashScene[] {
  if (!Array.isArray(raw)) return []
  const out: DashScene[] = []
  for (const v of raw.slice(0, 20)) {
    if (!v || typeof v !== 'object') continue
    const o = v as Record<string, unknown>
    if (typeof o.id !== 'string' || typeof o.name !== 'string' || !o.name.trim()) continue
    const sizes: Record<string, WidgetSize> = {}
    for (const [id, val] of Object.entries(o.sizes && typeof o.sizes === 'object' ? (o.sizes as Record<string, unknown>) : {})) {
      if (WIDGET_META_BY_ID[id] && isPair(val)) sizes[id] = [val[0], val[1]]
    }
    out.push({
      id: o.id.slice(0, 60),
      name: o.name.trim().slice(0, 24),
      hidden: stringsOf(o.hidden),
      order: stringsOf(o.order),
      sizes,
    })
  }
  return out
}

function parseShortcuts(raw: unknown): Record<string, ShortcutConfig> {
  if (!raw || typeof raw !== 'object') return {}
  const out: Record<string, ShortcutConfig> = {}
  for (const [id, v] of Object.entries(raw as Record<string, unknown>)) {
    if (!/^sc_[a-z0-9]+$/i.test(id) || !v || typeof v !== 'object') continue
    const o = v as Record<string, unknown>
    const kind = o.kind === 'app' || o.kind === 'bookmark' ? o.kind : 'web'
    out[id] = {
      kind,
      label: typeof o.label === 'string' ? o.label.slice(0, 40) : '',
      url: typeof o.url === 'string' ? o.url.slice(0, 2000) : '',
      path: typeof o.path === 'string' ? o.path.slice(0, 2000) : '',
      bookmarkId: typeof o.bookmarkId === 'string' ? o.bookmarkId.slice(0, 80) : '',
    }
  }
  return out
}

function parsePrefs(raw: string): DashCardPrefs {
  try {
    const obj: unknown = JSON.parse(raw)
    if (!obj || typeof obj !== 'object') return defaultPrefs()
    const v = obj as Record<string, unknown>
    const ver = typeof v.v === 'number' ? v.v : 0
    const legacySize = ver < 2 // 无 v 的历史数据按 9 列网格的宽度折算
    const sizes: Record<string, WidgetSize> = {}
    const sizesRaw = v.sizes && typeof v.sizes === 'object' ? (v.sizes as Record<string, unknown>) : {}
    for (const [id, val] of Object.entries(sizesRaw)) {
      if (!WIDGET_META_BY_ID[id] || !isPair(val)) continue
      if (legacySize) {
        const mig = migrateLegacySize(id, val[0], val[1])
        if (mig) sizes[id] = mig
        continue
      }
      const allow = widgetSizesOf(id)
      if (allow.some((s) => s[0] === val[0] && s[1] === val[1])) sizes[id] = [val[0], val[1]]
    }
    // 兼容旧版 spans（9 列网格下只存宽度 3/6，无高度）：折算到 14 列档位
    const spansRaw = v.spans && typeof v.spans === 'object' ? (v.spans as Record<string, unknown>) : {}
    for (const [id, val] of Object.entries(spansRaw)) {
      if (sizes[id]) continue
      const meta = WIDGET_META_BY_ID[id]
      if (!meta || typeof val !== 'number') continue
      // spans 没有高度信息：优先按旧版默认 3 行折算，找不到再退回该卡当前默认高度
      const mig = migrateLegacySize(id, val, 3) || migrateLegacySize(id, val, meta.h)
      if (mig) sizes[id] = mig
    }
    let order = stringsOf(v.order)
    let hidden = stringsOf(v.hidden)
    if (ver < 3) {
      // v3 起默认只摊 5 张卡：旧数据一律套用新默认显隐；未拖过顺序的也换用新默认顺序
      hidden = defaultHiddenIds()
      if (order.length === V2_DEFAULT_ORDER.length &&
        order.every((id, i) => id === V2_DEFAULT_ORDER[i])) order = []
    }
    return {
      order, hidden, sizes, shortcuts: parseShortcuts(v.shortcuts), shortcutOrder: stringsOf(v.shortcutOrder),
      scenes: parseScenes(v.scenes),
    }
  } catch {
    return defaultPrefs()
  }
}

function applyPrefs(prefs: DashCardPrefs) {
  const known = new Set<string>(DASH_CARDS)
  const storedOrder = prefs.order.filter((id, i) => known.has(id) && prefs.order.indexOf(id) === i)
  orderIds.value = storedOrder
  shortcutMap.value = prefs.shortcuts
  shortcutOrderIds.value = prefs.shortcutOrder.filter((id, i) =>
    !!shortcutMap.value[id] && prefs.shortcutOrder.indexOf(id) === i)
  const scCardIds = new Set(shortcutOrderIds.value.map((id) => SHORTCUT_PREFIX + id))
  const validHidden = new Set<string>([...known, ...scCardIds])
  const hidden = new Set(prefs.hidden.filter((id) => validHidden.has(id)))
  // 首次纳入 / 新上架的卡：在清单里标了 defaultHidden 的默认收进隐藏
  const seen = new Set(storedOrder)
  for (const m of WIDGET_META) {
    if (!seen.has(m.id) && m.defaultHidden) hidden.add(m.id)
  }
  hiddenIds.value = [...hidden]
  const sizes: Record<string, WidgetSize> = {}
  for (const [id, val] of Object.entries(prefs.sizes)) {
    const meta = WIDGET_META_BY_ID[id]
    if (!meta) continue
    if (val[0] !== meta.w || val[1] !== meta.h) sizes[id] = val
  }
  sizeMap.value = sizes
  scenes.value = parseScenes(prefs.scenes)
}

/** 读取一次；卡片区与组件中心并发调用也只发一次 IPC。偏好坏了退回清单默认顺序。 */
export function loadDashCards(): Promise<void> {
  if (!loadPromise) {
    loadPromise = (async () => {
      try {
        const raw = unwrap<string>(await GetValue(DASH_CARDS_KEY)) || ''
        applyPrefs(raw ? parsePrefs(raw) : defaultPrefs())
      } catch (e) {
        logErr('dashboard.cards.load', e)
        applyPrefs(defaultPrefs())
      }
    })()
  }
  return loadPromise
}

function persist() {
  const seq = ++writeSeq
  const sizes: Record<string, WidgetSize> = {}
  for (const [id, val] of Object.entries(sizeMap.value)) {
    const meta = WIDGET_META_BY_ID[id]
    if (meta && (val[0] !== meta.w || val[1] !== meta.h)) sizes[id] = val
  }
  const payload = JSON.stringify({
    v: CARDS_VERSION, order: orderIds.value, hidden: hiddenIds.value, sizes,
    shortcuts: shortcutMap.value, shortcutOrder: shortcutOrderIds.value,
    scenes: scenes.value,
  })
  writeChain = writeChain
    .then(async () => { await SetValue(DASH_CARDS_KEY, payload) })
    .catch((e) => {
      if (seq !== writeSeq) return
      logErr('dashboard.cards.save', e)
    })
}

/**
 * 合并用户顺序与清单默认顺序：
 * - 用户排过的 id 保持相对顺序；
 * - 用户顺序里没有的 id（新上架组件 / 首次打开）按清单顺序，插在「清单里前一个已存在项」之后，
 *   前面一个都找不到就放最前。
 */
function mergeOrder(stored: string[]): DashCardId[] {
  const known = new Set<string>(DASH_CARDS)
  const placed = new Set<string>()
  const out: DashCardId[] = []
  for (const id of stored) {
    if (!known.has(id) || placed.has(id)) continue
    out.push(id as DashCardId)
    placed.add(id)
  }
  for (let i = 0; i < WIDGET_META.length; i++) {
    const id = WIDGET_META[i].id as DashCardId
    if (placed.has(id)) continue
    let insertAt = 0
    for (let j = i - 1; j >= 0; j--) {
      const idx = out.indexOf(WIDGET_META[j].id as DashCardId)
      if (idx >= 0) {
        insertAt = idx + 1
        break
      }
    }
    out.splice(insertAt, 0, id)
    placed.add(id)
  }
  return out
}

/** 与 WIDGET_META 求交集后的完整顺序；自定义快捷方式实例缀在末尾，同样参与拖拽排序 */
const orderedCards = computed<string[]>(() => [
  ...mergeOrder(orderIds.value),
  ...shortcutOrderIds.value.map((id) => SHORTCUT_PREFIX + id),
])

const visibleCards = computed<string[]>(() =>
  orderedCards.value.filter((id) => !hiddenIds.value.includes(id)))

const hiddenCards = computed<string[]>(() =>
  orderedCards.value.filter((id) => hiddenIds.value.includes(id)))

/** 某张卡当前生效的尺寸：用户改过且在可选档里就用用户的，否则用元数据默认值 */
function widgetSize(id: string): WidgetSize {
  if (id.startsWith(SHORTCUT_PREFIX)) return [1, 1]
  const meta = WIDGET_META_BY_ID[id]
  const fallback: WidgetSize = meta ? [meta.w, meta.h] : [5, 3]
  if (!meta) return fallback
  const raw = sizeMap.value[id]
  if (raw && meta.sizes.some((s) => s[0] === raw[0] && s[1] === raw[1])) return raw
  return fallback
}

/** 宽度档（响应式正方形格下为 1 / 3 / 4 / 5 / 6）：给 CSS 的 is-w{列数} 判断用 */
function widgetWidth(id: string): number {
  return widgetSize(id)[0]
}

function setWidgetSize(id: string, w: number, h: number): boolean {
  if (id.startsWith(SHORTCUT_PREFIX)) return false // 自定义快捷方式固定 1×1
  const meta = WIDGET_META_BY_ID[id]
  if (!meta) return false
  if (!meta.sizes.some((s) => s[0] === w && s[1] === h)) return false
  const cur = widgetSize(id)
  if (cur[0] === w && cur[1] === h) return false
  const next = { ...sizeMap.value }
  if (w === meta.w && h === meta.h) delete next[id]
  else next[id] = [w, h]
  sizeMap.value = next
  persist()
  return true
}

function hideCard(id: string): boolean {
  if (hiddenIds.value.includes(id)) return true
  // 至少留一张可见卡，否则卡片区空掉看起来像加载失败
  if (visibleCards.value.length <= 1) return false
  hiddenIds.value = [...hiddenIds.value, id]
  persist()
  return true
}

function showCard(id: string) {
  if (!hiddenIds.value.includes(id)) return
  hiddenIds.value = hiddenIds.value.filter((x) => x !== id)
  persist()
}

/** 把完整顺序拆回固定卡顺序 + 自定义快捷方式顺序 */
function splitOrder(ids: string[]) {
  const fixed: string[] = []
  const scs: string[] = []
  for (const id of ids) {
    if (id.startsWith(SHORTCUT_PREFIX)) scs.push(id.slice(SHORTCUT_PREFIX.length))
    else fixed.push(id)
  }
  return { fixed, scs }
}

/** 拖拽重排：走完整顺序（含隐藏卡），隐藏项保留位置 */
function reorderCards(ids: string[]): boolean {
  const current = orderedCards.value
  if (ids.length !== current.length || new Set(ids).size !== ids.length) return false
  const known = new Set<string>(current)
  if (ids.some((id) => !known.has(id))) return false
  if (ids.every((id, i) => id === current[i])) return false
  const { fixed, scs } = splitOrder(ids)
  orderIds.value = fixed
  shortcutOrderIds.value = scs
  persist()
  return true
}

/** 两张卡对调：编辑布局里的拖拽 / 点选交换都走这里，只动完整顺序 */
function swapCards(a: string, b: string): boolean {
  if (a === b) return false
  const ids: string[] = orderedCards.value.slice()
  const i = ids.indexOf(a)
  const j = ids.indexOf(b)
  if (i < 0 || j < 0) return false
  ;[ids[i], ids[j]] = [ids[j], ids[i]]
  const { fixed, scs } = splitOrder(ids)
  orderIds.value = fixed
  shortcutOrderIds.value = scs
  persist()
  return true
}

/** 组件中心每点一次「添加」生成一个新实例，最多 40 个免得铺满屏幕 */
function addShortcut(cfg?: Partial<ShortcutConfig>): string | null {
  if (shortcutOrderIds.value.length >= 40) return null
  const id = 'sc_' + Date.now().toString(36) + Math.random().toString(36).slice(2, 6)
  shortcutMap.value = {
    ...shortcutMap.value,
    [id]: {
      kind: cfg?.kind || 'web', label: cfg?.label || '', url: cfg?.url || '',
      path: cfg?.path || '', bookmarkId: cfg?.bookmarkId || '',
    },
  }
  shortcutOrderIds.value = [...shortcutOrderIds.value, id]
  hiddenIds.value = hiddenIds.value.filter((x) => x !== SHORTCUT_PREFIX + id)
  persist()
  return id
}

/** 从总览与存档中彻底删除一个快捷方式实例 */
function removeShortcut(id: string) {
  if (!shortcutMap.value[id]) return
  const next = { ...shortcutMap.value }
  delete next[id]
  shortcutMap.value = next
  shortcutOrderIds.value = shortcutOrderIds.value.filter((x) => x !== id)
  hiddenIds.value = hiddenIds.value.filter((x) => x !== SHORTCUT_PREFIX + id)
  persist()
}

function updateShortcut(id: string, cfg: ShortcutConfig) {
  if (!shortcutMap.value[id]) return
  shortcutMap.value = { ...shortcutMap.value, [id]: cfg }
  persist()
}

function shortcutConfig(id: string): ShortcutConfig | undefined {
  return shortcutMap.value[id.slice(SHORTCUT_PREFIX.length)]
}

/** 一键清空：全部卡片收进隐藏（保留顺序 / 尺寸 / 快捷方式配置），可从组件中心或恢复默认找回 */
function clearCards() {
  if (!visibleCards.value.length) return false
  hiddenIds.value = [...orderedCards.value]
  persist()
  return true
}

function resetCards() {
  const defaultHidden = WIDGET_META.filter((m) => m.defaultHidden).map((m) => m.id)
  const sameHidden = defaultHidden.length === hiddenIds.value.length &&
    defaultHidden.every((id) => hiddenIds.value.includes(id))
  if (sameHidden && !orderIds.value.length && !Object.keys(sizeMap.value).length &&
    !shortcutOrderIds.value.length) return false
  hiddenIds.value = defaultHidden
  orderIds.value = []
  sizeMap.value = {}
  shortcutMap.value = {}
  shortcutOrderIds.value = []
  persist()
  return true
}

// ---- 场景预设分组 ----
const scenesRef = scenes

function snapshotScene(name: string): DashScene {
  return {
    id: 'scn_' + Date.now().toString(36) + Math.random().toString(36).slice(2, 6),
    name: name.trim().slice(0, 24),
    hidden: [...hiddenIds.value],
    order: [...orderIds.value],
    sizes: { ...sizeMap.value },
  }
}

function saveScene(name: string): DashScene | null {
  const clean = name.trim().slice(0, 24)
  if (!clean) return null
  const existing = scenesRef.value.find((s) => s.name === clean)
  if (existing) {
    const snap = snapshotScene(clean)
    scenesRef.value = scenesRef.value.map((s) => (s.id === existing.id ? { ...snap, id: s.id } : s))
    persist()
    return scenesRef.value.find((s) => s.id === existing.id) || null
  }
  const snap = snapshotScene(clean)
  scenesRef.value = [...scenesRef.value, snap].slice(0, 20)
  persist()
  return snap
}

function overwriteScene(id: string): boolean {
  const target = scenesRef.value.find((s) => s.id === id)
  if (!target) return false
  const snap = snapshotScene(target.name)
  scenesRef.value = scenesRef.value.map((s) => (s.id === id ? { ...snap, id } : s))
  persist()
  return true
}

function renameScene(id: string, name: string): boolean {
  const clean = name.trim().slice(0, 24)
  if (!clean || !scenesRef.value.some((s) => s.id === id)) return false
  scenesRef.value = scenesRef.value.map((s) => (s.id === id ? { ...s, name: clean } : s))
  persist()
  return true
}

function deleteScene(id: string): boolean {
  if (!scenesRef.value.some((s) => s.id === id)) return false
  scenesRef.value = scenesRef.value.filter((s) => s.id !== id)
  persist()
  return true
}

function applyScene(id: string): boolean {
  const s = scenesRef.value.find((x) => x.id === id)
  if (!s) return false
  const known = new Set<string>(DASH_CARDS)
  const validHidden = new Set<string>([...known, ...Object.keys(shortcutMap.value).map((k) => SHORTCUT_PREFIX + k)])
  hiddenIds.value = s.hidden.filter((x, i) => validHidden.has(x) && s.hidden.indexOf(x) === i)
  const { fixed, scs } = splitOrder(s.order)
  orderIds.value = fixed.filter((x, i) => known.has(x) && fixed.indexOf(x) === i)
  shortcutOrderIds.value = scs.filter((x, i) => !!shortcutMap.value[x] && scs.indexOf(x) === i)
  const sizes: Record<string, WidgetSize> = {}
  for (const [cid, val] of Object.entries(s.sizes)) {
    const meta = WIDGET_META_BY_ID[cid]
    if (meta?.sizes.some((opt) => opt[0] === val[0] && opt[1] === val[1])) sizes[cid] = val
  }
  sizeMap.value = sizes
  persist()
  return true
}

/** 一键生成「上班 / 摸鱼」等模板场景并立即应用，不影响用户已保存的其它场景 */
function createTemplateScene(key: 'work' | 'leisure'): DashScene | null {
  const tpl = SCENE_TEMPLATES.find((t) => t.key === key)
  if (!tpl) return null
  const picked = new Set(tpl.cards)
  hiddenIds.value = orderedCards.value.filter((id) => !picked.has(id))
  const sizes: Record<string, WidgetSize> = {}
  for (const id of visibleCards.value) {
    const [w, h] = widgetSize(id)
    const meta = WIDGET_META_BY_ID[id]
    if (meta && (w !== meta.w || h !== meta.h)) sizes[id] = [w, h]
  }
  sizeMap.value = sizes
  const snap = snapshotScene(tpl.name)
  scenesRef.value = [...scenesRef.value.filter((s) => s.name !== tpl.name), snap].slice(0, 20)
  persist()
  return snap
}

export const dashPrefs = {
  orderedCards, visibleCards, hiddenCards, shortcutOrderIds, shortcutConfig, scenes: scenesRef,
  hideCard, showCard, reorderCards, swapCards, clearCards, resetCards,
  addShortcut, removeShortcut, updateShortcut,
  widgetSize, widgetWidth, setWidgetSize,
  saveScene, overwriteScene, renameScene, deleteScene, applyScene, createTemplateScene,
}

/** 尺寸档列表（组件中心 / 卡片设置弹框读） */
export function widgetSizeOptions(id: string): readonly WidgetSize[] {
  if (id.startsWith(SHORTCUT_PREFIX)) return [[1, 1]]
  const meta = WIDGET_META_BY_ID[id]
  return meta ? meta.sizes : [[5, 3]]
}
