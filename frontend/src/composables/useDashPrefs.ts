// useDashPrefs.ts — 总览卡片的「显隐 + 排序 + 尺寸」应用级偏好
//
// 真相在代码的 WIDGET_META 清单里（pages/dashboard/widgetMeta.ts），app_state 只存偏好：
// 读出后与清单求交集，已删卡片自动丢弃、新增卡片按「前一个已存在项之后」补进默认位置。
// 顺序含隐藏项，恢复时原地回归。
// 尺寸（sizes）只存与默认值不同的 [宽, 高]；旧版本的 spans（只有宽度 3/6）读到时
// 自动折算成 sizes，其余多余字段忽略，降级打开不崩。
// 旧版本把两份偏好写进 localStorage（qd_dash_hidden / qd_dash_order），
// 首次从 KV 读到空值时接管旧值，避免老用户升级后卡片排版被重置。
//
// 单例：卡片区与组件中心必须看到同一份；读只做一次（两条入口共享同一个 Promise），
// 写按序号丢弃过期响应，防止慢响应覆盖刚改过的顺序。

import { computed, ref } from 'vue'
import { GetValue, SetValue } from '../../bindings/quickdock/services/appservice'
import { unwrap } from '../utils/api'
import { logErr } from '../utils/logger'
import { WIDGET_META, WIDGET_META_BY_ID, widgetSizesOf, type DashCardId, type WidgetSize } from '../pages/dashboard/widgetMeta'

export type { DashCardId, WidgetSize } from '../pages/dashboard/widgetMeta'

/** 总览卡片 id 清单：顺序即默认顺序（模板里每张卡的 v-if 必须与此对应） */
export const DASH_CARDS: readonly DashCardId[] = WIDGET_META.map((m) => m.id as DashCardId)

/** 卡片标题的 i18n key 唯一表：总览页与设置页共用，不各写各的导致文案漂移 */
export const DASH_CARD_TITLE_KEYS: Record<string, string> = Object.fromEntries(
  WIDGET_META.map((m) => [m.id, m.titleKey]),
)

/** app_state KV 键：顺序、显隐与尺寸合在一份 JSON 里，避免两次 IPC 之间读到半成品 */
export const DASH_CARDS_KEY = 'dashboard_cards'

interface DashCardPrefs {
  order: string[]
  hidden: string[]
  sizes: Record<string, WidgetSize>
}

const LEGACY_HIDDEN_KEY = 'qd_dash_hidden'
const LEGACY_ORDER_KEY = 'qd_dash_order'

const hiddenIds = ref<string[]>([])
const orderIds = ref<string[]>([])
const sizeMap = ref<Record<string, WidgetSize>>({})
let loadPromise: Promise<void> | null = null
let writeSeq = 0

function stringsOf(raw: unknown): string[] {
  return Array.isArray(raw) ? raw.filter((x): x is string => typeof x === 'string') : []
}

function isPair(raw: unknown): raw is [number, number] {
  return Array.isArray(raw) && raw.length === 2 &&
    typeof raw[0] === 'number' && typeof raw[1] === 'number'
}

function parsePrefs(raw: string): DashCardPrefs {
  try {
    const obj: unknown = JSON.parse(raw)
    if (!obj || typeof obj !== 'object') return { order: [], hidden: [], sizes: {} }
    const v = obj as Record<string, unknown>
    const sizes: Record<string, WidgetSize> = {}
    const sizesRaw = v.sizes && typeof v.sizes === 'object' ? (v.sizes as Record<string, unknown>) : {}
    for (const [id, val] of Object.entries(sizesRaw)) {
      if (!WIDGET_META_BY_ID[id] || !isPair(val)) continue
      const allow = widgetSizesOf(id)
      if (allow.some((s) => s[0] === val[0] && s[1] === val[1])) sizes[id] = [val[0], val[1]]
    }
    // 兼容旧版 spans（宽 3/6，无高度）：宽度映射到新尺寸档，高度沿用该卡默认
    const spansRaw = v.spans && typeof v.spans === 'object' ? (v.spans as Record<string, unknown>) : {}
    for (const [id, val] of Object.entries(spansRaw)) {
      if (sizes[id]) continue
      const meta = WIDGET_META_BY_ID[id]
      if (!meta || typeof val !== 'number') continue
      const hit = meta.sizes.find((s) => s[0] === val && s[1] === meta.h)
      if (hit) sizes[id] = [hit[0], hit[1]]
    }
    return { order: stringsOf(v.order), hidden: stringsOf(v.hidden), sizes }
  } catch {
    return { order: [], hidden: [], sizes: {} }
  }
}

function legacyPrefs(): DashCardPrefs {
  try {
    return {
      order: stringsOf(JSON.parse(localStorage.getItem(LEGACY_ORDER_KEY) || '[]')),
      hidden: stringsOf(JSON.parse(localStorage.getItem(LEGACY_HIDDEN_KEY) || '[]')),
      sizes: {},
    }
  } catch {
    return { order: [], hidden: [], sizes: {} }
  }
}

function applyPrefs(prefs: DashCardPrefs) {
  const known = new Set<string>(DASH_CARDS)
  const storedOrder = prefs.order.filter((id, i) => known.has(id) && prefs.order.indexOf(id) === i)
  orderIds.value = storedOrder
  const hidden = new Set(prefs.hidden.filter((id) => known.has(id)))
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
}

/** 读取一次；卡片区与组件中心并发调用也只发一次 IPC。偏好坏了退回清单默认顺序。 */
export function loadDashCards(): Promise<void> {
  if (!loadPromise) {
    loadPromise = (async () => {
      try {
        const raw = unwrap<string>(await GetValue(DASH_CARDS_KEY)) || ''
        applyPrefs(raw ? parsePrefs(raw) : legacyPrefs())
      } catch (e) {
        logErr('dashboard.cards.load', e)
        applyPrefs(legacyPrefs())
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
  const payload = JSON.stringify({ order: orderedCards.value, hidden: hiddenIds.value, sizes })
  void SetValue(DASH_CARDS_KEY, payload).catch((e) => {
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

/** 与 WIDGET_META 求交集后的完整顺序 */
const orderedCards = computed<DashCardId[]>(() => mergeOrder(orderIds.value))

const visibleCards = computed<DashCardId[]>(() =>
  orderedCards.value.filter((id) => !hiddenIds.value.includes(id)))

const hiddenCards = computed<DashCardId[]>(() =>
  orderedCards.value.filter((id) => hiddenIds.value.includes(id)))

/** 某张卡当前生效的尺寸：用户改过且在可选档里就用用户的，否则用元数据默认值 */
function widgetSize(id: DashCardId): WidgetSize {
  const meta = WIDGET_META_BY_ID[id]
  const fallback: WidgetSize = meta ? [meta.w, meta.h] : [3, 3]
  if (!meta) return fallback
  const raw = sizeMap.value[id]
  if (raw && meta.sizes.some((s) => s[0] === raw[0] && s[1] === raw[1])) return raw
  return fallback
}

/** 宽度档（3 / 6 / 9）：给 CSS 的 is-w6 / is-w9 判断用 */
function widgetWidth(id: DashCardId): number {
  return widgetSize(id)[0]
}

function setWidgetSize(id: DashCardId, w: number, h: number): boolean {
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

// 旧版宽度接口：保留给既有调用方（设置页 / 旧代码），内部落到 sizes 上
function widgetSpan(id: DashCardId): 3 | 6 {
  const w = widgetWidth(id)
  return w === 6 ? 6 : 3
}
function widgetSpanClass(id: DashCardId): string {
  return widgetSpan(id) === 6 ? 'span-6' : 'span-3'
}
function setWidgetSpan(id: DashCardId, span: number): boolean {
  const cur = widgetSize(id)
  return setWidgetSize(id, span, cur[1])
}

function hideCard(id: DashCardId): boolean {
  if (hiddenIds.value.includes(id)) return true
  // 至少留一张可见卡，否则卡片区空掉看起来像加载失败
  if (visibleCards.value.length <= 1) return false
  hiddenIds.value = [...hiddenIds.value, id]
  persist()
  return true
}

function showCard(id: DashCardId) {
  if (!hiddenIds.value.includes(id)) return
  hiddenIds.value = hiddenIds.value.filter((x) => x !== id)
  persist()
}

function showAllCards() {
  if (!hiddenIds.value.length) return
  hiddenIds.value = []
  persist()
}

/** 上移/下移以完整顺序（含隐藏卡）为基准，恢复的卡才回得到原位 */
function moveCard(id: DashCardId, dir: -1 | 1): boolean {
  const ids = orderedCards.value.slice()
  const i = ids.indexOf(id)
  const j = i + dir
  if (i < 0 || j < 0 || j >= ids.length) return false
  ;[ids[i], ids[j]] = [ids[j], ids[i]]
  orderIds.value = ids
  persist()
  return true
}

/** 拖拽重排：走与 moveCard 同一份完整顺序，隐藏项保留位置 */
function reorderCards(ids: string[]): boolean {
  const current = orderedCards.value
  if (ids.length !== current.length) return false
  const known = new Set<string>(current)
  if (ids.some((id) => !known.has(id))) return false
  if (ids.every((id, i) => id === current[i])) return false
  orderIds.value = [...ids]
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
  orderIds.value = ids
  persist()
  return true
}

function canMoveUp(id: DashCardId) { return orderedCards.value.indexOf(id) > 0 }
function canMoveDown(id: DashCardId) {
  const i = orderedCards.value.indexOf(id)
  return i >= 0 && i < orderedCards.value.length - 1
}

function resetCards() {
  const defaultHidden = WIDGET_META.filter((m) => m.defaultHidden).map((m) => m.id)
  const sameHidden = defaultHidden.length === hiddenIds.value.length &&
    defaultHidden.every((id) => hiddenIds.value.includes(id))
  if (sameHidden && !orderIds.value.length && !Object.keys(sizeMap.value).length) return false
  hiddenIds.value = defaultHidden
  orderIds.value = []
  sizeMap.value = {}
  persist()
  return true
}

export const dashPrefs = {
  orderedCards, visibleCards, hiddenCards,
  hideCard, showCard, showAllCards, moveCard, reorderCards, swapCards,
  canMoveUp, canMoveDown, resetCards,
  widgetSize, widgetWidth, setWidgetSize,
  widgetSpan, widgetSpanClass, setWidgetSpan,
}

/** 尺寸档列表（组件中心 / 卡片设置弹框读） */
export function widgetSizeOptions(id: string): readonly WidgetSize[] {
  const meta = WIDGET_META_BY_ID[id]
  return meta ? meta.sizes : [[3, 3]]
}
