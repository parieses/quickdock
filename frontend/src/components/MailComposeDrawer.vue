<script setup lang="ts">
// MailComposeDrawer.vue — 写信弹窗（草稿由 useMailCenter 自动保存）
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { Send, Paperclip, X, MessageSquareText, PenLine } from '@lucide/vue'
import QdModal from './QdModal.vue'
import { formatBytes } from '../utils/bytes'
import type { MailAttachmentInput, MailContact } from '../types/mail'
import type { MailSnippet } from '../composables/useMailCenter'

const props = defineProps<{
  open: boolean
  accountEmail: string
  to: string
  cc: string
  subject: string
  body: string
  attachments: MailAttachmentInput[]
  contacts: MailContact[]
  sending: boolean
  signature: string
  snippets: MailSnippet[]
}>()

const emit = defineEmits<{
  (e: 'update:to', v: string): void
  (e: 'update:cc', v: string): void
  (e: 'update:subject', v: string): void
  (e: 'update:body', v: string): void
  (e: 'add-attachments'): void
  (e: 'remove-attachment', i: number): void
  (e: 'save-signature', v: string): void
  (e: 'add-snippet', v: { name: string; text: string }): void
  (e: 'remove-snippet', i: number): void
  (e: 'insert-snippet', text: string): void
  (e: 'close'): void
  (e: 'send'): void
}>()

const { t } = useI18n()
const activeField = ref<'to' | 'cc' | null>(null)
const snippetMenuOpen = ref(false)
const addingSnippet = ref(false)
const snippetName = ref('')
const snippetText = ref('')
const signatureOpen = ref(false)
const signatureDraft = ref('')

function openSignature() {
  signatureDraft.value = props.signature
  signatureOpen.value = true
}
function saveSignature() {
  emit('save-signature', signatureDraft.value)
  signatureOpen.value = false
}
function saveSnippet() {
  if (!snippetName.value.trim() || !snippetText.value.trim()) return
  emit('add-snippet', { name: snippetName.value, text: snippetText.value })
  snippetName.value = ''
  snippetText.value = ''
  addingSnippet.value = false
}

function tailOf(value: string): string {
  return value.split(/[,;，；\s]+/).pop()?.toLowerCase() || ''
}

const suggestionsTo = computed(() => suggest(props.to))
const suggestionsCc = computed(() => suggest(props.cc))

function suggest(value: string): MailContact[] {
  if (activeField.value === null) return []
  const tail = tailOf(value)
  if (!tail) return []
  return props.contacts
    .filter((c) => c.email.toLowerCase().includes(tail) || c.name.toLowerCase().includes(tail))
    .slice(0, 6)
}

function pickContact(field: 'to' | 'cc', email: string) {
  const current = field === 'to' ? props.to : props.cc
  const parts = current.split(/([,;，；\s]+)/)
  parts[parts.length - 1] = email + ', '
  const next = parts.join('')
  if (field === 'to') emit('update:to', next)
  else emit('update:cc', next)
  activeField.value = null
}

function attSize(a: MailAttachmentInput): string {
  return formatBytes(Math.floor(a.dataBase64.length * 3 / 4), '')
}
</script>

<template>
  <QdModal
    :model-value="props.open"
    width="640px"
    @update:model-value="emit('close')"
  >
    <template #header>
      <h3 class="qd-modal-title">{{ t('mailCompose') }}</h3>
      <span class="qd-panel-chip">{{ props.accountEmail }}</span>
    </template>
    <div class="mail-compose-fields">
      <label class="mail-compose-row">
        <span>{{ t('mailTo') }}</span>
        <div class="mail-compose-input-wrap">
          <input
            class="qd-input"
            :value="props.to"
            :placeholder="t('mailToPlaceholder')"
            @focus="activeField = 'to'"
            @input="emit('update:to', ($event.target as HTMLInputElement).value)"
          >
          <div v-if="suggestionsTo.length" class="mail-contact-menu">
            <button
              v-for="c in suggestionsTo"
              :key="c.email"
              type="button"
              class="mail-contact-option"
              @mousedown.prevent="pickContact('to', c.email)"
            >
              <span class="mail-contact-name">{{ c.name || c.email }}</span>
              <span v-if="c.name" class="mail-contact-email">{{ c.email }}</span>
            </button>
          </div>
        </div>
      </label>
      <label class="mail-compose-row">
        <span>{{ t('mailCc') }}</span>
        <div class="mail-compose-input-wrap">
          <input
            class="qd-input"
            :value="props.cc"
            @focus="activeField = 'cc'"
            @input="emit('update:cc', ($event.target as HTMLInputElement).value)"
          >
          <div v-if="suggestionsCc.length" class="mail-contact-menu">
            <button
              v-for="c in suggestionsCc"
              :key="c.email"
              type="button"
              class="mail-contact-option"
              @mousedown.prevent="pickContact('cc', c.email)"
            >
              <span class="mail-contact-name">{{ c.name || c.email }}</span>
              <span v-if="c.name" class="mail-contact-email">{{ c.email }}</span>
            </button>
          </div>
        </div>
      </label>
      <label class="mail-compose-row">
        <span>{{ t('mailSubjectLabel') }}</span>
        <input
          class="qd-input"
          :value="props.subject"
          @focus="activeField = null"
          @input="emit('update:subject', ($event.target as HTMLInputElement).value)"
        >
      </label>
      <textarea
        class="qd-input mail-compose-body"
        :value="props.body"
        :placeholder="t('mailBodyPlaceholder')"
        @focus="activeField = null"
        @input="emit('update:body', ($event.target as HTMLTextAreaElement).value)"
      />
      <div v-if="props.attachments.length" class="mail-compose-attachments">
        <div v-for="(a, i) in props.attachments" :key="a.name + i" class="mail-compose-att">
          <Paperclip :size="12" />
          <span class="mail-compose-att-name">{{ a.name }}</span>
          <span class="mail-compose-att-size">{{ attSize(a) }}</span>
          <button type="button" class="mail-att-remove" :title="t('mailClose')" @click="emit('remove-attachment', i)">
            <X :size="12" />
          </button>
        </div>
      </div>
    </div>
    <template #footer>
      <button type="button" class="qd-btn qd-btn-sm" @click="emit('add-attachments')">
        <Paperclip :size="13" /> {{ t('mailAddAttachment') }}
      </button>
      <div class="mail-compose-tools">
        <button
          type="button"
          class="qd-btn qd-btn-sm"
          :aria-expanded="snippetMenuOpen"
          @click="snippetMenuOpen = !snippetMenuOpen"
        >
          <MessageSquareText :size="13" /> {{ t('mailSnippets') }}
        </button>
        <div v-if="snippetMenuOpen" class="mail-snippet-menu">
          <button
            v-for="(s, i) in props.snippets"
            :key="i"
            type="button"
            class="mail-snippet-option"
            @click="emit('insert-snippet', s.text); snippetMenuOpen = false"
          >
            <span class="mail-snippet-name">{{ s.name }}</span>
            <span class="mail-snippet-preview">{{ s.text }}</span>
            <span class="mail-snippet-del" :title="t('mailDelete')" @click.stop="emit('remove-snippet', i)">
              <X :size="12" />
            </span>
          </button>
          <div v-if="addingSnippet" class="mail-snippet-add">
            <input v-model="snippetName" class="qd-input" :placeholder="t('mailSnippetName')">
            <textarea v-model="snippetText" class="qd-input mail-snippet-text" :placeholder="t('mailSnippetBody')" />
            <div class="mail-snippet-add-actions">
              <button class="qd-btn qd-btn-sm" @click="addingSnippet = false">{{ t('mailClose') }}</button>
              <button class="qd-btn qd-btn-sm qd-btn-primary" @click="saveSnippet()">{{ t('mailSave') }}</button>
            </div>
          </div>
          <button v-else type="button" class="mail-snippet-option" @click="addingSnippet = true">
            + {{ t('mailAddSnippet') }}
          </button>
        </div>
      </div>
      <button type="button" class="qd-btn qd-btn-sm" @click="openSignature()">
        <PenLine :size="13" /> {{ t('mailSignature') }}
      </button>
      <span class="mail-compose-hint">{{ t('mailDraftAutoSaved') }}</span>
      <button class="qd-btn qd-btn-sm" @click="emit('close')">{{ t('mailClose') }}</button>
      <button class="qd-btn qd-btn-sm qd-btn-primary" :disabled="props.sending" @click="emit('send')">
        <Send :size="14" /> {{ props.sending ? t('mailSending') : t('mailSend') }}
      </button>
    </template>
  </QdModal>

  <QdModal
    v-if="signatureOpen"
    :model-value="true"
    width="480px"
    @update:model-value="signatureOpen = $event"
  >
    <template #header><h3 class="qd-modal-title">{{ t('mailSignature') }}</h3></template>
    <textarea
      v-model="signatureDraft"
      class="qd-input mail-signature-body"
      :placeholder="t('mailSignaturePlaceholder')"
    />
    <template #footer>
      <span class="mail-compose-hint">{{ t('mailSignatureHint') }}</span>
      <button class="qd-btn qd-btn-sm" @click="signatureOpen = false">{{ t('mailClose') }}</button>
      <button class="qd-btn qd-btn-sm qd-btn-primary" @click="saveSignature()">{{ t('mailSave') }}</button>
    </template>
  </QdModal>
</template>

<style scoped>
.mail-compose-fields {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
}
.mail-compose-row {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  font-size: var(--text-sm);
  color: var(--color-text-secondary);
}
.mail-compose-row > span { flex-shrink: 0; width: 52px; }
.mail-compose-input-wrap { position: relative; flex: 1; min-width: 0; }
.mail-compose-row > .mail-compose-input-wrap > .qd-input { width: 100%; }
.mail-contact-menu {
  position: absolute;
  top: calc(100% + var(--space-1));
  left: 0;
  z-index: 30;
  width: 100%;
  padding: var(--space-1);
  border: 1px solid var(--color-border);
  border-radius: var(--radius-md);
  background: var(--color-bg-tertiary);
  box-shadow: var(--shadow-lg);
}
.mail-contact-option {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--space-3);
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
.mail-contact-option:hover { background: var(--color-bg-hover); }
.mail-contact-name { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.mail-contact-email { flex-shrink: 0; color: var(--color-text-caption); font-size: var(--text-caption); }
.mail-compose-body {
  height: 280px;
  padding: var(--space-3);
  resize: vertical;
  line-height: 1.6;
}
.mail-compose-attachments { display: flex; flex-direction: column; gap: var(--space-1); }
.mail-compose-att {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  padding: var(--space-2) var(--space-3);
  border: 1px solid var(--color-border);
  border-radius: var(--radius-sm);
  background: var(--color-bg-tertiary);
  color: var(--color-text-secondary);
  font-size: var(--text-sm);
}
.mail-compose-att-name { flex: 1; min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.mail-compose-att-size { flex-shrink: 0; color: var(--color-text-caption); }
.mail-att-remove {
  display: inline-flex;
  border: none;
  background: transparent;
  color: var(--color-text-caption);
  cursor: pointer;
}
.mail-att-remove:hover { color: var(--color-text-primary); }
.mail-compose-hint { margin-right: auto; font-size: var(--text-caption); color: var(--color-text-caption); }
.mail-compose-tools { position: relative; }
.mail-snippet-menu {
  position: absolute;
  bottom: calc(100% + var(--space-2));
  left: 0;
  z-index: 30;
  width: 260px;
  max-height: 280px;
  overflow-y: auto;
  padding: var(--space-1);
  border: 1px solid var(--color-border);
  border-radius: var(--radius-md);
  background: var(--color-bg-tertiary);
  box-shadow: var(--shadow-lg);
}
.mail-snippet-option {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  width: 100%;
  padding: var(--space-2) var(--space-3);
  border: none;
  border-radius: var(--radius-sm);
  background: transparent;
  color: var(--color-text-primary);
  font-size: var(--text-sm);
  font-family: inherit;
  text-align: left;
  cursor: pointer;
}
.mail-snippet-option:hover { background: var(--color-bg-hover); }
.mail-snippet-name { flex-shrink: 0; font-weight: 500; }
.mail-snippet-preview { flex: 1; min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; color: var(--color-text-caption); font-size: var(--text-caption); }
.mail-snippet-del { display: inline-flex; color: var(--color-text-caption); }
.mail-snippet-del:hover { color: var(--color-text-primary); }
.mail-snippet-add { display: flex; flex-direction: column; gap: var(--space-2); padding: var(--space-2); }
.mail-snippet-text { height: 72px; resize: vertical; }
.mail-snippet-add-actions { display: flex; justify-content: flex-end; gap: var(--space-2); }
.mail-signature-body { height: 140px; padding: var(--space-3); resize: vertical; line-height: 1.6; }
</style>
