<script setup lang="ts">
/**
 * 「上下文已用」详情（WP2）。
 *
 * 为什么要一个弹框而不是在气泡下面堆数字：用户想知道的是三件不同的事——
 * 「还有多少余量」「都花在哪了」「这个上限是哪来的」。前两件事需要条形与分项，
 * 第三件事决定他要不要去改配置（「128k 是模型真认的，还是我们猜的」）。
 *
 * 数据来自 `AIContextStats(convID)`：窗口上限要经过三层检测、工具 schema 开销
 * 要装配完才知道、上一发实测在进程内——这些前端都算不出来。
 * 打开时才拉一次，失败按 R9 走 toast + logErr。
 */
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { X } from '@lucide/vue'
import { AICompactConversation, AIContextStats, AISetContextWindow } from '../../bindings/quickdock/services/ai/aiservice'
import { unwrap } from '../utils/api'
import { logErr } from '../utils/logger'
import { useToast } from '../composables/useToast'
import { fmtTokens } from '../utils/format'

import { reportError } from '../utils/reportError'
// 返回体嵌在 ApiResult.Data 里，不在绑定模型里（方法签名是 *services.ApiResult），
// 所以这里手写一份字段说明，与 services/ai/ai_context_stats.go 的 json tag 对齐。
interface ContextStats {
  conversation_id: string
  model: string
  profile_ok: boolean
  window: number
  output: number
  ceiling: number
  history_budget: number
  loop_budget: number
  window_source: string
  measured_tokens: number
  estimated_tokens: number
  observed_max_prompt: number
  tool_count: number
  tool_tokens: number
  message_count: number
  history_chars: number
  system_tokens: number
  builtin_tool_tokens: number
  mcp_tool_tokens: number
  message_tokens: number
  skill_tokens: number
  window_override_kb: number
  session_prompt: number
  session_completion: number
  request_count: number
  // 上次压缩（WP2 compacted 状态）：at 为空表示这次进程里还没压过。
  last_compact_at: string
  last_compact_before: number
  last_compact_after: number
  last_compact_folded: number
  last_compact_summarized: number
  last_compact_by_model: boolean
}

const props = defineProps<{
  open: boolean
  convId: string
}>()

const emit = defineEmits<{
  (e: 'update:open', v: boolean): void
  (e: 'open-trace'): void
}>()

const { t } = useI18n()
const toast = useToast()

const dialogEl = ref<HTMLElement | null>(null)

const stats = ref<ContextStats | null>(null)
const loading = ref(false)

async function load() {
  if (!props.convId) return
  loading.value = true
  try {
    stats.value = unwrap<ContextStats>(await AIContextStats(props.convId))
    // 选择器回显后端落库的覆盖值：打开弹框永远以库里为准，
    // 不信任本地残留（别的窗口可能改过）。
    windowKb.value = stats.value?.window_override_kb ?? 0
    customKb.value = 0
  } catch (e) {
    stats.value = null
    logErr('AiContextDialog.load', e)
    // 弹框里的错误就地显示就够，不再弹 toast：用户此刻就盯着这个框。
  } finally {
    loading.value = false
  }
}

/** 失败文案旁的「重试」：原样重拉一次，成功时上面的 load 会把文案换掉。 */
function retryLoad() {
  void load()
}

watch(
  () => [props.open, props.convId] as const,
  ([open]) => {
    if (open) void load()
  },
  { immediate: true },
)

/** 已用：实测优先。实测是上游报的原始用量，比任何估算都准。 */
const used = computed(() => {
  const s = stats.value
  if (!s) return 0
  return s.measured_tokens > 0 ? s.measured_tokens : s.estimated_tokens
})

/** 分母用出站上限而不是物理窗口：超过它的那次请求本来就会 400。 */
const total = computed(() => stats.value?.ceiling || stats.value?.window || 0)

const percentNum = computed(() => {
  if (!total.value) return 0
  return Math.min(100, (used.value / total.value) * 100)
})

// 一位小数：300K 级窗口下 1% 就好几千 token，整数档位太粗。
const percent = computed(() => percentNum.value.toFixed(1))

const tone = computed(() => (percentNum.value >= 85 ? 'danger' : percentNum.value >= 60 ? 'warn' : 'ok'))

const isMeasured = computed(() => (stats.value?.measured_tokens ?? 0) > 0)

/** 五行分项：系统提示词 / 工具及子智能体 / 对话消息 / 连接器及MCP / 技能。
 *  占比分母与顶部一致（出站上限），token 值用全站同一口径 fmtTokens。 */
const breakdown = computed(() => {
  const s = stats.value
  if (!s) return []
  const rows = [
    { label: t('aiCtxSystem'), v: s.system_tokens },
    { label: t('aiCtxToolsAgents', { n: s.tool_count }), v: s.builtin_tool_tokens },
    { label: t('aiCtxMessages', { n: s.message_count }), v: s.message_tokens },
    { label: t('aiCtxConnectors'), v: s.mcp_tool_tokens },
    { label: t('aiCtxSkills'), v: s.skill_tokens },
  ]
  return rows.map((r) => ({
    ...r,
    pct: total.value ? ((r.v / total.value) * 100).toFixed(1) : '0.0',
    text: fmtTokens(r.v),
  }))
})

/** 会话级窗口覆盖：0 = 跟随档案。单位 KB（千 token），与后端 aiConvWindowKey 一致。
 *
 *  从下拉改滑块：原来 8K…1M 八个档位挤在 select 里，「选中哪档」与「这条任务
 *  实际按多大窗口算」之间没有视觉关系；滑块把这件事变成一条连续刻度，
 *  拖到哪就是哪，右侧标的就是当前生效值。
 *
 *  下限 300K：更小的窗口在真实任务里基本不出现（本地小模型除外），
 *  留着只会把刻度压成一条细线；需要更小/更大窗口的走下方手填框。 */
const ctxSizeMin = 300
const ctxSizeMax = 1000
const ctxSizeStep = 50

const windowKb = ref(0)
const savingSize = ref(false)

/** 滑块停靠值：跟随时停在档案窗口上（夹进刻度范围），否则就是覆盖值。 */
const sliderKb = computed(() => {
  const raw = windowKb.value > 0 ? windowKb.value : Math.round((stats.value?.window ?? 0) / 1000)
  return Math.min(ctxSizeMax, Math.max(ctxSizeMin, raw || ctxSizeMin))
})

/** 标签显示的是**实际生效**的窗口：跟随时可能是 128K 这种刻度以外的值，
 *  不能拿夹过范围的滑块位置当文案（那会把 128K 标成 300K）。 */
const sliderText = computed(() => {
  if (windowKb.value > 0) {
    const kb = windowKb.value
    return t('aiCtxSizeOption', { n: kb >= 1000 ? `${kb / 1000}M` : `${kb}K` })
  }
  const w = stats.value?.window ?? 0
  return t('aiCtxSizeOption', { n: w > 0 ? fmtTokens(w) : '—' })
})

/** 拖动只改本地值，松手（change）才落库：input 在拖动中会连发几十次。 */
function onSizeInput(e: Event) {
  windowKb.value = Number((e.target as HTMLInputElement).value)
}

async function onSizeChange() {
  if (!props.convId || savingSize.value) return
  savingSize.value = true
  try {
    unwrap(await AISetContextWindow(props.convId, windowKb.value))
    // 覆盖影响的是下一轮的预算（压缩阈值、超窗兑底），重拉一次让上限行与
    // 百分比立即反映新窗口——用户拖到 1M 后看到的还是 300K 会以为没生效。
    await load()
  } catch (e) {
    reportError(e, 'AiContextDialog.size')
  } finally {
    savingSize.value = false
  }
}

/** 恢复跟随档案：把覆盖清成 0，滑块回到档案窗口那一格。 */
async function resetSize() {
  if (windowKb.value === 0 || savingSize.value) return
  windowKb.value = 0
  await onSizeChange()
}

/** 未知模型（默认猜测 / 超窗下调）时才给「按观测值放宽」入口：
 *  已识别或手填的窗口不需要猜。 */
const isGuessed = computed(() => {
  const src = stats.value?.window_source
  return src === 'default' || src === 'adjusted'
})

const observedMax = computed(() => stats.value?.observed_max_prompt ?? 0)

/** 手填框范围：4K–2M（后端 aiConvWindowMaxKB=2000）。滑块只管常见档位，
 *  小窗口模型（8K/16K）与超过 1M 的大窗口走这里。 */
const ctxCustomMin = 4
const ctxCustomMax = 2000
const customKb = ref(0)
const customKbValid = computed(() => {
  const v = Number(customKb.value)
  return Number.isFinite(v) && v >= ctxCustomMin && v <= ctxCustomMax
})

async function applyCustomSize() {
  if (!customKbValid.value || savingSize.value) return
  windowKb.value = Math.round(Number(customKb.value))
  await onSizeChange()
}

/** 已观测输入超过当前猜测窗口时，说明真实窗口至少这么大；按 1.25 倍放宽一档。
 *  观测值还没顶到窗口就不提供按钮（当前值已够用）。 */
const observedSuggestKb = computed(() => {
  const s = stats.value
  const obs = observedMax.value
  if (!s || !isGuessed.value || obs <= 0 || obs < s.window) return 0
  return Math.min(ctxCustomMax, Math.max(ctxCustomMin, Math.ceil((obs * 1.25) / 1000)))
})

async function useObservedSize() {
  if (!observedSuggestKb.value || savingSize.value) return
  windowKb.value = observedSuggestKb.value
  await onSizeChange()
}

const guessHintText = computed(() => {
  const s = stats.value
  if (!s) return ''
  const w = fmtTokens(s.window)
  if (observedMax.value > 0) {
    return t('aiCtxGuessHintObserved', { w, obs: fmtTokens(observedMax.value) })
  }
  return t('aiCtxGuessHint', { w })
})
/** 上次压缩的一句话说明（没有就返回空串，整行不渲染）。 */
const compactSummary = computed(() => {
  const s = stats.value
  if (!s?.last_compact_at) return ''
  if (s.last_compact_by_model) {
    return t('aiCtxCompactByModel', {
      before: fmtTokens(s.last_compact_before),
      after: fmtTokens(s.last_compact_after),
      dropped: s.last_compact_summarized,
    })
  }
  return t('aiCtxCompactByFold', {
    folded: s.last_compact_folded,
    summarized: s.last_compact_summarized,
    before: fmtTokens(s.last_compact_before),
    after: fmtTokens(s.last_compact_after),
  })
})

const sourceText = computed(() => {
  switch (stats.value?.window_source) {
    case 'profile': return t('aiCtxSourceProfile')
    case 'learned': return t('aiCtxSourceLearned')
    case 'adjusted': return t('aiCtxSourceAdjusted')
    case 'table': return t('aiCtxSourceTable')
    case 'caps': return t('aiCtxSourceCaps')
    default: return t('aiCtxSourceDefault')
  }
})

function close() {
  emit('update:open', false)
}

// 「立即压缩」（WP4c）：手动触发一次历史摘要。
//
// 它会真的调一次模型（摘要），所以只在用户点了才做，并且按钮要能看见
// 「正在压缩」。压完重新拉一次统计——用户点这个按钮就是想看到数字变小。
const compacting = ref(false)

async function compactNow() {
  if (compacting.value || !props.convId) return
  compacting.value = true
  try {
    unwrap(await AICompactConversation(props.convId))
    await load()
  } catch (e) {
    // 压缩失败 ≠ 统计读不出来：把 stats 清掉会让弹框从「有数字」变成
    // 「读取失败，稍后再试」，用户根本分不清是哪一步坏了。
    reportError(e, 'AiContextDialog.compact')
  } finally {
    compacting.value = false
  }
}

function openTrace() {
  close()
  emit('open-trace')
}

/** Esc 关闭；监听只在打开期间挂。 */
function onKeydown(e: KeyboardEvent) {
  if (e.key === 'Escape' && props.open) {
    e.stopPropagation()
    close()
  }
}

watch(
  () => props.open,
  (open) => {
    if (open) window.document.addEventListener('keydown', onKeydown, true)
    else window.document.removeEventListener('keydown', onKeydown, true)
  },
  { immediate: true },
)

onBeforeUnmount(() => window.document.removeEventListener('keydown', onKeydown, true))
</script>

<template>
  <Teleport to="body">
    <template v-if="props.open">
      <div class="ctx-backdrop" @click="close" />
      <section ref="dialogEl" v-dialog class="ctx-dialog" role="dialog" aria-modal="true" tabindex="-1" :aria-label="t('aiCtxTitle')">
        <header class="ctx-head">
          <span class="ctx-title">{{ t('aiCtxTitle') }}</span>
          <button class="ctx-close" :title="t('aiCtxClose')" @click="close"><X :size="14" /></button>
        </header>

        <div class="ctx-body">
          <p v-if="loading" class="ctx-hint">{{ t('aiCtxLoading') }}</p>
          <div v-else-if="!stats" class="ctx-load-fail">
            <p class="ctx-hint is-bad">{{ t('aiCtxLoadFail') }}</p>
            <button class="ctx-retry" @click="retryLoad">{{ t('aiRetry') }}</button>
          </div>

          <template v-else>
            <!-- 进度条：分母是「出站上限」，不是物理窗口 —— 后者超一点不会立刻死，
                 前者超了就是 400，用户该盯的是这条线。大百分比 + 已用/总量，
                 五行分项紧随其后（与截图同构）。 -->
            <div class="ctx-meter">
              <div class="ctx-meter-top">
                <span class="ctx-meter-pct" :class="`is-${tone}`">{{ percent }}%</span>
                <span class="ctx-meter-used" :class="`is-${tone}`">
                  {{ t('aiCtxUsedLine', { used: fmtTokens(used), total: fmtTokens(total) }) }}
                </span>
              </div>
              <div class="ctx-bar">
                <div class="ctx-bar-fill" :class="`is-${tone}`" :style="{ width: percentNum + '%' }" />
              </div>
            </div>

            <!-- 分项占比：哪一类东西在吃上下文一眼可见；行右侧是「占比 · token 数」。 -->
            <dl class="ctx-rows">
              <div v-for="r in breakdown" :key="r.label" class="ctx-row">
                <dt>{{ r.label }}</dt>
                <dd>
                  <span class="ctx-row-pct">{{ r.pct }}%</span>
                  <span class="ctx-row-val">{{ r.text }}</span>
                </dd>
              </div>
            </dl>

            <div class="ctx-meta">
              <div class="ctx-meta-line">
                <span>{{ t('aiCtxModel') }}</span>
                <strong>{{ stats.model || '—' }}</strong>
              </div>
              <div class="ctx-meta-line">
                <span>{{ t('aiCtxWindow') }}</span>
                <strong>{{ fmtTokens(stats.window) }} · {{ sourceText }}</strong>
              </div>
              <div class="ctx-meta-line">
                <span>{{ t('aiCtxOutputReserve') }}</span>
                <strong>{{ fmtTokens(stats.output) }}</strong>
              </div>
              <div class="ctx-meta-line">
                <span>{{ t('aiCtxCeiling') }}</span>
                <strong>{{ fmtTokens(stats.ceiling) }}</strong>
              </div>
              <div class="ctx-meta-line">
                <span>{{ t('aiCtxHistoryBudget') }}</span>
                <strong>{{ fmtTokens(stats.history_budget) }}</strong>
              </div>
              <div class="ctx-meta-line">
                <span>{{ isMeasured ? t('aiCtxMeasured') : t('aiCtxEstimated') }}</span>
                <strong>{{ fmtTokens(used) }}</strong>
              </div>
              <div class="ctx-meta-line">
                <span>{{ t('aiCtxObservedMax') }}</span>
                <strong>{{ observedMax > 0 ? fmtTokens(observedMax) : '—' }}</strong>
              </div>
              <div class="ctx-meta-line">
                <span>{{ t('aiCtxSession') }}</span>
                <strong>{{ fmtTokens(stats.session_prompt) }} / {{ fmtTokens(stats.session_completion) }} / {{ stats.request_count }}</strong>
              </div>
              <p v-if="!stats.profile_ok" class="ctx-warn">{{ t('aiCtxNoProfile') }}</p>
              <!-- 未知模型：直说「按 32K 保守跑」与已观测下界，而不是只标「默认猜测」
                   让用户以为模型真只有 32K。观测值超过猜测时可一键按它放宽。 -->
              <p v-if="isGuessed" class="ctx-guess">
                <span>{{ guessHintText }}</span>
                <button
                  v-if="observedSuggestKb"
                  class="ctx-size-apply"
                  :disabled="savingSize"
                  @click="useObservedSize"
                >
                  {{ t('aiCtxUseObserved', { n: fmtTokens(observedSuggestKb * 1000) }) }}
                </button>
              </p>
              <!-- 上次压缩（WP2）：用户第一次遇到「AI 忽然不记得前文」时，
                   这行是唯一能解释它的事。 -->
              <p v-if="compactSummary" class="ctx-compact">
                <span>{{ t('aiCtxLastCompact') }}</span>
                <strong>{{ compactSummary }}</strong>
              </p>
            </div>

            <!-- 会话级窗口覆盖：切换的是「这条任务按多大的窗口算预算」。
             覆盖只影响预算与压缩阈值，不改模型本身——发出去的还是同一个模型，
             它不认识的小窗口值只会让我们提前压缩，不会 400。 -->
            <div class="ctx-size">
              <div class="ctx-size-top">
                <span class="ctx-size-label">{{ t('aiCtxSize') }}</span>
                <span class="ctx-size-value">
                  {{ sliderText }}<em v-if="!windowKb"> · {{ t('aiCtxSizeFollow') }}</em>
                </span>
              </div>
              <input
                class="ctx-size-range"
                type="range"
                :min="ctxSizeMin"
                :max="ctxSizeMax"
                :step="ctxSizeStep"
                :value="sliderKb"
                :disabled="savingSize"
                :aria-label="t('aiCtxSize')"
                @input="onSizeInput"
                @change="onSizeChange"
              />
              <div class="ctx-size-scale">
                <span>{{ ctxSizeMin }}K</span>
                <button v-if="windowKb" class="ctx-size-reset" @click="resetSize">
                  {{ t('aiCtxSizeReset') }}
                </button>
                <span>{{ ctxSizeMax / 1000 }}M</span>
              </div>
              <!-- 滑块只管常见档位；小窗口（8K/16K）或超过 1M 的值手填 K token。 -->
              <div class="ctx-size-custom">
                <span class="ctx-size-label">{{ t('aiCtxCustomSize') }}</span>
                <input
                  v-model.number="customKb"
                  type="number"
                  class="ctx-size-input"
                  :min="ctxCustomMin"
                  :max="ctxCustomMax"
                  step="4"
                  :disabled="savingSize"
                  :placeholder="t('aiCtxCustomPh')"
                  :aria-label="t('aiCtxCustomSize')"
                  @keydown.enter="applyCustomSize"
                />
                <span class="ctx-size-unit">K token</span>
                <button
                  class="ctx-size-apply"
                  :disabled="savingSize || !customKbValid"
                  @click="applyCustomSize"
                >{{ t('aiCtxCustomApply') }}</button>
              </div>
            </div>

            <p class="ctx-note">{{ t('aiCtxHint') }}</p>
          </template>
        </div>

        <footer class="ctx-foot">
          <button class="btn btn-secondary" :disabled="compacting || !props.convId" @click="compactNow">
            {{ compacting ? t('aiCtxCompacting') : t('aiCtxCompactNow') }}
          </button>
          <button class="btn btn-secondary" @click="openTrace">{{ t('aiCtxTrace') }}</button>
          <button class="btn btn-primary" @click="close">{{ t('aiCtxOK') }}</button>
        </footer>
      </section>
    </template>
  </Teleport>
</template>

<style scoped>
.ctx-backdrop {
  position: fixed;
  inset: 0;
  background: var(--color-bg-overlay);
  z-index: var(--z-modal);
}

.ctx-dialog {
  position: fixed;
  top: 50%;
  left: 50%;
  transform: translate(-50%, -50%);
  width: 460px;
  max-width: 92vw;
  max-height: 86vh;
  display: flex;
  flex-direction: column;
  background: var(--color-modal-bg);
  border: 1px solid var(--popover-border-color);
  border-radius: var(--radius-lg);
  box-shadow: var(--shadow-lg);
  z-index: calc(var(--z-modal) + 1);
}

.ctx-head {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  padding: var(--space-4) var(--space-4) var(--space-3);
  border-bottom: 1px solid var(--color-border);
  flex-shrink: 0;
}

.ctx-title {
  flex: 1;
  font-size: var(--text-md);
  color: var(--color-text-primary);
}

.ctx-close {
  display: flex;
  align-items: center;
  justify-content: center;
  width: 24px;
  height: 24px;
  border: none;
  border-radius: var(--radius-sm);
  background: transparent;
  color: var(--color-text-muted);
  cursor: pointer;
}

.ctx-close:hover { color: var(--color-text-primary); background: var(--color-bg-hover); }

.ctx-body {
  flex: 1;
  overflow-y: auto;
  padding: var(--space-4);
}

.ctx-hint {
  margin: 0;
  padding: var(--space-4) 0;
  font-size: var(--text-sm);
  color: var(--color-text-muted);
}

.ctx-hint.is-bad { color: var(--color-danger-ink); }

.ctx-load-fail {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--space-3);
}
.ctx-retry {
  flex-shrink: 0;
  padding: 2px 10px;
  border: 1px solid var(--color-danger);
  border-radius: var(--radius-sm);
  background: transparent;
  color: var(--color-danger-ink);
  font-size: var(--text-xs);
  cursor: pointer;
}
.ctx-retry:hover {
  background: var(--color-danger);
  color: var(--color-bg-primary);
}

.ctx-meter-top {
  display: flex;
  align-items: baseline;
  justify-content: space-between;
  gap: var(--space-3);
  margin-bottom: var(--space-2);
}

/* 大百分比：这个框的第一信息量就是「还剩多少」，给它最大的字号；
   右侧的已用/总量退为辅助行。 */
.ctx-meter-pct {
  font-size: var(--text-2xl, 28px);
  font-weight: 600;
  font-variant-numeric: tabular-nums;
  letter-spacing: -0.02em;
}

.ctx-meter-used {
  font-size: var(--text-sm);
  color: var(--color-text-secondary);
  font-variant-numeric: tabular-nums;
}

.ctx-meter-used.is-warn, .ctx-meter-pct.is-warn { color: var(--color-warning-ink); }
.ctx-meter-used.is-danger, .ctx-meter-pct.is-danger { color: var(--color-danger-ink); }
.ctx-meter-pct.is-ok { color: var(--color-text-primary); }

.ctx-bar {
  height: 8px;
  border-radius: var(--radius-full);
  background: var(--color-bg-secondary);
  overflow: hidden;
}

.ctx-bar-fill {
  height: 100%;
  border-radius: var(--radius-full);
  background: var(--color-accent);
  transition: width var(--transition-base);
}

.ctx-bar-fill.is-warn { background: var(--color-warning); }
.ctx-bar-fill.is-danger { background: var(--color-danger); }

.ctx-rows {
  margin: var(--space-4) 0 0;
  padding: 0;
}

.ctx-row {
  display: flex;
  align-items: baseline;
  justify-content: space-between;
  gap: var(--space-3);
  padding: var(--space-2) 0;
  border-bottom: 1px solid var(--color-border-light);
  font-size: var(--text-sm);
}

.ctx-row dt { color: var(--color-text-muted); min-width: 0; }
.ctx-row dd {
  margin: 0;
  color: var(--color-text-primary);
  font-variant-numeric: tabular-nums;
  flex-shrink: 0;
  display: flex;
  align-items: baseline;
  gap: var(--space-2);
}

/* 分项行右侧两列：占比在前（用户比的是比例），token 数在后（要核对时才看）。 */
.ctx-row-pct {
  color: var(--color-text-secondary);
  min-width: 5.2em;
  text-align: right;
}

.ctx-row-val {
  color: var(--color-text-muted);
  min-width: 4.5em;
  text-align: right;
}

/* 会话级窗口覆盖：一行「标签 + 选择器」，与截图底部那行同构。 */
.ctx-size {
  margin-top: var(--space-4);
  padding-top: var(--space-3);
  border-top: 1px solid var(--color-border-light);
}

.ctx-size-top {
  display: flex;
  align-items: baseline;
  justify-content: space-between;
  gap: var(--space-3);
}

.ctx-size-label {
  font-size: var(--text-sm);
  color: var(--color-text-muted);
}

/* 当前生效值：跟随时追加「· 默认」，让「300K 但其实是默认」和
   「我自己拖到 300K」在视觉上分得开。 */
.ctx-size-value {
  font-size: var(--text-sm);
  color: var(--color-text-primary);
  font-variant-numeric: tabular-nums;
}

.ctx-size-value em {
  font-style: normal;
  color: var(--color-text-muted);
}

/* 原生 range 各浏览器默认样式差异太大。这里让 input 自身留出滑块的高度，
   轨道单独画——直接给 input 设轨道高度会把 1em 的滑块裁掉一半。 */
.ctx-size-range {
  -webkit-appearance: none;
  appearance: none;
  display: block;
  width: 100%;
  height: 1em;
  margin: var(--space-3) 0 var(--space-1);
  background: transparent;
  cursor: pointer;
}

.ctx-size-range::-webkit-slider-runnable-track {
  height: 0.3em;
  border-radius: var(--radius-full);
  background: var(--color-bg-tertiary);
}

.ctx-size-range::-moz-range-track {
  height: 0.3em;
  border-radius: var(--radius-full);
  background: var(--color-bg-tertiary);
}

.ctx-size-range::-webkit-slider-thumb {
  -webkit-appearance: none;
  appearance: none;
  width: 1em;
  height: 1em;
  /* WebKit 的滑块与轨道顶端对齐，要自己往下推半个高度差。 */
  margin-top: -0.35em;
  border: none;
  border-radius: var(--radius-full);
  background: var(--color-text-primary);
  cursor: grab;
}

.ctx-size-range::-moz-range-thumb {
  width: 1em;
  height: 1em;
  border: none;
  border-radius: var(--radius-full);
  background: var(--color-text-primary);
  cursor: grab;
}

.ctx-size-range:disabled {
  cursor: default;
  opacity: var(--opacity-disabled-soft);
}

/* 两端刻度 + 中间的「恢复默认」：只在拖离默认后出现，
   位置放在刻度行中间，不额外占一行高度。 */
.ctx-size-scale {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--space-3);
  font-size: var(--text-xs);
  color: var(--color-text-muted);
  font-variant-numeric: tabular-nums;
}

.ctx-size-reset {
  padding: 0;
  border: none;
  background: none;
  color: var(--color-accent);
  font-size: var(--text-xs);
  cursor: pointer;
}

.ctx-size-reset:hover { text-decoration: underline; }

/* 手填窗口：滑块只覆盖 300K–1M 常见档位，小窗口/超大局走这里。 */
.ctx-size-custom {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  margin-top: var(--space-3);
}

.ctx-size-input {
  width: 76px;
  height: 28px;
  box-sizing: border-box;
  padding: 0 var(--space-2);
  border: 1px solid var(--color-border);
  border-radius: var(--radius-sm);
  background: var(--color-bg-tertiary);
  color: var(--color-text-primary);
  font-size: var(--text-sm);
  font-family: inherit;
  font-variant-numeric: tabular-nums;
  outline: none;
}

.ctx-size-input:focus { border-color: var(--color-border-focus-soft); }
.ctx-size-input::placeholder { color: var(--color-text-disabled); }

.ctx-size-unit {
  font-size: var(--text-xs);
  color: var(--color-text-muted);
}

.ctx-size-apply {
  margin-left: auto;
  height: 28px;
  padding: 0 var(--space-3);
  border: 1px solid var(--color-border);
  border-radius: var(--radius-sm);
  background: transparent;
  color: var(--color-text-secondary);
  font-size: var(--text-xs);
  cursor: pointer;
}

.ctx-size-apply:hover:not(:disabled) {
  border-color: var(--color-accent);
  color: var(--color-accent-ink);
}

.ctx-size-apply:disabled {
  cursor: default;
  opacity: var(--opacity-disabled-soft);
}

/* 未知模型提示：说明「按默认猜测保守运行」与观测下界，可一键放宽。 */
.ctx-guess {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  margin: var(--space-2) 0 0;
  font-size: var(--text-xs);
  line-height: 1.5;
  color: var(--color-warning-ink);
}

.ctx-guess .ctx-size-apply { flex-shrink: 0; }

.ctx-meta { margin-top: var(--space-4); }

.ctx-meta-line {
  display: flex;
  align-items: baseline;
  justify-content: space-between;
  gap: var(--space-3);
  padding: var(--space-1) 0;
  font-size: var(--text-caption);
  color: var(--color-text-caption);
}

.ctx-meta-line strong {
  font-weight: 500;
  color: var(--color-text-secondary);
  font-variant-numeric: tabular-nums;
  text-align: right;
  word-break: break-word;
}

.ctx-warn {
  margin: var(--space-2) 0 0;
  font-size: var(--text-xs);
  color: var(--color-warning-ink);
}

.ctx-compact {
  display: flex;
  flex-wrap: wrap;
  gap: var(--space-2);
  margin: var(--space-2) 0 0;
  font-size: var(--text-caption);
  color: var(--color-text-caption);
}

.ctx-compact strong {
  font-weight: 500;
  color: var(--color-text-secondary);
  font-variant-numeric: tabular-nums;
}

.ctx-note {
  margin: var(--space-3) 0 0;
  font-size: var(--text-caption);
  line-height: 1.6;
  color: var(--color-text-caption);
}

.ctx-foot {
  display: flex;
  justify-content: flex-end;
  gap: var(--space-3);
  padding: var(--space-3) var(--space-4);
  border-top: 1px solid var(--color-border);
  flex-shrink: 0;
}
</style>
