// AI 对话的编辑回滚点（检查点）：列表、按需 diff、二次确认后恢复并重拉消息。
//
// 从 AIPage.vue 抽出（原先占着 ~100 行 + 一整套定时器/会话切换守卫）。依赖只有
// 当前会话 id、toast 与「恢复后重拉消息」的函数，其余全在内部。
import { ref } from 'vue'
import type { Ref } from 'vue'
import {
  AIListCheckpoints, AIReadCheckpointDiff, AIRestoreCheckpoint,
} from '../../bindings/quickdock/services/ai/aiservice'
import { unwrap } from '../utils/api'
import { shortPath } from '../utils/aiTools'
import { reportError } from '../utils/reportError'
import type { AICheckpointDiffView, AICheckpointView, AIToolCall } from '../types/ai'
import type { ToastAPI } from '../types'

export interface AiCheckpointsDeps {
  activeId: Ref<string>
  toast: ToastAPI
  t: (key: string, named?: Record<string, unknown>) => string
  /** 恢复回滚点后重拉当前会话消息（文件内容变了，旧 diff 卡片已不准确） */
  reloadMessages: (convID: string) => Promise<void>
}

export function useAiCheckpoints(deps: AiCheckpointsDeps) {
  const { activeId, toast, t, reloadMessages } = deps

  // 编辑回滚点（A3）：这条会话改过哪些文件、能退到哪一步。
  const checkpoints = ref<AICheckpointView[]>([])
  // 检查点时间线浮层的开关：入口在 AiToolbar（有目录绑定才显示）。
  const cpTimelineOpen = ref(false)
  // 按需拉取的「改前 → 改后」对比（按 seq 索引）与在途标记。收起时间线不清空：
  // 用户展开→收起→再展开同一步时不必重新读几 MB 的快照。
  const cpDiffs = ref<Record<number, AICheckpointDiffView | undefined>>({})
  const cpDiffLoading = ref<Record<number, boolean | undefined>>({})
  let cpDiffConvId = ''

  async function loadCheckpoints(convID: string) {
    if (!convID) { checkpoints.value = []; cpDiffs.value = {}; cpDiffConvId = ''; return }
    // seq 只在会话内唯一：切到别的会话必须清掉上一会话按 seq 索引的缓存，
    // 否则展开第 3 步会看到另一个会话第 3 步的内容。
    if (cpDiffConvId !== convID) {
      cpDiffs.value = {}
      cpDiffLoading.value = {}
      cpDiffConvId = convID
    }
    try {
      const list = unwrap<AICheckpointView[]>(await AIListCheckpoints(convID))
      // 只在还停在同一个会话时写入：请求在途时用户可能已经切走，
      // 把 A 会话的回滚点画到 B 会话的卡片上，是那种「怎么都对不上」的 bug。
      if (activeId.value === convID) checkpoints.value = list ?? []
    } catch {
      // 拉不到回滚点不该弹错：它是附加能力（比如老库还没迁移完），
      // 拿它打扰正常对话不值得，卡片上少一个按钮即可。
      // 但同样要校验会话：切到 B 之后 A 的请求失败，不能把 B 已拿到的回滚点清掉。
      if (activeId.value === convID) checkpoints.value = []
    }
  }

  // inspectCheckpoint 展开某一步时按需拉取它的前后对比。
  //
  // 不随列表一起拉：一次会话可能有几十个快照、每个几 MB，全读进来会让时间线
  // 打开的瞬间卡住，而用户多半只想看最近改的那一步。失败只在该条内联提示，
  // 不弹 toast——这是附加的查看能力，不该打断正常对话。
  async function inspectCheckpoint(cp: AICheckpointView) {
    if (cpDiffs.value[cp.seq] || cpDiffLoading.value[cp.seq] || !activeId.value) return
    cpDiffLoading.value[cp.seq] = true
    try {
      const data = unwrap<AICheckpointDiffView>(await AIReadCheckpointDiff(activeId.value, cp.seq))
      if (activeId.value) cpDiffs.value[cp.seq] = data ?? undefined
    } catch {
      // 组件内已有「读取失败」占位；这里不弹 toast，避免查看动作干扰对话。
    } finally {
      cpDiffLoading.value[cp.seq] = false
    }
  }

  // cpForCall 这条工具调用有没有对应的回滚点。
  //
  // 按 tool_call_id 匹配而不是「取最近一个」：一轮里可能并发改两个文件，
  // 按时间取会让按钮挂到错的那张卡片上——而那个按钮的后果是直接改磁盘。
  function cpForCall(tc: AIToolCall): AICheckpointView | undefined {
    if (!tc.id) return undefined
    return checkpoints.value.find((c) => c.tool_call_id === tc.id)
  }

  // restoreCheckpoint 把文件退回到某一步之前。
  //
  // 必须二次确认，且把「哪些文件会变」写进确认文案：这是整个 AI 页里唯一
  // 一个不经过模型、直接覆盖磁盘现有内容的按钮。
  async function restoreCheckpoint(cp: AICheckpointView) {
    const names = cp.files.map((f) => shortPath(f.path)).join('、')
    // 回滚是「退回到这一步之前」，会连带撤销它之后的步骤。这个数字必须摆在确认框里：
    // 用户点的是「第 3 个点」，但如果后面还有 5 步，实际被撤销的是 6 步。
    const steps = checkpoints.value.filter((c) => c.seq >= cp.seq).length || 1
    if (!(await toast.confirm(t('aiCheckpointConfirm', { n: steps, files: names })))) return
    try {
      const res = unwrap<{ restored: number; note?: string }>(await AIRestoreCheckpoint(activeId.value, cp.seq))
      toast.success(res?.note || t('aiCheckpointDone', { n: res?.restored ?? 0 }))
      // 文件内容变了：卡片上的「+N/-M」与工具结果已经与磁盘不符，
      // 重拉消息让界面回到与事实一致的状态（否则用户会对着旧 diff 判断）。
      if (activeId.value) {
        await reloadMessages(activeId.value)
        void loadCheckpoints(activeId.value)
      }
    } catch (e) {
      reportError(e, 'AIPage.restoreCheckpoint')
    }
  }

  return {
    checkpoints, cpTimelineOpen, cpDiffs, cpDiffLoading,
    loadCheckpoints, inspectCheckpoint, cpForCall, restoreCheckpoint,
  }
}
