<template>
  <div class="ai-job-done" :class="`is-${kind}`">
    <div class="job-head">
      <span class="job-dot" />
      <span class="job-title">{{ t(titleKey) }}</span>
      <span class="job-status">{{ t(statusKey) }}</span>
      <button class="job-dismiss" :title="t('aiJobDoneCardDismiss')" @click="emit('dismiss')">
        <X :size="13" />
      </button>
    </div>

    <div class="job-cmd" :title="job.command">{{ job.command }}</div>
    <div class="job-meta">{{ t('aiJobDoneCardMeta', { duration: duration, code: job.exitCode }) }}</div>
    <pre v-if="detail" class="job-detail">{{ detail }}</pre>

    <div class="job-actions">
      <button
        type="button"
        class="qd-btn qd-btn-sm qd-btn-primary"
        :title="t('aiJobDoneCardContinueTip')"
        @click="emit('continue')"
      >
        <Sparkles :size="12" />{{ t('aiJobDoneCardContinue') }}
      </button>
      <button type="button" class="qd-btn qd-btn-sm" :title="t('aiJobViewLog')" @click="emit('open-log')">
        <ScrollText :size="12" />{{ t('aiJobViewLog') }}
      </button>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { X, Sparkles, ScrollText } from '@lucide/vue'
import type { AIJobDoneEvent } from '../types/ai'

const props = defineProps<{ job: AIJobDoneEvent }>()
const emit = defineEmits<{
  (e: 'continue'): void
  (e: 'open-log'): void
  (e: 'dismiss'): void
}>()
const { t } = useI18n()

const kind = computed(() => {
  if (props.job.status === 'failed') return 'failed'
  if (props.job.status === 'killed') return 'killed'
  return 'done'
})
const titleKey = computed(() =>
  kind.value === 'failed'
    ? 'aiJobDoneCardFailed'
    : kind.value === 'killed'
      ? 'aiJobDoneCardKilled'
      : 'aiJobDoneCardTitle',
)
const statusKey = computed(() =>
  kind.value === 'failed' ? 'aiJobFailed' : kind.value === 'killed' ? 'aiJobKilled' : 'aiJobDone',
)
const duration = computed(() => formatDuration(props.job.durationMs))
const detail = computed(() => (props.job.errMsg || props.job.logTail || '').trim())

// 与 AiJobsBar / AiRoundBar 同一口径，避免同一任务在横条与卡片上两个时长。
function formatDuration(ms: number): string {
  const totalSec = Math.max(0, Math.floor(ms / 1000))
  if (ms < 1000) return `${Math.max(0, Math.round(ms))}ms`
  if (totalSec < 60) return `${totalSec}s`
  const min = Math.floor(totalSec / 60)
  const sec = totalSec % 60
  if (min < 60) return `${min}m${sec.toString().padStart(2, '0')}s`
  const hr = Math.floor(min / 60)
  return `${hr}h${(min % 60).toString().padStart(2, '0')}m`
}
</script>

<style scoped>
.ai-job-done {
  width: var(--ai-column-w);
  margin: 0 auto var(--space-3);
  padding: 10px 12px;
  border: 1px solid var(--color-border);
  border-radius: var(--radius-md);
  background: var(--color-bg-secondary);
  font-size: var(--text-sm);
}

.job-head {
  display: flex;
  align-items: center;
  gap: 7px;
}

.job-dot {
  width: 7px;
  height: 7px;
  border-radius: 50%;
  background: var(--color-success);
}

.is-failed .job-dot { background: var(--color-danger); }
.is-killed .job-dot { background: var(--color-warning); }

.job-title {
  color: var(--color-text-primary);
}

.job-status {
  color: var(--color-text-muted);
  font-size: var(--text-xs);
}

.job-dismiss {
  margin-left: auto;
  padding: 2px;
  border: none;
  color: var(--color-text-muted);
  background: transparent;
  cursor: pointer;
}

.job-dismiss:hover { color: var(--color-text-primary); }

.job-cmd {
  margin-top: 7px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  font-family: var(--font-mono);
  font-size: var(--text-xs);
  color: var(--color-text-primary);
}

.job-meta {
  margin-top: 3px;
  font-size: var(--text-xs);
  color: var(--color-text-muted);
}

.job-detail {
  max-height: 92px;
  overflow: auto;
  margin: 8px 0 0;
  padding: 8px 10px;
  border-radius: var(--radius-sm);
  background: var(--color-bg-primary);
  font-family: var(--font-mono);
  font-size: var(--text-xs);
  line-height: 1.5;
  color: var(--color-text-secondary);
  white-space: pre-wrap;
  word-break: break-word;
}

.job-actions {
  display: flex;
  flex-wrap: wrap;
  gap: var(--space-2);
  margin-top: 10px;
}
</style>
