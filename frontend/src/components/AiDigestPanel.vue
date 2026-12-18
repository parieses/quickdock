<script setup lang="ts">
/**
 * 摘要浮层：绝对定位挂在父级的 .ai-main 上（那个元素已是 position: relative）。
 *
 * 不做成模态框——它只是「翻一下聊到哪了」，看完点关闭就回去继续聊。
 * 对话目录已由右侧常驻的 AiMessageNav 承担，这里不再重复列一份问题清单。
 */
import { useI18n } from 'vue-i18n'
import { X } from '@lucide/vue'

const props = defineProps<{
  /** 当前会话已有的摘要；空串＝还没生成过 */
  summary: string
  /** 正在生成摘要（禁用按钮防重复点） */
  busy: boolean
  /** 正在流式回答；此时生成摘要会把同一份上下文再送一遍，没意义 */
  streaming: boolean
}>()

const emit = defineEmits<{
  (e: 'close'): void
  (e: 'run'): void
}>()

const { t } = useI18n()
</script>

<template>
  <div class="ai-digest">
    <div class="ai-digest-head">
      <span>{{ t('aiDigestTitle') }}</span>
      <button class="ai-digest-x" :title="t('close')" @click="emit('close')"><X :size="12" /></button>
    </div>
    <div class="ai-digest-sum">
      <template v-if="props.summary">
        <pre class="ai-digest-text">{{ props.summary }}</pre>
      </template>
      <div v-else class="ai-digest-empty">{{ t('aiDigestEmpty') }}</div>
      <button class="ai-digest-gen" :disabled="props.busy || props.streaming" @click="emit('run')">
        {{ props.busy ? t('aiDigestBusy') : (props.summary ? t('aiDigestRegen') : t('aiDigestGen')) }}
      </button>
      <p class="ai-digest-hint">{{ t('aiDigestHint') }}</p>
    </div>
  </div>
</template>

<style scoped>
.ai-digest {
  position: absolute;
  top: 52px;
  right: 16px;
  z-index: 20;
  width: 320px;
  max-height: 70vh;
  display: flex;
  flex-direction: column;
  background: var(--color-bg-primary);
  border: 1px solid var(--color-border);
  border-radius: var(--radius-lg);
  box-shadow: var(--shadow-lg);
  overflow: hidden;
}

.ai-digest-head {
  display: flex; align-items: center; justify-content: space-between;
  padding: var(--space-4) 10px; border-bottom: 1px solid var(--color-border);
  font-size: var(--text-sm); font-weight: 600; color: var(--color-text-secondary);
}

.ai-digest-x { background: none; border: none; color: var(--color-text-muted); cursor: pointer; display: flex; padding: var(--space-1); border-radius: var(--radius-sm); }

.ai-digest-x:hover { color: var(--color-text-primary); background: var(--color-bg-hover); }

.ai-digest-sum { padding: var(--space-4) 10px var(--space-2); overflow: auto; }

.ai-digest-text {
  margin: 0 0 var(--space-3); font-family: inherit; font-size: var(--text-sm); line-height: 1.55;
  color: var(--color-text-secondary); white-space: pre-wrap; word-break: break-word;
  max-height: 180px; overflow: auto;
}

.ai-digest-empty { font-size: var(--text-sm); color: var(--color-text-muted); padding: var(--space-1) 0 var(--space-3); }

.ai-digest-gen {
  font-size: var(--text-sm); font-family: inherit; padding: var(--space-2) 10px; cursor: pointer;
  color: var(--color-accent-ink); background: var(--color-accent-bg);
  border: 1px solid var(--color-accent-border); border-radius: var(--radius-sm);
}

.ai-digest-gen:disabled { color: var(--color-text-disabled); border-color: var(--color-border); cursor: default; }

.ai-digest-hint { margin: var(--space-3) 0 var(--space-2); font-size: var(--text-caption); color: var(--color-text-caption); line-height: 1.4; }
</style>
