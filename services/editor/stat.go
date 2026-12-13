package editor

import (
	"os"
	"time"

	"quickdock/services"
)

// modTimeTolerance 判定「磁盘上的 mtime 和我记的不一样」时的容差。
//
// 1s 是因为基线里的 modTime 是 RFC3339 **秒级**字符串（见 formatTime），把 time.Time
// 截断后再比，最后一位本来就会差；FAT/exFAT 与部分网络盘的 mtime 精度也就在 1-2s。
// 不留容差的话每次 stat 都会报「磁盘被改过」，用户点几次「保留我的」之后就再也不信了，
// 真冲突反而被淹没。
const modTimeTolerance = time.Second

// editorStatQuery / editorStatResult 一次批量比对的一问一答。
//
// 基线由前端带上来（它本来就是这些值的持有者），后端不查会话表：
// 会话只是「上次开了哪些标签」的提示，不是内容的权威，拿它当基线会在用户手动
// 关掉又重开同一个文件时给出错误的比对起点。
type editorStatQuery struct {
	Path    string `json:"path"`
	ModTime string `json:"modTime"`
	Size    int64  `json:"size"`
}

type editorStatResult struct {
	Path    string `json:"path"`
	Exists  bool   `json:"exists"`
	Changed bool   `json:"changed"`
	ModTime string `json:"modTime"`
	Size    int64  `json:"size"`
}

// EditorStat 批量判断「磁盘上那份还是不是我打开/保存时的那份」。
//
// 为什么不复用 EditorRead：读一遍要把整个文件搬进内存再算摘要，切几次标签就是
// 几百 KB 的 IO 和一次 SHA；这里只要 stat 的 size + mtime，成本是 N 个 syscall。
// 摘要校验留给保存那一刻（撞上才叫真冲突），两层防线各管一段，不重复收费。
func (s *EditorService) EditorStat(items []editorStatQuery) *services.ApiResult {
	if s.App == nil || s.App.DB == nil {
		return fail(CodeDBUnavailable, "数据库未就绪")
	}
	out := make([]editorStatResult, 0, len(items))
	// 一次装载授权：batch 里每条都去读库，会把一个 IPC 变成 N 次查询。
	grants, err := s.loadGrants()
	if err != nil {
		return failErr(err)
	}
	for _, it := range items {
		res := editorStatResult{Path: it.Path}
		norm, nerr := normalizePath(it.Path)
		if nerr != nil || !coveredByGrant(grants, norm) {
			// 未授权 / 路径非法：保持「没变」。这里报 changed 会让标签莫名亮黄点，
			// 用户以为磁盘出问题，实际是自己没权限看这个路径。
			out = append(out, res)
			continue
		}
		st, serr := os.Stat(norm)
		if serr != nil {
			if os.IsNotExist(serr) {
				// 磁盘上那份没了：也算变更。用户要知道「现在保存会重建它」，
				// 而不是等 Ctrl+S 之后才发现自己把一个已将消失的文件写了回来。
				res.Changed = true
			}
			// 其它错误（被独占占用、权限临时不足）一律按「没变」处理：
			// 这类错误往往是瞬时的，误报比漏报烦人得多。
			out = append(out, res)
			continue
		}
		res.Exists = true
		res.ModTime = formatTime(st.ModTime())
		res.Size = st.Size()
		res.Changed = statChanged(st, it.ModTime, it.Size)
		out = append(out, res)
	}
	return services.Ok(out)
}

// statChanged 只认「mtime 或 size 有一项变了」。
//
// 两个字段互补：size 兜住「同一秒里改了一个字符」（mtime 分不出），mtime 兜住
// 「等长改写」（size 分不出）。两项都判「没变」才放行——多提示一次的代价是用户
// 点一下，静默用旧内容盖掉别人的改动的代价是数据丢失。
func statChanged(st os.FileInfo, baseModTime string, baseSize int64) bool {
	if st.Size() != baseSize {
		return true
	}
	base, err := time.Parse(time.RFC3339, baseModTime)
	if err != nil {
		// 基线解析不出来（老会话、空值、手改过的会话文件）：不判变更。
		// 保存时的摘要校验仍然会把真冲突拦下来，这里不替它做决定。
		return false
	}
	diff := st.ModTime().Sub(base)
	return diff > modTimeTolerance || diff < -modTimeTolerance
}
