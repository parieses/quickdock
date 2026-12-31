<script setup lang="ts">
import { ref, inject, computed, watch, reactive, nextTick } from 'vue'
import { useI18n } from 'vue-i18n'
import { useWorkspaceStore } from '../stores/workspace'
import { Plus, Pencil, Trash2, Play, ChevronRight, Star, SlidersHorizontal } from '@lucide/vue'
import TypeIcon from './TypeIcon.vue'
import QdSearchBox from './QdSearchBox.vue'
import CreateDialog from './CreateDialog.vue'
import { getErrorMessage } from '../utils/error'
import { unwrap } from '../utils/api'
import { matchesTextOrPinyin } from '../utils/pinyin'
import { useCollectionFields } from '../composables/useCollectionFields'
import { sortWorkspaceRows, type WsSortMode } from '../utils/workspaceSort'
import { writeStored } from '../utils/storage'
import { ItemsBatchMove } from '../../bindings/quickdock/services/collection/collectionservice'
import { reportError } from '../utils/reportError'
import type { Collection, ToastAPI } from '../types'

const store = useWorkspaceStore()
const { t } = useI18n()
const toast = inject<ToastAPI>('toast')!
const toolsOpen = ref(false)
// 窄屏下集合栏是覆盖式抽屉：选中集合后要通知父页收起，让用户直接看到项目列表，
// 否则抽屉一直盖在上面，还得再点一次页头按钮才能关。宽屏下父页忽略此状态即可。
const emit = defineEmits<{ (e: 'select-collection'): void }>()

// ---- 局部过滤 ----
// 全局搜索（SceneRail）跨全部已打开场景，集合多了以后「在这一屏里定位一个集合」
// 仍要逐行看。局部过滤只作用于当前场景下的集合，与全局搜索叠加生效：
// 全局搜索结果集 → 本框再过滤。拖拽排序在过滤态禁用（重排一个被裁过的列表会错位）。
const localQuery = ref('')
const filtering = computed(() => localQuery.value.trim().length > 0)

const SORT_KEY = 'quickdock.ws.collectionSort'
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

const visibleCollections = computed(() => {
  const q = localQuery.value.trim().toLowerCase()
  const base = sortWorkspaceRows(store.filteredCollections, sortMode.value)
  if (!q) return base
  return base.filter(c => matchesTextOrPinyin([c.name, c.type], q, 'c:' + c.id))
})

// ---- 按 groupName 分组折叠渲染 ----
// 与 SceneRail 同构：同名归一组，空 groupName 视为「未分组」沉底；
// 无任何分组时退化为单层列表（拖拽排序仍可用），一旦出现分组即禁用拖拽（跨组重排无意义）。
const UNGROUPED = ''
const groupedCollections = computed(() => {
  const buckets = new Map<string, Collection[]>()
  for (const c of visibleCollections.value) {
    const g = (c.groupName ?? '').trim()
    if (!buckets.has(g)) buckets.set(g, [])
    buckets.get(g)!.push(c)
  }
  const out = [...buckets.entries()].map(([name, cols]) => ({
    name,
    label: name || t('mon_group_none'),
    cols,
  }))
  out.sort((a, b) => {
    if (a.name === UNGROUPED && b.name !== UNGROUPED) return 1
    if (a.name !== UNGROUPED && b.name === UNGROUPED) return -1
    return a.label.localeCompare(b.label, 'zh-Hans-CN')
  })
  return out
})
const hasGroupsCollection = computed(() => groupedCollections.value.some(g => g.name !== UNGROUPED))
// 拖拽重排用的扁平顺序（含分组后的真实展示顺序）；分组成员 >1 时拖拽被禁用，此值仅在单层态生效。
const flatVisibleIds = computed(() => groupedCollections.value.flatMap(g => g.cols.map(c => c.id)))

const collapsedGroups = reactive(new Set<string>())
function toggleGroupCol(name: string) {
  if (collapsedGroups.has(name)) collapsedGroups.delete(name)
  else collapsedGroups.add(name)
}

// 换场景时清空局部过滤：留着上个场景的关键词，新场景列表会「莫名其妙少一半」
watch(() => store.activeSceneId, () => { localQuery.value = '' })

const showCollectionDialog = ref(false)
// 字段定义与「无集合」整页引导共用（composables/useCollectionFields），不在此处重复声明
const collectionFields = useCollectionFields()

const editingCollection = ref<Collection | null>(null)
const showEditDialog = ref(false)

function handleCollectionClick(collectionId: string) {
  store.selectCollection(collectionId)
  emit('select-collection')
}

// 「打开」按集合自己的 open_strategy 执行（single / batch / all）。
// 之前这个字段只在表单里存在，选了没有任何行为差异。
async function handleOpenByStrategy(col: Collection) {
  try {
    const n = await store.openCollectionByStrategy(col)
    if (n === 0) toast.success(t('collectionHasNoItems'))
    else if (n > 0) toast.success(t('collectionOpenedN', { n }))
  } catch (e) {
    toast.error(t('openAllFailed') + ': ' + getErrorMessage(e))
  }
}

function openStrategyTitle(col: Collection) {
  const s = (col.openStrategy || 'single') as 'single' | 'batch' | 'all'
  return t('openStrategy') + ': ' + t(`openStrategies.${s}`)
}

async function handleCreateCollection(values: Record<string, string>) {
  try {
    const col = await store.addCollection(values.name, values.type, values.openStrategy || 'single', values.groupName)
    if (values.favorite === '1') {
      await store.updateCollectionAction(col.id, { favorite: 1 })
    }
    showCollectionDialog.value = false
  } catch (e) {
    toast.error(t('createFailed') + ': ' + getErrorMessage(e))
  }
}

async function handleEditCollection(values: Record<string, string>) {
  if (!editingCollection.value) return
  try {
    await store.updateCollectionAction(editingCollection.value.id, {
      name: values.name, type: values.type, openStrategy: values.openStrategy || 'single', groupName: values.groupName,
      favorite: values.favorite === '1' ? 1 : 0,
      noSearch: values.noSearch === '1' ? 1 : 0,
    })
    showEditDialog.value = false
    editingCollection.value = null
  } catch (e) {
    toast.error(t('updateFailed') + ': ' + getErrorMessage(e))
  }
}

async function handleDeleteCollection(collectionId: string) {
  if (toast && !(await toast.confirm(t('confirmDeleteCollection')))) return
  try { await store.removeCollection(collectionId) } catch (e) { toast?.error(t('deleteFailed') + ': ' + getErrorMessage(e)) }
}

// ---- 右键菜单 ----
//
// 行尾那三个按钮（打开 / 编辑 / 删除）在 240px 宽的栏里只放得下图标，而且它们
// 只在鼠标悬停时才显眼；右键是清单类界面更自然的入口，与项目栏（ItemList）保持
// 同一套语言：遮罩层点哪都关，菜单自身 stop 掉。
const ctx = ref<{ x: number; y: number; col: Collection } | null>(null)

function openContextMenu(e: MouseEvent, col: Collection) {
  ctx.value = { x: e.clientX, y: e.clientY, col }
  // 贴右/贴底往回收，否则菜单被窗口裁掉一半
  nextTick(() => {
    const c = ctx.value
    if (!c) return
    c.x = Math.min(c.x, window.innerWidth - 184)
    c.y = Math.min(c.y, window.innerHeight - 116)
  })
}

function closeContextMenu() {
  ctx.value = null
}

interface CtxAction {
  id: string
  label: string
  danger?: boolean
  run: () => void
}

const ctxActions = computed<CtxAction[]>(() => {
  const col = ctx.value?.col
  if (!col) return []
  return [
    { id: 'open', label: t('open'), run: () => void handleOpenByStrategy(col) },
    {
      id: 'edit',
      label: t('edit'),
      run: () => { editingCollection.value = col; showEditDialog.value = true },
    },
    { id: 'delete', label: t('delete'), danger: true, run: () => void handleDeleteCollection(col.id) },
  ]
})

const dragColId = ref<string | null>(null)

function onDragStartCol(e: DragEvent, colId: string) {
  dragColId.value = colId
  e.dataTransfer?.setData('text/plain', colId)
  e.dataTransfer?.setData('application/x-qd-drag', 'col:' + colId)
  if (e.dataTransfer) e.dataTransfer.effectAllowed = 'move'
}
function onDragEndCol() {
  dragColId.value = null
}
function onDragOverCol(e: DragEvent) {
  e.preventDefault()
}
async function onDropCol(e: DragEvent, targetId: string) {
  e.preventDefault()
  // 跨栏：项目列表拖来的 item:<id> → 移入当前集合（ ItemsBatchMove 允许跨场景）
  const cross = e.dataTransfer?.getData('application/x-qd-drag') || ''
  if (cross.startsWith('item:')) {
    const itemId = cross.slice(5)
    if (itemId) {
      try {
        const res = unwrap<{ moved: number; skipped: string[] }>(await ItemsBatchMove([itemId], targetId))
        if (res?.moved) {
          toast.success(t('wsCrossMoveCollection', { name: store.collections.find(c => c.id === targetId)?.name || '' }))
          if (store.activeCollectionId) await store.fetchItems(store.activeCollectionId)
        }
        if (res?.skipped?.length) toast.error(t('wsBatchSkipped', { n: res.skipped.length }))
      } catch (err) {
        reportError(err, 'CollectionList.dropItem')
      }
    }
    dragColId.value = null
    return
  }
  if (store.hasSearch || filtering.value || hasGroupsCollection.value || sortMode.value !== 'default') {
    dragColId.value = null
    return
  }
  const ids = flatVisibleIds.value
  const from = ids.indexOf(dragColId.value!)
  const to = ids.indexOf(targetId)
  if (from < 0 || to < 0 || from === to) {
    dragColId.value = null
    return
  }
  ids.splice(from, 1)
  ids.splice(to, 0, dragColId.value!)
  store.reorderCollections(ids)
  dragColId.value = null
}
</script>

<template>
  <section class="collection-list qd-panel">
    <div class="qd-panel-header qd-panel-tools">
      <span class="qd-panel-title">{{ t('collections') }}</span>
      <div class="qd-panel-actions">
        <button
          class="qd-icon-btn"
          :disabled="!store.activeSceneId || store.hasSearch"
          :title="store.activeSceneId && !store.hasSearch ? t('addCollection') : t('selectSceneFirst')"
          @click="showCollectionDialog = true"
        >
          <Plus :size="14" />
        </button>
        <button
          class="qd-icon-btn"
          :class="{ 'is-active': toolsOpen || filtering || sortMode !== 'default' }"
          :title="t('wsColumnTools')"
          @click="toolsOpen = !toolsOpen"
        >
          <SlidersHorizontal :size="14" />
        </button>
      </div>
      <div v-if="toolsOpen" class="qd-panel-tools-pop">
        <QdSearchBox
          class="qd-panel-search"
          v-model="localQuery"
          :placeholder="t('filterCollectionsPh')"
          :disabled="!store.activeSceneId || store.hasSearch"
          esc-to-clear
          :clear-title="t('clear')"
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
      </div>
    </div>
    <div class="qd-panel-body">
      <template v-if="visibleCollections.length">
        <template v-for="grp in groupedCollections" :key="grp.name || 'ungrouped'">
          <div v-key-click
            v-if="hasGroupsCollection"
            class="qd-group-header"
            @click="toggleGroupCol(grp.name)"
          >
            <ChevronRight :size="13" class="qd-group-caret" :class="{ open: !collapsedGroups.has(grp.name) }" />
            <span class="qd-group-title">{{ grp.label }}</span>
            <span class="qd-group-count">{{ grp.cols.length }}</span>
          </div>
          <ul v-show="!hasGroupsCollection || !collapsedGroups.has(grp.name)" class="qd-group-list">
            <li v-key-click
              v-for="col in grp.cols"
              :key="col.id"
              class="qd-row"
              :class="{ active: col.id === store.activeCollectionId, dragging: dragColId === col.id }"
              :draggable="!store.hasSearch && !filtering && !hasGroupsCollection && sortMode === 'default'"
              @click="handleCollectionClick(col.id)"
              @dragstart="onDragStartCol($event, col.id)"
              @dragend="onDragEndCol"
              @dragover="onDragOverCol"
              @drop="onDropCol($event, col.id)"
              @contextmenu.prevent="openContextMenu($event, col)"
            >
              <span class="qd-row-icon">
                <Star v-if="col.favorite" :size="15" class="ws-fav-star" :title="t('wsFavorite')" />
                <TypeIcon v-else :type="col.type ?? '目录集合'" :size="17" />
              </span>
              <span class="qd-row-main">
                <span class="qd-row-title">{{ col.name }}</span>
                <span class="qd-row-sub">{{ col.type }}</span>
              </span>
              <span v-key-click class="qd-row-actions" @click.stop>
                <button class="qd-row-btn" @click="handleOpenByStrategy(col)" :title="openStrategyTitle(col)">
                  <Play :size="13" />
                </button>
                <button class="qd-row-btn" @click="editingCollection = col; showEditDialog = true" :title="t('edit')">
                  <Pencil :size="13" />
                </button>
                <button class="qd-row-btn danger" @click="handleDeleteCollection(col.id)" :title="t('delete')">
                  <Trash2 :size="13" />
                </button>
              </span>
            </li>
          </ul>
        </template>
      </template>
      <div v-else class="qd-empty">
        <template v-if="filtering || store.hasSearch">
          <p class="qd-empty-title">{{ t('noMatchCollections') }}</p>
          <p class="qd-empty-hint">{{ t('tryOtherKeywords') }}</p>
        </template>
        <!-- 切换场景时 collectionsLoading 已置 true：此刻不渲染空状态，否则会闪一下
             「暂无集合 + 添加集合」再变成真实列表（collectionsLoading 才是真正的加载标记，
             原先错用 scenesLoading 导致闪烁）。 -->
        <template v-else-if="store.collectionsLoading"></template>
        <template v-else-if="store.activeSceneId">
          <span class="qd-empty-icon"><Plus :size="18" /></span>
          <p class="qd-empty-title">{{ t('noCollections') }}</p>
          <p class="qd-empty-hint">{{ t('createFirstCollection') }}</p>
          <button class="qd-empty-cta" @click="showCollectionDialog = true">
            <Plus :size="13" />
            <span>{{ t('addCollection') }}</span>
          </button>
        </template>
        <template v-else>
          <p class="qd-empty-title">{{ t('selectSceneFirst') }}</p>
        </template>
      </div>
    </div>

    <!-- 右键菜单：遮罩点哪都关，菜单自身 stop 掉 -->
    <div v-if="ctx" class="ctx-backdrop" @click="closeContextMenu" @contextmenu.prevent="closeContextMenu">
      <div v-menu class="ctx-menu" :style="{ left: ctx.x + 'px', top: ctx.y + 'px' }" @click.stop>
        <button
          v-for="a in ctxActions"
          :key="a.id"
          :class="['ctx-item', { danger: a.danger }]"
          @click="a.run(); closeContextMenu()"
        >{{ a.label }}</button>
      </div>
    </div>

    <CreateDialog :visible="showCollectionDialog" :title="t('addCollection')" :fields="collectionFields"
      @confirm="handleCreateCollection" @cancel="showCollectionDialog = false" />
    <CreateDialog :visible="showEditDialog" :title="t('editCollection')" :fields="collectionFields"
      :editValues="editingCollection ? { name: editingCollection.name, type: editingCollection.type ?? '目录集合', openStrategy: editingCollection.openStrategy ?? 'single', groupName: editingCollection.groupName ?? '', favorite: editingCollection.favorite ? '1' : '0', noSearch: editingCollection.noSearch ? '1' : '0' } : undefined"
      @confirm="handleEditCollection" @cancel="showEditDialog = false; editingCollection = null" />
  </section>
</template>

<style scoped>
/* 面板头 / 搜索行 / 行 / 空状态的公共外观在 styles/panels.css（qd- 前缀），
   这里只留集合栏特有的部分 */
.collection-list {
  /* 集合行的信息只有「名称 + 类型」两行短文字，300px 太奢侈；收窄到 240px。
     再窄就放不下 3 个 22px 行尾按钮 + 名称了。 */
  width: var(--ws-collection-width, clamp(180px, 15%, 380px));
  min-width: var(--ws-collection-width, clamp(180px, 15%, 380px));
  flex-shrink: 0;
  background: transparent;
}

/* <900px：集合栏真正折叠成抽屉（DESIGN.md §9），不再只是收窄到 180px。
   默认 width:0 + 移出，功能仍在 DOM 里；点常驻页头按钮后由 WorkspacePage 的
   .is-collection-open 展开成覆盖层，展开宽度仍走 --collection-width token
   （单一来源在 WorkspacePage，这里不写死展开宽度）。 */
@media (max-width: 900px) {
  .collection-list {
    width: 0;
    min-width: 0;
    transform: translateX(-100%);
    border-right-width: 0;
    pointer-events: none;
    transition: width var(--transition-base), min-width var(--transition-base),
      transform var(--transition-base);
  }
}

/* 分组头（与 SceneRail 同款样式语义） */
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

/* 右键菜单：与 ItemList / GitPage 同一套视觉（fixed + 透明遮罩） */
.ctx-backdrop {
  position: fixed; inset: 0; z-index: var(--z-ctx-backdrop);
}
.ctx-menu {
  position: fixed; min-width: 168px; padding: var(--space-2);
  background: var(--color-popover-bg); border: 1px solid var(--popover-border-color);
  border-radius: var(--radius-md); box-shadow: var(--shadow-lg);
  display: flex; flex-direction: column; gap: 1px;
}
.ctx-item {
  display: flex; align-items: center; height: 28px; padding: 0 10px;
  border: none; border-radius: var(--radius-sm); background: none;
  color: var(--color-text-secondary); font-size: var(--text-sm); font-family: inherit;
  text-align: left; cursor: pointer;
}
.ctx-item:hover { background: var(--color-bg-hover); color: var(--color-text-primary); }
.ctx-item.danger { color: var(--color-danger-ink); }
.ctx-item.danger:hover { background: var(--color-danger-bg); color: var(--color-danger-ink); }
</style>
