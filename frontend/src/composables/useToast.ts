import { reactive } from 'vue'

/** toast 上可选的动作按钮：一键诊断这类「出错后的下一步」直接放在报错现场 */
export interface ToastAction {
  label: string
  run: () => void
}

interface ToastMessage {
  id: number
  text: string
  type: 'error' | 'success'
  action?: ToastAction
}

interface ConfirmItem {
  id: number
  message: string
  resolve: (value: boolean) => void
}

const state = reactive<{ items: ToastMessage[] }>({ items: [] })
const confirmState = reactive<{ items: ConfirmItem[] }>({ items: [] })
let nextId = 1

// 带动作按钮的 toast 停留更久：3 秒来不及看清更来不及点按钮。
const TOAST_MS = 3000
const TOAST_ACTION_MS = 8000

export function useToast() {
  function show(text: string, type: 'error' | 'success' = 'error', action?: ToastAction) {
    const id = nextId++
    state.items.push({ id, text, type, action })
    setTimeout(() => {
      const idx = state.items.findIndex(m => m.id === id)
      if (idx !== -1) state.items.splice(idx, 1)
    }, action ? TOAST_ACTION_MS : TOAST_MS)
  }

  function error(text: string, action?: ToastAction) { show(text, 'error', action) }
  function success(text: string) { show(text, 'success') }

  function remove(id: number) {
    const idx = state.items.findIndex(m => m.id === id)
    if (idx !== -1) state.items.splice(idx, 1)
  }

  // Promise-based confirm，替代阻塞主线程的 window.confirm()
  function confirm(message: string): Promise<boolean> {
    return new Promise((resolve) => {
      const id = nextId++
      confirmState.items.push({ id, message, resolve })
    })
  }

  function resolveConfirm(id: number, value: boolean) {
    const idx = confirmState.items.findIndex(c => c.id === id)
    if (idx !== -1) {
      confirmState.items[idx].resolve(value)
      confirmState.items.splice(idx, 1)
    }
  }

  return { items: state.items, show, error, success, remove, confirm, confirmItems: confirmState.items, resolveConfirm }
}
