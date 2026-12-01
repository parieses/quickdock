package docgen

import (
	"archive/zip"
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// writeXMind 生成 xmind-zen 包（能被 editor_sdk / XMind 打开）。
// 包内固定三个条目：manifest.json 必须第一个，然后 metadata.json、content.json。
// 不写关系线/概要/外框——那些打开后用编辑器加，zip 里写容易出兼容问题。
func writeXMind(d *Doc, path string) (int64, error) {
	root := d.Mind
	if root == nil {
		root = &MindNode{Title: strings.TrimSpace(d.Title)}
		if root.Title == "" {
			root.Title = "中心主题"
		}
		for _, b := range d.Blocks {
			if t := strings.ToLower(strings.TrimSpace(b.Type)); t == "h1" || t == "h2" || t == "heading" {
				root.Children = append(root.Children, &MindNode{Title: b.Text})
			}
		}
	}
	if strings.TrimSpace(root.Title) == "" {
		return 0, errors.New("脑图根节点标题不能为空")
	}

	manifest := map[string]any{
		"file-entries": map[string]any{
			"content.json":  map[string]any{},
			"metadata.json": map[string]any{},
		},
	}
	metadata := map[string]any{
		"creator": map[string]any{
			"name":    "QuickDock",
			"version": "3",
		},
	}
	sheetTitle := strings.TrimSpace(d.Title)
	if sheetTitle == "" {
		sheetTitle = "画布 1"
	}
	content := []map[string]any{{
		"id":        mindID("sheet"),
		"class":     "sheet",
		"title":     sheetTitle,
		"rootTopic": mindTopic(root),
	}}

	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	// manifest 必须第一个，固定顺序写入。
	for _, entry := range []struct {
		name string
		data any
	}{
		{"manifest.json", manifest},
		{"metadata.json", metadata},
		{"content.json", content},
	} {
		w, err := zw.Create(entry.name)
		if err != nil {
			return 0, fmt.Errorf("创建 zip 条目 %s 失败: %w", entry.name, err)
		}
		b, err := json.Marshal(entry.data)
		if err != nil {
			return 0, fmt.Errorf("序列化 %s 失败: %w", entry.name, err)
		}
		if _, err := w.Write(b); err != nil {
			return 0, err
		}
	}
	if err := zw.Close(); err != nil {
		return 0, fmt.Errorf("关闭 zip 失败: %w", err)
	}
	if int64(buf.Len()) > MaxOutputBytes {
		return 0, fmt.Errorf("生成的 xmind 超过 %d 字节上限", MaxOutputBytes)
	}
	if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
		return 0, err
	}
	return int64(buf.Len()), nil
}

func mindTopic(n *MindNode) map[string]any {
	id := strings.TrimSpace(n.ID)
	if id == "" {
		id = mindID("topic")
	}
	topic := map[string]any{
		"id":    id,
		"class": "topic",
		"title": n.Title,
	}
	if len(n.Children) > 0 {
		attached := make([]map[string]any, 0, len(n.Children))
		for _, c := range n.Children {
			if c != nil {
				attached = append(attached, mindTopic(c))
			}
		}
		topic["children"] = map[string]any{"attached": attached}
	}
	if n.Note != "" {
		topic["notes"] = map[string]any{
			"plain": map[string]any{"content": n.Note},
		}
	}
	return topic
}

// Read 读取已有文档，返回同一套 DSL 描述，供「读 → 改 → doc_write 写回」闭环。
// 目前只支持 xmind（编辑需求最集中）；其它格式明确报不支持，不静默返回空文档。
func Read(path string) (*Doc, error) {
	if strings.ToLower(filepath.Ext(path)) != ".xmind" {
		return nil, fmt.Errorf("%w: %s（doc_read 目前只支持 .xmind）", ErrUnsupported, filepath.Ext(path))
	}
	return ReadXMind(path)
}

// ReadXMind 解析 xmind-zen 包内的 content.json，取第一个画布的 rootTopic。
// 多画布时拒绝：写回只保留一个画布，静默丢弃其它画布会造成数据丢失。
func ReadXMind(path string) (*Doc, error) {
	zr, err := zip.OpenReader(path)
	if err != nil {
		return nil, fmt.Errorf("打开 xmind 失败: %w", err)
	}
	defer zr.Close()

	var content []byte
	for _, f := range zr.File {
		if strings.EqualFold(f.Name, "content.json") {
			r, err := f.Open()
			if err != nil {
				return nil, fmt.Errorf("读取 content.json 失败: %w", err)
			}
			content, err = io.ReadAll(io.LimitReader(r, MaxOutputBytes+1))
			_ = r.Close()
			if err != nil {
				return nil, err
			}
			break
		}
	}
	if len(content) == 0 {
		return nil, errors.New("xmind 包内缺少 content.json")
	}
	if len(content) > MaxOutputBytes {
		return nil, fmt.Errorf("content.json 超过 %d 字节上限", MaxOutputBytes)
	}

	var sheets []struct {
		Title     string          `json:"title"`
		RootTopic json.RawMessage `json:"rootTopic"`
	}
	if err := json.Unmarshal(content, &sheets); err != nil {
		return nil, fmt.Errorf("解析 content.json 失败: %w", err)
	}
	if len(sheets) == 0 {
		return nil, errors.New("xmind 里没有画布")
	}
	if len(sheets) > 1 {
		return nil, fmt.Errorf("xmind 有 %d 个画布，doc_read 只支持单画布；请先在 XMind 里合并或拆分后再编辑", len(sheets))
	}

	mind := &MindNode{}
	if err := parseMindTopic(sheets[0].RootTopic, mind); err != nil {
		return nil, err
	}
	return &Doc{Title: sheets[0].Title, Mind: mind}, nil
}

// parseMindTopic 把 xmind 的 topic 节点递归还原成 MindNode，保留原始 id。
func parseMindTopic(raw json.RawMessage, out *MindNode) error {
	var t struct {
		ID       string `json:"id"`
		Title    string `json:"title"`
		Children *struct {
			Attached []json.RawMessage `json:"attached"`
		} `json:"children"`
		Notes *struct {
			Plain *struct {
				Content string `json:"content"`
			} `json:"plain"`
		} `json:"notes"`
	}
	if err := json.Unmarshal(raw, &t); err != nil {
		return fmt.Errorf("解析脑图节点失败: %w", err)
	}
	out.ID, out.Title = t.ID, t.Title
	if t.Notes != nil && t.Notes.Plain != nil {
		out.Note = t.Notes.Plain.Content
	}
	if t.Children != nil {
		for _, cr := range t.Children.Attached {
			child := &MindNode{}
			if err := parseMindTopic(cr, child); err != nil {
				return err
			}
			out.Children = append(out.Children, child)
		}
	}
	return nil
}

// mindID 生成稳定格式的短 id。只用时间戳 + 计数器，避免引入 uuid 依赖；
// 同一节点在内容里 id 唯一即可，跨文件不要求全局唯一。
func mindID(prefix string) string {
	b := make([]byte, 6)
	now := time.Now().UnixNano()
	for i := 0; i < 6; i++ {
		b[i] = byte(now >> (i * 8))
	}
	return prefix + "_" + hex.EncodeToString(b)
}
