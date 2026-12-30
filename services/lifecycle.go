package services

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"quickdock/internal/credentials"
	"quickdock/internal/db"
	"quickdock/internal/lock"
	"quickdock/internal/logger"
	"quickdock/internal/module"
	"quickdock/internal/platform"

	"github.com/wailsapp/wails/v3/pkg/application"
)

// ServiceStartup 应用启动时调用（v3 生命周期）
func (a *AppService) ServiceStartup(ctx context.Context, options application.ServiceOptions) error {
	startupAt := time.Now()
	// 创建剪贴板监听上下文，用于管理剪贴板处理 goroutine 的生命周期
	a.ClipboardCtx, a.ClipboardCancel = context.WithCancel(ctx)
	dbDir := platform.DefaultDataDir()
	os.MkdirAll(dbDir, 0755)
	dbPath := filepath.Join(dbDir, "quickdock.db")
	openStart := time.Now()
	database, err := db.Open(dbPath)
	if err != nil {
		logger.E("[db] 打开失败 path=%s 耗时=%v: %v", dbPath, time.Since(openStart).Round(time.Millisecond), err)
		return err
	}
	a.DB = database
	// 全局退出通道：模块化之后大多数循环用自己的通道，这个留给尚未迁移的循环，
	// 同时保证 StopSchedulers 的兜底分支不会因为 nil 提前返回。
	// 以前由 StartReminderScheduler 顺手创建，现在那个函数走 StartModule 了。
	a.schedulerQuit = make(chan struct{})
	// AI 目录搬到 ai/ 之后（platform.MigrateAILayout 在启动最早期做），
	// 库里存着的老路径要跟着改：图片相对路径、后台任务日志、无目录任务的 cwd。
	// 放在这里是因为改 SQL 必须先有连接；必须早于任何 AI 读取，否则首屏读到的
	// 还是「文件已搬走、路径还在旧位置」的记录。幂等，每次启动跑一遍。
	if n, rerr := database.RewriteAIPaths(dbDir); rerr != nil {
		logger.W("[db][ai] 改写 AI 目录路径失败: %v", rerr)
	} else if n > 0 {
		logger.I("[db][ai] 已把 %d 行记录里的 AI 路径改写到 ai/ 布局", n)
	}
	// 网页条目的图标是后台抓的（见 db.fillItemIconAsync）：抓回来通知渲染进程
	// 就地换图标，用户不必刷新才能看到。db 不认识 Wails 事件，故由这里注入。
	db.ItemIconUpdatedHook = func(itemID, icon string) {
		if app := a.App(); app != nil {
			app.Event.Emit("quickdock:item:icon", map[string]string{"id": itemID, "icon": icon})
		}
	}
	// 启动锁：在 DB 就绪后立刻载入密码哈希并置锁定态。必须早于任何窗口内容
	// 渲染完成——前端首次 LockStatus 查询要拿到真实状态，否则会有一瞬解锁界面。
	lock.Init(database)
	// 密码库：只绑库引用，不加载密钥（首次读写时才唤起 DPAPI）。
	// 必须紧跟 lock.Init —— 锁定联动依赖两者都已就绪。
	credentials.Init(database)
	// 合并原「正在打开」+「已打开」两条：成功路径只留一条，带上路径与耗时（迁移耗时是大头）
	logger.I("[db] 已就绪 path=%s 耗时=%v", dbPath, time.Since(openStart).Round(time.Millisecond))

	// 外键约束是本项目数据一致性的前提（级联删除全靠它），只在异常时告警。
	// 原实现把 foreign_keys=1 当常态信息逐次打印，属于噪音。
	if fkRow, ferr := database.QueryOne("PRAGMA foreign_keys"); ferr != nil {
		logger.W("[db] PRAGMA foreign_keys 检查失败: %v", ferr)
	} else if v := fmt.Sprint(fkRow["foreign_keys"]); v != "1" {
		logger.W("[db] PRAGMA foreign_keys = %s（期望 1）：级联删除与约束校验将失效", v)
	}

	// 工作空间已从产品里移除，启动时不再预建任何空间行：
	// scenes/collections/items 的 workspace_id 是 NOT NULL 外键，需要一行宿主，
	// 由 db.defaultWorkspaceID 在「第一次创建」时按需补建（那一行不出现在任何界面上）。

	if err := a.DB.EnsureDefaultTools(); err != nil {
		logger.W("QuickDock: 默认工具初始化失败: %v", err)
	}

	// 浏览器扩展的本地 API（127.0.0.1:9240）。
	// 启动失败只降级：应用内密码库照常可用，只是扩展连不上——
	// 这个取舍比「端口被占就启动不了应用」好得多。
	if a.StartCredentialAPIFn != nil {
		a.StartCredentialAPIFn()
	}

	// 清理过期剪贴板条目（后台执行：大批量删除可能耗时数百毫秒~数秒，
	// 放启动主路径会拖慢首屏；DB 在本函数开头已打开，goroutine 内访问安全）。
	go func() {
		defer func() {
			if r := recover(); r != nil {
				logger.LogPanic("lifecycle.go", r)
				logger.E("QuickDock: 剪贴板过期清理 goroutine panic: %v", r)
			}
		}()
		days, _ := a.DB.GetClipboardRetentionDays()
		count, imgs, err := a.DB.DeleteExpiredClipboardEntries(days)
		if err != nil {
			logger.W("QuickDock: 剪贴板过期清理失败: %v", err)
		} else if count > 0 {
			// 图片文件同步清理：只删库会让截图目录无限增长，而用户完全无感
			files := RemoveClipboardImages(imgs)
			logger.I("QuickDock: 已清理 %d 条过期剪贴板记录（含 %d 张图片）", count, files)
		}
		// 回收站过期清理与剪贴板同一趟做掉：都是「启动时扫一遍、平时不打扰」的
		// 低频维护，再起一个 goroutine 只是多一份 panic 兜底要维护。
		//
		// 为什么必须在启动时清而不是删除时清：墓碑是唯一会「只增不减」的表
		// （存整行快照，一条对话的墓碑含它全部消息）。若等用户下次删除才顺便清，
		// 一个不再删东西的老库就永远不会清，正好是最需要清的那种库。
		//
		// 顺序要紧：先把即将过期的 AI 任务产物清掉，再批量删墓碑。反过来做的话，
		// 墓碑没了就不知道那些任务目录 / 工作区属于谁，产物会变成永久孤儿。
		PurgeExpiredAITombstoneArtifacts(a, db.TombstoneMaxAgeDays)
		if purged, perr := a.DB.PurgeExpiredTombstones(db.TombstoneMaxAgeDays); perr != nil {
			logger.W("QuickDock: 回收站过期清理失败: %v", perr)
		} else if purged > 0 {
			logger.I("QuickDock: 已清理 %d 条超过 %d 天的回收站记录", purged, db.TombstoneMaxAgeDays)
		}
		// 软删监控不进 tombstones，按同一口径单独清一遍；否则「30 天回收站」
		// 只对半个回收站生效，另一半会一直占着 monitors 表与日志文件。
		if purged, perr := a.DB.PurgeExpiredDeletedMonitors(db.TombstoneMaxAgeDays); perr != nil {
			logger.W("QuickDock: 监控回收站过期清理失败: %v", perr)
		} else if purged > 0 {
			logger.I("QuickDock: 已清理 %d 条超过 %d 天的监控回收站记录", purged, db.TombstoneMaxAgeDays)
		}
		// AI 编辑快照（回滚点）同一趟清：行在库里、文件在数据目录，两处都要删，
		// 而「只有 services/ai 知道目录布局」——所以走注入的函数而不是在这里写逻辑。
		if a.PurgeAICheckpointsFn != nil {
			a.PurgeAICheckpointsFn()
		}
		// AI 后台任务同一趟清：过期的日志文件连同库行一起删，顺便把上次
		// 被强杀时留下的 running 行改成 killed（否则模型查到 running 会一直等）。
		if a.PurgeAIJobsFn != nil {
			a.PurgeAIJobsFn()
		}
	}()

	// 注入插件 Host API 真实实现（剪贴板/通知/对话框/HTTP/存储）
	// 必须早于内置插件安装与启动，否则先跑起来的插件调用会撞上"未知的 host 方法"
	// 实现在 services/plugin 包，经注入式回调调用以避免 services ↔ 子包循环依赖
	if a.RegisterPluginHostFn != nil {
		a.RegisterPluginHostFn()
	}

	// 扫描并加载插件：只加载数据库中 enabled=1 的插件。改为后台 goroutine——
	// 此前 DiscoverAndLoad 内部 wg.Wait() 会阻塞本函数（=阻塞主窗口显示）：native 插件的
	// initialize 握手最坏 15s+，一次 http-client 握手超时曾把单次启动拖到 34s。挪到后台后
	// 首屏立即可用，插件随后在后台加载，首次使用时经 EnsureLoaded 惰性拉起。
	// 必须晚于 DB 就绪、Host API 注入与内置插件安装——否则未注册 / 刚安装的插件漏加载，
	// 或 native 插件启动即回调未注入的 host 方法撞「未知方法」。
	if a.PluginMgr != nil {
		enabledIDs, err := a.DB.ListEnabledPlugins()
		if err != nil {
			logger.W("QuickDock: 读取已启用插件列表失败，本次跳过插件加载: %v", err)
		} else {
			enabledSet := make(map[string]bool, len(enabledIDs))
			for _, id := range enabledIDs {
				enabledSet[id] = true
			}
			logger.I("QuickDock: 数据库已启用插件 %d 个，转入后台加载", len(enabledSet))
			go func() {
				defer func() {
					if r := recover(); r != nil {
						logger.LogPanic("lifecycle.go", r)
						logger.E("QuickDock: 插件后台加载 goroutine panic: %v", r)
					}
				}()
				if err := a.PluginMgr.DiscoverAndLoad(func(id string) bool { return enabledSet[id] }); err != nil {
					logger.W("QuickDock: 插件扫描加载失败（非关键）: %v", err)
				} else {
					logger.I("QuickDock: 插件后台加载完成")
				}
			}()
		}
	}

	// 设置全局 App 引用（供 SetClipboardText 等函数使用）
	AppRef.Store(a.app)

	// —— 启动耗时打点 ——
	//
	// Wails v3 的 Run 是「先串行跑完所有 ServiceStartup，再 Run 窗口」（见框架
	// application.go：startup() 里 for services 逐个 startupService，之后才跑
	// pendingRun 里的窗口）。也就是说本函数里每一毫秒的同步耗时都会原样加到首屏上。
	// 现场日志里「进程启动 → 主窗口就绪」在 3.3s~9s 之间大幅波动（11-24 有 4 次
	// 撞满 8s 兜底），而旧日志只有 DB 打开一处耗时，剩下几秒无从归因。
	//
	// 这里按阶段各记一笔：下次启动看日志就能直接读出「哪一段吃掉了时间」，
	// 不必再靠代码猜。定位到具体段之后再优化，避免对着空气做微优化。
	stageAt := startupAt
	stage := func(name string) {
		logger.I("[启动] %s 耗时=%v", name, time.Since(stageAt).Round(time.Millisecond))
		stageAt = time.Now()
	}

	// 启动剪贴板捕获工作协程：WM_CLIPBOARDUPDATE 回调只置信号，读取/解析/入库都在
	// 这条协程上做（详见 clipboard_sys.go 的 startClipboardWorker）。必须早于
	// StartHotkeyListenerFn——监听一旦启动就会立刻收到变更通知。
	a.startClipboardWorker(a.ClipboardCtx)
	stage("剪贴板工作协程")

	// 启动全局快捷键和系统托盘（由 main 包注入的回调）
	a.Flags.Main.Store(true)
	if a.StartHotkeyListenerFn != nil {
		a.StartHotkeyListenerFn(a.app, a)
	}
	stage("托盘与全局热键")

	// 后台模块统一按持久化开关拉起：用户关掉的模块这次真的不启动。
	//
	// 启动顺序由 moduleBootOrder 决定（脚本运行时必须早于定时任务），不是这里的
	// 书写顺序。兜底分支保留旧的「全启」行为：万一注入缺失，宁可多跑几个循环，
	// 也不要因为一个接线错误让后台功能整体消失——那是最难排查的一类故障。
	if a.StartEnabledModulesFn != nil {
		a.StartEnabledModulesFn()
	} else {
		a.StartReminderScheduler()
		if a.StartScriptRuntimeFn != nil {
			a.StartScriptRuntimeFn()
		}
		a.StartScheduleRunner()
		a.StartMonitorChecker()
		if a.StartBookmarkHealthFn != nil {
			a.StartBookmarkHealthFn()
		}
		if a.StartFeedSchedulerFn != nil {
			a.StartFeedSchedulerFn()
		}
		if a.StartUpdateCheckerFn != nil {
			a.StartUpdateCheckerFn()
		}
	}
	stage("后台模块")

	if a.StartMailCheckFn != nil && a.schedulerQuit != nil {
		a.RunInScheduler(func() { a.StartMailCheckFn(a.schedulerQuit) })
	}

	// dsh web 自动启动：QuickDock 起来后延迟 5s 在后台拉起 dsh 服务（默认开启，
	// 可在「环境管理 → DeepSeek Harness」用开关关闭）。只起服务不开窗口，用户点侧边栏 dsh
	// 时 OpenDSHWindow 直接复用。失败静默（如未安装/运行环境未就绪），不打扰 UI。
	if a.DSH != nil && a.dshAutoStartEnabled() {
		go func() {
			defer func() {
				if r := recover(); r != nil {
					logger.LogPanic("lifecycle.go", r)
					logger.E("QuickDock: dsh 自动启动 goroutine panic: %v", r)
				}
			}()
			time.Sleep(5 * time.Second)
			if a.DSH.Running() {
				return // 已有服务（复用外部 dsh / 启动极快），无需再拉
			}
			if _, err := a.DSH.Start(); err != nil {
				logger.W("QuickDock: dsh 自动启动失败: %v", err)
			}
		}()
	}

	// 总账：Wails v3 要等本函数返回才 Run 窗口，所以这个数就是首屏延迟里
	// 属于「Go 侧同步初始化」的那一份。剩下的（WebView2 进程 + 前端 bundle）
	// 由 main.go 的「进程启动 → 就绪」端到端日志给出，两者相减即框架与渲染层开销。
	logger.I("[启动] ServiceStartup 结束，Go 侧同步初始化总耗时=%v（此后框架才 Run 窗口）",
		time.Since(startupAt).Round(time.Millisecond))

	return nil
}

// ServiceShutdown 应用退出时调用（v3 生命周期）
//
// 退出是全应用最容易「静默卡死 / 留下孤儿进程」的链路：插件子进程、env 服务、
// dsh 进程都不随宿主自动结束。此处按阶段记录耗时，出问题时能直接看出卡在哪一步。
func (a *AppService) ServiceShutdown() error {
	exitStart := time.Now()
	mark := exitStart
	logger.I("[退出] 开始清理：插件=%v 插件窗口=%v 本地服务=%v dsh=%v 调度器=%v",
		a.PluginMgr != nil, a.PluginWindowMgr != nil, a.Env != nil, a.DSH != nil, a.schedulerQuit != nil)

	// 第一件事是停掉本地服务自愈看门狗：它按固定间隔巡检「已开启但没在跑」的服务，
	// 若留到 StopAll 之后还活着，刚停掉的服务会被重新拉起，退出清理白做一半。
	if a.EnvWatchdogCancel != nil {
		a.EnvWatchdogCancel()
	}
	// 版本列表后台刷新同样要停：它的拉取最长 30s，退出后继续跑只会在
	// 已关闭的数据目录/网络上白耗一次，还会拖住进程退出。
	// 走 StopModule 而不是单独的取消函数：env 已经是普通后台模块，
	// 用户开关与退出清理共用同一条通道。
	a.StopModule(module.Env)

	// 先停止所有插件并关闭插件窗口，避免它们在 DB 关闭后仍尝试写入，
	// 导致 panic 或数据丢失（原顺序先关 DB，而插件子进程/goja 仍在运行）。
	// 注意：main.go 的退出回调也会调用一次 ShutdownAll/CloseAll；此处为 v3 生命周期主路径，
	// 二者互为安全网，ShutdownAll/CloseAll 幂等，重复调用无副作用（详见 main.go 退出清理注释）。
	if a.PluginMgr != nil {
		a.PluginMgr.ShutdownAll()
	}
	if a.PluginWindowMgr != nil {
		a.PluginWindowMgr.CloseAll()
	}
	logger.I("[退出] 插件与插件窗口已关闭 耗时=%v", time.Since(mark).Round(time.Millisecond))
	mark = time.Now()

	// 停止本会话拉起的 env 服务（redis / caddy / nginx / php-cgi ...）。它们是独立子进程，
	// 不随宿主退出而结束——不主动停就会变成孤儿。放在插件之后：插件运行期可能仍要用到这些服务。
	// 与 main.go 的退出清理互为安全网，StopAllOnExit 幂等，重复调用无副作用。
	if a.Env != nil {
		a.Env.StopAllOnExit()
	}
	// AI 起的后台任务同样是独立进程组，不主动杀就会留下占用端口的孤儿
	// ——而用户完全看不出是谁占的（见 StopAIJobsFn 的说明）。
	if a.StopAIJobsFn != nil {
		a.StopAIJobsFn()
	}
	// 自动更新定时循环同理：给退出信号再关 DB，避免它把检查结果写进已关闭的库
	if a.StopUpdateCheckerFn != nil {
		a.StopUpdateCheckerFn()
	}
	// 外部 MCP server 的 stdio 子进程同理：它们是 server 的宿主进程，
	// 退出时一起收掉（HTTP client 无进程，Close 是 no-op）。
	if a.ShutdownExtAIFn != nil {
		a.ShutdownExtAIFn()
	}
	// 密码库的本地 API 是监听套接字，不关会留下一个「进程已退、端口还占着」的假象，
	// 下次启动被动换端口，扩展就要重新配对。
	if a.StopCredentialAPIFn != nil {
		a.StopCredentialAPIFn()
	}
	// 停止 dsh 子进程（若正在运行），防止残留 Node 占用端口
	if a.DSH != nil {
		a.DSH.Stop()
	}
	logger.I("[退出] 本地服务与 dsh 已停止 耗时=%v", time.Since(mark).Round(time.Millisecond))
	mark = time.Now()

	// 先停三个常驻调度 goroutine（提醒/定时任务/网站监控），并等它们真正收尾。
	//
	// 只 close 通道是不够的：循环本体收到信号会立即返回，但此前派生的执行协程
	// 仍在访问 DB。DB 一关，它们写回执行结果就全部静默失败——用户看到的是
	// 「任务跑了，结果没记」。故必须 waitForSchedulers() 之后再 Close。
	if a.schedulerQuit != nil {
		a.StopSchedulers()
		a.waitForSchedulers()
	}
	// 取消剪贴板监听上下文，终止正在进行的剪贴板处理 goroutine
	if a.ClipboardCancel != nil {
		a.ClipboardCancel()
	}
	// 最后关闭数据库
	if a.DB != nil {
		a.DB.Close()
	}
	logger.I("[退出] 调度器/剪贴板/数据库已停止 耗时=%v；清理总耗时=%v",
		time.Since(mark).Round(time.Millisecond), time.Since(exitStart).Round(time.Millisecond))
	return nil
}
