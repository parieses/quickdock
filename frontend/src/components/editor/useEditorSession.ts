// 编辑器窗口会话恢复：标签/根/光标的会话持久化、脏内容热退出副本、退出确认三选一。
//
// 这一组逻辑互相关联（会话恢复决定哪些标签先回来，恢复副本挂到已有标签上，退出时
// 保存全部再回话给 Go 侧），从 EditorPage 抽成独立 composable，页面只保留文件读写
// 与界面状态。
import { eventData } from '../../utils/eventData'
import { computed, ref } from 'vue'
import type { Ref } from 'vue'
import { Dialogs } from '@wailsio/runtime'
import {
  EditorGrant, EditorQuitDecision, EditorRecoveryDrop, EditorRecoveryDropAll,
  EditorRecoveryList, EditorRecoverySave, EditorRecoveryTake, EditorSave,
  EditorSessionLoad, EditorSessionSave, EditorSetDirtyCount,
} from '../../../bindings/quickdock/services/editor/editorservice'
import type { EditorTab, SessionData } from './editorTypes'
import { unwrap } from '../../utils/api'
import { baseName, dirOf, samePath } from '../../utils/editorPath'
import { log } from '../../utils/logger'
import { reportError } from '../../utils/reportError'
import type { ToastAPI } from '../../types'

export interface EditorSessionDeps {
  tabs: Ref<EditorTab[]>
  active: Ref<number>
  current: Ref<EditorTab | undefined>
  currentPath: Ref<string>
  roots: Ref<string[]>
  root: Ref<string>
  restoring: Ref<boolean>
  openAt: (path: string, line?: number, silent?: boolean) => void | Promise<void>
  pushRoot: (d: string) => void
  load: (tab: EditorTab) => void | Promise<void>
  save: (tab: EditorTab) => void | Promise<void>
  toast: ToastAPI
  t: (key: string, named?: Record<string, unknown>) => string
}

interface RecoveryItem {
  path: string
  name: string
  savedAt: string
  size: number
  baseSize: number
  baseModTime: string
  encoding: string
  eol: string
  /** same / changed / missing / unknown */
  diskState: string
}

interface RecoveryRecord extends RecoveryItem {
  baseDigest: string
  content: string
}

export function useEditorSession(deps: EditorSessionDeps) {
  const { tabs, active, current, currentPath, roots, root, restoring, openAt, pushRoot, load, save, toast, t } = deps
  const dirtyTabs = computed(() => tabs.value.filter((t) => isDirtyTab(t)))

  // ---- 会话恢复 ----
  async function restoreSession() {
    restoring.value = true
    try {
      const ses = unwrap<SessionData>(await EditorSessionLoad())
      if (!ses) return
      // 并行恢复：openAt 在第一个 await 之前同步 push 标签，map 的调用顺序就是
      // 标签顺序；每个文件各自读盘，不再串行等 N 次 IPC。
      const list: Array<{ path: string; line?: number }> = ses.tabs ?? []
      await Promise.all(list.map((tb) => openAt(tb.path, tb.line ?? 0, true)))
      if (tabs.value.length) {
        active.value = Math.min(Math.max(0, ses.active ?? 0), tabs.value.length - 1)
      }
      const wanted = ses.roots?.length ? [...ses.roots] : []
      if (wanted.length) roots.value = wanted
      const activeDir = currentPath.value ? dirOf(currentPath.value) : ''
      const pickOne = wanted[0] || activeDir || ses.roots?.[0] || ''
      if (pickOne) {
        pushRoot(activeDir || pickOne)
        root.value = pickOne
      }
    } catch (e) {
      log.warn('Editor', 'restore session failed', e)
    } finally {
      restoring.value = false
    }
  }

  // ---- 脏内容的热退出恢复 ----
  const RECOVERY_DELAY = 2000
  let recoveryTimer = 0
  const recoveryWritten = new Map<string, string>()
  const recoveries = ref<RecoveryItem[]>([])
  const recoveryOpen = ref(false)
  const recoveryBusy = ref(false)

  /**
   * 纯布尔脏检查：只回答「这个标签有没有未保存的修改」，不做类型收窄。
   * 用于 filter / if 等布尔上下文，避免类型守卫在 || 取反时把 tab 收窄成 never。
   */
  function isDirtyTab(tab: EditorTab | undefined): boolean {
    return !!tab && !tab.diff && !tab.aiDiff && !tab.error && !tab.loading && !tab.readOnly && tab.content !== tab.saved
  }

  /** 类型守卫版：需要把 tab 收窄成 Tab 时用（如 scheduleRecovery 的入参） */
  function isDirty(tab: EditorTab | undefined): tab is EditorTab {
    return isDirtyTab(tab)
  }

  function scheduleRecovery(tab: EditorTab | undefined) {
    window.clearTimeout(recoveryTimer)
    if (!isDirty(tab)) return
    const target = tab
    recoveryTimer = window.setTimeout(() => void flushRecovery(target), RECOVERY_DELAY)
  }

  async function flushRecovery(tab: EditorTab) {
    // 未命名标签没有真实路径：恢复副本记在伪路径上，重启后也打不开。
    if (!isDirtyTab(tab) || tab.untitled) return
    if (recoveryWritten.get(tab.path) === tab.content) return
    try {
      await EditorRecoverySave(tab.path, tab.content, tab.digest, tab.size, tab.modTime, tab.encoding, tab.eol)
      recoveryWritten.set(tab.path, tab.content)
    } catch (e) {
      // 写副本失败不弹提示：它只是兜底，真正的保存路径一直是好的。
      log.warn('Editor', 'recovery save failed: ' + tab.path, e)
    }
  }

  /** 切标签 / 窗口失焦 / 卸载时立刻落一次，不等 debounce */
  async function flushRecoveryNow() {
    window.clearTimeout(recoveryTimer)
    await flushRecovery(current.value as EditorTab)
  }

  async function dropRecovery(path: string) {
    recoveryWritten.delete(path)
    try {
      await EditorRecoveryDrop(path)
    } catch (e) {
      log.warn('Editor', 'recovery drop failed: ' + path, e)
    }
  }

  async function loadRecoveries() {
    try {
      const r = unwrap<{ dir: string; items: RecoveryItem[] }>(await EditorRecoveryList())
      const items = r?.items ?? []
      if (!items.length) return
      recoveries.value = items
      recoveryOpen.value = true
    } catch (e) {
      log.warn('Editor', 'recovery list failed', e)
    }
  }

  async function onRecoveryRestore(item: RecoveryItem) {
    if (recoveryBusy.value) return
    recoveryBusy.value = true
    try {
      const rec = unwrap<RecoveryRecord>(await EditorRecoveryTake(item.path))
      if (!rec) throw new Error('empty result')
      const applied = item.diskState === 'missing' ? await restoreAs(rec) : await restoreInto(rec)
      if (!applied) return
      recoveries.value = recoveries.value.filter((x) => !samePath(x.path, item.path))
      await dropRecovery(rec.path)
      if (!recoveries.value.length) recoveryOpen.value = false
    } catch (e) {
      reportError(e, 'EditorPage.onRecoveryRestore')
    } finally {
      recoveryBusy.value = false
    }
  }

  async function restoreInto(rec: RecoveryRecord): Promise<boolean> {
    await openAt(rec.path)
    const tab = tabs.value.find((x) => samePath(x.path, rec.path))
    if (!tab) return false
    if (tab.error) await load(tab)
    if (tab.error) {
      toast.error(tab.error)
      return false
    }
    tab.content = rec.content
    // digest 用副本记的基线而不是刷新成磁盘现状：编辑期间磁盘若被别处改过，
    // 下次保存会撞上冲突弹层，而不是静默把别人的改动盖掉。
    if (rec.baseDigest) tab.digest = rec.baseDigest
    if (rec.encoding) tab.encoding = rec.encoding
    if (rec.eol) tab.eol = rec.eol
    active.value = tabs.value.indexOf(tab)
    recoveryWritten.set(tab.path, tab.content)
    toast.success(t('editorRecoveryRestored', { file: tab.name }))
    return true
  }

  async function restoreAs(rec: RecoveryRecord): Promise<boolean> {
    const raw = await Dialogs.SaveFile({
      Title: t('editorRecoverySaveAs'),
      Filename: rec.name,
      CanCreateDirectories: true,
    })
    const target = String(raw ?? '').trim()
    if (!target) return false
    await EditorGrant(target)
    await EditorSave(target, rec.content, '', rec.encoding || 'utf-8', rec.eol || 'lf')
    await openAt(target)
    toast.success(t('editorRecoveryRestored', { file: baseName(target) }))
    return true
  }

  async function onRecoveryDiscard(item: RecoveryItem) {
    recoveries.value = recoveries.value.filter((x) => !samePath(x.path, item.path))
    await dropRecovery(item.path)
    if (!recoveries.value.length) recoveryOpen.value = false
  }

  async function onRecoveryDiscardAll() {
    try {
      await EditorRecoveryDropAll()
    } catch (e) {
      log.warn('Editor', 'recovery drop all failed', e)
    }
    recoveryWritten.clear()
    recoveries.value = []
    recoveryOpen.value = false
  }

  function recoveryTime(iso: string): string {
    if (!iso) return ''
    const d = new Date(iso)
    if (Number.isNaN(d.getTime())) return iso
    return d.toLocaleString()
  }

  function sizeLabel(n: number): string {
    if (!n) return '0 B'
    if (n < 1024) return `${n} B`
    if (n < 1024 * 1024) return `${(n / 1024).toFixed(1)} KB`
    return `${(n / 1024 / 1024).toFixed(1)} MB`
  }

  // ---- 退出确认 ----
  const quitAsk = ref(false)
  const quitAskBusy = ref(false)
  const quitSaveProgress = ref<{ done: number; total: number } | null>(null)

  function syncDirtyCount(n: number) {
    void EditorSetDirtyCount(n).catch((e) => log.warn('Editor', 'sync dirty count failed', e))
  }

  function onQuitRequest(ev: unknown) {
    const body = eventData<{ dirty?: unknown }>(ev)
    const n = Number(body?.dirty ?? dirtyTabs.value.length)
    if (n <= 0) {
      // Go 侧只在计数 >0 时才发这条事件；走到这里说明计数已经过期。
      void EditorQuitDecision('quit')
      return
    }
    quitAsk.value = true
  }

  async function answerQuit(choice: 'quit' | 'cancel') {
    quitAsk.value = false
    try {
      await EditorQuitDecision(choice)
    } catch (e) {
      log.warn('Editor', 'quit decision failed', e)
    }
  }

  function onQuitCancel() { void answerQuit('cancel') }
  function onQuitDiscard() { void answerQuit('quit') }

  async function onQuitSaveAll() {
    if (quitAskBusy.value) return
    quitAskBusy.value = true
    const list = [...dirtyTabs.value]
    quitSaveProgress.value = { done: 0, total: list.length }
    try {
      for (const tab of list) {
        await save(tab)
        if (isDirtyTab(tab)) {
          // 没存上：冲突弹层已经弹出来了（或错误已 toast），退出先停下
          quitAsk.value = false
          await answerQuit('cancel')
          return
        }
        quitSaveProgress.value = { done: quitSaveProgress.value.done + 1, total: list.length }
      }
    } finally {
      quitAskBusy.value = false
      quitSaveProgress.value = null
    }
    await answerQuit('quit')
  }

  // ---- 会话保存 ----
  let saveTimer = 0
  let saving = false
  let saveDirty = false

  function scheduleSessionSave(delay = 600) {
    window.clearTimeout(saveTimer)
    saveTimer = window.setTimeout(() => void flushSession(), delay)
  }

  async function flushSession() {
    if (saving) {
      saveDirty = true
      return
    }
    saving = true
    try {
      const ordered = root.value
        ? [root.value, ...roots.value.filter((r) => !samePath(r, root.value))]
        : roots.value
      // 差异标签与未命名标签不进会话；过滤后必须重算 active。
      const savedTabs = tabs.value.filter((x) => !x.error && !x.diff && !x.aiDiff && !x.untitled)
      const savedActive = savedTabs.indexOf(current.value as EditorTab)
      const data: SessionData = {
        tabs: savedTabs.map((x) => ({ path: x.path, line: x.caret.line, col: x.caret.col })),
        active: savedActive >= 0 ? savedActive : 0,
        roots: ordered,
      }
      await EditorSessionSave(JSON.stringify(data))
    } catch (e) {
      log.warn('Editor', 'session save failed', e)
    } finally {
      saving = false
      if (saveDirty) {
        saveDirty = false
        scheduleSessionSave(200)
      }
    }
  }

  function onBeforeUnload() {
    void EditorSetDirtyCount(0).catch((e) => log.warn('Editor', 'reset dirty count failed', e))
  }

  return {
    isDirtyTab, isDirty, dirtyTabs,
    recoveryOpen, recoveryBusy, recoveries, recoveryTime, sizeLabel,
    scheduleRecovery, flushRecovery, flushRecoveryNow, dropRecovery, loadRecoveries,
    onRecoveryRestore, onRecoveryDiscard, onRecoveryDiscardAll,
    quitAsk, quitAskBusy, quitSaveProgress,
    syncDirtyCount, onQuitRequest, onQuitCancel, onQuitDiscard, onQuitSaveAll,
    restoreSession, scheduleSessionSave, flushSession, onBeforeUnload,
    clearRecoveryTimer: () => window.clearTimeout(recoveryTimer),
    clearSessionTimer: () => window.clearTimeout(saveTimer),
  }
}
