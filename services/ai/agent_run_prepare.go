package ai

import (
	"context"
	"os"
	"strings"
	"time"

	"quickdock/internal/db"
	"quickdock/internal/fsguard"
	"quickdock/internal/logger"
)

// runAgentBuiltin 前置阶段的解析结果。
type runAgentInput struct {
	cfg        AIProfile
	mode       string
	message    string
	permission string
	imagesJSON string
}

// prepareRunInput 校验本轮请求、解析模型档案、权限口径与图片载荷。
// 错误经 sink 回传前端；调用方只需把返回的 error 写入 res.Err。
// 从 runAgentBuiltin 抽出：这一阶段无 defer、无循环控制流，边界独立。
func (a *AIService) prepareRunInput(
	ctx context.Context, req AgentRunReq, convID string, sink EventSink,
) (runAgentInput, error) {
	var out runAgentInput
	mode := strings.TrimSpace(req.Mode)
	message := strings.TrimSpace(req.Message)
	// 权限口径在这里归一一次：后面建会话、回写、建闸门都用这一个值，
	// 免得「库里存 full、闸门却按默认问」这种两处各算一遍的老毛病。
	permission := aiNormalizePermission(req.Permission)

	// 模型跟着这条任务走：优先本次请求，其次会话上存过的，最后才是全局激活项。
	// 全局那份仍然有用——插件、SSH 屏显、摘要压缩这些没有模型选择器的入口靠它，
	// 且用户最后一次主动选的模型会写回它（见 AISetConversationProfile）。
	profileStart := time.Now()
	cfg, okp := a.aiProfileForRun(req.ProfileID, convID)
	addRunTiming(ctx, "profile", time.Since(profileStart))
	if !okp || (cfg.APIKey == "" && profileNeedsKey(cfg)) {
		// 用户报「AI 不回话」时，最常见原因就是没配 Key；这条必须留痕。
		logger.W("[ai] 请求被拒：未配置 API Key（conv=%s mode=%s provider=%s base=%s）", convID, mode, cfg.Provider, cfg.BaseURL)
		sink.Event("error", aiEvent("", aiEvtKeyMissing, nil, "请在设置中配置 API Key"))
		return out, errNoAPIKey
	}
	// 纯图片提问（“这张图里有什么”）是合法场景：文字为空但有图片时放行。
	if message == "" && len(req.Images) == 0 {
		sink.Event("error", aiEvent("", aiEvtEmptyMessage, nil, "消息为空"))
		return out, errEmptyMessage
	}
	if mode != "" && aiModePrompts[mode] == "" {
		// 传了不认识的模式：回落 chat 而不是拒绝——模式只是提示词分支，
		// 为它中断一次对话不值得。
		mode = "chat"
	}

	// 图片闸门 + 落盘：按档案声明的 imageInput 能力校验（见 ai_image.go），
	// 本地图写盘后只把路径引用带去上下文。放在建会话之前——图片不合法时
	// 不该先留下一个空会话。
	imagesJSON, err := a.prepareChatImages(cfg, req.Images)
	if err != nil {
		logger.W("[ai] 图片校验失败 conv=%s: %v", convID, err)
		sink.Event("error", map[string]any{"message": err.Error()})
		return out, err
	}

	out.cfg, out.mode, out.message, out.permission, out.imagesJSON = cfg, mode, message, permission, imagesJSON
	return out, nil
}

// resolveRunCwd 解析并回写本轮工作目录：
// 请求目录 → 会话/空间目录 → 任务专属目录 → Worktree → 解引用归一化，
// 并失效授权目录缓存。子 agent（Fresh）只做存在性兜底，不回写父会话。
// 从 runAgentBuiltin 抽出：这一阶段只读写 DB 与局部变量，无 defer、无早退。
func (a *AIService) resolveRunCwd(req AgentRunReq, conv *db.AIConversation, convID string) string {
	// 工作目录：请求里带了就以它为准（用户刚在界面上切的），并写回会话；
	// 没带就沿用这个会话上次绑定的。绑在会话上而不是全局，是因为同时开两个
	// 项目对话是常态，而「在哪个目录里干活」必须跟着对话走。
	//
	// 目录不存在（用户删了/盘拔了）时不报错中断，而是当作未绑定：
	// 拿一个不存在的目录去调工具，会得到一堆「找不到文件」，用户根本看不出根因在这儿。
	cwd := strings.TrimSpace(req.Cwd)
	if req.Fresh {
		// 子 agent：目录由父级解析并校验过（见 resolveSubAgentCwd），这里只做存在性兜底。
		// 不回退到会话/空间：那会让它跑到父级没授权的目录里。目录不可用就按未绑定处理，
		// 写操作会在工具层被拒绝——比悄悄换个目录去写安全。
		if cwd != "" {
			if st, serr := os.Stat(cwd); serr != nil || !st.IsDir() {
				logger.W("[ai] 子 agent 的工作目录不可用 conv=%s cwd=%s: %v", convID, cwd, serr)
				cwd = ""
			}
		}
	} else if cwd != "" {
		if st, serr := os.Stat(cwd); serr != nil || !st.IsDir() {
			logger.W("[ai] 请求里的工作目录不可用，忽略 conv=%s cwd=%s: %v", convID, cwd, serr)
			cwd = ""
		}
	}
	// 绑定回写与空间回退都只对顶层执行：子 agent 的目录已经定了，改会话上的 cwd
	// 会让「用户下次打开这条对话」莫名其妙换到子 agent 的目录去。
	if !req.Fresh && cwd != "" && conv.Cwd != cwd {
		if err := a.App.DB.SetAIConversationCwd(convID, cwd); err != nil {
			logger.W("[ai] 保存会话工作目录失败 conv=%s: %v", convID, err)
		}
	} else if !req.Fresh && cwd == "" {
		// 任务自己没绑目录时回退到空间的目录。换项目改空间一处即可，
		// 不必逐条任务改；这也是空间存在的意义。
		fallback := strings.TrimSpace(conv.Cwd)
		if fallback == "" && strings.TrimSpace(conv.SpaceID) != "" {
			if sp, serr := a.App.DB.GetAISpace(conv.SpaceID); serr == nil && sp != nil {
				fallback = strings.TrimSpace(sp.Cwd)
			}
		}
		// 连空间都没有：给这个任务分配一个专属目录，AI 生成的文件有地方放。
		// 没有目录 = 写操作全被白名单拒绝，模型只能干瞪眼。
		if fallback == "" {
			fallback = a.ensureTaskDir(convID)
		}
		cwd = fallback
		if cwd != "" {
			if st, serr := os.Stat(cwd); serr != nil || !st.IsDir() {
				logger.W("[ai] 会话/空间绑定的工作目录已不可用，本次按未绑定处理 conv=%s cwd=%s", convID, cwd)
				cwd = ""
			}
		}
	}

	// 隔离工作区：勾了 Worktree 就把 cwd 换成这个任务专属的 git worktree，
	// 原工程目录一个字节都不动。已有工作区时这里只是「续用」。
	//
	// 放在 cwd 回写之后：回写已经把「用户选的目录」记成会话 cwd（那是工作区的来源），
	// 这里再用工作区路径覆盖一次。两次写的都是真实状态，只是先后有依赖。
	if !req.Fresh && strings.TrimSpace(cwd) != "" {
		if wt := a.applyWorktree(conv, cwd, req.Worktree, req.WorktreeBranch); wt != cwd {
			cwd = wt
			if err := a.App.DB.SetAIConversationCwd(convID, cwd); err != nil {
				logger.W("[ai] 保存工作区为会话目录失败 conv=%s: %v", convID, err)
			}
		}
	}

	// A1 工作目录收口（第一步）：解引用归一化。
	//
	// 前端用系统目录选择器选的目录可能含软链或 Windows 8.3 短名，而 fsguard 判
	// 白名单时一律先解引用到真实路径（见 fsguard.clean / normalizeRoots）。若这里
	// 把原始串当 scope 记下去，同一目录会出现「白名单里是真实路径、scope 是短名」
	// 的口径漂移：轻则 within() 判越界、读写被拒，重则软链指向白名单外时绕过判定。
	// 归一化后 scope / 写回会话的值与白名单口径一致。
	//
	// 只解引用已存在的段（ResolveExisting），新建目录的尾段会保留——这与 fsguard
	// 对「还不存在的文件」的解析方式一致。只在目录存在时做，空串保持空串。
	if !req.Fresh {
		if normalized := normalizeRunCwd(cwd); normalized != cwd {
			cwd = normalized
			if err := a.App.DB.SetAIConversationCwd(convID, cwd); err != nil {
				logger.W("[ai] 保存归一化后的工作目录失败 conv=%s: %v", convID, err)
			}
		}
		// 本轮绑定过工作目录：丢掉授权目录缓存，让紧随其后的工具调用立刻看到新目录可写。
		// 缓存 TTL 3 秒，不失效的话，「新建任务→马上让 AI 写文件」或刚把某目录设为工作目录
		// 的头几次调用会拿到旧白名单而报越界。顶层每轮最多失效一次，代价只是一次库查询，
		// 与它守护的「写操作被误拒/被绕过」相比可以忽略。
		if strings.TrimSpace(cwd) != "" {
			fsguard.InvalidateRoots()
		}
	}
	return cwd
}
