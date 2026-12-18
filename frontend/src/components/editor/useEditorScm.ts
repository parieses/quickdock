// 编辑器源代码管理（SCM）：git 状态探测、暂存/提交/分支/推拉/冲突/贮藏全部动作。
//
// 状态与动作从 EditorPage.vue 抽出（原先 ~480 行）：页面只需要把结果传给
// EditorScmPane / 状态栏，并接住「被改的文件」回调做标签重读与删除收口。
import { computed, ref } from 'vue'
import type { Ref } from 'vue'
import {
  GitBranches, GitCheckout, GitCommit, GitCommitAmend, GitCommitMessageAI, GitConflictAbort,
  GitConflictContinue, GitConflictState, GitCreateBranch, GitDeleteBranch, GitDiscardChanges, GitFetch,
  GitLog, GitMerge, GitPull, GitPush, GitRepoRoot, GitRepoStatus, GitStage, GitStashApply,
  GitStashDrop, GitStashList, GitStashPop, GitStashSave, GitUnstage,
} from '../../../bindings/quickdock/services/git/gitservice'
import { unwrap } from '../../utils/api'
import { getErrorMessage } from '../../utils/error'
import { samePath } from '../../utils/editorPath'
import { log } from '../../utils/logger'
import { reportError } from '../../utils/reportError'
import { scmHasConflicts, scmRelInRoot } from '../../utils/editorScm'
import type { ScmBranches, ScmCommit, ScmConflictState, ScmStatus, ScmStash, TreeMutation } from './editorTypes'
import type { ToastAPI } from '../../types'

export interface EditorScmDeps {
  root: Ref<string>
  t: (key: string, named?: Record<string, unknown>) => string
  toast: ToastAPI
  /** 冲突继续/放弃、放弃更改、贮藏恢复后重读干净的已打开标签 */
  onReplacedInFiles: (paths: string[]) => Promise<void>
  /** 放弃未跟踪文件时按删除口径关闭标签（脏标签保留标黄点） */
  onTreeMutated: (p: TreeMutation) => void
  /** 测试注入用：替换状态探测的两个绑定，不传就用生成的 Wails 绑定 */
  git?: { GitRepoStatus?: typeof GitRepoStatus; GitRepoRoot?: typeof GitRepoRoot }
}

export function useEditorScm(deps: EditorScmDeps) {
  const { root, t, toast, onReplacedInFiles, onTreeMutated } = deps

  /**
   * 当前目录的 git 状态。放在页面而不是 SCM 面板里：活动栏角标要显示改动数，
   * 而面板只在切到那个视图时才挂载——请求跟着页面走，角标和列表才共用一次查询。
   */
  const scm = ref<ScmStatus | null>(null)
  const scmLoading = ref(false)
  const scmError = ref('')
  /** 当前根不是 git 仓库（或没装 git）时置 false：之后不再为它反复 spawn git */
  const scmRepo = ref(true)
  /** 当前根所属仓库的顶层目录：status 的路径相对它，树根可能只是它的子目录 */
  const scmRepoRoot = ref('')
  /**
   * 冲突态（merge / rebase / cherry-pick / revert 被打断时非 null）。
   * 只在 status 出现未合并码、或上一轮已是冲突态（例如冲突都暂存了只剩「继续」）时才查，
   * 不跟着每次保存都多 spawn 两条 git。
   */
  const scmConflict = ref<ScmConflictState | null>(null)
  /** 改动数：活动栏角标 */
  const scmCount = computed(() => scm.value?.changes.length ?? 0)
  /**
   * 状态栏的分支读数：`main ↑2 ↓1`（ahead/behind 为 0 时不显示）。
   * 数据就在 scm 里（每次 loadScm 一起拿到），状态栏常显不必等切到 SCM 面板。
   */
  const branchLabel = computed(() => {
    const s = scm.value
    if (!s?.branch) return ''
    let out = s.branch
    if (s.ahead > 0) out += ` ↑${s.ahead}`
    if (s.behind > 0) out += ` ↓${s.behind}`
    return out
  })
  let scmTimer = 0

  /**
   * 读一次当前根的 git 状态。
   *
   * GitRepoStatus 在「不是仓库 / 没装 git」时也返回成功：错误写在 data.error 里。
   * 所以「不是仓库」要按文案归类后关掉 scmRepo，否则在普通目录里每存一次文件
   * 都会 spawn 一次 git 再拿一遍同样的错。手动刷新会把 scmRepo 打开（用户可能
   * 刚 git init 过）。
   *
   * 同时要一次仓库顶层：status 里的路径是**相对仓库顶层**的，而树根可能只是仓库的
   * 一个子目录（打开某个文件时树根就是它所在目录）。映射与越界过滤见 utils/editorScm。
   */
  async function loadScm() {
    const r = root.value
    if (!r) {
      scm.value = null
      scmError.value = ''
      return
    }
    if (!scmRepo.value) return
    scmLoading.value = true
    try {
      const statusFn = deps.git?.GitRepoStatus ?? GitRepoStatus
    const rootFn = deps.git?.GitRepoRoot ?? GitRepoRoot
    const [st, rr] = await Promise.all([statusFn(r), rootFn(r)])
      const info = unwrap<ScmStatus>(st)
      const top = unwrap<{ root?: string }>(rr)
      const repoRoot = top?.root || r
      scmRepoRoot.value = repoRoot
      // 只留树根之下的改动：别的目录点开必然「未授权」，列出来只是噪音
      const changes = (info?.changes ?? []).filter((c) => scmRelInRoot(r, repoRoot, c.path) !== '')
      scm.value = info ? { ...info, changes } : null
      scmError.value = info?.error ?? ''
      // 冲突要按整个仓库看（不能只看树根过滤后的 changes）：未合并码出现、或上一轮
      // 仍在冲突态时，才再问一次详情。冲突详情里的 path 是仓库相对路径。
      const unmerged = scmHasConflicts(info?.changes)
      if (info && (unmerged || scmConflict.value?.active)) {
        try {
          scmConflict.value = unwrap<ScmConflictState>(await GitConflictState(repoRoot))
        } catch (e) {
          scmConflict.value = null
          log.warn('Editor', 'load conflict state failed', e)
        }
      } else {
        scmConflict.value = null
      }
      const msg = (info?.error ?? '').toLowerCase()
      if (msg.includes('not a git repository') || msg.includes('not a repository')) {
        scmRepo.value = false
      }
    } catch (e) {
      scmError.value = getErrorMessage(e)
    } finally {
      scmLoading.value = false
    }
  }

  /** 改动是「按需重查」：保存/新建/删除后 delay 一次，连续操作只跑最后一趟 */
  function scheduleScm(delay = 400) {
    window.clearTimeout(scmTimer)
    scmTimer = window.setTimeout(() => void loadScm(), delay)
  }

  /** 组件卸载时清掉待触发的 SCM 重查定时器 */
  function clearScmTimer() {
    window.clearTimeout(scmTimer)
  }

  /** 面板上的刷新按钮：重开一次探测，非仓库目录在 git init 之后也能立刻看到变化 */
  function refreshScm() {
    scmRepo.value = true
    scm.value = null
    void loadScm()
  }

  const scmErrorText = computed(() => (scmRepo.value ? scmError.value : t('editorScmNotRepo')))

  /**
   * —— 源代码管理的动作面：提交 / 暂存 / 分支 / 推拉，全部在编辑器窗口闭环 ——
   *
   * 全部复用主窗口 Git 页同一条 GitService 绑定（不画第二套口径），path 一律传
   * 仓库顶层：status 的 porcelain 路径相对顶层，stage/commit 在顶层执行才能命中
   * 子目录树根下的文件。
   */
  const scmBusy = ref(false)

  function scmGitPath(): string {
    return scmRepoRoot.value || root.value || ''
  }

  /** 有没有进过暂存区的改动：决定「提交」按钮是只提交暂存区还是整包提交 */
  const scmHasStaged = computed(() =>
    (scm.value?.changes ?? []).some((c) => {
      const f = c.status.charAt(0)
      return f !== ' ' && f !== '?' && f !== '!'
    }),
  )

  async function scmCommit(message: string): Promise<boolean> {
    const p = scmGitPath()
    const msg = message.trim()
    if (!p || !msg || scmBusy.value) return false
    scmBusy.value = true
    try {
      unwrap(await GitCommit(p, msg, !scmHasStaged.value))
      toast.success(t('editorScmCommitted'))
      scheduleScm(300)
      return true
    } catch (e) {
      reportError(e, 'EditorPage.scmCommit')
      return false
    } finally {
      scmBusy.value = false
    }
  }

  /** AI 生成提交信息（GitCommitMessageAI 自己选暂存区/全部改动）。失败静默返回空串，弹层留在面板输入框不动 */
  async function scmAiMessage(): Promise<string> {
    const p = scmGitPath()
    if (!p) return ''
    scmBusy.value = true
    try {
      const r = unwrap<{ message?: string }>(await GitCommitMessageAI(p))
      return r?.message ?? ''
    } catch (e) {
      reportError(e, 'EditorPage.scmAiMessage')
      return ''
    } finally {
      scmBusy.value = false
    }
  }

  async function scmStageFiles(files: string[], stage: boolean) {
    const p = scmGitPath()
    if (!p || !files.length) return
    try {
      unwrap(stage ? await GitStage(p, files) : await GitUnstage(p, files))
      scheduleScm(200)
    } catch (e) {
      reportError(e, 'EditorPage.scmStageFiles')
    }
  }

  async function scmBranchList(): Promise<ScmBranches | null> {
    const p = scmGitPath()
    if (!p) return null
    try {
      return unwrap<ScmBranches>(await GitBranches(p))
    } catch (e) {
      reportError(e, 'EditorPage.scmBranchList')
      return null
    }
  }

  async function scmCheckout(name: string): Promise<boolean> {
    const p = scmGitPath()
    if (!p || scmBusy.value) return false
    scmBusy.value = true
    try {
      unwrap(await GitCheckout(p, name))
      toast.success(t('editorScmCheckedOut', { name }))
      // 切分支会成片改磁盘：SCM 立刻重查；树与标签交给 4s 磁盘轮询与 stat 检测
      scheduleScm(100)
      return true
    } catch (e) {
      reportError(e, 'EditorPage.scmCheckout')
      return false
    } finally {
      scmBusy.value = false
    }
  }

  /** 新建分支 = create + checkout（与 Git 页/主流面板一致：建完就切过去） */
  async function scmCreateBranch(name: string): Promise<boolean> {
    const p = scmGitPath()
    if (!p || scmBusy.value) return false
    scmBusy.value = true
    try {
      unwrap(await GitCreateBranch(p, name, ''))
      unwrap(await GitCheckout(p, name))
      toast.success(t('editorScmCheckedOut', { name }))
      scheduleScm(100)
      return true
    } catch (e) {
      reportError(e, 'EditorPage.scmCreateBranch')
      return false
    } finally {
      scmBusy.value = false
    }
  }

  async function scmPull(): Promise<boolean> {
    const p = scmGitPath()
    if (!p || scmBusy.value) return false
    scmBusy.value = true
    try {
      unwrap(await GitPull(p))
      toast.success(t('editorScmPulled'))
      scheduleScm(100)
      return true
    } catch (e) {
      reportError(e, 'EditorPage.scmPull')
      return false
    } finally {
      scmBusy.value = false
    }
  }

  async function scmPush(): Promise<boolean> {
    const p = scmGitPath()
    if (!p || scmBusy.value) return false
    scmBusy.value = true
    try {
      // GitPush 自己兜底无上游的情况（自动 -u origin <branch>）
      unwrap(await GitPush(p))
      toast.success(t('editorScmPushed'))
      scheduleScm(100)
      return true
    } catch (e) {
      reportError(e, 'EditorPage.scmPush')
      return false
    } finally {
      scmBusy.value = false
    }
  }

  /** 合并分支到当前分支。冲突时 GitMerge 会失败、仓库停在合并中——重查状态后由冲突横幅接管 */
  async function scmMerge(branch: string) {
    const p = scmGitPath()
    if (!p || scmBusy.value) return
    scmBusy.value = true
    try {
      unwrap(await GitMerge(p, branch))
      toast.success(t('editorScmMerged', { name: branch }))
      scheduleScm(100)
    } catch (e) {
      reportError(e, 'EditorPage.scmMerge')
      // 冲突也会走这里：下一轮 loadScm 看到未合并码就会拉 GitConflictState
      scheduleScm(100)
    } finally {
      scmBusy.value = false
    }
  }

  /** 抓取远端引用（不改工作区，安全） */
  async function scmFetch() {
    const p = scmGitPath()
    if (!p || scmBusy.value) return
    scmBusy.value = true
    try {
      unwrap(await GitFetch(p))
      toast.success(t('editorScmFetched'))
      scheduleScm(100)
    } catch (e) {
      reportError(e, 'EditorPage.scmFetch')
    } finally {
      scmBusy.value = false
    }
  }

  /** 修改上次提交（amend）：message 为空 = 保留原提交信息（--no-edit） */
  async function scmAmend(message: string): Promise<boolean> {
    const p = scmGitPath()
    if (!p || scmBusy.value) return false
    scmBusy.value = true
    try {
      unwrap(await GitCommitAmend(p, message))
      toast.success(t('editorScmAmended'))
      scheduleScm(300)
      return true
    } catch (e) {
      reportError(e, 'EditorPage.scmAmend')
      return false
    } finally {
      scmBusy.value = false
    }
  }

  /**
   * 删除本地分支。返回 'unmerged' 时页面不 toast，由面板弹「强制删除」二次确认
   * （GitPage 同款两段式：-d 被拒先告知有未合并提交，再确认才 -D）。
   */
  async function scmDeleteBranch(name: string, force: boolean): Promise<'ok' | 'unmerged' | 'fail'> {
    const p = scmGitPath()
    if (!p || scmBusy.value) return 'fail'
    scmBusy.value = true
    try {
      unwrap(await GitDeleteBranch(p, name, force))
      toast.success(t('editorScmBranchDeleted', { name }))
      scheduleScm(100)
      return 'ok'
    } catch (e) {
      const msg = getErrorMessage(e)
      if (!force && msg.includes('未合并')) return 'unmerged'
      reportError(e, 'EditorPage.scmDeleteBranch')
      return 'fail'
    } finally {
      scmBusy.value = false
    }
  }

  /** 把远程分支检出为同名（去掉 remote 前缀）的本地跟踪分支并切过去 */
  async function scmCheckoutRemote(remote: string) {
    const p = scmGitPath()
    const slash = remote.indexOf('/')
    const local = slash > 0 ? remote.slice(slash + 1) : remote
    if (!p || !local || scmBusy.value) return
    scmBusy.value = true
    try {
      // GitCreateBranch 本身就是 checkout -b name from：起点是远程跟踪分支时 git 会自动建立跟踪
      unwrap(await GitCreateBranch(p, local, remote))
      toast.success(t('editorScmCheckedOut', { name: local }))
      scheduleScm(100)
    } catch (e) {
      reportError(e, 'EditorPage.scmCheckoutRemote')
    } finally {
      scmBusy.value = false
    }
  }

  /** 冲突全部解决并暂存后，继续被冲突打断的 merge / rebase / cherry-pick / revert */
  async function scmConflictContinue() {
    const p = scmGitPath()
    if (!p || scmBusy.value) return
    const files = (scmConflict.value?.files ?? []).map((f) => scmAbsOfRepoRel(f.path))
    scmBusy.value = true
    try {
      unwrap(await GitConflictContinue(p))
      toast.success(t('editorScmConflictContinued'))
      await onReplacedInFiles(files)
      scheduleScm(150)
    } catch (e) {
      reportError(e, 'EditorPage.scmConflictContinue')
      scheduleScm(100)
    } finally {
      scmBusy.value = false
    }
  }

  /** 退出被冲突打断的流程，回到操作前（面板已做二次确认） */
  async function scmConflictAbort() {
    const p = scmGitPath()
    if (!p || scmBusy.value) return
    const files = (scmConflict.value?.files ?? []).map((f) => scmAbsOfRepoRel(f.path))
    scmBusy.value = true
    try {
      unwrap(await GitConflictAbort(p))
      toast.success(t('editorScmConflictAborted'))
      await onReplacedInFiles(files)
      scheduleScm(150)
    } catch (e) {
      reportError(e, 'EditorPage.scmConflictAbort')
      scheduleScm(100)
    } finally {
      scmBusy.value = false
    }
  }

  /** 仓库相对路径 → 绝对路径。分隔符跟 scmRepoRoot 走（Windows 下是反斜杠）。 */
  function scmAbsOfRepoRel(rel: string): string {
    const rp = scmRepoRoot.value || root.value || ''
    const sep = rp.includes('\\') ? '\\' : '/'
    return rp.replace(/[\\/]+$/, '') + sep + rel.replace(/\//g, sep)
  }

  /**
   * 放弃更改（GitDiscardChanges）：后端自己分未跟踪（git clean -f -d）/已跟踪
   * （git restore），includeStaged 固定 false——面板只对未暂存行提供放弃，已暂存的
   * 要先取消暂存再放弃，语义才干净。动作分两路收尾：被删的未跟踪文件按树删除口径
   * 关标签（脏标签保留标黄点），被还原的文件重读干净标签。
   */
  async function scmDiscard(rels: string[], untrackedAbs: string[]) {
    const p = scmGitPath()
    if (!p || !rels.length || scmBusy.value) return
    scmBusy.value = true
    try {
      unwrap(await GitDiscardChanges(p, rels, false))
      toast.success(t('editorScmDiscarded'))
      for (const abs of untrackedAbs) onTreeMutated({ deleted: abs })
      const restored = rels
        .map((r) => scmAbsOfRepoRel(r))
        .filter((abs) => !untrackedAbs.some((u) => samePath(u, abs)))
      await onReplacedInFiles(restored)
      scheduleScm(100)
    } catch (e) {
      reportError(e, 'EditorPage.scmDiscard')
    } finally {
      scmBusy.value = false
    }
  }

  /** 提交历史（面板折叠区展开时才请求）。null = 失败，面板显示自己的错误态 */
  async function scmLoadLog(): Promise<ScmCommit[] | null> {
    const p = scmGitPath()
    if (!p) return null
    try {
      return unwrap<ScmCommit[]>(await GitLog(p, 30))
    } catch {
      return null
    }
  }

  /** 贮藏清单。失败返回 null，面板显示错误态 */
  async function scmLoadStashes(): Promise<ScmStash[] | null> {
    const p = scmGitPath()
    if (!p) return null
    try {
      return unwrap<ScmStash[]>(await GitStashList(p))
    } catch {
      return null
    }
  }

  /** 贮藏当前全部改动（含未跟踪）。message 留空 = git 自动生成 WIP 文案 */
  async function scmStashSave() {
    const p = scmGitPath()
    if (!p || scmBusy.value) return
    scmBusy.value = true
    try {
      unwrap(await GitStashSave(p, '', true))
      toast.success(t('editorScmStashSaved'))
      scheduleScm(200)
    } catch (e) {
      reportError(e, 'EditorPage.scmStashSave')
    } finally {
      scmBusy.value = false
    }
  }

  /** 恢复贮藏：pop = 同时删掉条目。恢复会改磁盘，但改了哪些文件拿不到——
   *  打开的标签靠 stale 黄点提示，不强行重读（脏标签重读会丢内容） */
  async function scmStashApply(ref: string, pop: boolean) {
    const p = scmGitPath()
    if (!p || scmBusy.value) return
    scmBusy.value = true
    try {
      unwrap(await (pop ? GitStashPop(p, ref) : GitStashApply(p, ref)))
      toast.success(t(pop ? 'editorScmStashApplied' : 'editorScmStashSaved'))
      scheduleScm(200)
    } catch (e) {
      reportError(e, 'EditorPage.scmStashApply')
    } finally {
      scmBusy.value = false
    }
  }

  async function scmStashDrop(ref: string) {
    const p = scmGitPath()
    if (!p || scmBusy.value) return
    scmBusy.value = true
    try {
      unwrap(await GitStashDrop(p, ref))
      toast.success(t('editorScmStashDropped'))
      scheduleScm(200)
    } catch (e) {
      reportError(e, 'EditorPage.scmStashDrop')
    } finally {
      scmBusy.value = false
    }
  }


  return {
    scm, scmLoading, scmError, scmRepo, scmRepoRoot, scmConflict,
    scmCount, branchLabel, scmErrorText, scmBusy, scmHasStaged,
    scmAbsOfRepoRel, loadScm, scheduleScm, clearScmTimer, refreshScm,
    scmCommit, scmAiMessage, scmStageFiles, scmBranchList, scmCheckout,
    scmCreateBranch, scmPull, scmPush, scmMerge, scmFetch, scmAmend,
    scmDeleteBranch, scmCheckoutRemote, scmConflictContinue, scmConflictAbort,
    scmDiscard, scmLoadLog, scmLoadStashes, scmStashSave, scmStashApply, scmStashDrop,
  }
}
