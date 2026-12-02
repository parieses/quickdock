package ai

import (
	"strings"
	"testing"
)

// TestImageRefFollowUps 提取 / 去重 / 上限裁剪。
func TestImageRefFollowUps(t *testing.T) {
	shotJSON := func(p string) string {
		return `{"path":"` + p + `","image_width":1280,"_image_ref":"` + p + `"}`
	}
	// 截断的 JSON（truncateToolResult 兜底路径）也要能抠出来。
	broken := `{"path":"ai-images/shot-broken.png","list":[1,2,3` + `,"_image_ref":"ai-images/shot-broken.png"`

	got := imageRefFollowUps([]string{
		shotJSON("ai-images/shot-a.png"),
		"普通文本结果，没有截图",
		shotJSON("ai-images/shot-b.png"),
		shotJSON("ai-images/shot-a.png"), // 重复引用，去重
		broken,
	})
	if got == nil {
		t.Fatal("有截图引用时应返回注入消息")
	}
	if got[0]["role"] != "user" {
		t.Errorf("注入消息必须是 user 角色，收到 %v", got[0]["role"])
	}
	blocks, ok := got[0]["content"].([]map[string]interface{})
	if !ok {
		t.Fatalf("content 应为块数组，收到 %T", got[0]["content"])
	}
	var refs []string
	for _, b := range blocks {
		if b["type"] == "image_ref" {
			refs = append(refs, b["ref"].(string))
		}
	}
	if len(refs) != 3 || refs[0] != "ai-images/shot-a.png" || refs[2] != "ai-images/shot-broken.png" {
		t.Errorf("去重/提取结果不对: %v", refs)
	}

	if imageRefFollowUps([]string{"没有引用", `{"ok":true}`}) != nil {
		t.Error("没有引用时应返回 nil")
	}

	// 上限裁剪：11 张只留最新 10 张，文字说明里带总数。
	var many []string
	for i := 0; i < 11; i++ {
		many = append(many, shotJSON("ai-images/shot-x"+string(rune('a'+i))+".png"))
	}
	got = imageRefFollowUps(many)
	blocks = got[0]["content"].([]map[string]interface{})
	refCount := 0
	for _, b := range blocks {
		if b["type"] == "image_ref" {
			refCount++
		}
	}
	if refCount != aiMaxImagesPerMsg {
		t.Errorf("应裁剪到 %d 张，实际 %d", aiMaxImagesPerMsg, refCount)
	}
	text := blocks[0]["text"].(string)
	if !strings.Contains(text, "仅注入最新") {
		t.Errorf("裁剪说明缺失: %s", text)
	}
}

// TestExpandImageRefs 展开 + 不改原消息（wire 落库安全）。
func TestExpandImageRefs(t *testing.T) {
	a := &AIService{}
	inject := imageRefFollowUps([]string{`{"_image_ref":"ai-images/shot-a.png"}`})
	messages := append([]map[string]interface{}{}, inject...)

	out := a.expandImageRefs(messages, AIProfile{})
	if out == nil {
		t.Fatal("应返回新切片")
	}
	// 原消息不能被改：wire 落库靠原始 image_ref。
	blocks := messages[0]["content"].([]map[string]interface{})
	if blocks[1]["type"] != "image_ref" {
		t.Errorf("原消息被原地改写（wire 会存成 base64）：%v", blocks[1])
	}
	// 档案不支持本地图 → 降级为文字，不出 image_url。
	ob := out[0]["content"].([]map[string]interface{})
	if ob[1]["type"] != "text" {
		t.Errorf("空档案应降级为文字块，收到 %v", ob[1]["type"])
	}

	// 非 user 消息不动。
	msgs := []map[string]interface{}{
		{"role": "assistant", "content": []map[string]interface{}{{"type": "image_ref", "ref": "ai-images/shot-a.png"}}},
	}
	got := a.expandImageRefs(msgs, AIProfile{})
	if &got[0] != &msgs[0] {
		t.Error("assistant 消息不应被展开（应原样穿透）")
	}

	// 无引用时零改动穿透（返回原切片）。
	plain := []map[string]interface{}{{"role": "user", "content": "hello"}}
	if got := a.expandImageRefs(plain, AIProfile{}); len(got) != 1 || &got[0] != &plain[0] {
		t.Error("无引用时应返回原切片")
	}
}

// TestExpandImageRefsWireShape wire 重放形态（content 为 []interface{}）也要能展开。
func TestExpandImageRefsWireShape(t *testing.T) {
	a := &AIService{}
	raw := `[{"role":"user","content":[{"type":"text","text":"截图"},{"type":"image_ref","ref":"ai-images/shot-a.png"}]}]`
	msgs := decodeMessageWire(raw)
	if len(msgs) != 1 {
		t.Fatalf("wire 解析失败: %v", msgs)
	}
	out := a.expandImageRefs(msgs, AIProfile{})
	ob := out[0]["content"].([]map[string]interface{})
	if ob[1]["type"] != "text" {
		t.Errorf("wire 形态应同样降级为文字（空档案），收到 %v", ob[1]["type"])
	}
	if !strings.Contains(ob[1]["text"].(string), "ai-images/shot-a.png") {
		t.Errorf("降级文字应带路径: %v", ob[1]["text"])
	}
}

// 失效的 image_ref 会被每轮历史重放反复加载。文件不会自己回来，
// 所以失败只该探测一次：第二次直接走缓存，不再读盘、不再刷日志。
func TestImageRefFailureCached(t *testing.T) {
	a := &AIService{}
	cfg := AIProfile{ImageInput: "base64"}
	ref := "ai-images/definitely-missing-" + t.Name() + ".png"

	first := a.imageRefBlock(cfg, ref)
	if _, bad := failedImageRefs.Load(ref); !bad {
		t.Fatalf("首次失败后应记入缓存，实际未记录")
	}
	if txt, _ := first["text"].(string); txt == "" {
		t.Fatalf("降级块应是文字说明，实际 %v", first)
	}
	// 命中缓存后再调一次：仍是文字块（不因为缓存而漏掉降级）。
	second := a.imageRefBlock(cfg, ref)
	if txt, _ := second["text"].(string); txt == "" {
		t.Fatalf("缓存命中时仍应降级为文字，实际 %v", second)
	}
	if first["text"] != second["text"] {
		t.Errorf("同一失效引用的降级文案应稳定，%q vs %q", first["text"], second["text"])
	}
	failedImageRefs.Delete(ref)
}
