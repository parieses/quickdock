// 编辑器窗口的全局快捷键分发：从 EditorPage 的 onKeydown 原样搬出。
//
// 只负责「按键 → 动作」的路由，所有动作仍由页面提供；焦点在本地终端里、
// 或编辑器内核已经 preventDefault 的按键一律放行，避免和 shell / CodeMirror 抢键。
import { onBeforeUnmount, onMounted } from 'vue'
import type { Ref } from 'vue'
import type { EditorTab } from './editorTypes'

export interface EditorShortcutDeps {
  hasRoot: () => boolean
  quickOpen: Ref<boolean>
  openAt: (path: string) => void | Promise<void>
  historyFor: Ref<string>
  tabs: Ref<EditorTab[]>
  active: Ref<number>
  current: Ref<EditorTab | undefined>
  saveAs: () => void | Promise<void>
  save: (tab: EditorTab) => void | Promise<void>
  newUntitled: () => void
  openFolderDialog: () => void | Promise<void>
  openFileDialog: () => void | Promise<void>
  gotoOutline: () => void
  closeTab: (tab: EditorTab) => void
  reopenClosed: () => void | Promise<void>
  sidebarOpen: Ref<boolean>
  openSearchPane: () => void
  openScmPane: () => void
  openReplace: () => void
  toggleTerminal: () => void
  newTerminal: () => void
  splitTerminal: () => void
}

export function useEditorShortcuts(deps: EditorShortcutDeps) {
  const {
    hasRoot, quickOpen, openAt, historyFor, tabs, active, current, saveAs, save,
    newUntitled, openFolderDialog, openFileDialog, gotoOutline, closeTab,
    reopenClosed, sidebarOpen, openSearchPane, openScmPane, openReplace,
    toggleTerminal, newTerminal, splitTerminal,
  } = deps

  function toggleQuickOpen() {
    if (!hasRoot()) return
    quickOpen.value = !quickOpen.value
  }

  function onQuickOpen(path: string) {
    quickOpen.value = false
    void openAt(path)
  }

  /** 循环切换标签。dir=1 下一个，-1 上一个。菜单里的「下一个/上一个标签」共用同一实现 */
  function switchTab(dir: number) {
    const n = tabs.value.length
    if (n < 2) return
    active.value = (active.value + dir + n) % n
  }

  function onKeydown(ev: KeyboardEvent) {
    // 焦点在本地终端里时，Ctrl+W / Ctrl+H / Ctrl+S 等是 shell 自己的控制字符，
    // 不能被下面的编辑器快捷键截走（否则在终端里按 Ctrl+W 会关标签页、Ctrl+H 变替换）。
    if (ev.target instanceof Element && ev.target.closest('.lt')) return
    // 编辑器内核已经消费的快捷键（CodeMirror 的 Mod-s 会 preventDefault 后继续冒泡到
    // window）：不再重放一次，否则 Ctrl+S 同时触发 @save 和这里，发出两次保存请求。
    if (ev.defaultPrevented) return
    // Esc 先让历史面板/弹层收起：面板铺满工作区，不关掉它用户没法回到编辑
    if (ev.key === 'Escape' && !ev.ctrlKey && !ev.metaKey) {
      if (historyFor.value) { historyFor.value = ''; return }
    }
    const mod = ev.ctrlKey || ev.metaKey
    if (!mod) return
    const k = (ev.key || '').toLowerCase()
    if (k === 's') {
      ev.preventDefault()
      // Ctrl+Shift+S = 另存为。必须排在 Ctrl+S 前面，否则会被后面的分支吃掉
      if (ev.shiftKey) void saveAs()
      else if (current.value) void save(current.value)
      return
    }
    if (k === 'n' && !ev.shiftKey) {
      ev.preventDefault()
      newUntitled()
      return
    }
    if (k === 'o') {
      ev.preventDefault()
      // Ctrl+Alt+O 打开文件夹；Ctrl+Shift+O 让给「转到符号」（VS Code 同键位）。
      if (ev.altKey) void openFolderDialog()
      else if (ev.shiftKey) gotoOutline()
      else void openFileDialog()
      return
    }
    if (k === 'w' && !ev.shiftKey) {
      ev.preventDefault()
      if (current.value) closeTab(current.value)
      return
    }
    if (k === 't' && ev.shiftKey) {
      // Ctrl+Shift+T：恢复最近关闭的标签。必须排在 Ctrl+T 之前
      ev.preventDefault()
      void reopenClosed()
      return
    }
    if (/^[1-9]$/.test(k) && !ev.shiftKey && !ev.altKey) {
      // Ctrl+1..8 是第 n 个标签，Ctrl+9 是最后一个
      ev.preventDefault()
      const i = k === '9' ? tabs.value.length - 1 : Number(k) - 1
      if (i >= 0 && i < tabs.value.length) active.value = i
      return
    }
    if (k === 'p' && !ev.shiftKey) {
      ev.preventDefault()
      toggleQuickOpen()
      return
    }
    if (k === 'b') {
      ev.preventDefault()
      sidebarOpen.value = !sidebarOpen.value
      return
    }
    // 终端面板：用 code 而非 key——Ctrl+Shift+` 在美式键盘上 key 是 ~，
    // 拿 key 判断会漏。Ctrl+` 显隐、Ctrl+Shift+` 新建、Ctrl+Shift+5 左右拆分。
    if (ev.code === 'Backquote') {
      ev.preventDefault()
      if (ev.shiftKey) newTerminal()
      else toggleTerminal()
      return
    }
    if (k === '5' && ev.shiftKey) {
      ev.preventDefault()
      splitTerminal()
      return
    }
    if (k === 'f' && ev.shiftKey) {
      ev.preventDefault()
      openSearchPane()
      return
    }
    if (k === 'g' && ev.shiftKey) {
      // Ctrl+Shift+G：源代码管理。WebView2 没有占用这条
      ev.preventDefault()
      openScmPane()
      return
    }
    if (k === 'h' && !ev.shiftKey) {
      // WebView2 默认把 Ctrl+H 当「历史」，不拦会整个页面跳走
      ev.preventDefault()
      openReplace()
      return
    }
    if (k === 'tab') {
      ev.preventDefault()
      switchTab(ev.shiftKey ? -1 : 1)
      return
    }
  }

  onMounted(() => window.addEventListener('keydown', onKeydown))
  onBeforeUnmount(() => window.removeEventListener('keydown', onKeydown))

  return { toggleQuickOpen, onQuickOpen, switchTab, onKeydown }
}
