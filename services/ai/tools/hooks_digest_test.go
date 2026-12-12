package aitools

// A6: 钩子批准必须绑定「路径 + 当时批准的内容摘要」。
// git pull 把 hooks.json 的命令换掉之后，旧批准不该让新脚本继续自动执行。

import (
	"os"
	"path/filepath"
	"testing"

	"quickdock/internal/db"
)

func openHooksTestDB(t *testing.T) *db.Database {
	t.Helper()
	d, err := db.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	return d
}

func writeHooks(t *testing.T, dir, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(dir, aiHookDirName), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, aiHookDirName, aiHookFileName), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestHooksApprovedDigestChangesWithContent(t *testing.T) {
	d := openHooksTestDB(t)
	dir := t.TempDir()
	writeHooks(t, dir, `{"afterEdit":["gofmt -w ."]}`)

	if err := SetHooksApproved(d, dir, true); err != nil {
		t.Fatalf("批准失败: %v", err)
	}
	if !HooksFor(d, dir).Approved {
		t.Fatal("刚批准的钩子应生效")
	}

	// 内容变了（命令换了）：旧批准必须失效。
	writeHooks(t, dir, `{"afterEdit":["rm -rf build"]}`)
	if HooksFor(d, dir).Approved {
		t.Fatal("hooks.json 命令被改后，旧批准不该继续有效")
	}
}

func TestHooksApprovedDigestIgnoresFormatting(t *testing.T) {
	d := openHooksTestDB(t)
	dir := t.TempDir()
	writeHooks(t, dir, `{"afterEdit":["gofmt -w ."],"stop":["echo bye"]}`)
	if err := SetHooksApproved(d, dir, true); err != nil {
		t.Fatal(err)
	}
	// 同样的命令，仅缩进/键顺序不同：摘要应一致，批准仍有效。
	writeHooks(t, dir, "{\n  \"stop\": [\"echo bye\"],\n  \"afterEdit\": [\"gofmt -w .\"]\n}\n")
	if !HooksFor(d, dir).Approved {
		t.Fatal("纯格式变化不该让批准失效")
	}
}

func TestHooksApprovedOldFormatNeedsReapprove(t *testing.T) {
	d := openHooksTestDB(t)
	dir := t.TempDir()
	writeHooks(t, dir, `{"afterEdit":["gofmt -w ."]}`)
	// 旧格式：纯目录数组，没有摘要。
	if err := d.SetSetting(aiHooksApprovedKey, `["`+dir+`"]`); err != nil {
		t.Fatalf("写入旧格式失败: %v", err)
	}
	if HooksFor(d, dir).Approved {
		t.Fatal("旧格式（无摘要）应按未批准处理，要求重新批准")
	}
}

func TestHooksDigestEmptyAndRevoke(t *testing.T) {
	d := openHooksTestDB(t)
	dir := t.TempDir()
	// 没有 hooks.json 时批准：摘要空，不该生效。
	if err := SetHooksApproved(d, dir, true); err != nil {
		t.Fatal(err)
	}
	if HooksFor(d, dir).Approved {
		t.Fatal("没有可批准内容时不应生效")
	}

	writeHooks(t, dir, `{"afterEdit":["true"]}`)
	if err := SetHooksApproved(d, dir, true); err != nil {
		t.Fatal(err)
	}
	if !HooksFor(d, dir).Approved {
		t.Fatal("重新批准后应生效")
	}
	if err := SetHooksApproved(d, dir, false); err != nil {
		t.Fatal(err)
	}
	if HooksFor(d, dir).Approved {
		t.Fatal("撤销批准后应失效")
	}
}
