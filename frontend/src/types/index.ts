// QuickDock - 全局类型定义

export interface Workspace {
  id: string
  name: string
  storage?: string
  remark?: string
  sort?: number
  createdAt?: string
  updatedAt?: string
}

export interface Scene {
  id: string
  workspaceId: string
  name: string
  type?: string
  description?: string
  groupName?: string
  icon?: string
  color?: string
  favorite?: number
  unbound?: number
  /** 1 = 不参与 Ctrl+K 搜索 */
  noSearch?: number
  usageCount?: number
  sort?: number
  createdAt?: string
  updatedAt?: string
}

export interface Collection {
  id: string
  workspaceId: string
  sceneId: string
  name: string
  type?: string
  description?: string
  groupName?: string
  defaultToolId?: string
  tool?: string
  icon?: string
  color?: string
  openStrategy?: string
  favorite?: number
  recent?: number
  recentAt?: string
  unbound?: number
  /** 1 = 不参与 Ctrl+K 搜索 */
  noSearch?: number
  pluginId?: string
  usageCount?: number
  sort?: number
  createdAt?: string
  updatedAt?: string
}

export interface CollectionItem {
  id: string
  workspaceId: string
  collectionId: string
  name: string
  type: string
  value: string
  workingDirectory?: string
  toolId?: string
  tool?: string
  args?: string
  icon?: string
  color?: string
  remark?: string
  pluginData?: string
  // env 绑定的运行时版本（JSON 数组，与 scenes.env 同形）：打开该条目时把这些版本的
  // bin 目录前置到子进程 PATH，只影响本次打开，不改系统环境变量。
  env?: string
  /** 1 = 不参与 Ctrl+K 搜索 */
  noSearch?: number
  usageCount?: number
  sort?: number
  createdAt?: string
  updatedAt?: string
}

export interface OpenTool {
  id: string
  name: string
  type: string
  path?: string
  args?: string
  isDefault?: number
}

export interface HotkeyConfig {
  modifiers: number
  vk: number
  label: string
}

// scene.type 实际使用中文值，见 schema.go scenes.type DEFAULT '通用'
// collection.type 实际使用中文值，见 schema.go collections.type DEFAULT '目录集合'
// collectionItem.type 实际使用中文值，见 schema.go items.type DEFAULT '目录'
// TYPE_TOOL_MAP 映射也使用这些中文键
export type SceneType = '通用' | '项目' | '办公' | '开发' | '学习' | '生活' | string
export type CollectionType = '目录集合' | '标签页' | '列表' | string

// Toast 消息注入类型
export interface ToastFunc {
  (text: string, action?: { label: string; run: () => void }): void
}
export interface ToastAPI {
  error: ToastFunc
  success: ToastFunc
  confirm: (message: string) => Promise<boolean>
}

export interface Snapshot {
  id: string
  kind: string
  label: string
  note: string
  payload: string
  size: number
  created_at: string
}

// AI 待发送附件（发送前预览，尚未落库/组包）。
// file 类存 dataUrl（base64）随请求发给模型；url 类存公网链接。
export interface PendingImage { id: string; kind: 'file' | 'url'; url?: string; dataUrl?: string; name: string }

// 笔记节点
export interface Note {
  id: string
  keyword: string
  content: string
  category: string
  name: string
  parentId: string
  isFolder: boolean
  sort: number
  tags: string
  isNote: boolean
  format: string
  createdAt: string
  updatedAt: string
}

// HTTP 客户端：保存的请求
export interface ApiRequest {
  id: string
  name: string
  projectId: string
  folderId: string
  method: string
  url: string
  headers: string
  body: string
  bodyType: string
  authType: string
  authToken: string
  authUser: string
  authPass: string
  sort: number
  createdAt: string
  updatedAt: string
}

// HTTP 客户端：项目（Postman Collection 式分组）
export interface HttpProject {
  id: string
  name: string
  headers: string // JSON map：项目共享请求头
  sort: number
  createdAt: string
  updatedAt: string
}

// HTTP 客户端：环境（项目下变量集合）
export interface HttpEnvironment {
  id: string
  projectId: string
  name: string
  variables: string // JSON 数组：[{ key, value, enabled }]
  sort: number
  createdAt: string
  updatedAt: string
}

export interface HttpEnvVar {
  key: string
  value: string
  enabled: boolean
}

// HTTP 客户端：目录（项目下多级嵌套，folderId 关联请求）
export interface HttpFolder {
  id: string
  projectId: string
  parentId: string
  name: string
  sort: number
  createdAt: string
  updatedAt: string
}

// HTTP 客户端：目录下的 Markdown 文档（轻量笔记）
export interface HttpDoc {
  id: string
  projectId: string
  folderId: string
  name: string
  content: string
  sort: number
  createdAt: string
  updatedAt: string
}

// HTTP 客户端：树拖拽类型
export type HttpDragItem = { kind: 'request' | 'folder' | 'doc'; id: string }
export type HttpDropTarget =
  | { kind: 'into-folder'; id: string }
  | { kind: 'after-folder'; id: string }
  | { kind: 'before-request'; id: string }
  | { kind: 'project-root'; projectId: string }

// HTTP 客户端：发送响应
export interface ApiResponse {
  status: number
  ok: boolean
  headers: Record<string, string>
  body: string
  durationMs: number
  size: number
  truncated: boolean
}

// 数据库连接
export interface DbConnection {
  id: string
  name: string
  dbType: string // mysql | redis | sqlite
  host: string
  port: number
  username: string
  password: string
  database: string
  filePath: string
  createdAt: string
}

// 数据库查询结果
export interface DbQueryResult {
  success: boolean
  columns: string[]
  rows: string[][]
  nulls: boolean[][] // 与 rows 同维度，标记单元格是否为 NULL
  rowCount: number
  affected: number
  message: string
  error: string
  durationMs: number
  editable?: boolean // 单表 SELECT 且含主键列时可内联编辑
  tableName?: string
  primaryKey?: string
  editReason?: string // 不可编辑时的原因，便于前端诊断
}

// 单行修改提交（主键定位 + 列值/置空）
export interface DbRowUpdateInput {
  tableName: string
  pkColumn: string
  pkValue: string
  sets: Record<string, string>
  nulls: string[]
}

// 库表浏览器树节点
export interface DbTreeNode {
  name: string
  kind: string // folder | table | view | column | key
  detail?: string // 字段类型 / Redis 类型
  children?: DbTreeNode[]
}

// 剪贴板条目
export interface ClipboardEntry {
  id: string
  contentType: string
  textContent: string
  imagePath: string
  imageHash: string
  sourceApp: string
  isPinned: number
  copyCount: number
  note: string
  createdAt: number
}

// 插件系统
export interface PluginCommand {
  id: string
  title: string
  titleI18n?: Record<string, string>  // 多语言标题: {locale: 标题}
  hotkey?: string
  keywords?: string[]        // 搜索别名，用于命令面板快速查找
  aliases?: string[]         // 中文别名，如 ["计算器", "jsq"]，扩展搜索覆盖
  prefix?: string            // Slash 命令前缀，如 "/translate"，输入 /tr 时只匹配该插件
  matchPattern?: string      // 命令面板正则匹配：命中时自动传入输入文本
  acceptsInput?: boolean     // 是否接收命令面板传入的参数（Ctrl+K 文本）
  description?: string       // 命令的一句话说明（PluginCatalog 下发）
  params?: Record<string, unknown> // 命令参数声明（JSON Schema 受限子集）
}

export interface PluginInfo {
  id: string
  name: string
  nameI18n?: Record<string, string>
  version: string
  description?: string
  descriptionI18n?: Record<string, string>
  author?: string
  category?: string
  status: string
  hasFrontend: boolean
  usageCount: number
  installedAt?: string
  updatedAt?: string
  commands: PluginCommand[]
  // 权限审计：来自插件 manifest（运行期实际生效的口径）。
  // 安装期的 permcheck 只在装的那一刻检查一次，装完就无从查看，故随列表一起下发。
  capabilities?: string[]
  permissions?: Record<string, unknown>
  // 显式禁用标记：与 status=stopped 区分「用户主动禁用」与「进程被停止/Kill」
  disabled: boolean
}

// 插件命令执行日志（5.2）
export interface PluginExecLog {
  id: string
  pluginId: string
  commandId: string
  executedAt: string
  executedTs: number
  success: boolean
  durationMs: number
  result: string
  error: string
  trigger: string // manual | hotkey | palette
}

// ---- 环境管理运行时类型（与后端 services/env/manager.go 的 RuntimeInfo/Install/ServiceStatus 对齐）----
export interface EnvInstall {
  version: string
  scope: string // "portable" 便携目录 | "system" 系统 PATH | "linked" 导入目录
  path: string
  active: boolean // 是否为当前激活（环境变量指向）版本
  inSystemPath: boolean // bin 目录是否真正出现在系统 PATH
  alias: string
  note: string
}

export interface EnvServiceStatus {
  running: boolean
  pid: number
  port: number
  // ports 后端按运行时配置文件解析出的全部侦听端口（caddy 首项 admin 2019 + 站点端口）
  ports?: number[]
  version: string
  // 健康探活诊断（E-4）：ok=端口可连；pending=进程在但端口没监听；空=不判定。
  health?: string
  healthDetail?: string
}

export interface EnvRuntimeInfo {
  id: string
  name: string
  group: string // language / webserver / cache / tool / database
  platforms: string[]
  recommended: string[]
  installed: EnvInstall[]
  sources: { id: string; name: string }[]
  activeSource: string
  hasService: boolean // 是否支持服务启停/状态监听
}

// Everything 单条文件检索结果（对应后端 internal/env 的 FileSearchResult）。
//
// 为什么不从 bindings 导入：EnvEverythingSearch 对外统一返回 ApiResult，
// FileSearchResult 由 ApiResult.data 承载，wails3 不会为它生成 model；
// 且 bindings 在 `wails3 build` 时会被重新生成、手工补的接口会被抹掉。
// 故在此手写一份——后端增删字段时需同步。
// 注意：字段名必须与后端 Go 结构体的 json tag 一致（小写 path/name/dir/modified）。
// JS 属性访问大小写敏感，写成 Path/Name/Dir 会静默拿到 undefined——
// 症状是命令面板「文件」分组出现但每行只有图标没有文字（2026-10-22 实际踩中）。
export interface FileSearchResult {
  path?: string // 完整路径
  name?: string // 文件名（含扩展名）
  dir?: string // 所在目录
  modified?: number // 修改时间（Unix 秒）
  size?: number // 字节（0=未知；目录恒 0，不展示）
}

// ---- 条目互链（走 ApiResult.data，wails3 不为它们生成 model，故手写一份）----
// 字段名与后端 EntityLink / LinkTarget 的 json tag 对齐（小写驼峰）。
export type EntityType = 'note' | 'todo' | 'item'

export interface LinkTarget {
  id: string
  label: string
  /** 区分重名项的次要信息：笔记=父文件夹、待办=到期日、条目=所属集合。可能为空。 */
  hint?: string
}

export interface LinkTargetGroups {
  notes: LinkTarget[]
  todos: LinkTarget[]
  items: LinkTarget[]
}

export interface EntityLink {
  id: string
  srcType: EntityType
  srcId: string
  dstType: EntityType
  dstId: string
  dstLabel: string
  kind: 'manual' | 'wiki'
  createdAt: string
  // 反链查询里后端可能补上来源实体标题（出边表本身没有这一列）
  srcLabel?: string
}

/** ResolveWikiTarget 的 data；找不到时为 null。 */
export interface WikiTarget {
  type: EntityType
  id: string
  label: string
}

// 更新状态（对应后端 services/update 的 UpdateStatus）。
//
// 为什么不从 bindings 导入：R11 要求对外接口统一返回 ApiResult 之后，该结构体
// 不再出现在任何绑定方法签名中，wails3 也就不再为它生成 model。它改由
// ApiResult.data 承载，故在此按后端字段手写一份——后端增删字段时需同步。
export interface UpdateStatus {
  currentVersion: string
  // idle / checking / available / up-to-date / downloading / ready / error
  state: string
  availableVersion?: string
  releaseNotes?: string
  downloadProgress?: number
  error?: string
}

// 版本更新日志条目（CHANGELOG.md 解析结果，update.GetChangelog 返回）。
// 与 UpdateStatus 同理手写：后端在 services/update/changelog.go 的 ChangelogEntry，
// 增删字段时需同步。
export interface ChangelogEntry {
  version: string
  date?: string
  items: string[]
}
