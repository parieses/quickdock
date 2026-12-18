import { ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { AIAsk } from '../../bindings/quickdock/services/ai/aiservice'
import { unwrap } from '../utils/api'
import { getErrorMessage } from '../utils/error'
import { friendlyAiError } from '../utils/aiError'
import { reportError } from '../utils/reportError'

/**
 * 「增强提示词」的共享逻辑：聊天区输入栏（AiComposer）和新建任务落地页
 * （AiHero）各有一个输入框，但走的是同一条一次性问答链路（AIAsk），
 * 不建会话、不写历史、关思考，结果回填到调用方的输入框。
 *
 * 组件只提供取文本、回填与可否运行（例如生成中禁止）；转圈态留在各自
 * 组件里，避免两个输入框共用一份 loading 互相串扰。
 */
export function useAiPromptEnhance(opts: {
  getText: () => string
  apply: (text: string) => void
  canRun?: () => boolean
  getModel?: () => string
}) {
  const { t } = useI18n()
  const enhancing = ref(false)

  async function enhancePrompt() {
    const text = opts.getText().trim()
    if (!text || enhancing.value || (opts.canRun && !opts.canRun())) return
    enhancing.value = true
    try {
      const r = unwrap<{ text: string }>(await AIAsk({
        system: t('aiEnhanceSystem'),
        question: text,
        timeoutSec: 60,
        maxTokens: 0,
        disableThinking: true,
        convId: '',
        // 一次性调用没有会话 id，给网关一个可辨认的来源标签（header 值只能用 ASCII）。
        task: 'prompt-enhance',
        // 用当前会话选中的模型：增强提示词不该走默认档，要跟着用户切的模型走。
        model: opts.getModel?.() ?? '',
      }))
      const out = (r?.text ?? '').trim()
      // 空结果不动原输入：用户点了个寂寞总比被清空了强。
      if (out) opts.apply(out)
    } catch (e) {
      // 网关原文只进日志；toast 展示可操作的本地化提示。
      // message 为空时 reportError 会落到 aiEnhanceFailed 兜底。
      reportError(e, 'AiPromptEnhance.enhancePrompt', {
        fallback: t('aiEnhanceFailed'),
        message: friendlyAiError(getErrorMessage(e), t),
      })
    } finally {
      enhancing.value = false
    }
  }

  return { enhancing, enhancePrompt }
}
