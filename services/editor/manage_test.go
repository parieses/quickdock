package editor

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// manageFixture 造一棵已授权的目录树：
//
//	root/
//	  a.txt
//	  sub/
//	    b.txt
//
// 返回的 root 是 normalizePath 口径下的绝对路径。测试断言一律拿它拼路径：
// Windows 上 t.TempDir 可能带 8.3 短名，字面比较会失败，而 normalizePath
// 已经把短名解引用过了。
func manageFixture(t *testing.T) (string, *EditorService) {
	t.Helper()
	s := newTestService(t)
	root, err := normalizePath(t.TempDir())
	if err != nil {
		t.Fatalf("规范化测试目录失败: %v", err)
	}
	if err := os.Mkdir(filepath.Join(root, "sub"), 0o755); err != nil {
		t.Fatalf("建子目录失败: %v", err)
	}
	for _, p := range []string{"a.txt", filepath.Join("sub", "b.txt")} {
		if err := os.WriteFile(filepath.Join(root, p), []byte("x"), 0o600); err != nil {
			t.Fatalf("写测试文件失败: %v", err)
		}
	}
	// grantForOpen 会把文件所在目录也授权一层，所以 root 整棵树都在范围内。
	if err := s.grantForOpen([]string{filepath.Join(root, "a.txt")}); err != nil {
		t.Fatalf("授权失败: %v", err)
	}
	return root, s
}

// stubTrash 把删除换成真正的移除。
//
// 单元测试不能走平台回收站：跑一遍 `go test` 就往用户回收站里塞一批
// Temp\TestXxx 条目，而这些条目用户既不知道来源也不敢清。
func stubTrash(t *testing.T) {
	t.Helper()
	old := moveToTrash
	moveToTrash = func(p string) error { return os.RemoveAll(p) }
	t.Cleanup(func() { moveToTrash = old })
}

// useTempRecoveryRoot 把恢复副本目录指到临时目录，避免写出「用户的未保存文件」。
func useTempRecoveryRoot(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	old := recoveryRoot
	recoveryRoot = func() string { return dir }
	t.Cleanup(func() { recoveryRoot = old })
}

func grantsOf(t *testing.T, s *EditorService) []string {
	t.Helper()
	list, err := s.loadGrants()
	if err != nil {
		t.Fatalf("读授权列表失败: %v", err)
	}
	return list
}

func containsGrant(list []string, p string) bool {
	for _, g := range list {
		if samePath(g, p) {
			return true
		}
	}
	return false
}

func mustNotExist(t *testing.T, p string) {
	t.Helper()
	if _, err := os.Lstat(p); !os.IsNotExist(err) {
		t.Fatalf("路径仍然存在: %s", p)
	}
}

func mustExist(t *testing.T, p string) {
	t.Helper()
	if _, err := os.Lstat(p); err != nil {
		t.Fatalf("路径不存在: %s (%v)", p, err)
	}
}

// ---- Mkdir ----

func TestMkdirCreatesDirectory(t *testing.T) {
	root, s := manageFixture(t)
	target := filepath.Join(root, "docs")

	res := s.EditorMkdir(target)
	if res.Code != 0 {
		t.Fatalf("新建目录失败: %s", res.Msg)
	}
	if res.Data != target {
		t.Fatalf("应回规范化后的路径 %q，实际 %v", target, res.Data)
	}
	st, err := os.Stat(target)
	if err != nil || !st.IsDir() {
		t.Fatalf("磁盘上没有这个目录: %v", err)
	}
	// 父目录已授权，新建出来的目录必须在授权覆盖范围内，否则树里展开不了。
	covered := coveredByGrant(grantsOf(t, s), target)
	if !covered {
		t.Fatal("新建目录没有被现有授权覆盖，树里会点不开")
	}
}

func TestMkdirRejectsExisting(t *testing.T) {
	root, s := manageFixture(t)
	res := s.EditorMkdir(filepath.Join(root, "a.txt"))
	if res.Code == 0 {
		t.Fatal("已存在的名字不该新建成功")
	}
	if res.Data.(map[string]interface{})["errorCode"] != CodeExists {
		t.Fatalf("期望 %s，实际 %v", CodeExists, res.Data)
	}
}

func TestMkdirRejectsUngrantedParent(t *testing.T) {
	_, s := manageFixture(t)
	// 另一个临时目录：从没被授权，也不在任何授权目录之下。
	outside, err := normalizePath(t.TempDir())
	if err != nil {
		t.Fatalf("规范化失败: %v", err)
	}
	res := s.EditorMkdir(filepath.Join(outside, "x"))
	if res.Code == 0 {
		t.Fatal("未授权目录里不该新建成功")
	}
	if got := res.Data.(map[string]interface{})["errorCode"]; got != CodeNotGranted {
		t.Fatalf("期望 %s，实际 %v", CodeNotGranted, got)
	}
}

func TestValidateEntryName(t *testing.T) {
	cases := []struct {
		name string
		bad  bool
	}{
		{"ok.txt", false},
		{"normal Dir", false},
		{"", true},
		{".", true},
		{"..", true},
		{"a/b", true},
		{"a\\b", true},
		{"trailing.", true},
		{"trailing ", true},
		{" leading", true},
		{strings.Repeat("x", 256), true},
	}
	for _, c := range cases {
		err := validateEntryName(c.name)
		if got := err != nil; got != c.bad {
			t.Fatalf("名字 %q：期望 bad=%v，实际 %v", c.name, c.bad, err)
		}
	}
	if runtime.GOOS == "windows" {
		for _, n := range []string{"con", "CON.txt", "lpt1", "a?b", `a:b`} {
			if validateEntryName(n) == nil {
				t.Fatalf("Windows 上 %q 应被拒绝", n)
			}
		}
	}
}

// ---- Move ----

func TestMoveRenamesFileAndMigratesGrants(t *testing.T) {
	root, s := manageFixture(t)
	from := filepath.Join(root, "a.txt")
	to := filepath.Join(root, "c.txt")
	// 造一条「精确到文件」的授权，模拟用户曾单独打开过它（grantForOpen 会额外
	// 授权目录，单独点开的路径就会以精确项的形式留在表里）。
	if err := s.saveGrants(append(grantsOf(t, s), from)); err != nil {
		t.Fatalf("写授权失败: %v", err)
	}

	res := s.EditorMove(from, to)
	if res.Code != 0 {
		t.Fatalf("移动失败: %s", res.Msg)
	}
	moved, _ := res.Data.(editorMoveResult)
	if !samePath(moved.To, to) {
		t.Fatalf("应回新路径 %q，实际 %q", to, moved.To)
	}
	mustExist(t, to)
	mustNotExist(t, from)

	list := grantsOf(t, s)
	if containsGrant(list, from) {
		t.Fatal("旧路径的授权没迁走，改名后自己的文件会变成未授权")
	}
	if !containsGrant(list, to) {
		t.Fatal("新路径没有授权，改名后立刻打不开")
	}
	if r := s.EditorRead(to); r.Code != 0 {
		t.Fatalf("移动后读取失败: %s", r.Msg)
	}
}

func TestMoveDirMigratesSubtreeGrants(t *testing.T) {
	root, s := manageFixture(t)
	from := filepath.Join(root, "sub")
	to := filepath.Join(root, "sub2")
	inner := filepath.Join(from, "b.txt")
	// 子树里单独授权过一条：这是最容易被漏的一处，也是「移动文件夹后里面
	// 所有文件都打不开」的真实成因。
	if err := s.saveGrants(append(grantsOf(t, s), inner)); err != nil {
		t.Fatalf("写授权失败: %v", err)
	}

	if res := s.EditorMove(from, to); res.Code != 0 {
		t.Fatalf("移动目录失败: %s", res.Msg)
	}

	list := grantsOf(t, s)
	if containsGrant(list, inner) {
		t.Fatal("子树里的授权没跟着迁移")
	}
	movedInner := filepath.Join(to, "b.txt")
	if !containsGrant(list, movedInner) {
		t.Fatal("子树里的授权应当迁到新路径下")
	}
	if r := s.EditorRead(movedInner); r.Code != 0 {
		t.Fatalf("移动后读取子文件失败: %s", r.Msg)
	}
}

func TestMoveRejectsExistingTarget(t *testing.T) {
	root, s := manageFixture(t)
	res := s.EditorMove(filepath.Join(root, "a.txt"), filepath.Join(root, "sub"))
	if res.Code == 0 {
		t.Fatal("目标已存在时不该静默覆盖：编辑器没有文件级 undo")
	}
	if got := res.Data.(map[string]interface{})["errorCode"]; got != CodeExists {
		t.Fatalf("期望 %s，实际 %v", CodeExists, got)
	}
	// 源必须还在。
	mustExist(t, filepath.Join(root, "a.txt"))
}

func TestMoveRejectsUngrantedTargetDir(t *testing.T) {
	root, s := manageFixture(t)
	outside, err := normalizePath(t.TempDir())
	if err != nil {
		t.Fatalf("规范化失败: %v", err)
	}
	res := s.EditorMove(filepath.Join(root, "a.txt"), filepath.Join(outside, "a.txt"))
	if res.Code == 0 {
		t.Fatal("不该允许把文件移动到未授权目录")
	}
	if got := res.Data.(map[string]interface{})["errorCode"]; got != CodeNotGranted {
		t.Fatalf("期望 %s，实际 %v", CodeNotGranted, got)
	}
}

func TestMoveRejectsIntoSelfSubtree(t *testing.T) {
	root, s := manageFixture(t)
	res := s.EditorMove(filepath.Join(root, "sub"), filepath.Join(root, "sub", "deep"))
	if res.Code == 0 {
		t.Fatal("目录不能移到自己下面")
	}
	if got := res.Data.(map[string]interface{})["errorCode"]; got != CodeInvalidInput {
		t.Fatalf("期望 %s，实际 %v", CodeInvalidInput, got)
	}
}

func TestMoveSamePathIsNoop(t *testing.T) {
	root, s := manageFixture(t)
	p := filepath.Join(root, "a.txt")
	if res := s.EditorMove(p, p); res.Code != 0 {
		t.Fatalf("拖到自己身上应静默成功，实际: %s", res.Msg)
	}
	mustExist(t, p)
}

func TestMoveMigratesSession(t *testing.T) {
	root, s := manageFixture(t)
	from := filepath.Join(root, "a.txt")
	to := filepath.Join(root, "c.txt")
	s.writeSessionRaw(&editorSession{
		Tabs:   []editorSessionTab{{Path: from, Line: 3, Col: 7}},
		Roots:  []string{root},
		Active: 0,
	})

	if res := s.EditorMove(from, to); res.Code != 0 {
		t.Fatalf("移动失败: %s", res.Msg)
	}
	ses := s.readSessionRaw()
	if ses == nil || len(ses.Tabs) != 1 {
		t.Fatalf("会话丢了: %+v", ses)
	}
	if !samePath(ses.Tabs[0].Path, to) {
		t.Fatalf("会话里的路径没迁：期望 %q，实际 %q", to, ses.Tabs[0].Path)
	}
	if ses.Tabs[0].Line != 3 || ses.Tabs[0].Col != 7 {
		t.Fatal("迁移把光标位置改掉了")
	}
}

func TestMoveMigratesRecovery(t *testing.T) {
	useTempRecoveryRoot(t)
	root, s := manageFixture(t)
	from := filepath.Join(root, "a.txt")
	to := filepath.Join(root, "c.txt")

	if res := s.EditorRecoverySave(from, "未保存的内容", "", 0, "", "utf-8", "lf"); res.Code != 0 {
		t.Fatalf("写恢复副本失败: %s", res.Msg)
	}
	if res := s.EditorMove(from, to); res.Code != 0 {
		t.Fatalf("移动失败: %s", res.Msg)
	}

	rows := recoveryItems(t)
	if len(rows) != 1 {
		t.Fatalf("应剩 1 条副本，实际 %d 条（旧路径的副本没被迁走就会剩 2 条或者指错路径）", len(rows))
	}
	if !samePath(rows[0].Path, to) {
		t.Fatalf("副本路径没迁：期望 %q，实际 %q", to, rows[0].Path)
	}
	if rows[0].Name != "c.txt" {
		t.Fatalf("副本里的文件名没更新: %q", rows[0].Name)
	}
	take := s.EditorRecoveryTake(to)
	if take.Code != 0 {
		t.Fatalf("按新路径取副本失败: %s", take.Msg)
	}
	if rec, _ := take.Data.(*editorRecoveryFile); rec == nil || rec.Content != "未保存的内容" {
		t.Fatalf("副本正文丢失: %+v", take.Data)
	}
}

// ---- Delete ----

func TestDeleteTrashesAndDropsState(t *testing.T) {
	stubTrash(t)
	useTempRecoveryRoot(t)
	root, s := manageFixture(t)
	target := filepath.Join(root, "a.txt")

	if res := s.EditorRecoverySave(target, "未保存的内容", "", 0, "", "utf-8", "lf"); res.Code != 0 {
		t.Fatalf("写恢复副本失败: %s", res.Msg)
	}
	s.writeSessionRaw(&editorSession{
		Tabs:   []editorSessionTab{{Path: target, Line: 1, Col: 1}},
		Roots:  []string{root},
		Active: 0,
	})

	if res := s.EditorDelete(target); res.Code != 0 {
		t.Fatalf("删除失败: %s", res.Msg)
	}
	mustNotExist(t, target)

	if containsGrant(grantsOf(t, s), target) {
		t.Fatal("删除后授权没收回：同名文件下次出现会被自动放行")
	}
	ses := s.readSessionRaw()
	if ses == nil {
		t.Fatal("会话不该被整份删掉（根目录还在用）")
	}
	for _, tb := range ses.Tabs {
		if samePath(tb.Path, target) {
			t.Fatal("会话里还留着已删除的文件")
		}
	}
	if len(ses.Roots) != 1 {
		t.Fatalf("删文件不该动根目录，实际 roots=%v", ses.Roots)
	}
	if rows := recoveryItems(t); len(rows) != 0 {
		t.Fatalf("删除后恢复副本应清空，实际剩 %d 条（下次启动会为一个已删文件弹恢复）", len(rows))
	}
}

func TestDeleteDirDropsSubtreeState(t *testing.T) {
	stubTrash(t)
	root, s := manageFixture(t)
	sub := filepath.Join(root, "sub")
	inner := filepath.Join(sub, "b.txt")
	s.writeSessionRaw(&editorSession{
		Tabs:  []editorSessionTab{{Path: inner, Line: 1, Col: 1}},
		Roots: []string{sub},
	})

	if res := s.EditorDelete(sub); res.Code != 0 {
		t.Fatalf("删除目录失败: %s", res.Msg)
	}
	mustNotExist(t, sub)
	list := grantsOf(t, s)
	if containsGrant(list, inner) || containsGrant(list, sub) {
		t.Fatalf("子树下的授权没收回: %v", list)
	}
	ses := s.readSessionRaw()
	if ses != nil && len(ses.Tabs) != 0 {
		t.Fatalf("会话里还留着已删目录下的文件: %+v", ses.Tabs)
	}
	if ses != nil && len(ses.Roots) != 0 {
		t.Fatalf("会话里还留着已删的根目录: %+v", ses.Roots)
	}
}

func TestDeleteRejectsUngranted(t *testing.T) {
	stubTrash(t)
	_, s := manageFixture(t)
	outside, err := normalizePath(t.TempDir())
	if err != nil {
		t.Fatalf("规范化失败: %v", err)
	}
	p := filepath.Join(outside, "x.txt")
	if werr := os.WriteFile(p, []byte("x"), 0o600); werr != nil {
		t.Fatalf("写文件失败: %v", werr)
	}
	res := s.EditorDelete(p)
	if res.Code == 0 {
		t.Fatal("未授权路径不该被删")
	}
	if got := res.Data.(map[string]interface{})["errorCode"]; got != CodeNotGranted {
		t.Fatalf("期望 %s，实际 %v", CodeNotGranted, got)
	}
	mustExist(t, p)
}
