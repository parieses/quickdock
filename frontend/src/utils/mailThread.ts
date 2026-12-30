import type { MailMessage } from '../types/mail'

export interface ThreadedMailMessage extends MailMessage {
  threadCount: number
}

/** 线程 key：优先 In-Reply-To / References 首项，其次 Message-ID，最后退回自身 id。 */
export function mailThreadKey(m: MailMessage): string {
  const clean = (s: string) => (s || '').trim().toLowerCase().replace(/^<|>$/g, '')
  const parent = clean(m.inReplyTo || '')
  if (parent) return parent
  const refs = (m.references || '').split(/\s+/).map(clean).find(Boolean)
  if (refs) return refs
  return clean(m.messageId || '') || m.id
}

/** 单页内按线程聚拢：同线程相邻、组内按时间倒序，线程间按最新时间倒序。 */
export function groupMailThreads(list: MailMessage[]): ThreadedMailMessage[] {
  const groups = new Map<string, MailMessage[]>()
  for (const m of list) {
    const key = mailThreadKey(m)
    const arr = groups.get(key) || []
    arr.push(m)
    groups.set(key, arr)
  }
  const ordered = Array.from(groups.values()).map((arr) => arr.sort((a, b) => b.dateMs - a.dateMs))
  ordered.sort((a, b) => b[0].dateMs - a[0].dateMs)
  return ordered.flat().map((m) => ({ ...m, threadCount: (groups.get(mailThreadKey(m)) || []).length }))
}
