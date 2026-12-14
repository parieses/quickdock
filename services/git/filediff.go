// 单文件的工作区 diff：给编辑器「源代码管理」里点开某个改动用的。
//
// 与 worktree.go 的 GitWorkingDiff 分工：那个一次返回**整份工作区**的 diff，
// 面板按 `diff --git` 切块筛出某个文件；这里直接按文件问 git，省掉「一次拉全部、
// 只用一块」的浪费，也顺便把「更改前 / 更改后」两份全文一起带回去。
//
// 三个维度（mode）：
//   - head      HEAD ↔ 工作区（默认，SCM 列表点开就是它）
//   - cached    HEAD ↔ 索引区
//   - unstaged  索引区 ↔ 工作区
//
// 全部只读，不碰索引与工作区。
package git

import (
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"quickdock/services"
)

// FileDiffResult 一个文件的对比结果。
type FileDiffResult struct {
	Path string `json:"path"`
	Mode string `json:"mode"`
	/** unified diff 文本；解析在前端（与 GitPage 同一套 parseDiff / 并排配对） */
	Diff string `json:"diff"`
	/** 更改前的完整正文。二进制或超限时为空，看 Truncated / Binary */
	Old string `json:"old"`
	/** 更改后的完整正文 */
	New       string `json:"new"`
	Binary    bool   `json:"binary"`
	Truncated bool   `json:"truncated"`
	/** git 对这个文件没有文本差异（例如只有权限位变化） */
	Empty bool `json:"empty"`
}

// GitFileDiff 读单个文件的 diff 与前后两版全文。
// path 是仓库顶层，file 是相对仓库顶层的路径（git status 给的就是这个）。
func (s *GitService) GitFileDiff(path, file, mode string) *services.ApiResult {
	file = strings.TrimSpace(strings.ReplaceAll(file, "\\", "/"))
	file = strings.TrimPrefix(file, "./")
	if file == "" || strings.HasPrefix(file, "../") {
		return services.FailMsg("缺少或无效的文件路径")
	}
	if mode == "" {
		mode = "head"
	}
	if mode != "head" && mode != "cached" && mode != "unstaged" {
		return services.FailMsg("未知的对比方式：" + mode)
	}
	bin, err := findGit()
	if err != nil {
		return services.Fail(err)
	}

	// file 是仓库相对路径；磁盘文件要按仓库顶层拼，不能用当前工作目录
	abs := filepath.Join(path, filepath.FromSlash(file))
	disk := cleanText(readDiskLimited(abs))

	res := FileDiffResult{Path: file, Mode: mode}
	hasHead := hasCommit(bin, path)
	tracked := fileTracked(bin, path, file, hasHead)

	// 未跟踪文件 git diff 没有输出（它不在索引里），但用户点开它当然想看内容：
	// 构造一份「整文件新增」的 unified diff，让并排视图左边空、右边全有。
	if !tracked && mode != "unstaged" {
		res.Diff = untrackedDiffFor(file, disk)
		res.New = disk
		res.Empty = disk == ""
	} else {
		args := []string{"diff", "--no-color", "--no-ext-diff", "--unified=3"}
		switch mode {
		case "head":
			if hasHead {
				args = append(args, "HEAD", "--", file)
			} else {
				args = append(args, "--", file)
			}
		case "cached":
			if hasHead {
				args = append(args, "--cached", "HEAD", "--", file)
			} else {
				args = append(args, "--cached", "--", file)
			}
		case "unstaged":
			args = append(args, "--", file)
		}
		out, errOut, e := run(bin, path, cmdTimeout, args...)
		if e != nil {
			return services.FailMsg("读取差异失败：" + clip(strings.TrimSpace(errOut), 300))
		}
		res.Diff = clip(out, 240000)
		res.Empty = strings.TrimSpace(out) == ""
		// 新一侧：head 看磁盘，cached 看索引，unstaged 看磁盘
		if mode == "cached" {
			if b, _, ie := run(bin, path, cmdTimeout, "show", ":"+file); ie == nil {
				res.New = cleanText(string(b))
			}
		} else {
			res.New = disk
		}
	}

	// 旧一侧：head / cached 是 HEAD 版，unstaged 是索引版
	oldRev := ""
	switch mode {
	case "head", "cached":
		if hasHead {
			oldRev = "HEAD:" + file
		}
	case "unstaged":
		oldRev = ":" + file
	}
	if oldRev != "" {
		if b, _, oe := run(bin, path, cmdTimeout, "show", oldRev); oe == nil {
			res.Old = cleanText(string(b))
		}
	}

	if strings.IndexByte(res.Diff, 0) >= 0 || strings.IndexByte(res.Old, 0) >= 0 || strings.IndexByte(res.New, 0) >= 0 {
		res.Binary = true
		res.Old, res.New, res.Diff = "", "", ""
	}
	if len(res.Diff) > 240000 {
		res.Diff = res.Diff[:240000]
		res.Truncated = true
	}
	return services.Ok(res)
}

// hasCommit 判断仓库有没有 HEAD。空仓库里 git diff HEAD 会报 "ambiguous argument"，
// 那种报错对用户没有意义——空仓库的第一版全部按新增处理即可。
func hasCommit(bin, dir string) bool {
	_, _, err := run(bin, dir, cmdTimeout, "rev-parse", "--verify", "HEAD")
	return err == nil
}

// fileTracked 判断文件在对比的「旧一侧」是否存在。
func fileTracked(bin, dir, file string, hasHead bool) bool {
	if hasHead {
		if _, _, err := run(bin, dir, cmdTimeout, "cat-file", "-e", "HEAD:"+file); err == nil {
			return true
		}
	}
	// 新建并已暂存的文件 HEAD 里没有，但索引里有：交给 git diff 自己算，
	// 别当成未跟踪再构造一份假的「整文件新增」。
	if _, _, err := run(bin, dir, cmdTimeout, "ls-files", "--error-unmatch", "--", file); err == nil {
		return true
	}
	return false
}

// readDiskLimited 读磁盘上的当前版本，上限与 maxFileBytes 对齐（编辑器的 READ_LIMIT 同口径）。
func readDiskLimited(abs string) string {
	f, err := os.Open(abs)
	if err != nil {
		return ""
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, int64(maxFileBytes)+1))
	if err != nil {
		return ""
	}
	if len(b) > maxFileBytes {
		b = b[:maxFileBytes]
	}
	return string(b)
}

// cleanText 与 GitShowFile 同一口径：统一 EOL，diff 里的行号才不会错位。
func cleanText(s string) string {
	return strings.ReplaceAll(s, "\r\n", "\n")
}

// untrackedDiffFor 给未跟踪文件造一份 unified diff：左边 /dev/null、右边整文件。
func untrackedDiffFor(file, content string) string {
	content = cleanText(content)
	var b strings.Builder
	b.WriteString("diff --git a/" + file + " b/" + file + "\n")
	b.WriteString("new file mode 100644\n")
	b.WriteString("--- /dev/null\n")
	b.WriteString("+++ b/" + file + "\n")
	lines := strings.Split(content, "\n")
	if len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	b.WriteString("@@ -0,0 +1," + strconv.Itoa(len(lines)) + " @@\n")
	for _, l := range lines {
		b.WriteString("+" + l + "\n")
	}
	return b.String()
}
