package ai

// 模型 fallback 链：档案内主模型失败时自动切换到下一个模型继续回答。
//
// 背景：一个档案 = 一次「服务商接入」（baseURL + key），下面挂多个模型。主模型
// 限流（429）、网关抖动（5xx）、连接失败、空闲超时——这些与「用户要问什么」无关，
// 换同一接入下的另一个模型往往就能继续，打断一次几分钟的对话只为换模型不值得。
//
// 刻意的边界：
//   - 只在**零输出**时切换。正文开始流出后再失败（半截回答）绝不能重发——用户会
//     看到同一段话说两遍，宁可把半截留着按中断处理；
//   - 只在同一档案（同一 baseURL + key）内切换：跨档案 fallback 意味着「价格/额度
//     都不在用户预期内」，那是用户该显式配置的降级链，不是软件自作主张；
//   - 鉴权失败（401/403）不切换：换模型解决不了 key 无效，只会多打几次失败请求；
//   - 用户取消（点停止）不切换：重试循环里的同一条铁律，fallback 无权破坏。

import (
	"context"
	"errors"
	"strings"
	"time"

	"quickdock/internal/logger"
)

// aiFallbackMax 最多往后切几个模型。档案里挂十个模型全挂时，连打十次失败请求
// 只会让用户等得更久；三个备选还都不可用，大概率是接入本身挂了。
const aiFallbackMax = 3

// aiFallbackChainBudget 整条 fallback 链的首字前等待预算。
//
// 每个候选内部有自己的 180s 空闲看门狗 + 重试退避，四个候选串行的最坏等待
// 是十几分钟——用户看到的「假死」。预算卡在「要不要再试下一个候选」的
// 决策点：候选 0 已经耗掉大半预算时，后面的备选就不值得再排队了。
// 注意它不派生 ctx——已开流的那一路绝不能被预算掐死在半截。
const aiFallbackChainBudget = 4 * time.Minute

// aiUpstreamError 上游请求失败（响应头阶段），带状态码供 fallback 判定。
//
// 为什么不用字符串解析错误文案：文案是给人看的，会随手改；判定必须锚在
// 结构化的字段上。Status=0 表示网络层失败（连接被拒、空闲超时）。
type aiUpstreamError struct {
	Status int
	Err    error
}

func (e *aiUpstreamError) Error() string { return e.Err.Error() }
func (e *aiUpstreamError) Unwrap() error { return e.Err }

// aiFallbackEligible 这条失败是否值得换下一个模型再试。
func aiFallbackEligible(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	var ue *aiUpstreamError
	if errors.As(err, &ue) {
		switch ue.Status {
		case 0:
			return true // 网络层失败 / 空闲超时
		case 401, 403:
			return false // 鉴权问题，同档案内换模型没有意义
		default:
			return true // 429 / 5xx / 400 / 404（模型不存在）…都值得换一个试试
		}
	}
	return false
}

// fallbackModelsOf 档案里可作备选的模型条目（排除当前选中的），最多 aiFallbackMax 个。
func fallbackModelsOf(cfg AIProfile) []AIModelEntry {
	if len(cfg.Models) < 2 {
		return nil
	}
	cur := strings.TrimSpace(cfg.ModelID)
	if cur == "" {
		cur = strings.TrimSpace(cfg.Model)
	}
	out := make([]AIModelEntry, 0, aiFallbackMax)
	for _, m := range cfg.Models {
		id := strings.TrimSpace(m.ID)
		if id == "" || id == cur {
			continue
		}
		out = append(out, m)
		if len(out) >= aiFallbackMax {
			break
		}
	}
	return out
}

// withModelEntry 把「这一轮用哪个模型」落到档案副本上。
//
// Model 与 ModelID 一起写：activeModelEntry 按 ModelID 精确匹配 Models 里的
// 条目，只有这样才能让备选模型自己的推理档位/上下文窗口声明生效。
// 返回副本而不是就地改：档案是全局共享缓存，一次 fallback 不能污染下一次提问。
func withModelEntry(cfg AIProfile, e AIModelEntry) AIProfile {
	cfg.Model = e.ID
	cfg.ModelID = e.ID
	return cfg
}

// fallbackNoticeFn 一次模型切换**成功**后的回调（对话路径接 SSE，其余路径静默记日志）。
//
// 必须在备选模型真的出了结果之后再调：先斩后奏的通知（宣布切到 B，
// B 又失败切 C）发出的第一条从未成立，用户看到的提示与实际不符。
type fallbackNoticeFn func(from, to string)

type fallbackNoticeKey struct{}

func withFallbackNotice(ctx context.Context, fn fallbackNoticeFn) context.Context {
	if ctx == nil || fn == nil {
		return ctx
	}
	return context.WithValue(ctx, fallbackNoticeKey{}, fn)
}

func notifyFallback(ctx context.Context, from, to string) {
	logger.I("[ai] 已切换到备选模型 %s 继续本次回答（原模型 %s）", to, from)
	if fn, _ := ctx.Value(fallbackNoticeKey{}).(fallbackNoticeFn); fn != nil {
		fn(from, to)
	}
}
