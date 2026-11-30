package ai

// 技能删除：整个技能目录移入回收站，并同步清掉 skills.json 的默认启用项。
// 技能是用户能随手拷进来的目录，自然也得能删；但不能 os.RemoveAll——
// 删错了要有回头路（项目硬约束：删文件一律走 platform.MoveToTrash）。

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"quickdock/internal/logger"
	"quickdock/internal/platform"
	"quickdock/services"
)

// deleteSkillDir 删除 root/<目录名>。trash 注入便于测试用 os.RemoveAll 替代系统回收站。
// 目标必须是一级子目录，按目录名或 front-matter 的 name 命中；内置技能拒绝删除。
func deleteSkillDir(root, manifest, rawName string, trash func(string) error) (string, error) {
	name, err := validSkillName(rawName)
	if err != nil {
		return "", err
	}
	root, err = filepath.Abs(root)
	if err != nil {
		return "", err
	}

	skillInstallMu.Lock()
	defer skillInstallMu.Unlock()

	entries, err := os.ReadDir(root)
	if err != nil {
		return "", fmt.Errorf("读取技能目录失败: %w", err)
	}
	var target, dirName string
	for _, e := range entries {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		dir := filepath.Join(root, e.Name())
		match := e.Name() == name
		if !match {
			if data, rerr := os.ReadFile(filepath.Join(dir, skillFileName)); rerr == nil {
				skName, _, _ := parseSkillMeta(string(data), e.Name())
				match = skName == name
			}
		}
		if match {
			target, dirName = dir, e.Name()
			break
		}
	}
	if target == "" {
		return "", fmt.Errorf("技能 %s 不存在", name)
	}
	if builtinSkillNames()[dirName] {
		return "", fmt.Errorf("内置技能不能删除（删掉后下次扫描会自动补回）")
	}
	if err := trash(target); err != nil {
		return "", fmt.Errorf("删除技能失败: %w", err)
	}

	// 清单写失败只记日志：技能已经进回收站，这时再报失败会让界面以为没删掉。
	// 残留的名字在下一次启用开关时被归一，不会造成实际影响。
	enabled := readSkillManifestAt(manifest)
	delete(enabled, dirName)
	delete(enabled, name)
	if err := writeSkillManifestAt(manifest, enabled); err != nil {
		logger.W("[skills] 删除后清理启用清单失败: %v", err)
	}
	return dirName, nil
}

// AIDeleteSkill 把技能目录移入回收站，返回刷新后的完整清单（bound）。
func (a *AIService) AIDeleteSkill(name string) *services.ApiResult {
	if _, err := deleteSkillDir(skillsRoot(), skillManifestPath(), name, platform.MoveToTrash); err != nil {
		return services.Fail(err)
	}
	return services.Ok(skillsPayload())
}
