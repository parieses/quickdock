package mcp

// 定时任务域工具：看任务、看执行历史、立即跑一次、建任务、改任务。
//
// create / update 开放全部 6 种 action（app/dir/url/command/http/ai），但两道闸
// 必须在：LevelWrite + 每次弹审批卡，且「本次会话都允许」按任务名/ID 记忆，
// 点了允许才落库。command/http 定时自动执行绕开了 system_command 的高危门，
// 因此审批卡是这类任务唯一的拦截点——授权粒度不能退回到按工具名。

import (
	"errors"
	"fmt"
	"strings"

	"quickdock/internal/db"
	mcpsrv "quickdock/internal/mcp"
)

func registerScheduleTools(s *MCPService, r *toolRegistrar) {
	str := mcpsrv.Str
	intp := mcpsrv.Int

	r.add(func(args map[string]any) (any, error) {
		res := s.App.ListScheduledTasks()
		if res.Code != 0 {
			return nil, errors.New(res.Msg)
		}
		tasks, _ := res.Data.([]db.ScheduledTask)
		out := make([]map[string]any, 0, len(tasks))
		for _, t := range tasks {
			row := map[string]any{
				"id":           t.ID,
				"name":         t.Name,
				"action":       t.Action,
				"target":       mcpsrv.TruncateRunes(t.Target, 200),
				"enabled":      t.Enabled,
				"scheduleKind": t.ScheduleKind,
				"nextRun":      t.NextRun,
				"lastRun":      t.LastRun,
				"lastStatus":   t.LastStatus,
				"lastResult":   mcpsrv.TruncateRunes(t.LastResult, 200),
			}
			// 调度参数按 kind 只给相关的那个：三个字段一起给，模型很容易把
			// 上一次保存残留的 intervalSec 当成当前频率。
			switch t.ScheduleKind {
			case "interval":
				row["intervalSec"] = t.IntervalSec
			case "daily", "weekly":
				row["timeOfDay"] = t.TimeOfDay
			case "monthly":
				row["timeOfDay"] = t.TimeOfDay
				row["dayOfMonth"] = t.DayOfMonth
			case "cron":
				row["cronExpr"] = t.CronExpr
			case "once":
				row["runAt"] = t.RunAt
			}
			if t.Weekdays != "" {
				row["weekdays"] = t.Weekdays
			}
			out = append(out, row)
		}
		return map[string]any{"count": len(out), "tasks": out}, nil
	}, mcpsrv.LevelRead, "schedule_list",
		"列出全部定时任务：动作（app/dir/url/command/http/ai/todo）、目标、是否启用、调度方式、下次与上次执行时间、上次结果。查「我的备份/巡检任务在跑吗」先看这里，再看 schedule_runs 有没有失败记录。action=ai 会到点跑一段提示词并产出一条 AI 会话，结果串里的「会话 <id>」可回看；action=todo 是待办的重复规则自动生成的任务，不是用户手动建的。schedule_runs 的 skipped 表示关机错过或不在有效期内，不是执行失败",
		nil, nil)

	r.add(func(args map[string]any) (any, error) {
		limit := mcpsrv.ArgInt(args, "limit", 20)
		if limit <= 0 {
			limit = 20
		}
		if limit > 100 {
			limit = 100
		}
		taskID := strings.TrimSpace(mcpsrv.Arg(args, "taskId"))
		var (
			runs []db.ScheduleRun
			err  error
		)
		if taskID != "" {
			runs, err = s.App.DB.ListScheduleRuns(taskID, limit)
		} else {
			runs, err = s.App.DB.ListAllScheduleRuns(limit)
		}
		if err != nil {
			return nil, err
		}
		out := make([]map[string]any, 0, len(runs))
		for _, run := range runs {
			out = append(out, map[string]any{
				"taskId":     run.TaskID,
				"taskName":   run.TaskName,
				"runAt":      run.RunAt,
				"status":     run.Status,
				"result":     mcpsrv.TruncateRunes(run.Result, 300),
				"durationMs": run.DurationMs,
			})
		}
		return map[string]any{"count": len(out), "runs": out}, nil
	}, mcpsrv.LevelRead, "schedule_runs",
		"查看定时任务的执行历史（时间倒序）：哪个任务、什么时候跑的、成功还是失败、结果摘要、耗时。省略 taskId 时返回全部任务的最近记录——回答「昨晚有没有任务失败」用它一次就够，不必逐任务去查",
		nil,
		map[string]any{
			"taskId": str("可选。只看某个任务，来自 schedule_list 的 id"),
			"limit":  intp("返回条数，默认 20，最多 100"),
		})

	r.add(func(args map[string]any) (any, error) {
		id := strings.TrimSpace(mcpsrv.Arg(args, "taskId"))
		if id == "" {
			return nil, errors.New("缺少参数 taskId（用 schedule_list 获取）")
		}
		res := s.App.RunScheduledTaskNow(id)
		if res.Code != 0 {
			// 执行失败时也要让模型拿到「跑过了但失败了」这件事，
			// 而不是笼统的调用错误——它得知道自己该不该重试、要不要通知用户。
			return nil, fmt.Errorf("任务已执行但失败：%s", res.Msg)
		}
		return unwrap(res)
	}, mcpsrv.LevelWrite, "schedule_run_now",
		"立即执行一次已有的定时任务（等价于在定时任务页点「立即运行」）。不影响下次排期、不改启用状态。只能触发已有的任务——新建要用 schedule_create。命令类任务会等到结束或超时才返回，可能较慢。action=ai 的任务不等待：返回的是「已在后台开始」，不是执行结果——过一会儿用 schedule_runs 看这一轮的 status/result 和对应会话，别把它当成已经跑完了",
		[]string{"taskId"},
		map[string]any{"taskId": str("任务 ID，来自 schedule_list 的 id")})

	commonFields := map[string]any{
		"taskId":       str("任务 ID，来自 schedule_list 的 id"),
		"name":         str("任务名，简短可辨认，如「系统占用巡检」"),
		"action":       str("动作类型：app=打开软件/文件 / dir=打开目录 / url=打开网页 / command=执行命令 / http=HTTP 请求 / ai=跑 AI 提示词（默认 ai）"),
		"target":       str("非 ai 动作的执行目标：app/dir 为路径，url 为网址，command 为命令，http 为请求地址"),
		"prompt":       str("action=ai 时的提示词（写清要做什么、产出什么；与 target 二选一，同时传以 target 为准）"),
		"scheduleKind": str("调度方式：interval=固定间隔 / daily=每天 / weekly=每周 / monthly=每月 / cron=cron 表达式 / once=一次性"),
		"intervalSec":  intp("interval 专用：间隔秒数，最小 5。半小时=1800，一小时=3600"),
		"timeOfDay":    str("daily/weekly/monthly 专用：执行时刻，HH:MM 或 HH:MM:SS"),
		"weekdays":     str("weekly 可选：周几执行，CSV，0=周日..6=周六，如「1,3,5」"),
		"dayOfMonth":   intp("monthly 可选：每月几号，1-31，-1=最后一天"),
		"cronExpr":     str("cron 专用：标准 5 段 cron 表达式（分 时 日 月 周）"),
		"runAt":        str("once 专用：执行时间，YYYY-MM-DD HH:MM:SS"),
		"enabled":      mcpsrv.Bool("可省。是否启用，默认启用"),
		"notify":       mcpsrv.Bool("可省。执行完是否发通知（含机器人渠道），默认不发"),
		"retryCount":   intp("可省。失败重试次数 0-3，默认 0"),
		"aiMode":       str("action=ai 专用：agent=可调工具（默认）｜chat=纯问答不挂工具"),
		"workingDir":   str("app/command 可选：工作目录"),
		"httpMethod":   str("http 可选：请求方法，默认 GET"),
		"httpHeaders":  str("http 可选：请求头，每行 Key: Value"),
		"httpBody":     str("http 可选：请求体"),
	}
	createFields := make(map[string]any, len(commonFields))
	for k, v := range commonFields {
		createFields[k] = v
	}
	delete(createFields, "enabled")
	delete(createFields, "taskId")

	r.add(func(args map[string]any) (any, error) {
		// 默认 ai 保持既有调用兼容；非 ai 动作由 action + target 指定。
		t := db.ScheduledTask{Action: "ai", Enabled: true, AIMode: "agent", AIScope: "new"}
		if err := applyScheduleFields(args, &t); err != nil {
			return nil, err
		}
		if t.Name == "" {
			return nil, errors.New("缺少参数 name（任务名，一句人话，如「系统占用巡检」）")
		}
		if t.Target == "" {
			return nil, errors.New("缺少执行目标：action=ai 传 prompt，其余动作传 target")
		}
		if t.ScheduleKind == "" {
			return nil, errors.New("缺少参数 scheduleKind（interval/daily/weekly/monthly/cron/once）")
		}
		if t.Action == "ai" {
			if t.AIMode == "" {
				t.AIMode = "agent"
			}
			if t.AIMode != "agent" && t.AIMode != "chat" {
				return nil, errors.New("aiMode 只能是 agent（可调工具）或 chat（纯问答）")
			}
		}
		// 复用页面那条创建链路：校验、算 next_run、建专属会话空间、唤醒调度器
		// 全在里面，这里不复制任何一条规则——两套校验迟早会漂移。
		res := s.App.CreateScheduledTask(t)
		if res.Code != 0 {
			return nil, errors.New(res.Msg)
		}
		created, _ := res.Data.(*db.ScheduledTask)
		if created == nil {
			return unwrap(res)
		}
		return scheduleTaskBrief(created), nil
	}, mcpsrv.LevelWrite, "schedule_create",
		"新建一个定时任务，支持全部 6 种动作：ai（跑提示词出会话）、app/dir（打开程序/目录）、url（打开网页）、command（执行命令）、http（发 HTTP 请求）。适用「以后每半小时/每天早上帮我看一次 xx」这类周期性诉求；用户没说频率时先问，不要替他拍。调度参数按 scheduleKind 只传相关的：interval 传 intervalSec（秒，≥5），daily/weekly/monthly 传 timeOfDay（HH:MM 或 HH:MM:SS），weekly 可加 weekdays（CSV，0=周日..6=周六），monthly 可加 dayOfMonth（1-31，-1=最后一天），cron 传 cronExpr（5 段），once 传 runAt（YYYY-MM-DD HH:MM:SS）。command/http 会按排期自动执行、绕过 system_command 高危门，创建必须弹审批卡由用户确认，用户允许才生效",
		[]string{"name", "scheduleKind"},
		createFields,
		// 「本次会话都允许」按**任务名**记忆，不按工具名。
		//
		// 按工具名记的后果是可预料的：用户批准了一次「系统占用巡检」，之后任意任务
		// （包括每天关机、定时发通知）都能在无人过问的情况下被建出来。用户当初同意的
		// 是这一个任务，不是「以后随便建」。
		withGrantKey(func(args map[string]any) (string, bool) {
			name := strings.TrimSpace(mcpsrv.Arg(args, "name"))
			if name == "" {
				// 拿不到任务名就只给单次授权：记不住比记错安全。
				return "", false
			}
			return "schedule_create:" + name, true
		}))

	r.add(func(args map[string]any) (any, error) {
		id := strings.TrimSpace(mcpsrv.Arg(args, "taskId"))
		if id == "" {
			return nil, errors.New("缺少参数 taskId（用 schedule_list 获取）")
		}
		prev, err := s.App.DB.GetScheduledTask(id)
		if err != nil {
			return nil, fmt.Errorf("定时任务不存在：%s", id)
		}
		t := *prev
		oldAction, oldTarget := t.Action, t.Target
		if err := applyScheduleFields(args, &t); err != nil {
			return nil, err
		}
		// 改动作却不给新目标时，旧提示词/旧路径会被当成命令或 URL 执行——必须挡住。
		if t.Action != oldAction && t.Target == oldTarget {
			return nil, errors.New("修改 action 时必须同时提供新的 target（ai 任务用 prompt）")
		}
		if t.Action == "ai" {
			if t.AIMode == "" {
				t.AIMode = "agent"
			}
			if t.AIMode != "agent" && t.AIMode != "chat" {
				return nil, errors.New("aiMode 只能是 agent（可调工具）或 chat（纯问答）")
			}
		}
		// 复用页面那条更新链路：校验、按规则重算 next_run、同步闹钟空间名、唤醒调度器。
		res := s.App.UpdateScheduledTask(t)
		if res.Code != 0 {
			return nil, errors.New(res.Msg)
		}
		updated, err := s.App.DB.GetScheduledTask(id)
		if err != nil {
			return unwrap(res)
		}
		return scheduleTaskBrief(updated), nil
	}, mcpsrv.LevelWrite, "schedule_update",
		"修改已有定时任务：只传要改的字段，未传的保留原值。可改名称、动作（app/dir/url/command/http/ai）、目标、调度方式与参数、启用状态、通知等；改 action 时必须同时给新的 target（ai 用 prompt）。改调度规则会重算下次运行时间；改名会同步侧栏闹钟空间名。命令/HTTP 类改动会弹审批卡，用户允许才生效",
		[]string{"taskId"},
		commonFields,
		// 按任务 ID + 名称记忆：ID 唯一，改名后重新审批；审批卡上显示任务名。
		withGrantKey(func(args map[string]any) (string, bool) {
			id := strings.TrimSpace(mcpsrv.Arg(args, "taskId"))
			if id == "" {
				return "", false
			}
			name := strings.TrimSpace(mcpsrv.Arg(args, "name"))
			if name == "" && s.App != nil && s.App.DB != nil {
				if prev, err := s.App.DB.GetScheduledTask(id); err == nil && prev != nil {
					name = prev.Name
				}
			}
			return "schedule_update:" + id + ":" + name, true
		}))
}

var scheduleActions = map[string]bool{
	"app": true, "dir": true, "url": true, "command": true, "http": true, "ai": true,
}

// applyScheduleFields 只覆盖 args 里显式出现的字段：
// create 从默认值起填，update 从库里旧值起改，共用一份映射避免两处规则漂移。
func applyScheduleFields(args map[string]any, t *db.ScheduledTask) error {
	if _, ok := args["name"]; ok {
		t.Name = strings.TrimSpace(mcpsrv.Arg(args, "name"))
	}
	if _, ok := args["action"]; ok {
		a := strings.TrimSpace(mcpsrv.Arg(args, "action"))
		if !scheduleActions[a] {
			return fmt.Errorf("未知的动作类型 %q（支持 app/dir/url/command/http/ai）", a)
		}
		t.Action = a
	}
	if _, ok := args["prompt"]; ok {
		t.Target = strings.TrimSpace(mcpsrv.Arg(args, "prompt"))
	}
	if _, ok := args["target"]; ok {
		t.Target = strings.TrimSpace(mcpsrv.Arg(args, "target"))
	}
	if _, ok := args["scheduleKind"]; ok {
		t.ScheduleKind = strings.TrimSpace(mcpsrv.Arg(args, "scheduleKind"))
	}
	if _, ok := args["intervalSec"]; ok {
		t.IntervalSec = mcpsrv.ArgInt(args, "intervalSec", 0)
	}
	if _, ok := args["timeOfDay"]; ok {
		t.TimeOfDay = strings.TrimSpace(mcpsrv.Arg(args, "timeOfDay"))
	}
	if _, ok := args["weekdays"]; ok {
		t.Weekdays = strings.TrimSpace(mcpsrv.Arg(args, "weekdays"))
	}
	if _, ok := args["dayOfMonth"]; ok {
		t.DayOfMonth = mcpsrv.ArgInt(args, "dayOfMonth", 0)
	}
	if _, ok := args["cronExpr"]; ok {
		t.CronExpr = strings.TrimSpace(mcpsrv.Arg(args, "cronExpr"))
	}
	if _, ok := args["runAt"]; ok {
		t.RunAt = strings.TrimSpace(mcpsrv.Arg(args, "runAt"))
	}
	if _, ok := args["enabled"]; ok {
		t.Enabled = mcpsrv.ArgBool(args, "enabled")
	}
	if _, ok := args["notify"]; ok {
		t.Notify = mcpsrv.ArgBool(args, "notify")
	}
	if _, ok := args["retryCount"]; ok {
		t.RetryCount = mcpsrv.ArgInt(args, "retryCount", 0)
	}
	if _, ok := args["aiMode"]; ok {
		t.AIMode = strings.TrimSpace(mcpsrv.Arg(args, "aiMode"))
	}
	if _, ok := args["workingDir"]; ok {
		t.WorkingDir = strings.TrimSpace(mcpsrv.Arg(args, "workingDir"))
	}
	if _, ok := args["httpMethod"]; ok {
		t.HTTPMethod = strings.TrimSpace(mcpsrv.Arg(args, "httpMethod"))
	}
	if _, ok := args["httpHeaders"]; ok {
		t.HTTPHeaders = strings.TrimSpace(mcpsrv.Arg(args, "httpHeaders"))
	}
	if _, ok := args["httpBody"]; ok {
		t.HTTPBody = strings.TrimSpace(mcpsrv.Arg(args, "httpBody"))
	}
	return nil
}

func scheduleTaskBrief(t *db.ScheduledTask) map[string]any {
	return map[string]any{
		"id":           t.ID,
		"name":         t.Name,
		"action":       t.Action,
		"target":       mcpsrv.TruncateRunes(t.Target, 200),
		"scheduleKind": t.ScheduleKind,
		"enabled":      t.Enabled,
		"nextRun":      t.NextRun,
	}
}
