package ai

// dag_run：一次性声明整张 DAG，由调度器强制按拓扑序执行。
//
// 与 spawn_agent 的分工：spawn_agent 是临场派活（决策依赖上一步结果），
// dag_run 是把已知流程固化（阶段清楚、依赖明确）。两者共用同一套子 agent
// 执行核心（executeAgentNode），因此权限、审批、取消、预算口径完全一致。
//
// 「完整调度器」的强制体现在三点：依赖必须指向更早的 stage（声明时校验）、
// 同 stage 全部完成后才进下一层（调度器控制）、节点失败时依赖它的后代被
// 级联取消（不会带着残缺输入继续跑）。模型没法绕过顺序。

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"unicode/utf8"

	"quickdock/internal/logger"
	mcpsrv "quickdock/internal/mcp"
	"quickdock/internal/textutil"
)

// dagNodeSpec DAG 里的一个节点声明。ID 只在本次 DAG 内有效，用来引用依赖。
type dagNodeSpec struct {
	ID        string   `json:"id"`
	Role      string   `json:"role"`
	Task      string   `json:"task"`
	Stage     int      `json:"stage"`
	DependsOn []string `json:"depends_on"`
}

// validateDAG 校验声明并返回按 stage 升序分组的节点下标。
//
// stage 必须严格递增地表达依赖：依赖节点必须属于更早的 stage。这样拓扑序
// 就是 stage 顺序，同层节点一定互不依赖、可以安全并行，调度器不需要做运行
// 时依赖等待——但「同层有依赖」会被明确拒绝，模型不能靠声明蒙混过关。
func validateDAG(nodes []dagNodeSpec) ([][]int, error) {
	if len(nodes) == 0 {
		return nil, errors.New("DAG 至少要有 1 个节点")
	}
	if len(nodes) > agentMaxNodes-1 {
		return nil, fmt.Errorf("DAG 有 %d 个节点，上限 %d", len(nodes), agentMaxNodes-1)
	}
	byID := make(map[string]int, len(nodes))
	maxStage := -1
	for i, n := range nodes {
		id := strings.TrimSpace(n.ID)
		if id == "" {
			return nil, fmt.Errorf("nodes[%d] 缺少 id", i)
		}
		if _, dup := byID[id]; dup {
			return nil, fmt.Errorf("节点 id %q 重复", id)
		}
		byID[id] = i
		if _, ok := agentRoleSpecs[strings.ToLower(strings.TrimSpace(n.Role))]; !ok {
			return nil, fmt.Errorf("节点 %q 的角色 %q 无效（可用：%s）", id, n.Role, agentRoleNames())
		}
		task := strings.TrimSpace(n.Task)
		if task == "" {
			return nil, fmt.Errorf("节点 %q 的 task 不能为空", id)
		}
		if r := utf8.RuneCountInString(task); r > agentTaskInputMaxRune {
			return nil, fmt.Errorf("节点 %q 的任务 %d 字，超过上限 %d", id, r, agentTaskInputMaxRune)
		}
		if n.Stage < 0 {
			return nil, fmt.Errorf("节点 %q 的 stage 不能为负数", id)
		}
		if n.Stage > maxStage {
			maxStage = n.Stage
		}
	}
	if maxStage >= len(nodes) {
		return nil, fmt.Errorf("stage 编号不连续：最大 stage %d 超过节点数", maxStage)
	}
	stages := make([][]int, maxStage+1)
	for i, n := range nodes {
		stages[n.Stage] = append(stages[n.Stage], i)
	}
	for s, group := range stages {
		if len(group) == 0 {
			return nil, fmt.Errorf("stage %d 没有节点（stage 必须从 0 连续编号）", s)
		}
	}
	for i, n := range nodes {
		for _, dep := range n.DependsOn {
			dep = strings.TrimSpace(dep)
			if dep == "" {
				continue
			}
			j, ok := byID[dep]
			if !ok {
				return nil, fmt.Errorf("节点 %q 依赖了不存在的 id %q", n.ID, dep)
			}
			if j == i {
				return nil, fmt.Errorf("节点 %q 不能依赖自己", n.ID)
			}
			if nodes[j].Stage >= n.Stage {
				return nil, fmt.Errorf("节点 %q（stage %d）依赖 %q（stage %d）：依赖必须指向更早的 stage，"+
					"请把后者放到更小的 stage", n.ID, n.Stage, dep, nodes[j].Stage)
			}
		}
	}
	return stages, nil
}

// dagCascadeCancel 返回所有因前驱失败/取消而必须跳过的节点 id。
func dagCascadeCancel(nodes []dagNodeSpec, bad map[string]bool) map[string]bool {
	out := make(map[string]bool)
	for changed := true; changed; {
		changed = false
		for _, n := range nodes {
			if out[n.ID] || bad[n.ID] {
				continue
			}
			for _, dep := range n.DependsOn {
				if bad[dep] || out[dep] {
					out[n.ID] = true
					changed = true
					break
				}
			}
		}
	}
	return out
}

// dagResult 是返回给父 agent 的结果。放在最前面，长文本放末尾——
// 整条结果会被截断，元信息必须幸存（与 spawnAgentResult 同一理由）。
type dagResult struct {
	RunID     string            `json:"run_id"`
	Completed map[string]string `json:"completed"`
	Skipped   []string          `json:"skipped,omitempty"`
	Failed    map[string]string `json:"failed,omitempty"`
	Results   map[string]string `json:"results"`
	Note      string            `json:"note,omitempty"`
}

func (a *AIService) registerDAGTool() {
	mcpsrv.Agent.Add(mcpsrv.Tool{
		Name: "dag_run",
		Description: "声明一张显式 DAG 并一次性执行：适合阶段清楚、依赖关系明确的流水线。" +
			"每个节点写 id / role / task / stage / depends_on。" +
			"stage 从 0 连续编号，**依赖必须指向更小 stage 的节点**（同层不许互相依赖），" +
			"调度器会强制按 stage 顺序执行：同层并行、上一层全部完成后才进下一层，" +
			"节点失败时依赖它的所有后代自动跳过。需要「看到上一步结果再决定下一步」的活用 spawn_agent，不要用这个。",
		InputSchema: mcpsrv.Schema(
			"声明并执行 DAG。",
			[]string{"goal", "nodes"},
			map[string]any{
				"goal":  mcpsrv.Str("这次编排的总目标"),
				"nodes": mcpsrv.Str("节点数组的 JSON 字符串：[{\"id\":\"n1\",\"role\":\"explore\",\"task\":\"...\",\"stage\":0,\"depends_on\":[]}, ...]"),
				"cwd":   mcpsrv.Str("所有节点的工作目录（必须在当前工作目录内）。不传则继承当前目录"),
			},
		),
		Level:    mcpsrv.LevelWrite,
		Category: mcpsrv.CategoryCode,
		RiskNote: func(args map[string]any) string {
			return "按声明的 DAG 派出多个子 agent，它们会在自己的循环里连续动手、中途不再逐条确认（高危命令仍被拒）。" +
				"阶段顺序由调度器强制执行，失败节点的后代会被跳过"
		},
		HandlerCtx: func(ctx context.Context, args map[string]any) (any, error) {
			return a.handleDAGRun(ctx, args)
		},
		Handler: func(args map[string]any) (any, error) {
			return nil, errors.New("dag_run 只能在 AI 对话里由内置 agent 调用")
		},
	})
}

func (a *AIService) handleDAGRun(ctx context.Context, args map[string]any) (any, error) {
	sc := agentScopeFrom(ctx)
	if sc == nil || sc.svc != a {
		return nil, errors.New("没有编排上下文：dag_run 只能在 AI 对话里使用")
	}
	if !sc.CanSpawn() {
		return nil, errors.New("当前已是子 agent，不能再声明 DAG")
	}
	if sc.overBudget() {
		return nil, errors.New("本次编排已达 token 总额度，不能再派子 agent")
	}
	goal := strings.TrimSpace(mcpsrv.Arg(args, "goal"))
	if goal == "" {
		return nil, errors.New("缺少 goal")
	}
	raw := strings.TrimSpace(mcpsrv.Arg(args, "nodes"))
	var nodes []dagNodeSpec
	if err := json.Unmarshal([]byte(raw), &nodes); err != nil {
		return nil, fmt.Errorf("nodes 不是合法 JSON 数组: %w", err)
	}
	stages, err := validateDAG(nodes)
	if err != nil {
		return nil, err
	}
	cwd, err := resolveSubAgentCwd(sc.cwd, mcpsrv.Arg(args, "cwd"))
	if err != nil {
		return nil, err
	}
	cfg, okp := a.aiProfileForRun(sc.profileID, sc.convID)
	model := ""
	if okp {
		model = cfg.Model
	}

	// 用第一个节点建 run：scope 里已有 run 时复用（父 agent 之前派过活），
	// 否则 ensureRun 在这里建一个。
	runID, _, err := sc.ensureRun()
	if err != nil {
		return nil, err
	}
	if err := a.App.DB.UpdateAgentRunGoal(runID, goal); err != nil {
		logger.W("[ai] 更新 DAG run 目标失败 run=%s: %v", runID, err)
	}

	res := dagResult{
		RunID:     runID,
		Completed: map[string]string{},
		Failed:    map[string]string{},
		Results:   map[string]string{},
	}
	bad := map[string]bool{}
	for _, group := range stages {
		skip := dagCascadeCancel(nodes, bad)
		var mu sync.Mutex
		var wg sync.WaitGroup
		for _, idx := range group {
			n := nodes[idx]
			if skip[n.ID] {
				mu.Lock()
				res.Skipped = append(res.Skipped, n.ID)
				mu.Unlock()
				continue
			}
			wg.Add(1)
			go func(n dagNodeSpec) {
				defer wg.Done()
				depJSON, _ := json.Marshal(n.DependsOn)
				nodeCtx, cancel := context.WithCancel(ctx)
				defer cancel()
				out, rerr := a.executeAgentNode(nodeCtx, sc, dagNodeMeta{
					Stage: n.Stage, DependsOn: string(depJSON), DAGID: n.ID,
				}, strings.ToLower(strings.TrimSpace(n.Role)), strings.TrimSpace(n.Task), cwd, model, sc.profileID,
					func(nodeID, runID string) EventSink {
						return EventSink(&dbSink{db: a.App.DB, runID: runID, nodeID: nodeID})
					})
				mu.Lock()
				defer mu.Unlock()
				if rerr != nil || (out != nil && out.Result.Err != nil) {
					bad[n.ID] = true
					msg := ""
					if rerr != nil {
						msg = rerr.Error()
					} else if out != nil && out.Result.Err != nil {
						msg = out.Result.Err.Error()
					}
					res.Failed[n.ID] = textutil.TruncateRunes(msg, 200)
					return
				}
				text := ""
				if out != nil {
					text = strings.TrimSpace(out.Result.Text)
				}
				res.Completed[n.ID] = "done"
				res.Results[n.ID] = textutil.TruncateRunes(text, agentResultMaxRune)
			}(n)
		}
		wg.Wait()
	}
	sort.Strings(res.Skipped)
	res.Note = fmt.Sprintf("DAG 执行完毕：完成 %d / 失败 %d / 跳过 %d",
		len(res.Completed), len(res.Failed), len(res.Skipped))
	logger.I("[ai] dag_run run=%s goal=%q nodes=%d", runID, goal, len(nodes))
	return res, nil
}

// dagNodeMeta 由 DAG 调度器传给子 agent 执行核心，落进 agent_nodes。
type dagNodeMeta struct {
	Stage     int
	DependsOn string
	DAGID     string
}
