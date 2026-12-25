<script setup lang="ts">
/**
 * 文件树外壳：根选择 + 刷新 + 一层条目 + 文件管理动作。
 *
 * 根来自会话（打开文件时后端会把文件所在目录授权并记下来），所以这里只负责
 * 在多个根之间切换。目录选择要走系统对话框，见页面菜单里的「打开文件夹」。
 *
 * 文件管理（新建 / 改名 / 删除 / 拖动移动）在这里统一执行而不是全部冒泡给页面：
 * 内联输入框的错误处理要留在原处（名字冲突时用户改一个字就能过，关掉输入框
 * 让他重走一遍右键菜单是最烦的交互），所以树自己调后端，只把「变动了什么」
 * 告诉页面，由页面同步标签。
 */
import { computed, nextTick, onBeforeUnmount, onMounted, provide, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { Check, ChevronDown, Eye, EyeOff, Folder, Loader, RefreshCw, X } from '@lucide/vue'
import {
  EditorDelete, EditorListDir, EditorMkdir, EditorMove, EditorSave, EditorStat,
} from '../../../bindings/quickdock/services/editor/editorservice'
import { RevealInExplorer } from '../../../bindings/quickdock/services/system/systemservice'
import { unwrap } from '../../utils/api'
import { copyToClipboard } from '../../utils/clipboard'
import { defaultEolFor } from '../../utils/editorDefaults'
import { baseName, dirOf, normPath, pathCovers, samePath } from '../../utils/editorPath'
import { getErrorMessage } from '../../utils/error'
import { log } from '../../utils/logger'
import { useToast } from '../../composables/useToast'
import QdModal from '../QdModal.vue'
import EditorTreeInput from './EditorTreeInput.vue'
import EditorTreeNode from './EditorTreeNode.vue'
import type {
  MoveResult, TreeDrop, TreeEdit, TreeEditSubmit, TreeEntry, TreeMutation,
} from './editorTypes'
import { TREE_DIR_REGISTRY, type TreeDirRegistry } from './editorTreeWatch'

const props = defineProps<{
  root: string
  roots: string[]
  activePath: string
  /** 需要展开定位的路径（面包屑点目录 / 当前标签） */
  revealPath?: string
}>()
const emit = defineEmits<{
  (e: 'open', path: string): void
  (e: 'change-root', path: string): void
  /** 把一条从「打开过的目录」里划掉。列表归页面管（会话要一并存），这里只上报 */
  (e: 'forget-root', path: string): void
  (e: 'mutated', payload: TreeMutation): void
}>()

const { t } = useI18n()
const toast = useToast()

const entries = ref<TreeEntry[]>([])
const loading = ref(false)
const err = ref('')
const menuOpen = ref(false)
/** entry 为 null = 点在空白区，动作作用于当前根目录 */
const ctx = ref<{ entry: TreeEntry | null; x: number; y: number } | null>(null)
const ctxEl = ref<HTMLElement | null>(null)

/** 内联编辑（新建/改名）。同一时刻只会有一个 */
const edit = ref<TreeEdit | null>(null)
/** 待确认删除的条目 */
const pendingDelete = ref<TreeEntry | null>(null)
/** 正在跑一次后端文件操作：期间不接受新的拖放，也把输入框的重复提交挡掉 */
const busy = ref(false)
/** 每次文件系统变动后递增，让已展开的节点重载自己那一层 */
const refreshToken = ref(0)

/**
 * 已经展开的目录由节点自己登记（见 EditorTreeNode），轮询时只 stat 这些路径 + 根。
 * 全仓递归 scandir 在大型仓库里是几万次 stat，而用户真正看得到的只有展开的几层。
 */
const expandedDirs = new Set<string>()
const treeDirRegistry: TreeDirRegistry = {
  add: (p) => expandedDirs.add(p),
  remove: (p) => expandedDirs.delete(p),
  paths: () => [...expandedDirs],
}
provide(TREE_DIR_REGISTRY, treeDirRegistry)

/**
 * 显示隐藏文件。存 localStorage 而不是走设置表：这是「这个窗口这一次看着方便」
 * 的偏好，和主题、字号同级，没必要进 app_state 再走一遍白名单。
 */
const HIDDEN_KEY = 'qd-editor-hidden'
const includeHidden = ref(readHiddenPref())

function readHiddenPref(): boolean {
  try {
    return localStorage.getItem(HIDDEN_KEY) === '1'
  } catch {
    return false
  }
}

const rootName = computed(() => baseName(props.root) || props.root)
/** 新建输入框挂在顶层（root 本身）时由本组件渲染，挂在子目录时由对应 TreeNode 渲染 */
const createAtRoot = computed(
  () => !!edit.value && edit.value.kind === 'create' && samePath(edit.value.path, props.root),
)

async function reload() {
  if (!props.root) {
    entries.value = []
    return
  }
  loading.value = true
  err.value = ''
  try {
    entries.value = unwrap<TreeEntry[]>(await EditorListDir(props.root, includeHidden.value)) ?? []
  } catch (e) {
    entries.value = []
    err.value = getErrorMessage(e)
  } finally {
    loading.value = false
  }
}

/** 变动之后：重载顶层 + 让所有已展开的子节点重载自己那一层 */
async function afterMutate() {
  treeSignatures.clear()
  await reload()
  refreshToken.value++
}

/**
 * 磁盘变化自动刷新。
 *
 * 不引入 fsnotify：Windows 上句柄数有上限、网络盘会静默失效、重命名要自己拼成
 * 「删除+新建」三件事，而这里要的只是「几秒内跟上外部改动」。项目里脚本监听
 * 走的是同一套 stat 轮询（见 services/script/watch.go 的注释），保持口径一致。
 *
 * 两段式：先批量 stat 目录 mtime，没变的沿用旧签名；mtime 变的才重拉该层清单
 * （签名用一层条目的 path/isDir/size/mtime 拼成）。「同一秒里等长改写」这类极端
 * 情况由每 5 轮一次的全量清单兜底，保存时的摘要校验仍是最后一道防线。
 */
const TREE_WATCH_INTERVAL = 4000
const treeSignatures = new Map<string, string>()
// 两段式探测：绝大多数轮次只做一次批量 stat（1 次 IPC、N 次 syscall），
// 目录 mtime 没变的沿用旧签名、不再逐个拉清单（每层清单 = readdir + 每条 stat）。
// 目录 mtime 不随文件内容变化，所以每 FULL_SWEEP_EVERY 轮强制全量清单兜底 size 变化；
// stat 精度也是秒级，「同一秒内两次外部改动」由下一次全量清单收敛。
const FULL_SWEEP_EVERY = 5
const dirMtimes = new Map<string, string>()
let fullSweepCounter = 0
let treeWatchTimer = 0
let watchBusy = false
let watchSeq = 0

function dirSignature(list: TreeEntry[]): string {
  return list
    .map((e) => `${e.path}\u0000${e.isDir ? 1 : 0}\u0000${e.size}\u0000${e.modTime}`)
    .join('\u0001')
}

async function detectDiskChanges() {
  if (!props.root || document.hidden || watchBusy) return
  // 正在内联编辑 / 拖放 / 开着菜单时不动树：这时刷新会把输入框或菜单冲掉
  if (edit.value || busy.value || ctx.value || menuOpen.value || rootDropActive.value) return
  const seq = ++watchSeq
  const paths = [props.root, ...treeDirRegistry.paths().filter((p) => pathCovers(props.root, p))]
  watchBusy = true
  fullSweepCounter++
  const fullSweep = fullSweepCounter >= FULL_SWEEP_EVERY
  if (fullSweep) fullSweepCounter = 0
  try {
    // 快层：批量 stat 判哪些目录需要重新拉清单。stat 没回 / 报错的目录（被删、
    // 权限变化）也进清单层，否则这类变化永远发现不了。
    const needList = new Set<string>()
    if (!fullSweep) {
      try {
        const stats = unwrap<Array<{ path: string; modTime: string }>>(
          await EditorStat(paths.map((p) => ({ path: p, modTime: '', size: 0 }))),
        ) ?? []
        for (const st of stats) {
          if (st.modTime !== dirMtimes.get(st.path)) needList.add(st.path)
          dirMtimes.set(st.path, st.modTime)
        }
        for (const p of paths) if (!stats.some((s) => s.path === p)) needList.add(p)
      } catch {
        paths.forEach((p) => needList.add(p))
      }
    } else {
      paths.forEach((p) => needList.add(p))
    }

    const next = new Map<string, string>()
    await Promise.all(paths.map(async (p) => {
      if (!needList.has(p) && treeSignatures.has(p)) {
        // 快层判定没变：沿用旧签名，省掉整层清单的 readdir + 逐条 stat
        next.set(p, treeSignatures.get(p)!)
        return
      }
      let sig: string
      try {
        sig = dirSignature(unwrap<TreeEntry[]>(await EditorListDir(p, includeHidden.value)) ?? [])
      } catch (e) {
        // 目录被外部删掉 / 权限临时变了也算「磁盘变了」，让上层刷新把它摘掉
        sig = 'ERR:' + getErrorMessage(e)
      }
      next.set(p, sig)
    }))
    // 切根 / 清空期间挂着的旧请求不许回填，否则会把新根的签名写成旧目录的
    if (seq !== watchSeq) return
    let changed = false
    for (const [p, sig] of next) {
      if (treeSignatures.has(p) && treeSignatures.get(p) !== sig) changed = true
    }
    // 新展开的目录只建基线（展开那一刻节点自己已经取过一层）；折叠/消失的目录
    // 忘掉自己的那份即可，不能整个清空——那会让其它目录白丢一轮基线。
    for (const p of treeSignatures.keys()) {
      if (!next.has(p)) treeSignatures.delete(p)
    }
    for (const [p, sig] of next) treeSignatures.set(p, sig)
    if (!changed) return
    await reload()
    refreshToken.value++
  } finally {
    watchBusy = false
  }
}

function startTreeWatch() {
  window.clearInterval(treeWatchTimer)
  treeWatchTimer = window.setInterval(() => void detectDiskChanges(), TREE_WATCH_INTERVAL)
}

function pick(r: string) {
  menuOpen.value = false
  if (r !== props.root) emit('change-root', r)
}

/**
 * 从列表里移除一条。菜单不关：清理时通常要连划好几条，
 * 每划一条都得重新点开下拉就太笨了。
 */
function forget(r: string) {
  emit('forget-root', r)
}

watch(() => props.root, () => {
  entries.value = []
  edit.value = null
  treeSignatures.clear()
  watchSeq++
  void reload()
}, { immediate: true })

// ---- 右键菜单：位置跟着鼠标，贴边时向内收，避免菜单跑出窗口 ----
async function openCtx(payload: { entry: TreeEntry | null; x: number; y: number }) {
  ctx.value = payload
  menuOpen.value = false
  // 菜单尺寸要等渲染完才知道，先按估宽收一下，渲染后再精确 clamp 一次
  await nextTick()
  const el = ctxEl.value
  if (!el || !ctx.value) return
  const w = el.offsetWidth
  const h = el.offsetHeight
  const maxX = window.innerWidth - w - 8
  const maxY = window.innerHeight - h - 8
  ctx.value = {
    entry: ctx.value.entry,
    x: Math.min(ctx.value.x, Math.max(8, maxX)),
    y: Math.min(ctx.value.y, Math.max(8, maxY)),
  }
}

/** 空白区的右键：动作落在当前根目录上（资源管理器的同款语义） */
function onBlankCtx(e: MouseEvent) {
  if (!props.root) return
  void openCtx({ entry: null, x: e.clientX, y: e.clientY })
}

function closeCtx() {
  ctx.value = null
}

function ctxOpen() {
  const e = ctx.value?.entry
  closeCtx()
  if (!e) return
  if (e.isDir) emit('change-root', e.path)
  else emit('open', e.path)
}

async function ctxReveal() {
  const e = ctx.value?.entry
  closeCtx()
  if (!e) return
  try {
    unwrap(await RevealInExplorer(e.path))
  } catch (e2) {
    toast.error(getErrorMessage(e2))
  }
}

async function ctxCopy() {
  const e = ctx.value?.entry
  closeCtx()
  if (!e) return
  const ok = await copyToClipboard(e.path)
  if (!ok) {
    log.warn('EditorTree', 'copy path failed')
    toast.error(t('copyFailed'))
    return
  }
  toast.success(t('copied'))
}

function toggleHidden() {
  closeCtx()
  menuOpen.value = false
  includeHidden.value = !includeHidden.value
  try {
    localStorage.setItem(HIDDEN_KEY, includeHidden.value ? '1' : '0')
  } catch {
    // 隐私模式下写不进去：开关本次会话内仍然生效，不为此报错
  }
  treeSignatures.clear()
  void reload()
}

// ---- 文件管理 ----

function joinPath(dir: string, name: string): string {
  const d = normPath(dir)
  return d.endsWith('/') ? d + name : `${d}/${name}`
}

function startCreate(dir: string, isDir: boolean) {
  closeCtx()
  // 从根下拉菜单点进来的也要关掉那个菜单，否则输入框会开在菜单底下
  menuOpen.value = false
  edit.value = { kind: 'create', path: dir, isDir, seed: '' }
}

/** 顶层（root 下）的新建：输入框由本组件渲染，TreeNode 的那条路走 onEditSubmit 本身 */
function onCreateAtRoot(name: string) {
  onEditSubmit({ kind: 'create', path: props.root, isDir: edit.value?.isDir ?? false, name })
}

function startRename(entry: { path: string; name: string; isDir: boolean }) {
  closeCtx()
  menuOpen.value = false
  edit.value = { kind: 'rename', path: entry.path, isDir: entry.isDir, seed: entry.name }
}

/**
 * F2 重命名。
 *
 * 目标是「当前打开的标签」而不是「最后一个点过的树行」：树没有选中态，
 * 引入一套选中态只为一个快捷键不值，而当前标签本来就等于「我正在看这个文件」。
 *
 * 只在输入框里让路：**不能**把「焦点在 CodeMirror 正文」也算进去——点开文件后
 * 焦点就在正文上，而那正是最想按 F2 的时候（CodeMirror 没有绑 F2，不冲突）。
 * 早先那版因为加了这条排除，「F2 改名」实际上永远不触发。
 */
function onGlobalKeydown(e: KeyboardEvent) {
  if (e.key !== 'F2' || e.ctrlKey || e.metaKey || e.altKey || e.shiftKey) return
  if (edit.value || !props.activePath) return
  const el = document.activeElement as HTMLElement | null
  if (el && /^(INPUT|TEXTAREA|SELECT)$/.test(el.tagName)) return
  e.preventDefault()
  // 标签所在的目录可能已经不在当前树根里（用户手动切到了别的目录看别的项目）。
  // 这时只设 edit 是没有一行能渲染输入框的，看上去就是「按了 F2 没反应」，
  // 所以先把根切回这个文件所在的目录。
  if (!pathCovers(props.root, props.activePath)) emit('change-root', dirOf(props.activePath))
  startRename({
    path: props.activePath,
    name: baseName(props.activePath),
    isDir: false,
  })
}

onMounted(() => {
  window.addEventListener('keydown', onGlobalKeydown)
  startTreeWatch()
})
onBeforeUnmount(() => {
  window.removeEventListener('keydown', onGlobalKeydown)
  window.clearInterval(treeWatchTimer)
})

/**
 * 提交一次内联编辑。
 *
 * 失败时不关输入框：绝大多数失败是「已存在同名」，用户改一个字就能过；
 * 而关掉输入框、让他重新右键点一遍「重命名」，是这类交互里最招人烦的一种。
 */
async function onEditSubmit(p: TreeEditSubmit) {
  if (!p.name) {
    edit.value = null
    return
  }
  const dir = p.kind === 'create' ? p.path : dirOf(p.path)
  const target = joinPath(dir, p.name)
  // 这里必须用字面比较而不是 samePath：Windows 上它把大小写折叠掉，
  // 「a.txt 改成 A.txt」会被判成「没改」，用户点了确认却什么都没发生。
  if (p.kind === 'rename' && normPath(target) === normPath(p.path)) {
    edit.value = null
    return
  }
  busy.value = true
  try {
    if (p.kind === 'create') {
      if (p.isDir) {
        unwrap(await EditorMkdir(target))
        toast.success(t('editorDirCreated'))
      } else {
        // 空文件走后端写盘：编码/EOL 归一、原子写、授权校验都在那条路径上，
        // 在前面自己拼一个前端写文件等于开第二套实现。
        unwrap(await EditorSave(target, '', '', 'utf-8', defaultEolFor(p.name)))
        toast.success(t('editorFileCreated'))
      }
    } else {
      const r = unwrap<MoveResult>(await EditorMove(p.path, target))
      if (r) emit('mutated', { from: r.from, to: r.to })
      toast.success(t('editorRenamed'))
    }
    edit.value = null
    await afterMutate()
  } catch (e) {
    toast.error(getErrorMessage(e))
  } finally {
    busy.value = false
  }
}

function askDelete(entry: TreeEntry) {
  closeCtx()
  pendingDelete.value = entry
}

async function confirmDelete() {
  const entry = pendingDelete.value
  if (!entry || busy.value) return
  busy.value = true
  try {
    unwrap(await EditorDelete(entry.path))
    pendingDelete.value = null
    // 先让页面关掉对应标签，再刷新树：反过来会看到树里已经没了、标签还开着
    // 一个已经不存在的路径，中间那一眼很像 bug。
    emit('mutated', { deleted: entry.path })
    await afterMutate()
    toast.success(t('editorDeleted'))
  } catch (e) {
    toast.error(getErrorMessage(e))
  } finally {
    busy.value = false
  }
}

// ---- 拖放 ----

const rootDropActive = ref(false)

async function onDropOn(p: TreeDrop) {
  if (busy.value || samePath(p.from, p.toDir)) return
  // 拖到自己所在的目录 = 什么都没做，静默忽略（否则会撞「目标已存在」）
  if (samePath(dirOf(p.from), p.toDir)) return
  busy.value = true
  try {
    const target = joinPath(p.toDir, baseName(p.from))
    const r = unwrap<MoveResult>(await EditorMove(p.from, target))
    if (r) emit('mutated', { from: r.from, to: r.to })
    toast.success(t('editorMoved'))
    await afterMutate()
  } catch (e) {
    toast.error(getErrorMessage(e))
  } finally {
    busy.value = false
  }
}

function onRootDragOver(e: DragEvent) {
  if (!props.root || busy.value) return
  e.preventDefault()
  if (e.dataTransfer) e.dataTransfer.dropEffect = 'move'
  rootDropActive.value = true
}

/**
 * dragleave 在「从空白移到行上」时也会触发一次；不判断 relatedTarget 就会
 * 一边亮一边灭地闪。真的拖出树区域（relatedTarget 不在 body 里）才关掉。
 */
function onRootDragLeave(e: DragEvent) {
  const to = e.relatedTarget as Node | null
  if (to && (e.currentTarget as HTMLElement | null)?.contains(to)) return
  rootDropActive.value = false
}

function onRootDrop(e: DragEvent) {
  e.preventDefault()
  rootDropActive.value = false
  const from = e.dataTransfer?.getData('text/plain') || ''
  if (from) void onDropOn({ from, toDir: props.root })
}
</script>

<template>
  <div class="tree">
    <div class="tree-head">
      <button type="button" class="tree-root" :title="root" @click="menuOpen = !menuOpen">
        <Folder :size="13" class="tree-root-icon" />
        <span class="tree-root-name">{{ rootName }}</span>
        <ChevronDown v-if="roots.length > 1 || menuOpen" :size="12" class="tree-root-chev" />
      </button>
      <button type="button" class="tree-btn" :title="t('editorTreeRefresh')" @click="reload">
        <RefreshCw :size="13" />
      </button>
      <!-- 常显的隐藏文件开关：之前只在根下拉菜单里，等于没人找得到（用户报「. 开头的文件看不到」） -->
      <button
        type="button"
        class="tree-btn"
        :class="{ 'is-on': includeHidden }"
        :title="t('editorShowHidden')"
        :aria-pressed="includeHidden"
        @click="toggleHidden"
      >
        <Eye v-if="includeHidden" :size="13" />
        <EyeOff v-else :size="13" />
      </button>

      <!-- 根下拉：用一层透明遮罩接住外部点击，省掉 document 级监听 -->
      <div v-if="menuOpen" class="tree-backdrop" @click="menuOpen = false"></div>
      <div v-if="menuOpen" class="tree-menu">
        <!-- 打开过的目录：点名字切过去，右侧 × 只把这条从列表里划掉 -->
        <div
          v-for="r in roots"
          :key="r"
          class="tree-mrow"
          :class="{ 'is-on': samePath(r, root) }"
        >
          <button
            type="button"
            class="tree-mi tree-mname"
            :title="r"
            @click="pick(r)"
          >
            {{ baseName(r) }}
          </button>
          <button
            v-if="roots.length > 1"
            type="button"
            class="tree-mx"
            :title="t('editorRootForgetHint')"
            :aria-label="t('editorRootForget')"
            @click.stop="forget(r)"
          >
            <X :size="11" />
          </button>
        </div>
        <div class="tree-sep"></div>
        <button type="button" class="tree-mi" @click="startCreate(root, false)">
          {{ t('editorNewFile') }}
        </button>
        <button type="button" class="tree-mi" @click="startCreate(root, true)">
          {{ t('editorNewFolder') }}
        </button>
        <button type="button" class="tree-mi" :class="{ 'is-on': includeHidden }" @click="toggleHidden">
          <Check v-if="includeHidden" :size="12" class="tree-mi-check" />
          {{ t('editorShowHidden') }}
        </button>
      </div>
    </div>

    <div
      class="tree-body"
      :class="{ 'is-drop': rootDropActive }"
      @contextmenu.prevent="onBlankCtx"
      @dragover="onRootDragOver"
      @dragleave="onRootDragLeave"
      @drop="onRootDrop"
    >
      <div v-if="loading && !entries.length" class="tree-state"><Loader :size="14" class="tree-spin" /></div>
      <div v-else-if="err" class="tree-state tree-err">{{ err }}</div>
      <div v-else-if="!entries.length && !createAtRoot" class="tree-state">{{ t('editorTreeEmpty') }}</div>
      <template v-else>
        <!-- 在根目录新建：输入框排在第一条之前，和资源管理器一致 -->
        <EditorTreeInput
          v-if="createAtRoot"
          :seed="edit?.seed ?? ''"
          :is-dir="edit?.isDir ?? false"
          :depth="0"
          @submit="onCreateAtRoot"
          @cancel="edit = null"
        />
        <EditorTreeNode
          v-for="e in entries"
          :key="e.path"
          :entry="e"
          :depth="0"
          :active-path="activePath"
          :reveal-path="revealPath"
          :refresh-token="refreshToken"
          :include-hidden="includeHidden"
          :edit="edit"
          :busy="busy"
          @open="(p) => emit('open', p)"
          @ctx="openCtx"
          @edit-submit="onEditSubmit"
          @edit-cancel="edit = null"
          @drop-on="onDropOn"
        />
      </template>
    </div>

    <!-- 右键菜单：条目 / 空白区共用一套外壳，条目才有的动作用 v-if 关掉 -->
    <div v-if="ctx" class="tree-backdrop" @click="closeCtx" @contextmenu.prevent="closeCtx"></div>
    <div
      v-if="ctx"
      ref="ctxEl"
      class="tree-menu tree-ctx"
      :style="{ left: ctx.x + 'px', top: ctx.y + 'px' }"
    >
      <template v-if="ctx.entry">
        <button type="button" class="tree-mi" @click="ctxOpen">
          {{ ctx.entry.isDir ? t('editorCtxSetRoot') : t('open') }}
        </button>
        <template v-if="ctx.entry.isDir">
          <button type="button" class="tree-mi" @click="startCreate(ctx.entry.path, false)">
            {{ t('editorNewFile') }}
          </button>
          <button type="button" class="tree-mi" @click="startCreate(ctx.entry.path, true)">
            {{ t('editorNewFolder') }}
          </button>
        </template>
        <button type="button" class="tree-mi" @click="startRename(ctx.entry)">
          {{ t('editorRename') }}
        </button>
        <button type="button" class="tree-mi tree-mi-danger" @click="askDelete(ctx.entry)">
          {{ t('editorDelete') }}
        </button>
        <div class="tree-sep"></div>
        <button type="button" class="tree-mi" @click="ctxReveal">{{ t('openInExplorer') }}</button>
        <button type="button" class="tree-mi" @click="ctxCopy">{{ t('copyPath') }}</button>
      </template>
      <template v-else>
        <button type="button" class="tree-mi" @click="startCreate(root, false)">
          {{ t('editorNewFile') }}
        </button>
        <button type="button" class="tree-mi" @click="startCreate(root, true)">
          {{ t('editorNewFolder') }}
        </button>
      </template>
    </div>

    <!-- 删除确认：动作走回收站，所以文案要说明白「还能找回」，否则用户会因为
         不确定而根本不敢用删除 -->
    <QdModal
      v-if="pendingDelete"
      :model-value="true"
      :title="t('editorDeleteTitle')"
      @update:model-value="pendingDelete = null"
    >
      <p class="tree-modal-text">
        {{ pendingDelete.isDir
          ? t('editorDeleteDirBody', { name: pendingDelete.name })
          : t('editorDeleteBody', { name: pendingDelete.name }) }}
      </p>
      <template #footer>
        <button class="qd-btn qd-btn-sm" type="button" @click="pendingDelete = null">{{ t('cancel') }}</button>
        <button class="qd-btn qd-btn-sm qd-btn-danger" type="button" @click="confirmDelete">
          {{ t('editorDelete') }}
        </button>
      </template>
    </QdModal>
  </div>
</template>

<style scoped>
.tree {
  display: flex;
  flex-direction: column;
  min-height: 0;
  height: 100%;
}

.tree-head {
  position: relative;
  flex: none;
  display: flex;
  align-items: center;
  gap: 4px;
  height: 30px;
  padding: 0 6px 0 8px;
  border-bottom: 1px solid var(--color-border-light);
}

.tree-root {
  flex: 1;
  min-width: 0;
  display: inline-flex;
  align-items: center;
  gap: 5px;
  height: 22px;
  padding: 0 4px;
  border: none;
  border-radius: var(--radius-sm);
  background: transparent;
  color: var(--color-text-secondary);
  font-family: inherit;
  font-size: var(--text-xs);
  font-weight: 600;
  letter-spacing: 0.02em;
  text-align: left;
  cursor: pointer;
}

.tree-root:hover {
  background: var(--color-bg-hover);
  color: var(--color-text-primary);
}

.tree-root-icon {
  flex: none;
  color: var(--color-warning-ink);
}

.tree-root-name {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.tree-root-chev {
  flex: none;
  opacity: 0.7;
}

.tree-btn {
  flex: none;
  width: 22px;
  height: 22px;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  border: none;
  border-radius: var(--radius-sm);
  background: transparent;
  color: var(--color-text-muted);
  cursor: pointer;
}

.tree-btn:hover {
  background: var(--color-bg-hover);
  color: var(--color-text-primary);
}

/* 隐藏文件开关打开时常亮：否则「开着」和「关着」长得一样，用户会以为点了没反应 */
.tree-btn.is-on {
  color: var(--color-accent-ink);
}

.tree-backdrop {
  position: fixed;
  inset: 0;
  z-index: 30;
}

.tree-menu {
  position: absolute;
  top: 28px;
  left: 8px;
  z-index: 31;
  min-width: 180px;
  max-width: 420px;
  padding: 4px;
  background: var(--color-popover-bg);
  /* popover-bg 是 88% 半透明，不加背景模糊会透出树里的文件名（与编辑菜单同处理） */
  backdrop-filter: blur(12px);
  border: 1px solid var(--color-border);
  border-radius: var(--radius-sm);
  box-shadow: var(--shadow-md);
}

/* 右键菜单：位置由行内 left/top 给（fixed 到鼠标点），层级要压住侧栏里的浮层 */
.tree-ctx {
  position: fixed;
  top: auto;
  left: auto;
  z-index: var(--z-dropdown);
  min-width: 200px;
  max-width: 320px;
}

.tree-mi {
  display: flex;
  align-items: center;
  gap: 4px;
  width: 100%;
  padding: 5px 8px;
  border: none;
  border-radius: var(--radius-sm);
  background: transparent;
  color: var(--color-text-secondary);
  font-family: inherit;
  font-size: var(--text-sm);
  text-align: left;
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
  cursor: pointer;
}

.tree-mi:hover {
  background: var(--color-bg-hover);
  color: var(--color-text-primary);
}

.tree-mi.is-on {
  color: var(--color-accent-ink);
  background: var(--color-accent-bg);
}

/* 目录行 = 名字按钮 + 右侧 ×。底色挂在这一行上，两个按钮自身透明，
   否则鼠标落在 × 上时只有半个条目亮着。 */
.tree-mrow {
  display: flex;
  align-items: center;
  border-radius: var(--radius-sm);
}

.tree-mrow:hover {
  background: var(--color-bg-hover);
}

.tree-mrow.is-on {
  background: var(--color-accent-bg);
}

.tree-mrow.is-on .tree-mname {
  color: var(--color-accent-ink);
}

.tree-mname {
  flex: 1;
  min-width: 0;
  width: auto;
  padding-right: 2px;
}

.tree-mname:hover {
  background: transparent;
}

/* × 常显但压低：藏到 hover 才出现的话，没人知道这里能移除 */
.tree-mx {
  flex: none;
  display: flex;
  align-items: center;
  justify-content: center;
  width: 18px;
  height: 18px;
  margin-right: 4px;
  padding: 0;
  border: none;
  border-radius: var(--radius-sm);
  background: transparent;
  color: var(--color-text-muted);
  cursor: pointer;
}

.tree-mx:hover {
  background: var(--color-danger-bg);
  color: var(--color-danger-ink);
}

.tree-mi-check {
  flex: none;
}

/* 删除用警示色：它和上面一串「打开/新建/改名」的动作性质不同，靠颜色分开，
   避免手快点到下一条上。文字用 -ink 档：浅色主题下纯 danger 红在白底上偏淡 */
.tree-mi-danger {
  color: var(--color-danger-ink);
}

.tree-mi-danger:hover {
  background: var(--color-danger-bg);
  color: var(--color-danger-ink);
}

.tree-sep {
  height: 1px;
  margin: 4px 6px;
  background: var(--color-border-light);
}

.tree-body {
  flex: 1;
  min-height: 0;
  overflow: auto;
  padding: 4px 0 10px;
}

/* 拖到空白区 = 移到根目录：整块描边，和行上的落点高亮区分开 */
.tree-body.is-drop {
  box-shadow: inset 0 0 0 1px var(--color-accent);
}

.tree-state {
  display: flex;
  align-items: center;
  justify-content: center;
  gap: 6px;
  padding: 14px 10px;
  color: var(--color-text-muted);
  font-size: var(--text-xs);
  text-align: center;
  line-height: 1.6;
}

.tree-err {
  color: var(--color-warning-ink);
}

.tree-modal-text {
  margin: 0;
  color: var(--color-text-secondary);
  font-size: var(--text-sm);
  line-height: 1.7;
  word-break: break-all;
}

.tree-spin {
  animation: tree-spin 0.9s linear infinite;
}

@keyframes tree-spin {
  to { transform: rotate(360deg); }
}
</style>
