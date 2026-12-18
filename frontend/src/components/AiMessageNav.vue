<script setup lang="ts">
/**
 * 右侧消息快捷列表：把当前会话的用户提问列成可跳转的目录。
 *
 * 与「大纲与摘要」浮层不同：它常驻在对话区右侧，点一条只跳转定位、不收起，
 * 适合长对话里来回翻。列表只读 OutlineItem，滚动高亮由父组件按消息位置算好传进来。
 */
import { nextTick, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import type { OutlineItem } from '../types/ai'

const props = defineProps<{
  items: OutlineItem[]
  /** 当前视口所在 / 刚点击的那条消息 id */
  activeId: string
}>()

const emit = defineEmits<{
  (e: 'jump', id: string): void
}>()

const { t } = useI18n()
const cardRef = ref<HTMLElement | null>(null)

/**
 * 收起态高度有上限，消息多时当前刻度可能被 overflow 裁掉；滚动容器内部把
 * 当前项拉回可视区，保证默认只看刻度也能看见「现在在哪」。
 */
function ensureActiveVisible() {
  const card = cardRef.value
  if (!card) return
  const el = card.querySelector<HTMLElement>('.ai-msg-nav-item.is-active')
  if (!el) return
  const cr = card.getBoundingClientRect()
  const er = el.getBoundingClientRect()
  if (er.top < cr.top) card.scrollTop += er.top - cr.top
  else if (er.bottom > cr.bottom) card.scrollTop += er.bottom - cr.bottom
}

watch(
  [() => props.activeId, () => props.items.length],
  async () => {
    await nextTick()
    ensureActiveVisible()
  },
  { immediate: true, flush: 'post' },
)
</script>

<template>
  <aside v-if="props.items.length" class="ai-msg-nav" :aria-label="t('aiOutlineSub')">
    <div ref="cardRef" class="ai-msg-nav-card">
      <button
        v-for="it in props.items"
        :key="it.id"
        type="button"
        class="ai-msg-nav-item"
        :class="{ 'is-active': it.id === props.activeId }"
        :title="it.text"
        :aria-current="it.id === props.activeId ? 'true' : undefined"
        @click="emit('jump', it.id)"
      >
        <span class="ai-msg-nav-text">{{ it.text }}</span>
        <span class="ai-msg-nav-dash" aria-hidden="true" />
      </button>
    </div>
  </aside>
</template>

<style scoped>
/* 默认态只是一列刻度：不再占一张卡片的宽度。鼠标移上去（或键盘聚焦）才向左
   展开成消息预览卡片；整列垂直居中，不贴顶遮挡第一条消息。 */
.ai-msg-nav {
  position: absolute;
  top: 50%;
  right: 12px;
  transform: translateY(-50%);
  z-index: 12;
  display: flex;
  justify-content: flex-end;
  max-width: min(300px, 34vw);
  pointer-events: none;
}

.ai-msg-nav-card {
  pointer-events: auto;
  display: flex;
  flex-direction: column;
  gap: 1px;
  width: 40px;
  min-height: 0;
  max-height: 70vh;
  overflow: hidden;
  padding: 8px 5px;
  border: 1px solid transparent;
  border-radius: var(--radius-lg);
  background: transparent;
  scrollbar-width: none;
  transition: width 200ms cubic-bezier(0.2, 0.8, 0.2, 1), padding 200ms cubic-bezier(0.2, 0.8, 0.2, 1),
    background-color 180ms ease, border-color 180ms ease, box-shadow 180ms ease;
}

.ai-msg-nav:hover .ai-msg-nav-card,
.ai-msg-nav:focus-within .ai-msg-nav-card {
  width: min(280px, 32vw);
  padding: 8px 10px;
  overflow-y: auto;
  border-color: var(--color-border);
  background: var(--color-bg-secondary);
  box-shadow: var(--shadow-md);
  scrollbar-width: thin;
}

.ai-msg-nav-item {
  display: flex;
  align-items: center;
  justify-content: flex-end;
  gap: var(--space-2);
  width: 100%;
  min-width: 0;
  padding: 4px 2px;
  border: none;
  border-radius: var(--radius-xs);
  background: none;
  color: var(--color-text-muted);
  font-family: inherit;
  font-size: var(--text-caption);
  line-height: 1.5;
  text-align: right;
  cursor: pointer;
  transition: color var(--transition-fast), background-color var(--transition-fast);
}

.ai-msg-nav-item:hover {
  color: var(--color-text-primary);
  background: var(--color-bg-hover);
  font-weight: 600;
}

.ai-msg-nav-item:focus-visible {
  outline: 2px solid var(--color-accent);
  outline-offset: -2px;
}

.ai-msg-nav-text {
  flex: 1 1 auto;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  opacity: 0;
  transition: opacity 100ms ease;
}

.ai-msg-nav:hover .ai-msg-nav-text,
.ai-msg-nav:focus-within .ai-msg-nav-text {
  opacity: 1;
  transition: opacity 160ms ease 90ms;
}

.ai-msg-nav-dash {
  flex: 0 0 auto;
  width: 10px;
  height: 1.5px;
  border-radius: 999px;
  background: var(--color-text-caption);
  opacity: 0.55;
  transition: width var(--transition-fast), opacity var(--transition-fast), background-color var(--transition-fast);
}

/* 当前视口所在的那条 + 鼠标所在的那条：加粗并拉长横线，和截图一致 */
.ai-msg-nav-item.is-active {
  color: var(--color-text-primary);
  font-weight: 600;
}

.ai-msg-nav-item.is-active .ai-msg-nav-dash,
.ai-msg-nav-item:hover .ai-msg-nav-dash {
  width: 20px;
  opacity: 1;
  background: var(--color-text-primary);
}

@media (max-width: 960px) {
  .ai-msg-nav { display: none; }
}

@media (prefers-reduced-motion: reduce) {
  .ai-msg-nav-card,
  .ai-msg-nav-text,
  .ai-msg-nav-dash { transition: none; }
}
</style>
