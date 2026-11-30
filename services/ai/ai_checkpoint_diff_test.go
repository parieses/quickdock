package ai

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"quickdock/internal/db"
)

func TestClipCheckpointText(t *testing.T) {
	short := strings.Repeat("a", aiCheckpointDiffMaxRune)
	if got := clipCheckpointText(short); got != short {
		t.Fatalf("未超上限的文本不应被改动：len=%d", len(got))
	}
	long := strings.Repeat("b", aiCheckpointDiffMaxRune+100)
	got := clipCheckpointText(long)
	if !strings.Contains(got, "已截断") {
		t.Fatalf("超长文本应带截断标记：%q", got[len(got)-30:])
	}
	if len([]rune(got)) <= aiCheckpointDiffMaxRune {
		t.Fatalf("截断后仍超上限：%d", len([]rune(got)))
	}
}

func TestCheckpointFilesOf(t *testing.T) {
	if got := checkpointFilesOf(""); len(got) != 0 {
		t.Fatalf("空串应是空切片：%v", got)
	}
	if got := checkpointFilesOf("{坏 JSON"); len(got) != 0 {
		t.Fatalf("坏数据应退化为空而不是 panic：%v", got)
	}
	raw := `[{"path":"C:\\x\\a.go","existed":true,"backup":"abc","mode":420,"bytes":12}]`
	got := checkpointFilesOf(raw)
	if len(got) != 1 || got[0].Path != `C:\x\a.go` || !got[0].Existed || got[0].Bytes != 12 {
		t.Fatalf("解析结果不对：%+v", got)
	}
}

// TestCheckpointAfterStateFromDisk 覆盖「最后一步」分支：没有后续快照时，
// 改动后状态就是当前磁盘文件。另一个断言是文件已被删掉时返回空串——
// 「改后不存在」和「读不到」在这里是同一种结果，diff 会显示整段删除。
func TestCheckpointAfterStateFromDisk(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "a.txt")
	want := "line1\nline2\n"
	if err := os.WriteFile(p, []byte(want), 0o644); err != nil {
		t.Fatal(err)
	}
	list := []db.AICheckpoint{{Seq: 5, Files: ""}}
	if got := checkpointAfterState("conv-x", list, 0, db.AICheckpointFile{Path: p, Existed: true}); got != want {
		t.Fatalf("当前磁盘内容应作为改动后状态：got=%q want=%q", got, want)
	}
	if got := checkpointAfterState("conv-x", list, 0, db.AICheckpointFile{Path: filepath.Join(dir, "gone.txt")}); got != "" {
		t.Fatalf("文件已删除应返回空串：%q", got)
	}
}
