<script setup lang="ts">
/**
 * 编辑器左上角的菜单按钮（≡）。
 *
 * 为什么要有它：只有快捷键的编辑器在「不知道怎么按」的人手里等于没有功能——
 * 保存/另存为/打开文件夹这类动作必须有一个看得见的入口。菜单本身走项目统一的
 * popover 面层（--color-popover-bg），不是原生下拉：原生 <select> 无法分组，
 * 也没有右侧快捷键提示。
 *
 * 组件只负责「按钮 + 下拉 + 分发 action」，动作实现全在 EditorPage 里：
 * 菜单项要不要禁用、点了要弹什么对话框都依赖页面状态，放这里会变成第二份真值。
 */
import { computed, onBeforeUnmount, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { Menu } from '@lucide/vue'

const props = defineProps<{
  /** 有活动标签时「保存 / 另存为 / 关闭」才可用 */
  hasTab: boolean
  /** 标签总数：「关闭其它 / 关闭全部 / 下一个」要靠它决定禁不禁用 */
  tabCount: number
  /** 视图项要显示勾选态，否则点完看不出当前是开还是关 */
  minimap: boolean
  wrap: boolean
}>()

const emit = defineEmits<{ (e: 'action', id: string): void }>()

const { t } = useI18n()

const open = ref(false)
const btn = ref<HTMLElement | null>(null)
const box = ref<HTMLElement | null>(null)
const pos = ref({ left: 0, top: 0 })

interface MenuItem {
  id: string
  label: string
  key?: string
  disabled?: boolean
  checked?: boolean
}
interface MenuGroup {
  title: string
  items: MenuItem[]
}

const groups = computed<MenuGroup[]>(() => [
  {
    title: t('editorMenuFile'),
    items: [
      { id: 'new', label: t('editorMenuNew'), key: 'Ctrl+N' },
      { id: 'open-file', label: t('editorMenuOpenFile'), key: 'Ctrl+O' },
      { id: 'open-folder', label: t('editorMenuOpenFolder'), key: 'Ctrl+Shift+O' },
      { id: 'save', label: t('save'), key: 'Ctrl+S', disabled: !props.hasTab },
      { id: 'save-as', label: t('editorMenuSaveAs'), key: 'Ctrl+Shift+S', disabled: !props.hasTab },
      { id: 'close', label: t('editorCloseTab'), key: 'Ctrl+W', disabled: !props.hasTab },
      { id: 'close-others', label: t('editorCloseOthers'), disabled: props.tabCount < 2 },
      { id: 'close-all', label: t('editorCloseAll'), disabled: props.tabCount === 0 },
      // 不禁用：恢复栈里有没有东西只有页面知道，点空与「按了没反应」都以静默处理，
      // 不值得为了灰一个菜单项再传一个 prop 上来
      { id: 'reopen-closed', label: t('editorReopenClosed'), key: 'Ctrl+Shift+T' },
    ],
  },
  {
    title: t('editorMenuGo'),
    items: [
      { id: 'next-tab', label: t('editorNextTab'), key: 'Ctrl+Tab', disabled: props.tabCount < 2 },
      { id: 'prev-tab', label: t('editorPrevTab'), key: 'Ctrl+Shift+Tab', disabled: props.tabCount < 2 },
    ],
  },
  {
    title: t('editorMenuEdit'),
    items: [
      { id: 'undo', label: t('editorMenuUndo'), key: 'Ctrl+Z', disabled: !props.hasTab },
      { id: 'redo', label: t('editorMenuRedo'), key: 'Ctrl+Shift+Z', disabled: !props.hasTab },
      { id: 'find', label: t('ceFind'), key: 'Ctrl+F', disabled: !props.hasTab },
      { id: 'replace', label: t('editorMenuReplace'), key: 'Ctrl+H', disabled: !props.hasTab },
    ],
  },
  {
    title: t('editorMenuView'),
    items: [
      { id: 'toggle-sidebar', label: t('editorMenuToggleSidebar'), key: 'Ctrl+B' },
      { id: 'view-tree', label: t('editorTreeTitle') },
      { id: 'view-search', label: t('editorSearchTitle'), key: 'Ctrl+Shift+F' },
      { id: 'quick-open', label: t('editorQuickOpenName'), key: 'Ctrl+P' },
      { id: 'fold-all', label: t('editorMenuFoldAll'), disabled: !props.hasTab },
      { id: 'unfold-all', label: t('editorMenuUnfoldAll'), disabled: !props.hasTab },
      { id: 'fold-cursor', label: t('editorMenuFoldCursor'), key: 'Ctrl+Shift+[', disabled: !props.hasTab },
      { id: 'toggle-minimap', label: t('editorMenuMinimap'), checked: props.minimap },
      { id: 'toggle-wrap', label: t('editorMenuWrap'), checked: props.wrap },
    ],
  },
])

function show() {
  const r = btn.value?.getBoundingClientRect()
  if (!r) return
  // 菜单贴按钮左下角；太靠右/太靠下时由 CSS 的 max-height 兜住（菜单比窗口高时内部滚动）
  pos.value = { left: r.left, top: r.bottom + 4 }
  open.value = true
  document.addEventListener('mousedown', onDocDown, true)
  document.addEventListener('keydown', onDocKey, true)
}

function hide() {
  open.value = false
  document.removeEventListener('mousedown', onDocDown, true)
  document.removeEventListener('keydown', onDocKey, true)
}

function onDocDown(ev: MouseEvent) {
  const el = ev.target as Node | null
  if (el && (box.value?.contains(el) || btn.value?.contains(el))) return
  hide()
}

function onDocKey(ev: KeyboardEvent) {
  if (ev.key === 'Escape') {
    ev.preventDefault()
    hide()
  }
}

function toggle() {
  if (open.value) hide()
  else show()
}

function pick(item: MenuItem) {
  if (item.disabled) return
  hide()
  emit('action', item.id)
}

onBeforeUnmount(() => {
  document.removeEventListener('mousedown', onDocDown, true)
  document.removeEventListener('keydown', onDocKey, true)
})
</script>

<template>
  <div class="em">
    <button
      ref="btn"
      type="button"
      class="em-btn"
      :class="{ 'is-on': open }"
      :title="t('editorMenuTitle')"
      :aria-expanded="open"
      @click="toggle"
    >
      <Menu :size="16" />
    </button>

    <div
      v-if="open"
      ref="box"
      class="em-box"
      role="menu"
      :style="{ left: pos.left + 'px', top: pos.top + 'px', maxHeight: `calc(100vh - ${pos.top + 12}px)` }"
    >
      <div v-for="(g, gi) in groups" :key="g.title" class="em-group">
        <div v-if="gi > 0" class="em-divider"></div>
        <div class="em-group-title">{{ g.title }}</div>
        <button
          v-for="it in g.items"
          :key="it.id"
          type="button"
          class="em-item"
          role="menuitem"
          :disabled="it.disabled"
          @click="pick(it)"
        >
          <span class="em-check">{{ it.checked ? '✓' : '' }}</span>
          <span class="em-label">{{ it.label }}</span>
          <span v-if="it.key" class="em-key">{{ it.key }}</span>
        </button>
      </div>
    </div>
  </div>
</template>

<style scoped>
.em { position: relative; flex: none; display: flex; }

.em-btn {
  display: inline-flex; align-items: center; justify-content: center;
  width: 26px; height: 26px; padding: 0;
  border: none; border-radius: var(--radius-sm);
  background: transparent; color: var(--color-text-secondary);
  cursor: pointer;
}
.em-btn:hover { background: var(--color-bg-hover); color: var(--color-text-primary); }
.em-btn.is-on { background: var(--color-bg-hover); color: var(--color-text-primary); }

/* 面层第 3 级：下拉/浮层用 popover-bg。写成 card-bg 会盖在卡片上却比卡片更暗 */
.em-box {
  position: fixed;
  /* 与项目其它下拉同一层（--z-dropdown）：低于模态、高于内容 */
  z-index: var(--z-dropdown);
  min-width: 214px;
  padding: var(--space-2);
  overflow-y: auto;
  background: var(--color-popover-bg);
  /* popover-bg 本身是 88% 半透明（全局约定）：叠在侧栏说明文字上会透出字影，
     加一层背景模糊把它虚掉，观感才像一块浮层而不是一块脏玻璃。 */
  backdrop-filter: blur(12px);
  border: 1px solid var(--popover-border-color);
  border-radius: var(--radius-md);
  box-shadow: var(--shadow-lg);
}

.em-group { display: flex; flex-direction: column; gap: 1px; }
.em-divider { height: 1px; margin: var(--space-2) 4px; background: var(--color-border); }
.em-group-title {
  padding: 4px 10px 3px;
  color: var(--color-text-muted);
  font-size: var(--text-xs);
}

.em-item {
  display: flex; align-items: center; gap: var(--space-3);
  height: 28px; padding: 0 10px;
  border: none; border-radius: var(--radius-sm);
  background: none;
  color: var(--color-text-secondary);
  font-family: inherit; font-size: var(--text-sm);
  text-align: left; cursor: pointer;
}
.em-item:hover:not(:disabled) { background: var(--color-bg-hover); color: var(--color-text-primary); }
.em-item:disabled { opacity: 0.42; cursor: default; }
.em-check {
  flex: none;
  width: 12px;
  color: var(--color-accent);
  font-size: var(--text-xs);
}
.em-label { flex: 1 1 auto; white-space: nowrap; }
.em-key { flex: none; color: var(--color-text-muted); font-size: var(--text-xs); font-family: var(--font-mono); }
</style>
