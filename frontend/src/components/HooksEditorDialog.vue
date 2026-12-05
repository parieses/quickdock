<script setup lang="ts">
/**
 * 当前工作目录的 hooks.json 编辑弹窗。
 *
 * 六个阶段（afterEdit / beforeCommand / sessionStart / beforeTool / afterTool /
 * stop）各是一份命令列表，整份配置一个 JSON 参数交给 AISaveHooks。
 * 只改命令列表，绝不碰批准状态：AISaveHooks 的 Go 实现也不动批准，保存后用户
 * 仍需在父组件（AIPage）显式批准，这些命令才会运行。
 * 挂载由父级 v-if 控制；保存成功 emit('saved') 让父级重读 AIGetHooks。
 */
import { inject, reactive, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { Plus, Trash2 } from '@lucide/vue'
import QdModal from './QdModal.vue'
import { AISaveHooks } from '../../bindings/quickdock/services/ai/aiservice'
import type { AIHooksInfo } from '../types/ai'
import { unwrap } from '../utils/api'
import { getErrorMessage } from '../utils/error'
import { logErr } from '../utils/logger'

import { reportError } from '../utils/reportError'
const props = defineProps<{ cwd: string; hooks: AIHooksInfo | null }>()
const emit = defineEmits<{
  (e: 'update:modelValue', v: boolean): void
  (e: 'saved'): void
}>()
const { t } = useI18n()
const toast = inject<{ error: (m: string) => void; success: (m: string) => void }>('toast')!

// 阶段清单：顺序即编辑界面展示顺序，key 与 hooks.json 的键一致。
const phaseKeys = ['afterEdit', 'beforeCommand', 'sessionStart', 'beforeTool', 'afterTool', 'stop'] as const
type PhaseKey = (typeof phaseKeys)[number]

const lists = reactive<Record<PhaseKey, string[]>>({
  afterEdit: [...(props.hooks?.afterEdit || [])],
  beforeCommand: [...(props.hooks?.beforeCommand || [])],
  sessionStart: [...(props.hooks?.sessionStart || [])],
  beforeTool: [...(props.hooks?.beforeTool || [])],
  afterTool: [...(props.hooks?.afterTool || [])],
  stop: [...(props.hooks?.stop || [])],
})
const busy = ref(false)
const err = ref('')

function addCmd(key: PhaseKey) { lists[key].push('') }
function removeCmd(key: PhaseKey, i: number) { lists[key].splice(i, 1) }

async function save() {
  if (busy.value) return
  // trim + 去空行：空命令会被后端当成一条永远在跑空程序的钩子，没意义。
  const clean: Record<string, string[]> = {}
  for (const k of phaseKeys) {
    clean[k] = lists[k].map((s) => s.trim()).filter(Boolean)
  }
  busy.value = true
  err.value = ''
  try {
    unwrap(await AISaveHooks(props.cwd, JSON.stringify(clean)))
    toast.success(t('hooksSaved'))
    emit('saved')
    emit('update:modelValue', false)
  } catch (e) {
    logErr('hooksEditor.save', e)
    err.value = getErrorMessage(e)
    reportError(e, 'HooksEditorDialog.save')
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <QdModal
    :model-value="true"
    :title="t('hooksEditorTitle')"
    width="560px"
    @update:model-value="emit('update:modelValue', $event)"
  >
    <div class="hooks-meta">
      <div>{{ t('hooksEditorCwd') }}：{{ props.cwd || '-' }}</div>
      <div>{{ t('hooksEditorPath') }}：{{ props.hooks?.path || t('hooksEditorNoFile') }}</div>
      <div>
        {{ t('hooksEditorApproval') }}：
        <span :class="props.hooks?.approved ? 'hooks-badge ok' : 'hooks-badge warn'">
          {{ props.hooks?.approved ? t('hooksEditorApproved') : t('hooksEditorNotApproved') }}
        </span>
      </div>
    </div>

    <p class="hooks-warning">{{ t('hooksEditWarning') }}</p>

    <div v-for="k in phaseKeys" :key="k" class="hooks-list">
      <div class="hooks-list-head">
        {{ t('hooksEditorPhase_' + k) }}
        <span class="hooks-list-desc">{{ t('hooksEditorPhaseDesc_' + k) }}</span>
      </div>
      <div v-for="(cmd, i) in lists[k]" :key="k + i" class="hooks-row">
        <input v-model="lists[k][i]" class="qd-input hooks-input" :placeholder="t('hooksEditorCmdPh')" />
        <button class="qd-icon-btn" :title="t('delete')" @click="removeCmd(k, i)"><Trash2 :size="14" /></button>
      </div>
      <button class="qd-btn qd-btn-sm hooks-add" @click="addCmd(k)"><Plus :size="12" />{{ t('add') }}</button>
    </div>

    <p v-if="err" class="hooks-err">{{ err }}</p>

    <template #footer>
      <button class="qd-btn" @click="emit('update:modelValue', false)">{{ t('cancel') }}</button>
      <button class="qd-btn qd-btn-primary" :disabled="busy" @click="save">{{ t('save') }}</button>
    </template>
  </QdModal>
</template>

<style scoped>
.hooks-meta { padding: var(--space-3) var(--space-4); border-radius: var(--radius-sm); background: var(--color-bg-tertiary); font-size: var(--text-xs); line-height: 1.7; color: var(--color-text-secondary); word-break: break-all; }
.hooks-badge { padding: 0 var(--space-2); border-radius: var(--radius-xs); }
.hooks-badge.ok { color: var(--color-success-ink); background: var(--color-success-bg); }
.hooks-badge.warn { color: var(--color-warning-ink); background: var(--color-warning-bg); }
.hooks-warning { margin: var(--space-4) 0; padding: var(--space-3) var(--space-4); border: 1px solid var(--color-danger-border); border-radius: var(--radius-sm); background: var(--color-danger-bg); color: var(--color-text-primary); font-size: var(--text-sm); line-height: 1.6; }
.hooks-list { margin-top: var(--space-5); }
.hooks-list-head { margin-bottom: var(--space-3); font-size: var(--text-sm); font-weight: 600; color: var(--color-text-primary); }
.hooks-list-desc { margin-left: var(--space-2); font-size: var(--text-xs); font-weight: 400; color: var(--color-text-secondary); }
.hooks-row { display: flex; align-items: center; gap: var(--space-2); margin-bottom: var(--space-2); }
.hooks-input { flex: 1; min-width: 0; font-family: var(--font-mono); }
.hooks-add { margin-top: var(--space-1); }
.hooks-err { margin: var(--space-4) 0 0; padding: var(--space-3) var(--space-4); border-radius: var(--radius-sm); background: var(--color-danger-bg); color: var(--color-danger-ink); font-size: var(--text-sm); word-break: break-all; }
</style>
