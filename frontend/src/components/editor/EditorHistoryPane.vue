<script setup lang="ts">
/**
 * 单文件的本地历史面板：左侧版本列表，右侧「那一版 ↔ 当前磁盘」的对比。
 *
 * 数据是 services/editor.history 提供的多版本快照；diff 在前端算（见
 * utils/editorHistory），走 editorDiff 的并排解析，和「源代码管理」的 diff 视图
 * 同一套渲染规则。与 diff 标签的区别：那边比的是 git 的两个维度，这边比的是
 * 「我自己的上一次保存」——不要求文件在 git 仓库里。
 *
 * 恢复不直接写盘：把旧版正文填回当前标签，让用户确认后走正常 Ctrl+S（含摘要
 * 校验、编码/EOL 保持）。另开一条「恢复即覆盖」的旁路等于绕过保存的全部保护。
 */
import { computed, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { AlertTriangle, Clock, History, Loader, RotateCcw, Trash2, X } from '@lucide/vue'
import {
  EditorHistoryClear, EditorHistoryContent, EditorHistoryList,
} from '../../../bindings/quickdock/services/editor/editorservice'
import { unwrap } from '../../utils/api'
import { getErrorMessage } from '../../utils/error'
import { historyLabel, historyUnifiedDiff } from '../../utils/editorHistory'
import QdModal from '../QdModal.vue'
import EditorDiffTable from './EditorDiffTable.vue'

interface HistoryMeta {
  id: string
  savedAt: string
  size: number
  digest: string
  encoding: string
  eol: string
}
interface HistoryContent {
  id: string
  savedAt: string
  size: number
  encoding: string
  eol: string
  content: string
}

const props = defineProps<{
  /** 文件的绝对路径 */
  path: string
  /** 磁盘当前正文（新的一侧） */
  current: string
}>()
const emit = defineEmits<{
  /** 把某版正文恢复到编辑器（由页面写回 tab，不直接落盘） */
  (e: 'restore', content: string, encoding: string, eol: string): void
  (e: 'close'): void
}>()

const { t } = useI18n()

const items = ref<HistoryMeta[]>([])
const loading = ref(false)
const error = ref('')
const selectedId = ref('')
const content = ref<HistoryContent | null>(null)
const contentLoading = ref(false)
const confirmClear = ref(false)
const busy = ref(false)

const selected = computed(() => items.value.find((x) => x.id === selectedId.value) ?? null)

async function loadList() {
  loading.value = true
  error.value = ''
  try {
    const r = unwrap<{ items?: HistoryMeta[] }>(await EditorHistoryList(props.path))
    items.value = r?.items ?? []
    // 默认选最新一版：打开面板就是为了看「上一次保存前」的样子
    const keep = items.value.some((x) => x.id === selectedId.value) ? selectedId.value : ''
    selectedId.value = keep || items.value[0]?.id || ''
    if (!selectedId.value) content.value = null
  } catch (e) {
    error.value = getErrorMessage(e)
    items.value = []
  } finally {
    loading.value = false
  }
}

async function loadContent() {
  if (!selectedId.value) {
    content.value = null
    return
  }
  contentLoading.value = true
  try {
    const r = unwrap<HistoryContent>(await EditorHistoryContent(props.path, selectedId.value))
    content.value = r
  } catch (e) {
    error.value = getErrorMessage(e)
    content.value = null
  } finally {
    contentLoading.value = false
  }
}

const diff = computed(() => content.value
  ? historyUnifiedDiff(content.value.content, props.current, props.path.split(/[\\/]/).pop() || 'file')
  : null)

function pick(id: string) {
  if (id === selectedId.value) return
  selectedId.value = id
  void loadContent()
}

function restore() {
  if (!content.value) return
  emit('restore', content.value.content, content.value.encoding, content.value.eol)
}

async function clearAll() {
  if (busy.value) return
  busy.value = true
  try {
    unwrap(await EditorHistoryClear(props.path))
    confirmClear.value = false
    selectedId.value = ''
    content.value = null
    await loadList()
  } catch (e) {
    error.value = getErrorMessage(e)
  } finally {
    busy.value = false
  }
}

onMounted(() => {
  void loadList().then(() => void loadContent())
})
watch(() => props.path, () => {
  selectedId.value = ''
  content.value = null
  void loadList().then(() => void loadContent())
})
</script>

<template>
  <div class="hist">
    <div class="hist-head">
      <History :size="14" class="hist-head-icon" />
      <span class="hist-title">{{ t('editorHistoryTitle') }}</span>
      <span class="hist-grow"></span>
      <button
        v-if="items.length" type="button" class="hist-ic"
        :title="t('editorHistoryClear')" @click="confirmClear = true"
      ><Trash2 :size="13" /></button>
      <button type="button" class="hist-ic" :title="t('close')" @click="emit('close')">
        <X :size="14" />
      </button>
    </div>

    <div class="hist-body">
      <!-- 版本列表 -->
      <div class="hist-list">
        <div v-if="loading" class="hist-state"><Loader :size="14" class="hist-spin" /></div>
        <div v-else-if="!items.length" class="hist-state">{{ t('editorHistoryEmpty') }}</div>
        <button
          v-for="(it, i) in items" :key="it.id" type="button"
          class="hist-item" :class="{ 'is-on': it.id === selectedId }"
          @click="pick(it.id)"
        >
          <Clock :size="12" class="hist-item-icon" />
          <span class="hist-item-label">{{ historyLabel(it.savedAt, i) }}</span>
          <span class="hist-item-size">{{ it.size }} B</span>
        </button>
      </div>

      <!-- 对比区 -->
      <div class="hist-diff">
        <div v-if="error" class="hist-state hist-err"><AlertTriangle :size="14" />{{ error }}</div>
        <div v-else-if="!selected" class="hist-state">{{ t('editorHistoryPick') }}</div>
        <div v-else-if="contentLoading" class="hist-state"><Loader :size="15" class="hist-spin" /></div>
        <div v-else-if="!diff" class="hist-state">{{ t('editorHistoryEmpty') }}</div>
        <template v-else>
          <div class="hist-bar">
            <span class="hist-bar-label">{{ t('editorHistoryCompare', { at: historyLabel(selected.savedAt, 0) }) }}</span>
            <span class="hist-grow"></span>
            <button
              type="button" class="qd-btn qd-btn-sm qd-btn-primary"
              :disabled="!diff.diff" @click="restore"
            ><RotateCcw :size="12" />{{ t('editorHistoryRestore') }}</button>
          </div>
          <EditorDiffTable :diff="diff.diff" :degraded="diff.degraded" />
        </template>
      </div>
    </div>

    <QdModal
      v-if="confirmClear" :model-value="true" :title="t('editorHistoryClearTitle')"
      @update:model-value="confirmClear = false"
    >
      <p class="hist-modal-text">{{ t('editorHistoryClearBody') }}</p>
      <template #footer>
        <button class="qd-btn qd-btn-sm" type="button" @click="confirmClear = false">{{ t('cancel') }}</button>
        <button class="qd-btn qd-btn-sm qd-btn-danger" type="button" :disabled="busy" @click="clearAll">
          {{ t('editorHistoryClear') }}
        </button>
      </template>
    </QdModal>
  </div>
</template>

<style scoped>
.hist { flex: 1; min-height: 0; display: flex; flex-direction: column; background: var(--color-bg-primary); }
.hist-head {
  flex: none; display: flex; align-items: center; gap: 6px; height: 30px; padding: 0 8px;
  border-bottom: 1px solid var(--color-border-light); color: var(--color-text-secondary);
}
.hist-head-icon { color: var(--color-accent-ink); }
.hist-title { font-size: var(--text-sm); font-weight: 500; }
.hist-grow { flex: 1; }
.hist-ic {
  flex: none; width: 22px; height: 22px; display: inline-flex; align-items: center; justify-content: center;
  border: none; border-radius: var(--radius-sm); background: transparent;
  color: var(--color-text-muted); cursor: pointer;
}
.hist-ic:hover { background: var(--color-bg-hover); color: var(--color-text-primary); }
.hist-body { flex: 1; min-height: 0; display: flex; }
.hist-list {
  flex: none; width: 180px; min-height: 0; overflow-y: auto;
  border-right: 1px solid var(--color-border); padding: 4px; background: var(--color-bg-secondary);
}
.hist-item {
  display: flex; align-items: center; gap: 5px; width: 100%; height: 26px; padding: 0 6px;
  border: none; border-radius: var(--radius-sm); background: transparent;
  color: var(--color-text-secondary); font-family: inherit; font-size: var(--text-xs); text-align: left; cursor: pointer;
}
.hist-item:hover { background: var(--color-bg-hover); }
.hist-item.is-on { color: var(--color-accent-ink); background: var(--color-accent-bg); }
.hist-item-icon { flex: none; opacity: 0.7; }
.hist-item-label { flex: 1; font-variant-numeric: tabular-nums; }
.hist-item-size { flex: none; color: var(--color-text-muted); font-size: var(--text-2xs); }
.hist-diff { flex: 1; min-width: 0; min-height: 0; display: flex; flex-direction: column; }
.hist-bar {
  flex: none; display: flex; align-items: center; gap: 6px; height: 30px; padding: 0 8px;
  border-bottom: 1px solid var(--color-border-light);
}
.hist-bar-label { color: var(--color-text-muted); font-size: var(--text-xs); }
.hist-state {
  display: flex; align-items: center; justify-content: center; gap: 6px;
  min-height: 80px; padding: 18px 12px; color: var(--color-text-muted);
  font-size: var(--text-xs); text-align: center;
}
.hist-err { color: var(--color-danger-ink); }
.hist-modal-text { margin: 0; color: var(--color-text-secondary); font-size: var(--text-sm); line-height: 1.7; }
.hist-spin { animation: hist-spin 0.9s linear infinite; }
@keyframes hist-spin { to { transform: rotate(360deg); } }
</style>
