package db

import (
	"path/filepath"
	"testing"
)

func TestSeedClipboardPhrases(t *testing.T) {
	path := filepath.Join(t.TempDir(), "phrases.db")
	d, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	list, err := d.ListClipboardPhrases()
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != len(builtinClipPhrases) {
		t.Fatalf("首次启动预置条数 = %d, want %d", len(list), len(builtinClipPhrases))
	}
	// 默认按 updated_ts 倒序，预设时间戳递减，展示顺序应与定义顺序一致
	if list[0].Content != builtinClipPhrases[0].Content {
		t.Fatalf("首条预设 = %q, want %q", list[0].Content, builtinClipPhrases[0].Content)
	}
	groups := map[string]bool{}
	for _, p := range list {
		groups[p.GroupName] = true
		if p.CopyCount != 0 {
			t.Fatalf("预设 %q 初始使用次数应为 0, got %d", p.Content, p.CopyCount)
		}
	}
	if len(groups) < 5 {
		t.Fatalf("预设分组过少: %v", groups)
	}

	// 删除一条预设后重启，不应复活也不应重复注入
	deleted := list[0].ID
	if err := d.DeleteClipboardPhrase(deleted); err != nil {
		t.Fatal(err)
	}
	if err := d.Close(); err != nil {
		t.Fatal(err)
	}

	d2, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer d2.Close()
	list2, err := d2.ListClipboardPhrases()
	if err != nil {
		t.Fatal(err)
	}
	if len(list2) != len(builtinClipPhrases)-1 {
		t.Fatalf("重启后条数 = %d, want %d", len(list2), len(builtinClipPhrases)-1)
	}
	for _, p := range list2 {
		if p.ID == deleted {
			t.Fatalf("用户删除的预设 %q 在重启后复活", deleted)
		}
	}
}

func TestSeedClipboardPhrasesSkipsExistingUserPhrases(t *testing.T) {
	path := filepath.Join(t.TempDir(), "existing.db")
	d, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	// 模拟「预设功能上线前已有常用语」的老库
	if err := d.Execute(`DELETE FROM clipboard_phrases`); err != nil {
		t.Fatal(err)
	}
	if err := d.Execute(`DELETE FROM app_state WHERE key = '` + clipPhraseSeedFlag + `'`); err != nil {
		t.Fatal(err)
	}
	if _, err := d.UpsertClipboardPhrase(&ClipboardPhrase{Content: "我的常用语", GroupName: "自定义"}); err != nil {
		t.Fatal(err)
	}
	if err := d.Close(); err != nil {
		t.Fatal(err)
	}

	d2, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer d2.Close()
	list, err := d2.ListClipboardPhrases()
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].Content != "我的常用语" {
		t.Fatalf("已有用户常用语的库不应注入预设, got %+v", list)
	}
}
