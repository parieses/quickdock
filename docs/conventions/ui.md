# UI 样式规范

适用范围：**只限 `frontend/src/**`（宿主 UI）**。
插件页面（`plugins/**/frontend/**`）的样式规范在**另一个仓库** `quickdock-plugins/plugin-ui-style.md`，
本文不涉及 —— 两套令牌体系互不相通，混着写必错（见 §7）。
要把插件样式批量对齐到宿主当前色阶，用 `quickdock-plugins/plugin-style-prompt.md`
（可粘贴提示词，带旧值 → 新值对照表、共享组件规则与门禁验收）。
代码组织约定见 `frontend.md`，本文只管**长什么样**。

一句话原则：**同一类元素在全应用只有一份实现**。新增页面只做"使用方"，不做"再写一套"。

---

## 1. 样式文件职责（改哪里决定了影响面）

| 文件 | 管什么 | 改动影响 |
|---|---|---|
| `frontend/src/style.css` | **token 定义** + 全局重置 + 滚动条 + 焦点环 | 全应用换肤，改这里等于改全部 |
| `frontend/src/styles/app.css` | 应用外壳：`.qd-page*` / `.qd-btn*` / `.qd-icon-btn` / `.qd-input*` / `.qd-card` / `.qd-toolbar` | 所有业务页页头与控件 |
| `frontend/src/styles/panels.css` | 三栏：`.qd-panel*` / `.qd-row*` / `.qd-empty*` | 工作空间三栏 |
| `frontend/src/styles/guide.css` | 整页引导：`.qd-guide*` | `EmptyGuide.vue` |
| `frontend/src/styles/settings.css` | 设置页：`.settings-*` | 设置页 |

> 插件页面的样式不属宿主层，见 §7。

**组件 `<style scoped>` 只允许写两类东西**：① 该组件独有的布局偏移；② 该组件独有的元素（如 app 图标、拖拽手柄）。
面板头、按钮、输入框、行、空状态**一律不写进 scoped** —— 历史上三栏各写一套，同屏出现三种面板头 padding，改一处必漏两处。

---

## 2. Design Token

**唯一来源 `style.css`。** 新增 token 必须在 `:root,[data-theme="dark"]` 与 `[data-theme="light"]` **两处同时定义**，否则浅色主题静默失效。
禁止 `var(--x, #333)` 兜底写法 —— 它掩盖了"变量不存在"这个错误。

### 2.1 核心色板（对照）

| 语义 | token | 深色 | 浅色 |
|---|---|---|---|
| 应用底 | `--color-bg-primary` | `#0d0d0f`（深色材质档 `#32363f`） | `#f4f6fa`（材质档同值） |
| 侧栏 / 页头（外壳） | `--color-bg-secondary` | `#111319`（深色材质档 `#383c48`） | `#f8f9fc`（材质档同值） |
| 控件底 | `--color-bg-tertiary` | `#1d212c`（深色材质档 `#404553`） | `#ffffff`（材质档同值） |
| hover | `--color-bg-hover` | `#1a1d26` | `#e6eaf0` |
| 选中/按下 | `--color-bg-active` | `#202431` | `#dde3ec` |
| **卡片底**（实色档 → 材质档） | `--color-card-bg` | `#161922` → `rgba(255,255,255,.06)` | `#ffffff` → `rgba(255,255,255,.48)` |
| **卡片描边**（实色档 → 材质档） | `--card-border-color` | `var(--color-hairline)` → `rgba(255,255,255,.09)` | `var(--color-hairline)` → `rgba(20,28,48,.10)` |
| **卡片顶光** | `--card-highlight` | `inset 0 1px 0 rgba(255,255,255,.07)`（材质 `.08`） | `inset 0 1px 0 rgba(255,255,255,.85)` |
| **浮层底**（实色档 → 材质档） | `--color-popover-bg` | `#1d212c` → `rgba(52,56,70,.90)` | `#ffffff` → `rgba(255,255,255,.90)` |
| **浮层描边** | `--popover-border-color` | `rgba(255,255,255,.08)` | `var(--color-border)` |
| 正文 | `--color-text-primary` | `#f2f3f7` | `#161922` |
| 次要 | `--color-text-secondary` | `#c2c8d4` | `#525a6c` |
| 弱 | `--color-text-muted` | `#9aa2b2` | `#7e8698` |
| 禁用 | `--color-text-disabled` | `#7c8492` | `#9aa2ae` |
| 分隔线 | `--color-border` | `rgba(255,255,255,.075)` | `rgba(20,28,48,.085)` |
| hover 描边 | `--color-border-light` | `rgba(255,255,255,.13)` | `rgba(20,28,48,.14)` |
| 极细线 | `--color-hairline` | `rgba(255,255,255,.075)` | `rgba(20,28,48,.085)` |
| 强调 | `--color-accent` | `#6c7ce6` | `#4f63d6` |
| 强调 hover（浅底 / 文字） | `--color-accent-hover` | `#5a6ad8` | `#3e50bd` |
| **实心强调填充**（白字底） | `--color-accent-fill` / `-hover` | `#5b6ad8` / `#4e5cc8` | `#4f63d6` / `#3e50bd` |
| **主 CTA**（中性，两套同口径） | `--color-cta-bg` / `-hover` / `-ink` | `var(--color-select-bg)` / `var(--color-bg-active)` / `var(--color-text-primary)` | 同左 |
| 强调淡底 | `--color-accent-bg` | `#1d2030`（深色材质档 `#41475a`） | `#eef0fb`（材质档同值） |
| **选中行底**（中性高亮） | `--color-select-bg` | `rgba(255,255,255,.10)` | `rgba(20,28,48,.08)` |
| **勾选框底** | `--color-check-bg` | `#101012` | `#ffffff` |
| **勾选框边** | `--color-check-border` | `#3d3f46` | `#c2c9d4` |
| 危险 | `--color-danger`（实心） / `-ink`（文字） | `#ef4444` / `#f28b82` | `#ef4444` / `#c62828` |
| 危险柔底 / 描边 | `--color-danger-bg` / `-border` | `#45272a` / `rgba(242,139,130,.4)` | `#fbe9e9` / `rgba(239,68,68,.45)` |
| 成功 | `--color-success`（实心） / `-ink`（文字） | `#22c55e` / `#6fd99b` | `#22c55e` / `#137a37` |
| 成功柔底 / 描边 | `--color-success-bg` / `-border` | `#1e3a2b` / `rgba(111,217,155,.4)` | `#e4f6ec` / `rgba(34,197,94,.45)` |
| 警告 | `--color-warning`（实心） / `-ink`（文字） | `#f59e0b` / `#f2b544` | `#f59e0b` / `#a94e08` |
| 警告柔底 / 描边 | `--color-warning-bg` / `-border` | `#3f3220` / `rgba(242,181,68,.4)` | `#fbf0df` / `rgba(217,119,6,.45)` |

> 卡片底在**材质关**时是实色 `#161922` / `#ffffff`（对齐 demo surface-2），在**材质开**时
> 换为半透并恒带 `backdrop-filter: blur(36px) saturate(180%)`；不支持模糊的引擎回退实色。
> 柔底（`-bg`）一律**实色**，不再用 10~14% 透明色叠在壁纸/卡片上。
> 语义色分两档：`-ink` 只给文字/图标，`-bg` 只给柔底；实心块、圆点、进度条、描边用不带后缀的
> `--color-danger/success/warning`。**全站按钮统一中性口径 `.qd-btn`**（`bg-tertiary` 底 +
> `--color-hairline` 描边 + 500 字重），主次靠位置、分组与 `--color-cta-*` 表达，
> 禁止新增白色/靛蓝实心 CTA；白字压强调色小徽章/开关才用 `--color-accent-fill`。

**这三组新 token 是分层方式的核心，用错等于回到旧样式**：

- `--color-card-bg` 比 `--color-bg-secondary` 亮一档，**卡片靠它分层**，不靠描边和投影。
- `--card-border-color` 与 `--color-hairline` 同根：实色档直接 `var(--color-hairline)`，
  材质档各提一档到 `.10`（深白 10% / 浅墨 10%），顶光由 `--card-highlight` 提供；
  写死高对比描边会让深色卡片又长出一圈亮边。
- `--color-popover-bg` 是**面层最高的一级**：下拉、右键菜单、命令面板、模态。
  卡片底提亮后，浮层若还用 `bg-secondary` 会比它盖住的卡片更暗，
  看起来像在卡片上挖了个洞。凡是 `position: absolute/fixed` 且会盖住内容的面层，用它。
- `--color-select-bg` 只给「列表行 / 导航项当前选中」，现代简约档为中性高亮（不用彩色底 + 左竖条）；
  `--color-accent-bg` 留给 chip、开关型按钮（`.qd-btn.is-on`、`.seg-btn.active` 这类）。两者不要混用。
- `--color-check-bg` / `--color-check-border` 专给勾选框和单选框。**不要复用
  `bg-tertiary`**：它需要的是「永远实色的凹槽」，与控件底色职责不同。旧版材质档
  曾把 `bg-*` 改成半透明，正是这个独立 token 保住了 14px 小方块不发虚；
  现在 `bg-*` 恒实色，语义仍独立，不要合并。
- `--color-terminal-bg` 在 `html.qd-backdrop` 下是**半透明**（深 `rgba(14,16,24,.72)` /
  浅 `rgba(255,255,255,.85)`），关掉材质时是实色。它喂给 xterm 6 的 `theme.background`，
  会被原样写成 `.xterm-scrollable-element` 的内联背景（DOM renderer，不需要
  `allowTransparency`）。凡是「必须盖住底下内容」的地方（光标反色文字 `cursorAccent`、
  `.sess-overlay` 连接中/失败遮罩）一律用 `--color-terminal-bg-solid`。

**材质档位（`html.qd-backdrop`）另有一组窗口底 token，只给大面积铺底层用**：

| token | 深色 | 浅色 | 用在哪 |
|---|---|---|---|
| `--color-window-bg` | `rgba(9,10,15,.52)` | `rgba(255,255,255,.58)` | `.app-content`、独立窗口内层根 |
| `--color-window-bg-2` | `rgba(14,16,24,.62)` | `rgba(248,249,253,.70)` | 主侧栏 `.sidebar`、设置菜单 |
| `--color-acrylic-bg` | `rgba(52,56,70,.90)` | `rgba(255,255,255,.90)` | 命令面板 / 覆盖层抽屉 |
| `--color-modal-bg` | `rgba(52,56,70,.96)` | `rgba(255,255,255,.96)` | 设置面板（遮罩 `blur(24px)` 抹平底页） |
| `--color-settings-bg` | 实色（= `bg-primary`） | 实色 | 历史别名，现未被引用 |

材质档四级阶梯：窗口 `.52` < 侧栏 `.62` < 卡片 `rgba(255,255,255,.06)`（比合成窗口底亮一档，不再比底更暗）< 浮层 `.90` / 模态 `.96`；浅色对应 `.58 / .70 / .48 / .90 / .96`。
外壳（`.app-container` / `.ssh-standalone`）另铺一组**极淡内建径向光斑**（深 `.06/.04/.04`、浅 `.08/.05/.05`，顶部居中 50% 0% + 左右 18%/82% 0% 对称，不再向右偏亮），只为纯色/暗壁纸下兜底一点色温层次；`background-image` 画在窗口底 `.52` 之上，alpha 一高就会盖住壁纸变化、被读成写死的渐变贴图，色相仍由桌面壁纸主导。深色材质档卡片顶光 `--card-highlight` 同步降到 `rgba(255,255,255,.04)`。
**标题栏材质**：`services/theme_windows.go` 在材质开时**不设** `DWMWA_CAPTION_COLOR`（该属性只收 COLORREF、无 alpha，一设就把 Mica/Acrylic 盖成实色），仅材质关时设成窗口底色避免暖棕。
关材质时 `--color-window-bg` / `-2` / `--color-acrylic-bg` 是 `bg-primary/secondary` 的**别名**（值逐像素相同），只有材质档才换成 rgba。
**不要在 `html.qd-backdrop` 里把 `--color-bg-primary/-secondary/-tertiary` 改成半透明**：
90 多个组件把这组 token 当作输入框、textarea、代码块、表头、表格行、选中态的底色
（全项目 494 处声明），一旦半透，承载文字的控件会一起透出壁纸。
但**允许在深色材质档提亮为实色**（深 `#32363f` / `#383c48` / `#404553`，选择器必须
写 `html.qd-backdrop:not([data-theme="light"])`，别用裸 `html.qd-backdrop`，否则浅色
材质档的按钮 / chip / 输入框会一并染成深灰）：窗口底 `.52` 叠壁纸后合成约 `#343741`，
亮壁纸下卡片 `.06` 合成约 `#525359`，若控件仍停在实色档 `#0d0d0f` / `#1d212c` 或过暗的
`#262933` / `#2e313c`，反差会放大成黑洞。浅色材质档保持浅色实色
档同值（`#f4f6fa` / `#f8f9fc` / `#ffffff`）。正确做法是「窗口底单独一组半透明 +
组件层保持实色」，材质只从主侧栏、内容区留白、卡片缝隙透出。多栏页左栏与 L3/L4 及更深的大面积铺底必须在材质档让开（`style.css`
里 `html.qd-backdrop .app-content` 下那两组规则：左栏 / 引导层一组，场景三栏 /
笔记预览 / 知识库预览 / 网盘列表一组），否则这些层自己铺的不透明 bg-* 会切断
`.app-content` 那层半透明底，形成「比周围更深的死黑板」——这才是「开了材质反而
难看」的真凶，和窗口 alpha 无关，别去调全局透明度掩盖。让开后全页只剩一层底，
内部行头 / 选中态 / 输入框 / 卡片仍由自己的实色 bg-* 兜底。
例外：盖住底下内容的浮层（网盘预览 `.nd-pv`、命令面板、插件窗口）走更实的
`--color-acrylic-bg`；文字承载的编辑器 `.ne-editor` 与各类 overlay 保持实色。
`--color-select-bg` 已是全局唯一中性高亮值（深 `rgba(255,255,255,.10)` / 浅 `rgba(20,28,48,.08)`），材质档不再另设专档覆盖；
剪贴板列表的选中项仍用左竖条 + 内描边，不铺整条实色块。

### 文字四档的亮度下限

深色主题下这四档不是"能用就行"的灰，有硬下限（对比度按压在 `--color-bg-primary` `#0d0d0f` 上算）：

| 档 | 用在哪 | 底线 |
|---|---|---|
| `text-primary` | 正文、列表标题、当前项 | ≥ 7:1 |
| `text-secondary` | 描述、副标题、未选中项 | ≥ 6:1 |
| `text-muted` | 角标/计数这类不连读的记号；连读的 meta 一律升到 `color-text-caption`（见 §2.4） | ≥ 4.5:1（WCAG AA） |
| `text-disabled` | 禁用态，**只此一处** | 可更低，但必须仍能辨认 |
| `text-muted` | 占位符提示（placeholder 整句要能读全，不压到 disabled 档） | ≥ 2.9:1 |

当前四档对齐 demo 的 ink/ink-2/ink-3：`#f2f3f7` / `#c2c8d4` / `#9aa2b2` / `#7c8492`，
`--color-text-caption` 是 `--color-text-secondary` 的别名，保证「说明性小字只降字号、不降色」。
材质档透亮壁纸时卡片底会合成到约 `#525359`，深色文字必须足够亮才能读：旧值 `#a9afbd/#717888/#59616e`
在该底色上只有 3.49/1.73/1.23:1，小字糊成一片；提亮后 secondary 达 4.56:1，实色档梯度保持不变。

两条推论：

- 看到「这段文字太暗」，先查它是不是**误用了 `text-disabled`**；不要反过来把 muted 继续调亮。
- 需要更弱的效果一律换 token，**不许加 `opacity`**：`opacity` 叠在 muted 上等于退回旧值，
  还会连带压暗同一行的图标；禁用态同理用 `text-disabled`，不写 `opacity: .5`。

**误用自查**：`text-disabled` 命中项里，除了 `::placeholder`、`:disabled`、圆点/边框色块
（`background` / `border-color` / `stroke`），其余都是误用：

```bash
grep -rn "color: var(--color-text-disabled)" frontend/src --include=*.vue --include=*.css \
  | grep -v "::placeholder\|:disabled"
```

2026-12 材质档亮壁纸下卡片底合成约 `#525359`，`#7c8492`（disabled）在其上仅 2.03:1，
placeholder 整句末段会淡到像没显示全；15 处 `::placeholder` 统一升到 `text-muted`（`#9aa2b2`）。
2026-11 照这条做了一次全量清理（453 → 84 处）：正文、描述、时间戳、路径、计数、
空态文案、状态值（`off` / `missing` / `pending`）全部回到 `muted`，只留占位符与禁用态。

### 勾选框 / 单选框

原生 `<input type="checkbox">` 由 WebView2 按系统绘制，深色主题下是一块发白的方块，
所以 `style.css` 里统一 `appearance: none` 自绘：14px、`radius-xs`、未选用
`--color-check-bg` + `--color-check-border`，选中用 `--qd-check-color`（默认 accent）
铺实底 + 白勾（SVG background-image，跟着盒子缩放；`input` 是替换元素，
伪元素在 Chromium 下不可靠）。`:indeterminate` 画横杠，`:disabled` 降透明度。

- **组件里不要再写 checkbox 的尺寸和外观**。之前 12 / 13 / 14 / 15 / 16px 五种尺寸
  分散在七个文件里，`accent-color` 满天飞；现在只有全局那一条。
- 要换选中色（如指纹确认的红勾），**只改 `--qd-check-color`**，不要另画一套。
- 组件里保留的只有布局相关的（`margin-top`、`flex: none`）。

**面层只有三级，自下而上**：`bg-primary`（页面）→ `card-bg`（卡片 / 列表行）→ `popover-bg`（浮层）。
`bg-secondary` 不再是"卡片色"，它只代表**外壳**（侧栏 / 页头 / 面板头 / 工具栏），
以及卡片**内部**的下沉区（输入框、代码块、chip）—— 那些地方比卡片暗是对的。

### 2.1.1 容器只有两类：面板与卡片

一屏里能同时看到两种容器，它们**不许长得一样**，也不许互相嵌套：

| 容器 | 语义 | 底色 | 描边 | 圆角 |
|---|---|---|---|---|
| **面板** | 页面级分栏：三栏的任一栏、列表栏、预览栏 | `--color-bg-secondary` | 相邻两栏之间**一条** `--color-border`，由 `border-right` 或可拖分隔条提供，只画一次 | 无，贴边铺满 |
| **卡片** | 一块独立内容：总览卡、脚本模板卡、版本表容器、空态示意卡 | `--color-card-bg` | `--card-border-color`（深浅都有极细线 + `--card-highlight` 顶光） | `--radius-md` |

判据一句话：**这一块是"分栏"还是"一块内容"？** 分栏用面板，内容用卡片。

三条禁令：

1. **面板不许拿 `bg-primary` 当底色。** 那和页底同色，只剩一条 1px 线，左栏读起来像
   「页面的空白部分」，右边却浮着卡片，两层分不开——2026-12 环境页左栏就是这样，
   已改回 `bg-secondary`。参照实现：Git 左栏 `.git-side`、笔记树、知识库左栏 `.kb-side`。
2. **卡片不许写死 `1px solid var(--color-border)`。** 深色主题下每张卡片都会长出一圈亮边，
   一律 `--card-border-color`。
3. **同一层级不许混用**，也不许「卡片里再套卡片」：面板里放卡片 / 列表行，页底上放卡片。

面板为什么还留那条线：浅色主题 `bg-secondary`（`#f8f9fc`）与 `bg-primary`（`#f4f6fa`）
只差 4/255，去掉描边就完全看不出分栏——和「卡片在浅色必须描边」是同一个道理。
线只画一次：Git 用可拖分隔条（`.vsplit`）就不再加 `border-right`，否则是双线。

其余（终端调色板 20 项、代码块、日志级别、搜索高亮、toast）见 `style.css`，同样双主题成对。

### 2.2 尺寸与阶梯

| 阶梯 | 值 | 用途 |
|---|---|---|
| 间距 | `--space-1..11` = 2/4/6/8/12/16/20/24/32/40/48 | 组件内边距与块间距 |
| 页面留白 | `--page-gutter` 12 / `--page-gutter-tight` 12 | 见 §2.2.1，两档同取 `var(--space-5)`，消除切页左缘横跳 |
| 卡片内边距 | `--card-pad` 16 / `--card-pad-tight` 12 | 内容卡 / 密集列表卡，见 §2.2.1 |
| 圆角 | `--radius-xs` 4 / `-sm` 7 / `-md` 10 / `-lg` 12 / `-full` / `-2xs` 2 | 控件 7、卡片 10、浮层 12；`-2xs` 给进度格/滚动条/高亮微圆角 |
| 阴影 | `--shadow-card`（深色 `none`、浅色 `0 1px 2px rgba(16,24,40,.06)`）/ `-md` / `-lg`=`-pop` / `-sm` | 静态容器靠色阶不靠阴影；`-lg` 与 `-pop` 同值，`-border-right` 已废弃为 `none` |
| 动效 | `--transition-fast` 110ms / `-base` 160ms / `-slow` 220ms | 页面切换用 opacity + `scale(.994→1)`，无上下位移（§5） |

#### 2.2.1 页面留白：只准两档

内容区左右留白不许再写裸 `16px` / `20px` / `0`。按「这页有没有常驻侧栏」分两档：

| 档 | 值 | 页面 | 页头 |
|---|---|---|---|
| 普通页 `--page-gutter` | 12 | 总览、待办、定时任务、网站监控、剪贴板、文件搜索、知识库*、书签、下载器、网盘、插件 | `.qd-page-header`（默认） |
| 面板密集页 `--page-gutter-tight` | 12 | Git、环境管理、笔记、工作空间、凭据库、脚本、知识库、文件搜索 | `<PageHeader class="is-tight">` |

\* 知识库/文件搜索是「列表 + 预览」两段水面，按面板型算。

三条硬规则：
1. **页头与内容必须同档**。三栏页的面板左缘在 12，页头标题也走 12（`.is-tight`），
   否则标题与卡片左缘不齐。
2. **外壳留白只出现一次**。`--page-gutter` 只能落在页级容器上（`.qd-page-body` /
   `xxx-body`），内部列表行、卡片不许再补一层左右 padding —— 原来 Git 左栏
   `padding: 2px 0 12px` 与 body 的内边距叠加，实际左缘成了 28。
3. **居中限宽只给阅读型内容**（`.dash` 1680、设置 `.settings-max` 768）。设置面板
   的内容列靠左对齐 `--page-gutter`，不再水平居中：一页设置是「读一行改一行」，
   每行左缘要在一条竖线上，居中会让窄页整块浮在中间、切页时左缘横向漂移。

卡片内边距同理两档：内容卡 16（`--card-pad`：总览卡头、下载统计条），
一行一项的密集列表卡 12（`--card-pad-tight`：待办项、下载任务行）。
判据是「一屏要看多少条」，不是卡片层级。

**高度基准（全应用统一，不得自造）**

| 元素 | 高度 | 水平内边距 |
|---|---|---|
| 一级页头 `.qd-page-header` | 60（`min-height`） | `--page-gutter` 12（`.is-tight` 同值） |
| 面板头 `.qd-panel-header` | 40 | 14 左右 |
| 工具栏 `.qd-toolbar` | 44（8+28+8） | 16 |
| 按钮 `.qd-btn`（= **md**） | 30 | 12 |
| 小按钮 `.qd-btn-sm`（= **sm**） | 24 | 8 |
| 大按钮 `.qd-btn-lg`（= **lg**） | 32 | 16 |
| chip（筛选 / 视图切换，`radius-full`） | 22 | 9 |
| 图标按钮 `.qd-icon-btn` | 26×26 | 0 |
| 行内按钮 `.qd-row-btn` | 22×22 | 0 |
| 输入框 `.qd-input` / 搜索行 `.qd-panel-search` | 28 | 9 / 8 |
| 列表行 `.qd-row` | `min-height` 44 | 12 左右 |
| 侧栏导航 `.nav-item` | `min-height` 28 | 10 |
| 徽章 `.nav-badge` | 16 | 4 |

### 2.3 字号阶梯

八档，一档一个用途。**禁止再出现 `10.5` / `11.5` / `12.5` 这类半像素值**——
100% 缩放下 0.5px 字号不产生可辨差异，只会让阶梯失去参照（2026-11 已全量抹平）。

| 字号 | token | 用途 |
|---|---|---|
| 10 | `--text-2xs` | 角标、计数徽章、图表刻度 |
| 11 | `--text-xs` | 分区标题（`.qd-panel-title` / `.navigator-header`）、工具栏/标签条里的紧凑文字 |
| 12 | `--text-caption` | **说明性小字**：卡片描述、空态提示、表头、行副标题、时间与 meta（见 §2.4） |
| 12 | `--text-sm` | 控件文字（按钮、输入框）、页头副标题 `.qd-page-sub`、表格单元格 |
| 13 | `--text-md` | **界面正文基准**：列表行标题、表单值 |
| 14 | `--text-base` | **长文正文**：AI 回复 / Markdown、对话框正文与标题；只用于「读」，不进列表行 |
| 15 | `--text-lg` | 区块标题 |
| 19 | `--text-page-title` | 一级页头标题 `.qd-page-title`（600，对齐 demo） |
| 18 | `--text-xl` | 引导页标题、区块标题、仪表盘问候语、图标占位字号 |
| 24 | `--text-2xl` | 数据展示（统计读数）、长文 h1，**不进列表** |

**展示档（不参与正文八档）**：`--text-3xl: 28` / `--text-4xl: 34` / `--text-5xl: 48`，
只用于空状态图标与大数字读数这类展示场景。它们**不进正文八档**，不要拿来当列表行、
表单值或长文字号；正文字号一律用上表八档。

`--text-base` 名字里的 base **不是阶梯起点**：13px 的 `--text-md` 才是界面正文基准，
14px 是给「需要连读几行」的长文单独加的一级。
**不再有「允许直接写 14px」的例外**：2026-11 已把散落的 14px / 20px 全量收进
`--text-base` / `--text-xl` / `--text-2xl`。唯一还能写裸字号的地方是
`StatusPage` 导出的**独立 HTML 快照** —— 那份文档不加载本仓库 CSS，所有
`var(--…)` 都会静默失效，色值、圆角、字号必须写具体值（尤其别写 `var(--radius-*)`，
会退化成直角）。
28 / 34 / 48 即上面三档展示字号，只出现在图标字号与超大数字读数上，属特例，不要复用进正文。

> 分区标题不再大写、不再加 `letter-spacing`：中文没有大小写，`uppercase` 对中文无效，
> 剩下的只有「字距被拉开」。标题的层级靠字号与字重表达，不靠字距。

**注意字号与正文档位的关系**：存量里 11px 仍剩 60 余处，全部是角标/计数这类
「不连读的数字或单字」，这是历史密度决定的，不是目标值。新增的「列表标题 / 卡片标题 / 表单标签」
一律 13px 起，不要在 11px 上继续堆正文。

### 2.4 说明性小字：弱化只能用一种手段

`font-size: 11px` **加** `color: var(--color-text-muted)` 是双重弱化——小字号本身笔画更细，
再乘一个更暗的色，同一段话被压两次，在 `#0d0d0f` 上对比度掉到 4:1 附近，读起来发糊。
2026-12 起这类文字统一走 caption 档，**只降字号、不再降色**：

```css
/* 唯一正确写法 */
font-size: var(--text-caption);   /* 12px */
color: var(--color-text-caption); /* = text-secondary，随主题跟随 */
/* 也可以直接用工具类 */
<p class="qd-caption">…</p>
```

| 文字性质 | 字号 | 颜色 |
|---|---|---|
| 说明性小字（描述、提示、表头、meta） | `--text-caption` | `--color-text-caption` |
| 角标 / 计数徽章 / 图表刻度 | `--text-2xs` | 可继续 muted（不连读，尺寸优先） |
| 控件文字（按钮、输入框） | `--text-sm` | 按控件态 |

判据：**这段字需要连读吗？** 需要连读（哪怕只有一行「抓取网页标题并写入日志文件」）
就不能 11px + muted；只是「3」「12:40」这种单个记号，才可以留在角标档。
需要更强的存在感就升到 `--color-text-secondary`（同 caption 色），需要更弱就说明这段字该删。

### 2.5 状态语义色（角标 / 指示点）

**一个颜色只表达一个意思，一个意思只用一种颜色。** 2026-12 前橙色同时出现在
「待办到期数」「运行时更新角标」「定时任务按钮图标」上，红色同时用于「监控离线」和
「插件可更新」——用户看到颜色只能猜。现在固定四档：

| 语义 | token | 形状 | 用在哪 |
|---|---|---|---|
| `info` 正在发生 | `--color-accent`（蓝） | 7px 圆点，运行中呼吸 | 侧栏 AI 后台回答中 / 已完成待查看 |
| `count` 纯计数 | `--color-bg-tertiary` 底 + `--color-text-secondary` 字 | 数字胶囊 + 细描边 | 侧栏待办到期数 |
| `warn` 有可做的事 | `--color-warning`（橙） | 数字胶囊 / 6px 点 | 运行时/插件有新版本、待审批、配置未保存 |
| `danger` 故障 | `--color-danger`（红） | 数字胶囊 | 监控离线、崩溃记录 |

实现落点（改色只改这四处，别在页面里另写）：
`Sidebar.vue` 的 `.nav-badge.tone-*` 与 `.nav-dot`、`SettingsModal.vue` 的 `.menu-badge.tone-*`、
`EnvironmentPage.vue` 的 `.qd-upd-badge` / `.env-update-dot`。色值来源统一是
`composables/useNavBadges.ts` 的 `SOURCES`（`tone` 字段），**不要给单个页面写死颜色**。

两条硬规则：
- **指示点必须有 tooltip**：数字胶囊带 `title="{n} 个…"`，圆点带状态文案，
  且整行 `title` 在无 `hintKey` 时让给指示点（7px 圆点单独悬停几乎点不中）。
- **动作按钮不许用语义色**：`.qd-btn` 一律中性灰，「恢复所有」「立即执行」这类
  是动作不是状态；橙色/红色只出现在状态指示物上。

**类别身份色不在上表内**：定时任务类型图标用 `--color-cat-dir` / `-command` / `-http` / `-ai`
（见 `style.css`），它们表达「这是什么」，不是「出事了」。目录的琥珀色相与 `warn`
接近，是色相占满后的妥协——所以类别色**只准出现在带文字的徽标和 34px 图标块上**
（有文字兜底），绝不落到小圆点/角标上。改状态色时不要去动 `--color-cat-*`，反之亦然。

---

## 3. 组件清单（只准用这些）

### 3.1 页头（只有两级）

**一级页头一律用组件 `components/PageHeader.vue`，不要再手写三段式 DOM。**
2026-11 已把 14 个页面里逐字复制的 `.qd-page-header` 外壳收敛到组件；
2026-12 又把「副标题位置 / 操作区容量」两处不一致收进同一份定义。

组件的三段结构（缺省即省略，不留占位）：

| 段 | 内容 | 位置 |
|---|---|---|
| ① 标题块 | `title` + `subtitle`，或 `#titles`（图标 / 计数 / 外层转发） | 左侧 |
| ② 中间填充 | `#default`（搜索框、标签条、引擎状态），没有就让 ③ 贴右 | 中部 |
| ③ 操作区 | `#actions`（组件自动包 `.qd-page-actions`），或默认插槽里自己写 | 右侧 |

**副标题只能占标题块第二行**（`.qd-page-titles` 是 column）。历史上
`.qd-page-sub-inline` 让副标题跑到标题右侧，于是「总览是两行、知识库是一行、
剪贴板有时没有」，页头第一眼出现三种高度。该类已删除，不要再加回来；
长说明挂 `title` 属性，不要塞进副标题。

**视图切换不属于页头**：列表/日历、活动/状态这类 tab 跟的是「这份数据怎么看」，
不是「这一页是什么」。放进页头会把 60px 的标题行变成两层工具栏，页头高度
随「这页有没有 tab」跳动。统一走页头正下方的 `.qd-viewtabs` 独立横栏
（透明底 + `--color-hairline` 下缘线，`.qt-btn.active` 中性高亮 + 内描边），
切换时内容区顶部基线不动：

```html
<PageHeader :title="…" :subtitle="…">…</PageHeader>
<div class="qd-viewtabs">
  <button class="qt-btn" :class="{ active: view === 'list' }" @click="view = 'list'">列表</button>
  <button class="qt-btn" :class="{ active: view === 'cal' }" @click="view = 'cal'">日历</button>
</div>
```

已落地：定时任务（列表/日历）、网站监控（活动/状态）。别再各写 `xxx-viewtabs`。

```html
<!-- 新页面首选（纯文本） -->
<PageHeader :title="t('xxxTitle')" :subtitle="t('xxxSubtitle')">
  <template #actions>
    <button class="qd-btn">新建</button>
  </template>
</PageHeader>

<!-- 带图标 / badge / 中间搜索框 / 更多菜单 -->
<PageHeader>
  <template #titles>
    <h2 class="qd-page-title"><Icon :size="16" />{{ t('xxxTitle') }}</h2>
    <span class="qd-page-sub">{{ t('xxxSubtitle') }}</span>
  </template>
  <div class="qd-page-fill"><QdSearchBox v-model="q" /></div>
  <template #actions>
    <div class="qd-action-group">
      <button class="qd-icon-btn" :title="t('refresh')"><RefreshCw :size="14" /></button>
      <QdMoreMenu :title="t('moreActions')">
        <button class="qd-more-item" @click="openImport"><FolderInput :size="13" />{{ t('import') }}</button>
      </QdMoreMenu>
    </div>
    <span class="qd-action-sep"></span>
    <button class="qd-btn">新建</button>
  </template>
</PageHeader>
```

<!-- 存量页面迁移前的等价 DOM（仅供理解，不要再新写） -->
```html
<!-- 一级页面：60px，标题 19px，右侧动作区自动靠右 -->
<div class="qd-page-header">
  <div class="qd-page-titles">
    <h2 class="qd-page-title">环境服务</h2>
    <span class="qd-page-sub">可选副标题</span>
  </div>
  <div class="qd-page-actions">
    <div class="qd-action-group">
      <button class="qd-btn">刷新</button>
      <button class="qd-icon-btn">…</button>
    </div>
    <span class="qd-action-sep"></span>
    <button class="qd-btn">新建</button>
  </div>
</div>

<!-- 二级面板：40px，标题 11px 大写 -->
<div class="qd-panel-header">
  <span class="qd-panel-title">场景</span>
  <span class="qd-panel-chip">当前集合名</span>
  <div class="qd-panel-actions"><button class="qd-icon-btn">…</button></div>
</div>
```

- 页头需要中间控件（搜索、标签）时用 `.qd-page-fill` 占位，动作区靠 `.qd-page-actions` 的 `margin-left:auto` 自己贴右。
- **右侧动作规则：1 主 + 2 次，再多就收进 ⋯。** 最多 1 个主按钮（`.qd-btn`，给这一页的主操作）
  + 最多 2 个次要动作（`.qd-action-group` 里的图标按钮 / `.qd-btn`），两者之间用
  `.qd-action-sep` 一条 16px 短竖线分开；没有主操作的页面只放一组、不画线。60px 的页头里
  平铺 5~7 个同级按钮时，「这页要做的事」和「顺手的工具」一样重，视线没有落点，窗口一窄还会整排换行。
  第 3 个及以后的低频动作一律进 `QdMoreMenu`（自带键盘导航与外部点击关闭），
  菜单项用 `.qd-more-item`，不可逆动作用 `.danger`。
  类名刻意不带 `.qd-page-actions` 前缀：Git 顶部是 `.bar-actions` 工具栏，也用同一套。
- **页头主按钮最多 1 个（硬规则）。** 「一屏」按可视区域算：页头 + 内容区 + 空态卡 +
  常驻提示条都在同一屏里，弹窗 / 抽屉里的不算（那是独立层）。现代简约档**全站按钮统一中性样式**
  （`.qd-btn` + `--color-bg-tertiary` + `--color-hairline`），不再靠白色/靛蓝实心块区分主次；
  主按钮靠「页头唯一带文字的动作 + 位置」表达，出现两个同级文字按钮会让「这页要做什么」没有落点。
  两种高频冲突的定法：
  - 页头主按钮 = 空态里的主按钮（同一动作）：页头只留图标或收进 `⋯`，把文字按钮留给空态。
  - 危险动作和普通动作并列、权重相同：危险动作移出操作区，能进 `⋯` 就进 `⋯`（配 `.danger`），
    必须常驻就用 `.qd-btn-danger`，不与主按钮同组。
- **同一行里的按钮必须是同一族。** 密码框右侧「显示 / 复制 / 生成密码」统一用 `.cred-tool`：
  同高、同描边、同底色，带文字的那个只是 `width:auto`。判断标准——把它们单独截图出来，
  应该像同一个组件库出的东西。
- **主按钮必须是"这一页要做的事"，不是"顺手工具"**：新建、安装、保存、推送这类才配常驻文字按钮；
  在线市场、检查更新、刷新、导出这类一律图标按钮或收进 `⋯`，避免一排同款按钮谁也看不出先点哪个。

- **任何页面不许再写 `xxx-header`。** 存量 5 种写法（10/14/16/20px 内边距、14/15/18px 标题、有无分隔线）已全部迁移；新增一律用上面两个类。

### 3.2 按钮（四种尺寸，一套中性语气）

**尺寸只有四档，一律 `border-radius: var(--radius-sm)`（chip 用 `--radius-full`）。
定高 + `0 Npx` 内边距 + `display: inline-flex; align-items: center; justify-content: center`
是同一个盒子配方 —— 三件缺一件就会出现"文字顶到上沿"或"图标和文字粘在一起"。**

| 档 | 高度 | 左右内边距 | 字号 | 用在哪 |
|---|---|---|---|---|
| **lg** | 32 | 16 | 13 | 对话框底部主/次行动、引导页 CTA、设置页 `.cfg-btn` |
| **md**（默认） | 30 | 12 | 12 | 页头动作、工具栏、列表行尾、卡片内主操作 |
| **sm** | 24 | 8 | 11 | 三栏面板头、密集工具栏、弹窗内次要操作 |
| **chip** | 22 | 9 | 11 | 筛选标签、视图切换（`--radius-full`） |

| 类 | 用途 |
|---|---|
| `.qd-btn`（含 `.qd-btn-primary` / `-soft` / `.btn` / `.btn-primary` / `.btn-soft` 别名） | **全站唯一中性按钮口径**：30px + `bg-tertiary` 底 + `--color-hairline` 描边 + 500 字重；不再有白色/靛蓝实心分叉，新代码只用 `.qd-btn` |
| `.qd-btn-danger` | 破坏性动作：淡红底 + 红字，hover 转实红 |
| `.qd-btn.is-on` | 开关型已选中：`--color-select-bg` 底 + `--color-hairline` 内描边 + 主文字色 |
| `.qd-btn-sm` / `.qd-btn-lg` | 表格行尾、卡片内部 / 对话框大行动 |

> **按钮只有一套视觉**：`app.css` 用逗号选择器组把 `.qd-btn` / `.btn` / `.qd-btn-primary` /
> `.btn-primary` / `.qd-btn-soft` / `.btn-soft` 全部收敛到同一盒模型与中性配色。
> 用逗号而非 `:is()` / `:where()`，因为宿主是 WebView2（见 §6）。**禁止新增 `.qd-btn-ghost`
> 或组件私有的 `.primary` 覆写**——它们正是「一屏好几套按钮」的来源。
>
> **历史类名（`.op-btn` / `.log-btn` / `.svc-btn` / `.tb-btn` / `.sess-btn` …）**：
> 分散在 30 多个组件的 scoped 样式里，改名风险远大于收益，已把它们的**盒子值**逐条对齐到
> 上表四档（圆角统一 `radius-sm`）。新增代码不许再造这类类名；改的时候保留类名、只改值。

图标按钮统一 `.qd-icon-btn`（26×26，`padding: 0` 必须写死）。
**`.qd-icon-btn` 的定义在 `app.css`**，不要在 `panels.css` 里重复一份 —— 曾经它只在 `panels.css` 里，于是只引 `app.css` 的页面拿到浏览器默认按钮样式（白底方块）。

### 3.3 输入框

- 独立输入：`.qd-input`（28px，`bg-tertiary` 底，focus 转 `--color-border-focus-soft` 中性边，无蓝光晕；所有输入框 / 组合输入容器的 `:focus` / `:focus-within` 同口径）。
- 带图标：`.qd-input-wrap > svg + .qd-input`（图标绝对定位，输入框左内边距 28）。
- 三栏过滤行：`.qd-panel-search` + `.qd-search-input`（**`max-width: 380px`**，否则项目栏会把搜索框拉满上千像素）。

### 3.4 行 / 卡片 / 空状态

- 列表行：`.qd-row`（`min-height:44`、`padding:8px 12px`、`gap:10px`、`border-bottom:1px solid --color-hairline`、`border-radius:0`）
  - 内部：`.qd-row-icon`(24) + `.qd-row-main` > `.qd-row-title` / `.qd-row-sub` + `.qd-row-actions`
  - 状态：`:hover` = `bg-hover`；`.active` = `select-bg` 中性高亮 + 极淡内描边（**无左竖条、图标不变色**）；`.dragging` = `opacity:.4`
- 卡片：`.qd-card`（`--color-card-bg` + `--card-border-color` + `--card-highlight` 顶光 + `radius-md`；深浅都带极细线，材质关为实色阶梯，材质开为半透毛玻璃）
  - **卡片里不许再套 `.qd-card`**：没有更高一档的亮度可用，套了只能靠加描边，等于回到三层装饰
  - 卡片**内部**的输入框 / 代码块 / chip 用 `bg-secondary` 或 `bg-tertiary`（比卡片暗 = 下沉），这是对的
- **网格卡片**（插件 / 市场这类「一屏十几张、每张一个对象」）固定三段式，顺序不许变：
  - **头**：图标底托（统一尺寸 + `bg-tertiary` + 1px 边；插件自带彩色 PNG 也只放进去，不另调色）
    + 名称（`text-md` / 600 / 单行省略）+ 右上角状态徽标（同色圆点 + 文字）
  - **中**：描述固定两行（`-webkit-line-clamp: 2` + `min-height: 2em × line-height`；**没有描述也占位**，
    否则同排卡片底边参差），颜色用 `text-secondary`——它是卡片里唯一的"说明"，用 muted 等于没写
  - **尾**：`v1.0.8 · 分类 · 权限` 一行小字（`text-2xs` / muted，整行省略，全文进 `title`）
    + 右下角**唯一**一个 CTA（打开 / 启用 / 命令），不给第二个同级按钮
  - 等高：卡片 `display:flex; flex-direction:column`，尾部 `margin-top:auto`。描述长短、命令行有无
    都不该让底边参差
- **禁止把元信息做成灰底小胶囊**（`bg-tertiary` + 圆角 + padding 的 chip 排一行）：200px 宽的卡上
  它们把一行切成四块碎片，每块都读不进去。权限、分类、能力名一律纯文本 + `·` 分隔
- 浮层（下拉 / 右键菜单 / 命令面板 / 模态 / 通知中心）：`--color-popover-bg` + `--popover-border-color` +
  `--shadow-pop`（或 `-lg`），`radius-md` 起步、`-lg` 给模态。
  **浮层是唯一允许带投影的一级**；它比任何静态层都亮，所以盖在卡片上不会像挖了个洞
- 空状态：`.qd-empty` > `.qd-empty-icon`(44 方底 + 1px 实线 + `bg-tertiary` + inset 上沿高光) +
  `.qd-empty-title` + `.qd-empty-hint` + `.qd-empty-cta`
  - 图标本身**只用 20**（§3.5）。容器固定 44×44 + `flex` 居中，**不要**用
    `padding + content-box` 去"适配任意尺寸"——28/30/36/48 会各自撑成 48~68，同屏不同页大小不一
  - 空态**不套卡片**：不写 `card-bg` / 浮层描边 / `shadow-md`。投影是浮层的专属（见上一条），
    空态做成浮岛就是把一块弹窗砸在空白页上
  - 图标不许加 `opacity` 压淡（细线图标会被洗成灰雾），也不加外发光 / 呼吸动画
- 整页引导：`.qd-guide` > `.qd-guide-inner` + 标题/描述 + `.qd-guide-cta` + `.qd-guide-steps`（3 列 grid，≤660px 折 1 列）

### 3.5 图标

用 `@lucide/vue`，尺寸只用 **14 / 15 / 16 / 20**（页头按钮 14、行内 16、空状态 20）。
图标继承 `currentColor`，**不要给 svg 单独写 fill 色**。

### 3.6 分类切换（分段控制器）

一屏里有 3 个以上互斥分类（全部 / 安全工具 / 开发工具 …）时，用**一条灰轨道 + 一个实块**表达，
不要平铺一排透明 tab：

- 轨道：`bg-secondary` + 1px `--color-border` + `radius-md` + 内 3px padding，`flex-wrap: wrap`
- 项：`radius-sm`、`padding: 4px 10px`、`text-xs`，hover 用 `bg-hover`
- 选中：`accent-bg` 底 + `accent-border-strong` 边 + accent 字 + 600 —— **不许只让文字变色**
- 计数跟在标签后（`text-2xs` + `opacity: .6`），不单独占一列

原因：十几个分类平铺成小字时，选中项只靠一点淡蓝几乎找不到锚点；有轨道才读得出「这是一组单选」。
已落地：插件页分类条（`.cat-track` / `.cat-tab`）。

---

## 4. 页面骨架（新页面照抄）

```html
<template>
  <div class="qd-page">
    <PageHeader :title="t('xxxTitle')" :subtitle="t('xxxSubtitle')">
      <template #actions>
        <button class="qd-btn">{{ t('xxxNew') }}</button>
      </template>
    </PageHeader>
    <div class="qd-page-body"><!-- 可滚动内容，左右 --page-gutter（20） --></div>
  </div>
</template>
```

- 页容器**不要加 padding**：页头必须通栏，内边距由 `.qd-page-body` / 内容块自己承担。
  历史上监控、定时任务、待办、插件把 padding 加在页容器上，页头缩在里面，与其它页错位 20px。
  网盘页仍是个例外（`.netdisk-page` 带 padding + 给页头负 margin 抵消），加新页不要照抄这套。
- 三栏页用 `padding: 0 var(--page-gutter-tight) var(--page-gutter-tight)`，页头同时加
  `class="is-tight"`，两处同档（详见 §2.2.1）。
- 列表类页面：`.qd-toolbar`（筛选条）+ 滚动区，滚动区自己 `flex:1; min-height:0`。
- 滚动容器必须是 flex 子项且 `min-height: 0`，否则内容一多整页被裁、滚不动。

---

## 5. 交互状态

| 状态 | 表达方式 | 禁止 |
|---|---|---|
| hover（行 / 按钮 / 图标） | 底色 `bg-hover`，文字升一档 | 改字号 / 位置（位移只允许给可点卡片，见下一行） |
| 选中（列表行/导航项） | 底色 `select-bg` 中性高亮 + `--color-hairline` 极淡内描边，图标保持中性 | 左缘彩色竖条、图标变色、整行文字变蓝（现代简约档已去竖条） |
| 选中（chip / 开关型按钮） | 底色 `select-bg` + `--color-hairline` 内描边 + 主文字色（`.qd-btn.is-on`） | 与列表行选中混用彩色底；再起一套白色/靛蓝实心 |
| 键盘焦点 | `:focus-visible` 2px accent 外框 | 去掉 outline 又不给替代 |
| 禁用 | 文字转 `text-disabled`，整块控件透明度只用 `--opacity-disabled`(0.45) / 输入框整块 `--opacity-disabled-soft`(0.6)，`cursor: not-allowed` | 写 `0.35`/`0.4`/`0.5`/`0.55` 字面量；给正文文字叠 opacity |
| 加载中 | 原位换成 `<Loader2 class="spin">`，宽度不变 | 按钮变宽/抖动 |
| hover（可点卡片） | `translateY(-2px)` + 边框转 `--color-border-light` + `--shadow-md`（仅个别网格卡） | 用在列表行 / 导航项上（整列一起动，像排版错位）；带 `prefers-reduced-motion` 时不位移 |
| 页面切换 | `opacity` + `scale(.994→1)` 入场、`opacity` 淡出，离场 110ms / 入场 160ms（out-in） | 上下位移 `translateY`（玻璃层是静态浮层，滑入像抽屉） |
| 状态徽标（运行中 / 就绪 / 已停用 / 已崩溃） | 同色 5px 圆点 + 文字；只有运行中 / 启动中做 2.2s 呼吸 | 静止状态也做动效（整页噪音）；只给颜色不给文字 |
| 异常读数 | **只染数字**（`--color-danger`）+ 2.4s 呼吸 | 整块卡片变红 / 整块闪（一屏多张卡时像全都在报警） |
| 拖拽分隔条（列宽 / 行高） | 命中区 5–7px，**视觉只有 1px**（`::after` 画线）；`margin: -2px`（横向 `-3px`）把多出的命中区收回，布局占位保持 1px；hover / 拖动时线转 `accent` | 让命中区参与布局：4px 透明条 + 1px 边框等于 5px 空缝，6px 实心带 + 上下两条边等于 8px —— 用户看到的就是「线变粗了」 |

> 「选中（列表行/导航项）」覆盖**所有**列表当前项：三栏 `.qd-row`、知识库文档行、
> 剪贴板条目、Git 提交行 / 工作区条 / 文件行、侧栏 `.nav-item.active`。
> 现代简约档只有一组信号：「`--color-select-bg` 中性高亮 + `--color-hairline` 极淡内描边
> + 图标中性」，不再用左缘彩色竖条或图标变色。`outline` 是焦点环的语言，不拿来画选中；
> `hover` 也不能和选中长得一样，否则鼠标划过一整列时每条都像被选中。

对比度底线：正文 ≥ 7:1，次要 ≥ 4.5:1，禁用态允许低但必须**仍可辨认**。

**分隔条的自查**：把两条相邻容器的 `getBoundingClientRect()` 相减，间隙必须等于 1px；
分隔条盒子的 `left`/`top` 会落在边界外 2–3px（那是收回来的命中区），但**线**（`::after`）
必须正好压在边界上，偏差 0px。2026-11 全项目四处把手按此收口：`GitPage` 的 `.vsplit` /
`.splitter`、`NoteManagerPage` 的 `.tree-splitter`；`AiSidePanel` 一开始就是绝对定位覆盖、
不占布局，可作为参照写法。

**多分区页面的默认位**：带「左导航 + 右内容」的页面（设置、扩展这类）打开时必须直接有内容 ——
默认选中第一项，并记住上次关掉时停在哪一项（`localStorage` 存页面键，读时按**当前菜单**校验，
失效或首次使用回落第一项）。停在「请选择左侧菜单项」等于先让用户做一次无用选择，右侧那片空白
还会被读成加载失败。深链（通知中心带 `settings:ai:usage` 这种）只负责这一次跳转，不写记忆。

---

## 6. 禁止事项

| 做法 | 后果 | 正确做法 |
|---|---|---|
| 自造 `xxx-header` / `xxx-btn` | 同类元素多套实现，改一处漏两处 | 用 `qd-*` |
| 直接手写 `<div class="qd-page-header">` 三段式 | 页头外壳又多一份来源，以后改高度会漏 | 用 `<PageHeader>` 组件（§3.1） |
| 列表行操作按钮常驻显示 | 一屏几十个图标按钮，视线没有落点 | 常驻占位 + `opacity` 切换：`.row:hover .actions` / `:focus-within` / 选中行时为 1；**不用 `display:none`**（hover 时行宽会跳）。参见 `KnowledgePage.vue` 的 `.kb-doc-actions` |
| 无前缀的公共类名（`.action-btn` / `.btn`） | 与 `settings.css` 全局类撞车：`border-box` 下 `padding:7px 14px` 把 24px 按钮内容盒算成负数，**SVG 被收缩到 0 宽**，按钮有框、hover 有底色、图标完全没有，且**无任何报错** | 公共类一律 `qd-` 前缀；自查时量 `button` 与内部 `svg` 的 `getBoundingClientRect()` |
| `var(--x, #333)` | 掩盖变量不存在 | 只写 `var(--x)` |
| 用 `--shadow-border` 做页头分隔 | 底色压深后 `0 1px 0 rgba(0,0,0,.08)` 几乎不可见，页头悬空 | `border-bottom: 1px solid var(--color-border)` |
| 阴影做层级 | 深浅主题差异被放大、边缘发糊 | 底色差 + 1px 线；阴影只留给浮层 |
| 组件里写死卡片底色 / 描边 / 阴影（私有 `.card` 覆写） | 材质档开/关、深/浅切换时该页卡片与其它页脱节 | 统一走 `--color-card-bg` / `--card-border-color` / `--card-highlight` / `--shadow-card`（§2.1） |
| 圆角随手写 10/14/16 | 与 token 阶梯对不上，将来改全局圆角必漏 | 只用 4/7/10/12 四档（`--radius-xs/sm/md/lg`） |
| 按钮只写 padding 不定高 | 26/30/35 三种"差不多高"的按钮同屏，看着像三个产品拼的 | 定高 + `0 Npx` + `inline-flex` 居中，见 §3.2 四档 |
| 浮层用 `bg-secondary` / `--color-surface` | 比卡片暗一档，下拉盖在卡片上像挖了个洞 | `--color-popover-bg` |
| 材质档位下给 `.sess` / `.ssh-term` 铺实色 | 连接后右侧终端整片死黑，和左侧透材质割裂；半透明叠三层后材质只剩 2% | `style.css` 里 `html.qd-backdrop .sess, .ssh-term { background: transparent }`，只留 `.ssh-page` 与 xterm 两层 |
| 在 `html.qd-backdrop` 里把 `bg-primary/secondary/tertiary` 改成 rgba | 494 处控件底色一起透壁纸；多栏页左栏再叠一层后左右透过率差一倍 | 窗口铺底改用 `--color-window-bg*`，组件层保持实色，见 §2.1 |
| 给设置面板（`inset:0` 全屏覆盖层）留半透明 | 除了壁纸，还会隐约透出被它盖住的主窗口卡片轮廓，像两层界面叠在一起 | 保持实色 `--color-settings-bg`（默认就是实色） |
| 卡片写 `1px solid var(--color-border)` | 深色主题下每张卡片一圈亮边 | `var(--card-border-color)` |
| 分栏面板用 `bg-primary` 当底色 | 与页底同色，只剩一条 1px 线，左栏读成「页面的空白部分」 | `bg-secondary`，见 §2.1.1 |
| 卡片里再套卡片 | 没有更高一档亮度可用，套了只能靠加描边，等于回到三层装饰 | 面板里放卡片、页底上放卡片，不叠（§2.1.1） |
| 半像素字号（10.5 / 11.5 / 12.5） | 100% 缩放下不可辨，只让字号阶梯失去参照 | 落到最近的一档，见 §2.3 |
| 组件里给 `input[type=checkbox]` 写尺寸或 `accent-color` | 12/13/15/16px 五个尺寸并存，系统绘制在深色下是发白方块 | 全局只有 `style.css` 那一份；换色改 `--qd-check-color` |
| 中文标题写 `letter-spacing: -0.01em` 或 `uppercase` | 中文负字距把笔画挤在一起；大写对中文无效，只剩"字距被拉开" | 层级靠字号与字重表达，字距留空 |
| `:has()` / `@container` / `:is()` | 宿主是 WebView2，旧版整条规则失效且**无报错** | 显式加 class |
| `-webkit-app-region: drag` | 吞掉 mousedown，按钮点不动 | `--wails-draggable: drag` 只给标题栏，内部控件显式 `no-drag` |
| flex 容器同时 `justify-content:center` + `overflow:auto` | 内容溢出被顶出可视区且**滚不上去** | 容器只 `display:flex; overflow:auto`，居中交给内层 `margin:auto` |
| 卡片里把分类 / 权限做成灰底小胶囊 | 窄卡上把一行切成四块碎片，谁也读不进去 | 一行 `text-2xs` 纯文本 + `·` 分隔，全文进 `title`（§3.4） |
| 新增白色/靛蓝实心 CTA、`.qd-btn-ghost`、组件私有 `.primary` 覆写 | 一屏出现好几套按钮语言，白色实心块在深色面层上像贴上去的纸 | 全站统一 `.qd-btn` 中性口径，页头主按钮 ≤1，低频进 `QdMoreMenu`（§3.1 / §3.2） |
| 用 `opacity` 调弱文字 | 叠在 muted 上等于退回旧对比度，还连带压暗同行图标 | 换 `text-secondary` / `muted` / `disabled` 三档（§2.1） |
| 禁用态透明度写 `0.35`/`0.4`/`0.5`/`0.55` 字面量 | 各控件深浅不一，与全站禁用档脱节 | 只用 `--opacity-disabled`(0.45 控件) / `--opacity-disabled-soft`(0.6 输入框整块) |
| 提高材质档内建光斑 alpha | 光斑画在窗口底 `.52` 之上，盖住桌面壁纸变化，材质看起来像写死的渐变贴图 | 深 `.06/.04/.04`、浅 `.08/.05/.05`，顶部居中对称分布，让壁纸主导（§2.1） |
| 材质开时给原生标题栏设 `DWMWA_CAPTION_COLOR` | 该属性无 alpha，一设就把 Mica/Acrylic 盖成实色 | `services/theme_windows.go` 仅在材质关时设（§2.1） |
| 导航切换加上下位移 `translateY` | 玻璃层是静态浮层，页面滑入像抽屉 | `opacity` + `scale(.994→1)` 收敛（§5） |
| 剥 `:not(...)` / 注释前直接判选择器（改禁用态透明度等规则时） | hover 态与注释里的 "disabled" 会被误伤 | 先剥 `:not(...)` 与 `/* */` 再匹配 |
| 页面默认停在「请选择左侧菜单项」 | 右侧一大片空白，被读成没加载出来 | 默认选中第一项 + 记住上次那一页（§5） |

---

## 7. 插件相关界面（只讲宿主侧）

**插件页面本身不归本文管。** 插件的样式规范、令牌与组件在插件仓库
`quickdock-plugins/plugin-ui-style.md`。两套体系互不相通，这条事实划出了本仓库的边界：

- **插件 iframe 拿不到宿主 CSS 变量** —— `utils/pluginBridge.ts` 只把 `data-theme` 写进 iframe 的
  `<html>` 并转发 postMessage，**不注入任何变量**。所以不要在本仓库里给插件写 `qd-*` 类或
  `var(--color-*)` 样式：写过去是空值，整条声明失效且**无任何报错**。
- **窗口材质靠一个布尔标记传达，不注入样式**：`plugin:theme` 消息带 `backdrop: boolean`
  （`usePluginHost.ts` 的 `themePayload()`），桥脚本据此写 `<html data-backdrop="1">`。
  插件侧只需 `html[data-backdrop] body { background: transparent }` 就能让材质透出来；
  标记由 MutationObserver 盯 `.qd-backdrop` 补发 —— 材质是异步确定的，常晚于 iframe onload。
- **插件窗口只允许一层铺底**：`.plugin-standalone`（App.vue 外壳）与 `.pf-iframe` 都必须透明，
  唯一那层在 `.plugin-window`（PluginPage.vue 根节点），材质档用更实的
  `--color-acrylic-bg`（深 `rgba(52,56,70,.90)` / 浅 `rgba(255,255,255,.90)`）—— iframe 内容
  是透明的，窗口底太透会让插件正文直接压在壁纸上。三层半透明叠乘后材质透过率只剩 12%，
  症状是「窗口有材质、页面看不出」。
- 本仓库 `plugins/shared/common.css` 是插件仓库模板的副本（主程序启动时同步给旧插件兜底注入），
  **不在它上面改样式**。
- 宿主配色变更需要搬进插件模板，属插件仓库的流程，见那边文档第 3 节。

宿主自己的三处插件界面，**完全遵守第 3~6 节**：

- **插件管理页 / 插件市场页**是普通业务页：`.qd-page-header` + `.qd-btn*`，不另起页头。
- **插件窗口外壳 `PluginPage.vue`** 的标题栏是 36px（窗口小，不套 44px 页头），颜色与描边仍走 token。
- **插件窗口底色**由 Go 侧 `floatingWindowBackground()` → `services.WindowBackground()` 决定，
  **必须与 `--color-bg-primary` 同值**（当前深 `#0d0d0f` / 浅 `#eef0f3`）。改配色时两处一起改，
  否则内容渲染前首帧会闪一块异色底；`ApplyFloatingTheme` 切主题时会同步调用
  `SetBackgroundColour`。材质档 `.plugin-window` 用 `--color-acrylic-bg`（.86 / .90）。

---

## 8. 改完必须验证（`vue-tsc` 与测试对 CSS 一无所知）

1. `npx vue-tsc --noEmit` —— 只保证类型，不保证样式。
2. **SFC 解析体检**：`@vue/compiler-sfc` 的 `parse` + `compileTemplate` 扫 `src/**/*.vue`。
   漏写 `<script setup>` 开标签时 `vue-tsc` 也会 EXIT=0，只有 `vite build` 才报。
3. `vite build`（沙箱里输出到 `E:/tmp/qd-dist`，避开对 `dist/assets` 的安全删除拦截）。
4. **截图看**：把真实 `style.css` + `app.css` + 组件 scoped 拼成预览页，
   Chrome `--headless=new --force-device-scale-factor=1|2 --screenshot`，**深/浅各一张**，
   逐条检查：三栏顶部基线是否同一水平线、hover 与选中是否可分、禁用态是否还能看见、
   1080px 宽下长路径是否只剩省略号。
5. 预览页**必须包含 App 层的横栏**（场景标签条），否则会得出"看起来是齐的"的错误结论。
