<script setup lang="ts">
import { AlertCircle, CheckCircle2, Stethoscope } from '@lucide/vue'

export interface ToastMessage {
  id: number
  text: string
  type: 'error' | 'success'
  /** 可选动作按钮（如「一键诊断」）：点击执行动作且**不**关闭 toast，点其余区域才关 */
  action?: { label: string; run: () => void }
}

const props = defineProps<{
  messages: ToastMessage[]
}>()

const emit = defineEmits<{
  (e: 'remove', id: number): void
}>()

function runAction(msg: ToastMessage) {
  try {
    msg.action?.run()
  } finally {
    // 动作已把上下文送到 AI 助手，这条报错提示的使命结束，收掉。
    emit('remove', msg.id)
  }
}
</script>

<template>
  <Teleport to="body">
    <div class="toast-container">
      <TransitionGroup name="toast">
        <div
          v-for="msg in messages"
          :key="msg.id"
          v-key-click
          :class="['toast-item', msg.type]"
          :aria-label="msg.text"
          @click="$emit('remove', msg.id)"
        >
          <CheckCircle2 v-if="msg.type === 'success'" :size="16" />
          <AlertCircle v-else :size="16" />
          <span class="toast-text">{{ msg.text }}</span>
          <!-- 动作按钮：stop 掉冒泡，否则点按钮会先触发整条 toast 的点击关闭 -->
          <button
            v-if="msg.action"
            class="toast-action"
            type="button"
            @click.stop="runAction(msg)"
          >
            <Stethoscope :size="12" />
            {{ msg.action.label }}
          </button>
        </div>
      </TransitionGroup>
    </div>
  </Teleport>
</template>

<style scoped>
.toast-container {
  position: fixed; top: 16px; left: 50%; transform: translateX(-50%);
  z-index: var(--z-toast); display: flex; flex-direction: column; gap: var(--space-4);
  pointer-events: none;
}
.toast-item {
  display: flex; align-items: center; gap: var(--space-4);
  padding: 10px var(--space-7); border-radius: var(--radius-md); font-size: var(--text-md);
  box-shadow: var(--shadow-toast);
  pointer-events: auto; cursor: pointer; white-space: nowrap;
  transition: box-shadow 0.15s;
}
.toast-item:hover { box-shadow: var(--shadow-toast-hover); }
.toast-item.error {
  background: var(--color-toast-error-bg); color: var(--color-toast-error-text); border: 1px solid var(--color-toast-error-border);
}
.toast-item.success {
  background: var(--color-toast-success-bg); color: var(--color-toast-success-text); border: 1px solid var(--color-toast-success-border);
}

/* 动作按钮（一键诊断）：比正文轻一档，占位小不抢错误文本的注意力 */
.toast-action {
  display: inline-flex; align-items: center; gap: 4px;
  flex: 0 0 auto; margin-left: var(--space-2);
  padding: 2px 8px; border: 1px solid currentColor; border-radius: var(--radius-sm);
  background: transparent; color: inherit; font-size: var(--text-xs);
  cursor: pointer; opacity: 0.85;
}
.toast-action:hover { opacity: 1; background: var(--color-toast-action-hover); }

/* transition */
.toast-enter-active { transition: opacity 0.3s cubic-bezier(0.16, 1, 0.3, 1), transform 0.3s cubic-bezier(0.16, 1, 0.3, 1); }
.toast-leave-active { transition: opacity 0.2s ease-in, transform 0.2s ease-in; }
.toast-enter-from { opacity: 0; transform: translateY(-20px) scale(0.95); }
.toast-leave-to { opacity: 0; transform: translateY(-12px) scale(0.95); }
.toast-move { transition: transform 0.3s ease; }
</style>
