package ai

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"quickdock/services"
)

// 全局长期记忆（ai_memory/MEMORY.md）的查看/编辑入口，供「个性化」页使用。
// 与自动整理共用 memoryAutoFileMu：用户在界面里保存的同时，后台任务可能正在
// 往同一份文件追加条目，不串行就会互相覆盖。

func readGlobalMemoryDoc(root string) (string, error) {
	data, err := os.ReadFile(overallMemoryPath(root))
	if os.IsNotExist(err) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return string(data), nil
}

func writeGlobalMemoryDoc(root, content string) error {
	p := overallMemoryPath(root)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	// 界面文本框统一 LF；Windows 下写回 CRLF 会让下一次自动整理产生整文件 diff。
	return os.WriteFile(p, []byte(strings.ReplaceAll(content, "\r\n", "\n")), 0o644)
}

// AIGetGlobalMemory 返回全局长期记忆原文。文件还没建过时返回空串，
// 让界面显示空白编辑框而不是报错——首次使用本就不该有记忆。
func (a *AIService) AIGetGlobalMemory() *services.ApiResult {
	memoryAutoFileMu.Lock()
	defer memoryAutoFileMu.Unlock()
	text, err := readGlobalMemoryDoc(assistantMemoryRoot())
	if err != nil {
		return services.Fail(fmt.Errorf("AIGetGlobalMemory: %w", err))
	}
	return services.Ok(text)
}

// AISetGlobalMemory 覆盖保存全局长期记忆。只写 MEMORY.md，
// 按天的 memory/YYYY-MM-DD.md 与分册保持原样。
func (a *AIService) AISetGlobalMemory(content string) *services.ApiResult {
	memoryAutoFileMu.Lock()
	defer memoryAutoFileMu.Unlock()
	if err := writeGlobalMemoryDoc(assistantMemoryRoot(), content); err != nil {
		return services.Fail(fmt.Errorf("AISetGlobalMemory: %w", err))
	}
	return services.Ok(nil)
}
