<script setup lang="ts">
/**
 * 澄清确认卡（clarify 工具产生）。
 *
 * 形态对齐宿主的多选提问卡：一次显示一题（多题时右上角 ‹ 1/3 › 翻页），
 * 选项是整行勾选框 + 灰色说明；「其他补充…」与「本题不回答」排在末尾。
 * 底部左侧显示「已回答 N/总题数」，未答完时右侧是「下一题」，全部答完才换成
 * 圆形发送按钮。提交后答案经父组件交回后端挂起的那一轮，模型按确认的方向继续。
 *
 * 渲染数据全部来自工具调用的 args（后端 clarify 工具校验过），落库后
 * tool_calls 里仍带着它，刷新/重启后卡片照常显示。已答状态由父组件给
 * （本条消息之后有没有 user 消息），answered 时整卡禁用、显示回执。
 */
import { computed, nextTick, reactive } from 'vue'
import { useI18n } from 'vue-i18n'
import { ArrowUp, Check, ChevronLeft, ChevronRight, Minus, Plus, X } from '@lucide/vue'
import type { AIToolCall } from '../types/ai'

const props = defineProps<{
  /** 本条消息里的 clarify 调用（可能一次回答里有多张卡，逐卡渲染） */
  calls: AIToolCall[]
  /** 本条消息之后是否已有用户回复（旧会话的兜底：那时答案是一条新的 user 消息） */
  answered: boolean
}>()

const emit = defineEmits<{
  /** 回答：id 用来找那张卡持有的 clarifyKey，后端据此唤醒挂起的那一轮 */
  (e: 'answer', id: string, text: string): void
  /** 跳过这张卡；timedOut=true 表示是自动超时而不是用户主动点 */
  (e: 'skip', id: string, timedOut: boolean): void
}>()

const { t } = useI18n()

interface ClarifyOpt { label: string; desc: string }
interface ClarifyQ { question: string; multi: boolean; options: ClarifyOpt[] }
interface ClarifyData { intro: string; questions: ClarifyQ[] }

// 推荐标记：模型按约定在选项文字末尾加「（推荐）」（全/半角括号、中英文都收；
// 没匹配上就当普通文字显示，宁可多一个后缀也不能把选项吞掉）。渲染时剥成
// 小徽标，回传仍用原始串——模型认得自己写的标记。
const recSuffixRe = /\s*[（(]\s*(?:推荐|Recommended)\s*[)）]\s*$/i

function isRec(label: string): boolean {
  return recSuffixRe.test(label)
}
function baseLabel(label: string): string {
  return label.replace(recSuffixRe, '')
}

/** 选项两种形状都收：纯字符串（旧写法）与 {label, description} 对象 */
function parseOption(o: unknown): ClarifyOpt | null {
  if (typeof o === 'string') {
    const label = o.trim()
    return label ? { label, desc: '' } : null
  }
  if (o && typeof o === 'object') {
    const rec = o as Record<string, unknown>
    const label = String(rec.label ?? '').trim()
    if (!label) return null
    return { label, desc: String(rec.description ?? '').trim() }
  }
  return null
}

/** args 是模型写的 JSON，坏数据不能把整条消息拖崩：解析失败就跳过这张卡 */
function parseArgs(tc: AIToolCall): ClarifyData | null {
  if (!tc.args) return null
  try {
    const raw = JSON.parse(tc.args) as { intro?: unknown; questions?: unknown }
    const list = Array.isArray(raw.questions) ? raw.questions : []
    const questions: ClarifyQ[] = []
    for (const q of list) {
      if (!q || typeof q !== 'object') continue
      const qd = q as { question?: unknown; options?: unknown; multi?: unknown }
      const question = String(qd.question || '').trim()
      if (!question) continue
      const rawOpts = Array.isArray(qd.options) ? qd.options : []
      const options = rawOpts
        .map((o: unknown) => parseOption(o))
        .filter((o: ClarifyOpt | null): o is ClarifyOpt => o !== null)
        .slice(0, 4)
      questions.push({
        question,
        multi: qd.multi === true || qd.multi === 'true',
        // 只剩一个选项没有选择的意义，等同于自由回答
        options: options.length >= 2 ? options : [],
      })
    }
    if (!questions.length) return null
    return { intro: String(raw.intro || '').trim(), questions }
  } catch {
    return null
  }
}

const cards = computed(() =>
  props.calls
    .map((tc) => ({ tc, data: parseArgs(tc) }))
    .filter((c): c is { tc: AIToolCall; data: ClarifyData } => c.data !== null),
)

/** 每张卡自己的选择状态：key 用调用 id，互不串扰 */
interface PickState {
  /** 已勾选的选项文字（多选题会有多个；单选最多一个） */
  sel: Record<number, string[]>
  /** 「其他补充」的输入内容 */
  other: Record<number, string>
  /** 「其他补充」是否已展开成输入框 */
  open: Record<number, boolean>
  /** 明确选了「本题不回答」的题号：算作答，但不进入回传给模型的文本 */
  skipped: Record<number, boolean>
}

const states = reactive(new Map<string, PickState>())
/** 每张卡当前看到第几题（多题分页） */
const pages = reactive(new Map<string, number>())
/** 输入框元素表：展开「其他」后要自动聚焦 */
const inputEls = new Map<string, HTMLInputElement>()

function stateOf(id: string): PickState {
  return states.get(id) || { sel: {}, other: {}, open: {}, skipped: {} }
}

/** 整体换一份状态再 set：reactive Map 里塞新对象，模板依赖才会重算 */
function patch(id: string, fn: (st: PickState) => void) {
  const cur = stateOf(id)
  const next: PickState = {
    sel: { ...cur.sel }, other: { ...cur.other }, open: { ...cur.open }, skipped: { ...cur.skipped },
  }
  fn(next)
  states.set(id, next)
}

function pageOf(id: string): number {
  return pages.get(id) ?? 0
}

function qIndexOf(id: string, data: ClarifyData): number {
  return Math.min(Math.max(pageOf(id), 0), Math.max(data.questions.length - 1, 0))
}

function curQ(id: string, data: ClarifyData): ClarifyQ {
  return data.questions[qIndexOf(id, data)]
}

function goPage(id: string, delta: number, total: number) {
  pages.set(id, Math.min(Math.max(pageOf(id) + delta, 0), Math.max(total - 1, 0)))
}

function selectedOf(id: string, qi: number): string[] {
  return stateOf(id).sel[qi] || []
}
function isOn(id: string, qi: number, label: string): boolean {
  return selectedOf(id, qi).includes(label)
}

function toggle(id: string, qi: number, label: string, multi: boolean) {
  patch(id, (st) => {
    const cur = st.sel[qi] || []
    st.skipped[qi] = false // 勾选项与「本题不回答」互斥
    if (multi) {
      st.sel[qi] = cur.includes(label) ? cur.filter((x) => x !== label) : [...cur, label]
      return
    }
    // 单选：再点一次取消；选中选项时收起并清掉「其他补充」，两者互斥
    st.sel[qi] = cur.includes(label) ? [] : [label]
    if (st.sel[qi].length) {
      st.other[qi] = ''
      st.open[qi] = false
    }
  })
}

function otherOf(id: string, qi: number): string {
  return stateOf(id).other[qi] ?? ''
}
function otherOpen(id: string, qi: number): boolean {
  return !!stateOf(id).open[qi]
}

function setOther(id: string, qi: number, v: string, multi: boolean) {
  patch(id, (st) => {
    st.other[qi] = v
    // 自由输入与「本题不回答」互斥；单选时还和选项互斥
    if (v.trim()) {
      st.skipped[qi] = false
      if (!multi) st.sel[qi] = []
    }
  })
}

function isSkipped(id: string, qi: number): boolean {
  return !!stateOf(id).skipped[qi]
}

/** 「本题不回答」：清掉这一题的已有选择，让它可以单独跳过而不卡住发送 */
function toggleSkip(id: string, qi: number) {
  patch(id, (st) => {
    const on = !st.skipped[qi]
    st.skipped[qi] = on
    if (on) {
      st.sel[qi] = []
      st.other[qi] = ''
      st.open[qi] = false
    }
  })
}

function bindInput(key: string, el: unknown) {
  if (el instanceof HTMLInputElement) inputEls.set(key, el)
  else inputEls.delete(key)
}

async function openOther(id: string, qi: number) {
  patch(id, (st) => {
    st.open[qi] = true
  })
  await nextTick()
  inputEls.get(`${id}:${qi}`)?.focus()
}

/** 单题是否已作答：选项 / 自由输入 / 明确「本题不回答」三者任一即可 */
function answeredOf(id: string, qi: number): boolean {
  const st = stateOf(id)
  return !!st.skipped[qi] || (st.sel[qi] || []).length > 0 || !!(st.other[qi] || '').trim()
}

/** 已作答的题数（不是选项个数）：发送在前所有题都答完才放行 */
function answeredCountOf(id: string, data: ClarifyData): number {
  return data.questions.reduce((n, _, i) => n + (answeredOf(id, i) ? 1 : 0), 0)
}

function allAnswered(id: string, data: ClarifyData): boolean {
  return answeredCountOf(id, data) === data.questions.length
}

/** 下一题：从当前页往后找第一道未作答的题（到末尾就绕回前面的） */
function nextQuestion(id: string, data: ClarifyData) {
  const total = data.questions.length
  const from = qIndexOf(id, data)
  for (let step = 1; step <= total; step++) {
    const j = (from + step) % total
    if (!answeredOf(id, j)) {
      pages.set(id, j)
      return
    }
  }
}

/** 回车键：未答完时只翻页，全部答完才发送 */
function advanceOrSend(tc: AIToolCall, data: ClarifyData) {
  if (isDone(tc)) return
  if (allAnswered(tc.id, data)) send(tc, data)
  else if (answeredOf(tc.id, qIndexOf(tc.id, data))) nextQuestion(tc.id, data)
}

/** 组装回传文本：跳过（含「本题不回答」）的题不写进去，模型只看到用户真正选的 */
function compose(data: ClarifyData, st: PickState): string {
  const lines: string[] = []
  data.questions.forEach((q, i) => {
    if (st.skipped[i]) return
    const ans = [...(st.sel[i] || [])]
    const other = (st.other[i] || '').trim()
    if (other) ans.push(other)
    if (ans.length) lines.push(`${i + 1}. ${q.question} → ${ans.join('、')}`)
  })
  return lines.join('\n')
}

function isDone(tc: AIToolCall): boolean {
  return (
    props.answered ||
    !!tc.clarifyAnswered ||
    !!tc.clarifySkipped ||
    !!tc.clarifyTimedOut ||
    skippedIds.has(tc.id)
  )
}

function tagOf(tc: AIToolCall): string {
  if (tc.clarifyTimedOut) return t('aiClarifyTimeout')
  if (tc.clarifyAnswered || (props.answered && !tc.clarifySkipped)) return t('aiClarifyAnswered')
  return t('aiClarifySkipped')
}

function send(tc: AIToolCall, data: ClarifyData) {
  if (isDone(tc) || !allAnswered(tc.id, data)) return
  const text = compose(data, stateOf(tc.id))
  states.delete(tc.id)
  pages.delete(tc.id)
  // 全部题目都选了「本题不回答」：没有答案可交，走 skip 让模型自己定方向
  if (!text) {
    skip(tc, false)
    return
  }
  emit('answer', tc.id, text)
}

// 跳过：告诉后端「用户没答」，模型按自己判断的方向继续同一轮。
// 没有任何本地定时器——等待上限在宿主侧（ai_clarify.go 的 4 分钟），
// 超时后工具返回「用户没答」，卡片由 tool_result 收敛成终态。
const skippedIds = reactive(new Set<string>())
function skip(tc: AIToolCall, timedOut: boolean) {
  if (isDone(tc)) return
  skippedIds.add(tc.id)
  emit('skip', tc.id, timedOut)
}

/** 模板用的视图：当前题、已选数、是否终态一次取齐，模板里不再重复算 */
const views = computed(() =>
  cards.value.map((c) => {
    const idx = qIndexOf(c.tc.id, c.data)
    return {
      tc: c.tc,
      data: c.data,
      idx,
      q: c.data.questions[idx],
      page: pageOf(c.tc.id),
      total: c.data.questions.length,
      answeredCount: answeredCountOf(c.tc.id, c.data),
      allDone: allAnswered(c.tc.id, c.data),
      curAnswered: answeredOf(c.tc.id, idx),
      done: isDone(c.tc),
    }
  }),
)
</script>

<template>
  <template v-for="v in views" :key="v.tc.id">
    <div class="qc" :class="{ 'is-done': v.done }">
      <div v-if="v.data.intro" class="qc-intro">{{ v.data.intro }}</div>

      <div class="qc-head">
        <div class="qc-question">{{ v.q.question }}</div>
        <div class="qc-nav">
          <template v-if="v.total > 1">
            <button
              type="button"
              class="qc-iconbtn"
              :disabled="v.page <= 0"
              @click="goPage(v.tc.id, -1, v.total)"
            ><ChevronLeft :size="13" /></button>
            <span class="qc-pager">{{ v.page + 1 }}/{{ v.total }}</span>
            <button
              type="button"
              class="qc-iconbtn"
              :disabled="v.page >= v.total - 1"
              @click="goPage(v.tc.id, 1, v.total)"
            ><ChevronRight :size="13" /></button>
          </template>
          <span v-if="v.done" class="qc-tag">{{ tagOf(v.tc) }}</span>
          <button
            v-else
            type="button"
            class="qc-iconbtn qc-close"
            :title="t('aiClarifySkipHint')"
            @click="skip(v.tc, false)"
          ><X :size="14" /></button>
        </div>
      </div>

      <div class="qc-opts">
        <button
          v-for="opt in v.q.options"
          :key="opt.label"
          type="button"
          class="qc-opt"
          :class="{ 'is-on': isOn(v.tc.id, v.idx, opt.label) }"
          :disabled="v.done"
          @click="toggle(v.tc.id, v.idx, opt.label, v.q.multi)"
        >
          <span class="qc-box">
            <Check v-if="isOn(v.tc.id, v.idx, opt.label)" :size="10" :stroke-width="3.2" />
          </span>
          <span class="qc-line">
            <span class="qc-label">{{ baseLabel(opt.label) }}</span>
            <span v-if="isRec(opt.label)" class="qc-rec">{{ t('aiClarifyRecommended') }}</span>
            <span v-if="opt.desc" class="qc-desc">{{ opt.desc }}</span>
          </span>
        </button>

        <template v-if="v.q.options.length">
          <button
            v-if="!otherOpen(v.tc.id, v.idx)"
            type="button"
            class="qc-opt qc-other"
            :disabled="v.done"
            @click="openOther(v.tc.id, v.idx)"
          >
            <span class="qc-box qc-box-plus"><Plus :size="11" /></span>
            <span class="qc-line"><span class="qc-label qc-dim">{{ t('aiClarifyOther') }}</span></span>
          </button>
          <div v-else class="qc-input-wrap">
            <input
              :ref="(el) => bindInput(`${v.tc.id}:${v.idx}`, el)"
              class="qc-input"
              :placeholder="t('aiClarifyPh')"
              :value="otherOf(v.tc.id, v.idx)"
              :disabled="v.done"
              @input="setOther(v.tc.id, v.idx, ($event.target as HTMLInputElement).value, v.q.multi)"
              @keydown.enter.prevent="advanceOrSend(v.tc, v.data)"
            />
          </div>
        </template>
        <div v-else class="qc-input-wrap">
          <input
            :ref="(el) => bindInput(`${v.tc.id}:${v.idx}`, el)"
            class="qc-input"
            :placeholder="t('aiClarifyPh')"
            :value="otherOf(v.tc.id, v.idx)"
            :disabled="v.done"
            @input="setOther(v.tc.id, v.idx, ($event.target as HTMLInputElement).value, v.q.multi)"
            @keydown.enter.prevent="advanceOrSend(v.tc, v.data)"
          />
        </div>

        <!-- 明确跳过单题：不想选任何选项时也能往下走，且这题不会写进回传文本 -->
        <button
          type="button"
          class="qc-opt qc-skip-q"
          :class="{ 'is-on': isSkipped(v.tc.id, v.idx) }"
          :disabled="v.done"
          @click="toggleSkip(v.tc.id, v.idx)"
        >
          <span class="qc-box">
            <Minus v-if="isSkipped(v.tc.id, v.idx)" :size="10" :stroke-width="3" />
          </span>
          <span class="qc-line"><span class="qc-label qc-dim">{{ t('aiClarifySkipQuestion') }}</span></span>
        </button>
      </div>

      <div v-if="!v.done" class="qc-foot">
        <span class="qc-count" :class="{ 'is-empty': v.answeredCount === 0 }">
          {{ t('aiClarifyAnsweredCount', { n: v.answeredCount, total: v.total }) }}
        </span>
        <!-- 每题都要有落点：没答完时只翻下一题，所有题答完才换成发送 -->
        <button
          v-if="!v.allDone"
          type="button"
          class="qc-next"
          :disabled="!v.curAnswered"
          :title="t('aiClarifyNextHint')"
          @click="nextQuestion(v.tc.id, v.data)"
        >{{ t('aiClarifyNext') }}<ChevronRight :size="13" /></button>
        <button
          v-else
          type="button"
          class="qc-submit"
          :title="t('aiClarifySend')"
          @click="send(v.tc, v.data)"
        ><ArrowUp :size="14" :stroke-width="2.6" /></button>
      </div>
    </div>
  </template>
</template>

<style scoped>
/* 浮层用 popover-bg：它比卡片层亮一级（面层三级），在输入框上方浮起才对。 */
.qc {
  width: 100%;
  padding: var(--space-4) var(--space-4) var(--space-3);
  border: 1px solid var(--color-border);
  border-radius: var(--radius-lg);
  background: var(--color-popover-bg);
  box-shadow: var(--shadow-md);
  font-size: var(--text-sm);
  color: var(--color-text-primary);
}
.qc.is-done { box-shadow: none; opacity: var(--opacity-disabled-soft); }

.qc-intro {
  margin-bottom: var(--space-3);
  font-size: var(--text-caption);
  color: var(--color-text-secondary);
}

.qc-head { display: flex; align-items: flex-start; gap: var(--space-4); }
.qc-question {
  flex: 1; min-width: 0;
  font-size: var(--text-md); font-weight: 600; line-height: 1.5;
  color: var(--color-text-primary);
}
.qc-nav {
  flex-shrink: 0; display: flex; align-items: center; gap: var(--space-1);
  margin-top: -1px;
}
.qc-iconbtn {
  display: inline-flex; align-items: center; justify-content: center;
  width: 22px; height: 22px; padding: 0;
  border: 0; border-radius: var(--radius-sm);
  background: transparent; color: var(--color-text-secondary);
  cursor: pointer;
}
.qc-iconbtn:hover:not(:disabled) { background: var(--color-bg-hover); color: var(--color-text-primary); }
.qc-iconbtn:disabled { color: var(--color-text-disabled); cursor: default; }
.qc-close { color: var(--color-text-muted); }
.qc-pager {
  padding: 0 2px;
  font-size: var(--text-caption); color: var(--color-text-muted);
  font-variant-numeric: tabular-nums;
}
.qc-tag {
  padding: 1px 6px; border-radius: var(--radius-full);
  background: var(--color-bg-tertiary); color: var(--color-text-caption);
  font-size: var(--text-caption); white-space: nowrap;
}

.qc-opts { display: flex; flex-direction: column; gap: 2px; margin-top: var(--space-3); }
.qc-opt {
  display: flex; align-items: flex-start; gap: var(--space-4);
  width: 100%; margin: 0; padding: 7px var(--space-3);
  border: 0; border-radius: var(--radius-sm);
  background: transparent; color: var(--color-text-primary);
  font-size: var(--text-sm); line-height: 1.45; text-align: left;
  cursor: pointer;
  transition: background var(--transition-fast);
}
.qc-opt:hover:not(:disabled) { background: var(--color-bg-hover); }
.qc-opt.is-on { background: var(--color-accent-bg); }
.qc-opt.is-on:hover { background: var(--color-accent-bg); }
.qc-opt:disabled { cursor: default; }

.qc-box {
  flex-shrink: 0; display: inline-flex; align-items: center; justify-content: center;
  width: 16px; height: 16px; margin-top: 1px;
  border: 1.5px solid var(--color-border-light); border-radius: var(--radius-xs);
  background: transparent; color: transparent;
  transition: background var(--transition-fast), border-color var(--transition-fast);
}
.qc-opt.is-on .qc-box {
  border-color: var(--color-accent-fill);
  background: var(--color-accent-fill);
  color: var(--color-accent-text);
}
.qc-box-plus { border-style: dashed; color: var(--color-text-muted); }

.qc-line {
  flex: 1; min-width: 0;
  display: flex; align-items: baseline; flex-wrap: wrap; gap: var(--space-1) var(--space-3);
}
.qc-label { color: var(--color-text-primary); }
.qc-dim { color: var(--color-text-muted); }
/* 推荐徽标：AI 自己标注的倾向方案，视觉上是「这个可以闭眼选」的提示 */
.qc-rec {
  padding: 0 5px; border-radius: var(--radius-full);
  border: 1px solid var(--color-accent-border);
  background: var(--color-accent-bg);
  color: var(--color-accent-light);
  font-size: var(--text-2xs); font-style: normal; font-weight: 600;
}
.qc-desc {
  flex: 1 1 auto; min-width: 0;
  font-size: var(--text-caption); color: var(--color-text-muted);
}

.qc-input-wrap { padding: 2px var(--space-3) 2px; }
.qc-input {
  box-sizing: border-box; width: 100%;
  padding: 6px var(--space-4);
  border: 1px solid var(--color-border-light); border-radius: var(--radius-sm);
  background: var(--color-bg-secondary); color: var(--color-text-primary);
  font-size: var(--text-sm);
}
.qc-input:focus { outline: none; border-color: var(--color-border-focus); }

.qc-foot {
  display: flex; align-items: center; justify-content: space-between;
  gap: var(--space-4);
  margin-top: var(--space-4); padding: 0 2px;
}
.qc-count { font-size: var(--text-caption); color: var(--color-text-secondary); }
.qc-count.is-empty { color: var(--color-text-muted); }
.qc-submit {
  flex-shrink: 0;
  display: inline-flex; align-items: center; justify-content: center;
  width: 28px; height: 28px; padding: 0;
  border: 0; border-radius: var(--radius-full);
  background: var(--color-accent-fill); color: var(--color-accent-text);
  cursor: pointer;
  transition: background var(--transition-fast);
}
.qc-submit:hover:not(:disabled) { background: var(--color-accent-fill-hover); }
.qc-submit:disabled {
  background: var(--color-bg-active); color: var(--color-text-disabled);
  cursor: default;
}
/* 「下一题」：和发送键同高但更轻，明确它是导航而不是提交。
   当前题没作答时禁用——逼着每题都有落点（选项 / 补充 / 本题不回答）。 */
.qc-next {
  flex-shrink: 0;
  display: inline-flex; align-items: center; justify-content: center; gap: 4px;
  height: 28px; padding: 0 11px;
  border: 1px solid var(--color-accent-border); border-radius: var(--radius-sm);
  background: var(--color-accent-bg); color: var(--color-accent-ink);
  font-family: inherit; font-size: var(--text-xs); cursor: pointer;
  transition: background var(--transition-fast), border-color var(--transition-fast);
}
.qc-next:hover:not(:disabled) { background: var(--color-accent-fill-hover); border-color: var(--color-accent-fill-hover); color: var(--color-accent-text); }
.qc-next:disabled { background: var(--color-bg-tertiary); border-color: var(--color-border); color: var(--color-text-disabled); cursor: default; }
/* 「本题不回答」和上面的选项留一点呼吸，避免被误读成第 N+1 个候选项 */
.qc-skip-q { margin-top: var(--space-2); }
</style>
