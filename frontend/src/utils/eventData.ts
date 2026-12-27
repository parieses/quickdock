/**
 * 从 Wails 事件取负载：兼容 `{ name, data }` 包装体与直接传对象两种形态。
 * 后端结构体序列化后两种都可能出现在回调里，统一在这里拆一层。
 */
export function eventData<T extends object = Record<string, unknown>>(ev: unknown): T | null {
  const raw = ev && typeof ev === 'object' && 'data' in ev ? (ev as { data: unknown }).data : ev
  return raw && typeof raw === 'object' ? (raw as T) : null
}
