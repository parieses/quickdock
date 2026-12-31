package platform

import (
	"os"
	"path/filepath"

	"quickdock/internal/logger"
)

// AI 数据目录布局：<数据目录>/ai/<子目录>
//
// 为什么收成一层：这些目录原本是各功能在不同时间各自开在数据目录根上的
// （ai_checkpoints / ai_jobs / ai_memory / ai_tasks / ai_tool_results / ai-images），
// 命名还混用下划线与连字符，再加上 skills/ 与 skills.json 也平铺在根上，
// 用户打开数据目录看到的是一堆分不清归属的碎片。
//
// 现在的约定：**AI 的东西一律在 ai/ 下**，子目录小写 kebab（多词用连字符）。
// 新增 AI 子目录请在这里加一个函数，别在业务包里再拼一次路径——
// 拼两处就会出现「迁移脚本搬了 A、业务还往 B 写」的分裂。
//
// 全部每次现算、不缓存：数据目录可以在设置里迁移（SetDataDir），
// 缓存下来会在迁移完成后继续往旧目录写。

// aiRootName ai/ 这一层的目录名（迁移时旧→新的落点）。
const aiRootName = "ai"

// aiRoot <数据目录>/ai
func aiRoot() string { return filepath.Join(DefaultDataDir(), aiRootName) }

// aiSub <数据目录>/ai/<sub>
func aiSub(sub string) string { return filepath.Join(aiRoot(), sub) }

// 各子目录。名字即磁盘上的最终形态，改动会牵动 DB 里已存的路径（见 db.RewriteAIPaths）。
func AICheckpointDir() string { return aiSub("checkpoints") }  // AI 编辑回滚点
func AIJobDir() string        { return aiSub("jobs") }         // 后台命令日志
func AIMemoryDir() string     { return aiSub("memory") }       // 跨任务的助手长期记忆
func AITaskDir() string       { return aiSub("tasks") }        // 无目录任务的专属工作目录
func AIToolResultDir() string { return aiSub("tool-results") } // 超长工具结果外置
func AIImageDir() string      { return aiSub("images") }       // 会话图片 + AI 截图
func AISkillsDir() string     { return aiSub("skills") }       // 技能本体（一个技能一个目录）

// AISkillManifestPath 技能启用清单。
func AISkillManifestPath() string { return aiSub("skills.json") }

// AILanConfigPath 局域网手机访问配置（开关 / 密码哈希 / 会话盐）。
func AILanConfigPath() string { return aiSub("lan.json") }

// AIImageRelDir 图片目录「相对数据目录」的写法。
// DB 的 ai_messages.images 存的是相对路径，落库与校验必须用同一个值。
func AIImageRelDir() string { return filepath.Join(aiRootName, "images") }

// legacyAIDirs 旧布局（平铺在数据目录根上）→ 新位置。
// 顺序无关；每一项都是「目录 → 目录」，skills.json 是文件单独处理。
var legacyAIDirs = []struct{ old, new string }{
	{"ai_checkpoints", "checkpoints"},
	{"ai_jobs", "jobs"},
	{"ai_memory", "memory"},
	{"ai_tasks", "tasks"},
	{"ai_tool_results", "tool-results"},
	{"ai-images", "images"},
	{"skills", "skills"},
}

// MigrateAILayout 把旧版平铺在数据目录根上的 AI 目录搬进 ai/。
//
// 一次性动作，但写成幂等的：没有旧目录就什么都不做，所以每次启动跑一遍也无副作用。
// 新位置已经存在时**逐条目合并**而不是整体跳过：真实踩过——程序在迁移前先按新路径
// 建好了 ai/skills（只有随包分发的内置技能），如果直接跳过，用户自己装的技能就
// 永远留在旧目录里、界面上只剩内置那两个。合并规则是「同名绝不覆盖」，
// 新位置已有的条目优先（它们才可能是当前版本正在用的）。
//
// 必须在 DB 打开之前调用：搬完再由 db.RewriteAIPaths 改写库里存的路径，
// 反过来的话中间有窗口期，界面会读到「路径存在、文件已搬走」的记录。
func MigrateAILayout() { migrateAILayoutIn(DefaultDataDir()) }

// migrateAILayoutIn 是 MigrateAILayout 的实现，数据目录由调用方给出（测试用临时目录）。
func migrateAILayoutIn(dataDir string) {
	root := filepath.Join(dataDir, aiRootName)
	moved := 0
	for _, it := range legacyAIDirs {
		oldPath := filepath.Join(dataDir, it.old)
		newPath := filepath.Join(root, it.new)
		if !pathExists(oldPath) {
			continue
		}
		if err := os.MkdirAll(root, 0o755); err != nil {
			logger.W("[platform][ai] 创建 %s 失败: %v", root, err)
			return
		}
		if pathExists(newPath) {
			moved += mergeDirInto(oldPath, newPath)
			continue
		}
		if err := os.Rename(oldPath, newPath); err != nil {
			// 跨卷（数据目录被软链到别的盘）时会失败：退化成逐文件复制，不阻断启动。
			if cerr := copyDirTree(oldPath, newPath); cerr != nil {
				logger.W("[platform][ai] 搬迁 %s → %s 失败: %v（复制回退也失败: %v）", oldPath, newPath, err, cerr)
				continue
			}
			logger.I("[platform][ai] 已复制 %s → %s（源目录保留，确认无误后可手动删）", oldPath, newPath)
			moved++
			continue
		}
		logger.I("[platform][ai] 已搬迁 %s → %s", oldPath, newPath)
		moved++
	}
	// 技能清单是文件，单独搬：它记录「哪些技能默认启用」，丢了等于用户的开关全复位。
	oldManifest := filepath.Join(dataDir, "skills.json")
	newManifest := filepath.Join(root, "skills.json")
	if pathExists(oldManifest) && !pathExists(newManifest) {
		if err := os.MkdirAll(root, 0o755); err == nil {
			if err := os.Rename(oldManifest, newManifest); err != nil {
				if data, rerr := os.ReadFile(oldManifest); rerr == nil {
					if werr := os.WriteFile(newManifest, data, 0o644); werr == nil {
						logger.I("[platform][ai] 已复制 skills.json → %s", newManifest)
						moved++
					} else {
						logger.W("[platform][ai] 写入 %s 失败: %v", newManifest, werr)
					}
				}
			} else {
				logger.I("[platform][ai] 已搬迁 skills.json → %s", newManifest)
				moved++
			}
		}
	}
	if moved > 0 {
		logger.I("[platform][ai] AI 目录布局升级完成，共搬动 %d 项", moved)
	}
}

func pathExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

// mergeDirInto 把 oldDir 下的条目逐个搬进 newDir，同名的一律保留 newDir 原有版本
// （那是当前版本正在用的），返回搬动的条目数。
//
// 全部搬完后 oldDir 空了就删掉——留个空壳会让每次启动都再扫一遍。
// 还有同名冲突没搬走时保留原目录，不强行删除（里面的东西用户可能还要）。
func mergeDirInto(oldDir, newDir string) int {
	entries, err := os.ReadDir(oldDir)
	if err != nil {
		logger.W("[platform][ai] 读取旧目录 %s 失败: %v", oldDir, err)
		return 0
	}
	moved := 0
	for _, e := range entries {
		src := filepath.Join(oldDir, e.Name())
		dst := filepath.Join(newDir, e.Name())
		if pathExists(dst) {
			// 同名冲突：内容一致说明旧副本就是同一份东西（内置技能会被重新释放到
			// 新位置），直接进回收站把旧目录清干净；内容不同则保留旧副本不动，
			// 让用户自己判断——迁移脚本不该替用户选版本。
			if sameTree(src, dst) {
				if err := MoveToTrash(src); err != nil {
					logger.W("[platform][ai] 旧副本 %s 与新版一致但移入回收站失败: %v", src, err)
				} else {
					logger.I("[platform][ai] 旧副本 %s 与新版一致，已移入回收站", e.Name())
				}
				continue
			}
			logger.W("[platform][ai] %s 新旧两份内容不同，保留新位置版本，旧副本 %s 未动", e.Name(), src)
			continue
		}
		if err := os.Rename(src, dst); err != nil {
			if cerr := copyDirTree(src, dst); cerr != nil {
				logger.W("[platform][ai] 合并 %s → %s 失败: %v（复制回退也失败: %v）", src, dst, err, cerr)
				continue
			}
		}
		moved++
	}
	if moved > 0 {
		logger.I("[platform][ai] 已把 %s 的 %d 个条目并入 %s", oldDir, moved, newDir)
	}
	if left, lerr := os.ReadDir(oldDir); lerr == nil && len(left) == 0 {
		if rerr := os.Remove(oldDir); rerr == nil {
			logger.I("[platform][ai] 旧目录 %s 已清空并删除", oldDir)
		}
	}
	return moved
}

// sameTree 判断两份内容是否一致（文件比字节，目录递归比）。
//
// 只服务迁移里的「同名冲突」判定：一致才敢把旧副本送进回收站。
// 遇到读不了的文件一律当「不同」——宁可留着旧副本，也不能因为读失败就删。
func sameTree(a, b string) bool {
	ia, err := os.Lstat(a)
	if err != nil {
		return false
	}
	ib, err := os.Lstat(b)
	if err != nil {
		return false
	}
	if ia.IsDir() != ib.IsDir() {
		return false
	}
	if !ia.IsDir() {
		return sameFileBytes(a, b, ia.Size())
	}
	ea, err := os.ReadDir(a)
	if err != nil {
		return false
	}
	eb, err := os.ReadDir(b)
	if err != nil {
		return false
	}
	if len(ea) != len(eb) {
		return false
	}
	for _, e := range ea {
		if !sameTree(filepath.Join(a, e.Name()), filepath.Join(b, e.Name())) {
			return false
		}
	}
	return true
}

func sameFileBytes(a, b string, size int64) bool {
	ib, err := os.Stat(b)
	if err != nil || ib.Size() != size {
		return false
	}
	da, err := os.ReadFile(a)
	if err != nil {
		return false
	}
	db, err := os.ReadFile(b)
	if err != nil {
		return false
	}
	return string(da) == string(db)
}

// copyDirTree 逐文件复制（rename 跨卷失败时的回退）。只处理文件与普通目录，
// 符号链接按文件复制内容——这些目录里不该有链接，出现了也只是复制一份副本。
func copyDirTree(src, dst string) error {
	if err := os.MkdirAll(dst, 0o755); err != nil {
		return err
	}
	entries, err := os.ReadDir(src)
	if err != nil {
		return err
	}
	for _, e := range entries {
		s := filepath.Join(src, e.Name())
		d := filepath.Join(dst, e.Name())
		if e.IsDir() {
			if err := copyDirTree(s, d); err != nil {
				return err
			}
			continue
		}
		data, err := os.ReadFile(s)
		if err != nil {
			return err
		}
		info, ierr := e.Info()
		mode := os.FileMode(0o644)
		if ierr == nil {
			mode = info.Mode().Perm()
		}
		if err := os.WriteFile(d, data, mode); err != nil {
			return err
		}
	}
	return nil
}
