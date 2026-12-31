<script setup lang="ts">
/**
 * 右侧面板「变更」标签：当前工作目录的 git 工作区 diff。
 * 数据源复用 GitWorkingDiff（暂存 + 未暂存 + 未跟踪），解析复用 utils/editorDiff，
 * 左侧文件清单 + 右侧统一 diff 视图，与 GitPage 改动视图同口径。
 */
import { computed, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { FileCode2 } from '@lucide/vue'
import { GitWorkingDiff } from '../../bindings/quickdock/services/git/gitservice'
import { unwrap } from '../utils/api'
import { getErrorMessage } from '../utils/error'
import { parseDiffBlocks } from '../utils/editorDiff'
import { reportError } from '../utils/reportError'

const props = defineProps<{ root: string }>()
const { t } = useI18n()

const diffText = ref('')
const loading = ref(false)
const err = ref('')
const selected = ref('')

const blocks = computed(() => parseDiffBlocks(diffText.value))
const files = computed(() => blocks.value.map((b) => {
  let add = 0
  let del = 0
  for (const l of b.lines) {
    if (l.cls === 'add') add++
    else if (l.cls === 'del') del++
  }
  return { path: b.path, name: b.path.split('/').pop() || b.path, add, del }
}))
const activeBlock = computed(() => blocks.value.find((b) => b.path === selected.value) ?? blocks.value[0] ?? null)

// 统一视图按 hunk 起点跟行号，meta 行（文件头）不占行号
const activeLines = computed(() => {
  let ln = 0
  let rn = 0
  return (activeBlock.value?.lines ?? []).map((l) => {
    if (l.cls === 'hunk') {
      const m = /^@@ -(\d+)(?:,\d+)? \+(\d+)(?:,\d+)? @@/.exec(l.text)
      if (m) { ln = Number(m[1]); rn = Number(m[2]) }
      return { cls: l.cls, text: l.text, no: '' }
    }
    if (l.cls === 'meta') return { cls: l.cls, text: l.text, no: '' }
    if (l.cls === 'del') return { cls: l.cls, text: l.text.slice(1), no: ln++ }
    if (l.cls === 'add') return { cls: l.cls, text: l.text.slice(1), no: rn++ }
    ln++
    return { cls: l.cls, text: l.text.slice(1), no: rn++ }
  })
})

async function reload() {
  if (!props.root) { diffText.value = ''; return }
  loading.value = true
  err.value = ''
  try {
    const res = unwrap<{ diff: string }>(await GitWorkingDiff(props.root))
    diffText.value = res?.diff ?? ''
    selected.value = ''
  } catch (e) {
    diffText.value = ''
    err.value = getErrorMessage(e)
    reportError(e, 'AiSideChanges.reload')
  } finally {
    loading.value = false
  }
}

watch(() => props.root, reload)
onMounted(reload)
</script>

<template>
  <div class="ai-side-changes">
    <div v-if="loading" class="ai-side-ch-empty qd-empty">{{ t('aiPreviewLoading') }}</div>
    <div v-else-if="err" class="ai-side-ch-empty qd-empty">{{ err }}</div>
    <div v-else-if="!files.length" class="ai-side-ch-empty qd-empty">{{ t('aiSideChangesEmpty') }}</div>
    <div v-else class="ai-side-ch-body">
      <div class="ai-side-ch-files">
        <button
          v-for="f in files"
          :key="f.path"
          class="ai-side-ch-file"
          :class="{ active: activeBlock?.path === f.path }"
          :title="f.path"
          @click="selected = f.path"
        >
          <FileCode2 :size="13" class="ai-ch-ico" />
          <span class="ai-ch-name">{{ f.name }}</span>
          <span v-if="f.add" class="ai-ch-add">+{{ f.add }}</span>
          <span v-if="f.del" class="ai-ch-del">-{{ f.del }}</span>
        </button>
      </div>
      <div class="ai-side-ch-diff">
        <div class="ai-side-ch-diffhead" :title="activeBlock?.path">{{ activeBlock?.path }}</div>
        <div class="ai-side-ch-lines">
          <div v-for="(l, i) in activeLines" :key="i" :class="['ai-ch-line', l.cls]">
            <span class="ai-ch-ln">{{ l.no }}</span>
            <span class="ai-ch-text">{{ l.text }}</span>
          </div>
        </div>
      </div>
    </div>
  </div>
</template>

<style scoped>
.ai-side-changes { display: flex; flex-direction: column; height: 100%; min-height: 0; overflow: hidden; }
.ai-side-ch-body { display: flex; flex: 1; min-height: 0; }
.ai-side-ch-files {
  width: 150px; flex: 0 0 150px; overflow: auto;
  border-right: 1px solid var(--color-border); padding: var(--space-2) 0;
}
.ai-side-ch-file {
  display: flex; align-items: center; gap: var(--space-2);
  width: 100%; height: 28px; padding: 0 var(--space-3);
  border: 0; background: none; color: var(--color-text-secondary);
  font-family: inherit; font-size: var(--text-xs); text-align: left; cursor: pointer;
}
.ai-side-ch-file:hover { background: var(--color-bg-hover); color: var(--color-text-primary); }
.ai-side-ch-file.active { background: var(--color-bg-active); color: var(--color-text-primary); }
.ai-ch-ico { flex: 0 0 auto; color: var(--color-text-muted); }
.ai-ch-name { flex: 1; min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.ai-ch-add { color: var(--color-success-ink); font-variant-numeric: tabular-nums; }
.ai-ch-del { color: var(--color-danger-ink); font-variant-numeric: tabular-nums; }
.ai-side-ch-diff { flex: 1; min-width: 0; display: flex; flex-direction: column; overflow: hidden; }
.ai-side-ch-diffhead {
  padding: var(--space-2) var(--space-3);
  border-bottom: 1px solid var(--color-border);
  font-size: var(--text-caption); color: var(--color-text-muted);
  overflow: hidden; text-overflow: ellipsis; white-space: nowrap;
}
.ai-side-ch-lines { flex: 1; overflow: auto; font-family: var(--font-mono); font-size: var(--text-xs); line-height: 1.6; }
.ai-ch-line { display: flex; white-space: pre-wrap; word-break: break-all; }
.ai-ch-ln {
  flex: 0 0 40px; padding: 0 var(--space-2); text-align: right;
  color: var(--color-text-muted); background: var(--color-bg-secondary);
  border-right: 1px solid var(--color-border); user-select: none;
}
.ai-ch-text { flex: 1; min-width: 0; padding: 0 var(--space-3); }
.ai-ch-line.add { background: var(--color-success-bg); color: var(--color-success-ink); }
.ai-ch-line.del { background: var(--color-danger-bg); color: var(--color-danger-ink); }
.ai-ch-line.hunk { background: var(--color-bg-tertiary); color: var(--color-accent-ink); }
.ai-ch-line.meta { color: var(--color-text-muted); }
.ai-side-ch-empty { padding: var(--space-6); }
</style>
