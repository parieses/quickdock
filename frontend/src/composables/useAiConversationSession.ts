// 会话列表分页、消息窗口加载与切换会话的整套状态机。
//
// 从 AIPage 抽出：loadConversations / loadMessages / loadEarlierMessages / selectConv
// 彼此共享分页游标、代数防串台和草稿切换，放在页面里会继续膨胀；这里只通过 deps
// 拿页面状态与回调，不反向依赖组件。
import { nextTick, ref } from 'vue'
import type { Ref } from 'vue'
import {
  AIGetMessagesAround, AIGetMessagesPage, AIListConversationsPage, AIMarkConversationRead,
} from '../../bindings/quickdock/services/ai/aiservice'
import { unwrap } from '../utils/api'
import { getErrorMessage } from '../utils/error'
import { logErr } from '../utils/logger'
import { reportError } from '../utils/reportError'
import type { AIConversation, AIMessage } from '../types/ai'
import type { LiveBlock } from './useAiMarkdownBlocks'
import type { PlanCardState } from './useAiRuns'
import type { AIRun } from '../utils/aiRuns'

export interface AiConversationSessionDeps {
  conversations: Ref<AIConversation[]>
  activeId: Ref<string>
  messages: Ref<AIMessage[]>
  msgSwitching: Ref<boolean>
  convCwd: Ref<string>
  mode: Ref<string>
  permLevel: Ref<string>
  aiActive: Ref<string>
  aiProfiles: Ref<Array<{ id: string }>>
  convModel: Ref<string>
  worktreeEnabled: Ref<boolean>
  worktreeBranch: Ref<string>
  worktreeBranchOpen: Ref<boolean>
  pendingSpaceId: Ref<string>
  mentions: Ref<unknown[]>
  mentionItems: Ref<unknown[]>
  pageError: Ref<string>
  pageErrorRetry: Ref<(() => void) | null>
  checkpoints: Ref<unknown[]>
  convRunState: Ref<Record<string, 'running' | 'done' | 'error'>>
  msgListRef: Ref<{ ensureRendered: (id: string) => Promise<boolean> } | null>
  getLastActiveProfile: () => string
  runOf: (convId: string) => AIRun | undefined
  hydratePlanOf: (conv: { id: string; plan?: string } | null | undefined) => void
  parsePlanCard: (raw: string | undefined) => PlanCardState | null
  restorePermLevel: (conv?: { permission?: string; scene?: string; mode?: string }) => string
  restoreConvModel: (conv: AIConversation | undefined, profileId: string) => string
  stashComposerDraft: (convId: string) => void
  restoreComposerDraft: (convId: string) => void
  resolveMessageImages: (list: AIMessage[]) => void
  resetImagesFor: (list: AIMessage[]) => void
  pruneMessageBlocks: (list: AIMessage[]) => void
  pruneStatMap: (list: AIMessage[]) => void
  scrollToBottom: () => void
  scheduleMermaidScan: () => void
  renderLiveBlocks: (text: string, blocks: LiveBlock[]) => void
  followBottom: () => void
  loadCheckpoints: (convId: string) => void | Promise<void>
}

export function useAiConversationSession(deps: AiConversationSessionDeps) {
  const {
    conversations, activeId, messages, msgSwitching, convCwd, mode, permLevel, aiActive, aiProfiles,
    convModel, worktreeEnabled, worktreeBranch, worktreeBranchOpen, pendingSpaceId,
    mentions, mentionItems, pageError, pageErrorRetry, checkpoints, convRunState, msgListRef,
    getLastActiveProfile, runOf, hydratePlanOf, parsePlanCard, restorePermLevel, restoreConvModel,
    stashComposerDraft, restoreComposerDraft, resolveMessageImages, resetImagesFor,
    pruneMessageBlocks, pruneStatMap, scrollToBottom, scheduleMermaidScan, renderLiveBlocks,
    followBottom, loadCheckpoints,
  } = deps

  const CONV_PAGE_SIZE = 50
  const MSG_PAGE_SIZE = 50
  const convOffset = ref(0)
  const hasMoreConv = ref(false)
  const loadingMoreConv = ref(false)
  const olderCursor = ref(0)
  const hasMoreEarlier = ref(false)
  const loadingEarlier = ref(false)
  let messagesGen = 0
  let convSwitchGen = 0

  async function loadConversations() {
    try {
      const list = unwrap<AIConversation[]>(await AIListConversationsPage(CONV_PAGE_SIZE, 0)) ?? []
      convOffset.value = list.length
      hasMoreConv.value = list.length === CONV_PAGE_SIZE
      conversations.value = list
      for (const c of conversations.value) hydratePlanOf(c)
    } catch (e) {
      pageError.value = getErrorMessage(e)
      pageErrorRetry.value = () => { void loadConversations() }
    }
  }

  // 侧栏「加载更多」：往后翻一页并 append，按 id 去重。
  async function loadMoreConversations() {
    if (loadingMoreConv.value || !hasMoreConv.value) return
    loadingMoreConv.value = true
    try {
      const next = unwrap<AIConversation[]>(await AIListConversationsPage(CONV_PAGE_SIZE, convOffset.value)) ?? []
      const seen = new Set(conversations.value.map((c) => c.id))
      for (const c of next) {
        if (seen.has(c.id)) continue
        seen.add(c.id)
        conversations.value.push(c)
        hydratePlanOf(c)
      }
      convOffset.value += next.length
      hasMoreConv.value = next.length === CONV_PAGE_SIZE
    } catch (e) {
      reportError(e, 'AIPage.loadMoreConversations')
    } finally {
      loadingMoreConv.value = false
    }
  }

  async function loadMessages(convID: string, targetMsgId = '') {
    const gen = ++messagesGen
    olderCursor.value = 0
    hasMoreEarlier.value = false
    try {
      const msgs = targetMsgId
        ? unwrap<AIMessage[]>(await AIGetMessagesAround(convID, targetMsgId, MSG_PAGE_SIZE))
        : unwrap<AIMessage[]>(await AIGetMessagesPage(convID, MSG_PAGE_SIZE, 0))
      if (gen !== messagesGen) return
      const list = msgs ?? []
      olderCursor.value = list.length ? Number(list[0].row_id || 0) : 0
      hasMoreEarlier.value = olderCursor.value > 0 && (targetMsgId ? list.length > 0 : list.length >= MSG_PAGE_SIZE)
      resolveMessageImages(list)
      resetImagesFor(list)
      let sawMsgPlan = false
      for (const m of list) {
        if (m.role !== 'assistant') continue
        const raw = (m as unknown as { plan?: unknown }).plan
        if (typeof raw !== 'string' || !raw) continue
        const card = parsePlanCard(raw)
        ;(m as unknown as { plan_raw?: string }).plan_raw = raw
        m.plan = card ?? undefined
        if (card) sawMsgPlan = true
      }
      const convForPlan = conversations.value.find((c) => c.id === convID)
      const restored = parsePlanCard(convForPlan?.plan)
      if (restored && !sawMsgPlan) {
        for (let i = list.length - 1; i >= 0; i--) {
          const m = list[i]
          if (m.role === 'assistant') {
            if (!m.plan) m.plan = restored
            break
          }
        }
      }
      messages.value = list
    } catch (e) {
      if (gen !== messagesGen) return
      messages.value = []
      checkpoints.value = []
      pageError.value = getErrorMessage(e)
      pageErrorRetry.value = () => { void loadMessages(convID, targetMsgId) }
      reportError(e, 'AIPage.loadMessages')
      return
    }
    pruneMessageBlocks(messages.value)
    pruneStatMap(messages.value)
    scrollToBottom()
    scheduleMermaidScan()
  }

  // 「加载更早」：按游标（当前最旧一条的 row_id）精确向前翻一页。
  async function loadEarlierMessages() {
    const convID = activeId.value
    if (!convID || loadingEarlier.value || !hasMoreEarlier.value || olderCursor.value <= 0) return
    loadingEarlier.value = true
    const gen = messagesGen
    try {
      const page = unwrap<AIMessage[]>(await AIGetMessagesPage(convID, MSG_PAGE_SIZE, olderCursor.value)) ?? []
      if (gen !== messagesGen || activeId.value !== convID) return
      const existing = new Set(messages.value.map((m) => m.id))
      const older = page.filter((m) => !existing.has(m.id))
      if (older.length) {
        resolveMessageImages(older)
        messages.value = [...older, ...messages.value]
        olderCursor.value = Number(older[0].row_id || 0)
      }
      hasMoreEarlier.value = page.length >= MSG_PAGE_SIZE && olderCursor.value > 0
    } catch (e) {
      reportError(e, 'AIPage.loadEarlierMessages')
    } finally {
      loadingEarlier.value = false
    }
  }

  async function selectConv(id: string, msgId?: string) {
    const switchGen = ++convSwitchGen
    const fromConvId = activeId.value
    if (activeId.value !== id) msgSwitching.value = true
    activeId.value = id
    try {
      if (runOf(id)) convRunState.value[id] = 'running'
      else delete convRunState.value[id]
      const conv = conversations.value.find((c) => c.id === id)
      hydratePlanOf(conv)
      if (conv?.unread) {
        conv.unread = false
        void AIMarkConversationRead(id).catch((e) => logErr('ai:markRead', e))
      }
      convCwd.value = (conv?.cwd || '').trim()
      mode.value = (conv?.mode || 'chat').trim() || 'chat'
      permLevel.value = restorePermLevel(conv)
      const ownProfile = (conv?.profile_id || '').trim()
      aiActive.value = ownProfile && aiProfiles.value.some((p) => p.id === ownProfile)
        ? ownProfile
        : getLastActiveProfile()
      convModel.value = restoreConvModel(conv, aiActive.value)
      worktreeBranchOpen.value = false
      if ((conv?.worktree_path || '').trim()) {
        worktreeEnabled.value = true
        worktreeBranch.value = (conv?.worktree_branch || '').trim()
      } else {
        worktreeEnabled.value = false
        worktreeBranch.value = ''
      }
      pendingSpaceId.value = ''
      if (fromConvId !== id) {
        stashComposerDraft(fromConvId)
        restoreComposerDraft(id)
      } else {
        mentions.value = []
        mentionItems.value = []
      }
      pageError.value = ''
      await loadMessages(id, msgId || '')
      const back = runOf(id)
      if (back) {
        if (back.buf) { back.text += back.buf; back.buf = '' }
        if (back.reasonBuf) { back.reasoning += back.reasonBuf; back.reasonBuf = '' }
        renderLiveBlocks(back.text, back.blocks)
        scheduleMermaidScan()
        followBottom()
      }
      void loadCheckpoints(id)
      if (msgId) {
        await nextTick()
        const ok = await msgListRef.value?.ensureRendered(msgId)
        if (!ok) followBottom()
      }
    } finally {
      if (switchGen === convSwitchGen) {
        await nextTick()
        if (switchGen === convSwitchGen) msgSwitching.value = false
      }
    }
  }

  return {
    CONV_PAGE_SIZE, MSG_PAGE_SIZE,
    convOffset, hasMoreConv, loadingMoreConv, olderCursor, hasMoreEarlier, loadingEarlier,
    loadConversations, loadMoreConversations, loadMessages, loadEarlierMessages, selectConv,
  }
}
