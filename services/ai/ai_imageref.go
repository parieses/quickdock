package ai

// 截图回灌（两阶段 image_ref）。
//
// 约束：tool 角色消息带图会被上游 400——三家厂商都只接受 user 消息带图
// （见 ai_image.go 的 messageContent 注释）。所以 screen_capture 的结果回文本
// 元数据 + 一个 image_ref 标记块，走两条路径：
//
//	本轮：runToolCalls 在全部 tool 消息之后追加一条带 image_ref 的 user 消息
//	      （imageRefFollowUps）——插在 tool 消息中间会打断
//	      「assistant.tool_calls ↔ tool 结果」的配对，部分网关直接 400；
//	发送：streamAIChat 出口处 expandImageRefs 把 image_ref 展开成 base64
//	      image_url（按档案能力降级）；
//	历史：wire 落库存的是 image_ref（只有路径长度，DB 不膨胀），重放时同样
//	      过 expandImageRefs 展开——转换收敛在 expandImageRefs 一个函数。

import (
	"errors"
	"fmt"
	"io/fs"
	"regexp"
	"strings"
	"sync"

	"quickdock/internal/logger"
)

// aiImageRefAbsPrefix 绝对路径引用前缀（file_read 读图片时生成）。
// 区别于 ai/images 相对引用：图片在用户的任意可读目录里，不在数据目录下。
const aiImageRefAbsPrefix = "abs:"

// aiImageRefKey 工具结果 JSON 里的截图引用键。
const aiImageRefKey = "_image_ref"

// imageRefRe 从工具结果文本里抠出截图引用。
// 结果可能是被截断的 JSON（truncateToolResult 的兜底路径），正则比整包
// Unmarshal 皮实——截断后的半截 JSON 里残留的合法键值对照样能被找到。
var imageRefRe = regexp.MustCompile(`"_image_ref"\s*:\s*"([^"]+)"`)

// imageRefFollowUps 收集本轮工具结果里的截图引用，生成注入消息。
// 没有引用返回 nil（绝大多数轮次走这里，零成本）。
// 同一轮多次截图全部注入（去重）；超过单消息图片上限时只保留最新的，
// 旧张数在文字里说明。
func imageRefFollowUps(contents []string) []map[string]interface{} {
	var refs []string
	seen := map[string]bool{}
	for _, c := range contents {
		for _, m := range imageRefRe.FindAllStringSubmatch(c, -1) {
			ref := m[1]
			if ref == "" || seen[ref] {
				continue
			}
			seen[ref] = true
			refs = append(refs, ref)
		}
	}
	if len(refs) == 0 {
		return nil
	}
	text := "（系统注入：上面 screen_capture 工具的截图，坐标按对应结果里的 image_width/image_height 给）"
	if dropped := len(refs) - aiMaxImagesPerMsg; dropped > 0 {
		refs = refs[len(refs)-aiMaxImagesPerMsg:]
		text += fmt.Sprintf("（本轮共 %d 张截图，仅注入最新 %d 张）", dropped+len(refs), len(refs))
	}
	blocks := make([]map[string]interface{}, 0, len(refs)+1)
	blocks = append(blocks, map[string]interface{}{"type": "text", "text": text})
	for _, ref := range refs {
		blocks = append(blocks, map[string]interface{}{"type": "image_ref", "ref": ref})
	}
	return []map[string]interface{}{{"role": "user", "content": blocks}}
}

// expandImageRefs 把消息里所有 image_ref 块展开成 image_url（发送上游前调用）。
//
// 三条语义必须守住：
//   - 只动 user 消息：tool/assistant 带图会被上游 400，与注入约定一致；
//   - **拷贝后替换，绝不原地改**：同一批消息 map 还被 wireTail 引用着
//     （落库要存 image_ref 而不是几 MB 的 base64），原地展开会把 DB 撑爆；
//   - 档案不支持本地图 / 截图已被清理时降级为一句文字，丢图保对话，
//     不让整轮请求失败。
func (a *AIService) expandImageRefs(messages []map[string]interface{}, cfg AIProfile) []map[string]interface{} {
	var out []map[string]interface{}
	for i, m := range messages {
		if m == nil {
			continue
		}
		if role, ok := m["role"].(string); !ok || role != "user" {
			continue
		}
		blocks := contentBlocksOf(m["content"])
		if !blocksHaveImageRef(blocks) {
			continue
		}
		// 惰性拷贝：没有 image_ref 的调用（绝大多数）零分配穿透。
		if out == nil {
			out = make([]map[string]interface{}, len(messages))
			copy(out, messages)
		}
		newBlocks := make([]map[string]interface{}, 0, len(blocks))
		for _, b := range blocks {
			if t, _ := b["type"].(string); t != "image_ref" {
				newBlocks = append(newBlocks, b)
				continue
			}
			ref, _ := b["ref"].(string)
			newBlocks = append(newBlocks, a.imageRefBlock(cfg, ref))
		}
		nm := make(map[string]interface{}, len(m))
		for k, v := range m {
			nm[k] = v
		}
		nm["content"] = newBlocks
		out[i] = nm
	}
	if out == nil {
		return messages
	}
	return out
}

// imageRefBlock 单个截图引用 → 发送块。加载失败或档案不支持时降级为文字说明。
func (a *AIService) imageRefBlock(cfg AIProfile, ref string) map[string]interface{} {
	if allowsFileImage(cfg.ImageInput) {
		// 同一份历史每轮都会重放同一个 image_ref。引用一旦失效（截图被滚动
		// 清理、用户删了图），文件永远不会自己回来，但每轮都会重读一次盘、
		// 刷一条 W 日志——用户看到的就是「同一个错反复报」。缓存降级文案，
		// 只告警第一次；进程重启后重新探测，不担心文件被手动放回。
		if cached, ok := failedImageRefs.Load(ref); ok {
			return map[string]interface{}{"type": "text", "text": cached.(string)}
		}
		var dataURL string
		var err error
		if strings.HasPrefix(ref, aiImageRefAbsPrefix) {
			// file_read 读入的用户图片（绝对路径）。路径已在 file_read 入口过了
			// fsguard 读范围闸门，这里只是把那次读的结果转成 base64。
			dataURL, err = loadAbsImageDataURL(strings.TrimPrefix(ref, aiImageRefAbsPrefix))
		} else {
			dataURL, err = loadAIImageDataURL(ref)
		}
		if err == nil {
			return map[string]interface{}{
				"type":      "image_url",
				"image_url": map[string]interface{}{"url": dataURL},
			}
		}
		logger.W("[ai] 图片引用加载失败，降级为文字 ref=%s: %v", ref, err)
		note := fmt.Sprintf("（图片 %s 当前无法在模型中显示：模型不支持本地图片输入，或文件已被移动/删除）", ref)
		if errors.Is(err, fs.ErrNotExist) {
			// 文件真的没了：说清理比说「模型不支持」准确，用户才知道
			// 是截图过期而不是配置有问题。
			note = fmt.Sprintf("（图片 %s 已不在本地，可能已被自动清理）", ref)
		}
		failedImageRefs.Store(ref, note)
		return map[string]interface{}{"type": "text", "text": note}
	}
	return map[string]interface{}{
		"type": "text",
		"text": fmt.Sprintf("（图片 %s 当前无法在模型中显示：模型不支持本地图片输入，或文件已被移动/删除）", ref),
	}
}

// failedImageRefs 加载失败的图片引用（ref → 降级文案）。
// 缓存失败而不是成功：成功路径本来就走内存里的 base64，不会重复读盘。
var failedImageRefs sync.Map

// blocksHaveImageRef 快速判消息里有没有 image_ref 块。
func blocksHaveImageRef(blocks []map[string]interface{}) bool {
	for _, b := range blocks {
		if t, _ := b["type"].(string); t == "image_ref" {
			return true
		}
	}
	return false
}

// contentBlocksOf 取消息 content 的块数组形态。
// Go 内构造的是 []map[string]interface{}；wire 重放（JSON 往返）后是 []interface{}，
// 两种形态都要认。
func contentBlocksOf(v interface{}) []map[string]interface{} {
	switch c := v.(type) {
	case []map[string]interface{}:
		return c
	case []interface{}:
		out := make([]map[string]interface{}, 0, len(c))
		for _, item := range c {
			if m, ok := item.(map[string]interface{}); ok {
				out = append(out, m)
			}
		}
		return out
	}
	return nil
}
