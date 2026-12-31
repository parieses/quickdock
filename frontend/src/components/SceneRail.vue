<script setup lang="ts">
import { ref, computed, inject, reactive, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useWorkspaceStore } from '../stores/workspace'
import TypeIcon from './TypeIcon.vue'
import CreateDialog from './CreateDialog.vue'
import { pickImportScene } from '../utils/sceneIO'
import { getErrorMessage, isDialogCanceled } from '../utils/error'
import { pluginUpdateBadge } from '../composables/usePluginUpdateBadge'
import { useSceneFields } from '../composables/useSceneFields'
import { useDragSort } from '../composables/useDragSort'
import { sortWorkspaceRows, type WsSortMode } from '../utils/workspaceSort'
import { writeStored } from '../utils/storage'
import type { Scene, ToastAPI } from '../types'
import {
  Plus, Pencil, Trash2, ChevronRight, FileUp, Star, SlidersHorizontal,
} from '@lucide/vue'
import QdSearchBox from './QdSearchBox.vue'
import { reportError } from '../utils/reportError'
import { unwrap } from '../utils/api'
import { ListCollections } from '../../bindings/quickdock/services/collection/collectionservice'

const store = useWorkspaceStore()
const { t } = useI18n()
const toast = inject<ToastAPI>('toast')!
const toolsOpen = ref(false)
defineExpose({ openImport, openCreate })

const SORT_KEY = 'quickdock.ws.sceneSort'
const sortMode = ref<WsSortMode>(loadSortMode())
function loadSortMode(): WsSortMode {
  try {
    const v = localStorage.getItem(SORT_KEY) as WsSortMode
    if (['default', 'favorite', 'recent', 'mostUsed'].includes(v)) return v
  } catch { /* 读不到就用默认顺序 */ }
  return 'default'
}
function setSortMode(mode: WsSortMode) {
  sortMode.value = mode
  writeStored(SORT_KEY, mode)
}

// 搜索命中直接覆盖列表，不再套本地排序。
const displayScenes = computed(() => {
  if (store.hasSearch && store.searchResults) {
    return store.searchResults.scenes
  }
  return sortWorkspaceRows(store.sortedScenes, sortMode.value)
})

// ---- 按 groupName 分组折叠渲染 ----
// 分组名相同的场景收进同一组；空 groupName 视为「未分组」并沉底。
// hasGroups 为 false 时（全部场景都没有分组）不渲染组头，列表退化为旧的单层结构，
// 拖拽排序照常工作；一旦有任意场景分了组，组头出现，跨组拖拽无意义 → 禁用拖拽。
const UNGROUPED = ''
const groupedScenes = computed(() => {
  const buckets = new Map<string, Scene[]>()
  for (const s of displayScenes.value) {
    const g = (s.groupName ?? '').trim()
    if (!buckets.has(g)) buckets.set(g, [])
    buckets.get(g)!.push(s)
  }
  const out = [...buckets.entries()].map(([name, scenes]) => ({
    name,
    label: name || t('mon_group_none'),
    scenes,
  }))
  out.sort((a, b) => {
    if (a.name === UNGROUPED && b.name !== UNGROUPED) return 1
    if (a.name !== UNGROUPED && b.name === UNGROUPED) return -1
    return a.label.localeCompare(b.label, 'zh-Hans-CN')
  })
  return out
})
const hasGroups = computed(() => groupedScenes.value.some(g => g.name !== UNGROUPED))
const displaySceneIds = computed(() => groupedScenes.value.flatMap(g => g.scenes.map(s => s.id)))

const collapsedGroups = reactive(new Set<string>())
function toggleGroup(name: string) {
  if (collapsedGroups.has(name)) collapsedGroups.delete(name)
  else collapsedGroups.add(name)
}

// ---- 拖拽排序（管道在 useDragSort，与设置页的导航排序共用一份）----
// 顺序按过滤后的列表算：搜索中本来就不允许拖（模板 :draggable="!store.hasSearch"），
// 但写在这里也不会错 —— 拿到的就是用户看到的那一份顺序。
const {
  dragId: dragSceneId,
  onDragStart: onDragStartScene,
  onDragOver: onDragOverScene,
  onDrop: onDropScene,
  onDragEnd: onDragEndScene,
  moveByKey: moveSceneByKey,
} = useDragSort({
  ids: () => displaySceneIds.value,
  onReorder: (ids) => { store.reorderScenes(ids) },
})

// 键盘重排：Alt+↑/↓，与拖拽同一守卫（搜索中 / 有分组时都不让动顺序）。
const a11yMoveMsg = ref('')
function onSceneMoveKey(e: KeyboardEvent, scene: { id: string; name: string }) {
  if (!e.altKey || (e.key !== 'ArrowUp' && e.key !== 'ArrowDown')) return
  if (store.hasSearch || hasGroups.value) return
  e.preventDefault()
  const moved = moveSceneByKey(scene.id, e.key === 'ArrowUp' ? -1 : 1)
  if (moved) {
    a11yMoveMsg.value = t(e.key === 'ArrowUp' ? 'sceneMovedUp' : 'sceneMovedDown', { name: scene.name })
  }
}

const searchText = ref('')

// store 在多处会主动清搜索（selectWorkspace/selectScene/selectCollection、
// 深链定位时 clearSearch），输入框必须跟着回零，否则列表已恢复、框里还留着
// 关键词，看着像「搜了却没过滤」。另两栏早已 watch 局部过滤，这里补上同一层同步。
watch(() => store.searchQuery, v => { searchText.value = v })

function handleInput() {
  store.setSearch(searchText.value)
}

// 场景对话框
const showSceneDialog = ref(false)
// 字段定义与引导页共用（composables/useSceneFields），不在此处重复声明
const sceneFields = useSceneFields()

const editingScene = ref<Scene | null>(null)
const showEditDialog = ref(false)

function handleSceneClick(sceneId: string) {
  store.selectScene(sceneId)
}

async function handleCreateScene(values: Record<string, string>) {
  try {
    const s = await store.addScene(
      values.name,
      values.type,
      values.groupName,
      values.noSearch === '1' ? 1 : 0,
    )
    if (values.favorite === '1') {
      await store.updateSceneAction(s.id, { favorite: 1 })
    }
    showSceneDialog.value = false
  } catch (e) {
    toast.error(t('createFailed') + ': ' + getErrorMessage(e))
  }
}

async function handleEditScene(values: Record<string, string>) {
  if (!editingScene.value) return
  try {
    await store.updateSceneAction(editingScene.value.id, {
      name: values.name, type: values.type, groupName: values.groupName,
      favorite: values.favorite === '1' ? 1 : 0,
      noSearch: values.noSearch === '1' ? 1 : 0,
    })
    showEditDialog.value = false
    editingScene.value = null
  } catch (e) {
    toast.error(t('updateFailed') + ': ' + getErrorMessage(e))
  }
}

async function handleDeleteScene(sceneId: string) {
  if (toast && !(await toast.confirm(t('confirmDeleteScene')))) return
  try { await store.removeScene(sceneId) } catch (e) { toast?.error(t('deleteFailed') + ': ' + getErrorMessage(e)) }
}

// 场景导入：后端 SceneImport 只做「新建」不做合并（见 services/scene/portable.go），
// 入口放在场景栏头部，与「新建」并排；导入后刷新列表并选中刚建的场景。
async function openImport() {
  try {
    const r = await pickImportScene(t('sceneImportTitle'), t('sceneFileFilter'))
    if (!r) return
    await store.fetchScenes()
    store.selectScene(r.sceneId)
    const skipped = r.skippedEnv?.length
      ? ' ' + t('sceneImportSkipped', { envs: r.skippedEnv.join('、') })
      : ''
    toast.success(t('sceneImportDone', { name: r.finalName || r.sceneName, collections: r.collections, items: r.items }) + skipped)
  } catch (e) {
    // 打开对话框点取消不是失败；其余按统一错误口径上报
    if (isDialogCanceled(e)) return
    reportError(e, 'SceneRail.import')
  }
}

// 新建场景的唯一入口（头部 + 与空状态按钮都走这里）
function openCreate() {
  showSceneDialog.value = true
}

// 跨栏拖拽：集合栏拖来的 col:<id> → 改挂到目标场景，拒绝同名覆盖
async function onDropSceneCol(e: DragEvent, sceneId: string) {
  const drag = e.dataTransfer?.getData('application/x-qd-drag') || ''
  if (!drag.startsWith('col:')) {
    onDropScene(sceneId, e)
    return
  }
  e.preventDefault()
  const colId = drag.slice(4)
  const col = store.collections.find(c => c.id === colId)
  if (!col || col.sceneId === sceneId) return
  try {
    const dest = unwrap<{ name: string }[]>(await ListCollections(sceneId)) || []
    if (dest.some(c => c.name === col.name)) {
      toast.error(t('wsBatchSkipped', { n: 1 }))
      return
    }
    await store.updateCollectionAction(colId, { sceneId })
    toast.success(t('wsCrossMoveScene', { name: store.scenes.find(s => s.id === sceneId)?.name || '' }))
    if (store.activeSceneId) await store.fetchCollections(store.activeSceneId)
  } catch (err) {
    reportError(err, 'SceneRail.dropCollection')
  }
}



</script>

<template>
  <aside class="scene-rail qd-panel">
    <!-- 键盘重排的状态播报：视觉隐藏，读屏会念出移动结果 -->
    <span class="qd-sr-only" aria-live="polite">{{ a11yMoveMsg }}</span>
    <!-- 面板头：常驻只留标题与工具入口，搜索/排序/新建/导入收进弹出（demo 口径） -->
    <div class="qd-panel-header qd-panel-tools">
      <span class="qd-panel-title">{{ t('scenes') }}</span>
      <div class="qd-panel-actions">
        <button
          class="qd-icon-btn"
          :class="{ 'is-active': toolsOpen || store.hasSearch || sortMode !== 'default' }"
          :title="t('wsColumnTools')"
          @click="toolsOpen = !toolsOpen"
        >
          <SlidersHorizontal :size="14" />
        </button>
      </div>
      <div v-if="toolsOpen" class="qd-panel-tools-pop">
        <div class="qd-panel-actions">
          <button class="qd-btn qd-btn-sm" @click="openCreate"><Plus :size="12" />{{ t('addScene') }}</button>
          <button class="qd-btn qd-btn-sm" @click="openImport"><FileUp :size="12" />{{ t('sceneImport') }}</button>
        </div>
        <QdSearchBox
          class="qd-panel-search"
          v-model="searchText"
          :placeholder="t('search')"
          :clear-title="t('clear')"
          @update:model-value="handleInput"
        />
        <div class="ws-sort-row" :class="{ 'is-disabled': store.hasSearch }">
          <span class="ws-sort-label">{{ t('wsSortMode') }}</span>
          <select class="ws-sort-select" :value="sortMode" :disabled="store.hasSearch" @change="setSortMode(($event.target as HTMLSelectElement).value as WsSortMode)">
            <option value="default">{{ t('wsSortDefault') }}</option>
            <option value="favorite">{{ t('wsSortFavorite') }}</option>
            <option value="recent">{{ t('wsSortRecent') }}</option>
            <option value="mostUsed">{{ t('wsSortMostUsed') }}</option>
          </select>
        </div>
        <div v-if="store.hasSearch && store.searchResults" class="qd-search-hint">
          {{ t('searchResults') }} {{ store.searchResults.scenes.length }} {{ t('count') }}
        </div>
      </div>
    </div>

    <!-- 场景列表：按 groupName 分组折叠；无分组时退化为单层列表（仍可拖拽排序） -->
    <nav class="qd-panel-body">
      <template v-if="displayScenes.length">
        <!-- 分组态下跨组拖拽无意义被禁用：给出可见原因，别让人以为是拖不动的 bug -->
        <p v-if="hasGroups && !store.hasSearch" class="qd-group-drag-hint">
          {{ t('sceneGroupNoDragChange') }}
        </p>
        <template v-for="grp in groupedScenes" :key="grp.name || 'ungrouped'">
          <div v-key-click
            v-if="hasGroups"
            class="qd-group-header"
            @click="toggleGroup(grp.name)"
          >
            <ChevronRight :size="13" class="qd-group-caret" :class="{ open: !collapsedGroups.has(grp.name) }" />
            <span class="qd-group-title">{{ grp.label }}</span>
            <span class="qd-group-count">{{ grp.scenes.length }}</span>
          </div>
          <ul v-show="!hasGroups || !collapsedGroups.has(grp.name)" class="qd-group-list">
            <li v-key-click
              v-for="(scene, i) in grp.scenes"
              :key="scene.id"
              class="qd-row"
              :class="{ active: scene.id === store.activeSceneId, dragging: dragSceneId === scene.id }"
              :draggable="!store.hasSearch && !hasGroups && sortMode === 'default'"
              @keydown="onSceneMoveKey($event, scene)"
              @click="handleSceneClick(scene.id)"
              @dragstart="onDragStartScene(scene.id, $event, i)"
              @dragend="onDragEndScene"
              @dragover="onDragOverScene(i, $event)"
              @drop="onDropSceneCol($event, scene.id)"
            >
              <span class="qd-row-icon">
                <Star v-if="scene.favorite" :size="15" class="ws-fav-star" :title="t('wsFavorite')" />
                <TypeIcon v-else :type="scene.type ?? '通用'" :size="17" />
              </span>
              <span class="qd-row-main">
                <span class="qd-row-title">{{ scene.name }}</span>
                <span class="qd-row-sub">{{ scene.type || t('sceneType') }}</span>
              </span>
              <span v-key-click class="qd-row-actions" @click.stop>
                <button class="qd-row-btn" @click="editingScene = scene; showEditDialog = true" :title="t('edit')">
                  <Pencil :size="13" />
                </button>
                <button class="qd-row-btn danger" @click="handleDeleteScene(scene.id)" :title="t('delete')">
                  <Trash2 :size="13" />
                </button>
              </span>
            </li>
          </ul>
        </template>
      </template>
      <div v-else-if="store.hasSearch" class="qd-empty">
        <p class="qd-empty-title">{{ t('noMatchScenes') }}</p>
        <p class="qd-empty-hint">{{ t('tryOtherKeywords') }}</p>
      </div>
      <!-- 加载中不渲染空状态：切换工作空间时 scenes 会先被清空，
           否则会闪一下「暂无场景 + 添加场景」再变成真实列表 -->
      <div v-else-if="!store.scenesLoading" class="qd-empty">
        <span class="qd-empty-icon"><Plus :size="18" /></span>
        <p class="qd-empty-title">{{ t('noScenes') }}</p>
        <p class="qd-empty-hint">{{ t('createFirstScene') }}</p>
        <button class="qd-empty-cta" @click="openCreate">
          <Plus :size="13" />
          <span>{{ t('addScene') }}</span>
        </button>
      </div>
    </nav>

    <CreateDialog :visible="showSceneDialog" :title="t('addScene')" :fields="sceneFields"
      @confirm="handleCreateScene" @cancel="showSceneDialog = false" />
    <CreateDialog :visible="showEditDialog" :title="t('editScene')" :fields="sceneFields"
      :editValues="editingScene ? { name: editingScene.name, type: editingScene.type ?? '通用', groupName: editingScene.groupName ?? '', favorite: editingScene.favorite ? '1' : '0', noSearch: editingScene.noSearch ? '1' : '0' } : undefined"
      @confirm="handleEditScene" @cancel="showEditDialog = false; editingScene = null" />
  </aside>
</template>

<style scoped>
/* 面板头 / 搜索行 / 行 / 空状态的公共外观全部在 styles/panels.css（qd- 前缀），
   三栏共用一份，这里只留场景栏特有的部分 —— 免得又出现"改一处漏两处"。 */
.scene-rail {
  /* 行尾只剩「编辑 / 删除」两个按钮，200px 足够显示 5~6 个汉字的场景名。
     背景与集合/项目栏统一为 bg-primary：三栏是同一张工作台切出来的三列，
     靠 1px 分隔线区分即可；场景栏单独用 bg-secondary 会让人以为它是"另一个导航区"。 */
  width: var(--ws-scene-width, clamp(140px, 11%, 320px));
  min-width: var(--ws-scene-width, clamp(140px, 11%, 320px));
  flex-shrink: 0;
  background: transparent;
}

/* <900px：三栏 210+200+240 在 800 宽窗口里会把项目栏挤到只剩省略号。
   按 DESIGN.md §9，集合栏改由 WorkspacePage 折叠成抽屉（默认收起、点常驻页头
   按钮展开覆盖，见 CollectionList.vue / WorkspacePage.vue）；场景栏是切场景的主干，
   这里仍只收窄到 140px 保留可见，项目栏自己有 min-width:0（WorkspacePage），
   功能都不丢，也不会横向溢出。 */
@media (max-width: 900px) {
  .scene-rail { width: 140px; min-width: 140px; }
}

/* 分组头：可点击折叠；箭头旋转给出展开/收起信号 */
.qd-group-header {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  padding: 5px 10px 3px;
  cursor: pointer;
  user-select: none;
  color: var(--color-text-caption);
  font-size: var(--text-caption);
  font-weight: 600;
  letter-spacing: 0.03em;
}
.qd-group-header:hover { color: var(--color-text-secondary); }
.qd-group-caret {
  flex-shrink: 0;
  transition: transform var(--transition-fast);
}
.qd-group-caret.open { transform: rotate(90deg); }
.qd-group-title {
  flex: 1;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.qd-group-count { font-size: var(--text-2xs); opacity: 0.65; }
.qd-group-list { list-style: none; margin: 0; padding: 0; }
.ws-fav-star { color: var(--color-accent-ink); }
.ws-sort-row {
  display: flex; align-items: center; gap: var(--space-2);
  padding: 0;
}
.ws-sort-label { flex-shrink: 0; font-size: var(--text-caption); color: var(--color-text-caption); }
.ws-sort-select {
  flex: 1; min-width: 0; height: 26px; padding: 0 var(--space-2);
  border: 1px solid var(--color-border); border-radius: var(--radius-xs);
  background: var(--color-bg-tertiary); color: var(--color-text-secondary);
  font-size: var(--text-caption); font-family: inherit; outline: none;
}
.ws-sort-row.is-disabled { opacity: var(--opacity-disabled); }
/* 分组态拖拽禁用的行内说明：小字弱化，但始终可见 */
.qd-group-drag-hint {
  margin: 0;
  padding: 4px 10px;
  color: var(--color-text-caption);
  font-size: var(--text-caption);
  line-height: 1.5;
}

</style>
