// Marked 的公共配置（对话 / 侧栏产物 / 文件预览共用）。
//
// 为什么单独放一份：这几处此前各写各的——AIPage / AiPanel / AiSidePanel 用
// {breaks:true,gfm:true}，FilePreviewPane 用默认值（breaks:false），同一段
// markdown 在聊天气泡与文件预览里换行表现不一样。配置只留一份，实例仍由各自
// 组件自己 new（renderer 扩展与数学插件各不相同，不能共享同一个实例）。
export const MARKED_OPTIONS = { breaks: true, gfm: true } as const
