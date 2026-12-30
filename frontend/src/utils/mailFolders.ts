// mailFolders.ts — 文件夹排序与显示名；IMAP 原始名仍用于后端请求
const SYSTEM_ORDER: [string, string][] = [
  ['inbox', 'mailFolderInbox'],
  ['sent messages', 'mailFolderSent'],
  ['sent', 'mailFolderSent'],
  ['drafts', 'mailFolderDrafts'],
  ['deleted messages', 'mailFolderTrash'],
  ['deleted', 'mailFolderTrash'],
  ['trash', 'mailFolderTrash'],
  ['junk', 'mailFolderJunk'],
  ['junk e-mail', 'mailFolderJunk'],
]
const CUSTOM_PREFIX = /^其他文件夹[\\/]/

function systemIndex(name: string): number {
  const lower = name.trim().toLowerCase()
  return SYSTEM_ORDER.findIndex(([n]) => n === lower)
}

function customLabel(name: string): string {
  return name.replace(CUSTOM_PREFIX, '')
}

export function sortMailFolders<T extends { name: string }>(folders: T[]): T[] {
  return [...folders].sort((a, b) => {
    const ia = systemIndex(a.name), ib = systemIndex(b.name)
    const oa = ia < 0 ? SYSTEM_ORDER.length : ia
    const ob = ib < 0 ? SYSTEM_ORDER.length : ib
    if (oa !== ob) return oa - ob
    return oa === SYSTEM_ORDER.length ? customLabel(a.name).localeCompare(customLabel(b.name), 'zh-CN') : 0
  })
}

export function folderDisplayName(name: string, t: (key: string) => string): string {
  const i = systemIndex(name)
  if (i >= 0) return t(SYSTEM_ORDER[i][1])
  return customLabel(name)
}
