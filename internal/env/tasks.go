package env

import (
	"bytes"
	"context"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	"quickdock/internal/aria2"
	"quickdock/internal/ocr"
	"quickdock/internal/platform"
	"quickdock/internal/sysutil"
)

// 运行时的「特色操作」。
//
// 通用模型（安装 / 切版本 / 进 PATH / 编辑配置 / 看日志）能覆盖所有运行时，
// 但每个语言生态里都有一批只有它自己才有的高频动作：
// nvm 之外的 npm 全局包与 corepack、pyenv 之外的 pip 引导与缓存、
// go 的 modcache、composer 的全局包与缓存、JDK 的 toolchain 信息……
// 这些动作放进通用模型里会变成一堆特例弹窗，故收敛成一张「任务表」：
//
//   - 后端只声明「有哪些任务 + 危险级别」，命令实现就近写在各自的 task* 函数里；
//   - 执行结果统一是纯文本（键值清单 / 命令原始输出），前端用一个通用输出弹窗渲染；
//   - 文案交给前端 i18n（键名 = task_ + id 把点换成下划线），后端不出现用户可见中文长句。
//
// 危险动作（清缓存、删模块）一律 confirm=true，前端必须先确认再调用。

// TaskKind 任务类别，决定前端按钮语气与是否需要确认。
type TaskKind string

const (
	TaskInfo   TaskKind = "info"   // 只读：查状态、列清单
	TaskAction TaskKind = "action" // 写操作，可逆：启用 corepack、引导 pip
	TaskDanger TaskKind = "danger" // 清理/删除，不可逆
)

// RuntimeTask 供前端渲染菜单的任务声明。
type RuntimeTask struct {
	ID      string   `json:"id"`
	Kind    TaskKind `json:"kind"`
	Confirm bool     `json:"confirm"`
}

// TaskResult 任务执行结果。失败也返回结果（Error 非空），便于前端既看到
// 出错前的输出、又看到错误原因——很多命令失败时输出的正是最有用的信息。
type TaskResult struct {
	ID         string `json:"id"`
	Output     string `json:"output"`
	Error      string `json:"error"`
	Truncated  bool   `json:"truncated"`
	DurationMs int64  `json:"durationMs"`
}

const (
	// taskTimeout 单次任务上限。`go clean -modcache` 在机械盘上删几十万个小文件
	// 可能几十秒，故给到 3 分钟；真正的长任务（装包）不属于这里。
	taskTimeout = 180 * time.Second
	// taskMaxOutput 输出上限，防止 `npm ls -g` 之类在巨型环境下撑爆前端。
	taskMaxOutput = 256 << 10
)

type taskDef struct {
	id      string
	kind    TaskKind
	confirm bool
	// standalone 标记「不依赖已装版本与可执行目录」的任务。
	//
	// OCR 是随主程序分发的内建能力（ExeFor 返回空、InstalledVersions 只在模型落盘后
	// 才有一条），而 MCP / WebDAV 这类内置服务同样没有 exe。若照旧先 ResolveVersion
	// 再校验 bin 目录，这些运行时要么直接报「尚未安装」，要么更糟——拿到一条
	// 空 ExeFor 推出的 `filepath.Dir("")` = "."，把一个相对当前目录当成了安装目录。
	standalone bool
	run        func(ctx context.Context, e *taskExec) (string, error)
}

// taskDefsFor 返回某运行时支持的任务，顺序即菜单顺序：只读 → 可逆 → 清理。
func taskDefsFor(rt Runtime) []taskDef {
	switch rt {
	case RuntimeNode:
		return []taskDef{
			{id: "node.info", kind: TaskInfo, run: taskNodeInfo},
			{id: "node.registry", kind: TaskInfo, run: taskNodeRegistry},
			{id: "node.globalList", kind: TaskInfo, run: taskNodeGlobalList},
			{id: "node.globalDir", kind: TaskAction, run: taskNodeGlobalDir},
			{id: "node.corepackEnable", kind: TaskAction, run: taskNodeCorepackEnable},
			{id: "node.cacheClean", kind: TaskDanger, confirm: true, run: taskNodeCacheClean},
		}
	case RuntimeBun:
		return []taskDef{
			{id: "bun.info", kind: TaskInfo, run: taskBunInfo},
			{id: "bun.globalList", kind: TaskInfo, run: taskBunGlobalList},
			{id: "bun.cacheClean", kind: TaskDanger, confirm: true, run: taskBunCacheClean},
		}
	case RuntimePython:
		return []taskDef{
			{id: "python.info", kind: TaskInfo, run: taskPythonInfo},
			{id: "python.pipList", kind: TaskInfo, run: taskPythonPipList},
			{id: "python.sitePackages", kind: TaskAction, run: taskPythonSitePackages},
			{id: "python.scripts", kind: TaskAction, run: taskPythonScripts},
			{id: "python.ensurepip", kind: TaskAction, run: taskPythonEnsurepip},
			{id: "python.pipUpgrade", kind: TaskAction, run: taskPythonPipUpgrade},
			{id: "python.cachePurge", kind: TaskDanger, confirm: true, run: taskPythonCachePurge},
		}
	case RuntimeGo:
		return []taskDef{
			{id: "go.info", kind: TaskInfo, run: taskGoInfo},
			{id: "go.binList", kind: TaskInfo, run: taskGoBinList},
			{id: "go.openBin", kind: TaskAction, run: taskGoOpenBin},
			{id: "go.cleanBuildCache", kind: TaskDanger, confirm: true, run: taskGoCleanBuildCache},
			{id: "go.cleanModCache", kind: TaskDanger, confirm: true, run: taskGoCleanModCache},
		}
	case RuntimeComposer:
		return []taskDef{
			{id: "composer.info", kind: TaskInfo, run: taskComposerInfo},
			{id: "composer.globalList", kind: TaskInfo, run: taskComposerGlobalList},
			{id: "composer.clearCache", kind: TaskDanger, confirm: true, run: taskComposerClearCache},
		}
	case RuntimePHP:
		return []taskDef{
			{id: "php.info", kind: TaskInfo, run: taskPHPInfo},
			{id: "php.modules", kind: TaskInfo, run: taskPHPModules},
		}
	case RuntimeJDK:
		return []taskDef{
			{id: "jdk.info", kind: TaskInfo, run: taskJDKInfo},
		}
	case RuntimeNginx:
		return []taskDef{
			{id: "nginx.configTest", kind: TaskInfo, run: taskNginxConfigTest},
			{id: "nginx.versionDetail", kind: TaskInfo, run: taskNginxVersionDetail},
			{id: "nginx.reload", kind: TaskAction, run: taskNginxReload},
		}
	case RuntimeApache:
		return []taskDef{
			{id: "apache.reload", kind: TaskAction, run: taskApacheReload},
		}
	case RuntimeStrata:
		return []taskDef{
			{id: "strata.plan", kind: TaskInfo, run: taskStrataPlan},
			{id: "strata.apiKey", kind: TaskInfo, run: taskStrataAPIKey},
			{id: "strata.doctor", kind: TaskInfo, run: taskStrataDoctor},
			{id: "strata.modelDir", kind: TaskAction, run: taskStrataModelDir},
		}
	case RuntimeOCR:
		return []taskDef{
			{id: "ocr.models", kind: TaskInfo, standalone: true, run: taskOCRModels},
		}
	case RuntimeOpenList:
		return []taskDef{
			{id: "openlist.resetAdmin", kind: TaskAction, confirm: true, run: taskOpenListResetAdmin},
		}
	case RuntimeGit:
		return []taskDef{
			{id: "git.identity", kind: TaskInfo, run: taskGitIdentity},
			{id: "git.sshKey", kind: TaskAction, run: taskGitSSHKey},
			{id: "git.sshDir", kind: TaskAction, run: taskGitSSHDir},
		}
	case RuntimeAria2:
		return []taskDef{
			{id: "aria2.rpc", kind: TaskInfo, run: taskAria2RPC},
			{id: "aria2.stat", kind: TaskInfo, run: taskAria2Stat},
			{id: "aria2.downloadDir", kind: TaskAction, run: taskAria2DownloadDir},
		}
	case RuntimeRedis:
		return []taskDef{
			{id: "redis.info", kind: TaskInfo, run: taskRedisInfo},
			{id: "redis.dbsize", kind: TaskInfo, run: taskRedisDBSize},
			{id: "redis.url", kind: TaskInfo, run: taskRedisURL},
			{id: "redis.flush", kind: TaskDanger, confirm: true, run: taskRedisFlush},
		}
	}
	return nil
}

// dataDirTaskID 「打开数据目录」的通用任务 id（点换下划线后即 i18n 键 task_common_dataDir）。
const dataDirTaskID = "common.dataDir"

// taskDefs 组装某运行时的完整任务表 = 静态表 + 按真实能力追加的通用任务。
//
// 「打开数据目录」不写进各 case，是因为它跟 DataDirProvider 一一对应：
// 那套能力早就在（卸载时勾选「同时删数据」走的就是它），只是界面里一直没入口。
// 按接口判定而非硬编码运行时清单，新增实现者自动获得菜单项，也不会与能力清单漂移。
func (m *Manager) taskDefs(rt Runtime) []taskDef {
	defs := taskDefsFor(rt)
	if a, err := m.adapter(rt); err == nil {
		if _, ok := a.(DataDirProvider); ok {
			defs = append(defs, taskDef{id: dataDirTaskID, kind: TaskAction, run: taskOpenDataDir})
		}
	}
	// 环境自检对所有运行时都成立：它查的是「装完之后能不能用」这类通用事实
	// （程序文件在不在、PATH 指向哪、端口通不通、配置能不能解析），
	// 不依赖运行时实现任何可选接口，所以静态追加而不是按能力判断。
	defs = append(defs, taskDef{id: checkupTaskID, kind: TaskInfo, run: taskCheckup})
	return defs
}

// TasksFor 返回某运行时的任务声明；未支持时返回空切片（前端不渲染该分组）。
func (m *Manager) TasksFor(rt Runtime) []RuntimeTask {
	defs := m.taskDefs(rt)
	out := make([]RuntimeTask, 0, len(defs))
	for _, d := range defs {
		out = append(out, RuntimeTask{ID: d.id, Kind: d.kind, Confirm: d.confirm})
	}
	return out
}

// RunTask 执行一个特色操作。version 为空时按该运行时当前激活/首个已装版本解析，
// 便于「系统 PATH 上的版本」也能用（bin 目录取 exe 所在目录）。
func (m *Manager) RunTask(rt Runtime, version, taskID string) *TaskResult {
	res := &TaskResult{ID: taskID}
	defs := m.taskDefs(rt)
	var def *taskDef
	for i := range defs {
		if defs[i].id == taskID {
			def = &defs[i]
			break
		}
	}
	if def == nil {
		res.Error = fmt.Sprintf("未知操作: %s", taskID)
		return res
	}
	ver, binDir := "", ""
	if !def.standalone {
		var err error
		ver, err = m.ResolveVersion(rt, version)
		if err != nil {
			res.Error = err.Error()
			return res
		}
		binDir = m.exeDirFor(rt, ver)
		if binDir == "" || !dirExists(binDir) {
			res.Error = fmt.Sprintf("未找到 %s %s 的可执行目录", DisplayName(rt), ver)
			return res
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), taskTimeout)
	defer cancel()
	start := time.Now()
	out, runErr := def.run(ctx, &taskExec{rt: rt, version: ver, binDir: binDir, mgr: m})
	res.DurationMs = time.Since(start).Milliseconds()
	if runErr != nil {
		if ctx.Err() != nil {
			res.Error = fmt.Sprintf("执行超时（%s），请稍后重试或手动执行", taskTimeout)
		} else {
			res.Error = runErr.Error()
		}
	}
	if len(out) > taskMaxOutput {
		out = out[:taskMaxOutput] + "\n\n…（输出过长，已截断）"
		res.Truncated = true
	}
	res.Output = strings.TrimRight(out, "\r\n")
	return res
}

// taskExec 一次任务执行的上下文：定位到某个具体版本的 bin 目录，
// 所有命令都在该目录下执行、并把该目录前置进 PATH，
// 保证 `npm` / `pip` / `php` 用的是这个版本自带的，而不是系统 PATH 上碰巧存在的那份。
type taskExec struct {
	rt      Runtime
	version string
	binDir  string
	mgr     *Manager
}

func dirExists(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.IsDir()
}

// tool 在版本 bin 目录内定位可执行文件，找不到再回退 PATH。
func (e *taskExec) tool(name string) (string, error) {
	if p := firstExe(e.binDir, name); p != "" {
		return p, nil
	}
	if p, err := exec.LookPath(name); err == nil {
		return p, nil
	}
	return "", fmt.Errorf("未找到 %s 可执行文件（该版本目录与系统 PATH 中都没有）", name)
}

// firstExe 在目录内按平台补全后缀查找可执行文件，返回绝对路径（找不到返回 ""）。
func firstExe(dir string, names ...string) string {
	if dir == "" {
		return ""
	}
	for _, n := range names {
		cands := []string{n}
		if runtime.GOOS == "windows" {
			base := strings.TrimSuffix(strings.TrimSuffix(n, ".exe"), ".cmd")
			if !strings.Contains(base, ".") {
				cands = []string{base + ".exe", base + ".cmd", base + ".bat"}
			}
		}
		for _, c := range cands {
			p := filepath.Join(dir, c)
			if fileExists(p) && !dirExists(p) {
				return p
			}
		}
	}
	return ""
}

// env 构造子进程环境：PATH 前置版本 bin 目录。
func (e *taskExec) env() []string {
	env := os.Environ()
	out := make([]string, 0, len(env)+1)
	for _, kv := range env {
		if strings.HasPrefix(strings.ToUpper(kv), "PATH=") {
			if e.binDir != "" {
				kv = "PATH=" + e.binDir + string(os.PathListSeparator) + kv[len("PATH="):]
			}
			out = append(out, kv)
		}
	}
	return out
}

func isBatchFile(p string) bool {
	ext := strings.ToLower(filepath.Ext(p))
	return ext == ".cmd" || ext == ".bat"
}

// runBin 执行并合并 stdout/stderr。
//
// Windows 上 npm / corepack 都是 .cmd：CreateProcess 不能直接拉起批处理，
// 必须经 cmd /c call 转一手（与 rabbitmq.go 里 plugins.bat 的处理一致）。
func (e *taskExec) runBin(ctx context.Context, bin string, args ...string) (string, error) {
	var cmd *exec.Cmd
	if runtime.GOOS == "windows" && isBatchFile(bin) {
		sh := os.Getenv("ComSpec")
		if sh == "" {
			sh = "cmd.exe"
		}
		cmd = sysutil.CommandContext(ctx, sh, append([]string{"/c", "call", bin}, args...)...)
	} else {
		cmd = sysutil.CommandContext(ctx, bin, args...)
	}
	cmd.Dir = e.binDir
	cmd.Env = e.env()
	var buf bytes.Buffer
	cmd.Stdout = &buf
	cmd.Stderr = &buf
	err := cmd.Run()
	out := strings.TrimRight(buf.String(), "\r\n")
	if err != nil {
		return out, fmt.Errorf("执行 %s 失败: %v", filepath.Base(bin), err)
	}
	return out, nil
}

// run 按名字定位可执行文件并执行。
func (e *taskExec) run(ctx context.Context, name string, args ...string) (string, error) {
	bin, err := e.tool(name)
	if err != nil {
		return "", err
	}
	return e.runBin(ctx, bin, args...)
}

// try 执行并把「失败」降级成一行说明：信息类任务由多条子命令拼成，
// 其中某条不可用（例如 embeddable python 没装 pip）不该让整块信息失败。
func (e *taskExec) try(ctx context.Context, name string, args ...string) string {
	out, err := e.run(ctx, name, args...)
	if err != nil {
		if strings.TrimSpace(out) != "" {
			return firstLine(out) + "（返回非零）"
		}
		return "—（" + err.Error() + "）"
	}
	if strings.TrimSpace(out) == "" {
		return "—"
	}
	return out
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexAny(s, "\r\n"); i >= 0 {
		return s[:i]
	}
	return s
}

// kv 输出一行「标签  值」。按显示宽度对齐（中文算 2 列），否则中英混排的键名会参差。
func kv(b *strings.Builder, label, value string) {
	const width = 16
	pad := label
	for dispWidth(pad) < width {
		pad += " "
	}
	b.WriteString(pad + value + "\n")
}

func dispWidth(s string) int {
	w := 0
	for _, r := range s {
		if r > 0x2E80 { // 中日韩全角区，按两列计
			w += 2
		} else {
			w++
		}
	}
	return w
}

// ---- Node / npm ----

// taskNodeInfo 汇总 Node 环境。
// 只用一次 `npm config list` 取版本/全局目录/源，而不是逐个 `npm config get`——
// 每次 npm 调用在 Windows 上都要 1~2 秒（Node 启动 + 读配置），拼 5 条就是 9 秒的等待。
func taskNodeInfo(ctx context.Context, e *taskExec) (string, error) {
	var b strings.Builder
	cfg := e.try(ctx, "npm", "config", "list")
	kv(&b, "Node", e.try(ctx, "node", "-v"))
	kv(&b, "npm", npmField(cfg, "npm version"))
	kv(&b, "全局目录", npmGlobalDir(npmField(cfg, "node bin location")))
	kv(&b, "npm 源", npmField(cfg, "registry"))
	kv(&b, "缓存目录", e.try(ctx, "npm", "config", "get", "cache"))
	kv(&b, "corepack", e.try(ctx, "corepack", "--version"))
	kv(&b, "版本目录", e.binDir)
	return b.String(), nil
}

// npmGlobalDir 由 `node bin location` 推出 npm 全局包目录。
// Windows 便携版 node.exe 与 node_modules 同级；类 Unix 下 node 在 <prefix>/bin 里，
// 所以要多上一层才是 prefix。
func npmGlobalDir(nodeBin string) string {
	if nodeBin == "" || nodeBin == "—" {
		return "—"
	}
	prefix := filepath.Dir(nodeBin)
	if runtime.GOOS != "windows" {
		prefix = filepath.Dir(prefix)
	}
	return filepath.Join(prefix, "node_modules")
}

// npmField 从 `npm config list` 输出里取一个字段。
// 用户配置是 `registry = "https://…"`，运行时信息则是注释形式 `; npm version = 11.19.1`，
// 两种都去掉开头分号与引号后按 `key = value` 匹配。
func npmField(out, key string) string {
	for _, line := range strings.Split(out, "\n") {
		l := strings.TrimSpace(line)
		l = strings.TrimSpace(strings.TrimPrefix(l, ";"))
		if !strings.HasPrefix(l, key+" =") {
			continue
		}
		v := strings.TrimSpace(strings.TrimPrefix(l, key+" ="))
		return strings.Trim(v, "\"")
	}
	return "—"
}

func taskNodeGlobalList(ctx context.Context, e *taskExec) (string, error) {
	out, err := e.run(ctx, "npm", "ls", "-g", "--depth=0")
	return out, err
}

// taskNodeRegistry 汇总 npm 源相关配置（源、代理、证书校验、配置文件位置）。
//
// 与 node.info 里那一行「npm 源」的区别：这里的重点是「为什么装包慢/装不上」——
// 公司代理、私有 scope 源、strict-ssl 关掉这些都会在这里显形，
// 而 node.info 只给一行 registry 值，出问题时看不出其它三项。
func taskNodeRegistry(ctx context.Context, e *taskExec) (string, error) {
	cfg := e.try(ctx, "npm", "config", "list")
	var b strings.Builder
	kv(&b, "registry", npmField(cfg, "registry"))
	kv(&b, "私有 scope 源", npmField(cfg, "@scope:registry"))
	kv(&b, "http 代理", npmField(cfg, "proxy"))
	kv(&b, "https 代理", npmField(cfg, "https-proxy"))
	kv(&b, "校验 TLS 证书", npmField(cfg, "strict-ssl"))
	kv(&b, "用户配置", e.try(ctx, "npm", "config", "get", "userconfig"))
	return strings.TrimRight(b.String(), "\n") +
		"\n\n换源（改完立即生效，无需重启）：\n" +
		"  国内镜像   npm config set registry https://registry.npmmirror.com\n" +
		"  恢复官方   npm config set registry https://registry.npmjs.org\n" +
		"私有源请用 --scope 只对某个组织生效，不要整体替换 registry。", nil
}

// taskNodeGlobalDir 打开 npm 全局包目录（npm root -g）。
//
// 打开的是「包本体」而不是全局 bin 目录：后者只有一堆 .cmd 垫片，
// 用户想看的是 `npm i -g` 装下来的东西到底放在哪、占多少空间。
func taskNodeGlobalDir(ctx context.Context, e *taskExec) (string, error) {
	dir := strings.TrimSpace(e.try(ctx, "npm", "root", "-g"))
	if dir == "" || strings.HasPrefix(dir, "—") || !filepath.IsAbs(dir) {
		return "", fmt.Errorf("npm 未能给出全局包目录（原始输出：%s）", nonEmpty(dir, "空"))
	}
	if err := platform.RevealInExplorer(dir); err != nil {
		return dir, fmt.Errorf("打开失败: %v", err)
	}
	state := "已打开"
	if !dirExists(dir) {
		state = "该目录尚未创建（还没装过全局包），已打开其上级目录"
	}
	return state + "：\n" + dir, nil
}

func taskNodeCorepackEnable(ctx context.Context, e *taskExec) (string, error) {
	out, err := e.run(ctx, "corepack", "enable")
	if err != nil {
		if strings.Contains(out, "EPERM") || strings.Contains(out, "EACCES") {
			return out, fmt.Errorf("启用失败：没有写权限（便携 Node 目录可能被占用或只读）")
		}
		return out, err
	}
	ver := e.try(ctx, "corepack", "--version")
	return strings.TrimSpace(out + "\n\nCorepack 已启用，版本 " + ver +
		"\n现在项目里 package.json 的 packageManager 字段即可自动切换 pnpm / yarn 版本。"), nil
}

func taskNodeCacheClean(ctx context.Context, e *taskExec) (string, error) {
	out, err := e.run(ctx, "npm", "cache", "clean", "--force")
	if err != nil {
		return out, err
	}
	verify := e.try(ctx, "npm", "cache", "verify")
	return strings.TrimSpace(out + "\n" + verify), nil
}

// ---- Bun ----

func taskBunInfo(ctx context.Context, e *taskExec) (string, error) {
	var b strings.Builder
	kv(&b, "Bun", e.try(ctx, "bun", "--version"))
	kv(&b, "全局 bin", e.try(ctx, "bun", "pm", "bin", "-g"))
	kv(&b, "缓存目录", e.try(ctx, "bun", "pm", "cache"))
	kv(&b, "版本目录", e.binDir)
	return b.String(), nil
}

func taskBunGlobalList(ctx context.Context, e *taskExec) (string, error) {
	out, err := e.run(ctx, "bun", "pm", "ls", "-g")
	return out, err
}

func taskBunCacheClean(ctx context.Context, e *taskExec) (string, error) {
	out, err := e.run(ctx, "bun", "pm", "cache", "rm")
	if err != nil {
		return out, err
	}
	return strings.TrimSpace(out + "\nbun 包缓存已清空。"), nil
}

// ---- Python / pip ----

func taskPythonInfo(ctx context.Context, e *taskExec) (string, error) {
	var b strings.Builder
	kv(&b, "Python", e.try(ctx, "python", "-V"))
	kv(&b, "解释器", e.try(ctx, "python", "-c", "import sys;print(sys.executable)"))
	kv(&b, "site-packages", e.try(ctx, "python", "-c", "import sysconfig;print(sysconfig.get_path('purelib'))"))
	kv(&b, "pip", e.try(ctx, "python", "-m", "pip", "--version"))
	kv(&b, "venv", pythonVenvState(e.binDir))
	kv(&b, "版本目录", e.binDir)
	return b.String(), nil
}

// pythonVenvState 判断该解释器是否带 venv / ensurepip 模块——embeddable 包通常两者皆无，
// 这是「pip 用不了」的最常见原因，直接显示出来比让用户猜要好。
//
// 对 embeddable（无内置 venv）额外显示 virtualenv 状态：
// 引导 pip 时会顺带装上 virtualenv，它是该场景下唯一能建虚拟环境的途径，
// 只报「venv 不可用」会让用户以为完全没法建虚拟环境。
func pythonVenvState(binDir string) string {
	py := firstExe(binDir, "python", "python3")
	if py == "" {
		return "—"
	}
	out := RunVersion(py, "-c", "import importlib.util as u;print('venv' if u.find_spec('venv') else '-', 'ensurepip' if u.find_spec('ensurepip') else '-')")
	if strings.TrimSpace(out) == "" {
		return "—"
	}
	parts := strings.Fields(out)
	if len(parts) != 2 {
		return out
	}
	desc := []string{}
	if parts[0] == "venv" {
		desc = append(desc, "可用")
	} else {
		desc = append(desc, "不可用")
		if pythonHasVirtualenv(py) {
			desc = append(desc, "可用 virtualenv 代替")
		} else {
			desc = append(desc, "执行「引导 pip」后可用 virtualenv 代替")
		}
	}
	if parts[1] == "ensurepip" {
		desc = append(desc, "ensurepip 可用")
	} else {
		desc = append(desc, "ensurepip 不可用")
	}
	return strings.Join(desc, "，")
}

func taskPythonPipList(ctx context.Context, e *taskExec) (string, error) {
	out, err := e.run(ctx, "python", "-m", "pip", "list")
	if err != nil && strings.Contains(out, "No module named pip") {
		return out, fmt.Errorf("该 Python 未安装 pip，可先执行「引导 pip」")
	}
	return out, err
}

// taskPythonSitePackages 打开该解释器的 site-packages 目录。
//
// 路径一律向解释器自己问（sysconfig），不按布局拼：QuickDock 装的是 python.org
// embeddable 便携包，它的 site-packages 在 <版本目录>/Lib/site-packages，
// 与标准发行版（<prefix>/lib/pythonX.Y/site-packages）不一样，按固定规则拼打不开。
func taskPythonSitePackages(ctx context.Context, e *taskExec) (string, error) {
	return e.openPythonDir(ctx, "purelib")
}

// taskPythonScripts 打开该解释器的脚本目录（Windows 上是 Scripts，类 Unix 是 bin）。
//
// 那就是 `pip install` 装出来的命令行工具（pip / uvicorn / mkdocs…）落脚处：
// 用户装完命令找不到时，这里能立刻看清「装进去了但目录不在 PATH 上」这件事。
func taskPythonScripts(ctx context.Context, e *taskExec) (string, error) {
	return e.openPythonDir(ctx, "scripts")
}

// openPythonDir 向解释器问一个 sysconfig 路径并在文件管理器中打开。
func (e *taskExec) openPythonDir(ctx context.Context, key string) (string, error) {
	out, err := e.run(ctx, "python", "-c", "import sysconfig;print(sysconfig.get_path('"+key+"'))")
	dir := strings.TrimSpace(out)
	if err != nil {
		return out, fmt.Errorf("该 Python 无法给出 %s 路径: %v", key, err)
	}
	if dir == "" || !filepath.IsAbs(dir) {
		return out, fmt.Errorf("该 Python 返回的 %s 路径不可用（原始输出：%s）", key, nonEmpty(dir, "空"))
	}
	if err := platform.RevealInExplorer(dir); err != nil {
		return dir, fmt.Errorf("打开失败: %v", err)
	}
	state := "已打开"
	if !dirExists(dir) {
		state = "该目录尚未创建（还没装过包），已打开其上级目录"
	}
	return state + "：\n" + dir, nil
}

// taskPythonEnsurepip 为该解释器引导 pip。
//
// 完整版 Python 自带 pip（或可 ensurepip），一步即成；
// 而 QuickDock 装的是 python.org embeddable 便携包——它既不含 pip 也不含 ensurepip 模块
// （`python -m ensurepip` 必然报 "No module named ensurepip"），
// 且 python3XX._pth 默认把 `import site` 注释掉，导致 site-packages 根本不进 sys.path。
// 故对 embeddable 走专用流程：先修 _pth 启用 site，再下载 get-pip.py 装 pip。
// 详见 python_embed.go。
func taskPythonEnsurepip(ctx context.Context, e *taskExec) (string, error) {
	lay := detectPythonEmbedLayout(e.binDir)
	if lay == nil {
		// 非 embeddable：走标准 ensurepip
		out, err := e.run(ctx, "python", "-m", "ensurepip", "--upgrade")
		if err != nil {
			if strings.Contains(out, "No module named ensurepip") {
				return out, fmt.Errorf("该发行版不含 ensurepip，且不是 embeddable 便携包，请手动安装 pip")
			}
			return out, err
		}
		return strings.TrimSpace(out + "\n\n" + e.try(ctx, "python", "-m", "pip", "--version")), nil
	}
	// embeddable：修 _pth + get-pip.py（多源回退，见 python_embed.go）
	return bootstrapPythonPip(ctx, lay, nil)
}

func taskPythonPipUpgrade(ctx context.Context, e *taskExec) (string, error) {
	out, err := e.run(ctx, "python", "-m", "pip", "install", "--upgrade", "pip")
	return out, err
}

func taskPythonCachePurge(ctx context.Context, e *taskExec) (string, error) {
	out, err := e.run(ctx, "python", "-m", "pip", "cache", "purge")
	return out, err
}

// ---- Go ----

// goRuntime 取出 Go adapter；tasks.go 里需要它的 envBin/goVersionEnv 等版本隔离细节。
func (e *taskExec) goRuntime() (*GoRuntime, error) {
	a, err := e.mgr.adapter(RuntimeGo)
	if err != nil {
		return nil, err
	}
	gr, ok := a.(*GoRuntime)
	if !ok {
		return nil, fmt.Errorf("Go 运行时类型不匹配")
	}
	return gr, nil
}

// goRun 以该版本的 GOENV 执行 go 子命令（与 go.go 的 runGo 等价，但带 ctx 超时）。
func (e *taskExec) goRun(ctx context.Context, g *GoRuntime, args ...string) (string, error) {
	bin, err := g.envBin(e.version)
	if err != nil {
		return "", err
	}
	cmd := sysutil.CommandContext(ctx, bin, args...)
	cmd.Env = g.goVersionEnv(e.version)
	cmd.Dir = e.binDir
	var buf bytes.Buffer
	cmd.Stdout = &buf
	cmd.Stderr = &buf
	err = cmd.Run()
	out := strings.TrimRight(buf.String(), "\r\n")
	if err != nil {
		return out, fmt.Errorf("执行 go %s 失败: %v", strings.Join(args, " "), err)
	}
	return out, nil
}

func taskGoInfo(ctx context.Context, e *taskExec) (string, error) {
	g, err := e.goRuntime()
	if err != nil {
		return "", err
	}
	keys := []string{"GOVERSION", "GOROOT", "GOPATH", "GOMODCACHE", "GOCACHE", "GOBIN", "GOENV", "GOPROXY", "GOSUMDB", "GOFLAGS", "GOOS", "GOARCH", "CGO_ENABLED"}
	var b strings.Builder
	for _, k := range keys {
		v, e2 := e.goRun(ctx, g, "env", k)
		if e2 != nil {
			v = "—（" + e2.Error() + "）"
		}
		if strings.TrimSpace(v) == "" {
			v = "（默认）"
		}
		kv(&b, k, v)
	}
	return b.String(), nil
}

// goBinDir 解析 `go install` 的落点：GOBIN 有值就用它，否则是 GOPATH/bin。
//
// 两条规则都得走，因为 GOBIN 默认是空的——直接读 GOBIN 会得到空串，
// 让人以为「没有 bin 目录」。GOBIN 一旦设置，go 就不再往 GOPATH/bin 装了。
func (e *taskExec) goBinDir(ctx context.Context, g *GoRuntime) (string, error) {
	dir, err := e.goRun(ctx, g, "env", "GOBIN")
	if err != nil {
		return "", err
	}
	if d := strings.TrimSpace(dir); d != "" {
		return d, nil
	}
	gopath, err := e.goRun(ctx, g, "env", "GOPATH")
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(gopath) == "" {
		return "", fmt.Errorf("GOBIN 与 GOPATH 都没有值，无法定位 go install 的落点")
	}
	return filepath.Join(strings.TrimSpace(gopath), "bin"), nil
}

func taskGoBinList(ctx context.Context, e *taskExec) (string, error) {
	g, err := e.goRuntime()
	if err != nil {
		return "", err
	}
	dir, err := e.goBinDir(ctx, g)
	if err != nil {
		return "", err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", fmt.Errorf("读取 %s 失败（该目录可能尚未创建，先 go install 一个工具即可）: %v", dir, err)
	}
	var rows []string
	for _, ent := range entries {
		if ent.IsDir() {
			continue
		}
		name := ent.Name()
		if runtime.GOOS == "windows" && !strings.EqualFold(filepath.Ext(name), ".exe") {
			continue
		}
		info, _ := ent.Info()
		size := int64(0)
		mod := ""
		if info != nil {
			size = info.Size()
			mod = info.ModTime().Format("2006-01-02 15:04")
		}
		rows = append(rows, fmt.Sprintf("%-28s %8.1f MB  %s", name, float64(size)/(1<<20), mod))
	}
	sort.Strings(rows)
	if len(rows) == 0 {
		return fmt.Sprintf("%s\n\n该目录下还没有 go install 安装的工具。", dir), nil
	}
	return dir + "\n\n" + strings.Join(rows, "\n"), nil
}

// taskGoOpenBin 打开 `go install` 的落点目录（GOBIN，或 GOPATH/bin）。
//
// 同一个目录「列出工具」那条任务已经会打印路径，但用户下一步往往是去删旧二进制、
// 或把某个工具拷走——打开目录比复制路径少三步。
func taskGoOpenBin(ctx context.Context, e *taskExec) (string, error) {
	g, err := e.goRuntime()
	if err != nil {
		return "", err
	}
	dir, err := e.goBinDir(ctx, g)
	if err != nil {
		return "", err
	}
	if err := platform.RevealInExplorer(dir); err != nil {
		return dir, fmt.Errorf("打开失败: %v", err)
	}
	state := "已打开"
	if !dirExists(dir) {
		state = "该目录尚未创建（还没 go install 过工具），已打开其上级目录"
	}
	return state + "：\n" + dir, nil
}

func taskGoCleanBuildCache(ctx context.Context, e *taskExec) (string, error) {
	g, err := e.goRuntime()
	if err != nil {
		return "", err
	}
	out, err := e.goRun(ctx, g, "clean", "-cache")
	if err != nil {
		return out, err
	}
	return strings.TrimSpace(out + "\n构建缓存（GOCACHE）已清空。"), nil
}

func taskGoCleanModCache(ctx context.Context, e *taskExec) (string, error) {
	g, err := e.goRuntime()
	if err != nil {
		return "", err
	}
	before, _ := e.goRun(ctx, g, "env", "GOMODCACHE")
	out, err := e.goRun(ctx, g, "clean", "-modcache")
	if err != nil {
		return out, err
	}
	return strings.TrimSpace(out + "\n模块缓存已清空：" + before + "\n下次 go build 会重新下载依赖。"), nil
}

// ---- PHP ----

func taskPHPInfo(ctx context.Context, e *taskExec) (string, error) {
	var b strings.Builder
	kv(&b, "PHP", firstLine(e.try(ctx, "php", "-v")))
	kv(&b, "ini 文件", phpIniPath(ctx, e))
	kv(&b, "扩展目录", e.try(ctx, "php", "-r", "echo ini_get('extension_dir');"))
	kv(&b, "扩展数", phpModuleCount(ctx, e))
	kv(&b, "版本目录", e.binDir)
	return b.String(), nil
}

func phpIniPath(ctx context.Context, e *taskExec) string {
	out, err := e.run(ctx, "php", "--ini")
	if err != nil {
		return "—（" + err.Error() + "）"
	}
	for _, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "Loaded Configuration File") {
			parts := strings.SplitN(line, ":", 2)
			if len(parts) == 2 {
				return strings.TrimSpace(parts[1])
			}
		}
	}
	return "—"
}

func phpModuleCount(ctx context.Context, e *taskExec) string {
	out, err := e.run(ctx, "php", "-m")
	if err != nil {
		return "—"
	}
	n := 0
	// php -m 前后各有 [PHP Modules] / [Zend Modules] 标题与空行，只数真正的模块行。
	for _, line := range strings.Split(out, "\n") {
		l := strings.TrimSpace(line)
		if l == "" || strings.HasPrefix(l, "[") {
			continue
		}
		n++
	}
	return fmt.Sprintf("%d 个（详见「查看已加载扩展」）", n)
}

func taskPHPModules(ctx context.Context, e *taskExec) (string, error) {
	out, err := e.run(ctx, "php", "-m")
	return out, err
}

// ---- Composer ----

// phpExe 定位可用的 php：当前运行时自己的（composer 不会）→ QuickDock 托管的最高版本 → PATH。
func (e *taskExec) phpExe() (string, error) {
	if e.rt == RuntimePHP {
		if p := firstExe(e.binDir, "php"); p != "" {
			return p, nil
		}
	}
	base := filepath.Join(platform.DefaultDataDir(), "runtime/php")
	if entries, err := os.ReadDir(base); err == nil {
		var vers []string
		for _, ent := range entries {
			if ent.IsDir() && fileExists(firstExe(filepath.Join(base, ent.Name()), "php")) {
				vers = append(vers, ent.Name())
			}
		}
		sort.Slice(vers, func(i, j int) bool { return semverLess(vers[j], vers[i]) })
		if len(vers) > 0 {
			return firstExe(filepath.Join(base, vers[0]), "php"), nil
		}
	}
	if p, err := exec.LookPath("php"); err == nil {
		return p, nil
	}
	return "", fmt.Errorf("未找到 php。Composer 需要 PHP 运行：请先在「环境管理 → PHP」安装一个版本")
}

// composerRun 执行 composer.phar 子命令。
func (e *taskExec) composerRun(ctx context.Context, args ...string) (string, error) {
	php, err := e.phpExe()
	if err != nil {
		return "", err
	}
	phar := filepath.Join(e.binDir, "composer.phar")
	if !fileExists(phar) {
		return "", fmt.Errorf("未找到 %s", phar)
	}
	return e.runBin(ctx, php, append([]string{phar}, args...)...)
}

func taskComposerInfo(ctx context.Context, e *taskExec) (string, error) {
	var b strings.Builder
	kv(&b, "Composer", e.composerTry(ctx, "--version"))
	kv(&b, "PHP", e.phpVersionLine(ctx))
	kv(&b, "COMPOSER_HOME", e.composerTry(ctx, "config", "--global", "home"))
	kv(&b, "缓存目录", e.composerTry(ctx, "config", "--global", "cache-dir"))
	kv(&b, "phar", filepath.Join(e.binDir, "composer.phar"))
	return b.String(), nil
}

// phpVersionLine 显示 composer 实际会用到的那份 PHP 的版本（而非 PATH 上碰巧有的）。
func (e *taskExec) phpVersionLine(ctx context.Context) string {
	p, err := e.phpExe()
	if err != nil {
		return "—（" + err.Error() + "）"
	}
	out, _ := e.runBin(ctx, p, "-v")
	if strings.TrimSpace(out) == "" {
		return "—"
	}
	return firstLine(out)
}

// composerTry 信息类子命令的容错版。
func (e *taskExec) composerTry(ctx context.Context, args ...string) string {
	out, err := e.composerRun(ctx, args...)
	if err != nil {
		if strings.TrimSpace(out) != "" {
			return firstLine(out)
		}
		return "—（" + err.Error() + "）"
	}
	if strings.TrimSpace(out) == "" {
		return "—"
	}
	return strings.TrimSpace(out)
}

func taskComposerGlobalList(ctx context.Context, e *taskExec) (string, error) {
	return e.composerRun(ctx, "global", "show")
}

func taskComposerClearCache(ctx context.Context, e *taskExec) (string, error) {
	return e.composerRun(ctx, "clear-cache")
}

// ---- JDK ----

func taskJDKInfo(ctx context.Context, e *taskExec) (string, error) {
	var b strings.Builder
	kv(&b, "java", firstLine(e.try(ctx, "java", "-version")))
	kv(&b, "javac", firstLine(e.try(ctx, "javac", "-version")))
	kv(&b, "JAVA_HOME", nonEmpty(os.Getenv("JAVA_HOME"), "—（未设置，Maven / Gradle 依赖它定位 JDK）"))
	kv(&b, "JDK 目录", filepath.Dir(e.binDir))
	kv(&b, "模块数", jdkModuleCount(ctx, e))
	return b.String(), nil
}

func jdkModuleCount(ctx context.Context, e *taskExec) string {
	out, err := e.run(ctx, "java", "--list-modules")
	if err != nil {
		return "—"
	}
	n := 0
	for _, line := range strings.Split(out, "\n") {
		if strings.TrimSpace(line) != "" {
			n++
		}
	}
	return fmt.Sprintf("%d 个内置模块（java --list-modules 查看）", n)
}

// ---- Nginx ----

// taskNginxConfigTest 校验配置语法（nginx -t）。
// 在版本目录里执行，nginx 才会以它为 prefix 找到 conf/nginx.conf——
// 这也是命令行里最容易踩的坑：在别的目录执行 nginx -t 会报找不到配置文件。
func taskNginxConfigTest(ctx context.Context, e *taskExec) (string, error) {
	out, err := e.run(ctx, "nginx", "-t")
	if err != nil {
		return out, fmt.Errorf("配置校验未通过（详见上方输出）")
	}
	return strings.TrimSpace(out + "\n\n配置语法正常。改动配置后记得重启或 reload 使其生效。"), nil
}

// taskNginxVersionDetail 输出 nginx -V 的编译参数，排查模块是否编译进去时用。
func taskNginxVersionDetail(ctx context.Context, e *taskExec) (string, error) {
	return e.run(ctx, "nginx", "-V")
}

// taskNginxReload 让运行中的 nginx 重读配置（nginx -s reload）。
//
// 与「停止 + 启动」的区别：reload 只是给 master 发信号让它起新 worker、退旧 worker，
// 已建立的连接不中断、不丢请求。改完 conf 后这是正确做法，停/启反而会打断在线用户。
// 必须在版本目录（= binDir）里执行：nginx 靠 prefix 找 conf/nginx.pid，换个目录就找不到。
func taskNginxReload(ctx context.Context, e *taskExec) (string, error) {
	out, err := e.run(ctx, "nginx", "-s", "reload")
	if err != nil {
		// 最常见的两种失败：服务根本没跑（没有 pid 文件）、配置有语法错误。
		// 后者可以先点「校验配置」看到具体行号，所以提示里点一句。
		return out, fmt.Errorf("重载失败：Nginx 可能未在运行；若正在运行则多半是配置有语法错误（先执行「校验配置」）")
	}
	msg := "配置已重载，改动即刻生效（已有连接不中断）。"
	if strings.TrimSpace(out) != "" {
		msg = out + "\n\n" + msg
	}
	return strings.TrimSpace(msg), nil
}

// ---- Apache ----

// taskApacheReload 让 Apache 应用新配置。
//
// 名义上是「重载」，实现是 Stop + Start：Windows 上 `httpd -k graceful` 走的是
// Windows 服务控制管理器，而 QuickDock 是以前台进程方式拉起 httpd 的，-k 找不到
// 服务会直接失败。干脆按最可靠的方式做，代价是连接会断一下。
func taskApacheReload(ctx context.Context, e *taskExec) (string, error) {
	var logs []string
	onLog := func(s string) { logs = append(logs, s) }
	_ = ctx // 停止/启动由 Manager 内部按各自超时处理，这里不额外压 ctx 截止时间
	if err := e.mgr.Restart(RuntimeApache, e.version, onLog); err != nil {
		return strings.Join(logs, "\n"), err
	}
	return strings.TrimSpace(strings.Join(logs, "\n") + "\n\nApache 已重启，配置已生效。"), nil
}

// ---- Strata ----

// --- Strata ---

// strataAdapter 取 Strata 适配器（tasks.go 里几个任务都要它的 runCLI / 配置读取）。
func (e *taskExec) strataAdapter() (*StrataRuntime, error) {
	a, err := e.mgr.adapter(RuntimeStrata)
	if err != nil {
		return nil, err
	}
	sr, ok := a.(*StrataRuntime)
	if !ok {
		return nil, fmt.Errorf("Strata 运行时类型不匹配")
	}
	return sr, nil
}

// taskStrataAPIKey 打印当前实例的 API Key。
//
// 为什么要从控制端问而不是自己拼：Key 由 launch 生成并保存在运行实例的配置里
// （`launch --show-key` 就是读它），也可能来自 setup.py 写的 strata-<model>.json。
// 环境页的 AI 接入是直接把这个 Key 写进档案的，用户想手动配其它客户端时才需要看到它。
//
// 未启动过时 `--show-key` 会返回 `strata: There is no API key for that launch.`
// （退出码 5），这句必须翻成「为什么没有」而不是把原文丢给用户。
func taskStrataAPIKey(_ context.Context, e *taskExec) (string, error) {
	sr, err := e.strataAdapter()
	if err != nil {
		return "", err
	}
	// 与 Start 传同一套参数：conf 里点名了 STRATA_MODEL 时，--show-key 才能匹配到
	// setup.py 为该模型保存的 Key。多带的 --family 不影响 show-key 分支。
	args := append(sr.launchArgs(sr.port(e.version), sr.strataConf(e.version)), "--show-key")
	out, callErr := sr.runCLI(30*time.Second, args...)
	text := strings.TrimSpace(string(out))
	if strings.Contains(text, "There is no API key") {
		return text, fmt.Errorf("当前没有可用的 API Key：Key 随运行实例保存，需要先启动过一次服务；" +
			"若是 setup.py 配置的模型，还需在 strata.conf 里用 STRATA_MODEL 点名它")
	}
	if callErr != nil {
		if hint := strataFailureText(text); hint != "" {
			return text, fmt.Errorf("%s", hint)
		}
		return text, fmt.Errorf("读取 API Key 失败，详见上方输出")
	}
	if text == "" {
		return "", fmt.Errorf("strata 没有返回任何 Key")
	}
	return text + "\n\n服务地址：http://127.0.0.1:" + fmt.Sprint(sr.port(e.version)) + "/v1\n" +
		"OpenAI 兼容客户端填这一对（Base URL + Key）即可；本机调用可留空 Key（未开鉴权时）。", nil
}

// taskStrataDoctor 组件体检（`strata doctor`）：只读，检查已装引擎组件是否齐全。
//
// 与「演算当前配置」互补：演算回答「这机器能不能跑、要下多少」，
// 体检回答「已经装下来的东西有没有坏/缺」——引擎被误删、杀软隔离、半截下载都在这里显形。
func taskStrataDoctor(_ context.Context, e *taskExec) (string, error) {
	sr, err := e.strataAdapter()
	if err != nil {
		return "", err
	}
	out, callErr := sr.runCLI(90*time.Second, "doctor")
	text := strings.TrimSpace(string(out))
	if text == "" {
		text = "（strata doctor 没有输出任何内容）"
	}
	if callErr != nil {
		if hint := strataFailureText(text); hint != "" {
			return text, fmt.Errorf("%s", hint)
		}
		return text, fmt.Errorf("体检未通过，详见上方输出")
	}
	return text + "\n\n以上为只读检查，未改动任何文件。" +
		"若出现 `info: PROFILE_NOT_SELECTED`，表示还没选定运行配置，模型相关项被跳过——先启动一次即可。", nil
}

// taskStrataModelDir 打开模型/引擎实际落盘的目录。
//
// 目录规则在控制端里（settings 里改过的位置 → 桌面版目录 → 含模型的 Documents/Strata
// → 安装旁默认），Go 侧重算一份必然与它漂移，所以直接让控制端自己算：
// `strata.conf` 里点名了 STRATA_DATA_DIR 就以它为准，否则问 discovery.data_dir。
func taskStrataModelDir(_ context.Context, e *taskExec) (string, error) {
	sr, err := e.strataAdapter()
	if err != nil {
		return "", err
	}
	dir := strings.TrimSpace(sr.strataConf(e.version)["STRATA_DATA_DIR"])
	src := "strata.conf 里的 STRATA_DATA_DIR"
	if dir == "" {
		out, callErr := sr.runPython(45*time.Second,
			"from pathlib import Path\n"+
				"from strata_control import discovery\n"+
				"print(discovery.data_dir(Path.home() / 'Strata')[0])")
		if callErr != nil {
			return strings.TrimSpace(string(out)), fmt.Errorf("无法推算模型目录：该安装没有自带 Python，" +
				"可在 strata.conf 里显式设置 STRATA_DATA_DIR 后再打开")
		}
		dir = strings.TrimSpace(string(out))
		src = "控制端按自身规则算出的位置"
	}
	if dir == "" {
		return "", fmt.Errorf("控制端没有给出模型目录")
	}
	if err := platform.RevealInExplorer(dir); err != nil {
		return dir, fmt.Errorf("打开失败: %v", err)
	}
	state := "已打开"
	if !dirExists(dir) {
		state = "该目录尚未创建（引擎与模型还没下载），已打开其上级目录"
	}
	return state + "（" + src + "）：\n" + dir +
		"\n\n注意：模型常与 Strata 桌面版共用同一个目录，看到已有模型不必重复下载。", nil
}

// taskStrataPlan 用 `strata launch --plan` 演算当前配置能否在本机跑起来。
//
// 这是接入 Strata 后唯一「在下载之前」就能给出答案的操作：它按 strata.conf 里的
// 家族/型号/端口做一次纯计算，报出「用哪个模型、要下多少 GB、磁盘够不够」，
// 不下载任何东西、也不占用端口。显卡太老导致自动挑不出模型时，也是靠它拿到
// 「点名一个更小的组合能不能跑」的结论。
func taskStrataPlan(_ context.Context, e *taskExec) (string, error) {
	sr, err := e.strataAdapter()
	if err != nil {
		return "", err
	}
	// 与 Start 完全同一套参数（launchArgs），这样演算结论才对得上真实启动；
	// 只多一个 --plan。它不会下载，但首次仍要读一遍清单，给 90 秒足够。
	args := append(sr.launchArgs(sr.port(e.version), sr.strataConf(e.version)), "--plan")
	out, callErr := sr.runCLI(90*time.Second, args...)
	text := strings.TrimSpace(string(out))
	if text == "" {
		text = "（strata 没有输出任何内容）"
	}
	if callErr != nil {
		// launch 把「跑不了」的原因放在 stderr 的一行 `strata: …` 里，
		// 正是 strataFailureText 认的那一类；认不出来就退回首行。
		if hint := strataFailureText(text); hint != "" {
			return text, fmt.Errorf("%s", hint)
		}
		return text, fmt.Errorf("演算失败，详见上方输出")
	}
	return text + "\n\n以上为 launch --plan 的演算结果：只判断这台机器能不能跑、要下载多少，" +
		"未下载任何文件、也未占用端口。确认没问题再点「启动」。", nil
}

// ---- OpenList ----

// taskOpenListResetAdmin 重置管理员密码（忘密码时唯一的自救途径）。
//
// 细节全在 openlist.go 的 resetAdminPassword：它负责先停服务（admin set 要独占
// sqlite）、生成新密码、写回密码库，最后把原本在跑的服务重新拉起来。
func taskOpenListResetAdmin(ctx context.Context, e *taskExec) (string, error) {
	a, err := e.mgr.adapter(RuntimeOpenList)
	if err != nil {
		return "", err
	}
	o, ok := a.(*OpenListRuntime)
	if !ok {
		return "", fmt.Errorf("OpenList 运行时类型不匹配")
	}
	return o.resetAdminPassword(ctx)
}

// ---- Git ----

// taskGitIdentity 列出 git 全局身份与影响提交/拉取的常用全局配置。
//
// 全部读 `git config --global`（不是 --system、也不是某个仓库的 --local）：
// 用户在这里要确认的是「我提交时装的是谁」，那是全局/仓库两层共同决定的，
// 而仓库层由项目自己管，不该由环境页改。
func taskGitIdentity(ctx context.Context, e *taskExec) (string, error) {
	cfg := func(key, missing string) string {
		// 用 e.run 而不是 e.try：git config 对「未设置」的键返回退出码 1 且没有输出，
		// e.try 会把它包装成「执行失败」，看起来像 git 坏了，其实只是没配。
		out, _ := e.run(ctx, "git", "config", "--global", key)
		if v := strings.TrimSpace(out); v != "" {
			return v
		}
		return missing
	}
	var b strings.Builder
	kv(&b, "git", firstLine(e.try(ctx, "git", "--version")))
	kv(&b, "user.name", cfg("user.name", "—（未设置，git commit 会被拒绝）"))
	kv(&b, "user.email", cfg("user.email", "—（未设置，git commit 会被拒绝）"))
	kv(&b, "credential.helper", cfg("credential.helper", "—（未配置，每次推送都会问密码）"))
	kv(&b, "core.autocrlf", cfg("core.autocrlf", "—（默认 false）"))
	kv(&b, "core.quotepath", cfg("core.quotepath", "—（默认 true，中文文件名显示为转义）"))
	kv(&b, "http.proxy", cfg("http.proxy", "—（未设置，走系统代理/直连）"))
	kv(&b, "pull.rebase", cfg("pull.rebase", "—（默认 merge）"))
	kv(&b, "init.defaultBranch", cfg("init.defaultBranch", "—（取决于 git 版本，新版本为 master）"))
	kv(&b, "全局配置文件", gitGlobalConfigPath(ctx, e))
	return b.String(), nil
}

// gitSSHDir 返回 ~/.ssh 并按需创建（0700，与 OpenSSH 自己的要求一致）。
func gitSSHDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("无法定位用户主目录: %v", err)
	}
	dir := filepath.Join(home, ".ssh")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("创建 %s 失败: %v", dir, err)
	}
	return dir, nil
}

// taskGitSSHKey 生成一把 ed25519 密钥并打印公钥。
//
// 只在 id_ed25519 不存在时动手：ssh-keygen 遇到同名文件会停下来问
// 「Overwrite (y/n)?」，在无人值守的子进程里那等于挂到超时；
// 而且覆盖私钥是不可逆的，已有密钥一律原样返回并说明怎么换。
//
// 注释用 git 全局邮箱（没配就写 quickdock）：GitHub 上多把 key 时，
// 一眼能从注释认出这把是哪个身份生成的。
func taskGitSSHKey(ctx context.Context, e *taskExec) (string, error) {
	dir, err := gitSSHDir()
	if err != nil {
		return "", err
	}
	key := filepath.Join(dir, "id_ed25519")
	if fileExists(key) {
		pub := ""
		if b, rerr := os.ReadFile(key + ".pub"); rerr == nil {
			pub = strings.TrimSpace(string(b))
		}
		msg := "已存在私钥，未做任何改动：\n" + key
		if pub != "" {
			msg += "\n\n对应公钥：\n" + pub
		}
		return msg + "\n\n如需换一把新钥匙：先备份并删除上述 id_ed25519 / id_ed25519.pub，再执行本操作。", nil
	}
	comment := ""
	if out, cerr := e.run(ctx, "git", "config", "--global", "user.email"); cerr == nil {
		comment = strings.TrimSpace(out)
	}
	if comment == "" {
		comment = "quickdock"
	}
	out, err := e.run(ctx, "ssh-keygen", "-t", "ed25519", "-C", comment, "-N", "", "-f", key)
	if err != nil {
		if strings.Contains(out, "command not found") || strings.Contains(out, "不是内部或外部命令") {
			return out, fmt.Errorf("系统里没有 ssh-keygen。安装 Windows 可选功能「OpenSSH 客户端」，或补齐 Git 的完整版（便携 MinGit 不含 ssh）")
		}
		return out, err
	}
	pub := ""
	if b, rerr := os.ReadFile(key + ".pub"); rerr == nil {
		pub = strings.TrimSpace(string(b))
	}
	msg := strings.TrimSpace(out) + "\n\n已生成：" + key
	if pub != "" {
		msg += "\n\n公钥（整段复制到 GitHub → Settings → SSH and GPG keys → New SSH key）：\n" + pub
	}
	return msg + "\n\n验证连通：ssh -T git@github.com（首次会问是否信任主机，输 yes）", nil
}

// taskGitSSHDir 打开 ~/.ssh（不存在就创建）。
//
// 用户来这里一般是三件事：贴公钥、给私钥设权限、看 config 里配了哪些 Host。
// 目录不存在时创建比「打开父目录」有用——下一步他就是要往里放东西。
func taskGitSSHDir(_ context.Context, _ *taskExec) (string, error) {
	dir, err := gitSSHDir()
	if err != nil {
		return "", err
	}
	if err := platform.RevealInExplorer(dir); err != nil {
		return dir, fmt.Errorf("打开失败: %v", err)
	}
	return "已打开：\n" + dir + "\n\nWindows 上私钥权限过宽会被 ssh 拒绝（UNPROTECTED PRIVATE KEY）：" +
		"右键私钥 → 属性 → 安全 → 高级 → 停用继承，只保留当前用户。", nil
}

// gitGlobalConfigPath 取全局配置文件位置（~/.gitconfig 或 XDG 路径）。
// `--show-origin --list` 的第一行形如 `file:C:/Users/x/.gitconfig\tuser.name=...`，
// 只取冒号后的文件路径；拿不到就退回用户主目录下的 .gitconfig。
func gitGlobalConfigPath(ctx context.Context, e *taskExec) string {
	out, err := e.run(ctx, "git", "config", "--global", "--show-origin", "--list")
	if err == nil {
		for _, line := range strings.Split(out, "\n") {
			if !strings.HasPrefix(line, "file:") {
				continue
			}
			rest := strings.TrimPrefix(line, "file:")
			if i := strings.IndexAny(rest, "\t"); i > 0 {
				return strings.TrimSpace(rest[:i])
			}
		}
	}
	if home, herr := os.UserHomeDir(); herr == nil {
		return filepath.Join(home, ".gitconfig")
	}
	return "—"
}

// ---- OCR ----

// taskOCRModels 列 OCR 的引擎可用性与模型资产落地情况（含占用）。
//
// 为什么值得单独一条：OCR 面板只说「已就绪 / 未就绪」，不告诉用户装了什么、
// 缺哪几个文件、占了多少盘。Paddle 那条链路是「检测 + 识别 + 词表 + onnxruntime 库」
// 四件套，合计数百 MB，清盘和排查「为什么识别报错」时都得看这个清单。
//
// 它是 standalone 任务：OCR 是随主程序分发的内建能力，没有 exe 目录，
// 也不能要求「已装版本」——模型还没下载时恰恰最需要看这份清单。
func taskOCRModels(_ context.Context, _ *taskExec) (string, error) {
	st := ocr.Default.Status()
	dir := nonEmpty(st.ModelDir, ocr.ModelDir())
	var b strings.Builder
	kv(&b, "当前引擎", string(st.Current))
	kv(&b, "模型目录", dir)
	kv(&b, "模型状态", map[bool]string{true: "已就绪", false: "未下载完整（在 OCR 面板点「下载模型」）"}[st.ModelsReady])
	for _, eng := range st.Engines {
		state := "不可用"
		if eng.Available {
			state = "可用"
		}
		kv(&b, "引擎 "+string(eng.ID), state+"　"+eng.Detail)
	}

	type row struct {
		rel  string
		size int64
	}
	var rows []row
	_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		info, ierr := d.Info()
		if ierr != nil {
			return nil
		}
		rel, _ := filepath.Rel(dir, p)
		rows = append(rows, row{filepath.ToSlash(rel), info.Size()})
		return nil
	})
	if len(rows) == 0 {
		kv(&b, "占用", "0 MB（还没有下载任何模型）")
		return b.String(), nil
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].rel < rows[j].rel })
	kv(&b, "占用", fmt.Sprintf("%.1f MB", float64(dirSize(dir))/(1<<20)))
	b.WriteString("\n文件：\n")
	for _, r := range rows {
		b.WriteString(fmt.Sprintf("  %-42s %8.1f MB\n", r.rel, float64(r.size)/(1<<20)))
	}
	return strings.TrimRight(b.String(), "\n") +
		"\n\nPaddle 模型固定为中文检测 + 识别；原生引擎的语言取决于系统已装的 OCR 语言包" +
		"（Windows：设置 → 时间和语言 → 语言 → 语言选项 → 光学字符识别）。", nil
}

// ---- 通用：打开数据目录 ----

// taskOpenDataDir 在系统文件管理器里打开该运行时的数据目录。
//
// 之所以值得单独做一条：数据库/对象存储的「数据到底放哪了」是环境页最常被问的问题，
// 而 DataDirProvider 早就存在（卸载清理用它），却从未在前端暴露过。
// 不预建目录：MySQL/PG 的空 data 目录会被自己的初始化逻辑误判成「已初始化」，
// 打开一个不存在的路径时 RevealInExplorer 会退回父目录，信息量已经够。
func taskOpenDataDir(_ context.Context, e *taskExec) (string, error) {
	a, err := e.mgr.adapter(e.rt)
	if err != nil {
		return "", err
	}
	dd, ok := a.(DataDirProvider)
	if !ok {
		return "", fmt.Errorf("%s 没有可定位的数据目录", DisplayName(e.rt))
	}
	dir := strings.TrimSpace(dd.DataDir(e.version))
	if dir == "" {
		return "", fmt.Errorf("未能解析 %s %s 的数据目录", DisplayName(e.rt), e.version)
	}
	if err := platform.RevealInExplorer(dir); err != nil {
		return dir, fmt.Errorf("打开失败: %v", err)
	}
	state := "已打开"
	if !fileExists(dir) && !dirExists(dir) {
		state = "该路径尚未创建，已打开其上级目录"
	}
	return state + "：\n" + dir, nil
}

func nonEmpty(v, fallback string) string {
	if strings.TrimSpace(v) == "" {
		return fallback
	}
	return v
}

// ---- 通用：环境自检 ----

// checkupTaskID 「环境自检」的通用任务 id（点换下划线后即 i18n 键 task_common_checkup）。
const checkupTaskID = "common.checkup"

// taskCheckup 把「装了但用不了」的几类常见原因一次性查清并摊开。
//
// 存在的理由是环境页最常被问的两句话：「我装好了，为什么终端里敲不出来」和
// 「服务起不来，是配置还是端口」。这些答案散在四处——版本目录、系统 PATH、
// 端口占用、配置校验——每一项都有现成的实现，只是从没被聚到一起过。
//
// 只报「事实 + 下一步」，不做自动修复：自检应该可反复点，改坏东西的代价远高于省一次点击。
func taskCheckup(_ context.Context, e *taskExec) (string, error) {
	a, err := e.mgr.adapter(e.rt)
	if err != nil {
		return "", err
	}
	ver := e.version

	var b strings.Builder
	b.WriteString(DisplayName(e.rt) + "  " + ver + "\n\n")

	okCount, warnCount := 0, 0
	put := func(status, label, detail string) {
		icon := "—"
		switch status {
		case "ok":
			icon, okCount = "✓", okCount+1
		case "warn":
			icon, warnCount = "!", warnCount+1
		}
		kv(&b, label, icon+" "+detail)
	}

	exe := a.ExeFor(ver)

	// 1) 程序文件：所有问题的根。文件被拦（杀毒）、被手动删、目录搬走都表现为这一项。
	exists := false
	switch {
	case exe == "":
		put("skip", "程序文件", "该运行时没有独立可执行文件")
	case fileExists(exe):
		exists = true
		put("ok", "程序文件", exe)
	default:
		put("warn", "程序文件", "缺失 "+exe+"（可能被杀毒拦下或手动删过，建议重装该版本）")
	}

	// 2) 系统 PATH：决定「终端里能不能直接敲命令」。指向别的版本时会静默用错版本，
	//    这是最容易被误判成「装了没用」的一种。
	if !exists {
		put("skip", "系统 PATH", "程序文件不在，先解决上一项")
	} else {
		pathVal, _ := sysReadPath()
		entries := splitSystemPath(pathVal)
		// 候选目录取两个：可执行文件所在目录，以及适配器登记的 bin 目录。
		// 两者不总是同一个——strata 这类控制端的 Install.Path 是安装根，
		// 真正该进 PATH 的是 <root>/bin；只比一个会漏判或报错目录。
		cands := []string{filepath.Dir(exe)}
		if b := versionBinDir(a, ver); b != "" && b != cands[0] {
			cands = append(cands, b)
		}
		hit := ""
		for _, c := range cands {
			if entries[strings.ToLower(filepath.Clean(c))] {
				hit = c
				break
			}
		}
		if hit != "" {
			put("ok", "系统 PATH", "已包含 "+hit)
		} else {
			put("warn", "系统 PATH", "不含 "+strings.Join(cands, " 或 ")+"——在终端里可能敲不到这个版本（点行上的终端图标可写入）")
		}
	}

	// 3) 端口：服务类运行时才有。「进程在跑但端口不通」与「根本没启动」是两回事，
	//    前者多半是在初始化或配置写错了端口，后者只是没启动，不该报成问题。
	if sc, isSvc := a.(ServiceController); isSvc {
		port := sc.DefaultPort()
		switch {
		case port <= 0:
			put("skip", "监听端口", "该运行时没有监听端口")
		case isPortOpen(port):
			who := "占用进程未知"
			if pid := findListenPID(port); pid != 0 {
				who = fmt.Sprintf("PID %d", pid)
				if img := processExePath(pid); img != "" {
					who += " · " + filepath.Base(img)
				}
			}
			put("ok", "监听端口", fmt.Sprintf("%d 已在监听（%s）", port, who))
		case svcMgr.running(e.rt):
			put("warn", "监听端口", fmt.Sprintf("%d 未监听，但进程还在——可能仍在初始化，等一会儿再刷新；一直这样就看日志", port))
		default:
			put("skip", "监听端口", fmt.Sprintf("%d 未监听（服务未运行）", port))
		}
	} else {
		put("skip", "监听端口", "该运行时不管理服务")
	}

	// 4) 配置文件：存在性 + 能否解析。能校验的（nginx/apache/caddy）直接跑一次，
	//    这是「改完配置起不来」最快的一道判断。
	if cp, isCfg := a.(ConfigProvider); isCfg {
		p := cp.ConfigPath(ver)
		switch {
		case p == "" || !fileExists(p):
			put("warn", "配置文件", "缺失 "+nonEmpty(p, "（未提供路径）")+"，首次启动通常会自动生成")
		default:
			if v, isVal := a.(ConfigValidator); isVal {
				if err := v.ValidateConfig(ver); err != nil {
					put("warn", "配置文件", firstLine(err.Error())+"（"+p+"）")
				} else {
					put("ok", "配置文件", p+"（校验通过）")
				}
			} else {
				put("ok", "配置文件", p)
			}
		}
	} else {
		put("skip", "配置文件", "该运行时没有可在此编辑的配置文件")
	}

	// 5) 日志：只回答「在哪」，并给出是否存在——腾出「日志文件是不是压根没生成」这件事。
	if _, isLog := a.(LogProvider); isLog {
		if lp, ok := a.(logPathProvider); ok {
			p := lp.LogPath(ver)
			if fi, statErr := os.Stat(p); statErr == nil {
				size := fmt.Sprintf("%.1f KB", float64(fi.Size())/1024)
				if fi.Size() >= 1<<20 {
					size = fmt.Sprintf("%.1f MB", float64(fi.Size())/(1<<20))
				}
				put("ok", "运行日志", fmt.Sprintf("%s（%s，最后更新 %s）", p, size, fi.ModTime().Format("01-02 15:04")))
			} else {
				put("skip", "运行日志", "尚未生成（还没通过 QuickDock 启动过）")
			}
		} else {
			put("ok", "运行日志", "可读取（该适配器不提供文件路径）")
		}
	} else {
		put("skip", "运行日志", "该运行时没有落盘日志")
	}

	b.WriteString("\n")
	summary := fmt.Sprintf("%d 项正常", okCount)
	if warnCount > 0 {
		summary += fmt.Sprintf("，%d 项需要处理", warnCount)
	} else {
		summary += "，没有发现问题"
	}
	kv(&b, "结论", summary)
	return b.String(), nil
}

// ---- aria2 ----

// taskAria2RPC 输出 RPC 地址与密钥。
//
// 这些值下载器页里也有，但用户来这儿问的多半是「我要把地址填进 AriaNg / 别的
// aria2 前端，secret 在哪」。密钥就是本地配置里的明文（远程模式下是对端凭据），
// 页面向本机使用者显示，照实给出即可。
func taskAria2RPC(_ context.Context, _ *taskExec) (string, error) {
	cfg, err := aria2.LoadConfig()
	if err != nil {
		return "", fmt.Errorf("读取 aria2 配置失败: %v", err)
	}
	var b strings.Builder
	secret := cfg.Secret
	if cfg.IsRemote() {
		kv(&b, "模式", "远程（连另一台机器上的 aria2）")
		secret = cfg.RemoteSecret
	} else {
		kv(&b, "模式", "本机托管（由 QuickDock 拉起）")
	}
	kv(&b, "RPC 地址", cfg.RPCBase())
	kv(&b, "WebSocket", cfg.WSBase())
	if strings.TrimSpace(secret) == "" {
		kv(&b, "密钥", "未设置（只监听本机时可不设；一旦暴露到局域网必须设）")
	} else {
		kv(&b, "密钥", secret)
	}
	b.WriteString("\n把「RPC 地址 + 密钥」填进 AriaNg 或其它 aria2 前端即可连上。\n")
	b.WriteString("改密钥请走下载器页的设置，两边会同步写回同一份配置。\n")
	return b.String(), nil
}

// taskAria2Stat 通过 RPC 取一次全局状态：这是唯一能回答「现在到底有没有在下载、
// 速度多少」的地方——日志里只有 WARN/ERROR，看不到进度。
func taskAria2Stat(ctx context.Context, _ *taskExec) (string, error) {
	cfg, err := aria2.LoadConfig()
	if err != nil {
		return "", fmt.Errorf("读取 aria2 配置失败: %v", err)
	}
	c := aria2.NewClient(cfg)
	pingCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	if err := c.Ping(pingCtx); err != nil {
		if aria2.IsTransportError(err) {
			return "", fmt.Errorf("连不上 aria2（端口 %d 没有应答），先在环境页或下载器页启动它", cfg.Port)
		}
		return "", fmt.Errorf("aria2 有应答但拒绝了请求（密钥不符？）：%v", err)
	}
	st, err := c.GetGlobalStat()
	if err != nil {
		return "", err
	}
	var b strings.Builder
	kv(&b, "下载速度", aria2Rate(st.DownloadSpeed))
	kv(&b, "上传速度", aria2Rate(st.UploadSpeed))
	kv(&b, "活动任务", nonEmpty(st.NumActive, "0"))
	kv(&b, "等待中", nonEmpty(st.NumWaiting, "0"))
	kv(&b, "本次已停止", nonEmpty(st.NumStopped, "0"))
	kv(&b, "累计完成", nonEmpty(st.NumStoppedTotal, "0"))
	return b.String(), nil
}

// aria2Rate 把 aria2 返回的「字节/秒」字符串转成可读速率。
func aria2Rate(v string) string {
	n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
	if err != nil || n <= 0 {
		return "0 B/s"
	}
	units := []string{"B/s", "KB/s", "MB/s", "GB/s"}
	f, i := float64(n), 0
	for f >= 1024 && i < len(units)-1 {
		f /= 1024
		i++
	}
	if i == 0 {
		return fmt.Sprintf("%d %s", n, units[i])
	}
	return fmt.Sprintf("%.1f %s", f, units[i])
}

// taskAria2DownloadDir 打开下载目录。
func taskAria2DownloadDir(_ context.Context, _ *taskExec) (string, error) {
	cfg, err := aria2.LoadConfig()
	if err != nil {
		return "", fmt.Errorf("读取 aria2 配置失败: %v", err)
	}
	dir := strings.TrimSpace(cfg.DownloadDir)
	if dir == "" {
		return "", fmt.Errorf("尚未设置下载目录，请在下载器页的设置里指定")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", fmt.Errorf("创建目录失败: %v", err)
	}
	if err := platform.RevealInExplorer(dir); err != nil {
		return dir, fmt.Errorf("打开失败: %v", err)
	}
	return "已打开：" + dir, nil
}

// ---- Redis ----

// redisConn 是一次连接要用的参数。
//
// 端口与口令都取自该版本的 redis.conf：写死 6379/无密码的话，用户改过配置就会
// 得到「服务明明在跑却连不上」——而这恰好是来自检的人最想弄明白的事。
type redisConn struct {
	host string
	port int
	pass string
}

func (e *taskExec) redisConn() (redisConn, error) {
	a, err := e.mgr.adapter(RuntimeRedis)
	if err != nil {
		return redisConn{}, err
	}
	r, ok := a.(*RedisRuntime)
	if !ok {
		return redisConn{}, fmt.Errorf("Redis 运行时类型不匹配")
	}
	conn := redisConn{host: "127.0.0.1", port: r.configPort(e.version)}
	if data, err := os.ReadFile(r.ConfigPath(e.version)); err == nil {
		for _, line := range strings.Split(string(data), "\n") {
			line = strings.TrimSpace(line)
			if strings.HasPrefix(line, "#") {
				continue
			}
			if v, ok := strings.CutPrefix(line, "requirepass "); ok {
				conn.pass = strings.TrimSpace(v)
			}
		}
	}
	return conn, nil
}

// redisCLI 执行一条 redis-cli 命令（口令存在时才带 -a，避免空参数）。
func (e *taskExec) redisCLI(ctx context.Context, conn redisConn, args ...string) (string, error) {
	full := []string{"-h", conn.host, "-p", strconv.Itoa(conn.port), "--no-auth-warning"}
	if conn.pass != "" {
		full = append(full, "-a", conn.pass)
	}
	return e.run(ctx, "redis-cli", append(full, args...)...)
}

// taskRedisInfo 只挑 INFO 里真正有人看的字段。
//
// 全量 INFO 有上百行、十几 KB，塞进任务弹窗只会被截断；而排查内存、连接数、
// 命中率这些问题只需要其中一小撮，所以按段筛而不是原样透出。
func taskRedisInfo(ctx context.Context, e *taskExec) (string, error) {
	conn, err := e.redisConn()
	if err != nil {
		return "", err
	}
	out, err := e.redisCLI(ctx, conn, "INFO")
	if err != nil {
		return out, err
	}
	var b strings.Builder
	vals := map[string]string{}
	var keyspace []string
	section := ""
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "#") {
			section = strings.TrimSpace(strings.TrimPrefix(line, "#"))
			continue
		}
		if section == "Keyspace" {
			keyspace = append(keyspace, line)
			continue
		}
		if k, v, ok := strings.Cut(line, ":"); ok {
			vals[k] = v
		}
	}
	for _, it := range []struct{ key, label string }{
		{"redis_version", "版本"},
		{"redis_mode", "模式"},
		{"tcp_port", "监听端口"},
		{"os", "系统"},
		{"uptime_in_days", "已运行(天)"},
		{"connected_clients", "当前连接"},
		{"blocked_clients", "阻塞连接"},
		{"used_memory_human", "内存占用"},
		{"used_memory_peak_human", "内存峰值"},
		{"maxmemory_human", "内存上限"},
		{"instantaneous_ops_per_sec", "瞬时OPS"},
		{"total_commands_processed", "累计命令"},
		{"keyspace_hits", "命中次数"},
		{"keyspace_misses", "未命中次数"},
		{"evicted_keys", "被逐出键"},
		{"expired_keys", "已过期键"},
	} {
		if v, ok := vals[it.key]; ok && v != "" {
			kv(&b, it.label, v)
		}
	}
	if hits, e1 := strconv.ParseFloat(vals["keyspace_hits"], 64); e1 == nil {
		if miss, e2 := strconv.ParseFloat(vals["keyspace_misses"], 64); e2 == nil && hits+miss > 0 {
			kv(&b, "命中率", fmt.Sprintf("%.1f%%", hits/(hits+miss)*100))
		}
	}
	if len(keyspace) > 0 {
		kv(&b, "键空间", strings.Join(keyspace, "  "))
	}
	return b.String(), nil
}

// taskRedisDBSize 报告当前库的键数。
func taskRedisDBSize(ctx context.Context, e *taskExec) (string, error) {
	conn, err := e.redisConn()
	if err != nil {
		return "", err
	}
	out, err := e.redisCLI(ctx, conn, "DBSIZE")
	if err != nil {
		return out, err
	}
	var b strings.Builder
	kv(&b, "当前库键数", nonEmpty(strings.TrimSpace(out), "0"))
	kv(&b, "连接", fmt.Sprintf("redis://%s:%d/0", conn.host, conn.port))
	return b.String(), nil
}

// taskRedisURL 给出可直接粘进客户端/代码的连接串。
func taskRedisURL(_ context.Context, e *taskExec) (string, error) {
	conn, err := e.redisConn()
	if err != nil {
		return "", err
	}
	var b strings.Builder
	if conn.pass == "" {
		kv(&b, "连接串", fmt.Sprintf("redis://%s:%d/0", conn.host, conn.port))
		kv(&b, "口令", "未设置 requirepass（本机默认）")
	} else {
		kv(&b, "连接串", fmt.Sprintf("redis://:%s@%s:%d/0", conn.pass, conn.host, conn.port))
		kv(&b, "口令", conn.pass)
	}
	kv(&b, "命令行", fmt.Sprintf("redis-cli -p %d", conn.port))
	b.WriteString("\n注意：Redis 默认只监听 127.0.0.1；要让局域网其它机器连，\n")
	b.WriteString("得在 redis.conf 里改 bind 与 protected-mode，并务必设置 requirepass。\n")
	return b.String(), nil
}

// taskRedisFlush 清空当前库（DB 0）。
//
// 只 FLUSHDB 不 FLUSHALL：多库场景下把别的库一起清掉是不可逆的误伤，
// 而这条任务的名字已经写明「清空当前库」。
func taskRedisFlush(ctx context.Context, e *taskExec) (string, error) {
	conn, err := e.redisConn()
	if err != nil {
		return "", err
	}
	before, _ := e.redisCLI(ctx, conn, "DBSIZE")
	out, err := e.redisCLI(ctx, conn, "FLUSHDB")
	if err != nil {
		return out, err
	}
	var b strings.Builder
	kv(&b, "结果", nonEmpty(strings.TrimSpace(out), "OK"))
	if n := strings.TrimSpace(before); n != "" {
		kv(&b, "清空前的键数", n)
	}
	kv(&b, "范围", "仅当前库（DB 0），其它库不受影响")
	b.WriteString("\n持久化快照（RDB/AOF）里可能仍留有旧数据，需要连文件一起清的话\n")
	b.WriteString("去数据目录删除 dump.rdb / appendonly.aof 后重启服务。\n")
	return b.String(), nil
}

// versionBinDir 返回某版本「应该写进系统 PATH 的目录」。
//
// 用适配器自己登记的 Install.Path（portable 的 Path 本身就是 bin 目录，
// system 的 Path 是可执行文件），找不到该版本时返回空串由调用方回退。
func versionBinDir(a RuntimeAdapter, version string) string {
	for _, ins := range a.InstalledVersions() {
		if ins.Version == version {
			return binDirOf(ins)
		}
	}
	return ""
}
