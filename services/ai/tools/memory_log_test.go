package aitools

import (
	"context"
	"testing"
)

// memoryLog 是纯转发：校验、取会话 id、交给宿主回调。落盘格式在宿主侧
// （appendDailyNote），这里只保证「参数对得上、缺东西时报错而不是静默丢」。
func TestMemoryLog(t *testing.T) {
	var got string
	d := Deps{DailyNote: func(convID, cwd, content string) {
		if convID != "conv-1" || cwd != "D:/work" {
			t.Fatalf("回调参数不对 conv=%s cwd=%s", convID, cwd)
		}
		got = content
	}}
	if _, err := memoryLog(context.Background(), d, map[string]any{}); err == nil {
		t.Fatal("缺 content 应报错")
	}
	if _, err := memoryLog(context.Background(), d, map[string]any{"content": "  ", "cwd": "D:/work"}); err == nil {
		t.Fatal("空白 content 应报错")
	}
	// ctx 里没有会话 id：小节定位不了，宁可报错也别写进错的小节。
	if _, err := memoryLog(context.Background(), d, map[string]any{"content": "修好了 ws 403", "cwd": "D:/work"}); err == nil {
		t.Fatal("缺会话 id 应报错")
	}
	if _, err := memoryLog(WithConvID(context.Background(), "conv-1"), d, map[string]any{"content": "修好了 ws 403", "_cwd": "D:/work"}); err != nil {
		t.Fatalf("正常写入应成功: %v", err)
	}
	if got != "修好了 ws 403" {
		t.Fatalf("回调收到的内容不对: %q", got)
	}
	if _, err := memoryLog(WithConvID(context.Background(), "conv-1"), Deps{}, map[string]any{"content": "x", "_cwd": "D:/work"}); err == nil {
		t.Fatal("宿主未注入 DailyNote 应报错")
	}
}
