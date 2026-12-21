<script setup lang="ts">
/**
 * 模型选择胶囊：落地页与聊天区输入条共用。
 * 两处只有视觉档位不同（落地页透明 ghost / 聊天区实心 solid），
 * 选择行为与 emits 完全一致。
 *
 * 二级下拉：设置页勾选了多个模型的接入（models.length > 1）在这里展开成
 * optgroup 分组，组内是勾选的模型；切换某项即触发 pick-model（后端落库为
 * 该档案的当前模型）。只勾一个或没勾的接入保持旧行为：一个档案一个选项。
 *
 * 选项 value 统一编码为 `档案id|模型id`（单模型/未勾选的模型id为空串），
 * 选中态同样按这个口径拼出来——同一个档案下切模型时档案 id 不变，
 * 只有模型段变化。
 */
import { computed } from 'vue'
import type { AIProfile } from '../../bindings/quickdock/services/ai/models'

const props = defineProps<{
  profiles: AIProfile[]
  active: string
  // 当前会话在档案内选中的型号（空 = 跟随档案的 modelId）。
  // 必须校验它仍在该档案的启用列表里：档案改过或模型被下线时，
  // 拿一个不存在的型号去匹配 option 会让下拉框显示成空白。
  activeModel?: string
  title?: string
  variant?: 'ghost' | 'solid'
}>()

const emit = defineEmits<{
  (e: 'update:active', v: string): void
  (e: 'pick-model', v: string): void
  (e: 'model-change'): void
}>()

/** 档案没填显示名时，用模型 id 兜底：只留最后一段。
 *  注意多模型下拉刻意不走这里（见模板），那里必须显示完整 id 才能分清厂商。 */
function shortModel(m: string): string {
  const seg = (m || '').split('/').filter(Boolean)
  return seg.length ? seg[seg.length - 1] : m
}

function optValue(p: AIProfile, modelId?: string): string {
  return p.id + '|' + (modelId || '')
}

/** 当前选中项：档案 id + 该档案此刻生效的模型。
 *
 *  优先级：会话级选中型号 → 档案 modelId → Models[0]，与后端
 *  withConvModelOverride / activeModelEntry 的口径一致。会话级那一段必须
 *  校验仍在启用列表里——否则同一条档案下的两个会话会互相显示对方的型号。 */
const selectValue = computed(() => {
  const p = props.profiles.find((x) => x.id === props.active)
  const own = (props.activeModel || '').trim()
  const pick = own && p?.models?.some((m) => m.id === own)
    ? own
    : (p?.modelId || p?.models?.[0]?.id || '')
  return props.active + '|' + pick
})

function onChange(e: Event) {
  const v = (e.target as HTMLSelectElement).value
  const i = v.indexOf('|')
  const pid = i >= 0 ? v.slice(0, i) : v
  const mid = i >= 0 ? v.slice(i + 1) : ''
  emit('update:active', pid)
  emit('pick-model', mid)
  emit('model-change')
}
</script>

<template>
  <select
    class="ai-bit-model"
    :class="variant === 'ghost' ? 'is-ghost' : 'is-solid'"
    :value="selectValue"
    :title="title"
    @change="onChange"
  >
    <template v-for="p in profiles" :key="p.id">
      <optgroup v-if="(p.models?.length ?? 0) > 1" :label="p.name || shortModel(p.model)">
        <!-- 下拉选项显示完整 id（含 provider 前缀，如 maas/deepseek-v4.1-flash）：
             聚合网关下不同厂商常有同名模型，截成短名就分不清谁提供的（设置页也显示完整值）。 -->
        <option v-for="m in p.models" :key="m.id" :value="optValue(p, m.id)">{{ m.id }}</option>
      </optgroup>
      <option v-else :value="optValue(p)">{{ p.name || shortModel(p.model) }}</option>
    </template>
  </select>
</template>

<style scoped>
.ai-bit-model {
  box-sizing: border-box;
  height: 22px;
  max-width: 150px;
  min-width: 0;
  flex: 0 1 auto;
  padding: 0 var(--space-4);
  border-radius: var(--radius-full);
  font-size: var(--text-xs);
  font-family: inherit;
  cursor: pointer;
  text-overflow: ellipsis;
  transition: color var(--transition-fast), border-color var(--transition-fast),
    background-color var(--transition-fast);
}
.ai-bit-model.is-ghost {
  border: 1px solid transparent;
  background: transparent;
  /* 底栏这一排原来用 text-muted，在深色底上几乎看不清是「可点」的 */
  color: var(--color-text-secondary);
}
.ai-bit-model.is-ghost:hover {
  color: var(--color-text-primary);
  border-color: var(--color-border);
  background: var(--color-bg-secondary);
}
.ai-bit-model.is-ghost:focus-visible {
  outline: none;
  color: var(--color-text-primary);
  border-color: var(--color-border-light);
  background: var(--color-bg-active);
}
.ai-bit-model.is-solid {
  border: 1px solid var(--color-border);
  background: var(--color-bg-secondary);
  color: var(--color-text-secondary);
}
.ai-bit-model.is-solid:hover {
  color: var(--color-text-primary);
  border-color: var(--color-border-light);
  background: var(--color-bg-active);
}
.ai-bit-model.is-solid:focus-visible {
  outline: none;
  border-color: var(--color-border-focus-soft);
}
</style>
