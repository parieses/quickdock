// Package textutil 提供与业务无关的通用文本处理。
package textutil

// TruncateRunes 按字符截断（不切断中文/emoji），超出时补省略号。
// max <= 0 或长度未超则原样返回。
//
// 工具结果几乎总要截断：模型的上下文是有限资源，而一行压缩过的 JS、
// 一条 grep 命中、一份 diff 都可能长到没人想读完。按 rune 而不是按 byte 截，
// 否则中文会被切成半个字，模型看到的是一串替换符。
func TruncateRunes(s string, max int) string {
	return TruncateRunesWithSuffix(s, max, "…")
}

// TruncateRunesWithSuffix 保留开头最多 max 个 rune，超长时在末尾补 suffix；
// suffix 为空串表示只截断不补提示。max <= 0 或未超长原样返回。
func TruncateRunesWithSuffix(s string, max int, suffix string) string {
	if max <= 0 {
		return s
	}
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max]) + suffix
}

// TruncateRunesTail 超长时保留末尾最多 max 个 rune，前面补 prefix。
// 用于只追加、越新越有用的文本（如每日记忆），与开头优先的 TruncateRunes 区分开。
func TruncateRunesTail(s string, max int, prefix string) string {
	if max <= 0 {
		return s
	}
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return prefix + string(r[len(r)-max:])
}
