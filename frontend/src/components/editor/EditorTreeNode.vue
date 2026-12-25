<script setup lang="ts">
/**
 * 文件树的一行（递归）。
 *
 * 懒加载：目录只在展开时才调 EditorListDir 取一层。整棵树一次铺开在大型仓库里
 * 就是几万次 stat，而用户真正会翻的只有展开过的那几层。
 *
 * 自引用：Vue 3 的 script setup 组件可以用自己的文件名递归（见模板里的
 * <EditorTreeNode>），不必再包一层渲染函数。
 */
import { computed, inject, onBeforeUnmount, ref, watch } from 'vue'
import { ChevronDown, ChevronRight, Folder, FolderOpen, Loader } from '@lucide/vue'
import { EditorListDir } from '../../../bindings/quickdock/services/editor/editorservice'
import { unwrap } from '../../utils/api'
import { getErrorMessage } from '../../utils/error'
import { pathCovers, samePath } from '../../utils/editorPath'
import type { TreeDrop, TreeEdit, TreeEditSubmit, TreeEntry } from './editorTypes'
import { TREE_DIR_REGISTRY } from './editorTreeWatch'
import EditorTreeInput from './EditorTreeInput.vue'
import FileIcon from './FileIcon.vue'

const props = defineProps<{
  entry: TreeEntry
  depth: number
  activePath: string
  /**
   * 需要展开并定位到的路径（当前标签所在文件，或面包屑点进来的目录）。
   * 判定「我是不是它的祖先」在节点内部完成——只在祖先节点上展开，
   * 叶子节点的判断天然为 false，不需要父级逐层传「要不要展开」。
   */
  revealPath?: string
  /** 树上每次文件系统变动（新建/改名/移动/删除）后递增，已展开的节点据此重载自己这一层 */
  refreshToken: number
  includeHidden: boolean
  /** 全局唯一的内联编辑状态：命中本节点时由本节点渲染输入框 */
  edit: TreeEdit | null
  /** 树正在执行一次后端操作，期间不再接受新的拖放 */
  busy: boolean
}>()
const emit = defineEmits<{
  (e: 'open', path: string): void
  (e: 'ctx', payload: { entry: TreeEntry; x: number; y: number }): void
  (e: 'edit-submit', payload: TreeEditSubmit): void
  (e: 'edit-cancel'): void
  (e: 'drop-on', payload: TreeDrop): void
}>()

/**
 * 树外壳的磁盘轮询只查「用户展开过的目录」，由每个节点在展开/折叠时登记自己。
 * 用 inject 而不是逐层 emit：递归组件往上冒泡一条纯状态信息，样板代码比收益多。
 */
const dirs = inject(TREE_DIR_REGISTRY, null)

const expanded = ref(false)
const loading = ref(false)
const err = ref('')
const children = ref<TreeEntry[] | null>(null)
const rowEl = ref<HTMLElement | null>(null)
const dropActive = ref(false)

const isActive = computed(() => !props.entry.isDir && samePath(props.entry.path, props.activePath))
const isAncestorOfReveal = computed(
  () => props.entry.isDir && !!props.revealPath && !samePath(props.entry.path, props.revealPath)
    && pathCovers(props.entry.path, props.revealPath),
)

// 编辑状态命中本节点：重命名渲染在行内，新建渲染在子列表最前面。
const renameHere = computed(
  () => !!props.edit && props.edit.kind === 'rename' && samePath(props.edit.path, props.entry.path),
)
const createHere = computed(
  () => !!props.edit && props.edit.kind === 'create' && props.entry.isDir
    && samePath(props.edit.path, props.entry.path),
)

async function reload() {
  loading.value = true
  err.value = ''
  try {
    children.value = unwrap<TreeEntry[]>(await EditorListDir(props.entry.path, props.includeHidden)) ?? []
  } catch (e) {
    // 权限不足/目录被删：把这个节点标成空目录并留下原因，不让整棵树崩掉
    children.value = []
    err.value = getErrorMessage(e)
  } finally {
    loading.value = false
  }
}

async function expand() {
  if (expanded.value) return
  expanded.value = true
  dirs?.add(props.entry.path)
  if (children.value === null) await reload()
}

async function toggle() {
  if (!props.entry.isDir) {
    emit('open', props.entry.path)
    return
  }
  if (expanded.value) {
    expanded.value = false
    dirs?.remove(props.entry.path)
    return
  }
  await expand()
}

// 父目录被外部删掉 / 改名时，节点会连着整棵子树一起卸载；不注销的话 registry
// 里会攒着一堆死路径，之后每轮轮询都去 stat 一个不存在的目录。
onBeforeUnmount(() => dirs?.remove(props.entry.path))

function onChevron(e: MouseEvent) {
  e.stopPropagation()
  void toggle()
}

function onCtxMenu(e: MouseEvent) {
  e.preventDefault()
  e.stopPropagation()
  emit('ctx', { entry: props.entry, x: e.clientX, y: e.clientY })
}

// ---- 内联编辑 ----

function onEditSubmit(name: string) {
  const ed = props.edit
  if (!ed) return
  emit('edit-submit', { kind: ed.kind, path: ed.path, isDir: ed.isDir, name })
}

// 新建输入框出现在一个还没展开的目录里等于看不见，所以命中就先把它展开。
watch(createHere, (on) => {
  if (on) void expand()
}, { immediate: true })

// ---- 拖放 ----

function onDragStart(e: DragEvent) {
  if (!e.dataTransfer) return
  // 用 text/plain 而不是自定义 MIME：自定义类型在部分 WebView 里 drop 时读不到。
  e.dataTransfer.setData('text/plain', props.entry.path)
  e.dataTransfer.effectAllowed = 'move'
}

/** 只有目录能接；但无论文件还是目录都要拦住冒泡——
 * 否则从文件行上划过时事件会冒到 tree-body，整棵树变成「松手就落到根目录」。 */
function onDragOver(e: DragEvent) {
  e.stopPropagation()
  if (!props.entry.isDir || props.busy) return
  e.preventDefault()
  if (e.dataTransfer) e.dataTransfer.dropEffect = 'move'
  dropActive.value = true
}

/**
 * dragleave 会在「从行移到行内的图标上」时也触发一次，用 relatedTarget 判断
 * 是不是真的离开了这一行，否则高亮会闪。
 */
function onDragLeave(e: DragEvent) {
  const to = e.relatedTarget as Node | null
  if (to && rowEl.value?.contains(to)) return
  dropActive.value = false
}

function onDrop(e: DragEvent) {
  if (!props.entry.isDir) return
  e.preventDefault()
  e.stopPropagation()
  dropActive.value = false
  const from = e.dataTransfer?.getData('text/plain') || ''
  if (from) emit('drop-on', { from, toDir: props.entry.path })
}

/**
 * 定位：当前文件/目标目录在树里时把祖先逐层展开，并把那一行滚进可视区。
 * 不做「整棵树全部展开」——那是几万次 stat；只走 revealPath 这一条链。
 */
watch(
  () => props.revealPath,
  (p) => {
    if (!p || !props.entry.isDir) return
    if (isAncestorOfReveal.value) void expand()
    else if (samePath(props.entry.path, p)) {
      void expand().then(() => scrollIntoView())
    }
  },
  { immediate: true },
)

// 文件系统变动：已展开的节点重载自己这一层，折叠的节点保持 null（下次展开再取）。
watch(() => props.refreshToken, () => {
  if (props.entry.isDir && expanded.value) void reload()
})

// 隐藏文件开关翻转：已取到的列表作废，展开着的立刻重取，折叠的下次展开再取。
watch(() => props.includeHidden, () => {
  if (!props.entry.isDir) return
  children.value = null
  if (expanded.value) void reload()
})

watch(isActive, (on) => {
  if (on) void scrollIntoView()
}, { immediate: true })

/** 下一帧再滚：这一帧行高可能还没算出来（首次渲染时 getBoundingClientRect 全 0） */
function scrollIntoView() {
  return new Promise<void>((resolve) => {
    requestAnimationFrame(() => {
      rowEl.value?.scrollIntoView({ block: 'nearest' })
      resolve()
    })
  })
}
</script>

<template>
  <div class="tn">
    <div
      ref="rowEl"
      class="tn-row"
      :class="{ 'is-active': isActive, 'is-dir': entry.isDir, 'is-drop': dropActive }"
      :style="{ paddingLeft: 6 + depth * 13 + 'px' }"
      :title="entry.path"
      draggable="true"
      @click="toggle"
      @contextmenu="onCtxMenu"
      @dragstart="onDragStart"
      @dragover="onDragOver"
      @dragleave="onDragLeave"
      @drop="onDrop"
    >
      <span class="tn-twist" @click="onChevron">
        <Loader v-if="loading" :size="12" class="tn-spin" />
        <ChevronDown v-else-if="entry.isDir && expanded" :size="13" />
        <ChevronRight v-else-if="entry.isDir" :size="13" />
      </span>
      <!-- 目录用同一族的两档开合；文件按扩展名给彩色图标（见 utils/fileIcon） -->
      <FolderOpen v-if="entry.isDir && expanded" :size="15" class="tn-icon dir" />
      <Folder v-else-if="entry.isDir" :size="15" class="tn-icon dir" />
      <FileIcon v-else :name="entry.name" :size="16" class="tn-icon" />
      <EditorTreeInput
        v-if="renameHere"
        class="tn-edit"
        :seed="edit?.seed ?? ''"
        :is-dir="entry.isDir"
        :depth="0"
        inline
        @submit="onEditSubmit"
        @cancel="emit('edit-cancel')"
      />
      <span v-else class="tn-name">{{ entry.name }}</span>
    </div>

    <template v-if="entry.isDir && expanded">
      <div v-if="err" class="tn-err" :style="{ paddingLeft: 22 + depth * 13 + 'px' }">{{ err }}</div>
      <!-- 新建输入框排在子项最前面：与资源管理器一致，新建完的条目就在手边 -->
      <EditorTreeInput
        v-if="createHere"
        :seed="edit?.seed ?? ''"
        :is-dir="edit?.isDir ?? false"
        :depth="depth + 1"
        @submit="onEditSubmit"
        @cancel="emit('edit-cancel')"
      />
      <EditorTreeNode
        v-for="c in children ?? []"
        :key="c.path"
        :entry="c"
        :depth="depth + 1"
        :active-path="activePath"
        :reveal-path="revealPath"
        :refresh-token="refreshToken"
        :include-hidden="includeHidden"
        :edit="edit"
        :busy="busy"
        @open="(p) => emit('open', p)"
        @ctx="(p) => emit('ctx', p)"
        @edit-submit="(p) => emit('edit-submit', p)"
        @edit-cancel="emit('edit-cancel')"
        @drop-on="(p) => emit('drop-on', p)"
      />
    </template>
  </div>
</template>

<style scoped>
.tn-row {
  display: flex;
  align-items: center;
  gap: 5px;
  height: 23px;
  padding-right: 8px;
  color: var(--color-text-secondary);
  font-size: var(--text-sm);
  cursor: pointer;
  user-select: none;
  white-space: nowrap;
}

.tn-row:hover {
  background: var(--color-bg-hover);
  color: var(--color-text-primary);
}

/* 当前打开的文件：用强调色竖条 + 底色，比只改文字色更容易在长列表里扫到 */
.tn-row.is-active {
  background: var(--color-accent-bg);
  color: var(--color-accent-ink);
  box-shadow: inset 2px 0 0 var(--color-accent);
}

/* 拖拽悬停：整行描边 + 底色，明确「松手就落在这里」 */
.tn-row.is-drop {
  background: var(--color-accent-bg);
  box-shadow: inset 0 0 0 1px var(--color-accent);
}

.tn-twist {
  flex: none;
  width: 14px;
  height: 14px;
  display: inline-flex;
  align-items: center;
  justify-content: center;
}

.tn-icon {
  flex: none;
  opacity: 0.9;
}

.tn-icon.dir {
  color: var(--color-warning-ink);
}

.tn-name {
  overflow: hidden;
  text-overflow: ellipsis;
}

/* 行内改名：输入框顶替名字，占满剩余宽度并与文字左对齐（图标已经由行渲染过，
   所以这里的 depth 传 0，避免再缩进一次） */
.tn-edit {
  flex: 1;
  min-width: 0;
  height: 21px;
  padding-left: 0;
}

.tn-err {
  padding-right: 8px;
  font-size: var(--text-xs);
  color: var(--color-warning-ink);
  line-height: 1.5;
}

.tn-spin {
  animation: tn-spin 0.9s linear infinite;
}

@keyframes tn-spin {
  to { transform: rotate(360deg); }
}
</style>
