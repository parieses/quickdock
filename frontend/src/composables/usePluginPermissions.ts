/**
 * 安装前权限二次确认的共享状态。
 *
 * 确认框实例只有一个，放在常驻的插件管理页里；市场页是它的子组件、同样常驻于
 * 同一视图栈，因此两处安装入口（本地 zip / 市场安装·更新）可以共用这一个对话框。
 * 用 Promise 而不是事件冒泡：调用方 `if (!(await confirmPermissions(lines))) return`
 * 就能把「不确认就取消」写成一条直线，不会漏掉某个分支。
 *
 * 安全边界：这里只负责把声明「摆出来」，不替用户判断、不默认同意；运行期的
 * 三道闸（声明 permissions.mcp → 等级门 → 插件路径硬拒 LevelRisk）由后端独立把守。
 */
import { ref } from 'vue'
import { i18n } from '../i18n'

export const permDialog = ref<{
  visible: boolean
  details: string[]
  titleKey: string
}>({ visible: false, details: [], titleKey: 'pluginPermConfirmTitle' })

let resolver: ((ok: boolean) => void) | null = null

/** 弹出确认框，返回用户是否点了「确认」。取消 / 关闭 / 被新请求顶掉都算 false。 */
export function confirmPermissions(details: string[], titleKey = 'pluginPermConfirmTitle'): Promise<boolean> {
  // 已有对话框还在等待时先收尾：否则旧 Promise 永远不 resolve，安装流程会卡死。
  if (resolver) resolver(false)
  permDialog.value = { visible: true, details, titleKey }
  return new Promise((resolve) => { resolver = resolve })
}

export function resolvePermissionConfirm(ok: boolean) {
  permDialog.value.visible = false
  resolver?.(ok)
  resolver = null
}

// ---- 权限声明 → 人话 ----
//
// 旧版把 `filesystem: {"read":[...],"write":[...]}` 原样丢进确认框，360px 的
// 弹窗里长路径按字符折行，用户根本读不完就点确认——「看得见」变成了摆设。
// 现在只把**值的呈现**翻成人话，键仍逐项列全：新增权限类别落到 fallback 的
// 原始 JSON 分支，不会因为没翻译而被悄悄吞掉。
const PERM_LABEL_KEYS: Record<string, string> = {
  network: 'pluginPermNetwork',
  filesystem: 'pluginPermFilesystem',
  clipboard: 'pluginPermClipboard',
  shell: 'pluginPermShell',
  process: 'pluginPermProcess',
  processKill: 'pluginPermProcessKill',
  mcp: 'pluginPermMcp',
}
const PERM_ALL_VALUE_KEYS: Record<string, string> = {
  network: 'pluginPermNetworkAny',
  filesystem: 'pluginPermFsDialogOnly',
  clipboard: 'pluginPermClipboardAny',
  shell: 'pluginPermShellAny',
  process: 'pluginPermProcessAny',
  processKill: 'pluginPermProcessKillAny',
  mcp: 'pluginPermMcpAny',
}

function tr(key: string): string {
  return String(i18n.global.t(key))
}

function joinValues(values: unknown[]): string {
  return values.map((v) => String(v)).join(tr('pluginPermValueJoin'))
}

function formatPermission(key: string, value: unknown): string {
  if (value === null || value === undefined || value === false) return ''
  const label = PERM_LABEL_KEYS[key] ? tr(PERM_LABEL_KEYS[key]) : key
  if (value === true) {
    return `${label}：${tr(PERM_ALL_VALUE_KEYS[key] || 'pluginPermValueAll')}`
  }
  if (Array.isArray(value)) {
    return `${label}：${tr('pluginPermValueOnly')} ${joinValues(value)}`
  }
  if (key === 'filesystem' && typeof value === 'object') {
    const scope = value as Record<string, unknown>
    const parts: string[] = []
    if (Array.isArray(scope.read) && scope.read.length) {
      parts.push(`${tr('pluginPermFsRead')} ${joinValues(scope.read)}`)
    }
    if (Array.isArray(scope.write) && scope.write.length) {
      parts.push(`${tr('pluginPermFsWrite')} ${joinValues(scope.write)}`)
    }
    if (!parts.length) parts.push(tr('pluginPermFsDialogOnly'))
    // 未来新增的 scope 字段照原样带上，不能因为没翻译就在确认框里消失。
    for (const [k, v] of Object.entries(scope)) {
      if (k === 'read' || k === 'write') continue
      parts.push(`${k}: ${JSON.stringify(v)}`)
    }
    return `${label}：${parts.join('；')}`
  }
  // 未知形态一律保留原始 JSON：宁可难读，也不能漏项。
  try {
    return `${key}: ${JSON.stringify(value)}`
  } catch {
    return `${key}: ${String(value)}`
  }
}

/** 市场索引里的 permissions 对象。 */
export function permissionsToLines(perms?: Record<string, unknown>): string[] {
  if (!perms) return []
  const out: string[] = []
  for (const [k, v] of Object.entries(perms)) {
    const line = formatPermission(k, v)
    if (line) out.push(line)
  }
  return out
}

/** 本地 zip 预检返回的是后端已经拼好的 `key: JSON` 行，这里复用同一套翻译。 */
export function formatPermissionLine(line: string): string {
  const i = line.indexOf(': ')
  if (i < 0) return line
  const key = line.slice(0, i)
  const raw = line.slice(i + 2)
  let value: unknown
  try {
    value = JSON.parse(raw)
  } catch {
    return line
  }
  return formatPermission(key, value) || line
}

export function usePluginPermissions() {
  return { permDialog, confirmPermissions, resolvePermissionConfirm, permissionsToLines, formatPermissionLine }
}
