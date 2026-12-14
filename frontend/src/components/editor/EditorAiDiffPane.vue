<script setup lang="ts">
/**
 * AI 写文件后的逐 hunk 处理面板。
 *
 * 与 AI 卡片里的 diff 不同：那边只是「看」，这里要决定「留哪几处」。
 * 勾选只在本地算预览文本（utils/aiDiffApply），点「应用到文件」才走一次
 * 普通 EditorSave——摘要校验、编码/EOL 保持、本地历史快照全都复用既有链路，
 * 不另开一条写盘旁路。
 */
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { AlertTriangle, Check, ExternalLink, RotateCcw, X } from '@lucide/vue'
import type { AiDiffHunk } from '../../utils/aiDiffApply'
import { applyAiReverts, hunkDiffText, parseAiHunks } from '../../utils/aiDiffApply'
import EditorDiffTable from './EditorDiffTable.vue'

const props = defineProps<{
  path: string
  diff: string
  /** AI 写完时的文件正文（撤销 hunk 的基线） */
  base: string
}>()

const emit = defineEmits<{
  (e: 'apply', text: string): void
  (e: 'open-source'): void
  (e: 'close'): void
}>()

const { t } = useI18n()
const hunks = computed<AiDiffHunk[]>(() => parseAiHunks(props.diff))
const name = computed(() => props.path.split(/[\\/]/).pop() || 'file')

/** 勾掉的 hunk 序号。Set 不是响应式的，每次赋值换新 Set */
const rejected = ref<Set<number>>(new Set())
function toggle(h: AiDiffHunk, revert: boolean) {
  const next = new Set(rejected.value)
  if (revert) next.add(h.index)
  else next.delete(h.index)
  rejected.value = next
}

const preview = computed(() => applyAiReverts(props.base, props.diff, [...rejected.value]))
const reverting = computed(() => rejected.value.size)

function apply() {
  if (!reverting.value || preview.value.failed.length) return
  emit('apply', preview.value.text)
}
</script>

<template>
  <div class="aidiff">
    <div class="aidiff-head">
      <span class="aidiff-title">{{ t('editorAiDiffTitle') }}</span>
      <span class="aidiff-path" :title="path">{{ name }}</span>
      <span class="aidiff-grow"></span>
      <button type="button" class="aidiff-ic" :title="t('editorScmDiffOpenSource')" @click="emit('open-source')">
        <ExternalLink :size="13" />
      </button>
      <button type="button" class="aidiff-ic" :title="t('close')" @click="emit('close')">
        <X :size="14" />
      </button>
    </div>

    <div class="aidiff-body">
      <div v-if="!hunks.length" class="aidiff-state">{{ t('editorAiDiffEmpty') }}</div>
      <div v-for="h in hunks" :key="h.index" class="aidiff-hunk">
        <div class="aidiff-hunk-head">
          <span class="aidiff-hunk-label">{{ t('editorAiDiffHunk', { n: h.index + 1, line: h.newStart }) }}</span>
          <span class="aidiff-grow"></span>
          <span v-if="!rejected.has(h.index)" class="aidiff-keep">
            <Check :size="12" />{{ t('editorAiDiffKeep') }}
          </span>
          <template v-else>
            <span class="aidiff-reverted">{{ t('editorAiDiffReverted') }}</span>
            <button type="button" class="aidiff-btn" @click="toggle(h, false)">
              <RotateCcw :size="12" />{{ t('editorAiDiffRestore') }}
            </button>
          </template>
          <button
            v-if="!rejected.has(h.index)" type="button" class="aidiff-btn is-revert"
            :title="t('editorAiDiffRevert')" @click="toggle(h, true)"
          >{{ t('editorAiDiffRevert') }}</button>
        </div>
        <EditorDiffTable :diff="hunkDiffText(h, name)" />
      </div>
    </div>

    <div class="aidiff-foot">
      <span v-if="preview.failed.length" class="aidiff-warn">
        <AlertTriangle :size="13" />
        {{ t('editorAiDiffFailed', { n: preview.failed.length }) }}
      </span>
      <span v-else-if="reverting" class="aidiff-count">{{ t('editorAiDiffWillRevert', { n: reverting }) }}</span>
      <span v-else class="aidiff-count">{{ t('editorAiDiffHint') }}</span>
      <span class="aidiff-grow"></span>
      <button
        type="button" class="qd-btn qd-btn-sm qd-btn-primary"
        :disabled="!reverting || !!preview.failed.length" @click="apply"
      >{{ t('editorAiDiffApply') }}</button>
    </div>
  </div>
</template>

<style scoped>
.aidiff { flex: 1; min-height: 0; display: flex; flex-direction: column; background: var(--color-bg-primary); }
.aidiff-head {
  flex: none; display: flex; align-items: center; gap: 8px; height: 30px; padding: 0 8px;
  border-bottom: 1px solid var(--color-border-light); color: var(--color-text-secondary);
}
.aidiff-title { font-size: var(--text-sm); font-weight: 500; }
.aidiff-path {
  min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap;
  color: var(--color-text-muted); font-size: var(--text-xs);
}
.aidiff-grow { flex: 1; }
.aidiff-ic {
  flex: none; width: 22px; height: 22px; display: inline-flex; align-items: center; justify-content: center;
  border: none; border-radius: var(--radius-sm); background: transparent;
  color: var(--color-text-muted); cursor: pointer;
}
.aidiff-ic:hover { background: var(--color-bg-hover); color: var(--color-text-primary); }
.aidiff-body { flex: 1; min-height: 0; overflow-y: auto; padding: 6px; }
.aidiff-state {
  display: flex; align-items: center; justify-content: center; min-height: 80px;
  color: var(--color-text-muted); font-size: var(--text-xs);
}
.aidiff-hunk {
  display: flex; flex-direction: column; min-height: 120px; max-height: 42vh;
  margin-bottom: 6px; border: 1px solid var(--color-border);
  border-radius: var(--radius-sm); overflow: hidden; background: var(--color-card-bg);
}
.aidiff-hunk-head {
  flex: none; display: flex; align-items: center; gap: 5px; height: 28px; padding: 0 6px;
  border-bottom: 1px solid var(--color-border-light); background: var(--color-bg-secondary);
}
.aidiff-hunk-label { color: var(--color-text-secondary); font-size: var(--text-xs); }
.aidiff-btn {
  display: inline-flex; align-items: center; gap: 3px; height: 20px; padding: 0 6px;
  border: 1px solid var(--color-border); border-radius: var(--radius-sm);
  background: transparent; color: var(--color-text-secondary);
  font-family: inherit; font-size: var(--text-2xs); cursor: pointer;
}
.aidiff-btn:hover { background: var(--color-bg-hover); color: var(--color-text-primary); }
.aidiff-keep {
  display: inline-flex; align-items: center; gap: 3px;
  color: var(--color-accent-ink); font-size: var(--text-2xs);
}
.aidiff-btn.is-revert { color: var(--color-danger-ink); }
.aidiff-reverted { color: var(--color-text-muted); font-size: var(--text-2xs); }
.aidiff-foot {
  flex: none; display: flex; align-items: center; gap: 8px; min-height: 36px; padding: 4px 8px;
  border-top: 1px solid var(--color-border-light); background: var(--color-bg-secondary);
}
.aidiff-count { color: var(--color-text-muted); font-size: var(--text-xs); }
.aidiff-warn {
  display: inline-flex; align-items: center; gap: 5px;
  color: var(--color-danger-ink); font-size: var(--text-xs);
}
</style>
