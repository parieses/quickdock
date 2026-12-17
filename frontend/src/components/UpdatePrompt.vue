<script lang="ts" setup>
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { X, Download, Clock, Ban } from '@lucide/vue'
import { useI18n } from 'vue-i18n'
import { parseReleaseNotes } from '../utils/releaseNotes'

const { t } = useI18n()

const props = defineProps<{
  visible: boolean
  version: string
  currentVersion: string
  releaseNotes: string
}>()

const emit = defineEmits<{
  view: []
  later: []
  skip: []
}>()

const panelEl = ref<HTMLElement | null>(null)

const FOCUSABLE = [
  'button:not([disabled])',
  'a[href]:not([disabled])',
  'input:not([disabled])',
  'select:not([disabled])',
  'textarea:not([disabled])',
  '[tabindex]:not([tabindex="-1"])',
].join(',')

function panelFocusables(): HTMLElement[] {
  const panel = panelEl.value
  if (!panel) return []
  return Array.from(panel.querySelectorAll<HTMLElement>(FOCUSABLE)).filter(
    (n) => n.getClientRects().length > 0,
  )
}

/**
 * Esc 关闭、Tab 循环都挂在 window 上：遮罩/面板本身永远拿不到焦点，
 * 元素级 @keydown 只会静默失效。监听器常驻、按 visible 门控，
 * 比随 v-if 反复挂卸更不易漏 removeEventListener。
 */
function onWindowKey(e: KeyboardEvent) {
  if (!props.visible) return
  if (e.key === 'Escape') {
    // 弹窗是顶层遮罩，Esc 只该关它自己，不能再透传给底下的页面级 Esc 链
    e.stopPropagation()
    emit('later')
    return
  }
  if (e.key === 'Tab') {
    const panel = panelEl.value
    if (!panel) return
    const list = panelFocusables()
    if (!list.length) return
    const first = list[0]
    const last = list[list.length - 1]
    const active = document.activeElement
    const outside = !panel.contains(active)
    if (e.shiftKey && (active === first || outside)) {
      e.preventDefault()
      last.focus()
    } else if (!e.shiftKey && (active === last || outside)) {
      e.preventDefault()
      first.focus()
    }
  }
}

onMounted(() => window.addEventListener('keydown', onWindowKey, true))
onBeforeUnmount(() => window.removeEventListener('keydown', onWindowKey, true))

// 打开时把初始焦点放进弹窗主体（跳过右上角关闭钮），Tab 才有明确的循环起点
watch(
  () => props.visible,
  (v) => {
    if (!v) return
    requestAnimationFrame(() => {
      const list = panelFocusables().filter((n) => !n.classList.contains('up-close'))
      ;(list[0] ?? panelEl.value)?.focus()
    })
  },
)

// CI 生成的 release notes 是 `git log --pretty=format="- %s"` 的逐行要点，
// 解析成紧凑列表渲染；无要点（纯段落文本）时回退为 <pre> 原样展示。
const noteItems = computed(() => parseReleaseNotes(props.releaseNotes))
</script>

<template>
  <Teleport to="body">
    <Transition name="up-dialog">
      <div
        v-if="visible"
        class="up-overlay"
        @mousedown.self="emit('later')"
      >
        <div ref="panelEl" class="up-panel" tabindex="-1">
          <div class="up-header">
            <div class="up-title">{{ t('updateAvailable') }} {{ version }}</div>
            <button class="up-close" :title="t('updateLater')" @click="emit('later')">
              <X :size="16" />
            </button>
          </div>
          <div class="up-body">
            <p class="up-sub">{{ t('updateCurrentToNew', { from: currentVersion, to: version }) }}</p>
            <div v-if="releaseNotes" class="up-notes">
              <div class="up-notes-title">{{ t('updateNotes') }}</div>
              <ul v-if="noteItems.length" class="up-notes-list">
                <li v-for="(item, i) in noteItems" :key="i">{{ item }}</li>
              </ul>
              <pre v-else class="up-notes-body">{{ releaseNotes }}</pre>
            </div>
          </div>
          <div class="up-footer">
            <button class="btn btn-primary" @click="emit('view')">
              <Download :size="13" /> {{ t('updateView') }}
            </button>
            <button class="btn btn-secondary" @click="emit('later')">
              <Clock :size="13" /> {{ t('updateLater') }}
            </button>
            <button class="qd-btn qd-btn-ghost" @click="emit('skip')">
              <Ban :size="13" /> {{ t('updateSkip') }}
            </button>
          </div>
        </div>
      </div>
    </Transition>
  </Teleport>
</template>

<style scoped>
.up-overlay {
  position: fixed;
  inset: 0;
  z-index: var(--z-confirm);
  display: flex;
  align-items: center;
  justify-content: center;
  background: var(--color-bg-overlay);
}
.up-panel {
  width: 460px;
  max-width: calc(100vw - 32px);
  max-height: calc(100vh - 48px);
  display: flex;
  flex-direction: column;
  background: var(--color-popover-bg);
  border: 1px solid var(--popover-border-color);
  border-radius: var(--radius-lg);
  box-shadow: var(--shadow-toast);
  overflow: hidden;
}
.up-header {
  display: flex;
  align-items: center;
  justify-content: space-between;
  padding: var(--space-6) 18px;
  border-bottom: 1px solid var(--color-border);
}
.up-title {
  font-size: var(--text-lg);
  font-weight: 600;
  color: var(--color-text-primary);
}
.up-close {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 28px;
  height: 28px;
  border: none;
  border-radius: var(--radius-md);
  background: transparent;
  color: var(--color-text-secondary);
  cursor: pointer;
}
.up-close:hover {
  background: var(--color-bg-active);
  color: var(--color-text-primary);
}
.up-body {
  padding: var(--space-6) 18px;
  overflow-y: auto;
}
.up-sub {
  margin: 0 0 var(--space-5);
  font-size: var(--text-md);
  color: var(--color-text-secondary);
}
.up-notes {
  border: 1px solid var(--color-border);
  border-radius: var(--radius-md);
  overflow: hidden;
}
.up-notes-title {
  padding: 7px var(--space-5);
  font-size: var(--text-xs);
  font-weight: 600;
  color: var(--color-text-secondary);
  background: var(--color-bg-active);
  letter-spacing: 0.02em;
}
.up-notes-list {
  margin: 0;
  padding: var(--space-4) var(--space-5) var(--space-4) 14px;
  max-height: 220px;
  overflow-y: auto;
  list-style: none;
}
.up-notes-list li {
  position: relative;
  font-size: var(--text-sm);
  line-height: 1.55;
  color: var(--color-text-primary);
  word-break: break-word;
}
.up-notes-list li + li {
  margin-top: 5px;
}
.up-notes-list li::before {
  content: '';
  position: absolute;
  left: -8px;
  top: 8px;
  width: 4px;
  height: 4px;
  border-radius: 50%;
  background: var(--color-text-muted);
}
.up-notes-body {
  margin: 0;
  padding: 10px var(--space-5);
  max-height: 220px;
  overflow-y: auto;
  font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace;
  font-size: var(--text-sm);
  line-height: 1.55;
  color: var(--color-text-primary);
  white-space: pre-wrap;
  word-break: break-word;
}
.up-footer {
  display: flex;
  gap: var(--space-4);
  padding: 14px 18px;
  border-top: 1px solid var(--color-border);
}
.up-footer .btn {
  flex: 1;
}
.up-dialog-enter-active,
.up-dialog-leave-active {
  transition: opacity 0.18s ease;
}
.up-dialog-enter-from,
.up-dialog-leave-to {
  opacity: 0;
}
.up-dialog-enter-active .up-panel,
.up-dialog-leave-active .up-panel {
  transition: transform 0.18s ease;
}
.up-dialog-enter-from .up-panel,
.up-dialog-leave-to .up-panel {
  transform: scale(0.96) translateY(-6px);
}
</style>
