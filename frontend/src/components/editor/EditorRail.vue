<script setup lang="ts">
/**
 * 左侧活动栏：资源管理器 / 搜索 / 源代码管理 / AI / 大纲 / 终端。
 *
 * 为什么要有它：这些视图是并列的「入口」，之前挤在侧栏标题行里两个小图标
 * （第三个还没位置），收起侧栏后更是只剩一个箭头。竖排图标条是桌面编辑器的
 * 通行形态——图标常驻，点了就换视图，收起侧栏也不影响找得到。
 *
 * 组件只画按钮并上报意图，谁管 sidebarOpen / sidebarView 由页面决定：
 * 「点当前视图 = 收起侧栏」这类规则属于页面状态机，放这里会变成第二份真值。
 */
import { ChevronsLeft, ChevronsRight, Files, GitBranch, ListTree, Search, Sparkles, SquareTerminal } from '@lucide/vue'
import { useI18n } from 'vue-i18n'

const props = defineProps<{
  view: 'tree' | 'search' | 'scm' | 'outline' | 'ai' | 'terminal'
  /** 侧栏展开着才算「当前选中的视图高亮」，收起时三个都不高亮 */
  open: boolean
  /** 工作区改动数：> 0 才显示角标（与 VS Code 的源代码管理角标同一语义） */
  scmCount: number
}>()

const emit = defineEmits<{
  (e: 'select', view: 'tree' | 'search' | 'scm' | 'outline' | 'ai' | 'terminal'): void
  (e: 'toggle'): void
}>()

const { t } = useI18n()
</script>

<template>
  <nav class="rail" :aria-label="t('editorRailTitle')">
    <button
      type="button"
      class="rail-btn"
      :class="{ 'is-on': open && view === 'tree' }"
      :title="t('editorTreeTitle')"
      :aria-pressed="open && view === 'tree'"
      @click="emit('select', 'tree')"
    >
      <Files :size="19" />
    </button>
    <button
      type="button"
      class="rail-btn"
      :class="{ 'is-on': open && view === 'search' }"
      :title="t('editorSearchTitle')"
      :aria-pressed="open && view === 'search'"
      @click="emit('select', 'search')"
    >
      <Search :size="19" />
    </button>
    <button
      type="button"
      class="rail-btn"
      :class="{ 'is-on': open && view === 'scm' }"
      :title="scmCount ? t('editorScmBadge', { n: scmCount }) : t('editorScmTitle')"
      :aria-pressed="open && view === 'scm'"
      @click="emit('select', 'scm')"
    >
      <GitBranch :size="19" />
      <span v-if="scmCount" class="rail-badge">{{ scmCount > 99 ? '99+' : scmCount }}</span>
    </button>
    <!-- AI 工作区：紧挨源代码管理下面，改文件的动作跟在 git 动作后面是同一族 -->
    <button
      type="button"
      class="rail-btn"
      :class="{ 'is-on': open && view === 'ai' }"
      :title="t('editorAiTitle')"
      :aria-pressed="open && view === 'ai'"
      @click="emit('select', 'ai')"
    >
      <Sparkles :size="19" />
    </button>
    <button
      type="button"
      class="rail-btn"
      :class="{ 'is-on': open && view === 'outline' }"
      :title="t('editorOutlineTitle')"
      :aria-pressed="open && view === 'outline'"
      @click="emit('select', 'outline')"
    >
      <ListTree :size="19" />
    </button>
    <button
      type="button"
      class="rail-btn"
      :class="{ 'is-on': open && view === 'terminal' }"
      :title="t('editorTerminalTitle')"
      :aria-pressed="open && view === 'terminal'"
      @click="emit('select', 'terminal')"
    >
      <SquareTerminal :size="19" />
    </button>

    <span class="rail-spacer"></span>

    <button
      type="button"
      class="rail-btn rail-toggle"
      :title="open ? t('editorSidebarCollapse') : t('editorSidebarExpand')"
      @click="emit('toggle')"
    >
      <ChevronsLeft v-if="open" :size="17" />
      <ChevronsRight v-else :size="17" />
    </button>
  </nav>
</template>

<style scoped>
/* 活动栏常驻（侧栏收起也不消失）：收起后整条只剩 48px 宽，仍能一键切回任一视图。
   与侧栏同底色、比工作区深一级，形成「导航 / 内容」两层。 */
.rail {
  flex: none;
  width: 48px;
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: 4px;
  padding: 6px 0;
  border-right: 1px solid var(--color-border);
  background: var(--color-bg-secondary);
}

.rail-btn {
  position: relative;
  flex: none;
  width: 36px;
  height: 36px;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  padding: 0;
  border: none;
  border-radius: var(--radius-sm);
  background: transparent;
  color: var(--color-text-muted);
  cursor: pointer;
}
.rail-btn:hover { background: var(--color-bg-hover); color: var(--color-text-primary); }

/* 选中态：淡底 + 左侧 2px 竖条。竖条用 ::before 而不是 border-left：
   border 会把图标推偏 2px，三个按钮的图标就不在同一条竖线上了 */
.rail-btn.is-on {
  color: var(--color-accent-ink);
  background: var(--color-accent-bg);
}
.rail-btn.is-on::before {
  content: '';
  position: absolute;
  left: -6px;
  top: 50%;
  transform: translateY(-50%);
  width: 2px;
  height: 18px;
  border-radius: var(--radius-full);
  background: var(--color-accent);
}

/* 角标压在图标右上角：min-width 保证两位数也能圆，pointer-events 关掉让点击仍落在按钮上 */
.rail-badge {
  position: absolute;
  top: 2px;
  right: 0;
  min-width: 15px;
  height: 15px;
  padding: 0 4px;
  border-radius: var(--radius-full);
  background: var(--color-accent);
  color: var(--color-accent-text);
  font-size: var(--text-2xs);
  font-weight: 600;
  line-height: 15px;
  text-align: center;
  pointer-events: none;
}

/* 收起/展开放在最下方：不占前三格，也不和「切视图」混在一起被误点 */
.rail-spacer { flex: 1; }

.rail-toggle { color: var(--color-text-muted); }
</style>
