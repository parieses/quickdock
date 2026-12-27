import type { App, Directive } from 'vue'

/**
 * 键盘可达性与弹窗无障碍的全局能力。
 *
 * 为什么放在这里而不是每个组件各写一份：项目里有一批 `<div @click>` / `<span @click>`
 * 没有键盘语义，另有一批内联遮罩弹窗既没有焦点陷阱也没有 aria 标记。
 * 逐个改模板既容易漏，又会把同一段 Tab 循环复制到几十个文件里。
 *
 * 11-16 之后 `.modal-overlay` / `.modal-mask` / `.dl-modal-overlay` / `.qd-modal-overlay`
 * / `.ai-modal-overlay` / `.tool-modal-overlay` 这一批已经全部迁到 QdModal（自己带 v-dialog），
 * 白名单里对应条目随之删除 —— 留着只会让新写的同名遮罩悄悄绕过 v-dialog 又拿到一份陷阱。
 *
 * 焦点管理已收敛到这里：SshHostDialog / ItemEditor / SettingsModal 等原先各自接
 * useFocusTrap / useDialogFocus 的组件，现已统一走 v-dialog —— 首焦点跳过右上角
 * 关闭按钮的行为也并入了本文件（见 CLOSE_BUTTON）。不要再在新弹窗里接 composable，
 * 双重陷阱会让 Tab 跳两次、焦点归还两次。
 *
 * Esc 用「延后一帧兜底」而不是抢注册：项目已有 20+ 处组件级 / 页面级 Esc 链
 * （CommandPalette / GitPage / DownloadPage / AIPage …），再加一层同步 Esc 会导致
 * 「按一次关两层」。这里等组件自己的链先跑完，若弹窗仍在 DOM 中，才模拟一次
 * 点击遮罩（等价于用户点空白处）把它关掉 —— 这样只补真正缺 Esc 的弹窗。
 *
 * Esc 兜底的两个显式开关（写在遮罩元素上，由弹窗自己控制，不抢注册）：
 *   · data-qd-no-esc 或 data-qd-esc="off"：给「点遮罩不关闭」的弹窗用。命中时
 *     本兜底只保留焦点陷阱、不合成点击，关闭交给弹窗自己的按钮 / 链路。
 *   · data-qd-busy（弹窗自身带）或弹窗内任一带 aria-busy="true" 的元素：
 *     异步提交 / 加载中禁止合成关闭，防请求半途把弹窗关掉、用户以为丢了输入。
 */

const FOCUSABLE = [
  'button:not([disabled])',
  'a[href]',
  'input:not([disabled])',
  'select:not([disabled])',
  'textarea:not([disabled])',
  '[tabindex]:not([tabindex="-1"])',
].join(',')

/** 弹窗打开时优先聚焦表单控件，而不是常驻在右上角的关闭按钮。
 *  .challenge-mask（SshChallengeDialog）这类「打开即要输入」的弹窗尤其依赖它。
 *  hidden / disabled 不算；contenteditable 排除显式标 false 的容器。 */
const FORM_FOCUSABLE = [
  'input:not([type=hidden]):not([disabled])',
  'textarea:not([disabled])',
  'select:not([disabled])',
  '[contenteditable]:not([contenteditable="false"])',
].join(',')

/** 右上角关闭按钮：只影响「打开时的初始焦点」，Tab 循环里依然可达。
 *  从 focusTrap.ts 并入：SSH / 设置类弹窗的键盘用户预期光标先落在要填的东西上。 */
const CLOSE_BUTTON = [
  '.dialog-close', '.editor-close', '.close-btn', '.md-icon', '.hd-x',
  '.fd-x', '.batch-x', '.fp-x', '.qex-x', '.th-x',
].join(',')

function focusable(root: HTMLElement): HTMLElement[] {
  return Array.from(root.querySelectorAll<HTMLElement>(FOCUSABLE)).filter(
    (el) => el.getClientRects().length > 0,
  )
}

/** 模块级浮层栈：Tab 循环只作用于最上层，嵌套弹窗不会互相抢焦点。 */
const openDialogs: HTMLElement[] = []

interface DialogState {
  onKey: (e: KeyboardEvent) => void
  previous: HTMLElement | null
}

const STATE = '__qdDialogState'

function attachDialog(el: HTMLElement) {
  if ((el as StatefulEl)[STATE]) return
  if (!el.hasAttribute('role')) el.setAttribute('role', 'dialog')
  if (!el.hasAttribute('aria-modal')) el.setAttribute('aria-modal', 'true')

  const previous = document.activeElement as HTMLElement | null
  openDialogs.push(el)

  requestAnimationFrame(() => {
    const list = focusable(el)
    const form = Array.from(el.querySelectorAll<HTMLElement>(FORM_FOCUSABLE)).filter(
      (n) => n.getClientRects().length > 0,
    )
    // 没有表单控件时，首焦点跳过右上角关闭按钮，落在弹窗主体第一个可交互元素。
    // Tab 循环仍用完整的 list —— 关闭按钮对键盘用户照样可达。
    const target = form[0] ?? list.find((n) => !n.closest(CLOSE_BUTTON)) ?? list[0]
    if (target) target.focus()
    else {
      el.setAttribute('tabindex', '-1')
      el.focus()
    }
  })

  const onKey = (e: KeyboardEvent) => {
    if (openDialogs[openDialogs.length - 1] !== el) return
    if (e.key === 'Escape') {
      if (e.isComposing || e.keyCode === 229) return
      // 不 preventDefault、不 stopPropagation：先让组件自己的 Esc 链处理。
      // 下一帧弹窗还在，说明这一层没人管，才模拟点遮罩关闭（@click.self /
      // @mousedown.self 都会命中，因为合成事件的 target 就是遮罩本身）。
      // 是否真的合成，还受文件头那两个 opt-out / busy 开关约束。
      requestAnimationFrame(() => {
        if (!document.contains(el)) return
        // 点遮罩不关闭的弹窗：只保留焦点陷阱，不合成点击。
        if (el.hasAttribute('data-qd-no-esc') || el.getAttribute('data-qd-esc') === 'off') return
        // 异步提交 / 加载中别误关：弹窗自带忙标记，或内部有 aria-busy 元素。
        if (el.hasAttribute('data-qd-busy') ||
            el.matches('[aria-busy="true"]') ||
            el.querySelector('[aria-busy="true"]')) return
        el.dispatchEvent(new MouseEvent('mousedown', { bubbles: true }))
        el.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      })
      return
    }
    if (e.key !== 'Tab') return
    const list = focusable(el)
    if (!list.length) {
      e.preventDefault()
      return
    }
    const first = list[0]
    const last = list[list.length - 1]
    const active = document.activeElement
    const outside = !el.contains(active)
    if (e.shiftKey && (active === first || outside)) {
      e.preventDefault()
      last.focus()
    } else if (!e.shiftKey && (active === last || outside)) {
      e.preventDefault()
      first.focus()
    }
  }
  document.addEventListener('keydown', onKey, true)
  ;(el as StatefulEl)[STATE] = { onKey, previous }
}

function detachDialog(el: HTMLElement) {
  const state = (el as StatefulEl)[STATE]
  if (!state) return
  document.removeEventListener('keydown', state.onKey, true)
  delete (el as StatefulEl)[STATE]
  const i = openDialogs.indexOf(el)
  if (i !== -1) openDialogs.splice(i, 1)
  // 关闭后把焦点还给触发它的元素，否则 Tab 会从 body 开头重新走。
  if (state.previous && document.contains(state.previous)) state.previous.focus()
}

/** 精确白名单：只认「会盖住内容、有明确关闭动作」的模态遮罩。
 *  刻意排除菜单背景（*-backdrop / *-menu）、加载态（install-overlay / sess-overlay）、
 *  图片与 HTML 预览（ai-img-viewer / ai-html-preview）——它们不是对话框。 */
const DIALOG_SELECTOR = [
  '.kb-overlay',
  '.cs-overlay',
  '.challenge-mask',
  '.hdd-overlay',
  '.ai-perm-modal',
  '.sfp-overlay',
  '.sfe-overlay',
  '.gen-overlay',
  '.prompt-dialog-overlay',
  '.note-editor-mask',
  // 以下 15 个原先各自接 useFocusTrap / useDialogFocus，已收敛到 v-dialog。
  '.confirm-overlay', '.dialog-overlay', '.cred-overlay', '.editor-overlay',
  '.md-overlay', '.settings-overlay', '.batch-overlay', '.fp-overlay',
  '.fd-overlay', '.hd-overlay', '.qex-overlay', '.th-overlay',
  '.ctx-dialog', '.sstat-dialog', '.trace-drawer',
].join(',')

/** 给可点击但没有键盘语义的元素补 tabindex / role / Enter+Space 触发 click。 */
export const vKeyClick: Directive<HTMLElement> = {
  mounted(el) {
    if (el.matches('button, a[href], input, select, textarea, [tabindex]')) return
    el.setAttribute('tabindex', '0')
    if (!el.hasAttribute('role')) el.setAttribute('role', 'button')
    const onKey = (e: KeyboardEvent) => {
      if (e.key !== 'Enter' && e.key !== ' ') return
      if (e.isComposing || e.keyCode === 229) return
      e.preventDefault()
      el.click()
    }
    el.addEventListener('keydown', onKey)
    ;(el as StatefulEl).__qdKeyClick = onKey
  },
  unmounted(el) {
    const onKey = (el as StatefulEl).__qdKeyClick
    if (onKey) el.removeEventListener('keydown', onKey)
    delete (el as StatefulEl).__qdKeyClick
  },
}

/** 显式给单个遮罩挂焦点陷阱；新写的弹窗优先用这个指令，不必依赖白名单。 */
export const vDialog: Directive<HTMLElement> = {
  mounted: attachDialog,
  unmounted: detachDialog,
}

/**
 * 右键菜单的键盘可达：挂在实际的菜单容器上（不是铺满的 backdrop）。
 * 打开时聚焦首项，↑↓/Home/End 在菜单项间移动，Esc 关掉整个菜单；
 * 关闭后把焦点还给触发它的元素，否则键盘用户会掉回 body 重头 Tab。
 *
 * 为什么不做成全局指令：项目有三处结构不同的右键菜单（工作空间集合/条目、
 * Git 文件树），但菜单容器 class 都是 .ctx-menu、项都是 .ctx-item button，
 * 指令按这个契约实现即可三处复用，不必各写一份焦点代码。
 * 刻意不进 v-dialog 的白名单（见 DIALOG_SELECTOR 注释）：菜单不是对话框，
 * 不该有 Tab 循环陷阱。
 */
interface MenuState {
  onKey: (e: KeyboardEvent) => void
  previous: HTMLElement | null
}
const MENU_STATE = '__qdMenuState'

/** 指令在 DOM 节点上挂的私有状态：显式列出字段，取代原先的 any 断言。 */
type StatefulEl = HTMLElement & {
  [STATE]?: DialogState
  __qdKeyClick?: (e: KeyboardEvent) => void
  [MENU_STATE]?: MenuState & { raf: number }
}
// .qd-more-item 是页头「更多」菜单项（QdMoreMenu）：与右键菜单共用同一套键盘行为，
// 但不该为了复用去挂一个语义不对的 .ctx-item。容器契约仍然只有「挂在菜单容器上」。
const MENU_ITEM = '.ctx-item:not([disabled]), .qd-more-item:not([disabled])'

function menuItems(el: HTMLElement): HTMLElement[] {
  return Array.from(el.querySelectorAll<HTMLElement>(MENU_ITEM)).filter(
    (n) => n.getClientRects().length > 0,
  )
}

export const vMenu: Directive<HTMLElement> = {
  mounted(el) {
    if ((el as StatefulEl)[MENU_STATE]) return
    if (!el.hasAttribute('role')) el.setAttribute('role', 'menu')
    // 菜单项为空时兜底聚焦容器本身；有 tabindex 才能被 focus()。
    if (!el.hasAttribute('tabindex')) el.setAttribute('tabindex', '-1')
    const previous = document.activeElement as HTMLElement | null
    // 菜单刚 v-if 出来时子项还没布局完，下一帧再聚焦，否则 getClientRects 为空。
    const raf = requestAnimationFrame(() => {
      const items = menuItems(el)
      for (const item of items) if (!item.hasAttribute('role')) item.setAttribute('role', 'menuitem')
      ;(items[0] ?? el).focus()
    })
    const onKey = (e: KeyboardEvent) => {
      if (e.isComposing || e.keyCode === 229) return
      const items = menuItems(el)
      if (!items.length) return
      const cur = items.indexOf(document.activeElement as HTMLElement)
      if (e.key === 'Escape') {
        e.preventDefault()
        // 走遮罩的 @click：等价于点空白处关闭，菜单自己的 close 链路仍生效。
        const backdrop = el.parentElement
        if (backdrop) backdrop.dispatchEvent(new MouseEvent('click', { bubbles: true }))
        return
      }
      if (e.key === 'ArrowDown' || e.key === 'ArrowUp' || e.key === 'Home' || e.key === 'End') {
        e.preventDefault()
        let next: number
        if (e.key === 'Home') next = 0
        else if (e.key === 'End') next = items.length - 1
        else if (cur < 0) next = e.key === 'ArrowDown' ? 0 : items.length - 1
        else next = (cur + (e.key === 'ArrowDown' ? 1 : -1) + items.length) % items.length
        items[next].focus()
      }
    }
    el.addEventListener('keydown', onKey)
    ;(el as StatefulEl)[MENU_STATE] = { onKey, previous, raf }
  },
  unmounted(el) {
    const state = (el as StatefulEl)[MENU_STATE]
    if (!state) return
    cancelAnimationFrame(state.raf)
    el.removeEventListener('keydown', state.onKey)
    delete (el as StatefulEl)[MENU_STATE]
    if (state.previous && document.contains(state.previous)) state.previous.focus()
  },
}

/**
 * 存量弹窗的兜底：只盯白名单里的遮罩出现/消失，自动补 aria、焦点陷阱与
 * 「延后一帧」的 Esc 兜底（见 attachDialog 的 onKey，不会抢组件自己的 Esc 链）。
 * 用 MutationObserver 而不是全局 click 代理，是因为 Vue 的 v-if 卸载时机与
 * 组件状态无关，观察 DOM 是唯一可靠入口。
 */
export function installA11y(app: App) {
  app.directive('key-click', vKeyClick)
  app.directive('dialog', vDialog)
  app.directive('menu', vMenu)

  const sync = () => {
    const present = new Set(Array.from(document.querySelectorAll<HTMLElement>(DIALOG_SELECTOR)))
    for (const el of openDialogs.slice()) {
      if (!present.has(el) || !document.contains(el)) detachDialog(el)
    }
    for (const el of present) attachDialog(el)
  }

  const start = () => {
    // AI 流式输出时 DOM 变动很密，一帧内合并成一次扫描，避免每个 token 都全文档 querySelectorAll。
    let pending = false
    const observer = new MutationObserver(() => {
      if (pending) return
      pending = true
      requestAnimationFrame(() => {
        pending = false
        sync()
      })
    })
    observer.observe(document.body, { childList: true, subtree: true })
    // 首次同步：热重载或延迟挂载时，body 里可能已经有遮罩而没有后续 mutation。
    sync()
  }
  // module script 通常已解析完 body，但独立窗口 / 热重载不保证，留一道守卫。
  if (document.body) start()
  else document.addEventListener('DOMContentLoaded', start, { once: true })
}
