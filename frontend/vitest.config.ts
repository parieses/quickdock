import { defineConfig } from 'vitest/config'
import vue from '@vitejs/plugin-vue'

// 独立配置：主 vite.config.ts 带 wails 绑定插件与产物改写（strip-crossorigin），
// 单测不需要它；但 .vue 单文件组件仍需 plugin-vue 转译（例如 registry 里的
// WorkspacePage 是静态引入的，测导航 composable 会连带加载它）。
export default defineConfig({
  plugins: [vue()],
  test: {
    include: ['src/**/*.test.ts'],
    environment: 'node',
    // 首次加载 registry 会连带转译 WorkspacePage.vue（较大 SFC），默认 5s 在并发
    // 跑全量用例时容易误超时。
    testTimeout: 15000,
    // Vitest 5 在 Windows 默认线程/进程池下会加载出两份 vitest 模块，
    // describe 拿不到 worker runner（报 undefined reading 'config'）；
    // vmThreads 在独立 VM 上下文里跑同一套用例可正常注入 runner。
    pool: 'vmThreads',
  },
})
