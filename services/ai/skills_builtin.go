package ai

// 系统内置技能随二进制一起分发：启动后第一次扫描技能目录时补进数据目录。
// 用户改了它也会被保留（只在缺文件时写），删掉后下次扫描会重新补一份——
// 「系统默认有一个 skill_creator」这件事不依赖用户手工拷贝文件。

import (
	"embed"
	"io/fs"
	"os"
	"path/filepath"
	"sync"

	"quickdock/internal/logger"
)

//go:embed builtin_skills
var builtinSkillsFS embed.FS

// skillInstallMu 串行化「扫描/安装/新建/删除」四类对 skills 目录的写与列举。
var skillInstallMu sync.Mutex

// builtinSkillNames 内置技能的目录名集合（embed 里的第一层目录）。
// 用它标记界面上的内置项，并在删除时拒绝：内置技能删了下次扫描会自动补回，
// 让用户以为删掉了却马上复活，比不让删更糟。
func builtinSkillNames() map[string]bool {
	out := map[string]bool{}
	entries, err := builtinSkillsFS.ReadDir("builtin_skills")
	if err != nil {
		logger.W("[skills] 读内置技能清单失败: %v", err)
		return out
	}
	for _, e := range entries {
		if e.IsDir() {
			out[e.Name()] = true
		}
	}
	return out
}

func ensureBuiltinSkills(root string) error {
	return fs.WalkDir(builtinSkillsFS, "builtin_skills", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		rel, err := filepath.Rel("builtin_skills", p)
		if err != nil {
			return err
		}
		dst := filepath.Join(root, filepath.FromSlash(rel))
		if _, err := os.Lstat(dst); err == nil {
			return nil // 用户改过的内置技能不再覆盖
		} else if !os.IsNotExist(err) {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return err
		}
		data, err := builtinSkillsFS.ReadFile(p)
		if err != nil {
			return err
		}
		return os.WriteFile(dst, data, 0o644)
	})
}
