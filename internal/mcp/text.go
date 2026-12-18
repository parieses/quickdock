package mcp

import "quickdock/internal/textutil"

// TruncateRunes 按字符截断（不切断中文/emoji），超出时补省略号。
// 实现在 textutil，保留本包转发以兼容现有 mcpsrv.TruncateRunes 调用方。
func TruncateRunes(s string, max int) string { return textutil.TruncateRunes(s, max) }
