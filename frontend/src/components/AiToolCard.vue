<script setup lang="ts">
// —— 工具卡：时间线（思考中 + 已完成）共用的单条调用卡片 ——
//
// 之前流式区和归档块各写了一份几乎相同的 60 行模板，改一处忘一处的风险
// 已经兑现过几次（is-run 状态口径、输出截断）。现在合成一个组件：
//   live=true（流式）：审批等待块、运行态（_activeForm 文案）、live 输出自滚
//   live=false（归档）：输出截断 + 「展开全文」、后台任务行严格查表
// 两态共用的骨架（摘要行、diff、截图、回滚按钮）只有一份。
import { computed, nextTick, ref, watch } from 'vue'
import { ChevronRight, Undo2 } from '@lucide/vue'
import { useI18n } from 'vue-i18n'
import AiDiffView from './AiDiffView.vue'
import type { AICheckpointView, AIJobRow, AIMsgImage, AIToolCall } from '../types/ai'
import { callIcon, callTarget, callVerb, diffHunks, jobIdOf, memoryCallKind, shotRefOf, toolOutput, toolResultLang } from '../utils/aiTools'
import { fmtElapsed } from '../utils/aiRunTree'

const props = defineProps<{
  tc: AIToolCall
  /** 流式期 = true。归档数据里不会有 running/pending，字段缺省即自然退化 */
  live: boolean
  /** 截图缩略图缓存（父级统一拉取，按调用 id 存） */
  shots: Map<string, string>
  cpForCall: (tc: AIToolCall) => AICheckpointView | undefined
  jobRows: Map<string, AIJobRow>
  /** 已按模式处理过的输出文本：流式给全文（自滚到底），归档给截断后的 */
  resText: string
  /** 归档模式：resText 被截断，摘要下有「展开全文」按钮 */
  clamped?: boolean
}>()

const emit = defineEmits<{
  (e: 'restore-checkpoint', cp: AICheckpointView): void
  (e: 'open-img', img: AIMsgImage): void
  (e: 'open-jobs', id: string): void
  (e: 'focus-approval'): void
  (e: 'expand'): void
  /** 把这次改动的 diff 送进编辑器逐 hunk 处理 */
  (e: 'open-in-editor', payload: { path: string; diff: string }): void
}>()

const { t } = useI18n()

// openToolDiff 摘要行上「N 处修改」的点击：只把这张工具卡打开，不收拢已展开的
// （chip 在 <summary> 里，不拦默认行为的话点它会走 details 的开合 toggle）。
function openToolDiff(e: Event): void {
  const d = (e.currentTarget as HTMLElement | null)?.closest('details')
  if (d) d.open = true
}

// —— 命令在跑时输出在卡片里往下长 ——
// 不跟着滚，用户看到的永远是开头几行，而这恰恰是最没信息量的部分
// （pip 真正动的进度在最后一行）。只跟「正在跑」的卡片。
// 从父级的一个全局 watch 改成卡内自管：元素就在本组件里，不用再跨层传 ref。
const resEl = ref<HTMLElement | null>(null)
function setResEl(el: unknown) {
  resEl.value = el instanceof HTMLElement ? el : null
}
if (props.live) {
  watch(
    () => (props.tc.running ? (props.tc.live?.length || 0) + (props.tc.liveTail?.length || 0) : -1),
    () => {
      nextTick(() => {
        if (props.tc.running && resEl.value) resEl.value.scrollTop = resEl.value.scrollHeight
      })
    },
  )
}

// 记忆维护调用（memoryCallKind）：动词换「读取/更新记忆」，目标路径与
// 修改计数不显示——.quickdock/MEMORY.md 和 +N/-N 是文件编辑的语境，
// 记忆是基建不是交付物，卡片不能和改文件长得一样。
const memKind = computed(() => memoryCallKind(props.tc))

// 摘要行「N 处修改」：模板里 v-if 和插值都要这个值，diffHunks 会全量 split('\n')，
// 一次渲染算两遍没必要（工具卡多时叠加）。按 diff 内容缓存，流式追加 diff 时自动重算。
const hunkCount = computed(() => diffHunks(props.tc.diff))

// —— 后台任务行 ——
// 只在「这条调用带 jobId」时出现。strict（归档）必须严格查表，查不到就整行
// 不显示；流式期任务刚起、轮询还没拿到这一行（最多 3s），仍应显示「后台运行中」。
const jobText = computed(() => {
  const id = jobIdOf(props.tc)
  if (!id) return ''
  const row = props.jobRows.get(id)
  if (!row) return props.live ? t('aiJobBgRunning') : ''
  if (row.running) return t('aiJobBgRunning')
  if (row.status === 'killed') return t('aiJobBgStopped')
  return t('aiJobBgEnded', { code: row.exitCode })
})
const jobIsRunning = computed(() => {
  const id = jobIdOf(props.tc)
  return !!id && !!props.jobRows.get(id)?.running
})
</script>

<template>
  <details class="ai-tool" :data-tool-key="tc.approvalKey || tc.id" :class="{ 'is-err': !!tc.error, 'is-run': tc.running, 'is-ask': tc.approval === 'pending' }">
    <summary class="ai-tool-line">
      <component :is="callIcon(tc)" :size="12" class="ai-tool-icon" />
      <!-- 模型自带的 _activeForm 优先当标题：命令类写「复核 SA1019 清零」这类用途，
           比机械的「执行 · bash」更能一眼看出这一步在做什么；没有时回退工具动词。 -->
      <span class="ai-tool-verb">{{ tc.form || callVerb(tc, t) }}</span>
      <span v-if="!memKind && callTarget(tc)" class="ai-tool-target" :title="callTarget(tc)">{{ callTarget(tc) }}</span>
      <!-- 增删行数放摘要行：改文件这一件事上，「改了几行」比「成功了」更值得先看到。
           记忆维护不显示（见 memKind）。 -->
      <span v-if="!memKind && (tc.added || tc.removed)" class="ai-tool-diff">
        <em v-if="tc.added" class="ai-diff-add">+{{ tc.added }}</em>
        <em v-if="tc.removed" class="ai-diff-del">-{{ tc.removed }}</em>
      </span>
      <span v-if="!memKind && hunkCount" class="ai-tool-hunks" @click.stop.prevent="openToolDiff($event)">{{ t('aiToolEdits', { n: hunkCount }) }}</span>
      <span v-if="tc.approval === 'pending'" class="ai-tool-ms is-ask">{{ t('aiApprovalWaiting') }}</span>
      <span v-else-if="tc.approval === 'denied'" class="ai-tool-ms is-denied">{{ t('aiToolDenied') }}</span>
      <span v-else-if="tc.running" class="ai-tool-ms">{{ t('aiToolRunning') }}</span>
      <span v-else-if="tc.dedup" class="ai-tool-ms">{{ t('aiToolDedup') }}</span>
      <span v-else-if="tc.ms" class="ai-tool-ms">{{ fmtElapsed(tc.ms) }}</span>
      <!-- 流式期也能回滚：改错了最好在那一步刚结束时退回去，而不是等整轮跑完。 -->
      <button v-if="cpForCall(tc)" class="ai-tool-undo" :title="t('aiCheckpointUndo')" @click.stop.prevent="emit('restore-checkpoint', cpForCall(tc)!)">
        <Undo2 :size="11" />
      </button>
      <ChevronRight :size="12" class="ai-tool-chev" />
    </summary>
    <!-- 审批状态（仅流式）：写类与高危工具会在这里停下来（后端 ai_approval.go）。
         卡片只说明「为什么停下来」，按钮统一在输入区上方的审批条里。 -->
    <div v-if="live && tc.approval === 'pending'" class="ai-approval">
      <div v-if="tc.riskNote" class="ai-approval-risk">{{ tc.riskNote }}</div>
      <!-- 按钮不在这里：审批条钉在输入区上方（AiApprovalBar）。
           两处各有一套按钮时，点完一处的状态同步会慢半拍，
           反而让人以为没点上又点第二次。 -->
      <div class="ai-approval-hint">
        {{ t('aiApprovalPickBelow') }}
        <button type="button" class="ai-approval-back" @click.stop.prevent="emit('focus-approval')">
          {{ t('aiApprovalBackToCard') }}
        </button>
      </div>
    </div>
    <div v-else-if="live && tc.approval === 'allowed'" class="ai-approval-done">{{ t('aiApprovalAllowed') }}</div>
    <!-- 行级 diff：结果串只说「改成功了」，这里说「改成了什么」。 -->
    <AiDiffView
      v-if="tc.diff" :diff="tc.diff" :path="tc.path"
      @open-in-editor="(p) => emit('open-in-editor', p)"
    />
    <div v-if="tc.error" class="ai-tool-err">{{ tc.error }}</div>
    <!-- 截图回显：图先显示，点开看原图；没读到（旧图被清理）时退回 JSON 文本。 -->
    <img
      v-else-if="shots.get(tc.id)"
      class="ai-tool-shot is-clickable"
      :src="shots.get(tc.id)"
      :alt="t('aiToolVerbCapture')"
      loading="lazy"
      @click.stop="emit('open-img', { kind: 'file', path: shotRefOf(tc), dataUrl: shots.get(tc.id), name: 'screenshot' })"
    />
    <!-- 有 diff 时不再重放一句「已编辑 xxx（替换 1 处）」：
         路径在摘要行上已经有了，改动在 diff 里已经有了。 -->
    <pre v-else-if="resText && !tc.diff" :ref="setResEl" class="ai-tool-res" :class="{ 'is-code': !!toolResultLang(tc) }">{{ resText }}</pre>
    <!-- 「展开全文」（仅归档）：贴在被截断的结果下方，视觉上是那条结果的附注。
         截断发生在渲染层（父级 toolResText），折叠时 DOM 里真的没有后面几万字。 -->
    <button v-if="clamped" class="ai-tool-more" @click.stop.prevent="emit('expand')">
      {{ t('aiToolShowAll', { n: toolOutput(tc).length }) }}
    </button>
    <!-- 后台任务：卡片上明写「关闭应用会终止」。job id 是主键（时间戳+pid），只放面板里。 -->
    <div v-if="jobText" class="ai-job-note" :class="{ 'is-run': jobIsRunning }">
      <span class="ai-job-note-dot"></span>
      <span class="ai-job-note-text">{{ jobText }}</span>
      <button class="ai-job-note-open" @click.stop.prevent="emit('open-jobs', jobIdOf(tc))">{{ t('aiJobBgView') }}</button>
    </div>
  </details>
</template>

<style scoped>
/* 以下样式从 AiMessageList 原样迁来（scoped 后父级样式够不到子组件内部）。
   改 summary 的 gap / 图标尺寸时，同步改「展开内容缩进」那条注释里的 18px。 */
.ai-tool { transition: background-color var(--transition-fast); }

/* hover 高亮放在 summary 上而不是 details 上：summary 用负 margin 伸到
   details 左边 6px（为了文字与正文对齐），高亮跟着 summary 走才不缺一角；
   放在 details 上则展开结果时整块都会被点亮。 */
.ai-tool > summary:hover { background: var(--color-bg-hover); }

.ai-tool > summary {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  /* 宽度跟着内容走。铺满整行时，hover 底色会从动词一直拉到右边，中间一大段
     空白，眼睛要横穿过去才发现行尾有个箭头；fit-content 之后这行读起来就是
     一句连续的「读了哪个文件、改了几行」。max-width 卡住 100% 是防止长路径
     把消息区顶出横向滚动条（负 margin 已让盒子左移 6px）。 */
  width: fit-content;
  max-width: 100%;
  /* 左内边距 6px 由负 margin 抵消：hover 底色向外扩，文字仍与正文同一条左边缘 */
  padding: var(--space-2) var(--space-3);
  margin-left: -6px;
  border-radius: var(--radius-sm);
  list-style: none;
  cursor: pointer;
  user-select: none;
  -webkit-user-select: none;
  outline: none;
}

.ai-tool > summary::-webkit-details-marker { display: none; }

.ai-tool > summary:hover .ai-tool-target { color: var(--color-accent-light); }

/* 状态全部由图标着色表达：运行中=主色、出错=红、等审批=橙。 */
.ai-tool-icon { flex: 0 0 auto; color: var(--color-text-muted); }

.ai-tool.is-err .ai-tool-icon { color: var(--color-danger-ink); opacity: 1; }

.ai-tool.is-run .ai-tool-icon { color: var(--color-accent-ink); opacity: 1; }

.ai-tool.is-ask .ai-tool-icon { color: var(--color-warning-ink); opacity: 1; }

.ai-tool-verb { flex: 0 0 auto; font-size: var(--text-sm); color: var(--color-text-primary); }

/* 这行里唯一需要「一眼确认是谁」的就是目标（文件名 / 命令），用主色把它
   从一串灰字里挑出来；等宽体去掉了——路径不是要对齐的代码，界面字体读得更快。 */
.ai-tool-target {
  flex: 0 1 auto;
  min-width: 0;
  max-width: 320px;
  font-size: var(--text-sm);
  font-weight: 500;
  color: var(--color-accent-ink);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.ai-tool-diff { display: flex; gap: var(--space-2); flex: 0 0 auto; font-family: var(--font-mono); font-size: var(--text-xs); }

.ai-diff-add { color: var(--color-success-ink); font-style: normal; }

.ai-diff-del { color: var(--color-danger-ink); font-style: normal; }

/* 「N 处修改」：一次编辑可以带多处不相邻的修改，+/− 行数说不清「动了几刀」。
   点它只展开不收拢（openToolDiff）；虚线下划线是「这是个能点的计数」。 */
.ai-tool-hunks {
  flex: 0 0 auto;
  font-size: var(--text-xs);
  color: var(--color-accent-ink);
  text-decoration: underline dotted;
  text-underline-offset: 2px;
  cursor: pointer;
}

/* 时长/状态跟在增删数后面，用最弱的一档颜色——它只是参考信息。 */
.ai-tool-ms {
  flex: 0 0 auto;
  padding: 0;
  background: none;
  font-size: var(--text-caption);
  font-variant-numeric: tabular-nums;
  color: var(--color-text-caption);
}

.ai-tool-ms.is-ask { background: none; color: var(--color-warning-ink); }

.ai-tool-ms.is-denied { color: var(--color-text-muted); }

/* 行尾箭头：说明「这行点得开」。比 muted 亮一档再压 0.75 透明度：
   muted/disabled 在深色下几乎看不见，而这枚箭头是「这行点得开」的唯一提示。 */
.ai-tool-chev {
  flex: 0 0 auto;
  margin-left: 1px;
  color: var(--color-text-secondary);
  opacity: 0.75;
  transition: transform var(--transition-fast), color var(--transition-fast);
}

.ai-tool > summary:hover .ai-tool-chev { opacity: 1; }

.ai-tool[open] > summary .ai-tool-chev { transform: rotate(90deg); }

/* 展开的内容缩进到文本列：summary 的 -6px 外边距 + 6px 内边距 + 图标 12 + gap 6，
   文字起点落在 18px 处，展开内容跟动词对齐。改 gap / 图标尺寸时要同步改这里。 */
.ai-tool-err,
.ai-tool-res,
.ai-approval { margin: 0 var(--space-3) var(--space-3) 18px; }

.ai-approval { display: flex; flex-direction: column; gap: var(--space-3); }

.ai-approval-risk {
  font-size: var(--text-xs);
  line-height: 1.55;
  color: var(--color-text-secondary);
  background: var(--color-bg-tertiary);
  border-radius: 0 var(--radius-sm) var(--radius-sm) 0;
  padding: 5px var(--space-4);
  border-left: 2px solid var(--color-warning);
}

.ai-approval-hint { font-size: var(--text-xs); color: var(--color-warning-ink); }

.ai-approval-done { font-size: var(--text-caption); color: var(--color-text-caption); }

/* diff 由子组件渲染，.qd-diff 自带边框，这里只补对齐用的外边距 */
.ai-tool :deep(.qd-diff) { margin: 0 var(--space-3) var(--space-3) 18px; }

.ai-tool-undo {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  flex: 0 0 auto;
  padding: var(--space-1) var(--space-2);
  border: none;
  border-radius: var(--radius-xs);
  background: transparent;
  color: var(--color-text-muted);
  cursor: pointer;
}

.ai-tool-undo:hover { color: var(--color-accent-ink); background: var(--color-bg-hover); }

.ai-tool-err {
  font-size: var(--text-xs); color: var(--color-danger-ink);
  word-break: break-word;
}

/* 截图回显：缩略图直接铺在工具卡里，点开走 open-img 看原图。 */
.ai-tool-shot {
  display: block; max-width: 100%; max-height: 240px; object-fit: contain;
  margin: var(--space-2) 0; border-radius: var(--radius-sm);
  cursor: zoom-in;
}

.ai-tool-res {
  font-size: var(--text-xs); color: var(--color-text-secondary);
  font-family: var(--font-mono); line-height: 1.55;
  /* 340px ≈ 二十来行。原来 220px 只放得下十三四行，读文件的卡片看起来像
     「AI 只读了十几行」，而它其实一次读的是几百行——内容被可视区藏起来了。 */
  max-height: 340px; overflow: auto;
  white-space: pre-wrap; word-break: break-word;
}

.ai-tool-more {
  align-self: flex-start;
  margin: 0 var(--space-3) var(--space-3) 18px;
  padding: var(--space-1) var(--space-3);
  font-size: var(--text-2xs);
  color: var(--color-accent-ink);
  background: none;
  border: none;
  cursor: pointer;
  border-radius: var(--radius-sm);
}
.ai-tool-more:hover { background: var(--color-bg-tertiary); }

/* 命令/代码类结果给一层淡底就够，不加描边：消息区不再有第二种容器 */
.ai-tool-res.is-code {
  background: var(--color-bg-tertiary);
  border: none;
  border-radius: var(--radius-sm);
  padding: 7px 9px;
}

/* 后台任务行：一行放得下「圆点 + 状态 + 查看」，不换行也不撑高卡片。
   底色/描边一概不要——它和上面的日志块同属「这一步的附注」。 */
.ai-job-note {
  display: flex; align-items: center; gap: var(--space-4);
  margin-top: var(--space-2); padding: var(--space-1) 0;
  font-size: var(--text-caption); line-height: 1.5; color: var(--color-text-caption);
}

.ai-job-note-dot {
  flex: 0 0 auto; width: 5px; height: 5px; border-radius: 50%;
  background: var(--color-text-muted);
}

.ai-job-note.is-run .ai-job-note-dot {
  background: var(--color-accent);
  animation: ai-job-note-pulse 1.8s ease-in-out infinite;
}

@keyframes ai-job-note-pulse {
  0%, 100% { opacity: 1; }
  50% { opacity: .3; }
}

.ai-job-note-text {
  flex: 0 1 auto; min-width: 0;
  overflow: hidden; text-overflow: ellipsis; white-space: nowrap;
}

.ai-job-note.is-run .ai-job-note-text { color: var(--color-text-secondary); }

.ai-job-note-open {
  flex: 0 0 auto; padding: 0 var(--space-1);
  border: none; background: none;
  font-family: inherit; font-size: var(--text-caption); color: var(--color-text-caption);
  cursor: pointer;
}

/* 悬停才给下划线：平时它是「附注里的一句」，别做得像按钮抢走注意力。 */
.ai-job-note-open:hover {
  color: var(--color-accent-ink);
  text-decoration: underline;
  text-underline-offset: 2px;
}

/* 「活着」指示动画在系统关动效时豁免（与父级 .ai-activity 同一口径） */
@media (prefers-reduced-motion: reduce) {
  .ai-job-note-dot {
    animation-duration: 1.8s !important;
    animation-iteration-count: infinite !important;
  }
}
</style>
