<!-- README 结构：定位 → 核心能力 → 安装 → 快捷键 → 文档 → 架构与技术栈 → 开发 → 许可。
     详细功能见 docs/features.md，上手步骤见 docs/first-use-tutorial.md；中文为默认语言，英文版见 README.en.md。 -->

<div align="center">

# 快启坞 QuickDock

**Windows 桌面效率工具箱 · 本地开发环境管理器 · AI Agent 与 MCP 中枢**

`资源集合` · `全局热键` · `运行环境` · `AI agent` · `插件生态`

![Platform](https://img.shields.io/badge/Platform-Windows%2010%2F11-4a9eff?style=flat-square)
![Version](https://img.shields.io/badge/Version-v0.0.80-4a9eff?style=flat-square)
![License](https://img.shields.io/badge/License-MIT-4a9eff?style=flat-square)
![Built with](https://img.shields.io/badge/Built%20with-Go%20%2B%20Vue-4a9eff?style=flat-square)
![Framework](https://img.shields.io/badge/Framework-Wails%20v3-4a9eff?style=flat-square)

**中文** · [English](README.en.md)

[官网](https://parieses.github.io/quickdock/) · [使用说明](https://parieses.github.io/quickdock/guide.html) · [首次使用教程](./docs/first-use-tutorial.md) · [Issues](https://github.com/parieses/quickdock/issues) · [插件市场](https://github.com/parieses/quickdock-plugins)

</div>

<p align="center">
  <img src="image/main-ui.png" alt="QuickDock 主界面" width="920" />
</p>

一个窗口装下桌面快捷方式、全局热键、开发环境的安装启停、AI agent 和常用效率工具；本地存储，无需账号，免费开源。

## 30 秒上手

1. `Ctrl+Space` 唤出主窗口，首次启动按引导挑一个工作方式。
2. `Ctrl+K` 搜项目、笔记、待办、文件，或搜页面名直接跳转。
3. 配好模型 Key（或本机 Ollama）后，在 AI 页直接提问、让它动手干活。

## 核心能力

| 能力 | 说明 |
|------|------|
| 资源树与命令面板 | 场景 → 集合 → 项目三级管理；`Ctrl+K` 统一搜索并直达条目 |
| 剪贴板与笔记 | 文本 / 图片 / 文件历史与自动清洗规则；树形 Markdown 笔记与双向链接 |
| 待办与定时任务 | 列表 / 看板 / 四象限与番茄钟；定时任务支持 7 种动作、6 种调度 |
| AI 助手与 agent | 多模型流式对话，可改文件、跑命令、逐步审批与回滚；右侧面板多标签与临时对话；局域网手机访问 |
| 环境管理与站点 | 语言、数据库、中间件、网络服务等运行时安装 / 切换 / 启停 / 日志；本地站点自动 HTTPS |
| 脚本、监控与通知 | 本机脚本与独立触发地址；站点与端口监控、机器人通知、通知中心 |
| SSH、Git 与编辑器 | 多标签 SSH / SFTP、Git 仓库面板、内置代码编辑器 |
| 下载、网盘与知识库 | aria2 下载器、OpenList 聚合浏览、本地文档检索问答 |
| 截图与窗口管理 | 区域截图标注、九宫格排版、一键锁屏 |
| 密码库与插件 | 本地加密密码库与浏览器扩展；插件市场与声明式权限 |
| MCP 与外部集成 | 本地 MCP 服务开放宿主能力；`quickdock://` 深链与脚本触发地址 |

完整功能与逐项说明见 [功能详解](./docs/features.md)。

## 安装

- **要求**：Windows 10 1809+ / 11，WebView2 Runtime（建议 ≥ 119），约 50 MB 磁盘
- **步骤**：从 [Releases](https://github.com/parieses/quickdock/releases) 下载 `quickdock-amd64-installer.exe`，双击安装到用户目录（无需管理员权限），运行后托盘出现图标即可
- **便携版**：下载 `quickdock-amd64.exe` 放到当前用户可写目录，同样支持就地更新
- 安装路径建议保持默认；装到 `C:\Program Files\...` 会因每次更新过 UAC 而失败

## 快捷键

| 功能 | 默认快捷键 |
|------|-----------|
| 切换主窗口 | `Ctrl+Space` |
| 命令面板 | `Ctrl+K` |
| 剪贴板历史 | `` Ctrl+` `` |
| 区域截图 | `F1`（被占用回退 `Ctrl+Shift+A`） |
| 窗口排版浮层 | `Ctrl+Alt+W` |
| SSH 远程终端 | `Ctrl+Alt+S` |
| 锁定界面 | `Ctrl+Alt+L` |

全部可改键；命令面板输入 `cheatsheet` 查看当前生效的键位。

## 文档

- [首次使用教程](./docs/first-use-tutorial.md) · [功能详解](./docs/features.md)
- [官网](https://parieses.github.io/quickdock/) · [使用说明](https://parieses.github.io/quickdock/guide.html)
- [工程约束](./AGENTS.md) · [界面规范](./docs/conventions/ui.md) · [设计系统](./DESIGN.md)
- [插件市场](https://github.com/parieses/quickdock-plugins) · [提问与反馈](https://github.com/parieses/quickdock/issues)

## 架构与技术栈

`main` → `services`（Wails 门面）→ `internal`（引擎层），依赖单向无环；前端通过 Wails IPC 调用后端。

Go 1.26 + Wails v3 + Vue 3 / TypeScript + Vite + SQLite（WAL / FTS5）；内置 MCP 服务与本地 AI 流式服务。默认数据目录 `~/.quickdock`，应用配置在 `%APPDATA%/QuickDock/`，可在设置里整目录迁移。

## 开发

前置：Go 1.26+、Node.js 22+、与 `go.mod` 版本一致的 Wails3 CLI。

```bash
go install github.com/wailsapp/wails/v3/cmd/wails3@v3.2.0
cd frontend && npm install
wails3 generate bindings -ts -i -clean   # 修改 Go 绑定后执行
wails3 dev                               # 开发模式
wails3 build                             # 生产构建
```

提交前的格式化、静态检查与自检见 [AGENTS.md](./AGENTS.md)。

## 插件生态

官方插件在独立仓库 [quickdock-plugins](https://github.com/parieses/quickdock-plugins) 维护与分发，支持纯前端、内嵌 JS 沙箱、独立子进程三种运行时，宿主按清单声明做运行期权限闸门。

## 许可

[MIT License](./LICENSE) © 2025–2026 王亮亮

## 第三方组件

[Wails](https://wails.io/) · [Vue.js](https://vuejs.org/) · [Floating UI](https://floating-ui.com/) · [Lucide](https://lucide.dev/) · [modernc.org/sqlite](https://modernc.org/sqlite) · [marked](https://marked.js.org/) · [DOMPurify](https://github.com/cure53/DOMPurify) · [KaTeX](https://katex.org/) · [Mermaid](https://mermaid.js.org/) · [highlight.js](https://highlightjs.org/)
