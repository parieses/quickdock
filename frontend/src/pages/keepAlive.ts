// pages/keepAlive.ts — KeepAlive 白名单的**唯一**名字来源
//
// KeepAlive 的 include 按组件 name 字符串匹配，而 name 写在各自 SFC 的
// `defineOptions({ name })` 里。两处字符串对不上时**不会报错**：症状只是
// 「切走再回来，页面状态没了」，最难查的一类问题（没有异常、没有日志）。
//
// 所以名字只在这里定义一次，两边都引同一个常量：
//   - 组件：defineOptions({ name: KEEP_ALIVE.monitor })
//   - 白名单：KEEP_ALIVE_PAGES（由同一对象派生，不可能漏项）
//
// 仍然有 TS 检查不到的一环：**组件忘了写 name**。SFC 的运行时 name 无法被静态
// 类型系统读到，所以新增保活页时依旧是两件事 —— 这里加一条 + 组件里引它。
//
// 为什么不写进 registry.ts：registry 静态 import 了 WorkspacePage（内容页首屏），
// 而 WorkspacePage 的子树里如果再有人 import registry 就成了循环。名字常量单独
// 成一个零依赖模块，谁都能引，不牵扯任何模块图。

export const KEEP_ALIVE = {
  ai: 'AIPageKeepAlive',
  monitor: 'MonitorPage',
  notes: 'NoteManagerPage',
  plugins: 'PluginManagerPage',
  ssh: 'SshPage',
  // 第二批（2026-11-09）：这五页是「切过去先空白、再刷出内容」抱怨最集中的。
  // 它们都是列表/聚合视图，切回来先显示上次数据、再静默补一次即可（SWR）。
  // 环境 / Git / 知识库不在此列：环境页有大量配置态与定时器，Git 的日志树和
  // 知识库的索引切片都是大对象，常驻内存不划算，且它们本来就有自己的加载态。
  dashboard: 'DashboardPage',
  todo: 'TodoPage',
  schedule: 'SchedulePage',
  // 脚本站：编辑器里可能有没保存的改动，切走销毁等于丢草稿。
  script: 'ScriptPage',
  clipboard: 'ClipboardPanel',
  filesearch: 'FileSearchPage',
  // 阅读页（书签 + RSS 订阅的宿主）：死链检查在后台跑、页面靠轮询跟进度；切走销毁
  // 会让进度条与结果在回来时全部重来（后端仍在跑，但前端什么也看不到）。
  //
  // 12-08 起名字是宿主 ReadingPage，不再是 BookmarkPage：书签页已经降级成宿主里的
  // 一个子组件，KeepAlive 只对「内容区直接渲染的那个组件」生效，给子页写 name
  // 是保不住的。反过来把宿主命名成 BookmarkPage 也能生效，但那样两个组件同名，
  // 下次改起来会误判——宁可多一个常量。
  reading: 'ReadingPage',
} as const

// 类型写成 string[] 而不是 readonly：KeepAlive 的 include 声明是可变的
// (string | RegExp)[]，只读数组传进去 vue-tsc 会报不兼容。
export const KEEP_ALIVE_PAGES: string[] = Object.values(KEEP_ALIVE)
