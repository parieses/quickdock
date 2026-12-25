<script setup lang="ts">
import { ref, inject, computed, nextTick, onMounted, onUnmounted, type Component } from 'vue'
import { useI18n } from 'vue-i18n'
import NavBadge from './NavBadge.vue'
import NotificationCenter from './NotificationCenter.vue'
import { getErrorMessage } from '../utils/error'
import { writeStored } from '../utils/storage'
import type { ToastAPI } from '../types'
import { Events } from '@wailsio/runtime'
// 导航项图标已收敛到 pages/registry（纯数据），侧边栏仅保留仍在本文件直接使用的图标
import {
  ChevronDown, ChevronLeft, ChevronRight, Settings,
  EyeOff, ArrowUp, ArrowDown, RotateCcw,
} from '@lucide/vue'
// navEntries 不再直接使用：可见性/顺序交给 useNavPrefs，它内部仍以 registry 为唯一真相
import type { NavDotKind } from '../pages/registry'

import { useNavPrefs } from '../composables/useNavPrefs'
import { useNavBadges } from '../composables/useNavBadges'
import { aiGenerating, aiFinishedUnread } from '../composables/bridge'

const { t } = useI18n()

const emit = defineEmits<{
  (e: 'navigate', page: string): void
  (e: 'open-settings'): void
}>()
const props = defineProps<{
  currentPage: string
  // 正在启动中的导航项 id（App 报告，如 dsh 唤起原生窗口期间传 'dsh'）：
  // 该行换 spinner + 禁用 + 文案变「启动中」。Sidebar 不需要认识「dsh」是什么。
  busyPage?: string
}>()
const toast = inject<ToastAPI>('toast')!

// 导航显隐 + 排序的本地偏好（唯一数据源，设置页与侧栏共用同一份）
const { orderedNav, visibleNav, hiddenNav, hideNav, showNav, moveNav, canMoveUp, canMoveDown } = useNavPrefs()

// 通用角标：注册 polling + 跟随 currentPage 自动打已读。
// 为什么这里需要用 object spread：useNavPrefs 已经顶着 orderedNav 同名变量了。
const navBadge = useNavBadges(() => props.currentPage)
const settingsBadge = navBadge.settingsBadge

// 崩溃记录藏在「设置 → 日志」里。已读水位由设置弹窗在**真正进入日志页**时打，
// 这里不能提前清：否则侧栏红点一点开设置就消失，设置菜单里又没有任何对应标识，
// 用户看到红点却无从知道它指的是哪一项。
function openSettings() {
  emit('open-settings')
}

// 通知点进去要落在具体的设置页（比如崩溃记录在「日志」页）。
// 与命令面板走同一条事件通道，避免再给 Sidebar 加一个 emit 通道。
function openSettingsPage(page: string) {
  try { Events.Emit('app:open-settings', page) } catch { /* 主窗口未就绪时忽略 */ }
}

// ---- 导航项右键菜单 ----
// 用 fixed 定位跟随鼠标：菜单要浮在侧栏之上且能被全局 document click 关闭，
// 放进侧栏内会被 overflow:hidden 裁掉。
const navMenu = ref<{ id: string; x: number; y: number } | null>(null)
const navMenuEl = ref<HTMLElement | null>(null)
// 首帧先隐藏再量尺寸：贴边时菜单高/宽未知，只能等渲染完再决定是否向内翻转。
const navMenuPlacing = ref(false)

// 把菜单钳进视口：右侧/下方放不下时先向内翻转（从光标左侧/上方展开），
// 再兜底夹到边缘，保证 900px 窄窗口下点最后一两项也不会被裁。
function placeNavMenu(id: string) {
  const el = navMenuEl.value
  const m = navMenu.value
  if (!el || !m || m.id !== id) return
  const rect = el.getBoundingClientRect()
  const gap = 8
  const x = m.x + rect.width > window.innerWidth - gap ? m.x - rect.width : m.x
  const y = m.y + rect.height > window.innerHeight - gap ? m.y - rect.height : m.y
  navMenu.value = {
    id,
    x: Math.max(gap, Math.min(x, window.innerWidth - rect.width - gap)),
    y: Math.max(gap, Math.min(y, window.innerHeight - rect.height - gap)),
  }
  navMenuPlacing.value = false
}

function openNavMenu(id: string, e: MouseEvent) {
  e.preventDefault()
  e.stopPropagation()
  navMenuPlacing.value = true
  navMenu.value = { id, x: e.clientX, y: e.clientY }
  nextTick(() => placeNavMenu(id))
}
function closeNavMenu() {
  navMenu.value = null
  navMenuPlacing.value = false
}

function menuHide(id: string) {
  // 先取名字再隐藏：隐藏后它就从 visibleNav 里消失了
  const label = t(visibleNav.value.find((e) => e.id === id)?.labelKey ?? '')
  if (!hideNav(id)) {
    toast.error(t('navKeepOne'))
    return
  }
  closeNavMenu()
  toast.success(t('navHiddenToast', { name: label }) + ' · ' + t('navHiddenWhere'))
}
// 模板里 v-if="navMenu" 无法收窄类型，统一走这些 computed 取值
const menuId = computed(() => navMenu.value?.id ?? '')
const menuLabel = computed(() => t(orderedNav.value.find((e) => e.id === menuId.value)?.labelKey ?? ''))
const menuIsHidden = computed(() => hiddenNav.value.some((e) => e.id === menuId.value))

function menuMove(id: string, dir: -1 | 1) {
  moveNav(id, dir)
  closeNavMenu()
}

function menuRestore(id: string) {
  showNav(id)
  closeNavMenu()
}

// ---- 底部「已隐藏」折叠组 ----
const showHidden = ref(false)
function toggleHidden(e: MouseEvent) {
  e.stopPropagation()
  showHidden.value = !showHidden.value
}

// 展开/收起的高度过渡：列表条数不定（1~11 条），CSS 只能用 max-height 猜一个上限，
// 条数一多就被截断、条数少时收尾又慢半拍。所以用 JS 钩子量真实高度。
// 三个钩子都必须清理内联 height：留着它会让后续「取回一项」时列表高度不再自适应。
function onCollapseEnter(el: Element) {
  const e = el as HTMLElement
  const h = e.scrollHeight
  e.style.height = '0px'
  e.style.opacity = '0'
  void e.offsetHeight // 强制回流，否则同一帧内改 height 会被合并，动画不触发
  e.style.height = h + 'px'
  e.style.opacity = '1'
}
function onCollapseAfterEnter(el: Element) {
  const e = el as HTMLElement
  e.style.height = ''
  e.style.opacity = ''
}
function onCollapseLeave(el: Element) {
  const e = el as HTMLElement
  e.style.height = e.scrollHeight + 'px'
  e.style.opacity = '1'
  void e.offsetHeight
  e.style.height = '0px'
  e.style.opacity = '0'
}

// 点击外部关闭：右键菜单 / 已隐藏浮层共用（避免多个浮层互相打架）
function onDocumentClick() {
  closeNavMenu()
  showHidden.value = false
}

// 全文件只注册这一次。这里和原先的文件末尾各写过一遍，同一实例会挂两个完全相同的
// 全局 click 监听：onDocumentClick 幂等，所以没暴露成 bug，但每次点击都白跑两遍。
onMounted(() => document.addEventListener('click', onDocumentClick))
onUnmounted(() => document.removeEventListener('click', onDocumentClick))

// ---- 侧栏收起（仅显示图标） ----
const collapsed = ref(localStorage.getItem('qd_sidebar_collapsed') === '1')
function toggleCollapse() {
  collapsed.value = !collapsed.value
  // 写盘失败只影响下次启动的折叠态，静默降级即可（隐私模式 / 配额满），不打断交互。
  writeStored('qd_sidebar_collapsed', collapsed.value ? '1' : '0')
}

// ---- 导航项视图模型 ----
// 差异只有三点：是否置 active、是否有 loading/禁用态、行尾是否挂「后台仍在跑」的指示点。
// 全部来自 registry 条目的字段声明（dot / busyLabelKey / hintKey / activate），
// 模板只有一段 <button>，这里也不再判断 kind —— 新加一种导航项行为只改数据。
interface NavItemView {
  id: string
  icon: Component
  label: string
  active: boolean
  /** 启动中：图标换 spinner、禁用、文字与 title 变「启动中」 */
  busy: boolean
  disabled: boolean
  title?: string
  /** 行尾「后台活动」指示点：有值才渲染（running = 还在跑 / done = 已跑完） */
  dot?: 'running' | 'done'
  dotTitle?: string
}

// 「后台仍在运行」指示点的取值表，键是 registry 的 NavDotKind（闭集）。
// Record<NavDotKind, …> 的用处：新增一种 dot 时这里缺项会**编译报错**，
// 而不是像 string key 的 map 那样静默不显示（也就是「指示点凭空消失」）。
// 数据来源必须是响应式的（aiGenerating 等），所以表只能在 Sidebar 而不能进 registry。
const DOT_PROVIDERS: Record<NavDotKind, () => { cls: 'running' | 'done'; title: string } | undefined> = {
  // AI 页被 KeepAlive 保活，回答会在别的页面继续生成/完成，
  // 不给提示用户会以为「切走了就没了」。
  // 文案在此处就 t() 掉：模板里 v-if 无法收窄对象属性类型，
  // 拍平成两个标量字段（dot / dotTitle）就省掉了需要窄化的写法。
  ai: () => {
    if (aiGenerating.value) return { cls: 'running', title: t('aiGeneratingHint') }
    if (aiFinishedUnread.value) return { cls: 'done', title: t('aiFinishedHint') }
    return undefined
  },
}

const navItems = computed<NavItemView[]>(() =>
  visibleNav.value.map((e) => {
    const busy = props.busyPage === e.id
    const dot = e.dot ? DOT_PROVIDERS[e.dot]() : undefined
    return {
      id: e.id,
      icon: e.icon,
      label: busy ? t(e.busyLabelKey || e.labelKey) : t(e.labelKey),
      // 唤起独立窗口的入口（有 activate）不切页，所以永不置 active；
      // 它点下去会跳出当前界面，需要一句 title 说明后果（hintKey）。
      active: !e.activate && props.currentPage === e.id,
      busy,
      disabled: busy,
      // 没有 hintKey 时把 title 让给活动点：7px 的圆点单独悬停很难命中，
      // 整行悬停就能读到「AI 正在后台回答」/「已回答完成」这类说明。
      title: busy ? t(e.busyLabelKey || e.labelKey) : e.hintKey ? t(e.hintKey) : dot?.title,
      dot: dot?.cls,
      dotTitle: dot?.title,
    }
  }),
)

// 被右键隐藏的项同样可能有后台活动（典型：AI 回答生成中把 AI 藏了）。
// 复用 navItems 的同一套 dot / 角标计算，隐藏不等于「活动消失」。
const hiddenItems = computed<NavItemView[]>(() =>
  hiddenNav.value.map((e) => {
    const dot = e.dot ? DOT_PROVIDERS[e.dot]() : undefined
    return {
      id: e.id,
      icon: e.icon,
      label: t(e.labelKey),
      active: e.id === props.currentPage,
      busy: props.busyPage === e.id,
      disabled: props.busyPage === e.id,
      title: dot?.title ?? t(e.labelKey),
      dot: dot?.cls,
      dotTitle: dot?.title,
    }
  }),
)
// 折叠组自己也要给出「里面有活动」的信号，否则默认折叠时用户完全看不见。
const hiddenHasActivity = computed(() => hiddenItems.value.some((it) => !!it.dot))
</script>

<template>
  <aside class="sidebar" :class="{ collapsed }">
    <!-- 页面导航（由 pages/registry 驱动 + useNavPrefs 裁剪排序，新增页面只改注册表）
         一个模板覆盖全部导航项：active / loading / 指示点的差异由 navItems 按条目字段算好，模板不分 kind。
         插件项的「可更新」角标同样不需要显式清零 —— 进入 plugins 页时 useNavBadges 的
         currentPage watcher 会 markSeen('plugins')，插件更新数本身由 usePluginUpdateBadge 订阅。 -->
    <div class="sidebar-navigator">
      <button
        v-for="it in navItems"
        :key="it.id"
        :data-nav-id="it.id"
        :class="['nav-item', { active: it.active, opening: it.busy }]"
        :disabled="it.disabled"
        :title="it.title"
        @click="emit('navigate', it.id)"
        @contextmenu="openNavMenu(it.id, $event)"
      >
        <span v-if="it.busy" class="nav-spinner"></span>
        <component v-else :is="it.icon" :size="14" />
        <span class="nav-label">{{ it.label }}</span>
        <span v-if="it.dot" class="nav-dot" :class="it.dot" :title="it.dotTitle"></span>
        <NavBadge :id="it.id" />
      </button>

      <!-- 已隐藏项的栖身之所：隐藏不等于删除，这里始终可以取回。
           只有在「当前可见项被隐藏」或「收起态」时才会出现；也可以从设置 → 导航管理。 -->
      <div v-if="hiddenNav.length" class="hidden-group">
        <button
          class="nav-item hidden-toggle"
          :class="{ 'has-activity': hiddenHasActivity }"
          :title="t('navHiddenWhere')"
          @click="toggleHidden($event)"
        >
          <EyeOff :size="14" />
          <span>{{ t('navHiddenCount', { n: hiddenNav.length }) }}</span>
          <ChevronDown :size="13" class="hidden-caret" :class="{ open: showHidden }" />
        </button>
        <!-- 展开态：就地列出；收起态：侧栏塞不下，用浮层向右展开 -->
        <Transition
          name="collapse"
          @enter="onCollapseEnter"
          @after-enter="onCollapseAfterEnter"
          @leave="onCollapseLeave"
        >
          <div v-if="showHidden" class="hidden-list" :class="{ 'as-popover': collapsed }" @click.stop>
            <!-- 外层必须是 div：里面还有一个「取回」按钮，<button> 不能嵌套 <button> -->
            <div
              v-for="it in hiddenItems"
              :key="it.id"
              class="nav-item hidden-item"
              :class="{ active: it.active }"
              role="button"
              tabindex="0"
              :title="it.title"
              @click="emit('navigate', it.id)"
              @keydown.enter.prevent="emit('navigate', it.id)"
              @keydown.space.prevent="emit('navigate', it.id)"
              @contextmenu="openNavMenu(it.id, $event)"
            >
              <component :is="it.icon" :size="14" />
              <span>{{ it.label }}</span>
              <!-- 与可见导航项同一套活动点 / 角标渲染 -->
              <span v-if="it.dot" class="nav-dot" :class="it.dot" :title="it.dotTitle"></span>
              <NavBadge :id="it.id" />
              <button class="hidden-restore" :title="t('navRestore')" @click.stop="showNav(it.id)">
                <RotateCcw :size="12" />
              </button>
            </div>
          </div>
        </Transition>
      </div>
    </div>

    <!-- 底部固定：设置 + 收起（设置始终沉在最底部，与导航区独立） -->
    <div class="sidebar-footer">
      <!-- 通知中心：与设置同级沉底。它进不了导航区——导航是「去某个地方」，
           通知是「刚才发生了什么」，混在一起会让导航项的顺序失去意义。 -->
      <NotificationCenter @navigate="(p) => emit('navigate', p)" @open-settings="openSettingsPage" />
      <button
        class="settings-btn qd-icon-btn"
        @click="openSettings"
        :title="settingsBadge ? t('settings') + ' · ' + t(settingsBadge.titleKey, { n: settingsBadge.count }) : t('settings')"
      >
        <Settings :size="14" />
        <span>{{ t('settings') }}</span>
        <span
          v-if="settingsBadge"
          class="nav-badge footer-badge"
          :class="`tone-${settingsBadge.tone}`"
          :title="t(settingsBadge.titleKey, { n: settingsBadge.count })"
        >{{ settingsBadge.count > 99 ? '99+' : settingsBadge.count }}</span>
      </button>
      <button class="collapse-btn qd-icon-btn" @click="toggleCollapse" :title="collapsed ? t('expandSidebar') : t('collapseSidebar')">
        <ChevronLeft v-if="!collapsed" :size="14" />
        <ChevronRight v-else :size="14" />
      </button>
    </div>

    <!-- 导航项右键菜单：Teleport 到 body，避免被侧栏 overflow:hidden 裁切 -->
    <Teleport to="body">
      <div v-key-click
        v-if="navMenu"
        ref="navMenuEl"
        class="nav-menu"
        :class="{ placing: navMenuPlacing }"
        :style="{ top: navMenu.y + 'px', left: navMenu.x + 'px' }"
        @click.stop
      >
        <div class="nav-menu-title">{{ menuLabel }}</div>
        <button :disabled="!canMoveUp(menuId)" @click="menuMove(menuId, -1)">
          <ArrowUp :size="13" /><span>{{ t('navMoveUp') }}</span>
        </button>
        <button :disabled="!canMoveDown(menuId)" @click="menuMove(menuId, 1)">
          <ArrowDown :size="13" /><span>{{ t('navMoveDown') }}</span>
        </button>
        <div class="nav-menu-divider" />
        <button v-if="menuIsHidden" @click="menuRestore(menuId)">
          <RotateCcw :size="13" /><span>{{ t('navRestore') }}</span>
        </button>
        <button v-else class="danger" @click="menuHide(menuId)">
          <EyeOff :size="13" /><span>{{ t('navHide') }}</span>
        </button>
      </div>
    </Teleport>
  </aside>
</template>

<style scoped>
.sidebar {
  width: var(--sidebar-width);
  min-width: var(--sidebar-width);
  height: 100%;
  background: var(--color-bg-secondary);
  /* 侧栏与内容之间只留一条 1px 分隔线。
     以前是「border-right: hairline 白线 + box-shadow: 1px 黑线」双写，
     一条黑一条白模拟"板子有厚度"，属于拟物残留；现在统一成单条
     --color-border —— 深色下比侧栏亮，浅色下比侧栏暗，两套主题都能描出边界。 */
  border-right: 1px solid var(--color-border);
  display: flex;
  flex-direction: column;
  overflow: hidden;
  z-index: 10;
  transition: width var(--transition-base), min-width var(--transition-base);
}

/* 收起态：仅显示图标 */
.sidebar.collapsed { width: 54px; min-width: 54px; }
.sidebar.collapsed .nav-item span,
.sidebar.collapsed .settings-btn span { display: none; }
.sidebar.collapsed .nav-item { justify-content: center; padding-left: 0; padding-right: 0; }
/* 收起态 54px 宽放不下「通知 + 设置 + 折叠」三个横排按钮（实测超 90px），
   居中后最右的折叠/展开箭头会被侧栏 overflow:hidden 裁掉——用户就「找不到展开按钮」。
   改成竖向堆叠：三项各自居中，展开箭头恒定可见，也不挤占横向。 */
.sidebar.collapsed .sidebar-footer { flex-direction: column; justify-content: center; gap: var(--space-4); padding: var(--space-4) 0; }
.sidebar.collapsed .settings-btn { flex: 0; padding: var(--space-3); }
/* 收起态同样不能隐藏 span（浮层里的行要靠它显示名字），
   只在不同的 class 上做显隐，不用 :has() —— WebView2 版本不可控。
   但「已隐藏」分组的展开箭头必须保留：只剩一个灰色眼睛图标时毫无「可展开」提示，
   用户会以为那是个普通图标、找不到展开入口。箭头靠 margin-left:auto 顶到行尾。 */
.sidebar.collapsed .hidden-toggle span { display: none; }
.sidebar.collapsed .hidden-item span { display: inline; }
/* 收起态把分组按钮从「禁用灰」提回可点色，配合保留的箭头给出明确的可展开信号 */
.sidebar.collapsed .hidden-toggle { color: var(--color-text-secondary); }
.sidebar.collapsed .hidden-toggle .hidden-caret { color: var(--color-text-secondary); }

/* 导航菜单（自身可滚动，避免导航过长把底部按钮挤出） */
.sidebar-navigator {
  flex: 1 1 auto;
  min-height: 0;
  /* 顶部不留 padding：移除工作空间切换器后，第一项要顶到与右侧
     .qd-page-header 的标题同一水平线。原来 6px 上边距会让左侧「总览」
     比右侧页头标题低一截，红框里看着像两边没对齐。 */
  padding: 0 10px 10px;
  border-bottom: 1px solid var(--color-border);
  overflow-y: auto;
}
.nav-item {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  position: relative;
  width: 100%;
  min-height: 28px;
  padding: 0 10px;
  border: none;
  background: transparent;
  color: var(--color-text-secondary);
  font-size: var(--text-md);
  cursor: pointer;
  font-family: inherit;
  border-radius: var(--radius-sm);
  transition: background-color var(--transition-fast), color var(--transition-fast), border-color var(--transition-fast), opacity var(--transition-fast), box-shadow var(--transition-fast);
  text-align: left;
}
.nav-item:hover { background: var(--color-bg-hover); color: var(--color-text-primary); }
/* 长页名（如「环境服务」「知识库」之外的扩展项）不折行：flex 子项默认
   min-width:auto，没有这条会顶成两行、图标错位；折叠态由
   .sidebar.collapsed .nav-item span 继续隐藏（.nav-label 也是 span）。 */
.nav-label {
  min-width: 0;
  overflow: hidden;
  white-space: nowrap;
  text-overflow: ellipsis;
}
/* 选中态与工作空间三栏的 .qd-row.active 同一套语言：底色 + 左缘竖条。 */
.nav-item.active { background: var(--color-select-bg); color: var(--color-text-primary); font-weight: 500; }
.nav-item.active::before {
  content: '';
  position: absolute;
  left: 0;
  top: 50%;
  transform: translateY(-50%);
  width: 3px;
  height: 16px;
  border-radius: var(--radius-full);
  background: var(--color-accent);
}
.nav-badge {
  margin-left: auto; min-width: 16px; height: 16px; padding: 0 var(--space-2); border-radius: var(--radius-md);
  background: var(--color-danger); color: var(--color-accent-text); font-size: var(--text-2xs); font-weight: 600; line-height: 16px; text-align: center;
}
/* 角标色调（全站语义表见 docs/conventions/ui.md §2.5）：
   danger 红=故障必处理、warning 橙=有可做的事、count 灰=纯计数。
   「后台活动」不用角标，用下面的 .nav-dot（蓝点 + 呼吸）。 */
.nav-badge.tone-danger { background: var(--color-danger); }
.nav-badge.tone-warning { background: var(--color-warning); }
/* 计数档不抢眼：灰底 + 次级字色 + 内描边（描边走 inset shadow，不占 16px 高度） */
.nav-badge.tone-count {
  background: var(--color-bg-tertiary);
  color: var(--color-text-secondary);
  box-shadow: inset 0 0 0 1px var(--color-border);
}
/* footer 上的设置角标：按钮没右侧内边距，且不能让小红点把「设置」文字挤没 */
.footer-badge { margin-left: var(--space-2); flex-shrink: 0; }
.sidebar.collapsed .nav-item .nav-badge,
.sidebar.collapsed .settings-btn .footer-badge {
  /* 收起态「只留图标」的规则是 .nav-item span（0-3-1），这里必须至少 0-4-0 才能翻盘 */
  display: inline-block;
  position: absolute;
  top: 4px;
  right: 8px;
  margin: 0;
  min-width: 14px;
  height: 14px;
  padding: 0 3px;
  line-height: 14px;
  font-size: var(--text-2xs);
}
.sidebar.collapsed .settings-btn .footer-badge { top: 0; right: 2px; }
.nav-item.opening { cursor: default; opacity: .7; }
.nav-item.opening:hover { background: transparent; color: var(--color-text-secondary); }
.nav-spinner {
  width: 14px; height: 14px; flex-shrink: 0;
  border: 2px solid var(--color-accent-border);
  border-top-color: var(--color-accent);
  border-radius: 50%;
  animation: nav-spin .8s linear infinite;
}
@keyframes nav-spin { to { transform: rotate(360deg); } }

/* 导航项行尾的「后台活动」指示点（provider 表见 DOT_PROVIDERS）：
   running = 还在跑（呼吸动画），done = 已跑完等你回来看。 */
.nav-dot {
  flex-shrink: 0; margin-left: auto;
  width: 7px; height: 7px; border-radius: 50%;
  background: var(--color-accent);
}
.nav-dot.running { animation: nav-dot-pulse 1.1s ease-in-out infinite; }
@keyframes nav-dot-pulse { 0%, 100% { opacity: 1; } 50% { opacity: .25; } }
/* NavBadge 也挂在行尾，两者同排时留一点间距 */
.nav-dot + * { margin-left: var(--space-2); }
/* 收起态照样要看见：`.collapsed .nav-item span` 会 display:none（0-3-1），
   这里必须同样的权重以上才能翻盘 */
.sidebar.collapsed .nav-item .nav-dot {
  display: inline-block;
  position: absolute;
  top: 5px;
  right: 7px;
  margin: 0;
}

/* 已隐藏项折叠组：虚线框 + 就地恢复列表 */
.hidden-group { margin-top: var(--space-3); }
/* 可点击的按钮，不是禁用项：默认就用 secondary，hover 再提到 primary */
.hidden-toggle { color: var(--color-text-secondary); }
.hidden-toggle:hover, .sidebar.collapsed .hidden-toggle:hover { color: var(--color-text-primary); }
/* 里面有后台活动（如隐藏了 AI 仍在生成）时，折叠组本身也要看得见 */
.hidden-toggle.has-activity { color: var(--color-accent-ink); font-weight: 600; }
.hidden-toggle.has-activity:hover { color: var(--color-accent); }
.hidden-caret { margin-left: auto; color: var(--color-text-disabled); transition: transform var(--transition-base); }
.hidden-caret.open { transform: rotate(180deg); }
.hidden-list { display: flex; flex-direction: column; gap: 1px; padding-left: var(--space-4); border-left: 1px dashed var(--color-border); margin: var(--space-1) 0 0 10px; }
/* 显隐交给 v-if + Transition（高度由 JS 钩子量，见 onCollapseEnter）；
   as-popover 只负责换定位方式，两者互不干涉。 */
.collapse-enter-active,
.collapse-leave-active {
  overflow: hidden;
  transition: height var(--transition-base), opacity var(--transition-base);
}
.collapse-enter-from, .collapse-leave-to { opacity: 0; }
.hidden-list.as-popover {
  position: fixed;
  left: 54px;
  bottom: 72px;
  width: 180px;
  max-height: 240px;
  overflow-y: auto;
  z-index: 60;
  margin: 0;
  padding: var(--space-3);
  border-left: none;
  background: var(--color-popover-bg);
  border: 1px solid var(--popover-border-color);
  border-radius: var(--radius-lg);
  box-shadow: var(--shadow-md);
}
/* 已隐藏项：外层是 div（内含「取回」按钮，不能嵌套 button），
   所以显式补上按钮本来自带的行为 */
.hidden-item {
  position: relative;
  color: var(--color-text-disabled);
  font-style: normal;
  user-select: none;
}
.hidden-item:hover { color: var(--color-text-secondary); }
.hidden-restore {
  display: none;
  margin-left: auto;
  align-items: center;
  justify-content: center;
  width: 20px;
  height: 20px;
  border: none;
  background: transparent;
  color: var(--color-accent-ink);
  cursor: pointer;
  border-radius: var(--radius-sm);
  flex-shrink: 0;
}
.hidden-item:hover .hidden-restore { display: flex; }
.hidden-restore:hover { background: var(--color-bg-active); }

/* 导航右键菜单 */
.nav-menu {
  position: fixed;
  z-index: var(--z-dropdown);
  min-width: 150px;
  padding: var(--space-2);
  background: var(--color-popover-bg);
  border: 1px solid var(--popover-border-color);
  border-radius: var(--radius-lg);
  box-shadow: var(--shadow-md);
}
/* 量尺寸的首帧不可见，避免菜单先在视口外闪一下再翻回来 */
.nav-menu.placing { visibility: hidden; }
.nav-menu-title {
  padding: var(--space-2) var(--space-4) var(--space-3);
  font-size: var(--text-caption);
  color: var(--color-text-caption);
  border-bottom: 1px solid var(--color-border);
  margin-bottom: var(--space-2);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}
.nav-menu button {
  display: flex;
  align-items: center;
  gap: var(--space-4);
  width: 100%;
  padding: var(--space-3) var(--space-4);
  border: none;
  background: transparent;
  color: var(--color-text-secondary);
  font-size: var(--text-md);
  font-family: inherit;
  cursor: pointer;
  border-radius: var(--radius-sm);
  text-align: left;
  transition: background-color var(--transition-fast), color var(--transition-fast);
}
.nav-menu button:hover:not(:disabled) { background: var(--color-bg-active); color: var(--color-text-primary); }
.nav-menu button:disabled { color: var(--color-text-disabled); cursor: default; }
.nav-menu button.danger:hover { color: var(--color-danger-ink); background: var(--color-danger-bg); }
.nav-menu-divider { height: 1px; background: var(--color-border); margin: var(--space-2) var(--space-1); }

/* 底部固定：设置 + 收起 */
.sidebar-footer {
  flex-shrink: 0;
  border-top: 1px solid var(--color-border);
  display: flex;
  align-items: center;
  padding: var(--space-3) 10px;
}
.settings-btn {
  position: relative; /* footer 角标 absolute 的定位基准，缺了它会相对窗口跑飞 */
  flex: 1;
  display: flex;
  align-items: center;
  gap: var(--space-4);
  height: 28px; padding: 0 11px;
  border: none;
  background: transparent;
  color: var(--color-text-muted);
  font-size: var(--text-sm);
  cursor: pointer;
  font-family: inherit;
  border-radius: var(--radius-sm);
  transition: background-color var(--transition-fast), color var(--transition-fast), border-color var(--transition-fast), opacity var(--transition-fast), box-shadow var(--transition-fast);
}
.settings-btn:hover { color: var(--color-text-muted); background: var(--color-bg-tertiary); }
/* 与 .settings-btn 同为 28px：中心本来已由 footer 的 align-items 对齐，
   高度再差 4px 只会让 hover 底色块上下沿参差。 */
.collapse-btn {
  flex-shrink: 0;
  display: flex;
  align-items: center;
  justify-content: center;
  width: 28px;
  height: 28px;
  border: none;
  background: transparent;
  color: var(--color-text-muted);
  cursor: pointer;
  border-radius: var(--radius-sm);
  transition: background-color var(--transition-fast), color var(--transition-fast);
}
.collapse-btn:hover { color: var(--color-text-muted); background: var(--color-bg-tertiary); }
</style>
