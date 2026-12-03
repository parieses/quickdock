// 冲突解决：把「合并/摘取/变基没走完，只能去终端」这段中间态收进界面。
//
// 范围克制：
//   - 只解决**当前仓库已经处于冲突态**的文件，不引入交互式 rebase / reset --hard /
//     行级暂存——那三件都需要完整上下文逐块决策，做半套会把仓库留在界面看不到
//     的中间态（见 service.go 顶部注释）。
//   - 冲突三路内容用 `git show :1/:2/:3:<path>` 读；新增/删除冲突某路可能不存在，
//     空串即「没有这一路」，不报错。
//   - 写入解决结果走普通文件写 + `git add`，与用户在编辑器里改完再暂存完全等价，
//     不用 git checkout --ours/theirs 覆盖用户还没决定好的其它改动。
package git

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"quickdock/services"
)

// ConflictOp 当前卡住的操作类型。none=有未解决的索引冲突但不在 merge/rebase 流程里
// （例如 stash apply 撞出来的冲突），此时只能解决后手动提交。
type ConflictOp string

const (
	ConflictNone       ConflictOp = "none"
	ConflictMerge      ConflictOp = "merge"
	ConflictRebase     ConflictOp = "rebase"
	ConflictCherryPick ConflictOp = "cherry-pick"
	ConflictRevert     ConflictOp = "revert"
)

// ConflictFile 一个未解决文件，含三路内容与当前工作区（带 <<<<<<< 标记）的原文。
type ConflictFile struct {
	Path   string `json:"path"`
	Status string `json:"status"` // DD / AU / UD / UA / DU / UU / AA / UU
	Base   string `json:"base"`   // :1，共同祖先；可能为空
	Ours   string `json:"ours"`   // :2，当前分支
	Theirs string `json:"theirs"` // :3，对方分支
	Work   string `json:"work"`   // 工作区当前内容（用户已手工改过也能看到）
}

// ConflictState 冲突态总览：前端据此显示「继续 / 退出 / 只剩手动提交」三档按钮。
type ConflictState struct {
	Active      bool           `json:"active"`
	Op          ConflictOp     `json:"op"`
	OpLabel     string         `json:"opLabel"`
	Files       []ConflictFile `json:"files"`
	CanAbort    bool           `json:"canAbort"`
	CanContinue bool           `json:"canContinue"`
}

// conflictOp 探测 git 写在 .git 里的进行中标记。顺序有讲究：
// rebase-merge / rebase-apply 与 MERGE_HEAD 可能同时存在，以 rebase 为准。
func conflictOp(bin, dir string) ConflictOp {
	gitDir := outTrim(bin, dir, "rev-parse", "--git-dir")
	if gitDir == "" {
		gitDir = filepath.Join(dir, ".git")
	}
	if !filepath.IsAbs(gitDir) {
		gitDir = filepath.Join(dir, gitDir)
	}
	exists := func(name string) bool {
		st, err := os.Stat(filepath.Join(gitDir, name))
		return err == nil && !st.IsDir()
	}
	if exists("rebase-merge") || exists("rebase-apply") {
		return ConflictRebase
	}
	if exists("CHERRY_PICK_HEAD") {
		return ConflictCherryPick
	}
	if exists("REVERT_HEAD") {
		return ConflictRevert
	}
	if exists("MERGE_HEAD") {
		return ConflictMerge
	}
	return ConflictNone
}

func outTrim(bin, dir string, args ...string) string {
	out, _, err := run(bin, dir, cmdTimeout, args...)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(out)
}

var conflictCodes = map[string]bool{
	"DD": true, "AU": true, "UD": true,
	"UA": true, "DU": true, "AA": true, "UU": true,
}

// GitConflictState 读取当前冲突态与每个文件的三路内容。
// 没有冲突时返回 active=false（前端据此收起面板），不报错。
func (s *GitService) GitConflictState(path string) *services.ApiResult {
	bin, err := findGit()
	if err != nil {
		return services.Fail(err)
	}
	op := conflictOp(bin, path)
	st := ConflictState{Active: false, Op: op, Files: []ConflictFile{},
		CanAbort: op != ConflictNone, CanContinue: op != ConflictNone}
	// status --porcelain 的 XY 两列：X=索引状态，Y=工作区状态；冲突码见 git-status 文档。
	out, _, err := run(bin, path, cmdTimeout, "status", "--porcelain=v1", "--untracked-files=no")
	if err != nil {
		return services.FailMsg("读取冲突状态失败：" + err.Error())
	}
	for _, line := range strings.Split(out, "\n") {
		if len(line) < 4 {
			continue
		}
		code := line[:2]
		if !conflictCodes[code] {
			continue
		}
		p := strings.TrimSpace(line[3:])
		// rename 冲突的 porcelain 行可能带 "old -> new"，取箭头右边才是有效路径。
		if i := strings.LastIndex(p, " -> "); i >= 0 {
			p = p[i+4:]
		}
		cf := ConflictFile{Path: p, Status: code,
			Base:   stageText(bin, path, 1, p),
			Ours:   stageText(bin, path, 2, p),
			Theirs: stageText(bin, path, 3, p)}
		if data, e := os.ReadFile(filepath.Join(path, filepath.FromSlash(p))); e == nil {
			cf.Work = string(data)
		}
		st.Files = append(st.Files, cf)
	}
	st.Active = op != ConflictNone || len(st.Files) > 0
	switch op {
	case ConflictMerge:
		st.OpLabel = "合并"
	case ConflictRebase:
		st.OpLabel = "变基"
	case ConflictCherryPick:
		st.OpLabel = "摘取提交"
	case ConflictRevert:
		st.OpLabel = "撤销提交"
	default:
		st.OpLabel = "未完成的冲突"
		st.CanAbort = false
		st.CanContinue = false
	}
	return services.Ok(st)
}

// stageText 读索引第 N 路内容；不存在（新增/删除冲突）返回空串，不视为错误。
func stageText(bin, dir string, stage int, path string) string {
	out, _, err := run(bin, dir, cmdTimeout, "show", ":"+string(rune('0'+stage))+":"+path)
	if err != nil {
		return ""
	}
	return out
}

// GitResolveConflict 把用户写好的内容落到冲突文件并暂存，标记这一条已解决。
// content 为空是合法输入（用户决定删掉这个文件）；此时仍走 git add -A 让删除生效。
func (s *GitService) GitResolveConflict(path, file, content string) *services.ApiResult {
	if strings.TrimSpace(file) == "" {
		return services.FailMsg("缺少要解决的冲突文件")
	}
	bin, err := findGit()
	if err != nil {
		return services.Fail(err)
	}
	// 路径必须在仓库内且确实处于冲突态：防止借这个接口写任意文件。
	r := s.GitConflictState(path)
	if r.Code != 0 {
		return r
	}
	st, _ := r.Data.(ConflictState)
	ok := false
	for _, f := range st.Files {
		if f.Path == file {
			ok = true
			break
		}
	}
	if !ok {
		return services.FailMsg("这个文件不在当前冲突列表里")
	}
	full := filepath.Join(path, filepath.FromSlash(file))
	if content == "" {
		if err := os.Remove(full); err != nil && !errors.Is(err, os.ErrNotExist) {
			return services.FailMsg("删除冲突文件失败：" + err.Error())
		}
	} else {
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			return services.Fail(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			return services.FailMsg("写入解决结果失败：" + err.Error())
		}
	}
	if _, errOut, e := run(bin, path, cmdTimeout, "add", "-A", "--", file); e != nil {
		return services.FailMsg("暂存解决结果失败：" + clip(strings.TrimSpace(errOut), 300))
	}
	return services.OkMsg(nil, "已标记解决："+file)
}

// GitConflictContinue 继续被冲突打断的操作。必须确认冲突全部解决（status 里没有 U 码），
// 否则 git 自己也会拒绝，这里先给人话。
func (s *GitService) GitConflictContinue(path string) *services.ApiResult {
	bin, err := findGit()
	if err != nil {
		return services.Fail(err)
	}
	r := s.GitConflictState(path)
	if r.Code != 0 {
		return r
	}
	st, _ := r.Data.(ConflictState)
	if len(st.Files) > 0 {
		return services.FailMsg("还有 " + strconv.Itoa(len(st.Files)) + " 个文件未解决，先逐个标记解决")
	}
	op := st.Op
	if op == ConflictNone {
		return services.FailMsg("没有正在进行的合并/变基，直接提交即可")
	}
	var args []string
	switch op {
	case ConflictMerge:
		args = []string{"-c", "core.editor=true", "merge", "--continue"}
	case ConflictRebase:
		args = []string{"-c", "core.editor=true", "rebase", "--continue"}
	case ConflictCherryPick:
		args = []string{"-c", "core.editor=true", "cherry-pick", "--continue"}
	case ConflictRevert:
		args = []string{"-c", "core.editor=true", "revert", "--continue"}
	}
	out, errOut, e := run(bin, path, commitTimeout, args...)
	if e != nil {
		text := strings.TrimSpace(out + "\n" + errOut)
		if strings.Contains(text, "No changes") || strings.Contains(text, "nothing to commit") {
			return services.FailMsg("没有可提交的改动：若冲突已手工解决，请先暂存再继续")
		}
		return services.FailMsg("继续操作失败：" + clip(text, 800))
	}
	return services.OkMsg(nil, "已继续"+st.OpLabel)
}

// GitConflictAbort 退出被冲突打断的操作，回到操作前状态。
// 变基中途 --abort 会丢掉已重放的提交（git 自带语义），按钮上要有确认提示。
func (s *GitService) GitConflictAbort(path string) *services.ApiResult {
	bin, err := findGit()
	if err != nil {
		return services.Fail(err)
	}
	r := s.GitConflictState(path)
	if r.Code != 0 {
		return r
	}
	st, _ := r.Data.(ConflictState)
	if st.Op == ConflictNone {
		return services.FailMsg("没有可退出的进行中操作；已解决的冲突可用「丢弃改动」回退")
	}
	var args []string
	switch st.Op {
	case ConflictMerge:
		args = []string{"merge", "--abort"}
	case ConflictRebase:
		args = []string{"rebase", "--abort"}
	case ConflictCherryPick:
		args = []string{"cherry-pick", "--abort"}
	case ConflictRevert:
		args = []string{"revert", "--abort"}
	}
	if _, errOut, e := run(bin, path, cmdTimeout, args...); e != nil {
		return services.FailMsg("退出" + st.OpLabel + "失败：" + clip(strings.TrimSpace(errOut), 600))
	}
	return services.OkMsg(nil, "已退出"+st.OpLabel)
}
