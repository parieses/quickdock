<script setup lang="ts">
/**
 * 编辑器底部终端面板：标签栏 + 工具栏 + 1~2 个左右并排的本地终端。
 *
 * 为什么自己管标签和分屏，而不是用 SshPage 那套：本地终端的生命周期跟
 * 「编辑器项目根目录」绑定（切项目要重开），且与 SSH 的会话池/回放完全无关；
 * 复用只会把两套语义揉进一个组件。这里每个可见窗格一个 LocalTerminal 实例，
 * 后端按 sessionId 分发事件（terminal:data / terminal:exit），多实例不串台。
 *
 * 保活策略：与侧栏终端一致——窗格首次出现才挂载（v-if），之后隐藏走 v-show，
 * 切标签/收起面板都不杀 shell。关闭标签/窗格才真正卸载（LocalTerminal 的
 * onBeforeUnmount 会 CloseSession）。
 *
 * 高度与分屏比例存 localStorage：面板是工作台常驻区，用户调过的尺寸下次
 * 打开应还原，不该每次都回到默认值。
 */
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { Columns2, Plus, X, ChevronDown } from '@lucide/vue'
import LocalTerminal from './LocalTerminal.vue'

const props = defineProps<{
  /** 编辑器项目根目录：新建/拆分的 shell 都在这里启动 */
  root: string
  /** 面板是否可见（由 EditorPage 的终端开关控制） */
  visible: boolean
}>()

const emit = defineEmits<{
  (e: 'close'): void
}>()

const { t } = useI18n()

const H_KEY = 'qd-editor-term-height'
const SPLIT_KEY = 'qd-editor-term-split'

interface Pane {
  key: number
  /** 启动目录快照：拆分时新窗格继承当前窗格的 cwd */
  cwd: string
}
interface Tab {
  key: number
  label: string
  panes: Pane[]
}

function readNum(key: string, fallback: number): number {
  const n = Number(localStorage.getItem(key))
  return Number.isFinite(n) && n > 0 ? n : fallback
}

const height = ref(readNum(H_KEY, 220))
/** 左窗格占比（0.2~0.8）；只有一个窗格时忽略 */
const splitRatio = ref(readNum(SPLIT_KEY, 0.5))

let seq = 0
const tabs = ref<Tab[]>([])
const activeTab = ref(0)
const activePane = ref(0)

/** 面板首次打开且没有任何标签时，建一个默认终端 */
function ensureFirst() {
  if (tabs.value.length) return
  tabs.value = [{ key: ++seq, label: '1', panes: [{ key: ++seq, cwd: props.root }] }]
  activeTab.value = 0
  activePane.value = 0
}

// 面板一挂载就建第一个标签：它是工作台的常驻区，打开就该有一个可用终端，
// 不该等用户再点一次「新建」。之后 newTab 才是纯追加。
onMounted(() => ensureFirst())

const curTab = computed(() => tabs.value[activeTab.value] ?? null)

function pickTab(i: number) {
  activeTab.value = i
  activePane.value = 0
}

function newTab() {
  tabs.value.push({ key: ++seq, label: String(tabs.value.length + 1), panes: [{ key: ++seq, cwd: props.root }] })
  activeTab.value = tabs.value.length - 1
  activePane.value = 0
}

/** 把当前标签拆成左右两个：新窗格继承当前窗格的工作目录 */
function splitPane() {
  const tab = curTab.value
  if (!tab || tab.panes.length >= 2) return
  const src = tab.panes[activePane.value] ?? tab.panes[0]
  tab.panes.push({ key: ++seq, cwd: src?.cwd || props.root })
  activePane.value = tab.panes.length - 1
  splitRatio.value = 0.5
  localStorage.setItem(SPLIT_KEY, String(splitRatio.value))
}

/** 关闭一个窗格；标签的最后一个窗格关掉则连标签一起移除 */
function closePane(tabIdx: number, paneIdx: number) {
  const tab = tabs.value[tabIdx]
  if (!tab) return
  tab.panes.splice(paneIdx, 1)
  if (!tab.panes.length) {
    tabs.value.splice(tabIdx, 1)
    if (!tabs.value.length) {
      emit('close')
      return
    }
    activeTab.value = Math.min(activeTab.value, tabs.value.length - 1)
  }
  activePane.value = 0
}

/** 关闭所有标签：清空即卸载全部 LocalTerminal，面板随之关闭 */
function closeAll() {
  tabs.value = []
  emit('close')
}

// —— 顶边拖拽调高度 ——
let dragStartY = 0
let dragStartH = 0
let draggingH = false

function onHeightDown(e: PointerEvent) {
  draggingH = true
  dragStartY = e.clientY
  dragStartH = height.value
  window.addEventListener('pointermove', onHeightMove)
  window.addEventListener('pointerup', onHeightUp)
  e.preventDefault()
}
function onHeightMove(e: PointerEvent) {
  if (!draggingH) return
  // 往上拖 = 变高，所以取负号
  const next = dragStartH - (e.clientY - dragStartY)
  height.value = Math.max(120, Math.min(window.innerHeight * 0.6, next))
}
function onHeightUp() {
  if (!draggingH) return
  draggingH = false
  window.removeEventListener('pointermove', onHeightMove)
  window.removeEventListener('pointerup', onHeightUp)
  localStorage.setItem(H_KEY, String(Math.round(height.value)))
}

// —— 中间分隔条拖拽调分屏比例 ——
let dragSplit = false
let splitStartX = 0
let splitStartRatio = 0
let splitWidth = 0

function onSplitDown(e: PointerEvent) {
  const host = (e.currentTarget as HTMLElement).parentElement
  if (!host) return
  splitWidth = host.clientWidth
  dragSplit = true
  splitStartX = e.clientX
  splitStartRatio = splitRatio.value
  window.addEventListener('pointermove', onSplitMove)
  window.addEventListener('pointerup', onSplitUp)
  e.preventDefault()
}
function onSplitMove(e: PointerEvent) {
  if (!dragSplit || !splitWidth) return
  const next = splitStartRatio + (e.clientX - splitStartX) / splitWidth
  splitRatio.value = Math.max(0.2, Math.min(0.8, next))
}
function onSplitUp() {
  if (!dragSplit) return
  dragSplit = false
  window.removeEventListener('pointermove', onSplitMove)
  window.removeEventListener('pointerup', onSplitUp)
  localStorage.setItem(SPLIT_KEY, String(splitRatio.value))
}

onBeforeUnmount(() => {
  window.removeEventListener('pointermove', onHeightMove)
  window.removeEventListener('pointerup', onHeightUp)
  window.removeEventListener('pointermove', onSplitMove)
  window.removeEventListener('pointerup', onSplitUp)
})

defineExpose({ newTab, splitPane, closeAll, hasTabs: () => tabs.value.length > 0 })
</script>

<template>
  <div v-show="visible" class="etp" :style="{ height: height + 'px' }">
    <!-- 顶边拖拽条：高度 6px，命中区放大到 10px 便于抓住 -->
    <div
      class="etp-resize"
      :title="t('editorTerminalDragResize')"
      @pointerdown="onHeightDown"
    ></div>

    <div class="etp-bar">
      <div class="etp-tabs">
        <button
          v-for="(tab, i) in tabs"
          :key="tab.key"
          type="button"
          class="etp-tab"
          :class="{ 'is-on': i === activeTab }"
          @click="pickTab(i)"
        >{{ t('editorTerminalTitle') }} {{ tab.label }}</button>
      </div>
      <div class="etp-tools">
        <button type="button" class="etp-tool" :title="t('editorTerminalNew')" @click="newTab">
          <Plus :size="14" />
        </button>
        <button
          type="button"
          class="etp-tool"
          :class="{ 'is-on': (curTab?.panes.length ?? 0) > 1 }"
          :disabled="(curTab?.panes.length ?? 0) >= 2"
          :title="t('editorTerminalSplit')"
          @click="splitPane"
        >
          <Columns2 :size="14" />
        </button>
        <button type="button" class="etp-tool" :title="t('editorTerminalCloseAll')" @click="closeAll">
          <X :size="14" />
        </button>
        <button type="button" class="etp-tool" :title="t('editorTerminalCollapse')" @click="emit('close')">
          <ChevronDown :size="14" />
        </button>
      </div>
    </div>

    <div class="etp-body">
      <!-- 所有标签的全部窗格都挂载、靠 v-show 切显隐：切标签不卸载 LocalTerminal，
           shell 会话与回滚缓冲都保活。只有 active 的窗格抢焦点。 -->
      <div
        v-for="(tab, ti) in tabs"
        :key="tab.key"
        v-show="ti === activeTab"
        class="etp-tabbody"
        :class="{ 'is-split': tab.panes.length > 1 }"
      >
        <template v-for="(pane, i) in tab.panes" :key="pane.key">
          <div
            v-if="i > 0"
            class="etp-splitter"
            @pointerdown="onSplitDown"
          ></div>
          <div
            class="etp-pane"
            :style="tab.panes.length > 1 ? { flexBasis: (i === 0 ? splitRatio : 1 - splitRatio) * 100 + '%' } : undefined"
            @pointerdown="activePane = i"
          >
            <LocalTerminal
              :root="pane.cwd"
              :active="visible && ti === activeTab && activePane === i"
            />
            <button
              v-if="tab.panes.length > 1"
              type="button"
              class="etp-pane-close"
              :title="t('editorTerminalClose')"
              @click="closePane(ti, i)"
            >
              <X :size="12" />
            </button>
          </div>
        </template>
      </div>
    </div>
  </div>
</template>

<style scoped>
/* 面板本体：ed-work 纵向 flex 的最后一段（状态栏之上）。高度由内联 style 给出，
   属于运行时计算的拖拽结果，故用 :style 而非固定 CSS 值。 */
.etp {
  position: relative;
  flex: none;
  min-height: 120px;
  display: flex;
  flex-direction: column;
  border-top: 1px solid var(--color-border);
  background: var(--color-terminal-bg);
}

.etp-resize {
  position: absolute;
  top: -4px;
  left: 0;
  right: 0;
  height: 10px;
  cursor: ns-resize;
  z-index: 2;
}

.etp-bar {
  flex: none;
  height: 32px;
  display: flex;
  align-items: center;
  gap: var(--space-2);
  padding: 0 var(--space-2);
  border-bottom: 1px solid var(--color-border-light);
  background: var(--color-bg-secondary);
}

.etp-tabs {
  flex: 1;
  min-width: 0;
  display: flex;
  align-items: center;
  gap: 2px;
  overflow-x: auto;
  scrollbar-width: none;
}

.etp-tab {
  flex: none;
  height: 24px;
  padding: 0 var(--space-3);
  border: none;
  border-radius: var(--radius-sm);
  background: transparent;
  color: var(--color-text-muted);
  font-size: var(--text-xs);
  font-family: inherit;
  white-space: nowrap;
  cursor: pointer;
}
.etp-tab:hover { background: var(--color-bg-hover); color: var(--color-text-primary); }
.etp-tab.is-on {
  background: var(--color-accent-bg);
  color: var(--color-accent-ink);
}

.etp-tools {
  flex: none;
  display: flex;
  align-items: center;
  gap: 2px;
}

.etp-tool {
  width: 26px;
  height: 24px;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  padding: 0;
  border: none;
  border-radius: var(--radius-sm);
  background: transparent;
  color: var(--color-text-muted);
  cursor: pointer;
}
.etp-tool:hover:not(:disabled) { background: var(--color-bg-hover); color: var(--color-text-primary); }
.etp-tool:disabled { opacity: 0.4; cursor: default; }
.etp-tool.is-on { background: var(--color-accent-bg); color: var(--color-accent-ink); }

.etp-body {
  flex: 1;
  min-height: 0;
  display: flex;
  overflow: hidden;
}

/* 每个标签的容器铺满面板；v-show 隐藏的非当前标签不占空间。
   display:none 由 v-show 内联，这里只管显示时的 flex 撑满。 */
.etp-tabbody {
  flex: 1;
  min-width: 0;
  min-height: 0;
  display: flex;
}

.etp-pane {
  position: relative;
  flex: 1 1 0;
  min-width: 0;
  min-height: 0;
  display: flex;
}
.etp-tabbody.is-split .etp-pane { flex-grow: 0; }

.etp-splitter {
  flex: none;
  width: 4px;
  cursor: col-resize;
  background: var(--color-border);
}
.etp-splitter:hover { background: var(--color-accent); }

.etp-pane-close {
  position: absolute;
  top: 2px;
  right: 4px;
  width: 20px;
  height: 20px;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  padding: 0;
  border: none;
  border-radius: var(--radius-sm);
  background: var(--color-bg-secondary);
  color: var(--color-text-muted);
  cursor: pointer;
  opacity: 0;
  z-index: 3;
}
.etp-pane:hover .etp-pane-close { opacity: 1; }
.etp-pane-close:hover { color: var(--color-text-primary); }
</style>
