package editor

// 文件管理：新建目录 / 移动（含重命名）/ 删除。
//
// 三个方法共用一条纪律：磁盘操作成功之后，必须把 grants / session / recovery
// 三个地方里指向旧路径的记录一起迁移或清理。少一处就会留下一种「看不见的坏状态」，
// 而每一种都会在几小时后变成用户嘴里的「编辑器坏了」：
//   - grants 不迁：改完名，自己的文件立刻变成「未授权，打不开」——最先撞上的一个
//   - grants 不清：删掉的文件，同名文件下次出现时被自动放行——这是安全问题
//   - session 不迁：重启后那个标签恢复不出来，而文件明明还在磁盘上
//   - recovery 不迁：下次启动弹「恢复 xxx」，而 xxx 已经不在那个位置了
//
// 只暴露 EditorMove 而不是 Rename + Move 两个方法：同目录改名就是 from/to 同父目录的
// 移动，两套实现就是两份迁移逻辑，两份就是两个漏水点。前端点「重命名」时算同目录即可。

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"quickdock/internal/fsguard"
	"quickdock/internal/platform"
	"quickdock/services"
)

// editorMoveResult 移动/重命名成功后回给前端的结果。
//
// 必须回规范化之后的绝对路径：前端要拿它改标签的 path/name，自己拼出来的路径
// 会和授权表的口径不一致（软链解引用、8.3 短名、Windows 大小写），
// 下一次保存就会撞「未授权」。
type editorMoveResult struct {
	From string `json:"from"`
	To   string `json:"to"`
}

// moveToTrash 回收站实现。单独留一个变量是为了测试能替换：真调一次会把
// t.TempDir 里的内容塞进用户的回收站，跑一遍 `go test` 就多一堆垃圾条目，
// 而这些条目用户根本不知道该不该清。
var moveToTrash = platform.MoveToTrash

// EditorMkdir 新建一个目录。
//
// 参数是「完整目标路径」而不是「父目录 + 名字」：前端树里内联输入时拼路径的责任
// 在调用方，但拆成两段会让「用户输入 .. 越权」的校验分散在两边。这里只校验最后
// 一段的名字，越权由下面的授权检查兜住（norm 已被 normalizePath Clean 过，
// ../../ 早在进来之前就被收敛掉了）。
func (s *EditorService) EditorMkdir(path string) *services.ApiResult {
	norm, err := normalizePath(path)
	if err != nil {
		return failErr(err)
	}
	if err := validateEntryName(filepath.Base(norm)); err != nil {
		return failErr(err)
	}
	// 目标本身还不存在，没法对它做「是否已授权」的判断，只能要求父目录在授权范围内。
	// 这条同时挡住「授权了单个文件，却在它的任意祖先目录里建东西」。
	parent := filepath.Dir(norm)
	if err := s.requireGrant(parent); err != nil {
		return failErr(err)
	}
	if pst, perr := os.Stat(parent); perr != nil || !pst.IsDir() {
		return fail(CodeNotFound, "父目录不存在："+parent)
	}
	// Lstat 而不是 Stat：名字可能已经被一个指向不存在目标的软链占住，
	// 那时 Stat 报 not exist，而 Mkdir 会直接失败。
	if _, serr := os.Lstat(norm); serr == nil {
		return fail(CodeExists, "已存在同名文件或目录："+filepath.Base(norm))
	}
	// 0755：目录后续还要放文件，权限收太紧会让其他工具（git、构建脚本）写不进去；
	// 文件本身的权限由 atomicWrite 沿用原文件的 mode。
	if merr := os.Mkdir(norm, 0o755); merr != nil {
		return failErr(wrapErr(CodeWriteFailed, "新建目录失败", merr))
	}
	return services.Ok(norm)
}

// EditorMove 移动或重命名（同目录移动）。
//
// 不覆盖已存在的目标：覆盖意味着静默毁掉一份用户没看过的内容，而编辑器没有
// 文件级 undo。目标冲突交给前端弹「已存在同名文件」让用户改个名字。
func (s *EditorService) EditorMove(from, to string) *services.ApiResult {
	src, err := normalizePath(from)
	if err != nil {
		return failErr(err)
	}
	dst, err := normalizePath(to)
	if err != nil {
		return failErr(err)
	}
	if src == dst {
		// 拖到自己身上是常见手滑。静默成功比弹一个没人看的错误好——真实文件系统
		// 的资源管理器也是这么处理的。
		return services.Ok(editorMoveResult{From: src, To: dst})
	}
	if err := validateEntryName(filepath.Base(dst)); err != nil {
		return failErr(err)
	}
	if err := s.requireGrant(src); err != nil {
		return failErr(err)
	}
	sst, serr := os.Stat(src)
	if serr != nil {
		if os.IsNotExist(serr) {
			return fail(CodeNotFound, "源路径不存在："+src)
		}
		return failErr(wrapErr(CodeReadFailed, "读取源路径失败", serr))
	}
	// 目标父目录必须已授权：允许「移动到任意未授权目录」等于让一次拖拽就把文件
	// 写到编辑器从未获得权限的地方，授权表就形同虚设。
	dparent := filepath.Dir(dst)
	if err := s.requireGrant(dparent); err != nil {
		return failErr(err)
	}
	// 只改大小写时（Windows 大小写不敏感），目标「已存在」的其实是它自己。
	sameName := samePath(src, dst)
	if _, derr := os.Lstat(dst); derr == nil && !sameName {
		return fail(CodeExists, "目标已存在："+dst)
	} else if derr != nil && !os.IsNotExist(derr) {
		return failErr(wrapErr(CodeReadFailed, "检查目标路径失败", derr))
	}
	if sst.IsDir() && fsguard.IsWithin(dst, src) {
		return fail(CodeInvalidInput, "不能把目录移动到它自己下面")
	}
	if rerr := os.Rename(src, dst); rerr != nil {
		// Windows 跨卷（C: → D:）返回 ERROR_NOT_SAME_DEVICE，os.Rename 不支持。
		// 文案里点出来，否则用户只会看到一串系统错误码。
		return failErr(wrapErr(CodeMoveFailed, "移动失败（跨磁盘分区不支持）", rerr))
	}
	// 迁移必须在磁盘操作成功之后。反过来做（先迁状态再动磁盘）一旦失败，
	// 就留下「授权指向新路径、文件还在旧路径」的错位，比完全不迁更难查。
	if merr := s.migrateGrantsPrefix(src, dst); merr != nil {
		// grants 写库失败不回滚磁盘操作：文件已经在新位置了，回滚只会让两边都不对。
		// 如实告诉用户「移动有效、但要重新点开一次」，比假装成功或假装失败都好。
		return failWith(CodeInternal, "文件已移动，但更新授权列表失败，请重新打开一次该文件", map[string]interface{}{
			"from": src, "to": dst,
		})
	}
	s.migrateSessionPrefix(src, dst)
	migrateRecoveryPrefix(src, dst)
	migrateHistoryPrefix(src, dst)
	return services.Ok(editorMoveResult{From: src, To: dst})
}

// EditorDelete 把文件或目录移入回收站，并收回它的所有状态记录。
//
// 一律走平台回收站，绝不用 os.Remove / os.RemoveAll：删除是这个编辑器里唯一
// 「点错了没法撤销」的动作（没有文件级 undo），而回收站是系统级、用户熟悉、
// 并且退出本应用之后依然能找回的兜底。
func (s *EditorService) EditorDelete(path string) *services.ApiResult {
	norm, err := normalizePath(path)
	if err != nil {
		return failErr(err)
	}
	if err := s.requireGrant(norm); err != nil {
		return failErr(err)
	}
	if _, serr := os.Lstat(norm); serr != nil {
		if os.IsNotExist(serr) {
			return fail(CodeNotFound, "路径不存在："+norm)
		}
		return failErr(wrapErr(CodeReadFailed, "读取路径失败", serr))
	}
	if terr := moveToTrash(norm); terr != nil {
		return failErr(wrapErr(CodeDeleteFailed, "移入回收站失败", terr))
	}
	// 授权必须收回，这不是卫生问题：留着授权意味着「用户曾点开过这个路径」这个
	// 前提在被删之后仍然生效，之后任何程序在同名路径写一个文件，编辑器都会
	// 不打招呼地直接打开它。
	s.dropGrantsUnder(norm)
	s.dropSessionUnder(norm)
	removeRecoveryUnder(norm)
	clearHistoryUnder(norm)
	return services.Ok(norm)
}

// ---- 名字校验 ----

// validateEntryName 校验「用户输入的那一段名字」。
//
// 前端应当只传名字并自己拼父目录，但后端不能假设前端已经拼对：这里的 name 来自
// filepath.Base(完整路径)，而反斜杠在 POSIX 上不是分隔符，`a\b` 会原样留下来
// 变成一个诡异的名字；Windows 上 “<>:"|?*“ 与保留名则会让 OS 直接报错。
// 提前给出能读懂的中文，比让用户对着 "The filename you specified is invalid" 猜。
func validateEntryName(name string) error {
	if name == "" {
		return newErr(CodeInvalidInput, "名字不能为空")
	}
	if name == "." || name == ".." {
		return newErr(CodeInvalidInput, "名字不能是 . 或 ..")
	}
	if strings.ContainsAny(name, `/\`) {
		return newErr(CodeInvalidInput, "名字不能包含路径分隔符："+name)
	}
	// 尾随空格与点：Windows 会静默裁掉，结果「输入的名字」和「磁盘上的名字」
	// 不一致，用户下次在树里找不到自己刚建的东西。
	if strings.TrimRight(name, " .") != name {
		return newErr(CodeInvalidInput, "名字不能以空格或点结尾："+name)
	}
	if strings.HasPrefix(name, " ") {
		return newErr(CodeInvalidInput, "名字不能以空格开头："+name)
	}
	if len(name) > 255 {
		return newErr(CodeInvalidInput, "名字过长（超过 255 字节）")
	}
	if runtime.GOOS != "windows" {
		return nil
	}
	if strings.ContainsAny(name, `<>:"|?*`) {
		return newErr(CodeInvalidInput, "名字包含 Windows 不允许的字符："+name)
	}
	// 保留设备名。比较时去掉扩展名：Windows 上 CON.txt 与 CON 同样打不开。
	stem := strings.ToUpper(strings.TrimSuffix(name, filepath.Ext(name)))
	switch stem {
	case "CON", "PRN", "AUX", "NUL",
		"COM1", "COM2", "COM3", "COM4", "COM5", "COM6", "COM7", "COM8", "COM9",
		"LPT1", "LPT2", "LPT3", "LPT4", "LPT5", "LPT6", "LPT7", "LPT8", "LPT9":
		return newErr(CodeInvalidInput, "这是 Windows 保留名，不能用："+name)
	}
	return nil
}

// ---- 路径前缀迁移 ----

// replacePathPrefix 把 p 从 from 前缀搬到 to 前缀。
//
// 返回 false 表示 p 既不是 from 本身、也不在它之下，调用方原样保留。
// 用 fsguard.IsWithin 而不是 strings.HasPrefix：字符串前缀会把 /work/bc 当成
// /work/b 的子路径，那会在移动一个目录时把一批无关授权一起搬走。
func replacePathPrefix(p, from, to string) (string, bool) {
	if p == "" || from == "" {
		return p, false
	}
	if samePath(p, from) {
		return to, true
	}
	if !fsguard.IsWithin(p, from) {
		return p, false
	}
	rel, err := filepath.Rel(from, p)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		// IsWithin 说在下面、Rel 却说不在（Windows 上前缀大小写不一致时会发生）。
		// 宁可不迁也不要拼出一个丢掉大小写的新路径。
		return p, false
	}
	return filepath.Join(to, rel), true
}

// migrateGrants 把授权表里 from 及其子树下的路径整体搬到 to 之下。
//
// 子树这一条最容易被漏，而它正是「移动一个文件夹之后，里面所有文件都打不开」的
// 原因：文件夹本身的授权跟着走了，但里面每个被单独授权过的文件还指着旧路径。
func migrateGrants(list []string, from, to string) []string {
	out := make([]string, 0, len(list)+1)
	seen := make(map[string]bool, len(list)+1)
	push := func(p string) {
		if p == "" {
			return
		}
		k := pathKey(p)
		if seen[k] {
			return
		}
		seen[k] = true
		out = append(out, p)
	}
	for _, g := range list {
		np, _ := replacePathPrefix(g, from, to)
		push(np)
	}
	// 兜底：from 本来不在表里（它是被某个目录授权覆盖的），而 to 又不在覆盖范围内
	// （跨目录移动到一个「没有目录级授权、只授权了别的具体文件」的位置）。不补这条
	// 就会出现「名字改好了、点开却是未授权」。
	if !coveredByGrant(out, to) {
		out = append([]string{to}, out...)
	}
	if len(out) > maxGrants {
		out = out[:maxGrants]
	}
	return out
}

// dropGrantsUnder 移除 target 及其子树下的授权。
func dropGrantsUnder(list []string, target string) []string {
	out := make([]string, 0, len(list))
	for _, g := range list {
		if g == "" {
			continue
		}
		if samePath(g, target) || fsguard.IsWithin(g, target) {
			continue
		}
		out = append(out, g)
	}
	return out
}

// sameGrantList 判断两版授权表是否等价（按比较口径，不按字面）。
// 用来跳过无意义的写库：一次移动通常不改表，白写一次 app_state 是纯噪音。
func sameGrantList(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if !samePath(a[i], b[i]) {
			return false
		}
	}
	return true
}

func (s *EditorService) migrateGrantsPrefix(from, to string) error {
	grants, err := s.loadGrants()
	if err != nil {
		return err
	}
	next := migrateGrants(grants, from, to)
	if sameGrantList(grants, next) {
		return nil
	}
	return s.saveGrants(next)
}

func (s *EditorService) dropGrantsUnder(target string) {
	grants, err := s.loadGrants()
	if err != nil {
		return
	}
	next := dropGrantsUnder(grants, target)
	if sameGrantList(grants, next) {
		return
	}
	_ = s.saveGrants(next)
}
