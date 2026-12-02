package db

import (
	"path/filepath"
)

// AI 数据目录布局升级：改库里存着的路径。
//
// 旧版本把这些目录直接开在数据目录根上（ai_checkpoints / ai_jobs / ai_memory /
// ai_tasks / ai_tool_results / ai-images），再加上 skills/ 与 skills.json 也平铺着。
// platform.MigrateAILayout 负责把目录搬进 ai/，这里负责把库里记着的路径一起改掉。
//
// 两件事必须都做：只搬文件不改库，界面就会读到「路径存在、文件已搬走」的记录——
// 历史消息里的图片全裂、旧后台任务的日志读不到、无目录任务的 cwd 从「临时目录」
// 变成「项目目录」（记忆会写到那个旧目录里的 .quickdock 下）。
//
// 幂等：REPLACE 只匹配旧前缀，第二遍不会再命中，可以每次启动都跑。
// 判定命中一律用 instr（字面包含）而不是 LIKE：路径里的 `_`（ai_jobs / ai_tasks）
// 在 LIKE 里是单字符通配符，会把已经改好的 `ai\jobs` 也判成命中。

// aiPathRewrite 一条「旧片段 → 新片段」的替换规则。
type aiPathRewrite struct {
	table string
	col   string
	old   string
	new   string
}

// RewriteAIPaths 把旧布局的 AI 路径改写成 ai/ 下的新位置，返回改动的行数合计。
//
// 覆盖四个存了路径的地方：
//   - ai_messages.images    会话图片的相对路径（ai-images/xxx.png）
//   - ai_jobs.log_path      后台任务日志的绝对路径
//   - ai_conversations.cwd  无目录任务的专属目录（绝对路径）
//   - agent_runs/agent_nodes.cwd  派活链路继承下来的同一批目录
//
// 另外 ai_checkpoints.files 是个 JSON，里面记着「被改文件的原路径」，
// 如果 AI 改的正是自己任务目录里的文件，也要一起迁。
func (d *Database) RewriteAIPaths(dataDir string) (int64, error) {
	sep := string(filepath.Separator)
	// 相对路径在库里是 filepath.Join 出来的（Windows 下是反斜杠），
	// 但历史数据可能被手工修过或用正斜杠写过，两种都换一遍——
	// 每种写法要换成自己的分隔符，别拿反斜杠版本去替换正斜杠路径。
	imgOld, imgNew := "ai-images", filepath.Join("ai", "images")
	// 绝对路径：数据目录 + 新布局下的相对位置。注意新位置必须带 ai/ 这一层，
	// 只替换子目录名会把路径改到数据目录根上去（`<data>/jobs` 这种不存在的地方）。
	abs := func(rel ...string) string { return filepath.Join(append([]string{dataDir}, rel...)...) }
	taskOld, taskNew := abs("ai_tasks"), abs("ai", "tasks")
	rules := []aiPathRewrite{
		{"ai_messages", "images", imgOld + sep, imgNew + sep},
		{"ai_messages", "images", imgOld + "/", "ai/images/"},
		{"ai_jobs", "log_path", abs("ai_jobs"), abs("ai", "jobs")},
		// 任务专属目录：会话本体、派活链路（run/node 各自存了一份 cwd）、
		// 以及回滚点里「被改文件的原路径」（AI 可能改的就是自己任务目录里的文件）。
		{"ai_conversations", "cwd", taskOld, taskNew},
		{"agent_runs", "cwd", taskOld, taskNew},
		{"agent_nodes", "cwd", taskOld, taskNew},
		{"ai_checkpoints", "files", taskOld, taskNew},
	}

	var total int64
	for _, r := range rules {
		// 用 instr 而不是 LIKE：路径里的 `_`（ai_jobs / ai_tasks）在 LIKE 里是
		// 单字符通配符，会把已经改好的 `ai\jobs` 也判成命中——值不会被改坏，
		// 但每次启动都"命中"一遍，计数与幂等性就全乱了。instr 是字面包含。
		res, err := d.conn.Exec(
			`UPDATE `+r.table+` SET `+r.col+` = REPLACE(`+r.col+`, ?, ?) WHERE instr(`+r.col+`, ?) > 0`,
			r.old, r.new, r.old,
		)
		if err != nil {
			return total, err
		}
		if n, aerr := res.RowsAffected(); aerr == nil {
			total += n
		}
	}
	return total, nil
}
