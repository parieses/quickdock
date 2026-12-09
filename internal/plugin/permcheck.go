package plugin

// native 插件的权限静态审计。
//
// 走 host.* 桥接的调用都过 checkPermission（见 host.go），受 permissions 约束；
// 但 native 插件是独立子进程，可以直接用 os.Remove / exec.Command / net.Dial，
// 宿主在运行期拦不住。清单声明与代码实际行为不符时，permissions 这份授权就失效了。
//
// 这里不改运行期行为，只读源码统计实际用到的危险能力，再与 manifest 比对。
// 比对结果由 CheckAgainst 给出，安装期不符即拒绝（见 installer.go）。
//
// 用 go/ast 而非正则：正则分不清 os.Remove 和 mypkg.Remove。静态分析确实会漏判
// （路径动态拼接等），但 native 插件运行期拦不住，放行漏判等于把边界交给插件自己，
// 因此比对本身没有 skip 逃生舱：声明补全或源码修正后才算通过。goja 插件不需要审计，
// 它的 host.* 调用天然受控。
//
// 注意：只发二进制、不带 Go 源码的 native 插件无法做静态自证，安装期目前
// 只记日志、不拦截（见 installer.go）。这是临时的放行口径，不是审计通过。

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// ---- 审计结果 ----

// AuditFinding 一条审计发现
type AuditFinding struct {
	// Kind 危险能力类别：fs_write / fs_read / exec / raw_net /
	// clipboard / process_kill / shell_open
	Kind string
	// API 命中的 API，如 "os.Remove"
	API string
	// Location 源码位置 "file.go:123"
	Location string
	// PathLiteral 路径字面量（仅当参数是字符串常量时有值），用于与 filesystem scope 比对
	PathLiteral string
}

// PermissionAudit 某个插件的权限审计结果
type PermissionAudit struct {
	// Findings 全部发现
	Findings []AuditFinding
	// NeedsWrite 是否直接写/删文件
	NeedsWrite bool
	// NeedsRead 是否直接读文件/遍历目录
	NeedsRead bool
	// NeedsExec 是否启动子进程
	NeedsExec bool
	// ExecPrograms 源码中出现过的可执行程序名（去重，仅取字符串字面量参数）
	ExecPrograms []string
	// NeedsRawNet 是否绕过 host.http 直连网络
	NeedsRawNet bool
	// NeedsClipboard 是否直接读写系统剪贴板（绕过 host.clipboard 桥）
	NeedsClipboard bool
	// NeedsProcessKill 是否直接结束进程（绕过 host.process.kill 桥）
	NeedsProcessKill bool
	// KillPIDs 源码里出现的 PID 字面量（去重），仅供人工参考
	KillPIDs []string
	// NeedsShellOpen 是否直接唤起系统 shell 打开目标（绕过 host.shell.open 桥）
	NeedsShellOpen bool
	// ShellTargets 源码里出现的 shell 目标字面量（去重）
	ShellTargets []string
	// ReadPaths 源码中出现的读路径字面量（去重）
	ReadPaths []string
	// WritePaths 源码中出现的写路径字面量（去重）
	WritePaths []string
	// Skipped 解析失败而跳过的文件（不阻断，但要让「审计少扫了」可见）
	Skipped []string
	// ScannedFiles 实际纳入审计的源码文件（相对路径）。
	// 空列表意味着「没有可审计的源码」，不是「源码干净」——只发二进制的
	// native 插件无法做静态自证。安装期目前对这种情况只记日志、不拦截
	// （见 installer.go），但语义上仍应视为「未审计」而非「已通过」。
	ScannedFiles []string
}

// 危险能力类别常量
const (
	AuditKindFSWrite     = "fs_write"
	AuditKindFSRead      = "fs_read"
	AuditKindExec        = "exec"
	AuditKindRawNet      = "raw_net"
	AuditKindClipboard   = "clipboard"
	AuditKindProcessKill = "process_kill"
	AuditKindShellOpen   = "shell_open"
)

// ---- 危险 API 规则表 ----
//
// 键为「包路径.函数名」，值为能力类别。
// 注意 os/exec.LookPath 只做程序探测不执行，不算 exec；
// os.Stat / os.Open 只读不算写。

var auditRules = map[string]string{
	// 写 / 删 / 改文件
	"os.WriteFile":     AuditKindFSWrite,
	"os.Remove":        AuditKindFSWrite,
	"os.RemoveAll":     AuditKindFSWrite,
	"os.Rename":        AuditKindFSWrite,
	"os.Mkdir":         AuditKindFSWrite,
	"os.MkdirAll":      AuditKindFSWrite,
	"os.Create":        AuditKindFSWrite,
	"os.OpenFile":      AuditKindFSWrite,
	"os.Truncate":      AuditKindFSWrite,
	"os.Chmod":         AuditKindFSWrite,
	"os.Chown":         AuditKindFSWrite,
	"os.Link":          AuditKindFSWrite,
	"os.Symlink":       AuditKindFSWrite,
	"os.Chtimes":       AuditKindFSWrite,
	"ioutil.WriteFile": AuditKindFSWrite,

	// 读文件 / 遍历目录
	"os.ReadFile":      AuditKindFSRead,
	"os.Open":          AuditKindFSRead,
	"os.ReadDir":       AuditKindFSRead,
	"os.Stat":          AuditKindFSRead,
	"os.Lstat":         AuditKindFSRead,
	"ioutil.ReadFile":  AuditKindFSRead,
	"filepath.Walk":    AuditKindFSRead,
	"filepath.WalkDir": AuditKindFSRead,

	// 启动子进程
	"os/exec.Command":        AuditKindExec,
	"os/exec.CommandContext": AuditKindExec,
	"os/exec.LookPath":       "", // 仅探测，不执行

	// 绕过 host.http 的直连网络
	"net.Dial":            AuditKindRawNet,
	"net.DialTCP":         AuditKindRawNet,
	"net.DialUDP":         AuditKindRawNet,
	"net.Listen":          AuditKindRawNet,
	"net.ListenTCP":       AuditKindRawNet,
	"net/http.Get":        AuditKindRawNet,
	"net/http.Post":       AuditKindRawNet,
	"net/http.Head":       AuditKindRawNet,
	"net/http.Do":         AuditKindRawNet,
	"net/http.NewRequest": AuditKindRawNet,

	// 直接读写系统剪贴板（绕过 host.clipboard 桥）
	// 插件正常应走 host.clipboard.read/write（受 permissions.clipboard 约束），
	// 直接调第三方剪贴板库意味着这份授权被绕开了。
	"golang.design/x/clipboard.Write":      AuditKindClipboard,
	"golang.design/x/clipboard.Read":       AuditKindClipboard,
	"clipboard.Write":                      AuditKindClipboard,
	"clipboard.Read":                       AuditKindClipboard,
	"clipboard.WriteAll":                   AuditKindClipboard,
	"clipboard.ReadAll":                    AuditKindClipboard,
	"github.com/atotto/clipboard.WriteAll": AuditKindClipboard,
	"github.com/atotto/clipboard.ReadAll":  AuditKindClipboard,

	// 直接结束进程（绕过 host.process.kill 桥）
	// 注意：通过 exec.Command("taskkill", "/F", "/PID", ...) 结束进程
	// 会同时命中上面的 exec 规则，由 process 白名单约束程序名；
	// 这里管的是「不经进程启动、直接操作已有进程」的那一类。
	//
	// 为什么没有 "os.Process.Kill" / "os.Process.Signal"：这两个是 *os.Process
	// 的方法，源码里写作 proc.Kill()，sel.X 是局部变量而非包名标识符，
	// resolveImportAlias 会返回空串，这条规则永远不会触发。
	// 与其放一条死规则造成「已覆盖」的错觉，不如从入口函数 os.FindProcess 识别——
	// 拿到 *os.Process 几乎都是为了结束它。
	"os.FindProcess":           AuditKindProcessKill,
	"syscall.TerminateProcess": AuditKindProcessKill,

	// 直接唤起系统 shell 打开目标（绕过 host.shell.open 桥）
	// Windows 上 ShellExecute 是「用默认关联程序打开 URL/文件」的正规入口，
	// 它不经进程启动，exec 规则抓不到，需要单独识别。
	// 键必须是完整导入路径：resolveImportAlias 返回的是 import 语句里的全路径。
	"golang.org/x/sys/windows.ShellExecute": AuditKindShellOpen,
	"os.StartProcess":                       AuditKindShellOpen,
}

// auditSkipFiles 审计时跳过的文件（样板/日志/测试）
var auditSkipFiles = map[string]bool{
	"qdlog.go": true,
}

// AuditPermissions 静态分析 native 插件源码，得出其实际需要的权限下限。
// 只读不写，解析失败的文件会被跳过并记录在 Result.Skipped 中（不阻断）。
func AuditPermissions(pluginDir string) (*PermissionAudit, error) {
	a := &PermissionAudit{}
	fset := token.NewFileSet()

	err := filepath.Walk(pluginDir, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return nil // 读不到就跳过，不阻断
		}
		if info.IsDir() {
			// 只审计插件根目录下的 Go 文件，不进子目录（子目录多是 tools/ 第三方源码）
			if info.Name() != "." && path != pluginDir {
				return filepath.SkipDir
			}
			return nil
		}
		base := filepath.Base(path)
		if !strings.HasSuffix(base, ".go") {
			return nil
		}
		if strings.HasSuffix(base, "_test.go") || auditSkipFiles[base] {
			return nil
		}

		rel, _ := filepath.Rel(pluginDir, path)

		src, err := os.ReadFile(path)
		if err != nil {
			// 读不到的文件要留痕：否则「审计只扫到 3 个文件」与
			// 「本该扫 10 个但 7 个读失败」在日志里看起来一模一样。
			a.Skipped = append(a.Skipped, rel+"（读取失败: "+err.Error()+"）")
			return nil
		}
		f, err := parser.ParseFile(fset, path, src, parser.ParseComments)
		if err != nil {
			// 语法错误的文件跳过（交给编译期报错），但必须可见：
			// 静默跳过等于「审计挂了也没人知道」。
			a.Skipped = append(a.Skipped, rel+"（解析失败: "+err.Error()+"）")
			return nil
		}
		a.ScannedFiles = append(a.ScannedFiles, rel)
		ast.Inspect(f, func(n ast.Node) bool {
			// 只在调用表达式上处理，才能同时拿到被调用的 API 与实参
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			pkg, ok := sel.X.(*ast.Ident)
			if !ok {
				return true
			}
			// 还原导入别名：源码里可能是 exec.Command，也可能别名成 ec.Command
			realPkg := resolveImportAlias(f, pkg.Name)
			if realPkg == "" {
				return true
			}
			key := realPkg + "." + sel.Sel.Name
			kind, known := auditRules[key]
			if !known {
				return true
			}
			if kind == "" {
				return true // 规则表里显式标为不计入
			}

			loc := fset.Position(sel.Pos())
			fd := AuditFinding{
				Kind:     kind,
				API:      key,
				Location: fmt.Sprintf("%s:%d", filepath.ToSlash(rel), loc.Line),
			}
			// 提取字符串字面量参数（路径/URL）
			fd.PathLiteral = firstStringArg(call)
			a.Findings = append(a.Findings, fd)

			switch kind {
			case AuditKindFSWrite:
				a.NeedsWrite = true
				if fd.PathLiteral != "" {
					a.WritePaths = append(a.WritePaths, fd.PathLiteral)
				}
			case AuditKindExec:
				a.NeedsExec = true
				if fd.PathLiteral != "" {
					a.ExecPrograms = append(a.ExecPrograms, fd.PathLiteral)
				}
			case AuditKindRawNet:
				a.NeedsRawNet = true
			case AuditKindClipboard:
				a.NeedsClipboard = true
			case AuditKindProcessKill:
				a.NeedsProcessKill = true
				if fd.PathLiteral != "" {
					a.KillPIDs = append(a.KillPIDs, fd.PathLiteral)
				}
			case AuditKindShellOpen:
				a.NeedsShellOpen = true
				if fd.PathLiteral != "" {
					a.ShellTargets = append(a.ShellTargets, fd.PathLiteral)
				}
			case AuditKindFSRead:
				a.NeedsRead = true
				if fd.PathLiteral != "" {
					a.ReadPaths = append(a.ReadPaths, fd.PathLiteral)
				}
			}
			return true
		})
		return nil
	})
	if err != nil {
		return nil, err
	}

	// ReadPaths 去重并排序，保证输出稳定
	sort.Strings(a.ReadPaths)
	a.ReadPaths = dedupStrings(a.ReadPaths)
	sort.Strings(a.WritePaths)
	a.WritePaths = dedupStrings(a.WritePaths)
	sort.Strings(a.ExecPrograms)
	a.ExecPrograms = dedupStrings(a.ExecPrograms)
	sort.Strings(a.KillPIDs)
	a.KillPIDs = dedupStrings(a.KillPIDs)
	sort.Strings(a.ShellTargets)
	a.ShellTargets = dedupStrings(a.ShellTargets)
	sort.Strings(a.Skipped)
	a.Skipped = dedupStrings(a.Skipped)
	sort.Strings(a.ScannedFiles)
	a.ScannedFiles = dedupStrings(a.ScannedFiles)
	return a, nil
}

// resolveImportAlias 把源码里的选择器前缀解析为真实包路径。
// 例如 `import ec "os/exec"` 后源码里的 ec.Command 应识别为 os/exec.Command。
// 未被识别为导入包的标识符返回空串（避免把本地变量 os 当成标准库 os）。
func resolveImportAlias(f *ast.File, name string) string {
	for _, imp := range f.Imports {
		path := strings.Trim(imp.Path.Value, `"`)
		local := path
		if idx := strings.LastIndex(path, "/"); idx >= 0 {
			local = path[idx+1:]
		}
		if imp.Name != nil {
			local = imp.Name.Name
		}
		if local == name {
			return path
		}
	}
	return ""
}

// firstStringArg 取函数调用的第一个字符串字面量参数。
// 用于把 os.WriteFile("/etc/hosts", ...) 里的路径抽出来与 filesystem scope 比对。
// 参数是变量或拼接表达式时返回空串（静态分析能力有限，如实返回）。
//
// 实现方式：ast.Inspect 里拿到 SelectorExpr 时无法直接看到父节点，
// 因此这里改为在 AuditPermissions 里对 CallExpr 单独处理，
// 判定其 Fun 是否为 SelectorExpr，再取其第一个字符串字面量实参。
func firstStringArg(call *ast.CallExpr) string {
	for _, arg := range call.Args {
		lit, ok := arg.(*ast.BasicLit)
		if !ok || lit.Kind != token.STRING {
			// 只取第一个位置为字符串字面量的参数；遇到非字面量即停止
			return ""
		}
		s, err := strconv.Unquote(lit.Value)
		if err != nil {
			return ""
		}
		return s
	}
	return ""
}

// dedupStrings 去重（保持顺序）
func dedupStrings(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	out := in[:0]
	seen := map[string]bool{}
	for _, s := range in {
		if seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	return out
}

// ---- 与 manifest 声明比对 ----

// ErrPermissionMismatch 清单声明与源码实现不符
var ErrPermissionMismatch = fmt.Errorf("插件权限声明与实现不符")

// CheckAgainst 把审计结果与 manifest 的权限声明比对，返回缺失项描述。
// 安装期不符即拒绝安装（见 installer.go），没有 skip 免检分支。
//
// 比对口径：只按「能覆盖实际行为」的声明放行，不按「声明过某类权限」放行。
//   - filesystem:true 只表示能弹文件对话框，不包含读写，不能覆盖 os.Remove/os.ReadFile；
//   - network:[...] 是 host.http 的域名白名单，约束不了原生 socket，直连必须 network:true；
//   - 只有声明了 scope 对象时才逐路径比对，且只比对源码里出现的字面量路径。
//
// 关于「启动子进程」：对应 permissions.process（详见 procperm.go）。
// 比对分两层：
//   - 能力级：插件启动了子进程，就必须声明 process，否则声明与实现不符；
//   - 程序级：声明了白名单时，源码里出现的可执行程序名必须在白名单内。
//
// 注意 native 插件是独立子进程，它在自己的代码里调 exec.Command，
// 宿主在运行期无法拦截——本比对是安装期的静态核对，
// 用来发现「清单漏声明」和「白名单没覆盖实际执行的程序」。
// 真正的运行期强制要走 host.process.exec（宿主代执行）这条路。
func (p *Permissions) CheckAgainst(a *PermissionAudit) error {
	if a == nil {
		return nil
	}
	var missing []string

	// ---- 未审计源码：审计不完整即视为不通过 ----
	// 解析/读取失败的文件没有进入比对，却和「干净」共享同一个结果对象；
	// 不在这里拦住，等于给插件留了一条「把代码写成解析不了」的绕过路径。
	if len(a.Skipped) > 0 {
		missing = append(missing, "存在未能审计的源码："+strings.Join(a.Skipped, "、"))
	}

	// ---- 能力级比对 ----
	// 直接写/删文件：filesystem:true 只有对话框权限，必须显式声明 write scope。
	if a.NeedsWrite && len(p.Filesystem.Write) == 0 {
		missing = append(missing, "filesystem.write（插件直接写/删文件；filesystem:true 不覆盖此行为）")
	}

	// 直接读文件/遍历目录：同样需要显式 read scope。
	if a.NeedsRead && len(p.Filesystem.Read) == 0 {
		missing = append(missing, "filesystem.read（插件直接读文件/遍历目录）")
	}

	// 启动子进程：需要声明 process（bool 全放行或程序白名单）
	if a.NeedsExec && !p.Process.Granted() {
		missing = append(missing, "process（插件直接启动子进程）")
	}

	// 直连网络：域名白名单只约束 host.http，管不到原生 socket，必须 network:true。
	if a.NeedsRawNet && !p.Network.All {
		missing = append(missing, "network:true（插件直连网络，域名白名单无法约束原生 socket）")
	}

	// 直接读写剪贴板：需要 clipboard 授权
	// 插件正常应走 host.clipboard.read/write；直接调第三方库意味着绕过了桥接约束。
	if a.NeedsClipboard && !p.Clipboard {
		missing = append(missing, "clipboard（插件直接读写系统剪贴板，绕过 host.clipboard 桥）")
	}

	// 直接结束进程：需要 processKill 授权
	// 注意这里是「能力级」比对——只要源码直接操作已有进程，就必须声明；
	// 程序级（允许砍谁）的核对在运行期做，因为源码里拿不到 PID 对应的进程名。
	if a.NeedsProcessKill && !p.ProcessKill.Granted() {
		missing = append(missing, "processKill（插件直接结束进程，绕过 host.process.kill 桥）")
	}

	// 直接唤起 shell：需要 shell 授权
	if a.NeedsShellOpen && !p.Shell.Granted() {
		missing = append(missing, "shell（插件直接唤起系统 shell 打开目标，绕过 host.shell.open 桥）")
	}

	// ---- 程序级比对 ----
	// 只有声明了具体程序白名单才有意义；process:true（全放行）不做程序级比对。
	if len(p.Process.Programs) > 0 {
		for _, prog := range a.ExecPrograms {
			if !p.Process.AllowsProgram(prog) {
				missing = append(missing, fmt.Sprintf(
					"process 白名单未覆盖程序 %s（源码中出现该程序名）", prog))
			}
		}
	}

	// ---- 路径级比对 ----
	// 只有声明了 scope 对象（Read/Write 非空）才有意义。
	// bool 形式的 filesystem 只表示"能弹文件对话框"，不含读写，
	// 拿它去比对路径会全部落空，反而淹没真正的告警，故此处只在有 scope 时比对。
	if len(p.Filesystem.Read) > 0 {
		for _, path := range a.ReadPaths {
			if !pathAllowed(p.Filesystem.Read, path) {
				missing = append(missing, fmt.Sprintf(
					"filesystem.read 未覆盖 %s（源码中出现该路径字面量）", path))
			}
		}
	}
	if len(p.Filesystem.Write) > 0 {
		for _, path := range a.WritePaths {
			if !pathAllowed(p.Filesystem.Write, path) {
				missing = append(missing, fmt.Sprintf(
					"filesystem.write 未覆盖 %s（源码中出现该路径字面量）", path))
			}
		}
	}

	if len(missing) == 0 {
		return nil
	}
	return fmt.Errorf("%w: %s", ErrPermissionMismatch, strings.Join(missing, "、"))
}

// pathAllowed 判断一个字面量路径是否落在 scope 列表内。
//
// 与运行期的 FilesystemPerm.Allows 保持一致的口径：先把路径解析为绝对真实路径
// （含 ~ 展开与符号链接解析），再逐条 scope 匹配。解析失败时不判定越权——
// 符号链接状态依赖用户机器，静态审计无法还原；这类不确定性已由
// 「必须显式声明 read/write scope」的能力级检查兜住。
func pathAllowed(scope []string, literal string) bool {
	if literal == "" {
		return true
	}
	abs := literal
	if !looksAbsolute(abs) {
		// 相对路径：相对插件工作目录，插件后端进程的 cmd.Dir 就是插件目录
		abs = filepath.Join(".", abs)
	}
	real, err := ResolveRealPath(abs)
	if err != nil {
		return true // 解析不了 → 不判定越权
	}
	for _, s := range scope {
		if matchScope(s, real) {
			return true
		}
	}
	return false
}

// DescribeAudit 生成人类可读的审计摘要，用于日志输出。
func DescribeAudit(pluginID string, a *PermissionAudit) string {
	if a == nil || len(a.Findings) == 0 {
		return ""
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "[plugin-perm] %s 发现 %d 处危险 API 使用", pluginID, len(a.Findings))
	if a.NeedsWrite {
		sb.WriteString(" [直接写/删文件]")
	}
	if a.NeedsRead {
		sb.WriteString(" [直接读文件/遍历目录]")
	}
	if a.NeedsExec {
		sb.WriteString(" [启动子进程]")
	}
	if a.NeedsRawNet {
		sb.WriteString(" [直连网络]")
	}
	if a.NeedsClipboard {
		sb.WriteString(" [直接读写剪贴板]")
	}
	if a.NeedsProcessKill {
		sb.WriteString(" [直接结束进程]")
	}
	if a.NeedsShellOpen {
		sb.WriteString(" [直接唤起 shell]")
	}
	sb.WriteString("\n")
	for _, f := range a.Findings {
		fmt.Fprintf(&sb, "    %-10s %-24s %s\n", f.Kind, f.API, f.Location)
	}
	// 扫描失败的文件必须单独列出来：这部分源码「没被审计」，
	// 与「审计过且干净」是两回事，混在一起会给人虚假的安全感。
	for _, s := range a.Skipped {
		fmt.Fprintf(&sb, "    [未审计] %s\n", s)
	}
	return sb.String()
}

// quotePath 便于日志输出路径字面量
func quotePath(p string) string {
	if p == "" {
		return ""
	}
	return strconv.Quote(p)
}
