// useMailCenter.ts — 邮件中心三栏页的状态与后端编排（P1 浏览 + P2 收发/标记 + P3 打磨 + P4 补全/批量/提醒 + P5 视图/筛选/模板）
import { computed, onScopeDispose, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { unwrap } from '../utils/api'
import { reportError } from '../utils/reportError'
import { debounce } from '../utils/debounce'
import { formatBytes } from '../utils/bytes'
import { writeStored } from '../utils/storage'
import { groupMailThreads } from '../utils/mailThread'
import { useToast } from './useToast'
import {
  ListAccounts, ListFolders, ListMessages, GetMessage, Sync, DownloadAttachment,
  SetFlags, MoveMessages, DeleteMessages, GetDraft, SaveDraft, SendMail,
  SetFolderOffline, PreviewAttachment, Contacts, PickComposeAttachments, CheckNewMail, ExportEML,
} from '../../bindings/quickdock/services/mailclient/service'
import { PickFolderPath } from '../../bindings/quickdock/services/plugin/pluginservice'
import type {
  MailAccount, MailFolder, MailMessage, MailAttachment, MailListResult, MailDetailResult, AttachmentPreview,
  MailAttachmentInput, MailContact,
} from '../types/mail'

interface ActivePreview extends AttachmentPreview {
  attachment: MailAttachment
}

const PAGE_LIMIT = 50
const UNIFIED_INBOX = '__inbox__'
const UNREAD_VIEW = '__unread__'
const STARRED_VIEW = '__starred__'
const ATTACHMENT_VIEW = '__attachment__'
const ALL_ACCOUNTS = '__all__'
const VIRTUAL_VIEWS = [UNIFIED_INBOX, UNREAD_VIEW, STARRED_VIEW, ATTACHMENT_VIEW]

export interface MailSnippet {
  name: string
  text: string
}

export interface MailRule {
  field: 'from' | 'subject'
  keyword: string
  action: 'star' | 'move'
  target: string
}

function loadRules(): MailRule[] {
  try {
    const arr = JSON.parse(readStored('quickdock.mail.rules', '[]'))
    return Array.isArray(arr)
      ? arr.filter((x): x is MailRule =>
        !!x && (x.field === 'from' || x.field === 'subject')
        && (x.action === 'star' || x.action === 'move')
        && typeof x.keyword === 'string' && typeof x.target === 'string')
      : []
  } catch { return [] }
}

function readStored(key: string, fallback: string): string {
  try { return localStorage.getItem(key) ?? fallback } catch { return fallback }
}

export function useMailCenter() {
  const { t } = useI18n()
  const toast = useToast()

  const accounts = ref<MailAccount[]>([])
  const accountId = ref('')
  const folders = ref<MailFolder[]>([])
  const folder = ref('INBOX')
  const messages = ref<MailMessage[]>([])
  const total = ref(0)
  const offset = ref(0)
  const query = ref('')
  const filterFrom = ref('')
  const filterDays = ref('')
  const filterAttach = ref(false)
  const effectiveQuery = computed(() => [
    filterFrom.value.trim() && `from:${filterFrom.value.trim()}`,
    filterDays.value && `after:${filterDays.value}`,
    filterAttach.value && 'has:attachment',
    query.value.trim(),
  ].filter((x): x is string => !!x).join(' '))
  const hasFilters = computed(() => !!filterFrom.value.trim() || !!filterDays.value || filterAttach.value)
  const loading = ref(false)
  const syncing = ref(false)
  const selectedId = ref('')
  const detail = ref<MailMessage | null>(null)
  const attachments = ref<MailAttachment[]>([])
  const loadingDetail = ref(false)
  const remoteAllowed = ref(false)
  const preview = ref<ActivePreview | null>(null)
  const initialized = ref(false)

  // 写信弹窗、草稿、附件与联系人补全
  const composeOpen = ref(false)
  const composeTo = ref('')
  const composeCc = ref('')
  const composeSubject = ref('')
  const composeBody = ref('')
  const composeAttachments = ref<MailAttachmentInput[]>([])
  const contacts = ref<MailContact[]>([])
  const sending = ref(false)
  const signature = ref(readStored('quickdock.mail.signature', ''))
  function loadSnippets(): MailSnippet[] {
    try {
      const arr = JSON.parse(readStored('quickdock.mail.snippets', '[]'))
      return Array.isArray(arr)
        ? arr.filter((x): x is MailSnippet => !!x && typeof x.name === 'string' && typeof x.text === 'string')
        : []
    } catch { return [] }
  }
  const snippets = ref<MailSnippet[]>(loadSnippets())
  const rules = ref<MailRule[]>(loadRules())

  // 多选与新邮件提醒
  const selectedIds = ref<string[]>([])
  const notifyEnabled = ref(localStorage.getItem('quickdock.mail.notify') !== '0')
  let notifyTimer: ReturnType<typeof setInterval> | null = null

  // 5 秒撤销条
  const undoLabel = ref('')
  const undoAction = ref<(() => Promise<void>) | null>(null)
  let undoTimer: ReturnType<typeof setTimeout> | null = null

  const currentAccount = computed(() => accounts.value.find((a) => a.id === accountId.value) || null)
  const isVirtual = computed(() => VIRTUAL_VIEWS.includes(folder.value))
  const threadedMessages = computed(() => groupMailThreads(messages.value))
  const hasMore = computed(() => offset.value + messages.value.length < total.value)
  const selected = computed(() => messages.value.find((m) => m.id === selectedId.value) || null)

  async function loadAccounts() {
    try {
      accounts.value = unwrap<MailAccount[]>(await ListAccounts()) || []
      if (!accounts.value.some((a) => a.id === accountId.value)) {
        accountId.value = accounts.value[0]?.id || ''
      }
      initialized.value = true
      syncNotifyTimer()
      if (accountId.value) {
        await loadFolders()
      } else {
        folders.value = []
        messages.value = []
        total.value = 0
      }
    } catch (e) {
      reportError(e, 'useMailCenter.loadAccounts')
    }
  }

  async function loadFolders() {
    if (!accountId.value) return
    try {
      const list = unwrap<MailFolder[]>(await ListFolders(accountId.value)) || []
      folders.value = list
      if (!list.some((f) => f.name === folder.value)) {
        folder.value = list[0]?.name || 'INBOX'
      }
      await loadMessages()
    } catch (e) {
      reportError(e, 'useMailCenter.loadFolders')
    }
  }

  async function loadMessages(append = false) {
    if (!accountId.value || !folder.value) return
    loading.value = true
    try {
      const res = unwrap<MailListResult>(await ListMessages(
        isVirtual.value ? '' : accountId.value, folder.value, effectiveQuery.value.trim(), offset.value, PAGE_LIMIT,
      ))
      messages.value = append ? [...messages.value, ...(res?.items || [])] : (res?.items || [])
      total.value = res?.total || 0
      if (!append) selectedIds.value = []
    } catch (e) {
      reportError(e, 'useMailCenter.loadMessages')
    } finally {
      loading.value = false
    }
  }

  async function sync() {
    if (!accountId.value || syncing.value) return
    syncing.value = true
    try {
      const res = unwrap<MailFolder[]>(await Sync(isVirtual.value ? ALL_ACCOUNTS : accountId.value)) || []
      if (!isVirtual.value) {
        folders.value = res.length ? res : (unwrap<MailFolder[]>(await ListFolders(accountId.value)) || [])
      }
      offset.value = 0
      await loadMessages()
      await applyRules()
      toast.success(t('mailSyncDone'))
    } catch (e) {
      reportError(e, 'useMailCenter.sync')
    } finally {
      syncing.value = false
    }
  }

  async function openMessage(id: string) {
    selectedId.value = id
    remoteAllowed.value = false
    loadingDetail.value = true
    try {
      const res = unwrap<MailDetailResult>(await GetMessage(id))
      detail.value = res?.message || null
      attachments.value = res?.attachments || []
    } catch (e) {
      reportError(e, 'useMailCenter.openMessage')
    } finally {
      loadingDetail.value = false
    }
  }

  async function downloadAttachment(a: MailAttachment) {
    try {
      const dir = unwrap<string | null>(await PickFolderPath(t('mailPickSaveDir')))
      if (!dir) return
      await DownloadAttachment(a.id, dir)
      toast.success(t('mailAttachmentSaved'))
    } catch (e) {
      reportError(e, 'useMailCenter.downloadAttachment', { suppressCancel: true })
    }
  }

  async function previewAttachment(a: MailAttachment) {
    try {
      const res = unwrap<AttachmentPreview>(await PreviewAttachment(a.id))
      if (res) preview.value = { ...res, attachment: a }
    } catch (e) {
      reportError(e, 'useMailCenter.previewAttachment')
    }
  }

  function closePreview() {
    preview.value = null
  }

  async function toggleOffline(f: MailFolder) {
    const enabled = !f.offline
    try {
      await SetFolderOffline(f.id, enabled)
      f.offline = enabled
    } catch (e) {
      reportError(e, 'useMailCenter.toggleOffline')
    }
  }

  function accountEmail(id: string): string {
    return accounts.value.find((a) => a.id === id)?.email || ''
  }

  function resetFilters() {
    filterFrom.value = ''
    filterDays.value = ''
    filterAttach.value = false
  }

  function selectFolder(name: string) {
    resetFilters()
    folder.value = name
    offset.value = 0
    selectedId.value = ''
    detail.value = null
    attachments.value = []
    preview.value = null
    void loadMessages()
  }

  function selectAccount(id: string) {
    resetFilters()
    accountId.value = id
    folder.value = 'INBOX'
    offset.value = 0
    selectedId.value = ''
    detail.value = null
    attachments.value = []
    preview.value = null
    void loadFolders()
  }

  function loadMore() {
    if (!hasMore.value || loading.value) return
    offset.value += PAGE_LIMIT
    void loadMessages(true)
  }

  const searchDebounced = debounce(() => {
    offset.value = 0
    selectedId.value = ''
    detail.value = null
    attachments.value = []
    void loadMessages()
  }, 250)

  const saveDraftDebounced = debounce(() => {
    if (!composeOpen.value || !accountId.value) return
    void SaveDraft(accountId.value, composeTo.value, composeCc.value, composeSubject.value, composeBody.value)
      .catch((e) => reportError(e, 'useMailCenter.saveDraft', { silent: true }))
  }, 600)

  onScopeDispose(() => {
    searchDebounced.cancel()
    saveDraftDebounced.cancel()
    stopNotifyTimer()
    if (undoTimer) clearTimeout(undoTimer)
  })

  watch([query, filterFrom, filterDays, filterAttach], () => searchDebounced())
  watch([composeTo, composeCc, composeSubject, composeBody], () => saveDraftDebounced())

  // —— P2：标记 / 移动 / 删除 / 撤销 ——

  function showUndo(label: string, run: () => Promise<void>) {
    if (undoTimer) clearTimeout(undoTimer)
    undoLabel.value = label
    undoAction.value = run
    undoTimer = setTimeout(() => {
      undoLabel.value = ''
      undoAction.value = null
      undoTimer = null
    }, 5000)
  }

  async function applyUndo() {
    const run = undoAction.value
    undoAction.value = null
    undoLabel.value = ''
    if (undoTimer) { clearTimeout(undoTimer); undoTimer = null }
    if (run) await run()
  }

  function toggleFlagString(flags: string, flag: string, add: boolean): string {
    const out = flags.split(/\s+/).filter((f) => f && !(f.toLowerCase() === flag.toLowerCase() && !add))
    if (add && !out.some((f) => f.toLowerCase() === flag.toLowerCase())) out.push(flag)
    return out.join(' ')
  }

  async function setFlag(m: MailMessage, flag: '\\Seen' | '\\Flagged', add: boolean, label = '') {
    try {
      await SetFlags([m.id], flag, add)
      const nf = toggleFlagString(m.flags || '', flag, add)
      const row = messages.value.find((x) => x.id === m.id)
      if (row) row.flags = nf
      if (detail.value?.id === m.id) detail.value.flags = nf
      if (label) showUndo(label, () => setFlag(m, flag, !add))
    } catch (e) {
      reportError(e, 'useMailCenter.setFlag')
    }
  }

  // MOVE 后 UID 会变，按头部信息在目标文件夹找回新 id，撤销才能反向移动。
  async function findMoved(dest: string, orig: MailMessage): Promise<MailMessage | null> {
    try {
      const res = unwrap<MailListResult>(await ListMessages(orig.accountId, dest, '', 0, PAGE_LIMIT))
      return (res?.items || []).find((x) =>
        x.subject === orig.subject && x.fromAddr === orig.fromAddr && x.dateMs === orig.dateMs,
      ) || null
    } catch {
      return null
    }
  }

  async function moveById(id: string, fromFolder: string, destFolder: string, toAccount: string) {
    await MoveMessages([id], destFolder)
    if (accountId.value === toAccount && folder.value === fromFolder) {
      await loadMessages()
      if (selectedId.value === id) {
        selectedId.value = ''
        detail.value = null
        attachments.value = []
      }
    }
  }

  async function moveMessage(m: MailMessage, dest: string, undoLabelText = '') {
    const src = m.folderName
    try {
      await MoveMessages([m.id], dest)
      await loadMessages()
      if (selectedId.value === m.id) {
        selectedId.value = ''
        detail.value = null
        attachments.value = []
      }
      if (undoLabelText) {
        const moved = await findMoved(dest, m)
        if (moved) {
          showUndo(undoLabelText, () => moveById(moved.id, dest, src, m.accountId))
        }
      }
    } catch (e) {
      reportError(e, 'useMailCenter.moveMessage')
    }
  }

  async function deleteMessage(m: MailMessage) {
    const trash = folders.value.find((f) =>
      /trash|已删除|deleted/i.test(f.flags) || /已删除|deleted|trash/i.test(f.name),
    )
    if (!trash) {
      toast.error(t('mailNoTrash'))
      return
    }
    await moveMessage(m, trash.name, t('mailUndoDelete'))
  }

  // —— P2：写信与草稿 ——

  async function loadContacts() {
    try {
      contacts.value = unwrap<MailContact[]>(await Contacts()) || []
    } catch (e) {
      reportError(e, 'useMailCenter.loadContacts', { silent: true })
    }
  }

  async function addAttachments() {
    try {
      const picked = unwrap<MailAttachmentInput[] | null>(await PickComposeAttachments())
      if (picked?.length) composeAttachments.value = [...composeAttachments.value, ...picked]
    } catch (e) {
      reportError(e, 'useMailCenter.addAttachments', { suppressCancel: true })
    }
  }

  function removeAttachment(index: number) {
    composeAttachments.value.splice(index, 1)
  }

  async function openCompose(to = '', subject = '', body = '', useDraft = true) {
    composeTo.value = to
    composeCc.value = ''
    composeSubject.value = subject
    composeBody.value = body
    composeAttachments.value = []
    composeOpen.value = true
    void loadContacts()
    if (useDraft && accountId.value) {
      try {
        const d = unwrap<{ toAddrs: string; ccAddrs: string; subject: string; body: string } | null>(await GetDraft(accountId.value))
        if (d && (d.toAddrs || d.ccAddrs || d.subject || d.body)) {
          composeTo.value = d.toAddrs
          composeCc.value = d.ccAddrs
          composeSubject.value = d.subject
          composeBody.value = d.body
        }
      } catch (e) {
        reportError(e, 'useMailCenter.openCompose')
      }
    }
    const sig = signature.value.trim()
    if (sig && !composeBody.value.includes(sig)) {
      composeBody.value = `${composeBody.value.trimEnd()}\n\n--\n${sig}`
    }
  }

  function saveSignature(v: string) {
    signature.value = v
    writeStored('quickdock.mail.signature', v)
  }

  function addSnippet(name: string, text: string) {
    if (!name.trim() || !text.trim()) return
    snippets.value = [...snippets.value, { name: name.trim(), text: text.trim() }]
    writeStored('quickdock.mail.snippets', JSON.stringify(snippets.value))
  }

  function removeSnippet(index: number) {
    snippets.value = snippets.value.filter((_, i) => i !== index)
    writeStored('quickdock.mail.snippets', JSON.stringify(snippets.value))
  }

  function insertSnippet(text: string) {
    composeBody.value = composeBody.value ? `${composeBody.value.trimEnd()}\n${text}` : text
  }

  function saveRules(next: MailRule[]) {
    rules.value = next.filter((r) => r.keyword.trim())
    writeStored('quickdock.mail.rules', JSON.stringify(rules.value))
  }

  // 同步完成后对当前页应用本地规则：打星幂等，移动按目标分组并支持 5 秒撤销。
  async function applyRules() {
    if (!rules.value.length || !messages.value.length) return
    const toStar: string[] = []
    const byDest = new Map<string, MailMessage[]>()
    for (const m of messages.value) {
      for (const r of rules.value) {
        if (!r.keyword.trim()) continue
        const val = r.field === 'from' ? `${m.fromAddr} ${m.fromName}` : m.subject
        if (!val.toLowerCase().includes(r.keyword.toLowerCase())) continue
        if (r.action === 'star') {
          if (!/\\flagged/i.test(m.flags || '')) toStar.push(m.id)
        } else if (r.target && m.folderName !== r.target) {
          const arr = byDest.get(r.target) || []
          arr.push(m)
          byDest.set(r.target, arr)
        }
        break
      }
    }
    try {
      if (toStar.length) {
        await SetFlags(toStar, '\\Flagged', true)
        for (const m of messages.value) {
          if (toStar.includes(m.id)) m.flags = toggleFlagString(m.flags || '', '\\Flagged', true)
        }
      }
      for (const [dest, origs] of byDest) {
        await MoveMessages(origs.map((m) => m.id), dest)
        const moved = await Promise.all(origs.map((m) => findMoved(dest, m)))
        const bySrc = new Map<string, string[]>()
        origs.forEach((orig, i) => {
          const found = moved[i]
          if (!found) return
          const arr = bySrc.get(orig.folderName) || []
          arr.push(found.id)
          bySrc.set(orig.folderName, arr)
        })
        if (bySrc.size) {
          showUndo(t('mailUndoMove'), async () => {
            for (const [src, ids] of bySrc) await MoveMessages(ids, src)
            await loadMessages()
          })
        }
      }
      if (toStar.length || byDest.size) await loadMessages()
    } catch (e) {
      reportError(e, 'useMailCenter.applyRules')
    }
  }

  async function exportEML(m: MailMessage) {
    try {
      const dir = unwrap<string | null>(await PickFolderPath(t('mailPickSaveDir')))
      if (!dir) return
      await ExportEML(m.id, dir)
      toast.success(t('mailEmlSaved'))
    } catch (e) {
      reportError(e, 'useMailCenter.exportEML', { suppressCancel: true })
    }
  }

  function quoteOriginal(m: MailMessage): string {
    const body = (detail.value?.id === m.id ? detail.value.bodyText : m.bodyText) || m.bodyPreview || ''
    const from = m.fromName ? `${m.fromName} <${m.fromAddr}>` : m.fromAddr
    const date = m.dateMs ? new Date(m.dateMs).toLocaleString() : ''
    return `\n\n──────── ${t('mailOriginal')} ────────\n${t('mailFrom')}: ${from}\n${t('mailDate')}: ${date}\n${t('mailSubjectLabel')}: ${m.subject}\n\n${body}`
  }

  function reply(m: MailMessage) {
    const subject = /^re:/i.test(m.subject || '') ? m.subject : `Re: ${m.subject || ''}`
    void openCompose(m.fromAddr, subject, quoteOriginal(m), false)
  }

  function forward(m: MailMessage) {
    const subject = /^fwd:/i.test(m.subject || '') ? m.subject : `Fwd: ${m.subject || ''}`
    void openCompose('', subject, quoteOriginal(m), false)
  }

  function closeCompose() {
    composeOpen.value = false
    composeAttachments.value = []
    saveDraftDebounced.cancel()
    if (accountId.value) {
      void SaveDraft(accountId.value, composeTo.value, composeCc.value, composeSubject.value, composeBody.value)
        .catch((e) => reportError(e, 'useMailCenter.closeCompose', { silent: true }))
    }
  }

  async function send() {
    if (!accountId.value || sending.value) return
    if (!composeTo.value.trim()) {
      toast.error(t('mailNeedTo'))
      return
    }
    sending.value = true
    try {
      await SendMail(accountId.value, composeTo.value, composeCc.value, composeSubject.value, composeBody.value, composeAttachments.value)
      composeOpen.value = false
      saveDraftDebounced.cancel()
      composeTo.value = composeCc.value = composeSubject.value = composeBody.value = ''
      composeAttachments.value = []
      toast.success(t('mailSent'))
      await loadMessages()
    } catch (e) {
      reportError(e, 'useMailCenter.send')
    } finally {
      sending.value = false
    }
  }

  // —— P4：批量操作与新邮件提醒 ——

  function toggleSelect(id: string) {
    const i = selectedIds.value.indexOf(id)
    if (i < 0) selectedIds.value = [...selectedIds.value, id]
    else selectedIds.value = selectedIds.value.filter((x) => x !== id)
  }

  async function batchFlag(flag: '\\Seen' | '\\Flagged', add: boolean) {
    const ids = [...selectedIds.value]
    if (!ids.length) return
    try {
      await SetFlags(ids, flag, add)
      const affected = new Set(ids)
      for (const m of messages.value) {
        if (affected.has(m.id)) m.flags = toggleFlagString(m.flags || '', flag, add)
      }
      if (detail.value && affected.has(detail.value.id)) {
        detail.value.flags = toggleFlagString(detail.value.flags || '', flag, add)
      }
      selectedIds.value = []
    } catch (e) {
      reportError(e, 'useMailCenter.batchFlag')
    }
  }

  async function batchMove(dest: string, undoText = '') {
    const ids = [...selectedIds.value]
    if (!ids.length) return
    const origs = messages.value.filter((m) => ids.includes(m.id))
    try {
      await MoveMessages(ids, dest)
      selectedIds.value = []
      await loadMessages()
      if (undoText) {
        const moved = await Promise.all(origs.map((m) => findMoved(dest, m)))
        const bySrc = new Map<string, string[]>()
        origs.forEach((orig, i) => {
          const found = moved[i]
          if (!found) return
          const arr = bySrc.get(orig.folderName) || []
          arr.push(found.id)
          bySrc.set(orig.folderName, arr)
        })
        if (bySrc.size) {
          showUndo(undoText, async () => {
            for (const [src, ids] of bySrc) await MoveMessages(ids, src)
            await loadMessages()
          })
        }
      }
    } catch (e) {
      reportError(e, 'useMailCenter.batchMove')
    }
  }

  async function batchDelete() {
    const trash = folders.value.find((f) =>
      /trash|已删除|deleted/i.test(f.flags) || /已删除|deleted|trash/i.test(f.name),
    )
    if (!trash) {
      toast.error(t('mailNoTrash'))
      return
    }
    await batchMove(trash.name, t('mailUndoDelete'))
  }

  function stopNotifyTimer() {
    if (notifyTimer) { clearInterval(notifyTimer); notifyTimer = null }
  }

  function syncNotifyTimer() {
    stopNotifyTimer()
    if (!notifyEnabled.value) return
    notifyTimer = setInterval(() => { void checkNewMail() }, 3 * 60 * 1000)
  }

  function toggleNotify() {
    notifyEnabled.value = !notifyEnabled.value
    try { localStorage.setItem('quickdock.mail.notify', notifyEnabled.value ? '1' : '0') } catch { /* 忽略存储不可用 */ }
    syncNotifyTimer()
  }

  async function checkNewMail() {
    try {
      const res = unwrap<{ count: number }>(await CheckNewMail())
      if (res && res.count > 0) {
        toast.success(t('mailNewMailToast', { count: res.count }))
        await loadFolders()
        await applyRules()
      }
    } catch (e) {
      reportError(e, 'useMailCenter.checkNewMail', { silent: true })
    }
  }

  return {
    accounts, accountId, currentAccount, folders, folder, messages, total, query,
    filterFrom, filterDays, filterAttach, effectiveQuery, hasFilters, resetFilters,
    loading, syncing, hasMore, threadedMessages, selectedId, selected, detail, attachments,
    loadingDetail, remoteAllowed, preview, initialized, isVirtual,
    composeOpen, composeTo, composeCc, composeSubject, composeBody, composeAttachments, contacts, sending,
    signature, snippets, saveSignature, addSnippet, removeSnippet, insertSnippet,
    rules, saveRules, applyRules,
    selectedIds, notifyEnabled, undoLabel, applyUndo,
    loadAccounts, selectAccount, selectFolder, sync, openMessage, downloadAttachment, loadMore,
    previewAttachment, closePreview, toggleOffline, accountEmail, exportEML,
    setFlag, moveMessage, deleteMessage, openCompose, closeCompose, send,
    addAttachments, removeAttachment, reply, forward,
    toggleSelect, batchFlag, batchMove, batchDelete, toggleNotify,
    formatBytes,
  }
}
