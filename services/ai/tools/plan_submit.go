package aitools

// 任务级计划审批：一次批准，整份计划。
//
// 为什么要有它：默认档下每条写类命令都会停下来问。一个要改十个文件、跑五条命令
// 的任务，用户要点十几次——审批本意是让人安心，点成流水账之后就只剩烦，用户为
// 了少点几下会去开「完全访问」，那才是真正的风险（2026-12-09 用户反馈）。
//
// 机制：模型动手前先调 plan_submit 提交整份计划（要改的文件、要跑的完整命令），
// 宿主弹一张计划卡，用户一次性批准后：
//   - 计划内的文件修改与命令执行自动放行（命令按原文精确匹配，不做命令族归纳——
//     批准过一条 `npm test` 不等于放行这个会话里所有的 npm 命令）；
//   - 计划外的操作照旧逐个确认。「不再打断」只覆盖用户看过清单的那部分，
//     这是刻意保留的：模型经常中途改主意，计划卡批准的是「那份清单」，
//     不是「这个模型」。
// 拒绝时用户的补充说明会回给模型，让它调整方案重新提交。
//
// 安全边界（刻意不放开，与 fullAccess 同一条原则——见 ai_approval.go）：
//   - 计划放行只活在本次执行的 approvalGate 里，不跨会话、不落库；
//   - 工具层的硬拦截（高危命令规则）与 fsguard 写白名单照常生效：
//     它们是能力边界，不是确认步骤。

import (
	"context"
	"errors"
	"fmt"
	"strings"

	mcpsrv "quickdock/internal/mcp"
)

const (
	// planSubmitMaxItems 单类清单最多几条。同 planMaxItems 的取舍：这是计划不是需求文档。
	planSubmitMaxItems = 30
	// planSubmitItemMaxRune 单条上限。命令可以很长（管道、多参数），比清单条目宽。
	planSubmitItemMaxRune = 400
)

// PlanRequest 模型提交的一份执行计划。
type PlanRequest struct {
	// CallID 发起这次调用的模型 fn_call_id：前端靠它找到对应的工具卡
	// （审批事件的锚点机制与普通审批一致，见 useAiRuns 的 approval 分支）。
	CallID string `json:"-"`
	// Summary 一句话说明这份计划要干什么（显示在计划卡标题下方）。
	Summary string `json:"summary"`
	// Files 打算修改的文件路径（绝对或相对工作目录）。
	Files []string `json:"files"`
	// Commands 打算执行的完整命令（按原文逐条批准）。
	Commands []string `json:"commands"`
}

// PlanVerdict 宿主（approvalGate）给出的裁定。
type PlanVerdict struct {
	Allowed bool
	// Note 拒绝时用户的补充说明（可能为空），原样回给模型。
	Note string
}

// PlanApprovalFn 宿主挂到 ctx 上的计划审批回调（services/ai 接 approvalGate）。
type PlanApprovalFn func(PlanRequest) PlanVerdict

type planApprovalKey struct{}

// WithPlanApproval 把计划审批回调挂到 ctx 上。与 WithPlanHook 同一套做法：
// 工具拿不到 approvalGate（它只认 Deps + args），只能经 ctx 过去。
func WithPlanApproval(ctx context.Context, fn PlanApprovalFn) context.Context {
	if ctx == nil || fn == nil {
		return ctx
	}
	return context.WithValue(ctx, planApprovalKey{}, fn)
}

// PlanApprovalFrom 取计划审批回调；没挂返回 nil（子 agent、插件调用、单测）。
func PlanApprovalFrom(ctx context.Context) PlanApprovalFn {
	if ctx == nil {
		return nil
	}
	fn, _ := ctx.Value(planApprovalKey{}).(PlanApprovalFn)
	return fn
}

func registerPlanSubmit(d Deps) {
	r := registrar{d: d, domain: mcpsrv.CategoryCode}
	str := mcpsrv.Str

	r.addCtx(submitPlan, mcpsrv.LevelRead, "plan_submit",
		"提交本任务的执行计划，请用户一次性审批（任务级预览）。"+
			"适用于需要修改多个文件和/或执行多条命令的任务：动手前先调一次，把打算修改的文件路径"+
			"（files）与打算执行的完整命令（commands）逐条列出，一句话概括目标（summary）。"+
			"用户批准后，计划内的文件修改与命令执行自动放行，不再逐个确认；计划外的操作仍会逐个询问。"+
			"拒绝时你会拿到用户的反馈，据此调整方案后重新提交。"+
			"命令必须写完整、可直接执行的那一条（模型可能改计划，批的是清单不是意图）；"+
			"只读操作不需要列进来；两步以内的小任务不用它，直接做。"+
			"注意：提交计划后必须等审批结果回来（工具返回）才能动手，不要并行发起别的写操作。",
		[]string{},
		map[string]any{
			"summary": str("一句话概括这份计划要做什么"),
			"files": map[string]any{
				"type":        "array",
				"items":       str("打算修改的文件路径"),
				"description": "打算修改/新建的文件路径列表（绝对路径，或相对当前工作目录）",
			},
			"commands": map[string]any{
				"type":        "array",
				"items":       str("打算执行的完整命令"),
				"description": "打算执行的完整命令列表，每条都要可直接执行；将按原文逐条批准",
			},
		},
		// 审批机制本身不该有开关：关掉它模型只会退回逐条审批，没有任何收益
		// （与 clarify 同一条理由，2026-12-02）。
		withAlwaysOn(),
		withArgBrief(func(args map[string]any) string {
			if s := strings.TrimSpace(mcpsrv.Arg(args, "summary")); s != "" {
				return s
			}
			nf, nc := listLen(args["files"]), listLen(args["commands"])
			return fmt.Sprintf("%d 个文件、%d 条命令", nf, nc)
		}),
	)
}

// submitPlan 是 plan_submit 的实现：解析 → 交给宿主审批回调 → 把裁定整理成回执。
func submitPlan(ctx context.Context, _ Deps, args map[string]any) (any, error) {
	files := stringListFrom(args["files"], planSubmitMaxItems, planSubmitItemMaxRune)
	commands := stringListFrom(args["commands"], planSubmitMaxItems, planSubmitItemMaxRune)
	summary := strings.TrimSpace(mcpsrv.Arg(args, "summary"))
	if len(files) == 0 && len(commands) == 0 {
		return nil, errors.New("计划不能为空：请在 files 列出要修改的文件路径，在 commands 列出要执行的完整命令")
	}

	fn := PlanApprovalFrom(ctx)
	if fn == nil {
		// 子 agent / 插件调用没有人工审批环节（写类边界由角色过滤器控制，
		// 见 ai_approval.go 的「只有顶层执行有闸门」）：计划没有可批准的对象，
		// 报错只会把任务卡死。让模型直接继续。
		return map[string]any{
			"ok":      false,
			"message": "当前执行上下文没有人工审批环节（子任务/插件调用），无需提交计划，直接按常规流程继续执行即可",
		}, nil
	}

	v := fn(PlanRequest{
		CallID:   ToolCallIDFrom(ctx),
		Summary:  summary,
		Files:    files,
		Commands: commands,
	})

	if v.Allowed {
		return map[string]any{
			"ok":       true,
			"files":    len(files),
			"commands": len(commands),
			"message": fmt.Sprintf(
				"计划已获批准（%d 个文件、%d 条命令）。计划内的文件修改与命令执行会自动放行，直接继续，不必再逐个等确认；"+
					"若执行中发现需要计划之外的操作，它仍会按常规逐个询问——照常发起即可，或者再补交一份新计划。",
				len(files), len(commands)),
		}, nil
	}

	msg := "用户拒绝了这份计划，没有执行任何操作。"
	if note := strings.TrimSpace(v.Note); note != "" {
		msg += "用户的反馈：" + note + "。"
	}
	msg += "请根据反馈调整方案后重新提交计划；或改用计划外的保守做法（那样会回到逐个确认）。不要原样重复提交。"
	return map[string]any{"ok": false, "message": msg}, nil
}

// stringListFrom 把模型给的字符串数组收敛成干净的一组：兼容 []any / []string
// 两种形状（理由同 updatePlan），去空、截断超长、封顶条数。
func stringListFrom(raw any, maxItems, maxRune int) []string {
	var in []string
	switch v := raw.(type) {
	case []any:
		in = make([]string, 0, len(v))
		for _, e := range v {
			in = append(in, fmt.Sprint(e))
		}
	case []string:
		in = v
	}
	out := make([]string, 0, len(in))
	seen := make(map[string]bool, len(in))
	for _, s := range in {
		s = strings.TrimSpace(s)
		if s == "" || s == "<nil>" || seen[s] {
			continue
		}
		seen[s] = true
		if n := len([]rune(s)); n > maxRune {
			s = string([]rune(s)[:maxRune]) + "…"
		}
		out = append(out, s)
		if len(out) >= maxItems {
			break
		}
	}
	return out
}

// listLen 只为 ArgBrief 服务：数一下模型给了几条（解析失败按 0）。
func listLen(raw any) int {
	switch v := raw.(type) {
	case []any:
		return len(v)
	case []string:
		return len(v)
	}
	return 0
}
