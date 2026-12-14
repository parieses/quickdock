<script setup lang="ts">
/**
 * 目录内文本搜索 + 跨文件替换面板。
 *
 * 搜在 Go 侧做（EditorSearch）：只把命中的行送回来，不必把整个目录内容搬进
 * WebView；遍历本身也不会阻塞界面。前端这里只做防抖 + 结果渲染 + 键盘导航。
 *
 * 替换是唯一会「一次改很多文件」的动作，所以走两段式：先 dryRun 拿真实数字给用户
 * 确认（「将修改 12 个文件、37 处」），确认后才真写。有未保存改动的标签一律跳过，
 * 由页面在成功后重载那些干净标签——不重载的话用户看到的是替换前的内容。
 */
import { computed, nextTick, onBeforeUnmount, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { ChevronRight, Files, Loader, RefreshCw, Settings2, X } from '@lucide/vue'
import { EditorReplaceInFiles, EditorSearch } from '../../../bindings/quickdock/services/editor/editorservice'
import { unwrap } from '../../utils/api'
import { baseName } from '../../utils/editorPath'
import { getErrorMessage } from '../../utils/error'
import { useToast } from '../../composables/useToast'
import QdModal from '../QdModal.vue'
import FileIcon from './FileIcon.vue'
import type { ReplaceResult, SearchOptions, SearchResult } from './editorTypes'

const props = defineProps<{
  root: string
  /** 有未保存改动的标签路径：替换时一律跳过 */
  dirtyPaths: string[]
}>()
const emit = defineEmits<{
  (e: 'open', path: string, line: number): void
  (e: 'close'): void
  (e: 'replaced', paths: string[]): void
}>()

const { t } = useI18n()
const toast = useToast()

const query = ref('')
const caseSensitive = ref(false)
const wholeWord = ref(false)
const regex = ref(false)
const include = ref('')
const exclude = ref('')
const respectGitignore = ref(readGitignorePref())
/** 「包含的文件 / 排除的文件」两条折叠行（VS Code 搜索的布局） */
const showIncl = ref(false)
const showExcl = ref(false)
const replaceOpen = ref(false)
const replacement = ref('')

const busy = ref(false)
const result = ref<SearchResult | null>(null)
const err = ref('')
const inputRef = ref<HTMLInputElement | null>(null)
const listRef = ref<HTMLElement | null>(null)
/** 键盘选中的命中下标（扁平列表，跨文件连续编号） */
const cursor = ref(-1)

const GITIGNORE_KEY = 'qd-editor-gitignore'

function readGitignorePref(): boolean {
  try {
    return localStorage.getItem(GITIGNORE_KEY) !== '0'
  } catch {
    return true
  }
}

watch(respectGitignore, (on) => {
  try {
    localStorage.setItem(GITIGNORE_KEY, on ? '1' : '0')
  } catch {
    // 隐私模式下写不进去：偏好失效不值得打断使用
  }
})

let timer = 0
/** 防抖/乱序保护：慢的那次请求返回时结果已经被新查询覆盖，直接丢掉 */
let seq = 0

const opts = computed<SearchOptions>(() => ({
  query: query.value,
  caseSensitive: caseSensitive.value,
  wholeWord: wholeWord.value,
  regex: regex.value,
  include: include.value,
  exclude: exclude.value,
  respectGitignore: respectGitignore.value,
}))

/** 扁平命中列表：键盘导航按「第 n 条命中」走，不按文件分组走 */
interface FlatHit {
  path: string
  rel: string
  line: number
  col: number
  text: string
}

/**
 * 分组结果 + 全局命中下标。
 *
 * 下标在数据层算一次，模板直接取：在模板里对每一行 findIndex 是 O(n²)，
 * 500 条命中时会明显卡输入（每次按键都重算一遍）。
 */
interface HitRow extends FlatHit { idx: number }
interface FileGroup {
  path: string
  rel: string
  name: string
  hits: HitRow[]
}

const groups = computed<FileGroup[]>(() => {
  let n = 0
  return (result.value?.files ?? []).map((f) => ({
    path: f.path,
    rel: f.rel,
    name: baseName(f.rel),
    hits: f.matches.map((m) => ({ path: f.path, rel: f.rel, line: m.line, col: m.col, text: m.text, idx: n++ })),
  }))
})

const flat = computed<FlatHit[]>(() => groups.value.flatMap((g) => g.hits))

/** 行内提示：没有命中可替换这类「不是错误、也不值得弹框」的结果 */
const notice = ref('')

async function run() {
  window.clearTimeout(timer)
  const q = query.value.trim()
  if (!q || !props.root) {
    result.value = null
    err.value = ''
    notice.value = ''
    busy.value = false
    cursor.value = -1
    return
  }
  const my = ++seq
  busy.value = true
  err.value = ''
  // 上一次「没有可替换的匹配」不能留到新一次搜索里：那句话说的是旧查询的结果
  notice.value = ''
  try {
    const r = unwrap<SearchResult>(await EditorSearch(props.root, opts.value))
    if (my !== seq) return
    result.value = r
    cursor.value = -1
  } catch (e) {
    if (my !== seq) return
    result.value = null
    err.value = getErrorMessage(e)
  } finally {
    if (my === seq) busy.value = false
  }
}

function schedule() {
  window.clearTimeout(timer)
  timer = window.setTimeout(run, 280)
}

/** 标题行的「清除」：查询词、替换词、包含/排除一起清，回到刚打开的状态 */
function clearSearch() {
  query.value = ''
  replacement.value = ''
  include.value = ''
  exclude.value = ''
  result.value = null
  err.value = ''
  notice.value = ''
  cursor.value = -1
}

watch([() => props.root, query, caseSensitive, wholeWord, regex, include, exclude, respectGitignore], schedule)
onBeforeUnmount(() => window.clearTimeout(timer))

/** Ctrl+Shift+F 切到搜索视图时由页面调用 */
function focus() {
  inputRef.value?.focus()
  inputRef.value?.select()
}

/** 打开一条命中，并把选中态同步过去（从键盘和鼠标点进来的语义一样） */
function openHit(h: FlatHit | undefined) {
  if (!h) return
  emit('open', h.path, h.line)
}

function move(delta: number) {
  const n = flat.value.length
  if (!n) return
  const from = cursor.value
  cursor.value = from < 0 ? (delta > 0 ? 0 : n - 1) : (from + delta + n) % n
  void nextTick(() => {
    const el = listRef.value?.querySelector<HTMLElement>(`[data-hit="${cursor.value}"]`)
    el?.scrollIntoView({ block: 'nearest' })
  })
}

/**
 * 键盘：↑↓ 选、Enter 打开、Esc 逐层退出。
 *
 * 焦点始终留在输入框（用 aria-activedescendant 表达「选中」，不是把真焦点搬走）：
 * 真焦点一移开，用户再打字就进不到输入框里，而搜索面板的下一步动作永远是继续打字。
 */
function onKey(e: KeyboardEvent) {
  if (e.key === 'ArrowDown') {
    e.preventDefault()
    move(1)
  } else if (e.key === 'ArrowUp') {
    e.preventDefault()
    move(-1)
  } else if (e.key === 'Enter') {
    e.preventDefault()
    openHit(flat.value[cursor.value >= 0 ? cursor.value : 0])
  } else if (e.key === 'Escape') {
    e.preventDefault()
    if (replaceOpen.value) {
      replaceOpen.value = false
      return
    }
    if (query.value) {
      query.value = ''
      return
    }
    emit('close')
  } else if (e.altKey && (e.key === 'w' || e.key === 'W')) {
    e.preventDefault()
    wholeWord.value = !wholeWord.value
  } else if (e.altKey && (e.key === 'r' || e.key === 'R')) {
    e.preventDefault()
    regex.value = !regex.value
  } else if ((e.ctrlKey || e.metaKey) && (e.key === 'h' || e.key === 'H')) {
    e.preventDefault()
    replaceOpen.value = !replaceOpen.value
  }
}

// ---- 替换 ----

/** 预览结果（dryRun）。有值就说明确认弹框开着 */
const preview = ref<ReplaceResult | null>(null)
/** 真替换之后的失败清单：全场只有失败值得占一次弹框，成功用 toast */
const failures = ref<ReplaceResult | null>(null)
const replacing = ref(false)

async function askReplace() {
  const q = query.value.trim()
  if (!q) {
    inputRef.value?.focus()
    return
  }
  if (!props.root) return
  replacing.value = true
  notice.value = ''
  try {
    // dryRun 也把 skip 传进去：弹框里的「跳过 N 个」必须与实际执行一致，
    // 否则用户确认的是 A、执行的是 B。
    const r = unwrap<ReplaceResult>(await EditorReplaceInFiles(props.root, {
      ...opts.value,
      replacement: replacement.value,
      dryRun: true,
      skip: props.dirtyPaths,
    }))
    if (!r || !r.changed) {
      notice.value = t('editorReplaceNothing')
      return
    }
    preview.value = r
  } catch (e) {
    toast.error(getErrorMessage(e))
  } finally {
    replacing.value = false
  }
}

async function doReplace() {
  const q = query.value.trim()
  if (!q || !props.root || replacing.value) return
  replacing.value = true
  try {
    const r = unwrap<ReplaceResult>(await EditorReplaceInFiles(props.root, {
      ...opts.value,
      replacement: replacement.value,
      dryRun: false,
      skip: props.dirtyPaths,
    }))
    preview.value = null
    if (!r) return
    const paths = r.files.filter((f) => f.status === 'changed').map((f) => f.path)
    if (paths.length) emit('replaced', paths)
    if (r.failed) {
      failures.value = r
    } else {
      toast.success(t('editorReplaceDone', { files: r.changed, hits: r.hits }))
    }
    // 内容变了，命中位置也跟着变：重搜一次，否则列表还指在旧行上
    await run()
  } catch (e) {
    preview.value = null
    toast.error(getErrorMessage(e))
  } finally {
    replacing.value = false
  }
}

const previewFiles = computed(() => preview.value?.files.slice(0, 20) ?? [])
const failFiles = computed(() => failures.value?.files.filter((f) => f.status === 'failed').slice(0, 20) ?? [])

defineExpose({ focus })
</script>

<template>
  <div class="sp">
    <!-- 标题行右侧的两个动作：标题「搜索」由侧栏头（ed-side-head）负责，这里不重复 -->
    <div class="sp-head">
      <Loader v-if="busy" :size="12" class="sp-spin" />
      <span class="sp-spacer"></span>
      <button
        type="button"
        class="sp-ico"
        :title="t('editorSearchRefresh')"
        :disabled="!query.trim()"
        @click="run"
      >
        <RefreshCw :size="13" />
      </button>
      <button
        type="button"
        class="sp-ico"
        :title="t('editorSearchClear')"
        :disabled="!query.trim() && !result"
        @click="clearSearch"
      >
        <X :size="13" />
      </button>
    </div>

    <div class="sp-bar">
      <!-- 折叠箭头管替换框（VS Code 同款位置），Aa / ab / .* 收进输入框右侧 -->
      <button
        type="button"
        class="sp-chev-btn"
        :class="{ 'is-on': replaceOpen }"
        :title="t('editorReplaceToggle')"
        @click="replaceOpen = !replaceOpen"
      >
        <ChevronRight :size="12" class="sp-chev" :class="{ 'is-open': replaceOpen }" />
      </button>
      <input
        ref="inputRef"
        v-model="query"
        class="sp-input"
        type="text"
        spellcheck="false"
        role="combobox"
        :aria-expanded="!!flat.length"
        :aria-activedescendant="cursor >= 0 ? `sp-hit-${cursor}` : undefined"
        :placeholder="t('editorSearchPlaceholder')"
        @keydown="onKey"
      />
      <button
        type="button"
        class="sp-tog"
        :class="{ 'is-on': caseSensitive }"
        :title="t('ceCase')"
        @click="caseSensitive = !caseSensitive"
      >Aa</button>
      <button
        type="button"
        class="sp-tog"
        :class="{ 'is-on': wholeWord }"
        :title="t('editorSearchWholeWord')"
        @click="wholeWord = !wholeWord"
      >ab</button>
      <button
        type="button"
        class="sp-tog"
        :class="{ 'is-on': regex }"
        :title="t('editorSearchRegex')"
        @click="regex = !regex"
      >.*</button>
    </div>

    <div v-if="replaceOpen" class="sp-sub">
      <input
        v-model="replacement"
        class="sp-input"
        type="text"
        spellcheck="false"
        :placeholder="t('editorReplacePlaceholder')"
        @keydown.enter.prevent="askReplace"
      />
      <button type="button" class="sp-btn" :disabled="replacing || !query.trim()" @click="askReplace">
        {{ t('editorReplaceAll') }}
      </button>
    </div>

    <!-- 折叠行：图标在右、文字在左（VS Code 搜索的「包含的文件 / 排除的文件」） -->
    <div class="sp-fold">
      <button
        type="button"
        class="sp-fold-btn"
        :class="{ 'is-on': showIncl || !!include }"
        @click="showIncl = !showIncl"
      >
        <ChevronRight :size="11" class="sp-chev" :class="{ 'is-open': showIncl }" />
        <span class="sp-fold-label">{{ t('editorSearchIncludeSection') }}</span>
        <Files :size="13" class="sp-fold-ico" />
      </button>
      <div v-if="showIncl" class="sp-fold-body">
        <input v-model="include" class="sp-input" type="text" spellcheck="false" placeholder="src/*.go" />
      </div>
    </div>

    <div class="sp-fold">
      <button
        type="button"
        class="sp-fold-btn"
        :class="{ 'is-on': showExcl || !!exclude }"
        @click="showExcl = !showExcl"
      >
        <ChevronRight :size="11" class="sp-chev" :class="{ 'is-open': showExcl }" />
        <span class="sp-fold-label">{{ t('editorSearchExcludeSection') }}</span>
        <Settings2 :size="13" class="sp-fold-ico" />
      </button>
      <div v-if="showExcl" class="sp-fold-body">
        <input v-model="exclude" class="sp-input" type="text" spellcheck="false" placeholder="*.min.js" />
        <label class="sp-check">
          <input v-model="respectGitignore" type="checkbox" />
          <span>{{ t('editorSearchGitignore') }}</span>
        </label>
      </div>
    </div>

    <div class="sp-meta">
      <Loader v-if="busy" :size="12" class="sp-spin" />
      <span v-if="err" class="sp-err">{{ err }}</span>
      <span v-else-if="notice" class="sp-warn">{{ notice }}</span>
      <span v-else-if="result">
        {{ t('editorSearchSummary', { hits: result.total, files: result.files.length }) }}
        <span v-if="result.truncated" class="sp-warn">· {{ t('editorSearchTruncated') }}</span>
      </span>
      <span v-else>{{ t('editorSearchHint') }}</span>
    </div>

    <div ref="listRef" class="sp-list">
      <div v-if="!result || (!result.files.length && !busy && !err)" class="sp-state">
        {{ query.trim() ? t('editorSearchEmpty') : t('editorSearchTip') }}
      </div>
      <div v-for="g in groups" :key="g.path" class="sp-file">
        <div class="sp-file-head" :title="g.path">
          <FileIcon :name="g.name" :size="14" />
          <span class="sp-rel">{{ g.rel }}</span>
          <span class="sp-count">{{ g.hits.length }}</span>
        </div>
        <button
          v-for="h in g.hits"
          :id="`sp-hit-${h.idx}`"
          :key="h.idx"
          type="button"
          class="sp-hit"
          :class="{ 'is-on': cursor === h.idx }"
          :title="t('editorSearchOpenAt', { line: h.line })"
          :data-hit="h.idx"
          @click="emit('open', h.path, h.line)"
        >
          <span class="sp-line">{{ h.line }}</span>
          <span class="sp-text">{{ h.text }}</span>
        </button>
      </div>
    </div>

    <!-- 替换预览：数字来自 dryRun，与用户按确认之后的结果一致 -->
    <QdModal v-if="preview" :model-value="true" :title="t('editorReplaceConfirmTitle')" @update:model-value="preview = null">
      <p class="sp-modal-text">
        {{ t('editorReplaceConfirmBody', { files: preview.changed, hits: preview.hits }) }}
      </p>
      <p v-if="dirtyPaths.length" class="sp-modal-hint">
        {{ t('editorReplaceSkipHint', { n: dirtyPaths.length }) }}
      </p>
      <div class="sp-modal-list">
        <div v-for="f in previewFiles" :key="f.path" class="sp-modal-row">
          <span class="sp-modal-rel">{{ f.rel }}</span>
          <span class="sp-count">{{ f.count }}</span>
        </div>
        <div v-if="preview.files.length > previewFiles.length" class="sp-modal-row sp-modal-more">
          {{ t('editorReplaceMore', { n: preview.files.length - previewFiles.length }) }}
        </div>
      </div>
      <template #footer>
        <button class="qd-btn qd-btn-sm" type="button" @click="preview = null">{{ t('cancel') }}</button>
        <button class="qd-btn qd-btn-sm qd-btn-primary" type="button" :disabled="replacing" @click="doReplace">
          {{ t('editorReplaceConfirm') }}
        </button>
      </template>
    </QdModal>

    <!-- 失败清单：成功用 toast，失败必须逐条看得见 -->
    <QdModal v-if="failures" :model-value="true" :title="t('editorReplaceFailTitle')" @update:model-value="failures = null">
      <p class="sp-modal-text">{{ t('editorReplaceFailBody', { n: failures.failed }) }}</p>
      <div class="sp-modal-list">
        <div v-for="f in failFiles" :key="f.path" class="sp-modal-row sp-modal-fail">
          <span class="sp-modal-rel">{{ f.rel }}</span>
          <span class="sp-modal-msg">{{ f.message || t('editorReplaceFailed') }}</span>
        </div>
      </div>
      <template #footer>
        <button class="qd-btn qd-btn-sm qd-btn-primary" type="button" @click="failures = null">{{ t('close') }}</button>
      </template>
    </QdModal>
  </div>
</template>

<style scoped>
.sp {
  display: flex;
  flex-direction: column;
  height: 100%;
  min-height: 0;
}

/* 标题行动作区：右侧两个小图标（重新搜索 / 清除），与 VS Code 搜索头同一位置 */
.sp-head {
  flex: none;
  display: flex;
  align-items: center;
  gap: 2px;
  padding: 5px 6px 0;
}

.sp-spacer {
  flex: 1;
}

.sp-ico {
  flex: none;
  display: flex;
  align-items: center;
  justify-content: center;
  width: 22px;
  height: 22px;
  border: none;
  border-radius: var(--radius-sm);
  background: transparent;
  color: var(--color-text-muted);
  cursor: pointer;
}

.sp-ico:hover:not(:disabled) {
  background: var(--color-bg-hover);
  color: var(--color-text-primary);
}

.sp-ico:disabled {
  opacity: 0.4;
  cursor: default;
}

.sp-bar {
  flex: none;
  display: flex;
  align-items: center;
  gap: 4px;
  padding: 6px 8px 6px 4px;
  border-bottom: 1px solid var(--color-border-light);
}

.sp-chev-btn {
  flex: none;
  display: flex;
  align-items: center;
  justify-content: center;
  width: 22px;
  height: 24px;
  border: none;
  border-radius: var(--radius-sm);
  background: transparent;
  color: var(--color-text-muted);
  cursor: pointer;
}

.sp-chev-btn:hover,
.sp-chev-btn.is-on {
  color: var(--color-text-primary);
}

.sp-input {
  flex: 1;
  min-width: 0;
  height: 24px;
  padding: 0 7px;
  border: 1px solid var(--color-border);
  border-radius: var(--radius-sm);
  background: var(--color-bg-primary);
  color: var(--color-text-primary);
  font-family: inherit;
  font-size: var(--text-xs);
  outline: none;
}

.sp-input:focus {
  border-color: var(--color-border-focus-soft);
}

.sp-tog {
  flex: none;
  height: 24px;
  min-width: 24px;
  padding: 0 4px;
  border: 1px solid var(--color-border);
  border-radius: var(--radius-sm);
  background: transparent;
  color: var(--color-text-secondary);
  font-family: inherit;
  font-size: var(--text-xs);
  cursor: pointer;
}

.sp-tog.is-on {
  background: var(--color-accent-bg);
  color: var(--color-accent-ink);
  border-color: var(--color-accent);
}

/* 替换框 / 折叠行的输入体：跟着主行走，不再各自画边框 */
.sp-sub {
  flex: none;
  display: flex;
  align-items: center;
  gap: 4px;
  padding: 6px 8px;
}

/* 「包含的文件 / 排除的文件」折叠行：文字在左、图标在右 */
.sp-fold {
  flex: none;
  padding: 0 4px;
}

.sp-fold-btn {
  display: flex;
  align-items: center;
  gap: 3px;
  width: 100%;
  height: 24px;
  padding: 0 4px;
  border: none;
  border-radius: var(--radius-sm);
  background: transparent;
  color: var(--color-text-muted);
  font-family: inherit;
  font-size: var(--text-xs);
  text-align: left;
  cursor: pointer;
}

.sp-fold-btn:hover {
  color: var(--color-text-primary);
}

.sp-fold-btn.is-on {
  color: var(--color-text-primary);
}

.sp-fold-label {
  flex: 1;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.sp-fold-ico {
  flex: none;
  color: var(--color-text-muted);
}

.sp-fold-body {
  display: flex;
  flex-direction: column;
  gap: 5px;
  padding: 2px 4px 6px 18px;
}

/* .sp-input 的 flex:1 是给横向行用的：在纵向折叠体里会变成「纵向撑满」 */
.sp-fold-body .sp-input {
  flex: none;
  width: 100%;
  box-sizing: border-box;
}

.sp-chev {
  transition: transform 0.12s ease;
}

.sp-chev.is-open {
  transform: rotate(90deg);
}

.sp-check {
  display: flex;
  align-items: center;
  gap: 5px;
  color: var(--color-text-secondary);
  font-size: var(--text-xs);
  cursor: pointer;
}

.sp-btn {
  flex: none;
  height: 24px;
  padding: 0 8px;
  border: 1px solid var(--color-border);
  border-radius: var(--radius-sm);
  background: var(--color-bg-tertiary);
  color: var(--color-text-secondary);
  font-family: inherit;
  font-size: var(--text-xs);
  cursor: pointer;
}

.sp-btn:hover:not(:disabled) {
  color: var(--color-text-primary);
}

.sp-btn:disabled {
  opacity: 0.5;
  cursor: default;
}

.sp-meta {
  flex: none;
  display: flex;
  align-items: center;
  gap: 5px;
  padding: 5px 9px;
  color: var(--color-text-muted);
  font-size: var(--text-xs);
  border-bottom: 1px solid var(--color-border-light);
}

.sp-err,
.sp-warn {
  color: var(--color-warning-ink);
}

.sp-list {
  flex: 1;
  min-height: 0;
  overflow: auto;
  padding-bottom: 10px;
}

.sp-state {
  padding: 16px 12px;
  color: var(--color-text-muted);
  font-size: var(--text-xs);
  text-align: center;
  line-height: 1.6;
}

.sp-file-head {
  display: flex;
  align-items: center;
  gap: 6px;
  padding: 7px 9px 4px;
  color: var(--color-text-secondary);
  font-size: var(--text-xs);
  font-weight: 600;
}

.sp-rel {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.sp-count {
  flex: none;
  padding: 0 5px;
  border-radius: 8px;
  background: var(--color-bg-tertiary);
  color: var(--color-text-muted);
  font-weight: 400;
}

/* 命中行：等宽字体 + 行号固定宽，扫一列数字比混排好认 */
.sp-hit {
  display: flex;
  align-items: baseline;
  gap: 8px;
  width: 100%;
  padding: 2px 9px 2px 14px;
  border: none;
  background: transparent;
  color: var(--color-text-secondary);
  font-family: var(--font-mono);
  font-size: var(--text-xs);
  text-align: left;
  cursor: pointer;
  white-space: nowrap;
}

.sp-hit:hover {
  background: var(--color-bg-hover);
  color: var(--color-text-primary);
}

/* 键盘选中与鼠标悬停分开：hover 是「可能会点」，选中是「Enter 就开这个」 */
.sp-hit.is-on {
  background: var(--color-accent-bg);
  color: var(--color-accent-ink);
}

.sp-line {
  flex: none;
  min-width: 34px;
  text-align: right;
  color: var(--color-text-muted);
}

.sp-text {
  overflow: hidden;
  text-overflow: ellipsis;
}

.sp-modal-text {
  margin: 0;
  color: var(--color-text-secondary);
  font-size: var(--text-sm);
  line-height: 1.7;
}

.sp-modal-hint {
  margin: 6px 0 0;
  color: var(--color-warning-ink);
  font-size: var(--text-xs);
  line-height: 1.6;
}

.sp-modal-list {
  margin-top: 8px;
  max-height: 240px;
  overflow: auto;
  border: 1px solid var(--color-border-light);
  border-radius: var(--radius-sm);
}

.sp-modal-row {
  display: flex;
  align-items: baseline;
  gap: 8px;
  padding: 4px 8px;
  font-family: var(--font-mono);
  font-size: var(--text-xs);
  color: var(--color-text-secondary);
}

.sp-modal-rel {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.sp-modal-msg {
  flex: none;
  max-width: 50%;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  color: var(--color-warning-ink);
  font-family: inherit;
}

.sp-modal-fail {
  background: var(--color-danger-bg);
}

.sp-modal-more {
  color: var(--color-text-muted);
  font-family: inherit;
}

.sp-spin {
  animation: sp-spin 0.9s linear infinite;
}

@keyframes sp-spin {
  to { transform: rotate(360deg); }
}
</style>
