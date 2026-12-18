<script setup lang="ts">
/**
 * ConfigEditor —— 配置文件编辑器
 *
 * 内核是 CodeMirror 6（见 utils/aiCodeEditor.ts，整体动态加载，不进主包）：
 * 高亮、行号、撤销/重做、括号匹配、多光标、行内搜索都由它提供。
 *
 * 这个组件只保留项目自己的外壳与契约：
 *   - 状态栏（行:列 / 行数 / 字符数 / 未保存 / 快捷键提示）
 *   - v-model（modelValue / update:modelValue）+ @save + markSaved()/focus()
 *
 * 查找/替换栏不在这里了：它已经下沉到 utils/aiCodeEditor.ts，成为编辑器自带的
 * 一部分（Ctrl+F 直达）。原来每个调用方各画一套，样式和快捷键行为都得对一遍，
 * 笔记和右侧面板就是因为没接上而露出了 CM 自带的默认面板。
 *
 * 之所以换掉原先「透明 textarea + 高亮层 + 逐字符着色」的实现：那套每次击键都要
 * 全文重新着色并拼一遍 HTML 字符串，行号还是每行一个 DOM；CM 的增量解析在长配置
 * 上快一个档，还白送撤销与括号匹配，且不用再维护「两层字体行高必须完全一致」。
 */
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import type { CodeEditorHandle, OutlineEntry } from '../utils/aiCodeEditor'
import { importWithRetry } from '../utils/lazyImport'
import { log } from '../utils/logger'
import EditorMinimap from './editor/EditorMinimap.vue'
import type { ChangeMark } from '../utils/editorChangeMarks'

const props = withDefaults(
  defineProps<{
    modelValue: string
    readonly?: boolean
    /** 用来选语言的提示（nginx.conf / php.ini / app.yml…）；空 = 按键值对配置着色 */
    filename?: string
    /**
     * 自带状态栏。默认 true（配置文件/远端文件这种「一个组件就是一屏」的场景）；
     * 内置编辑器窗口关掉它，由页面画一条统一的状态栏（语言/编码/EOL/行列），
     * 否则同一条信息会在两行里各显示一遍。
     */
    statusBar?: boolean
    /**
     * 右侧缩略图（minimap）。默认关：只有内置编辑器窗口这种「整屏代码」的场景需要，
     * 配置弹窗、笔记分栏里再加一条缩略图纯属占地方。
     */
    minimap?: boolean
    /**
     * 软换行。代码默认不折行（横向滚动保住缩进结构），用户在内置编辑器菜单里
     * 可以随时打开；配置文件弹窗等其它调用方保持默认值即可。
     */
    lineWrapping?: boolean
    /** 缩进宽度（空格数，1–8），默认 4。内置编辑器状态栏可热切换 */
    indentSize?: number
    /** 缩进用制表符而不是空格，默认 false */
    indentTabs?: boolean
    /** Git 未提交改动的行标记。空数组 = 不画这一列 */
    changeMarkers?: ChangeMark[]
    /** 滚动超过末行（最后一行能滚到视口中间），默认关；内置编辑器菜单可切 */
    scrollPastEnd?: boolean
    /** Ctrl+\ 触发 AI 续写。动作在页面（请求 + ghost 回填），这里只传按键 */
    onAiComplete?: () => void
    /**
     * 贴边模式：去掉外边距/圆角/描边，让编辑区直接铺满父容器。
     *
     * 内置编辑器窗口是「整屏代码」——外面再套一圈带边距的卡片框，视觉上像是
     * 把编辑器塞进了弹窗里，而且那圈框还吃掉了两列宽的行（用户原话：
     * 「这个边框不要」）。弹窗/分栏里的调用方保持默认的有框样式。
     */
    bare?: boolean
  }>(),
  { readonly: false, filename: '', statusBar: true, minimap: false, lineWrapping: false, indentSize: 4, indentTabs: false, changeMarkers: () => [], scrollPastEnd: false, bare: false },
)

const emit = defineEmits<{
  (e: 'update:modelValue', v: string): void
  (e: 'save'): void
  /** 光标行列变化。状态栏被关掉时由页面自己显示 */
  (e: 'caret', line: number, col: number): void
  /** 编辑器内核就绪（或降级）后触发。页面靠它补布局测量、跳到指定行 */
  (e: 'ready'): void
}>()

const { t } = useI18n()

const host = ref<HTMLElement | null>(null)
/** 降级态的 textarea（引擎拉不到时的兜底编辑区） */
const plainRef = ref<HTMLTextAreaElement | null>(null)
/** 缩略图实例：内核就绪后把滚动容器交给它 */
const miniRef = ref<InstanceType<typeof EditorMinimap> | null>(null)
let ed: CodeEditorHandle | null = null
let disposed = false
/** 页面要求跳到某行但内核还没就绪时先记下来，ready 后补 */
let pendingReveal = 0
let sizeObs: ResizeObserver | null = null

const text = computed(() => props.modelValue ?? '')
/**
 * 数行数。不用 split('\n').length：split 会为每一行分配一个子串，而这两个调用点
 * （状态栏行数、降级态光标定位）都跟着输入走——三万行的文件每次击键就是三万个
 * 短字符串的垃圾。indexOf 扫描不分配任何对象。
 */
function countLines(s: string): number {
  if (!s) return 1
  let n = 1
  let i = -1
  while ((i = s.indexOf('\n', i + 1)) !== -1) n++
  return n
}
const lineCount = computed(() => countLines(text.value))

// ---- 修改状态（基线在父组件保存成功后刷新）----
const base = ref(props.modelValue ?? '')
const dirty = computed(() => text.value !== base.value)
function markSaved() {
  base.value = text.value
}

// ---- 光标行列（CM 的 selection 回调推过来；纯文本兜底时按 textarea 选区算）----
// 用标量指纹 watch：deep watch 会为每个嵌套字段变化做遍历，而这里只有两个平面字段；
// 拼成字符串比对，任一变化只 emit 一次（比两个独立 watch 少一次重复 emit）。
const caret = ref({ line: 1, col: 1 })
watch(
  () => `${caret.value.line}:${caret.value.col}`,
  () => emit('caret', caret.value.line, caret.value.col),
)

/**
 * 编辑器内核状态。
 *  'loading' 动态加载中  'cm' CodeMirror 就绪  'text' 降级为纯文本 textarea
 *
 * 必须有 'text' 这一档：createCodeEditor 内部还要按需拉 codemirror 核心与语言包
 * （dev 期还会撞上 vite 预构建换 hash 的 504），一旦拉不到就只剩一个空 div ——
 * 用户看到的正是「新建脚本后没法写代码」。纯文本没有高亮，但能敲、能存、
 * Ctrl+S 照常用，比空白强一万倍。
 */
const engine = ref<'loading' | 'cm' | 'text'>('loading')
const loadErr = ref('')
/**
 * 「正在加载」提示只在慢的时候出现：切文件时组件是重建的，正常几十毫秒就绪，
 * 每次都闪一下文案反而像卡了。超过 150ms 才显示。
 */
const showLoading = ref(false)
let loadingTimer = 0
function startLoading() {
  showLoading.value = false
  window.clearTimeout(loadingTimer)
  loadingTimer = window.setTimeout(() => {
    if (engine.value === 'loading') showLoading.value = true
  }, 150)
}
function stopLoading() {
  window.clearTimeout(loadingTimer)
  showLoading.value = false
}
/** 让「重试」能把上一轮挂起的 mount 结果丢掉，别的实例/轮次不要覆盖当前状态 */
let mountSeq = 0

function caretFromOffset(offset: number) {
  const before = text.value.slice(0, Math.max(0, offset))
  const nl = before.lastIndexOf('\n')
  caret.value = { line: countLines(before), col: before.length - nl }
}

async function mount() {
  const seq = ++mountSeq
  engine.value = 'loading'
  loadErr.value = ''
  startLoading()
  ed?.destroy()
  ed = null
  if (!host.value) {
    stopLoading()
    return
  }
  try {
    // 走 importWithRetry 而不是裸 import：dev 期 vite 预构建换 hash 时，
    // 裸动态 import 会抛 "Failed to fetch dynamically imported module"，
    // 这里会重试一次、必要时整页重载；仍失败就落到下面降级成纯文本。
    const { createCodeEditor } = await importWithRetry(() => import('../utils/aiCodeEditor'))
    // await 期间组件可能已卸载、readonly 变了、或用户点了重试
    if (disposed || seq !== mountSeq || !host.value) return
    ed = await createCodeEditor(host.value, {
      value: text.value,
      filename: props.filename,
      readOnly: props.readonly,
      lineWrapping: props.lineWrapping,
      scrollPastEnd: props.scrollPastEnd,
      indentSize: props.indentSize,
      indentTabs: props.indentTabs,
      changeMarkers: props.changeMarkers,
      onAiComplete: () => props.onAiComplete?.(),
      fontSize: '13px',
      onChange: (v) => emit('update:modelValue', v),
      onSave: () => emit('save'),
      onSelectionChange: (line, col) => {
        caret.value = { line, col }
      },
    })
    const cur = ed
    if (disposed || seq !== mountSeq || !cur) {
      ed?.destroy()
      ed = null
      return
    }
    stopLoading()
    engine.value = 'cm'
    // await 期间父组件的 modelValue 可能已经换过（首次打开时「读文件」与
    // 「加载编辑器内核」谁先完成并不固定）。engine 还是 'loading' 时上面那个
    // watch 会跳过同步，内容就停在空文档上——这正是「第一次打开是空白、
    // 再打开一次才显示内容」。以 props 为准补一次，代价是一次字符串比较。
    if (cur.getValue() !== (props.modelValue ?? '')) cur.setValue(props.modelValue ?? '')
    cur.requestMeasure()
    // 等 minimap 的 DOM 出来再把滚动容器交给它（v-if 在 engine 就绪后才成立）
    await nextTick()
    if (disposed || seq !== mountSeq) {
      cur.destroy()
      ed = null
      return
    }
    // 缩略图拿两样东西：滚动容器（视口框/点哪滚哪）和 token 数据源
    //（按语法树切出的「第几行列几是什么」）。只给 text 的话它只能按行长画横条。
    miniRef.value?.attach(cur.scrollEl(), cur.minimapData)
    emit('ready')
    if (pendingReveal > 0) {
      cur.revealLine(pendingReveal)
      pendingReveal = 0
    }
    // 与原来「打开即可敲字」一致：CM 是异步加载的，加载完补一次聚焦
    cur.focus()
    // 再补一帧测量：窗口刚 Show 出来时宿主的最终尺寸可能晚一帧才定下来，
    // 那一帧里 CM 会把 viewport 算成 0 行（行号栏与内容一起空白）。
    requestAnimationFrame(() => {
      if (!disposed && seq === mountSeq) cur.requestMeasure()
    })
  } catch (e) {
    if (disposed || seq !== mountSeq) return
    stopLoading()
    ed?.destroy()
    ed = null
    // 拉不到编辑器内核 = 不能写代码，这是会挡住主流程的故障：降级 + 留下可读原因，
    // 并给一个「重试」，等 dev 预构建/更新包就位后一键恢复高亮。
    log.warn('ConfigEditor', 'editor engine unavailable, falling back to plain text', e)
    loadErr.value = e instanceof Error ? e.message : String(e ?? '')
    engine.value = 'text'
    await nextTick()
    plainRef.value?.focus()
    emit('ready')
  }
}

onMounted(() => {
  // 宿主尺寸变化（窗口 Show 出来、侧栏折叠、标签切回来）后补一次测量。
  // CM 自己也会监听，但 display:none → visible 这一下它不一定重排。
  if (host.value && typeof ResizeObserver !== 'undefined') {
    sizeObs = new ResizeObserver(() => ed?.requestMeasure())
    sizeObs.observe(host.value)
  }
  void mount()
})
onBeforeUnmount(() => {
  disposed = true
  mountSeq++
  stopLoading()
  sizeObs?.disconnect()
  sizeObs = null
  ed?.destroy()
  ed = null
})

// 父组件整体替换内容（重新读配置、切文件）时同步；setValue 不触发 onChange，
// 否则会绕回来把 modelValue 再写一遍。
watch(
  () => props.modelValue,
  (v) => {
    // 降级态下 textarea 直接绑 :value，不需要也不能再走 CM
    if (engine.value === 'cm') ed?.setValue(v ?? '')
  },
)
// 只读是 CM 的扩展级配置，切换只能重建实例
watch(
  () => props.readonly,
  () => void mount(),
)
// 软换行走内核的 compartment，不用重建实例
watch(
  () => props.lineWrapping,
  (v) => ed?.setLineWrapping(!!v),
)
// 滚动超过末行同走 compartment
watch(
  () => props.scrollPastEnd,
  (v) => ed?.setScrollPastEnd(!!v),
)
// 缩进同软换行：走内核的 compartment，切 2/4/8 空格不丢 undo 历史与光标位置
watch(
  [() => props.indentSize, () => props.indentTabs],
  ([size, tabs]) => ed?.setIndent(size, !!tabs),
)
// Git 改动标记随保存 / 外部改动刷新，不必重建编辑器
watch(
  () => props.changeMarkers,
  (v) => ed?.setChangeMarkers(v ?? []),
)
// 菜单里开关缩略图：v-if 会重建成新实例，内核那边不会自己再推一次数据源，
// 所以实例一出现就得把「滚动容器 + token 数据源」重新交过去，否则再打开时是空白。
watch(miniRef, (m) => {
  if (m && ed) m.attach(ed.scrollEl(), ed.minimapData)
})

// ---- 查找 / 替换在编辑器内部（Ctrl+F），这里不再维护第二套 UI ----

/** 纯文本兜底：textarea 的输入直接回灌给父组件，与 CM 的 onChange 同一条路 */
function onPlainInput(e: Event) {
  const el = e.target as HTMLTextAreaElement
  emit('update:modelValue', el.value)
  caretFromOffset(el.selectionStart ?? 0)
}
function onPlainCaret(e: Event) {
  const el = e.target as HTMLTextAreaElement
  caretFromOffset(el.selectionStart ?? 0)
}

function retry() {
  void mount()
}

function focus() {
  if (engine.value === 'text') plainRef.value?.focus()
  else ed?.focus()
}

/** 强制定位测量（页面在标签切换/窗口显示后调用，见 CodeEditorHandle.requestMeasure） */
function requestMeasure() {
  ed?.requestMeasure()
  // 缩略图跟着补一次：面板刚显示出来时它的高度晚一帧才定，那一帧里画出来只有半截。
  // attach 传同一个滚动容器是幂等的，只会触发一次重绘。
  if (ed) miniRef.value?.attach(ed.scrollEl(), ed.minimapData)
}

/** 滚到 1-based 第 line 行并把光标放过去；内核没就绪就先记着 */
function revealLine(line: number) {
  if (engine.value === 'cm' && ed) {
    ed.revealLine(line)
    ed.focus()
    return
  }
  pendingReveal = line
}

// ---- 菜单动作（EditorPage 的顶部菜单按当前标签转发过来）----
function undo() {
  ed?.undo()
}
function redo() {
  ed?.redo()
}
function openFind() {
  ed?.openFind()
}
function openReplace() {
  ed?.openReplace()
}
// ---- 折叠（Ctrl+Shift+[ / ] 之外，给菜单留的显式入口）----
function foldAll() {
  ed?.foldAll()
}
function unfoldAll() {
  ed?.unfoldAll()
}
function foldAtCursor() {
  ed?.foldAtCursor()
}
function setIndent(size: number, useTabs: boolean) {
  ed?.setIndent(size, useTabs)
}
function setChangeMarkers(marks: ChangeMark[]) {
  ed?.setChangeMarkers(marks)
}

/** 行内 blame：行号 → 「作者 · 时间」。null/空 = 清掉 */
function setBlame(map: ReadonlyMap<number, string> | null) {
  ed?.setBlame(map)
}

/** AI 续写预览：ghost text 放到光标处，Tab 接受、Esc 取消 */
function showGhost(t2: string) {
  ed?.showGhost(t2)
}

/** 大纲符号（从整篇语法树抽），供大纲面板 */
function getOutline(): OutlineEntry[] {
  return ed?.outlineData() ?? []
}

/** 光标前后上下文（AI 续写的输入） */
function getContext(): { prefix: string; suffix: string } {
  return ed?.contextAround(4000) ?? { prefix: '', suffix: '' }
}

defineExpose({
  markSaved, focus, requestMeasure, revealLine, undo, redo, openFind, openReplace,
  foldAll, unfoldAll, foldAtCursor, setIndent, setChangeMarkers,
  setBlame, showGhost, getOutline, getContext,
})
</script>

<template>
  <div class="ce" :class="{ 'is-bare': props.bare }">
    <!-- 降级提示：只有在编辑器内核拉不到时才出现，说明原因并给一条恢复路径 -->
    <div v-if="engine === 'text'" class="ce-fallback-bar">
      <span class="ce-fb-text">{{ t('ceFallbackHint') }}</span>
      <button class="ce-fb-retry" type="button" @click="retry">{{ t('ceRetry') }}</button>
    </div>

    <!-- 编辑区：CodeMirror 宿主（行号/高亮/滚动/查找栏都在它内部） -->
    <div class="ce-body">
      <div v-show="engine !== 'text'" ref="host" class="ce-cm"></div>
      <!-- 兜底编辑区：没有高亮，但能写、能存、Ctrl+S 一样生效 -->
      <textarea
        v-if="engine === 'text'"
        ref="plainRef" class="ce-plain mono" :value="text" :readonly="readonly" spellcheck="false"
        @input="onPlainInput" @select="onPlainCaret" @click="onPlainCaret" @keyup="onPlainCaret"
        @keydown.ctrl.s.prevent="emit('save')" @keydown.meta.s.prevent="emit('save')"
      />
      <div v-if="showLoading" class="ce-loading">{{ t('ceLoading') }}</div>
      <!-- 缩略图：只有显式开启才出现（内置编辑器窗口），文本变化由组件自己防抖重绘 -->
      <EditorMinimap v-if="props.minimap && engine === 'cm'" ref="miniRef" :text="text" />
    </div>

    <!-- 状态栏 -->
    <div v-if="props.statusBar" class="ce-status">
      <span class="ce-st-item">{{ t('ceLineCol', { line: caret.line, col: caret.col }) }}</span>
      <span class="ce-st-sep">·</span>
      <span class="ce-st-item">{{ t('ceLines', { n: lineCount }) }}</span>
      <span class="ce-st-sep">·</span>
      <span class="ce-st-item">{{ text.length }} {{ t('ceChars') }}</span>
      <span v-if="dirty" class="ce-dirty"><span class="ce-dirty-dot"></span>{{ t('ceDirty') }}</span>
      <span class="ce-spacer"></span>
      <span v-if="engine === 'text'" class="ce-st-item ce-st-warn" :title="loadErr">{{ t('cePlainMode') }}</span>
      <span class="ce-keys">Ctrl+F {{ t('ceFind') }} · Ctrl+S {{ t('save') }}</span>
    </div>
  </div>
</template>

<style scoped>
.ce {
  flex: 1 1 auto;
  min-height: 0;
  display: flex;
  flex-direction: column;
  margin: var(--space-5) 18px 0;
  border: 1px solid var(--color-border);
  border-radius: var(--radius-sm);
  background: var(--color-bg-primary);
  overflow: hidden;
  transition: border-color var(--transition-fast);
}
.ce:focus-within {
  border-color: var(--color-border-focus-soft);
}
/* 贴边：整屏代码不需要外面那圈卡片框（见 bare prop 注释） */
.ce.is-bare {
  margin: 0;
  border: none;
  border-radius: 0;
}

/* ---- 编辑主体：CM 撑满剩余空间（CM 自己的主题在 utils/aiCodeEditor.ts）---- */
.ce-body { flex: 1 1 auto; min-height: 0; display: flex; overflow: hidden; position: relative; }
.ce-cm { flex: 1 1 auto; min-width: 0; }

/* ---- 降级兜底：纯文本编辑区 + 顶部提示条 ---- */
.ce-fallback-bar {
  flex: none; display: flex; align-items: center; gap: var(--space-2);
  padding: 5px 10px;
  background: var(--color-warning-bg);
  border-bottom: 1px solid var(--color-border);
  font-size: var(--text-xs); color: var(--color-warning-ink);
}
.ce-fb-text { flex: 1 1 auto; line-height: 1.5; }
.ce-fb-retry {
  flex: none; height: 22px; padding: 0 var(--space-2);
  border: 1px solid currentColor; border-radius: var(--radius-sm);
  background: transparent; color: inherit; font-size: var(--text-xs);
  font-family: inherit; cursor: pointer;
}
.ce-fb-retry:hover { background: var(--color-bg-hover); }
.ce-plain {
  flex: 1 1 auto; min-width: 0; width: 100%;
  resize: none; border: none; outline: none; padding: 8px 10px;
  background: transparent; color: var(--color-text-primary);
  font-family: var(--font-mono); font-size: var(--text-md); line-height: 1.6;
  tab-size: 2; white-space: pre; overflow: auto;
}
.ce-loading {
  position: absolute; inset: 0; display: flex; align-items: center; justify-content: center;
  color: var(--color-text-caption); font-size: var(--text-caption);
}

/* ---- 状态栏 ---- */
.ce-status {
  flex: none;
  display: flex; align-items: center; gap: 7px;
  padding: 5px 10px;
  border-top: 1px solid var(--color-border);
  background: var(--color-bg-tertiary);
  font-size: var(--text-caption); color: var(--color-text-caption);
  font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace;
}
.ce-st-sep { color: var(--color-text-muted); }
.ce-dirty { display: inline-flex; align-items: center; gap: var(--space-1); color: var(--color-warning-ink); }
.ce-dirty-dot { width: 6px; height: 6px; border-radius: 50%; background: var(--color-warning); }
.ce-st-warn { color: var(--color-warning-ink); }
.ce-spacer { flex: 1 1 auto; }
.ce-keys { color: var(--color-text-muted); }
</style>
