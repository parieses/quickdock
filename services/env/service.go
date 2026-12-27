// Package env 环境管理服务
// 承载原 AppService 的环境管理（运行时安装/版本/服务）领域方法。
package env

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"quickdock/internal/asr"
	envengine "quickdock/internal/env"
	"quickdock/internal/logger"
	"quickdock/internal/ocr"
	"quickdock/internal/platform"
	"quickdock/services"
)

// EnvironmentService 承载环境管理领域方法（运行时安装/版本/服务/配置）。
// App 回指宿主 AppService：DB 与 MainWindow/ClipboardMode/GetClipboardWindow 等
// 均为宿主导出字段/注入回调，本包仅经 App 读取，不反向 import 宿主逻辑。
type EnvironmentService struct {
	App *services.AppService

	// 源体检的并发闸门：体检要跑几十个网络探测，不允许重复触发（否则两轮结果会
	// 互相覆盖前端状态，也白耗带宽）。
	checkMu      sync.Mutex
	checkRunning bool

	// Strata 的 AI 接入注册闸门。环境页 3 秒轮一次 EnvStatus，注册必须可重入且不刷屏：
	// busy 防止「上一轮还在等端口」时又拉起一个协程；port 记住已按真实模型名登记过的端口，
	// 同一个端口后续轮询直接跳过（换端口、或启动/重启时 force，才会重写档案）；
	// try 是上次尝试时间，用来在「试过但没成」之后歇一会，避免连续轰 /v1/status
	// 和反复跑 `launch --show-key`。
	strataAIMu   sync.Mutex
	strataAIBusy bool
	strataAIPort int
	strataAITry  time.Time
}

// NewEnvironmentService 创建环境管理服务实例，App 为宿主服务引用。
func NewEnvironmentService(app *services.AppService) *EnvironmentService {
	s := &EnvironmentService{App: app}
	// OCR 模型下载进度复用环境管理现成的事件通道，前端不必为新能力另接一条流。
	// OCR 与 ASR 的模型下载统一跟随系统代理（环境变量优先，回退 WinINET 注册表）。
	ocr.SetDownloadTransport(envengine.ProxyTransport())
	ocr.Default.SetProgressCallback(func(p ocr.DownloadProgress) {
		if app.App() == nil {
			return
		}
		var written, total int64
		for _, f := range p.Files {
			written += f.Done
			total += f.Size
		}
		// 阶段映射必须收尾：p.Active 落回 false 就是这轮下载结束了（包括「资产已齐、
		// 秒完」的情形），此时仍报 download 会让前端的进度行和「准备模型」按钮永久卡死。
		stage := "download"
		msg := ""
		switch {
		case p.ErrMsg != "":
			stage, msg = "error", p.ErrMsg
		case !p.Active:
			stage = "done"
		}
		app.App().Event.Emit("quickdock:env:progress", envProgress{
			Runtime: "ocr", Stage: stage, Message: msg, Written: written, Total: total,
		})
	})
	// 离线语音转文字准备进度复用同一事件通道，runtime 字段为 "asr"。
	asr.Default.SetTransport(envengine.ProxyTransport())
	asr.Default.SetProgressCallback(func(p asr.Progress) {
		if app.App() == nil {
			return
		}
		stage, msg := p.Stage, p.Message
		if p.ErrMsg != "" {
			stage, msg = "error", p.ErrMsg
		}
		app.App().Event.Emit("quickdock:env:progress", envProgress{
			Runtime: "asr", Stage: stage, Message: msg, Written: p.Written, Total: p.Total,
		})
	})
	initASRBatch(app)
	return s
}

// ===== 内部辅助 =====

// envProgress 安装进度事件载荷，经 quickdock:env:progress 推送到前端
type envProgress struct {
	Runtime string `json:"runtime"` // node / php / go / redis / nginx
	Stage   string `json:"stage"`   // download | extract | log | done | error
	Message string `json:"message"`
	Written int64  `json:"written"` // 已下载字节
	Total   int64  `json:"total"`   // 总字节（未知为 -1）
}

// dbOK 检查宿主 DB 是否就绪
func (s *EnvironmentService) checkEnv() *services.ApiResult {
	if s.App.Env == nil {
		return services.FailMsg("env 未初始化")
	}
	return nil
}

// ===== 环境管理方法 =====

// EnvList 返回所有受管运行时的概览：已装版本、可下载版本清单、可用下载源、当前活跃源。
func (s *EnvironmentService) EnvList() *services.ApiResult {
	if r := s.checkEnv(); r != nil {
		return r
	}
	return services.Ok(s.App.Env.List())
}

// EnvRefresh 强制重新扫描所有运行时（便携目录 + 系统 PATH），完成后重新保存检测结果，
// 并经 quickdock:env:refreshed 事件通知前端刷新列表。
func (s *EnvironmentService) EnvRefresh() *services.ApiResult {
	if r := s.checkEnv(); r != nil {
		return r
	}
	s.App.Env.RefreshAllAsync(func() {
		if s.App.App() != nil {
			s.App.App().Event.Emit("quickdock:env:refreshed")
		}
	})
	return services.Ok(nil)
}

// EnvInstall 安装指定运行时的指定版本。异步执行：立即返回，进度经 quickdock:env:progress 事件推送。
func (s *EnvironmentService) EnvInstall(runtime, version, sourceID, custom string) *services.ApiResult {
	if r := s.checkEnv(); r != nil {
		return r
	}
	rt := envengine.Runtime(runtime)
	go func() {
		defer func() {
			if r := recover(); r != nil {
				msg := fmt.Sprintf("安装 %s 异常: %v", runtime, r)
				if s.App.App() != nil {
					s.App.App().Event.Emit("quickdock:env:progress", envProgress{Runtime: runtime, Stage: "error", Message: msg})
				}
			}
		}()
		cb := envengine.InstallCallback{
			OnProgress: func(written, total int64) {
				if s.App.App() != nil {
					s.App.App().Event.Emit("quickdock:env:progress", envProgress{Runtime: runtime, Stage: "download", Written: written, Total: total})
				}
			},
			OnLog: func(msg string) {
				if s.App.App() != nil {
					s.App.App().Event.Emit("quickdock:env:progress", envProgress{Runtime: runtime, Stage: "log", Message: msg})
				}
			},
			OnStage: func(stage, msg string) {
				if s.App.App() != nil {
					s.App.App().Event.Emit("quickdock:env:progress", envProgress{Runtime: runtime, Stage: stage, Message: msg})
				}
			},
		}
		if err := s.App.Env.InstallCtx(context.Background(), rt, version, sourceID, custom, cb); err != nil {
			stage := "error"
			msg := err.Error()
			// 取消不是故障：用 canceled 阶段让前端走「灰色提示」而不是红色错误，
			// 否则用户主动取消也会看到「安装失败」，误以为环境被弄坏了。
			if errors.Is(err, envengine.ErrInstallCanceled) {
				stage = "canceled"
				msg = "安装已取消（未留下半装文件）"
			}
			if s.App.App() != nil {
				s.App.App().Event.Emit("quickdock:env:progress", envProgress{Runtime: runtime, Stage: stage, Message: msg})
			}
			return
		}
		if s.App.App() != nil {
			s.App.App().Event.Emit("quickdock:env:progress", envProgress{Runtime: runtime, Stage: "done", Message: "安装完成"})
		}
		s.App.Env.RefreshDetected(rt)
	}()
	return services.Ok(nil)
}

// EnvInstallCancel 取消某运行时正在进行的安装（下载与解压都会尽快中断，不留半装文件）。
// 没有安装在进行时返回 ok=false，由调用方决定提示文案。
func (s *EnvironmentService) EnvInstallCancel(runtime string) *services.ApiResult {
	if r := s.checkEnv(); r != nil {
		return r
	}
	rt := envengine.Runtime(runtime)
	if !s.App.Env.CancelInstall(rt) {
		return services.Ok(false)
	}
	if s.App.App() != nil {
		s.App.App().Event.Emit("quickdock:env:progress", envProgress{Runtime: runtime, Stage: "log", Message: "已请求取消安装…"})
	}
	return services.Ok(true)
}

// EnvAvailableVersions 返回某运行时全量可下载版本。
func (s *EnvironmentService) EnvAvailableVersions(runtime string) *services.ApiResult {
	if r := s.checkEnv(); r != nil {
		return r
	}
	vs := s.App.Env.AvailableVersions(envengine.Runtime(runtime))
	return services.Ok(vs)
}

// EnvRefreshVersions 忽略缓存有效期立即检查一次上游版本列表。
// 由「进入某个运行时详情」「点安装/更新前」调用，保证用户看到的是当下的最新版；
// 刚拉过两分钟内直接返回缓存（见 envengine.ForceRefreshVersions）。
func (s *EnvironmentService) EnvRefreshVersions(runtime string) *services.ApiResult {
	if r := s.checkEnv(); r != nil {
		return r
	}
	vs := s.App.Env.RefreshVersions(envengine.Runtime(runtime))
	return services.Ok(vs)
}

// EnvStart 启动某运行时的服务（仅 nginx/redis 支持）。
func (s *EnvironmentService) EnvStart(runtime, version string) *services.ApiResult {
	if r := s.checkEnv(); r != nil {
		return r
	}
	rt := envengine.Runtime(runtime)
	if err := s.App.Env.Start(rt, version, nil); err != nil {
		return services.Fail(err)
	}
	// Strata 起的是「OpenAI 兼容服务」，顺手把它注册成一条 AI 接入：
	// 端口/模型名/Key 都只有运行时知道，让用户去设置页手抄三个值等于给每个新手挖坑。
	if rt == envengine.RuntimeStrata {
		s.registerStrataAIAfterStart()
	}
	return services.Ok(nil)
}

// registerStrataAIAfterStart 是 EnvStart / EnvRestart 的共用尾巴。
//
// force 的理由：用户自己点了启动，就算这个端口已经登记过也要按当前 strata.conf 重写一遍
// ——他很可能刚改了 STRATA_MODEL 再重启，档案里留着旧模型名会直接连不上。
// 端口多半还没监听，但 Status 的 pending 分支也会带上配置端口（本地连接被拒是立即返回的，
// 不占轮询预算），先占住去重键，免得环境页的轮询把同一次注册又排队一遍。
func (s *EnvironmentService) registerStrataAIAfterStart() {
	port := 0
	if st, err := s.App.Env.Status(envengine.RuntimeStrata, ""); err == nil {
		port = st.Port
	}
	s.registerStrataAI(port, 12, true)
}

// strataAIRetryGap：同一个端口「试过但没成」之后先歇这么久再试。
// 环境页是 3 秒一轮，没有这道闸门会变成对 /v1/status 的连续轰炸（鉴权实例还会连带
// 反复跑 `launch --show-key`）；30 秒足够覆盖「用户刚关掉鉴权 / 刚加载完模型」这种自愈。
const strataAIRetryGap = 30 * time.Second

// registerStrataAI 把本机 Strata 的入口写进 AI 档案（幂等：同名档案就地更新）。
//
// 两个入口共用它：EnvStart / EnvRestart 之后（force、多轮重试），以及 EnvStatus 发现
// 「已经有实例在跑」时（不 force、单轮）。后者的典型场景是用户在终端里自己
// `strata launch` 或装了桌面版——那些实例不归 QuickDock 管，但它的 OpenAI 接口照样
// 能填进 AI 页，没有理由让用户为了用上 AI 而先在 QuickDock 里再启一遍。
//
// 为什么带重试：`strata launch` 起完引擎还要加载模型，端口出现到能应答有若干秒空窗；
// 首次使用更要先下载数 GB 引擎与模型。这里只做「短窗口内补一次真实模型名」的收尾——
// 拿不到真实模型名时先按 Strata 自己的兜底名 strata 注册，档案照样可用，
// 不能为了一个显示名把启动流程挂住。
func (s *EnvironmentService) registerStrataAI(port, attempts int, force bool) {
	if s.App.EnsureLocalAIProviderFn == nil {
		return
	}
	s.strataAIMu.Lock()
	if s.strataAIBusy {
		s.strataAIMu.Unlock()
		return
	}
	if !force && port > 0 {
		// 这个端口已经按真实模型名登记过了：轮询不必再来一遍（改了配置重启会 force）。
		if s.strataAIPort == port {
			s.strataAIMu.Unlock()
			return
		}
		if !s.strataAITry.IsZero() && time.Since(s.strataAITry) < strataAIRetryGap {
			s.strataAIMu.Unlock()
			return
		}
	}
	s.strataAIBusy = true
	s.strataAITry = time.Now()
	s.strataAIMu.Unlock()

	go func() {
		defer func() {
			s.strataAIMu.Lock()
			s.strataAIBusy = false
			s.strataAIMu.Unlock()
		}()
		for attempt := 0; attempt < attempts; attempt++ {
			baseURL, model, key, ok := s.App.Env.StrataEndpoint()
			if !ok {
				// 端口还没监听（引擎/模型下载中）：等下一轮。
				time.Sleep(5 * time.Second)
				continue
			}
			created, err := s.App.EnsureLocalAIProviderFn("", baseURL, model, key)
			if err != nil {
				logger.W("[env][strata] 注册 AI 接入失败: %v", err)
				return // 端口没记成功，下轮轮询隔 30 秒会再试
			}
			if created {
				logger.I("[env][strata] 已注册 AI 接入 %s（model=%s）", baseURL, model)
			}
			// 模型名还是兜底值，说明服务尚未 ready：下一轮再补一次，拿到真名就停。
			// 只有拿到真名才认「这个端口登记完了」，否则轮询还要接着把它改回来。
			if model != "strata" {
				if port > 0 {
					s.strataAIMu.Lock()
					s.strataAIPort = port
					s.strataAIMu.Unlock()
				}
				return
			}
			time.Sleep(5 * time.Second)
		}
	}()
}

// EnvStop 停止某运行时的服务。
func (s *EnvironmentService) EnvStop(runtime string) *services.ApiResult {
	if r := s.checkEnv(); r != nil {
		return r
	}
	if err := s.App.Env.Stop(envengine.Runtime(runtime), ""); err != nil {
		return services.Fail(err)
	}
	// 停掉之后忘掉「这个端口登记过了」：用户接下来若在终端里换了模型再起同一个端口，
	// 轮询要能重新把新模型名写回档案（不清的话会被去重键当成已完成而跳过）。
	if envengine.Runtime(runtime) == envengine.RuntimeStrata {
		s.strataAIMu.Lock()
		s.strataAIPort = 0
		s.strataAITry = time.Time{}
		s.strataAIMu.Unlock()
	}
	return services.Ok(nil)
}

// EnvRestart 重启某运行时的服务。
func (s *EnvironmentService) EnvRestart(runtime, version string) *services.ApiResult {
	if r := s.checkEnv(); r != nil {
		return r
	}
	rt := envengine.Runtime(runtime)
	if err := s.App.Env.Restart(rt, version, nil); err != nil {
		return services.Fail(err)
	}
	// 重启同样是「按当前配置重新拉起」，档案里的模型名/端口要跟着更新（同 EnvStart）。
	if rt == envengine.RuntimeStrata {
		s.registerStrataAIAfterStart()
	}
	return services.Ok(nil)
}

// EnvStatus 查询某运行时服务运行状态。
func (s *EnvironmentService) EnvStatus(runtime, version string) *services.ApiResult {
	if r := s.checkEnv(); r != nil {
		return r
	}
	st, err := s.App.Env.Status(envengine.Runtime(runtime), version)
	if err != nil {
		return services.Fail(err)
	}
	// Strata 的实例可能是用户自己在终端起的、或桌面版留下的（都不归 QuickDock 管）：
	// 探到端口已经在应答就把它的 OpenAI 接口也登记到 AI 页，免得用户为了用上 AI
	// 再在 QuickDock 里启一遍。只在 health=ok（端口确实应答）时做，pending 阶段
	// 注册出来的是一个连不上的档案；端口已登记过则直接跳过，轮询不会刷屏。
	if envengine.Runtime(runtime) == envengine.RuntimeStrata && st.Running && st.Health == "ok" {
		s.registerStrataAI(st.Port, 3, false)
	}
	return services.Ok(st)
}

// EnvSetEnabled 设定某运行时的「常驻」期望状态（开/关）。
func (s *EnvironmentService) EnvSetEnabled(runtime string, on bool) *services.ApiResult {
	if r := s.checkEnv(); r != nil {
		return r
	}
	if err := s.App.Env.SetEnabled(envengine.Runtime(runtime), on); err != nil {
		return services.Fail(err)
	}
	return services.Ok(nil)
}

// EnvPortConflict 查询某运行时默认服务端口是否被其它程序占用。
func (s *EnvironmentService) EnvPortConflict(runtime, version string) *services.ApiResult {
	if r := s.checkEnv(); r != nil {
		return r
	}
	pc, err := s.App.Env.PortConflict(envengine.Runtime(runtime), version)
	if err != nil {
		return services.Fail(err)
	}
	return services.Ok(pc)
}

// EnvRabbitMQEnableMgmt 针对运行中的 RabbitMQ 启用管理后台插件。
func (s *EnvironmentService) EnvRabbitMQEnableMgmt(version string) *services.ApiResult {
	if r := s.checkEnv(); r != nil {
		return r
	}
	var buf strings.Builder
	err := s.App.Env.EnableRabbitMQManagement(version, func(s string) {
		buf.WriteString(s)
		buf.WriteString("\n")
	})
	if err != nil {
		return services.FailMsg(err.Error() + "\n" + buf.String())
	}
	return services.Ok(buf.String())
}

// EnvRabbitMQDisableMgmt 关闭 RabbitMQ 管理后台插件。
func (s *EnvironmentService) EnvRabbitMQDisableMgmt(version string) *services.ApiResult {
	if r := s.checkEnv(); r != nil {
		return r
	}
	var buf strings.Builder
	err := s.App.Env.DisableRabbitMQManagement(version, func(s string) {
		buf.WriteString(s)
		buf.WriteString("\n")
	})
	if err != nil {
		return services.FailMsg(err.Error() + "\n" + buf.String())
	}
	return services.Ok(buf.String())
}

// EnvRabbitMQIsMgmtEnabled 返回 RabbitMQ 管理后台是否已启用。
func (s *EnvironmentService) EnvRabbitMQIsMgmtEnabled(version string) *services.ApiResult {
	if r := s.checkEnv(); r != nil {
		return r
	}
	return services.Ok(s.App.Env.IsRabbitMQManagementEnabled(version))
}

// EnvGitStatus 返回当前 Git 环境的综合状态。
func (s *EnvironmentService) EnvGitStatus() *services.ApiResult {
	if r := s.checkEnv(); r != nil {
		return r
	}
	return services.Ok(s.App.Env.GitStatus())
}

// EnvSetGitIdentity 改写 Git 全局身份（user.name / user.email）。
//
// 单独一个方法而不是塞进「特色操作」任务表：那套机制只回文本、不收参数，
// 而身份是用户要填的两个字符串。空串表示该字段不改。
func (s *EnvironmentService) EnvSetGitIdentity(name, email string) *services.ApiResult {
	if r := s.checkEnv(); r != nil {
		return r
	}
	if err := s.App.Env.SetGitIdentity(name, email); err != nil {
		return services.Fail(err)
	}
	return services.Ok(nil)
}

// EnvSetActive 设置某运行时的激活版本。
func (s *EnvironmentService) EnvSetActive(runtime, version string) *services.ApiResult {
	if r := s.checkEnv(); r != nil {
		return r
	}
	if err := s.App.Env.SetActive(envengine.Runtime(runtime), version); err != nil {
		return services.Fail(err)
	}
	return services.Ok(nil)
}

// EnvUnsetActive 取消某版本的环境变量指向。
func (s *EnvironmentService) EnvUnsetActive(runtime, version string) *services.ApiResult {
	if r := s.checkEnv(); r != nil {
		return r
	}
	if err := s.App.Env.UnsetActive(envengine.Runtime(runtime), version); err != nil {
		return services.Fail(err)
	}
	return services.Ok(nil)
}

// EnvSetMeta 更新某版本的别名与备注。
func (s *EnvironmentService) EnvSetMeta(runtime, version, alias, note string) *services.ApiResult {
	if r := s.checkEnv(); r != nil {
		return r
	}
	if err := s.App.Env.SetVersionMeta(envengine.Runtime(runtime), version, alias, note); err != nil {
		return services.Fail(err)
	}
	return services.Ok(nil)
}

// EnvDeleteVersion 删除某已安装版本。
func (s *EnvironmentService) EnvDeleteVersion(runtime, version string, removeData bool) *services.ApiResult {
	if r := s.checkEnv(); r != nil {
		return r
	}
	if err := s.App.Env.DeleteVersion(envengine.Runtime(runtime), version, removeData); err != nil {
		return services.Fail(err)
	}
	return services.Ok(nil)
}

// EnvImportVersion 导入一个已存在的外部安装目录。
func (s *EnvironmentService) EnvImportVersion(runtime, dir string) *services.ApiResult {
	if r := s.checkEnv(); r != nil {
		return r
	}
	version, err := s.App.Env.ImportVersion(envengine.Runtime(runtime), dir)
	if err != nil {
		return services.Fail(err)
	}
	return services.Ok(version)
}

// EnvConfigSupport 判断某 runtime 是否支持通用配置编辑。
func (s *EnvironmentService) EnvConfigSupport(runtime string) *services.ApiResult {
	if r := s.checkEnv(); r != nil {
		return r
	}
	return services.Ok(s.App.Env.ConfigSupport(envengine.Runtime(runtime)))
}

// EnvConfigGet 读取某 runtime 某版本的配置文件。
func (s *EnvironmentService) EnvConfigGet(runtime, version string) *services.ApiResult {
	if r := s.checkEnv(); r != nil {
		return r
	}
	cfg, err := s.App.Env.ConfigGet(envengine.Runtime(runtime), version)
	if err != nil {
		return services.Fail(err)
	}
	return services.Ok(cfg)
}

// EnvConfigSet 写回某 runtime 某版本的配置文件。
func (s *EnvironmentService) EnvConfigSet(runtime, version, raw string) *services.ApiResult {
	if r := s.checkEnv(); r != nil {
		return r
	}
	if err := s.App.Env.ConfigSet(envengine.Runtime(runtime), version, raw); err != nil {
		return services.Fail(err)
	}
	return services.Ok(nil)
}

// EnvPHPConfigGet 读取某已装 PHP 版本的配置。
func (s *EnvironmentService) EnvPHPConfigGet(runtime, version string) *services.ApiResult {
	if r := s.checkEnv(); r != nil {
		return r
	}
	cfg, err := s.App.Env.PHPConfigGet(envengine.Runtime(runtime), version)
	if err != nil {
		return services.Fail(err)
	}
	return services.Ok(cfg)
}

// EnvPHPConfigSet 写回某已装 PHP 版本的配置。
func (s *EnvironmentService) EnvPHPConfigSet(runtime, version string, patch envengine.PHPConfigPatch) *services.ApiResult {
	if r := s.checkEnv(); r != nil {
		return r
	}
	if err := s.App.Env.PHPConfigSet(envengine.Runtime(runtime), version, patch); err != nil {
		return services.Fail(err)
	}
	return services.Ok(nil)
}

// EnvLogGet 读取某运行时某版本的运行日志。
func (s *EnvironmentService) EnvLogGet(runtime, version string) *services.ApiResult {
	if r := s.checkEnv(); r != nil {
		return r
	}
	log, err := s.App.Env.LogGet(envengine.Runtime(runtime), version)
	if err != nil {
		return services.Fail(err)
	}
	return services.Ok(log)
}

// EnvGoEnvKeys 返回某运行时可编辑的环境变量清单（含中文标签/说明/候选值）。
func (s *EnvironmentService) EnvGoEnvKeys(runtime string) *services.ApiResult {
	if r := s.checkEnv(); r != nil {
		return r
	}
	keys, err := s.App.Env.GoEnvKeys(envengine.Runtime(runtime))
	if err != nil {
		return services.Fail(err)
	}
	return services.Ok(keys)
}

// EnvGoEnvGet 读取某运行时某版本的环境变量（go env 等）。
func (s *EnvironmentService) EnvGoEnvGet(runtime, version string) *services.ApiResult {
	if r := s.checkEnv(); r != nil {
		return r
	}
	m, err := s.App.Env.GoEnvGet(envengine.Runtime(runtime), version)
	if err != nil {
		return services.Fail(err)
	}
	return services.Ok(m)
}

// EnvGoEnvSet 写回某运行时某版本的环境变量。patch 中 value 为空表示清除该变量。
func (s *EnvironmentService) EnvGoEnvSet(runtime, version string, patch map[string]string) *services.ApiResult {
	if r := s.checkEnv(); r != nil {
		return r
	}
	if err := s.App.Env.GoEnvSet(envengine.Runtime(runtime), version, patch); err != nil {
		return services.Fail(err)
	}
	return services.Ok(nil)
}

// EnvRuntimeTasks 返回某运行时支持的「特色操作」清单（只声明有哪些，不执行）。
//
// 之所以单独一个接口而不是塞进 EnvList：任务表是静态的、与已装版本无关，
// 前端只在选中某个运行时的时候拉一次，避免每次刷新列表都多传一份。
func (s *EnvironmentService) EnvRuntimeTasks(runtime string) *services.ApiResult {
	return services.Ok(s.App.Env.TasksFor(envengine.Runtime(runtime)))
}

// EnvRunTask 执行一个特色操作并同步返回文本结果（如 npm 全局包清单、go clean -modcache）。
// 返回结构里 error 字段非空表示执行失败——此时 output 仍可能带有出错前的有效输出。
func (s *EnvironmentService) EnvRunTask(runtime, version, taskID string) *services.ApiResult {
	if r := s.checkEnv(); r != nil {
		return r
	}
	return services.Ok(s.App.Env.RunTask(envengine.Runtime(runtime), version, taskID))
}

// EnvCertStatus 返回 mkcert 一键签发的前置状态。
func (s *EnvironmentService) EnvCertStatus() *services.ApiResult {
	if r := s.checkEnv(); r != nil {
		return r
	}
	exeOK := false
	rootOK := false
	var msg string
	if _, err := s.App.Env.MkcertExe(); err == nil {
		exeOK = true
		if ok, rerr := s.App.Env.CertCARootTrusted(); rerr == nil && ok {
			rootOK = true
		}
	} else {
		msg = err.Error()
	}
	return services.Ok(map[string]interface{}{"exe": exeOK, "rootTrusted": rootOK, "message": msg})
}

// EnvCertInstallRoot 信任 mkcert 本地根 CA。
func (s *EnvironmentService) EnvCertInstallRoot() *services.ApiResult {
	if r := s.checkEnv(); r != nil {
		return r
	}
	if err := s.App.Env.CertInstallRoot(); err != nil {
		return services.FailMsg(err.Error())
	}
	return services.Ok(nil)
}

// EnvCertIssue 用 mkcert 为 hosts 一键签发本地可信证书。
func (s *EnvironmentService) EnvCertIssue(outDir, name string, hosts []string) *services.ApiResult {
	if r := s.checkEnv(); r != nil {
		return r
	}
	res, err := s.App.Env.CertIssue(outDir, name, hosts)
	if err != nil {
		return services.FailMsg(err.Error())
	}
	return services.Ok(res)
}

// projectVersionStatus 一个运行时在某个项目目录下的版本现状，供前端逐行展示。
type projectVersionStatus struct {
	Runtime   string   `json:"runtime"`
	Require   string   `json:"require"`   // 声明文件里的原始要求串，如 "^8.1"
	Source    string   `json:"source"`    // 来源文件，如 ".nvmrc"
	Matched   string   `json:"matched"`   // 匹配到的已装版本；"" = 该要求当前无对应已装版本
	Active    string   `json:"active"`    // 当前激活版本；"" = 未激活
	Installed []string `json:"installed"` // 该运行时全部已装版本，供手动改绑
}

// EnvProjectVersions 探测项目目录（及其祖先目录）内的版本声明文件——
// .nvmrc / .node-version / .php-version / .python-version / .tool-versions /
// package.json（engines/volta/devEngines 的 node）/ composer.json（require/require-dev/
// config.platform 的 php）/ go.mod / mise.toml——
// 逐条返回「要求什么版本 → 匹配到哪个已装版本 → 当前激活哪个」。
// 包管理器、锁文件、依赖目录不在这里，见 EnvProjectDeps。
//
// dir 为空、目录不存在、无任何声明文件时一律返回空数组而不是错误：
// 条目可能是网页/命令，本就没有项目目录，把"没探测到"当失败会污染调用方逻辑。
func (s *EnvironmentService) EnvProjectVersions(dir string) *services.ApiResult {
	if r := s.checkEnv(); r != nil {
		return r
	}
	hints := envengine.DetectVersionHints(dir)
	out := make([]projectVersionStatus, 0, len(hints))
	for _, h := range hints {
		st := projectVersionStatus{Runtime: string(h.Runtime), Require: h.Version, Source: h.Source}
		installs, err := s.App.Env.InstalledVersions(h.Runtime)
		if err == nil {
			st.Installed = make([]string, 0, len(installs))
			for _, ins := range installs {
				st.Installed = append(st.Installed, ins.Version)
				if ins.Active {
					st.Active = ins.Version
				}
			}
			st.Matched = envengine.MatchInstalledVersion(h.Version, st.Installed)
		}
		out = append(out, st)
	}
	return services.Ok(out)
}

// projectVersionTarget 告诉前端「这条项目要求该装/激活哪个具体版本」。
type projectVersionTarget struct {
	Version   string `json:"version"`
	From      string `json:"from"`      // installed=已装可直接激活；upstream=从上游列表挑的；spec=上游没有、按声明精确版本装
	Installed bool   `json:"installed"` // true 时前端只需切换激活，不必下载
}

// EnvProjectVersionTarget 把项目体检里的一条版本要求解析成一个具体版本号。
//
// 为什么不让前端自己算：版本声明是区间（^20.11 / >=18 / 20.x），要判断「哪个版本满足」
// 必须和体检表格用的是同一套语义，否则会出现「表格说缺 20，按钮却去装 22」。
// 优先级：已装的满足者（直接激活）→ 上游列表里的最高满足版 → 声明写死的完整版本。
func (s *EnvironmentService) EnvProjectVersionTarget(runtime, spec string) *services.ApiResult {
	if r := s.checkEnv(); r != nil {
		return r
	}
	rt := envengine.Runtime(runtime)
	if installs, err := s.App.Env.InstalledVersions(rt); err == nil {
		versions := make([]string, 0, len(installs))
		for _, ins := range installs {
			versions = append(versions, ins.Version)
		}
		if v := envengine.MatchInstalledVersion(spec, versions); v != "" {
			return services.Ok(projectVersionTarget{Version: v, From: "installed", Installed: true})
		}
	}
	// 走 RefreshVersions：体检里点「安装」是要真的把版本装上，不能按 24h 缓存挑，
	// 否则可能选中一个上游已经下架的版本（函数内部有 2 分钟节流）。
	cands := s.App.Env.RefreshVersions(rt)
	ver, from := envengine.ResolveSpecVersion(spec, cands)
	if ver == "" {
		return services.FailMsg(fmt.Sprintf("没有找到满足 %s 的可下载版本，请手动选择具体版本", spec))
	}
	return services.Ok(projectVersionTarget{Version: ver, From: from})
}

// EnvProjectDeps 只读检查项目目录（及其祖先）里 PHP / Node 生态的依赖现状：
// composer.json / composer.lock / vendor 与 package.json / packageManager / 锁文件 / node_modules。
//
// 单独成一个方法而不塞进 EnvProjectVersions：后者返回的是数组，条目编辑器
// （ItemEditor.vue）也在用，改结构会破坏它的 ProjectVersionRow；前端「检查项目」
// 面板并行调两个方法即可。纯只读，不执行任何包管理器命令。
func (s *EnvironmentService) EnvProjectDeps(dir string) *services.ApiResult {
	if r := s.checkEnv(); r != nil {
		return r
	}
	return services.Ok(envengine.DetectProjectDeps(dir))
}

// ===== 源体检 / 磁盘占用 / 镜像加速 / 终端直开 / 清单导入导出（2026-10）=====

// sourceCheckEvent 源体检的逐条事件载荷（kind=source/version 二选一）。
type sourceCheckEvent struct {
	Kind    string                        `json:"kind"` // source | version
	Source  *envengine.SourceCheck        `json:"source,omitempty"`
	Version *envengine.VersionSourceCheck `json:"version,omitempty"`
}

// EnvSourceCheck 启动一次全量下载源体检（异步）。
//
// 立即返回，逐条结果经 quickdock:env:sourcecheck 推送，结束后经
// quickdock:env:sourcecheck-done 推送汇总报告。走异步是因为一次全量体检要探测
// 50 个左右地址，同步调用会让前端卡在等待里没有任何反馈。
func (s *EnvironmentService) EnvSourceCheck() *services.ApiResult {
	if r := s.checkEnv(); r != nil {
		return r
	}
	s.checkMu.Lock()
	if s.checkRunning {
		s.checkMu.Unlock()
		return services.FailMsg("源体检正在进行中，请稍候")
	}
	s.checkRunning = true
	s.checkMu.Unlock()

	go func() {
		defer func() {
			s.checkMu.Lock()
			s.checkRunning = false
			s.checkMu.Unlock()
			if rec := recover(); rec != nil {
				if s.App.App() != nil {
					s.App.App().Event.Emit("quickdock:env:sourcecheck-done", map[string]interface{}{
						"error": fmt.Sprintf("体检异常: %v", rec),
					})
				}
			}
		}()
		// 事件推送是可观测性的关键一环：前端一旦收不到，界面表现为「全是 0」，
		// 与「后端没跑」无法区分。故这里显式记录 App 是否就绪、推了多少条。
		//
		// emit 会被 sourceCheckWorkers 个 goroutine 并发调用（每个源探完即回调），
		// 而 Wails 的事件发射器不保证可并发复用，故串行化：体检本身是网络耗时，
		// 多一层小锁的开销可以忽略。
		var emitMu sync.Mutex
		var emitted int
		emit := func(ev sourceCheckEvent) {
			app := s.App.App()
			if app == nil {
				return
			}
			emitMu.Lock()
			defer emitMu.Unlock()
			app.Event.Emit("quickdock:env:sourcecheck", ev)
			emitted++
		}
		if s.App.App() == nil {
			logger.W("[env][check] App 尚未就绪，体检结果将无法推送到前端")
		}
		report := envengine.CheckAllSources(context.Background(),
			func(it envengine.SourceCheck) {
				item := it
				emit(sourceCheckEvent{Kind: "source", Source: &item})
			},
			func(it envengine.VersionSourceCheck) {
				item := it
				emit(sourceCheckEvent{Kind: "version", Version: &item})
			})
		if app := s.App.App(); app != nil {
			app.Event.Emit("quickdock:env:sourcecheck-done", report)
			logger.I("[env][check] 事件推送完成 emitted=%d sources=%d versions=%d ok=%d mirrorOnly=%d failed=%d",
				emitted, len(report.Sources), len(report.Versions), report.OK, report.MirrorOnly, report.Failed)
		}
	}()
	return services.Ok(nil)
}

// EnvDiskUsage 统计各运行时（及各版本）的磁盘占用。
func (s *EnvironmentService) EnvDiskUsage() *services.ApiResult {
	if r := s.checkEnv(); r != nil {
		return r
	}
	return services.Ok(envengine.DiskUsage())
}

// EnvUserEnv 列出当前用户（HKCU\Environment）的全部环境变量。
//
// 这一块此前只有「激活版本时自动写入」的单向通路，界面上看不到写进去了什么——
// 用户排查「PATH 里这条 ...\go\1.27.2\bin 是谁加的」时无从下手，故补上读写接口。
// 只作用于当前用户，不动系统级（HKLM），无需管理员权限。
func (s *EnvironmentService) EnvUserEnv() *services.ApiResult {
	rep, err := envengine.UserEnvList()
	if err != nil {
		return services.Fail(err)
	}
	return services.Ok(rep)
}

// EnvUserEnvSetVar 新增/修改一条用户环境变量；value 为空表示删除。
func (s *EnvironmentService) EnvUserEnvSetVar(name, value string) *services.ApiResult {
	if err := envengine.UserEnvSetVar(name, value); err != nil {
		return services.Fail(err)
	}
	logger.I("[env][envvar] 写入用户环境变量 %s", name)
	return services.Ok(nil)
}

// EnvUserEnvDeleteVar 删除一条用户环境变量。
func (s *EnvironmentService) EnvUserEnvDeleteVar(name string) *services.ApiResult {
	if err := envengine.UserEnvDeleteVar(name); err != nil {
		return services.Fail(err)
	}
	logger.I("[env][envvar] 删除用户环境变量 %s", name)
	return services.Ok(nil)
}

// EnvUserEnvSetPath 整体重写用户 PATH 的条目列表。
func (s *EnvironmentService) EnvUserEnvSetPath(entries []string) *services.ApiResult {
	if err := envengine.UserEnvSetPath(entries); err != nil {
		return services.Fail(err)
	}
	logger.I("[env][envvar] 重写用户 PATH，共 %d 条", len(entries))
	return services.Ok(nil)
}

// mirrorKeyForRuntime 运行时 → 该运行时所用包管理器的镜像键。
//
// 只有「装完之后还要用它拉包」的运行时才有镜像项：Node 用 npm、Python 用 pip、
// PHP 用 composer、Go 用 GOPROXY。其余运行时（nginx/mysql/redis 等）没有包管理器，
// 不给入口，避免菜单里出现点了没反应的项。
func mirrorKeyForRuntime(rt string) (string, bool) {
	switch rt {
	case "node":
		return "npm", true
	case "python":
		return "pip", true
	case "composer":
		return "composer", true
	case "go":
		return "go", true
	}
	return "", false
}

// EnvMirrorState 读取某运行时对应包管理器的镜像配置现状（只读）。
func (s *EnvironmentService) EnvMirrorState(runtime string) *services.ApiResult {
	key, ok := mirrorKeyForRuntime(runtime)
	if !ok {
		return services.FailMsg(envengine.DisplayName(envengine.Runtime(runtime)) + " 没有可配置的包源镜像")
	}
	st, err := envengine.MirrorStateFor(key)
	if err != nil {
		return services.Fail(err)
	}
	return services.Ok(st)
}

// EnvMirrorToggle 切换某运行时的包源镜像（enable=false 恢复官方源）。
func (s *EnvironmentService) EnvMirrorToggle(runtime string, enable bool) *services.ApiResult {
	key, ok := mirrorKeyForRuntime(runtime)
	if !ok {
		return services.FailMsg(envengine.DisplayName(envengine.Runtime(runtime)) + " 没有可配置的包源镜像")
	}
	st, err := envengine.MirrorApplyFor(key, enable)
	if err != nil {
		return services.FailMsg(err.Error())
	}
	logger.I("[env][mirror] %s 镜像切换 enable=%v 当前=%s", key, enable, st.Current)
	return services.Ok(st)
}

// EnvGitHubAccelState 读取 GitHub 下载加速开关（影响 Release 资产是否走 gh-proxy）。
func (s *EnvironmentService) EnvGitHubAccelState() *services.ApiResult {
	return services.Ok(map[string]bool{"enabled": envengine.GitHubAccelerateEnabled()})
}

// EnvGitHubAccelSet 设置 GitHub 下载加速开关。
func (s *EnvironmentService) EnvGitHubAccelSet(enable bool) *services.ApiResult {
	if err := envengine.SetGitHubAccelerate(enable); err != nil {
		return services.Fail(err)
	}
	return services.Ok(map[string]bool{"enabled": enable})
}

// EnvManifestExport 导出当前环境清单（JSON 文本，前端保存为文件）。
func (s *EnvironmentService) EnvManifestExport() *services.ApiResult {
	if r := s.checkEnv(); r != nil {
		return r
	}
	m := envengine.BuildManifest(s.App.AppVersion, s.App.Env.List())
	return services.Ok(envengine.ManifestString(m))
}

// EnvManifestImport 导入环境清单并与本机比对。
// applyActive=true 时，对「清单要求激活且本机已装」的版本一并切换激活指向；
// 未安装的版本只报告缺失，绝不自动下载（装什么版本由用户决定）。
func (s *EnvironmentService) EnvManifestImport(data string, applyActive bool) *services.ApiResult {
	if r := s.checkEnv(); r != nil {
		return r
	}
	list := s.App.Env.List()
	report, err := envengine.CompareManifest([]byte(data), list)
	if err != nil {
		return services.Fail(err)
	}
	applied := []string{}
	warning := ""
	if applyActive {
		got, aerr := s.App.Env.ApplyManifestActive([]byte(data))
		if aerr != nil {
			// 不能整段吞掉：激活切换 / 写 PATH 失败时用户拿到的是「成功」，
			// 完全不知道哪一步没生效。沿用成功响应，加一个 warning 字段透出。
			warning = aerr.Error()
		} else {
			applied = got
		}
	}
	merged := envengine.MergeManifestNotes(s.App.Env, []byte(data))
	return services.Ok(map[string]interface{}{
		"report":        report,
		"appliedActive": applied,
		"mergedNotes":   merged,
		"warning":       warning,
	})
}

// ===== Everything 文件检索（效率工具） =====

// EnvEverythingStatus 返回 Everything 的综合四态状态（未安装 / 缺少 es.exe / 已停止 / 运行中）。
func (s *EnvironmentService) EnvEverythingStatus() *services.ApiResult {
	if r := s.checkEnv(); r != nil {
		return r
	}
	e := s.App.Env.EverythingRuntime()
	if e == nil {
		return services.FailMsg("Everything 未启用")
	}
	return services.Ok(e.EverythingStatus())
}

// EnvEverythingSearch 通过 es.exe 检索本地文件（命令面板 / MCP 复用）。
// 总开关关闭、es.exe 缺失、Everything 未运行、查询超时等全部静默降级为空结果，绝不阻塞调用方。
func (s *EnvironmentService) EnvEverythingSearch(query string, limit int, sortBy string) *services.ApiResult {
	if r := s.checkEnv(); r != nil {
		return r
	}
	// 总开关关闭时直接返回空，不触发 es.exe。
	if !envengine.FileSearchEnabled() {
		return services.Ok([]envengine.FileSearchResult{})
	}
	e := s.App.Env.EverythingRuntime()
	if e == nil {
		return services.Ok([]envengine.FileSearchResult{})
	}
	results, err := e.Search(context.Background(), query, limit, sortBy)
	if err != nil {
		// 仅参数非法（如空查询）会走到这里，正常返回错误；其余降级已在引擎内吞掉。
		return services.Fail(err)
	}
	if results == nil {
		results = []envengine.FileSearchResult{}
	}
	return services.Ok(results)
}

// EnvEverythingStart 启动 Everything.exe（外部工具，直接拉起其进程）。
func (s *EnvironmentService) EnvEverythingStart() *services.ApiResult {
	if r := s.checkEnv(); r != nil {
		return r
	}
	e := s.App.Env.EverythingRuntime()
	if e == nil {
		return services.FailMsg("Everything 未启用")
	}
	if err := e.Start(context.Background(), "", nil); err != nil {
		return services.Fail(err)
	}
	return services.Ok(nil)
}

// EnvEverythingStop 停止 Everything.exe（结束其进程）。
func (s *EnvironmentService) EnvEverythingStop() *services.ApiResult {
	if r := s.checkEnv(); r != nil {
		return r
	}
	e := s.App.Env.EverythingRuntime()
	if e == nil {
		return services.FailMsg("Everything 未启用")
	}
	if err := e.Stop(""); err != nil {
		return services.Fail(err)
	}
	return services.Ok(nil)
}

// EnvEverythingOpenDownload 打开 Everything 官网下载页（64 位安装包）。
func (s *EnvironmentService) EnvEverythingOpenDownload() *services.ApiResult {
	if err := platform.ShellOpen("https://www.voidtools.com/downloads/", ""); err != nil {
		return services.Fail(err)
	}
	return services.Ok(nil)
}

// EnvEverythingOpenCliDownload 打开 Everything CLI（es.exe）下载页，提示放入 Everything 目录或 PATH。
func (s *EnvironmentService) EnvEverythingOpenCliDownload() *services.ApiResult {
	if err := platform.ShellOpen("https://www.voidtools.com/downloads/#cli", ""); err != nil {
		return services.Fail(err)
	}
	return services.Ok(nil)
}

// EnvEverythingInstall 程序托管下载 Everything 便携版（便捷版）：按系统 32/64 位自动选包，
// 下载并解压到 QuickDock 托管目录，不再跳转到官网手动下载。
func (s *EnvironmentService) EnvEverythingInstall() *services.ApiResult {
	if r := s.checkEnv(); r != nil {
		return r
	}
	e := s.App.Env.EverythingRuntime()
	if e == nil {
		return services.FailMsg("Everything 未启用")
	}
	cb := envengine.InstallCallback{
		OnLog: func(msg string) { logger.I("[env][everything] %s", msg) },
	}
	if err := e.Install(context.Background(), "", cb); err != nil {
		return services.Fail(err)
	}
	return services.Ok(nil)
}

// EnvEverythingInstallEs 程序托管下载 es.exe 命令行工具（文件检索依赖它），落盘到 Everything 同目录。
func (s *EnvironmentService) EnvEverythingInstallEs() *services.ApiResult {
	if r := s.checkEnv(); r != nil {
		return r
	}
	e := s.App.Env.EverythingRuntime()
	if e == nil {
		return services.FailMsg("Everything 未启用")
	}
	cb := envengine.InstallCallback{
		OnLog: func(msg string) { logger.I("[env][everything] %s", msg) },
	}
	if err := e.InstallEs(context.Background(), cb); err != nil {
		return services.Fail(err)
	}
	return services.Ok(nil)
}

// EnvEverythingGetSettings 返回文件搜索相关设置（自定义安装目录 / es.exe 路径 / 总开关）。
func (s *EnvironmentService) EnvEverythingGetSettings() *services.ApiResult {
	settings := envengine.EverythingSettings{
		InstallPath:       envengine.GetEverythingInstallPath(),
		EsExePath:         envengine.GetEsExePath(),
		FileSearchEnabled: envengine.FileSearchEnabled(),
	}
	return services.Ok(settings)
}

// EnvEverythingSetSettings 写入文件搜索设置；空字符串表示恢复默认（自动探测）。
func (s *EnvironmentService) EnvEverythingSetSettings(installPath string, esExePath string, enabled bool) *services.ApiResult {
	if err := envengine.SetEverythingInstallPath(installPath); err != nil {
		return services.Fail(err)
	}
	if err := envengine.SetEsExePath(esExePath); err != nil {
		return services.Fail(err)
	}
	if err := envengine.SetFileSearchEnabled(enabled); err != nil {
		return services.Fail(err)
	}
	return services.Ok(nil)
}

// ===== OCR 文字识别（内建双引擎，不依赖 ocr-tool 插件） =====

// EnvOCRStatus 返回两引擎可用性、当前选中引擎、模型状态与下载进度。
func (s *EnvironmentService) EnvOCRStatus() *services.ApiResult {
	return services.Ok(ocr.Default.Status())
}

// EnvOCRSetEngine 切换 native / paddle，选择落 <dataDir>/ocr/settings.json。
func (s *EnvironmentService) EnvOCRSetEngine(engine string) *services.ApiResult {
	if err := ocr.Default.SetEngine(ocr.EngineID(engine)); err != nil {
		return services.Fail(err)
	}
	return services.Ok(ocr.Default.Status())
}

// EnvOCRPrepare 后台下载 PaddleOCR 模型；进度经 quickdock:env:progress 推送。
func (s *EnvironmentService) EnvOCRPrepare() *services.ApiResult {
	if !ocr.Default.Prepare() {
		return services.FailMsg("模型正在下载中，请稍候")
	}
	return services.Ok(nil)
}

// EnvOCRDeleteModels 回收约 178MB 模型目录，引擎本身保留。
func (s *EnvironmentService) EnvOCRDeleteModels() *services.ApiResult {
	if err := ocr.Default.DeleteModels(); err != nil {
		return services.Fail(err)
	}
	return services.Ok(ocr.Default.Status())
}

// EnvOCRUnload 释放已加载的 PaddleOCR 会话、归还 onnxruntime 占用的内存。
// 模型文件保留，下次识别按需重载。
func (s *EnvironmentService) EnvOCRUnload() *services.ApiResult {
	ocr.Default.Unload()
	return services.Ok(ocr.Default.Status())
}

// EnvOCRRecognize 用当前引擎识别一张本地图片，供环境管理页「测试识别」。
func (s *EnvironmentService) EnvOCRRecognize(path string) *services.ApiResult {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	res, err := ocr.Default.Recognize(ctx, path)
	if err != nil {
		return services.Fail(err)
	}
	return services.Ok(res)
}

// EnvOCROpenModelDir 在文件管理器中打开模型目录。
func (s *EnvironmentService) EnvOCROpenModelDir() *services.ApiResult {
	if err := ocr.OpenModelDir(); err != nil {
		return services.Fail(err)
	}
	return services.Ok(nil)
}

// ===== 离线语音转文字（sherpa-onnx + SenseVoice-Small-int8，全程本机） =====

// EnvASRStatus 返回运行时/模型就绪状态、资产路径与最近一次准备进度。
func (s *EnvironmentService) EnvASRStatus() *services.ApiResult {
	return services.Ok(asr.Default.Status())
}

// EnvASRPrepare 后台补齐 sherpa-onnx 便携运行时与 SenseVoice int8 模型；
// 进度经 quickdock:env:progress（runtime="asr"）推送。
func (s *EnvironmentService) EnvASRPrepare() *services.ApiResult {
	if !asr.Default.Prepare() {
		return services.FailMsg("正在准备离线语音转文字，请稍候")
	}
	return services.Ok(nil)
}

// EnvASRPrepareStream 后台补齐逐字流式中文模型（约 122MB）；
// 进度经 quickdock:env:progress（runtime="asr"）推送。
func (s *EnvironmentService) EnvASRPrepareStream() *services.ApiResult {
	if !asr.Default.PrepareStream() {
		return services.FailMsg("正在准备流式语音模型，请稍候")
	}
	return services.Ok(nil)
}

// EnvASRDeleteStreamModel 只删除流式模型目录，保留 SenseVoice 与运行时。
func (s *EnvironmentService) EnvASRDeleteStreamModel() *services.ApiResult {
	asr.Default.StopResident()
	if err := asr.Default.DeleteStreamModel(); err != nil {
		return services.Fail(err)
	}
	return services.Ok(asr.Default.Status())
}

// EnvASRDeleteRuntime 删除 sherpa-onnx 运行时目录，保留模型。
func (s *EnvironmentService) EnvASRDeleteRuntime() *services.ApiResult {
	asr.Default.StopResident()
	if err := asr.Default.DeleteRuntime(); err != nil {
		return services.Fail(err)
	}
	return services.Ok(asr.Default.Status())
}

// EnvASRDeleteModels 删除 SenseVoice 模型目录（约 229MB），保留运行时。
func (s *EnvironmentService) EnvASRDeleteModels() *services.ApiResult {
	asr.Default.StopResident()
	if err := asr.Default.DeleteModels(); err != nil {
		return services.Fail(err)
	}
	return services.Ok(asr.Default.Status())
}

// EnvASROpenDir 在文件管理器中打开资产目录。
func (s *EnvironmentService) EnvASROpenDir() *services.ApiResult {
	dir := asr.Default.BaseDir()
	if err := os.MkdirAll(dir, 0755); err != nil {
		return services.Fail(err)
	}
	if err := platform.ShellOpen(dir, ""); err != nil {
		return services.Fail(err)
	}
	return services.Ok(nil)
}

// EnvASRTranscribeFile 用本机 sherpa-onnx-offline 识别一个 WAV 文件，供环境管理页「测试识别」。
func (s *EnvironmentService) EnvASRTranscribeFile(path string) *services.ApiResult {
	text, err := asr.Default.TranscribeFile(context.Background(), path)
	if err != nil {
		return services.Fail(err)
	}
	return services.Ok(text)
}
