package services

// 彻底删除 AI 任务前，先清掉它在磁盘上的产物。
//
// 任务目录、隔离工作区、外置工具结果、回滚点快照都不在 DB 里，删行带不走；
// 而它们怎么布局只有 services/ai 知道。宿主这边只负责「什么时候该清」，
// 具体怎么清走注入的 PurgeAIConversationFn（与 PurgeAICheckpointsFn 同一模式）。
//
// 三个调用点：回收站单条彻底删除、清空回收站、墓碑过期自动清理。软删除不在
// 其中——进回收站的任务还允许恢复，那一刻把产物删了，恢复出来就是残的。
//
// 刻意写成包级函数而不是 AppService 的方法：方法会被 Wails 扫成前端可调接口，
// 而这只是宿主内部的维护动作（也没有返回值，不符合 ApiResult 约定）。

import (
	"strings"
	"time"

	"quickdock/internal/db"
	"quickdock/internal/logger"
)

// PurgeAITombstoneArtifacts 清掉一条回收站条目对应的 AI 产物。
//
// collection 不是 AI 类型时什么都不做，调用方可以无脑调。
func PurgeAITombstoneArtifacts(app *AppService, collection, id string) {
	if app == nil || app.DB == nil || app.PurgeAIConversationFn == nil {
		return
	}
	switch collection {
	case db.RecycleAITask:
		app.PurgeAIConversationFn(id)
	case db.RecycleAISpace:
		// 空间墓碑里带着它下面全部任务行：逐条清，否则删一个空间只释放库里那部分。
		p, err := app.DB.GetTombstonePayload(collection, id)
		if err != nil || p == nil {
			logger.W("QuickDock: 读取空间墓碑失败，跳过 AI 产物清理 id=%s: %v", id, err)
			return
		}
		for _, row := range p.Rows["ai_conversations"] {
			cid, _ := row["id"].(string)
			if strings.TrimSpace(cid) != "" {
				app.PurgeAIConversationFn(cid)
			}
		}
	}
}

// PurgeExpiredAITombstoneArtifacts 墓碑过期前先清 AI 产物（启动维护时调一次）。
//
// 为什么不塞进 db.PurgeExpiredTombstones：那一层只有一行批量 SQL，删完就不知道
// 被删的是哪些 id；它也不该知道平台目录。这里按同一口径（TombstoneMaxAgeDays）
// 先列出就要过期的 AI 墓碑、把产物清掉，随后那次批量删照旧执行。
func PurgeExpiredAITombstoneArtifacts(app *AppService, maxAgeDays int) {
	if app == nil || app.DB == nil || app.PurgeAIConversationFn == nil || maxAgeDays <= 0 {
		return
	}
	list, err := app.DB.ListTombstones()
	if err != nil {
		logger.W("QuickDock: 读取回收站列表失败，跳过 AI 产物清理: %v", err)
		return
	}
	cutoff := time.Now().AddDate(0, 0, -maxAgeDays)
	for _, t := range list {
		if t.Collection != db.RecycleAITask && t.Collection != db.RecycleAISpace {
			continue
		}
		at, perr := time.Parse(time.RFC3339, t.DeletedAt)
		if perr != nil || at.After(cutoff) {
			continue
		}
		PurgeAITombstoneArtifacts(app, t.Collection, t.ID)
	}
}
