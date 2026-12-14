// 行内 blame 的展示层：GitFileBlame 给的是 author + unix 秒，这里拼成
// 「张三 · 3 天前」这种一行放得下的小字。相对时间的口径与 Git 页一致：
// 分钟/小时/天内用相对，再老就用日期（相对时间超过一周没人读）。

import { i18n } from '../i18n'

const tf = (k: string, p?: Record<string, unknown>): string =>
  (i18n.global.t as (key: string, p?: Record<string, unknown>) => string)(k, p)

/** 单位上限：超过就落回日期。1 周 = 7d */
const DAY = 86400
const WEEK = 7 * DAY

function relativeTime(ts: number): string {
  const sec = Math.max(0, Math.floor(Date.now() / 1000) - ts)
  // 复用全局字典里的相对时间（momentsAgo/minutesAgo/hoursAgo/daysAgo 前后缀
  // 在两个语言包里各自成句），不再新增一组同义 key
  if (sec < 60) return tf('momentsAgo')
  if (sec < 3600) return Math.floor(sec / 60) + tf('minutesAgo')
  if (sec < DAY) return Math.floor(sec / 3600) + tf('hoursAgo')
  if (sec < WEEK) return Math.floor(sec / DAY) + tf('daysAgo')
  return new Date(ts * 1000).toLocaleDateString()
}

/**
 * blame 行尾小字。author 为空（ porcelain 偶尔拿不到）只显示时间；
 * 时间为 0（边界提交/未提交区）只显示作者。
 */
export function blameLabel(author: string, ts: number): string {
  const who = (author || '').trim()
  const when = ts > 0 ? relativeTime(ts) : ''
  if (who && when) return `${who} · ${when}`
  return who || when
}

/** 供单测注入固定的「现在」：时间比较全走这一个入口 */
export function blameNow(): number {
  return Math.floor(Date.now() / 1000)
}
