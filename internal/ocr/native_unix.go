//go:build !windows

package ocr

import (
	"context"
	"errors"
)

// 非 Windows 平台没有等价的「零依赖系统 OCR」：macOS 的 Vision 要通过 Swift 桥、
// Linux 的 tesseract 需要用户自己装包。与其伪装可用，不如明确指路到离线 Paddle 引擎。
func nativeAvailable() (bool, string) {
	return false, "系统原生引擎仅支持 Windows；请使用 PaddleOCR ONNX 引擎"
}

func nativeRecognize(_ context.Context, _ string) (Result, error) {
	return Result{}, errors.New("系统原生 OCR 仅支持 Windows；请在环境管理页切换到 PaddleOCR 引擎")
}
