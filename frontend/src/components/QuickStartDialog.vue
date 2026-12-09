<script setup lang="ts">
/**
 * 应用内 30 秒上手。
 *
 * 为什么要有这一层：功能多，文档也长，但新用户真正需要的只是「先选一个
 * 工作方式，再知道从哪儿下手」。这里把两件事压进一个弹框——预设一次点完，
 * 三个入口点了就能跳过去，看完关掉即可，不用先读一遍使用说明。
 *
 * 首启由 App.vue 按 localStorage 标记拉起；设置 → 导航里可随时重看。
 * 预设的真相在 useNavPrefs（单例），这里只调用，不复制一份显隐状态。
 */
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { Keyboard, ListTodo, Bot } from '@lucide/vue'
import QdModal from './QdModal.vue'
import { NAV_PRESETS, useNavPrefs } from '../composables/useNavPrefs'
import { useToast } from '../composables/useToast'

const props = defineProps<{ visible: boolean }>()
const emit = defineEmits<{ close: []; navigate: [page: string] }>()
const { t } = useI18n()
const toast = useToast()
const { presetId, applyPreset } = useNavPrefs()

const steps = computed(() => [
  { key: 'qsStepSearch', icon: Keyboard, page: '' },
  { key: 'qsStepTodo', icon: ListTodo, page: 'todo' },
  { key: 'qsStepAi', icon: Bot, page: 'ai' },
])

function choosePreset(id: string) {
  const preset = NAV_PRESETS.find((p) => p.id === id)
  if (!preset || !applyPreset(id)) return
  toast.success(t('navPresetApplied', { name: t(preset.labelKey) }))
}

function go(page: string) {
  if (!page) return
  emit('navigate', page)
  emit('close')
}

function close() {
  emit('close')
}
</script>

<template>
  <QdModal
    :model-value="props.visible"
    :title="t('qsTitle')"
    width="560px"
    @update:model-value="(v: boolean) => { if (!v) close() }"
  >
    <div class="qs">
      <p class="qs-lead">{{ t('qsLead') }}</p>

      <section class="qs-section">
        <h4 class="qs-section-title">{{ t('qsPresetTitle') }}</h4>
        <p class="qs-section-desc">{{ t('qsPresetDesc') }}</p>
        <div class="qs-presets">
          <button
            v-for="p in NAV_PRESETS"
            :key="p.id"
            type="button"
            :class="['qs-preset', { active: presetId === p.id }]"
            :aria-pressed="presetId === p.id"
            @click="choosePreset(p.id)"
          >
            <span class="qs-preset-name">{{ t(p.labelKey) }}</span>
            <span class="qs-preset-desc">{{ t(p.descKey) }}</span>
          </button>
        </div>
      </section>

      <section class="qs-section">
        <h4 class="qs-section-title">{{ t('qsStepsTitle') }}</h4>
        <ul class="qs-steps">
          <li v-for="(s, i) in steps" :key="s.key" class="qs-step">
            <span class="qs-step-num">{{ i + 1 }}</span>
            <component :is="s.icon" :size="15" class="qs-step-icon" />
            <div class="qs-step-text">
              <p class="qs-step-title">{{ t(s.key + 'Title') }}</p>
              <p class="qs-step-desc">{{ t(s.key + 'Desc') }}</p>
            </div>
            <button v-if="s.page" class="btn btn-secondary qs-step-btn" @click="go(s.page)">
              {{ t('qsGo') }}
            </button>
            <kbd v-else class="qs-kbd">{{ t('qsSearchShortcut') }}</kbd>
          </li>
        </ul>
      </section>
    </div>

    <template #footer>
      <button class="btn btn-primary" @click="close">{{ t('qsDone') }}</button>
    </template>
  </QdModal>
</template>

<style scoped>
.qs { display: flex; flex-direction: column; gap: var(--space-6); }
.qs-lead { margin: 0; font-size: var(--text-md); color: var(--color-text-secondary); line-height: 1.6; }
.qs-section { display: flex; flex-direction: column; gap: var(--space-3); }
.qs-section-title { margin: 0; font-size: var(--text-md); font-weight: 500; color: var(--color-text-primary); }
.qs-section-desc { margin: 0; font-size: var(--text-sm); color: var(--color-text-muted); }

.qs-presets { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: var(--space-3); }
.qs-preset {
  display: flex; flex-direction: column; gap: var(--space-1);
  padding: var(--space-4); text-align: left;
  background: var(--color-bg-tertiary); color: var(--color-text-primary);
  border: 1px solid var(--color-border); border-radius: var(--radius-md);
  cursor: pointer; font: inherit;
  transition: border-color var(--transition-fast), background-color var(--transition-fast);
}
.qs-preset:hover { background: var(--color-bg-hover); }
.qs-preset:focus-visible { outline: 2px solid var(--color-accent); outline-offset: 2px; }
.qs-preset.active { border-color: var(--color-accent); }
.qs-preset-name { font-size: var(--text-md); font-weight: 500; }
.qs-preset-desc { font-size: var(--text-sm); color: var(--color-text-secondary); line-height: 1.5; }

.qs-steps { list-style: none; margin: 0; padding: 0; display: flex; flex-direction: column; gap: var(--space-2); }
.qs-step {
  display: flex; align-items: center; gap: var(--space-3);
  padding: var(--space-3) var(--space-4);
  background: var(--color-bg-tertiary); border-radius: var(--radius-md);
}
.qs-step-num {
  flex-shrink: 0; width: 20px; height: 20px; border-radius: var(--radius-sm);
  display: flex; align-items: center; justify-content: center;
  background: var(--color-bg-active); color: var(--color-text-secondary);
  font-size: var(--text-caption);
}
.qs-step-icon { flex-shrink: 0; color: var(--color-accent-ink); }
.qs-step-text { flex: 1; min-width: 0; }
.qs-step-title { margin: 0; font-size: var(--text-md); color: var(--color-text-primary); }
.qs-step-desc { margin: var(--space-1) 0 0; font-size: var(--text-sm); color: var(--color-text-secondary); line-height: 1.5; }
.qs-step-btn { flex-shrink: 0; }
.qs-kbd {
  flex-shrink: 0; font: inherit; font-size: var(--text-sm);
  color: var(--color-text-secondary); background: var(--color-bg-primary);
  border: 1px solid var(--color-border); border-radius: var(--radius-sm);
  padding: var(--space-1) var(--space-2);
}

@media (max-width: 560px) {
  .qs-presets { grid-template-columns: 1fr; }
}
</style>
