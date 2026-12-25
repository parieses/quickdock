package ai

// 模型能力快照：按「provider/model → [上下文窗口, 输出上限]」补齐窗口判定。
//
// 数据源与 pricing/prices.json 相同（models.dev/api.json 的 limit.context /
// limit.output），在同一次刷新里产出，内嵌进程序、不依赖运行时联网。
//
// 为什么单独存一份：价格表刷新时按「输入/输出不同时为 0」过滤过，而窗口
// 信息对免费模型、未收录价格的模型同样有效——实测 10636 条带 context 的
// 记录里有 842 条没有价格，正好是「没价格表就猜 128K」的主要来源。
//
// 查表顺序：精确 provider/model → 剥掉渠道前缀后的裸模型名。窗口是模型
// 自身能力，跨渠道基本一致；价格才必须按渠道精确匹配，两者不冲突。

import (
	_ "embed"
	"encoding/json"
	"strings"
	"sync"
)

//go:embed pricing/caps.json
var capsSnapshot []byte

// capsSnapshotDoc 能力快照文件结构（与 prices.json 同风格，数组压缩体积）。
type capsSnapshotDoc struct {
	At string            `json:"at"`
	C  map[string][2]int `json:"c"`
}

var (
	capsOnce    sync.Once
	capsTbl     map[string][2]int // 精确 provider/model
	capsBareTbl map[string][2]int // 去掉 provider 前缀的裸模型名
)

func initCapsSnapshot() {
	capsTbl = map[string][2]int{}
	capsBareTbl = map[string][2]int{}
	var doc capsSnapshotDoc
	if json.Unmarshal(capsSnapshot, &doc) != nil {
		return
	}
	capsTbl = doc.C
	// 建裸名索引：用户配置的模型名常不带 provider 前缀，或带的是自家网关前缀。
	// 先到先得，不让不同 provider 的同名模型互相覆盖。
	for k, v := range doc.C {
		if i := strings.IndexByte(k, '/'); i > 0 {
			bare := k[i+1:]
			if _, ok := capsBareTbl[bare]; !ok {
				capsBareTbl[bare] = v
			}
		}
	}
}

// capsFor 查某个模型名的 [上下文窗口, 输出上限]，查不到返回 0,0。
//
// 顺序：精确 provider/model → 剥查询词渠道前缀 → 裸名索引。
// 与价格表不同，这里允许按裸名回退：窗口是模型能力，跨渠道基本一致。
func capsFor(model string) (int, int) {
	capsOnce.Do(initCapsSnapshot)
	name := strings.ToLower(strings.TrimSpace(model))
	if name == "" {
		return 0, 0
	}
	if c, ok := capsTbl[name]; ok && c[0] > 0 {
		return c[0], c[1]
	}
	bare := name
	if i := strings.IndexByte(name, '/'); i > 0 {
		bare = name[i+1:]
		if c, ok := capsTbl[bare]; ok && c[0] > 0 {
			return c[0], c[1]
		}
	}
	if c, ok := capsBareTbl[bare]; ok && c[0] > 0 {
		return c[0], c[1]
	}
	return 0, 0
}
