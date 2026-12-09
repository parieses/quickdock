// 一键诊断：报错现场直接把上下文交给 AI 助手分析。
//
// 闭环的动机（反馈 #14）：以前出错后用户要自己去设置里翻日志、导出诊断包、
// 再贴给 AI——三步全靠用户自觉，大多数错误就停在「看到弹窗」那一步。
// 现在错误 toast 自带「一键诊断」按钮，点一下：这里收集版本 + 最近日志，
// 组装成诊断请求，经 ai:ask 深链切到 AI 助手自动发送。模型的分析回复
// 用户直接在对话里看，要执行的操作再由用户决定（不自动执行任何修复）。
//
// 与 LogViewer 的「日志交给 AI」的分工：那边用户已经盯着日志、有明确疑问，
// 预填不自动发（autoSend=false）；这里是错误刚发生、用户没给上下文，
// 把错误信息与日志一起自动送出去（autoSend=true）才能形成闭环。
//
// 隐私边界：只带 app 日志尾部（后端已只落应用自身的日志，不含用户文件内容）
// 与版本号；诊断包那种全量快照不走这条路——它是 #24 反馈入口的事，要用户显式确认。
import { Events } from '@wailsio/runtime'
import { GetLogsInfo } from '../../bindings/quickdock/services/system/systemservice'
import { GetAppVersion } from '../../bindings/quickdock/services/update/updateservice'
import { unwrap } from './api'
import { logErr } from './logger'

/** 一次诊断请求的素材：错误位置 tag（文件.函数）、给用户看的错误文本 */
export async function diagnoseError(tag: string, message: string): Promise<void> {
  let version = ''
  let lines = ''
  try {
    version = String(unwrap<string>(await GetAppVersion()) || '')
  } catch { /* 版本拿不到不阻断：诊断主体是日志 */ }
  try {
    // 与 LogViewer 同源：后端读当前日志文件尾部，新行在上。
    const info = unwrap<{ dir: string; currentFile: string; recentLines: string[] }>(await GetLogsInfo(120))
    // AI 读日志按时间正序更好读；复制再反转，不动 binding 返回值。
    lines = (info?.recentLines || []).slice().reverse().join('\n')
  } catch (e) {
    logErr('aiDiagnose:logs', e)
  }

  const { i18n } = await import('../i18n')
  const t = (k: string, p?: Record<string, unknown>) => (i18n.global.t as (key: string, named?: Record<string, unknown>) => string)(k, p)
  const prompt = t('diagAIPrompt', { tag, message, version, lines })
  try {
    Events.Emit('ai:ask', { text: prompt, autoSend: true })
  } catch (e) {
    logErr('aiDiagnose:emit', e)
  }
}
