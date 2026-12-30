// 邮件中心的数据类型（后端 services/mailclient 走 ApiResult.data 透传，需手写）。

export interface MailAccount {
  id: string
  email: string
  host: string
  port: number
  enabled: boolean
}

export interface MailFolder {
  id: string
  accountId: string
  name: string
  delimiter: string
  flags: string
  uidValidity: number
  uidNext: number
  unseen: number
  syncedAt: number
  offline: boolean
}

export interface MailMessage {
  id: string
  accountId: string
  folderName: string
  uid: number
  subject: string
  fromName: string
  fromAddr: string
  dateMs: number
  flags: string
  size: number
  bodyPreview: string
  bodyText: string
  bodyHtml: string
  emlPath: string
  bodyFetched: boolean
  messageId: string
  inReplyTo: string
  references: string
  createdAt: number
}

export interface MailAttachment {
  id: string
  messageId: string
  filename: string
  contentType: string
  size: number
  sha256: string
  path: string
}

export interface MailListResult {
  items: MailMessage[]
  total: number
}

export interface MailDetailResult {
  message: MailMessage
  attachments: MailAttachment[]
}

export interface AttachmentPreview {
  filename: string
  contentType: string
  url: string
}

export interface MailAttachmentInput {
  name: string
  contentType: string
  dataBase64: string
}

export interface MailContact {
  name: string
  email: string
}

export interface MailDraft {
  id: string
  accountId: string
  toAddrs: string
  ccAddrs: string
  subject: string
  body: string
  updatedAt: number
}
