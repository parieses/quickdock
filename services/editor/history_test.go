package editor

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func withHistoryRoot(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	old := historyRoot
	historyRoot = func() string { return dir }
	t.Cleanup(func() { historyRoot = old })
	return dir
}

// 历史测试要走到 EditorSave，得先给路径授权；用带测试库的服务。
func historyService(t *testing.T, paths ...string) *EditorService {
	t.Helper()
	s := newTestService(t)
	for _, p := range paths {
		if res := s.EditorGrant(p); res.Code != 0 {
			t.Fatalf("授权 %s 失败: %s", p, res.Msg)
		}
	}
	return s
}

// 保存三次，验证每次都在覆盖前留下旧版本，且顺序是新→旧。
func TestHistorySnapshotOnSave(t *testing.T) {
	dir := withHistoryRoot(t)
	path := filepath.Join(dir, "note.txt")
	s := historyService(t, path)
	if err := os.WriteFile(path, []byte("v0"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, v := range []string{"v1", "v2", "v3"} {
		res := s.EditorSave(path, v, "", EncUTF8, EOLLF)
		if res.Code != 0 {
			t.Fatalf("保存 %s 失败: %s", v, res.Msg)
		}
	}
	items := listHistory(path)
	if len(items) != 3 {
		t.Fatalf("期望 3 版历史，得到 %d", len(items))
	}
	// 最新一版历史应该是保存 v3 前的 v2；最旧是保存 v1 前的 v0。
	got := s.EditorHistoryContent(path, items[0].ID)
	entry, _ := got.Data.(*editorHistoryEntry)
	if entry == nil || entry.Content != "v2" {
		t.Fatalf("最新历史应为 v2，得到 %+v", entry)
	}
	oldest := s.EditorHistoryContent(path, items[len(items)-1].ID)
	entry, _ = oldest.Data.(*editorHistoryEntry)
	if entry == nil || entry.Content != "v0" {
		t.Fatalf("最旧历史应为 v0，得到 %+v", entry)
	}
}

// 内容没变（只切编码）不该堆版本；新建文件也不该有历史。
func TestHistoryNoSnapshotWhenUnchangedOrNew(t *testing.T) {
	withHistoryRoot(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "a.txt")
	fresh := filepath.Join(dir, "fresh.txt")
	s := historyService(t, path, fresh)
	if err := os.WriteFile(path, []byte("same"), 0o600); err != nil {
		t.Fatal(err)
	}
	// 内容不变但声明了 EOL 转换：body 字节没变，不该留历史。
	if res := s.EditorSave(path, "same", "", "", EOLLF); res.Code != 0 {
		t.Fatal(res.Msg)
	}
	if n := len(listHistory(path)); n != 0 {
		t.Fatalf("内容未变不该留历史，得到 %d 版", n)
	}
	// 新建文件第一版没有「上一版」。
	if res := s.EditorSave(fresh, "first", "", "", ""); res.Code != 0 {
		t.Fatal(res.Msg)
	}
	if n := len(listHistory(fresh)); n != 0 {
		t.Fatalf("新建文件不该有历史，得到 %d 版", n)
	}
}

// 保存失败（摘要冲突）不能留历史。
func TestHistoryNoSnapshotOnConflict(t *testing.T) {
	withHistoryRoot(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "c.txt")
	s := historyService(t, path)
	if err := os.WriteFile(path, []byte("disk"), 0o600); err != nil {
		t.Fatal(err)
	}
	wrong := "deadbeef"
	res := s.EditorSave(path, "mine", wrong, EncUTF8, EOLLF)
	if res.Code == 0 {
		t.Fatalf("期望保存失败（摘要冲突），却成功了")
	}
	if n := len(listHistory(path)); n != 0 {
		t.Fatalf("失败保存不该留历史，得到 %d 版", n)
	}
}

// 超过上限后淘汰最旧，且只淘汰这个文件、不影响别的文件。
func TestHistoryPrunePerFile(t *testing.T) {
	withHistoryRoot(t)
	dir := t.TempDir()
	a := filepath.Join(dir, "a.txt")
	b := filepath.Join(dir, "b.txt")
	s := historyService(t, a, b)
	if err := os.WriteFile(a, []byte("0"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(b, []byte("0"), 0o600); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= maxHistoryPerFile+3; i++ {
		v := string(rune('a' + i))
		if res := s.EditorSave(a, v, "", "", ""); res.Code != 0 {
			t.Fatal(res.Msg)
		}
		time.Sleep(time.Millisecond) // 保证 ID（纳秒）递增不同
	}
	if res := s.EditorSave(b, "x", "", "", ""); res.Code != 0 {
		t.Fatal(res.Msg)
	}
	if n := len(listHistory(a)); n != maxHistoryPerFile {
		t.Fatalf("a 应保留 %d 版，得到 %d", maxHistoryPerFile, n)
	}
	if n := len(listHistory(b)); n != 1 {
		t.Fatalf("b 不该被 a 的淘汰影响，期望 1 版得到 %d", n)
	}
}

// 改名迁移历史：新路径能取到，旧路径取不到。
func TestHistoryMigrateOnMove(t *testing.T) {
	withHistoryRoot(t)
	dir := t.TempDir()
	src := filepath.Join(dir, "old.txt")
	dst := filepath.Join(dir, "new.txt")
	s := historyService(t, src)
	if err := os.WriteFile(src, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	if res := s.EditorSave(src, "newer", "", "", ""); res.Code != 0 {
		t.Fatal(res.Msg)
	}
	if n := len(listHistory(src)); n != 1 {
		t.Fatalf("迁移前应有 1 版，得到 %d", n)
	}
	migrateHistoryPrefix(src, dst)
	if n := len(listHistory(src)); n != 0 {
		t.Fatalf("迁移后旧路径应无历史，得到 %d", n)
	}
	if n := len(listHistory(dst)); n != 1 {
		t.Fatalf("迁移后新路径应有 1 版，得到 %d", n)
	}
}

// 清空：EditorHistoryClear 只清目标文件。
func TestHistoryClear(t *testing.T) {
	withHistoryRoot(t)
	dir := t.TempDir()
	a := filepath.Join(dir, "a.txt")
	b := filepath.Join(dir, "b.txt")
	s := historyService(t, a, b)
	for _, p := range []string{a, b} {
		if err := os.WriteFile(p, []byte("0"), 0o600); err != nil {
			t.Fatal(err)
		}
		if res := s.EditorSave(p, "1", "", "", ""); res.Code != 0 {
			t.Fatal(res.Msg)
		}
	}
	if res := s.EditorHistoryClear(a); res.Code != 0 {
		t.Fatal(res.Msg)
	}
	if n := len(listHistory(a)); n != 0 {
		t.Fatalf("a 应清空，得到 %d", n)
	}
	if n := len(listHistory(b)); n != 1 {
		t.Fatalf("b 不应被清，得到 %d", n)
	}
}

func TestHistoryContentNotFound(t *testing.T) {
	withHistoryRoot(t)
	s := &EditorService{}
	dir := t.TempDir()
	path := filepath.Join(dir, "x.txt")
	res := s.EditorHistoryContent(path, "no-such-id")
	if res.Code == 0 {
		t.Fatalf("期望 not found，却成功了")
	}
}
