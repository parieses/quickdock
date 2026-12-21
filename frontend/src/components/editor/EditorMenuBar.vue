<script setup lang="ts">
/**
 * 编辑器顶部菜单栏：文件 / 编辑 / 视图 / 跳转。
 *
 * 为什么从「侧栏一个 ≡ 按钮」改成顶部一级菜单：一个图标后面塞着四组条目，
 * 每次都要点开再找。一级标题平铺在窗口顶端，扫一眼就知道「保存/搜索/视图切换」
 * 分别在哪个标题下，也和用户熟的桌面编辑器（VS Code / Sublime）一致。
 *
 * 组件只负责「一级标题 + 下拉 + 分发 action」，动作实现全在 EditorPage：
 * 菜单项要不要禁用、点了弹什么对话框都依赖页面状态，放这里会变成第二份真值。
 */
import { computed, onBeforeUnmount, ref } from 'vue'
import { useI18n } from 'vue-i18n'

const props = defineProps<{
  /** 有活动标签时「保存 / 另存为 / 关闭」才可用 */
  hasTab: boolean
  /** 标签总数：「关闭其它 / 关闭全部 / 下一个」要靠它决定禁不禁用 */
  tabCount: number
  /** 视图项要显示勾选态，否则点完看不出当前是开还是关 */
  minimap: boolean
  wrap: boolean
  /** 滚动超过末行 */
  scrollPastEnd: boolean
  /** Git 未提交改动的行标记 */
  changes: boolean
  /** 行内 blame（行尾「作者 · 时间」小字） */
  blame: boolean
  /** 编辑器配色预设 id（default = 跟随 App） */
  theme: string
  sidebarOpen: boolean
  sidebarView: 'tree' | 'search' | 'scm' | 'outline' | 'ai'
}>()

const emit = defineEmits<{ (e: 'action', id: string): void }>()

const { t } = useI18n()

/** 下拉宽度：与 CSS 的 min-width 对齐，用来算「贴右边界时的左偏移」 */
const MENU_W = 236

interface MenuItem {
  id?: string
  label?: string
  key?: string
  disabled?: boolean
  checked?: boolean
  /** 分组内的横线（纯视觉，点击无动作） */
  sep?: boolean
}

interface MenuGroup {
  id: string
  title: string
  items: MenuItem[]
}

const groups = computed<MenuGroup[]>(() => {
  const viewOn = (v: 'tree' | 'search' | 'scm' | 'outline' | 'ai') => props.sidebarOpen && props.sidebarView === v
  return [
    {
      id: 'file',
      title: t('editorMenuFile'),
      items: [
        { id: 'new', label: t('editorMenuNew'), key: 'Ctrl+N' },
        { id: 'open-file', label: t('editorMenuOpenFile'), key: 'Ctrl+O' },
        { id: 'open-folder', label: t('editorMenuOpenFolder'), key: 'Ctrl+Alt+O' },
        { sep: true },
        { id: 'save', label: t('save'), key: 'Ctrl+S', disabled: !props.hasTab },
        { id: 'save-as', label: t('editorMenuSaveAs'), key: 'Ctrl+Shift+S', disabled: !props.hasTab },
        { id: 'history', label: t('editorHistoryTitle'), disabled: !props.hasTab },
        { sep: true },
        { id: 'close', label: t('editorCloseTab'), key: 'Ctrl+W', disabled: !props.hasTab },
        { id: 'close-others', label: t('editorCloseOthers'), disabled: props.tabCount < 2 },
        { id: 'close-all', label: t('editorCloseAll'), disabled: props.tabCount === 0 },
        // 不禁用：恢复栈里有没有东西只有页面知道，点空与「按了没反应」都以静默处理，
        // 不值得为了灰一个菜单项再传一个 prop 上来
        { id: 'reopen-closed', label: t('editorReopenClosed'), key: 'Ctrl+Shift+T' },
      ],
    },
    {
      id: 'edit',
      title: t('editorMenuEdit'),
      items: [
        { id: 'undo', label: t('editorMenuUndo'), key: 'Ctrl+Z', disabled: !props.hasTab },
        { id: 'redo', label: t('editorMenuRedo'), key: 'Ctrl+Shift+Z', disabled: !props.hasTab },
        { sep: true },
        { id: 'find', label: t('ceFind'), key: 'Ctrl+F', disabled: !props.hasTab },
        { id: 'replace', label: t('editorMenuReplace'), key: 'Ctrl+H', disabled: !props.hasTab },
        { sep: true },
        { id: 'ai-complete', label: t('editorMenuAiComplete'), key: 'Ctrl+\\', disabled: !props.hasTab },
      ],
    },
    {
      id: 'view',
      title: t('editorMenuView'),
      items: [
        { id: 'toggle-sidebar', label: t('editorMenuToggleSidebar'), key: 'Ctrl+B' },
        { sep: true },
        { id: 'view-tree', label: t('editorTreeTitle'), checked: viewOn('tree') },
        { id: 'view-search', label: t('editorSearchTitle'), key: 'Ctrl+Shift+F', checked: viewOn('search') },
        { id: 'view-scm', label: t('editorScmTitle'), key: 'Ctrl+Shift+G', checked: viewOn('scm') },
        { id: 'view-ai', label: t('editorAiTitle'), checked: viewOn('ai') },
        { id: 'view-outline', label: t('editorOutlineTitle'), checked: viewOn('outline') },
        { sep: true },
        { id: 'quick-open', label: t('editorQuickOpenName'), key: 'Ctrl+P' },
        { sep: true },
        { id: 'fold-all', label: t('editorMenuFoldAll'), disabled: !props.hasTab },
        { id: 'unfold-all', label: t('editorMenuUnfoldAll'), disabled: !props.hasTab },
        { id: 'fold-cursor', label: t('editorMenuFoldCursor'), key: 'Ctrl+Shift+[', disabled: !props.hasTab },
        { sep: true },
        { id: 'toggle-minimap', label: t('editorMenuMinimap'), checked: props.minimap },
        { id: 'toggle-wrap', label: t('editorMenuWrap'), checked: props.wrap },
        { id: 'toggle-scroll-past-end', label: t('editorMenuScrollPastEnd'), checked: props.scrollPastEnd },
        { id: 'toggle-changes', label: t('editorShowChanges'), checked: props.changes },
        { id: 'toggle-blame', label: t('editorShowBlame'), checked: props.blame },
        { sep: true },
        { id: 'theme-default', label: t('editorThemeDefault'), checked: props.theme === 'default' },
        { id: 'theme-nord', label: t('editorThemeNord'), checked: props.theme === 'nord' },
        { id: 'theme-dracula', label: t('editorThemeDracula'), checked: props.theme === 'dracula' },
        { id: 'theme-solarized', label: t('editorThemeSolarized'), checked: props.theme === 'solarized' },
      ],
    },
    {
      id: 'terminal',
      title: t('editorMenuTerminal'),
      items: [
        { id: 'terminal-new', label: t('editorTerminalNew'), key: 'Ctrl+Shift+`' },
        { id: 'terminal-split', label: t('editorTerminalSplit'), key: 'Ctrl+Shift+5' },
        { sep: true },
        { id: 'terminal-toggle', label: t('editorTerminalToggle'), key: 'Ctrl+`' },
        { id: 'terminal-close-all', label: t('editorTerminalCloseAll') },
      ],
    },
    {
      id: 'go',
      title: t('editorMenuGo'),
      items: [
        { id: 'goto-symbol', label: t('editorMenuGotoSymbol'), key: 'Ctrl+Shift+O', disabled: !props.hasTab },
        { sep: true },
        { id: 'next-tab', label: t('editorNextTab'), key: 'Ctrl+Tab', disabled: props.tabCount < 2 },
        { id: 'prev-tab', label: t('editorPrevTab'), key: 'Ctrl+Shift+Tab', disabled: props.tabCount < 2 },
      ],
    },
  ]
})

/** 打开着的一级菜单 id（'' = 全关）。同一时刻只有一块下拉，与原生菜单一致 */
const openId = ref('')
const pos = ref({ left: 0, top: 0 })

function show(id: string, el: HTMLElement) {
  const r = el.getBoundingClientRect()
  // 贴左边缘即可（一级标题在窗口最左），右边兜一下避免窄窗口时溢出屏幕
  pos.value = {
    left: Math.max(4, Math.min(r.left, window.innerWidth - MENU_W - 8)),
    top: r.bottom + 2,
  }
  openId.value = id
  document.addEventListener('mousedown', onDocDown, true)
  document.addEventListener('keydown', onDocKey, true)
}

function hide() {
  openId.value = ''
  document.removeEventListener('mousedown', onDocDown, true)
  document.removeEventListener('keydown', onDocKey, true)
}

/** 点在菜单栏/下拉之外关掉。标题按钮本身在 .mb-bar 里，交给它自己的 click 处理 */
function onDocDown(ev: MouseEvent) {
  const el = ev.target as HTMLElement | null
  if (el && el.closest('.mb-bar, .mb-box')) return
  hide()
}

function onDocKey(ev: KeyboardEvent) {
  if (ev.key === 'Escape') {
    ev.preventDefault()
    hide()
  }
}

function toggle(id: string, ev: MouseEvent) {
  if (openId.value === id) {
    hide()
    return
  }
  show(id, ev.currentTarget as HTMLElement)
}

/**
 * 已经打开着一块下拉时，滑到别的一级标题上直接切过去（原生菜单栏的行为）。
 * 没打开时 hover 不做任何事——鼠标只是路过，不该弹出一片面板。
 */
function hover(id: string, ev: MouseEvent) {
  if (!openId.value || openId.value === id) return
  show(id, ev.currentTarget as HTMLElement)
}

function pick(it: MenuItem) {
  if (it.sep || it.disabled || !it.id) return
  hide()
  emit('action', it.id)
}

onBeforeUnmount(() => {
  document.removeEventListener('mousedown', onDocDown, true)
  document.removeEventListener('keydown', onDocKey, true)
})
</script>

<template>
  <div class="mb-bar" role="menubar">
    <button
      v-for="g in groups"
      :key="g.id"
      type="button"
      class="mb-title"
      :class="{ 'is-on': openId === g.id }"
      role="menuitem"
      :aria-haspopup="true"
      :aria-expanded="openId === g.id"
      @click="toggle(g.id, $event)"
      @mouseenter="hover(g.id, $event)"
    >{{ g.title }}</button>

    <div
      v-if="openId"
      class="mb-box"
      role="menu"
      :style="{ left: pos.left + 'px', top: pos.top + 'px' }"
      @contextmenu.prevent
    >
      <template v-for="(it, i) in groups.find((g) => g.id === openId)?.items ?? []" :key="it.sep ? `s${i}` : it.id">
        <div v-if="it.sep" class="mb-sep"></div>
        <button
          v-else
          type="button"
          class="mb-item"
          role="menuitem"
          :disabled="it.disabled"
          @click="pick(it)"
        >
          <span class="mb-check">{{ it.checked ? '✓' : '' }}</span>
          <span class="mb-label">{{ it.label }}</span>
          <span v-if="it.key" class="mb-key">{{ it.key }}</span>
        </button>
      </template>
    </div>
  </div>
</template>

<style scoped>
/* 一级菜单条：只排标题，底色 / 下边框 / 高度都由外层标题栏（EditorTitleBar）
   负责——它和无边框窗口的拖动区是同一行，两个组件各画一半会露出接缝。 */
.mb-bar {
  display: flex;
  align-items: center;
  gap: 1px;
  height: 100%;
  padding: 0 6px 0 4px;
}

.mb-title {
  height: 22px;
  padding: 0 9px;
  border: none;
  border-radius: var(--radius-sm);
  background: transparent;
  color: var(--color-text-secondary);
  font-family: inherit;
  font-size: var(--text-sm);
  cursor: pointer;
  white-space: nowrap;
}
.mb-title:hover { background: var(--color-bg-hover); color: var(--color-text-primary); }
.mb-title.is-on { background: var(--color-bg-hover); color: var(--color-text-primary); }

/* 面层第 3 级：下拉/浮层用 popover-bg。写成 card-bg 会盖在卡片上却比卡片更暗 */
.mb-box {
  position: fixed;
  /* 与项目其它下拉同一层（--z-dropdown）：低于模态、高于内容 */
  z-index: var(--z-dropdown);
  width: 236px;
  padding: var(--space-2);
  overflow-y: auto;
  max-height: calc(100vh - 44px);
  background: var(--color-popover-bg);
  /* popover-bg 本身是 88% 半透明：叠在下面的树/正文上会透出字影，
     加一层背景模糊把它虚掉，观感才像一块浮层而不是一块脏玻璃。 */
  backdrop-filter: blur(12px);
  border: 1px solid var(--popover-border-color);
  border-radius: var(--radius-md);
  box-shadow: var(--shadow-lg);
}

.mb-sep {
  height: 1px;
  margin: var(--space-2) 4px;
  background: var(--color-border);
}

.mb-item {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  width: 100%;
  height: 28px;
  padding: 0 10px;
  border: none;
  border-radius: var(--radius-sm);
  background: none;
  color: var(--color-text-secondary);
  font-family: inherit;
  font-size: var(--text-sm);
  text-align: left;
  cursor: pointer;
}
.mb-item:hover:not(:disabled) { background: var(--color-bg-hover); color: var(--color-text-primary); }
.mb-item:disabled { opacity: 0.42; cursor: default; }

.mb-check {
  flex: none;
  width: 12px;
  color: var(--color-accent);
  font-size: var(--text-xs);
}
.mb-label { flex: 1 1 auto; white-space: nowrap; }
.mb-key { flex: none; color: var(--color-text-muted); font-size: var(--text-xs); font-family: var(--font-mono); }
</style>
