// useDashWidgets.ts — 总览「轻量小组件」的本地状态与数据接入
//
// 覆盖：下班倒计时（配色 + 读数）、网址导航（分组 + 网址列表）、换算器、电子木鱼、
// 今天吃什么、每日一言、今日诗词、纪念日、习惯打卡、下一个假期、日历、热搜榜。
// 本地偏好（倒计时设置 / 导航列表 / 打卡记录等）持久化在 localStorage 的
// qd_dash_widgets_v1；外部数据（热搜 / 一言 / 诗词 / 假期）走 DashFeedService
// 绑定（internal/hotlist / verse / holidaycn，免 key 公共接口），取不到时回退
// demoData 里的内置演示表，卡片不打断、只带「演示数据」角标。
import { computed, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useToast } from './useToast'
import { unwrap } from '../utils/api'
import { getErrorMessage } from '../utils/error'
import { logErr } from '../utils/logger'
import { HotList, NextHoliday, Poem, Quote } from '../../bindings/quickdock/services/dashfeed/dashfeedservice'
import {
  CONV_CATS, HOLIDAYS, HOT_DATA, LP_FILTERS, LP_ITEMS,
  QUOTE_LIST, POEM_LIST,
  type ConvUnit, type HotSourceId, type LpItem,
} from '../pages/dashboard/demoData'

const STORE_KEY = 'qd_dash_widgets_v1'

export interface AnnivItem { id: string; name: string; date: string }
export interface HabitItem { id: string; name: string; done: Record<string, boolean> }
export interface CountdownState {
  preset: string
  start: string
  end: string
  payday: number
  income: number
  incomeType: 'month' | 'day'
  workMode: 'statutory' | 'weekday'
  lunch: boolean
  lunchStart: string
  lunchEnd: string
  items: { payday: boolean; rest: boolean; holiday: boolean; earned: boolean }
  mascot: 'cat' | 'bird' | 'none'
  bg: 'theme' | 'color' | 'photo'
  mask: number
  fontColor: 'auto' | 'white' | 'purple' | 'blue' | 'pink' | 'orange' | 'green'
}

/** 推荐菜单：默认数据为空，用户在「菜单管理」里自己加；点「填入推荐菜单」时一次性灌入。 */
const DEFAULT_EATS = ['番茄炒蛋', '红烧肉', '麻辣烫', '黄焖鸡', '兰州拉面', '沙县小吃', '汉堡', '寿司',
  '蛋炒饭', '饺子', '轻食沙拉', '烤肉', '酸菜鱼', '盖浇饭', '螺蛳粉', '咖喱饭']
export const CD_SKINS = ['s1', 's8', 's2', 's3', 's4', 's5', 's6', 's7'] as const
export const CD_SKIN_KEYS: Record<string, string> = {
  s1: 'dashwCdSkinS1', s8: 'dashwCdSkinS8', s2: 'dashwCdSkinS2', s3: 'dashwCdSkinS3',
  s4: 'dashwCdSkinS4', s5: 'dashwCdSkinS5', s6: 'dashwCdSkinS6', s7: 'dashwCdSkinS7',
}
export const HOT_SOURCES: { id: HotSourceId; key: string }[] = [
  { id: 'douyin', key: 'dashwHotDouyin' },
  { id: 'zhihu', key: 'dashwHotZhihu' },
  { id: 'baidu', key: 'dashwHotBaidu' },
]
const HOT_SOURCE_IDS = HOT_SOURCES.map((s) => s.id)
const HOT_PAGE_SIZE = 10

/** 热搜一条：Rank 从 1 起，URL 为空表示演示数据（点了不跳）。 */
export interface HotFeedItem { rank: number; title: string; url: string; hot: string }
/** 每日一言：demo=true 时来自内置演示表。 */
export interface DashQuote { t: string; f: string; demo: boolean }
/** 今日诗词：后端一次返回一句，lines 里只有一项；演示数据可能多行。 */
export interface DashPoem { title: string; author: string; lines: string[]; demo: boolean }

function uid(): string {
  return 'w' + Date.now().toString(36) + Math.random().toString(36).slice(2, 6)
}
function pad2(n: number): string { return n < 10 ? '0' + n : String(n) }
function ymd(d: Date): string { return `${d.getFullYear()}-${pad2(d.getMonth() + 1)}-${pad2(d.getDate())}` }
function parseDate(s: string): Date {
  const m = /^(\d{4})-(\d{2})-(\d{2})$/.exec(s || '')
  if (!m) return new Date(2000, 0, 1)
  return new Date(Number(m[1]), Number(m[2]) - 1, Number(m[3]))
}
function dayDiff(a: Date, b: Date): number {
  return Math.round((b.getTime() - a.getTime()) / 86400000)
}
function formatConv(n: number): string {
  if (!Number.isFinite(n)) return '—'
  const a = Math.abs(n)
  if (a === 0) return '0'
  if (a >= 1e13 || a < 1e-6) return Number(n.toExponential(4)).toString()
  const str = String(Number(n.toPrecision(8)))
  if (str.includes('e')) return str
  const parts = str.split('.')
  parts[0] = parts[0].replace(/\B(?=(\d{3})+(?!\d))/g, ',')
  return parts.join('.')
}
function fmtDur(ms: number): string {
  const s = Math.max(0, Math.floor(ms / 1000))
  const h = Math.floor(s / 3600), m = Math.floor((s % 3600) / 60), sec = s % 60
  return `${pad2(h)}:${pad2(m)}:${pad2(sec)}`
}
/** localState 存储版本：v2 起默认数据全空（功德 0、纪念日/习惯/菜单/网址导航空），
 *  旧版本把演示数据（128 功德、3 条纪念日、4 个习惯、16 道菜、内置网址）存进了
 *  localStorage，读到时若与旧默认完全一致就忽略，回落到新的空默认。 */
const STORE_VERSION = 2
function defaultState() {
  return {
    v: STORE_VERSION,
    cd: {
      preset: 's1', start: '08:30', end: '17:30', payday: 15, income: 8500, incomeType: 'month',
      workMode: 'statutory', lunch: false, lunchStart: '12:00', lunchEnd: '13:00',
      items: { payday: true, rest: true, holiday: true, earned: true },
      mascot: 'cat', bg: 'color', mask: 25, fontColor: 'auto',
    } as CountdownState,
    // groupBy：书签卡分组维度（场景 scene / 集合 collection）；group 为选中的分组名或 all
    lp: { group: 'all', groupBy: 'scene' as 'scene' | 'collection', rows: 2, showName: true, items: [] as LpItem[] },
    conv: { cat: 'length', from: 'm', to: 'km', val: '1' },
    muyu: { merit: 0 },
    eats: { cur: '', items: [] as string[] },
    quote: { idx: 0 },
    anniv: { items: [] as AnnivItem[] },
    poem: { idx: 0 },
    hot: { source: 'douyin' as HotSourceId, page: 0 },
    habit: { items: [] as HabitItem[] },
  }
}
type LocalState = ReturnType<typeof defaultState>

/** 旧版默认演示数据特征：与旧默认值完全一致就当作「用户没动过」，回落到空默认 */
function isLegacyDefaultLp(items: LpItem[]): boolean {
  return items.length === LP_ITEMS.length && LP_ITEMS.every((it, i) => items[i].id === it.id)
}
function isLegacyDefaultAnniv(items: AnnivItem[]): boolean {
  const ids = ['a1', 'a2', 'a3']
  return items.length === ids.length && items.every((x, i) => x.id === ids[i])
}
function isLegacyDefaultHabit(items: HabitItem[]): boolean {
  const ids = ['h1', 'h2', 'h3', 'h4']
  return items.length === ids.length && items.every((x, i) => x.id === ids[i])
}
function isLegacyDefaultEats(items: string[]): boolean {
  return items.length === DEFAULT_EATS.length && items.every((x, i) => x === DEFAULT_EATS[i])
}

function loadLocal(): LocalState {
  const d = defaultState()
  try {
    const raw = JSON.parse(localStorage.getItem(STORE_KEY) || 'null')
    if (!raw || typeof raw !== 'object') return d
    const legacy = raw.v !== STORE_VERSION
    const cd = raw.cd
    if (cd && typeof cd === 'object') {
      if (CD_SKINS.includes(cd.preset)) d.cd.preset = cd.preset
      if (typeof cd.start === 'string') d.cd.start = cd.start
      if (typeof cd.end === 'string') d.cd.end = cd.end
      if (Number.isFinite(Number(cd.payday))) d.cd.payday = Math.max(1, Math.min(31, Number(cd.payday)))
      if (Number.isFinite(Number(cd.income))) d.cd.income = Math.max(0, Number(cd.income))
      if (cd.incomeType === 'day') d.cd.incomeType = 'day'
      if (cd.workMode === 'weekday') d.cd.workMode = 'weekday'
      if (typeof cd.lunch === 'boolean') d.cd.lunch = cd.lunch
      if (typeof cd.lunchStart === 'string') d.cd.lunchStart = cd.lunchStart
      if (typeof cd.lunchEnd === 'string') d.cd.lunchEnd = cd.lunchEnd
      if (cd.items && typeof cd.items === 'object') {
        for (const k of ['payday', 'rest', 'holiday', 'earned'] as const) {
          if (typeof cd.items[k] === 'boolean') d.cd.items[k] = cd.items[k]
        }
      }
      if (cd.mascot === 'cat' || cd.mascot === 'bird' || cd.mascot === 'none') d.cd.mascot = cd.mascot
      if (cd.bg === 'theme' || cd.bg === 'color' || cd.bg === 'photo') d.cd.bg = cd.bg
      if (Number.isFinite(Number(cd.mask))) d.cd.mask = Math.max(0, Math.min(70, Number(cd.mask)))
      if (['auto', 'white', 'purple', 'blue', 'pink', 'orange', 'green'].includes(cd.fontColor)) d.cd.fontColor = cd.fontColor
    }
    if (raw.lp && Array.isArray(raw.lp.items)) {
      type LpRawItem = { id?: unknown; name?: unknown; url?: unknown; letter?: unknown; cls?: unknown; group?: unknown }
      const items = (raw.lp.items as LpRawItem[]).filter((x) => x && typeof x.name === 'string' && typeof x.url === 'string')
        .map((x) => ({
          id: typeof x.id === 'string' ? x.id : uid(),
          name: String(x.name).slice(0, 40),
          url: String(x.url),
          letter: typeof x.letter === 'string' && x.letter ? x.letter : String(x.name).charAt(0).toUpperCase(),
          cls: typeof x.cls === 'string' ? x.cls : 'g1',
          group: typeof x.group === 'string' && x.group !== 'all' ? x.group : 'common',
        }))
      if (items.length && !(legacy && isLegacyDefaultLp(items))) d.lp.items = items
      if (typeof raw.lp.group === 'string' && raw.lp.group.length <= 80) d.lp.group = raw.lp.group
      if (raw.lp.groupBy === 'scene' || raw.lp.groupBy === 'collection') d.lp.groupBy = raw.lp.groupBy
      if (typeof raw.lp.rows === 'number' && (raw.lp.rows === 2 || raw.lp.rows === 3)) d.lp.rows = raw.lp.rows
      if (typeof raw.lp.showName === 'boolean') d.lp.showName = raw.lp.showName
    }
    if (raw.conv && typeof raw.conv === 'object') {
      const cat = CONV_CATS[raw.conv.cat] ? raw.conv.cat : 'length'
      d.conv.cat = cat
      const units = CONV_CATS[cat].units
      if (typeof raw.conv.from === 'string' && units[raw.conv.from]) d.conv.from = raw.conv.from
      else d.conv.from = Object.keys(units)[0]
      if (typeof raw.conv.to === 'string' && units[raw.conv.to]) d.conv.to = raw.conv.to
      else d.conv.to = Object.keys(units)[Math.min(1, Object.keys(units).length - 1)]
      if (typeof raw.conv.val === 'string') d.conv.val = raw.conv.val
    }
    if (raw.muyu && Number.isFinite(Number(raw.muyu.merit))) {
      const n = Math.max(0, Math.floor(Number(raw.muyu.merit)))
      if (!(legacy && n === 128)) d.muyu.merit = n
    }
    if (raw.eats && Array.isArray(raw.eats.items)) {
      const items = (raw.eats.items as unknown[]).filter((x): x is string => typeof x === 'string' && !!x.trim()).map((x) => x.slice(0, 20))
      const legacyDemo = legacy && isLegacyDefaultEats(items)
      if (items.length && !legacyDemo) d.eats.items = items
      if (typeof raw.eats.cur === 'string' && raw.eats.cur && !legacyDemo) d.eats.cur = raw.eats.cur
    }
    if (raw.quote && Number.isFinite(Number(raw.quote.idx))) d.quote.idx = Number(raw.quote.idx) % 10
    if (raw.poem && Number.isFinite(Number(raw.poem.idx))) d.poem.idx = Number(raw.poem.idx) % 8
    if (raw.anniv && Array.isArray(raw.anniv.items)) {
      type AnnivChecked = { id?: unknown; name: string; date: string }
      const items = (raw.anniv.items as AnnivChecked[])
        .filter((x) => !!x && typeof x.name === 'string' && /^\d{4}-\d{2}-\d{2}$/.test(String(x.date || '')))
        .map((x) => ({ id: typeof x.id === 'string' ? x.id : uid(), name: x.name.slice(0, 30), date: x.date }))
      if (!(legacy && isLegacyDefaultAnniv(items))) d.anniv.items = items
    }
    if (raw.habit && Array.isArray(raw.habit.items)) {
      type HabitChecked = { id?: unknown; name: string; done?: Record<string, boolean> }
      const items = (raw.habit.items as HabitChecked[])
        .filter((x) => !!x && typeof x.name === 'string')
        .map((x) => ({ id: typeof x.id === 'string' ? x.id : uid(), name: x.name.slice(0, 30), done: x.done && typeof x.done === 'object' ? x.done : {} }))
      if (!(legacy && isLegacyDefaultHabit(items))) d.habit.items = items
    }
    if (raw.hot && typeof raw.hot === 'object') {
      if (HOT_SOURCE_IDS.includes(raw.hot.source)) d.hot.source = raw.hot.source
      d.hot.page = raw.hot.page ? 1 : 0
    }
  } catch {
    /* 损坏的本地数据直接回默认，不让总览崩 */
  }
  return d
}

/** 假期视图的倒计时入参：与 holidayInfo 同形，便于总览卡与设置弹窗直接传入。 */
export interface CdHoliday {
  name: string
  startIn: number
  inProgress: boolean
}

/** 下班倒计时纯计算：总览卡与设置弹窗预览共用，保证预览和落盘后的读数完全一致。
 *  holiday 由 holiday-cn 视图注入（取不到时回退内置演示表），不再硬编码固定节日日期。 */
export function cdView(st: CountdownState, cur: Date, t: (key: string, params?: Record<string, unknown> | number | string) => string, holiday?: CdHoliday | null) {
  const [sh, sm] = String(st.start || '08:30').split(':').map((x) => Number(x) || 0)
  const [eh, em] = String(st.end || '17:30').split(':').map((x) => Number(x) || 0)
  const startAt = new Date(cur); startAt.setHours(sh, sm, 0, 0)
  const endAt = new Date(cur); endAt.setHours(eh, em, 0, 0)
  const [lh, lm] = String(st.lunchStart || '12:00').split(':').map((x) => Number(x) || 0)
  const [l2h, l2m] = String(st.lunchEnd || '13:00').split(':').map((x) => Number(x) || 0)
  const lunch1 = new Date(cur); lunch1.setHours(lh, lm, 0, 0)
  const lunch2 = new Date(cur); lunch2.setHours(l2h, l2m, 0, 0)
  let total = Math.max(60000, endAt.getTime() - startAt.getTime())
  if (st.lunch) {
    total = Math.max(3600000, total - Math.max(0, Math.min(endAt.getTime(), lunch2.getTime()) - Math.max(startAt.getTime(), lunch1.getTime())))
  }
  const worked = (at: Date) => {
    let w = Math.max(0, Math.min(at.getTime(), endAt.getTime()) - startAt.getTime())
    if (w > 0 && st.lunch) w -= Math.max(0, Math.min(at.getTime(), lunch2.getTime()) - Math.max(startAt.getTime(), lunch1.getTime()))
    return Math.max(0, w)
  }
  const restDay = st.workMode === 'weekday' && (cur.getDay() === 0 || cur.getDay() === 6)
  let pct = 0, timeText = ''
  if (restDay) { pct = 0; timeText = t('dashwCdRestDay') }
  else if (cur >= endAt) { pct = 1; timeText = t('dashwCdOff') }
  else if (cur < startAt) { pct = 0; timeText = fmtDur(total) }
  else { pct = Math.min(1, Math.max(0, worked(cur) / total)); timeText = fmtDur(endAt.getTime() - cur.getTime()) }

  const payDay = Math.min(31, Math.max(1, Number(st.payday) || 1))
  const d0 = new Date(cur.getFullYear(), cur.getMonth(), cur.getDate())
  const payOn = (y: number, m: number) => new Date(y, m, Math.min(payDay, new Date(y, m + 1, 0).getDate()))
  let nextPay = payOn(cur.getFullYear(), cur.getMonth())
  if (d0 > nextPay) nextPay = payOn(cur.getFullYear(), cur.getMonth() + 1)
  const payDiff = Math.round((nextPay.getTime() - d0.getTime()) / 86400000)
  const payVal = payDiff <= 0 ? t('dashwCdToday') : t('dashwCdDays', { n: payDiff })

  const wd = cur.getDay()
  let restVal: string, restSub: string
  if (wd === 0) { restVal = t('dashwCdToday'); restSub = t('dashwCdRestSun') }
  else if (wd === 6) { restVal = t('dashwCdToday'); restSub = t('dashwCdRestSat') }
  else { restVal = t('dashwCdDays', { n: 6 - wd }); restSub = t('dashwCdRestSat') }

  const holName = holiday?.name || '—'
  const holSub = holiday?.name
    ? (holiday.inProgress ? t('dashwCdHolidayToday') : t('dashwCdHolidaySub', { n: Math.max(0, holiday.startIn) }))
    : ''

  const income = Math.max(0, Number(st.income) || 0)
  const daily = st.incomeType === 'day' ? income : income / 21.75
  const weekend = cur.getDay() === 0 || cur.getDay() === 6
  // 两位小数：每秒增量通常只有几分钱，一位小数要十几秒才跳一档，看着像冻结；
  // 两位小数下每秒都在走，配合每秒时钟「今日赚了」才是活的计数器。
  const earnVal = weekend ? t('dashwCdEarnedRest') : '¥' + (daily * pct).toFixed(2)
  const earnSub = t('dashwCdDaily', { n: Math.round(daily) })

  return {
    timeText, pct,
    payVal, paySub: t('dashwCdPaydaySub', { d: payDay }),
    restVal, restSub, holName, holSub, earnVal, earnSub,
  }
}

export function useDashWidgets() {
  const { t, locale } = useI18n()
  const toast = useToast()
  const state = reactive<LocalState>(loadLocal())
  watch(state, () => {
    try { localStorage.setItem(STORE_KEY, JSON.stringify(state)) } catch { /* 存储满时忽略，本次会话仍可用 */ }
  }, { deep: true })

  // ---------------- 每秒时钟（倒计时 / 日历"今天"都读它） ----------------
  // 页面不可见时 WebView 会把定时器节流到极慢，读数会停在旧值——正好符合
  // 「不在前台可以不动」的语义：后台不空转，回前台 visibilitychange 立即补一拍重算。
  // 随总览激活态挂/摘（KeepAlive deactivate 时也要停，不能留在后台跑）。
  const clock = ref(Date.now())
  const tickClock = () => { clock.value = Date.now() }
  const onVisible = () => { if (!document.hidden) tickClock() }
  let clockTimer: number | null = null
  function attachClock() {
    if (clockTimer !== null) return
    tickClock()
    clockTimer = window.setInterval(onVisible, 1000)
    document.addEventListener('visibilitychange', onVisible)
  }
  function detachClock() {
    if (clockTimer === null) return
    window.clearInterval(clockTimer)
    clockTimer = null
    document.removeEventListener('visibilitychange', onVisible)
  }
  const now = computed(() => new Date(clock.value))
  const today = computed(() => ymd(now.value))

  // ---------------- 倒计时 ----------------
  const cd = computed(() => cdView(state.cd, now.value, t, holidayInfo.value))

  // ---------------- 假期 ----------------
  // 真实数据来自 holiday-cn（国务院公告），后端算好「下一个假期」视图；
  // 取不到时回退内置演示表（HOLIDAYS 2026–2028），并保持同样的卡片形状，
  // 模板无需区分数据来自哪里。
  interface HolidayView {
    name: string
    startIn: number
    inProgress: boolean
    left: number
    rangeText: string
    more: { name: string; date: string; days: number }[]
  }
  const holidayRemote = ref<HolidayView | null>(null)
  const holidayDemo = ref(true)
  const holidayInfo = computed<HolidayView | null>(() => {
    if (holidayRemote.value) return holidayRemote.value
    const t0 = now.value
    const base = new Date(t0.getFullYear(), t0.getMonth(), t0.getDate())
    const upcoming = HOLIDAYS
      .map((h) => ({ ...h, s: parseDate(h.start), e: parseDate(h.end) }))
      .filter((h) => h.e >= base)
      .sort((a, b) => a.s.getTime() - b.s.getTime())
    if (!upcoming.length) return null
    const cur = upcoming[0]
    const startIn = dayDiff(base, cur.s)
    const left = dayDiff(base, cur.e) + 1
    return {
      name: t(cur.nameKey),
      startIn, inProgress: startIn <= 0,
      left,
      rangeText: t('dashwHolidayRange', {
        start: cur.start.slice(5), end: cur.end.slice(5), n: Math.round((cur.e.getTime() - cur.s.getTime()) / 86400000) + 1,
      }),
      more: upcoming.slice(1, 4).map((h) => ({
        name: t(h.nameKey),
        date: h.start.slice(5),
        days: Math.max(0, dayDiff(base, h.s)),
      })),
    }
  })
  async function loadHoliday(force = false) {
    try {
      const info = unwrap<{
        current: { name: string; start: string; end: string; days: number }
        next: { name: string; start: string; end: string; days: number }
        inProgress: boolean
        daysLeft: number
        later: { name: string; start: string; end: string; days: number }[]
      }>(await NextHoliday(force))
      if (!info) throw new Error('假期数据为空')
      const base = new Date(now.value.getFullYear(), now.value.getMonth(), now.value.getDate())
      const h = info.inProgress ? info.current : info.next
      const end = parseDate(h.end)
      holidayRemote.value = {
        name: h.name,
        startIn: info.inProgress ? 0 : Math.max(0, info.daysLeft),
        inProgress: info.inProgress,
        left: Math.max(1, dayDiff(base, end) + 1),
        rangeText: t('dashwHolidayRange', { start: h.start.slice(5), end: h.end.slice(5), n: h.days }),
        more: (info.later || []).slice(0, 3).map((x) => ({
          name: x.name, date: x.start.slice(5), days: Math.max(0, dayDiff(base, parseDate(x.start))),
        })),
      }
      holidayDemo.value = false
    } catch (e) {
      // 静默回退内置演示表：假期数据 30 天才更新一次，失败多半是网络问题，
      // 不值得为它弹 toast 打断用户；下次进页面会再试。
      holidayDemo.value = true
      logErr('dash.holiday', e)
    }
  }

  // ---------------- 网址导航 ----------------
  const lpVisible = computed<LpItem[]>(() => {
    const g = state.lp.group
    return g === 'all' ? state.lp.items : state.lp.items.filter((x) => x.group === g)
  })
  function lpGroupLabel(g: string): string {
    const f = LP_FILTERS.find((x) => x[0] === g)
    return f ? t(f[1]) : g
  }
  function addLpItem(rawName: string, rawUrl: string, group: string) {
    const name = rawName.trim()
    let url = rawUrl.trim()
    if (!name || !url) { toast.error(t('dashwLpNeedBoth')); return false }
    if (!/^https?:\/\//i.test(url)) url = 'https://' + url
    const cls = ['g1', 'g2', 'g3', 'g4', 'g5', 'g6', 'g7', 'g8'][state.lp.items.length % 8]
    state.lp.items.push({
      id: uid(), name: name.slice(0, 24), url,
      letter: name.charAt(0).toUpperCase(), cls, group: group === 'all' ? 'common' : group,
    })
    toast.success(t('dashwLpAdded', { name }))
    return true
  }
  function removeLpItem(id: string) {
    state.lp.items = state.lp.items.filter((x) => x.id !== id)
    toast.success(t('dashwLpRemoved'))
  }

  // ---------------- 换算器 ----------------
  const convUnits = computed<Record<string, ConvUnit>>(() => CONV_CATS[state.conv.cat].units)
  const convResult = computed<{ ok: boolean; text: string }>(() => {
    const cat = CONV_CATS[state.conv.cat]
    const raw = state.conv.val.trim().replace(/,/g, '')
    if (raw === '' || !Number.isFinite(Number(raw))) return { ok: false, text: t('dashwConvInvalid') }
    const v = Number(raw)
    if (cat.temp) {
      const c = state.conv.from === 'c' ? v : state.conv.from === 'f' ? (v - 32) * 5 / 9 : v - 273.15
      const out = state.conv.to === 'c' ? c : state.conv.to === 'f' ? c * 9 / 5 + 32 : c + 273.15
      return { ok: true, text: String(Number(out.toFixed(4))) }
    }
    const from = cat.units[state.conv.from]?.f ?? 1
    const to = cat.units[state.conv.to]?.f ?? 1
    const out = v * from / to
    return { ok: true, text: formatConv(out) }
  })
  function setConvCat(key: string) {
    if (!CONV_CATS[key]) return
    state.conv.cat = key
    const ks = Object.keys(CONV_CATS[key].units)
    state.conv.from = ks[0]
    state.conv.to = ks[Math.min(1, ks.length - 1)]
  }
  function swapConv() {
    const a = state.conv.from
    state.conv.from = state.conv.to
    state.conv.to = a
  }
  function clearConv() { state.conv.val = '' }
  function convUnitName(key: string): string {
    const u = convUnits.value[key]
    if (!u) return key
    if (locale.value === 'en-US') return u.sym
    if (u.n === '里') return t('dashwUnitLi')
    if (u.n === '斤') return t('dashwUnitJin')
    return u.n
  }

  // ---------------- 电子木鱼 ----------------
  let audioCtx: AudioContext | null = null
  function playMuyuSound() {
    try {
      const Ctor = window.AudioContext || (window as typeof window & { webkitAudioContext?: typeof AudioContext }).webkitAudioContext
      if (!Ctor) return
      if (!audioCtx) audioCtx = new Ctor()
      const ctx = audioCtx
      if (ctx.state === 'suspended') void ctx.resume()
      const osc = ctx.createOscillator()
      const gain = ctx.createGain()
      osc.type = 'triangle'
      osc.frequency.setValueAtTime(520, ctx.currentTime)
      osc.frequency.exponentialRampToValueAtTime(150, ctx.currentTime + 0.12)
      gain.gain.setValueAtTime(0.22, ctx.currentTime)
      gain.gain.exponentialRampToValueAtTime(0.001, ctx.currentTime + 0.22)
      osc.connect(gain).connect(ctx.destination)
      osc.start()
      osc.stop(ctx.currentTime + 0.24)
    } catch { /* 音频不可用就只加功德，不打扰 */ }
  }
  function hitMuyu() {
    state.muyu.merit += 1
    playMuyuSound()
  }
  function resetMuyu() {
    if (!state.muyu.merit) return
    state.muyu.merit = 0
    toast.success(t('dashwMuyuResetToast'))
  }

  // ---------------- 今天吃什么 ----------------
  function rollEats() {
    const list = state.eats.items
    if (!list.length) return
    if (list.length === 1) { state.eats.cur = list[0]; return }
    let pick = state.eats.cur
    for (let i = 0; i < 8 && pick === state.eats.cur; i++) {
      pick = list[Math.floor(Math.random() * list.length)]
    }
    state.eats.cur = pick
  }
  function addEat(raw: string) {
    const name = raw.trim().slice(0, 20)
    if (!name) { toast.error(t('dashwEatsNeedName')); return false }
    if (state.eats.items.includes(name)) return true
    state.eats.items.push(name)
    if (!state.eats.cur) state.eats.cur = name
    toast.success(t('dashwEatsAdded', { name }))
    return true
  }
  function removeEat(name: string) {
    state.eats.items = state.eats.items.filter((x) => x !== name)
    if (state.eats.cur === name) state.eats.cur = state.eats.items[0] || ''
  }
  function resetEats() {
    state.eats.items = [...DEFAULT_EATS]
    state.eats.cur = DEFAULT_EATS[0]
  }

  // ---------------- 每日一言 / 今日诗词 ----------------
  // 首屏先用内置演示表占位，绑定调用成功后整块替换（demo=false 去掉角标）；
  // 手动「换一条 / 换一首」失败时 toast 报错并保留当前内容。
  const quoteItem = ref<DashQuote>({ t: QUOTE_LIST[0].t, f: QUOTE_LIST[0].f, demo: true })
  const poemItem = ref<DashPoem>({
    title: POEM_LIST[0].title, author: POEM_LIST[0].author, lines: POEM_LIST[0].lines, demo: true,
  })
  async function fetchQuote(silent: boolean, force = false): Promise<boolean> {
    try {
      const r = unwrap<{ text: string; from?: string; author?: string }>(await Quote(force))
      if (!r || !r.text) throw new Error('一言数据为空')
      quoteItem.value = { t: r.text, f: r.from || r.author || '', demo: false }
      return true
    } catch (e) {
      logErr('dash.quote', e)
      if (!silent) toast.error(getErrorMessage(e))
      return false
    }
  }
  async function fetchPoem(silent: boolean, force = false): Promise<boolean> {
    try {
      const r = unwrap<{ content: string; origin?: string; author?: string }>(await Poem(force))
      if (!r || !r.content) throw new Error('诗词数据为空')
      poemItem.value = { title: r.origin || '', author: r.author || '', lines: [r.content], demo: false }
      return true
    } catch (e) {
      logErr('dash.poem', e)
      if (!silent) toast.error(getErrorMessage(e))
      return false
    }
  }
  async function nextQuote() { return fetchQuote(false, true) }
  async function nextPoem() { return fetchPoem(false, true) }

  // ---------------- 纪念日 ----------------
  function annivInfo(item: AnnivItem) {
    const cur = now.value
    const t0 = new Date(cur.getFullYear(), cur.getMonth(), cur.getDate())
    const d = parseDate(item.date)
    const fmt = (x: Date) => locale.value === 'en-US'
      ? x.toLocaleDateString('en-US', { year: 'numeric', month: 'short', day: 'numeric' })
      : `${x.getFullYear()} 年 ${x.getMonth() + 1} 月 ${x.getDate()} 日`
    if (d > t0) {
      const left = dayDiff(t0, d)
      return { big: t('dashwAnnivDaysLeft', { n: left }), sub: fmt(d), today: false, soon: left <= 30 }
    }
    const next = new Date(t0.getFullYear(), d.getMonth(), d.getDate())
    if (next < t0) next.setFullYear(t0.getFullYear() + 1)
    const n = dayDiff(t0, next)
    const years = next.getFullYear() - d.getFullYear()
    if (n === 0) return { big: t('dashwAnnivToday'), sub: t('dashwAnnivNth', { n: years }), today: true, soon: true }
    const md = locale.value === 'en-US'
      ? next.toLocaleDateString('en-US', { month: 'short', day: 'numeric' })
      : `${next.getMonth() + 1} 月 ${next.getDate()} 日`
    return { big: t('dashwAnnivDaysLeft', { n }), sub: `${t('dashwAnnivNth', { n: years })} · ${md}`, today: false, soon: n <= 30 }
  }
  function addAnniv(name: string, date: string) {
    if (!name.trim() || !/^\d{4}-\d{2}-\d{2}$/.test(date)) { toast.error(t('dashwAnnivNeedBoth')); return false }
    state.anniv.items.push({ id: uid(), name: name.trim().slice(0, 30), date })
    toast.success(t('dashwAnnivAdded', { name: name.trim() }))
    return true
  }
  function removeAnniv(id: string) {
    state.anniv.items = state.anniv.items.filter((x) => x.id !== id)
  }

  // ---------------- 习惯养成 ----------------
  const weekDays = computed(() => {
    const cur = now.value
    const d = new Date(cur.getFullYear(), cur.getMonth(), cur.getDate())
    const wd = (d.getDay() + 6) % 7
    d.setDate(d.getDate() - wd)
    return Array.from({ length: 7 }, (_, i) => {
      const x = new Date(d.getFullYear(), d.getMonth(), d.getDate() + i)
      return { date: ymd(x), label: x.toLocaleDateString(locale.value === 'en-US' ? 'en-US' : 'zh-CN', { weekday: 'narrow' }) }
    })
  })
  const habitDoneToday = computed(() => state.habit.items.filter((h) => h.done[today.value]).length)
  function toggleHabit(item: HabitItem, date: string) {
    if (date > today.value) { toast.error(t('dashwHabitFuture')); return }
    if (item.done[date]) delete item.done[date]
    else item.done[date] = true
  }
  function addHabit(name: string) {
    if (!name.trim()) { toast.error(t('dashwHabitNeedName')); return false }
    state.habit.items.push({ id: uid(), name: name.trim().slice(0, 30), done: {} })
    toast.success(t('dashwHabitAdded', { name: name.trim() }))
    return true
  }
  function removeHabit(id: string) {
    state.habit.items = state.habit.items.filter((x) => x.id !== id)
  }

  // ---------------- 热搜榜 ----------------
  // 真实数据走 DashFeedService.HotList（抖音 / 知乎 / 百度公开端点，后端缓存
  // 10 分钟）；失败回退内置演示表。分页在本地切：真实数据每页 10 条循环，
  // 演示表沿用旧的「组」分页。
  const hotItems = ref<HotFeedItem[]>([])
  const hotDemo = ref(true)
  const hotLoading = ref(false)
  const hotList = computed<HotFeedItem[]>(() => {
    if (!hotDemo.value) {
      const pages = Math.max(1, Math.ceil(hotItems.value.length / HOT_PAGE_SIZE))
      const p = ((state.hot.page % pages) + pages) % pages
      return hotItems.value.slice(p * HOT_PAGE_SIZE, p * HOT_PAGE_SIZE + HOT_PAGE_SIZE)
    }
    const src = HOT_DATA[state.hot.source] || HOT_DATA.douyin
    const rows = src[state.hot.page % src.length] || []
    return rows.map((r, i) => ({ rank: i + 1, title: r[0] || '', url: '', hot: r[1] || '' }))
  })
  // 抖音只给纯数字热度（11946727），转成「1194.7万」这种可读串；
  // 知乎给的是「657 万热度」原样保留，百度给的是「置顶」「热」也原样。
  function fmtHot(raw: string): string {
    if (!/^\d+(\.\d+)?$/.test(raw)) return raw
    const n = Number(raw)
    if (n >= 1e8) return (n / 1e8).toFixed(1).replace(/\.0$/, '') + '亿'
    if (n >= 1e4) return (n / 1e4).toFixed(1).replace(/\.0$/, '') + '万'
    return String(Math.round(n))
  }
  async function loadHot(opts: { silent?: boolean; force?: boolean } = {}): Promise<boolean> {
    if (hotLoading.value) return false
    hotLoading.value = true
    try {
      const r = unwrap<{ rank?: number; title: string; url?: string; hot?: string }[]>(
        await HotList(state.hot.source, !!opts.force))
      if (!r || !r.length) throw new Error('热搜数据为空')
      hotItems.value = r.map((x, i) => ({
        rank: x.rank || i + 1, title: x.title, url: x.url || '', hot: fmtHot(x.hot || ''),
      }))
      hotDemo.value = false
      state.hot.page = 0
      return true
    } catch (e) {
      logErr('dash.hotlist', e)
      hotDemo.value = true
      if (!opts.silent) toast.error(getErrorMessage(e))
      return false
    } finally {
      hotLoading.value = false
    }
  }
  function nextHotPage() { state.hot.page++ }
  function setHotSource(id: HotSourceId) {
    if (state.hot.source === id) return
    state.hot.source = id
    state.hot.page = 0
    void loadHot()
  }
  function hotRefresh() { return loadHot({ force: true }) }

  // ---------------- 日历 ----------------
  const calView = reactive({ y: new Date().getFullYear(), m: new Date().getMonth() })
  function calMove(delta: number) {
    const d = new Date(calView.y, calView.m + delta, 1)
    calView.y = d.getFullYear()
    calView.m = d.getMonth()
  }
  function calToday() {
    const cur = new Date(clock.value)
    calView.y = cur.getFullYear()
    calView.m = cur.getMonth()
  }
  const calTitle = computed(() => new Date(calView.y, calView.m, 1).toLocaleDateString(
    locale.value === 'en-US' ? 'en-US' : 'zh-CN', { year: 'numeric', month: 'long' }))
  const calWeekHead = computed(() => {
    const base = new Date(2026, 0, 5) // Monday
    return Array.from({ length: 7 }, (_, i) => new Date(base.getFullYear(), base.getMonth(), base.getDate() + i)
      .toLocaleDateString(locale.value === 'en-US' ? 'en-US' : 'zh-CN', { weekday: 'narrow' }))
  })
  const calCells = computed(() => {
    const first = new Date(calView.y, calView.m, 1)
    const lead = (first.getDay() + 6) % 7
    const days = new Date(calView.y, calView.m + 1, 0).getDate()
    const list: { key: string; day: number; date: string; out: boolean; today: boolean; wk: boolean }[] = []
    for (let i = 0; i < 42; i++) {
      let c: Date
      let out = false
      if (i < lead) {
        c = new Date(calView.y, calView.m - 1, new Date(calView.y, calView.m, 0).getDate() - lead + 1 + i)
        out = true
      } else if (i >= lead + days) {
        c = new Date(calView.y, calView.m + 1, i - lead - days + 1)
        out = true
      } else {
        c = new Date(calView.y, calView.m, i - lead + 1)
      }
      const date = ymd(c)
      list.push({ key: date + (out ? '-' + i : ''), day: c.getDate(), date, out, today: date === today.value, wk: i % 7 >= 5 })
    }
    return list
  })

  return {
    state, t, now, today, attachClock, detachClock,
    cd,
    holidayInfo, holidayDemo, loadHoliday, fetchQuote, fetchPoem,
    lpVisible, lpGroupLabel, addLpItem, removeLpItem,
    convUnits, convResult, setConvCat, swapConv, clearConv, convUnitName,
    hitMuyu, resetMuyu,
    rollEats, addEat, removeEat, resetEats,
    quoteItem, poemItem, nextQuote, nextPoem,
    annivInfo, addAnniv, removeAnniv,
    weekDays, habitDoneToday, toggleHabit, addHabit, removeHabit,
    hotList, hotDemo, hotLoading, loadHot, hotRefresh, nextHotPage, setHotSource,
    calView, calMove, calToday, calTitle, calWeekHead, calCells,
  }
}
