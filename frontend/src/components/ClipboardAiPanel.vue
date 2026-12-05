<script setup lang="ts">
/**
 * 剪贴板条目的「问 AI」面板。
 *
 * 场景：用户在剪贴板历史里看到一段文本（英文段落、一堆日志、一段 JSON），
 * 想问 AI 怎么处理。三个预置动作覆盖绝大多数诉求：
 * 翻译 / 摘要 / 格式化；也能自由提问。
 *
 * 形态是覆盖弹层而不是侧栏：剪贴板面板本身就可能是独立小浮窗
 * （480×540），塞一个 300px 侧栏会把列表挤没。弹层用满整个面板区，
 * 关闭后回到列表。
 *
 * 面板骨架与分段渲染复用通用组件 AiPanel.vue（与 SSH 场景共用），
 * 本文件只负责剪贴板特有的部分：动作按钮、上下文引用条、请求调用。
 */
import { aiActionLabelKey } from '../utils/aiActions'
import { computed, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { FileText, Sparkles } from '@lucide/vue'
import { askOverStream } from '../utils/aiAskStream'
import { copyToClipboard } from '../utils/clipboard'
import { getErrorMessage } from '../utils/error'
import { friendlyAiError } from '../utils/aiError'
import { logErr } from '../utils/logger'
import { useAIAvailability } from '../composables/useAIAvailability'
import { useAiStreamPreference } from '../composables/useAiStreamPreference'
import AiPanel, { type AiPanelResult } from './AiPanel.vue'

import { writeStored } from '../utils/storage'
const props = defineProps<{
  /** 待处理的剪贴板文本。 */
  text: string
}>()
const emit = defineEmits<{ close: [] }>()

const { t } = useI18n()

const busy = ref(false)
const errMsg = ref('')
const result = ref<AiPanelResult | null>(null)
/** 最近几轮的纯文本，用于多轮追问。 */
const history = ref<string[]>([])
/** 上次执行的动作，用于判断"这是追问还是新任务"。 */
const lastAction = ref('')

const panelRef = ref<InstanceType<typeof AiPanel> | null>(null)

/** 当前激活的 AI 档案：多 Key 时回答「这一问用的是哪个」。 */
const { profile: activeProfile, model: activeModel, check: checkAI } = useAIAvailability()

/** 回答方式：关掉「流式输出」就不再逐段渲染，等整段回来一次显示（传输仍是 SSE）。 */
const { streamEnabled } = useAiStreamPreference()

/**
 * 思考开关：关掉之后这一轮不让模型先写推理再回答，首字明显更快。
 *
 * 持久化在 localStorage 而不是跟着这条剪贴板记录：它表达的是「我平时在这个
 * 面板里想怎么问」，换一条记录又要重关一次只会让人以为开关没生效
 * （与流式偏好、SSH / 笔记面板同一个理由）。
 *
 * 默认开：档案里配了 thinking 就说明用户要更细的推理，面板不擅自降级。
 * 翻译/摘要这类直出动作嫌慢时再关掉。
 */
const THINKING_KEY = 'quickdock.ai.clipboard.thinking'
function readThinking(): boolean {
  if (typeof localStorage === 'undefined') return true
  try {
    // 只认显式的 '0'：首次使用（null）与存储损坏都按「开」处理。
    return localStorage.getItem(THINKING_KEY) !== '0'
  } catch {
    return true
  }
}
const thinking = ref(readThinking())
watch(thinking, (v) => {
  writeStored(THINKING_KEY, v ? '1' : '0')
})

/**
 * 流式增量与它所属的那一轮。
 *
 * 增量现在走本地 SSE（见 utils/aiAskStream.ts），不再经 Wails 事件全局广播，
 * 所以不必再按 streamId 过滤别人的内容；但换一轮时要作废上一轮迟到的回调，
 * 这里用 seq 对号。
 */
const liveText = ref('')
/** 思考增量：首字之前显示在「思考中」那一行。 */
const liveReason = ref('')
let askSeq = 0

onMounted(() => {
  void checkAI()
})

/** 三个预置动作。顺序按使用频率排：翻译最常用。 */
const actions = computed(() => [
  { key: 'translate', label: t(aiActionLabelKey('translate')), icon: Sparkles },
  { key: 'summarize', label: t(aiActionLabelKey('summarize')), icon: FileText },
  { key: 'format', label: t('clipboardAiFormat'), icon: FileText },
])

/** 待处理文本的预览：只给看前两行，别把整段再铺一遍占满弹层。 */
const textPreview = computed(() => {
  const lines = props.text.split('\n')
  return {
    lines: lines.length,
    head: lines.slice(0, 2).map((l) => (l.length > 46 ? l.slice(0, 46) + '…' : l)),
  }
})

/**
 * 执行一次问答。
 *
 * action 为空表示纯自由提问（question 来自输入框）；
 * 否则带上 action（translate / summarize / format）。
 *
 * 追问时会同时带上 action 与 question：后端会把两者组合成
 * 「动作指令 + 在此基础上再满足这一点」，模型才知道当前在做什么。
 */
async function run(action: string, question: string) {
  if (busy.value) return
  busy.value = true
  errMsg.value = ''
  // 新一轮开始：清掉上一轮的增量，并推进序号（上一轮迟到的回调因此对不上号）。
  liveText.value = ''
  liveReason.value = ''
  const seq = ++askSeq
  try {
    const r = await askOverStream<{
      answer: string
      segments: { type: string; text: string; commands: { text: string; risk: string; note: string }[] | null }[] | null
      model: string
      elapsedMs: number
    }>('clipboard', {
      text: props.text,
      action,
      question,
      history: history.value.slice(-6),
      disableThinking: !thinking.value,
    }, {
      // 关掉「流式输出」时只收不显示，等于回到一次性返回。
      onDelta: (s) => {
        if (seq === askSeq && streamEnabled.value) liveText.value += s
      },
      onReason: (s) => {
        if (seq === askSeq && streamEnabled.value) liveReason.value += s
      },
    })
    if (seq !== askSeq) return
    result.value = {
      answer: r.answer,
      commands: null,
      segments: r.segments,
      model: r.model,
      hasRisk: false,
      elapsedMs: r.elapsedMs,
    }
    history.value = [...history.value, question || action, `AI: ${r.answer}`].slice(-12)
    lastAction.value = action
    panelRef.value?.setQuestion('')
  } catch (e) {
    logErr('clipboard.ai.ask', e)
    errMsg.value = friendlyAiError(getErrorMessage(e), t)
  } finally {
    busy.value = false
  }
}

function askWithAction(action: string) {
  run(action, '')
}

/** 自由提问：输入框里的文字作为问题。 */
function askFree() {
  const q = panelRef.value?.getQuestion()?.trim()
  if (!q) return
  // 追问时带上次的动作：用户说"再短一点"时，模型得知道在处理什么。
  // 第一次提问（还没执行过任何动作）则不带 action，是纯粹的自由提问。
  run(lastAction.value, q)
}

async function copyResult(text: string) {
  if (await copyToClipboard(text)) {
    panelRef.value?.markCopied(text)
    return
  }
  errMsg.value = t('copyFailed')
}

function clearAll() {
  result.value = null
  history.value = []
  errMsg.value = ''
  lastAction.value = ''
  liveText.value = ''
  liveReason.value = ''
  // 作废正在跑的那一轮：清空后迟到的增量与结果都对不上号。
  askSeq++
  panelRef.value?.setQuestion('')
}
</script>

<template>
  <!--
    覆盖弹层：铺满整个剪贴板面板区。
    不用侧栏是因为这个面板可能只有 480px 宽，侧栏会把列表挤没。
  -->
  <div class="clip-ai">
    <AiPanel
      ref="panelRef"
      :title="t('clipboardAiTitle')"
      :hint="t('clipboardAiHint')"
      :placeholder="t('clipboardAiPlaceholder')"
      :result="result"
      :busy="busy"
      :err-msg="errMsg"
      :live-text="liveText"
      :live-reason="liveReason"
      :thinking="thinking"
      @ask="askFree"
      @clear="clearAll"
      @close="emit('close')"
      @copy="copyResult"
      @update:thinking="thinking = $event"
    >
      <!-- 当前使用的 AI 档案：配置了多个 Key 时，用户能看出这一问走的是哪个。 -->
      <template #badge>
        <span
          v-if="activeProfile"
          class="clip-ai-profile"
          :title="t('aiUsingProfile', { profile: activeProfile, model: activeModel })"
        >{{ activeProfile }}</span>
      </template>
      <!-- 待处理文本的引用条：让用户知道这轮处理的是哪段内容。 -->
      <template #context>
        <div class="clip-ai-quote">
          <div class="clip-ai-quote-head">
            <FileText :size="12" />
            <span>{{ t('clipboardAiQuoteLabel', { n: textPreview.lines }) }}</span>
          </div>
          <div v-for="(l, i) in textPreview.head" :key="i" class="clip-ai-quote-line">{{ l }}</div>
        </div>
      </template>

      <!-- 三个预置动作：点一下就走完，不用先想好该怎么说。 -->
      <template #actions>
        <div class="clip-ai-actions">
          <button
            v-for="a in actions"
            :key="a.key"
            class="clip-ai-action"
            :disabled="busy"
            @click="askWithAction(a.key)"
          >
            <component :is="a.icon" :size="12" />
            {{ a.label }}
          </button>
        </div>
      </template>

      <!--
        剪贴板场景的代码块是「给人看的代码」，不是「要执行的命令」：
        所以只有复制按钮，没有填入/执行。
      -->
      <template #cmdActions>
        <span class="clip-ai-cmd-hint">{{ t('clipboardAiCmdHint') }}</span>
      </template>
    </AiPanel>
  </div>
</template>

<style scoped>
/*
 * 覆盖层：铺满剪贴板面板区。
 * position: absolute 是必须的——面板自身是 flex 列布局，
 * 直接插一个子元素会把列表挤到下面，而不是盖在上面。
 */
.clip-ai {
  position: absolute;
  inset: 0;
  z-index: 50;
  display: flex;
  flex-direction: column;
  background: var(--color-bg-primary);
}

/* 三个动作按钮：排成一行，窄面板里也能放下。 */
.clip-ai-actions {
  display: flex;
  gap: var(--space-1);
  flex-wrap: wrap;
  /* 负偏移让按钮左缘对齐内容文本，与 SSH 面板的命令操作条同一处理 */
  margin-left: -5px;
}

/*
 * 动作按钮沿用 SSH 面板的视觉语言：无边框 + 弱化文字色，hover 才浮出背景。
 *
 * 之前是描边小胶囊，在 480px 的弹层里三个连排像一排"必须点的主按钮"，
 * 和面板整体（扁平、图标按钮）不搭。这些只是快捷入口，主操作是输入框那行。
 */
.clip-ai-action {
  display: inline-flex;
  align-items: center;
  gap: 3px;
  padding: var(--space-1) var(--space-3);
  font-size: var(--text-caption);
  line-height: 1.5;
  font-family: inherit;
  color: var(--color-text-caption);
  background: transparent;
  border: none;
  border-radius: var(--radius-sm);
  cursor: pointer;
}

.clip-ai-action:hover:not(:disabled) {
  color: var(--color-accent-ink);
  background: var(--color-bg-hover);
}

.clip-ai-action:disabled {
  color: var(--color-text-disabled);
  cursor: default;
}

/* 当前 AI 档案徽章：中性色，不与风险/状态色抢注意力。 */
.clip-ai-profile {
  max-width: 76px;
  padding: 0 var(--space-2);
  font-size: var(--text-caption);
  line-height: 15px;
  border-radius: var(--radius-xs);
  color: var(--color-text-caption);
  background: var(--color-bg-secondary);
  border: 1px solid var(--color-border);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

/* 待处理文本的引用条：让用户看见这轮处理挂了什么内容。 */
.clip-ai-quote {
  padding: 5px 7px;
  border: 1px solid var(--color-accent-border);
  border-left: 2px solid var(--color-accent);
  border-radius: var(--radius-sm);
  background: var(--color-bg-secondary);
}

.clip-ai-quote-head {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  font-size: var(--text-xs);
  color: var(--color-accent-ink);
}

.clip-ai-quote-line {
  margin-top: var(--space-1);
  font-family: var(--font-mono);
  font-size: var(--text-caption);
  line-height: 1.45;
  color: var(--color-text-caption);
  white-space: pre;
  overflow: hidden;
  text-overflow: ellipsis;
}

/* 代码块下方的说明。用 disabled 灰而不是警示色：
   这里不是出错，只是"这段代码不会自动执行"。 */
.clip-ai-cmd-hint {
  padding-left: 3px;
  font-size: var(--text-caption);
  color: var(--color-text-caption);
}
</style>
