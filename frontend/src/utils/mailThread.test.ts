import { describe, expect, it } from 'vitest'
import type { MailMessage } from '../types/mail'
import { groupMailThreads, mailThreadKey } from './mailThread'

function msg(id: string, dateMs: number, extra: Partial<MailMessage> = {}): MailMessage {
  return {
    id, accountId: 'mb-1', folderName: 'INBOX', uid: 1, subject: '', fromName: '', fromAddr: '',
    dateMs, flags: '', size: 0, bodyPreview: '', bodyText: '', bodyHtml: '', emlPath: '',
    bodyFetched: false, messageId: '', inReplyTo: '', references: '', createdAt: 0, ...extra,
  }
}

describe('mailThread', () => {
  it('按 In-Reply-To 聚拢并按时间倒序', () => {
    const list = [
      msg('a', 100, { messageId: '<root@x>' }),
      msg('b', 300, { inReplyTo: '<root@x>' }),
      msg('c', 200, { inReplyTo: '<ROOT@x>' }),
    ]
    expect(mailThreadKey(list[0])).toBe('root@x')
    const out = groupMailThreads(list)
    expect(out.map((m) => m.id)).toEqual(['b', 'c', 'a'])
    expect(out.map((m) => m.threadCount)).toEqual([3, 3, 3])
  })

  it('无线程头的邮件各自独立', () => {
    const out = groupMailThreads([msg('a', 100), msg('b', 200)])
    expect(out.map((m) => m.id)).toEqual(['b', 'a'])
    expect(out.every((m) => m.threadCount === 1)).toBe(true)
  })
})
