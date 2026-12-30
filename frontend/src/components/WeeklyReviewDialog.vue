<script setup lang="ts">
/**
 * 周复盘弹窗：把总览「本周复盘」卡里的数字铺开，并允许把这段结果写成一段话。
 *
 * 为什么叙述默认是本地拼的、AI 是按钮触发：这类东西一旦「打开就要等一次模型调用」，
 * 断网或没配模型时整块功能等于不可用。本地拼的草稿永远有内容，AI 只在用户想要
 * 更像人话的版本时才花钱（走廉价档，见 services/ai/ai_narrate.go）。
 */
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { Copy, Check, NotebookPen, Sparkles } from '@lucide/vue'
import QdModal from './QdModal.vue'
import { AINarrate } from '../../bindings/quickdock/services/ai/aiservice'
import { CreateNoteDoc } from '../../bindings/quickdock/services/note/noteservice'
import { unwrap } from '../utils/api'
import { copyToClipboard } from '../utils/clipboard'
import { getErrorMessage } from '../utils/error'
import { logErr } from '../utils/logger'
import { useToast } from '../composables/useToast'
import type { WeeklyReview } from '../types/review'

const props = defineProps<{ data: WeeklyReview }>()
const emit = defineEmits<{ close: [] }>()

const { t, locale } = useI18n()
const toast = useToast()

const aiBusy = ref(false)
const copied = ref(false)
const saving = ref(false)
const narrative = ref('')
// aiWritten 只影响标题上的小标记（「AI 写的」），避免用户把模型输出当成本地统计。
const aiWritten = ref(false)

const cost = computed(() => (props.data.aiCost > 0 ? props.data.aiCost.toFixed(2) : '0'))

/** 数字为 0 的项不念：复盘不是对账单，逐项罗列反而看不出重点。 */
const draft = computed<string>(() => {
  const d = props.data
  const parts: string[] = []
  if (d.todosDone || d.todosCreated) {
    parts.push(t('reviewDraftTodos', { done: d.todosDone, created: d.todosCreated }))
  }
  if (d.focusMinutes) {
    parts.push(t('reviewDraftFocus', { min: d.focusMinutes, n: d.focusSessions }))
  }
  if (d.aiRequests) {
    parts.push(t('reviewDraftAI', { n: d.aiRequests, cost: cost.value }))
  }
  if (d.scriptRuns) {
    parts.push(t('reviewDraftScripts', { n: d.scriptRuns, failed: d.scriptFailed }))
  }
  if (d.scheduleRuns) {
    parts.push(t('reviewDraftSchedule', { n: d.scheduleRuns, failed: d.scheduleFailed }))
  }
  if (d.monitorAlerts) {
    parts.push(t('reviewDraftAlerts', { n: d.monitorAlerts }))
  }
  if (d.feedNew || d.notesNew || d.linksNew) {
    parts.push(t('reviewDraftContent', { feed: d.feedNew, notes: d.notesNew, links: d.linksNew }))
  }
  if (!parts.length) return t('reviewDraftEmpty')
  return parts.join(t('reviewDraftSep'))
})

// 数据换了（重新拉了 7 天）就补上新的草稿，但两种情况下不覆盖：
// 用户手动改过（内容已不是上一版草稿）、或点过 AI 生成。否则每 60 秒一轮刷新
// 就会把正在读的那段话洗掉。
let lastDraft = ''
watch(draft, (v) => {
  if (!narrative.value || narrative.value === lastDraft) narrative.value = v
  lastDraft = v
}, { immediate: true })

/** 喂给模型的是一份清单而不是散文：散文里的数字容易被模型二次概括算错。 */
const facts = computed<string>(() => {
  const d = props.data
  const lines = [
    t('reviewFactRange', { from: d.from, to: d.to, days: d.days }),
    t('reviewFactTodos', { done: d.todosDone, created: d.todosCreated }),
    t('reviewFactFocus', { min: d.focusMinutes, n: d.focusSessions }),
    t('reviewFactAI', { n: d.aiRequests, tokens: d.aiTokens, cost: cost.value }),
    t('reviewFactScripts', { n: d.scriptRuns, failed: d.scriptFailed }),
    t('reviewFactSchedule', { n: d.scheduleRuns, failed: d.scheduleFailed }),
    t('reviewFactAlerts', { n: d.monitorAlerts }),
    t('reviewFactContent', { feed: d.feedNew, unread: d.feedUnread, notes: d.notesNew, links: d.linksNew }),
  ]
  for (const f of d.focusTop) {
    lines.push(t('reviewFactTop', { title: f.title, min: f.minutes }))
  }
  return lines.join('\n')
})

async function writeWithAI() {
  if (aiBusy.value) return
  aiBusy.value = true
  try {
    const text = unwrap<string>(await AINarrate('weekly', locale.value, facts.value))
    if (text) {
      narrative.value = text
      aiWritten.value = true
    }
  } catch (e) {
    logErr('dashboard.reviewAI', e)
    toast.error(getErrorMessage(e))
  } finally {
    aiBusy.value = false
  }
}

async function copy() {
  try {
    await copyToClipboard(narrative.value)
    copied.value = true
    setTimeout(() => { copied.value = false }, 1500)
  } catch (e) {
    logErr('dashboard.reviewCopy', e)
  }
}

// 存成一条普通笔记，不新建「复盘」这个类别：用户想找它时就是在笔记里搜。
async function saveNote() {
  if (saving.value) return
  saving.value = true
  try {
    const title = t('reviewNoteTitle', { from: props.data.from, to: props.data.to })
    unwrap(await CreateNoteDoc('', title, narrative.value, 'markdown'))
    toast.success(t('reviewNoteSaved'))
  } catch (e) {
    logErr('dashboard.reviewNote', e)
    toast.error(getErrorMessage(e))
  } finally {
    saving.value = false
  }
}
</script>

<template>
  <QdModal :model-value="true" width="640px" @update:model-value="emit('close')">
    <template #header>
      <div class="rv-head">
        <div class="rv-head-main">
          <span class="rv-title">{{ t('dash_review_title') }}</span>
          <span class="rv-sub">{{ t('reviewDialogSub', { from: data.from, to: data.to, days: data.days }) }}</span>
        </div>
      </div>
    </template>

    <div class="rv-grid">
      <div class="rv-cell">
        <span class="rv-k">{{ t('reviewStatTodosDone') }}</span>
        <span class="rv-v">{{ data.todosDone }}</span>
        <span class="rv-x">{{ t('reviewStatCreated', { n: data.todosCreated }) }}</span>
      </div>
      <div class="rv-cell">
        <span class="rv-k">{{ t('reviewStatFocus') }}</span>
        <span class="rv-v">{{ data.focusMinutes }}<em>{{ t('reviewUnitMinute') }}</em></span>
        <span class="rv-x">{{ t('reviewStatSessions', { n: data.focusSessions }) }}</span>
      </div>
      <div class="rv-cell">
        <span class="rv-k">{{ t('reviewStatAI') }}</span>
        <span class="rv-v">¥{{ cost }}</span>
        <span class="rv-x">{{ t('reviewStatAICalls', { n: data.aiRequests }) }}</span>
      </div>
      <div class="rv-cell">
        <span class="rv-k">{{ t('reviewStatAlerts') }}</span>
        <span class="rv-v" :class="{ bad: data.monitorAlerts > 0 }">{{ data.monitorAlerts }}</span>
        <span class="rv-x">{{ t('reviewStatAlertsHint') }}</span>
      </div>
      <div class="rv-cell">
        <span class="rv-k">{{ t('reviewStatScripts') }}</span>
        <span class="rv-v" :class="{ bad: data.scriptFailed > 0 }">{{ data.scriptRuns }}</span>
        <span class="rv-x">{{ t('reviewStatFailed', { n: data.scriptFailed }) }}</span>
      </div>
      <div class="rv-cell">
        <span class="rv-k">{{ t('reviewStatSchedule') }}</span>
        <span class="rv-v" :class="{ bad: data.scheduleFailed > 0 }">{{ data.scheduleRuns }}</span>
        <span class="rv-x">{{ t('reviewStatFailed', { n: data.scheduleFailed }) }}</span>
      </div>
      <div class="rv-cell">
        <span class="rv-k">{{ t('reviewStatFeed') }}</span>
        <span class="rv-v">{{ data.feedNew }}</span>
        <span class="rv-x">{{ t('reviewStatUnread', { n: data.feedUnread }) }}</span>
      </div>
      <div class="rv-cell">
        <span class="rv-k">{{ t('reviewStatNotes') }}</span>
        <span class="rv-v">{{ data.notesNew }}</span>
        <span class="rv-x">{{ t('reviewStatLinks', { n: data.linksNew }) }}</span>
      </div>
    </div>

    <div v-if="data.focusTop.length" class="rv-top">
      <span class="rv-top-key">{{ t('reviewTopTitle') }}</span>
      <span v-for="f in data.focusTop" :key="f.title" class="rv-top-item">
        <span class="rv-top-title" :title="f.title">{{ f.title || t('reviewTopUntitled') }}</span>
        <span class="rv-top-min">{{ f.minutes }}{{ t('reviewUnitMinute') }}</span>
      </span>
    </div>

    <div class="rv-narr">
      <div class="rv-narr-head">
        <span class="rv-k">{{ t('reviewNarrTitle') }}</span>
        <span v-if="aiWritten" class="rv-ai-tag">{{ t('reviewNarrAITag') }}</span>
        <button class="rv-ai-btn" :disabled="aiBusy" :title="t('reviewNarrAIHint')" @click="writeWithAI">
          <Sparkles :size="12" />
          {{ aiBusy ? t('reviewNarrAIBusy') : t('reviewNarrAI') }}
        </button>
      </div>
      <textarea v-model="narrative" class="rv-text" rows="6" spellcheck="false" @input="aiWritten = false" />
      <p class="rv-foot-hint">{{ t('reviewNarrHint') }}</p>
    </div>

    <template #footer>
      <button class="qd-btn rv-act" @click="emit('close')">{{ t('close') }}</button>
      <button class="qd-btn rv-act" :disabled="saving" @click="saveNote">
        <NotebookPen :size="12" />{{ t('reviewSaveNote') }}
      </button>
      <button class="qd-btn primary rv-act" @click="copy">
        <component :is="copied ? Check : Copy" :size="12" />{{ copied ? t('reviewCopied') : t('reviewCopy') }}
      </button>
    </template>
  </QdModal>
</template>

<style scoped>
.rv-head { display: flex; align-items: baseline; gap: var(--space-4); }
.rv-head-main { display: flex; align-items: baseline; gap: var(--space-4); flex-wrap: wrap; }
.rv-title { font-size: var(--text-lg); font-weight: 600; color: var(--color-text-primary); }
.rv-sub { font-size: var(--text-xs); color: var(--color-text-caption); font-family: monospace; }

/* 三列网格：八格刚好两行，数字与副标题对齐成一列，扫读时不用横着找。 */
.rv-grid { display: grid; grid-template-columns: repeat(4, minmax(0, 1fr)); gap: var(--space-4); }
.rv-cell {
  display: flex; flex-direction: column; gap: 2px;
  padding: var(--space-4); border-radius: var(--radius-sm);
  background: var(--color-bg-tertiary);
}
.rv-k { font-size: var(--text-caption); color: var(--color-text-caption); }
.rv-v { font-size: var(--text-xl); font-weight: 600; color: var(--color-text-primary); line-height: 1.2; }
.rv-v.bad { color: var(--color-danger-ink); }
.rv-v em { font-size: var(--text-caption); font-weight: 400; font-style: normal; margin-left: 2px; color: var(--color-text-caption); }
.rv-x { font-size: var(--text-caption); color: var(--color-text-caption); }

.rv-top {
  display: flex; align-items: center; gap: var(--space-4); flex-wrap: wrap;
  margin-top: var(--space-5); font-size: var(--text-xs);
}
.rv-top-key { color: var(--color-text-caption); }
.rv-top-item { display: inline-flex; align-items: baseline; gap: 5px; max-width: 180px; }
.rv-top-title {
  color: var(--color-text-secondary); overflow: hidden; text-overflow: ellipsis; white-space: nowrap;
}
.rv-top-min { font-family: monospace; color: var(--color-text-caption); }

.rv-narr { margin-top: var(--space-5); }
.rv-narr-head { display: flex; align-items: center; gap: var(--space-3); margin-bottom: var(--space-3); }
.rv-ai-tag {
  font-size: var(--text-caption); color: var(--color-accent-ink);
  border: 1px solid var(--color-border); border-radius: var(--radius-xs); padding: 0 4px;
}
.rv-ai-btn {
  margin-left: auto; display: inline-flex; align-items: center; gap: 5px;
  padding: 3px 8px; font-size: var(--text-xs); cursor: pointer;
  border: 1px solid var(--color-border); border-radius: var(--radius-xs);
  background: var(--color-bg-tertiary); color: var(--color-text-secondary);
}
.rv-ai-btn:hover:not(:disabled) { color: var(--color-text-primary); border-color: var(--color-accent-ink); }
.rv-ai-btn:disabled { opacity: 0.55; cursor: default; }

.rv-text {
  width: 100%; resize: vertical; padding: var(--space-4);
  font-size: var(--text-sm); line-height: 1.7;
  color: var(--color-text-primary); background: var(--color-bg-tertiary);
  border: 1px solid var(--color-border); border-radius: var(--radius-sm);
}
.rv-text:focus { outline: none; border-color: var(--color-border-focus-soft); }
.rv-foot-hint { margin-top: var(--space-3); font-size: var(--text-caption); color: var(--color-text-caption); }

.rv-act { display: inline-flex; align-items: center; gap: 5px; }
</style>
