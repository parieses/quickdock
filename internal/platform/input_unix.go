//go:build !windows

package platform

import (
	"context"
	"errors"
)

// 非 Windows 占位：鼠标键盘模拟依赖 user32，仅在 Windows 落地。
// 调用方（AI 工具链）有 Ready 门控，正常情况下不会走到这里。
var errInputUnsupported = errors.New("platform: 鼠标键盘模拟仅支持 Windows")

func Click(ctx context.Context, x, y int, button string) error { return errInputUnsupported }
func Scroll(ctx context.Context, x, y int, direction string, amount int) error {
	return errInputUnsupported
}
func TypeText(ctx context.Context, s string) error      { return errInputUnsupported }
func KeyPress(ctx context.Context, keys []string) error { return errInputUnsupported }
