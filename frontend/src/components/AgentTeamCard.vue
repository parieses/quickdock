<script setup lang="ts">
/**
 * 消息里的「派活 = 团队成员卡片」。
 *
 * 为什么单独成组件：派活原本混在工具列表的 .ai-tool 里，折叠条一旦换成团队标题，
 * 同一批里的普通工具（如「列出」）就被卷进团队卡内部——用户要的是普通工具在上、
 * 团队卡在下。所以这里把派活抽出来独立渲染，工具列表只留普通工具。
 *
 * 与 AgentRunTree.vue 的区别：那是消息底部按 run_id 从后端拉的完整编排树（含
 * token/步骤/模型）；这里用的是流式/历史 tool_calls 里的 spawn_agent 调用，
 * 流式期就要能看到，数据源和字段都不同，但共用 panels.css 的 qd-run-* 视觉。
 */
import { computed, onUnmounted, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { usePollScheduler } from '../composables/usePollScheduler'
import { Brain, Check, ChevronDown, ChevronRight, Loader2 } from '@lucide/vue'
import { fmtElapsed, eventsToSteps, type RunStep, type RunTree } from '../utils/aiRunTree'
import { agentRoleLabel, spawnArgs, spawnPartial, spawnResultText, spawnTaskBrief, toolIcon, toolVerb as aiToolVerb } from '../utils/aiTools'
import { unwrap } from '../utils/api'
import { reportError } from '../utils/reportError'
import { AIAgentRunTree } from '../../bindings/quickdock/services/ai/aiservice'
import type { AIToolCall } from '../types/ai'

const props = defineProps<{ calls: AIToolCall[] }>()
const { t } = useI18n()

/** 成员状态：与编排树同口径，expired / 拒绝都归到失败一档。 */
function statusOf(tc: AIToolCall): { text: string; cls: string } {
  if (tc.error || tc.denied || tc.approval === 'expired') return { text: t('aiRunStatusFailed'), cls: 'failed' }
  // 运行中优先报轮次（复用 aiSpawnRound「第 {n} 轮」，与主任务同口径）：
  // 轮次在跳就是活着的证据，比静态「执行中」信息量大；
  // 还没进第 1 轮（child 快照未到）时回退「执行中」。
  if (tc.running) {
    if (tc.child?.round) return { text: t('aiSpawnRound', { n: tc.child.round }), cls: 'running' }
    return { text: t('aiRunStatusRunning'), cls: 'running' }
  }
  if (spawnResultText(tc)) return { text: t('aiRunStatusDone'), cls: 'done' }
  return { text: t('aiRunStatusPending'), cls: 'pending' }
}

/** 单个子 agent 实时在干什么（第 N 轮 · 正在搜代码 · 2.1s）。 */
function progressOf(tc: AIToolCall): string {
  const c = tc.child
  const bits: string[] = []
  if (c?.round) bits.push(t('aiSpawnRound', { n: c.round }))
  if (c?.phase === 'tool' && c.tool) bits.push(c.tool)
  else if (c?.phase === 'tool_done' && c.ms) bits.push(fmtElapsed(c.ms))
  return bits.join(' · ')
}

const members = computed(() => props.calls.map((tc, i) => {
  const role = (spawnArgs(tc.args)?.role || 'agent').trim()
  const base = role.charAt(0).toUpperCase() + role.slice(1)
  const name = /-\d+$/.test(base) ? base : `${base}-${i + 1}`
  const st = statusOf(tc)
  return {
    tc,
    name,
    role,
    roleLabel: agentRoleLabel(role, t),
    letter: (role.charAt(0) || '?').toUpperCase(),
    tone: ['a', 'b', 'c', 'd'][i % 4],
    task: spawnTaskBrief(spawnArgs(tc.args)?.task || ''),
    result: spawnResultText(tc),
    partial: spawnPartial(tc),
    statusText: st.text,
    statusCls: st.cls,
  }
}))

/**
 * 组进度：按这张卡里成员的真实状态算，不读后端心跳帧的 done/total。
 *
 * 后端心跳是按 parallelGroups 分段统计的（一轮最多 agentMaxParallel=5 个并发）：
 * 7 个派活分两波时，帧里是「第二波 0/3 → 1/3」，而这里展示的是整组 7 位成员。
 * 直接用帧会让「4 个已完成」旁边显示「0/3 完成」——分母和成员数都不是一回事。
 * 等待时间以心跳帧为基准、帧间本地补齐：基准是真实秒数，显示不跳帧。
 */
// 后端心跳 8s 一帧，帧间用本地时钟补齐，避免「已等 3m20s」几秒才跳一下。
const elapsedBase = ref(0)
const baseAt = ref(performance.now())
const tickNow = ref(performance.now())
// 走统一调度器：窗口隐藏时暂停（省掉看不见的 4Hz 重渲染），卸载自动清理。
usePollScheduler(() => { tickNow.value = performance.now() }, { interval: 250 }).start()
watch(() => props.calls[props.calls.length - 1]?.groupElapsedMs || 0, (v) => {
  elapsedBase.value = v
  baseAt.value = performance.now()
}, { immediate: true })
const liveElapsed = computed(() => {
  if (!props.calls.some((tc) => tc.running)) return elapsedBase.value
  return elapsedBase.value + Math.max(0, tickNow.value - baseAt.value)
})
const group = computed(() => {
  if (members.value.length < 2) return null
  const done = members.value.filter((m) => m.statusCls === 'done' || m.statusCls === 'failed').length
  return { done, total: members.value.length, elapsedMs: liveElapsed.value }
})

// ── 成员展开后的「执行步骤」（子 agent 自己的逐轮动作）────────────────
//
// 数据源：AIAgentRunTree(tc.run_id) —— spawn_agent 调用上带着子 agent 自己的
// run id，子 agent 的事件都写在 agent_events 表里，用与轨迹抽屉同一套
// eventsToSteps 聚合（tool/tool_result 配对成一步、think 单列）。
// 主过程条（AiMessageList 的子任务小节）只报「到第几轮」的快照；要看
// 每轮具体干了什么，入口在这里——主/子不混排，展开谁的卡就看谁的细节。
interface SubSteps {
  steps: RunStep[]
  loading: boolean
  err: string
  lastSeq: number
}
const stepsByCall = reactive(new Map<string, SubSteps>())
const pollTimers = new Map<string, number>()

function stepsOf(tc: AIToolCall): SubSteps {
  return stepsByCall.get(tc.id) ?? { steps: [], loading: false, err: '', lastSeq: 0 }
}

async function loadSteps(tc: AIToolCall) {
  if (!tc.run_id) return
  let cur = stepsByCall.get(tc.id)
  if (!cur) {
    cur = { steps: [], loading: false, err: '', lastSeq: 0 }
    stepsByCall.set(tc.id, cur)
  }
  if (cur.loading) return
  cur.loading = true
  cur.err = ''
  try {
    // 全量拉（afterSeq=0）：子 agent 一次任务的步骤几十条，在 ListAgentEvents
    // 的 200 上限内；增量合并要处理 tool/tool_result 跨批配对，不值得。
    const tree = unwrap<RunTree | null>(await AIAgentRunTree(tc.run_id, 0))
    if (!tree) {
      cur.err = t('aiSubStepsFailed')
      return
    }
    cur.steps = eventsToSteps(tree.events ?? []).steps
    cur.lastSeq = tree.last_seq ?? 0
    if (!tc.running) stopPoll(tc.id)
  } catch (e) {
    reportError(e, 'AgentTeamCard.loadSteps', { silent: true })
    cur.err = t('aiSubStepsFailed')
  } finally {
    cur.loading = false
  }
}

function stopPoll(id: string) {
  const timer = pollTimers.get(id)
  if (timer !== undefined) {
    clearInterval(timer)
    pollTimers.delete(id)
  }
}

function toggleSteps(m: { tc: AIToolCall }, ev: Event) {
  const tc = m.tc
  if (!(ev.target as HTMLDetailsElement).open) {
    stopPoll(tc.id)
    return
  }
  void loadSteps(tc)
  // 运行中的成员 3s 轮询，跟编排树同一节奏；收尾后自动停。
  stopPoll(tc.id)
  if (tc.running && tc.run_id) {
    pollTimers.set(tc.id, window.setInterval(() => {
      if (!tc.running) {
        stopPoll(tc.id)
        return
      }
      // 窗口隐藏时不拉（成员步骤没人看），切回前台等下一拍即可
      if (document.hidden) return
      void loadSteps(tc)
    }, 3000))
  }
}

// 成员在展开状态下跑完了：拉最后一次全量，把最终步骤补齐。
watch(() => members.value.map((m) => (m.tc.running ? 1 : 0)).join(''), (now, before) => {
  if (now === before) return
  for (const m of members.value) {
    if (!m.tc.running && pollTimers.has(m.tc.id)) {
      stopPoll(m.tc.id)
      void loadSteps(m.tc)
    }
  }
})

onUnmounted(() => {
  for (const id of [...pollTimers.keys()]) stopPoll(id)
})

function stepIcon(st: RunStep) {
  if (st.kind === 'tool') return toolIcon(st.name)
  if (st.kind === 'think') return Brain
  return Check
}
function stepLabel(st: RunStep): string {
  if (st.kind === 'tool') return aiToolVerb(st.name, t) || st.name
  if (st.kind === 'think') return t('aiThought')
  if (st.kind === 'compact') return t('aiCompactFolded')
  return st.name
}
function stepTarget(st: RunStep): string {
  return st.path || st.args || st.result.slice(0, 80)
}
</script>

<template>
  <details class="qd-team">
    <summary class="qd-team-sum">
      <!-- 叠加头像：最多 4 位，超出用 +N -->
      <span class="qd-run-avatars">
        <span
          v-for="(m, i) in members.slice(0, 4)" :key="m.tc.id"
          class="qd-run-avatar qd-run-avatar--stack" :class="'tone-' + m.tone"
        >{{ m.letter }}</span>
        <span v-if="members.length > 4" class="qd-run-avatar qd-run-avatar--more">+{{ members.length - 4 }}</span>
      </span>
      <span>{{ t('aiTeamMembers', { n: members.length }) }}</span>
      <!-- 进度直接挂在折叠条上：收起时也能看到「4/4 完成 · 已等 1m33s」，
           不必点开一张张数状态。口径与展开底部的组进度同源（都是 group）。 -->
      <span v-if="group" class="qd-team-progress">
        <span class="qd-team-progress-sep">·</span>
        {{ t('aiSpawnGroupProgress', { done: group.done, total: group.total }) }}
        <template v-if="group.elapsedMs">
          <span class="qd-team-progress-sep">·</span>
          <span class="qd-team-progress-elapsed">{{ t('aiSpawnGroupElapsed', { t: fmtElapsed(group.elapsedMs) }) }}</span>
        </template>
      </span>
      <ChevronDown :size="13" class="qd-team-chev" />
    </summary>
    <div class="qd-team-body">
      <!-- 一人一张卡：头像 + 名字 + 状态点，点开看任务全文 / 进度 / 结论 -->
      <details v-for="m in members" :key="m.tc.id" class="qd-run-member" :class="'is-' + m.statusCls">
        <summary class="qd-run-member-sum">
          <span class="qd-run-avatar" :class="'tone-' + m.tone">{{ m.letter }}</span>
          <span class="qd-run-member-name">{{ m.name }}</span>
          <!-- 中文职能小标签：名字里的 Writer 是英文角色标识，不展开也能
               看到「写作」两个字，一眼知道这位成员负责哪方面。 -->
          <span v-if="m.roleLabel" class="qd-team-role-chip">{{ m.roleLabel }}</span>
          <!-- 任务简介直接贴在名字后面：不展开也能看出这位成员负责哪块功能。
               完整 task 仍在展开的 body 里，这里只放首行摘要，靠 CSS 截断。 -->
          <span v-if="m.task" class="qd-run-member-task" :title="m.task">{{ m.task }}</span>
          <span class="qd-run-member-status" :class="'is-' + m.statusCls">
            <span class="qd-run-dot" :class="'is-' + m.statusCls"></span>
            {{ m.statusText }}
          </span>
          <ChevronRight :size="13" class="qd-run-member-arrow" />
        </summary>
        <div class="qd-run-member-body">
          <div v-if="m.roleLabel" class="qd-team-role">
            <span class="qd-team-role-tag">{{ t('aiAgentRoleLabel') }}</span>
            <span class="qd-run-role">{{ m.role }}</span>
            <span>· {{ m.roleLabel }}</span>
          </div>
          <p v-if="m.task" class="qd-run-task-full">{{ m.task }}</p>
          <div v-if="m.tc.running && progressOf(m.tc)" class="ai-spawn-progress">{{ progressOf(m.tc) }}</div>
          <div v-if="m.partial" class="ai-spawn-partial">{{ t('aiSpawnPartial') }}</div>
          <!-- 子 agent 自己的执行步骤：展开才拉（懒加载），运行中 3s 轮询。
               主过程条的子任务小节只报「到第几轮」快照，每轮具体动作在这里看。 -->
          <details v-if="m.tc.run_id" class="qd-run-steps" @toggle="toggleSteps(m, $event)">
            <summary class="qd-run-steps-sum">
              {{ t('aiSubSteps') }}
              <span v-if="stepsOf(m.tc).steps.length" class="qd-run-steps-n">{{ stepsOf(m.tc).steps.length }}</span>
              <Loader2 v-if="stepsOf(m.tc).loading" :size="11" class="qd-run-steps-spin" />
              <ChevronDown :size="12" class="qd-run-steps-chev" />
            </summary>
            <div v-if="stepsOf(m.tc).err" class="qd-run-steps-empty is-err">{{ stepsOf(m.tc).err }}</div>
            <div v-else-if="stepsOf(m.tc).loading && !stepsOf(m.tc).steps.length" class="qd-run-steps-empty">{{ t('aiSubStepsLoading') }}</div>
            <div v-else-if="!stepsOf(m.tc).steps.length" class="qd-run-steps-empty">{{ t('aiSubStepsEmpty') }}</div>
            <div v-else class="qd-run-steps-list">
              <div
                v-for="st in stepsOf(m.tc).steps"
                :key="st.key"
                class="qd-run-step"
                :class="{ 'is-err': !!st.error, 'is-think': st.kind === 'think' }"
              >
                <component :is="stepIcon(st)" :size="12" class="qd-run-step-ico" />
                <span class="qd-run-step-verb">{{ stepLabel(st) }}</span>
                <span v-if="stepTarget(st)" class="qd-run-step-target" :title="stepTarget(st)">{{ stepTarget(st) }}</span>
                <span v-if="st.error" class="qd-run-step-ms is-err">{{ t('aiRunStatusFailed') }}</span>
                <span v-else-if="st.ms" class="qd-run-step-ms">{{ fmtElapsed(st.ms) }}</span>
              </div>
            </div>
          </details>
          <pre v-if="m.result" class="qd-team-result">{{ m.result }}</pre>
          <div v-else class="ai-spawn-hint">{{ m.tc.running ? t('aiSpawnPending') : t('aiSpawnNoResult') }}</div>
        </div>
      </details>
      <!-- 整组进度：主 agent 等结论时唯一的「还剩几个」，贴整组底部一条 -->
      <div v-if="group" class="ai-spawn-group">
        <span>{{ t('aiSpawnGroupProgress', { done: group.done, total: group.total }) }}</span>
        <span v-if="group.elapsedMs" class="ai-spawn-group-ms">
          {{ t('aiSpawnGroupElapsed', { t: fmtElapsed(group.elapsedMs) }) }}
        </span>
      </div>
    </div>
  </details>
</template>

<style scoped>
/* 视觉复用 panels.css 的全局 .qd-run-*（头像 / 成员卡 / 状态点 / 进度行），
   这里只定义团队容器自身；颜色一律取既有 token，不新增色值。 */
.qd-team { margin: var(--space-2) 0 var(--space-1); }
.qd-team > summary {
  display: flex; align-items: center; gap: var(--space-3);
  width: fit-content; max-width: 100%;
  padding: 3px var(--space-3); margin-left: -6px;
  border-radius: var(--radius-sm); list-style: none;
  cursor: pointer; user-select: none; outline: none;
  white-space: nowrap;
  font-size: var(--text-sm); color: var(--color-text-secondary);
  transition: background-color var(--transition-fast), color var(--transition-fast);
}
.qd-team > summary::-webkit-details-marker { display: none; }
.qd-team > summary:hover { background: var(--color-bg-hover); color: var(--color-text-primary); }
.qd-team-chev {
  margin-left: auto; flex: 0 0 auto;
  color: var(--color-text-muted); transition: transform var(--transition-fast);
}
.qd-team[open] > summary .qd-team-chev { transform: rotate(180deg); }
/* 折叠条上的组进度：次要色小字，不喧宾夺主，但收起时也一眼能看到进度。 */
.qd-team-progress {
  display: inline-flex; align-items: center; gap: 3px;
  font-size: var(--text-caption); color: var(--color-text-caption);
}
.qd-team-progress-sep { color: var(--color-text-muted); }
.qd-team-progress-elapsed { font-family: var(--font-mono); }
/* 展开后把成员卡包成一个整体面板。
   **外壳不铺底色**（原来铺 --color-bg-secondary）：那是「页面底」那一档的实色
   #151517，压在毛玻璃卡片（card-bg 只到 0.3x 透明度）里就是一块近墨的洞——
   整组看起来比周围暗一整档。现在只留一圈极淡描边当分组框，成员卡自己带
   card-bg，色阶和消息卡一致；再叠一层半透反而把透明度连乘得更实。 */
.qd-team-body {
  display: flex; flex-direction: column; gap: 5px;
  margin-top: 6px; padding: var(--space-3);
  border: 1px solid var(--color-border);
  border-radius: var(--radius-md);
  background: transparent;
}
/* 成员行上的任务简介：紧跟名字，占满中间剩余宽度，超长省略；
   title 放完整 task，鼠标悬停能看全句。名字与状态都不让它挤变形。 */
.qd-team .qd-run-member-name { flex-shrink: 0; }
.qd-run-member-task {
  flex: 1 1 auto; min-width: 0;
  overflow: hidden; text-overflow: ellipsis; white-space: nowrap;
  font-size: var(--text-caption); color: var(--color-text-caption);
}
.qd-team .qd-run-member-status { flex-shrink: 0; }
/* 成员结论正文：和成员卡同一档（card-bg），不再用 bg-secondary——
   同 .qd-team-body 的理由，实色底在玻璃卡里会挖出一块暗块。 */
.qd-team-result {
  margin: var(--space-2) 0 0; padding: var(--space-3) var(--space-4); max-height: 260px; overflow: auto;
  font-family: var(--font-mono); font-size: var(--text-xs); line-height: 1.5;
  color: var(--color-text-secondary); background: var(--color-card-bg);
  border: 1px solid var(--color-border); border-radius: var(--radius-sm);
  white-space: pre-wrap; word-break: break-word;
}
/* 进度 / 残本 / 结论提示 / 组进度：从原 AiMessageList 的派活卡样式迁来，
   颜色一律既有 token。 */
.ai-spawn-progress {
  font-size: var(--text-caption); font-family: var(--font-mono); color: var(--color-text-caption);
}
.ai-spawn-hint { font-size: var(--text-caption); color: var(--color-text-caption); }
.ai-spawn-partial {
  align-self: flex-start;
  font-size: var(--text-xs); padding: 1px var(--space-2);
  border-radius: var(--radius-sm);
  color: var(--color-warning-ink); background: var(--color-warning-bg);
}
.ai-spawn-group {
  display: flex; align-items: center; gap: var(--space-2);
  margin-top: var(--space-2); padding-top: var(--space-2);
  border-top: 1px dashed var(--color-border-light);
  font-size: var(--text-xs); color: var(--color-text-secondary);
}
.ai-spawn-group-ms { color: var(--color-text-muted); font-family: var(--font-mono); }

/* 子 agent 执行步骤条：成员卡内的懒加载折叠。行结构与主过程条的工具行同款
   （图标 + 动词 + 目标 + 耗时），但色阶更淡——它是成员卡里的第二层细节。 */
.qd-run-steps { margin: var(--space-2) 0 0; }
.qd-run-steps > summary {
  display: inline-flex; align-items: center; gap: 5px;
  padding: 2px var(--space-2); margin-left: -8px;
  border-radius: var(--radius-sm); list-style: none;
  cursor: pointer; user-select: none; outline: none;
  font-size: var(--text-caption); color: var(--color-text-caption);
  white-space: nowrap;
}
.qd-run-steps > summary::-webkit-details-marker { display: none; }
.qd-run-steps > summary:hover { background: var(--color-bg-hover); color: var(--color-text-primary); }
.qd-run-steps-n { color: var(--color-text-muted); }
.qd-run-steps-spin { color: var(--color-accent); animation: qd-spin 900ms linear infinite; }
.qd-run-steps-chev { color: var(--color-text-muted); transition: transform var(--transition-fast); }
.qd-run-steps[open] > summary .qd-run-steps-chev { transform: rotate(180deg); }
.qd-run-steps-list {
  margin-top: var(--space-1); padding: var(--space-1) 0 var(--space-1) 10px;
  border-left: 2px solid var(--color-border);
  display: flex; flex-direction: column; gap: 2px;
}
.qd-run-step {
  display: flex; align-items: center; gap: 6px;
  font-size: var(--text-xs); color: var(--color-text-secondary);
  min-width: 0;
}
.qd-run-step-ico { flex: 0 0 auto; color: var(--color-text-muted); }
.qd-run-step-verb { flex-shrink: 0; }
.qd-run-step-target {
  min-width: 0; flex: 1 1 auto;
  overflow: hidden; text-overflow: ellipsis; white-space: nowrap;
  color: var(--color-text-muted);
}
.qd-run-step-ms { flex-shrink: 0; color: var(--color-text-muted); font-family: var(--font-mono); }
.qd-run-step.is-err .qd-run-step-verb,
.qd-run-step.is-err .qd-run-step-ico { color: var(--color-danger-ink); }
.qd-run-step.is-think .qd-run-step-verb,
.qd-run-step.is-think .qd-run-step-ico { color: var(--color-text-muted); font-style: italic; }
.qd-run-steps-empty {
  margin-top: var(--space-1); font-size: var(--text-caption); color: var(--color-text-caption);
}
.qd-run-steps-empty.is-err { color: var(--color-danger-ink); }
</style>
