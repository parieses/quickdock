<script setup lang="ts">
import { ref, computed, watch, inject } from 'vue'
import { useI18n } from 'vue-i18n'
import { Plus, Pen, Trash2, Check, Flame } from '@lucide/vue'
import { unwrap } from '../utils/api'
import { getErrorMessage } from '../utils/error'
import { logErr } from '../utils/logger'
import { ListTools, CreateTool, UpdateTool, DeleteTool, URLProtocolStatus, SetURLProtocol, ContextMenuStatus, SetContextMenu } from '../../bindings/quickdock/services/appservice'
import { GetTopUsage, ClearUsage } from '../../bindings/quickdock/services/frecency/frecencyservice'
import type { OpenTool } from '../types'
import type { ToastAPI } from '../types'
import QdModal from './QdModal.vue'
import QdSwitch from './QdSwitch.vue'
import { TOOL_TYPES, SENTINEL_TOOL_NAME } from '../constants/itemTypes'

const { t } = useI18n()
const toast = inject<ToastAPI>('toast')!
const props = defineProps<{ visible: boolean }>()

// 可选的工具类型（与后端 EnsureDefaultTools 及 TYPE_TOOL_MAP 保持一致）
// 用 computed 而不是常量：label 走 t()，切语言时要跟着变，常量会停在首次渲染那一档。
const TOOL_TYPE_OPTIONS = computed(() => [
  { value: TOOL_TYPES.SYSTEM, label: t('toolType_system') },
  { value: TOOL_TYPES.EDITOR, label: t('toolType_editor') },
  { value: TOOL_TYPES.BROWSER, label: t('toolType_browser') },
  { value: TOOL_TYPES.TERMINAL, label: t('toolType_terminal') },
  { value: TOOL_TYPES.OFFICE, label: t('toolType_office') },
])

const tools = ref<OpenTool[]>([])
const loading = ref(false)
const error = ref('')

// 编辑草稿：null = 关闭；对象 = 新增/编辑中
const editing = ref<OpenTool | null>(null)
const isNew = ref(false)
const saving = ref(false)
const savingError = ref('')

function isSentinel(t: OpenTool): boolean {
  return t.name === SENTINEL_TOOL_NAME && t.isDefault === 1
}

function emptyDraft(): OpenTool {
  return { id: '', name: '', type: TOOL_TYPES.SYSTEM, path: '', args: '', isDefault: 0 }
}

async function load() {
  loading.value = true
  error.value = ''
  try {
    const result = unwrap<OpenTool[]>(await ListTools())
    // 排除内置“系统默认”哨兵工具（编辑器已有空选项代表系统默认）
    tools.value = (result || []).filter((x) => !isSentinel(x)) as OpenTool[]
  } catch (e) {
    error.value = getErrorMessage(e)
  } finally {
    loading.value = false
  }
}

// 按类型分组（保持 TOOL_TYPE_OPTIONS 顺序）；仅展示有工具的分组
const groupedTools = computed(() => {
  return TOOL_TYPE_OPTIONS.value
    .map((opt) => ({
      type: opt.value,
      // 这里以前取的是 opt.value，分组标题直接显示 system / editor / browser
      label: opt.label,
      items: tools.value.filter((x) => x.type === opt.value),
    }))
    .filter((g) => g.items.length > 0)
})

watch(() => props.visible, (v) => {
  if (!v) return
  void load()
  void loadUsage()
  void loadDeepLink()
  void loadContextMenu()
}, { immediate: true })

// ---- 深链协议（quickdock://）----
// 状态一律以后端读注册表的结果为准：开关自己反过来改状态，会在注册失败时骗人。
interface DeepLinkStatus { registered: boolean; supported: boolean; exe: string }
const deepLink = ref<DeepLinkStatus>({ registered: false, supported: true, exe: '' })
const deepLinkBusy = ref(false)

async function loadDeepLink() {
  try {
    const r = unwrap<DeepLinkStatus>(await URLProtocolStatus())
    if (r) deepLink.value = r
  } catch (e) {
    logErr('SettingsTools.deepLink', e)
  }
}

async function toggleDeepLink(v: boolean) {
  if (deepLinkBusy.value) return
  deepLinkBusy.value = true
  try {
    const r = unwrap<DeepLinkStatus>(await SetURLProtocol(v))
    if (r) deepLink.value = r
    toast.success(v ? t('deepLinkOnToast') : t('deepLinkOffToast'))
  } catch (e) {
    toast.error(getErrorMessage(e))
    logErr('SettingsTools.deepLink', e)
  } finally {
    deepLinkBusy.value = false
  }
}

// ---- 资源管理器右键菜单（Windows）----
// 与深链协议同一套模式：状态以后端读注册表为准，开关失败不骗人。
interface ContextMenuInfo { registered: boolean; supported: boolean; exe: string }
const ctxMenu = ref<ContextMenuInfo>({ registered: false, supported: true, exe: '' })
const ctxMenuBusy = ref(false)

async function loadContextMenu() {
  try {
    const r = unwrap<ContextMenuInfo>(await ContextMenuStatus())
    if (r) ctxMenu.value = r
  } catch (e) {
    logErr('SettingsTools.contextMenu', e)
  }
}

async function toggleContextMenu(v: boolean) {
  if (ctxMenuBusy.value) return
  ctxMenuBusy.value = true
  try {
    const r = unwrap<ContextMenuInfo>(await SetContextMenu(v))
    if (r) ctxMenu.value = r
    toast.success(v ? t('contextMenuOnToast') : t('contextMenuOffToast'))
  } catch (e) {
    toast.error(getErrorMessage(e))
    logErr('SettingsTools.contextMenu', e)
  } finally {
    ctxMenuBusy.value = false
  }
}

function openCreate() {
  isNew.value = true
  savingError.value = ''
  editing.value = emptyDraft()
}

function openEdit(tool: OpenTool) {
  isNew.value = false
  savingError.value = ''
  editing.value = { ...tool }
}

function closeEditor() {
  editing.value = null
}

async function save() {
  if (!editing.value) return
  const draft = editing.value
  const name = (draft.name || '').trim()
  if (!name) {
    savingError.value = t('emptyName')
    return
  }
  saving.value = true
  savingError.value = ''
  try {
    const type = draft.type || TOOL_TYPES.SYSTEM
    const path = draft.path || ''
    const args = draft.args || ''
    if (isNew.value) {
      const created = unwrap<OpenTool>(await CreateTool(name, type, path, args))
      // CreateTool 无 isDefault 参数，若需设为默认则再更新一次
      if (draft.isDefault === 1 && created && created.id) {
        unwrap(await UpdateTool(created.id, name, type, path, args, 1))
      }
    } else {
      unwrap(await UpdateTool(draft.id, name, type, path, args, draft.isDefault === 1 ? 1 : 0))
    }
    toast.success(t('saveSuccess'))
    closeEditor()
    await load()
  } catch (e) {
    savingError.value = getErrorMessage(e)
  } finally {
    saving.value = false
  }
}

async function remove(tool: OpenTool) {
  if (!(await toast.confirm(t('confirmDeleteTool')))) return
  try {
    unwrap(await DeleteTool(tool.id))
    toast.success(t('toolDeleted'))
    await load()
  } catch (e) {
    toast.error(t('deleteFailed') + ': ' + getErrorMessage(e))
  }
}

async function setDefault(tool: OpenTool) {
  try {
    unwrap(await UpdateTool(tool.id, tool.name, tool.type, tool.path || '', tool.args || '', 1))
    toast.success(t('toolDefaultSet'))
    await load()
  } catch (e) {
    toast.error(t('updateFailed') + ': ' + getErrorMessage(e))
  }
}

// ---- 使用频率 ----
// frecency 表此前只有写、没有读：用户在命令面板看到「最近使用」的排序，
// 却看不到依据也改不了。这里把前 10 名摊开，并给一键清空——
// 清空只影响排序权重，不删条目本身，面板下次用起来会重新记。
interface UsageRow {
  key: string; type: string; label: string; description: string
  count: number; lastUsed: number
}

const usage = ref<UsageRow[]>([])
const usageLoading = ref(false)
const usageError = ref('')

async function loadUsage() {
  usageLoading.value = true
  usageError.value = ''
  try {
    usage.value = unwrap<UsageRow[]>(await GetTopUsage(10)) || []
  } catch (e) {
    usageError.value = getErrorMessage(e)
    logErr('settings.usage', e)
  } finally {
    usageLoading.value = false
  }
}

async function clearUsage() {
  if (!(await toast.confirm(t('usageClearConfirm')))) return
  try {
    unwrap(await ClearUsage())
    toast.success(t('usageCleared'))
    await loadUsage()
  } catch (e) {
    toast.error(getErrorMessage(e))
    logErr('settings.usage.clear', e)
  }
}

function usageTitle(r: UsageRow): string {
  return r.label || r.description || r.key
}
/** 副标题：有 label 时给 description（没的话退回 key），让 key 始终可查。 */
function usageMeta(r: UsageRow): string {
  return r.label && r.description ? r.description : r.key
}

function usageAgo(ts: number): string {
  if (!ts) return ''
  const min = Math.floor((Date.now() - ts) / 60000)
  if (min < 1) return t('activityJustNow')
  if (min < 60) return t('activityMinAgo', { n: min })
  const hour = Math.floor(min / 60)
  if (hour < 24) return t('activityHourAgo', { n: hour })
  return t('activityDayAgo', { n: Math.floor(hour / 24) })
}
</script>

<template>
  <div class="tool-manage">
    <div class="tool-header">
      <div>
        <h3 class="tool-title">{{ t('openTool') }}</h3>
        <p class="tool-desc">{{ t('toolManageDesc') }}</p>
      </div>
      <button class="btn btn-primary" :disabled="saving" @click="openCreate">
        <Plus :size="13" /> {{ t('newTool') }}
      </button>
    </div>

    <p v-if="error" class="tool-error">{{ error }}</p>

    <div v-if="loading" class="tool-loading">{{ t('loading') }}…</div>

    <div v-else-if="groupedTools.length === 0" class="tool-empty qd-empty">
      {{ t('noTools') }}
    </div>

    <div v-else class="tool-groups">
      <div v-for="group in groupedTools" :key="group.type" class="tool-group">
        <div class="tool-group-header">
          <span class="tool-group-title">{{ group.label }}</span>
          <span class="tool-group-count">{{ group.items.length }}</span>
        </div>
        <div class="tool-list">
          <div v-for="tool in group.items" :key="tool.id" class="tool-item" :class="{ 'is-default': tool.isDefault === 1 }">
            <div class="tool-item-main">
              <span class="tool-name">{{ tool.name }}</span>
              <span v-if="tool.isDefault === 1" class="tool-default-badge">{{ t('defaultBadge') }}</span>
            </div>
            <div class="tool-item-meta">
              <span v-if="tool.path" class="tool-path">{{ tool.path }}</span>
              <span v-if="tool.args" class="tool-args">{{ tool.args }}</span>
            </div>
            <div class="tool-item-actions">
              <button
                v-if="tool.isDefault !== 1"
                class="tool-action"
                :title="t('toolSetDefault')"
                @click="setDefault(tool)"
              >
                <Check :size="15" />
              </button>
              <button class="tool-action" :title="t('editTool')" @click="openEdit(tool)">
                <Pen :size="15" />
              </button>
              <button class="tool-action danger" :title="t('delete')" @click="remove(tool)">
                <Trash2 :size="15" />
              </button>
            </div>
          </div>
        </div>
      </div>
    </div>

    <!-- 使用频率：命令面板的排序依据，此前只写不读 -->
    <section class="usage-block">
      <div class="usage-header">
        <div>
          <h3 class="tool-title">{{ t('usageTitle') }}</h3>
          <p class="tool-desc">{{ t('usageDesc') }}</p>
        </div>
        <button class="btn btn-secondary" :disabled="usageLoading || !usage.length" @click="clearUsage">
          <Trash2 :size="13" /> {{ t('usageClear') }}
        </button>
      </div>

      <p v-if="usageError" class="tool-error">{{ usageError }}</p>
      <div v-else-if="usageLoading" class="tool-loading">{{ t('loading') }}…</div>
      <div v-else-if="!usage.length" class="tool-empty qd-empty">{{ t('usageEmpty') }}</div>
      <div v-else class="usage-list">
        <div v-for="(r, i) in usage" :key="r.key" class="usage-row">
          <span class="usage-rank">{{ i + 1 }}</span>
          <div class="usage-main">
            <span class="usage-name">{{ usageTitle(r) }}</span>
            <span class="usage-key" :title="r.key">{{ usageMeta(r) }}</span>
          </div>
          <span class="usage-type">{{ r.type }}</span>
          <span class="usage-count" :title="t('usageTimes')"><Flame :size="11" />{{ r.count }}</span>
          <span class="usage-ago">{{ usageAgo(r.lastUsed) }}</span>
        </div>
      </div>
    </section>

    <!-- 深链协议：quickdock:// 的注册开关。
         注册写在 HKCU（用户态免管理员），所以这里放一个普通开关而不是安装向导。 -->
    <section class="usage-block">
      <div class="usage-header">
        <div>
          <h3 class="tool-title">{{ t('deepLinkTitle') }}</h3>
          <p class="tool-desc">{{ t('deepLinkDesc') }}</p>
        </div>
        <QdSwitch
          v-if="deepLink.supported"
          :model-value="deepLink.registered"
          :disabled="deepLinkBusy"
          @update:model-value="toggleDeepLink"
        />
      </div>
      <p v-if="!deepLink.supported" class="tool-desc">{{ t('deepLinkUnsupported') }}</p>
      <template v-else>
        <p class="tool-desc">{{ deepLink.registered ? t('deepLinkOn') : t('deepLinkOff') }}</p>
        <!-- 显示实际 exe：dev 模式下指向临时目录，用户能一眼看出「注册的是哪个程序」 -->
        <p v-if="deepLink.exe" class="tool-desc mono deep-link-exe">{{ deepLink.exe }}</p>
        <p class="tool-desc">{{ t('deepLinkUsage') }}</p>
      </template>
    </section>

    <!-- 资源管理器右键菜单：Windows 下给文件 / 文件夹空白处注册「使用 QuickDock 编辑器打开」，
         写入 HKCU；卸载时由安装器清掉这两个键。 -->
    <section class="usage-block">
      <div class="usage-header">
        <div>
          <h3 class="tool-title">{{ t('contextMenuTitle') }}</h3>
          <p class="tool-desc">{{ t('contextMenuDesc') }}</p>
        </div>
        <QdSwitch
          v-if="ctxMenu.supported"
          :model-value="ctxMenu.registered"
          :disabled="ctxMenuBusy"
          @update:model-value="toggleContextMenu"
        />
      </div>
      <p v-if="!ctxMenu.supported" class="tool-desc">{{ t('contextMenuUnsupported') }}</p>
      <template v-else>
        <p class="tool-desc">{{ ctxMenu.registered ? t('contextMenuOn') : t('contextMenuOff') }}</p>
        <p v-if="ctxMenu.exe" class="tool-desc mono deep-link-exe">{{ ctxMenu.exe }}</p>
      </template>
    </section>

    <!-- 编辑 / 新增模态框。v-if 而非 model-value 驱动：内容里有 20 处 editing.xxx，
         TS 只有在 v-if 分支内才认得 editing 非空；关闭一律走 closeEditor 清空状态。 -->
    <QdModal
      v-if="editing"
      :model-value="true"
      :title="isNew ? t('newTool') : t('editTool')"
      width="520px"
      @update:model-value="closeEditor"
    >
      <div class="tool-modal-body">
        <div class="field">
          <label class="field-label">{{ t('name') }}</label>
          <input
            v-model="editing.name"
            class="field-input"
            :placeholder="t('toolNamePlaceholder')"
            @keyup.enter="save"
          />
        </div>

        <div class="field">
          <label class="field-label">{{ t('toolType') }}</label>
          <select v-model="editing.type" class="field-input">
            <option v-for="opt in TOOL_TYPE_OPTIONS" :key="opt.value" :value="opt.value">
              {{ opt.label }}
            </option>
          </select>
        </div>

        <div class="field">
          <label class="field-label">{{ t('toolPath') }}</label>
          <input
            v-model="editing.path"
            class="field-input"
            :placeholder="t('toolPath')"
          />
        </div>

        <div class="field">
          <label class="field-label">{{ t('toolArgs') }}</label>
          <input
            v-model="editing.args"
            class="field-input"
            :placeholder="t('toolArgs')"
          />
          <p class="field-hint">{{ t('toolArgsHint') }}</p>
        </div>

        <div class="field tool-default-field">
          <label class="tool-default-toggle">
            <input type="checkbox" v-model="editing.isDefault" :true-value="1" :false-value="0" />
            <span>{{ t('toolSetDefault') }}</span>
          </label>
        </div>

        <p v-if="savingError" class="tool-error">{{ savingError }}</p>
      </div>

      <template #footer>
        <button class="btn btn-secondary" :disabled="saving" @click="closeEditor">
          {{ t('cancel') }}
        </button>
        <button class="btn btn-primary" :disabled="saving" @click="save">
          {{ t('save') }}
        </button>
      </template>
    </QdModal>
  </div>
</template>

<style scoped>
.tool-manage {
  width: 100%;
  max-width: var(--settings-max);
  display: flex;
  flex-direction: column;
  gap: var(--space-6);
}
.tool-header {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--space-5);
}
.tool-title {
  font-size: var(--text-lg);
  font-weight: 600;
  color: var(--color-text-primary);
  margin: 0 0 var(--space-2);
}
.tool-desc {
  font-size: var(--text-sm);
  color: var(--color-text-muted);
  margin: 0;
}
.tool-loading,
.tool-empty {
  font-size: var(--text-md);
  color: var(--color-text-muted);
  padding: var(--space-8) 0;
  text-align: center;
}
.tool-error {
  font-size: var(--text-sm);
  color: var(--color-danger-ink);
  margin: 0;
}

/* 分组 */
.tool-groups {
  display: flex;
  flex-direction: column;
  gap: var(--space-5);
}
.tool-group {
  display: flex;
  flex-direction: column;
  gap: var(--space-4);
}
.tool-group-header {
  display: flex;
  align-items: center;
  gap: var(--space-4);
  padding: 0 var(--space-1);
}
.tool-group-title {
  font-size: var(--text-sm);
  font-weight: 600;
  color: var(--color-text-secondary);
  letter-spacing: 0.02em;
}
.tool-group-count {
  font-size: var(--text-xs);
  min-width: 18px;
  height: 18px;
  padding: 0 var(--space-3);
  display: inline-flex;
  align-items: center;
  justify-content: center;
  border-radius: var(--radius-md);
  background: var(--color-bg-active);
  color: var(--color-text-muted);
}

/* 列表 */
.tool-list {
  display: flex;
  flex-direction: column;
  gap: var(--space-4);
}
.tool-item {
  display: flex;
  align-items: center;
  gap: var(--space-5);
  padding: var(--space-5);
  background: var(--color-card-bg);
  border: 1px solid var(--card-border-color);
  border-radius: var(--radius-md);
  transition: border-color var(--transition-fast);
}
.tool-item:hover {
  border-color: var(--color-border-light);
}
.tool-item.is-default {
  border-color: var(--color-border-light);
  background: var(--color-select-bg);
}
.tool-item-main {
  display: flex;
  align-items: center;
  gap: var(--space-4);
  min-width: 0;
  flex: 1;
}
.tool-name {
  font-size: var(--text-md);
  font-weight: 500;
  color: var(--color-text-primary);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.tool-type-badge {
  font-size: var(--text-xs);
  padding: 1px var(--space-4);
  border-radius: var(--radius-md);
  background: var(--color-bg-active);
  color: var(--color-text-secondary);
  flex-shrink: 0;
}
.tool-default-badge {
  font-size: var(--text-xs);
  padding: 1px var(--space-4);
  border-radius: var(--radius-md);
  background: var(--color-select-bg);
  color: var(--color-text-secondary);
  box-shadow: inset 0 0 0 1px var(--color-hairline);
  flex-shrink: 0;
}
.tool-item-meta {
  display: flex;
  flex-direction: column;
  gap: 1px;
  min-width: 0;
  flex: 1;
  text-align: right;
}
.tool-path {
  font-size: var(--text-caption);
  color: var(--color-text-caption);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.tool-args {
  font-size: var(--text-caption);
  color: var(--color-text-caption);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.tool-item-actions {
  display: flex;
  gap: var(--space-1);
  align-items: center;
  flex-shrink: 0;
}
.tool-action {
  width: 28px;
  height: 28px;
  display: flex;
  align-items: center;
  justify-content: center;
  border: none;
  background: transparent;
  color: var(--color-text-muted);
  border-radius: var(--radius-sm);
  cursor: pointer;
  transition: background-color var(--transition-fast), color var(--transition-fast);
}
.tool-action:hover {
  background: var(--color-bg-hover);
  color: var(--color-text-primary);
}
.tool-action.danger:hover {
  color: var(--color-danger-ink);
  background: var(--color-danger-bg);
}

/* 编辑模态框 */
.tool-modal-body {
  display: flex;
  flex-direction: column;
  gap: var(--space-5);
}
.field {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
}
.field-label {
  font-size: var(--text-sm);
  color: var(--color-text-muted);
  font-weight: 500;
}
.field-input {
  background: var(--color-bg-tertiary);
  border: 1px solid var(--color-border);
  border-radius: var(--radius-sm);
  padding: var(--space-3) var(--space-5);
  color: var(--color-text-primary);
  font-size: var(--text-md);
  outline: none;
  transition: border-color var(--transition-base);
  font-family: inherit;
  width: 100%;
  box-sizing: border-box;
}
.field-input:focus {
  border-color: var(--color-border-focus-soft);
}
.field-hint {
  font-size: var(--text-caption);
  color: var(--color-text-caption);
  margin: 0;
  line-height: 1.5;
}
.tool-default-toggle {
  display: flex;
  align-items: center;
  gap: var(--space-4);
  font-size: var(--text-md);
  color: var(--color-text-muted);
  cursor: pointer;
}
.tool-default-toggle input { cursor: pointer; }

/* ---- 使用频率 ---- */
.usage-block {
  display: flex;
  flex-direction: column;
  gap: var(--space-4);
  padding-top: var(--space-5);
  border-top: 1px solid var(--color-border);
}
.usage-header {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--space-5);
}
.usage-list {
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
}
.usage-row {
  display: flex;
  align-items: center;
  gap: var(--space-4);
  padding: var(--space-3) var(--space-5);
  background: var(--color-card-bg);
  border: 1px solid var(--card-border-color);
  border-radius: var(--radius-md);
}
.usage-rank {
  flex-shrink: 0;
  width: 20px;
  text-align: right;
  font-size: var(--text-xs);
  color: var(--color-text-caption);
  font-variant-numeric: tabular-nums;
}
.usage-main {
  display: flex;
  flex-direction: column;
  gap: 1px;
  min-width: 0;
  flex: 1;
}
.usage-name {
  font-size: var(--text-md);
  color: var(--color-text-primary);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.usage-key {
  font-size: var(--text-caption);
  color: var(--color-text-caption);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.usage-type {
  flex-shrink: 0;
  font-size: var(--text-xs);
  padding: 1px var(--space-3);
  border-radius: var(--radius-md);
  background: var(--color-bg-active);
  color: var(--color-text-muted);
}
.usage-count {
  display: inline-flex;
  align-items: center;
  gap: var(--space-1);
  flex-shrink: 0;
  font-size: var(--text-caption);
  color: var(--color-text-secondary);
  font-variant-numeric: tabular-nums;
}
.usage-ago {
  flex-shrink: 0;
  min-width: 68px;
  text-align: right;
  font-size: var(--text-caption);
  color: var(--color-text-caption);
}
/* dev 模式的 exe 路径很长（临时目录），换行而不是撑破卡片 */
.deep-link-exe {
  word-break: break-all;
  opacity: 0.75;
}
</style>
