<script setup lang="ts">
// MailRulesDialog.vue — 本地邮件规则（同步后自动打星 / 移动，可撤销）
import { ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { Trash2 } from '@lucide/vue'
import QdModal from './QdModal.vue'
import { folderDisplayName, sortMailFolders } from '../utils/mailFolders'
import type { MailFolder } from '../types/mail'
import type { MailRule } from '../composables/useMailCenter'

const props = defineProps<{
  open: boolean
  rules: MailRule[]
  folders: MailFolder[]
}>()
const emit = defineEmits<{
  (e: 'update:open', v: boolean): void
  (e: 'save', rules: MailRule[]): void
}>()

const { t } = useI18n()
const field = ref<'from' | 'subject'>('from')
const keyword = ref('')
const action = ref<'star' | 'move'>('star')
const target = ref('')

const sortedFolders = () => sortMailFolders(props.folders)

function add() {
  if (!keyword.value.trim()) return
  const next: MailRule = {
    field: field.value,
    keyword: keyword.value.trim(),
    action: action.value,
    target: action.value === 'move' ? target.value : '',
  }
  if (next.action === 'move' && !next.target) return
  emit('save', [...props.rules, next])
  keyword.value = ''
  target.value = ''
}
function remove(i: number) {
  emit('save', props.rules.filter((_, idx) => idx !== i))
}
</script>

<template>
  <QdModal :model-value="props.open" width="520px" @update:model-value="emit('update:open', $event)">
    <template #header><h3 class="qd-modal-title">{{ t('mailRules') }}</h3></template>
    <div class="mail-rules-body">
      <div class="mail-rules-desc">{{ t('mailRulesHint') }}</div>
      <div v-if="props.rules.length" class="mail-rules-list">
        <div v-for="(r, i) in props.rules" :key="i" class="mail-rule-row">
          <span class="mail-rule-main">
            {{ r.field === 'from' ? t('mailFilterFrom') : t('mailSubjectLabel') }} · {{ r.keyword }}
            → {{ r.action === 'star' ? t('mailStar') : t('mailMoveTo') }} {{ r.target }}
          </span>
          <button class="mail-rule-del" :title="t('mailDelete')" @click="remove(i)"><Trash2 :size="13" /></button>
        </div>
      </div>
      <div class="mail-rule-form">
        <div class="mail-rule-chips">
          <button :class="['qd-btn', 'qd-btn-sm', { 'is-rule-active': field === 'from' }]" @click="field = 'from'">
            {{ t('mailFilterFrom') }}
          </button>
          <button :class="['qd-btn', 'qd-btn-sm', { 'is-rule-active': field === 'subject' }]" @click="field = 'subject'">
            {{ t('mailSubjectLabel') }}
          </button>
          <span class="mail-rule-sep" />
          <button :class="['qd-btn', 'qd-btn-sm', { 'is-rule-active': action === 'star' }]" @click="action = 'star'">
            {{ t('mailStar') }}
          </button>
          <button :class="['qd-btn', 'qd-btn-sm', { 'is-rule-active': action === 'move' }]" @click="action = 'move'">
            {{ t('mailMoveTo') }}
          </button>
        </div>
        <input v-model="keyword" class="qd-input" :placeholder="t('mailRuleKeyword')">
        <div v-if="action === 'move'" class="mail-rule-folders">
          <button
            v-for="f in sortedFolders()"
            :key="f.id"
            :class="['qd-btn', 'qd-btn-sm', { 'is-rule-active': target === f.name }]"
            @click="target = f.name"
          >
            {{ folderDisplayName(f.name, t) }}
          </button>
        </div>
      </div>
    </div>
    <template #footer>
      <span class="qd-page-fill" />
      <button class="qd-btn qd-btn-sm" @click="emit('update:open', false)">{{ t('mailClose') }}</button>
      <button
        class="qd-btn qd-btn-sm qd-btn-primary"
        :disabled="!keyword.trim() || (action === 'move' && !target)"
        @click="add()"
      >
        {{ t('mailAddSnippet') }}
      </button>
    </template>
  </QdModal>
</template>

<style scoped>
.mail-rules-body { display: flex; flex-direction: column; gap: var(--space-3); }
.mail-rules-desc { font-size: var(--text-caption); color: var(--color-text-caption); }
.mail-rules-list { display: flex; flex-direction: column; gap: var(--space-1); }
.mail-rule-row {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  padding: var(--space-2) var(--space-3);
  border: 1px solid var(--color-border);
  border-radius: var(--radius-sm);
  background: var(--color-bg-tertiary);
  font-size: var(--text-sm);
}
.mail-rule-main { flex: 1; min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.mail-rule-del { display: inline-flex; border: none; background: transparent; color: var(--color-text-caption); cursor: pointer; }
.mail-rule-del:hover { color: var(--color-text-primary); }
.mail-rule-form { display: flex; flex-direction: column; gap: var(--space-2); }
.mail-rule-chips, .mail-rule-folders { display: flex; flex-wrap: wrap; align-items: center; gap: var(--space-1); }
.mail-rule-folders { max-height: 96px; overflow-y: auto; }
.mail-rule-sep { width: 1px; height: 16px; margin: 0 var(--space-2); background: var(--color-border); }
.is-rule-active { color: var(--color-accent); border-color: var(--color-accent-border-strong); }
</style>
