// CodeMirror 6 封装：右侧面板的文件编辑器。
//
// 为什么整体走动态 import：CM 核心 + 本文件只有在用户第一次点「编辑」时才需要，
// 静态引会把 300KB 拖进主包；语言包同理——打开 .go 才加载 lang-go，
// 没用到的语言包永远不下载。
//
// 主题跟随 <html data-theme>：色板复用 hljs-theme.css 的 Atom One 亮暗两套，
// token 用 class 上色（HighlightStyle 的 class 规格），颜色写在 cm-theme.css。

import type { Extension, Text } from '@codemirror/state'
import type { Tree } from '@lezer/common'
// EditorView / keymap / placeholder / @codemirror/language 必须走静态 import：
// @codemirror/language 自身就静态依赖 @codemirror/view，而本文件已被 NoteManagerPage /
// NotePanel 静态引用，所以这两个模块本就在 eager chunk 里；从 aiCodeEditor 里再动态
// import 它们（原写法）会被 rollup 判定为 INEFFECTIVE_DYNAMIC_IMPORT（等于没拆）。
// 改成静态 import 只是如实反映这一事实，不改变任何加载时机，也消掉构建警告。
// codemirror 核心、@codemirror/commands、@codemirror/state、@codemirror/search 以及
// 各 lang-* 语言包仍走动态 import，保留「首次打开编辑器才下载」的懒加载效益。
import {
  EditorView, keymap, placeholder as cmPlaceholder, gutter, GutterMarker,
  // basicSetup 的其余成分（见下方 extensions 里拼的同款清单）：view 家的
  // 行号/选区绘制/光标族 + language 家的缩进/括号匹配/默认高亮。
  // 之所以不再用 codemirror 包的 basicSetup：它把裸的 foldGutter() 写死在里面，
  // 没法给它传自定义 markerDOM——而默认的 ⌄/› 文本字形在深色 gutter 里看不见
  //（用户原话「函数 类 不能折叠」，折叠机制一直在，是箭头看不见、点不中）。
  // 拆开拼才能换成 SVG 标记（editorGuides.ts），其余成分原样保留。
  lineNumbers, highlightActiveLineGutter, highlightSpecialChars,
  drawSelection, dropCursor, rectangularSelection, crosshairCursor, highlightActiveLine,
  // 滚动超过末行：最后一行能滚到视口中间（菜单「查看 → 滚动超过末行」可切）
  scrollPastEnd,
  // 行内 blame（行尾灰字）与 AI 续写 ghost text 的装饰载体：
  // Decoration.widget 画行尾小字；数据存取用下面 @codemirror/state 的 Field/Effect。
  Decoration, DecorationSet, WidgetType,
  // 滚动时催语法解析（见 parseCatchUp）：ViewPlugin 是值，ViewUpdate 是类型
  ViewPlugin,
} from '@codemirror/view'
import type { ViewUpdate } from '@codemirror/view'
import {
  HighlightStyle, StreamLanguage, syntaxHighlighting, defaultHighlightStyle,
  // 块级折叠（foldGutter 的 SVG 标记 + foldAll/foldAt 系列 + 缩进参考线，
  // 见 editorGuides.ts）。仍是同一个 @codemirror/language 模块，本就在 eager
  // chunk 里，补具名 import 不改变加载时机，也不新增依赖。
  foldAll, unfoldAll, foldable, foldEffect, unfoldEffect, foldedRanges,
  foldGutter, foldKeymap, indentOnInput, bracketMatching, indentUnit,
  // 缩略图取 token：要按语法树切出「这一行的哪几列是关键字/字符串」，
  // 只靠自己按行长度画横条，画出来是一排右对齐的条形码（用户原话「小地图是假的」）。
  highlightingFor, syntaxTree, language as cmLanguage,
  // 视口内是否已经有语法树 + 同步把解析推进一步（滚动催色，见 parseCatchUp）
  syntaxTreeAvailable, forceParsing,
} from '@codemirror/language'
// 折叠列 SVG 标记 + 缩进参考线（只依赖上面两个已静态加载的包）
import { foldMarkerDOM, indentGuides } from './editorGuides'
import { expandDollarReplacement } from './regexReplace'
// Range 只是装饰区间的类型标注（CM 的 Decoration.set 吃 Range<Decoration>[]）；
// StateEffect/StateField 是状态注入的载体，@codemirror/state 已随 view 静态加载，
// 显式引入不改变分块。
import { Annotation, StateEffect, StateField } from '@codemirror/state'
import type { Range } from '@codemirror/state'
import type { ChangeMark } from './editorChangeMarks'
import { getStyleTags, tags as t } from '@lezer/highlight'
import { i18n } from '../i18n'
import { log } from './logger'
// 动态 import 的重试 / dev 期 dep hash 过期自愈都在这里（内外两层共用）。
import { importWithRetry } from './lazyImport'

/** 查找栏文案。DOM 是命令式创建的，拿不到 useI18n() 的组件上下文，直接问全局实例 */
const tf = (k: string): string => (i18n.global.t as (key: string) => string)(k)

/**
 * 缩略图的一小段着色文本。列号是行内 0 基偏移，`cls` 是 token class
 *（cm-tok-keyword 等），颜色由缩略图自己按当前主题探出来——
 * 色板仍然是 cm-theme.css 那一份，不在两处各写一张表。
 */
export interface MinimapSpan {
  /** 0 基行号 */
  line: number
  c0: number
  c1: number
  cls: string
}

export interface MinimapData {
  /** 文档总行数（超过调用方上限时只有前 limit 行的 spans） */
  lines: number
  spans: MinimapSpan[]
  /**
   * 请求窗口内每行的正文（与请求的 fromLine 对齐，已截到缩略图可见列数）。
   * 缩略图按真实文字绘制（VS Code 同款），纯矩形色块看不出代码结构；
   * 无此字段（老调用方/降级）时缩略图退回按 span 画块。
   */
  texts?: string[]
  /**
   * 该窗口的语法是否已经解析完。长文件是增量解析的，刚打开的那一瞬间后半段还没
   * 上色——调用方看到 false 就隔一帧再要一次，否则缩略图会只画上半截。
   */
  ready: boolean
}

/**
 * 查找选项。大小写单独留一个参数是为了兼容已有调用方，整词/正则走这里。
 * 三个开关互相独立：VS Code 允许「正则 + 整词」同时开（它内部会给正则套 \b）。
 */
export interface SearchFlags {
  /** 整词匹配：`foo` 不命中 `foobar` */
  wholeWord?: boolean
  /** 按正则解释搜索词；替换文本支持 $1 / $& / $$ 捕获组 */
  regexp?: boolean
}

/** 大纲面板的一条符号（kind 决定图标，line 是 1-based 行号） */
export interface OutlineEntry {
  name: string
  kind: 'heading' | 'class' | 'function' | 'method'
  line: number
}

/** 声明行里会挡在符号名前面的修饰字（各语言混着收，宁多勿漏） */
const OUTLINE_KEYWORDS = new Set([
  'type', 'struct', 'class', 'interface', 'enum', 'trait', 'object', 'record', 'impl', 'pub',
  'export', 'default', 'abstract', 'final', 'sealed', 'static', 'public', 'private', 'protected',
  'internal', 'readonly', 'declare', 'func', 'function', 'fn', 'def', 'async', 'const', 'let', 'var',
  'void', 'int', 'char', 'float', 'double', 'long', 'short', 'signed', 'unsigned', 'bool', 'boolean',
  'string', 'byte', 'rune', 'any', 'union', 'namespace', 'module', 'package', 'data', 'override',
  'virtual', 'inline', 'explicit', 'operator', 'extends', 'implements', 'with', 'of', 'mut',
])

/**
 * 从声明首行抽符号名：第一个非关键字的标识符；若某标识符后面紧跟参数括号，
 * 优先取它（函数/方法名）。例：
 *  - `pub struct Bar {`           → Bar
 *  - `type Foo struct {`          → Foo
 *  - `func (f *Foo) Do() {`       → Do（跳过接收者里的 f / Foo）
 *  - `int main() { return 0; }`   → main
 */
function outlineSymbol(line: string): string {
  const re = /[A-Za-z_$][\w$]*/g
  let m: RegExpExecArray | null
  let plain = ''
  while ((m = re.exec(line))) {
    const w = m[0]
    if (OUTLINE_KEYWORDS.has(w)) continue
    if (/^\s*\(/.test(line.slice(m.index + w.length))) return w
    if (!plain) plain = w
  }
  return plain
}

export interface CodeEditorHandle {
  focus(): void
  destroy(): void
  /** 外部内容整体替换（父组件的 ref 被重新赋值）时同步文档，不触发 onChange，也不进 undo 历史 */
  setValue(v: string): void
  getValue(): string
  /**
   * 设置搜索词并重算命中数。空串 = 清空高亮。
   * 查找/替换栏由调用方自己写 UI（配置文件编辑器就是这么用的），
   * 这里只提供「找、跳、换」的原子操作，免得每个调用方各写一套游标逻辑。
   *
   * flags 可选：老调用方只传大小写，内部栏会传整词/正则。**不合并成一个必填对象**，
   * 因为已有三处调用方写的是两参形式，改签名会把它们一起拖进这次改动。
   */
  setSearch(q: string, caseSensitive: boolean, flags?: SearchFlags): number
  /** 跳到第 idx 个命中（0 基，允许负数回绕），返回实际下标；没有命中返回 -1 */
  gotoMatch(idx: number): number
  /** 把第 idx 个命中替换成 text；返回替换后的命中总数 */
  replaceMatch(idx: number, text: string): number
  /** 全部替换，返回替换次数 */
  replaceAllMatches(text: string): number
  /**
   * 当前选区（偏移量 + 文本）。用于「选中了就问选中的那段」，
   * 以及写回时把内容插到光标处。面板/弹层打开后编辑器失焦也不影响——
   * CM 的选区存在 state 里，不像 textarea 那样失焦就归 0。
   */
  getSelection(): { from: number; to: number; text: string }
  /** 在当前选区处插入文本（替换选区），光标移到插入内容末尾；供图片粘贴等外部写入 */
  insertAtCursor(text: string): void
  /** 滚动容器（CM 的 .cm-scroller）。用于与预览栏做滚动同步 */
  scrollEl(): HTMLElement | null
  /** 订阅滚动；返回取消订阅函数（实例销毁后调用也无害） */
  onScroll(cb: () => void): () => void
  /** 主动打开查找栏（等同于在编辑器里按 Ctrl+F） */
  openFind(): void
  /** 打开查找栏并展开替换行（菜单里的「替换」） */
  openReplace(): void
  undo(): void
  redo(): void
  /** 运行时切换软换行。不重建编辑器，只重配置那条 compartment */
  setLineWrapping(on: boolean): void
  /** 运行时切换「滚动超过末行」。同走 compartment，不重建实例 */
  setScrollPastEnd(on: boolean): void
  /** 运行时切换缩进宽度/空格与制表符。同样只重配置 compartment，不重建实例 */
  setIndent(size: number, useTabs: boolean): void
  /** Git 未提交改动的行标记（1-based 行号）。空数组 = 清掉所有标记 */
  setChangeMarkers(marks: ChangeMark[]): void
  /**
   * 行内 blame：行号 → 「作者 · 时间」小字，画在行尾。
   * 文档一变扩展自己清空（dirty 时行号会漂），页面在保存/切标签后重算。
   * null = 清掉。
   */
  setBlame(map: ReadonlyMap<number, string> | null): void
  /**
   * AI 续写的 ghost text：在光标处显示灰色预览。Tab 接受、Esc 或打字取消。
   * 一次只有一个预览；空串等价于清除。
   */
  showGhost(text: string): void
  /** 大纲符号：从整篇语法树抽 heading/class/function/method，供大纲面板。无语言/解析失败返回空数组 */
  outlineData(): OutlineEntry[]
  /**
   * 光标前后的上下文文本（AI 续写的输入）。prefix 从光标往前至多 n 字符、
   * suffix 往后至多 n 字符，都在文档实际范围内截取。
   */
  contextAround(n: number): { prefix: string; suffix: string }
  /**
   * 强制重新测量布局。
   *
   * 编辑器所在的容器在「窗口刚显示」「从 display:none 切回来」「标签刚切过去」
   * 这些时刻尺寸会变，CM 的自动 measure 偶尔晚一拍，表现是内容区/行号栏空白，
   * 再切一次标签才正常。调用方在可见性变化后补一次即可。
   */
  requestMeasure(): void
  /** 全部折叠。没有语法树/可折叠区段时是安全的空操作 */
  foldAll(): void
  /** 全部展开。 */
  unfoldAll(): void
  /** 折叠/展开光标所在块（Ctrl+Shift+[ / ]，菜单「折叠当前块」共用） */
  foldAtCursor(): void
  /** 滚到 1-based 的第 line 行并把光标放过去；越界行号自动 clamp */
  revealLine(line: number): void
  /** 折叠/切换 1-based 第 line 行所在标题区段；越界 clamp，无可折叠区段时是空操作 */
  foldAt(line: number): void
  /** 只展开 1-based 第 line 行所在标题区段（已展开或越界时空操作）；供大纲 unfold 显式指令 */
  unfoldAt(line: number): void
  /**
   * 右侧缩略图的数据源：取 [fromLine, toLine] 这一段行（0 基，含两端）的 token，
   * 同时返回文档总行数。
   *
   * 为什么不是把全文 text 传进去自己画：只有带 token 才画得出真实形状——缩进、
   * 关键字/字符串/注释各自的位置与颜色。纯按行长画横条，看上去就是一张
   * 与内容无关的条形码。
   *
   * 为什么按行范围取而不是一次全给：缩略图是「固定行高 + 滚动窗口」，
   * 一帧只要一窗（两三百行），滚动时每帧重取一次也不疼。
   */
  minimapData(fromLine: number, toLine: number): MinimapData
}

export interface CodeEditorOpts {
  value: string
  /**
   * 用于选语言的文件名。空串 = 按配置文件处理（properties/ini 着色），
   * 这是给「环境管理里编辑配置」这种没有扩展名可依的场景留的兜底。
   */
  filename: string
  /**
   * 只读模式（截断文件：只读到前 512KB，保存会丢掉没读到的后半截）。
   * 只读时仍然挂 CM —— 行号/高亮/搜索照用，只是不给改。
   */
  readOnly?: boolean
  onChange: (v: string) => void
  /** Ctrl+S 触发；调用方自行决定保存后的提示 */
  onSave: () => void
  /** Ctrl+F 触发：有回调就拦下 CM 自带搜索面板，让调用方开自己的查找栏 */
  onSearch?: () => void
  /** 光标移动回调，用于状态栏「行:列」 */
  onSelectionChange?: (line: number, col: number) => void
  /** 字号，默认 12px（配置文件编辑器习惯略大一点） */
  fontSize?: string
  /** 字体族，默认等宽。笔记这类正文编辑传 --font-family */
  fontFamily?: string
  /**
   * 软换行。代码默认不折行（横向滚动保持缩进结构可读），
   * 笔记这种自然语言段落必须开——否则一段话要横向拉着看。
   */
  lineWrapping?: boolean
  /** 行号栏，默认显示。随手记一类的短文本不需要 */
  lineNumbers?: boolean
  /** 空文档时的占位文案 */
  placeholder?: string
  /**
   * Tab 键插入缩进（默认 true，代码编辑器该如此）。
   * 正文写作传 false：用户的 Tab 是想离开输入框，被吃成缩进会很难受。
   */
  tabIndent?: boolean
  /** 缩进宽度（空格数），默认 4。1–8 之外的值会被夹住 */
  indentSize?: number
  /** Ctrl+\ 触发 AI 续写：编辑器只管把按键交出来，动作由页面做（弹层/请求/ghost） */
  onAiComplete?: () => void
  /** true = 缩进用制表符，false（默认）= 空格 */
  indentTabs?: boolean
  /** Git 未提交改动的行标记（打开时若已知，可避免先空白再闪一下） */
  changeMarkers?: ChangeMark[]
  /**
   * 滚动超过末行：滚轮滑到底时最后一行能升到视口中央，而不是贴着底边。
   * 默认关（保持原有滚动手感）；编辑器窗口在「查看」菜单里可随时切。
   */
  scrollPastEnd?: boolean
  /**
   * 兼容位（历史遗留）：折叠能力已经对所有调用方默认开启（折叠 gutter +
   * foldAll/foldAt 系列不再需要门禁），这个开关不再影响任何行为。
   * 笔记大纲仍在传它，暂不删除以免惊动调用方。
   */
  fold?: boolean
}

// 语言按扩展名懒加载。default 返回 null = 纯文本编辑（行号/搜索/undo 照有）。
//
// 语言包是「锦上添花」：拿不到高亮照样能写，所以这层永远不抛异常——失败就退成纯文本。
// 让它 reject 会顺着 createCodeEditor 的 Promise.all 冒出去，导致整个编辑器起不来
// （宿主 div 永久空白），代价远大于丢掉语法着色。
async function languageFor(filename: string): Promise<Extension | null> {
  try {
    return await importWithRetry(() => languageForOnce(filename))
  } catch (e) {
    log.warn('CodeEditor', 'language pack unavailable, falling back to plain text', e)
    return null
  }
}

/**
 * go.mod / go.sum 的着色。
 *
 * 这两个文件每个 Go 项目都有，但既不是 Go 源码（lang-go 会把 `module`/`require`
 * 当普通标识符，整篇无颜色），也不是 ini（注释是 // 而不是 #）。
 * 语法只有几类：// 注释、指令关键字、引号字符串、版本号 vX.Y.Z、括号与 =>。
 * 自己写二十行 stream tokenizer，比为一个文件拉一整个语言包便宜。
 *
 * go.sum 每行是「模块路径 版本 哈希」，同一套规则正好也把路径与版本分开着色。
 */
const goModLanguage = StreamLanguage.define({
  name: 'go-mod',
  token(stream) {
    if (stream.eatSpace()) return null
    if (stream.match('//')) {
      stream.skipToEnd()
      return 'comment'
    }
    if (stream.match('=>')) return 'operator'
    if (stream.match(/^[()]/)) return 'operator'
    // 版本号吃到空白或右括号：v1.2.3、v0.0.0-20200101120000-abcdef123456、v1.2.3/go.mod
    if (stream.match(/^v\d[^\s)]*/)) return 'number'
    if (stream.match(/^"[^"]*"?/)) return 'string'
    // 关键字必须带 \b 收尾，否则 `golang` 会被 `go` 吃掉前两个字符
    if (stream.match(/^(module|go|toolchain|require|exclude|replace|retract|use|godebug|ignore)\b/)) {
      return 'keyword'
    }
    // 模块路径：golang.org/x/text、github.com/foo/bar/v2
    if (stream.match(/^[A-Za-z_][\w.\-/:=+]*/)) return 'variableName'
    stream.next()
    return null
  },
})

async function languageForOnce(filename: string): Promise<Extension | null> {
  const name = (filename || '').trim().toLowerCase()
  // 没有文件名（配置文件编辑器：nginx / my.cnf / php.ini 一堆）按 ini 着色兜底，
  // 那类「键 值 / 键 = 值」的文本至少能让注释与字符串有区分。
  if (!name) {
    const m = await import('@codemirror/legacy-modes/mode/properties')
    return StreamLanguage.define(m.properties)
  }
  const base = name.slice(Math.max(name.lastIndexOf('/'), name.lastIndexOf('\\')) + 1)
  const ext = base.slice(base.lastIndexOf('.') + 1)
  switch (ext) {
    case 'js': case 'mjs': case 'cjs':
      return (await import('@codemirror/lang-javascript')).javascript()
    case 'jsx':
      return (await import('@codemirror/lang-javascript')).javascript({ jsx: true })
    case 'ts': case 'mts':
      return (await import('@codemirror/lang-javascript')).javascript({ typescript: true })
    case 'tsx':
      return (await import('@codemirror/lang-javascript')).javascript({ typescript: true, jsx: true })
    case 'vue':
      return (await import('@codemirror/lang-vue')).vue()
    case 'html': case 'htm': case 'xhtml':
      return (await import('@codemirror/lang-html')).html()
    // XML 家族：pom.xml、Android 布局、C# 的 csproj/xaml/resx、plist、SVG 源码。
    // 用官方 lang-xml（Lezer 解析器），带自动闭合标签与缩进；legacy 的 xml 模式
    // 只分色、没有这些语言服务。
    case 'xml': case 'xsl': case 'xslt': case 'xsd': case 'svg':
    case 'plist': case 'xaml': case 'csproj': case 'resx': case 'nuspec':
    case 'rss': case 'atom':
      return (await import('@codemirror/lang-xml')).xml()
    case 'css': case 'scss': case 'less':
      return (await import('@codemirror/lang-css')).css()
    case 'json': case 'jsonc':
      return (await import('@codemirror/lang-json')).json()
    case 'md': case 'markdown': case 'mdx':
      return (await import('@codemirror/lang-markdown')).markdown()
    case 'py':
      return (await import('@codemirror/lang-python')).python()
    case 'go':
      return (await import('@codemirror/lang-go')).go()
    case 'rs':
      return (await import('@codemirror/lang-rust')).rust()
    case 'java':
      return (await import('@codemirror/lang-java')).java()
    // Kotlin / C# / Scala / Dart 没有官方 lang-* 包，只有 legacy clike 的方言实现。
    // 这几种是 AI 产物里除主流语言以外最常见的一批，缺一个就是整篇白板。
    case 'kt': case 'kts': case 'cs': case 'scala': case 'dart': {
      const m = await import('@codemirror/legacy-modes/mode/clike')
      const mode = ext === 'cs' ? m.csharp : ext === 'scala' ? m.scala : ext === 'dart' ? m.dart : m.kotlin
      return StreamLanguage.define(mode)
    }
    case 'swift': {
      const m = await import('@codemirror/legacy-modes/mode/swift')
      return StreamLanguage.define(m.swift)
    }
    case 'rb': {
      const m = await import('@codemirror/legacy-modes/mode/ruby')
      return StreamLanguage.define(m.ruby)
    }
    case 'lua': {
      const m = await import('@codemirror/legacy-modes/mode/lua')
      return StreamLanguage.define(m.lua)
    }
    case 'c': case 'h': case 'cpp': case 'cc': case 'hpp': case 'hh':
      return (await import('@codemirror/lang-cpp')).cpp()
    case 'php':
      return (await import('@codemirror/lang-php')).php()
    case 'sql':
      return (await import('@codemirror/lang-sql')).sql()
    case 'yml': case 'yaml':
      return (await import('@codemirror/lang-yaml')).yaml()
    case 'sh': case 'bash': case 'zsh': {
      const m = await import('@codemirror/legacy-modes/mode/shell')
      return StreamLanguage.define(m.shell)
    }
    // go.mod / go.sum：见上方 goModLanguage 的注释（不进 lang-go，也不是 ini）
    case 'mod': case 'sum':
      return goModLanguage
    case 'toml': {
      const m = await import('@codemirror/legacy-modes/mode/toml')
      return StreamLanguage.define(m.toml)
    }
    // .conf / .cnf：nginx、apache、redis、mysql 全是这一族。nginx 的规则
    //（# 注释、directive 参数、{} 块）比 ini 更接近它们的共同形状。
    case 'conf': case 'cnf': case 'nginx': {
      const m = await import('@codemirror/legacy-modes/mode/nginx')
      return StreamLanguage.define(m.nginx)
    }
    // .ini / .properties / .env / .cfg：严格的键值对，用 properties 比 nginx 准
    case 'ini': case 'properties': case 'env': case 'cfg': {
      const m = await import('@codemirror/legacy-modes/mode/properties')
      return StreamLanguage.define(m.properties)
    }
    default:
      return null
  }
}

// token → class，颜色在 cm-theme.css 里按 data-theme 给（亮暗各一套 Atom One 色板）。
// 用 class 而不是内联样式：暗色/亮色的切换只动 CSS，不重建编辑器。
const cmTokens = HighlightStyle.define([
  { tag: [t.comment, t.quote], class: 'cm-tok-comment' },
  { tag: [t.keyword, t.modifier, t.operatorKeyword, t.controlKeyword, t.moduleKeyword, t.definitionKeyword], class: 'cm-tok-keyword' },
  { tag: [t.string, t.special(t.string), t.regexp, t.character], class: 'cm-tok-string' },
  { tag: [t.number, t.bool, t.null, t.atom], class: 'cm-tok-number' },
  { tag: [t.function(t.variableName), t.function(t.propertyName), t.macroName], class: 'cm-tok-func' },
  { tag: [t.typeName, t.className, t.namespace], class: 'cm-tok-type' },
  { tag: [t.propertyName, t.attributeName], class: 'cm-tok-prop' },
  { tag: [t.variableName, t.labelName], class: 'cm-tok-var' },
  { tag: [t.tagName], class: 'cm-tok-tag' },
  { tag: [t.meta, t.processingInstruction, t.annotation], class: 'cm-tok-meta' },
  { tag: [t.heading, t.strong], class: 'cm-tok-func' },
  { tag: [t.emphasis], class: 'cm-tok-comment' },
  { tag: [t.link, t.url], class: 'cm-tok-string' },
  { tag: t.invalid, class: 'cm-tok-invalid' },
])

/** highlightingFor 返回的可能是空格分隔的多个 class；色板里只认 cm-tok-* 这一族 */
function tokClass(classes: string | null): string {
  if (!classes) return ''
  for (const c of classes.split(' ')) if (c.startsWith('cm-tok-')) return c
  return ''
}

/**
 * 滚动时催一次语法解析。
 *
 * CM 的语言解析不是同步的：@codemirror/language 的 ParseWorker 在视口变化时只是
 * requestIdleCallback 排一次队，真正的解析要等浏览器空闲。滚动期间浏览器恰好不
 * 给空闲时间，视口就跑得比解析快——新进入视口的行先以「无 token」渲染，停下来
 * 才补上颜色，视觉上就是「文字突然变色」。
 *
 * 这里在视口变化后的下一帧主动 forceParsing 一次，让颜色和文字一起到位。边界：
 * - 先判 syntaxTreeAvailable：视口末尾（含前瞻）已经有树就一个字都不干，静止时
 *   开销为零。StreamLanguage 会让它误报 true（见 minimapTree 的注释），但这类
 *   legacy 模式本来就逐行同步解析、不滞后，误报刚好不催。
 * - 前瞻 2500 字符（约一屏半）：滚动是连续的，只解析到视口末尾等于下一帧又要等。
 * - 12ms 预算：一帧只有 16.7ms，留出绘制余量，补不上就交回原来的渐进补色——
 *   宁可偶尔还闪一下，也不能把滚动拖卡。滚动停止后 CM 自己的 idle 解析会接手。
 * - 必须延后到 rAF：forceParsing 内部会 view.dispatch({})，在 update 里同步
 *   dispatch 会被 CM 判成「update 进行中」直接抛异常。
 */
const parseCatchUp = ViewPlugin.fromClass(
  class {
    private raf = 0
    constructor(private readonly view: EditorView) {
      // 首次挂载也要催：打开文件的头一帧同样没有树，否则会先白一下再上色
      this.schedule()
    }
    update(u: ViewUpdate) {
      if (u.viewportChanged) this.schedule()
    }
    destroy() {
      if (this.raf) cancelAnimationFrame(this.raf)
    }
    private schedule() {
      if (this.raf) return
      this.raf = requestAnimationFrame(() => {
        this.raf = 0
        // 纯文本（没有语言包）时 facet 为空，催解析是空转，直接跳过
        if (!this.view.state.facet(cmLanguage)) return
        const { state, viewport } = this.view
        // 超大文件（只读打开的那类）不催：解析进度本来就追不上，每帧 12ms 只会
        // 让滚动变卡，交回 CM 自己按 idle 慢慢补更合适
        if (state.doc.length > 400_000) return
        const upto = Math.min(state.doc.length, viewport.to + 2500)
        if (syntaxTreeAvailable(state, upto)) return
        try {
          forceParsing(this.view, upto, 12)
        } catch (e) {
          // 解析失败只是没有颜色，绝不冒泡（与 languageFor 同一口径）
          log.warn('CodeEditor', 'parse catch-up failed', e)
        }
      })
    }
  },
)

/** 1-based 行号 → clamp 到 [1, lines]；NaN / 0 / 负数一律落到第 1 行 */
function clampLine(lines: number, line: number): number {
  const n = Math.trunc(line) || 1
  return Math.min(Math.max(n, 1), Math.max(lines, 1))
}

export async function createCodeEditor(host: HTMLElement, opts: CodeEditorOpts): Promise<CodeEditorHandle> {
  // codemirror 包的 basicSetup 不再用（见上方 view import 的注释）；这里动态拉
  // 的是 basicSetup 各成分所在包 + 自动补全/诊断的键位表。全部同一个懒加载时点，
  // 「首次打开编辑器才下载」的效益不变。
  // moveLine/copyLine/deleteLine（行级操作）、toggleComment（注释开关）、
  // selectNextOccurrence / selectSelectionMatches 来自 search 包（多光标选词），
  // 都在同一个懒加载时点里顺手取出，不改变加载时机。
  const [{ indentWithTab, undo, redo, history, defaultKeymap, historyKeymap, moveLineUp, moveLineDown, copyLineUp, copyLineDown, deleteLine, toggleComment }, { Compartment, EditorState, Transaction, RangeSet }, searchMod, acMod, lintMod] =
    await importWithRetry(() => Promise.all([
      import('@codemirror/commands'),
      import('@codemirror/state'),
      import('@codemirror/search'),
      import('@codemirror/autocomplete'),
      import('@codemirror/lint'),
    ]))
  // 语言包单独加载、单独失败：以前它和上面四个包一起进 Promise.all，
  // 任何一个语言包拉不到（新装的 lang-* 在 dev 期还没预构建、legacy 模式
  // chunk 404）就会把整个编辑器拖进降级——行号、缩略图、查找全都没了，
  // 而用户只是想要那段代码有颜色。丢高亮可以，丢编辑器不行。
  let lang: Awaited<ReturnType<typeof languageFor>> = null
  try {
    lang = await importWithRetry(() => languageFor(opts.filename))
  } catch (e) {
    log.warn('CodeEditor', 'language pack unavailable, falling back to plain text mode: ' + opts.filename, e)
  }
  // 主题样式同样降级处理：拿不到只是没有配色，编辑器本体还能用
  try {
    await importWithRetry(() => import('../styles/cm-theme.css'))
  } catch (e) {
    log.warn('CodeEditor', 'cm-theme.css unavailable, editor will be unstyled', e)
  }

  /** 缩略图的完整语法树缓存（见 minimapTree） */
  let mmTree: { doc: Text; tree: Tree | null } | null = null
  // 搜索状态：命中列表 + 跳转 + 替换的原子操作，内置查找栏与调用方共用。
  let searchQ = ''
  let searchCS = false
  /** 整词/正则。与 searchCS 分开存，因为 searchCS 是 setSearch 的老参数 */
  let searchWhole = false
  let searchRegexp = false
  let matches: { from: number; to: number; groups?: string[] | null }[] = []
  // 查找栏的交互状态。声明在 view 之前：updateListener 里要用到它们，
  // 而 updateListener 是 view 构造时就绑上去的。
  let caseSensitive = false
  let wholeWord = false
  let regexp = false
  let curIdx = 0
  let syncTimer = 0
  // findBar 在 view 之后才创建（要先有 view 才能绑事件），updateListener 里用这个
  // 标志短路，避免构造期万一触发一次事务时踩到 TDZ。
  let barReady = false
  // 正则在替换时要取捕获组，而 CM 的 getCursor 只回 {from,to}。全文快照只在
  // 「正则 + 替换文本里带 $」时才读一次，文档一变就作废。
  let docTextCache: string | null = null

  /**
   * 构造查询对象。收集命中与交给 CM 做高亮**必须是同一个 query**——
   * 早先两套实现（自己 SearchCursor + 另一份 SearchQuery）在大小写归一上有一处分歧，
   * 表现是命中数和高亮位置差一个。现在只有这一处构造。
   */
  function buildQuery(): InstanceType<typeof searchMod.SearchQuery> {
    return new searchMod.SearchQuery({
      search: searchQ,
      caseSensitive: searchCS,
      // literal 保持开启：否则 `\n` 会被翻译成真正的换行，用户想找字面反斜杠 n 就找不到了
      literal: true,
      regexp: searchRegexp,
      wholeWord: searchWhole,
    })
  }

  function collectMatches(): { from: number; to: number; groups?: string[] | null }[] {
    const out: { from: number; to: number; groups?: string[] | null }[] = []
    if (!searchQ) return out
    let q: InstanceType<typeof searchMod.SearchQuery>
    try {
      q = buildQuery()
    } catch {
      // 正则语法错误在这里抛（CM 有的版本构造就编译），一律当「没有命中」，
      // 由查找栏去显示「表达式无效」，不要把异常甩到调用栈上。
      return out
    }
    // valid=false 就是非法正则。这里不区分「空搜索词」和「非法」，前者已在上面返回
    if (!q.valid) return out
    const doc = view.state.doc
    const cur = q.getCursor(doc, 0, doc.length)
    for (let step = cur.next(); !step.done; step = cur.next()) {
      out.push({ from: step.value.from, to: step.value.to })
      if (out.length >= 5000) break
    }
    return out
  }

  function fullText(): string {
    return (docTextCache ??= view.state.doc.toString())
  }

  /**
   * 把替换文本里的 $ 占位符展开成正则捕获组。
   *
   * 只支持 $1..$99 / $& / $$ 这三个（JS 与 VS Code 的公共子集）。不支持的写法
   * 原样保留——正则模式下用户写 `$1` 就是想要捕获组，写 `$foo` 就是想写字面量，
   * 猜错一次就毁掉整篇文档，宁可不动。
   */
  function expandReplacement(repl: string, m: { from: number; to: number }): string {
    if (!searchRegexp || !repl.includes('$')) return repl
    let groups: RegExpExecArray | null = null
    try {
      const re = new RegExp(searchQ, 'gm' + (searchCS ? '' : 'i'))
      // 从命中起点开始 exec：这样 ^ 和 \b 看到的上下文还是原文位置，
      // 而不是「拿命中片段当整篇文档」那样必然错位。
      re.lastIndex = m.from
      const hit = re.exec(fullText())
      if (hit && hit.index === m.from) groups = hit
    } catch {
      return repl
    }
    if (!groups) return repl
    return expandDollarReplacement(repl, groups)
  }

  const wrapComp = new Compartment()
  // 滚动超过末行也放 Compartment：菜单里随时切，不必重建编辑器
  const scrollPastEndComp = new Compartment()
  // 缩进也放 Compartment：状态栏里切 2/4/8 空格或制表符时只换这一条配置，
  // 不重建编辑器——重建会丢 undo 历史、光标位置和折叠状态。
  const indentComp = new Compartment()
  const clampIndent = (n: number) => Math.max(1, Math.min(8, Math.floor(n) || 4))
  const indentExt = (size: number, tabs: boolean): Extension => [
    EditorState.tabSize.of(size),
    indentUnit.of(tabs ? '\t' : ' '.repeat(size)),
  ]

  // Git 改动标记列。行号由页面从 GitFileDiff 的 + 侧解析好送进来，这里只负责画。
  // 用 Compartment：保存 / 外部改动后刷新标记不必重建编辑器（那会丢 undo 和光标）。
  const changeComp = new Compartment()
  let changeMarks: ChangeMark[] = opts.changeMarkers ?? []
  class ChangeGutterMark extends GutterMarker {
    constructor(private kind: ChangeMark['kind']) { super() }
    eq(other: ChangeGutterMark) { return other.kind === this.kind }
    toDOM() {
      const el = document.createElement('span')
      el.className = 'qd-changemark is-' + this.kind
      el.title = this.kind === 'add' ? tf('editorChangeAdded') : tf('editorChangeRemoved')
      return el
    }
  }
  const changeGutterExt = (marks: ChangeMark[]): Extension => gutter({
    class: 'cm-changeGutter',
    markers: (view) => {
      if (!marks.length) return RangeSet.empty
      const last = view.state.doc.lines
      const ranges = marks
        .filter((m) => m.line >= 1 && m.line <= last)
        .map((m) => new ChangeGutterMark(m.kind).range(view.state.doc.line(m.line).from))
        .sort((a, b) => a.from - b.from)
      return RangeSet.of(ranges, true)
    },
    // 空文件时也要占住这一列的宽度，否则第一行有标记时行号会左右跳
    initialSpacer: () => new ChangeGutterMark('add'),
  })

  // —— 行内 blame：行尾灰字「作者 · 时间」。 ——
  // 数据由页面按标签算好送进来（谁 blame 一次、什么时候重算是页面的策略）；
  // 这里只管两件事：画、以及文档一变就清——dirty 之后行号会漂，宁可不显示
  // 也不显示错位的归属。扩展常驻（空 map 时零装饰、零开销），开关只在页面侧。
  const EMPTY_BLAME: ReadonlyMap<number, string> = new Map()
  const setBlameEffect = StateEffect.define<ReadonlyMap<number, string> | null>()
  class BlameWidget extends WidgetType {
    constructor(readonly text: string) { super() }
    eq(other: BlameWidget) { return other.text === this.text }
    toDOM() {
      const el = document.createElement('span')
      el.className = 'cm-blame-inline'
      el.textContent = this.text
      el.setAttribute('aria-hidden', 'true')
      return el
    }
    // 不参与选区/拖选：blame 是标注不是内容，粘出去就是脏数据
    ignoreEvent() { return true }
  }
  const blameField = StateField.define<ReadonlyMap<number, string>>({
    create: () => EMPTY_BLAME,
    update(value, tr) {
      for (const e of tr.effects) if (e.is(setBlameEffect)) return e.value ?? EMPTY_BLAME
      // 任何编辑都作废：重算由页面在保存/外部重载后触发
      if (tr.docChanged) return EMPTY_BLAME
      return value
    },
    provide: (f) => ViewPlugin.fromClass(
      class {
        decorations: DecorationSet = Decoration.none
        constructor(v: EditorView) { this.decorations = this.build(v) }
        update(u: ViewUpdate) {
          if (u.docChanged || u.transactions.some((tr) => tr.effects.some((e) => e.is(setBlameEffect)))) {
            this.decorations = this.build(u.view)
          }
        }
        build(v: EditorView): DecorationSet {
          const map = v.state.field(f)
          if (!map.size) return Decoration.none
          const ranges: Range<Decoration>[] = []
          for (let i = 1; i <= v.state.doc.lines; i++) {
            const text = map.get(i)
            if (!text) continue
            ranges.push(Decoration.widget({ widget: new BlameWidget(text), side: 1 }).range(v.state.doc.line(i).to))
          }
          return Decoration.set(ranges, true)
        }
      },
      { decorations: (v) => v.decorations },
    ),
  })

  // —— AI 续写的 ghost text：光标处灰字预览，Tab 接受、Esc/打字取消。 ——
  // 窄版内联补全：不自动触发、不追 FIM 端点，只在用户显式要求时给一段接续建议。
  const ghostEffect = StateEffect.define<{ pos: number; text: string } | null>()
  class GhostWidget extends WidgetType {
    constructor(readonly text: string) { super() }
    eq(other: GhostWidget) { return other.text === this.text }
    toDOM() {
      const el = document.createElement('span')
      el.className = 'cm-ghost'
      el.textContent = this.text
      el.setAttribute('aria-hidden', 'true')
      return el
    }
    ignoreEvent() { return true }
  }
  const ghostField = StateField.define<{ pos: number; text: string } | null>({
    create: () => null,
    update(value, tr) {
      for (const e of tr.effects) if (e.is(ghostEffect)) return e.value
      // 文档一动就消失：预览是基于当时内容生成的，编辑后继续显示会误导
      if (tr.docChanged) return null
      return value
    },
    provide: (f) => ViewPlugin.fromClass(
      class {
        decorations: DecorationSet = Decoration.none
        constructor(v: EditorView) { this.decorations = this.build(v) }
        update(u: ViewUpdate) {
          if (u.docChanged || u.selectionSet || u.transactions.some((tr) => tr.effects.some((e) => e.is(ghostEffect)))) {
            this.decorations = this.build(u.view)
          }
        }
        build(v: EditorView): DecorationSet {
          const g = v.state.field(f)
          if (!g || !g.text) return Decoration.none
          const pos = Math.max(0, Math.min(g.pos, v.state.doc.length))
          return Decoration.set([Decoration.widget({ widget: new GhostWidget(g.text), side: 1 }).range(pos)], true)
        }
      },
      { decorations: (v) => v.decorations },
    ),
  })
  function ghostText(): string {
    const g = view.state.field(ghostField, false)
    return g?.text ?? ''
  }
  function acceptGhost(): boolean {
    const g = view.state.field(ghostField, false)
    if (!g?.text) return false
    view.dispatch({
      changes: { from: g.pos, insert: g.text },
      selection: { anchor: g.pos + g.text.length },
      effects: ghostEffect.of(null),
    })
    return true
  }
  /** 有预览时撤掉它；没有则返回 false 让 Esc 继续往下找别的消费者 */
  function clearGhost(): boolean {
    if (!view.state.field(ghostField, false)?.text) return false
    view.dispatch({ effects: ghostEffect.of(null) })
    return true
  }

  // 程序化同步正文（setValue）的事务标注：updateListener 见到它就不回调 onChange。
  // 没有这条时，父组件把内容塞进来（例如 CRLF 文件被 CM 归一成 LF 后的同步）会被
  // 当成用户编辑回写 modelValue，标签一打开就亮「未保存」圆点。
  const syncDoc = Annotation.define<boolean>()
  const view = new EditorView({
    doc: opts.value,
    extensions: [
      // 自定义键位放最前：basicSetup 自带的 searchKeymap 会抢 Mod-f 去开它自己的面板，
      // 这个面板和项目的界面风格不搭——默认交给内置查找栏，调用方想接管就传 onSearch。
      keymap.of([
        { key: 'Mod-s', run: () => { opts.onSave(); return true } },
        { key: 'Mod-f', run: () => { if (opts.onSearch) opts.onSearch(); else openFind(); return true } },
        // Ctrl+G 双语义：查找栏开着时是「下一个匹配」（浏览器惯例），关着时是跳行（VS Code 惯例）。
        { key: 'Mod-g', run: () => (findBar.hidden ? (openGoto(), true) : (stepMatch(1), true)) },
        { key: 'Mod-Shift-g', run: () => (findBar.hidden ? false : (stepMatch(-1), true)) },
        // Esc 的优先级：关查找栏 > 关跳行栏 > 撤掉 AI ghost 预览 > 交给 CM 默认
        { key: 'Escape', run: () => (!findBar.hidden ? (closeFind(), true) : !gotoBar.hidden ? (closeGoto(), true) : clearGhost()) },
        // Ctrl+\ 触发 AI 续写（菜单同款）。动作在页面：拿上下文→请求→回填 ghost
        { key: 'Mod-\\', run: () => { opts.onAiComplete?.(); return true } },
        // 行级操作（VS Code 同款）：Alt+↑/↓ 移行、Shift+Alt+↑/↓ 复制行、
        // Ctrl+Shift+K 删行、Ctrl+/ 注释开关。toggleComment 依赖语言的
        // commentTokens 数据（lang-* 包多数自带）；少数 StreamLanguage
        // 语言（kotlin/csharp/toml）没有该数据时按返回 false 静默放行。
        { key: 'Alt-ArrowUp', run: moveLineUp, shift: copyLineUp },
        { key: 'Alt-ArrowDown', run: moveLineDown, shift: copyLineDown },
        { key: 'Mod-Shift-k', run: deleteLine },
        { key: 'Mod-/', run: toggleComment },
        // 多光标：Ctrl+D 逐个选中相同词、Ctrl+Shift+L 全选匹配
        // （allowMultipleSelections/drawSelection 已在扩展清单里开着）。
        { key: 'Mod-d', run: searchMod.selectNextOccurrence },
        { key: 'Mod-Shift-l', run: searchMod.selectSelectionMatches },
        // 块折叠：光标所在函数/类的 toggle（VS Code 同款）。CM 按 e.key 匹配，
        // 美式键盘上 Shift+[ 实际是 '{'，所以两个字形都注册，命中其一即可。
        { key: 'Mod-Shift-[', run: () => foldToggleAtCursor(false) },
        { key: 'Mod-Shift-{', run: () => foldToggleAtCursor(false) },
        { key: 'Mod-Shift-]', run: () => foldToggleAtCursor(true) },
        { key: 'Mod-Shift-}', run: () => foldToggleAtCursor(true) },
        // AI 续写的 ghost text：有预览时 Tab = 接受。必须排在 indentWithTab 前面：
        // 同一张 keymap 表里先声明的先命中，没预览时返回 false 自然落回缩进
        { key: 'Tab', run: acceptGhost },
        // Tab 插入缩进只在代码场景要；正文写作里 Tab 应该能离开输入框
        ...(opts.tabIndent === false ? [] : [indentWithTab]),
      ]),
      // basicSetup 同款清单，唯一区别：foldGutter 传自定义 markerDOM（SVG 标记
      // 见 editorGuides.ts），并追加了缩进参考线。成分顺序与 codemirror 包
      // basicSetup 保持一致，避免行为漂移。
      lineNumbers(),
      highlightActiveLineGutter(),
      highlightSpecialChars(),
      history(),
      foldGutter({ markerDOM: foldMarkerDOM }),
      drawSelection(),
      dropCursor(),
      EditorState.allowMultipleSelections.of(true),
      indentOnInput(),
      syntaxHighlighting(defaultHighlightStyle, { fallback: true }),
      bracketMatching(),
      acMod.closeBrackets(),
      acMod.autocompletion(),
      rectangularSelection(),
      crosshairCursor(),
      // Alt+点击在此位置加一个光标（VS Code 惯例；Alt+Shift+拖拽的矩形选区
      // 由上面的 rectangularSelection 负责，两者不冲突）
      EditorView.clickAddsSelectionRange.of((e) => e.altKey),
      highlightActiveLine(),
      searchMod.highlightSelectionMatches(),
      indentGuides(),
      // basicSetup 的键位表原样保留（自定义键位在上面那条 keymap 里，优先命中）
      keymap.of([
        ...acMod.closeBracketsKeymap,
        ...defaultKeymap,
        ...searchMod.searchKeymap,
        ...historyKeymap,
        ...foldKeymap,
        ...acMod.completionKeymap,
        ...lintMod.lintKeymap,
      ]),
      // 折叠机制（codeFolding state + foldKeymap）已随上面的 foldGutter 注册；
      // 这个扩展的默认面板被上面的 Mod-f 拦掉了，但它同时提供命中高亮
      //（setSearchQuery effect 的消费者）——留着，只是永远不露出它自己的 UI
      searchMod.search({ top: true }),
      // 软换行放 Compartment 里：菜单里能随时切（代码看结构时不折行、
      // 看长注释时要折行），重建整个编辑器只为了换个折行开关太贵。
      wrapComp.of(opts.lineWrapping ? EditorView.lineWrapping : []),
      scrollPastEndComp.of(opts.scrollPastEnd ? scrollPastEnd() : []),
      indentComp.of(indentExt(clampIndent(opts.indentSize ?? 4), opts.indentTabs === true)),
      changeComp.of(changeGutterExt(changeMarks)),
      blameField,
      ghostField,
      opts.placeholder ? cmPlaceholder(opts.placeholder) : [],
      EditorView.theme({
        '&': { height: '100%', fontSize: opts.fontSize || '12px', backgroundColor: 'transparent' },
        '.cm-scroller': { fontFamily: opts.fontFamily || 'var(--font-mono)', lineHeight: '1.6' },
        // user-select 必须显式放开：全局 body/html 是 user-select:none（防 UI 误选），
        // 继承下来后 Chromium 在 copy 时会把整个选区当作「不可选内容」丢弃——
        // 表现为「看着选中了、Ctrl+C 粘贴出来是空的」（11-12 实测 clipboardData 为空串）。
        '.cm-content': { caretColor: 'var(--color-text-primary)', paddingBottom: '24px', userSelect: 'text' },
        '.cm-gutters': {
          backgroundColor: 'var(--color-bg-tertiary)',
          color: 'var(--color-text-muted)',
          border: 'none',
          borderRight: '1px solid var(--color-border)',
          // 不要行号就别留一条空 gutter（basicSetup 里 lineNumbers 是写死的，
          // 拆掉它得自己重装整套扩展，代价远大于一行 display:none）
          ...(opts.lineNumbers === false ? { display: 'none' } : {}),
        },
        // 活动行必须半透明（token 注释详述）：选区层画在内容层之下，
        // 不透明底色会把光标所在行的选区盖没，表现为「选中漏一行」。
        '.cm-activeLine': { backgroundColor: 'var(--color-active-line)' },
        '.cm-activeLineGutter': { backgroundColor: 'var(--color-active-line)' },
        // 行内 blame：行尾灰字标注，不是内容——不参与选择、不响应鼠标
        '.cm-blame-inline': {
          marginLeft: '12px',
          color: 'var(--color-text-muted)',
          fontSize: '0.85em',
          fontStyle: 'italic',
          whiteSpace: 'pre',
          userSelect: 'none',
          pointerEvents: 'none',
        },
        // AI 续写预览：同 blame 一族的行内灰字，但跟随光标、可被 Tab 一次性接受
        '.cm-ghost': {
          color: 'var(--color-text-muted)',
          opacity: 0.75,
          whiteSpace: 'pre',
          userSelect: 'none',
          pointerEvents: 'none',
        },
        // Git 改动标记列：紧跟行号右侧的一条细竖线，不抢行号文字的注意力。
        // 宽度固定，空文件时 initialSpacer 也会占住，避免标记出现时行号左右跳。
        '.cm-changeGutter': { width: '8px' },
        '.cm-changeGutter .cm-gutterElement': { padding: '0 2px 0 1px' },
        '.qd-changemark': {
          display: 'block', width: '3px', height: '100%', minHeight: '15px', borderRadius: '1px',
        },
        '.qd-changemark.is-add': { backgroundColor: 'var(--color-success-ink)' },
        '.qd-changemark.is-del': { backgroundColor: 'var(--color-warning-ink)' },
        // 选中底色分两档：CM 自带的 baseTheme 在深色下仍是浅紫 #d7d4f0，
        // 且 focused 那条选择器特异性更高，只能 !important 压过。
        // 之前两档都用 --color-accent-muted（50% 蓝），文字被糊住、
        // 失焦后还保持满强度；现在焦点内 28%、失焦 14%（11-12 修）。
        '.cm-selectionBackground': { backgroundColor: 'var(--color-text-selection-dim) !important' },
        '&.cm-focused .cm-selectionBackground': { backgroundColor: 'var(--color-text-selection) !important' },
        '.cm-cursor': { borderLeftColor: 'var(--color-text-primary)' },
        // 搜索命中：与项目其它地方的黄底一致（cm-theme.css 里没有这块）
        '.cm-searchMatch': { backgroundColor: 'var(--color-search-hit-bg)', outline: 'none' },
        '.cm-searchMatch.cm-searchMatch-selected': {
          backgroundColor: 'var(--color-search-hit-bg-active)',
          outline: '1px solid var(--color-warning)',
        },
        // ---- 补全 / 悬浮提示 ----
        // basicSetup 自带 autocompletion，但它只认 CM 自带 baseTheme 的浅色面板：
        // 白底 + 蓝选中行，压在深色编辑器上像一块没加载完的控件（用户截图报过）。
        // 这里按面层约定对齐浮层（popover-bg 是 88% 半透明，得配 backdrop blur）。
        '.cm-tooltip': {
          backgroundColor: 'var(--color-popover-bg)',
          backdropFilter: 'blur(12px)',
          color: 'var(--color-text-primary)',
          border: '1px solid var(--popover-border-color)',
          borderRadius: 'var(--radius-sm)',
          boxShadow: 'var(--shadow-md)',
        },
        '.cm-tooltip.cm-tooltip-autocomplete > ul': {
          fontFamily: 'var(--font-mono)',
          fontSize: 'var(--text-sm)',
          maxHeight: '15em',
        },
        '.cm-tooltip.cm-tooltip-autocomplete > ul > li': {
          padding: '2px 8px',
          lineHeight: '1.7',
          color: 'var(--color-text-secondary)',
        },
        // baseTheme 里 li[aria-selected] 是「蓝底白字」写死的，特异性也够高；
        // 底色用 bg-active 而不是 accent-bg（后者只有 8% 透明度，选中行几乎看不出来）
        '.cm-tooltip.cm-tooltip-autocomplete > ul > li[aria-selected]': {
          backgroundColor: 'var(--color-bg-active)',
          boxShadow: 'inset 2px 0 0 var(--color-accent)',
          color: 'var(--color-text-primary)',
        },
        '.cm-completionLabel': { color: 'inherit' },
        // 匹配部分改成强调色 + 下划线：默认是「加粗 + 蓝底」，暗色下糊成一团
        '.cm-completionMatchedText': {
          textDecoration: 'none',
          color: 'var(--color-accent-ink)',
          fontWeight: '600',
        },
        '.cm-completionDetail': {
          marginLeft: '0.6em',
          color: 'var(--color-text-muted)',
          fontStyle: 'normal',
        },
        '.cm-completionIcon': { opacity: '0.55' },
      }),
      syntaxHighlighting(cmTokens),
      // 滚动时把解析催上：否则快速下滑会看到「先没颜色、停下滑才变色」
      parseCatchUp,
      lang ? [lang] : [],
      // 只读：编辑与光标交互一起关掉，但保留高亮/行号/滚动/搜索
      opts.readOnly ? [EditorState.readOnly.of(true), EditorView.editable.of(false)] : [],
      EditorView.updateListener.of((u) => {
        if (u.docChanged) {
          // 全文快照（正则替换取捕获组用）在这一刻就过期了。不清的话，
          // 「改一段 → 替换」会按旧文本算 $1，把上一轮的内容写进去。
          docTextCache = null
          // 纯程序化同步（setValue）不算用户编辑：见 syncDoc 的定义处
          const synced = u.transactions.length > 0 && u.transactions.every((tr) => tr.annotation(syncDoc))
          if (!synced) opts.onChange(view.state.doc.toString())
          // 栏开着时用户还能接着改文档，命中数得跟上（防抖：连打不停就别每键跑全文）
          if (barReady && !findBar.hidden) {
            window.clearTimeout(syncTimer)
            syncTimer = window.setTimeout(syncBarCount, 160)
          }
        }
        if (opts.onSelectionChange && (u.selectionSet || u.docChanged)) {
          const head = view.state.selection.main.head
          const line = view.state.doc.lineAt(head)
          opts.onSelectionChange(line.number, head - line.from + 1)
        }
      }),
    ],
    parent: host,
  })

  // ---- 命中的跳转与替换 ----
  //
  // 刻意不在这里 view.focus()：查找栏打开时焦点应该留在输入框里，
  // 每输入一个字符就把焦点抢回编辑器，第二个字符就打不进去了。
  function setSearch(q: string, cs: boolean, flags?: SearchFlags): number {
    searchQ = q
    searchCS = cs
    searchWhole = !!flags?.wholeWord
    searchRegexp = !!flags?.regexp
    docTextCache = null
    matches = collectMatches()
    // 命中底色交给 CM：setSearchQuery 会让它把全文匹配标成 .cm-searchMatch。
    // 传同一个 buildQuery 结果，保证「数的命中」和「标的位置」是同一套规则。
    let query: InstanceType<typeof searchMod.SearchQuery>
    try {
      query = buildQuery()
    } catch {
      query = new searchMod.SearchQuery({ search: '' })
    }
    view.dispatch({ effects: searchMod.setSearchQuery.of(query) })
    return matches.length
  }

  /** 搜索词或选项变了之后，CM 的查询高亮要跟着更新（替换完全文后也走这里） */
  function refreshHighlight() {
    try {
      view.dispatch({ effects: searchMod.setSearchQuery.of(buildQuery()) })
    } catch {
      // 非法正则时保持上一次的高亮不动：这时候清空会让用户以为「整个文件都不匹配」
      // 而不是「表达式写错了」，两种状态必须区分得开
    }
  }

  function gotoMatch(idx: number): number {
    const n = matches.length
    if (!n) return -1
    const i = ((idx % n) + n) % n
    const m = matches[i]
    view.dispatch({
      selection: { anchor: m.from, head: m.to },
      effects: EditorView.scrollIntoView(m.from, { y: 'center' }),
    })
    return i
  }

  function replaceMatch(idx: number, text: string): number {
    const m = matches[idx]
    if (!m) return matches.length
    const ins = expandReplacement(text, m)
    view.dispatch({ changes: { from: m.from, to: m.to, insert: ins } })
    docTextCache = null
    matches = collectMatches()
    return matches.length
  }

  function replaceAllMatches(text: string): number {
    if (!matches.length) return 0
    const n = matches.length
    // 命中按文档升序且互不重叠，正好是 CM changes 数组要求的形状。
    // 逆序 dispatch 不需要：CM 接受同一次事务里的多处 change，会自己按偏移调整。
    const changes = matches.map((m) => ({ from: m.from, to: m.to, insert: expandReplacement(text, m) }))
    view.dispatch({ changes })
    docTextCache = null
    matches = collectMatches()
    return n
  }

  // ---- 内置查找 / 替换栏 ----
  //
  // 不用 CM 自带的 search 面板：那个面板是 CM 自己的一套 UI，配色、圆角、按钮尺寸
  // 跟项目主题两张皮，中文下字还会被挤。这里用项目 token 画一条，所有调用方默认
  // 就有（Ctrl+F 直达），想接自己的实现就传 onSearch 接管。
  //
  // 定位用 absolute 覆盖在编辑器右上角，不插进文档流：宿主高度由各调用方的 flex
  // 决定，插一条会占高度的栏等于把笔记分栏、右侧面板、配置弹窗三处布局都改一遍。
  host.classList.add('qd-cmhost')

  // ---- 查找历史 ----
  //
  // 存 localStorage 而不是内存栈：窗口是 hide 复用、dev 下还会 Ctrl+R，内存栈一刷就没，
  // 而「再搜一次刚才那个词」正是重新打开后最常做的第一件事。
  const HISTORY_KEY = 'qd-ed-find-history'
  const HISTORY_MAX = 20
  let findHistory: string[] = []
  let historyIdx = -1
  try {
    const raw = localStorage.getItem(HISTORY_KEY)
    const arr = raw ? (JSON.parse(raw) as unknown) : []
    if (Array.isArray(arr)) findHistory = arr.filter((x): x is string => typeof x === 'string').slice(0, HISTORY_MAX)
  } catch {
    // 存了脏数据就当没有：历史丢了不影响任何正确性，不该让它挡住查找栏初始化
  }

  function pushHistory(q: string) {
    const v = q.trim()
    if (!v) return
    findHistory = [v, ...findHistory.filter((x) => x !== v)].slice(0, HISTORY_MAX)
    historyIdx = -1
    try {
      localStorage.setItem(HISTORY_KEY, JSON.stringify(findHistory))
    } catch {
      // 配额满了就算了，历史不是必须留的东西
    }
  }

  function recallHistory(delta: number) {
    if (!findHistory.length) return
    historyIdx = Math.max(0, Math.min(findHistory.length - 1, historyIdx + delta))
    const v = findHistory[historyIdx]
    if (v === undefined) return
    findInput.value = v
    applySearch()
  }

  const findBar = document.createElement('div')
  findBar.className = 'qd-cmfind'
  findBar.hidden = true
  findBar.innerHTML = [
    '<div class="qd-cmfind-row">',
    '<input class="qd-cmfind-input" data-find spellcheck="false" />',
    '<span class="qd-cmfind-count" data-count></span>',
    '<button type="button" class="qd-cmfind-btn" data-act="prev" tabindex="-1">↑</button>',
    '<button type="button" class="qd-cmfind-btn" data-act="next" tabindex="-1">↓</button>',
    // 三个开关按 VS Code 的顺序排：Aa / ab / .*，位置固定才不会每次找
    '<button type="button" class="qd-cmfind-btn" data-act="case" tabindex="-1">Aa</button>',
    '<button type="button" class="qd-cmfind-btn" data-act="word" tabindex="-1">ab</button>',
    '<button type="button" class="qd-cmfind-btn" data-act="regex" tabindex="-1">.*</button>',
    '<button type="button" class="qd-cmfind-btn" data-act="repl" tabindex="-1">⇄</button>',
    '<button type="button" class="qd-cmfind-btn" data-act="close" tabindex="-1">×</button>',
    '</div>',
    '<div class="qd-cmfind-row" data-repl-row hidden>',
    '<input class="qd-cmfind-input" data-repl-input spellcheck="false" />',
    '<button type="button" class="qd-cmfind-btn" data-act="replace" tabindex="-1"></button>',
    '<button type="button" class="qd-cmfind-btn" data-act="replace-all" tabindex="-1"></button>',
    '</div>',
  ].join('')
  host.appendChild(findBar)
  barReady = true

  const findInput = findBar.querySelector<HTMLInputElement>('[data-find]')!
  const replRow = findBar.querySelector<HTMLElement>('[data-repl-row]')!
  const replInput = findBar.querySelector<HTMLInputElement>('[data-repl-input]')!
  const countEl = findBar.querySelector<HTMLElement>('[data-count]')!
  const caseBtn = findBar.querySelector<HTMLButtonElement>('[data-act="case"]')!
  const wordBtn = findBar.querySelector<HTMLButtonElement>('[data-act="word"]')!
  const regexBtn = findBar.querySelector<HTMLButtonElement>('[data-act="regex"]')!
  const replBtn = findBar.querySelector<HTMLButtonElement>('[data-act="repl"]')!

  // 按 data-act 取按钮。这里踩过一次：早先写成 [data-replace] / [data-replace-all]，
  // 而实际属性是 data-act="replace"，querySelector 返回 null —— `!.` 断言在运行时
  // 就是 null.textContent = … 抛 TypeError，而它排在 findBar.hidden=false 之前，
  // 于是 Ctrl+F 的表现是「什么都不发生」（栏一次都没露出来）。
  function findBtn(act: string): HTMLElement | null {
    return findBar.querySelector<HTMLElement>(`[data-act="${act}"]`)
  }

  function refreshFindLabels() {
    findInput.placeholder = tf('ceFind')
    replInput.placeholder = tf('ceReplaceWith')
    // 快捷键写进 title：这三键在 VS Code 里是肌肉记忆，写出来才有人试
    caseBtn.title = tf('ceCase') + ' (Alt+C)'
    caseBtn.classList.toggle('on', caseSensitive)
    wordBtn.title = tf('ceWholeWord') + ' (Alt+W)'
    wordBtn.classList.toggle('on', wholeWord)
    regexBtn.title = tf('ceRegex') + ' (Alt+R)'
    regexBtn.classList.toggle('on', regexp)
    replBtn.title = tf('ceReplace')
    replBtn.classList.toggle('on', !replRow.hidden)
    const repl = findBtn('replace')
    const replAll = findBtn('replace-all')
    if (repl) repl.textContent = tf('ceReplace')
    if (replAll) replAll.textContent = tf('ceReplaceAll')
    const prev = findBtn('prev')
    const next = findBtn('next')
    const close = findBtn('close')
    if (prev) prev.title = tf('cePrev')
    if (next) next.title = tf('ceNext')
    if (close) close.title = tf('close')
  }

  /** 正则开着但表达式写错了。必须与「无匹配」分开显示：前者要改表达式，后者要改搜索词 */
  function queryInvalid(): boolean {
    if (!searchQ || !searchRegexp) return false
    try {
      return !buildQuery().valid
    } catch {
      return true
    }
  }

  function refreshCount() {
    const bad = queryInvalid()
    const miss = !bad && !!findInput.value && matches.length === 0
    countEl.classList.toggle('is-error', bad)
    // 输入框也标红：焦点在框里时用户看的是框，只把计数染红他常常连看都没看那一眼
    findInput.classList.toggle('is-miss', bad || miss)
    if (bad) {
      countEl.textContent = tf('ceRegexInvalid')
      return
    }
    const n = matches.length
    countEl.textContent = n ? `${curIdx + 1} / ${n}` : (findInput.value ? tf('ceNoMatch') : '')
  }

  function syncBarCount() {
    matches = collectMatches()
    if (curIdx >= matches.length) curIdx = 0
    refreshCount()
  }

  function applySearch() {
    const n = setSearch(findInput.value, caseSensitive, { wholeWord, regexp })
    curIdx = n > 0 ? Math.max(gotoMatch(0), 0) : 0
    refreshCount()
  }

  function stepMatch(delta: number) {
    if (!matches.length) return
    curIdx = Math.max(gotoMatch(curIdx + delta), 0)
    refreshCount()
  }

  function openFind() {
    // 先让栏可见，再刷文案：文案里任何一处取不到节点都不该让「打开查找栏」这件事失败
    //（曾经就是这样：一次 null.textContent 让 Ctrl+F 完全没反应，还看不出原因）。
    findBar.hidden = false
    try {
      refreshFindLabels()
    } catch (e) {
      console.error('[aiCodeEditor] find bar labels', e)
    }
    // 每次打开都回到「最新一条」的位置：历史游标是栏内状态，跨次打开没有意义
    historyIdx = -1
    // 有单行选中就带进来（多行选区是「找一段」，不是找一个词）
    const sel = view.state.sliceDoc(view.state.selection.main.from, view.state.selection.main.to)
    if (sel && !sel.includes('\n') && sel.length <= 120) findInput.value = sel
    findInput.focus()
    findInput.select()
    if (findInput.value) applySearch()
    else { matches = []; setSearch('', false, { wholeWord, regexp }); refreshCount() }
  }

  function closeFind() {
    findBar.hidden = true
    replRow.hidden = true
    pushHistory(findInput.value)
    matches = []
    setSearch('', false, { wholeWord, regexp })
    refreshCount()
    view.focus()
  }

  function doReplace() {
    if (!matches.length) return
    const left = replaceMatch(curIdx, replInput.value)
    // 替换后命中少一处：停在原地就等于跳到下一个
    curIdx = left > 0 ? Math.max(gotoMatch(Math.min(curIdx, left - 1)), 0) : 0
    refreshCount()
  }

  function doReplaceAll() {
    if (!matches.length) return
    replaceAllMatches(replInput.value)
    // 命中列表已经重算过，这里只需要把 CM 的查询高亮挪到新位置
    refreshHighlight()
    curIdx = matches.length > 0 ? Math.max(gotoMatch(0), 0) : 0
    refreshCount()
  }

  findInput.addEventListener('input', applySearch)
  findInput.addEventListener('keydown', (e) => {
    if (e.key === 'Enter') {
      e.preventDefault()
      pushHistory(findInput.value)
      stepMatch(e.shiftKey ? -1 : 1)
    } else if (e.key === 'Escape') {
      e.preventDefault()
      closeFind()
    } else if (e.key === 'ArrowUp' && !e.shiftKey) {
      // ↑ 往前翻（更早的搜索词）。单行 input 里上下键本来没有语义，不会抢走什么
      e.preventDefault()
      recallHistory(1)
    } else if (e.key === 'ArrowDown' && !e.shiftKey) {
      e.preventDefault()
      recallHistory(-1)
    } else if (e.altKey && !e.ctrlKey && !e.metaKey) {
      // Alt+C / Alt+W / Alt+R：VS Code 的同一套键位。走按钮 click 而不是直接改状态，
      // 是为了让「按钮高亮」「重算命中」只有一条路径（复制一份必然与它漂移）
      const k = e.key.toLowerCase()
      if (k === 'c') { e.preventDefault(); caseBtn.click() }
      else if (k === 'w') { e.preventDefault(); wordBtn.click() }
      else if (k === 'r') { e.preventDefault(); regexBtn.click() }
    }
  })
  replInput.addEventListener('keydown', (e) => {
    if (e.key === 'Enter') {
      e.preventDefault()
      if (e.ctrlKey || e.metaKey) doReplaceAll()
      else doReplace()
    } else if (e.key === 'Escape') { e.preventDefault(); replRow.hidden = true; findInput.focus() }
  })
  findBar.addEventListener('click', (e) => {
    const btn = (e.target as HTMLElement).closest<HTMLButtonElement>('[data-act]')
    if (!btn) return
    switch (btn.dataset.act) {
      case 'prev': stepMatch(-1); break
      case 'next': stepMatch(1); break
      case 'case':
        caseSensitive = !caseSensitive
        btn.classList.toggle('on', caseSensitive)
        applySearch()
        break
      case 'word':
        wholeWord = !wholeWord
        btn.classList.toggle('on', wholeWord)
        applySearch()
        break
      case 'regex':
        regexp = !regexp
        btn.classList.toggle('on', regexp)
        applySearch()
        break
      case 'repl':
        replRow.hidden = !replRow.hidden
        btn.classList.toggle('on', !replRow.hidden)
        if (!replRow.hidden) replInput.focus()
        break
      case 'replace': doReplace(); break
      case 'replace-all': doReplaceAll(); break
      case 'close': closeFind(); break
    }
  })

  // ---- 跳行（Ctrl+G）----
  // 复用查找栏的样式类（qd-cmfind），只多一个行号徽标；「12」跳行首、「12:5」带列。
  const gotoBar = document.createElement('div')
  gotoBar.className = 'qd-cmfind qd-cmfind--goto'
  gotoBar.hidden = true
  gotoBar.innerHTML = [
    '<div class="qd-cmfind-row">',
    '<span class="qd-cmfind-tag" data-goto-tag></span>',
    '<input class="qd-cmfind-input" data-goto spellcheck="false" />',
    '<button type="button" class="qd-cmfind-btn" data-act="goto-close" tabindex="-1">×</button>',
    '</div>',
  ].join('')
  host.appendChild(gotoBar)
  const gotoInput = gotoBar.querySelector<HTMLInputElement>('[data-goto]')!
  const gotoTag = gotoBar.querySelector<HTMLElement>('[data-goto-tag]')!

  function openGoto() {
    gotoBar.hidden = false
    gotoTag.textContent = tf('ceGotoTag')
    gotoInput.placeholder = tf('ceGotoPlaceholder')
    gotoInput.value = ''
    gotoInput.focus()
  }
  function closeGoto() {
    gotoBar.hidden = true
    view.focus()
  }
  function applyGoto() {
    const m = /^(\d+)(?::(\d+))?$/.exec(gotoInput.value.trim())
    if (m) {
      const doc = view.state.doc
      const line = Math.min(Math.max(Number(m[1]), 1), doc.lines)
      const ln = doc.line(line)
      const col = Math.min(Math.max(Number(m[2] || 1), 1), ln.length + 1)
      view.dispatch({ selection: { anchor: ln.from + col - 1 }, scrollIntoView: true })
      view.focus()
    }
    gotoBar.hidden = true
  }
  gotoInput.addEventListener('keydown', (e) => {
    if (e.key === 'Enter') { e.preventDefault(); applyGoto() }
    else if (e.key === 'Escape') { e.preventDefault(); closeGoto() }
  })
  gotoBar.addEventListener('click', (e) => {
    if ((e.target as HTMLElement).closest('[data-act="goto-close"]')) closeGoto()
  })

  // ---- Ctrl+滚轮调字号（VS Code 同款）----
  // 存在 view.dom 的内联样式上（覆盖主题里 '&' 的 fontSize，优先级天然更高），
  // 持久化到 localStorage（全局一个值，不分文件）。改字号必须 requestMeasure：
  // 行号槽、参考线 ch 定位都按字宽重算，不重测会出现 gutter 与正文错位一帧。
  const FONT_MIN = 10
  const FONT_MAX = 26
  const FONT_KEY = 'qd-ed-font-size'
  let fontSize = 12
  {
    const base = Number.parseFloat(opts.fontSize || '12px')
    if (Number.isFinite(base)) fontSize = base
    try {
      const saved = Number(localStorage.getItem(FONT_KEY))
      if (saved >= FONT_MIN && saved <= FONT_MAX) fontSize = saved
    } catch { /* localStorage 不可用时用传入值，不打断创建 */ }
  }
  const applyFontSize = () => {
    view.dom.style.fontSize = fontSize + 'px'
    view.requestMeasure()
    try { localStorage.setItem(FONT_KEY, String(fontSize)) } catch { /* 同上，静默 */ }
  }
  applyFontSize()
  const onEditorWheel = (e: WheelEvent) => {
    if (!e.ctrlKey && !e.metaKey) return
    if (e.target instanceof HTMLInputElement || e.target instanceof HTMLTextAreaElement) return
    e.preventDefault()
    fontSize = Math.min(FONT_MAX, Math.max(FONT_MIN, fontSize + (e.deltaY < 0 ? 1 : -1)))
    applyFontSize()
  }
  view.dom.addEventListener('wheel', onEditorWheel, { passive: false })

  // 宿主级兜底：CM 的 keymap 只在 contentDOM 自己收到 keydown 时才触发（焦点在行号槽、
  // 滚动条、或 editable=false 的只读编辑器上时压根收不到）。这里在宿主上捕一层，
  // 拦下后 stopPropagation 掐掉 CM 的重复处理 —— 只有一个入口，不会开两次。
  function onHostKeydown(e: KeyboardEvent) {
    if (!(e.ctrlKey || e.metaKey) || e.altKey || e.shiftKey) return
    if ((e.key || '').toLowerCase() !== 'f') return
    e.preventDefault()
    e.stopPropagation()
    if (opts.onSearch) opts.onSearch()
    else openFind()
  }
  host.addEventListener('keydown', onHostKeydown, true)

  /** 找 1-based 第 line 行所在的已折叠区段，返回 {from,to} 或 null。foldAt/unfoldAt 共用。 */
  function findFoldedAt(line: number): { from: number; to: number } | null {
    const doc = view.state.doc
    const ln = doc.line(clampLine(doc.lines, line))
    let from = -1
    let to = -1
    foldedRanges(view.state).between(ln.from, ln.to, (f, t) => {
      if (from < 0 || f < from) { from = f; to = t }
    })
    return from >= 0 ? { from, to } : null
  }

  /**
   * 折叠/展开光标所在块（Ctrl+Shift+[ / ]）。 unfoldedOnly=true 时只展开不折叠。
   * 与 foldAt 同一套口径：先看这行有没有已折叠区段（有就展开），否则按 foldable
   * 找区段折起来——语法树没跟上时静默无事，不会误折。
   */
  function foldToggleAtCursor(unfoldOnly: boolean): boolean {
    const doc = view.state.doc
    const ln = doc.lineAt(view.state.selection.main.head)
    const folded = findFoldedAt(ln.number)
    if (folded) {
      view.dispatch({ effects: unfoldEffect.of(folded) })
      return true
    }
    if (unfoldOnly) return false
    const range = foldable(view.state, ln.from, ln.to)
    if (range) {
      view.dispatch({ effects: foldEffect.of(range) })
      return true
    }
    return false
  }

  /**
   * 缩略图专用的完整语法树（按文档版本缓存）。
   *
   * 为什么不能直接用 syntaxTree(state)：CM 的增量解析只为视口服务，屏幕外的段落
   * 根本没解析；而 StreamLanguage（kotlin/csharp/toml 这些 legacy 模式）的树长度
   * 覆盖全文，`syntaxTreeAvailable` / `ensureSyntaxTree` / `forceParsing` 全都会
   * 误判成「已经解析完」，于是缩略图只画出视口那几十行。这里干脆自己整篇 parse
   * 一次，按 `doc` 身份缓存——文档没变就直接复用。
   *
   * 代价：每次改动后一次性全量解析（缩略图那边 200ms 防抖）。行数上限由调用方
   * 控制（超过 MAX_SPAN_LINES 走横条），所以这里不再判断大小。
   */
  function minimapTree(): Tree | null {
    const st = view.state
    if (mmTree && mmTree.doc === st.doc) return mmTree.tree
    let tree: Tree | null = null
    // 超大文件不做整篇解析（8MB 的只读文件本来也不需要靠缩略图导航，那条路走横条）
    if (st.doc.length > 800000) {
      mmTree = { doc: st.doc, tree: null }
      return null
    }
    const lang = st.facet(cmLanguage)
    if (lang) {
      try {
        tree = lang.parser.parse(st.doc.toString())
      } catch (e) {
        log.warn('CodeEditor', 'minimap full parse failed', e)
        tree = null
      }
    }
    mmTree = { doc: st.doc, tree }
    return tree
  }

  /**
   * 缩略图数据：给定行范围，逐行走语法树切出「第几行、哪几列、什么 token」。
   *
   * syntaxTree(state) 拿的是 state 里已解析/缓存的树，不是重新 parse；每次只遍历
   * 一窗的行（两百多行），缩略图滚动时每帧调用也够快。
   * 没有语法的纯文本会返回空 spans —— 那边退回「按行长画横条」的兜底。
   */
  function minimapData(fromLine: number, toLine: number): MinimapData {
    const st = view.state
    const doc = st.doc
    const total = doc.lines
    const lo = Math.max(1, Math.min(total, Math.floor(fromLine) + 1 || 1))
    const hi = Math.max(lo, Math.min(total, Math.floor(toLine) + 1 || lo))
    const spans: MinimapSpan[] = []
    // 文本按请求起点对齐：draw 里用 line - from 直接索引。只取前 200 个码元，
    // 缩略图只画前 COLS(70) 列，长行不用整行复制进来。
    const texts: string[] = []
    const from0 = Math.max(0, Math.floor(fromLine))
    const to0 = Math.min(total - 1, Math.floor(toLine))
    for (let i = from0; i <= to0; i++) {
      const raw = doc.line(i + 1).text
      texts.push(raw.length > 200 ? raw.slice(0, 200) : raw)
    }
    // 注意：不在这里跳过已折叠行——缩略图的视口框是按「文档行号 → y」映射的，
    // 抽掉行会让框和内容错位。折叠时缩略图留一条空带，比错位好懂。
    if (doc.length) {
      const tree = minimapTree() ?? syntaxTree(st)
      for (let i = lo; i <= hi; i++) {
        const ln = doc.line(i)
        if (!ln.length) continue
        tree.iterate({
          from: ln.from,
          to: ln.to,
          enter: (node) => {
            // SyntaxNodeRef 上没有 tags：语法里的 tag 挂在节点类型上，用 getStyleTags 取
            const style = getStyleTags(node)
            if (!style?.tags.length) return
            const cls = tokClass(highlightingFor(st, style.tags))
            if (!cls) return
            // 父节点范围可能跨行，剪到本行内；父子重叠靠「后画的盖前画的」自然分层
            const c0 = Math.max(node.from, ln.from) - ln.from
            const c1 = Math.min(node.to, ln.to) - ln.from
            if (c1 > c0) spans.push({ line: i - 1, c0, c1, cls })
          },
        })
      }
    }
    // 就绪判定不能用 syntaxTreeAvailable：legacy 模式（StreamLanguage）的树
    // 长度覆盖全文，但没解析到的段落里一个 token 都没有，那个 API 照样回 true。
    // 这里改成看「窗口最后一行有没有拿到 token」——空白行本来就没有 token，算就绪。
    const lastText = doc.line(hi).text
    const ready = lastText.trim() === '' || spans.some((s) => s.line === hi - 1)
    return { lines: total, spans, texts, ready }
  }

  return {
    focus: () => view.focus(),
    destroy: () => {
      window.clearTimeout(syncTimer)
      host.removeEventListener('keydown', onHostKeydown, true)
      view.dom.removeEventListener('wheel', onEditorWheel)
      findBar.remove()
      gotoBar.remove()
      view.destroy()
    },
    openFind,
    openReplace: () => {
      openFind()
      // 走按钮的 click 而不是复制一遍展开逻辑：那条路径已经处理了
      // 「展开时聚焦替换输入框」和按钮高亮，复制一遍必然与它漂移。
      if (replRow.hidden) replBtn.click()
    },
    undo: () => { undo(view) },
    redo: () => { redo(view) },
    setLineWrapping: (on: boolean) => {
      view.dispatch({
        effects: wrapComp.reconfigure(on ? EditorView.lineWrapping : []),
      })
      view.requestMeasure()
    },
    setScrollPastEnd: (on: boolean) => {
      view.dispatch({
        effects: scrollPastEndComp.reconfigure(on ? scrollPastEnd() : []),
      })
      view.requestMeasure()
    },
    setIndent: (size: number, useTabs: boolean) => {
      const n = clampIndent(size)
      view.dispatch({
        effects: indentComp.reconfigure(indentExt(n, useTabs)),
      })
    },
    setChangeMarkers: (marks: ChangeMark[]) => {
      changeMarks = marks
      view.dispatch({
        effects: changeComp.reconfigure(changeGutterExt(changeMarks)),
      })
    },
    setBlame: (map: ReadonlyMap<number, string> | null) => {
      view.dispatch({ effects: setBlameEffect.of(map) })
    },
    showGhost: (text: string) => {
      if (!text) {
        view.dispatch({ effects: ghostEffect.of(null) })
        return
      }
      view.dispatch({ effects: ghostEffect.of({ pos: view.state.selection.main.head, text }) })
    },
    outlineData: (): OutlineEntry[] => {
      const st = view.state
      const tree = minimapTree()
      if (!tree) return []
      const out: OutlineEntry[] = []
      const seen = new Set<number>()
      // 各语言的 Lezer 语法节点名不统一，按词根匹配主流命名；命不中的语言
      // 返回空数组，大纲面板显示「没有符号」——宁可少，不猜错。
      // Go 语法用 Decl/Spec 后缀（FunctionDecl/MethodDecl/TypeSpec），
      // C/C++ 的结构体叫 StructSpecifier——都在后缀清单里放行。
      const kinds: [RegExp, OutlineEntry['kind']][] = [
        [/Heading/i, 'heading'],
        [/Method(Definition|Declaration|Item|Def|Decl)?$/i, 'method'],
        [/Function(Definition|Declaration|Item|Def|Decl)?$/i, 'function'],
        [/(Class|Interface|Struct|Trait|Enum|Object)(Definition|Declaration|Item|Def|Decl|Specifier)?$/i, 'class'],
        [/TypeSpec$/, 'class'],
      ]
      tree.iterate({
        enter: (node) => {
          const name = node.name
          if (!name || name === 'Document' || name === 'Program' || name === 'Script') return
          // 关键字本身也是语法树节点，名字就是字面量（struct/interface/…），首字母
          // 小写；语法规则名都是 PascalCase。不挡掉的话正则会命中关键字节点，
          // 大纲里出现一行「struct 679」——名字是关键字、行号是它出现的位置。
          const c0 = name[0]
          if (c0 < 'A' || c0 > 'Z') return
          for (const [re, kind] of kinds) {
            if (!re.test(name)) continue
            const ln = st.doc.lineAt(node.from)
            // 同一行命中的嵌套节点（变量初始化里的 FunctionExpression 之类）只取最外层
            if (seen.has(ln.number)) return
            seen.add(ln.number)
            const raw = st.doc.sliceString(node.from, Math.min(node.to, ln.to)).trim()
            let label: string
            if (kind === 'heading') {
              label = raw.replace(/^#+\s*/, '')
            } else {
              // 声明行首行往往是一串修饰关键字（pub struct Bar { / func (f *Foo) Do() {
              // / int main() {），拿「第一个非关键字标识符，且函数名优先取后面紧跟
              // 括号的那个」当符号名，比把整行塞进大纲可读得多。
              label = outlineSymbol(raw) || raw.replace(/\s+/g, ' ').slice(0, 60)
            }
            label = label.replace(/\s+/g, ' ').slice(0, 60)
            if (label) out.push({ name: label, kind, line: ln.number })
            return
          }
        },
      })
      // 深控上限：大纲是导航不是索引，五千行的文件抽 500 条足够翻
      if (out.length > 500) out.length = 500
      return out
    },
    contextAround: (n: number) => {
      const doc = view.state.doc
      const head = view.state.selection.main.head
      const from = Math.max(0, head - Math.max(1, n))
      const to = Math.min(doc.length, head + Math.max(1, n))
      return { prefix: doc.sliceString(from, head), suffix: doc.sliceString(head, to) }
    },
    requestMeasure: () => view.requestMeasure(),
    minimapData,
    setValue: (v: string) => {
      const cur = view.state.doc
      // 先比长度：这里每次击键都会被 v-model 的 watch 调一次（内容和刚 emit 上去的
      // 一模一样），对几百 KB 的配置做 toString 全量比较纯属浪费。
      if (v.length === cur.length && v === cur.toString()) return
      // 不进 undo 历史：这是「父组件换了内容」，不是用户的一次编辑，
      // 否则 Ctrl+Z 会退回到上一个文件的内容。
      view.dispatch({
        changes: { from: 0, to: cur.length, insert: v },
        annotations: [Transaction.addToHistory.of(false), syncDoc.of(true)],
      })
    },
    getValue: () => view.state.doc.toString(),
    getSelection: () => {
      const r = view.state.selection.main
      return { from: r.from, to: r.to, text: view.state.sliceDoc(r.from, r.to) }
    },
    insertAtCursor: (text: string) => {
      const r = view.state.selection.main
      // 走 CM 的 dispatch：粘贴图片转出的 dataURL 进正文后会触发 updateListener，
      // 由调用方照常做 800ms 防抖落盘；不新增后端接口，图片随笔记正文进快照。
      view.dispatch({
        changes: { from: r.from, to: r.to, insert: text },
        selection: { anchor: r.from + text.length },
      })
      view.focus()
    },
    scrollEl: () => view.scrollDOM,
    onScroll: (cb) => {
      const el = view.scrollDOM
      el.addEventListener('scroll', cb, { passive: true })
      return () => el.removeEventListener('scroll', cb)
    },
    setSearch,
    gotoMatch,
    replaceMatch,
    replaceAllMatches,
    // 折叠三件套不再要 opts.fold 门禁：菜单/快捷键对所有调用方都该生效，
    // 没有语法树（纯文本）时 foldable 找不到区段，本来就是安全空操作。
    foldAll: () => foldAll(view),
    unfoldAll: () => unfoldAll(view),
    foldAtCursor: () => { foldToggleAtCursor(false) },
    revealLine: (line: number) => {
      const doc = view.state.doc
      const n = clampLine(doc.lines, line)
      const pos = doc.line(n).from
      // 用显式 scrollIntoView effect（与搜索命中跳转同一条路）：只写事务上的
      // scrollIntoView 标志时，紧接着的 focus/重渲染偶尔会把这次测量吞掉；
      // 显式 effect 会把目标位置钉进滚动队列，并由 requestMeasure 立刻催一帧。
      view.dispatch({
        selection: { anchor: pos },
        effects: EditorView.scrollIntoView(pos, { y: 'center' }),
        userEvent: 'select.goto-line',
      })
      view.requestMeasure()
    },
    foldAt: (line: number) => {
      const doc = view.state.doc
      const n = clampLine(doc.lines, line)
      const ln = doc.line(n)
      //  Toggle 语义：这行已折叠就展开，没折叠就按 foldable 找区段折起来。
      //  匹配的折叠区段交给统一 helper 找，unfoldAt 复用同一口径。
      const folded = findFoldedAt(n)
      if (folded) {
        view.dispatch({ effects: unfoldEffect.of(folded) })
        return
      }
      const range = foldable(view.state, ln.from, ln.to)
      if (range) view.dispatch({ effects: foldEffect.of(range) })
    },
    unfoldAt: (line: number) => {
      // 只展开，不 toggle：大纲发来 unfold 指令时这节必然已折叠，
      // 用显式 API 而不是 foldAt，避免日后 foldAt 语义变动把方向带反。
      const folded = findFoldedAt(clampLine(view.state.doc.lines, line))
      if (folded) view.dispatch({ effects: unfoldEffect.of(folded) })
    },
  }
}
