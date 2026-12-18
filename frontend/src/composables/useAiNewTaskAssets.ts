// 新建任务落地页的目录/分支探测，以及输入框 + 面板依赖的技能、提示词、连接器、
// 引用文件与示例问题。从 AIPage 抽出后页面只保留发送与输入框状态。
import { computed, nextTick, ref, watch } from 'vue'
import type { ComputedRef, Ref } from 'vue'
import {
  AIGetExtServers, AIGetGitBranch, AIGetPrompts, AIGetSkills, AISetExtServerEnabled, AISuggestMentions,
} from '../../bindings/quickdock/services/ai/aiservice'
import { RevealInExplorer } from '../../bindings/quickdock/services/system/systemservice'
import { unwrap } from '../utils/api'
import { reportError } from '../utils/reportError'
import type { ToastAPI } from '../types'
import type { AIArtifact, AIConnector, AIMentionItem, AIPrompt, AISkill, AISpace } from '../types/ai'

export interface AiInputTarget {
  focus?: () => void
  insertSkill: (name: string) => void
  insertPromptText: (text: string) => void
  takeSelectedText: () => string
}

export interface MentionLike {
  kind: string
  name: string
  path?: string
}

export interface AiNewTaskAssetsDeps {
  convCwd: Ref<string>
  spaces: Ref<AISpace[]>
  mentions: Ref<MentionLike[]>
  lastMentions: Ref<MentionLike[]>
  convArtifacts: ComputedRef<AIArtifact[]>
  addMention: (it: AIMentionItem) => void
  removeMention: (index: number) => void
  inputTarget: () => AiInputTarget | null
  openSettings: (page: string) => void
  toast: ToastAPI
  t: (key: string, named?: Record<string, unknown>) => string
}

export function useAiNewTaskAssets(deps: AiNewTaskAssetsDeps) {
  const {
    convCwd, spaces, mentions, lastMentions, convArtifacts,
    addMention, removeMention, inputTarget, openSettings, toast, t,
  } = deps

  // ---- 新建任务（落地页）----
  const NEW_SPACE = '__new__'
  const newTaskSpace = ref('')
  const newTaskDir = ref('')

  // —— 当前目录的 git 分支（输入框下方实时显示）——
  const gitRepo = ref(false)
  const gitBranch = ref('')
  let gitSeq = 0
  async function loadGitBranch() {
    const dir = effectiveDir.value.trim()
    if (!dir) { gitRepo.value = false; gitBranch.value = ''; return }
    const seq = ++gitSeq
    try {
      const data = unwrap(await AIGetGitBranch(dir)) as { repo?: boolean; branch?: string } | null
      if (seq !== gitSeq) return
      gitRepo.value = !!data?.repo
      gitBranch.value = data?.branch || ''
    } catch {
      if (seq === gitSeq) { gitRepo.value = false; gitBranch.value = '' }
    }
  }
  const effectiveDir = computed(() => {
    const c = convCwd.value.trim()
    if (c) return c
    if (newTaskSpace.value === NEW_SPACE) return newTaskDir.value.trim()
    if (newTaskSpace.value) {
      const sp = spaces.value.find((s) => s.id === newTaskSpace.value)
      return (sp?.cwd || '').trim()
    }
    // 普通任务也能指定目录（见 resolveNewTaskTarget）；没选就是空 = 后端自动分配。
    return newTaskDir.value.trim()
  })
  watch(effectiveDir, loadGitBranch)
  // 离开「选目录新建空间」就清掉暂存的目录。
  watch(newTaskSpace, (v) => {
    if (v !== NEW_SPACE) newTaskDir.value = ''
  })

  // ---- 「+ 技能和连接器」----
  const plusOpen = ref(false)
  const skills = ref<AISkill[]>([])
  const skillsDir = ref('')
  const connectors = ref<AIConnector[]>([])
  const lastSkills = ref<string[]>([])

  function applySkills(data: { dir?: string; skills?: AISkill[] } | null) {
    if (!data) return
    skillsDir.value = data.dir || skillsDir.value
    skills.value = data.skills || []
  }

  async function loadSkills() {
    try {
      applySkills(unwrap(await AIGetSkills()) as { dir?: string; skills?: AISkill[] } | null)
    } catch (e) {
      reportError(e, 'AIPage.loadSkills')
    }
  }

  // ---- + 面板「引用」：和手打 @ 走同一条链路 ----
  const cwdMentionFiles = ref<AIMentionItem[]>([])

  const convFiles = computed<AIMentionItem[]>(() => {
    const map = new Map<string, AIMentionItem>()
    const add = (kind: string, name: string, path: string | undefined) => {
      if (!path) return
      const key = kind + '|' + path.replace(/\\/g, '/')
      if (!map.has(key)) map.set(key, { kind: kind as AIMentionItem['kind'], name, path })
    }
    for (const a of convArtifacts.value) add('file', a.name, a.path)
    for (const m of lastMentions.value) if (m.kind !== 'conv' && m.path) add(m.kind, m.name, m.path)
    for (const m of mentions.value) if (m.kind !== 'conv' && m.path) add(m.kind, m.name, m.path)
    return [...map.values()]
  })

  const pickedFilePaths = computed(() =>
    mentions.value.filter((m) => m.kind !== 'conv' && m.path).map((m) => m.path!),
  )

  async function loadMentionFiles() {
    cwdMentionFiles.value = []
    if (!convCwd.value) return
    try {
      cwdMentionFiles.value = unwrap<AIMentionItem[]>(await AISuggestMentions(convCwd.value, '')) || []
    } catch {
      // 与 useAiMention.loadMentionItems 同口径：这是状态不是错误，不弹提示。
    }
  }

  function onPickFile(it: AIMentionItem) {
    const i = mentions.value.findIndex(
      (m) => m.kind === it.kind && (m.path || '') === (it.path || ''),
    )
    if (i >= 0) removeMention(i)
    else addMention(it)
    plusOpen.value = false
    nextTick(() => inputTarget()?.focus?.())
  }

  // ---- 提示词库 ----
  const prompts = ref<AIPrompt[]>([])

  async function loadPrompts() {
    try {
      const data = unwrap(await AIGetPrompts()) as { prompts?: AIPrompt[] } | null
      prompts.value = data?.prompts || []
    } catch (e) {
      reportError(e, 'AIPage:loadPrompts')
    }
  }

  function expandPromptVars(content: string, selection: string): string {
    const d = new Date()
    const p = (n: number) => String(n).padStart(2, '0')
    const date = `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())}`
    const time = `${p(d.getHours())}:${p(d.getMinutes())}`
    const sel = selection.trim()
    let out = content.replace(/\{\{date\}\}/g, date).replace(/\{\{time\}\}/g, time)
    if (sel) out = out.replace(/\{\{selection\}\}/g, sel)
    return out
  }

  function onPickPrompt(p: AIPrompt) {
    plusOpen.value = false
    const target = inputTarget()
    if (!target) return
    target.insertPromptText(expandPromptVars(p.content, target.takeSelectedText()))
  }

  function managePrompts() {
    plusOpen.value = false
    openSettings('ai:prompts')
  }

  // 外部 MCP 服务器：+ 菜单只要「名字 / 状态 / 工具数」。
  function mapConnectors(raw: unknown): AIConnector[] {
    const list = Array.isArray(raw) ? raw : []
    return list.map((s) => {
      const o = s as {
        name?: string; status?: string; toolCount?: number; error?: string
        config?: { disabled?: boolean }
      }
      return {
        name: o.name || '',
        status: o.status || '',
        toolCount: o.toolCount || 0,
        disabled: !!o.config?.disabled || o.status === 'disabled',
        error: o.error || '',
      }
    })
  }

  async function loadConnectors() {
    try {
      connectors.value = mapConnectors(unwrap(await AIGetExtServers()))
    } catch (e) {
      reportError(e, 'AIPage.loadConnectors')
    }
  }

  async function togglePlus() {
    plusOpen.value = !plusOpen.value
    if (plusOpen.value) {
      await Promise.all([loadSkills(), loadConnectors(), loadPrompts(), loadMentionFiles()])
      return
    }
    nextTick(() => inputTarget()?.focus?.())
  }

  async function toggleConnector(c: AIConnector) {
    try {
      connectors.value = mapConnectors(unwrap(await AISetExtServerEnabled(c.name, c.disabled)))
    } catch (e) {
      reportError(e, 'AIPage.toggleConnector')
    }
  }

  async function installSkill() {
    plusOpen.value = false
    try {
      if (!skillsDir.value) await loadSkills()
      if (!skillsDir.value) return
      unwrap(await RevealInExplorer(skillsDir.value))
      toast.success(t('aiInstallSkillHint'))
    } catch (e) {
      reportError(e, 'AIPage.installSkill')
    }
  }

  function manageConnectors() {
    plusOpen.value = false
    openSettings('ai:mcp')
  }

  // 选中技能 = 在输入框里插一枚行内胶囊（插在光标处）。
  function onPickSkill(sk: AISkill) {
    inputTarget()?.insertSkill(sk.name)
  }

  // 落地页示例问题：选项池比实际展示多，每次落地页出现随机挑 4 个。
  const HERO_TIP_POOL = [
    'aiHeroTip1', 'aiHeroTip2', 'aiHeroTip3', 'aiHeroTip4',
    'aiHeroTip5', 'aiHeroTip6', 'aiHeroTip7', 'aiHeroTip8',
    'aiHeroTip9', 'aiHeroTip10',
  ]
  const HERO_TIPS_SHOWN = 4
  const heroTips = ref<string[]>([])
  function reshuffleHeroTips() {
    const pool = HERO_TIP_POOL
    const n = Math.min(HERO_TIPS_SHOWN, pool.length)
    const idxs = [...pool.keys()]
    for (let i = idxs.length - 1; i > 0; i--) {
      const j = Math.floor(Math.random() * (i + 1))
      ;[idxs[i], idxs[j]] = [idxs[j], idxs[i]]
    }
    heroTips.value = idxs.slice(0, n).map(i => pool[i])
  }
  reshuffleHeroTips()
  function shuffleHeroTips() { reshuffleHeroTips() }

  return {
    NEW_SPACE, newTaskSpace, newTaskDir, gitRepo, gitBranch, effectiveDir, loadGitBranch,
    plusOpen, skills, skillsDir, connectors, lastSkills, applySkills, loadSkills,
    cwdMentionFiles, convFiles, pickedFilePaths, loadMentionFiles, onPickFile,
    prompts, loadPrompts, expandPromptVars, onPickPrompt, managePrompts,
    mapConnectors, loadConnectors, togglePlus, toggleConnector, installSkill, manageConnectors,
    onPickSkill, heroTips, reshuffleHeroTips, shuffleHeroTips,
  }
}
