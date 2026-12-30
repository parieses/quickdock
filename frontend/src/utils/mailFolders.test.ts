import { describe, expect, it } from 'vitest'
import { folderDisplayName, sortMailFolders } from './mailFolders'

const names = (folders: { name: string }[]) => folders.map((f) => f.name)
const t = (k: string) => k

describe('mailFolders', () => {
  it('系统文件夹固定在前，自定义按名称排后', () => {
    const input = [
      { name: '其他文件夹/邮件归档' },
      { name: 'Junk' },
      { name: 'Drafts' },
      { name: 'INBOX' },
      { name: '其他文件夹/QQ邮件订阅' },
      { name: 'Deleted Messages' },
      { name: 'Sent Messages' },
    ]
    expect(names(sortMailFolders(input))).toEqual([
      'INBOX', 'Sent Messages', 'Drafts', 'Deleted Messages', 'Junk',
      '其他文件夹/邮件归档', '其他文件夹/QQ邮件订阅',
    ])
    expect(names(input)[0]).toBe('其他文件夹/邮件归档') // 不改动原数组
  })

  it('系统名走 i18n，自定义去「其他文件夹/」前缀', () => {
    expect(folderDisplayName('INBOX', t)).toBe('mailFolderInbox')
    expect(folderDisplayName('Sent Messages', t)).toBe('mailFolderSent')
    expect(folderDisplayName('其他文件夹/QQ邮件订阅', t)).toBe('QQ邮件订阅')
    expect(folderDisplayName('其他文件夹\\邮件归档', t)).toBe('邮件归档')
    expect(folderDisplayName('工作/项目', t)).toBe('工作/项目')
  })
})
