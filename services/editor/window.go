package editor

import (
	"os"
	"path/filepath"
	"strings"

	"quickdock/services"
)

// aiDiffRequest 一次「在编辑器里看 AI 改动」的请求。diff 是 AI 写文件时生成的
// unified 文本（old→new）；编辑器据此按 hunk 勾选保留/撤销。
type aiDiffRequest struct {
	Path string `json:"path"`
	Diff string `json:"diff"`
}

// EditorOpenWindow 打开（或聚焦）编辑器窗口，并把 paths 交给它。
//
// 授权顺手做在这里，而不是拆成「前端先调 EditorGrant 再调 Open」：两步调用少一次
// 就是「窗口开了、文件却打不开」——用户看不出是授权没做，只会以为编辑器坏了。
// paths 必须来自用户显式动作（打开方式 / 文件搜索 / AI 产物卡），所以这里授权
// 不违反「授权只能来自用户点名」的前提。
func (s *EditorService) EditorOpenWindow(paths []string) *services.ApiResult {
	if s.App == nil || s.App.GetEditorWindow == nil {
		return fail(CodeWindowNotReady, "编辑器窗口未就绪")
	}
	opened := make([]string, 0, len(paths))
	roots := make([]string, 0, len(paths))
	skipped := 0
	for _, raw := range paths {
		norm, err := normalizePath(raw)
		if err != nil {
			skipped++
			continue
		}
		st, err := os.Stat(norm)
		if err != nil {
			skipped++
			continue
		}
		// 目录不是可编辑文件，但可能是「用编辑器打开文件夹」：当作工作区根交给
		// 前端（资源管理器文件夹右键走这条），不再静默跳过。
		if st.IsDir() {
			roots = append(roots, norm)
			continue
		}
		opened = append(opened, norm)
	}
	if len(opened) == 0 && len(roots) == 0 {
		return fail(CodeInvalidInput, "没有可打开的路径（可能已被移动或删除）")
	}
	if len(opened) > 0 {
		if err := s.grantForOpen(opened); err != nil {
			return failErr(err)
		}
	}
	if len(roots) > 0 {
		if err := s.grantForOpenRoots(roots); err != nil {
			return failErr(err)
		}
	}
	s.pushPending(opened)
	s.pushPendingRoots(roots)

	win := s.App.GetEditorWindow()
	if win == nil {
		return fail(CodeWindowNotReady, "编辑器窗口创建失败")
	}
	// 与 SSH 窗口同一套唤回顺序：最小化时 SW_SHOW 不生效，必须先还原。
	win.UnMinimise()
	win.Show()
	win.Focus()

	// 窗口是懒创建 + Hide/Show 复用的，Vue 只在首次加载 mount。已加载时靠这条事件
	// 追加标签 / 根；未加载时事件会丢，前端 mount 后还会调 EditorTakeOpenRequest /
	// EditorTakeOpenFolderRequest 兜一次。
	if app := s.App.App(); app != nil {
		app.Event.Emit("editor:open", map[string]interface{}{"paths": opened, "roots": roots})
	}
	return services.Ok(map[string]interface{}{"opened": opened, "roots": roots, "skipped": skipped})
}

// EditorOpenAiDiff 把 AI 写文件时的 diff 送进编辑器，并唤起窗口。
//
// 为什么不直接让前端把 diff 塞进 URL/事件：窗口是懒创建 + Hide/Show 复用的，
// 首次加载期间发的事件没有接收方。与 paths 一样先入队，前端 mount 后取一次兜底。
// 授权仍然顺手做在这里——入口是用户点 AI 卡片上的按钮，属于显式点名。
func (s *EditorService) EditorOpenAiDiff(path, diff string) *services.ApiResult {
	if s.App == nil || s.App.GetEditorWindow == nil {
		return fail(CodeWindowNotReady, "编辑器窗口未就绪")
	}
	if strings.TrimSpace(diff) == "" {
		return fail(CodeInvalidInput, "没有可显示的改动")
	}
	norm, err := normalizePath(path)
	if err != nil {
		return fail(CodeInvalidInput, "文件路径无效")
	}
	st, err := os.Stat(norm)
	if err != nil || st.IsDir() {
		return fail(CodeInvalidInput, "文件不存在或不是可编辑文件")
	}
	if err := s.grantForOpen([]string{norm}); err != nil {
		return failErr(err)
	}

	req := aiDiffRequest{Path: norm, Diff: diff}
	s.pushAiDiff(req)

	win := s.App.GetEditorWindow()
	if win == nil {
		return fail(CodeWindowNotReady, "编辑器窗口创建失败")
	}
	win.UnMinimise()
	win.Show()
	win.Focus()
	if app := s.App.App(); app != nil {
		app.Event.Emit("editor:open-ai-diff", map[string]interface{}{"path": norm, "diff": diff})
	}
	return services.Ok(map[string]interface{}{"path": norm})
}

// EditorTakeAiDiffRequest 取走攒下的 AI diff 请求，取完即清空（同 paths 的兜底语义）。
func (s *EditorService) EditorTakeAiDiffRequest() *services.ApiResult {
	s.aiDiffMu.Lock()
	out := s.aiDiffPending
	s.aiDiffPending = nil
	s.aiDiffMu.Unlock()
	if out == nil {
		out = []aiDiffRequest{}
	}
	return services.Ok(out)
}

func (s *EditorService) pushAiDiff(req aiDiffRequest) {
	s.aiDiffMu.Lock()
	s.aiDiffPending = append(s.aiDiffPending, req)
	s.aiDiffMu.Unlock()
}

// EditorTakeOpenRequest 取走「窗口还没就绪时攒下的待打开路径」，取完即清空。
//
// 为什么需要它：WebView2 首次加载 SPA 期间发的事件没有接收方，只在内存里发一次
// 就永远丢了。pending 队列是这批路径唯一的落点。
func (s *EditorService) EditorTakeOpenRequest() *services.ApiResult {
	s.pendingMu.Lock()
	out := s.pending
	s.pending = nil
	s.pendingMu.Unlock()
	if out == nil {
		out = []string{}
	}
	return services.Ok(out)
}

// EditorTakeOpenFolderRequest 取走「窗口还没就绪时攒下的待打开文件夹」，取完即清空。
// 与 EditorTakeOpenRequest 同一套懒加载兜底，只是目录要加进工作区根而不是标签。
func (s *EditorService) EditorTakeOpenFolderRequest() *services.ApiResult {
	s.pendingMu.Lock()
	out := s.pendingRoots
	s.pendingRoots = nil
	s.pendingMu.Unlock()
	if out == nil {
		out = []string{}
	}
	return services.Ok(out)
}

func (s *EditorService) pushPending(paths []string) {
	if len(paths) == 0 {
		return
	}
	s.pendingMu.Lock()
	s.pending = append(s.pending, paths...)
	s.pendingMu.Unlock()
}

func (s *EditorService) pushPendingRoots(roots []string) {
	if len(roots) == 0 {
		return
	}
	s.pendingMu.Lock()
	s.pendingRoots = append(s.pendingRoots, roots...)
	s.pendingMu.Unlock()
}

// grantForOpenRoots 只授权目录本身（不连带父目录）：用户右键的是「用编辑器打开这个
// 文件夹」，覆盖整个父目录等于顺手放行了兄弟项目。
func (s *EditorService) grantForOpenRoots(roots []string) error {
	grants, err := s.loadGrants()
	if err != nil {
		return err
	}
	changed := false
	for _, p := range roots {
		var ch bool
		grants, ch = pushGrant(grants, p)
		changed = changed || ch
	}
	if !changed {
		return nil
	}
	return s.saveGrants(grants)
}

// grantForOpen 授权打开的文件，并且把它们所在的目录也授权一层。
//
// 为什么连目录一起授权：编辑器窗口左侧的文件树要能看见同目录的兄弟文件，否则
// 「打开一个文件」之后整棵树只有一行，文件树就没有意义了。但只扩一层（文件
// 所在目录），不向上找项目根——范围越小，越不会因为打开一个临时文件就把整个
// 项目目录放行。授权仍然只发生在用户显式打开的动作里（这一层就是那个动作）。
func (s *EditorService) grantForOpen(files []string) error {
	grants, err := s.loadGrants()
	if err != nil {
		return err
	}
	changed := false
	for _, p := range files {
		var ch bool
		grants, ch = pushGrant(grants, p)
		changed = changed || ch
	}
	seen := make(map[string]bool, len(files))
	for _, p := range files {
		dir := filepath.Dir(p)
		key := pathKey(dir)
		if seen[key] {
			continue
		}
		seen[key] = true
		// 已经被某个授权目录覆盖（比如上一次打开过同目录的文件）就不再重复记一条
		if coveredByGrant(grants, dir) {
			continue
		}
		grants, _ = pushGrant(grants, dir)
		changed = true
	}
	if !changed {
		return nil
	}
	return s.saveGrants(grants)
}
