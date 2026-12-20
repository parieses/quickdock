// File → data URL 的统一读取。
//
// AI 输入框有两条附件通道都要这一步：插入文档（useAiAttachedFiles）与图片附件
// （useAiAttachments）。两处各写一遍 FileReader 早晚会出现「一处失败静默、一处
// 抛错」的分歧。这里只负责读，格式/大小校验仍由各调用方按自己的通道做。
//
// 错误消息由调用方传入：文档通道没有 i18n 上下文，图片通道用 t('aiReadFailed')，
// 统一文案反而要牺牲其中一处的可翻译性。

/** 把 File 读成 data URL（含 `data:...;base64,` 前缀）。读取失败时 reject。 */
export function readFileAsDataURL(file: File, errorMessage = 'read failed'): Promise<string> {
  return new Promise((resolve, reject) => {
    const r = new FileReader()
    r.onload = () => resolve(r.result as string)
    r.onerror = () => reject(new Error(errorMessage))
    r.readAsDataURL(file)
  })
}
