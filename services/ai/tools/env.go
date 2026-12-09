package aitools

// env_control / env_status：让内置 AI 看得见、管得了环境管理页里那些托管运行时。
//
// 为什么是两个工具而不是一个 action 开关：读（list/status）和写（start/stop/restart）
// 的审批等级不同——查询纳入审批只会让「刚起完就查一下」也弹一次确认（job.go 同一
// 理由）；启停是真正的低危写（LevelWrite 的注册表注释里「服务启停」指的就是这件事）。
//
// 数据与动作全走 envengine.Manager（Deps.env()），与环境管理页同一条链：端口冲突
// 检测、配置校验（nginx -t / caddy validate）都在 Manager.Start 里统一做，工具不复刻
// 也不绕过。没有 EnvFn（单测/未注入）时明确报错，不静默装作「没有环境」。
//
// 边界：只暴露 HasService=true 的运行时（nginx/redis/caddy 这类有进程可管的）；
// node/python 这类语言运行时没有「启停」概念，列出来只会诱导模型去 start 一个
// 解释器。安装/卸载/改配置也不在这两个工具里——那是环境管理页的事，AI 要装东西
// 应该走 run_command 用包管理器，而不是替用户决定装哪个运行时。

import (
	"fmt"
	"sort"
	"strings"

	envengine "quickdock/internal/env"
	"quickdock/internal/logger"
	"quickdock/internal/mcp"
)

// envServiceRuntimes 列出支持服务启停的运行时（id 升序，给模型一个稳定的顺序）。
func envServiceRuntimes(m *envengine.Manager) []envengine.RuntimeInfo {
	var out []envengine.RuntimeInfo
	for _, rt := range m.List() {
		if rt.HasService {
			out = append(out, rt)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// resolveVersion 把「没给版本」解析成已安装的激活版本（再退到第一个已装版本）。
//
// Manager.Start/Restart 会校验版本号非空，而用户（和模型）说「启动 redis」时
// 通常不带版本——这里替它们补上语义上的默认值。找不到任何已装版本时报人话：
// 「没装」和「装了但启动失败」是两回事，模型要据此决定要不要建议安装。
func resolveVersion(infos []envengine.RuntimeInfo, runtimeID string) (string, error) {
	for _, rt := range infos {
		if rt.ID != runtimeID {
			continue
		}
		if len(rt.Installed) == 0 {
			return "", fmt.Errorf("%s 尚未安装任何版本，无法操作（可让用户在环境管理页安装）", rt.Name)
		}
		for _, ins := range rt.Installed {
			if ins.Active {
				return ins.Version, nil
			}
		}
		return rt.Installed[0].Version, nil
	}
	return "", fmt.Errorf("未知的运行时: %s", runtimeID)
}

func envStrArg(args map[string]any, key string) string {
	s, _ := args[key].(string)
	return strings.TrimSpace(s)
}

// envStatus 查询工具（LevelRead）：list 列出可管理的运行时，status 查单个的运行状态。
func envStatus(d Deps, args map[string]any) (any, error) {
	m := d.env()
	if m == nil {
		return nil, fmt.Errorf("环境管理器未就绪")
	}
	infos := envServiceRuntimes(m)

	action := envStrArg(args, "action")
	if action == "list" {
		type rtRow struct {
			ID        string   `json:"id"`
			Name      string   `json:"name"`
			Group     string   `json:"group"`
			Enabled   bool     `json:"enabled"`
			Versions  []string `json:"versions"`
			ActiveVer string   `json:"activeVersion"`
		}
		rows := make([]rtRow, 0, len(infos))
		for _, rt := range infos {
			row := rtRow{ID: rt.ID, Name: rt.Name, Group: rt.Group, Enabled: rt.Enabled}
			for _, ins := range rt.Installed {
				row.Versions = append(row.Versions, ins.Version)
				if ins.Active {
					row.ActiveVer = ins.Version
				}
			}
			rows = append(rows, row)
		}
		return map[string]any{"runtimes": rows}, nil
	}

	if action != "status" {
		return nil, fmt.Errorf("env_status 只支持 action=list / status，启停用 env_control")
	}
	runtimeID := envStrArg(args, "runtime")
	if runtimeID == "" {
		return nil, fmt.Errorf("action=status 需要 runtime 参数（用 action=list 先查有哪些）")
	}
	version := envStrArg(args, "version")
	if version == "" {
		v, err := resolveVersion(infos, runtimeID)
		if err != nil {
			return nil, err
		}
		version = v
	}
	st, err := m.Status(envengine.Runtime(runtimeID), version)
	if err != nil {
		return nil, err
	}
	return map[string]any{"runtime": runtimeID, "version": version, "status": st}, nil
}

// envControl 启停工具（LevelWrite）：start / stop / restart。
func envControl(d Deps, args map[string]any) (any, error) {
	m := d.env()
	if m == nil {
		return nil, fmt.Errorf("环境管理器未就绪")
	}
	infos := envServiceRuntimes(m)

	action := envStrArg(args, "action")
	switch action {
	case "start", "stop", "restart":
	default:
		return nil, fmt.Errorf("env_control 只支持 action=start / stop / restart，查询用 env_status")
	}
	runtimeID := envStrArg(args, "runtime")
	if runtimeID == "" {
		return nil, fmt.Errorf("action=%s 需要 runtime 参数（用 env_status action=list 先查有哪些）", action)
	}
	version := envStrArg(args, "version")

	rt := envengine.Runtime(runtimeID)
	var err error
	switch action {
	case "start":
		if version == "" {
			if version, err = resolveVersion(infos, runtimeID); err != nil {
				return nil, err
			}
		}
		err = m.Start(rt, version, nil)
	case "restart":
		if version == "" {
			if version, err = resolveVersion(infos, runtimeID); err != nil {
				return nil, err
			}
		}
		err = m.Restart(rt, version, nil)
	case "stop":
		// Stop 不校验版本号（门面传的就是空串）：运行中的那一份由适配器自己定位。
		err = m.Stop(rt, version)
	}
	if err != nil {
		return nil, err
	}
	logger.I("[ai-env] %s %s(%s) 完成", action, runtimeID, version)

	// 动作完成后立刻回读状态：「start 成功」和「真的在跑」不是一回事
	// （ supervise 的看门狗可能马上又拉起另一份），模型拿着回执说话才有据。
	st, serr := m.Status(rt, version)
	if serr != nil {
		return map[string]any{"ok": true, "runtime": runtimeID, "version": version, "status": nil,
			"note": "操作已执行，但状态回读失败"}, nil
	}
	return map[string]any{"ok": true, "runtime": runtimeID, "version": version, "status": st}, nil
}

// envConfigRead / envConfigWrite：让 AI 直接读写托管运行时的配置文件。
//
// 走 Manager.ConfigGet/ConfigSet（ConfigProvider 通用层），与环境管理页的配置
// 弹窗同一条链：文件缺失时先落模板（frpc 的 frpc.toml 首次读会生成默认模板），
// 写是整体覆盖。写完不自动重启——改配置的生效时机该由用户（或模型征得同意后
// 调 env_control restart）决定，工具只在回执里提醒「需重启生效」。
//
// frpc 是本次的主场景（用户点名）：frpc.toml 的 proxies 客户端配置，模型读
// 全文 → 按需求改 → 整体写回，比让用户手改要稳（转义、路径、模板都不用操心）。
func envConfigRead(d Deps, args map[string]any) (any, error) {
	m := d.env()
	if m == nil {
		return nil, fmt.Errorf("环境管理器未就绪")
	}
	runtimeID := envStrArg(args, "runtime")
	if runtimeID == "" {
		return nil, fmt.Errorf("需要 runtime 参数（用 env_status action=list 先查有哪些）")
	}
	version := envStrArg(args, "version")
	if version == "" {
		v, err := resolveVersion(envServiceRuntimes(m), runtimeID)
		if err != nil {
			return nil, err
		}
		version = v
	}
	cfg, err := m.ConfigGet(envengine.Runtime(runtimeID), version)
	if err != nil {
		return nil, err
	}
	return map[string]any{"runtime": runtimeID, "version": version, "path": cfg.Path, "raw": cfg.Raw}, nil
}

func envConfigWrite(d Deps, args map[string]any) (any, error) {
	m := d.env()
	if m == nil {
		return nil, fmt.Errorf("环境管理器未就绪")
	}
	runtimeID := envStrArg(args, "runtime")
	if runtimeID == "" {
		return nil, fmt.Errorf("需要 runtime 参数")
	}
	content, _ := args["content"].(string)
	// 空内容几乎必然是模型没把新配置带上来（参数漏填），落盘会把用户配置清空。
	if strings.TrimSpace(content) == "" {
		return nil, fmt.Errorf("content 为空：写空文件等于清掉配置，拒绝执行；要删配置请用户手动操作")
	}
	if len(content) > 1<<20 {
		return nil, fmt.Errorf("content 超过 1MiB，不像是配置文件")
	}
	version := envStrArg(args, "version")
	if version == "" {
		v, err := resolveVersion(envServiceRuntimes(m), runtimeID)
		if err != nil {
			return nil, err
		}
		version = v
	}
	if err := m.ConfigSet(envengine.Runtime(runtimeID), version, content); err != nil {
		return nil, err
	}
	logger.I("[ai-env] 配置写入 %s(%s) %d 字节", runtimeID, version, len(content))
	return map[string]any{
		"ok":      true,
		"runtime": runtimeID,
		"version": version,
		"note":    "配置已写入，需重启该服务后才生效（征得用户同意后可用 env_control action=restart）",
	}, nil
}

func registerEnv(d Deps) {
	r := registrar{d: d, domain: mcp.CategoryCode}
	str := mcp.Str

	r.add(envStatus, mcp.LevelRead, "env_status",
		"查看环境管理里的托管运行时（redis/nginx/caddy 这类有服务可管的）。"+
			"action=list 列出运行时与已装版本；action=status 查某个的运行状态（是否在跑/端口/CPU 内存）。"+
			"语言类运行时（node/python/go…）没有启停概念，不在列表里",
		[]string{"action"},
		map[string]any{
			"action":  str("list=列出可管理的运行时；status=查运行状态"),
			"runtime": str("status 必填。运行时 id，如 redis / nginx / caddy（list 里拿）"),
			"version": str("可选。不填用当前激活版本"),
		})

	r.add(envControl, mcp.LevelWrite, "env_control",
		"启动/停止/重启环境管理里的托管服务（redis、nginx、caddy 等）。"+
			"动作完成后回读实际状态再答复；端口被占、配置校验不过会直接报错，如实转述给用户。"+
			"运行时没装时不要自作主张安装，先问用户",
		[]string{"action", "runtime"},
		map[string]any{
			"action":  str("start=启动；stop=停止；restart=重启"),
			"runtime": str("运行时 id，如 redis / nginx（env_status action=list 里拿）"),
			"version": str("可选。不填用当前激活版本"),
		})

	r.add(envConfigRead, mcp.LevelRead, "env_config_read",
		"读托管运行时的配置文件全文（frpc 的 frpc.toml、redis 的 redis.conf 这类）。"+
			"文件不存在时会先生成默认模板再返回。改配置前先读全文，在原文基础上改，"+
			"不要凭想象重写整个文件",
		[]string{"runtime"},
		map[string]any{
			"runtime": str("运行时 id，如 frpc / redis"),
			"version": str("可选。不填用当前激活版本"),
		})

	r.add(envConfigWrite, mcp.LevelWrite, "env_config_write",
		"整体覆盖写回托管运行时的配置文件（frpc.toml 等）。**整体覆盖**：content 必须是"+
			"完整的新配置全文，不是增量片段——先 env_config_read 拿到全文，改好再整份写回。"+
			"写完需重启服务才生效（问过用户再调 env_control restart）。写错配置可能导致服务起不来，"+
			"改 frpc 这类隧道配置时留意 serverAddr/端口/token 别改丢",
		[]string{"runtime", "content"},
		map[string]any{
			"runtime": str("运行时 id，如 frpc"),
			"content": str("完整的配置文件全文（整体覆盖，不是增量）"),
			"version": str("可选。不填用当前激活版本"),
		})
}
