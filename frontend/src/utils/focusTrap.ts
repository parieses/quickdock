import { watch, type Ref } from 'vue'

/**
 * 为对话框添加焦点陷阱（Focus Trap）：
 * - 打开时自动聚焦第一个可交互元素（优先表单控件，跳过右上角关闭按钮）
 * - Tab/Shift+Tab 循环在对话框内元素之间
 * - Escape 关闭（由组件自身实现）
 * - 关闭时恢复之前聚焦的元素
 */

const FOCUSABLE = [
  'button:not([disabled])',
  'a[href]:not([disabled])',
  'input:not([disabled])',
  'select:not([disabled])',
  'textarea:not([disabled])',
  '[contenteditable="true"]:not([disabled])',
  '[tabindex]:not([tabindex="-1"])',
].join(',')

/** 初始焦点优先落在表单控件上（弹窗主体里第一个要填/要选的东西） */
const FORM_FOCUSABLE = [
  'input:not([type=hidden]):not([disabled])',
  'textarea:not([disabled])',
  'select:not([disabled])',
].join(',')

/** 各弹窗右上角关闭按钮的 class（对应 CreateDialog / ItemEditor / SettingsModal /
 *  MailDetailDialog 与 SSH 系列弹窗）。只影响「打开时的初始焦点」——Tab 循环里
 *  关闭按钮仍然可达，键盘用户照样能用它关弹窗。 */
const CLOSE_BUTTON = [
  '.dialog-close',
  '.editor-close',
  '.close-btn',
  '.md-icon',
  '.hd-x',
  '.fd-x',
  '.batch-x',
  '.fp-x',
  '.qex-x',
  '.th-x',
].join(',')

/** 不可聚焦的元素：处于 aria-hidden="true" 子树内，或没有任何布局盒
 *  （display:none / 未渲染，getClientRects 为空）。visibility:hidden 不在此列，
 *  但项目里没有这种用法，不值得为它多查一次 getComputedStyle。 */
function isFocusHidden(el: HTMLElement): boolean {
  return el.closest('[aria-hidden="true"]') !== null || el.getClientRects().length === 0
}

function getFocusable(el: HTMLElement): HTMLElement[] {
  return Array.from(el.querySelectorAll<HTMLElement>(FOCUSABLE)).filter((n) => !isFocusHidden(n))
}

export function useFocusTrap(visible: Ref<boolean>, panelRef: Ref<HTMLElement | null>) {
  let previousActive: HTMLElement | null = null

  function focusInitial(el: HTMLElement) {
    const form = Array.from(el.querySelectorAll<HTMLElement>(FORM_FOCUSABLE)).find(
      (n) => !isFocusHidden(n),
    )
    if (form) {
      form.focus()
      return
    }
    const focusable = getFocusable(el)
    // 跳过右上角关闭按钮：首焦点落在弹窗主体内第一个可交互元素上
    const target = focusable.find((n) => !n.closest(CLOSE_BUTTON)) ?? focusable[0]
    if (target) {
      target.focus()
    } else {
      el.setAttribute('tabindex', '-1')
      el.focus()
    }
  }

  watch(visible, (v) => {
    if (v) {
      previousActive = document.activeElement as HTMLElement
      // 等 DOM 渲染完成后聚焦
      requestAnimationFrame(() => {
        if (!panelRef.value) return
        focusInitial(panelRef.value)
      })
    } else {
      // 恢复之前的焦点
      if (previousActive && typeof previousActive.focus === 'function') {
        previousActive.focus()
      }
      previousActive = null
    }
  })

  function onKeydown(e: KeyboardEvent) {
    if (!visible.value || !panelRef.value) return

    if (e.key === 'Escape') return // 由组件自行处理

    if (e.key === 'Tab') {
      const focusable = getFocusable(panelRef.value)
      if (focusable.length === 0) {
        e.preventDefault()
        return
      }

      const first = focusable[0]
      const last = focusable[focusable.length - 1]
      const active = document.activeElement

      if (e.shiftKey) {
        if (active === first || !panelRef.value.contains(active)) {
          e.preventDefault()
          last.focus()
        }
      } else {
        if (active === last || !panelRef.value.contains(active)) {
          e.preventDefault()
          first.focus()
        }
      }
    }
  }

  return { onKeydown }
}
