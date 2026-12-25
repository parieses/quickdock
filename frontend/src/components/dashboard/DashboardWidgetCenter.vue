<script setup lang="ts">
/**
 * 组件中心（P1：小组件页签）
 *
 * 总览页头的「添加组件」入口打开这里。元数据只读 pages/dashboard/widgetMeta.ts，
 * 添加/显示直接落回 dashPrefs（app_state KV），与卡片设置浮层实时同步。
 * 网址导航 / 自定义图标两个页签在 P3 接入。
 */
import { computed, ref, watch, type Component } from 'vue'
import { useI18n } from 'vue-i18n'
import {
  Activity, Calculator, CalendarDays, Check, CircleDot, Clock, CloudSun, Feather, Flag,
  Flame, FolderGit2, Globe, Heart, History, Layers, ListTodo, Mail, NotebookPen,
  Plug, Quote, Search, Server, Sparkles, SquareCheckBig, Target, Terminal, TrendingUp,
  Utensils,
} from '@lucide/vue'
import QdModal from '../QdModal.vue'
import { dashPrefs, type DashCardId } from '../../composables/useDashPrefs'
import { useToast } from '../../composables/useToast'
import { WIDGET_META, type WidgetCategory, type WidgetIcon, type WidgetMeta } from '../../pages/dashboard/widgetMeta'

const props = defineProps<{ modelValue: boolean }>()
const emit = defineEmits<{ 'update:modelValue': [value: boolean] }>()

const { t } = useI18n()
const toast = useToast()

const ICONS: Record<WidgetIcon, Component> = {
  CloudSun, ListTodo, Activity, Clock, Globe, History, Layers,
  SquareCheckBig, Terminal, Mail, Plug, Server, FolderGit2, Sparkles,
  TrendingUp, NotebookPen, CalendarDays, Flag, Utensils, Calculator,
  Heart, Target, CircleDot, Quote, Feather, Flame,
}

type CatKey = 'all' | WidgetCategory
const CAT_TABS: CatKey[] = ['all', 'efficiency', 'info', 'dev', 'life']
const CAT_LABEL: Record<CatKey, string> = {
  all: 'widgetCatAll',
  efficiency: 'widgetCatEfficiency',
  info: 'widgetCatInfo',
  dev: 'widgetCatDev',
  life: 'widgetCatLife',
}

const q = ref('')
const cat = ref<CatKey>('all')

watch(() => props.modelValue, (open) => {
  if (open) {
    q.value = ''
    cat.value = 'all'
  }
})

const filtered = computed<WidgetMeta[]>(() => {
  const kw = q.value.trim().toLowerCase()
  return WIDGET_META.filter((m) => {
    if (cat.value !== 'all' && m.category !== cat.value) return false
    if (!kw) return true
    return t(m.titleKey).toLowerCase().includes(kw) || t(m.descKey).toLowerCase().includes(kw)
  })
})

function isAdded(id: string): boolean {
  return dashPrefs.visibleCards.value.includes(id as DashCardId)
}

function addWidget(m: WidgetMeta) {
  const id = m.id as DashCardId
  if (isAdded(id)) return
  dashPrefs.showCard(id)
  toast.success(t('widgetAddedToast', { name: t(m.titleKey) }))
}
</script>

<template>
  <QdModal
    :model-value="props.modelValue"
    :title="t('widgetCenterTitle')"
    width="min(900px, 94vw)"
    @update:model-value="emit('update:modelValue', $event)"
  >
    <div class="wc">
      <div class="wc-tools">
        <div class="wc-search">
          <Search :size="14" class="wc-search-ic" />
          <input
            v-model="q"
            class="wc-search-input"
            :placeholder="t('widgetCenterSearch')"
            :aria-label="t('widgetCenterSearch')"
            spellcheck="false"
          />
        </div>
        <div class="wc-cats" role="tablist" :aria-label="t('widgetCenterCategories')">
          <button
            v-for="c in CAT_TABS"
            :key="c"
            type="button"
            role="tab"
            :aria-selected="cat === c"
            :class="['wc-cat', { active: cat === c }]"
            @click="cat = c"
          >{{ t(CAT_LABEL[c]) }}</button>
        </div>
      </div>

      <div v-if="filtered.length" class="wc-grid">
        <article v-for="m in filtered" :key="m.id" class="wc-card">
          <div class="wc-preview" aria-hidden="true">
            <component :is="ICONS[m.icon]" :size="22" />
          </div>
          <div class="wc-info">
            <div class="wc-name-row">
              <span class="wc-name">{{ t(m.titleKey) }}</span>
              <span class="wc-tag">{{ t(CAT_LABEL[m.category]) }}</span>
            </div>
            <p class="wc-desc">{{ t(m.descKey) }}</p>
            <div class="wc-action">
              <button v-if="isAdded(m.id)" type="button" class="qd-btn wc-added" disabled>
                <Check :size="12" />{{ t('widgetAdded') }}
              </button>
              <button v-else type="button" class="qd-btn qd-btn-primary" @click="addWidget(m)">
                {{ t('widgetAdd') }}
              </button>
            </div>
          </div>
        </article>
      </div>
      <div v-else class="wc-empty">{{ t('widgetCenterEmpty') }}</div>

      <p class="wc-hint">{{ t('widgetCenterHint') }}</p>
    </div>
  </QdModal>
</template>

<style scoped>
.wc {
  display: flex;
  flex-direction: column;
  gap: var(--space-4);
}
.wc-tools {
  display: flex;
  align-items: center;
  gap: var(--space-4);
  flex-wrap: wrap;
}
.wc-search {
  position: relative;
  flex: 1 1 220px;
  min-width: 180px;
  display: flex;
  align-items: center;
}
.wc-search-ic {
  position: absolute;
  left: var(--space-4);
  color: var(--color-text-muted);
  pointer-events: none;
}
.wc-search-input {
  width: 100%;
  height: 32px;
  padding: 0 var(--space-4) 0 30px;
  border: 1px solid var(--color-border);
  border-radius: var(--radius-sm);
  background: var(--color-bg-primary);
  color: var(--color-text-primary);
  font-size: var(--text-sm);
  font-family: inherit;
  outline: none;
}
.wc-search-input::placeholder { color: var(--color-text-muted); }
.wc-search-input:focus { border-color: var(--color-accent); }
.wc-cats {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  flex-wrap: wrap;
}
.wc-cat {
  height: 28px;
  padding: 0 var(--space-4);
  border: 1px solid var(--color-border);
  border-radius: var(--radius-full);
  background: transparent;
  color: var(--color-text-secondary);
  font-size: var(--text-sm);
  font-family: inherit;
  cursor: pointer;
  transition: background-color var(--transition-fast), color var(--transition-fast), border-color var(--transition-fast);
}
.wc-cat:hover { background: var(--color-bg-hover); color: var(--color-text-primary); }
.wc-cat.active {
  background: var(--color-accent-bg);
  border-color: var(--color-accent-border);
  color: var(--color-accent-ink);
}
.wc-grid {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: var(--space-4);
  align-content: start;
  max-height: min(480px, 56vh);
  overflow-y: auto;
  padding-right: 2px;
}
.wc-card {
  display: flex;
  gap: var(--space-4);
  padding: var(--space-4);
  border: 1px solid var(--color-border);
  border-radius: var(--radius-md);
  background: var(--color-bg-primary);
}
.wc-preview {
  flex: none;
  width: 64px;
  height: 64px;
  display: flex;
  align-items: center;
  justify-content: center;
  border-radius: var(--radius-md);
  background: var(--color-bg-tertiary);
  color: var(--color-accent-ink);
}
.wc-info {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
}
.wc-name-row {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  min-width: 0;
}
.wc-name {
  font-size: var(--text-md);
  font-weight: 600;
  color: var(--color-text-primary);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}
.wc-tag {
  flex: none;
  padding: 0 var(--space-2);
  border-radius: var(--radius-xs);
  background: var(--color-bg-tertiary);
  color: var(--color-text-muted);
  font-size: var(--text-xs);
  line-height: 18px;
}
.wc-desc {
  margin: 0;
  font-size: var(--text-sm);
  line-height: 1.5;
  color: var(--color-text-secondary);
  display: -webkit-box;
  -webkit-box-orient: vertical;
  -webkit-line-clamp: 2;
  overflow: hidden;
}
.wc-action {
  display: flex;
  justify-content: flex-end;
  margin-top: auto;
}
.wc-added:disabled {
  opacity: 0.75;
  cursor: default;
}
.wc-empty {
  padding: var(--space-7) 0;
  text-align: center;
  color: var(--color-text-muted);
  font-size: var(--text-sm);
}
.wc-hint {
  margin: 0;
  padding-top: var(--space-3);
  border-top: 1px solid var(--color-border);
  font-size: var(--text-xs);
  color: var(--color-text-muted);
}
@media (max-width: 640px) {
  .wc-grid { grid-template-columns: 1fr; }
}
</style>
