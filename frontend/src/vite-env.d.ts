/// <reference types="vite/client" />

// mammoth 的浏览器打包入口没有自带类型（包内 .d.ts 只覆盖 Node 入口），
// 它导出的是 UMD 对象，唯一用到的 convertToHtml 在 utils/aiOfficePreview.ts 里收敛。
declare module 'mammoth/mammoth.browser' {
  const mammoth: {
    convertToHtml: (input: { arrayBuffer: ArrayBuffer }) => Promise<{ value: string }>
  }
  export default mammoth
}
