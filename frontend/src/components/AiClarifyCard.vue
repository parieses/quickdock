<script setup lang="ts">
/**
 * 澄清确认卡（clarify 工具产生）。
 *
 * AI 方向不确定时不瞎猜：把关键分叉列成问题，这里渲染成带选项 chip 与
 * 补充输入框的卡片。用户点选/输入后点「回答并发送」，答案文本经父组件
 * 作为新的 user 消息发回对话——与普通追问同一条链路，模型按确认的方向继续。
 *
 * 渲染数据全部来自工具调用的 args（后端 clarify 工具校验过），落库后
 * tool_calls 里仍带着它，刷新/重启后卡片照常显示。已答状态由父组件给
 * （本条消息之后有没有 user 消息）， answered 时整卡禁用、显示回执。
 */
import { computed, onBeforeUnmount, reactive, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { HelpCircle, Send } from '@lucide/vue'
import type { AIToolCall } from '../types/ai'

const props = defineProps<{
  /** 本条消息里的 clarify 调用（可能一次回答里有多张卡，逐卡渲染） */
  calls: AIToolCall[]
  /** 本条消息之后是否已有用户回复（有 = 已回答过，禁用整卡） */
  answered: boolean
  /** 流式卡才有超时：历史卡早已落地，不该在打开旧会话时又跳一次「超时」 */
  live?: boolean
}>()

const emit = defineEmits<{
  (e: 'answer', text: string): void
  /** 跳过这张卡；timedOut=true 表示是自动超时而不是用户主动点 */
  (e: 'skip', id: string, timedOut: boolean): void
}>()

const { t } = useI18n()

interface ClarifyQ { question: string; options: string[] }
interface ClarifyData { intro: string; questions: ClarifyQ[] }

// 推荐标记：模型按约定在选项文字末尾加「（推荐）」（全/半角括号、中英文都收；
// 没匹配上就当普通文字显示，宁可多一个后缀也不能把选项吞掉）。
const recSuffixRe = /\s*[（(]\s*(?:推荐|Recommended)\s*[)）]\s*$/i

/** 是否带推荐标记（渲染成徽标；选中/回传仍用原始串，模型认得自己的标记） */
function recOf(opt: string): boolean {
  return recSuffixRe.test(opt)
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
      const question = String((q as any).question || '').trim()
      if (!question) continue
      const opts = Array.isArray((q as any).options)
        ? (q as any).options.map((o: unknown) => String(o ?? '').trim()).filter(Boolean)
        : []
      questions.push({ question, options: opts })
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
    .filter((c) => c.data !== null),
)

/** 每张卡自己的选择状态：key 用调用 id，互不串扰 */
const picks = reactive(new Map<string, Record<number, string>>())
const notes = reactive(new Map<string, string>())

function pickOf(id: string, qi: number): string {
  return picks.get(id)?.[qi] ?? ''
}
function choose(id: string, qi: number, opt: string) {
  if (props.answered || skippedIds.has(id)) return
  picks.set(id, { ...(picks.get(id) || {}), [qi]: opt })
}
function noteOf(id: string): string {
  return notes.get(id) ?? ''
}
function setNote(id: string, v: string) {
  notes.set(id, v)
}

/** 组装回传文本：和普通追问一样的 user 消息，模型拿到的是自然语言 */
function compose(data: ClarifyQ[], picksOf: Record<number, string>, note: string): string {
  const lines: string[] = []
  data.forEach((q, i) => {
    const a = picksOf[i]
    if (a) lines.push(`${i + 1}. ${q.question} → ${a}`)
  })
  if (note.trim()) lines.push(`补充：${note.trim()}`)
  return lines.join('\n')
}

function hasAnswer(id: string, data: ClarifyQ[]): boolean {
  const p = picks.get(id) || {}
  return data.some((_, i) => !!p[i]) || !!noteOf(id).trim()
}

function isDone(tc: AIToolCall): boolean {
  return props.answered || !!tc.clarifySkipped || !!tc.clarifyTimedOut || skippedIds.has(tc.id)
}

function send(tc: AIToolCall, data: ClarifyQ[]) {
  if (isDone(tc) || !hasAnswer(tc.id, data)) return
  const text = compose(data, picks.get(tc.id) || {}, noteOf(tc.id))
  picks.delete(tc.id)
  notes.delete(tc.id)
  emit('answer', text)
}

// 跳过：澄清不占后端等待槽（工具立即返回），所以「跳过」只是把卡置终态，
// 不会自动发消息替模型往下走——那会变成用户没说过的回答。
const skippedIds = reactive(new Set<string>())
function skip(tc: AIToolCall, timedOut: boolean) {
  if (isDone(tc)) return
  skippedIds.add(tc.id)
  emit('skip', tc.id, timedOut)
}

// 流式卡 60 秒未回答自动跳过：用户离开后卡片不该永远停在「等你选」。
// 后端没有 clarify 计时器（工具早已返回），所以这 purely 是 UI 侧终态。
const clarifyTimeoutMs = 60_000
const timers = new Map<string, number>()
watch(
  () => props.calls.map((c) => `${c.id}:${props.live ? 1 : 0}`).join('|'),
  () => {
    for (const [id, timer] of timers) {
      clearTimeout(timer)
      timers.delete(id)
    }
    if (!props.live) return
    for (const tc of props.calls) {
      if (isDone(tc) || timers.has(tc.id)) continue
      timers.set(tc.id, window.setTimeout(() => {
        timers.delete(tc.id)
        skip(tc, true)
      }, clarifyTimeoutMs))
    }
  },
  { immediate: true },
)
onBeforeUnmount(() => {
  for (const timer of timers.values()) clearTimeout(timer)
  timers.clear()
})
</script>

<template>
  <template v-for="c in cards" :key="c.tc.id">
    <div class="ai-clarify" :class="{ 'is-answered': isDone(c.tc) }">
      <div class="ai-clarify-head">
        <HelpCircle :size="13" class="ai-clarify-ico" />
        <span class="ai-clarify-title">{{ t('aiClarifyTitle') }}</span>
        <span v-if="isDone(c.tc)" class="ai-clarify-done">
          {{ c.tc.clarifyTimedOut ? t('aiClarifyTimeout') : t('aiClarifySkipped') }}
        </span>
        <button
          v-if="!isDone(c.tc)"
          type="button"
          class="ai-clarify-skip"
          :title="t('aiClarifySkipHint')"
          @click="skip(c.tc, false)"
        >{{ t('aiClarifySkip') }}</button>
      </div>
      <div v-if="c.data!.intro" class="ai-clarify-intro">{{ c.data!.intro }}</div>
      <div v-for="(q, qi) in c.data!.questions" :key="qi" class="ai-clarify-q">
        <div class="ai-clarify-qt">{{ qi + 1 }}. {{ q.question }}</div>
        <div v-if="q.options.length" class="ai-clarify-opts">
          <button
            v-for="opt in q.options"
            :key="opt"
            class="ai-clarify-opt"
            :class="{ 'is-pick': pickOf(c.tc.id, qi) === opt }"
            :disabled="isDone(c.tc)"
            @click="choose(c.tc.id, qi, opt)"
          >{{ opt.replace(recSuffixRe, '') }}<span v-if="recOf(opt)" class="ai-clarify-rec">{{ t('aiClarifyRecommended') }}</span></button>
        </div>
      </div>
      <div class="ai-clarify-input-row">
        <input
          class="ai-clarify-input"
          :placeholder="t('aiClarifyPh')"
          :value="noteOf(c.tc.id)"
          :disabled="isDone(c.tc)"
          @input="setNote(c.tc.id, ($event.target as HTMLInputElement).value)"
          @keydown.enter.prevent="send(c.tc, c.data!.questions)"
        />
        <button
          class="ai-clarify-send"
          :disabled="isDone(c.tc) || !hasAnswer(c.tc.id, c.data!.questions)"
          @click="send(c.tc, c.data!.questions)"
        >
          <Send :size="12" />
          <span>{{ t('aiClarifySend') }}</span>
        </button>
      </div>
    </div>
  </template>
</template>

<style scoped>
.ai-clarify {
  width: 100%;
  padding: var(--space-4) var(--space-5) 10px;
  border: 1px solid var(--card-border-color);
  border-left: 2px solid var(--color-accent);
  border-radius: var(--radius-md);
  background: var(--color-card-bg);
  font-size: var(--text-sm);
}
.ai-clarify.is-answered { opacity: var(--opacity-disabled-soft, 0.6); }
.ai-clarify-head { display: flex; align-items: center; gap: var(--space-4); color: var(--color-text-secondary); }
.ai-clarify-ico { flex-shrink: 0; color: var(--color-accent-text); }
.ai-clarify-title { font-weight: 600; color: var(--color-text-primary); }
.ai-clarify-done {
  margin-left: auto;
  padding: 0 5px; border-radius: var(--radius-sm);
  background: var(--color-bg-tertiary); color: var(--color-text-caption);
  font-size: var(--text-caption);
}
.ai-clarify-intro { margin-top: 6px; color: var(--color-text-secondary); }
.ai-clarify-q { margin-top: 9px; display: flex; flex-direction: column; gap: 6px; }
.ai-clarify-qt { color: var(--color-text-primary); }
.ai-clarify-opts { display: flex; flex-wrap: wrap; gap: 6px; }
.ai-clarify-opt {
  padding: 3px 12px; border-radius: 999px;
  border: 1px solid var(--color-border);
  background: transparent; color: var(--color-text-secondary);
  font-size: var(--text-sm); cursor: pointer;
  transition: border-color var(--transition-fast), background var(--transition-fast), color var(--transition-fast);
}
.ai-clarify-opt:hover:not(:disabled) { border-color: var(--color-accent); color: var(--color-accent); }
.ai-clarify-opt.is-pick {
  border-color: var(--color-accent);
  background: var(--color-accent);
  color: var(--color-accent-text);
  font-weight: 600;
}
.ai-clarify-opt:disabled { cursor: default; }
/* 推荐徽标：AI 自己标注的倾向方案，视觉上是「这个可以闭眼选」的提示 */
.ai-clarify-rec {
  margin-left: 5px;
  padding: 0 6px; border-radius: 999px;
  border: 1px solid var(--color-accent);
  color: var(--color-accent-text);
  background: var(--color-accent);
  font-size: var(--text-caption);
  font-weight: 600;
}
.ai-clarify-opt:not(.is-pick) .ai-clarify-rec {
  background: transparent;
  color: var(--color-accent);
}
.ai-clarify-input-row { display: flex; gap: 6px; margin-top: 10px; min-width: 0; }
.ai-clarify-input {
  flex: 1; min-width: 0;
  padding: 5px 10px; border-radius: var(--radius-md);
  border: 1px solid var(--color-border);
  background: var(--color-bg-secondary); color: var(--color-text-primary);
  font-size: var(--text-sm);
}
.ai-clarify-send {
  flex-shrink: 0; display: inline-flex; align-items: center; gap: 4px;
  padding: 5px 12px; border-radius: var(--radius-md);
  border: 1px solid var(--color-border);
  background: transparent; color: var(--color-text-secondary);
  font-size: var(--text-sm); cursor: pointer;
}
.ai-clarify-send:hover:not(:disabled) { border-color: var(--color-accent); color: var(--color-accent-text); }
.ai-clarify-send:disabled { opacity: var(--opacity-disabled, 0.45); cursor: default; }
</style>
