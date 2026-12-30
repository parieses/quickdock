<script setup lang="ts">
import { computed, inject, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { GripVertical, Eye, EyeOff, RotateCcw, ListOrdered, Power } from '@lucide/vue'
import { NAV_PRESETS, useNavPrefs } from '../composables/useNavPrefs'
import { useDragSort } from '../composables/useDragSort'
import type { ToastAPI } from '../types'
import { List as ListModules, SetEnabled as SetModuleEnabled } from '../../bindings/quickdock/services/moduleservice'
import { unwrap } from '../utils/api'
import { getErrorMessage } from '../utils/error'
import { logErr } from '../utils/logger'
import QdSwitch from './QdSwitch.vue'
import ConfirmDialog from './ConfirmDialog.vue'

const { t, te } = useI18n()
const props = defineProps<{ visible: boolean }>()
const emit = defineEmits<{ 'open-quickstart': [] }>()

/**
 * 模块状态。刻意不从 bindings 引：List() 返回的是 ApiResult（Data 为 any），
 * Wails 不会为它生成 model 类型，硬引会拿到一个不存在的导出。
 */
interface ModuleState {
  id: string
  enabled: boolean
  running: boolean
  network: boolean
  pages: string[]
}

// 侧栏与这里共用同一份偏好数据源，改完立即在侧栏生效（无需重启）
const { orderedNav, hiddenNav, presetId, applyPreset, hideNav, showNav, showAllNav, reorderNav, resetNav } = useNavPrefs()

const toast = inject<ToastAPI>('toast')

const hiddenCount = computed(() => hiddenNav.value.length)

function isHidden(id: string) {
  return hiddenNav.value.some((e) => e.id === id)
}

function toggle(entry: { id: string; labelKey: string }) {
  if (isHidden(entry.id)) {
    showNav(entry.id)
    return
  }
  if (!hideNav(entry.id)) {
    toast?.error?.(t('navKeepOne'))
    return
  }
}

// ---- 拖拽排序（管道在 useDragSort，与场景栏共用一份）----
// 顺序按全量有序列表（含隐藏项）：隐藏项保留自己的位置，恢复时原地回归。
const { dragId, dragOverIndex, onDragStart, onDragOver, onDrop, onDragEnd, moveByKey } = useDragSort({
  ids: () => orderedNav.value.map((e) => e.id),
  onReorder: (ids) => { reorderNav(ids) },
})
// moveByKey 走与拖拽同一条 ids()/onReorder 管道，最终仍落到 reorderNav，
// 所以键盘重排与拖拽的持久化、隐藏项占位语义完全一致。

/** 选预设只改显隐、不动排序；下面手动改过任何一项就会自动标成「自定义」。 */
function choosePreset(id: string) {
  const preset = NAV_PRESETS.find((p) => p.id === id)
  if (!preset || !applyPreset(id)) return
  toast?.success?.(t('navPresetApplied', { name: t(preset.labelKey) }))
}

function resetAll() {
  const changed = resetNav()
  if (changed) toast?.success?.(t('navResetDone'))
}

function restoreAll() {
  showAllNav()
  toast?.success?.(t('navRestoreAllDone'))
}

// ---------- 后台模块总闸 ----------
// 与上面的导航显隐是两件事：那边只是把图标藏起来，这边是真的停掉后台循环。
// 两个开关分开摆，是为了让「我把它藏了」和「我把它关了」不再混为一谈。
const modules = ref<ModuleState[]>([])
const pendingOff = ref<ModuleState | null>(null)

async function loadModules() {
  try {
    modules.value = unwrap<ModuleState[]>(await ListModules()) ?? []
  } catch (e) {
    logErr('SettingsNav:modules', e)
  }
}

// 设置页是 v-if 控制显隐的，打开时重新取一次状态：停用可能发生在别的入口
watch(() => props.visible, (v) => {
  if (v) void loadModules()
}, { immediate: true })

/** 关闭前要逐条列出后果。只写「关闭模块」用户根本不知道会连带停掉什么。 */
function impactKeys(id: string): string[] {
  return [1, 2, 3].map((n) => `mod_${id}Impact${n}`).filter((k) => te(k)).map((k) => t(k))
}

function requestToggle(m: ModuleState, next: boolean) {
  if (!next) {
    pendingOff.value = m
    return
  }
  void applyToggle(m, true)
}

async function applyToggle(m: ModuleState, enabled: boolean) {
  try {
    unwrap(await SetModuleEnabled(m.id, enabled))
    await loadModules()
    toast?.success?.(enabled ? t('modEnabledToast', { name: t(`mod_${m.id}`) }) : t('modDisabledToast', { name: t(`mod_${m.id}`) }))
  } catch (e) {
    toast?.error?.(getErrorMessage(e))
    logErr('SettingsNav:module', e)
    // 失败后回读真实状态：界面不能停在「看起来关了、其实还在跑」
    await loadModules()
  }
}

function confirmOff() {
  const m = pendingOff.value
  pendingOff.value = null
  if (m) void applyToggle(m, false)
}
</script>

<template>
  <div v-if="props.visible" class="snv">
    <div class="snv-head">
      <ListOrdered :size="15" />
      <div>
        <p class="snv-title">{{ t('navSettingsTitle') }}</p>
        <p class="snv-sub">{{ t('navSettingsDesc') }}</p>
      </div>
    </div>

    <section class="snv-presets">
      <div class="snv-presets-head">
        <p class="snv-title">{{ t('navPresetTitle') }}</p>
        <p class="snv-sub">{{ t('navPresetDesc') }}</p>
      </div>
      <div class="snv-preset-grid">
        <button
          v-for="p in NAV_PRESETS"
          :key="p.id"
          type="button"
          :class="['snv-preset', { active: presetId === p.id }]"
          :aria-pressed="presetId === p.id"
          @click="choosePreset(p.id)"
        >
          <span class="snv-preset-name">{{ t(p.labelKey) }}</span>
          <span class="snv-preset-desc">{{ t(p.descKey) }}</span>
        </button>
      </div>
      <p class="snv-preset-tip">{{ t('navPresetTip') }}</p>
      <button class="btn btn-secondary" @click="emit('open-quickstart')">{{ t('qsReopen') }}</button>
    </section>

    <ul class="snv-list">
      <li
        v-for="(entry, i) in orderedNav"
        :key="entry.id"
        draggable="true"
        tabindex="0"
        :title="t('navDragHint')"
        :class="['snv-row', { hidden: isHidden(entry.id), dragging: dragId === entry.id, 'drop-before': dragOverIndex === i && dragId && dragId !== entry.id }]"
        @dragstart="onDragStart(entry.id, $event, i)"
        @dragover="onDragOver(i, $event)"
        @drop="onDrop(entry.id, $event)"
        @dragend="onDragEnd"
        @keydown.alt.up.prevent="moveByKey(entry.id, -1)"
        @keydown.alt.down.prevent="moveByKey(entry.id, 1)"
      >
        <GripVertical :size="14" class="snv-grip" :title="t('navDragHint')" />
        <component :is="entry.icon" :size="14" class="snv-icon" />
        <span class="snv-name">{{ t(entry.labelKey) }}</span>
        <button
          class="snv-eye"
          :title="isHidden(entry.id) ? t('navRestore') : t('navHide')"
          @click="toggle(entry)"
        >
          <Eye v-if="!isHidden(entry.id)" :size="15" />
          <EyeOff v-else :size="15" />
        </button>
      </li>
    </ul>

    <p class="snv-hint">{{ t('navDragHint') }}</p>

    <div class="snv-actions">
      <button class="btn btn-secondary" :disabled="hiddenCount === 0" @click="restoreAll()">
        <RotateCcw :size="13" />{{ t('navRestoreAll') }}
      </button>
      <button class="btn btn-secondary" @click="resetAll()">{{ t('navResetOrder') }}</button>
    </div>

    <p class="snv-foot">{{ t('navSettingsFallback') }}</p>

    <section class="snv-mods">
      <div class="snv-mods-head">
        <Power :size="15" />
        <div>
          <p class="snv-title">{{ t('modTitle') }}</p>
          <p class="snv-sub">{{ t('modDesc') }}</p>
        </div>
      </div>
      <ul class="snv-mod-list">
        <li v-for="m in modules" :key="m.id" class="snv-mod-row">
          <div class="snv-mod-text">
            <p class="snv-mod-name">
              {{ t('mod_' + m.id) }}
              <span v-if="m.network" class="snv-mod-tag">{{ t('modNetworkTag') }}</span>
            </p>
            <p class="snv-mod-desc">{{ t('mod_' + m.id + 'Desc') }}</p>
          </div>
          <QdSwitch
            :model-value="m.enabled"
            :label="t('mod_' + m.id)"
            @update:model-value="(v: boolean) => requestToggle(m, v)"
          />
        </li>
      </ul>
    </section>

    <ConfirmDialog
      :visible="!!pendingOff"
      :message="pendingOff ? t('modOffConfirm', { name: t('mod_' + pendingOff.id) }) : ''"
      :details="pendingOff ? impactKeys(pendingOff.id) : []"
      @confirm="confirmOff"
      @cancel="pendingOff = null"
    />
  </div>
</template>

<style scoped>
.snv { display: flex; flex-direction: column; gap: var(--space-5); }
.snv-head { display: flex; align-items: flex-start; gap: var(--space-4); color: var(--color-text-secondary); }
.snv-title { margin: 0; font-size: var(--text-md); font-weight: 500; color: var(--color-text-primary); }
.snv-sub { margin: var(--space-1) 0 0; font-size: var(--text-sm); color: var(--color-text-secondary); }

/* 场景预设：三张等宽卡片，选中态用 accent 边框而不是填充色，
   避免和下面「隐藏项」的灰态行混成一类。 */
.snv-presets { display: flex; flex-direction: column; gap: var(--space-4); }
.snv-presets-head { display: flex; flex-direction: column; gap: var(--space-1); }
.snv-preset-grid { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: var(--space-3); }
@media (max-width: 620px) { .snv-preset-grid { grid-template-columns: 1fr; } }
.snv-preset {
  display: flex; flex-direction: column; gap: var(--space-1);
  padding: var(--space-4); text-align: left;
  background: var(--color-bg-tertiary); color: var(--color-text-primary);
  border: 1px solid var(--color-border); border-radius: var(--radius-md);
  cursor: pointer; font: inherit;
  transition: border-color var(--transition-fast), background-color var(--transition-fast);
}
.snv-preset:hover { background: var(--color-bg-hover); }
.snv-preset:focus-visible { outline: 2px solid var(--color-accent); outline-offset: 2px; }
.snv-preset.active { border-color: var(--color-accent); }
.snv-preset-name { font-size: var(--text-md); font-weight: 500; }
.snv-preset-desc { font-size: var(--text-sm); color: var(--color-text-secondary); line-height: 1.5; }
.snv-preset-tip { margin: 0; font-size: var(--text-sm); color: var(--color-text-muted); }

.snv-list { list-style: none; margin: 0; padding: 0; display: flex; flex-direction: column; gap: var(--space-1); }
.snv-row {
  display: flex;
  align-items: center;
  gap: var(--space-4);
  padding: var(--space-3) var(--space-4);
  border-radius: var(--radius-md);
  background: var(--color-bg-tertiary);
  cursor: grab;
  transition: background-color var(--transition-fast), opacity var(--transition-fast), box-shadow var(--transition-fast);
}
.snv-row:hover { background: var(--color-bg-hover); }
/* 行现在可聚焦（键盘 Alt+↑/↓ 重排），必须让用户看得见焦点落在哪一行 */
.snv-row:focus-visible { outline: 2px solid var(--color-accent); outline-offset: 2px; }
.snv-row.dragging { opacity: 0.45; }
/* 落点指示线：用 box-shadow inset 画，不加额外 DOM */
.snv-row.drop-before { box-shadow: inset 0 2px 0 0 var(--color-accent); }
.snv-row.hidden { opacity: 0.55; }
.snv-row.hidden .snv-name { text-decoration: line-through; }

.snv-grip { color: var(--color-text-muted); flex-shrink: 0; cursor: grab; }
.snv-icon { color: var(--color-text-secondary); flex-shrink: 0; }
.snv-name { flex: 1; font-size: var(--text-md); color: var(--color-text-primary); min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.snv-eye {
  flex-shrink: 0;
  display: flex;
  align-items: center;
  justify-content: center;
  width: 26px;
  height: 26px;
  border: none;
  background: transparent;
  color: var(--color-text-muted);
  cursor: pointer;
  border-radius: var(--radius-sm);
  transition: background-color var(--transition-fast), color var(--transition-fast);
}
.snv-eye:hover { color: var(--color-text-primary); background: var(--color-bg-active); }
.snv-row.hidden .snv-eye { color: var(--color-text-disabled); }

.snv-hint { margin: 0; font-size: var(--text-sm); color: var(--color-text-muted); }
.snv-actions { display: flex; gap: var(--space-4); }
.snv-foot { margin: 0; font-size: var(--text-sm); color: var(--color-text-muted); }
.snv-link {
  border: none;
  background: transparent;
  color: var(--color-text-secondary);
  font-size: var(--text-sm);
  font-family: inherit;
  cursor: pointer;
  padding: 0;
}
.snv-link:hover { color: var(--color-text-primary); text-decoration: underline; }

/* ---- 后台模块 ---- */
.snv-mods { display: flex; flex-direction: column; gap: var(--space-4); padding-top: var(--space-5); border-top: 1px solid var(--color-border); }
.snv-mods-head { display: flex; align-items: flex-start; gap: var(--space-4); color: var(--color-text-secondary); }
.snv-mod-list { list-style: none; margin: 0; padding: 0; display: flex; flex-direction: column; gap: var(--space-1); }
.snv-mod-row {
  display: flex;
  align-items: center;
  gap: var(--space-4);
  padding: var(--space-3) var(--space-4);
  border-radius: var(--radius-md);
  background: var(--color-bg-tertiary);
}
.snv-mod-text { flex: 1; min-width: 0; }
.snv-mod-name { margin: 0; display: flex; align-items: center; gap: var(--space-2); font-size: var(--text-md); color: var(--color-text-primary); }
.snv-mod-tag {
  font-size: var(--text-caption);
  color: var(--color-text-caption);
  border: 1px solid var(--color-border);
  border-radius: var(--radius-sm);
  padding: 0 var(--space-2);
}
.snv-mod-desc { margin: var(--space-1) 0 0; font-size: var(--text-sm); color: var(--color-text-secondary); line-height: 1.5; }
</style>
