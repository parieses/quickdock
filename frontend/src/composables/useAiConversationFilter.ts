// AI 侧栏的搜索 / 分组 / 工作区过滤，以及后端正文命中搜索。
//
// 标题匹配是内存里一次 includes，正文命中走 AISearchMessages（300ms 去抖 + 代数
// 丢弃过期响应）。从 AIPage 抽出后页面只负责渲染与工作区过滤值的绑定。
import { computed, ref, watch } from 'vue'
import type { Ref } from 'vue'
import { AISearchMessages } from '../../bindings/quickdock/services/ai/aiservice'
import { unwrap } from '../utils/api'
import { getErrorMessage } from '../utils/error'
import {
  WORKSPACE_ALL, effectiveWorkspaceDir, workspaceMatches,
} from '../utils/aiWorkspace'
import type { AIConvHit, AIConversation, AISpace } from '../types/ai'

export interface AiConversationFilterDeps {
  conversations: Ref<AIConversation[]>
  spaces: Ref<AISpace[]>
  convDir: (c: AIConversation) => string
  pageError: Ref<string>
  pageErrorRetry: Ref<(() => void) | null>
}

export function useAiConversationFilter(deps: AiConversationFilterDeps) {
  const { conversations, spaces, convDir, pageError, pageErrorRetry } = deps

  const convQuery = ref('')
  const FOLD_TASKS = 10
  const FOLD_SPACES = 8
  const FOLD_SPACE_TASKS = 8

  const tasksOpen = ref(true)
  const spacesOpen = ref(true)
  const tasksExpanded = ref(false)
  const spacesExpanded = ref(false)
  const expandedSpaceTasks = ref<string[]>([])

  function matchConv(c: AIConversation, q: string): boolean {
    return (c.title || '').toLowerCase().includes(q)
  }

  // 工作区筛选：按「这条会话实际在哪个目录干活」过滤侧栏。
  const workspaceFilter = ref(WORKSPACE_ALL)
  function convInWorkspace(c: AIConversation): boolean {
    return workspaceMatches(effectiveWorkspaceDir(convDir(c), c.id), workspaceFilter.value)
  }

  const taskConversations = computed(() => {
    const q = convQuery.value.trim().toLowerCase()
    return conversations.value.filter((c) => !(c.space_id || '').trim() && convInWorkspace(c) && (!q || matchConv(c, q)))
  })

  const shownSpaces = computed(() => {
    const q = convQuery.value.trim().toLowerCase()
    const wsActive = workspaceFilter.value !== WORKSPACE_ALL
    const out: { space: AISpace; tasks: AIConversation[] }[] = []
    for (const s of spaces.value) {
      const tasks = conversations.value.filter((c) => (c.space_id || '') === s.id && (!wsActive || convInWorkspace(c)))
      const selfHit = !q || (s.name || '').toLowerCase().includes(q)
      const hits = q ? tasks.filter((c) => matchConv(c, q)) : tasks
      if (!q) {
        if (!wsActive || tasks.length) out.push({ space: s, tasks })
        continue
      }
      if (selfHit && (!wsActive || hits.length)) out.push({ space: s, tasks })
      else if (hits.length) out.push({ space: s, tasks: hits })
    }
    return out
  })

  const visibleSpaces = computed(() =>
    spacesExpanded.value ? shownSpaces.value : shownSpaces.value.slice(0, FOLD_SPACES))

  function spaceTasksShown(g: { space: AISpace; tasks: AIConversation[] }): AIConversation[] {
    return expandedSpaceTasks.value.includes(g.space.id) ? g.tasks : g.tasks.slice(0, FOLD_SPACE_TASKS)
  }

  function toggleSpaceTasks(id: string) {
    expandedSpaceTasks.value = expandedSpaceTasks.value.includes(id)
      ? expandedSpaceTasks.value.filter((x) => x !== id)
      : [...expandedSpaceTasks.value, id]
  }

  const totalMatched = computed(() =>
    taskConversations.value.length + shownSpaces.value.reduce((n, s) => n + s.tasks.length, 0))

  watch(convQuery, () => {
    tasksExpanded.value = false
    spacesExpanded.value = false
  })

  // ---- 正文搜索 ----
  const msgHits = ref<AIConvHit[]>([])
  const msgHitsOpen = ref(true)
  const msgHitsLoading = ref(false)
  let msgSearchTimer: ReturnType<typeof setTimeout> | undefined
  let msgSearchGen = 0

  async function runMsgSearch(kw: string) {
    const gen = ++msgSearchGen
    msgHitsLoading.value = true
    try {
      const list = unwrap<AIConvHit[]>(await AISearchMessages(kw, 20)) ?? []
      if (gen === msgSearchGen) msgHits.value = list
    } catch (e) {
      if (gen === msgSearchGen) {
        msgHits.value = []
        pageError.value = getErrorMessage(e)
        pageErrorRetry.value = () => { void runMsgSearch(kw) }
      }
    } finally {
      if (gen === msgSearchGen) msgHitsLoading.value = false
    }
  }

  // 300ms 去抖：逐字符发请求会在长会话库上把读锁打满。
  watch(convQuery, (v) => {
    const kw = v.trim()
    if (msgSearchTimer) clearTimeout(msgSearchTimer)
    msgHitsOpen.value = true
    if (kw.length < 2) {
      msgSearchGen++
      msgHits.value = []
      msgHitsLoading.value = false
      return
    }
    msgSearchTimer = setTimeout(() => { void runMsgSearch(kw) }, 300)
  })

  function clearMsgSearchTimer() {
    if (msgSearchTimer) clearTimeout(msgSearchTimer)
  }

  return {
    convQuery,
    FOLD_TASKS, FOLD_SPACES, FOLD_SPACE_TASKS,
    tasksOpen, spacesOpen, tasksExpanded, spacesExpanded, expandedSpaceTasks,
    matchConv, workspaceFilter, convInWorkspace,
    taskConversations, shownSpaces, visibleSpaces, spaceTasksShown, toggleSpaceTasks, totalMatched,
    msgHits, msgHitsOpen, msgHitsLoading, runMsgSearch, clearMsgSearchTimer,
  }
}
