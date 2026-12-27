<script setup lang="ts">
/**
 * AI 场景面板的通用外壳。
 *
 * 抽出这一层的原因：SSH 终端与剪贴板都需要「就地提问 + 分段渲染」这套交互，
 * 两者的差别只在上下文从哪来与结果能做什么。把共用的部分留在这里，
 * 各域只提供差异部分，避免每个新场景域重写一遍面板骨架与渲染逻辑。
 *
 * 通用部分：标题栏 / 消息列表 / 分段渲染（说明走 markdown、代码块走卡片）/
 * 复制按钮 / 风险横幅 / 输入框 / 忙碌与错误态。
 *
 * 差异部分（由调用方通过 slot 提供）：
 *   - `badge`     标题旁的徽章（SSH 是环境标签）
 *   - `context`   上下文引用条（SSH 是终端选区，剪贴板是待处理文本）
 *   - `cmdActions` 代码块卡片上的额外操作（SSH 是「填入终端 / 执行」）
 *
 * 分段判定不在这里：内容由后端分段返回，前端只在后端未返回分段时
 * 走 utils/aiSegments.ts 兜底。判定规则只有一份实现（见该文件头注释）。
 */
import { computed, nextTick, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { AlignLeft, Brain, Check, Copy, Loader2, Send, Sparkles, Square, Trash2, Waves, X } from '@lucide/vue'
import { Marked } from 'marked'
import type { Token } from 'marked'
import DOMPurify from 'dompurify'
import { splitAiSegments } from '../utils/aiSegments'
import { MARKED_OPTIONS } from '../utils/markdownConfig'
import { mathExtension } from '../utils/mathMarkdown'
import { useAiStreamPreference } from '../composables/useAiStreamPreference'
import { useToast } from '../composables/useToast'

/** 一条代码块（SSH 场景下是命令）。 */
export interface AiPanelCommand {
  text: string
  risk: string
  note: string
}

/** 后端返回的一段内容。 */
export interface AiPanelSegment {
  type: string
  text: string
  commands: AiPanelCommand[] | null
}

  /** 面板展示的完整结果。 */
export interface AiPanelResult {
  answer: string
  commands: AiPanelCommand[] | null
  segments: AiPanelSegment[] | null
  model: string
  hasRisk: boolean
  elapsedMs: number
  /** 历史摘要（SSH 场景）：后端把旧轮次压缩后的摘要，前端回存并在下一轮回传。 */
  summary?: string
  /**
   * 后端本轮实际保留原文的历史条目数（SSH 场景）。
   * 前端据此收敛本地历史数组：未压缩时=全部，压缩后=最近若干条。
   */
  historyKept?: number
  /**
   * 这轮问答落库到的 AI 任务 id（SSH 场景，见后端 ai_session.go）。
   * 空表示没存（DB 未就绪 / 建任务失败），此时不显示「在 AI 中打开」。
   */
  convId?: string
}

const props = withDefaults(defineProps<{
  /** 面板标题。 */
  title: string
  /** 空状态提示语。 */
  hint: string
  /** 空状态的可点示例问题。 */
  samples?: string[]
  /** 空状态底部的补充说明（用于提示隐藏入口）。 */
  emptyTip?: string
  /** 输入框占位文案。 */
  placeholder: string
  /** 结果对象。null 表示还没有发过问。 */
  result: AiPanelResult | null
  /** 是否正在请求中。 */
  busy: boolean
  /** 错误文案，空串表示无错误。 */
  errMsg: string
  /** 是否显示「清空」按钮。 */
  showClear?: boolean
  /** 是否显示「关闭」按钮。 */
  showClose?: boolean
  /**
   * 是否允许在「请求中」通过发送按钮位置中止本轮。
   *
   * 一旦开启，busy 态下发送按钮会变成「停止」（见 footer）。
   * 用于 SSH / 剪贴板这类「问 AI」面板：模型慢或卡住时，用户不必干等转圈，
   * 点一下即可退出思考态（后端调用仍在后台跑完，无害）。
   */
  stoppable?: boolean
  /** 附加在标题下方的说明行（CSS 类由调用方作用域决定）。 */
  hintClass?: string
  /**
   * 外部预填的输入框内容。
   *
   * 为什么走 prop 而不是暴露一个 setQuestion 方法给父组件调：
   * 父组件在 watch 里预填时，首次触发时子组件可能还没挂载
   * （immediate watch 在 setup 阶段执行），此时调方法会打在 null 上——
   * 表现为"第一次右键问 AI，默认问题没填进去"。
   *
   * 为什么带 seq 而不是光给字符串：
   * 预填内容往往是个固定文案（"这段输出是什么意思"），连续两次右键时
   * 字符串值相同——只 watch 字符串的话第二次不会触发，预填就失效了。
   * 带 seq 后每次右键都是一个新对象，触发条件恒成立。
   */
  /**
   * 流式增量文本（空串表示当前没有在流式）。
   *
   * 后端逐段推 ai:ask-delta，由调用方订阅并按 id 过滤后累加到这里——
   * 面板不直接订阅事件：每个域的 streamId 生命周期不同（重发、清空、关闭），
   * 让面板管会多一份和调用方状态重复的账。
   *
   * 有 result 时以 result 为准（增量只是过程态，避免和终态渲染打架）。
   */
  liveText?: string
  /** 思考增量（模型开了 thinking 才有）。首字之前显示在「思考中」那行，见模板。 */
  liveReason?: string
  draft?: { text: string; seq: number }
  /**
   * 是否允许模型思考（undefined = 不显示开关）。
   *
   * 只有链路真的支持这个参数时调用方才该传：SSH 面板关掉思考能让首字快上
   * 好几秒（模型不用先想再答）。剪贴板 / 知识库没有对应入参，传了就是
   * 一个点了没反应的假开关——比没有更糟。
   */
  thinking?: boolean
}>(), {
  samples: () => [],
  emptyTip: '',
  showClear: true,
  showClose: true,
  hintClass: '',
  liveText: '',
  liveReason: '',
  draft: undefined,
  stoppable: false,
})

const emit = defineEmits<{
  ask: []
  clear: []
  close: []
  copy: [text: string]
  stop: []
  /**
   * 输入框内容变化。
   *
   * 通用面板不关心内容本身，但调用方可能需要它做当场决策：
   * SSH 面板要据"问题里有没有提到屏显"决定这一轮要不要把整屏内容拼进 prompt，
   * 并在输入框上方提示"本轮将附带屏显"。让面板替它猜只能在 ask 时才知道，
   * 那时已经来不及提示了。
   */
  'update:question': [text: string]
  /** 思考开关：调用方传了 thinking 才有按钮，点击切换由调用方落地（存偏好）。 */
  'update:thinking': [v: boolean]
}>()

const { t } = useI18n()
const { error: toastError } = useToast()

/**
 * 回答方式偏好（流式 / 一次性）。
 *
 * 开关放在面板头部而不是设置页：它影响的是「这一次读长回答的体感」，
 * 用户改主意往往就在等答案的时候。两个面板共用同一份偏好（模块级单例），
 * 在这里切换，SSH 与剪贴板同时生效。
 */
const { streamEnabled } = useAiStreamPreference()

/**
 * markdown 渲染器（独立实例，不污染全局 marked 配置）。
 *
 * 代码块不走 marked 的 renderer：代码块由后端分段后单独渲染成可复制卡片，
 * 若这里也渲染一次，同一条内容会在界面上出现两遍。
 */
const md = new Marked(MARKED_OPTIONS)
// 公式渲染：SSH 面板里的 AI 回答同样会有 LaTeX，规则与主对话页共用一套。
md.use(mathExtension())
// 任务清单：- [ ] / - [x] 渲染成带样式勾选框（见主对话页同名 renderer 的说明）。
md.use({
  renderer: {
    checkbox(token: { checked?: boolean }) {
      const done = !!token.checked
      const label = done ? t('aiTaskDone') : t('aiTaskTodo')
      return `<span class="ai-task-box${done ? ' is-done' : ''}" role="img" aria-label="${label}"></span>`
    },
    listitem(token: { tokens?: Token[]; task?: boolean; checked?: boolean }) {
      const body = this.parser.parse(token.tokens ?? [])
      if (token.task) {
        return `<li class="ai-task-item${token.checked ? ' is-done' : ''}">${body}</li>`
      }
      return `<li>${body}</li>`
    },
  },
})

const question = ref('')
const copied = ref('')
const listEl = ref<HTMLElement | null>(null)
const inputEl = ref<HTMLTextAreaElement | null>(null)

const askDisabled = computed(() => props.busy || !question.value.trim())

/**
 * 实际渲染的结果。
 *
 * 流式期间后端还没有最终文本，分段也无从切起，于是用一个「只有正文」的临时结果占位：
 * 渲染会退回 utils/aiSegments 兜底切分，用户能边生成边看到内容。
 * 一旦最终结果到达，props.result 生效，临时结果自然让位（不需要调用方清 liveText，
 * 清了反而会闪一下空白）。
 */
const shownResult = computed<AiPanelResult | null>(() => {
  if (props.result) return props.result
  if (!props.liveText) return null
  return {
    answer: props.liveText,
    commands: null,
    segments: null,
    model: '',
    hasRisk: false,
    elapsedMs: 0,
  }
})

/** 是否正在流式输出：此时不显示"思考中"，也不显示模型/耗时（都还没确定）。 */
const streaming = computed(() => props.busy && !props.result && !!props.liveText)

/**
 * 内容分段：后端已按模型原始顺序切好「说明文字 / 代码块」，
 * 前端只需把文字段渲染成 markdown，代码段直接用后端给的列表。
 *
 * 文字段保留 markdown 原文交给 marked 渲染，因此 加粗、行内代码、
 * 列表都按 markdown 显示，不会再出现 `星号` 这样的原始标记。
 */
interface RenderSegment {
  kind: 'text' | 'cmd'
  html: string
  commands: AiPanelCommand[]
  /**
   * 风险判定是否可信。兜底自行切分时为 true —— 那时拿不到后端风险标注，
   * 一律按"未知"处理，不显示任何执行类操作，避免 rm -rf 这类命令被一键跑掉。
   */
  riskUnknown: boolean
}

const renderSegments = computed<RenderSegment[]>(() => {
  const segs = shownResult.value?.segments
  if (!segs || !segs.length) {
    // 兜底：后端没给分段（流式过程中必然没有，或旧版本服务）时，退回按围栏切分正文。
    return fallbackSegments(shownResult.value?.answer ?? '')
  }
  const out: RenderSegment[] = []
  for (const seg of segs) {
    if (seg.type === 'cmd') {
      const cmds = seg.commands ?? []
      if (cmds.length) out.push({ kind: 'cmd', html: '', commands: cmds, riskUnknown: false })
      continue
    }
    const body = (seg.text ?? '').trim()
    if (!body) continue
    out.push({
      kind: 'text',
      html: DOMPurify.sanitize(md.parse(body, { async: false }) as string),
      commands: [],
      riskUnknown: false,
    })
  }
  return out
})

/**
 * 兜底切分：后端未返回分段时，自己按围栏把正文与代码块分开。
 *
 * 与后端同一套判定规则（见 utils/aiSegments），避免两边对"哪段是代码块"
 * 的理解不一致，否则同一条内容会在正文和卡片里各出现一次。
 */
function fallbackSegments(raw: string): RenderSegment[] {
  return splitAiSegments(raw).map((seg) => {
    if (seg.kind === 'cmd') {
      return {
        kind: 'cmd' as const,
        html: '',
        commands: seg.commands.map((c) => ({ text: c, risk: '', note: '' })),
        riskUnknown: true,
      }
    }
    return {
      kind: 'text' as const,
      html: DOMPurify.sanitize(md.parse(seg.text, { async: false }) as string),
      commands: [],
      riskUnknown: false,
    }
  })
}

function scrollToEnd() {
  if (listEl.value) listEl.value.scrollTop = listEl.value.scrollHeight
}

/** 外部组件可调用它把内容滚到底并聚焦输入框。 */
function focusInput() {
  nextTick(() => inputEl.value?.focus())
}

/**
 * 读取当前输入框内容。
 *
 * 为什么由通用面板持有 question 而不通过 v-model 暴露：
 * 通用面板的输入框是它自己的实现（不同域的输入框位置与占位不同），
 * 而"发问"这个动作在通用面板里只能触发一个无参事件——真正的入参
 * （SSH 的屏显、剪贴板的待处理文本）由调用方在处理函数里自行补齐。
 * 所以这里给出显式的读写方法，而不是让调用方双向绑定一个内部状态。
 */
function getQuestion(): string {
  return question.value
}

/** 设置输入框内容（用于预填默认问题、示例点击等）。 */
function setQuestion(v: string) {
  question.value = v
}

/** 标记某条内容已被复制，让调用方把按钮切成对勾态。 */
function markCopied(text: string) {
  copied.value = text
  // 复位以便同一条内容可以再次复制；1.5s 足够用户看清反馈。
  window.setTimeout(() => {
    if (copied.value === text) copied.value = ''
  }, 1500)
}

watch(
  () => props.result,
  async () => {
    await nextTick()
    scrollToEnd()
  }
)

// 流式增量：每合批到达一段就跟着滚到底。
// 不做节流——后端按 ~40 字节合批，频率已经低于一帧一次，再加节流只会让滚动卡顿。
watch(
  () => props.liveText,
  async () => {
    await nextTick()
    scrollToEnd()
  }
)

// 外部预填：draft 变化就填进输入框并聚焦。
// watch 的是整个对象（引用变化即触发），所以连续两次填入相同文案也能生效。
// immediate 保证首次挂载时若父组件已带着预填内容（右键直接打开面板的场景），
// 也能把内容送进去——不等父组件的下一次 watch。
watch(
  () => props.draft,
  (v) => {
    if (!v?.text) return
    question.value = v.text
    focusInput()
  },
  { immediate: true }
)

// 把输入内容实时抛给调用方（预填也会经此走一遍，父组件不需要另走一条路）。
watch(question, (v) => emit('update:question', v))

defineExpose({ focusInput, getQuestion, setQuestion, markCopied })
</script>

<template>
  <div class="ai-panel">
    <header class="ai-panel-head">
      <span class="ai-panel-title">
        <Sparkles :size="14" />
        {{ title }}
        <slot name="badge" />
      </span>
      <span class="ai-panel-head-actions">
        <!-- 思考开关：点了立刻生效（下一轮就是用新状态）。
             放在流式开关左边 —— 流式管「怎么显示」，思考管「模型怎么答」，
             先有答案再有显示方式，顺序与它们的影响层次一致。 -->
        <button
          v-if="thinking !== undefined"
          class="ai-panel-icon ai-panel-thinking"
          :class="{ on: thinking }"
          :title="t(thinking ? 'aiPanelThinkingOn' : 'aiPanelThinkingOff')"
          @click="emit('update:thinking', !thinking)"
        >
          <Brain :size="13" />
        </button>
        <!--
          回答方式开关：一个图标两种状态，不做成文字标签——300px 侧栏里
          标题 + 环境徽章 + 档案徽章已经占满，再塞两个字会把标题挤没。
          图标含义靠 title 说明，hover 即可读到当前状态与点击后的效果。
        -->
        <button
          class="ai-panel-icon ai-panel-stream"
          :class="{ on: streamEnabled }"
          :title="t(streamEnabled ? 'aiStreamOn' : 'aiStreamOff')"
          @click="streamEnabled = !streamEnabled"
        >
          <Waves v-if="streamEnabled" :size="13" />
          <AlignLeft v-else :size="13" />
        </button>
        <button v-if="showClear" class="ai-panel-icon" :title="t('sshAiClear')" @click="emit('clear')">
          <Trash2 :size="13" />
        </button>
        <button v-if="showClose" class="ai-panel-icon" :title="t('sshAiClose')" @click="emit('close')">
          <X :size="13" />
        </button>
      </span>
    </header>

    <div ref="listEl" class="ai-panel-list">
      <div v-if="!result && !busy && !errMsg" class="ai-panel-empty">
        <p>{{ hint }}</p>
        <!-- 示例做成可点击：看到示例还得自己再打一遍，等于没给。 -->
        <ul v-if="samples.length">
          <li v-for="(s, i) in samples" :key="i">
            <button class="ai-panel-sample" @click="question = s; focusInput()">{{ s }}</button>
          </li>
        </ul>
        <p v-if="emptyTip" class="ai-panel-empty-tip">{{ emptyTip }}</p>
      </div>

      <p v-if="errMsg" class="ai-panel-err">{{ errMsg }}</p>

      <template v-if="shownResult">
        <!--
          按模型原始顺序交错渲染：说明文字（markdown）与代码块卡片。
          说明与代码块在模型输出里是交错的，拆成"文字全在上、代码全在下"会
          丢掉对应关系；markdown 渲染后也不再出现 **星号** 与大片空白。
        -->
        <template v-for="(seg, i) in renderSegments" :key="i">
          <div v-if="seg.kind === 'text'" class="ai-panel-answer" v-html="seg.html" />

          <template v-else>
            <!-- 风险提示紧贴卡片：先看到警告，再决定要不要复制。 -->
            <p v-if="seg.commands.some((c) => c.risk === 'high')" class="ai-panel-risk">
              {{ t('sshAiRiskBanner') }}
            </p>

            <div
              v-for="(c, ci) in seg.commands"
              :key="ci"
              class="ai-panel-cmd"
              :class="{ danger: c.risk === 'high' }"
            >
              <code class="ai-panel-cmd-text">{{ c.text }}</code>
              <button class="ai-panel-copy" :title="t('sshAiCopy')" @click="emit('copy', c.text)">
                <Check v-if="copied === c.text" :size="13" />
                <Copy v-else :size="13" />
              </button>

              <!--
                风险说明必须排在操作按钮**之前**：
                遵循本项目一贯的顺序——先看到警告，再决定要不要动手。
                放在按钮之后就成了"先点了再看"，等于没警告。
              -->
              <p v-if="c.note" class="ai-panel-cmd-note">{{ c.note }}</p>

              <!--
                没有 cmdActions 插槽就不渲染这一行：本地域（日志/端口归因）
                只给复制，不需要任何额外动作；留一个空 div 会多出一条无意义的间距。
              -->
              <div v-if="$slots.cmdActions" class="ai-panel-cmd-actions">
                <slot name="cmdActions" :command="c" :riskUnknown="seg.riskUnknown" />
              </div>
            </div>
          </template>
        </template>

        <!-- 流式光标：让"还在生成"和"已结束但没内容"在视觉上分得开 -->
        <span v-if="streaming" class="ai-panel-caret" />

        <p v-if="!streaming && shownResult.model" class="ai-panel-meta">{{ shownResult.model }} · {{ (shownResult.elapsedMs / 1000).toFixed(1) }}s</p>

        <!--
          结果尾部的操作条。与 cmdActions 的区别：那个挂在**代码块卡片**上，
          只在有代码块时出现；这个挂在整条回答的末尾，用于「把整段结果拿去用」
          （笔记写回、存为待办…），没有代码块的回答同样需要。
        -->
        <div v-if="$slots.resultActions" class="ai-panel-result-actions">
          <slot name="resultActions" :result="shownResult" />
        </div>
      </template>

      <div v-if="busy && !streaming" class="ai-panel-busy">
        <Loader2 :size="14" class="spin" />
        <!-- 有思考流就显示它：首字之前的十几秒里，这一行是唯一的「它还活着」的证据。 -->
        <span v-if="liveReason" class="ai-panel-reason" :title="liveReason">{{ liveReason }}</span>
        <!-- 思考开关关掉后再说「思考中」就是自相矛盾：用户关掉开关却看到这行字，
             会以为开关没生效。这时改成中性的「等待响应」——它描述的是「还没出字」
             这个事实，与模型到底在排队、在思考还是在生成无关。 -->
        <span v-else>{{ t(thinking === false ? 'aiPanelWaiting' : 'sshAiThinking') }}</span>
      </div>
    </div>

    <footer class="ai-panel-foot">
      <!-- 上下文引用条由调用方提供（SSH 是终端选区，剪贴板是待处理文本）。 -->
      <slot name="context" />

      <!-- 快捷动作区（剪贴板的翻译/摘要/格式化）。 -->
      <slot name="actions" />

      <div class="ai-panel-input-row">
        <textarea
          ref="inputEl"
          v-model="question"
          class="ai-panel-input"
          rows="2"
          :placeholder="placeholder"
          :disabled="busy"
          @keydown.enter.exact.prevent="emit('ask')"
        />
        <button v-if="busy && stoppable" class="ai-panel-send stop" :title="t('aiStop')" @click="emit('stop')">
          <Square :size="14" />
        </button>
        <button v-else class="ai-panel-send" :disabled="askDisabled" @click="emit('ask')">
          <Loader2 v-if="busy" :size="14" class="spin" />
          <Send v-else :size="14" />
        </button>
      </div>
    </footer>
  </div>
</template>

<style scoped>
/*
 * 面板自身不设宽度与边框——由调用方的容器决定形态。
 * SSH 用它做 300px 侧栏（容器加 border-left），剪贴板用它做覆盖弹层。
 * 宽度写死在这里的话，弹层形态就套不上了。
 */
.ai-panel {
  display: flex;
  flex-direction: column;
  width: 100%;
  min-width: 0;
  background: var(--color-bg-primary);
  overflow: hidden;
}

.ai-panel-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  padding: var(--space-4) 10px;
  border-bottom: 1px solid var(--color-border);
  flex-shrink: 0;
}

.ai-panel-title {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  font-size: var(--text-sm);
  font-weight: 500;
  color: var(--color-text-primary);
}

.ai-panel-head-actions {
  display: flex;
  gap: var(--space-1);
}

.ai-panel-icon {
  display: flex;
  align-items: center;
  justify-content: center;
  width: 22px;
  height: 22px;
  border: none;
  border-radius: var(--radius-sm);
  background: transparent;
  color: var(--color-text-muted);
  cursor: pointer;
}

.ai-panel-icon:hover {
  background: var(--color-bg-hover);
  color: var(--color-text-primary);
}

/* 回答方式开关：流式开启时用 accent 色点出来，不必 hover 读 title 才知道当前状态。
   一次性返回保持默认灰——那是个"降级"状态，不该比流式更显眼。
   思考开关同一套：开着（模型会先想）就是 accent，关掉是灰。 */
.ai-panel-stream.on,
.ai-panel-stream.on:hover,
.ai-panel-thinking.on,
.ai-panel-thinking.on:hover {
  color: var(--color-accent-ink);
}

.ai-panel-list {
  flex: 1;
  overflow-y: auto;
  padding: 10px;
  display: flex;
  flex-direction: column;
  gap: var(--space-4);
}

.ai-panel-empty {
  color: var(--color-text-muted);
  font-size: var(--text-sm);
  line-height: 1.6;
}

.ai-panel-empty p {
  margin: 0 0 var(--space-3);
}

.ai-panel-empty ul {
  margin: 0;
  padding-left: var(--space-6);
  color: var(--color-text-muted);
}

/* 示例问题：做成链接质感的按钮而不是又一个实心块——
   空状态的这几行是"提示"不是"操作入口"，不该跟发送按钮抢层级。 */
.ai-panel-sample {
  padding: 0;
  font: inherit;
  text-align: left;
  color: inherit;
  background: transparent;
  border: none;
  cursor: pointer;
}

.ai-panel-sample:hover {
  color: var(--color-accent-ink);
}

.ai-panel-empty-tip {
  margin: var(--space-4) 0 0;
  padding-top: var(--space-4);
  border-top: 1px solid var(--color-border);
  color: var(--color-text-muted);
}

.ai-panel-err {
  margin: 0;
  font-size: var(--text-sm);
  color: var(--color-danger-ink);
  background: var(--color-danger-bg);
  border: 1px solid var(--color-danger-border);
  border-radius: var(--radius-sm);
  padding: var(--space-3) var(--space-4);
  line-height: 1.5;
}

/*
 * 说明文字段落。
 *
 * 内容由 markdown 渲染后经 v-html 注入，因此内部元素不受 scoped 影响，
 * 必须用 :deep() 穿透。段落自身的样式仍走 scoped（v-html 容器本身带 scope 属性）。
 */
.ai-panel-answer {
  margin: 0;
  font-size: var(--text-sm);
  line-height: 1.6;
  color: var(--color-text-primary);
  word-break: break-word;
}

/* markdown 渲染出的块级元素自带 margin，这里统一压平，避免段间距过大。 */
.ai-panel-answer :deep(p) {
  margin: 0 0 var(--space-2);
}

.ai-panel-answer :deep(p:last-child) {
  margin-bottom: 0;
}

.ai-panel-answer :deep(ul),
.ai-panel-answer :deep(ol) {
  margin: var(--space-2) 0;
  padding-left: 18px;
}

.ai-panel-answer :deep(li) {
  margin: 1px 0;
}

/* 数学公式：面板窄，块级公式必须能横向滚，否则会把整个面板撑宽 */
.ai-panel-answer :deep(.md-math-inline) {
  display: inline;
}

.ai-panel-answer :deep(.md-math-block) {
  display: block;
  margin: var(--space-3) 0;
  overflow-x: auto;
  overflow-y: hidden;
}

.ai-panel-answer :deep(.md-math-block .katex-display) {
  margin: 0;
}

.ai-panel-answer :deep(.md-math-raw) {
  font-family: var(--font-mono);
  font-size: var(--text-xs);
  white-space: pre-wrap;
  word-break: break-word;
  color: var(--color-text-secondary);
}

.ai-panel-answer :deep(li > p) {
  margin: 0;
}

.ai-panel-answer :deep(strong) {
  font-weight: 600;
  color: var(--color-text-primary);
}

/* 行内代码：命令名/参数常被模型这样标注，给等宽字体更好认。 */
.ai-panel-answer :deep(code) {
  font-family: var(--font-mono);
  font-size: var(--text-xs);
  padding: 1px var(--space-2);
  border-radius: var(--radius-sm);
  background: var(--color-bg-secondary);
  color: var(--color-accent-ink);
}

.ai-panel-answer :deep(a) {
  color: var(--color-accent-ink);
  text-decoration: none;
}

.ai-panel-answer :deep(a:hover) {
  text-decoration: underline;
}

.ai-panel-answer :deep(blockquote) {
  margin: var(--space-2) 0;
  padding: var(--space-1) 0 var(--space-1) var(--space-4);
  border-left: 2px solid var(--color-border);
  color: var(--color-text-muted);
}

.ai-panel-answer :deep(blockquote p) {
  margin: 0;
}

.ai-panel-risk {
  margin: 0;
  font-size: var(--text-xs);
  line-height: 1.5;
  color: var(--color-danger-ink);
  background: var(--color-danger-bg);
  border: 1px solid var(--color-danger-border);
  border-radius: var(--radius-sm);
  padding: 5px var(--space-4);
}

.ai-panel-cmd {
  position: relative;
  background: var(--color-bg-secondary);
  border: 1px solid var(--color-border);
  border-radius: var(--radius-sm);
  padding: var(--space-3) 28px var(--space-3) var(--space-4);
}

.ai-panel-cmd.danger {
  border-color: var(--color-danger-border);
}

.ai-panel-cmd-text {
  display: block;
  font-family: var(--font-mono);
  font-size: var(--text-sm);
  line-height: 1.5;
  color: var(--color-text-primary);
  word-break: break-all;
  white-space: pre-wrap;
}

.ai-panel-copy {
  position: absolute;
  top: 4px;
  right: 4px;
  display: flex;
  align-items: center;
  justify-content: center;
  width: 22px;
  height: 22px;
  border: none;
  border-radius: var(--radius-sm);
  background: transparent;
  color: var(--color-text-muted);
  cursor: pointer;
}

.ai-panel-copy:hover {
  background: var(--color-bg-hover);
  color: var(--color-text-primary);
}

/* 代码块操作条。
 *
 * 刻意做成轻量工具栏而不是实心按钮：这个面板的既有语言是扁平的
 * （复制按钮就是无边框图标），一个带底色的大按钮会把注意力从内容本身
 * 抢到按钮上——用户要看的是内容，按钮只是顺手的工具。
 * 因此：无边框 + 弱化文字色，hover 才浮出背景。
 */
.ai-panel-cmd-actions {
  display: flex;
  align-items: center;
  gap: var(--space-1);
  /* 负偏移让按钮左缘对齐内容文本，而不是缩进在卡片内边距之后 */
  margin: var(--space-2) 0 0 -5px;
}

.ai-panel-meta {
  margin: 0;
  font-size: var(--text-caption);
  color: var(--color-text-caption);
}

/* 结果尾部操作条：与 cmd-actions 同一套轻量语言（无边框、弱化色、hover 浮背景） */
.ai-panel-result-actions {
  display: flex;
  align-items: center;
  gap: var(--space-1);
  flex-wrap: wrap;
  margin: var(--space-1) 0 0 -5px;
}

/* 流式光标：一个随呼吸闪烁的窄条，比旋转图标更贴近"文字正在长出来"的观感 */
.ai-panel-caret {
  display: inline-block;
  width: 2px;
  height: 12px;
  margin-left: 1px;
  vertical-align: -2px;
  background: var(--color-accent);
  animation: ai-caret-blink 1s steps(2, start) infinite;
}

@keyframes ai-caret-blink {
  0%,
  50% {
    opacity: 1;
  }
  50.01%,
  100% {
    opacity: 0;
  }
}

.ai-panel-busy {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  min-width: 0;
  font-size: var(--text-sm);
  color: var(--color-text-muted);
}

/* 思考流：模型在首字之前可能要想十几秒。只转圈的话这段时间是纯黑屏，
   用户分不清「在想」和「卡死」——把思考内容铺出来，等待就变成了进展。
   单行省略：思考是过程态，占多了会把下面的正文挤走。 */
.ai-panel-reason {
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  color: var(--color-text-muted);
  opacity: 0.85;
}

/* 纵向：底部「上下文引用条」与「输入行」是上下关系，
   沿用横向 flex 会把三者挤成一排。 */
.ai-panel-foot {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
  padding: var(--space-4) 10px;
  border-top: 1px solid var(--color-border);
  flex-shrink: 0;
}

.ai-panel-input-row {
  display: flex;
  gap: var(--space-3);
  align-items: flex-end;
}

.ai-panel-input {
  flex: 1;
  resize: none;
  padding: var(--space-3) var(--space-4);
  font-family: inherit;
  font-size: var(--text-sm);
  line-height: 1.5;
  color: var(--color-text-primary);
  background: var(--color-bg-secondary);
  border: 1px solid var(--color-border);
  border-radius: var(--radius-sm);
}

.ai-panel-input:focus {
  outline: none;
  border-color: var(--color-border-focus-soft);
}

.ai-panel-send {
  display: flex;
  align-items: center;
  justify-content: center;
  width: 30px;
  height: 30px;
  border: none;
  border-radius: var(--radius-sm);
  background: var(--color-accent-fill);
  color: var(--color-accent-text);
  cursor: pointer;
  flex-shrink: 0;
}

.ai-panel-send:disabled {
  background: var(--color-bg-tertiary); color: var(--color-text-disabled); 
  cursor: default;
}

/* 中止态：把发送按钮临时变成「停止」。用 danger 红让它从一排图标里跳出来，
   用户卡在转圈时一眼就能找到出口；hover 再加深，避免误点。 */
.ai-panel-send.stop,
.ai-panel-send.stop:hover {
  background: var(--color-danger);
  color: var(--color-danger-text);
}

/*
 * 旋转动画：思考中 / 流式等待时的 Loader2 图标靠它转起来。
 *
 * 关键：这个 class 必须定义在本组件的 scoped 样式里。
 * 之前它只在别的组件（SshSessionView / MonitorPage 等）的 scoped 里定义，
 * 而 scoped 样式按组件隔离，AiPanel 引用 .spin 却拿不到那段规则——
 * 表现为「思考中」图标静止不动（不是卡死，纯粹是没动画）。
 * 这里补一份，让本组件的 Loader2 真正旋转。
 */
.spin {
  animation: ai-panel-spin 0.9s linear infinite;
}

@keyframes ai-panel-spin {
  to {
    transform: rotate(360deg);
  }
}
</style>
