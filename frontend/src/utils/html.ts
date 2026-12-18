/**
 * HTML 文本转义。
 *
 * 各处调用点的需求并不相同，硬统一成「五个字符全转」会改变既有行为：
 *  - 'all'（默认）：& < > " ' —— 拼进 HTML 属性或内容
 *  - 'double'：& < > " —— 单引号在文本节点与双引号属性里无需转义（历史调用点）
 *  - 'none'：& < > —— 纯文本节点，且后续还要对原文做正则匹配（日志高亮）
 */
const ESC_MAP: Record<string, string> = {
  '&': '&amp;',
  '<': '&lt;',
  '>': '&gt;',
  '"': '&quot;',
  "'": '&#39;',
}

export type EscapeQuotes = 'all' | 'double' | 'none'

export function escapeHtml(s: string, quotes: EscapeQuotes = 'all'): string {
  const text = String(s ?? '')
  const re = quotes === 'none' ? /[&<>]/g : quotes === 'double' ? /[&<>"]/g : /[&<>"']/g
  return text.replace(re, (c) => ESC_MAP[c] ?? c)
}
