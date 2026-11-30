package aitools

import (
	"runtime"
	"testing"

	mcpsrv "quickdock/internal/mcp"
	"quickdock/internal/screenshot"
)

// TestScreenBasisToScreen 坐标换算与夹取：computer_click 正确性的核心公式。
func TestScreenBasisToScreen(t *testing.T) {
	b := &screenBasis{}
	// 多显示器负坐标：原点 (-1920, 0)，截图 3840x2160 缩到 1280x720。
	b.remember(screenshot.CaptureMeta{
		Rect: screenshot.Rect{X: -1920, Y: 0, W: 3840, H: 2160},
		W:    3840, H: 2160, ImgW: 1280, ImgH: 720,
	}, "screen")

	cases := []struct {
		x, y  int
		wantX int
		wantY int
	}{
		{0, 0, -1920, 0},
		{640, 360, 0, 1080},      // 正中
		{1280, 720, 1919, 2159},  // 右下角夹进边界
		{2000, 1000, 1919, 2159}, // 越界夹回
		{-50, -50, -1920, 0},     // 负坐标夹回
	}
	for _, c := range cases {
		sx, sy := b.toScreen(c.x, c.y)
		if sx != c.wantX || sy != c.wantY {
			t.Errorf("toScreen(%d,%d) = (%d,%d)，期望 (%d,%d)", c.x, c.y, sx, sy, c.wantX, c.wantY)
		}
	}
}

// TestBasisForArgs 基准校验：基准不匹配必须报错，防止模型拿着旧截图乱点。
func TestBasisForArgs(t *testing.T) {
	resetBasis := func() {
		shotBasis.mu.Lock()
		shotBasis.imgW, shotBasis.imgH = 0, 0
		shotBasis.mu.Unlock()
	}
	resetBasis()
	defer resetBasis()

	if _, err := basisForArgs(map[string]any{}); err == nil {
		t.Fatal("没有基准时应报错")
	}

	shotBasis.remember(screenshot.CaptureMeta{
		Rect: screenshot.Rect{X: 0, Y: 0, W: 1920, H: 1080},
		W:    1920, H: 1080, ImgW: 1280, ImgH: 720,
	}, "screen")

	if _, err := basisForArgs(map[string]any{}); err != nil {
		t.Errorf("不传基准字段时应放行: %v", err)
	}
	if _, err := basisForArgs(map[string]any{"image_width": 1280, "image_height": 720}); err != nil {
		t.Errorf("基准一致时应放行: %v", err)
	}
	if _, err := basisForArgs(map[string]any{"image_width": 1920, "image_height": 1080}); err == nil {
		t.Error("基准不匹配时应报错")
	}
}

// TestComputerGrantKey GrantKey 必须恒定且可记住：整个屏幕控制一个粒度。
func TestComputerGrantKey(t *testing.T) {
	key, rememberable := computerGrantKey(map[string]any{})
	if key != "computer:control" || !rememberable {
		t.Errorf("GrantKey = (%q, %v)，期望 (computer:control, true)", key, rememberable)
	}
}

// TestComputerToolsRegistered 6 个工具都注册进 agent 注册表，等级与平台门正确。
func TestComputerToolsRegistered(t *testing.T) {
	Register(Deps{}) // 空依赖注册：只验证清单与元数据，不执行 handler
	names := []string{"screen_capture", "window_list", "computer_click", "computer_type", "computer_key", "computer_scroll"}
	for _, n := range names {
		tool, ok := mcpsrv.ToolByName(n)
		if !ok {
			t.Fatalf("工具 %s 未注册", n)
		}
		if tool.Domain != mcpsrv.CategoryComputer {
			t.Errorf("%s 域 = %s，期望 computer", n, tool.Domain)
		}
		if tool.Ready == nil {
			t.Fatalf("%s 缺 Ready 门", n)
		}
		wantReady := runtime.GOOS == "windows"
		if got := tool.Ready(); got != wantReady {
			t.Errorf("%s Ready=%v，期望 %v（GOOS=%s）", n, got, wantReady, runtime.GOOS)
		}
	}
	// 等级：只读 2 个 + 写 4 个。
	for _, n := range []string{"computer_click", "computer_type", "computer_key", "computer_scroll"} {
		if lv := mcpsrv.ToolLevel(n); lv != mcpsrv.LevelWrite {
			t.Errorf("%s 等级 = %d，期望 LevelWrite", n, lv)
		}
	}
	for _, n := range []string{"screen_capture", "window_list"} {
		if lv := mcpsrv.ToolLevel(n); lv != mcpsrv.LevelRead {
			t.Errorf("%s 等级 = %d，期望 LevelRead", n, lv)
		}
	}
}
