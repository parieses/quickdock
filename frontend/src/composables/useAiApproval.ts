// AI 工具调用的审批动作面：允许/拒绝、越界确认、超时自动拒绝、拦截规则速查与撤销、
// 「以后都允许」沉淀规则。从 AIPage.vue 抽出（审批状态本身与流式工具列表共享）。
import { ref } from 'vue'
import type { ComputedRef, Ref } from 'vue'
import {
  AIAddApprovalGrant, AIApproveToolCallEx, AIDeleteApprovalGrant, AIListApprovalGrants,
} from '../../bindings/quickdock/services/ai/aiservice'
import { unwrap } from '../utils/api'
import { logErr } from '../utils/logger'
import { reportError } from '../utils/reportError'
import type { AIToolCall } from '../types/ai'
import type { ToastAPI } from '../types'

export interface AiApprovalDeps {
  activeId: Ref<string>
  convCwd: Ref<string>
  pendingApproval: ComputedRef<AIToolCall | null>
  toast: ToastAPI
  t: (key: string, named?: Record<string, unknown>) => string
  /** 审批卡 → 消息流：滚到并展开对应工具卡 */
  jumpToTool: (id: string) => void
  /** 消息流 → 审批卡：让浮层抢焦点 */
  focusApprovalBar: () => void
}

export function useAiApproval(deps: AiApprovalDeps) {
  const { activeId, convCwd, pendingApproval, toast, t, jumpToTool, focusApprovalBar } = deps

// approveTool 对一条待确认的工具调用作出决定（见后端 ai_approval.go）。
//
// 点完立刻把本地状态改成终态、不等后端回执：审批期间宿主整条流是阻塞的，
// 中间没有任何进度可显示；按钮不变灰的话用户会连点，而第二次在后端只会被
// 丢掉（缓冲区已满），表现出来就是「点了没反应」。
// 出错要把状态退回去——否则这一次点完就再也没有机会同意了。
async function approveTool(tc: AIToolCall, decision: 'allow' | 'deny', remember = false, skipEdits: number[] = [], note?: string, command?: string) {
  if (tc.approval !== 'pending') return
  tc.approval = decision === 'allow' ? 'allowed' : 'denied'
  // 拒绝要留痕：随后的 tool_result 事件会把它写进卡片与库里，刷新后还能看到
  // 「已拒绝」而不是一条普通的红色报错。
  if (decision === 'deny') tc.denied = true
  try {
    // skipEdits：逐 hunk 审批勾掉的编辑序号（file_patch）。空数组传空串，
    // 后端按「没有排除」处理——旧前端与新调用点都不必关心这个参数。
    // note / command 是新增的可选输入：拒绝理由给模型换方案，改过的命令按新串执行。
    unwrap(await AIApproveToolCallEx(
      tc.approvalConvId || activeId.value,
      tc.approvalKey || tc.id,
      decision, remember,
      skipEdits.length ? JSON.stringify(skipEdits) : '',
      note || '',
      command || '',
    ))
    if (command) toast.success(t('aiApprovalCmdEdited'))
  } catch (e) {
    tc.approval = 'pending'
    tc.denied = false
    reportError(e, 'AIPage.approveTool')
  }
}

/** 审批卡 → 消息流：工具调用在流内、审批卡在流外，用这条把两处接起来。 */
function jumpApprovalTool() {
  const tc = pendingApproval.value
  if (!tc) return
  jumpToTool(tc.approvalKey || tc.id)
}

/** 消息流 → 审批卡：反向锚点，只抢焦点让浮层亮起来（它不在滚动流里）。 */
function focusApproval() {
  focusApprovalBar()
}

/** 倒计时归零：告诉用户为什么卡片消失，再替他按拒绝，后端不必再空等。 */
function onApprovalTimeout() {
  const tc = pendingApproval.value
  if (!tc || tc.approval !== 'pending') return
  tc.timedOut = true
  toast.error(t('aiApprovalTimedOut'))
  void approveTool(tc, 'deny')
}

/** 拦截规则速查弹框：审批卡上的「查看拦截规则」就地弹出，不再跳设置页。 */
const rulesOpen = ref(false)

/** 审批卡上的撤销入口：直接撤掉这条工具已沉淀的放行规则，不必跳设置页翻列表。 */
async function revokeApprovalGrant() {
  const tc = pendingApproval.value
  if (!tc) return
  try {
    interface ApprovalGrant {
  tool?: string; kind?: string; value?: string; scope?: string; workspace?: string
}
    const list = unwrap<ApprovalGrant[]>(await AIListApprovalGrants()) || []
    const scope = (tc.grantScope || '').trim()
    const matched = list.filter((g) => {
      if (String(g.tool || '') !== tc.name) return false
      return !scope || String(g.value || '') === scope
    })
    for (const g of matched) {
      unwrap(await AIDeleteApprovalGrant(
        String(g.tool || ''), String(g.kind || ''), String(g.value || ''),
        String(g.scope || ''), String(g.workspace || ''),
      ))
    }
    toast.success(matched.length ? t('aiApprovalRevoked') : t('aiApprovalNoGrant'))
  } catch (e) {
    reportError(e, 'AIPage.revokeApprovalGrant')
  }
}

// 「以后都允许」（WP6）：先落一条沉淀规则，再按允许处理这次调用。
//
// 粒度是这个按钮的全部意义：
//   - run_command 用 grantScope（命令首词），也就是「npm 开头的命令不再问」；
//   - 文件类没有安全的「族」概念，退到「这个目录」——用当前工作目录。
// 没有工作目录时不能沉淀目录规则，退回「本次会话都允许」并在日志里说明，
// 而不是偷偷落一条 workspace="" 的规则（那会变成全局放行）。
async function rememberGrantAndAllow(tc: AIToolCall) {
  if (tc.approval !== 'pending') return
  const isCmd = tc.name === 'run_command'
  const dir = (convCwd.value || '').trim()
  // 命令类：粒度是命令族（npm）；文件类：粒度是**目标目录**（后端 GrantKey 给的
  // grantScope）。后者为空才回落到会话工作目录——早先这里一律用 dir，导致审批卡
  // 上写的是「以后都允许 <子目录>」、实际存的是整个工作目录，两处说法不一致。
  const value = isCmd ? (tc.grantScope || '').trim() : ((tc.grantScope || '').trim() || dir)
  if (!value) {
    logErr('ai:rememberAlways', new Error(`缺少可沉淀的粒度 name=${tc.name} scope=${tc.grantScope || ''}`))
    await approveTool(tc, 'allow', true)
    return
  }
  try {
    const res = await AIAddApprovalGrant(tc.name, isCmd ? 'prefix' : 'path', value, 'workspace', dir)
    unwrap(res)
  } catch (e) {
    // 沉淀失败就不放行这次：用户点的是「以后都允许」，规则没落成却执行了，
    // 等于点了一个只有一次效果、下次照样弹的按钮。
    reportError(e, 'ai:addApprovalGrant')
    return
  }
  await approveTool(tc, 'allow', true)
}

  return {
    approveTool, jumpApprovalTool, focusApproval, onApprovalTimeout,
    rulesOpen, revokeApprovalGrant, rememberGrantAndAllow,
  }
}
