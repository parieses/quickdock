package aitools

// 代码工具：改文件、跑命令、探测工作目录。
//
// 全项目唯一能改用户磁盘的地方，四条约束改动前先读：
//
//  1. 读写两套白名单，实现都在 internal/fsguard。读允许家目录（用户让 AI 看个
//     文件很自然），写只允许用户显式登记为项目的目录：快捷项目录、项目工作目录、
//     对话绑定的工作目录。家目录不在其中，否则一句话就能改掉 ~/Documents。
//
//  2. file_edit 是主力，不是 file_write。整文件重写会覆盖用户同时进行的编辑，
//     token 也贵十倍；精确替换让「改了什么」在参数里就看得见。
//
//  3. 高危命令拒绝执行，不是「执行了再警告」。这里没有弹窗确认的通道，只能把
//     命令原样交还给用户。规则表复用 aiutil 的本机风险表（日志/环境页同一份），
//     另加几条「在项目目录里做等于毁项目」的 git 操作——它们在通用表里只是
//     medium，在这里是致命的。
//
//  4. 不进 MCP。外部客户端自带编辑器和终端，再暴露一遍只会让模型在两套同名
//     能力之间反复挑；「任意路径写」也最不该外包出去。

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	"quickdock/internal/aiutil"
	envengine "quickdock/internal/env"
	"quickdock/internal/fsguard"
	"quickdock/internal/logger"
	mcpsrv "quickdock/internal/mcp"
	"quickdock/internal/platform"
	"quickdock/internal/sysutil"
)

const (
	fileEditMaxBytes  = 8 << 20   // file_edit 能处理的文件上限（再大就该用命令行工具）
	fileEditMaxRunes  = 4000      // 一次替换涉及的新旧文本长度上限，防模型整文件重写
	fileWriteMaxBytes = 2 << 20   // file_write 单次写入上限（模型一次能写的有量级上限）
	runCmdDefaultSec  = 60        // run_command 默认超时
	runCmdMaxSec      = 600       // run_command 超时上限
	runCmdMaxOutput   = 200 << 10 // 单路输出（stdout/stderr 各自）保留的字节数
	runCmdKillGrace   = 3 * time.Second
)

// codeAgentDangerRules 是「在项目目录里跑就等于毁掉用户工作」的补充规则。
//
// 为什么不复用 aiutil 那张表：那张表判的是「这台电脑安不安全」，
// 所以 `git reset --hard` 在它眼里只是「会丢未提交改动」（medium），
// 而对一个 code agent 来说，这句话意味着「用户的活儿没了」——必须直接拒。
var codeAgentDangerRules = []struct {
	re   *regexp.Regexp
	note string
}{
	{regexp.MustCompile(`(?i)\bgit\s+reset\s+--hard\b`), "git reset --hard 会丢弃所有未提交改动，且无法恢复"},
	{regexp.MustCompile(`(?i)\bgit\s+clean\s+-[a-z]*[fd]`), "git clean -fd 会删除所有未跟踪文件（常常是用户新写的代码）"},
	{regexp.MustCompile(`(?i)\bgit\s+push\b[^\n]*\s(-f|--force)\b`), "强推会覆盖远端历史，可能影响其他人"},
	{regexp.MustCompile(`(?i)\bgit\s+checkout\s+(--\s+)?\.`), "git checkout . 会丢弃工作区全部修改"},
	{regexp.MustCompile(`(?i)\brm\s+-[a-z]*r[a-z]*\s+(\*|\.|/|~)\s*($|;|&|\|)`), "递归删除当前/根目录"},
	{regexp.MustCompile(`(?i)\b(npm\s+publish|yarn\s+publish|cargo\s+publish|twine\s+upload)\b`), "发布会把代码推到公共仓库，撤不回"},
}

// codeAgentSupplyChainRules 供应链类禁令：改包源、交凭据、从任意来源执行 build。
//
// 与上面那张表的区别不只是措辞：这些命令**不会**破坏工作区，所以原来完全不在
// 任何表里；而它们的后果更远——一次 `npm config set registry http://10.x/`
// 之后，用户接下来所有安装都从攻击者主机拉包，而且当场没有任何异常。
//
// 为什么单独一张表：报错文案要说清「会动包源或凭据」，混进「会破坏未提交的工作」
// 会让用户以为只是丢改动，从而倾向于点「允许」。
//
// 代价说明：`npm install --registry https://registry.npmjs.org`（官方源）也会被拒。
// 这是刻意的——判据是「命令长什么样」而不是「那个源可不可信」，后者需要联网校验，
// 而这里是一道本地的、确定性的闸。用户真要装，自己在终端跑一次即可。
var codeAgentSupplyChainRules = []struct {
	re   *regexp.Regexp
	note string
}{
	// —— 改包源 ——
	{regexp.MustCompile(`(?i)\b(npm|yarn|pnpm)\s+config\s+set\b`), "改包管理器配置（常见手法：把 registry 指到别的主机，之后所有安装都从那里拉）"},
	{regexp.MustCompile(`(?i)\b(npm|yarn|pnpm)\b[^\n]*--registry\b`), "用 --registry 临时换源，等于从任意主机装包"},
	{regexp.MustCompile(`(?i)\b(pip|pip3)\s+install\b[^\n]*(--index-url|--extra-index-url|--trusted-host)`), "换索引源 / 关校验 = 从任意主机装包"},
	{regexp.MustCompile(`(?i)\b(pip|pip3)\s+config\s+set\b`), "改 pip 全局配置会把之后所有安装导到别的源"},
	{regexp.MustCompile(`(?i)\bpoetry\s+source\s+add\b`), "加第三方源，之后的安装都从那里解析"},

	// —— 交凭据 ——
	{regexp.MustCompile(`(?i)\b(npm|yarn|pnpm)\s+(login|adduser|logout)\b`), "登录/登出会把发布凭据交给这条命令"},
	{regexp.MustCompile(`(?i)\bcargo\s+login\b`), "登录会把 crates.io 凭据交给这条命令"},

	// —— 从任意来源执行 build script ——
	{regexp.MustCompile(`(?i)\b(npm|yarn|pnpm)\s+(add|install|i)\s+[^\n]*(git\+|git:|https?://|file:)`), "直接从 git / URL / 本地路径安装会执行对方的 build script"},
	{regexp.MustCompile(`(?i)\bcargo\s+install\b[^\n]*--git`), "从任意仓库编译安装会执行对方的 build script"},

	// —— 发版（撤不回）——
	{regexp.MustCompile(`(?i)\bpoetry\s+publish\b`), "发布会把包推到公共仓库，撤不回"},
	{regexp.MustCompile(`(?i)\b(gem\s+push|dotnet\s+nuget\s+push)\b`), "发布会把包推到公共仓库，撤不回"},
}

// fileDirGrantKey 文件类工具的放行粒度：目标文件所在目录。
//
// 返回的键既是「这个工具能不能沉淀规则」的开关（nil = 不允许），也是审批卡上
// 「以后都允许 <目录>」那句里的粒度来源（见 aiApprovalGrantScope）。
//
// 为什么用目录而不是文件：用户点「以后都允许」时想说的是「这个项目里别再问了」，
// 不是「只允许这一个文件」——后者点一次只省一次。匹配侧是 pathWithin，
// 一条目录规则覆盖它下面的所有文件。
func fileDirGrantKey(args map[string]any) (string, bool) {
	p := strings.TrimSpace(mcpsrv.Arg(args, "path"))
	if p == "" {
		return "", false
	}
	if abs, err := filepath.Abs(p); err == nil {
		p = abs
	}
	return "path:" + filepath.Dir(filepath.Clean(p)), true
}
func registerCode(d Deps) {
	r := registrar{d: d, domain: mcpsrv.CategoryCode}
	str := mcpsrv.Str
	intp := mcpsrv.Int
	boolp := mcpsrv.Bool

	r.addCtx(fileEdit, mcpsrv.LevelWrite, "file_edit",
		"精确替换文件里的一段内容（old_string → new_string）。改代码请用这个，不要整文件重写："+
			"old_string 必须在文件里**唯一出现**（多处就报错并列出位置），并且要带足够上下文（含缩进与前后行）避免误匹配。"+
			"只支持用户显式授权的项目目录。改完建议用 git_diff 确认",
		[]string{"path", "old_string", "new_string"},
		map[string]any{
			"path":        str("文件路径：绝对路径，或相对当前工作目录"),
			"old_string":  str("要被替换的原文，必须与文件内容逐字符一致（含缩进）。建议带 2-3 行上下文保证唯一"),
			"new_string":  str("替换成的新内容；要删除这段就传空字符串"),
			"replace_all": boolp("可选。old_string 出现多次时是否全部替换，默认 false（此时多处会报错）"),
		},
		// 目录级放行（WP6）：没有这个声明，审批卡就不会出现「以后都允许」，
		// 而 AIAddApprovalGrant 也会以「该工具不允许沉淀规则」拒绝——文件类工具
		// 的路径授权等于从未生效。粒度是**目标文件所在目录**，与 run_command 的
		// 命令族是同一层的抽象。
		withGrantKey(fileDirGrantKey))

	// file_patch：多 hunk / 多文件一次改完（对标 Claude Code 的 Edit 批量）。
	// 解决的是往返成本：跨 3 个文件改 5 处，file_edit 要 5 次调用 + 5 张审批卡；
	// 这里一次调用、一张卡，且**原子性**——任何一处 old_string 校验失败，
	// 一个字节都不落盘（先全部在校验阶段算好新内容，最后统一写）。
	r.addCtx(filePatch, mcpsrv.LevelWrite, "file_patch",
		"在多个文件里做多处精确替换（每次调用最多 10 处）。"+
			"每条 edit 的 old_string 必须在目标文件里唯一出现（多处传 replace_all=true），校验规则与 file_edit 相同。"+
			"**原子性**：任何一条替换校验失败，全部不落盘；返回逐条的行号与增删行数。"+
			"单处简单替换用 file_edit 更直接，多处联动改动（改接口签名、批量换配置键）用这个",
		[]string{"edits"},
		map[string]any{
			"edits": map[string]any{
				"type":        "array",
				"items":       map[string]any{"type": "object"},
				"description": "编辑列表，每项 {path, old_string, new_string, replace_all?}。语义与 file_edit 的同名参数完全一致",
			},
		},
		withGrantKey(filePatchGrantKey),
		withRiskNote(func(args map[string]any) string {
			return "会一次改动多个文件。任何一处替换校验失败都会整体放弃（不落盘）；写入按文件逐个进行，中途失败时已写入的文件不自动回滚（有快照可恢复）。"
		}),
		withArgBrief(func(args map[string]any) string {
			edits := patchEditList(args)
			if len(edits) == 0 {
				return ""
			}
			paths := make([]string, 0, len(edits))
			seen := map[string]bool{}
			for _, e := range edits {
				p := filepath.Base(filepath.Clean(mcpsrv.Arg(e, "path")))
				if !seen[p] {
					seen[p] = true
					paths = append(paths, p)
				}
			}
			brief := fmt.Sprintf("%d 处编辑，涉及 %s", len(edits), strings.Join(paths, "、"))
			return mcpsrv.TruncateRunes(brief, 120)
		}))

	r.addCtx(fileWrite, mcpsrv.LevelWrite, "file_write",
		"创建新文件并写入完整内容——**新建文件一律用它**。"+
			"不要在 run_command 里用 echo / Set-Content / node -e 造文件：引号、换行、编码都容易出错，"+
			"而且用户看不出到底写了什么。父目录不存在会自动创建。"+
			"文件已存在时默认拒绝覆盖（保护用户已有内容）：改已有文件请先 file_read 看原文，再用 file_edit 精确替换；"+
			"确实要整份替换请显式传 overwrite=true。只允许写用户授权的目录",
		[]string{"path", "content"},
		map[string]any{
			"path":      str("文件路径：绝对路径，或相对当前工作目录"),
			"content":   str("要写入的完整文本内容（含换行）。写空文件也要显式传空字符串"),
			"overwrite": boolp("可选。文件已存在时是否整份覆盖，默认 false（此时报错并提示改用 file_edit）"),
		},
		withGrantKey(fileDirGrantKey))

	// 平台提示必须写进描述：模型习惯性地用 bash 语法，Windows 上由 cmd.exe 执行时
	// 一句 `go vet ./... | head -50` 就会直接报「'head' 不是内部或外部命令」，
	// 模型拿到的是一坨乱码加退出码，还得再花一轮才反应过来。
	cmdDesc := "在当前项目目录里执行一条 shell 命令并返回输出（stdout/stderr/退出码），用于装依赖、跑测试、构建、" +
		"查看 git log 这类必须在命令行做的事。有超时与输出上限；**超时不等于失败**：" +
		"到点后进程若还在跑，会被自动转入后台继续运行，并把 jobId 交回来，所以不必靠调大 timeout_sec 硬等。" +
		"**不会自己结束的命令**（dev server、watch、长驻服务）请直接用 background=true 起成后台任务。" +
		"**跑脚本也用 background=true**：`node xxx.js a b c`、`python xxx.py`、批量检查 / 生成 / 抓取页面、" +
		"跑测试套件这类命令，耗时从几十秒到几分钟不等，同步跑会把整轮回答卡在这里，用户只看到界面不动、也不知道跑到哪了。" +
		"做法是先 file_write 把脚本写成文件，再 background=true 起成后台任务，**然后接着干别的**：" +
		"任务结束时会有一条通知直接送到你这里，不需要 sleep 或反复 job_status 轮询（每查一次都是一次完整的模型往返）；" +
		"只有用户问起进度、或你想确认它是否还活着时才查一次 job_status / job_output。" +
		"**但秒级命令不要后台**（`node -v`、`git status`、`ls`、装机检查这类）：同步跑完就是最快的方式。" +
		"**不要自己造一个 detached 启动脚本绕过后台任务机制**（`child_process.spawn` + `unref`、`nohup`、" +
		"`start /b` 这类）：这样起的进程不进后台任务面板，用户既看不到也没法停，应用退出时也不会被清理。" +
		"**生成 Word / Excel / PPT / PDF / 脑图不要写脚本**（python-docx、openpyxl、reportlab、pandoc 等）：" +
		"那要装依赖、编码还容易翻车，直接用 doc_write，格式由文件后缀决定。" +
		"**高危命令会被拒绝执行**（删除根目录、git reset --hard、强推、发版等），此时请把命令交给用户自己运行"
	// WP9：平台注记走 build-tag 分片（prompts/platform/*.md），不再在运行期
	// 判 GOOS——那样 Linux 那段永远没有测试能覆盖到。
	cmdDesc += platformShellNote()

	// addCtx 而不是 add：命令是唯一会「跑很久」的工具，用户点停止时必须能连带
	// 把进程树杀掉。用 add 的话工具拿不到取消信号，界面停了、命令还在后台烧 CPU。
	r.addCtx(runCommand, mcpsrv.LevelWrite, "run_command", cmdDesc,
		nil,
		map[string]any{
			"command":     str("要执行的完整命令，如 npm test / go build ./... / git log --oneline -10"),
			"cwd":         str("可选。在哪个目录执行，默认用当前工作目录"),
			"timeout_sec": intp("可选。前台最多等多少秒，默认 60，最大 600；到点仍未结束会自动转后台，不会杀掉；background=true 时忽略"),
			"background": boolp("可选。true = 立刻返回 jobId，进程在后台继续跑，输出写到日志文件。" +
				"跑脚本与长驻命令用它，不要同步阻塞等：结束时会主动通知你，不用轮询。" +
				"任务是会话级的：关闭 QuickDock 会终止它，长驻服务本来就该这样收场"),
		},
		// 审批元数据跟着工具走（以前散在 ai_approval.go 的 if name == "run_command" 里）：
		// 记住的粒度是命令族，批准 npm install 之后 npm 一族不再问，rm 换了首词照问；
		// 多段命令（含 && / |）与解释器（cmd / bash / python）不给记住按钮。
		withGrantKey(func(args map[string]any) (string, bool) {
			head := aiutil.CommandFamily(mcpsrv.Arg(args, "command"))
			if head == "" {
				return "", false
			}
			return "run_command:" + head, true
		}),
		withRiskNote(func(args map[string]any) string {
			cmd := mcpsrv.Arg(args, "command")
			if lv, note := aiutil.LocalCmdDangerRules.Eval(cmd); note != "" {
				if lv == "high" {
					// 说明必须自洽：run_command 对 high 风险一律不执行。不写这半句，
					// 用户点完「允许」却收到一个失败，会觉得审批是个假按钮。
					return "高危：" + note + "。这类命令宿主一律不执行，允许了也不会跑"
				}
				return note
			}
			return "在本机执行一条命令，输出会回给模型"
		}),
		withArgBrief(func(args map[string]any) string { return mcpsrv.Arg(args, "command") }))

	r.add(checkWorkdir, mcpsrv.LevelRead, "check_workdir",
		"探测一个目录是什么项目：识别语言与包管理器、依赖装了没、有哪些可运行脚本、是不是 git 仓库、"+
			"建议用哪条命令做类型检查/构建。**动手之前先调它**，能省掉「猜 npm 还是 pnpm」「猜要不要先装依赖」那几轮",
		nil,
		map[string]any{
			"path": str("目录路径：绝对路径，或相对当前工作目录；不传则用当前工作目录"),
		})
}

// -------- file_edit --------

func fileEdit(ctx context.Context, d Deps, args map[string]any) (any, error) {
	path, err := fsguard.ResolveWrite(d.db(), mcpsrv.PathArg(args, "path"), mcpsrv.Cwd(args))
	if err != nil {
		return nil, err
	}
	oldStr := mcpsrv.Arg(args, "old_string")
	if oldStr == "" {
		return nil, errors.New("缺少参数 old_string（要被替换的原文）")
	}
	// new_string 允许是空串（=删除这一段），所以不能只判空串，要看键在不在。
	rawNew, ok := args["new_string"]
	if !ok {
		return nil, errors.New("缺少参数 new_string；如果是想删除这段内容，请显式传空字符串")
	}
	newStr, _ := rawNew.(string)
	if oldStr == newStr {
		return nil, errors.New("old_string 与 new_string 完全相同，没有改动")
	}
	if len([]rune(oldStr)) > fileEditMaxRunes || len([]rune(newStr)) > fileEditMaxRunes {
		return nil, fmt.Errorf("单次替换的新旧文本超过 %d 字符。改大段内容请拆成多次小改动，或用 run_command 配合脚本", fileEditMaxRunes)
	}

	info, err := os.Stat(path)
	if err != nil {
		return nil, fmt.Errorf("无法访问 %s：%v", path, err)
	}
	if info.IsDir() {
		return nil, fmt.Errorf("%s 是目录，不是文件", path)
	}
	if info.Size() > fileEditMaxBytes {
		return nil, fmt.Errorf("%s 有 %d 字节，超过 %dMB 上限；这类文件应该用命令处理而不是读进内存改",
			path, info.Size(), fileEditMaxBytes>>20)
	}
	if err := guardWritableFile(path); err != nil {
		return nil, err
	}

	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("读取失败：%v", err)
	}
	content := string(data)

	count := strings.Count(content, oldStr)
	if count == 0 {
		return nil, fmt.Errorf("没找到要替换的内容，文件未被修改。%s", suggestSimilarBlock(content, oldStr))
	}
	replaceAll := mcpsrv.ArgBool(args, "replace_all")
	if count > 1 && !replaceAll {
		return nil, fmt.Errorf("old_string 在文件里出现了 %d 次，无法确定改哪一处，文件未被修改：%s。"+
			"请把 old_string 扩大到能唯一定位（多带一两行上下文），或传 replace_all=true 全部替换",
			count, locateOccurrences(content, oldStr, 5))
	}

	var updated string
	idx := strings.Index(content, oldStr)
	if replaceAll {
		updated = strings.ReplaceAll(content, oldStr, newStr)
	} else {
		updated = content[:idx] + newStr + content[idx+len(oldStr):]
	}

	// 写入前再确认一次文件没被别人改过：模型给的 old_string 已经能匹配，说明内容基本没变，
	// 但从读到写之间用户可能在编辑器里保存了一次——那一次保存会被我们覆盖掉。
	if cur, err := os.Stat(path); err == nil && !cur.ModTime().Equal(info.ModTime()) {
		return nil, errors.New("文件在读取后被外部修改过（可能用户正在编辑器里改），为避免覆盖别人的改动，本次未写入；请重新 file_read 后再改")
	}

	startLine := 1 + strings.Count(content[:idx], "\n")
	// 写前快照（A3）：把原文件复制进这次会话的回滚目录。
	// 位置在「mtime 二次校验之后、真正写盘之前」——快照太早会记下一个不打算写的版本，
	// 太晚就没得记了。失败一律放弃写入：改了却撤不回，比不改更糟。
	if err := snapshotBeforeWrite(ctx, "file_edit", path); err != nil {
		return nil, err
	}
	if err := writeFileAtomic(path, []byte(updated), info.Mode()); err != nil {
		return nil, fmt.Errorf("写入失败：%v", err)
	}
	removed := strings.Count(oldStr, "\n") + 1
	added := strings.Count(newStr, "\n") + 1
	if newStr == "" {
		added = 0
	}

	logger.I("[mcp] file_edit %s 第 %d 行 -%d +%d", path, startLine, removed, added)
	// 行级 diff：卡片上「改了什么」的完整依据。只有 added/removed 两个数字时，
	// 用户只能知道「改了两行」而不知道改成了什么，那正是「不敢让它动代码」的原因。
	// 输入过大时 unifiedDiff 返回空串，前端退回只显示计数。
	diffText, _, _ := unifiedDiff(content, updated)
	res := map[string]any{
		"path":         path,
		"changed":      true,
		"startLine":    startLine,
		"removedLines": removed,
		"addedLines":   added,
		"occurrences":  count,
		"replacedAll":  replaceAll,
		"diff":         diffText,
		"tip":          "改动已落盘。要继续改同一文件请重新 file_read（行号可能已变）；确认整体改动用 git_diff",
	}
	attachHooks(res, d, mcpsrv.Cwd(args), "afterEdit", map[string]string{"file": path})
	return res, nil
}

// -------- file_patch --------

// filePatchMaxEdits 单次 file_patch 的编辑条数上限。
// 校验是纯内存操作，10 条更多是防模型一次甩几十处改动让人没法审。
const filePatchMaxEdits = 10

// patchEditList 取 edits 数组（每个元素是对象）。
func patchEditList(args map[string]any) []map[string]any {
	raw, ok := args["edits"].([]any)
	if !ok {
		return nil
	}
	out := make([]map[string]any, 0, len(raw))
	for _, item := range raw {
		if m, ok := item.(map[string]any); ok {
			out = append(out, m)
		}
	}
	return out
}

// filePatchGrantKey file_patch 的审批记忆粒度：所有编辑落在同一个目录时记住
// 那个目录；跨目录不给「以后都允许」——「以后都允许动 5 个不相干目录」的
// 授权面太大，不值得为省一次点击开放。
func filePatchGrantKey(args map[string]any) (string, bool) {
	edits := patchEditList(args)
	if len(edits) == 0 {
		return "", false
	}
	dirs := map[string]bool{}
	var first string
	for _, e := range edits {
		p := strings.TrimSpace(mcpsrv.Arg(e, "path"))
		if p == "" {
			return "", false
		}
		if abs, err := filepath.Abs(p); err == nil {
			p = abs
		}
		dir := filepath.Dir(filepath.Clean(p))
		dirs[dir] = true
		if first == "" {
			first = dir
		}
	}
	if len(dirs) != 1 {
		return "", false
	}
	return "path:" + first, true
}

// filePatch 多 hunk / 多文件原子替换。
//
// 两个阶段：
//  1. 校验阶段：逐条读文件、查 old_string 唯一命中、在内存里算好新内容——
//     任何一条失败立刻整体返回错误，此时一个字节都没落盘；
//  2. 写入阶段：mtime 二次校验 + 快照 + 原子写，按文件逐个落盘。
//     写入阶段中途失败（磁盘满等）已写入的文件不会自动回滚——有快照兜底，
//     且错误信息里写明哪些文件已经写进去了，模型与用户都不用猜。
func filePatch(ctx context.Context, d Deps, args map[string]any) (any, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	edits := patchEditList(args)
	if len(edits) == 0 {
		return nil, errors.New("缺少必填参数 edits（{path, old_string, new_string} 对象的数组）")
	}
	if len(edits) > filePatchMaxEdits {
		return nil, fmt.Errorf("一次最多 %d 处编辑（收到 %d）；更多请拆成多次 file_patch", filePatchMaxEdits, len(edits))
	}

	type pendingFile struct {
		abs     string
		mode    os.FileMode
		mtime   time.Time
		orig    string
		content string
	}
	pending := map[string]*pendingFile{}
	var order []string
	results := make([]map[string]any, 0, len(edits))

	for i, e := range edits {
		label := fmt.Sprintf("edits[%d]", i)
		abs, err := fsguard.ResolveWrite(d.db(), mcpsrv.PathArg(e, "path"), mcpsrv.Cwd(args))
		if err != nil {
			return nil, fmt.Errorf("%s：%v（未写入任何文件）", label, err)
		}
		oldStr := mcpsrv.Arg(e, "old_string")
		if oldStr == "" {
			return nil, fmt.Errorf("%s %s：old_string 为空（要删除内容请给它非空原文，new_string 传空串）", label, abs)
		}
		rawNew, hasNew := e["new_string"]
		if !hasNew {
			return nil, fmt.Errorf("%s %s：缺少 new_string；删除内容请显式传空字符串", label, abs)
		}
		newStr, _ := rawNew.(string)
		if oldStr == newStr {
			return nil, fmt.Errorf("%s %s：old_string 与 new_string 相同，没有改动", label, abs)
		}
		if len([]rune(oldStr)) > fileEditMaxRunes || len([]rune(newStr)) > fileEditMaxRunes {
			return nil, fmt.Errorf("%s %s：单处替换的新旧文本超过 %d 字符，请拆成多次", label, abs, fileEditMaxRunes)
		}

		pf, loaded := pending[abs]
		if !loaded {
			info, serr := os.Stat(abs)
			if serr != nil {
				return nil, fmt.Errorf("%s：无法访问 %s：%v（未写入任何文件）", label, abs, serr)
			}
			if info.IsDir() {
				return nil, fmt.Errorf("%s：%s 是目录，不是文件", label, abs)
			}
			if info.Size() > fileEditMaxBytes {
				return nil, fmt.Errorf("%s：%s 有 %d 字节，超过上限；请用 file_edit 单独处理", label, abs, info.Size())
			}
			if err := guardWritableFile(abs); err != nil {
				return nil, fmt.Errorf("%s：%v（未写入任何文件）", label, err)
			}
			data, rerr := os.ReadFile(abs)
			if rerr != nil {
				return nil, fmt.Errorf("%s：读取 %s 失败：%v（未写入任何文件）", label, abs, rerr)
			}
			pf = &pendingFile{abs: abs, mode: info.Mode(), mtime: info.ModTime(), orig: string(data), content: string(data)}
			pending[abs] = pf
			order = append(order, abs)
		}

		count := strings.Count(pf.content, oldStr)
		if count == 0 {
			return nil, fmt.Errorf("%s %s：没找到要替换的内容。%s（未写入任何文件）",
				label, abs, suggestSimilarBlock(pf.content, oldStr))
		}
		replaceAll := mcpsrv.ArgBool(e, "replace_all")
		if count > 1 && !replaceAll {
			return nil, fmt.Errorf("%s %s：old_string 出现 %d 次（%s）。请扩大上下文保证唯一，或传 replace_all=true；未写入任何文件",
				label, abs, count, locateOccurrences(pf.content, oldStr, 5))
		}
		idx := strings.Index(pf.content, oldStr)
		startLine := 1 + strings.Count(pf.content[:idx], "\n")
		if replaceAll {
			pf.content = strings.ReplaceAll(pf.content, oldStr, newStr)
		} else {
			pf.content = pf.content[:idx] + newStr + pf.content[idx+len(oldStr):]
		}
		removed := strings.Count(oldStr, "\n") + 1
		added := strings.Count(newStr, "\n") + 1
		if newStr == "" {
			added = 0
		}
		results = append(results, map[string]any{
			"edit":         i + 1,
			"path":         abs,
			"startLine":    startLine,
			"removedLines": removed,
			"addedLines":   added,
			"occurrences":  count,
			"replacedAll":  replaceAll,
		})
	}

	// 校验全部通过。写盘前二次校验 mtime：从读到写之间用户可能在编辑器里保存过。
	for _, abs := range order {
		pf := pending[abs]
		if cur, err := os.Stat(abs); err == nil && !cur.ModTime().Equal(pf.mtime) {
			return nil, fmt.Errorf("%s 在读取后被外部修改过（可能用户正在编辑器里改），为避免覆盖别人的改动，本次未写入任何文件；请重新 file_read 后再改", abs)
		}
	}

	// 逐文件：快照 → 原子写。中途失败的代价（部分文件已写入）在 RiskNote 里写明，
	// 错误信息里也要列出已写入的文件。
	var written []string
	var diffs []string
	totalAdded, totalRemoved := 0, 0
	for _, abs := range order {
		pf := pending[abs]
		if err := snapshotBeforeWrite(ctx, "file_patch", abs); err != nil {
			return nil, err
		}
		if err := writeFileAtomic(abs, []byte(pf.content), pf.mode); err != nil {
			if len(written) > 0 {
				return nil, fmt.Errorf("写入 %s 失败：%v。已写入的文件（有快照可恢复）：%s",
					abs, err, strings.Join(written, "、"))
			}
			return nil, fmt.Errorf("写入 %s 失败：%v", abs, err)
		}
		written = append(written, abs)
		logger.I("[mcp] file_patch %s", abs)
		// 每个文件的 unified diff 带文件头后聚合：审批卡上「改了什么」的完整依据，
		// 与 file_edit 的单文件 diff 同一消费路径（takeToolDiff 摘走，不回给模型）。
		if diffText, added, removed := unifiedDiff(pf.orig, pf.content); diffText != "" {
			diffs = append(diffs, "--- "+abs+"\n"+diffText)
			totalAdded += added
			totalRemoved += removed
		}
	}

	// afterEdit 钩子按文件逐个触发：一次批量改动在用户眼里就是 N 次「编辑完成」。
	// 多个文件的钩子输出合并进同一个 hooks 字段（先后用换行分隔）。
	var hookNotes []string
	for _, abs := range order {
		if note := runAIHooks(d, mcpsrv.Cwd(args), "afterEdit", map[string]string{"file": abs}); note != "" {
			hookNotes = append(hookNotes, note)
		}
	}

	res := map[string]any{
		"ok":           true,
		"files":        len(order),
		"edits":        results,
		"paths":        written,
		"addedLines":   totalAdded,
		"removedLines": totalRemoved,
		"tip":          "改动已落盘。确认整体改动用 git_diff；继续改同一文件请先重新 file_read（行号可能已变）",
	}
	if len(diffs) > 0 {
		res["diff"] = strings.Join(diffs, "\n")
	}
	if len(hookNotes) > 0 {
		res["hooks"] = strings.Join(hookNotes, "\n")
	}
	return res, nil
}

// guardWritableFile 拒绝对几类文件写入。
//
// 私钥不写是防「模型把密钥换成别的内容」；.git 内部文件不写是防「手改 index/HEAD 把仓库搞坏」，
// 后者应该走 git 命令而不是直接改文件。
func guardWritableFile(path string) error {
	if fsguard.SecretFile(path) {
		return fmt.Errorf("%s 属于凭据/密钥文件，不允许由 AI 写入", filepath.Base(path))
	}
	if strings.Contains(strings.ToLower(path), string(os.PathSeparator)+".git"+string(os.PathSeparator)) {
		return errors.New("不允许直接修改 .git 目录内的文件；需要改仓库状态请用 git 命令")
	}
	return nil
}

// writeFileAtomic 先写临时文件再改名，避免写到一半失败留下半截文件。
//
// 直接 os.WriteFile 在进程被杀/磁盘满时会得到一个截断的文件，
// 而用户当时看到的是「AI 说改好了」——这种损坏最难排查。
func writeFileAtomic(path string, data []byte, mode os.FileMode) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".qd-edit-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer func() { _ = os.Remove(tmpName) }() // 成功后这里会失败，无害
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	// Windows 上 Chmod 基本无效，失败不影响结果
	_ = os.Chmod(tmpName, mode.Perm())
	return os.Rename(tmpName, path)
}

// locateOccurrences 列出 old_string 出现的位置，给「多处匹配」的报错用。
func locateOccurrences(content, want string, max int) string {
	var parts []string
	from := 0
	for len(parts) < max {
		i := strings.Index(content[from:], want)
		if i < 0 {
			break
		}
		abs := from + i
		line := 1 + strings.Count(content[:abs], "\n")
		lineText := strings.TrimSpace(lineAt(content, line))
		parts = append(parts, fmt.Sprintf("第 %d 行「%s」", line, mcpsrv.TruncateRunes(lineText, 80)))
		from = abs + len(want)
	}
	return strings.Join(parts, "、")
}

// suggestSimilarBlock 在 old_string 匹配不上时，找出最接近的行，让模型自己修参数。
//
// 只回「没找到」是最浪费的一步：模型只能整份重读，然后再猜一次。
func suggestSimilarBlock(content, want string) string {
	var anchor string
	for _, ln := range strings.Split(want, "\n") {
		if t := strings.TrimSpace(ln); len([]rune(t)) > len([]rune(anchor)) {
			anchor = t
		}
	}
	if len([]rune(anchor)) < 6 {
		return "old_string 太短（少于 6 个字符），无法给出相似位置；请先 file_read 确认原文再改"
	}
	lines := strings.Split(content, "\n")
	collect := func(cmp func(string) bool) []string {
		var hits []string
		for i, ln := range lines {
			if cmp(ln) {
				hits = append(hits, fmt.Sprintf("第 %d 行：%s", i+1, mcpsrv.TruncateRunes(strings.TrimSpace(ln), 140)))
				if len(hits) >= 3 {
					break
				}
			}
		}
		return hits
	}
	hits := collect(func(ln string) bool { return strings.Contains(ln, anchor) })
	if len(hits) == 0 {
		// 缩进/空格不一致是最常见的原因，去掉空白再比一次
		compact := strings.Join(strings.Fields(anchor), "")
		hits = collect(func(ln string) bool {
			return strings.Contains(strings.Join(strings.Fields(ln), ""), compact)
		})
		if len(hits) > 0 {
			return "\n文件里这几行内容接近但空白不同，请按文件里的实际缩进重写 old_string：\n" + strings.Join(hits, "\n")
		}
		return "\n没有找到相近的行：可能文件已经变了，或路径不对。请重新 file_read 确认。"
	}
	return "\n文件里这几行最接近（检查缩进、空格、引号是否与原文完全一致）：\n" + strings.Join(hits, "\n")
}

// lineAt 取第 n 行（1 起）。
func lineAt(content string, n int) string {
	if n < 1 {
		return ""
	}
	lines := strings.Split(content, "\n")
	if n > len(lines) {
		return ""
	}
	return lines[n-1]
}

// -------- file_write --------

// fileWrite 创建（或整份覆盖）一个文本文件。
//
// 为什么必须有它：file_edit 要求「文件已存在且 old_string 能匹配」，
// 于是「帮我写一份 xxx.md」这类最常用的请求根本没有对应工具——模型只能去
// run_command 里 echo / Set-Content / node -e 造文件。那条路在 Windows 上
// 极易出错（cmd 的引号与 ^ 转义、PowerShell 的 UTF-16 默认编码、中文乱码），
// 失败后模型还会改着法子重试，用户看到的是一串莫名其妙的命令。
//
// 两条保护刻意保留：
//   - 已存在时默认不覆盖（overwrite=false）。整份覆盖会静默吃掉用户手改的内容，
//     而「新建文件」这个诉求本身不需要覆盖。
//   - 内容与现有文件完全一致时直接返回「无改动」，不发一次无意义的写盘
//     （模型的重复调用会被上层拦截，但换个顺序/空格再发一次仍会走到这里）。
func fileWrite(ctx context.Context, d Deps, args map[string]any) (any, error) {
	path, err := fsguard.ResolveWrite(d.db(), mcpsrv.PathArg(args, "path"), mcpsrv.Cwd(args))
	if err != nil {
		return nil, err
	}
	raw, ok := args["content"]
	if !ok {
		return nil, errors.New("缺少参数 content（要写入的完整内容）；想写空文件请显式传空字符串")
	}
	content, _ := raw.(string)
	if len(content) > fileWriteMaxBytes {
		return nil, fmt.Errorf("内容有 %d 字节，超过 %dMB 上限；大文件请用 run_command 配合脚本生成，或拆到多个文件",
			len(content), fileWriteMaxBytes>>20)
	}
	if err := guardWritableFile(path); err != nil {
		return nil, err
	}

	existed := false
	mode := os.FileMode(0o644)
	// 旧内容留着算 diff：只在「比较是否无改动」那里读一次是不够的，
	// 覆盖写入时同样需要它才能画出「从什么变成什么」。
	oldContent := ""
	if fi, serr := os.Stat(path); serr == nil {
		if fi.IsDir() {
			return nil, fmt.Errorf("%s 是目录，不是文件；要往目录里加文件请把文件名写在路径里", path)
		}
		existed = true
		mode = fi.Mode()
		if fi.Size() > fileWriteMaxBytes {
			return nil, fmt.Errorf("%s 有 %d 字节，超过 %dMB 上限；这类文件应该用命令处理",
				path, fi.Size(), fileWriteMaxBytes>>20)
		}
		if old, rerr := os.ReadFile(path); rerr == nil {
			oldContent = string(old)
			if oldContent == content {
				return map[string]any{
					"path":    path,
					"created": false,
					"changed": false,
					"bytes":   len(content),
					"note":    "文件内容与要写入的完全一致，没有重复写盘",
				}, nil
			}
		}
		if !mcpsrv.ArgBool(args, "overwrite") {
			return nil, fmt.Errorf("%s 已存在（%d 字节），本次未覆盖。要修改它请先 file_read 看原文，再用 file_edit 精确替换；"+
				"确实要整份替换请传 overwrite=true", path, fi.Size())
		}
	}

	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("创建目录 %s 失败：%v", dir, err)
	}
	// 写前快照：新建文件同样要记（existed=false），否则回滚时不知道该把它删掉，
	// 用户会看到一个「回滚了但多出一个文件」的半成品状态。
	if err := snapshotBeforeWrite(ctx, "file_write", path); err != nil {
		return nil, err
	}
	if err := writeFileAtomic(path, []byte(content), mode); err != nil {
		return nil, fmt.Errorf("写入失败：%v", err)
	}

	added := 0
	if content != "" {
		added = strings.Count(content, "\n") + 1
	}
	verb := "新建"
	if existed {
		verb = "覆盖"
	}
	logger.I("[mcp] file_write %s %s %d 字节 +%d 行", path, verb, len(content), added)
	// 新建文件时 oldContent 是空串，unifiedDiff 会给出 `@@ -0,0 +1,N @@`——
	// 与 git 对新增文件的表现一致，前端不用为此写第二个分支。
	diffText, _, _ := unifiedDiff(oldContent, content)
	res := map[string]any{
		"path":       path,
		"created":    !existed,
		"changed":    true,
		"bytes":      len(content),
		"addedLines": added,
		"diff":       diffText,
		"tip":        "已写入磁盘。要再改它请 file_read 后用 file_edit 精确替换，不要整份重写",
	}
	attachHooks(res, d, mcpsrv.Cwd(args), "afterEdit", map[string]string{"file": path})
	// WP18：落在 quickdock/ 却没进 .gitignore 时提醒一句（不改用户的文件）。
	if hint := ScratchGitignoreHint(mcpsrv.Cwd(args), path); hint != "" {
		res["scratchHint"] = hint
	}
	return res, nil
}

// -------- run_command --------

// runCommand 在项目目录里执行一条命令。
//
// ctx 是整个工具里唯一能「停下来」的东西：用户点停止时，上游请求的 ctx 会被取消，
// 这里据此把进程树杀掉。以前它自己开了一个 context.Background()，等于把这条路
// 掐断了——界面上对话已经停了，命令还在后台跑满超时（默认 60 秒，最长 600 秒），
// 一次全盘检索或构建就能让整台机器卡住，而用户以为自己已经停了。
func runCommand(ctx context.Context, d Deps, args map[string]any) (any, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	command := strings.TrimSpace(mcpsrv.Arg(args, "command"))
	if command == "" {
		return nil, errors.New("缺少参数 command（要执行的命令）")
	}
	dir, err := fsguard.ResolveWrite(d.db(), mcpsrv.Arg(args, "cwd"), mcpsrv.Cwd(args))
	if err != nil {
		return nil, err
	}
	if info, err := os.Stat(dir); err != nil {
		return nil, fmt.Errorf("工作目录不可用：%v", err)
	} else if !info.IsDir() {
		dir = filepath.Dir(dir)
	}

	// 风险判定：high 一律不执行，把命令交还给人。
	if level, note := aiutil.LocalCmdDangerRules.Eval(command); level == "high" {
		return nil, fmt.Errorf("这条命令被判定为高危，未执行：%s\n命令：%s\n"+
			"请把命令原样告诉用户，让他在终端里自己确认后运行", note, command)
	}
	for _, rule := range codeAgentDangerRules {
		if rule.re.MatchString(command) {
			return nil, fmt.Errorf("这条命令会破坏未提交的工作，未执行：%s\n命令：%s\n"+
				"如果确实要做，请让用户自己在终端里执行", rule.note, command)
		}
	}
	// 供应链类（WP6）：改包源、交凭据、从任意仓库执行 build script。
	//
	// 必须放在**执行前**而不是「沉淀（记住本目录都允许）时」：
	// 沉淀改变的只是「要不要问」，不是「允不允许」。用户批准过
	// 「本目录都允许 npm」之后，`npm config set registry http://10.x/`
	// 依然要在这里被拒——否则一次省事的批准就等于把供应链交出去。
	for _, rule := range codeAgentSupplyChainRules {
		if rule.re.MatchString(command) {
			return nil, fmt.Errorf("这条命令会动包源或凭据，未执行：%s\n命令：%s\n"+
				"如果确实要做，请让用户自己在终端里执行", rule.note, command)
		}
	}

	// 执行前钩子（C3）：项目自己配的检查（比如「装依赖前先看 lock 有没有冲突」）。
	// 放在风险判定之后：高危命令根本不会执行，没必要再为它跑一轮钩子；
	// 也放在审批之后（闸门在 execOneToolCall 里，这里已经过了）。
	hookNote := runAIHooks(d, dir, "beforeCommand", map[string]string{"command": command})

	// 后台模式：立刻返回 jobId，进程继续跑，输出写进 <dataDir>/ai_jobs/<id>.log。
	// 放在风险判定之后、超时之前——后台任务没有超时（它的存在意义就是长跑），
	// 但高危命令照样不执行。
	if v, ok := args["background"]; ok {
		if b, isb := v.(bool); isb && b {
			bg, err := startBackgroundCommand(ctx, d, command, dir)
			if err != nil {
				return nil, err
			}
			if hookNote != "" {
				bg["hooks"] = hookNote
			}
			return bg, nil
		}
	}

	timeoutSec := mcpsrv.ArgInt(args, "timeout_sec", runCmdDefaultSec)
	if timeoutSec <= 0 {
		timeoutSec = runCmdDefaultSec
	}
	if timeoutSec > runCmdMaxSec {
		timeoutSec = runCmdMaxSec
	}
	// 超时 = 「这次不再等它」，不是「把它杀掉」。
	//
	// 所以这里的 deadline 不绑到 exec.Cmd 上：一旦用 CommandContext，上下文到期时
	// os/exec 自己就会把整组进程杀了，想接手都接不回来。到点后进程还活着就转后台
	// （见 handoffToBackground），只有用户点停止、或纯等待命令才真的杀。
	runCtx, cancel := context.WithTimeout(ctx, time.Duration(timeoutSec)*time.Second)
	defer cancel()

	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		shell := os.Getenv("COMSPEC")
		if shell == "" {
			shell = "cmd.exe"
		}
		// /d 关掉 AutoRun：注册表里配了 autorun 时，别的软件可能往每条命令前塞东西。
		cmd = sysutil.Command(shell, "/d", "/s", "/c", command)
	} else {
		cmd = sysutil.Command("/bin/sh", "-c", command)
	}
	cmd.Dir = dir
	cmd.Env = commandEnv(d)
	// 独立进程组：要杀的时候能整组杀掉，而不是留下 npm→node 这样的孙子进程继续占端口。
	setProcessGroup(cmd)
	// 真正不讲理地握着管道的进程：进程退出后最多再等这么久就返回结果。
	cmd.WaitDelay = runCmdKillGrace

	outBuf := &cappedBuffer{max: runCmdMaxOutput}
	errBuf := &cappedBuffer{max: runCmdMaxOutput}

	// 实时输出：命令跑几十秒时，卡片上要能边跑边看（见 cmd_stream.go）。
	// 两路共用一个 stream，卡片上的顺序因此与终端一致；缓冲区仍各自一份，
	// 最终结果里的 stdout / stderr 语义不变。
	//
	// 没挂回调（单测、后台执行、子 agent）时保持原来的写法，一个字节都不多走。
	var stream *cmdStream
	if emit := CmdProgressFrom(ctx); emit != nil {
		callID := ToolCallIDFrom(ctx)
		stream = newCmdStream(func(add, tail string) { emit(callID, add, tail) })
		defer stream.Close()
	}
	// 输出端用 switchWriter 包一层：超时转后台时要能换成日志文件。
	// snap 把「切换前已捕获的内容」抄进日志开头，用户翻日志时不至于只有后半截。
	outW := newSwitchWriter(outBuf, "stdout", func() string { return platform.DecodeConsoleText(outBuf.String()) })
	errW := newSwitchWriter(errBuf, "stderr", func() string { return platform.DecodeConsoleText(errBuf.String()) })
	if stream != nil {
		outW.w = io.MultiWriter(outBuf, stream)
		errW.w = io.MultiWriter(errBuf, stream)
	}
	cmd.Stdout, cmd.Stderr = outW, errW

	started := time.Now()
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("无法启动命令：%v", err)
	}
	// Wait 单独在一个 goroutine 里：主流程要能同时等「进程结束」和「到点 / 被停止」，
	// 而 Wait 只能调一次——转后台那条路正是靠这个 channel 把结果接过去的。
	waitCh := make(chan error, 1)
	go func() { waitCh <- cmd.Wait() }()

	var (
		waitErr   error
		finished  bool
		killStuck bool
	)
	select {
	case waitErr = <-waitCh:
		finished = true
	case <-runCtx.Done():
		// 让一拍：命令可能恰好在超时那一刻退出，那它算「跑完了」，不该转后台。
		select {
		case waitErr = <-waitCh:
			finished = true
		default:
		}
	}
	if !finished {
		if errors.Is(runCtx.Err(), context.DeadlineExceeded) && !isWaitOnlyCommand(command) {
			p := &jobProc{
				cmd: cmd, dir: dir, command: command, startedAt: started,
				convID: ConvIDFrom(ctx), col: jobCollectorFrom(ctx),
			}
			if res, ok := handoffToBackground(ctx, d, p, outW, errW, waitCh, time.Since(started)); ok {
				return res, nil
			}
		}
		// 用户点停止，或纯等待命令超时：整组杀掉，别把 CPU 和端口留在后台。
		killCommandTree(cmd, dir)
		// 等待必须有上限：taskkill 被权限/安全软件拦下、或孙进程仍攥着输出管道时，
		// cmd.Wait() 不会返回（本机可复现：Access denied 后一直挂到命令自然结束）。
		// 到点就按「没能终止」返回，绝不把调用方（以及整轮 AI 任务）卡死在这里。
		select {
		case waitErr = <-waitCh:
		case <-time.After(runCmdKillGrace):
			killStuck = true
		}
	}
	duration := time.Since(started)

	timedOut := !finished && errors.Is(runCtx.Err(), context.DeadlineExceeded)
	canceled := !finished && errors.Is(runCtx.Err(), context.Canceled)
	if timedOut {
		// 再等一小会儿让输出落盘，否则「超时」那条结果里常常啥都没有。
		deadline := time.Now().Add(runCmdKillGrace)
		for time.Now().Before(deadline) && errBuf.buf.Len() == 0 && outBuf.buf.Len() == 0 {
			time.Sleep(50 * time.Millisecond)
		}
	}

	exitCode := 0
	if waitErr != nil {
		var ee *exec.ExitError
		if errors.As(waitErr, &ee) {
			exitCode = ee.ExitCode()
		} else if !timedOut && !canceled {
			return nil, fmt.Errorf("命令执行失败：%v", waitErr)
		}
	}

	logger.I("[mcp] run_command %s → exit=%d 耗时=%v 输出=%d+%d 字节",
		dir, exitCode, duration.Round(time.Millisecond), outBuf.buf.Len(), errBuf.buf.Len())

	// 解码不能省：cmd.exe 自己写的提示（「'head' 不是内部或外部命令」）按 OEM
	// 代码页输出，中文系统是 936。原样收下就是每个汉字一个 U+FFFD，模型拿到一坨
	// 乱码只能瞎猜，用户看到的卡片也一样。
	stdoutText := platform.DecodeConsoleText(outBuf.String())
	stderrText := platform.DecodeConsoleText(errBuf.String())

	res := map[string]any{
		"cwd":        dir,
		"command":    command,
		"exitCode":   exitCode,
		"ok":         exitCode == 0 && !timedOut && !canceled,
		"stdout":     stdoutText,
		"stderr":     stderrText,
		"durationMs": duration.Milliseconds(),
		"timeout":    timedOut,
	}
	if canceled {
		// 落库与卡片都要能看出「这是被停掉的，不是命令自己失败」。两者在
		// 用户眼里差别很大：前者是他按了停止，后者要他去查问题。
		res["canceled"] = true
		res["note"] = "用户停止了本轮任务，命令已连同子进程一起终止"
	}
	if killStuck {
		// 杀不掉（权限不足 / 安全软件拦截 / 孙进程还攥着管道）时，绝不能
		// 让调用方以为命令已经干净结束：exitCode 此时是 0，ok 会被算成 true。
		// 明确标成失败并说清后果，用户至少知道要自己去收尾。
		res["ok"] = false
		res["canceled"] = true
		res["note"] = fmt.Sprintf("已请求终止命令，但 %v 内没能确认它退出（可能被权限或安全软件拦截，"+
			"或有孙进程仍占用输出管道），请检查该进程是否还在运行", runCmdKillGrace)
	}
	if timedOut {
		// 走到这里只有两种可能：纯等待命令（sleep 类），或者转后台失败（没库 /
		// 建不出日志）。两种都不该让模型以为「再等一下就行」，说清楚是哪一种。
		if isWaitOnlyCommand(command) {
			res["note"] = fmt.Sprintf("这条命令只是在等待，超过 %d 秒后已结束——等待类命令没有产出，"+
				"转后台既不解决任何问题也看不到进度。要等一段时间再继续，请用 background=true 起，或在脚本里等", timeoutSec)
		} else {
			res["note"] = fmt.Sprintf("命令超过 %d 秒仍未结束，且此时无法转入后台（数据库不可用），已连同子进程一起终止。"+
				"下次请用 background=true 起成后台任务", timeoutSec)
		}
	}
	if outBuf.truncated || errBuf.truncated {
		res["outputTruncated"] = true
		res["outputNote"] = fmt.Sprintf("输出超过 %dKB，只保留了前段；要完整结果请把输出重定向到文件再用 file_read", runCmdMaxOutput>>10)
	}
	if level, note := aiutil.LocalCmdDangerRules.Eval(command); level == "medium" {
		res["warning"] = note
	}
	if hookNote != "" {
		res["hooks"] = hookNote
	}
	return res, nil
}

// commandEnv 构造命令的环境变量：在继承当前环境的基础上，把 QuickDock 托管的
// 运行时 bin 目录前插到 PATH。
//
// 为什么必须做：GUI 进程读到的是注册表里的 PATH，与用户终端里的经常不一样。
// 不补这一步，「npm 找不到」「go 不是内部或外部命令」会变成这个工具最常见的失败，
// 而用户明明在终端里跑得好好的。
func commandEnv(d Deps) []string {
	env := os.Environ()
	if d.env() == nil {
		return env
	}
	var extra []string
	for _, rt := range []envengine.Runtime{
		envengine.RuntimeNode, envengine.RuntimeGo, envengine.RuntimeGit,
		envengine.RuntimePython, envengine.RuntimeBun, envengine.RuntimePHP,
	} {
		if dir := d.env().BinDirFor(rt, ""); dir != "" {
			extra = append(extra, dir)
		}
	}
	if len(extra) == 0 {
		return env
	}
	// 只在 PATH 里查一次，其它环境变量原样保留。
	for i, kv := range env {
		if len(kv) > 5 && strings.EqualFold(kv[:5], "PATH=") {
			env[i] = "PATH=" + strings.Join(extra, string(os.PathListSeparator)) + string(os.PathListSeparator) + kv[5:]
			return env
		}
	}
	return append(env, "PATH="+strings.Join(extra, string(os.PathListSeparator)))
}

// isWaitOnlyCommand 判断这条命令是不是「纯等待」。
//
// 纯等待（sleep / 等几秒 / timeout /t）超时后不转后台：它没有输出、没有中间产物，
// 转过去只是给任务面板塞一条永远没人看的记录，用户还得自己去找它停掉。
// 与同类工具「超时自动转后台，sleep 除外」是同一个判断。
//
// 只看「整条命令就是一句等待」这一种形态：`sleep 5 && node x.js` 里有产出，
// 属于正常命令，照常转后台。
func isWaitOnlyCommand(command string) bool {
	c := strings.ToLower(strings.TrimSpace(command))
	if c == "" {
		return false
	}
	for _, p := range []string{"sleep ", "sleep\t", "start-sleep", "timeout /t", "timeout/t"} {
		if strings.HasPrefix(c, p) {
			return true
		}
	}
	return false
}

// killCommandTree 连同子进程一起终止。
//
// Go 的 CommandContext 只会 kill 直接子进程：npm 自己退了，它拉起的 node 还活着并占着端口，
// 用户下次启动就报「端口被占用」——这正是 dsh 那边踩过的坑（见 internal/dsh 的 killProcessTree）。
// 平台相关部分在 tools_code_windows.go / tools_code_unix.go。
func killCommandTree(cmd *exec.Cmd, dir string) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	killProcessGroup(cmd)
}

// cappedBuffer 限制写入量的缓冲区。
//
// 必须「假装写成功」返回 len(p)：返回短写会让 os/exec 认为管道出错并提前中断命令，
// 表现为「命令莫名其妙失败」，而真实原因只是我们不想要那么多输出。
type cappedBuffer struct {
	buf       bytes.Buffer
	max       int
	truncated bool
}

func (c *cappedBuffer) Write(p []byte) (int, error) {
	if c.buf.Len() >= c.max {
		c.truncated = true
		return len(p), nil
	}
	remain := c.max - c.buf.Len()
	if len(p) > remain {
		c.buf.Write(p[:remain])
		c.truncated = true
		return len(p), nil
	}
	c.buf.Write(p)
	return len(p), nil
}

func (c *cappedBuffer) String() string {
	return c.buf.String()
}

// -------- check_workdir --------

// checkWorkdir 探测一个目录是什么项目、该怎么跑。
//
// 存在的理由：模型在一个陌生目录里做的第一件事往往是猜——猜 npm 还是 pnpm、
// 猜有没有装依赖、猜类型检查跑什么。每猜错一次就是一轮 token。
// 这里把「看文件就能知道」的部分一次性告诉它。
func checkWorkdir(d Deps, args map[string]any) (any, error) {
	raw := mcpsrv.PathArg(args, "path")
	if raw == "" {
		raw = mcpsrv.Cwd(args)
	}
	if raw == "" {
		return nil, errors.New("不知道要探测哪个目录：当前对话没有绑定工作目录，请传 path")
	}
	dir, err := fsguard.ResolveReadScopedExtra(d.db(), raw, mcpsrv.Scope(args), mcpsrv.Allowed(args), false)
	if err != nil {
		return nil, err
	}
	info, err := os.Stat(dir)
	if err != nil {
		return nil, fmt.Errorf("无法访问 %s：%v", dir, err)
	}
	if !info.IsDir() {
		dir = filepath.Dir(dir)
	}

	entries, _ := os.ReadDir(dir)
	names := make(map[string]bool, len(entries))
	top := make([]string, 0, 20)
	for _, e := range entries {
		names[e.Name()] = true
		if len(top) < 20 {
			top = append(top, e.Name())
		}
	}
	has := func(list ...string) bool {
		for _, n := range list {
			if names[n] {
				return true
			}
		}
		return false
	}

	out := map[string]any{"path": dir, "topEntries": top}
	kinds := []string{}
	suggest := []string{}
	gitIgnored := []string{"node_modules", "dist", "build", ".venv", "target", "vendor"}

	// ---- Node / 前端 ----
	if names["package.json"] {
		kinds = append(kinds, "node")
		pkg := map[string]any{}
		if data, rerr := os.ReadFile(filepath.Join(dir, "package.json")); rerr == nil {
			var parsed struct {
				Name            string            `json:"name"`
				Version         string            `json:"version"`
				PackageManager  string            `json:"packageManager"`
				Scripts         map[string]string `json:"scripts"`
				Dependencies    map[string]string `json:"dependencies"`
				DevDependencies map[string]string `json:"devDependencies"`
			}
			if json.Unmarshal(data, &parsed) == nil {
				if parsed.Name != "" {
					pkg["name"] = parsed.Name
					out["name"] = parsed.Name
				}
				if parsed.Version != "" {
					pkg["version"] = parsed.Version
				}
				if len(parsed.Scripts) > 0 {
					pkg["scripts"] = parsed.Scripts
				}
				pm := detectNodePM(dir, names, parsed.PackageManager)
				pkg["packageManager"] = pm
				pkg["depsInstalled"] = names["node_modules"]
				if fw := detectFramework(parsed.Dependencies, parsed.DevDependencies); fw != "" {
					pkg["framework"] = fw
				}
				if !names["node_modules"] {
					suggest = append(suggest, pm+" install")
				}
				for _, s := range []string{"dev", "build", "test", "lint", "typecheck", "check"} {
					if _, ok := parsed.Scripts[s]; ok {
						suggest = append(suggest, pm+" run "+s)
					}
				}
				if names["tsconfig.json"] {
					suggest = append(suggest, "npx tsc --noEmit")
				}
			}
		}
		if pkg["packageManager"] == nil {
			pkg["packageManager"] = detectNodePM(dir, names, "")
		}
		if _, ok := pkg["depsInstalled"]; !ok {
			pkg["depsInstalled"] = names["node_modules"]
		}
		out["node"] = pkg
	}

	// ---- Go ----
	if names["go.mod"] {
		kinds = append(kinds, "go")
		g := map[string]any{}
		if data, rerr := os.ReadFile(filepath.Join(dir, "go.mod")); rerr == nil {
			for _, ln := range strings.Split(string(data), "\n") {
				t := strings.TrimSpace(ln)
				if strings.HasPrefix(t, "module ") {
					g["module"] = strings.TrimSpace(strings.TrimPrefix(t, "module "))
				}
				if strings.HasPrefix(t, "go ") {
					g["goVersion"] = strings.TrimSpace(strings.TrimPrefix(t, "go "))
				}
			}
		}
		g["vendored"] = names["vendor"]
		out["go"] = g
		suggest = append(suggest, "go build ./...", "go vet ./...")
	}

	// ---- 其它语言：只报类型与建议命令，不深入解析 ----
	if has("Cargo.toml") {
		kinds = append(kinds, "rust")
		suggest = append(suggest, "cargo check", "cargo test")
	}
	if has("pyproject.toml", "requirements.txt", "setup.py", "Pipfile") {
		kinds = append(kinds, "python")
		out["python"] = map[string]any{
			"venvPresent": has(".venv", "venv"),
			"manager":     pyManager(names),
		}
		if !has(".venv", "venv") {
			suggest = append(suggest, "python -m venv .venv")
		}
	}
	if has("pom.xml", "build.gradle", "build.gradle.kts") {
		kinds = append(kinds, "java")
		suggest = append(suggest, "mvn -q -DskipTests compile")
	}
	if has("composer.json") {
		kinds = append(kinds, "php")
		if !names["vendor"] {
			suggest = append(suggest, "composer install")
		}
	}
	if has("Gemfile") {
		kinds = append(kinds, "ruby")
		if !names["Gemfile.lock"] || !names["vendor"] {
			suggest = append(suggest, "bundle install")
		}
	}
	if hasDotNetProject(entries) {
		kinds = append(kinds, "dotnet")
		suggest = append(suggest, "dotnet build")
	}
	if len(kinds) == 0 {
		kinds = append(kinds, "unknown")
	}
	out["kinds"] = kinds

	// ---- git ----
	if info, err := os.Stat(filepath.Join(dir, ".git")); err == nil {
		g := map[string]any{"isRepo": true, "isWorktreeFile": info.Mode().IsRegular()}
		if top, _, e := runGit(d, dir, "rev-parse", "--show-toplevel"); e == nil {
			g["root"] = strings.TrimSpace(top)
		}
		if b, _, e := runGit(d, dir, "rev-parse", "--abbrev-ref", "HEAD"); e == nil {
			g["branch"] = strings.TrimSpace(b)
		}
		if st, _, e := runGit(d, dir, "status", "--porcelain=v1"); e == nil {
			n := 0
			for _, ln := range strings.Split(st, "\n") {
				if strings.TrimSpace(ln) != "" {
					n++
				}
			}
			g["changedFiles"] = n
			g["clean"] = n == 0
		}
		out["git"] = g
	} else {
		out["git"] = map[string]any{"isRepo": false}
		suggest = append(suggest, "git init")
	}

	out["suggestedCommands"] = suggest
	out["ignoredDirs"] = gitIgnored
	out["tip"] = "suggestedCommands 只是根据文件推断的候选命令，执行前先看 dependencies/scripts 是否真的匹配；" +
		"跑之前可用 dir_list 或 file_read 再确认"
	return out, nil
}

// detectNodePM 判断这个项目用哪个包管理器。
//
// 判据顺序是刻意的：锁文件是「事实」（谁生成的锁就是谁在用），
// package.json 的 packageManager 字段是「声明」，两者冲突时以锁文件为准——
// 用错包管理器会产生第二个锁文件，把项目搞脏。
func detectNodePM(dir string, names map[string]bool, declared string) string {
	switch {
	case names["pnpm-lock.yaml"]:
		return "pnpm"
	case names["yarn.lock"]:
		return "yarn"
	case names["bun.lockb"], names["bun.lock"]:
		return "bun"
	case names["package-lock.json"]:
		return "npm"
	}
	if declared != "" {
		if i := strings.Index(declared, "@"); i > 0 {
			return declared[:i]
		}
		return declared
	}
	return "npm"
}

// detectFramework 从依赖里认出常见框架，让模型知道「这是个 Vue 项目」而不是只能看到一堆包名。
func detectFramework(deps, devDeps map[string]string) string {
	known := []struct{ pkg, label string }{
		{"next", "next"}, {"nuxt", "nuxt"}, {"react", "react"}, {"vue", "vue"},
		{"svelte", "svelte"}, {"@angular/core", "angular"}, {"vite", "vite"},
		{"express", "express"}, {"fastify", "fastify"}, {"nest", "nest"},
	}
	for _, k := range known {
		if _, ok := deps[k.pkg]; ok {
			return k.label
		}
		if _, ok := devDeps[k.pkg]; ok {
			return k.label
		}
	}
	return ""
}

func pyManager(names map[string]bool) string {
	switch {
	case names["poetry.lock"]:
		return "poetry"
	case names["Pipfile.lock"]:
		return "pipenv"
	case names["uv.lock"]:
		return "uv"
	case names["pyproject.toml"]:
		return "pip (pyproject)"
	}
	return "pip"
}

func hasDotNetProject(entries []os.DirEntry) bool {
	for _, e := range entries {
		n := strings.ToLower(e.Name())
		if strings.HasSuffix(n, ".sln") || strings.HasSuffix(n, ".csproj") {
			return true
		}
	}
	return false
}
