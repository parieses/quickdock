<script setup lang="ts">
// MailCenterPage.vue — 邮件中心（P1 浏览 + P2 收发/标记 + P3 统一收件箱/搜索/预览/离线 + P5 视图/筛选/快捷键/模板）
//
// 三栏：文件夹树 | 邮件列表 | 阅读窗格。与 Dashboard 验证码卡片双轨隔离：
// 打开邮件看正文仍走 BODY.PEEK，只有用户主动点「标已读」才改服务端 \Seen。
import { computed, onMounted, onUnmounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import {
  Mail, RefreshCw, Paperclip, Image as ImageIcon, ChevronDown,
  Star, MailOpen, Trash2, Undo2, PenSquare, Inbox, HardDriveDownload, Download, X,
  Bell, BellOff, Reply, Forward, FileDown, Printer, SlidersHorizontal,
} from '@lucide/vue'
import PageHeader from './PageHeader.vue'
import QdSearchBox from './QdSearchBox.vue'
import EmptyState from './EmptyState.vue'
import MailComposeDrawer from './MailComposeDrawer.vue'
import MailRulesDialog from './MailRulesDialog.vue'
import { useMailCenter } from '../composables/useMailCenter'
import { buildMailDocument } from '../utils/mailHtml'
import { folderDisplayName, sortMailFolders } from '../utils/mailFolders'
import type { MailMessage } from '../types/mail'
import { readPaneRatio, paneRatioFromPx, paneCssWidth, savePaneRatio } from '../utils/paneRatio'
import { useToast } from '../composables/useToast'

const { t } = useI18n()
const mc = useMailCenter()
const toast = useToast()
const searchBox = ref<InstanceType<typeof QdSearchBox> | null>(null)
const rulesOpen = ref(false)
const printFrame = ref<HTMLIFrameElement | null>(null)

const accountMenuOpen = ref(false)
const accountPickerEl = ref<HTMLElement | null>(null)

function closeAccountMenu(e: Event) {
  if (accountPickerEl.value && !accountPickerEl.value.contains(e.target as Node)) {
    accountMenuOpen.value = false
  }
}
function onAccountKeydown(e: KeyboardEvent) {
  if (e.key === 'Escape') accountMenuOpen.value = false
}

onMounted(() => {
  void mc.loadAccounts()
  document.addEventListener('pointerdown', closeAccountMenu)
  document.addEventListener('keydown', onAccountKeydown)
  document.addEventListener('keydown', onMailKeydown)
})
onUnmounted(() => {
  document.removeEventListener('pointerdown', closeAccountMenu)
  document.removeEventListener('keydown', onAccountKeydown)
  document.removeEventListener('keydown', onMailKeydown)
})

// 三栏宽度：存占父容器的比例（0~1），按 R7 例外走内联 grid-template-columns；
// clamp 保留原来 px 上下限，窗口缩小时两栏同比收窄、不会挤爆阅读窗格。
const FOLDERS_KEY = 'quickdock.mail.foldersRatio'
const LIST_KEY = 'quickdock.mail.listRatio'
const FOLDERS_RANGE = [140, 280] as const
const LIST_RANGE = [220, 420] as const
const FOLDERS_DEFAULT = 0.13
const LIST_DEFAULT = 0.20

const foldersRatio = ref(readPaneRatio(FOLDERS_KEY))
const listRatio = ref(readPaneRatio(LIST_KEY))
const columnsStyle = computed(() => ({
  gridTemplateColumns: `${paneCssWidth(foldersRatio.value, FOLDERS_DEFAULT, ...FOLDERS_RANGE)} 6px ${paneCssWidth(listRatio.value, LIST_DEFAULT, ...LIST_RANGE)} 6px minmax(0, 1fr)`,
}))

function startResize(which: 'folders' | 'list', e: PointerEvent) {
  if (e.button !== 0) return
  e.preventDefault()
  const target = e.currentTarget as HTMLElement
  const containerW = target.parentElement?.clientWidth ?? 0
  const startW = target.previousElementSibling?.getBoundingClientRect().width ?? 0
  const startX = e.clientX
  const [min, max] = which === 'folders' ? FOLDERS_RANGE : LIST_RANGE
  target.setPointerCapture(e.pointerId)
  target.classList.add('dragging')
  document.body.classList.add('is-col-resizing')
  const onMove = (ev: PointerEvent) => {
    const r = paneRatioFromPx(startW + ev.clientX - startX, containerW, min, max)
    if (!r) return
    if (which === 'folders') foldersRatio.value = r
    else listRatio.value = r
  }
  const onUp = () => {
    target.removeEventListener('pointermove', onMove)
    target.removeEventListener('pointerup', onUp)
    target.removeEventListener('pointercancel', onUp)
    target.classList.remove('dragging')
    document.body.classList.remove('is-col-resizing')
    savePaneRatio(which === 'folders' ? FOLDERS_KEY : LIST_KEY, which === 'folders' ? foldersRatio.value : listRatio.value)
  }
  target.addEventListener('pointermove', onMove)
  target.addEventListener('pointerup', onUp)
  target.addEventListener('pointercancel', onUp)
}

function resetResize(which: 'folders' | 'list') {
  if (which === 'folders') { foldersRatio.value = 0; savePaneRatio(FOLDERS_KEY, 0) }
  else { listRatio.value = 0; savePaneRatio(LIST_KEY, 0) }
}

const sortedFolders = computed(() => sortMailFolders(mc.folders.value))
const VIEW_LABELS: Record<string, string> = {
  __inbox__: 'mailUnifiedInbox',
  __unread__: 'mailViewUnread',
  __starred__: 'mailViewStarred',
  __attachment__: 'mailViewAttachment',
}
const currentFolderLabel = computed(() => {
  const key = VIEW_LABELS[mc.folder.value]
  return key ? t(key) : folderDisplayName(mc.folder.value, t)
})

const mailDoc = computed(() => {
  const m = mc.detail.value
  if (!m?.bodyHtml) return ''
  return buildMailDocument(m.bodyHtml, mc.remoteAllowed.value)
})

function isRead(m: MailMessage): boolean {
  return /\\seen/i.test(m.flags || '')
}

function isStarred(m: MailMessage): boolean {
  return /\\flagged/i.test(m.flags || '')
}

const currentMessage = computed<MailMessage | null>(() => mc.detail.value || mc.selected.value)
const allSelected = computed(() =>
  mc.messages.value.length > 0 && mc.messages.value.every((m) => mc.selectedIds.value.includes(m.id)),
)

function toggleSelectAll() {
  if (allSelected.value) mc.selectedIds.value = []
  else mc.selectedIds.value = mc.messages.value.map((m) => m.id)
}

function onBatchMove(e: Event) {
  const sel = e.target as HTMLSelectElement
  const dest = sel.value
  sel.value = ''
  if (dest) void mc.batchMove(dest, t('mailUndoMove'))
}

function onMoveTo(e: Event) {
  const sel = e.target as HTMLSelectElement
  const dest = sel.value
  sel.value = ''
  if (dest && currentMessage.value) {
    void mc.moveMessage(currentMessage.value, dest, t('mailUndoMove'))
  }
}

// 列表快捷键：j/k 上下、r 回复、e 归档、s 星标、c 写信、/ 搜索。
// 焦点在输入控件或写信弹窗/预览层内时一律放行，避免抢输入。
function moveSelection(delta: number) {
  const list = mc.messages.value
  if (!list.length) return
  const i = list.findIndex((m) => m.id === mc.selectedId.value)
  const next = list[Math.min(list.length - 1, Math.max(0, i < 0 ? 0 : i + delta))]
  if (next) void mc.openMessage(next.id)
}

function archiveCurrent() {
  const m = currentMessage.value
  if (!m) return
  const dest = mc.folders.value.find((f) =>
    /archive|归档/i.test(f.flags) || /archive|归档/i.test(f.name),
  )
  if (!dest) {
    toast.error(t('mailNoArchive'))
    return
  }
  void mc.moveMessage(m, dest.name, t('mailUndoMove'))
}

function onMailKeydown(e: KeyboardEvent) {
  if (e.ctrlKey || e.metaKey || e.altKey) return
  if (mc.composeOpen.value || mc.preview.value || rulesOpen.value) return
  const el = e.target as HTMLElement | null
  if (el && (el.isContentEditable || /^(INPUT|TEXTAREA|SELECT)$/.test(el.tagName))) return
  switch (e.key) {
    case 'j': e.preventDefault(); moveSelection(1); break
    case 'k': e.preventDefault(); moveSelection(-1); break
    case 'r': if (currentMessage.value) { e.preventDefault(); mc.reply(currentMessage.value) }; break
    case 'e': if (currentMessage.value) { e.preventDefault(); archiveCurrent() }; break
    case 's': if (currentMessage.value) { e.preventDefault(); void mc.setFlag(currentMessage.value, '\\Flagged', !isStarred(currentMessage.value)) }; break
    case 'c': e.preventDefault(); void mc.openCompose(); break
    case '/': e.preventDefault(); searchBox.value?.focus(); break
  }
}

function escapeHtml(s: string): string {
  return s.replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;')
}

// 打印走独立同源 iframe：正文已由 buildMailDocument 净化并带 CSP，无需 sandbox 即可 print。
function printMessage() {
  const m = mc.detail.value
  const fr = printFrame.value
  if (!m || !fr) return
  const doc = m.bodyHtml
    ? buildMailDocument(m.bodyHtml, true)
    : `<!doctype html><meta charset="utf-8"><pre style="font:14px sans-serif;white-space:pre-wrap">${escapeHtml(m.bodyText || '')}</pre>`
  fr.onload = () => { fr.contentWindow?.focus(); fr.contentWindow?.print() }
  fr.srcdoc = doc
}

// 列表窄列用「月/日 时:分」，跨年才带年份；全角时间戳会挤掉发件人
function fmtDate(ms = 0): string {
  if (!ms) return ''
  const d = new Date(ms)
  const pad = (n: number) => String(n).padStart(2, '0')
  const md = `${d.getMonth() + 1}/${d.getDate()}`
  const hm = `${pad(d.getHours())}:${pad(d.getMinutes())}`
  return d.getFullYear() === new Date().getFullYear() ? `${md} ${hm}` : `${d.getFullYear()}/${md}`
}
</script>

<template>
  <div class="mail-center">
    <PageHeader class="is-tight">
      <template #titles>
        <h2 class="qd-page-title"><Mail :size="16" />{{ t('navMail') }}</h2>
      </template>
      <div v-if="mc.accounts.value.length > 1" class="qd-page-fill">
        <div ref="accountPickerEl" class="mail-account-picker">
          <button
            class="mail-account-btn"
            :aria-expanded="accountMenuOpen"
            @click="accountMenuOpen = !accountMenuOpen"
          >
            <span class="mail-account-email">{{ mc.currentAccount.value?.email }}</span>
            <ChevronDown :size="13" />
          </button>
          <div v-if="accountMenuOpen" class="mail-account-menu">
            <button
              v-for="a in mc.accounts.value"
              :key="a.id"
              :class="['mail-account-option', { active: a.id === mc.accountId.value }]"
              @click="mc.selectAccount(a.id); accountMenuOpen = false"
            >
              {{ a.email }}
            </button>
          </div>
        </div>
      </div>
      <template #actions>
        <button class="qd-btn" :title="t('mailRules')" @click="rulesOpen = true">
          <SlidersHorizontal :size="14" />
        </button>
        <button
          class="qd-btn"
          :title="mc.notifyEnabled.value ? t('mailNotifyOn') : t('mailNotifyOff')"
          @click="mc.toggleNotify()"
        >
          <Bell v-if="mc.notifyEnabled.value" :size="14" />
          <BellOff v-else :size="14" />
        </button>
        <button class="qd-btn" :disabled="!mc.accountId.value" @click="mc.openCompose()">
          <PenSquare :size="14" /> {{ t('mailCompose') }}
        </button>
        <button class="qd-btn" :disabled="!mc.accountId.value || mc.syncing.value" @click="mc.sync()">
          <RefreshCw :size="14" :class="{ 'is-spin': mc.syncing.value }" />
          {{ mc.syncing.value ? t('mailSyncing') : t('mailSync') }}
        </button>
      </template>
    </PageHeader>

    <EmptyState
      v-if="mc.initialized.value && !mc.accounts.value.length"
      :title="t('mailNoAccount')"
      :desc="t('mailHintSetup')"
      :icon="Mail"
    />
    <div v-else class="mail-columns" :style="columnsStyle">
      <aside class="mail-folders">
        <div class="qd-panel-header"><span class="qd-panel-title">{{ t('mailFolders') }}</span></div>
        <div class="mail-folders-scroll">
          <button
            v-if="mc.accounts.value.length > 1"
            :class="['mail-folder', { active: mc.folder.value === '__inbox__' }]"
            @click="mc.selectFolder('__inbox__')"
          >
            <span class="mail-folder-name mail-folder-unified"><Inbox :size="14" /> {{ t('mailUnifiedInbox') }}</span>
          </button>
          <div class="mail-folder-group-title">{{ t('mailSmartViews') }}</div>
          <button :class="['mail-folder', { active: mc.folder.value === '__unread__' }]" @click="mc.selectFolder('__unread__')">
            <span class="mail-folder-name mail-folder-unified"><MailOpen :size="14" /> {{ t('mailViewUnread') }}</span>
          </button>
          <button :class="['mail-folder', { active: mc.folder.value === '__starred__' }]" @click="mc.selectFolder('__starred__')">
            <span class="mail-folder-name mail-folder-unified"><Star :size="14" /> {{ t('mailViewStarred') }}</span>
          </button>
          <button :class="['mail-folder', { active: mc.folder.value === '__attachment__' }]" @click="mc.selectFolder('__attachment__')">
            <span class="mail-folder-name mail-folder-unified"><Paperclip :size="14" /> {{ t('mailViewAttachment') }}</span>
          </button>
          <div
            v-for="f in sortedFolders"
            :key="f.id"
            :class="['mail-folder', { active: !mc.isVirtual.value && mc.folder.value === f.name }]"
            :title="folderDisplayName(f.name, t)"
            role="button"
            tabindex="0"
            @click="mc.selectFolder(f.name)"
            @keydown.enter.prevent="mc.selectFolder(f.name)"
          >
            <span class="mail-folder-name">{{ folderDisplayName(f.name, t) }}</span>
            <button
              :class="['mail-folder-offline', { active: f.offline }]"
              :title="f.offline ? t('mailOfflineOn') : t('mailOfflineOff')"
              @click.stop="mc.toggleOffline(f)"
            >
              <HardDriveDownload :size="13" />
            </button>
            <span v-if="f.unseen > 0" class="mail-unseen">{{ f.unseen }}</span>
          </div>
        </div>
      </aside>
      <div class="mail-resizer" role="separator" aria-orientation="vertical" @pointerdown="startResize('folders', $event)" @dblclick="resetResize('folders')" />

      <section class="mail-list-pane">
        <div class="qd-panel-header">
          <input
            type="checkbox"
            class="mail-check"
            :checked="allSelected"
            :title="t('mailSelectAll')"
            @change="toggleSelectAll"
          >
          <span class="qd-panel-title">{{ currentFolderLabel }}</span>
          <span v-if="mc.total.value" class="qd-panel-chip">{{ mc.total.value }}</span>
        </div>
        <div v-if="mc.selectedIds.value.length" class="mail-batch-bar">
          <span class="mail-batch-count">{{ t('mailSelected', { n: mc.selectedIds.value.length }) }}</span>
          <button class="qd-btn qd-btn-sm" @click="mc.batchFlag('\\Seen', true)">{{ t('mailMarkRead') }}</button>
          <button class="qd-btn qd-btn-sm" @click="mc.batchFlag('\\Seen', false)">{{ t('mailMarkUnread') }}</button>
          <button class="qd-btn qd-btn-sm" @click="mc.batchFlag('\\Flagged', true)">{{ t('mailStar') }}</button>
          <select class="mail-move-select" :value="''" @change="onBatchMove($event)">
            <option value="">{{ t('mailMoveTo') }}</option>
            <option v-for="f in sortedFolders" :key="f.id" :value="f.name">{{ folderDisplayName(f.name, t) }}</option>
          </select>
          <button class="qd-btn qd-btn-sm qd-btn-danger" :title="t('mailDelete')" @click="mc.batchDelete()">
            <Trash2 :size="13" />
          </button>
        </div>
        <div class="qd-panel-search">
          <QdSearchBox ref="searchBox" v-model="mc.query.value" :placeholder="t('mailSearchHint')" />
        </div>
        <div class="mail-filter-bar">
          <input
            class="qd-input mail-filter-from"
            :value="mc.filterFrom.value"
            :placeholder="t('mailFilterFrom')"
            @input="mc.filterFrom.value = ($event.target as HTMLInputElement).value"
          >
          <button :class="['qd-btn', 'qd-btn-sm', { 'is-filter-active': !mc.filterDays.value }]" @click="mc.filterDays.value = ''">
            {{ t('mailFilterAll') }}
          </button>
          <button :class="['qd-btn', 'qd-btn-sm', { 'is-filter-active': mc.filterDays.value === '7d' }]" @click="mc.filterDays.value = '7d'">
            {{ t('mailFilter7d') }}
          </button>
          <button :class="['qd-btn', 'qd-btn-sm', { 'is-filter-active': mc.filterDays.value === '30d' }]" @click="mc.filterDays.value = '30d'">
            {{ t('mailFilter30d') }}
          </button>
          <button :class="['qd-btn', 'qd-btn-sm', { 'is-filter-active': mc.filterAttach.value }]" @click="mc.filterAttach.value = !mc.filterAttach.value">
            <Paperclip :size="12" />
          </button>
          <button v-if="mc.hasFilters.value" class="qd-btn qd-btn-sm" :title="t('mailFilterClear')" @click="mc.resetFilters()">
            <X :size="12" />
          </button>
        </div>
        <div class="mail-list-scroll">
          <div v-if="mc.loading.value && !mc.messages.value.length" class="mail-empty">{{ t('mailLoading') }}</div>
          <div v-else-if="!mc.messages.value.length" class="mail-empty">{{ t('mailNoMessages') }}</div>
          <div
            v-for="m in mc.threadedMessages.value"
            :key="m.id"
            :class="['mail-item', { active: mc.selectedId.value === m.id, unread: !isRead(m) }]"
            role="button"
            tabindex="0"
            @click="mc.openMessage(m.id)"
            @keydown.enter.prevent="mc.openMessage(m.id)"
          >
            <div class="mail-item-top">
              <input
                type="checkbox"
                class="mail-check"
                :checked="mc.selectedIds.value.includes(m.id)"
                :title="t('mailSelect')"
                @click.stop
                @change="mc.toggleSelect(m.id)"
              >
              <span class="mail-item-from">
                <Star v-if="isStarred(m)" :size="12" class="mail-item-star" />
                {{ m.fromName || m.fromAddr || m.subject }}
              </span>
              <span v-if="mc.isVirtual.value" class="mail-item-account" :title="mc.accountEmail(m.accountId)">
                {{ mc.accountEmail(m.accountId) }}
              </span>
              <span v-if="m.threadCount > 1" class="mail-thread-count" :title="t('mailThreadCount', { n: m.threadCount })">
                {{ m.threadCount }}
              </span>
              <span class="mail-item-date">{{ fmtDate(m.dateMs) }}</span>
            </div>
            <div class="mail-item-subject">{{ m.subject || t('mailNoSubject') }}</div>
            <div v-if="m.bodyPreview" class="mail-item-preview">{{ m.bodyPreview }}</div>
          </div>
          <div v-if="mc.hasMore.value" class="mail-more-wrap">
            <button class="qd-btn qd-btn-sm" :disabled="mc.loading.value" @click="mc.loadMore()">
              <ChevronDown :size="14" /> {{ t('mailLoadMore') }} ({{ mc.total.value }})
            </button>
          </div>
        </div>
      </section>
      <div class="mail-resizer" role="separator" aria-orientation="vertical" @pointerdown="startResize('list', $event)" @dblclick="resetResize('list')" />

      <section class="mail-read-pane">
        <div class="qd-panel-header">
          <span class="qd-panel-title" :title="mc.detail.value?.subject || mc.selected.value?.subject || ''">
            {{ mc.detail.value?.subject || mc.selected.value?.subject || t('mailSelectMessage') }}
          </span>
        </div>
        <div v-if="!mc.selectedId.value" class="mail-empty mail-read-empty">{{ t('mailSelectMessage') }}</div>
        <template v-else>
          <div class="mail-read-meta">
            <span>{{ t('mailFrom') }}: {{ mc.detail.value?.fromName || mc.detail.value?.fromAddr || mc.selected.value?.fromAddr }}</span>
            <span>{{ fmtDate(mc.detail.value?.dateMs || mc.selected.value?.dateMs) }}</span>
          </div>
          <div v-if="currentMessage" class="mail-read-actions">
            <button class="qd-btn qd-btn-sm" @click="mc.reply(currentMessage)">
              <Reply :size="14" /> {{ t('mailReply') }}
            </button>
            <button class="qd-btn qd-btn-sm" @click="mc.forward(currentMessage)">
              <Forward :size="14" /> {{ t('mailForward') }}
            </button>
            <button class="qd-btn qd-btn-sm" @click="mc.setFlag(currentMessage, '\\Seen', !isRead(currentMessage))">
              <MailOpen v-if="isRead(currentMessage)" :size="14" />
              <Mail v-else :size="14" />
              {{ isRead(currentMessage) ? t('mailMarkUnread') : t('mailMarkRead') }}
            </button>
            <button class="qd-btn qd-btn-sm" @click="mc.setFlag(currentMessage, '\\Flagged', !isStarred(currentMessage))">
              <Star :size="14" :class="{ 'is-starred': isStarred(currentMessage) }" />
              {{ isStarred(currentMessage) ? t('mailUnstar') : t('mailStar') }}
            </button>
            <select class="mail-move-select" :value="''" @change="onMoveTo($event)">
              <option value="">{{ t('mailMoveTo') }}</option>
              <option v-for="f in sortedFolders" :key="f.id" :value="f.name" :disabled="f.name === mc.folder.value">
                {{ folderDisplayName(f.name, t) }}
              </option>
            </select>
            <button class="qd-btn qd-btn-sm" :title="t('mailExportEml')" @click="mc.exportEML(currentMessage)">
              <FileDown :size="14" />
            </button>
            <button class="qd-btn qd-btn-sm" :title="t('mailPrint')" @click="printMessage()">
              <Printer :size="14" />
            </button>
            <button class="qd-btn qd-btn-sm qd-btn-danger mail-delete-btn" @click="mc.deleteMessage(currentMessage)">
              <Trash2 :size="14" /> {{ t('mailDelete') }}
            </button>
          </div>
          <div v-if="mc.loadingDetail.value" class="mail-empty">{{ t('mailLoading') }}</div>
          <template v-else-if="mc.detail.value">
            <div v-if="mc.detail.value.bodyHtml" class="mail-remote-bar">
              <ImageIcon :size="14" />
              <span>{{ t('mailRemoteBlocked') }}</span>
              <button class="qd-btn qd-btn-sm" @click="mc.remoteAllowed.value = !mc.remoteAllowed.value">
                {{ mc.remoteAllowed.value ? t('mailBlockRemote') : t('mailAllowRemote') }}
              </button>
            </div>
            <div class="mail-body-scroll">
              <iframe
                v-if="mailDoc"
                class="mail-body-frame"
                sandbox=""
                referrerpolicy="no-referrer"
                :srcdoc="mailDoc"
              />
              <pre v-else class="mail-body-text">{{ mc.detail.value.bodyText || t('mailNoBody') }}</pre>
            </div>
            <div v-if="mc.attachments.value.length" class="mail-attachments">
              <div class="mail-attachments-title">
                <Paperclip :size="14" /> {{ t('mailAttachments') }} ({{ mc.attachments.value.length }})
              </div>
              <div v-for="a in mc.attachments.value" :key="a.id" class="mail-attachment">
                <button class="mail-attachment-preview" @click="mc.previewAttachment(a)">
                  <span class="mail-attachment-name">{{ a.filename }}</span>
                </button>
                <span class="mail-attachment-size">{{ mc.formatBytes(a.size, '') }}</span>
                <button class="qd-btn qd-btn-sm" :title="t('mailDownload')" @click="mc.downloadAttachment(a)">
                  <Download :size="13" />
                </button>
              </div>
            </div>
          </template>
        </template>
      </section>
    </div>

    <div v-if="mc.undoLabel.value" class="mail-undo-bar">
      <Undo2 :size="14" />
      <span>{{ mc.undoLabel.value }}</span>
      <button class="qd-btn qd-btn-sm" @click="mc.applyUndo()">{{ t('mailUndo') }}</button>
    </div>

    <div v-if="mc.preview.value" class="mail-preview-overlay">
      <div class="qd-panel-header">
        <span class="qd-panel-title" :title="mc.preview.value.filename">{{ mc.preview.value.filename }}</span>
        <div class="qd-page-fill" />
        <button class="qd-btn qd-btn-sm" @click="mc.downloadAttachment(mc.preview.value.attachment)">
          <Download :size="13" /> {{ t('mailDownload') }}
        </button>
        <button class="qd-btn qd-btn-sm" :title="t('mailClose')" @click="mc.closePreview()">
          <X :size="14" />
        </button>
      </div>
      <div class="mail-preview-body">
        <img
          v-if="mc.preview.value.contentType.startsWith('image/')"
          class="mail-preview-img"
          :src="mc.preview.value.url"
          :alt="mc.preview.value.filename"
        >
        <iframe
          v-else
          class="mail-preview-frame"
          :src="mc.preview.value.url"
          :title="t('mailPreview')"
        />
      </div>
    </div>

    <MailComposeDrawer
      :open="mc.composeOpen.value"
      :account-email="mc.currentAccount.value?.email || ''"
      v-model:to="mc.composeTo.value"
      v-model:cc="mc.composeCc.value"
      v-model:subject="mc.composeSubject.value"
      v-model:body="mc.composeBody.value"
      :attachments="mc.composeAttachments.value"
      :contacts="mc.contacts.value"
      :sending="mc.sending.value"
      :signature="mc.signature.value"
      :snippets="mc.snippets.value"
      @add-attachments="mc.addAttachments()"
      @remove-attachment="mc.removeAttachment($event)"
      @save-signature="mc.saveSignature($event)"
      @add-snippet="mc.addSnippet($event.name, $event.text)"
      @remove-snippet="mc.removeSnippet($event)"
      @insert-snippet="mc.insertSnippet($event)"
      @close="mc.closeCompose()"
      @send="mc.send()"
    />
    <MailRulesDialog
      v-model:open="rulesOpen"
      :rules="mc.rules.value"
      :folders="mc.folders.value"
      @save="mc.saveRules($event)"
    />
    <iframe ref="printFrame" class="mail-print-frame" title="mail-print" />
  </div>
</template>

<style scoped>
.mail-center {
  position: relative;
  display: flex;
  flex-direction: column;
  height: 100%;
  min-height: 0;
}
.mail-move-select {
  height: 28px;
  padding: 0 var(--space-4);
  border: 1px solid var(--color-border);
  border-radius: var(--radius-sm);
  background: var(--color-bg-tertiary);
  color: var(--color-text-primary);
  font-size: var(--text-sm);
  font-family: inherit;
}
.mail-account-picker { position: relative; display: inline-flex; }
.mail-account-btn {
  display: inline-flex;
  align-items: center;
  gap: var(--space-2);
  height: 28px;
  max-width: 240px;
  padding: 0 var(--space-3);
  border: 1px solid transparent;
  border-radius: var(--radius-sm);
  background: transparent;
  color: var(--color-text-secondary);
  font-size: var(--text-sm);
  font-family: inherit;
  cursor: pointer;
}
.mail-account-btn:hover, .mail-account-btn[aria-expanded="true"] {
  background: var(--color-bg-hover);
  color: var(--color-text-primary);
}
.mail-account-email { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.mail-account-menu {
  position: absolute;
  top: calc(100% + var(--space-1));
  left: 0;
  z-index: 30;
  min-width: 200px;
  padding: var(--space-1);
  border: 1px solid var(--color-border);
  border-radius: var(--radius-md);
  background: var(--color-bg-tertiary);
  box-shadow: var(--shadow-lg);
}
.mail-account-option {
  display: block;
  width: 100%;
  padding: var(--space-2) var(--space-4);
  border: none;
  border-radius: var(--radius-sm);
  background: transparent;
  color: var(--color-text-primary);
  font-size: var(--text-sm);
  font-family: inherit;
  text-align: left;
  cursor: pointer;
}
.mail-account-option:hover { background: var(--color-bg-hover); }
.mail-account-option.active { background: var(--color-select-bg); }
.mail-columns {
  display: grid;
  flex: 1;
  min-height: 0;
}
.mail-folders, .mail-list-pane, .mail-read-pane {
  display: flex;
  flex-direction: column;
  min-height: 0;
}
.mail-resizer {
  width: 6px;
  cursor: col-resize;
  border-right: 1px solid var(--color-border);
  transition: border-color var(--transition-fast);
}
.mail-resizer:hover, .mail-resizer.dragging {
  border-right-color: var(--color-accent-border-strong);
}
.mail-folders-scroll { flex: 1; min-height: 0; overflow-y: auto; padding: var(--space-3) var(--space-2); }
.mail-folder {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--space-3);
  width: 100%;
  min-height: 34px;
  margin-bottom: var(--space-1);
  padding: 0 var(--space-4);
  border: none;
  border-radius: var(--radius-sm);
  background: transparent;
  color: var(--color-text-primary);
  font-size: var(--text-md);
  text-align: left;
  cursor: pointer;
  transition: background var(--transition-fast);
}
.mail-folder:hover { background: var(--color-bg-hover); }
.mail-folder.active { background: var(--color-select-bg); box-shadow: inset 3px 0 0 var(--color-accent); }
.mail-folder-name { flex: 1; min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.mail-folder-unified { display: inline-flex; align-items: center; gap: var(--space-2); }
.mail-folder-group-title {
  padding: var(--space-3) var(--space-3) var(--space-1);
  font-size: var(--text-2xs);
  color: var(--color-text-caption);
}
.mail-folder-offline {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  flex-shrink: 0;
  width: 20px;
  height: 20px;
  padding: 0;
  border: none;
  border-radius: var(--radius-sm);
  background: transparent;
  color: var(--color-text-caption);
  opacity: var(--opacity-disabled);
  cursor: pointer;
}
.mail-folder:hover .mail-folder-offline,
.mail-folder-offline.active { opacity: 1; }
.mail-folder-offline.active { color: var(--color-accent); }
.mail-folder-offline:hover { background: var(--color-bg-hover); }
.mail-unseen {
  flex-shrink: 0;
  font-size: var(--text-2xs);
  font-variant-numeric: tabular-nums;
  padding: 0 var(--space-2);
  border: 1px solid var(--color-border);
  border-radius: var(--radius-full);
  background: var(--color-bg-tertiary);
  color: var(--color-text-secondary);
}
.mail-list-scroll { flex: 1; min-height: 0; overflow-y: auto; padding: var(--space-2) var(--space-4); }
.mail-item {
  position: relative;
  display: flex;
  flex-direction: column;
  gap: var(--space-1);
  width: 100%;
  margin-bottom: var(--space-1);
  padding: var(--space-3) var(--space-4);
  border: none;
  border-radius: var(--radius-sm);
  background: transparent;
  color: var(--color-text-primary);
  text-align: left;
  cursor: pointer;
  transition: background var(--transition-fast);
}
.mail-item:hover { background: var(--color-bg-hover); }
.mail-item.active { background: var(--color-select-bg); box-shadow: inset 3px 0 0 var(--color-accent); }
.mail-check { flex-shrink: 0; width: 14px; height: 14px; margin: 0; accent-color: var(--color-accent); cursor: pointer; }
.mail-filter-bar {
  display: flex;
  align-items: center;
  gap: var(--space-1);
  padding: 0 var(--space-3) var(--space-2);
  flex-wrap: wrap;
}
.mail-filter-from { flex: 1 1 100px; min-width: 80px; height: 26px; padding: 0 var(--space-2); font-size: var(--text-caption); }
.mail-filter-bar .qd-btn { height: 24px; padding: 0 var(--space-2); }
.mail-filter-bar .is-filter-active { color: var(--color-accent); border-color: var(--color-accent-border-strong); }
.mail-print-frame { position: absolute; left: -9999px; top: 0; width: 0; height: 0; border: none; }
.mail-batch-bar {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: var(--space-2);
  padding: var(--space-2) var(--space-4);
  border-bottom: 1px solid var(--color-border);
  background: var(--color-bg-tertiary);
}
.mail-batch-count { margin-right: auto; font-size: var(--text-caption); color: var(--color-text-secondary); }
.mail-item-top { display: flex; align-items: center; justify-content: space-between; gap: var(--space-3); font-size: var(--text-md); }
.mail-item-from {
  display: inline-flex;
  align-items: center;
  gap: var(--space-1);
  flex: 1;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  font-weight: 500;
}
.mail-item-star { flex-shrink: 0; color: var(--color-warning-ink); }
.mail-item-account {
  max-width: 96px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  font-size: var(--text-2xs);
  color: var(--color-text-caption);
}
.mail-item.unread .mail-item-from { font-weight: 600; }
.mail-thread-count {
  flex-shrink: 0;
  min-width: 16px;
  padding: 0 var(--space-1);
  border-radius: var(--radius-sm);
  background: var(--color-bg-tertiary);
  color: var(--color-text-caption);
  font-size: var(--text-2xs);
  text-align: center;
  font-variant-numeric: tabular-nums;
}
.mail-item-date {
  flex-shrink: 0;
  font-size: var(--text-caption);
  font-variant-numeric: tabular-nums;
  color: var(--color-text-caption);
}
.mail-item-subject {
  font-size: var(--text-sm);
  color: var(--color-text-secondary);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.mail-item.unread .mail-item-subject { color: var(--color-text-primary); font-weight: 600; }
.mail-item-preview {
  font-size: var(--text-caption);
  color: var(--color-text-caption);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.mail-more-wrap { display: flex; justify-content: center; padding: var(--space-3); }
.mail-read-meta {
  display: flex;
  flex-wrap: wrap;
  gap: var(--space-4);
  padding: var(--space-3) var(--space-5);
  border-bottom: 1px solid var(--color-border);
  font-size: var(--text-caption);
  color: var(--color-text-caption);
}
.mail-read-actions {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: var(--space-2);
  padding: var(--space-2) var(--space-5);
  border-bottom: 1px solid var(--color-border);
}
.mail-read-actions .is-starred { color: var(--color-warning-ink); }
.mail-delete-btn { margin-left: auto; }
.mail-undo-bar {
  position: absolute;
  bottom: var(--space-5);
  left: 50%;
  transform: translateX(-50%);
  z-index: 15;
  display: flex;
  align-items: center;
  gap: var(--space-3);
  padding: var(--space-2) var(--space-4);
  border: 1px solid var(--popover-border-color);
  border-radius: var(--radius-md);
  background: var(--color-popover-bg);
  box-shadow: var(--shadow-md);
  color: var(--color-text-primary);
  font-size: var(--text-sm);
}
.mail-remote-bar {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  padding: var(--space-2) var(--space-5);
  border-bottom: 1px solid var(--color-border);
  background: var(--color-bg-tertiary);
  color: var(--color-text-caption);
  font-size: var(--text-caption);
}
.mail-remote-bar .qd-btn { margin-left: auto; }
.mail-body-scroll { flex: 1; overflow-y: auto; min-height: 0; }
.mail-body-frame { width: 100%; height: 100%; border: none; background: var(--color-content-bg); }
.mail-body-text {
  margin: 0;
  padding: var(--space-5);
  white-space: pre-wrap;
  word-break: break-word;
  font-family: inherit;
  font-size: var(--text-md);
  color: var(--color-text-primary);
}
.mail-attachments { padding: var(--space-3) var(--space-5); border-top: 1px solid var(--color-border); }
.mail-attachments-title {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  font-size: var(--text-caption);
  color: var(--color-text-caption);
  margin-bottom: var(--space-2);
}
.mail-attachment {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  width: 100%;
  height: 28px;
  margin-bottom: var(--space-1);
  padding: 0 var(--space-2) 0 var(--space-4);
  border: 1px solid var(--color-border);
  border-radius: var(--radius-sm);
  background: var(--color-bg-tertiary);
  color: var(--color-text-primary);
  font-size: var(--text-sm);
}
.mail-attachment-preview {
  display: flex;
  align-items: center;
  flex: 1;
  min-width: 0;
  height: 100%;
  padding: 0;
  border: none;
  background: transparent;
  color: inherit;
  font: inherit;
  text-align: left;
  cursor: pointer;
}
.mail-attachment-preview:hover .mail-attachment-name { text-decoration: underline; }
.mail-attachment-name { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.mail-attachment-size { flex-shrink: 0; color: var(--color-text-caption); font-variant-numeric: tabular-nums; }
.mail-empty { padding: var(--space-8); text-align: center; font-size: var(--text-caption); color: var(--color-text-caption); }
.mail-read-empty { margin: auto; }
.is-spin { animation: mail-spin 1s linear infinite; }
@keyframes mail-spin { to { transform: rotate(360deg); } }
.mail-preview-overlay {
  position: absolute;
  inset: 0;
  z-index: 20;
  display: flex;
  flex-direction: column;
  min-height: 0;
  background: var(--color-bg-primary);
}
.mail-preview-overlay .qd-panel-header { gap: var(--space-2); }
.mail-preview-body {
  display: flex;
  flex: 1;
  align-items: center;
  justify-content: center;
  min-height: 0;
  overflow: auto;
  padding: var(--space-4);
  background: var(--color-bg-secondary);
}
.mail-preview-img { max-width: 100%; max-height: 100%; object-fit: contain; }
.mail-preview-frame { width: 100%; height: 100%; border: none; background: var(--color-content-bg); }
</style>
