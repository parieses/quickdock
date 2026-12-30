package platform

import "path/filepath"

// 笔记数据目录布局：<数据目录>/notes/images/<sha256>.<ext>
// 与 AI（aidir.go）/ 邮件（maildir.go）同惯例：业务包一律从这里取路径，
// 不自己拼，避免数据目录迁移后读写分裂。每次现算、不缓存。

// NoteRoot <数据目录>/notes
func NoteRoot() string { return filepath.Join(DefaultDataDir(), "notes") }

// NoteImageDir 笔记内嵌图片落盘目录（按 sha256 去重）。
func NoteImageDir() string { return filepath.Join(NoteRoot(), "images") }

// NoteImagePath 单张图片的落盘路径。name 必须经严格校验，禁止接受任意用户输入。
func NoteImagePath(name string) string { return filepath.Join(NoteImageDir(), name) }
