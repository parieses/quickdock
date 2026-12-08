// 日历与重复规则的日期工具。
//
// 抽出来是因为待办页与今日视图都要渲染 6×7 月历、都要按重复规则推进 occurrence。
// 两份实现一旦漂移，表现就是「同一条重复待办在两个页面出现在不同日期」——
// 这种 bug 从界面现象反推不到根因，所以在有第二使用者之前就收口。
//
// 全程用本地日期构造器（new Date(y, m, d)）：'YYYY-MM-DD' 会被当成 UTC 解析，
// 东八区跨日会偏一天。

export interface RecurrenceForm {
  kind: string      // none | daily | weekly | monthly
  timeOfDay: string // HH:MM
  weekdays: string  // 逗号分隔 0-6（0=周日）
  dayOfMonth?: number // monthly：用户设定的「几号」，跨小月保留（31 → 28 → 31）
}

export function parseDateOnly(s: string): Date | null {
  const m = /^(\d{4})-(\d{2})-(\d{2})$/.exec(s)
  if (!m) return null
  const d = new Date(Number(m[1]), Number(m[2]) - 1, Number(m[3]))
  return Number.isNaN(d.getTime()) ? null : d
}

export function formatDateOnly(d: Date): string {
  const p = (n: number) => String(n).padStart(2, '0')
  return `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())}`
}

/** 按重复规则把某个截止日推进到下一周期（仅取日期部分，不含时分秒）。 */
export function nextDueDate(due: string, f: RecurrenceForm): string {
  const base = parseDateOnly(due) || new Date()
  base.setHours(0, 0, 0, 0)
  const next = new Date(base.getTime())
  if (f.kind === 'weekly') {
    const days = f.weekdays.split(',').map(s => Number(s.trim()))
      .filter(n => Number.isInteger(n) && n >= 0 && n <= 6)
    if (days.length) {
      let step = 1
      while (step <= 7 && !days.includes((base.getDay() + step) % 7)) step++
      next.setDate(base.getDate() + Math.min(step, 7))
    } else {
      next.setDate(base.getDate() + 7)
    }
  } else if (f.kind === 'monthly') {
    const day = base.getDate()
    next.setDate(1) // 先落到月初，规避 setMonth 的溢出（1/31 -> 3/3）
    next.setMonth(next.getMonth() + 1)
    const last = new Date(next.getFullYear(), next.getMonth() + 1, 0).getDate()
    next.setDate(Math.min(day, last))
  } else {
    next.setDate(base.getDate() + 1) // daily / none 兜底
  }
  return formatDateOnly(next)
}

/** 把带时间的日期字符串按「天数差」整体平移（保留原来的时刻）。 */
export function diffDays(from: string, to: string): number {
  const a = parseDateOnly(from.slice(0, 10))
  const b = parseDateOnly(to.slice(0, 10))
  if (!a || !b) return 1
  return Math.round((b.getTime() - a.getTime()) / 86400000)
}

export function shiftDays(s: string, days: number): string {
  if (!s) return ''
  const d = parseDateOnly(s.slice(0, 10))
  if (!d) return s
  d.setDate(d.getDate() + days)
  return formatDateOnly(d) + s.slice(10)
}

export function todayString(): string {
  return formatDateOnly(new Date())
}

/** 构建 6×7 共 42 个单元格（周一为起始列），供月历渲染。 */
export interface MonthCell {
  date: string
  day: number
  inMonth: boolean
  isToday: boolean
}

export function buildMonthCells(year: number, month: number, today = todayString()): MonthCell[] {
  const first = new Date(year, month, 1)
  let lead = first.getDay() - 1
  if (lead < 0) lead = 6
  const start = new Date(year, month, 1 - lead)
  const out: MonthCell[] = []
  for (let i = 0; i < 42; i++) {
    const d = new Date(start.getFullYear(), start.getMonth(), start.getDate() + i)
    out.push({
      date: formatDateOnly(d),
      day: d.getDate(),
      inMonth: d.getMonth() === month,
      isToday: formatDateOnly(d) === today,
    })
  }
  return out
}

/** 周一为起点的 [from, to] 日期区间，供「本周」视图调用后端。 */
export function weekRange(base = todayString()): [string, string] {
  const d = parseDateOnly(base) || new Date()
  const lead = d.getDay() === 0 ? 6 : d.getDay() - 1
  const from = new Date(d.getFullYear(), d.getMonth(), d.getDate() - lead)
  const to = new Date(from.getFullYear(), from.getMonth(), from.getDate() + 6)
  return [formatDateOnly(from), formatDateOnly(to)]
}
