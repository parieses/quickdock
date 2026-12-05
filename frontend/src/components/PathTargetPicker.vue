<script setup lang="ts">
// PathTargetPicker —— 「路径」目标选择器：手输 + 系统对话框二选一。
//
// 与 AppTargetPicker 的分工：那个是「程序路径」（还带已装应用扫描），
// 这里只处理纯路径（文件 / 文件夹），没有候选列表，只多一个浏览按钮。
// 之所以单独一个组件而不是各处手写：新建项目（值 / 工作目录）、
// 定时任务工作目录都要同一套交互，且后端已就绪（SelectLocalFile /
// SelectLocalDirectory，取消返回空串且 Code=0，不是错误）。
import { useI18n } from 'vue-i18n'
import { unwrap } from '../utils/api'
import { SelectLocalDirectory, SelectLocalFile } from '../../bindings/quickdock/services/appservice'
import { FolderOpen, FileSearch } from '@lucide/vue'
import { reportError } from '../utils/reportError'

const props = withDefaults(defineProps<{
  modelValue: string
  /** file = 选单个文件；dir = 选文件夹。决定弹哪个系统对话框。 */
  mode: 'file' | 'dir'
  placeholder?: string
}>(), {
  placeholder: '',
})

const emit = defineEmits<{
  (e: 'update:modelValue', v: string): void
}>()

const { t } = useI18n()

async function browse() {
  try {
    const isDir = props.mode === 'dir'
    const title = t(isDir ? 'pathPickDirTitle' : 'pathPickFileTitle')
    const p = unwrap<string>(
      await (isDir ? SelectLocalDirectory(title) : SelectLocalFile(title)),
    ) ?? ''
    // 取消时后端返回空串：不要清掉用户已经手输/选过的内容
    if (p) emit('update:modelValue', p)
  } catch (e) {
    reportError(e, 'PathTargetPicker.browse')
  }
}

function onInput(e: Event) {
  emit('update:modelValue', (e.target as HTMLInputElement).value)
}
</script>

<template>
  <div class="path-picker">
    <input
      class="path-input"
      :value="modelValue"
      :placeholder="placeholder"
      spellcheck="false"
      @input="onInput"
    />
    <button
      type="button"
      class="path-browse"
      :title="t(mode === 'dir' ? 'pathPickDirTitle' : 'pathPickFileTitle')"
      @click="browse"
    >
      <FolderOpen v-if="mode === 'dir'" :size="14" />
      <FileSearch v-else :size="14" />
    </button>
  </div>
</template>

<style scoped>
/* 输入框与浏览按钮同一行：按钮贴右侧、等高于输入框，手输路径时右侧不空一块。
   配色与 .field-input 完全一致（每个调用方都有自己的一套 field 样式，
   这里自带一份，免得组件库再多一个「输入框皮肤」变体）。 */
.path-picker {
  display: flex;
  align-items: stretch;
  gap: var(--space-3);
}
.path-input {
  flex: 1;
  min-width: 0;
  padding: var(--space-4) var(--space-5);
  border: 1px solid var(--color-border);
  border-radius: var(--radius-sm);
  background: var(--color-bg-tertiary);
  color: var(--color-text-primary);
  font-size: var(--text-md);
  font-family: inherit;
  outline: none;
  transition: border-color 0.12s;
}
.path-input:focus { border-color: var(--color-border-focus-soft); }
.path-input::placeholder { color: var(--color-text-disabled); }
.path-browse {
  flex: none;
  width: 36px;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  border: 1px solid var(--color-border);
  border-radius: var(--radius-sm);
  background: var(--color-bg-active);
  color: var(--color-text-muted);
  cursor: pointer;
  transition: background-color 0.12s, color 0.12s, border-color 0.12s;
}
.path-browse:hover {
  background: var(--color-bg-hover);
  color: var(--color-text-primary);
  border-color: var(--color-border-focus-soft);
}
</style>
