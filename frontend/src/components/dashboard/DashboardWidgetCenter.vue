<script setup lang="ts">
/**
 * 组件中心（P1：小组件页签）
 *
 * 总览页头的「添加组件」入口打开这里。元数据只读 pages/dashboard/widgetMeta.ts，
 * 添加/显示直接落回 dashPrefs（app_state KV），与卡片设置浮层实时同步。
 */
import { computed, ref, watch, type Component } from 'vue'
import { useI18n } from 'vue-i18n'
import {
  Activity, AlarmClock, Calculator, CalendarDays, CircleDot, Clock, CloudSun, Cpu, Feather, Flag,
  Bookmark, Flame, FolderGit2, Gauge, Globe, Heart, History, Layers, ListTodo, Mail, Network, NotebookPen,
  Plug, Quote, Server, Sparkles, SquareCheckBig, Sun, Target, Terminal, TrendingUp, Utensils, Zap,
} from '@lucide/vue'
import QdModal from '../QdModal.vue'
import QdSearchBox from '../QdSearchBox.vue'
import { dashPrefs, type DashCardId, type WidgetSize } from '../../composables/useDashPrefs'
import { useToast } from '../../composables/useToast'
import { WIDGET_META, type WidgetCategory, type WidgetIcon, type WidgetMeta } from '../../pages/dashboard/widgetMeta'

const props = defineProps<{ modelValue: boolean }>()
const emit = defineEmits<{ 'update:modelValue': [value: boolean]; added: [id: string] }>()

const { t } = useI18n()
const toast = useToast()

const ICONS: Record<WidgetIcon, Component> = {
  CloudSun, ListTodo, Activity, Clock, Globe, History, Layers,
  SquareCheckBig, Terminal, Mail, Plug, Server, FolderGit2, Sparkles,
  TrendingUp, NotebookPen, CalendarDays, Flag, Utensils, Calculator,
  Heart, Target, CircleDot, Quote, Feather, Flame, Sun, Gauge,
  AlarmClock, Network, Cpu, Bookmark, Zap,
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
/** 正在选尺寸的卡片 id（点「添加」先展开尺寸档，选完才真正上墙） */
const expandingId = ref<string | null>(null)

watch(() => props.modelValue, (open) => {
  if (open) {
    q.value = ''
    cat.value = 'all'
    expandingId.value = null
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
  // 自定义快捷方式是「模板」而非单张卡：永远显示「添加」，每点一次生成一个新实例
  if (id === 'shortcut') return false
  return dashPrefs.visibleCards.value.includes(id as DashCardId)
}

/** 尺寸档相对默认档的标签（默认 / 加宽 / 加高 …），与卡片设置浮层同一口径 */
function sizeLabel(m: WidgetMeta, sz: WidgetSize): string {
  const def = m.sizes[0] || [m.w, m.h]
  const dw = sz[0] - def[0]
  const dh = sz[1] - def[1]
  if (!dw && !dh) return t('dashwSizeDefault')
  if (dw > 0 && dh > 0) return t('dashwSizeBigger')
  if (dw > 0 && dh === 0) return t('dashwSizeWide')
  if (dw === 0 && dh > 0) return t('dashwSizeTall')
  if (dw > 0 && dh < 0) return t('dashwSizeWideLow')
  if (dw < 0 && dh === 0) return t('dashwSizeCompact')
  if (dw === 0 && dh < 0) return t('dashwSizeShort')
  if (dw < 0 && dh > 0) return t('dashwSizeHalfTall')
  return t('dashwSizeCompact')
}

function startAdd(m: WidgetMeta) {
  if (isAdded(m.id)) return
  if (m.sizes.length <= 1) { confirmAdd(m, null); return }
  expandingId.value = expandingId.value === m.id ? null : m.id
}

function confirmAdd(m: WidgetMeta, sz: WidgetSize | null) {
  const id = m.id as DashCardId
  if (m.id === 'shortcut') {
    const sid = dashPrefs.addShortcut()
    if (!sid) { toast.error(t('widgetShortcutLimit')); return }
    expandingId.value = null
    toast.success(t('widgetAddedToast', { name: t(m.titleKey) }))
    emit('added', 'shortcut:' + sid)
    return
  }
  if (isAdded(id)) return
  dashPrefs.showCard(id)
  if (sz && (sz[0] !== m.w || sz[1] !== m.h)) dashPrefs.setWidgetSize(id, sz[0], sz[1])
  expandingId.value = null
  toast.success(t('widgetAddedToast', { name: t(m.titleKey) }))
  emit('added', id)
}

function removeWidget(m: WidgetMeta) {
  const id = m.id as DashCardId
  if (!isAdded(id)) return
  if (!dashPrefs.hideCard(id)) {
    toast.error(t('dashCardKeepOne'))
    return
  }
  toast.success(t('widgetHiddenToast', { name: t(m.titleKey) }))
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
        <QdSearchBox
          v-model="q"
          class="wc-search"
          :placeholder="t('widgetCenterSearch')"
        />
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
            <div v-if="!isAdded(m.id) && expandingId === m.id" class="wc-sizes">
              <button
                v-for="sz in m.sizes"
                :key="sz[0] + 'x' + sz[1]"
                type="button"
                class="wc-size"
                @click="confirmAdd(m, sz)"
              >
                <span class="wc-size-wh">{{ sz[0] }}×{{ sz[1] }}</span>
                <span class="wc-size-tag">{{ sizeLabel(m, sz) }}</span>
              </button>
            </div>
            <div class="wc-action">
              <button v-if="isAdded(m.id)" type="button" class="qd-btn" @click="removeWidget(m)">
                {{ t('widgetHide') }}
              </button>
              <button v-else-if="expandingId === m.id" type="button" class="qd-btn" @click="expandingId = null">
                {{ t('dashwCancel') }}
              </button>
              <button v-else type="button" class="qd-btn qd-btn-primary" @click="startAdd(m)">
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
  flex: 1 1 220px;
  min-width: 180px;
}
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
  gap: var(--space-2);
  margin-top: auto;
}
.wc-sizes {
  display: flex;
  flex-wrap: wrap;
  gap: var(--space-2);
}
.wc-size {
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: 1px;
  min-width: 64px;
  padding: 5px 10px;
  border: 1px solid var(--color-border);
  border-radius: 9px;
  background: transparent;
  color: var(--color-text-secondary);
  font: inherit;
  cursor: pointer;
  transition: border-color var(--transition-fast), background-color var(--transition-fast), color var(--transition-fast);
}
.wc-size:hover {
  border-color: var(--color-accent-border);
  background: var(--color-accent-bg);
  color: var(--color-accent-ink);
}
.wc-size-wh {
  font-family: var(--font-mono);
  font-size: var(--text-md);
  font-weight: 600;
  line-height: 1.3;
}
.wc-size-tag {
  font-size: var(--text-2xs);
  color: var(--color-text-disabled);
}
.wc-size:hover .wc-size-tag { color: inherit; opacity: .8; }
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
