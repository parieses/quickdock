<script setup lang="ts">
/**
 * Ctrl+P 快速打开。
 *
 * 索引来自 EditorListFiles（后端遍历一次，前端缓存 60 秒）：每次打开都重新
 * 递归遍历一个仓库，代价比「打开文件」本身大得多，而文件列表在这几十秒里
 * 几乎不会变。缓存过期后下一次打开自动重取。
 *
 * 评分规则刻意简单：文件名包含 > 路径包含 > 子序列。用户打三个字母
 * （比如 `mgr`）能命中 `EditorMinimap.vue` 就够了，复杂排序反而难解释。
 */
import { computed, nextTick, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { Clock, Loader } from '@lucide/vue'
import { EditorListFiles } from '../../../bindings/quickdock/services/editor/editorservice'
import { unwrap } from '../../utils/api'
import { relUnder } from '../../utils/editorPath'
import { getCachedIndex, readRecent, setCachedIndex } from '../../utils/editorIndexCache'
import { log } from '../../utils/logger'
import FileIcon from './FileIcon.vue'
import type { FileIndex } from './editorTypes'

const props = defineProps<{ root: string }>()
const emit = defineEmits<{
  (e: 'open', path: string): void
  (e: 'close'): void
}>()

const { t } = useI18n()

const query = ref('')
const loading = ref(false)
const files = ref<string[]>([])
const truncated = ref(false)
const index = ref(0)
const inputRef = ref<HTMLInputElement | null>(null)
const listRef = ref<HTMLElement | null>(null)

/**
 * 索引缓存放在模块里（见 utils/editorIndexCache）：浮层一关就销毁，缓存挂在组件上
 * 等于每次 Ctrl+P 都重新遍历整个目录；而缓存搬到模块级之后，文件树的新建/改名/删除
 * 又碰不到它——所以那边每变动一次就 bump 一次版本号，这里按版本判定是否还能用。
 */
interface Item {
  rel: string
  name: string
  dir: string
  /** 无输入时排在前面、带小时钟的那几条 */
  recent?: boolean
}

function splitItem(rel: string): Item {
  const i = rel.lastIndexOf('/')
  return {
    rel,
    name: i >= 0 ? rel.slice(i + 1) : rel,
    dir: i > 0 ? rel.slice(0, i) : '',
  }
}

async function ensureIndex() {
  if (!props.root) return
  const hit = getCachedIndex(props.root)
  if (hit) {
    files.value = hit.files
    truncated.value = hit.truncated
    return
  }
  loading.value = true
  try {
    const r = unwrap<FileIndex>(await EditorListFiles(props.root))
    const list = r?.files ?? []
    files.value = list
    truncated.value = !!r?.truncated
    setCachedIndex(props.root, list, truncated.value)
  } catch (e) {
    log.warn('Editor', 'quick open index failed', e)
    files.value = []
  } finally {
    loading.value = false
  }
}

/** 打分：负数 = 不匹配。文件名命中优先，其次路径命中，最后子序列 */
function scoreOf(path: string, q: string): number {
  const low = path.toLowerCase()
  const slash = low.lastIndexOf('/')
  const name = slash >= 0 ? low.slice(slash + 1) : low
  const ni = name.indexOf(q)
  if (ni >= 0) return 3000 - ni * 3 - (name.length - q.length)
  const pi = low.indexOf(q)
  if (pi >= 0) return 1500 - pi
  let pos = 0
  let sc = 0
  let last = -2
  for (const ch of q) {
    const k = low.indexOf(ch, pos)
    if (k < 0) return -1
    sc += k === last + 1 ? 8 : 0
    last = k
    pos = k + 1
  }
  return sc
}

const items = computed<Item[]>(() => {
  const q = query.value.trim().toLowerCase()
  if (!q) return recentThenAll()
  const scored: { rel: string; s: number }[] = []
  for (const rel of files.value) {
    const s = scoreOf(rel, q)
    if (s >= 0) scored.push({ rel, s })
  }
  scored.sort((a, b) => b.s - a.s)
  return scored.slice(0, 60).map((x) => splitItem(x.rel))
})

/**
 * 无输入时的列表：最近打开优先，剩下的按索引顺序补齐。
 *
 * 「最近」只保留还在索引里的路径：文件被删掉、或换了根之后那些记录点开就是一条
 * 错误提示，与其让用户撞一次不如直接过滤掉。
 */
function recentThenAll(): Item[] {
  const known = new Set(files.value)
  const out: Item[] = []
  const seen = new Set<string>()
  for (const abs of readRecent()) {
    const rel = relUnder(props.root, abs)
    if (!rel || !known.has(rel) || seen.has(rel)) continue
    seen.add(rel)
    out.push({ ...splitItem(rel), recent: true })
    if (out.length >= 20) break
  }
  for (const rel of files.value) {
    if (out.length >= 60) break
    if (seen.has(rel)) continue
    out.push(splitItem(rel))
  }
  return out
}

watch(items, () => {
  index.value = 0
})

function move(delta: number) {
  const n = items.value.length
  if (!n) return
  index.value = (index.value + delta + n) % n
  void nextTick(() => {
    const row = listRef.value?.children[index.value] as HTMLElement | undefined
    row?.scrollIntoView({ block: 'nearest' })
  })
}

function choose(it: Item | undefined) {
  if (!it) return
  const sep = props.root.includes('\\') ? '\\' : '/'
  const base = props.root.replace(/[\\/]+$/, '')
  emit('open', base + sep + it.rel.replace(/\//g, sep))
}

function onKey(e: KeyboardEvent) {
  if (e.key === 'ArrowDown') {
    e.preventDefault()
    move(1)
  } else if (e.key === 'ArrowUp') {
    e.preventDefault()
    move(-1)
  } else if (e.key === 'Enter') {
    e.preventDefault()
    choose(items.value[index.value])
  } else if (e.key === 'Escape') {
    e.preventDefault()
    emit('close')
  }
}

onMounted(async () => {
  await ensureIndex()
  await nextTick()
  inputRef.value?.focus()
})
</script>

<template>
  <div class="qo-mask" @click.self="emit('close')">
    <div class="qo">
      <div class="qo-top">
        <input
          ref="inputRef"
          v-model="query"
          class="qo-input"
          type="text"
          spellcheck="false"
          :placeholder="t('editorQuickOpenPlaceholder')"
          @keydown="onKey"
        />
        <Loader v-if="loading" :size="13" class="qo-spin" />
      </div>

      <div v-if="items.length" ref="listRef" class="qo-list">
        <button
          v-for="(it, i) in items"
          :key="it.rel"
          type="button"
          class="qo-row"
          :class="{ 'is-on': i === index }"
          @mouseenter="index = i"
          @click="choose(it)"
        >
          <FileIcon :name="it.name" :size="14" class="qo-icon" />
          <span class="qo-name">{{ it.name }}</span>
          <span v-if="it.dir" class="qo-dir">{{ it.dir }}</span>
          <Clock v-if="it.recent" :size="11" class="qo-recent" :title="t('editorQuickOpenRecent')" />
        </button>
      </div>
      <div v-else class="qo-empty">
        {{ loading ? t('loading') : t('editorQuickOpenEmpty') }}
      </div>

      <div class="qo-foot">
        <span>{{ t('editorQuickOpenHint') }}</span>
        <span v-if="truncated" class="qo-warn">{{ t('editorIndexTruncated') }}</span>
      </div>
    </div>
  </div>
</template>

<style scoped>
.qo-mask {
  position: absolute;
  inset: 0;
  z-index: 60;
  display: flex;
  align-items: flex-start;
  justify-content: center;
  padding-top: 64px;
  /* 遮罩刻意透明：它只负责「点外面关闭」，不负责压暗。压暗会把编辑器内容
     整片变灰，而浮层自己已经有边框和阴影，层级已经清楚了。 */
  background: transparent;
}

.qo {
  width: 560px;
  max-width: calc(100% - 40px);
  max-height: calc(100% - 120px);
  display: flex;
  flex-direction: column;
  background: var(--color-popover-bg);
  border: 1px solid var(--color-border);
  border-radius: var(--radius-md);
  box-shadow: var(--shadow-lg);
  overflow: hidden;
}

.qo-top {
  flex: none;
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 10px 12px;
  border-bottom: 1px solid var(--color-border-light);
}

.qo-input {
  flex: 1;
  min-width: 0;
  height: 30px;
  padding: 0 10px;
  border: 1px solid var(--color-border);
  border-radius: var(--radius-sm);
  background: var(--color-bg-primary);
  color: var(--color-text-primary);
  font-family: inherit;
  font-size: var(--text-sm);
  outline: none;
}

.qo-input:focus {
  border-color: var(--color-border-focus-soft);
}

.qo-list {
  flex: 1;
  min-height: 0;
  overflow: auto;
  padding: 4px;
}

.qo-row {
  display: flex;
  align-items: baseline;
  gap: 7px;
  width: 100%;
  padding: 5px 8px;
  border: none;
  border-radius: var(--radius-sm);
  background: transparent;
  color: var(--color-text-secondary);
  font-family: inherit;
  font-size: var(--text-sm);
  text-align: left;
  cursor: pointer;
}

/* 行是 baseline 对齐（名字与路径要对齐），图标得自己居中，否则会被基线顶高 */
.qo-icon {
  align-self: center;
}

.qo-row.is-on {
  background: var(--color-accent-bg);
  color: var(--color-accent-ink);
}

.qo-name {
  flex: none;
  max-width: 60%;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.qo-dir {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  color: var(--color-text-muted);
  font-size: var(--text-xs);
}

/* 最近打开的小时钟：靠右贴边，不参与名字/目录的宽度竞争 */
.qo-recent {
  flex: none;
  align-self: center;
  color: var(--color-text-muted);
  opacity: 0.8;
}

.qo-empty {
  padding: 26px 12px;
  color: var(--color-text-muted);
  font-size: var(--text-xs);
  text-align: center;
}

.qo-foot {
  flex: none;
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
  padding: 6px 12px;
  border-top: 1px solid var(--color-border-light);
  color: var(--color-text-muted);
  font-size: var(--text-xs);
}

.qo-warn {
  color: var(--color-warning-ink);
}

.qo-spin {
  animation: qo-spin 0.9s linear infinite;
}

@keyframes qo-spin {
  to { transform: rotate(360deg); }
}
</style>
