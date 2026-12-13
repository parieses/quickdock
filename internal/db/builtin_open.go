package db

import (
	"strings"
)

// 内置打开器：「用 QuickDock 自己的编辑器打开」这条链路。
//
// 为什么要有注入而不是直接调 services/editor：db 是叶子包（被 services 反向依赖），
// 让它 import services 会立刻成环。与 SetPathEnvResolver 同一套解耦方式。
//
// 工具表里的表达方式是 Path = "qd://editor"，Args 仍写 "{{path}}"：这样「打开方式」
// 面板、设为默认、按条目类型批量改默认这些既有能力全部照常工作，不需要为内置编辑器
// 另开一条入口。

// BuiltinOpener 由宿主注入：scheme 目前只有 "qd"，value 是条目值（绝对路径或 URL），
// cwd 是条目绑定的工作目录（可为空）。
type BuiltinOpener func(scheme, value, cwd string) error

var builtinOpener BuiltinOpener

// SetBuiltinOpener 注入内置打开器，应用启动时调用一次。
func SetBuiltinOpener(fn BuiltinOpener) { builtinOpener = fn }

// builtinScheme 判断某个工具 Path 是否是内置 scheme，返回 scheme 名（qd://editor → "qd"）。
//
// 只认 qd:// 前缀：其它带 scheme 的路径（ms-settings: 之类）仍走系统默认打开，
// 由 validateOpenTarget 的黑名单管。
func builtinScheme(path string) (string, bool) {
	p := strings.TrimSpace(path)
	if len(p) < 5 || !strings.EqualFold(p[:5], "qd://") {
		return "", false
	}
	if strings.TrimSpace(p[5:]) == "" {
		return "", false
	}
	return "qd", true
}
