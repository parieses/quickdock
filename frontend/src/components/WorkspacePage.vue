<script lang="ts">
// 模块级留存命令面板的定位载荷。这不是新增导航机制：切页仍由 App.vue 监听
// palette:locate 后走 navigateTo(page, target) → pendingTarget；这里只是补存载荷。
//
// 为什么必须在模块顶层、而不是组件内 Events.On：本页不在 KeepAlive 白名单里，
// 应用默认停在 dashboard，从别处点面板结果跳过来时本组件尚未挂载，组件内注册
// 监听会漏掉这一次事件；而 navigateTo 的 target 只有 "scene:<id>" /
// "collection:<id>"，定位必需的 workspaceId / sceneId 带不过来。本文件被
// registry.ts 静态 import，模块顶层随应用启动即注册，与组件挂载时机无关。
import { Events } from '@wailsio/runtime'

let lastPaletteLocate: { id: string; workspaceId: string; sceneId: string } | null = null

function rememberPaletteLocate(ev: unknown) {
  let p: unknown = ev
  if (ev && typeof ev === 'object' && 'data' in ev) p = (ev as { data: unknown }).data
  if (typeof p === 'string') {
    try { p = JSON.parse(p) } catch { return }
  }
  if (!p || typeof p !== 'object') return
  const d = p as { page?: unknown; target?: unknown; id?: unknown; workspaceId?: unknown; sceneId?: unknown }
  if (d.page !== 'workspace' || !d.target) return
  lastPaletteLocate = {
    id: String(d.id || ''),
    workspaceId: String(d.workspaceId || ''),
    sceneId: String(d.sceneId || ''),
  }
}
// HMR 重算模块会重复注册：先摘掉上一次的监听（Events.On 返回 off）。
// 整段包 try/catch：模块顶层在应用启动最早期求值，万一运行时还没就绪，
// 也绝不能因为一个「定位」的边角逻辑把整个界面拖成白屏。
try {
  const g = globalThis as typeof globalThis & { __qdPaletteLocateOff__?: () => void }
  if (typeof g.__qdPaletteLocateOff__ === 'function') g.__qdPaletteLocateOff__()
  g.__qdPaletteLocateOff__ = Events.On('palette:locate', rememberPaletteLocate)
} catch { /* 监听没挂上：定位会降级为静默忽略，不影响切页 */ }
</script>

<script setup lang="ts">
/**
 * 启动台复合页：无场景 / 无集合 / 常规三栏 三档状态。
 *
 * 为什么几档留在一个组件里而不是拆开：它们共用同一份状态（store 的
 * scenes / collections 与两个 loading 标记），拆开就得把
 * computed 传进来传出去，而每档之间的切换条件正是那些 computed。
 * 工作空间概念已移除，原来的「首次使用」档随之消失：空库直接进「无场景」引导。
 *
 * 为什么从 App.vue 搬出来：App 的内容区原本是「专属分支 + 注册页
 * <component :is>」两套写法，前者有 4 层嵌套。搬出来之后 App 只剩一套通用渲染，
 * 启动台在注册表里跟 notes / monitor 等页完全同权 —— 差别只在本组件内部。
 *
 * 布局注意：外层 .page-shell 是 display:contents（见 App.vue），所以本组件的
 * 根节点会直接成为 .app-content（flex column）的子项，得自己撑满并管好纵向排列。
 */
import { ref, computed, defineAsyncComponent, watch, onMounted, nextTick } from 'vue'
import { useI18n } from 'vue-i18n'
import { PanelLeft, PanelLeftClose } from '@lucide/vue'
import { useWorkspaceStore } from '../stores/workspace'
// 命令面板「点结果 → 落到具体场景/集合」：目标由 bridge 的 pendingTarget 带过来
import { pendingTarget } from '../composables/bridge'
import { unwrap } from '../utils/api'
import { readPaneRatio, paneRatioFromPx, paneCssWidth, savePaneRatio } from '../utils/paneRatio'
import { ListAllItems } from '../../bindings/quickdock/services/appservice'
import { ListScenes } from '../../bindings/quickdock/services/scene/sceneservice'
import { ListCollections } from '../../bindings/quickdock/services/collection/collectionservice'
import type { Collection, CollectionItem, Scene } from '../types'
import PageHeader from './PageHeader.vue'
import SceneTags from './SceneTags.vue'
import SceneRail from './SceneRail.vue'
import CollectionList from './CollectionList.vue'
import ItemList from './ItemList.vue'

// 两档整页引导：无场景 / 无集合，异步化避免进主 chunk
const EmptyGuide = defineAsyncComponent(() => import('./EmptyGuide.vue'))

const store = useWorkspaceStore()
const { t } = useI18n()
const emit = defineEmits<{ (e: 'open-settings', page?: string): void }>()

// 已选到工作空间、场景列表加载完毕、但一个场景都没有。
// 必须带 !scenesLoading，否则切换工作空间时 scenes 先被清空，引导页会闪一下。
// 这一档要占满整个内容区（连场景栏一起收掉），否则会留下一个空荡荡的场景列。
// 场景列表加载完毕、但一个场景都没有 → 整页引导（连场景栏一起收掉）。
// 必须带 !scenesLoading，否则首拉 / 刷新时 scenes 先是空的，引导页会闪一下。
const showWorkspaceGuide = computed(() =>
  store.scenes.length === 0 &&
  !store.scenesLoading &&
  !store.loading &&
  !store.hasSearch
)

// 「当前场景下一个集合都没有」这一档：引导页占满集合 + 项目两块区域。
// 只有两个空列表并排、各自写一句「点击上方 +」时，用户看到的是两片空白。
// 同样要带 !collectionsLoading，否则切换场景时 collections 先被清空会闪。
const showCollectionsGuide = computed(() =>
  !!store.activeSceneId &&
  store.collections.length === 0 &&
  !store.collectionsLoading &&
  !store.hasSearch
)

// 场景标签并入常驻页头，只在「有场景且不是无场景引导」时渲染。
// 与 showHeaderActions 的差别：无集合引导态仍要保留标签（场景是可切/可关的），
// 只是集合栏那块换成引导页；无场景那一档才完全不渲染标签。
const showSceneTabs = computed(() => !showWorkspaceGuide.value)

// 常驻页头只在「常规三栏」态放操作按钮；两档引导态（无场景 / 无集合）
// 只显示标题 —— 那几档不渲染集合栏，折叠按钮放上去没有对象可切。
const showHeaderActions = computed(() =>
  !showWorkspaceGuide.value && !showCollectionsGuide.value
)

// 集合栏抽屉开关（<900px 生效，见下方模板与 CSS）。默认 false = 抽屉收起，
// 点常驻页头按钮切到 true = 抽屉展开覆盖内容区；≥900px 集合栏恒显示、按钮隐藏，
// 本值不参与布局。命名沿用桌面折叠开关，窄屏下由 CSS 媒体查询把「未切换」映射成
// 默认收起的抽屉（不做 JS resize 监听），toggle 后由 .is-collection-open 展开。
const collectionDrawerOpen = ref(false)

// ---- 三栏宽度可拖拽并持久化：存父容器占比，clamp 保留可读 px 上下限 ----
const SCENE_KEY = 'quickdock.ws.sceneRatio'
const COLLECTION_KEY = 'quickdock.ws.collectionRatio'
const SCENE_RANGE = [140, 320] as const
const COLLECTION_RANGE = [180, 380] as const
const SCENE_DEFAULT = 0.11
const COLLECTION_DEFAULT = 0.15
const sceneRatio = ref(readPaneRatio(SCENE_KEY))
const collectionRatio = ref(readPaneRatio(COLLECTION_KEY))
// 运行时计算值经 CSS 变量下发给子栏，属于 R7 例外（无需内联每条样式）
const wsWidthStyle = computed(() => {
  const s: Record<string, string> = {}
  if (sceneRatio.value > 0) s['--ws-scene-width'] = paneCssWidth(sceneRatio.value, SCENE_DEFAULT, ...SCENE_RANGE)
  if (collectionRatio.value > 0) s['--ws-collection-width'] = paneCssWidth(collectionRatio.value, COLLECTION_DEFAULT, ...COLLECTION_RANGE)
  return s
})
function startResize(which: 'scene' | 'collection', e: PointerEvent) {
  if (e.button !== 0) return
  e.preventDefault()
  const target = e.currentTarget as HTMLElement
  const containerW = target.parentElement?.clientWidth ?? 0
  const startW = target.previousElementSibling?.getBoundingClientRect().width ?? 0
  const startX = e.clientX
  const [min, max] = which === 'scene' ? SCENE_RANGE : COLLECTION_RANGE
  target.setPointerCapture(e.pointerId)
  target.classList.add('dragging')
  document.body.classList.add('is-col-resizing')
  const onMove = (ev: PointerEvent) => {
    const r = paneRatioFromPx(startW + ev.clientX - startX, containerW, min, max)
    if (!r) return
    if (which === 'scene') sceneRatio.value = r
    else collectionRatio.value = r
  }
  const onUp = () => {
    target.removeEventListener('pointermove', onMove)
    target.removeEventListener('pointerup', onUp)
    target.removeEventListener('pointercancel', onUp)
    target.classList.remove('dragging')
    document.body.classList.remove('is-col-resizing')
    savePaneRatio(which === 'scene' ? SCENE_KEY : COLLECTION_KEY,
      which === 'scene' ? sceneRatio.value : collectionRatio.value)
  }
  target.addEventListener('pointermove', onMove)
  target.addEventListener('pointerup', onUp)
  target.addEventListener('pointercancel', onUp)
}
function resetResize(which: 'scene' | 'collection') {
  if (which === 'scene') { sceneRatio.value = 0; savePaneRatio(SCENE_KEY, 0) }
  else { collectionRatio.value = 0; savePaneRatio(COLLECTION_KEY, 0) }
}

// 项目列表实例：wiki 深链定位走它暴露的 flashItemById（虚拟滚动需按 id 先滚再找 DOM）
const itemListRef = ref<InstanceType<typeof ItemList> | null>(null)
// 场景栏实例：页头「导入」按钮复用它的 openImport，避免两份导入链路
const sceneRailRef = ref<InstanceType<typeof SceneRail> | null>(null)
// 页头副标题对齐 demo：「N 个场景 · 当前：X」
const headerSubtitle = computed(() =>
  store.activeScene
    ? t('wsSceneSummary', { n: store.scenes.length, name: store.activeScene.name })
    : t('wsSubtitle'),
)

// ---- 命令面板深链定位（scene / collection / item）----
// target 形如 "scene:<id>" / "collection:<id>" / "item:<id>"；workspaceId / sceneId
// 在事件载荷里，由上面模块级监听留存。按「工作空间 → 场景 → 集合」逐级落下，
// 任一级找不到就静默忽略。item 额外反查所属集合，见 applyItemLocate。
interface LocateReq {
  kind: 'scene' | 'collection' | 'item'
  id: string
  workspaceId: string
  sceneId: string
}
let activeLocate: LocateReq | null = null
let locating = false

/** 解析 target：兼容 "kind:id"，也兼容主 agent 把整包载荷 JSON 化后透传的形式。 */
function parseLocate(raw: string): LocateReq | null {
  let kind = '', id = '', workspaceId = '', sceneId = '', target = raw
  if (raw.trim().startsWith('{')) {
    try {
      const o = JSON.parse(raw) as Record<string, string>
      target = o.target || o.navTarget || ''
      kind = o.kind || ''
      id = o.id || ''
      workspaceId = o.workspaceId || ''
      sceneId = o.sceneId || ''
    } catch { /* 非 JSON，落到下面的 kind:id 解析 */ }
  }
  if (!kind || !id) {
    const m = /^(scene|collection|item):(.+)$/.exec(target)
    if (!m) return null
    kind = m[1]
    id = m[2]
  }
  // 简单形式缺的 workspaceId / sceneId 从事件载荷补齐（按 id 对齐，别用到上一条的）
  if (lastPaletteLocate && lastPaletteLocate.id === id) {
    if (!workspaceId) workspaceId = lastPaletteLocate.workspaceId
    if (!sceneId) sceneId = lastPaletteLocate.sceneId
  }
  if (kind !== 'scene' && kind !== 'collection' && kind !== 'item') return null
  return { kind, id, workspaceId, sceneId }
}

function consumePendingTarget() {
  const p = pendingTarget.value
  if (!p || p.page !== 'workspace' || !p.target) return
  const raw = p.target
  // 取走即清空：本页不保活，留着下次从侧栏进来会重复定位到旧条目
  pendingTarget.value = null
  const req = parseLocate(raw)
  if (!req) return // 解析不出 → 静默忽略
  activeLocate = req
  if (lastPaletteLocate && lastPaletteLocate.id === req.id) lastPaletteLocate = null
  void tryApply()
}

/** store.initialize() 在 App.vue.onMounted 里跑，子页更早挂载 → 清单可能还没拉回来。 */
async function tryApply() {
  if (!activeLocate || locating) return
  if (store.loading || store.scenesLoading) return // 清单还在拉，等下面的 watch 在数据到位后重试
  const req = activeLocate
  locating = true
  try {
    await applyLocate(req)
  } catch { /* 任一级查询失败都当「定位不到」，静默忽略即可 */ }
  finally {
    locating = false
    activeLocate = null
  }
}

async function applyLocate(req: LocateReq) {
  // 搜索态下三栏显示的是搜索结果，不是常规树，先退回常规视图
  store.clearSearch()
  // item:<id> 由 wiki 链接直接发起，没有 palette:locate 事件载荷，单独处理。
  if (req.kind === 'item') {
    await applyItemLocate(req.id)
    return
  }
  // 已无工作空间层级：直接落到场景。目标场景不在清单里（已删）→ 静默忽略。
  if (req.kind === 'scene') {
    if (store.scenes.some(s => s.id === req.id)) await store.selectScene(req.id)
    return
  }
  // 集合：先落到所属场景，再选中集合；任一层已被删除都静默忽略
  if (req.sceneId && store.scenes.some(s => s.id === req.sceneId)) {
    await store.selectScene(req.sceneId)
  }
  if (store.collections.some(c => c.id === req.id)) await store.selectCollection(req.id)
}

/**
 * item:<id>：wiki 链接跳到具体条目。条目按集合懒加载，内存里只有当前集合，
 * 故用 ListAllItems 的全量池反查 collectionId，再按「场景 → 集合」逐级落下
 * （与 scene/collection 分支同一套 store 动作）。任一环查不到就静默返回。
 */
async function applyItemLocate(id: string) {
  store.clearSearch()
  const all = unwrap<CollectionItem[]>(await ListAllItems()) || []
  const item = all.find(x => x.id === id)
  if (!item) return
  // 该集合可能不在当前场景：逐个场景找，找到才继续。
  const scenes = unwrap<Scene[]>(await ListScenes()) || []
  let sceneId = ''
  for (const s of scenes) {
    const cols = unwrap<Collection[]>(await ListCollections(s.id)) || []
    if (cols.some(c => c.id === item.collectionId)) { sceneId = s.id; break }
  }
  if (!sceneId) return
  if (store.activeSceneId !== sceneId) await store.selectScene(sceneId)
  if (store.activeCollectionId !== item.collectionId) await store.selectCollection(item.collectionId)
  await nextTick()
  // 交给 ItemList 按 id 定位：它会先处理虚拟滚动（>100 条时目标行未渲染），
  // 再滚动 + 短暂高亮。按标题文本找行的旧做法在大集合里必然静默跳过、同名还会误命。
  await itemListRef.value?.flashItemById(id)
}

watch(pendingTarget, consumePendingTarget, { immediate: true })
// 双重兜底：异步组件竞态下若 immediate 那次因数据未就绪被跳过，挂载后再补一次
onMounted(consumePendingTarget)
// initialize() 晚于子页挂载 / 清单回填时，数据就绪后再触发一次定位
watch([() => store.loading, () => store.scenesLoading], () => { void tryApply() })
</script>

<template>
  <div class="ws-root" :class="{ 'is-collection-open': collectionDrawerOpen }" :style="wsWidthStyle">
    <!-- 常驻共享页头：四档状态共用同一条横栏，下面只替换 body。
         场景标签紧跟标题排在同一行（原来单独占 46px 一条横栏，页头右侧全空），
         引导态只显示标题、不带标签和操作按钮（集合栏折叠按钮在引导态没有对象可切）。 -->
    <PageHeader class="is-tight">
      <template #titles>
        <h2 class="qd-page-title">{{ t('navWorkspace') }}</h2>
        <span class="qd-page-sub" :title="headerSubtitle">{{ headerSubtitle }}</span>
      </template>
      <SceneTags v-if="showSceneTabs" />
      <div v-if="showHeaderActions" class="qd-page-actions">
        <button
          type="button"
          class="qd-icon-btn ws-collection-toggle"
          :aria-label="collectionDrawerOpen ? t('collapseCollections') : t('expandCollections')"
          :aria-expanded="collectionDrawerOpen"
          aria-controls="ws-collections"
          :title="collectionDrawerOpen ? t('collapseCollections') : t('expandCollections')"
          @click="collectionDrawerOpen = !collectionDrawerOpen"
        >
          <component :is="collectionDrawerOpen ? PanelLeftClose : PanelLeft" :size="16" />
        </button>
        <button
          type="button"
          class="qd-btn"
          :disabled="store.hasSearch"
          @click="sceneRailRef?.openImport()"
        >{{ t('sceneImport') }}</button>
        <button
          type="button"
          class="qd-btn qd-btn-primary"
          :disabled="!store.activeCollectionId || store.hasSearch"
          @click="itemListRef?.handleAddItem()"
        >+ {{ t('addItem') }}</button>
      </div>
    </PageHeader>

    <!-- 加载失败错误态：必须排在引导之前，否则会先把「连不上后端」显示成「还没有场景」 -->
    <div v-if="store.error" class="ws-load-error">
      <div class="ws-load-error-inner">
        <p class="ws-load-error-title">{{ t('loadFailed') }}</p>
        <p class="ws-load-error-msg">{{ store.error }}</p>
        <button class="qd-btn" :disabled="store.loading" @click="store.initialize()">
          {{ t('retry') }}
        </button>
      </div>
    </div>

    <!-- 空状态引导页（加载成功但确实一个场景都没有）：整页占满页头以下的剩余区域。
         加 !store.loading 是为了重试/首拉期间不闪出引导。 -->
    <EmptyGuide
      v-else-if="showWorkspaceGuide"
      class="ws-guide"
      variant="scene"
      @open-settings="emit('open-settings', $event)"
    />

    <!-- 常规内容 -->
    <template v-else>
      <div class="ws-body" :class="{ 'is-guide': showCollectionsGuide }">
        <!-- 三栏起点：场景 → 集合 → 项目，共用同一条顶部基线。
             标签已移入页头，这里直接从页头下缘开始，不再多占一行 -->
        <SceneRail ref="sceneRailRef" />
        <div v-if="!showCollectionsGuide" class="ws-resizer ws-resizer-scene"
             role="separator" aria-orientation="vertical"
             @pointerdown="startResize('scene', $event)" @dblclick="resetResize('scene')" />
        <!-- 当前场景下没有集合：引导页占满「集合 + 项目」两块区域 -->
        <EmptyGuide
          v-if="showCollectionsGuide"
          variant="collection"
          @open-settings="emit('open-settings', $event)"
        />
        <template v-else>
          <CollectionList id="ws-collections" class="ws-collections"
                          @select-collection="collectionDrawerOpen = false" />
          <div class="ws-resizer ws-resizer-collection"
               role="separator" aria-orientation="vertical"
               @pointerdown="startResize('collection', $event)" @dblclick="resetResize('collection')" />
          <ItemList ref="itemListRef" class="ws-items" />
        </template>
      </div>
    </template>
  </div>
</template>

<style scoped>
/* 根节点直接作为 .app-content（flex column）的子项：撑满剩余高度、自己管纵向排列。
   min-height:0 让常驻页头固定、其下的 body 能收缩；引导态与常规态共用这条横栏，
   只替换 body，不会出现双页头或切状态时高度跳变。 */
.ws-root {
  flex: 1;
  min-width: 0;
  min-height: 0;
  display: flex;
  flex-direction: column;
  overflow: hidden;
}
/* 整页引导态：占满页头以下的剩余区域（EmptyGuide 自带 height:100%，
   min-height:0 保证它在 flex column 里能收缩到剩余高度而不撑破 .ws-root）。 */
.ws-guide { flex: 1; min-height: 0; }

/* 集合栏折叠按钮：≥900px 集合栏恒显示，按钮隐藏 */
.ws-collection-toggle { display: none; }

/* 场景 → 集合 → 项目：一整块 surface 切三列，栏间仅 hairline（demo .split 口径）。
   外层 20px 用 margin 而不是 padding：padding 会把空白包进卡片底色里，
   让卡片贴着页头/侧栏/窗口边缘，红框那种「间隔没了」就是这么来的。
   margin 留的是窗口底色间隔，卡片从间隔边缘直接起，与 demo .page-body+.split 一致。 */
.ws-body {
  flex: 1;
  min-height: 0;
  display: flex;
  overflow: hidden;
  margin: var(--page-gutter-tight);
}
.ws-body:not(.is-guide) {
  background: var(--color-card-bg);
  border: 1px solid var(--card-border-color);
  border-radius: var(--radius-lg);
  box-shadow: var(--card-highlight);
}

.ws-collections { flex-shrink: 0; }
.ws-items { flex: 1; min-width: 0; }
/* 无集合引导态不渲染场景分隔条，场景栏自己补 1px 边线 */
.ws-body.is-guide .scene-rail { border-right: 1px solid var(--color-border); }
/* 三栏拖拽分隔条：不铺实色，只留 1px 分隔线；材质档下由 style.css 让开底色 */
.ws-resizer {
  width: 6px; flex-shrink: 0; cursor: col-resize;
  background: transparent; border-right: 1px solid var(--color-border);
  transition: border-color var(--transition-fast);
}
.ws-resizer:hover, .ws-resizer.dragging { border-right-color: var(--color-accent-border-strong); }

/* <900px：集合栏折叠成抽屉（DESIGN.md §9）。默认收起由 CollectionList.vue 的
   媒体查询负责（width:0 / 移出），这里只在点按钮后把 .is-collection-open 展开成
   覆盖层：负 margin 抵消占位，ItemList 不被挤窄、没有宽度跳变；宽度仍走
   --ws-collection-width。全靠媒体查询 + 修饰类，不做 JS resize 监听。 */
@media (max-width: 900px) {
  .ws-collection-toggle { display: flex; }
  .ws-resizer-collection { display: none; }
  .ws-root.is-collection-open .ws-body .ws-collections {
    position: relative;
    z-index: 20;
    width: var(--ws-collection-width, clamp(180px, 15%, 380px));
    min-width: var(--ws-collection-width, clamp(180px, 15%, 380px));
    margin-right: calc(0px - var(--ws-collection-width, clamp(180px, 15%, 380px)));
    transform: translateX(0);
    border-right: 1px solid var(--color-border);
    pointer-events: auto;
    box-shadow: var(--shadow-lg);
  }
}

/* 加载失败错误态：占满页头以下区域，居中给出错误原因与重试按钮，
   与「首次使用」引导互斥，避免把后端故障误读成空数据。 */
.ws-load-error {
  flex: 1;
  min-height: 0;
  display: flex;
  align-items: center;
  justify-content: center;
  padding: var(--space-6);
}
.ws-load-error-inner {
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: var(--space-3);
  max-width: 520px;
  text-align: center;
}
.ws-load-error-title { font-weight: 600; }
.ws-load-error-msg {
  color: var(--color-danger-ink);
  font-size: var(--text-sm);
  overflow-wrap: anywhere;
}
/* 条目深链落点：配合 flashItemRow 的短暂高亮（ItemList 行由 :deep 命中） */
:deep(.qd-row.qd-link-flash) { background: var(--color-accent-bg); outline: 1px solid var(--color-accent-border); }
</style>
