// Package env 管理本地开发环境的部署与版本切换（参考 FlyEnv）。
// 首期覆盖 Node/PHP/Go/Redis/Nginx：纯用户态、不写注册表、不申请管理员权限；
// 下载源可切换（官方 / 镜像 / 自定义），并支持拉取上游全量版本列表（不止硬编码推荐）。
package env

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"quickdock/internal/logger"
	"quickdock/internal/netlog"
)

// Runtime 受管运行时类型
type Runtime string

const (
	RuntimeNode     Runtime = "node"
	RuntimePHP      Runtime = "php"
	RuntimeGo       Runtime = "go"
	RuntimeRedis    Runtime = "redis"
	RuntimeNginx    Runtime = "nginx"
	RuntimeGit      Runtime = "git"
	RuntimeCaddy    Runtime = "caddy"
	RuntimeComposer Runtime = "composer"

	// 第二批扩展运行时（2026-09-04）：语言/工具/Web服务器/缓存/数据库
	RuntimeFFmpeg     Runtime = "ffmpeg"
	RuntimePython     Runtime = "python"
	RuntimeApache     Runtime = "apache"
	RuntimeMemcached  Runtime = "memcached"
	RuntimeMariaDB    Runtime = "mariadb"
	RuntimeMySQL      Runtime = "mysql"
	RuntimePostgreSQL Runtime = "postgresql"
	RuntimeMongoDB    Runtime = "mongodb"
	RuntimeMailpit    Runtime = "mailpit"
	RuntimeMinIO      Runtime = "minio"
	RuntimeFrpc       Runtime = "frpc"
	RuntimeFTP        Runtime = "ftp"

	// 第三批扩展运行时（2026-09-05）：GitHub CLI / Bun / Traefik / mkcert / RabbitMQ
	RuntimeGh       Runtime = "gh"
	RuntimeBun      Runtime = "bun"
	RuntimeTraefik  Runtime = "traefik"
	RuntimeMkcert   Runtime = "mkcert"
	RuntimeRabbitMQ Runtime = "rabbitmq"

	// Erlang：底层语言运行时（被 RabbitMQ 等依赖），作为「语言」分组里的独立可管理运行时。
	RuntimeErlang Runtime = "erlang"

	// RuntimeJDK：便携 JDK（Adoptium Temurin 官方构建），纯工具链型，多版本并存于 runtime/jdk/<feature>。
	RuntimeJDK Runtime = "jdk"

	// RuntimeMCP：QuickDock 内置的 MCP 服务（让 AI 工具操作本应用）。
	// 不是外部程序，无下载源/无版本，只在环境管理页提供启停与配置。
	RuntimeMCP Runtime = "mcp"

	// RuntimeOllama：本地大模型推理服务（ollama/ollama 官方 GitHub 发布的 Windows 便携 zip）。
	// 服务型且独占 11434，单版本语义（singleVersion=true）：目录固定、装新版本即原地替换旧版本，
	// 模型库全局共享、多版本并存是纯成本零收益。单实例：同一时刻只能跑一个 serve。
	RuntimeOllama Runtime = "ollama"

	// RuntimeWebDAV：QuickDock 内置的 WebDAV 服务端（把本地目录以 WebDAV 协议共享出去）。
	// 与 RuntimeMCP 同属「内置服务」：无下载源、无版本，只在环境管理页提供启停与配置。
	RuntimeWebDAV Runtime = "webdav"

	// RuntimeEverything：外部安装的 Everything 文件检索工具（voidtools 官方），
	// 归入「开发工具」分组、单版本语义（singleVersion=true）：QuickDock 不托管其下载与版本，
	// 只负责探测安装、封装 es.exe 检索、控制 Everything.exe 进程启停。与 git/ollama 同构，
	// 但额外区分「缺少 es.exe」态（es.exe 与 Everything.exe 分开发行）。
	RuntimeEverything Runtime = "everything"

	// RuntimeAria2：下载器引擎。单版本语义，Windows 便携 zip 由 QuickDock 首次启用时下载；
	// 以 daemon 常驻，任务与进度经 JSON-RPC 由 services/download 门面代理。
	RuntimeAria2 Runtime = "aria2"

	// RuntimeOCR：内建文字识别能力，提供「系统原生」与「PaddleOCR ONNX」两种引擎。
	// 不是外部程序、不走 PATH：单版本语义，模型落 <dataDir>/runtime/ocr/models，详情页全是 EnvOCR* 操作。
	RuntimeOCR Runtime = "ocr"

	// RuntimeASR：内建离线语音转文字能力（sherpa-onnx + SenseVoice-Small-int8）。
	// 与 OCR 同构：单版本语义，运行时与模型落 <dataDir>/runtime/asr，详情页全是 EnvASR* 操作。
	RuntimeASR Runtime = "asr"

	// RuntimeOpenList：网盘聚合网关（AList 社区分支），把百度/夸克等网盘统一转成标准
	// WebDAV + 网页后台。「网盘」页内嵌它的管理后台，浏览与下载都由它自己完成，
	// QuickDock 侧不实现任何网盘的私有协议。
	//
	// 单版本语义（singleVersion=true）：一份网关足够，装新版本即原地覆盖 exe；
	// 账号数据在 runtime/openlist/data/ 下，卸载时默认保留（卸载不删 data）。
	RuntimeOpenList Runtime = "openlist"

	// RuntimeStrata：本地大模型推理引擎（Niko1221/Strata，MIT）。
	//
	// 三件套形态：控制端（Python，官方 zip 自带私有解释器）+ 引擎（按显卡的
	// cuda12 / cuda13 / sycl / metal 变体）+ 模型（数十 GB）。QuickDock 只托管控制端，
	// 引擎与模型交给 `strata launch` 自己按显卡下载并做签名校验——重复实现一遍选型，
	// 只会在驱动换代时多装一份 1 GB 的错误变体。
	// 单版本语义：一份控制端跑所有模型，装新版即原地覆盖。
	RuntimeStrata Runtime = "strata"
)

// 环境管理分组（侧边栏按职责归类：语言 / 网络服务 / 数据库 / 中间件 / AI / 开发工具）
// 与前端 EnvironmentPage.vue 的 GROUP_ORDER / GROUP_LABEL 保持一致。
// 后端 List() 会把这些值回填到 RuntimeInfo.Group，前端合并时以后端为准，避免两侧分组发散。
const (
	GroupLanguage = "language"
	// GroupNetwork 原 GroupWebServer：含 FTP（文件传输），故不再叫 webserver。
	GroupNetwork  = "network"
	GroupDatabase = "database"
	// GroupMiddleware 原 GroupStorage：容纳 RabbitMQ（消息队列）与 MinIO（对象存储），
	// 它们都不是「缓存」，旧名会名不副实。
	GroupMiddleware = "middleware"
	// GroupAI 本地大模型与工具协议服务。
	GroupAI   = "ai"
	GroupTool = "tool"
)

// Source 一个可切换的下载源
type Source struct {
	ID   string // 唯一标识，如 "npmmirror" / "official" / "custom"
	Name string // 展示名
	// Build 根据版本/平台构造下载地址；该平台不支持时返回空串（如 PHP 仅在 Windows 提供官方包）
	Build func(version, goos, arch string) string
}

type runtimeDef struct {
	display   string   // 展示名，如 "Node.js"
	group     string   // 分组：GroupLanguage / GroupNetwork / GroupDatabase / GroupMiddleware / GroupAI / GroupTool
	versions  []string // 推荐可下载版本清单（拉取失败时的兜底）
	sources   []Source
	versURL   string                     // 上游全量版本列表地址（空=只用推荐列表）
	versParse func(body []byte) []string // 解析版本列表（返回形如 "1.25.0" / "v22.22.2" 的版本号）
	// versHTMLFallbackParse 当 API 失败时的 HTML 解析兜底；fallbackHTMLURL 返回对应 HTML 页面地址
	versHTMLFallbackParse func(body []byte) []string
	// versValidate 可选：对上游版本列表做「真实可下载性」复核（返回 false 表示该版本实际装不了）。
	// 典型场景：python.org/ftp/python/ 下 3.16.0 目录真实存在，但里面只有 3.16.0a1 源码，
	// Windows embed zip 是 404 —— 纯目录解析会把它当最新稳定版，"一键装最新"必失败。
	versValidate func(version string) bool
	// versValidateTopN 只复核头部 N 个版本（0=不复核）。越老的版本越不可能有这种幽灵目录，
	// 全量 HEAD 会把一次版本拉取变成几十次网络往返。
	versValidateTopN int
	// fallbackHTMLURL 上游版本列表的备用地址（主地址不通或被限流时改拉这里），由
	// versHTMLFallbackParse 解析。多数运行时是 GitHub Releases 页面（API 限流兜底），
	// 也可用于同一份列表的镜像站点（如 Go 的 golang.google.cn ↔ go.dev）。
	fallbackHTMLURL string
	// singleVersion 单版本语义：始终安装到固定目录（runtime/<rt>），装新版本即原地覆盖旧版本，
	// 不支持多版本并存。前端据此隐藏版本下拉框、改为「一键装最新 / 一键更新」。
	// 适用：只有一个有意义的版本、或版本间兼容性好到无需并存（git / ollama / gh / frpc）。
	singleVersion bool
}

var (
	regMu    sync.RWMutex
	registry = map[Runtime]runtimeDef{
		RuntimeNode: {display: "Node.js", group: GroupLanguage, versions: []string{"v24.22.1", "v22.23.4", "v26.12.1"}, versURL: "https://nodejs.org/dist/index.json", versParse: parseNodeVersions, sources: []Source{
			{ID: "npmmirror", Name: "npmmirror 镜像", Build: nodeURL("https://registry.npmmirror.com/-/binary/node/{v}/node-{v}-{os}-{arch}.{ext}")},
			{ID: "official", Name: "Node.js 官方", Build: nodeURL("https://nodejs.org/dist/{v}/node-{v}-{os}-{arch}.{ext}")},
		}},
		// Go 的下载源早就有 golang.google.cn 国内镜像，版本列表却一直写死 go.dev/dl，
		// 两边不对称：国内网络下 go.dev 常在 TLS 握手阶段就被拦断，用户每进一次环境页
		// 都要等 30s 超时，再静默退回内置推荐清单。主源改走镜像域名，官方站留作备用
		// （两站 /dl/ 页面结构一致，可复用同一个正则解析器）。
		RuntimeGo: {display: "Go", group: GroupLanguage, versions: []string{"1.27.3", "1.26.10", "1.25.14"}, versURL: "https://golang.google.cn/dl/", versParse: parseGoVersionsFromHTML, versHTMLFallbackParse: parseGoVersionsFromHTML, fallbackHTMLURL: "https://go.dev/dl/", sources: []Source{
			{ID: "official", Name: "Go 官方", Build: goURL("https://go.dev/dl/go{version}.{os}-{arch}.{ext}")},
			{ID: "golangcn", Name: "golang.google.cn (国内)", Build: goURL("https://golang.google.cn/dl/go{version}.{os}-{arch}.{ext}")},
		}},
		RuntimePHP: {display: "PHP", group: GroupLanguage, versions: []string{"8.5.12", "8.4.27", "8.3.36"}, versURL: "https://downloads.php.net/~windows/releases/archives/", versParse: parsePHPWinVersions, sources: []Source{
			{ID: "windowsphpnet-archive-vs17", Name: "windows.php.net (archives VS17)", Build: phpURL("https://downloads.php.net/~windows/releases/archives/php-{version}-Win32-vs17-x64.zip", "https://www.php.net/distributions/php-{version}.tar.gz", "")},
			{ID: "windowsphpnet-archive", Name: "windows.php.net (archives VS16)", Build: phpURL("https://downloads.php.net/~windows/releases/archives/php-{version}-Win32-vs16-x64.zip", "https://www.php.net/distributions/php-{version}.tar.gz", "")},
			{ID: "windowsphpnet", Name: "windows.php.net (releases VS17)", Build: phpURL("https://windows.php.net/downloads/releases/php-{version}-Win32-vs17-x64.zip", "https://www.php.net/distributions/php-{version}.tar.gz", "")},
			{ID: "windowsphpnet-rel", Name: "windows.php.net (releases VS16)", Build: phpURL("https://windows.php.net/downloads/releases/php-{version}-Win32-vs16-x64.zip", "https://www.php.net/distributions/php-{version}.tar.gz", "")},
		}},
		RuntimeRedis: {display: "Redis", group: GroupMiddleware, versions: []string{"8.10.2", "8.10.1", "8.8.3"}, versURL: "https://api.github.com/repos/redis-windows/redis-windows/releases?per_page=100", versParse: parseRedisVersions, versHTMLFallbackParse: parseRedisVersionsHTML, fallbackHTMLURL: "https://github.com/redis-windows/redis-windows/releases", sources: []Source{
			{ID: "rediswindows", Name: "redis-windows/redis-windows (GitHub)", Build: redisURL("https://github.com/redis-windows/redis-windows/releases/download/{version}/Redis-{version}-Windows-x64-msys2.zip", "https://download.redis.io/releases/redis-{version}.tar.gz", "")},
		}},
		RuntimeNginx: {display: "Nginx", group: GroupNetwork, versions: []string{"1.31.7", "1.31.6", "1.31.5"}, versURL: "https://nginx.org/download/", versParse: parseNginxVersions, sources: []Source{
			{ID: "nginxorg", Name: "nginx.org 官方", Build: nginxURL("https://nginx.org/download/nginx-{version}.zip", "https://nginx.org/download/nginx-{version}.tar.gz", "")},
		}},
		// 推荐列表仅在「上游 API + HTML 兜底都失败」时兜底，需定期跟进大版本，
		// 否则网络异常时用户看到的是一两年前的旧版本号（此前一直是 2.45.0/2.44.0/2.43.0）。
		RuntimeGit: {display: "Git", group: GroupTool, singleVersion: true, versions: []string{"2.56.0", "2.55.0", "2.54.0"}, versURL: "https://api.github.com/repos/git-for-windows/git/releases?per_page=100", versParse: parseGitVersions, versHTMLFallbackParse: parseGitVersionsHTML, fallbackHTMLURL: "https://github.com/git-for-windows/git/releases", sources: []Source{
			{ID: "gfw", Name: "git-for-windows (GitHub)", Build: gitURL("https://github.com/git-for-windows/git/releases/download/v{version}.windows.1/MinGit-{version}-64-bit.zip", "https://github.com/git/git/archive/refs/tags/v{version}.tar.gz", "")},
			// 国内网络直连 github.com 常被拦（多为连接级失败，切换代价小），
			// 故补两个镜像兜底：npmmirror 二进制镜像（CDN 最快）与 gh-proxy（全量转发，版本覆盖最全）。
			{ID: "npmmirror", Name: "npmmirror 镜像 (国内)", Build: gitURL("https://registry.npmmirror.com/-/binary/git-for-windows/v{version}.windows.1/MinGit-{version}-64-bit.zip", "", "")},
			{ID: "ghproxy", Name: "GitHub 加速 (gh-proxy.com)", Build: gitURL("https://gh-proxy.com/https://github.com/git-for-windows/git/releases/download/v{version}.windows.1/MinGit-{version}-64-bit.zip", "", "")},
		}},
		RuntimeCaddy: {display: "Caddy", group: GroupNetwork, versions: []string{"2.11.7", "2.11.6", "2.11.4"}, versURL: "https://api.github.com/repos/caddyserver/caddy/releases?per_page=100", versParse: parseCaddyVersions, versHTMLFallbackParse: parseCaddyVersionsHTML, fallbackHTMLURL: "https://github.com/caddyserver/caddy/releases", sources: []Source{
			{ID: "caddyserver", Name: "caddyserver/caddy (GitHub)", Build: caddyURL("https://github.com/caddyserver/caddy/releases/download/v{version}/caddy_{version}_windows_amd64.zip", "https://github.com/caddyserver/caddy/releases/download/v{version}/caddy_{version}_darwin_{arch}.tar.gz", "")},
		}},
		RuntimeComposer: {display: "Composer", group: GroupTool, versions: []string{"2.10.3", "2.9.8", "2.8.12"}, versURL: "https://getcomposer.org/versions", versParse: parseComposerVersions, sources: []Source{
			{ID: "getcomposer", Name: "getcomposer.org 官方", Build: composerURL("https://getcomposer.org/download/{version}/composer.phar")},
		}},
		// ⚠️ gyan.dev 2026-10 再次改版：版本化 zip 全部下架——/builds/packages/ 下只剩
		// .7z 格式的 git 快照（extract.go 只认 zip/tar.gz，用不了），/ffmpeg/builds/ 只剩
		// 无版本的 ffmpeg-release-essentials.zip（303 跳当前版本）。好在作者把每个正式版同步
		// 发到了 GitHub（GyanD/codexffmpeg），tag 即版本号、资产名仍为
		// ffmpeg-{ver}-essentials_build.zip（实测 9.0.2 可下载），故下载改走 GitHub，
		// 国内网络可用「镜像加速」把 GitHub 地址自动改写成 gh-proxy。
		// 版本列表取 GitHub Releases，需过滤掉 2026-10-19-git-xxx 这类 git 快照 tag。
		RuntimeFFmpeg: {display: "FFmpeg", group: GroupTool, versions: []string{"9.0.2", "9.0.1", "9.0"}, versURL: "https://api.github.com/repos/GyanD/codexffmpeg/releases?per_page=100", versParse: parseFFmpegVersions, versHTMLFallbackParse: parseFFmpegVersionsHTML, fallbackHTMLURL: "https://github.com/GyanD/codexffmpeg/releases", sources: []Source{
			{ID: "gyandev-gh", Name: "GyanD/codexffmpeg (GitHub)", Build: ffmpegURL("https://github.com/GyanD/codexffmpeg/releases/download/{version}/ffmpeg-{version}-essentials_build.zip", "https://github.com/eugeneware/ffmpeg-static/releases/download/b{version}/ffmpeg-{version}-darwin-{arch}", "x64")},
		}},
		// ⚠️ python.org/ftp/python/ 会出现「幽灵目录」：3.16.0/ 真实存在，但里面只有
		// 3.16.0a1 源码包，Windows embed zip 是 404。纯目录解析会把预发布目录当稳定版，
		// 「一键装最新」必然失败。故对上游列表头部几个版本额外校验 embed zip 是否可下载
		// （versValidate），剔掉不可下载的之后，最新稳定版自然回落到 3.15.0。
		RuntimePython: {display: "Python", group: GroupLanguage, versions: []string{"3.15.1", "3.14.9", "3.13.16"}, versURL: "https://www.python.org/ftp/python/", versParse: parsePythonVersions, versValidate: pythonEmbedZipOK, versValidateTopN: 4, sources: []Source{
			{ID: "pythonorg", Name: "python.org 官方", Build: pythonURL("https://www.python.org/ftp/python/{version}/python-{version}-embed-amd64.zip", "https://github.com/indygreg/python-build-standalone/releases/download/20240828/cpython-{version}-20240828-{arch}-apple-darwin-install_only.tar.gz", "x86")},
		}},
		// ⚠️ Apache Lounge 文件名含构建日期且 VS 版本会升级（httpd-2.4.66-251206-Win64-VS17.zip / httpd-2.4.68-260827-Win64-VS18.zip），
		// 构建日期无法由版本号推导，静态模板必然 404（且返回 HTTP 200 的 HTML 错误页，伪装成有效下载）。
		// URL 与版本列表均由 apacheFetchIndex 抓取官方目录页动态解析（VS17/VS18 两页，正则大小写不敏感），
		// 见下方 apacheURL / apacheVersParse。实测（2026-10）2.4.66 在 VS17、2.4.69 在 VS18，
		// 2.4.68 已从两个目录页同时下架——旧推荐清单里的 2.4.68 会解析为空 URL。
		RuntimeApache: {display: "Apache", group: GroupNetwork, versions: []string{"2.4.69", "2.4.66"}, versURL: apacheLoungeBase + "/download/VS17/", versParse: apacheVersParse, sources: []Source{
			{ID: "apachelounge", Name: "Apache Lounge (官方)", Build: apacheURL("https://archive.apache.org/dist/httpd/httpd-{version}.tar.gz")},
		}},
		// Memcached：nono303 已停止发布 GitHub Releases，改用 adamyg/memcached-win32（含
		// package-vc2022-x64.zip，内部可执行文件为 memcached_service.exe，需 -d run 以控制台模式运行）。
		RuntimeMemcached: {display: "Memcached", group: GroupMiddleware, versions: []string{"1.6.34.11"}, versURL: "https://api.github.com/repos/adamyg/memcached-win32/releases?per_page=100", versParse: parseGitVersions, sources: []Source{
			{ID: "adamyg", Name: "adamyg/memcached-win32 (GitHub)", Build: memcachedURL("https://github.com/adamyg/memcached-win32/releases/download/{version}/package-vc2022-x64.zip", "https://github.com/memcached/memcached/archive/refs/tags/{version}.tar.gz", "")},
		}},
		// ⚠️ 推荐清单只收「archive 上确有 winx64-packages 包」的版本：上游最新版 13.2.0
		// 的 winx64-packages 目录是空的（13.1.2/12.3.0 同样没有 Windows 包），
		// 直接按「最新版本号」写进去会 404。实测可下载：13.1.1 / 12.2.2 / 11.8.6。
		RuntimeMariaDB: {display: "MariaDB", group: GroupDatabase, versions: []string{"13.1.1", "12.2.2", "11.8.6"}, sources: []Source{
			{ID: "mariadborg", Name: "archive.mariadb.org 官方", Build: mariadbURL("https://archive.mariadb.org/mariadb-{version}/winx64-packages/mariadb-{version}-winx64.zip", "https://archive.mariadb.org/mariadb-{version}/macosx-x86_64/mariadb-{version}-macos-x86_64.tar.gz", "")},
		}},
		RuntimeMySQL: {display: "MySQL", group: GroupDatabase, versions: []string{"8.4.11", "9.7.0", "8.0.44"}, sources: []Source{
			// downloads.mysql.com/archives/get/p/23/file/... 是归档页下载中转，直接拉会被 403（需 cookie）。
			// 改用 CDN 直链 cdn.mysql.com/archives/mysql-{mm}/，8.x/5.7 均 200（已验证）。
			{ID: "mysqlarchive", Name: "MySQL 官方归档", Build: mysqlURL("https://cdn.mysql.com/archives/mysql-{mm}/mysql-{version}-winx64.zip", "https://cdn.mysql.com/Downloads/MySQL-{mm}/mysql-{version}-macos13-{arch}.tgz", "x86")},
		}},
		RuntimePostgreSQL: {display: "PostgreSQL", group: GroupDatabase, versions: []string{"18.4", "17.8", "16.10"}, sources: []Source{
			// EDB 二进制包文件名含 build 号（固定 -1），缺则 404。
			{ID: "edb", Name: "EnterpriseDB 二进制包", Build: postgresURL("https://get.enterprisedb.com/postgresql/postgresql-{version}-1-windows-x64-binaries.zip", "https://ftp.postgresql.org/pub/source/v{version}/postgresql-{version}.tar.gz", "")},
		}},
		// ⚠️ mongodb/mongo 的 GitHub Releases API 已不再返回二进制发布（实测返回空数组 []），
		// 用它做版本列表源会永远兜底到硬编码清单。改用官方 downloads.mongodb.org/current.json
		// （约 465KB，列出各维护线当前版本：9.0.4 / 8.3.13 / 8.0.34 / 7.0.45 …）。
		// 下载地址仍只有 fastdl.mongodb.org 一处（国内直连常失败），
		// 国内用户可在「自定义源」里粘贴可达镜像兜底。
		RuntimeMongoDB: {display: "MongoDB", group: GroupDatabase, versions: []string{"9.0.4", "8.3.13", "8.0.34"}, versURL: "https://downloads.mongodb.org/current.json", versParse: parseMongoCurrentVersions, sources: []Source{
			{ID: "mongodb", Name: "fastdl.mongodb.org 官方", Build: mongoURL("https://fastdl.mongodb.org/windows/mongodb-windows-x86_64-{version}.zip", "https://fastdl.mongodb.org/osx/mongodb-macos-{arch}-{version}.tgz", "x86")},
		}},
		// Mailpit：本地 SMTP + Web 收件箱（SMTP 1025 / Web UI 8025）。GitHub releases 单文件 zip。
		RuntimeMailpit: {display: "Mailpit", group: GroupTool, versions: []string{"1.31.6", "1.31.5", "1.31.4"}, versURL: "https://api.github.com/repos/axllent/mailpit/releases?per_page=100", versParse: parseMailpitVersions, sources: []Source{
			{ID: "mailpit", Name: "axllent/mailpit (GitHub)", Build: mailpitURL("https://github.com/axllent/mailpit/releases/download/v{version}/mailpit-windows-amd64.zip", "https://github.com/axllent/mailpit/releases/download/v{version}/mailpit-darwin-{arch}.zip", "")},
		}},
		// MinIO：S3 兼容对象存储（API 9000 / Console 9001）。滚动发布（RELEASE 日期版本），单文件 minio.exe。
		// ⚠️ dl.min.io 已全站下线（2026-10 实测 windows/linux/archive 全部 HTTP 410 Gone）；
		// 且官方自 2025-09 起不再往 GitHub Releases 发 Windows 资产——最后一个带
		// minio.windows-amd64.<tag>.exe 的正式版是 RELEASE.2025-09-07T16-13-09Z。
		// 故版本列表改走 GitHub Releases（保留完整 RELEASE 日期 tag），下载用 GitHub 资产，
		// 国内可开「镜像加速」把地址自动改写为 gh-proxy。
		RuntimeMinIO: {display: "MinIO", group: GroupMiddleware, versions: []string{"RELEASE.2025-09-07T16-13-09Z", "RELEASE.2025-07-23T15-54-02Z", "RELEASE.2025-07-18T21-56-31Z"}, versURL: "https://api.github.com/repos/minio/minio/releases?per_page=100", versParse: parseMinioVersions, versHTMLFallbackParse: parseMinioVersionsHTML, fallbackHTMLURL: "https://github.com/minio/minio/releases", sources: []Source{
			{ID: "minio", Name: "minio/minio (GitHub)", Build: minioURL("https://github.com/minio/minio/releases/download/{version}/minio.windows-amd64.{version}.exe", "", "")},
		}},
		// frpc：frp 内网穿透客户端（fatedier/frp）。本地以 `frpc -c frpc.toml` 运行，
		// 连接远端 frps 服务器；本身无固定监听端口（出站连接），运行状态按子进程存活判定
		// （svcMgr），已接入 ServiceController 启停 + ConfigProvider 编辑 + LogProvider 日志。
		RuntimeFrpc: {display: "frpc", group: GroupTool, singleVersion: true, versions: []string{"0.71.1", "0.71.0", "0.70.1"}, versURL: "https://api.github.com/repos/fatedier/frp/releases?per_page=100", versParse: parseFrpcVersions, versHTMLFallbackParse: parseFrpcVersionsHTML, fallbackHTMLURL: "https://github.com/fatedier/frp/releases", sources: []Source{
			{ID: "fatedier", Name: "fatedier/frp (GitHub)", Build: frpcURL("https://github.com/fatedier/frp/releases/download/v{version}/frp_{version}_windows_amd64.zip", "https://github.com/fatedier/frp/releases/download/v{version}/frp_{version}_darwin_{arch}.tar.gz", "")},
		}},
		// FTP：轻量开源控制台 FTP 服务器（FTPDMIN，Matthias Wandel，public domain）。
		// 单文件 ftpdmin.exe（~65KB），无安装、无配置文件、匿名登录（设计如此），适合临时文件传输。
		// 作为服务型运行时：端口 21、支持 -p 指定端口、-g 只读、位置参数指定根目录（即本版本 data 目录）。
		// 下载源为作者个人站点（单文件 exe，非 zip），Install 直下 exe 到 ExeFor 不调用 Extract。
		RuntimeFTP: {display: "FTP", group: GroupNetwork, versions: []string{"0.96"}, sources: []Source{
			{ID: "ftpdmin", Name: "FTPDMIN (Sentex)", Build: ftpURL("https://www.sentex.net/~mwandel/ftpdmin/ftpdmin.exe", "", "")},
		}},
		// GitHub CLI (gh)：官方命令行工具，单文件 zip 内 gh.exe。无服务、无配置、无导入（DetectArgs 返回空 → 不可导入系统 exe）。
		RuntimeGh: {display: "GitHub CLI", group: GroupTool, singleVersion: true, versions: []string{"2.102.1", "2.102.0", "2.101.0"}, versURL: "https://api.github.com/repos/cli/cli/releases?per_page=100", versParse: parseGhVersions, fallbackHTMLURL: "https://github.com/cli/cli/releases", sources: []Source{
			{ID: "cli", Name: "cli/cli (GitHub)", Build: ghURL("https://github.com/cli/cli/releases/download/v{version}/gh_{version}_windows_amd64.zip", "https://github.com/cli/cli/releases/download/v{version}/gh_{version}_macOS_{arch}.zip", "x86")},
		}},
		// Bun：新兴 JS/TS 运行时（oven-sh/bun）。多版本并存，bun-windows-x64.zip 内含 bun.exe。无服务。
		RuntimeBun: {display: "Bun", group: GroupLanguage, versions: []string{"1.4.3", "1.4.2", "1.4.1"}, versURL: "https://api.github.com/repos/oven-sh/bun/releases?per_page=100", versParse: parseBunVersions, fallbackHTMLURL: "https://github.com/oven-sh/bun/releases", sources: []Source{
			{ID: "oven", Name: "oven-sh/bun (GitHub)", Build: bunURL("https://github.com/oven-sh/bun/releases/download/bun-v{version}/bun-windows-x64.zip", "https://github.com/oven-sh/bun/releases/download/bun-v{version}/bun-darwin-{arch}.zip", "x64")},
		}},
		// Traefik：Go 编写的边缘路由器，单文件 traefik.exe。服务型（serve），支持配置校验（validate --configFile）。
		RuntimeTraefik: {display: "Traefik", group: GroupNetwork, versions: []string{"3.7.16", "3.7.15", "3.7.14"}, versURL: "https://api.github.com/repos/traefik/traefik/releases?per_page=100", versParse: parseTraefikVersions, fallbackHTMLURL: "https://github.com/traefik/traefik/releases", sources: []Source{
			{ID: "traefik", Name: "traefik/traefik (GitHub)", Build: traefikURL("https://github.com/traefik/traefik/releases/download/v{version}/traefik_v{version}_windows_amd64.zip", "https://github.com/traefik/traefik/releases/download/v{version}/traefik_v{version}_darwin_{arch}.tar.gz", "")},
		}},
		// mkcert：本地 HTTPS 自签名证书工具（FiloSottile/mkcert），单文件 exe（非 zip）。无服务、无配置。
		RuntimeMkcert: {display: "mkcert", group: GroupTool, versions: []string{"1.4.4", "1.4.3"}, versURL: "https://api.github.com/repos/FiloSottile/mkcert/releases?per_page=100", versParse: parseMkcertVersions, fallbackHTMLURL: "https://github.com/FiloSottile/mkcert/releases", sources: []Source{
			{ID: "mkcert", Name: "FiloSottile/mkcert (GitHub)", Build: mkcertURL("https://github.com/FiloSottile/mkcert/releases/download/v{version}/mkcert-v{version}-windows-amd64.exe", "https://github.com/FiloSottile/mkcert/releases/download/v{version}/mkcert-v{version}-darwin-{arch}", "")},
		}},
		// MCP：内置服务，无下载源、无可下载版本（versions/sources 留空）
		RuntimeMCP: {display: "MCP 服务", group: GroupAI},
		// WebDAV：内置文件共享服务端，与 FTP 同组（都是文件传输），无版本/无下载源。
		RuntimeWebDAV: {display: "WebDAV", group: GroupNetwork},
		// Everything：外部文件检索工具，单版本、无下载源；状态四态（未安装/缺 es/已停止/运行中）。
		RuntimeEverything: {display: "Everything", group: GroupTool, singleVersion: true},
		// OCR：内建双引擎识别，无下载源、单版本；模型准备与引擎切换在专属面板里完成。
		RuntimeOCR: {display: "OCR 文字识别", group: GroupTool, singleVersion: true},
		// ASR：内建离线语音转文字，无通用下载源、单版本；运行时与模型准备在专属面板里完成。
		RuntimeASR: {display: "语音转文字", group: GroupTool, singleVersion: true},
		// aria2：下载器引擎，单版本。官方 Windows 便携 zip 仅 2.4 MB，
		// 国内直连 GitHub 不稳，故 gh-proxy 镜像排在官方直连之前（与 git/ollama 同一约定）。
		RuntimeAria2: {display: "aria2", group: GroupTool, singleVersion: true, versions: []string{"1.37.0"}, sources: []Source{
			{ID: "ghproxy", Name: "GitHub 加速 (gh-proxy.com)", Build: aria2URL("https://gh-proxy.com/https://github.com/aria2/aria2/releases/download/release-{version}/aria2-{version}-win-64bit-build1.zip")},
			{ID: "official", Name: "aria2 官方 (GitHub)", Build: aria2URL("https://github.com/aria2/aria2/releases/download/release-{version}/aria2-{version}-win-64bit-build1.zip")},
		}},
		// OpenList：网盘聚合网关（百度/夸克等 → WebDAV + 网页后台）。单版本。
		// 发布资产按平台架构区分（openlist-windows-amd64.zip / openlist-darwin-arm64.tar.gz），
		// 与 GitHub tag 的 "v" 前缀无关，版本号一律不带 v。
		// 国内直连 GitHub 不稳，gh-proxy 排在官方直连之前（与 git/ollama/aria2 同一约定）。
		RuntimeOpenList: {display: "OpenList", group: GroupTool, singleVersion: true, versions: []string{"4.2.9"}, versURL: "https://api.github.com/repos/OpenListTeam/OpenList/releases?per_page=100", versParse: parseOpenListVersions, versHTMLFallbackParse: parseReleasesTagVersionsHTML, fallbackHTMLURL: "https://github.com/OpenListTeam/OpenList/releases", sources: []Source{
			{ID: "ghproxy", Name: "GitHub 加速 (gh-proxy.com)", Build: openlistURL("https://gh-proxy.com/https://github.com/OpenListTeam/OpenList/releases/download/v{version}")},
			{ID: "official", Name: "OpenList 官方 (GitHub)", Build: openlistURL("https://github.com/OpenListTeam/OpenList/releases/download/v{version}")},
		}},
		// Ollama：本地大模型推理服务，体积巨大（1.4 GB/版本，其中 1.36 GB 是 CUDA v12/v13 双轨 dll），
		// 故虽为多版本骨架，实际按「单活跃版本 + 可保留旧版回退」使用。
		// 下载：官方 ollama.com/download 只做 307 跳转到 GitHub Releases（不托管文件），
		// 1.4 GB 资产国内直连不可用，故默认给 gh-proxy 加速源（实测唯一能完整透传的镜像）。
		RuntimeOllama: {display: "Ollama", group: GroupAI, singleVersion: true, versions: []string{"0.40.7", "0.40.6", "0.40.5"}, versURL: "https://api.github.com/repos/ollama/ollama/releases?per_page=100", versParse: parseOllamaVersions, versHTMLFallbackParse: parseReleasesTagVersionsHTML, fallbackHTMLURL: "https://github.com/ollama/ollama/releases", sources: []Source{
			{ID: "ghproxy", Name: "GitHub 加速 (gh-proxy.com)", Build: ollamaURL("https://gh-proxy.com/https://github.com/ollama/ollama/releases/download/v{version}/ollama-windows-amd64.zip")},
			{ID: "official", Name: "Ollama 官方 (ollama.com)", Build: ollamaURL("https://ollama.com/download/ollama-windows-amd64.zip?version={version}")},
		}},
		// Strata：本地推理引擎的控制端（自带私有 Python 的 strata-control-* 包）。
		//
		// 版本号取 control 包版本（如 0.1.78），不取 release tag（v0.2.29）：一个 tag 会连发
		// 多个 control 小版本，用户能装的单位是 control 包。Build 故意返回空串——下载地址
		// 不能预先拼出来：tag 与 control 版本不是同一个号，必须先读发布清单/Releases API
		// 才能确定「哪个版本、在哪个 tag、sha256 是多少」，这段解析在 strata.go 的 Install 里。
		// 引擎（cuda12/cuda13/sycl/metal）与模型不在下载体系内，由 strata launch 自己选。
		RuntimeStrata: {display: "Strata", group: GroupAI, singleVersion: true, versions: []string{"0.1.78"}, versURL: "https://api.github.com/repos/Niko1221/Strata/releases?per_page=100", versParse: parseStrataControlVersions, sources: []Source{
			{ID: "github", Name: "Niko1221/Strata (GitHub Release)", Build: func(string, string, string) string { return "" }},
		}},
		// RabbitMQ：Erlang 消息代理（rabbitmq-server-windows 自带 Erlang 运行时，无需单独安装）。服务型（sbin/rabbitmq-server.bat）。
		RuntimeRabbitMQ: {display: "RabbitMQ", group: GroupMiddleware, versions: []string{"4.4.0", "4.3.7", "4.3.6"}, versURL: "https://api.github.com/repos/rabbitmq/rabbitmq-server/releases?per_page=100", versParse: parseRabbitVersions, fallbackHTMLURL: "https://github.com/rabbitmq/rabbitmq-server/releases", sources: []Source{
			{ID: "rabbitmq", Name: "rabbitmq/rabbitmq-server (GitHub)", Build: rabbitURL("https://github.com/rabbitmq/rabbitmq-server/releases/download/v{version}/rabbitmq-server-windows-{version}.zip", "https://github.com/rabbitmq/rabbitmq-server/releases/download/v{version}/rabbitmq-server-{version}.tar.xz", "")},
		}},
		// Erlang：底层语言运行时，多版本并存（erlang/otp 官方 GitHub 发布的 Windows 便携 zip）。
		// 被 RabbitMQ 安装/启动时复用：RabbitMQ 优先复用本运行时已安装的 Erlang（或系统 ERLANG_HOME/PATH）。
		RuntimeErlang: {display: "Erlang", group: GroupLanguage, versions: []string{"29.1.2", "29.1.1", "29.0.6"}, versURL: "https://api.github.com/repos/erlang/otp/releases?per_page=100", versParse: parseErlangVersions, fallbackHTMLURL: "https://github.com/erlang/otp/releases", sources: []Source{
			{ID: "erlang", Name: "erlang/otp (GitHub)", Build: erlangURL("https://github.com/erlang/otp/releases/download/OTP-{version}/otp_win64_{version}.zip", "https://github.com/erlang/otp/archive/refs/tags/OTP-{version}.tar.gz", "")},
		}},
		// JDK：Adoptium Temurin 官方构建（Eclipse 分发）。版本以 feature 号（8/11/17/21）区分，
		// 下载走 Adoptium「latest binary」重定向 API，按 feature 号直接拿到该系列最新 GA 的 Windows/mac 便携 zip，
		// 无需解析带 build 号（如 +11）的资产文件名。Extract 会剥掉单层顶层目录（jdk-21.0.5+11/），java.exe 落到 <feature>/bin/。
		// JDK 推荐值优先 LTS（Temurin 的 25 / 21 / 17 / 8），而不是 feature release 27：
		// Adoptium 的 available_releases 会把每个半年版都列出来，但对企业/日常开发来说
		// LTS 才是默认选择；8 也保留，老项目仍在用。
		RuntimeJDK: {display: "JDK", group: GroupLanguage, versions: []string{"25", "21", "17", "8"}, versURL: "https://api.adoptium.net/v3/info/available_releases", versParse: parseJDKVersions, sources: []Source{
			{ID: "adoptium", Name: "Adoptium Temurin", Build: jdkURL()},
		}},
	}

	activeMu     sync.RWMutex
	activeSource = map[Runtime]string{} // 用户选定的活跃源（优先尝试）

	// customTemplate 用户自定义源模板，支持 {version}/{v}/{os}/{arch} 占位符。
	// 网络不佳时用户可粘贴自己的镜像地址，作为最后兜底。
	customTemplate = map[Runtime]string{}
)

// ---- 各运行时 URL 构造器 ----

func nodeURL(tmpl string) func(version, goos, arch string) string {
	return func(version, goos, arch string) string {
		if goos != "windows" && goos != "linux" && goos != "darwin" {
			return ""
		}
		os := mapNodeOS(goos)
		a := mapNodeArch(arch)
		ext := "tar.gz"
		if goos == "windows" {
			ext = "zip"
		}
		return strings.NewReplacer(
			"{v}", version, "{os}", os, "{arch}", a, "{ext}", ext,
		).Replace(tmpl)
	}
}

func goURL(tmpl string) func(version, goos, arch string) string {
	return func(version, goos, arch string) string {
		if goos != "windows" && goos != "linux" && goos != "darwin" {
			return ""
		}
		ext := "tar.gz"
		if goos == "windows" {
			ext = "zip"
		}
		return strings.NewReplacer(
			"{version}", version, "{os}", goos, "{arch}", arch, "{ext}", ext,
		).Replace(tmpl)
	}
}

func phpURL(winTmpl, darwinTmpl, style string) func(version, goos, arch string) string {
	return func(version, goos, arch string) string {
		if goos == "windows" {
			return strings.NewReplacer("{version}", version).Replace(winTmpl)
		}
		if goos == "darwin" {
			mm := ""
			return buildDarwin(darwinTmpl, version, arch, style, mm)
		}
		return ""
	}
}

func redisURL(winTmpl, darwinTmpl, style string) func(version, goos, arch string) string {
	return func(version, goos, arch string) string {
		if goos == "windows" {
			return strings.NewReplacer("{version}", version).Replace(winTmpl)
		}
		if goos == "darwin" {
			mm := ""
			return buildDarwin(darwinTmpl, version, arch, style, mm)
		}
		return ""
	}
}

func nginxURL(winTmpl, darwinTmpl, style string) func(version, goos, arch string) string {
	return func(version, goos, arch string) string {
		if goos == "windows" {
			return strings.NewReplacer("{version}", version).Replace(winTmpl)
		}
		if goos == "darwin" {
			mm := ""
			return buildDarwin(darwinTmpl, version, arch, style, mm)
		}
		return ""
	}
}

// aria2URL 构造 aria2 官方 Windows 便携 zip 地址（Release tag 形如 release-1.37.0）。
// 非 Windows 返回空串：macOS/Linux 用系统包管理器自行安装，QuickDock 只做探测与接管。
func aria2URL(winTmpl string) func(version, goos, arch string) string {
	return func(version, goos, arch string) string {
		if goos != "windows" {
			return ""
		}
		return strings.NewReplacer("{version}", version).Replace(winTmpl)
	}
}

// gitURL 构造 git-for-windows 的 MinGit 便携包地址。
// 注意 tag 与资产文件名命名不对称：发布 tag 带补丁号（v2.45.0.windows.1），
// 而资产文件名不含 .windows.N 后缀（MinGit-2.45.0-64-bit.zip）。
// 早期实现把 ".windows.1" 也拼进了文件名，导致下载一律 404，回归用例见 TestGitMinGitURL。
// 另外，改补丁号（.windows.2 等）时文件名会带上补丁号（MinGit-2.56.0.2-64-bit.zip）；
// 由于版本列表解析已剥掉 .windows.N，这里统一按 .windows.1 取包——
// 实测所有稳定版都存在 .windows.1 资产，只是落后一个补丁号。
func gitURL(winTmpl, darwinTmpl, style string) func(version, goos, arch string) string {
	return func(version, goos, arch string) string {
		if goos == "windows" {
			return strings.NewReplacer("{version}", version).Replace(winTmpl)
		}
		if goos == "darwin" {
			mm := ""
			return buildDarwin(darwinTmpl, version, arch, style, mm)
		}
		return ""
	}
}

// caddyURL 构造 caddyserver/caddy 的 Windows 发行 zip 地址（单文件 caddy.exe）。
// Caddy 跨平台均有构建，但本环境管理仅在 Windows 桌面提供，故非 Windows 返回空。
func caddyURL(winTmpl, darwinTmpl, style string) func(version, goos, arch string) string {
	return func(version, goos, arch string) string {
		if goos == "windows" {
			return strings.NewReplacer("{version}", version).Replace(winTmpl)
		}
		if goos == "darwin" {
			mm := ""
			return buildDarwin(darwinTmpl, version, arch, style, mm)
		}
		return ""
	}
}

// ollamaURL 仅提供 Windows 便携 zip。非 Windows 返回空串（该平台不支持下载）：
// macOS 资产 Ollama-darwin.zip 解出来是 .app bundle（exe 在 Ollama.app/Contents/MacOS/），
// Linux 资产 ollama-linux-amd64.tar.zst 需要 zstd 解压而 extract.go 目前只认 zip/tar.gz。
// 两者路径与解压链路都要单独适配，故一期只做 Windows（同 MongoRuntime 只给 windows/darwin 的先例）。
func ollamaURL(winTmpl string) func(version, goos, arch string) string {
	return func(version, goos, arch string) string {
		if goos != "windows" {
			return ""
		}
		return strings.NewReplacer("{version}", version).Replace(winTmpl)
	}
}

// openlistURL 构造 OpenList 发布资产地址。base 是「/releases/download/v{version}」前缀，
// 文件名按平台拼：windows 是 zip、darwin/linux 是 tar.gz，架构与 GOARCH 同名。
// extract.go 只认 zip/tar.gz，官方两种包正好都覆盖。
func openlistURL(base string) func(version, goos, arch string) string {
	return func(version, goos, arch string) string {
		switch arch {
		case "amd64", "arm64":
			// 官方资产名与 GOARCH 一致，无需映射
		default:
			return "" // 其它架构没有对应资产，交给下一个源
		}
		prefix := strings.NewReplacer("{version}", version).Replace(base)
		switch goos {
		case "windows":
			return prefix + "/openlist-windows-" + arch + ".zip"
		case "darwin", "linux":
			return prefix + "/openlist-" + goos + "-" + arch + ".tar.gz"
		default:
			return ""
		}
	}
}

// composerURL 构造 composer.phar 地址（跨平台单文件，依赖 PHP 运行）。
func composerURL(tmpl string) func(version, goos, arch string) string {
	return func(version, goos, arch string) string {
		return strings.NewReplacer("{version}", version).Replace(tmpl)
	}
}

// ffmpegURL / pythonURL / apacheURL / memcachedURL / mariadbURL / postgresURL / mongoURL
// 均为 Windows 桌面发行包（便携 zip），非 Windows 返回空。
func ffmpegURL(winTmpl, darwinTmpl, style string) func(version, goos, arch string) string {
	return func(version, goos, arch string) string {
		if goos == "windows" {
			return strings.NewReplacer("{version}", version).Replace(winTmpl)
		}
		if goos == "darwin" {
			mm := ""
			return buildDarwin(darwinTmpl, version, arch, style, mm)
		}
		return ""
	}
}

func pythonURL(winTmpl, darwinTmpl, style string) func(version, goos, arch string) string {
	return func(version, goos, arch string) string {
		if goos == "windows" {
			return strings.NewReplacer("{version}", version).Replace(winTmpl)
		}
		if goos == "darwin" {
			mm := ""
			return buildDarwin(darwinTmpl, version, arch, style, mm)
		}
		return ""
	}
}

// ---- Apache Lounge 动态索引 ----
//
// Apache Lounge 的下载文件名含构建日期，且 VS 运行时版本会升级：
//
//	/download/VS17/binaries/httpd-2.4.66-251206-Win64-VS17.zip
//	/download/VS18/binaries/httpd-2.4.68-260827-Win64-VS18.zip
//	                                     ^^^^^^ 构建日期，不可由版本号推导
//
// 因此无法再用 "版本 → URL" 的静态模板拼装。更糟的是该站对不存在的路径返回
// HTTP 200 + text/html 的 404 页面，下载器会以为成功、把 HTML 存成 .zip，
// 最终在解压阶段才报 "zip: not a valid zip file"，掩盖了真实原因。
// 改为抓取官方目录页，正则提取 Win64 包真实链接，建立 version → URL 映射。

const apacheLoungeBase = "https://www.apachelounge.com"

// apacheDirPages 需要扫描的下载目录页。VS18 在前，靠前的 VS 版本通常更新。
var apacheDirPages = []string{"/download/VS18/", "/download/VS17/"}

// apacheLinkRe 提取 Win64 包的链接与版本号；win32 包与 .zip.asc/.zip.txt 校验文件均不匹配。
var apacheLinkRe = regexp.MustCompile(`(?i)href="(/download/vs\d+/binaries/httpd-(\d+\.\d+\.\d+)-\d+-win64-vs\d+\.zip)"`)

var (
	apacheIdxMu   sync.Mutex
	apacheIdx     = map[string]string{} // version → 绝对下载 URL
	apacheIdxTime time.Time
	apacheIdxTTL  = 1 * time.Hour
)

// apacheFetchIndex 抓取目录页构建 version → URL 映射（带 TTL 缓存）。
// force=true 时忽略缓存强制刷新。全部页面拉取失败时返回上一次的成功结果兜底（可能为空）。
func apacheFetchIndex(force bool) map[string]string {
	apacheIdxMu.Lock()
	defer apacheIdxMu.Unlock()
	if !force && len(apacheIdx) > 0 && time.Since(apacheIdxTime) < apacheIdxTTL {
		return copyApacheIdx(apacheIdx)
	}
	merged := map[string]string{}
	for _, page := range apacheDirPages {
		body, err := fetchURL(apacheLoungeBase + page)
		if err != nil {
			logger.W("[env][source] apache 目录页拉取失败 %s: %v", page, err)
			continue
		}
		for _, m := range apacheLinkRe.FindAllStringSubmatch(string(body), -1) {
			if len(m) < 3 {
				continue
			}
			merged[m[2]] = apacheLoungeBase + m[1]
		}
	}
	if len(merged) == 0 {
		logger.W("[env][source] apache 目录页未解析到任何 Win64 包")
		return copyApacheIdx(apacheIdx) // 保留旧结果兜底
	}
	apacheIdx = merged
	apacheIdxTime = time.Now()
	logger.I("[env][source] apache 索引已更新 versions=%d", len(merged))
	return copyApacheIdx(merged)
}

func copyApacheIdx(in map[string]string) map[string]string {
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

// apacheVersParse 返回 Apache Lounge 上可下载的 httpd 版本列表。
// 版本来自目录索引而非入参 body（需同时扫描 VS17/VS18 两个目录页）。
func apacheVersParse(body []byte) []string {
	idx := apacheFetchIndex(false)
	vs := make([]string, 0, len(idx))
	for v := range idx {
		vs = append(vs, v)
	}
	return vs
}

// apacheURL 返回按版本解析真实下载地址的函数（Windows 专用）。
// 索引未命中时强制刷新一次再试；仍无结果返回空串（交给上层报"无可用下载源"，
// 好过拼一个必然 404 的 URL 把 HTML 存成 zip）。
func apacheURL(darwinTmpl string) func(version, goos, arch string) string {
	return func(version, goos, arch string) string {
		if goos == "windows" {
			if u, ok := apacheFetchIndex(false)[version]; ok && u != "" {
				return u
			}
			if u, ok := apacheFetchIndex(true)[version]; ok && u != "" {
				return u
			}
			logger.W("[env][source] apache 索引中无版本 %s（可用: %d 个）", version, len(apacheIdx))
			return ""
		}
		if goos == "darwin" {
			// mac 无 Apache Lounge 便携包；darwin 模板为源码包，需自行编译（或改用 Homebrew）。
			return darwinTmpl
		}
		return ""
	}
}

func memcachedURL(winTmpl, darwinTmpl, style string) func(version, goos, arch string) string {
	return func(version, goos, arch string) string {
		if goos == "windows" {
			return strings.NewReplacer("{version}", version).Replace(winTmpl)
		}
		if goos == "darwin" {
			mm := ""
			return buildDarwin(darwinTmpl, version, arch, style, mm)
		}
		return ""
	}
}

func mariadbURL(winTmpl, darwinTmpl, style string) func(version, goos, arch string) string {
	return func(version, goos, arch string) string {
		if goos == "windows" {
			return strings.NewReplacer("{version}", version).Replace(winTmpl)
		}
		if goos == "darwin" {
			mm := ""
			return buildDarwin(darwinTmpl, version, arch, style, mm)
		}
		return ""
	}
}

// mysqlURL 构造 MySQL 官方 CDN 地址：下载目录按 主.次 版本（{mm}）划分，
// 例如 8.4.3 → https://cdn.mysql.com/Downloads/MySQL-8.4/mysql-8.4.3-winx64.zip
func mysqlURL(winTmpl, darwinTmpl, style string) func(version, goos, arch string) string {
	return func(version, goos, arch string) string {
		if goos == "windows" {
			mm := version
			if i := strings.LastIndexByte(version, '.'); i > 0 {
				mm = version[:i]
			}
			return strings.NewReplacer("{version}", version, "{mm}", mm).Replace(winTmpl)
		}
		if goos == "darwin" {
			mm := version
			if i := strings.LastIndexByte(version, '.'); i > 0 {
				mm = version[:i]
			}
			return buildDarwin(darwinTmpl, version, arch, style, mm)
		}
		return ""
	}
}

func postgresURL(winTmpl, darwinTmpl, style string) func(version, goos, arch string) string {
	return func(version, goos, arch string) string {
		if goos == "windows" {
			return strings.NewReplacer("{version}", version).Replace(winTmpl)
		}
		if goos == "darwin" {
			// mac 无官方便携二进制包（EDB 仅发 .dmg 安装器）；darwin 模板为源码包，需自行编译（或改用 Homebrew）。
			mm := ""
			return buildDarwin(darwinTmpl, version, arch, style, mm)
		}
		return ""
	}
}

func mongoURL(winTmpl, darwinTmpl, style string) func(version, goos, arch string) string {
	return func(version, goos, arch string) string {
		if goos == "windows" {
			return strings.NewReplacer("{version}", version).Replace(winTmpl)
		}
		if goos == "darwin" {
			mm := ""
			return buildDarwin(darwinTmpl, version, arch, style, mm)
		}
		return ""
	}
}

// minioURL 构造 MinIO 官方地址。MinIO 为单文件 exe（无版本路径），模板忽略 {version}。
func minioURL(winTmpl, darwinTmpl, style string) func(version, goos, arch string) string {
	return func(version, goos, arch string) string {
		if goos == "windows" {
			return strings.NewReplacer("{version}", version).Replace(winTmpl)
		}
		if goos == "darwin" {
			mm := ""
			return buildDarwin(darwinTmpl, version, arch, style, mm)
		}
		return ""
	}
}

// frpcURL 构造 fatedier/frp 的 Windows 发行 zip 地址（含 frpc.exe / frps.exe / frpc.toml 等）。
func frpcURL(winTmpl, darwinTmpl, style string) func(version, goos, arch string) string {
	return func(version, goos, arch string) string {
		if goos == "windows" {
			return strings.NewReplacer("{version}", version).Replace(winTmpl)
		}
		if goos == "darwin" {
			mm := ""
			return buildDarwin(darwinTmpl, version, arch, style, mm)
		}
		return ""
	}
}

// ftpURL 构造 FTPDMIN 的下载地址。FTPDMIN 为单文件 exe（无版本路径），模板忽略 {version}；
// 仅 Windows 提供（GUI 桌面发行）。非 Windows 返回空。
func ftpURL(winTmpl, darwinTmpl, style string) func(version, goos, arch string) string {
	return func(version, goos, arch string) string {
		if goos == "windows" {
			return strings.NewReplacer("{version}", version).Replace(winTmpl)
		}
		if goos == "darwin" {
			mm := ""
			return buildDarwin(darwinTmpl, version, arch, style, mm)
		}
		return ""
	}
}

// ghURL / bunURL / traefikURL / mkcertURL / rabbitURL 均为 Windows 桌面发行包（便携 zip 或单 exe），非 Windows 返回空。
func ghURL(winTmpl, darwinTmpl, style string) func(version, goos, arch string) string {
	return func(version, goos, arch string) string {
		if goos == "windows" {
			return strings.NewReplacer("{version}", version).Replace(winTmpl)
		}
		if goos == "darwin" {
			mm := ""
			return buildDarwin(darwinTmpl, version, arch, style, mm)
		}
		return ""
	}
}
func bunURL(winTmpl, darwinTmpl, style string) func(version, goos, arch string) string {
	return func(version, goos, arch string) string {
		if goos == "windows" {
			return strings.NewReplacer("{version}", version).Replace(winTmpl)
		}
		if goos == "darwin" {
			mm := ""
			return buildDarwin(darwinTmpl, version, arch, style, mm)
		}
		return ""
	}
}
func traefikURL(winTmpl, darwinTmpl, style string) func(version, goos, arch string) string {
	return func(version, goos, arch string) string {
		if goos == "windows" {
			return strings.NewReplacer("{version}", version).Replace(winTmpl)
		}
		if goos == "darwin" {
			mm := ""
			return buildDarwin(darwinTmpl, version, arch, style, mm)
		}
		return ""
	}
}
func mkcertURL(winTmpl, darwinTmpl, style string) func(version, goos, arch string) string {
	return func(version, goos, arch string) string {
		if goos == "windows" {
			return strings.NewReplacer("{version}", version).Replace(winTmpl)
		}
		if goos == "darwin" {
			mm := ""
			return buildDarwin(darwinTmpl, version, arch, style, mm)
		}
		return ""
	}
}
func rabbitURL(winTmpl, darwinTmpl, style string) func(version, goos, arch string) string {
	return func(version, goos, arch string) string {
		if goos == "windows" {
			return strings.NewReplacer("{version}", version).Replace(winTmpl)
		}
		if goos == "darwin" {
			mm := ""
			return buildDarwin(darwinTmpl, version, arch, style, mm)
		}
		return ""
	}
}

// erlangURL 构造 Erlang/OTP 官方 Windows 便携 zip 地址（otp_win64_X.Y.Z.zip），仅 Windows。
func erlangURL(winTmpl, darwinTmpl, style string) func(version, goos, arch string) string {
	return func(version, goos, arch string) string {
		if goos == "windows" {
			return strings.NewReplacer("{version}", version).Replace(winTmpl)
		}
		if goos == "darwin" {
			mm := ""
			return buildDarwin(darwinTmpl, version, arch, style, mm)
		}
		return ""
	}
}

// jdkURL 构造 Adoptium Temurin 的下载地址：走「latest binary」重定向 API，
// 按 feature 号（8/11/17/21）直接拿到该系列最新 GA 的便携 zip（Windows/mac），
// 避免解析带 build 号（如 +11）的 GitHub 资产文件名。该端点返回 302 跳转到真实 zip，
// Download 默认跟随重定向。非 Windows/mac 返回空串（本环境管理仅在桌面端提供）。
func jdkURL() func(version, goos, arch string) string {
	return func(version, goos, arch string) string {
		if goos == "windows" {
			return fmt.Sprintf("https://api.adoptium.net/v3/binary/latest/%s/ga/windows/x64/jdk/hotspot/normal/eclipse", version)
		}
		if goos == "darwin" {
			a := "x64"
			if arch == "arm64" {
				a = "aarch64"
			}
			return fmt.Sprintf("https://api.adoptium.net/v3/binary/latest/%s/ga/mac/%s/jdk/hotspot/normal/eclipse", version, a)
		}
		return ""
	}
}

func mapNodeOS(goos string) string {
	switch goos {
	case "windows":
		return "win"
	case "linux":
		return "linux"
	case "darwin":
		return "darwin"
	}
	return goos
}

func mapNodeArch(arch string) string {
	if arch == "amd64" {
		return "x64"
	}
	return arch // arm64
}

func darwinArch(arch, style string) string {
	switch style {
	case "x86":
		if arch == "amd64" {
			return "x86_64"
		}
		return "arm64"
	case "x64":
		if arch == "amd64" {
			return "x64"
		}
		return "arm64"
	default:
		if arch == "amd64" {
			return "amd64"
		}
		return "arm64"
	}
}

// buildDarwin 按 mac 占位符构造下载地址；模板不含某占位符时该项为 no-op（替换为空串）。
func buildDarwin(tmpl, version, arch, style, mm string) string {
	return strings.NewReplacer(
		"{version}", version, "{arch}", darwinArch(arch, style), "{mm}", mm,
	).Replace(tmpl)
}

func mailpitURL(winTmpl, darwinTmpl, style string) func(version, goos, arch string) string {
	return func(version, goos, arch string) string {
		if goos == "windows" {
			return strings.NewReplacer("{version}", version).Replace(winTmpl)
		}
		if goos == "darwin" {
			return buildDarwin(darwinTmpl, version, arch, style, "")
		}
		return ""
	}
}

func buildCustom(tmpl, version, goos, arch string) string {
	return strings.NewReplacer(
		"{version}", version, "{v}", version,
		"{os}", goos, "{arch}", arch,
	).Replace(tmpl)
}

// CandidateURLs 返回某运行时某版本的候选下载地址（有序）：活跃源优先，其余源兜底，自定义源最后。
// sourceID/custom 为可选覆盖（前端在发起安装时一并传入，先切源再下载）。
func CandidateURLs(rt Runtime, version string) []string {
	def := registry[rt]
	goos := runtime.GOOS
	arch := runtime.GOARCH

	var urls []string
	add := func(s Source) {
		if u := s.Build(version, goos, arch); u != "" {
			urls = append(urls, u)
		}
	}

	activeMu.RLock()
	active := activeSource[rt]
	activeMu.RUnlock()

	if active != "" {
		for _, s := range def.sources {
			if s.ID == active {
				add(s)
				break
			}
		}
	}
	for _, s := range def.sources {
		if s.ID == active {
			continue
		}
		add(s)
	}

	regMu.RLock()
	tmpl := customTemplate[rt]
	regMu.RUnlock()
	if tmpl != "" {
		if u := buildCustom(tmpl, version, goos, arch); u != "" {
			urls = append(urls, u)
		}
	}

	// GitHub 下载加速：把 github.com 地址的 gh-proxy 版本插到最前面。
	// 国内直连 Release 资产常是连接级失败（不是 4xx，重试也救不回来），
	// 所以不是「兜底追加」而是「优先尝试」。
	if GitHubAccelerateEnabled() {
		accel := make([]string, 0, len(urls))
		for _, u := range urls {
			if p := ghProxyURL(u); p != "" {
				accel = append(accel, p)
			}
		}
		if len(accel) > 0 {
			urls = append(accel, urls...)
		}
	}
	return dedupeStrings(urls)
}

// dedupeStrings 去重并保持首次出现顺序（gh-proxy 改写可能与已有镜像源重复）。
func dedupeStrings(in []string) []string {
	seen := make(map[string]bool, len(in))
	out := in[:0]
	for _, s := range in {
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	return out
}

// ListSources 列出某运行时所有可用下载源（含自定义源），供前端渲染切换下拉框。
func ListSources(rt Runtime) []Source {
	def := registry[rt]
	out := append([]Source{}, def.sources...)
	regMu.RLock()
	tmpl := customTemplate[rt]
	regMu.RUnlock()
	if tmpl != "" {
		out = append(out, Source{
			ID:   "custom",
			Name: "自定义源",
			Build: func(v, o, a string) string {
				return buildCustom(tmpl, v, o, a)
			},
		})
	}
	return out
}

// ActiveSource 返回当前活跃源 ID（未显式设置时取第一个预设源）。
func ActiveSource(rt Runtime) string {
	activeMu.RLock()
	defer activeMu.RUnlock()
	if a, ok := activeSource[rt]; ok {
		return a
	}
	if len(registry[rt].sources) > 0 {
		return registry[rt].sources[0].ID
	}
	return ""
}

// SetActiveSource 切换活跃下载源。
func SetActiveSource(rt Runtime, id string) {
	activeMu.Lock()
	defer activeMu.Unlock()
	activeSource[rt] = id
}

// SetCustomSource 设置/清除用户自定义源模板（template=="" 表示清除）。
func SetCustomSource(rt Runtime, template string) {
	regMu.Lock()
	defer regMu.Unlock()
	if template == "" {
		delete(customTemplate, rt)
		return
	}
	customTemplate[rt] = template
}

// CustomSource 返回用户为该运行时设置的自定义源模板（未设置为空串），供清单导出与面板回显。
func CustomSource(rt Runtime) string {
	regMu.RLock()
	defer regMu.RUnlock()
	return customTemplate[rt]
}

// DisplayName 返回运行时的展示名（如 "Node.js"）。
func DisplayName(rt Runtime) string {
	return registry[rt].display
}

// Versions 返回某运行时的推荐可下载版本清单（拉取失败时的兜底）。返回副本，调用方不可修改内部状态。
func Versions(rt Runtime) []string {
	vs := registry[rt].versions
	out := make([]string, len(vs))
	copy(out, vs)
	return out
}

// ---- 版本列表 ----
//
// 读路径的缓存策略见 verscache.go（内存 + 落盘 + 后台刷新）。
// 本文件只负责「网络拉取 + 解析」这一层。

// AvailableVersions 返回某运行时的全量可下载版本（上游列表，失败兜底推荐清单）。
// 返回的版本号格式与 CandidateURLs 的 version 参数一致（如 Go "1.25.0" / Node "v22.22.2"）。
//
// 三种情况：
//   - 缓存未过期：直接返回，不联网；
//   - 缓存已过期但还有旧值：先把旧值给出去，同时后台刷新（刷完推事件，界面再更新）——
//     「更新总览」一次要问二十多个运行时，不能让用户盯着转圈等十几个上游；
//   - 完全没缓存：同步拉一次并写入缓存（首次运行；失败也按短 TTL 记，避免反复重试）。
func AvailableVersions(rt Runtime, sourceID, custom string) []string {
	key := versCacheKey(rt, sourceID, custom)
	if e, ok := versCacheGet(key); ok && len(e.vs) > 0 {
		if time.Now().Before(e.expired) {
			return e.vs
		}
		go refreshVersions(rt, sourceID, custom)
		return e.vs
	}
	vs, fetched := fetchUpstreamVersions(rt)
	if len(vs) == 0 {
		return nil
	}
	versCachePut(key, rt, vs, fetched, time.Now())
	return vs
}

// fetchUpstreamVersions 按 registry 配置拉取上游版本列表。
// fetched=false 表示主地址与备用地址都没拿到，vs 是内置推荐清单（可能滞后）。
func fetchUpstreamVersions(rt Runtime) (vs []string, fetched bool) {
	def := registry[rt]
	primaryFailed := false
	if def.versURL != "" && def.versParse != nil {
		if body, err := fetchURL(def.versURL); err == nil {
			if parsed := def.versParse(body); len(parsed) > 0 {
				vs = sortVersionsDesc(parsed)
				fetched = true
				logger.I("[env][source] %s 上游版本拉取成功 url=%s fetched=%d first=%s", rt, def.versURL, len(parsed), vs[0])
			} else {
				logger.W("[env][source] %s 上游版本解析返回 0 条 url=%s", rt, def.versURL)
			}
		} else {
			primaryFailed = true
			// 单个上游地址不可达是预期内的网络状况（还有备用地址和内置清单两层兜底），
			// 打 E 会把「网不通」伪装成程序故障，且每次切换运行时都会刷一条。
			logger.W("[env][source] %s 上游版本列表拉取失败 url=%s err=%v（将尝试备用地址）", rt, def.versURL, err)
		}
	}
	// 备用地址：GitHub API 匿名限流、主站被网络拦截时，改拉 Releases 页面或镜像站。
	if len(vs) == 0 && def.versHTMLFallbackParse != nil && def.fallbackHTMLURL != "" {
		if body, err := fetchURLFallback(def.fallbackHTMLURL); err == nil {
			if parsed := def.versHTMLFallbackParse(body); len(parsed) > 0 {
				vs = sortVersionsDesc(parsed)
				fetched = true
				logger.I("[env][source] %s 已改用备用地址 %s，解析到 %d 个版本", rt, def.fallbackHTMLURL, len(parsed))
			}
		} else {
			logger.W("[env][source] %s 备用地址 %s 拉取失败: %v", rt, def.fallbackHTMLURL, err)
		}
	}
	// 上游列表的「可下载性」复核：只查头部 N 个（python 幽灵预发布目录就出在头部）。
	// 仅在确实拉到上游列表时做——兜底清单是人工筛过的，不必再花网络往返。
	if fetched {
		vs = validateTopVersions(rt, vs)
	}
	if len(vs) == 0 {
		vs = Versions(rt)
		if primaryFailed && len(vs) > 0 {
			// 说清「现在给用户看的是内置清单、可能滞后」：前端拿到的仍是 ApiResult Ok，
			// 会把这三个版本当成上游实时列表并自动选中第一个，界面上没有任何降级提示。
			logger.W("[env][source] %s 上游与备用地址均不可用，已回退内置推荐清单（%d 个，最新 %s，可能滞后）",
				rt, len(vs), vs[0])
		}
	}
	// Node.js: parseNodeVersions 内部已做智能筛选（LTS + 近 3 年，上限 60 条，
	// 并补回每个维护线的最新版）。注意上面的 sortVersionsDesc 会按版本号重排，
	// 所以解析器里的排序只影响「谁被截掉」，不影响最终展示顺序。

	return vs, fetched
}

// fetchURL 拉取 URL 内容（带代理与超时兜底），最多 32MB。
// 上限设这么高是因为 GitHub Releases API（per_page=100）单个响应就接近 5MB——
// 早期只放 4MB，响应被 io.LimitReader 截断成非法 JSON，json.Unmarshal 静默失败，
// 表现为"上游版本解析返回 0 条"而静默退回 HTML 兜底列表（只剩 4 个版本）。
// 若代理模式下连接失败，自动重试无代理直连（兼容部分场景下代理配置异常的情况）。
func fetchURL(url string) ([]byte, error) {
	body, _, err := fetchURLCode(url)
	return body, err
}

const (
	// 主尝试沿用原来的 30s 预算：GitHub Releases API 单响应近 5MB，慢网下缩短
	// 会把 body 截断成非法 JSON（历史 bug：静默退回只剩 4 个版本的兜底列表）。
	proxyFetchTimeout = 30 * time.Second
	// 直连重试单独给 8s，只在连接层失败时才有机会执行；网络全断时最坏 38s。
	directFetchTimeout = 8 * time.Second
	// 备用地址（镜像站 / Releases 页）单次短尝试的预算，见 fetchURLFallback。
	// 取 15s 是留给 GitHub Releases 页面与 3MB 级 /dl/ 页面的下载时间，别让
	// 限流兜底自己先超时。
	fallbackFetchTimeout = 15 * time.Second
)

// metaTransport 给「元数据类」请求（版本列表 / 资源摘要 / 源体检）套一层 netlog，
// 让它们在「网络活动 → 后台模块」里出现。
//
// 刻意不套下载：安装包是用户点出来的、流量以 MB 计，混进来会让面板里冒出
// 几十 MB 的「后台外发」，那是在制造误导而不是提供可见性。
func metaTransport(inner http.RoundTripper) http.RoundTripper {
	return netlog.Wrap(netlog.Env, inner)
}

// fetchURLCode 同 fetchURL，但同时带回 HTTP 状态码（0 表示连接层失败、没有响应）。
// 供「源体检」区分「404 地址已失效」与「连不上」两类完全不同的故障。
//
// 两次尝试必须用各自独立的 ctx。早期实现共用一个 30s ctx：代理尝试一旦把
// ctx 耗光（黑洞代理会一直挂到超时），「自动重试直连」拿到的是已过期的 ctx，
// 请求根本没发出就立刻返回 context deadline exceeded，还把第一次的真实错误
// 覆盖掉了 —— 日志里只剩一句无信息量的 "Get ... context deadline exceeded"，
// 无法区分「代理挂了」还是「站点本身不通」。
func fetchURLCode(rawURL string) ([]byte, int, error) {
	body, code, err := fetchURLOnce(rawURL, proxyFetchTimeout, metaTransport(ProxyTransport()))
	if err == nil {
		return body, code, nil
	}
	if code != 0 {
		// 服务端已给出非 2xx 响应：换直连也不会改变状态码，重试只是白等 8s。
		return nil, code, err
	}
	// 只有连接层失败才可能是「代理配置异常 / 黑洞代理」，直连重试才有意义。
	body2, code2, err2 := fetchURLOnce(rawURL, directFetchTimeout, metaTransport(&http.Transport{TLSHandshakeTimeout: 10 * time.Second}))
	if err2 == nil {
		return body2, code2, nil
	}
	// 两次错误都带上，日志才能区分「代理挂了」和「站点本身不通」；
	// 两个 %w 保留 errors.Is(err, context.DeadlineExceeded) 之类的判定能力。
	return nil, 0, fmt.Errorf("代理: %w；直连: %w", err, err2)
}

// fetchURLFallback 备用版本列表地址专用：单次带代理的短超时尝试。
// 走到兜底说明主地址已失败，若再让它串行跑一遍「代理 30s + 直连 8s」，
// 两个地址都不通时界面要转圈 70s 以上。代理本身异常的情形主地址的直连
// 重试早已成功返回，不会流到这里，所以兜底不必再重复双尝试。
func fetchURLFallback(rawURL string) ([]byte, error) {
	body, _, err := fetchURLOnce(rawURL, fallbackFetchTimeout, metaTransport(ProxyTransport()))
	return body, err
}

// fetchURLOnce 单次 GET：独立 ctx、独立超时，最多读 32MB。
func fetchURLOnce(rawURL string, timeout time.Duration, transport http.RoundTripper) ([]byte, int, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("User-Agent", "QuickDock/1.0")
	resp, err := (&http.Client{Transport: transport}).Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, resp.StatusCode, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	body, rerr := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if rerr != nil {
		// 读 body 失败同属连接层故障，code 归 0 才不会挡住直连重试。
		return nil, 0, rerr
	}
	return body, resp.StatusCode, nil
}

// ---- 上游版本列表解析 ----

// parseTagVersions 解析 GitHub Releases API 返回的 JSON（{ "tag_name": "..." } 列表），
// 按 prefixes 顺序去除版本前缀（如 "v" / "r"），并兼容 git-for-windows 的 ".windows.N" 后缀。
// 大多数运行时的版本列表解析都可复用本函数，避免每个运行时写一份近乎相同的实现。
func parseTagVersions(body []byte, prefixes ...string) []string {
	var arr []struct {
		TagName    string `json:"tag_name"`
		Prerelease bool   `json:"prerelease"`
		Draft      bool   `json:"draft"`
	}
	if err := json.Unmarshal(body, &arr); err != nil {
		return nil
	}
	out := make([]string, 0, len(arr))
	for _, it := range arr {
		// 预发布/草稿一律剔除：它们不该出现在"可下载版本列表"里。
		// 反例教训：git-for-windows 的 releases 中 100 条里有 58 条是 rc，
		// 早期不过滤导致版本列表被 rc 塞满，且"一键装最新"会装上预发布版，
		// 进而让"已是最新"判定永远不成立（rc 与正式版版本号字符串不等）。
		if it.Prerelease || it.Draft {
			continue
		}
		v := it.TagName
		for _, p := range prefixes {
			v = strings.TrimPrefix(v, p)
		}
		// git-for-windows 发布标签形如 "v2.45.0.windows.1"，去掉 .windows.N 后缀取纯版本号
		if i := strings.LastIndex(v, ".windows."); i >= 0 {
			v = v[:i]
		}
		// 兜底：个别仓库的 rc tag 没打 prerelease 标记，只能按版本号形态再过滤一次
		// （形如 "2.56.0-rc2" / "0.30.12-rc0"）。
		if strings.ContainsAny(v, "-+") {
			continue
		}
		if v != "" {
			out = append(out, v)
		}
	}
	return out
}

// reSemver3 纯三段式版本号（x.y.z）。OpenList 与 Ollama 的版本过滤共用：
// 前者剔除名为 "beta" 的非版本 tag，后者剔除 v0.30.12-rc0 一类预发布 tag。
var reSemver3 = regexp.MustCompile(`^\d+\.\d+\.\d+$`)

// parseOpenListVersions 解析 OpenList 的 Releases 列表。
//
// 在通用 parseTagVersions 之上再收一道：该仓库有个长期存在的 beta 渠道 release
// （tag 名就叫 "beta"，虽然标了 prerelease，但 tag 本身不含版本号），
// 只保留纯 x.y.z 形态，避免版本下拉里冒出一个装不了的 "beta"。
func parseOpenListVersions(body []byte) []string {
	out := make([]string, 0, 4)
	for _, v := range parseTagVersions(body, "v") {
		if reSemver3.MatchString(v) {
			out = append(out, v)
		}
	}
	return out
}

// reReleasesTag 从 GitHub Releases 页面 HTML 提取形如 v?1.2.3 的版本号（API 兜底）。
var reReleasesTag = regexp.MustCompile(`/releases/tag/v?(\d+\.\d+\.\d+)`)

func parseReleasesTagVersionsHTML(body []byte) []string {
	matches := reReleasesTag.FindAllSubmatch(body, -1)
	out := make([]string, 0, len(matches))
	seen := map[string]bool{}
	for _, m := range matches {
		v := string(m[1])
		if !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	return out
}

// reGitReleasesTag git-for-windows 专用：Releases 页面 HTML 的标签含 .windows.N 后缀。
var reGitReleasesTag = regexp.MustCompile(`/releases/tag/v?(\d+\.\d+\.\d+)\.windows\.\d+`)

func parseGitReleasesTagVersionsHTML(body []byte) []string {
	matches := reGitReleasesTag.FindAllSubmatch(body, -1)
	out := make([]string, 0, len(matches))
	seen := map[string]bool{}
	for _, m := range matches {
		v := string(m[1])
		if !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	return out
}

func parseNodeVersions(body []byte) []string {
	var arr []struct {
		Version string      `json:"version"`
		Date    string      `json:"date"`
		Lts     interface{} `json:"lts"`
	}
	if err := json.Unmarshal(body, &arr); err != nil {
		logger.E("[env][source] parseNodeVersions unmarshal error: %v", err)
		return nil
	}
	// 智能筛选：LTS + 近 3 年发布版本，去重后按语义降序，上限 60 条
	type item struct {
		ver  string
		date time.Time
		lts  bool
	}
	var items []item
	seen := map[string]bool{}
	for _, it := range arr {
		if it.Version == "" || seen[it.Version] {
			continue
		}
		seen[it.Version] = true
		var d time.Time
		if it.Date != "" {
			d, _ = time.Parse("2006-01-02", it.Date)
		}
		// lts 可能是 string("Jod") 或 number 或 bool
		isLts := false
		switch v := it.Lts.(type) {
		case string:
			isLts = v != ""
		case bool:
			isLts = v
		case float64:
			isLts = v != 0
		}
		items = append(items, item{ver: it.Version, date: d, lts: isLts})
	}
	// 筛选结果由上层 fetchUpstreamVersions 的「拉取成功 fetched=.. len(vs)=..」统一记录，
	// 此处不再重复打印（原 first3 日志的匿名函数甚至因 len(r)==0 恒为空，属调试残留）。
	now := time.Now()
	cutoff := now.AddDate(-3, 0, 0)
	sort.SliceStable(items, func(i, j int) bool {
		if items[i].lts != items[j].lts {
			return items[i].lts
		}
		iR := !items[i].date.IsZero() && items[i].date.After(cutoff)
		jR := !items[j].date.IsZero() && items[j].date.After(cutoff)
		if iR != jR {
			return iR
		}
		pi, pj := splitSemver(items[i].ver), splitSemver(items[j].ver)
		for k := 0; k < 3; k++ {
			if pi[k] != pj[k] {
				return pi[k] > pj[k]
			}
		}
		return false
	})
	// 截断时的补充：挑出「近 3 年内发布的每个主版本线的最新版」。
	//
	// 排序是 LTS 优先，而 v20/v22/v24 三条 LTS 线的历史补丁版加起来早就超过 60 条，
	// 直接截断会把当前最新的非 LTS 大版本（如刚发布、还没转 LTS 的 v26）整条线挤没，
	// 用户在版本下拉里根本选不到最新版。
	// 所以：先按原顺序取 60 条，再把「漏网」的每条线最新版追加进去（只增不减）。
	// 注意：调用方 AvailableVersions 拿到结果后还会统一 sortVersionsDesc，
	// 这里的先后顺序对最终展示无影响，真正起作用的是「哪些版本入选」。
	lineSeen := map[string]bool{}
	var extra []string
	for _, it := range items {
		if it.date.IsZero() || !it.date.After(cutoff) {
			continue // 只补近 3 年还在维护的版本线，老到 v0～v14 的不用占位
		}
		major := strings.SplitN(strings.TrimPrefix(it.ver, "v"), ".", 2)[0]
		if major == "" || lineSeen[major] {
			continue
		}
		lineSeen[major] = true
		extra = append(extra, it.ver)
	}
	out := make([]string, 0, 64)
	for _, it := range items {
		if len(out) >= 60 {
			break
		}
		out = append(out, it.ver)
	}
	inOut := make(map[string]bool, len(out))
	for _, v := range out {
		inOut[v] = true
	}
	for _, v := range extra {
		if !inOut[v] {
			out = append(out, v)
		}
	}
	return out
}

// parseGoVersionsFromHTML 从 /dl/ 页面 HTML 提取所有稳定版版本号。
// go.dev/dl 与 golang.google.cn/dl 页面结构相同，可共用本解析器；
// 无 API 配额限制，但 go.dev 在部分网络下不可达 —— 可达性由 versURL /
// fallbackHTMLURL 两个地址负责，与解析逻辑无关。
// reGoVersion 从 go.dev/dl 页面 HTML 提取 "go1.23.4" 形式版本号。
var reGoVersion = regexp.MustCompile(`go(\d+\.\d+\.\d+)`)

func parseGoVersionsFromHTML(body []byte) []string {
	html := string(body)
	// /dl/ 页面中版本以 "go1.23.4" 形式出现在 <a> 标签和 <td> 文本中
	matches := reGoVersion.FindAllSubmatch([]byte(html), -1)
	out := make([]string, 0, len(matches))
	seen := map[string]bool{}
	for _, m := range matches {
		v := string(m[1])
		if !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	return out
}

// parsePHPWinVersions 从 windows.php.net 发布目录（含 302 跳转到 downloads.php.net/~windows）
// 解析形如 php-8.3.20-Win32-vs16-x64.zip 或 php-7.4.33-Win32-vc15-x64.zip 的文件名，
// 提取完整版本号（如 8.3.20 / 7.4.33），可直接拼成 windows.php.net 的下载地址。
// 使用 vc?\d+ 兼容 VS（vs16）和 VC（vc14/vc15）编译器的所有二进制包。
// php.net 官方 releases JSON 仅返回大版本（"8"），无法用于拼下载 URL，故改用目录页。
var phpWinRe = regexp.MustCompile(`php-(\d+\.\d+\.\d+)-Win32-(?:vc|vs)\d+-x64\.zip`)

func parsePHPWinVersions(body []byte) []string {
	matches := phpWinRe.FindAllSubmatch(body, -1)
	out := make([]string, 0, len(matches))
	for _, m := range matches {
		out = append(out, string(m[1]))
	}
	return out
}

func parseRedisVersions(body []byte) []string { return parseTagVersions(body, "v") }

var nginxRe = regexp.MustCompile(`nginx-(\d+\.\d+\.\d+)\.zip`)

func parseNginxVersions(body []byte) []string {
	matches := nginxRe.FindAllSubmatch(body, -1)
	out := make([]string, 0, len(matches))
	for _, m := range matches {
		out = append(out, string(m[1]))
	}
	return out
}

// parseRedisVersionsHTML 从 GitHub Releases 页面 HTML 提取版本号（API 不可用时兜底）。
func parseRedisVersionsHTML(body []byte) []string { return parseReleasesTagVersionsHTML(body) }

func parseGitVersions(body []byte) []string { return parseTagVersions(body, "v") }

// parseGitVersionsHTML 从 GitHub Releases 页面 HTML 提取 MinGit 版本号（API 不可用时兜底）。
func parseGitVersionsHTML(body []byte) []string { return parseGitReleasesTagVersionsHTML(body) }

// parseCaddyVersions 从 GitHub Releases API 解析 caddyserver/caddy 的 tag_name（如 "v2.8.4"）。
func parseCaddyVersions(body []byte) []string { return parseTagVersions(body, "v") }

// reOllamaVersion 纯三段式版本号（0.34.0）。ollama 的预发布 tag 形如 v0.30.12-rc0 / v0.32.10-beta.1，
// 需排除，否则 rc 版会混进可下载列表。
var reOllamaVersion = regexp.MustCompile(`^\d+\.\d+\.\d+$`)

// parseOllamaVersions 解析 ollama/ollama 的 GitHub Releases（tag_name 形如 "v0.34.0"）。
// 双重过滤预发布：prerelease/draft 字段 + tag 后缀形态（该仓库个别 rc tag 未打 prerelease 标记）。
func parseOllamaVersions(body []byte) []string {
	var arr []struct {
		TagName    string `json:"tag_name"`
		Prerelease bool   `json:"prerelease"`
		Draft      bool   `json:"draft"`
	}
	if err := json.Unmarshal(body, &arr); err != nil {
		return nil
	}
	out := make([]string, 0, len(arr))
	for _, it := range arr {
		if it.Prerelease || it.Draft {
			continue
		}
		v := strings.TrimPrefix(it.TagName, "v")
		if !reOllamaVersion.MatchString(v) {
			continue
		}
		out = append(out, v)
	}
	return out
}

// parseCaddyVersionsHTML 从 GitHub Releases 页面 HTML 提取版本号（API 不可用时兜底）。
func parseCaddyVersionsHTML(body []byte) []string { return parseReleasesTagVersionsHTML(body) }

// reFFmpegReleaseTag FFmpeg 正式版 tag 形如 "9.0.2" / "9.0"（无 v 前缀）。
// GyanD/codexffmpeg 同一个仓库还发每日 git 快照（tag 如 "2026-10-19-git-2344518cc5"），
// 必须靠形态过滤，否则版本列表会被上百条快照 tag 淹没。
var reFFmpegReleaseTag = regexp.MustCompile(`^\d+\.\d+(?:\.\d+)?$`)

// parseFFmpegVersions 解析 GyanD/codexffmpeg 的 GitHub Releases：只保留纯版本号 tag。
func parseFFmpegVersions(body []byte) []string {
	var arr []struct {
		TagName    string `json:"tag_name"`
		Prerelease bool   `json:"prerelease"`
		Draft      bool   `json:"draft"`
	}
	if err := json.Unmarshal(body, &arr); err != nil {
		return nil
	}
	out := make([]string, 0, len(arr))
	for _, it := range arr {
		if it.Prerelease || it.Draft {
			continue
		}
		if !reFFmpegReleaseTag.MatchString(it.TagName) {
			continue
		}
		out = append(out, it.TagName)
	}
	return out
}

// parseFFmpegVersionsHTML 从 Releases 页面 HTML 提取正式版 tag（API 兜底，同时排除 git 快照）。
// reFFmpegHTMLTag 从 Releases 页面 HTML 提取正式版 tag（API 兜底，尾部 " 防止匹配到长的快照 tag）。
// 与包级 reFFmpegReleaseTag 形态不同，不能复用。
var reFFmpegHTMLTag = regexp.MustCompile(`/releases/tag/(\d+\.\d+(?:\.\d+)?)"`)

func parseFFmpegVersionsHTML(body []byte) []string {
	matches := reFFmpegHTMLTag.FindAllSubmatch(body, -1)
	out := make([]string, 0, len(matches))
	seen := map[string]bool{}
	for _, m := range matches {
		v := string(m[1])
		if !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	return out
}

// parseComposerVersions 从 getcomposer.org/versions 解析 stable 数组的 version 字段（如 "2.7.7"）。
func parseComposerVersions(body []byte) []string {
	var obj struct {
		Stable []struct {
			Version string `json:"version"`
		} `json:"stable"`
	}
	if err := json.Unmarshal(body, &obj); err != nil {
		return nil
	}
	out := make([]string, 0, len(obj.Stable))
	for _, it := range obj.Stable {
		v := strings.TrimSpace(it.Version)
		if v != "" {
			out = append(out, v)
		}
	}
	return out
}

// parsePythonVersions 从 python.org ftp 目录页解析形如 href="3.12.7/" 的子目录名（完整版本号）。
var pythonRe = regexp.MustCompile(`href="(\d+\.\d+\.\d+)/"`)

func parsePythonVersions(body []byte) []string {
	matches := pythonRe.FindAllSubmatch(body, -1)
	out := make([]string, 0, len(matches))
	for _, m := range matches {
		out = append(out, string(m[1]))
	}
	return out
}

// pythonEmbedZipURL 构造 python.org 官方便携包地址（Windows embeddable zip）。
func pythonEmbedZipURL(version string) string {
	return "https://www.python.org/ftp/python/" + version + "/python-" + version + "-embed-amd64.zip"
}

// pythonEmbedZipOK 复核某版本在 python.org 上是否真有 Windows 便携包。
// 用于剔除「幽灵预发布目录」（目录存在、内容只有 a1 源码、embed zip 404）。
// 网络层失败（超时/连不上）返回 true，避免把可用版本误杀成不可用。
func pythonEmbedZipOK(version string) bool {
	code, _, err := probeURLStatus(pythonEmbedZipURL(version))
	if err != nil {
		return true
	}
	return code >= 200 && code < 300
}

// parseMongoCurrentVersions 解析 downloads.mongodb.org/current.json 的 versions 数组
// （每项含 version/current/date 等；该文件只列各维护线的当前版本，约 465KB）。
// 剔除预发布（形如 9.0.0-rc0）。
func parseMongoCurrentVersions(body []byte) []string {
	var obj struct {
		Versions []struct {
			Version string `json:"version"`
		} `json:"versions"`
	}
	if err := json.Unmarshal(body, &obj); err != nil {
		return nil
	}
	out := make([]string, 0, len(obj.Versions))
	for _, v := range obj.Versions {
		if v.Version == "" || strings.ContainsAny(v.Version, "-+") {
			continue
		}
		out = append(out, v.Version)
	}
	return out
}

// minioTagRe MinIO 的 GitHub tag 形如 RELEASE.2025-09-07T16-13-09Z（日期版本，非 semver）。
// 含 "-"，故不能复用 parseTagVersions（它把带 "-" 的一律当预发布剔除）。
var minioTagRe = regexp.MustCompile(`^RELEASE\.\d{4}-\d{2}-\d{2}T\d{2}-\d{2}-\d{2}Z$`)

// parseMinioVersions 解析 minio/minio 的 GitHub Releases，保留完整 RELEASE 日期 tag。
// 注意：2025-09 之后的 release 已不含 Windows 资产，列表里可能有「无 Windows 包」的
// 新版本；推荐清单只放确认带 minio.windows-amd64.<tag>.exe 的三个版本。
func parseMinioVersions(body []byte) []string {
	var arr []struct {
		TagName    string `json:"tag_name"`
		Prerelease bool   `json:"prerelease"`
		Draft      bool   `json:"draft"`
	}
	if err := json.Unmarshal(body, &arr); err != nil {
		return nil
	}
	out := make([]string, 0, len(arr))
	for _, it := range arr {
		if it.Prerelease || it.Draft || !minioTagRe.MatchString(it.TagName) {
			continue
		}
		out = append(out, it.TagName)
	}
	return out
}

// parseMinioVersionsHTML 从 Releases 页面 HTML 提取 RELEASE 日期 tag（API 兜底）。
// reMinioHTMLTag 从 Releases 页面 HTML 提取 RELEASE 日期 tag（API 兜底）。
var reMinioHTMLTag = regexp.MustCompile(`/releases/tag/(RELEASE\.\d{4}-\d{2}-\d{2}T\d{2}-\d{2}-\d{2}Z)`)

func parseMinioVersionsHTML(body []byte) []string {
	matches := reMinioHTMLTag.FindAllSubmatch(body, -1)
	out := make([]string, 0, len(matches))
	seen := map[string]bool{}
	for _, m := range matches {
		v := string(m[1])
		if !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	return out
}

// parseMailpitVersions 从 axllent/mailpit GitHub Releases 解析 tag_name（如 "v1.31.0"），去掉前缀 v。
func parseMailpitVersions(body []byte) []string { return parseTagVersions(body, "v") }

// parseFrpcVersions 从 fatedier/frp GitHub Releases 解析 tag_name（如 "v0.61.0"），去掉前缀 v。
func parseFrpcVersions(body []byte) []string { return parseTagVersions(body, "v") }

// parseFrpcVersionsHTML 从 GitHub Releases 页面 HTML 提取版本号（API 限流/不可用时兜底）。
func parseFrpcVersionsHTML(body []byte) []string { return parseReleasesTagVersionsHTML(body) }

// parseBunVersions 从 oven-sh/bun GitHub Releases 解析 tag_name（如 "bun-v1.4.1"），去掉前缀 "bun-v"。
func parseBunVersions(body []byte) []string { return parseTagVersions(body, "bun-v") }

// GitHub Releases 标签形如 "vX.Y.Z" 的运行时，统一委托（前缀 "v"）。
func parseGhVersions(body []byte) []string      { return parseTagVersions(body, "v") }
func parseTraefikVersions(body []byte) []string { return parseTagVersions(body, "v") }
func parseMkcertVersions(body []byte) []string  { return parseTagVersions(body, "v") }
func parseRabbitVersions(body []byte) []string  { return parseTagVersions(body, "v") }

// parseErlangVersions 从 erlang/otp GitHub Releases 解析 tag_name（如 "OTP-27.3.4"），去掉前缀 "OTP-"。
func parseErlangVersions(body []byte) []string { return parseTagVersions(body, "OTP-") }

// parseJDKVersions 解析 Adoptium available_releases 响应（{"available_releases":[8,11,17,21,…]}），
// 返回 feature 版本号字符串列表——与 jdkURL 的 version 参数一致（均以 feature 号 8/11/17/21… 为单位）。
func parseJDKVersions(body []byte) []string {
	var resp struct {
		AvailableReleases []int `json:"available_releases"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil
	}
	out := make([]string, 0, len(resp.AvailableReleases))
	for _, v := range resp.AvailableReleases {
		if v > 0 {
			out = append(out, strconv.Itoa(v))
		}
	}
	return out
}

// sortVersionsDesc 按语义版本号降序排序（仅比较 major.minor.patch，忽略预发布）。
func sortVersionsDesc(vs []string) []string {
	uniq := make([]string, 0, len(vs))
	seen := map[string]bool{}
	for _, v := range vs {
		if !seen[v] {
			seen[v] = true
			uniq = append(uniq, v)
		}
	}
	sort.SliceStable(uniq, func(i, j int) bool {
		return semverLess(uniq[j], uniq[i]) // 降序
	})
	return uniq
}

// semverLess 比较 a<b（按 major.minor.patch 数值；无法解析时按字符串）。
func semverLess(a, b string) bool {
	pa := splitSemver(a)
	pb := splitSemver(b)
	for i := 0; i < 3; i++ {
		if pa[i] != pb[i] {
			return pa[i] < pb[i]
		}
	}
	return false
}

func splitSemver(v string) [3]int {
	var r [3]int
	// 去掉前缀 v 与后缀预发布
	v = strings.TrimPrefix(v, "v")
	if i := strings.IndexByte(v, '-'); i >= 0 {
		v = v[:i]
	}
	for i, p := range strings.Split(v, ".") {
		if i >= 3 {
			break
		}
		n := 0
		for _, c := range p {
			if c < '0' || c > '9' {
				break
			}
			n = n*10 + int(c-'0')
		}
		r[i] = n
	}
	return r
}
