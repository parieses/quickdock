// useDashPrefs.ts — 总览卡片的「显隐 + 排序」应用级偏好
//
// 真相在代码的 DASH_CARDS 清单里，app_state 只存偏好：读出后与清单求交集，
// 已删卡片自动丢弃、新增卡片自动补进默认位置。顺序含隐藏项，恢复时原地回归。
// 旧版本把两份偏好写进 localStorage（qd_dash_hidden / qd_dash_order），
// 首次从 KV 读到空值时接管旧值，避免老用户升级后卡片排版被重置。
//
// 单例：卡片区与设置页必须看到同一份；读只做一次（两条入口共享同一个 Promise），
// 写按序号丢弃过期响应，防止慢响应覆盖刚改过的顺序。

import { computed, ref } from 'vue'
import { GetValue, SetValue } from '../../bindings/quickdock/services/appservice'
import { unwrap } from '../utils/api'
import { logErr } from '../utils/logger'

/** 总览卡片 id（模板里每张 section.card 的 data-dash-card 必须与此一一对应） */
export const DASH_CARDS = [
  'next', 'recent', 'shelf', 'todo', 'scripts', 'mail', 'ports', 'resident', 'git', 'monitor', 'ai', 'review',
] as const
export type DashCardId = (typeof DASH_CARDS)[number]

/** 卡片标题的 i18n key 唯一表：总览页与设置页共用，不各写一份导致文案漂移 */
export const DASH_CARD_TITLE_KEYS: Record<DashCardId, string> = {
  next: 'dashNextTitle', recent: 'dash_recent_global', shelf: 'shelfTitle',
  todo: 'dash_today_todo', scripts: 'dash_scripts', mail: 'mailTitle',
  ports: 'dash_ports', resident: 'dash_env_resident', git: 'dash_git',
  monitor: 'dash_health', ai: 'dash_ai_usage', review: 'dash_review_title',
}

/** app_state KV 键：顺序与显隐合在一份 JSON 里，避免两次 IPC 之间读到半成品 */
export const DASH_CARDS_KEY = 'dashboard_cards'

interface DashCardPrefs { order: string[]; hidden: string[] }

const LEGACY_HIDDEN_KEY = 'qd_dash_hidden'
const LEGACY_ORDER_KEY = 'qd_dash_order'

const hiddenIds = ref<string[]>([])
const orderIds = ref<string[]>([])
let loadPromise: Promise<void> | null = null
let writeSeq = 0

function stringsOf(raw: unknown): string[] {
  return Array.isArray(raw) ? raw.filter((x): x is string => typeof x === 'string') : []
}

function parsePrefs(raw: string): DashCardPrefs {
  try {
    const obj: unknown = JSON.parse(raw)
    if (!obj || typeof obj !== 'object') return { order: [], hidden: [] }
    const v = obj as Record<string, unknown>
    return { order: stringsOf(v.order), hidden: stringsOf(v.hidden) }
  } catch {
    return { order: [], hidden: [] }
  }
}

function legacyPrefs(): DashCardPrefs {
  try {
    return {
      order: stringsOf(JSON.parse(localStorage.getItem(LEGACY_ORDER_KEY) || '[]')),
      hidden: stringsOf(JSON.parse(localStorage.getItem(LEGACY_HIDDEN_KEY) || '[]')),
    }
  } catch {
    return { order: [], hidden: [] }
  }
}

function applyPrefs(prefs: DashCardPrefs) {
  const known = new Set<string>(DASH_CARDS)
  orderIds.value = prefs.order.filter((id, i) => known.has(id) && prefs.order.indexOf(id) === i)
  hiddenIds.value = prefs.hidden.filter((id) => known.has(id))
}

/** 读取一次；卡片区与设置页并发调用也只发一次 IPC。偏好坏了退回清单默认顺序。 */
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
  const payload = JSON.stringify({ order: orderedCards.value, hidden: hiddenIds.value })
  void SetValue(DASH_CARDS_KEY, payload).catch((e) => {
    if (seq !== writeSeq) return
    logErr('dashboard.cards.save', e)
  })
}

/** 与 DASH_CARDS 求交集后的完整顺序：先按用户排过的 id，再按清单顺序补齐新卡。 */
const orderedCards = computed<DashCardId[]>(() => {
  const known = new Set<string>(DASH_CARDS)
  const placed = new Set<string>()
  const out: DashCardId[] = []

  for (const id of orderIds.value) {
    if (!known.has(id) || placed.has(id)) continue
    out.push(id as DashCardId)
    placed.add(id)
  }
  for (const id of DASH_CARDS) {
    if (placed.has(id)) continue
    out.push(id)
    placed.add(id)
  }
  return out
})

const visibleCards = computed<DashCardId[]>(() =>
  orderedCards.value.filter((id) => !hiddenIds.value.includes(id)))

const hiddenCards = computed<DashCardId[]>(() =>
  orderedCards.value.filter((id) => hiddenIds.value.includes(id)))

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

function canMoveUp(id: DashCardId) { return orderedCards.value.indexOf(id) > 0 }
function canMoveDown(id: DashCardId) {
  const i = orderedCards.value.indexOf(id)
  return i >= 0 && i < orderedCards.value.length - 1
}

function resetCards() {
  if (!hiddenIds.value.length && !orderIds.value.length) return false
  hiddenIds.value = []
  orderIds.value = []
  persist()
  return true
}

export const dashPrefs = {
  orderedCards, visibleCards, hiddenCards,
  hideCard, showCard, showAllCards, moveCard, reorderCards,
  canMoveUp, canMoveDown, resetCards,
}
