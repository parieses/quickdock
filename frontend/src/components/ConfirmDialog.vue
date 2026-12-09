<script setup lang="ts">
import { ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { AlertTriangle } from '@lucide/vue'

const { t } = useI18n()

const props = withDefaults(defineProps<{
  visible: boolean
  message: string
  /** 明细行（如插件权限清单）：有内容才显示，等宽字体逐行列出 */
  details?: string[]
  /** readable = 权限清单这种自然语言明细；mono = 路径/命令等需要逐字核对的原文 */
  detailsVariant?: 'mono' | 'readable'
  /** 可选勾选框标签（如「保留数据」）。确认时经 update:checkbox 交回父组件 */
  checkboxLabel?: string
}>(), { detailsVariant: 'mono' })

const emit = defineEmits<{
  (e: 'confirm'): void
  (e: 'cancel'): void
  (e: 'update:checkbox', v: boolean): void
}>()

const panelRef = ref<HTMLElement | null>(null)

// 勾选框每次打开都回到未勾选：危险操作的默认项必须是最保守的那个，
// 上一次的选择不该被记住。
const checked = ref(false)
watch(() => props.visible, (v) => { if (v) checked.value = false })

function onKeydown(e: KeyboardEvent) {
  if (e.key === 'Escape') { emit('cancel'); return }
}

/** 确认时把勾选态完整交回（true/false 都发），父组件不需要自己维护默认值。 */
function onConfirm() {
  emit('update:checkbox', checked.value)
  emit('confirm')
}
</script>

<template>
  <Teleport to="body">
    <Transition name="dialog">
      <div v-if="visible" v-dialog class="confirm-overlay" @mousedown.self="emit('cancel')" @keydown="onKeydown">
        <div ref="panelRef" class="confirm-panel"
             :class="{ 'is-wide': detailsVariant === 'readable' }" @mousedown.stop>
          <div class="confirm-icon">
            <AlertTriangle :size="24" />
          </div>
          <p class="confirm-message">{{ message }}</p>
          <ul v-if="details && details.length" class="confirm-details"
              :class="{ readable: detailsVariant === 'readable' }">
            <li v-for="(d, i) in details" :key="i">{{ d }}</li>
          </ul>
          <label v-if="checkboxLabel" class="confirm-check">
            <input v-model="checked" type="checkbox" />
            <span>{{ checkboxLabel }}</span>
          </label>
          <div class="confirm-footer">
            <button class="btn btn-cancel" @click="emit('cancel')">{{ t('cancel') }}</button>
            <button class="btn btn-danger" @click="onConfirm">{{ t('confirm') }}</button>
          </div>
        </div>
      </div>
    </Transition>
  </Teleport>
</template>

<style scoped>
.confirm-overlay {
  position: fixed; inset: 0; z-index: var(--z-confirm);
  background: var(--color-bg-overlay);
  backdrop-filter: blur(2px);
  display: flex; align-items: center; justify-content: center;
}
.confirm-panel {
  background: var(--color-modal-bg); border: 1px solid var(--popover-border-color);
  border-radius: var(--radius-md); width: 360px; max-width: 90vw;
  padding: var(--space-8); text-align: center;
  box-shadow: 0 12px 48px var(--color-bg-overlay);
}
/* 权限清单要放得下「读取 C:\Windows\System32\drivers\etc」这种整句，
   360px 会把它折成三四行，看起来像乱码。 */
.confirm-panel.is-wide { width: min(480px, 90vw); }
.confirm-icon { color: var(--color-warning-ink); margin-bottom: var(--space-5); }
.confirm-message { font-size: var(--text-base); color: var(--color-text-primary); margin: 0 0 var(--space-8); line-height: 1.6; }
/* 明细清单：等宽左对齐，权限声明这类内容需要逐字可核对 */
.confirm-details {
  margin: -12px 0 var(--space-6); padding: var(--space-4) var(--space-5); text-align: left;
  max-height: 180px; overflow-y: auto;
  background: var(--color-bg-tertiary); border: 1px solid var(--color-border); border-radius: var(--radius-sm);
  list-style: none;
  font-family: ui-monospace, Consolas, monospace; font-size: var(--text-sm);
  color: var(--color-text-secondary); line-height: 1.7;
  word-break: break-all;
}
/* 自然语言明细（权限清单）：等宽 + break-all 会把 Windows 路径切碎，
   改用常规字体、按词折行并逐行留出间距；插件名加粗，免责声明弱化。 */
.confirm-details.readable {
  font-family: inherit; font-size: var(--text-sm); line-height: 1.7;
  word-break: normal; overflow-wrap: anywhere;
  display: flex; flex-direction: column; gap: var(--space-2);
  max-height: 260px;
}
.confirm-details.readable li:first-child {
  color: var(--color-text-primary); font-weight: 600;
}
.confirm-details.readable li:last-child {
  color: var(--color-text-muted); font-size: var(--text-xs);
  margin-top: var(--space-2);
}
.confirm-check {
  display: flex; align-items: center; gap: var(--space-3); justify-content: center;
  margin: -8px 0 var(--space-6); font-size: var(--text-md); color: var(--color-text-secondary); cursor: pointer;
}
.confirm-footer { display: flex; justify-content: center; gap: var(--space-5); }
.btn {display: inline-flex; align-items: center; justify-content: center; gap: var(--space-2); 
  height: 32px; padding: 0 var(--space-6); border-radius: var(--radius-sm); font-size: var(--text-md);
  cursor: pointer; border: none; font-family: inherit;
  transition: background-color 0.12s, color 0.12s, border-color 0.12s, opacity 0.12s; font-weight: 500;
}
.btn-cancel { background: var(--color-bg-active); color: var(--color-text-muted); }
.btn-cancel:hover { background: var(--color-bg-active); color: var(--color-text-primary); }
.btn-danger { background: var(--color-danger); color: var(--color-accent-text); }
.btn-danger:hover { background: var(--color-danger); opacity: 0.85; }

.dialog-enter-active { transition: opacity 0.2s ease-out, transform 0.2s ease-out; }
.dialog-leave-active { transition: background-color 0.15s, color 0.15s, border-color 0.15s, opacity 0.15s ease-in; }
.dialog-enter-from, .dialog-leave-to { opacity: 0; }
.dialog-enter-from .confirm-panel { transform: scale(0.95) translateY(-8px); }
.dialog-leave-to .confirm-panel { transform: scale(0.95); }
</style>
