<script setup lang="ts">
/**
 * 顶部菜单栏里的项目切换器（「转到」后面那颗 `项目名 ⌄`）。
 *
 * 为什么不并进 EditorMenuBar：菜单栏的职责是「一级标题 + action 分发」，动作实现
 * 全在 EditorPage；项目切换是一个「带状态的按钮」（显示当前根目录名）加一个
 * 自绘下拉（头像、路径两行、勾选态），长得和普通菜单项完全不同，塞进去只会把
 * MenuItem 类型撑破。自己开合自己的下拉，互不干扰。
 *
 * 列表数据全部由 EditorPage 给（recent prop）：会话里打开过的目录 + localStorage
 * 里的历史记录合并去重。这里只负责展示与转发「打开文件夹 / 选中 / 移除」。
 */
import { onBeforeUnmount, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { ChevronDown, FolderOpen, X } from '@lucide/vue'
import { baseName, samePath } from '../../utils/editorPath'

const props = defineProps<{
  /** 当前树根（'' = 还没打开任何目录） */
  root: string
  /** 「最近」清单（已按最近使用排序、已去重） */
  recent: string[]
}>()

const emit = defineEmits<{
  (e: 'open-folder'): void
  (e: 'pick', path: string): void
  (e: 'remove', path: string): void
}>()

const { t } = useI18n()

const open = ref(false)
const pos = ref({ left: 0, top: 0 })
const btnRef = ref<HTMLElement | null>(null)

const DROP_W = 312

function show() {
  const el = btnRef.value
  if (!el) return
  const r = el.getBoundingClientRect()
  pos.value = {
    left: Math.max(4, Math.min(r.left, window.innerWidth - DROP_W - 8)),
    top: r.bottom + 2,
  }
  open.value = true
  document.addEventListener('mousedown', onDocDown, true)
  document.addEventListener('keydown', onDocKey, true)
}

function hide() {
  open.value = false
  document.removeEventListener('mousedown', onDocDown, true)
  document.removeEventListener('keydown', onDocKey, true)
}

function toggle() {
  if (open.value) hide()
  else show()
}

function onDocDown(ev: MouseEvent) {
  const el = ev.target as HTMLElement | null
  if (el && el.closest('.pj-btn, .pj-box')) return
  hide()
}

function onDocKey(ev: KeyboardEvent) {
  if (ev.key === 'Escape') {
    ev.preventDefault()
    hide()
  }
}

function openFolder() {
  hide()
  emit('open-folder')
}

function pick(p: string) {
  hide()
  emit('pick', p)
}

function remove(p: string) {
  // 不收起下拉：划掉一条后还能继续挑下一个
  emit('remove', p)
}

/** 头像颜色：按目录名散列出一档色相，同一个项目永远同一个颜色（记忆锚点） */
function avatarColor(name: string): string {
  let h = 0
  for (let i = 0; i < name.length; i++) h = (h * 31 + name.charCodeAt(i)) >>> 0
  return `hsl(${h % 360} 42% 46%)`
}

/** 当前根的勾选态：Windows 路径大小写不敏感，不用 === 硬比 */
function isCur(p: string): boolean {
  return !!props.root && samePath(p, props.root)
}

function avatarLetter(name: string): string {
  const ch = (name.match(/[a-zA-Z0-9]/) || name)[0]
  return (ch || '?').toUpperCase()
}

onBeforeUnmount(hide)
</script>

<template>
  <button
    ref="btnRef"
    type="button"
    class="pj-btn"
    :class="{ 'is-on': open }"
    :title="t('editorProjectSwitch')"
    @click="toggle"
  >
    <span class="pj-name">{{ root ? baseName(root) : t('editorProjectEmpty') }}</span>
    <ChevronDown :size="12" class="pj-chev" :class="{ 'is-open': open }" />
  </button>

  <div
    v-if="open"
    class="pj-box"
    role="menu"
    :style="{ left: pos.left + 'px', top: pos.top + 'px' }"
    @contextmenu.prevent
  >
    <button type="button" class="pj-item" role="menuitem" @click="openFolder">
      <FolderOpen :size="15" class="pj-ico" />
      <span class="pj-label">{{ t('editorMenuOpenFolder') }}</span>
    </button>

    <div class="pj-sep"></div>
    <div class="pj-section">{{ t('editorProjectRecent') }}</div>

    <template v-if="recent.length">
      <div
        v-for="p in recent"
        :key="p"
        class="pj-row"
        :class="{ 'is-cur': isCur(p) }"
        role="menuitem"
        :title="p"
        @click="pick(p)"
      >
        <span class="pj-avatar" :style="{ background: avatarColor(baseName(p)) }">{{ avatarLetter(baseName(p)) }}</span>
        <span class="pj-meta">
          <span class="pj-nm">{{ baseName(p) }}</span>
          <span class="pj-path">{{ p }}</span>
        </span>
        <span v-if="isCur(p)" class="pj-check">✓</span>
        <button
          type="button"
          class="pj-x"
          :title="t('editorProjectRemove')"
          @click.stop="remove(p)"
        >
          <X :size="12" />
        </button>
      </div>
    </template>
    <div v-else class="pj-empty">{{ t('editorProjectEmpty') }}</div>
  </div>
</template>

<style scoped>
/* 与 EditorMenuBar 的 .mb-title 同一档：看起来是菜单栏的一部分 */
.pj-btn {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  height: 22px;
  max-width: 220px;
  padding: 0 8px 0 9px;
  border: none;
  border-radius: var(--radius-sm);
  background: transparent;
  color: var(--color-text-secondary);
  font-family: inherit;
  font-size: var(--text-sm);
  cursor: pointer;
  white-space: nowrap;
}
.pj-btn:hover,
.pj-btn.is-on {
  background: var(--color-bg-hover);
  color: var(--color-text-primary);
}

.pj-name {
  overflow: hidden;
  text-overflow: ellipsis;
}

.pj-chev {
  flex: none;
  color: var(--color-text-muted);
  transition: transform 0.12s ease;
}
.pj-chev.is-open {
  transform: rotate(180deg);
}

/* 面层第 3 级：下拉/浮层用 popover-bg（与 EditorMenuBar 的 .mb-box 同一套） */
.pj-box {
  position: fixed;
  z-index: var(--z-dropdown);
  width: 312px;
  padding: var(--space-2);
  overflow-y: auto;
  max-height: calc(100vh - 44px);
  background: var(--color-popover-bg);
  backdrop-filter: blur(12px);
  border: 1px solid var(--popover-border-color);
  border-radius: var(--radius-md);
  box-shadow: var(--shadow-lg);
}

.pj-item {
  display: flex;
  align-items: center;
  gap: 10px;
  width: 100%;
  height: 30px;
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
.pj-item:hover {
  background: var(--color-bg-hover);
  color: var(--color-text-primary);
}

.pj-ico {
  flex: none;
  color: var(--color-text-muted);
}

.pj-label {
  flex: 1;
}

.pj-sep {
  height: 1px;
  margin: var(--space-2) 4px;
  background: var(--color-border);
}

.pj-section {
  padding: 2px 10px 4px;
  color: var(--color-text-muted);
  font-size: var(--text-xs);
}

/* 两行条目：名字 + 完整路径。路径比名字更常被对认，小一号灰字不喧宾 */
.pj-row {
  display: flex;
  align-items: center;
  gap: 9px;
  width: 100%;
  padding: 5px 10px;
  border: none;
  border-radius: var(--radius-sm);
  background: none;
  color: var(--color-text-secondary);
  font-family: inherit;
  text-align: left;
  cursor: pointer;
}
.pj-row:hover {
  background: var(--color-bg-hover);
  color: var(--color-text-primary);
}

.pj-avatar {
  flex: none;
  display: flex;
  align-items: center;
  justify-content: center;
  width: 22px;
  height: 22px;
  border-radius: var(--radius-sm);
  /* 头像底色由脚本按项目名生成，字色统一用「强调底上的浅字」token */
  color: var(--color-accent-text);
  font-size: var(--text-xs);
  font-weight: 600;
}

.pj-meta {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: 1px;
}

.pj-nm {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  font-size: var(--text-sm);
}

.pj-path {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  color: var(--color-text-muted);
  font-size: var(--text-xs);
}

.pj-check {
  flex: none;
  width: 12px;
  color: var(--color-accent);
  font-size: var(--text-xs);
}

.pj-x {
  flex: none;
  display: flex;
  align-items: center;
  justify-content: center;
  width: 20px;
  height: 20px;
  border: none;
  border-radius: var(--radius-sm);
  background: none;
  color: var(--color-text-muted);
  cursor: pointer;
  opacity: 0;
}
.pj-row:hover .pj-x {
  opacity: 1;
}
.pj-x:hover {
  background: var(--color-bg-active);
  color: var(--color-text-primary);
}

.pj-empty {
  padding: 8px 10px 6px;
  color: var(--color-text-muted);
  font-size: var(--text-xs);
}
</style>
