<script setup lang="ts">
/**
 * 右侧面板「工作空间」标签：当前会话工作目录的一层懒加载文件树。
 * 点目录展开、点文件回传路径由面板打开成文件标签；不做新建/改名/删除/拖拽，
 * 这里只需要「看目录 + 打开文件」。
 */
import { computed, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { ChevronDown, ChevronRight, FileText, Folder, FolderOpen } from '@lucide/vue'
import { AIListWorkspaceDir } from '../../bindings/quickdock/services/ai/aiservice'
import { unwrap } from '../utils/api'
import { getErrorMessage } from '../utils/error'
import { reportError } from '../utils/reportError'

interface WsEntry { name: string; path: string; isDir: boolean; size: number; modTime: string }

const props = defineProps<{ root: string }>()
const emit = defineEmits<{ (e: 'open-file', path: string): void }>()
const { t } = useI18n()

const rootEntries = ref<WsEntry[]>([])
const loading = ref(false)
const err = ref('')
const expanded = ref<Record<string, boolean>>({})
const children = ref<Record<string, WsEntry[]>>({})

async function loadDir(path: string): Promise<WsEntry[]> {
  return unwrap<WsEntry[]>(await AIListWorkspaceDir(path, true)) ?? []
}

async function reload() {
  if (!props.root) { rootEntries.value = []; return }
  loading.value = true
  err.value = ''
  expanded.value = {}
  children.value = {}
  try {
    rootEntries.value = await loadDir(props.root)
  } catch (e) {
    rootEntries.value = []
    err.value = getErrorMessage(e)
    reportError(e, 'AiSideWorkspace.reload')
  } finally {
    loading.value = false
  }
}

async function toggle(entry: WsEntry) {
  if (!entry.isDir) {
    emit('open-file', entry.path)
    return
  }
  if (expanded.value[entry.path]) {
    expanded.value[entry.path] = false
    return
  }
  expanded.value[entry.path] = true
  if (!children.value[entry.path]) {
    try {
      children.value[entry.path] = await loadDir(entry.path)
    } catch (e) {
      children.value[entry.path] = []
      reportError(e, 'AiSideWorkspace.toggle')
    }
  }
}

// 展开态展平成一层列表，避免递归组件为了一个纯展示树再带一整套编辑状态
const rows = computed(() => {
  const out: { entry: WsEntry; depth: number }[] = []
  const walk = (list: WsEntry[], depth: number) => {
    for (const e of list) {
      out.push({ entry: e, depth })
      if (e.isDir && expanded.value[e.path]) walk(children.value[e.path] ?? [], depth + 1)
    }
  }
  walk(rootEntries.value, 0)
  return out
})

watch(() => props.root, reload)
onMounted(reload)
</script>

<template>
  <div class="ai-side-workspace">
    <div class="ai-side-ws-bar" :title="props.root">{{ props.root }}</div>
    <div v-if="loading" class="ai-side-ws-empty qd-empty">{{ t('aiPreviewLoading') }}</div>
    <div v-else-if="err" class="ai-side-ws-empty qd-empty">{{ err }}</div>
    <div v-else-if="!rows.length" class="ai-side-ws-empty qd-empty">{{ t('aiSideWorkspaceEmpty') }}</div>
    <div v-else class="ai-side-ws-list">
      <button
        v-for="row in rows"
        :key="row.entry.path"
        class="ai-side-ws-row"
        :title="row.entry.path"
        :style="{ paddingLeft: `${8 + row.depth * 14}px` }"
        @click="toggle(row.entry)"
      >
        <ChevronDown v-if="row.entry.isDir && expanded[row.entry.path]" :size="12" />
        <ChevronRight v-else-if="row.entry.isDir" :size="12" />
        <FolderOpen v-if="row.entry.isDir && expanded[row.entry.path]" :size="13" class="ai-ws-ico" />
        <Folder v-else-if="row.entry.isDir" :size="13" class="ai-ws-ico" />
        <FileText v-else :size="13" class="ai-ws-ico" />
        <span class="ai-side-ws-name">{{ row.entry.name }}</span>
      </button>
    </div>
  </div>
</template>

<style scoped>
.ai-side-workspace { display: flex; flex-direction: column; height: 100%; min-height: 0; overflow: hidden; }
.ai-side-ws-bar {
  padding: var(--space-2) var(--space-4);
  border-bottom: 1px solid var(--color-border);
  font-size: var(--text-caption); color: var(--color-text-muted);
  overflow: hidden; text-overflow: ellipsis; white-space: nowrap;
}
.ai-side-ws-list { flex: 1; overflow: auto; padding: var(--space-2) 0; }
.ai-side-ws-row {
  display: flex; align-items: center; gap: var(--space-2);
  width: 100%; height: 28px; padding-right: var(--space-4);
  border: 0; background: none; color: var(--color-text-secondary);
  font-family: inherit; font-size: var(--text-sm); text-align: left; cursor: pointer;
}
/* 动态缩进按层级算，属运行时计算值（AGENTS R7 例外） */
.ai-side-ws-row:hover { background: var(--color-bg-hover); color: var(--color-text-primary); }
.ai-ws-ico { flex: 0 0 auto; color: var(--color-text-muted); }
.ai-side-ws-name { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.ai-side-ws-empty { padding: var(--space-6); }
</style>
