package editor

import (
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"strings"

	"quickdock/internal/fsguard"
	"quickdock/services"
)

// 会话键仍走后端自己的 GetSetting/SetSetting（不受设置接口白名单限制，
// 但键名照样放在 qd_ 前缀下，与 grants 同一族、设置页一眼能看出归属）。
const sessionKey = "qd_editor_session"

const (
	maxSessionTabs  = 100
	maxSessionRoots = 8
)

// editorSessionTab 一个恢复用的标签。只存路径与光标：正文永远以磁盘为准，
// 把未保存内容也持久化等于把「关掉就丢」变成「悄悄存了一份不知道在哪的副本」。
type editorSessionTab struct {
	Path string `json:"path"`
	Line int    `json:"line"`
	Col  int    `json:"col"`
}

type editorSession struct {
	Tabs   []editorSessionTab `json:"tabs"`
	Active int                `json:"active"`
	Roots  []string           `json:"roots"`
}

func emptySession() *editorSession {
	return &editorSession{Tabs: []editorSessionTab{}, Roots: []string{}}
}

// EditorSessionLoad 读取上次关闭时的标签与目录树根。
//
// 清洗在这里就做：磁盘上已被删除、或授权被撤销的文件不该被恢复成一个错误标签。
// 用户在下次启动时看到的应该是「上次那些还在的文件」，而不是一排红字。
func (s *EditorService) EditorSessionLoad() *services.ApiResult {
	if s.App == nil || s.App.DB == nil {
		return fail(CodeDBUnavailable, "数据库未就绪")
	}
	raw, err := s.App.DB.GetSetting(sessionKey)
	if err != nil {
		if !errors.Is(err, sql.ErrNoRows) {
			return failErr(wrapErr(CodeDBUnavailable, "读取编辑器会话失败", err))
		}
		return services.Ok(emptySession())
	}
	grants, err := s.loadGrants()
	if err != nil {
		return failErr(err)
	}
	return services.Ok(sanitizeSession(raw, grants))
}

// EditorSessionSave 保存会话。raw 是前端序列化的 JSON。
//
// 后端重新解析并清洗一次，不直接落库：这份数据下次启动会被当作「要打开的文件」
// 自动处理，若信任前端传来的路径，等于开了一个「写一条 setting 就能让编辑器
// 下次启动读任意文件」的口子。
func (s *EditorService) EditorSessionSave(raw string) *services.ApiResult {
	if s.App == nil || s.App.DB == nil {
		return fail(CodeDBUnavailable, "数据库未就绪")
	}
	grants, err := s.loadGrants()
	if err != nil {
		return failErr(err)
	}
	ses := sanitizeSession(raw, grants)
	b, merr := json.Marshal(ses)
	if merr != nil {
		return failErr(wrapErr(CodeInternal, "序列化编辑器会话失败", merr))
	}
	if err := s.App.DB.SetSetting(sessionKey, string(b)); err != nil {
		return failErr(wrapErr(CodeInternal, "保存编辑器会话失败", err))
	}
	return services.Ok(ses)
}

// sanitizeSession 解析并清洗。坏 JSON 视为空会话：宁可这次不恢复，
// 也不要因为一条脏数据让编辑器窗口打不开。
func sanitizeSession(raw string, grants []string) *editorSession {
	out := emptySession()
	if strings.TrimSpace(raw) == "" {
		return out
	}
	var in editorSession
	if err := json.Unmarshal([]byte(raw), &in); err != nil {
		return out
	}

	seenTab := make(map[string]bool, len(in.Tabs))
	for _, tb := range in.Tabs {
		if len(out.Tabs) >= maxSessionTabs {
			break
		}
		norm, err := normalizePath(tb.Path)
		if err != nil {
			continue
		}
		key := pathKey(norm)
		if seenTab[key] {
			continue
		}
		if !coveredByGrant(grants, norm) {
			continue
		}
		st, err := os.Stat(norm)
		if err != nil || st.IsDir() || !st.Mode().IsRegular() {
			continue
		}
		seenTab[key] = true
		out.Tabs = append(out.Tabs, editorSessionTab{
			Path: norm,
			Line: clampPositive(tb.Line),
			Col:  clampPositive(tb.Col),
		})
	}
	out.Active = in.Active
	if out.Active < 0 {
		out.Active = 0
	}
	if out.Active >= len(out.Tabs) {
		out.Active = 0
	}

	seenRoot := make(map[string]bool, len(in.Roots))
	for _, r := range in.Roots {
		if len(out.Roots) >= maxSessionRoots {
			break
		}
		norm, err := normalizePath(r)
		if err != nil {
			continue
		}
		key := pathKey(norm)
		if seenRoot[key] || !coveredByGrant(grants, norm) {
			continue
		}
		st, err := os.Stat(norm)
		if err != nil || !st.IsDir() {
			continue
		}
		seenRoot[key] = true
		out.Roots = append(out.Roots, norm)
	}
	return out
}

// clampPositive 光标位置最小是 1（1 基行列）。0 与负数当成「没记录」，
// 恢复到第 1 行比恢复到 -3 行更不容易出洋相。
func clampPositive(n int) int {
	if n < 1 {
		return 1
	}
	if n > 1<<30 {
		return 1 << 30
	}
	return n
}

// ---- 文件管理带来的会话迁移 ----

// readSessionRaw 读原始会话（不做清洗）。
//
// 迁移/删除场景不能用 EditorSessionLoad：那会顺手 stat 每个路径并把「已经不在」
// 的标签剔掉。这里要的是「把旧路径改成新路径」，路径此刻是否还在磁盘上由调用方
// 的操作顺序保证（都是磁盘操作成功之后才调）。
func (s *EditorService) readSessionRaw() *editorSession {
	if s.App == nil || s.App.DB == nil {
		return nil
	}
	raw, err := s.App.DB.GetSetting(sessionKey)
	if err != nil || strings.TrimSpace(raw) == "" {
		return nil
	}
	var ses editorSession
	if json.Unmarshal([]byte(raw), &ses) != nil {
		return nil
	}
	return &ses
}

func (s *EditorService) writeSessionRaw(ses *editorSession) {
	b, err := json.Marshal(ses)
	if err != nil {
		return
	}
	_ = s.App.DB.SetSetting(sessionKey, string(b))
}

// migrateSessionPrefix 把会话里的旧路径改成新路径。
//
// 主路径不靠它：前端在移动成功后会改标签的 path/name，随后自己存一次会话。
// 这里兜的是「移动完成、前端还没来得及保存就被关掉/刷新」那一小段窗口——
// 少了它，下次启动那个标签恢复不出来，而文件明明还在磁盘上。
//
// 不用 sanitizeSession 再过一遍：它会要求路径已授权且存在，而此刻 grants 刚迁完、
// 磁盘刚动过，多一层检查只会在边界情况下把刚迁好的标签剔掉。
func (s *EditorService) migrateSessionPrefix(from, to string) {
	ses := s.readSessionRaw()
	if ses == nil {
		return
	}
	changed := false
	for i := range ses.Tabs {
		if np, ok := replacePathPrefix(ses.Tabs[i].Path, from, to); ok {
			ses.Tabs[i].Path = np
			changed = true
		}
	}
	for i := range ses.Roots {
		if np, ok := replacePathPrefix(ses.Roots[i], from, to); ok {
			ses.Roots[i] = np
			changed = true
		}
	}
	if changed {
		s.writeSessionRaw(ses)
	}
}

// dropSessionUnder 删掉会话里指向 target（及其子树）的标签与根目录。
//
// 不删的话，下次启动 sanitizeSession 虽然会把「不存在」的标签过滤掉（不至于出现
// 红字标签），但用户会看到「上次开着的文件这次没恢复」——而原因是他自己删的，
// 界面上没有任何地方能让他确认这一点。
func (s *EditorService) dropSessionUnder(target string) {
	ses := s.readSessionRaw()
	if ses == nil {
		return
	}
	tabs := make([]editorSessionTab, 0, len(ses.Tabs))
	for _, tb := range ses.Tabs {
		if samePath(tb.Path, target) || fsguard.IsWithin(tb.Path, target) {
			continue
		}
		tabs = append(tabs, tb)
	}
	roots := make([]string, 0, len(ses.Roots))
	for _, r := range ses.Roots {
		if samePath(r, target) || fsguard.IsWithin(r, target) {
			continue
		}
		roots = append(roots, r)
	}
	if len(tabs) == len(ses.Tabs) && len(roots) == len(ses.Roots) {
		return
	}
	ses.Tabs = tabs
	ses.Roots = roots
	// Active 是「第几个标签」，删掉前面的标签后它会指向错的那个。
	// 越界时归零，而不是留着让下次启动恢复到一个不存在的下标。
	if ses.Active >= len(ses.Tabs) {
		ses.Active = 0
	}
	s.writeSessionRaw(ses)
}
