package editor

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// withRecoveryRoot 把恢复目录指到临时目录。
//
// 必须替换：recoveryDir 默认走 platform.DefaultDataDir，测试若直接写真实数据目录，
// `go test` 会在用户的 QuickDock 里留下一堆「未保存文件」，下次启动还会弹恢复提示。
func withRecoveryRoot(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	old := recoveryRoot
	recoveryRoot = func() string { return dir }
	t.Cleanup(func() { recoveryRoot = old })
}

func recoveryItems(t *testing.T) []editorRecoveryMeta {
	t.Helper()
	dir, err := recoveryDir()
	if err != nil {
		t.Fatalf("恢复目录不可用: %v", err)
	}
	return listRecovery(dir)
}

func saveSnapshot(t *testing.T, s *EditorService, path, content string) *editorRecoveryFile {
	t.Helper()
	st, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat 基线失败: %v", err)
	}
	res := s.EditorRecoverySave(path, content, "", st.Size(), formatTime(st.ModTime()), EncUTF8, EOLLF)
	if res.Code != 0 {
		t.Fatalf("写副本失败: %s", res.Msg)
	}
	if ok, _ := res.Data.(bool); !ok {
		t.Fatalf("期望写入成功，返回 %v", res.Data)
	}
	taken := s.EditorRecoveryTake(path)
	rec, _ := taken.Data.(*editorRecoveryFile)
	if rec == nil {
		t.Fatalf("取副本失败: %s", taken.Msg)
	}
	return rec
}

func TestRecoveryRoundTrip(t *testing.T) {
	withRecoveryRoot(t)
	s := &EditorService{}
	file := filepath.Join(t.TempDir(), "a.go")
	writeFile(t, file, []byte("package a\n"))

	rec := saveSnapshot(t, s, file, "package a\n\nfunc main() {}\n")
	if rec.Content != "package a\n\nfunc main() {}\n" {
		t.Fatalf("正文没取回来: %q", rec.Content)
	}
	if rec.DiskState != "same" {
		t.Fatalf("磁盘没动过，应判 same，实际 %s", rec.DiskState)
	}
	if rec.Name != "a.go" || rec.Encoding != EncUTF8 || rec.EOL != EOLLF {
		t.Fatalf("元数据不对: %+v", rec)
	}

	if items := recoveryItems(t); len(items) != 1 {
		t.Fatalf("期望 1 条副本，实际 %d", len(items))
	}

	// Discard 之后必须真的没有：否则用户点「丢弃」下次启动还会被问一遍。
	if res := s.EditorRecoveryDrop(file); res.Code != 0 {
		t.Fatalf("丢弃失败: %s", res.Msg)
	}
	if got := recoveryItems(t); len(got) != 0 {
		t.Fatalf("丢弃后仍有 %d 条副本", len(got))
	}
	// 重复丢弃不算错：调用方只关心「以后别再弹」
	if res := s.EditorRecoveryDrop(file); res.Code != 0 {
		t.Fatalf("重复丢弃应成功: %s", res.Msg)
	}
}

func TestRecoveryDetectsDiskChange(t *testing.T) {
	withRecoveryRoot(t)
	s := &EditorService{}
	file := filepath.Join(t.TempDir(), "b.txt")
	writeFile(t, file, []byte("v1"))
	saveSnapshot(t, s, file, "v2 未保存")

	// 别人在编辑期间改了磁盘：大小与 modTime 都会变，列表应标 changed
	writeFile(t, file, []byte("别人的改动，更长一些"))
	if got := recoveryItems(t); len(got) != 1 || got[0].DiskState != "changed" {
		t.Fatalf("磁盘被改后应判 changed: %+v", got)
	}

	// 原文件被删：应判 missing，前端据此只给「另存为」
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	if got := recoveryItems(t); len(got) != 1 || got[0].DiskState != "missing" {
		t.Fatalf("文件被删后应判 missing: %+v", got)
	}
}

func TestRecoverySkipsOversize(t *testing.T) {
	withRecoveryRoot(t)
	s := &EditorService{}
	file := filepath.Join(t.TempDir(), "big.txt")
	writeFile(t, file, []byte("x"))

	huge := strings.Repeat("a", maxRecoveryBytes+1)
	res := s.EditorRecoverySave(file, huge, "", 1, "", EncUTF8, EOLLF)
	if res.Code != 0 {
		t.Fatalf("超限不该报错（只是不写）: %s", res.Msg)
	}
	if ok, _ := res.Data.(bool); ok {
		t.Fatalf("超限应返回 false，实际 true")
	}
	if got := recoveryItems(t); len(got) != 0 {
		t.Fatalf("超限内容不该落盘，实际有 %d 条", len(got))
	}
}

func TestRecoveryPrunesOldest(t *testing.T) {
	withRecoveryRoot(t)
	s := &EditorService{}
	base := t.TempDir()
	for i := 0; i < maxRecoveryFiles+3; i++ {
		file := filepath.Join(base, "f"+strconv.Itoa(i)+".txt")
		writeFile(t, file, []byte("base"))
		if res := s.EditorRecoverySave(file, "dirty", "", 4, "", EncUTF8, EOLLF); res.Code != 0 {
			t.Fatalf("写第 %d 条失败: %s", i, res.Msg)
		}
		// 文件系统时间精度可能只有毫秒，刻意拉开间隔，避免淘汰顺序取决于「同一时刻」
		time.Sleep(2 * time.Millisecond)
	}
	got := recoveryItems(t)
	if len(got) != maxRecoveryFiles {
		t.Fatalf("淘汰后应剩 %d 条，实际 %d", maxRecoveryFiles, len(got))
	}
	// 最新写的那条必须还在
	if got[0].Name != "f"+strconv.Itoa(maxRecoveryFiles+2)+".txt" {
		t.Fatalf("最新一条被误删: %s", got[0].Name)
	}
}

func TestRecoveryDropAll(t *testing.T) {
	withRecoveryRoot(t)
	s := &EditorService{}
	base := t.TempDir()
	for _, n := range []string{"a.txt", "b.txt"} {
		file := filepath.Join(base, n)
		writeFile(t, file, []byte("base"))
		saveSnapshot(t, s, file, "dirty")
	}
	if res := s.EditorRecoveryDropAll(); res.Code != 0 {
		t.Fatalf("全部丢弃失败: %s", res.Msg)
	}
	if got := recoveryItems(t); len(got) != 0 {
		t.Fatalf("全部丢弃后仍有 %d 条", len(got))
	}
}

// TestRecoveryClearedOnSave 保存成功后副本必须消失：
// 否则下次启动会拿一份「已经存进磁盘的内容」再问一遍，那种假提示出现两次就没人信了。
func TestRecoveryClearedOnSave(t *testing.T) {
	withRecoveryRoot(t)
	s := newTestService(t)
	dir := t.TempDir()
	file := filepath.Join(dir, "c.txt")
	writeFile(t, file, []byte("v1"))
	if res := s.EditorGrant(file); res.Code != 0 {
		t.Fatalf("授权失败: %s", res.Msg)
	}
	f, err := s.readText(file)
	if err != nil {
		t.Fatalf("读取失败: %v", err)
	}
	if res := s.EditorRecoverySave(file, "v2", f.Digest, f.Size, f.ModTime, f.Encoding, f.EOL); res.Code != 0 {
		t.Fatalf("写副本失败: %s", res.Msg)
	}
	if got := recoveryItems(t); len(got) != 1 {
		t.Fatalf("保存前应有 1 条副本，实际 %d", len(got))
	}
	if _, err := s.saveText(file, "v2", f.Digest, f.Encoding, f.EOL); err != nil {
		t.Fatalf("保存失败: %v", err)
	}
	if got := recoveryItems(t); len(got) != 0 {
		t.Fatalf("保存成功后副本应被删掉，实际还剩 %d 条", len(got))
	}
}
