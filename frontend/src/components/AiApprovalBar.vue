<script setup lang="ts">
/**
 * 工具审批卡：浮在输入框上方、盖住输入框，而不是挂在消息流里。
 *
 * 原来审批卡是流式工具卡片内部的一块 `<div class="ai-approval">`，位置跟着消息走：
 * 工具调用一多、或者用户往上翻了两屏，按钮就不在视野里了。而这期间整个会话是
 * 停住的（后端在等这个答复），「找不到按钮」的直接体感就是「卡死」。
 *
 * 现在做成卡片式选择菜单（标题 → 目标/命令 → 编号选项）：这期间输入框本来就不可用，
 * 直接盖上去既省地方，又让「现在只能做这个选择」这件事一目了然。
 * 消息流里仍保留「等待确认」的状态字样，只是不再放按钮：两处各有一套按钮，
 * 点了一处另一处的状态同步容易慢半拍，反而让人以为没点上。
 */
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { ArrowRight, FileText, SquareTerminal } from '@lucide/vue'
import type { AIToolCall } from '../types/ai'
import { toolTarget, toolVerb as aiToolVerb } from '../utils/aiTools'

const props = defineProps<{
  call: AIToolCall
  /** 同时待审的条数。>1 时标出来，否则点完一条又冒出一条会以为是没生效 */
  count?: number
}>()

const emit = defineEmits<{
  (e: 'allow', payload: { skipEdits: number[]; command?: string }): void
  (e: 'remember', skipEdits: number[]): void
  (e: 'remember-always'): void
  (e: 'deny', note?: string): void
  /** 倒计时归零：父组件替用户按拒绝，避免后端空等 90 秒 */
  (e: 'timeout'): void
  /** 撤销本工具已沉淀的放行规则 */
  (e: 'revoke'): void
  /** 就地弹出拦截规则速查（不跳设置页：这期间对话是停住的，跳走就丢了上下文） */
  (e: 'open-rules'): void
  /** 跳到消息流里对应的工具调用 */
  (e: 'jump-tool'): void
}>()

const { t } = useI18n()

/** i18n 的 t 由本组件提供，工具动词的翻译在这里接上 */
function toolVerb(name: string): string {
  return aiToolVerb(name, t)
}

/** 参数对象：解析失败给空对象——审批卡不能因为模型写了坏 JSON 就整块渲染崩掉 */
const args = computed<Record<string, unknown>>(() => {
  try {
    const v = JSON.parse(props.call.args || '{}')
    return v && typeof v === 'object' ? v : {}
  } catch {
    return {}
  }
})

// ---- 任务级计划卡（plan_submit）----
//
// 与单条审批共用一张卡：批准/拒绝按钮、倒计时、拒绝理由输入全部复用，
// 差别只在内容区——计划卡渲染整份清单（文件 + 命令），且没有「记住」选项
// （后端 rememberable=false，计划放行本来就只活在本次执行里）。
const isPlan = computed(() => props.call.name === 'plan_submit')
const planFiles = computed(() => props.call.planFiles || [])
const planCommands = computed(() => props.call.planCommands || [])
/** 计划目标一句话（模型在 args.summary 里给的；解析失败给空，标题已能表意） */
const planSummary = computed(() => {
  const s = args.value.summary
  return typeof s === 'string' ? s.trim() : ''
})

/** 「当前命令」只对真的在执行命令的工具显示：其余工具显示目标是文件路径，套「命令」是错的 */
const command = computed(() => {
  const c = args.value.command
  if (typeof c === 'string' && c.trim()) return c.trim()
  return ''
})

/** 目标：path / url / pattern / query…（toolTarget 已按优先级挑好并缩短路径） */
const target = computed(() => (command.value ? '' : toolTarget(props.call)))

// ---- 逐 hunk 勾选（file_patch）----
//
// ≥2 处编辑时审批卡按编辑分块：每处一个勾选框，默认全包含。
// 勾掉的序号随 allow 传回后端，从 args.edits 里剔除——工具只执行留下的那些。
// 「记住」两个选项与排除互斥：沉淀的是整族放行，把「这次只放一半」记成
// 「以后都全放」会放大授权范围，语义上不能共存。
const hunks = computed(() => props.call.hunks || [])
/** 勾选状态：true = 这处编辑要执行（默认），false = 用户勾掉了 */
const includeHunk = ref<Record<number, boolean>>({})
watch(() => props.call.id, () => { includeHunk.value = {} })

const skippedEdits = computed<number[]>(() =>
  hunks.value.filter((h) => includeHunk.value[h.index] === false).map((h) => h.index),
)
const hasSkips = computed(() => skippedEdits.value.length > 0)
/** 全部勾掉 = 没有可执行的内容，允许按钮置灰 */
const allSkipped = computed(() => hunks.value.length > 0 && skippedEdits.value.length === hunks.value.length)

function toggleHunk(index: number) {
  includeHunk.value = { ...includeHunk.value, [index]: includeHunk.value[index] === false }
}

// ---- 倒计时 ----
//
// 后端事件带了 timeout:90，此前前端完全没消费：90 秒一到后端按拒绝处理、
// run 收尾，浮层随 activeRun 消失，用户只看到卡片「凭空不见了」。
// 这里按事件到达时间显示剩余秒数，归零时替用户点拒绝——后端不必再空等，
// 卡片也先显示「已超时按拒绝处理」再消失。
const secondsLeft = ref(Math.max(0, props.call.timeout || 0))
let countdownTimer: ReturnType<typeof setInterval> | null = null
function stopCountdown() {
  if (countdownTimer) { clearInterval(countdownTimer); countdownTimer = null }
}
function startCountdown() {
  stopCountdown()
  const total = Number(props.call.timeout) || 0
  if (!total) return
  const startedAt = props.call.approvalAt || Date.now()
  secondsLeft.value = total
  countdownTimer = setInterval(() => {
    const left = Math.max(0, total - Math.floor((Date.now() - startedAt) / 1000))
    secondsLeft.value = left
    if (left === 0) { stopCountdown(); emit('timeout') }
  }, 1000)
}
watch(() => props.call.approvalKey || props.call.id, startCountdown, { immediate: true })

// ---- 拒绝理由 / 命令编辑 ----
const denyNote = ref('')
const isCmd = computed(() => props.call.name === 'run_command')
const cmdEditing = ref(false)
const commandDraft = ref('')
watch(() => props.call.id, () => {
  denyNote.value = ''
  cmdEditing.value = false
  commandDraft.value = typeof args.value.command === 'string' ? args.value.command : ''
}, { immediate: true })
// 只有真改了才下发：空串/原样都不算编辑，避免误伤「记住」按钮。
const editedCommand = computed(() => {
  if (!isCmd.value || !cmdEditing.value) return ''
  const next = commandDraft.value.trim()
  return next && next !== command.value ? next : ''
})

interface Opt {
  id: 'allow' | 'remember' | 'rememberAlways' | 'deny'
  label: string
  danger?: boolean
  disabled?: boolean
  run: () => void
}

/** 编号按实际渲染顺序生成：高危工具没有「本次会话都允许」，硬留空号会让人以为少了一项。
 *  勾掉了部分 hunk 时同样不给「记住」两项——理由见上面的勾选区注释。 */
const opts = computed<Opt[]>(() => {
  const list: Opt[] = [
    {
      id: 'allow',
      label: isPlan.value
        ? t('aiApprovalPlanAllow', { files: planFiles.value.length, commands: planCommands.value.length })
        : t('aiApprovalAllowVerb', { verb: toolVerb(props.call.name) }),
      run: () => emit('allow', { skipEdits: skippedEdits.value, command: editedCommand.value }),
      disabled: allSkipped.value,
    },
  ]
  // 改过命令后不允许记住：后端 grantKey 是按原命令算的，记住会把新命令也放行。
  if (props.call.rememberable && !hasSkips.value && !editedCommand.value) {
    list.push({
      id: 'remember',
      label: props.call.grantScope
        ? t('aiApprovalRememberScope', { scope: props.call.grantScope })
        : t('aiApprovalRemember'),
      run: () => emit('remember', skippedEdits.value),
    })
    // 沉淀（WP6）：跨会话记住这一族 / 这个目录。
    //
    // 只在有 grantScope 时给：那个值就是「这一族」的标识（run_command 是命令首词）。
    // 没有它的工具（例如任意路径写）沉淀不出一个安全的粒度，给了按钮反而会
    // 骗用户点一个「以后都不问」的近似物。
    //
    // 文案要明确写出作用域是「以后」，与上一项「本次会话」区分开——
    // 两项挨在一起、只差几个字，是这类 UI 最容易点错的地方。
    // 三档语义：只有命令类能「以后都不问」（按命令族）；文件编辑类只到本次
    // 会话结束——目录级永久放行会把一次改文件变成整个目录长期免确认。
    if (props.call.grantScope && isCmd.value) {
      list.push({
        id: 'rememberAlways',
        label: t('aiApprovalRememberAlwaysCmd', { scope: props.call.grantScope }),
        run: () => emit('remember-always'),
      })
    }
  }
  list.push({
    id: 'deny',
    label: isPlan.value ? t('aiApprovalPlanDeny') : t('aiApprovalDeny'),
    danger: true,
    run: () => emit('deny', denyNote.value.trim() || undefined),
  })
  return list
})

/** 当前高亮项（鼠标移入也跟着动，键盘与鼠标共用同一套「选中」语义） */
const active = ref(0)

const cardEl = ref<HTMLElement | null>(null)

// 换一条待审（或 rememberable 变了导致项数变化）时收起高亮，否则可能指向一个不存在的项
watch(
  () => [props.call.id, opts.value.length],
  () => {
    active.value = 0
    // 新的一条待审出现时把焦点收回卡片：用户可能刚才点过别处，
    // 那时数字键不该再生效（见 onKey 的 contained 判定）。
    // 但用户正在文本输入处打字时不抢：焦点被拽走比「键盘不生效」更糟。
    if (!inEditable(document.activeElement)) cardEl.value?.focus()
  },
)

function runAt(i: number) {
  const o = opts.value[i]
  if (o && !o.disabled) o.run()
}

/** 焦点落在文本输入处（input/textarea/contenteditable）时绝不接管按键：
 *  用户正在打字，数字键是内容不是选择。 */
function inEditable(el: EventTarget | null): boolean {
  const t = el as HTMLElement | null
  if (!t) return false
  const tag = (t.tagName || '').toLowerCase()
  return tag === 'input' || tag === 'textarea' || t.isContentEditable
}

/**
 * 数字键 1/2/3 直选、上下移动、回车确认。
 *
 * 接管要同时满足三道闸：① 审批条真实可见（组件虽随待审 v-if 挂载，
 * 但仍要防父级 v-show / 动画中间态下响应）；② 有可选项；③ 焦点就在这张
 * 卡片里且不在任何文本输入处。原来只排除 input/textarea/contentEditable，
 * 结果焦点在侧栏、设置页甚至别的主按钮上时，按 1 会直接把命令批准执行、
 * ↑↓ 被 preventDefault 吃掉——一次误触就是一次写盘/执行。卡片自己可聚焦
 * （tabindex），出现时抢到焦点，所以「键盘能用」与「别处不受影响」两者兼得。
 */
function onKey(e: KeyboardEvent) {
  const card = cardEl.value
  if (!card || !card.isConnected || card.getClientRects().length === 0) return
  if (!opts.value.length) return
  // 打字中的输入框完全放行，连 preventDefault 都不给它
  if (inEditable(e.target)) return
  if (!card.contains(document.activeElement)) return

  const el = document.activeElement as HTMLElement | null
  const tag = (el?.tagName || '').toLowerCase()

  const n = Number(e.key)
  if (Number.isInteger(n) && n >= 1 && n <= opts.value.length) {
    e.preventDefault()
    runAt(n - 1)
    return
  }
  if (e.key === 'ArrowDown' || e.key === 'ArrowUp') {
    e.preventDefault()
    const len = opts.value.length
    active.value = (active.value + (e.key === 'ArrowDown' ? 1 : len - 1)) % len
    return
  }
  if (e.key === 'Enter') {
    // 焦点在按钮/链接上时 Enter 是「点它」，不能再顺手批准一次
    if (tag === 'button' || tag === 'a' || tag === 'select') return
    e.preventDefault()
    runAt(active.value)
  }
}

// 挂载即接管：这个组件本身就是「有条目待审才存在」，生命周期天然等于
// 「键盘该生效的时间段」，不需要额外开关。
onMounted(() => {
  window.addEventListener('keydown', onKey)
  // 抢焦点做两件事：① Tab 能从卡片开始走；② 不抢的话焦点可能停在别处输入框，
  // 那时数字键会被我们跳掉，卡片看起来「键盘没反应」。打字中不抢（见 watch）。
  if (!inEditable(document.activeElement)) cardEl.value?.focus()
})
onBeforeUnmount(() => {
  window.removeEventListener('keydown', onKey)
  stopCountdown()
})

// 消息流里的「回到审批卡」：卡片是浮层，不在滚动流里，只能抢焦点 + 视觉提示。
defineExpose({ focus: () => cardEl.value?.focus() })
</script>

<template>
  <div ref="cardEl" class="ai-approve-card" tabindex="0">
    <div class="ai-approve-head">
      <div class="ai-approve-title">
        <template v-if="isPlan">{{ t('aiApprovalPlanTitle') }}</template>
        <template v-else>{{ t('aiApprovalAskTitle', { verb: toolVerb(call.name) }) }}</template>
        <span v-if="(count || 0) > 1" class="ai-approve-count">{{ t('aiApprovalProgress', { n: count }) }}</span>
      </div>
      <span v-if="secondsLeft > 0" class="ai-approve-count" :class="{ 'is-urgent': secondsLeft <= 10 }" :title="t('aiApprovalCountdown', { n: secondsLeft })">
        {{ secondsLeft }}s
      </span>
      <button type="button" class="ai-approve-rules" :title="t('aiApprovalJumpToTool')" @click="emit('jump-tool')">{{ t('aiApprovalJumpToTool') }}</button>
      <button type="button" class="ai-approve-rules" :title="t('aiApprovalRevokeHere')" @click="emit('revoke')">{{ t('aiApprovalRevokeShort') }}</button>
      <button type="button" class="ai-approve-rules" @click="emit('open-rules')">{{ t('aiApprovalViewRules') }}</button>
    </div>

    <!-- 目标 / 命令：先让人看清「它在动什么」，再让它选。 -->
    <div v-if="target || command" class="ai-approve-meta">
      <div v-if="target" class="ai-approve-meta-row">
        <span class="ai-approve-meta-k">{{ t('aiApprovalTargetLabel') }}</span>
        <span class="ai-approve-mono">{{ target }}</span>
      </div>
      <div v-if="command" class="ai-approve-meta-row">
        <span class="ai-approve-meta-k">{{ t('aiApprovalCommandLabel') }}</span>
        <input v-if="cmdEditing" v-model="commandDraft" class="ai-approve-cmd-input" spellcheck="false" @keydown.stop />
        <span v-else class="ai-approve-mono">{{ command }}</span>
      </div>
      <button v-if="isCmd && !cmdEditing" type="button" class="ai-approve-edit" @click="cmdEditing = true">
        {{ t('aiApprovalEditCmd') }}
      </button>
    </div>

    <!-- 任务级计划（plan_submit）：整份清单一次性过目。文件与命令逐行列出，
         批准的语义写在底部提示里——「计划内不再打断、计划外照旧逐个问」。 -->
    <div v-if="isPlan" class="ai-approve-plan">
      <div v-if="planSummary" class="ai-approve-plan-summary">{{ planSummary }}</div>
      <div v-if="planFiles.length" class="ai-approve-plan-group">
        <div class="ai-approve-plan-k">{{ t('aiApprovalPlanFilesLabel', { n: planFiles.length }) }}</div>
        <div v-for="f in planFiles" :key="'pf-' + f" class="ai-approve-plan-row">
          <FileText :size="12" class="ai-approve-plan-icon" />
          <span class="ai-approve-plan-mono">{{ f }}</span>
        </div>
      </div>
      <div v-if="planCommands.length" class="ai-approve-plan-group">
        <div class="ai-approve-plan-k">{{ t('aiApprovalPlanCommandsLabel', { n: planCommands.length }) }}</div>
        <div v-for="c in planCommands" :key="'pc-' + c" class="ai-approve-plan-row">
          <SquareTerminal :size="12" class="ai-approve-plan-icon" />
          <span class="ai-approve-plan-mono">{{ c }}</span>
        </div>
      </div>
      <div class="ai-approve-plan-hint">{{ t('aiApprovalPlanHint') }}</div>
    </div>

    <!-- 展开原始参数：摘要认工具、全量核命令。大 diff 不重复画，卡里已有 hunk 勾选区。 -->
    <details v-if="call.argsFull" class="ai-approve-raw">
      <summary>{{ t('aiApprovalRawArgs') }}</summary>
      <pre>{{ call.argsFull }}</pre>
      <div v-if="call.argsTruncated" class="ai-approve-raw-hint">{{ t('aiApprovalArgsTruncated') }}</div>
    </details>

    <!-- 风险说明排在选项之前：先让人看见「为什么问你」，再决定点哪个。反过来等于让人盲点。 -->
    <div v-if="call.riskNote" class="ai-approve-risk">{{ call.riskNote }}</div>
    <div v-if="call.timedOut" class="ai-approve-timed-out" role="status">{{ t('aiApprovalTimedOut') }}</div>

    <!-- 拒绝理由：用户写一句「改用只读方式」比单纯点拒绝省一整轮来回。 -->
    <input
      v-model="denyNote"
      class="ai-approve-deny-note"
      :placeholder="t('aiApprovalDenyHint')"
      :title="t('aiApprovalDenyHint')"
      spellcheck="false"
      @keydown.stop
    />

    <!-- 逐 hunk 勾选（file_patch）：默认全部包含，勾掉的那处不会落盘。
         勾掉后「记住」两项自动收起（见脚本注释），allow 在全勾掉时置灰。 -->
    <div v-if="hunks.length" class="ai-approve-hunks">
      <div class="ai-approve-hunks-hint">{{ t('aiApprovalHunksHint') }}</div>
      <label v-for="h in hunks" :key="h.index" class="ai-approve-hunk" :title="h.path">
        <input
          type="checkbox"
          :checked="includeHunk[h.index] !== false"
          @change="toggleHunk(h.index)"
        />
        <span class="ai-approve-hunk-path">{{ h.path.split(/[\\/]/).pop() }}</span>
        <span class="ai-approve-hunk-brief">{{ h.brief }}</span>
      </label>
    </div>

    <div class="ai-approve-opts">
      <button
        v-for="(o, i) in opts"
        :key="o.id"
        type="button"
        class="ai-approve-opt"
        :class="{ 'is-active': i === active, 'is-danger': o.danger }"
        :disabled="o.disabled"
        @mouseenter="active = i"
        @click="o.run()"
      >
        <span class="ai-approve-num">{{ i + 1 }}</span>
        <span class="ai-approve-label">{{ o.label }}</span>
        <ArrowRight v-if="i === active" :size="13" class="ai-approve-arrow" />
      </button>
    </div>
  </div>
</template>

<style scoped>
.ai-approve-card {
  padding: 11px 13px 9px;
  border: 1px solid var(--color-border);
  border-radius: var(--radius-lg);
  /* 与输入框同色（都是 tertiary）：靠边框 + 阴影 + 选中行更亮来分层。
     用更暗的 bg-secondary 会读成「凹进输入框里」，不像弹出来的。 */
  background: var(--color-bg-tertiary);
  box-shadow: var(--shadow-lg);
  animation: ai-approve-in 0.16s ease-out;
  max-height: 60vh;
  overflow: auto;
  /* 卡片会被程序抢焦点（数字键/回车要能直接生效），不能出现一圈焦点描边 */
  outline: none;
}

@keyframes ai-approve-in {
  from { opacity: 0; transform: translateY(6px); }
  to { opacity: 1; transform: none; }
}

.ai-approve-head {
  display: flex;
  align-items: baseline;
  gap: 10px;
}

.ai-approve-title {
  flex: 1;
  min-width: 0;
  font-size: var(--text-md);
  font-weight: 600;
  color: var(--color-text-primary);
  line-height: 1.4;
}

.ai-approve-count {
  margin-left: var(--space-3);
  font-size: var(--text-xs);
  font-weight: 400;
  color: var(--color-text-muted);
}

.ai-approve-rules {
  flex: none;
  padding: 0;
  border: none;
  background: transparent;
  color: var(--color-text-muted);
  font-family: inherit;
  font-size: var(--text-sm);
  cursor: pointer;
  white-space: nowrap;
}

.ai-approve-rules:hover { color: var(--color-accent-ink); text-decoration: underline; }

.ai-approve-meta {
  margin-top: 7px;
  display: flex;
  flex-direction: column;
  gap: var(--space-1);
  font-size: var(--text-sm);
  line-height: 1.5;
  color: var(--color-text-muted);
}

.ai-approve-meta-row { display: flex; gap: var(--space-2); min-width: 0; }

.ai-approve-meta-k { flex: none; }

.ai-approve-mono {
  min-width: 0;
  font-family: var(--font-mono);
  color: var(--color-text-secondary);
  word-break: break-all;
}

.ai-approve-risk {
  margin-top: 7px;
  font-size: var(--text-sm);
  line-height: 1.55;
  color: var(--color-warning-ink);
  word-break: break-word;
}

/* 任务级计划（plan_submit）：清单区。文件/命令逐行 mono 展示，
   提示行说明批准的语义——这里是用户决定「一次性放行多大范围」的依据。 */
.ai-approve-plan {
  margin-top: 8px;
  display: flex;
  flex-direction: column;
  gap: 6px;
}
.ai-approve-plan-summary {
  font-size: var(--text-sm);
  line-height: 1.5;
  color: var(--color-text-secondary);
}
.ai-approve-plan-k {
  font-size: var(--text-caption);
  color: var(--color-text-caption);
  margin-bottom: 3px;
}
.ai-approve-plan-group { display: flex; flex-direction: column; gap: 2px; }
.ai-approve-plan-row {
  display: flex;
  align-items: center;
  gap: 8px;
  min-width: 0;
  padding: 4px 8px;
  border-radius: var(--radius-sm);
  background: var(--color-bg-secondary);
  font-size: var(--text-sm);
}
.ai-approve-plan-icon { flex: none; color: var(--color-text-muted); }
.ai-approve-plan-mono {
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  font-family: var(--font-mono);
  color: var(--color-text-secondary);
  word-break: break-all;
}
.ai-approve-plan-hint {
  font-size: var(--text-caption);
  line-height: 1.5;
  color: var(--color-text-caption);
}

/* 逐 hunk 勾选区：一处编辑一行，文件名加粗、被替换内容作说明 */
.ai-approve-hunks {
  margin-top: 8px;
  display: flex;
  flex-direction: column;
  gap: 2px;
}
.ai-approve-hunks-hint {
  font-size: var(--text-caption);
  color: var(--color-text-caption);
  margin-bottom: 3px;
}
.ai-approve-hunk {
  display: flex;
  align-items: baseline;
  gap: 8px;
  min-width: 0;
  padding: 4px 8px;
  border-radius: var(--radius-sm);
  background: var(--color-bg-secondary);
  font-size: var(--text-sm);
  cursor: pointer;
  user-select: none;
}
.ai-approve-hunk input { flex: none; }
.ai-approve-hunk-path { flex: none; font-weight: 600; color: var(--color-text-primary); }
.ai-approve-hunk-brief {
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  font-family: var(--font-mono);
  color: var(--color-text-muted);
}

/* 选项：编号 + 文案 + 当前项右侧箭头。整行可点，行内不留按钮框——
   卡片本身就是「正在等你选」的语境，再加三个描边按钮只会更吵。 */
.ai-approve-opts {
  margin-top: 9px;
  display: flex;
  flex-direction: column;
  gap: 1px;
}

.ai-approve-opt {
  display: flex;
  align-items: center;
  gap: 10px;
  width: 100%;
  padding: 7px 9px;
  border: none;
  border-radius: var(--radius-sm);
  background: transparent;
  color: var(--color-text-secondary);
  font-family: inherit;
  font-size: var(--text-md);
  text-align: left;
  cursor: pointer;
  transition: background-color var(--transition-fast), color var(--transition-fast);
}

.ai-approve-opt.is-active {
  /* 比卡片底色再亮一档（卡片本身是 bg-tertiary），选中项才「跳出来」 */
  background: var(--color-bg-active);
  color: var(--color-text-primary);
}

.ai-approve-opt.is-danger.is-active { color: var(--color-danger-ink); }

.ai-approve-num {
  flex: none;
  width: 12px;
  font-size: var(--text-sm);
  font-variant-numeric: tabular-nums;
  color: var(--color-text-muted);
}

.ai-approve-label { flex: 1; min-width: 0; }

.ai-approve-arrow { flex: none; color: var(--color-text-muted); }

.ai-approve-count.is-urgent { color: var(--color-danger-ink); }

.ai-approve-edit,
.ai-approve-rules {
  flex: none;
  border: none;
  background: transparent;
  color: var(--color-accent-ink);
  font-size: var(--text-xs);
  cursor: pointer;
  padding: 2px 4px;
}
.ai-approve-edit:hover,
.ai-approve-rules:hover { text-decoration: underline; }

.ai-approve-cmd-input,
.ai-approve-deny-note {
  flex: 1;
  min-width: 0;
  padding: 5px 7px;
  border: 1px solid var(--color-border);
  border-radius: var(--radius-sm);
  background: var(--color-bg-secondary);
  color: var(--color-text-primary);
  font-family: var(--font-mono);
  font-size: var(--text-xs);
}
.ai-approve-deny-note { width: 100%; margin: 4px 0 6px; font-family: inherit; }

.ai-approve-timed-out {
  margin-bottom: 6px;
  padding: 5px 8px;
  border-radius: var(--radius-sm);
  background: var(--color-bg-secondary);
  color: var(--color-text-muted);
  font-size: var(--text-xs);
}

.ai-approve-raw {
  margin: 4px 0 7px;
  font-size: var(--text-xs);
  color: var(--color-text-muted);
}
.ai-approve-raw summary { cursor: pointer; }
.ai-approve-raw pre {
  max-height: 130px;
  overflow: auto;
  margin: 5px 0;
  padding: 6px;
  border-radius: var(--radius-sm);
  background: var(--color-bg-secondary);
  white-space: pre-wrap;
  word-break: break-all;
}
.ai-approve-raw-hint { color: var(--color-warning-ink, var(--color-text-muted)); }
</style>
