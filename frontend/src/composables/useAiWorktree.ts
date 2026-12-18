// 隔离工作区（git worktree）：开关、分支下拉、勾选/切换与移除。
//
// 状态分两层，别合并：
//   · worktreeEnabled / worktreeBranch —— 「这条消息要不要开、基于哪条分支」，
//     只在**还没开**时有意义，随发送带给后端。
//   · 会话上的 worktree_path —— 「这条任务已经在工作区里跑了」，由后端落库。
// 一旦第二条成立，后端后续每个轮次都复用同一个工作区，与开关无关
// （关开关不等于拆工作区，拆要走显式移除）。
import { computed, ref } from 'vue'
import type { ComputedRef, Ref } from 'vue'
import { AIGitBranches, AIWorktreeRemove } from '../../bindings/quickdock/services/ai/aiservice'
import { unwrap } from '../utils/api'
import { getErrorMessage } from '../utils/error'
import { logErr } from '../utils/logger'
import { reportError } from '../utils/reportError'
import type { AIConversation } from '../types/ai'
import type { ToastAPI } from '../types'

export interface AiWorktreeDeps {
  activeId: Ref<string>
  effectiveDir: ComputedRef<string>
  gitBranch: Ref<string>
  /** 当前打开的会话（延迟读取：调用点在 activeConv 声明之前） */
  getActiveConv: () => AIConversation | null
  convCwd: Ref<string>
  toast: ToastAPI
  t: (key: string, named?: Record<string, unknown>) => string
  loadConversations: () => Promise<void>
}

export function useAiWorktree(deps: AiWorktreeDeps) {
  const { activeId, effectiveDir, gitBranch, getActiveConv, convCwd, toast, t, loadConversations } = deps

  const worktreeEnabled = ref(false)
  const worktreeBranch = ref('')
  const worktreeBranches = ref<string[]>([])
  const worktreeBranchOpen = ref(false)

  const worktreeActive = computed(() => !!(getActiveConv()?.worktree_path || '').trim())
  const worktreePath = computed(() => (getActiveConv()?.worktree_path || '').trim())

  async function loadWorktreeBranches() {
    const dir = effectiveDir.value.trim()
    if (!dir) { worktreeBranches.value = []; return }
    try {
      const data = unwrap(await AIGitBranches(dir)) as { branches?: string[] } | null
      worktreeBranches.value = data?.branches || []
    } catch (e) {
      // 拉不到分支只是下拉空着，不该打断输入
      logErr('AIPage:loadWorktreeBranches', e)
      worktreeBranches.value = []
    }
  }

  /** 勾选/取消 Worktree：勾上时顺手把分支预置成当前分支并拉一次列表。 */
  function onWorktreeToggle(on: boolean) {
    worktreeEnabled.value = on
    worktreeBranchOpen.value = false
    if (on) {
      if (!worktreeBranch.value) worktreeBranch.value = gitBranch.value
      void loadWorktreeBranches()
    }
  }

  function toggleWorktreeBranch() {
    worktreeBranchOpen.value = !worktreeBranchOpen.value
    if (worktreeBranchOpen.value) void loadWorktreeBranches()
  }

  function pickWorktreeBranch(name: string) {
    worktreeBranch.value = name
    worktreeBranchOpen.value = false
  }

  /**
   * 移除这条任务的工作区。
   *
   * 后端在「有未提交改动」时默认拒绝，前端拿到拒绝后必须再问一次——工作区里可能
   * 是模型刚写了一半的代码，静默 force 删掉等于替用户做了「这些改动不要了」的决定。
   */
  async function removeWorktree() {
    const id = activeId.value
    if (!id) return
    try {
      unwrap(await AIWorktreeRemove(id, false))
      toast.success(t('aiWorktreeRemoved'))
    } catch (e) {
      const msg = getErrorMessage(e)
      if (!(await toast.confirm(msg + '\n\n' + t('aiWorktreeForceConfirm')))) return
      try {
        const data = unwrap(await AIWorktreeRemove(id, true)) as { cwd?: string } | null
        if (data?.cwd) convCwd.value = data.cwd
        toast.success(t('aiWorktreeRemoved'))
      } catch (e2) {
        reportError(e2, 'AIPage:removeWorktree')
        return
      }
    }
    // 工作区没了，会话上的 cwd 与记录都变了：重拉列表让 chips 立刻回到「可再开」状态
    void loadConversations()
    worktreeEnabled.value = false
    worktreeBranch.value = ''
  }

  return {
    worktreeEnabled, worktreeBranch, worktreeBranches, worktreeBranchOpen,
    worktreeActive, worktreePath,
    loadWorktreeBranches, onWorktreeToggle, toggleWorktreeBranch, pickWorktreeBranch, removeWorktree,
  }
}
