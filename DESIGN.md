# QuickDock 设计系统

> 本文件是设计意图与入口速览。**token 唯一事实源**是 `frontend/src/style.css`；
> 组件、布局、状态与禁令细则见 [`docs/conventions/ui.md`](./docs/conventions/ui.md)。
> 两者冲突时以那两处为准，不要据本文件写死色值或尺寸。

## 定位

Windows 桌面效率工具，深色优先、浅色完整对应。视觉语言是**中性极简**：靠底色阶梯与 `1px` 细线分层，不靠阴影与彩色描边；强调色只表达交互状态，不做装饰。

## 三层结构

| 层 | 职责 | 对应 token |
|---|---|---|
| 页面 / 外壳 | 主内容区、侧栏、页头 | `--color-bg-primary` / `--color-bg-secondary` |
| 内容 | 卡片、列表行、面板头 | `--color-card-bg` / `--card-border-color` / `--card-highlight` |
| 浮层 | 下拉、右键菜单、命令面板、模态 | `--color-popover-bg` / `--popover-border-color` |

- 容器只有「面板」（分栏，贴边无圆角）与「卡片」（一块内容，`--radius-md`）两类，不互相嵌套。
- 控件底 `--color-bg-tertiary` 恒为实色；材质档（`html.qd-backdrop`）只让窗口铺底层 `--color-window-bg` / `-2` 半透明，卡片与浮层另设半透档，组件层不跟着透壁纸。
- 两套主题（`:root,[data-theme="dark"]` 与 `[data-theme="light"]`）的变量集合必须一一对应，新增 token 两处同时定义。

## 排版与尺寸

- 界面正文基准 `13px`（`--text-md`），长文正文 `14px`（`--text-base`），页头标题 `19px`（`--text-page-title`）；字号只用已定义阶梯，不写半像素值。
- 间距 `--space-1..11`（2–48px），页面左右留白 `--page-gutter` / `--page-gutter-tight`（均 12px），卡片内边距 `--card-pad` 16 / `--card-pad-tight` 12。
- 按钮四档 `lg 32 / md 30 / sm 24 / chip 22`，全站统一中性 `.qd-btn`；页头最多 1 个主文字按钮 + 2 个次动作，其余收进 `QdMoreMenu`。
- 圆角 `--radius-xs 4 / -sm 7 / -md 10 / -lg 12`，阴影只给浮层。

## 交互与状态

- 选中：中性高亮 `--color-select-bg` + 极淡内描边，不用彩色竖条或图标变色。
- 状态语义色固定四档：`info`（蓝，运行中）、`count`（中性胶囊）、`warn`（橙，有待办/新版本）、`danger`（红，故障）；动作按钮不用语义色。
- 禁用透明度只用 `--opacity-disabled`（0.45 控件）与 `--opacity-disabled-soft`（0.6 输入框整块）。
- 拖拽分隔条命中区 5–7px、视觉 1px，hover / 拖动时线转强调色；列宽按窗口百分比持久化，双击恢复默认。
- 页头切换用 `opacity` + `scale(.994→1)`，无上下位移；动效 110–220ms。

## 一致性约束

- UI 文案走 i18n（`zh-CN.ts` / `en-US.ts` 双写），颜色与间距只引用 design token。
- 公共组件先查再用：`PageHeader`、`QdSearchBox`、`QdMoreMenu`、`QdDateTimePicker`、`Icon`（`@lucide/vue`，14/15/16/20）。
- 宿主 iframe 插件页拿不到宿主 CSS 变量；插件样式属于独立体系，见 `docs/conventions/ui.md` §7。

## 验证

`vue-tsc` 只查类型，样式需按 `docs/conventions/ui.md` §8 做 SFC 解析、构建与深浅双主题截图核对。
