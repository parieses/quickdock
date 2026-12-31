package ai

// 记忆蒸馏的守卫测试（P2-12 阶段 2）。
//
// 蒸馏是「搬家不是删除」——这几条不变量改代码前先确认：
//   - 凑不齐 memoryDistillMinTopicEntries 的组整组不动，绝不搬一半；
//   - 解析宁严勿宽：任何一块结构不完整，整份输出丢弃；
//   - 落盘顺序是「先分册后 MEMORY.md」：最坏结果是重复，不能是真丢。

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	aitools "quickdock/services/ai/tools"
)

// distillTestDoc 造一份带 n 条指定分区条目的 MEMORY.md 落到 root。
func distillTestDoc(t *testing.T, root, section string, n int) {
	t.Helper()
	var d memoryDoc
	d.head = newMemoryHead()
	lines := make([]string, 0, n)
	for i := 0; i < n; i++ {
		lines = append(lines, fmt.Sprintf("- 插件%02d：热重载失效场景%d，根因是清单缓存，修法是重扫", i, i))
	}
	d.setSectionLines(section, lines)
	if err := os.WriteFile(overallMemoryPath(root), []byte(d.render()), 0o644); err != nil {
		t.Fatal(err)
	}
}

func distillValidChunk(topic string, n int) string {
	var b strings.Builder
	fmt.Fprintf(&b, "<蒸馏 topic=%q>\n<挪>\n", topic)
	for i := 0; i < n; i++ {
		fmt.Fprintf(&b, "插件%02d ｜ 插件%02d：热重载失效场景%d，根因是清单缓存，修法是重扫\n", i, i, i)
	}
	b.WriteString("</挪>\n<留>\n插件热重载问题已归档整组排查结论，细节见分册索引\n</留>\n</蒸馏>")
	return b.String()
}

func TestParseDistillOutputValid(t *testing.T) {
	blocks := parseDistillOutput(distillValidChunk("插件系统", 4))
	if len(blocks) != 1 {
		t.Fatalf("应解析出 1 块，实际 %d", len(blocks))
	}
	bl := blocks[0]
	if bl.Topic != "插件系统" || len(bl.Moves) != 4 {
		t.Fatalf("topic/moves 解析错误: %q %d", bl.Topic, len(bl.Moves))
	}
	if bl.Moves[0].Ref != "插件00" || !strings.Contains(bl.Moves[0].Text, "根因是清单缓存") {
		t.Fatalf("move 解析错误: %+v", bl.Moves[0])
	}
	if !strings.Contains(bl.Leave, "细节见分册索引") {
		t.Fatalf("leave 解析错误: %q", bl.Leave)
	}
}

func TestParseDistillOutputStrict(t *testing.T) {
	cases := map[string]string{
		"截断缺闭合":   `<蒸馏 topic="插件"><挪>` + "\n插件00 ｜ 插件00 的坑一\n插件01 ｜ 插件01 的坑二\n插件02 ｜ 插件02 的坑三\n",
		"缺留块":     strings.Replace(distillValidChunk("插件系统", 3), "</挪>\n<留>", "</挪>", 1),
		"挪行缺分隔":   strings.Replace(distillValidChunk("插件系统", 3), "插件02 ｜ 插件02", "插件02 插件02", 1),
		"挪行不足":    distillValidChunk("插件系统", 2),
		"topic过短": strings.Replace(distillValidChunk("插件系统", 3), `topic="插件系统"`, `topic="a"`, 1),
	}
	for name, raw := range cases {
		if got := parseDistillOutput(raw); got != nil {
			t.Errorf("%s：应整份丢弃，实际解析出 %d 块", name, len(got))
		}
	}
	for _, raw := range []string{"", "NONE", "我觉得没有可蒸馏的"} {
		if got := parseDistillOutput(raw); got != nil {
			t.Errorf("%q：应返回 nil，实际 %v", raw, got)
		}
	}
	// 两个合法块 → 两块都保留。
	two := distillValidChunk("插件系统", 3) + "\n" + distillValidChunk("构建脚本", 3)
	if got := parseDistillOutput(two); len(got) != 2 {
		t.Errorf("两个合法块应都保留，实际 %d", len(got))
	}
}

func TestPickDistillSection(t *testing.T) {
	root := t.TempDir()
	var d memoryDoc
	d.head = newMemoryHead()
	d.setSectionLines(sectionIndex, []string{"- memory/_distill/01-插件.md · 插件", "- memory/_distill/02-x.md · x"})
	// 分册索引塞 30 条也不许被选中（自指蒸馏）。
	var idxLines []string
	for i := 0; i < 30; i++ {
		idxLines = append(idxLines, fmt.Sprintf("- memory/_distill/%02d-x.md · x%d", i, i))
	}
	d.setSectionLines(sectionIndex, idxLines)
	d.setSectionLines(sectionPits, []string{"- 一条", "- 两条"}) // 未超载
	if err := os.WriteFile(overallMemoryPath(root), []byte(d.render()), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := pickDistillSection(root); got.Title != "" {
		t.Errorf("都未超载时不应选出分区，实际 %q", got.Title)
	}

	distillTestDoc(t, root, sectionPits, memoryDistillThreshold)
	got := pickDistillSection(root)
	if got.Title != sectionPits {
		t.Fatalf("应选出踩过的坑，实际 %q", got.Title)
	}
	if len(got.Entries) != memoryDistillThreshold {
		t.Fatalf("条目数不符: %d", len(got.Entries))
	}
}

func TestApplyDistillMovesAndLeaves(t *testing.T) {
	root := t.TempDir()
	distillTestDoc(t, root, sectionPits, memoryDistillThreshold)

	blocks := []distillBlock{{
		Topic: "插件系统",
		Moves: []distillMove{
			{Ref: "插件00", Text: "插件00：热重载失效场景0，根因是清单缓存，修法是重扫"},
			{Ref: "插件01", Text: "插件01：热重载失效场景1，根因是清单缓存，修法是重扫"},
			{Ref: "插件02", Text: "插件02：热重载失效场景2，根因是清单缓存，修法是重扫"},
		},
		Leave: "插件热重载问题的根因与修法已归档，细节见分册索引",
	}}
	if err := applyDistill(root, sectionPits, blocks); err != nil {
		t.Fatal(err)
	}

	doc := parseMemoryDoc(readFile(t, overallMemoryPath(root)))
	pits := doc.section(sectionPits)
	if n := len(pits.bullets()); n != memoryDistillThreshold-3+1 {
		t.Errorf("分区应少 3 条多 1 行指路，实际 %d 条", n)
	}
	leave := strings.Join(pits.lines, "\n")
	if !strings.Contains(leave, "细节见分册索引") {
		t.Errorf("分区缺指路行:\n%s", leave)
	}

	// 分册文件：标题行 + 3 条原文。
	entries, _ := os.ReadDir(filepath.Join(root, "memory", "_distill"))
	if len(entries) != 1 {
		t.Fatalf("应新建 1 个分册，实际 %d", len(entries))
	}
	topicFile := readFile(t, filepath.Join(root, "memory", "_distill", entries[0].Name()))
	if !strings.Contains(topicFile, "# 插件系统") {
		t.Errorf("分册缺标题行:\n%s", topicFile)
	}
	if got := strings.Count(topicFile, "- 插件"); got != 3 {
		t.Errorf("分册应有 3 条原文，实际 %d:\n%s", got, topicFile)
	}

	// 分册索引必须跟上。
	if !strings.Contains(strings.Join(doc.section(sectionIndex).lines, "\n"), entries[0].Name()) {
		t.Error("分册索引没有列出新建的分册")
	}
}

func TestApplyDistillSkipsBelowMin(t *testing.T) {
	root := t.TempDir()
	distillTestDoc(t, root, sectionPits, memoryDistillThreshold)
	before := readFile(t, overallMemoryPath(root))

	// 只配得上 2 条（第 3 条引用不存在）→ 整组放弃，文件一字不动。
	blocks := []distillBlock{{
		Topic: "插件系统",
		Moves: []distillMove{
			{Ref: "插件00", Text: "a"},
			{Ref: "插件01", Text: "b"},
			{Ref: "不存在的引用哦", Text: "c"},
		},
		Leave: "指路行",
	}}
	if err := applyDistill(root, sectionPits, blocks); err != nil {
		t.Fatal(err)
	}
	if after := readFile(t, overallMemoryPath(root)); after != before {
		t.Error("凑不齐下限的组不应改动任何文件")
	}
	entries, _ := os.ReadDir(filepath.Join(root, "memory", "_distill"))
	if len(entries) != 0 {
		t.Errorf("不应创建分册，实际 %d 个", len(entries))
	}
}

func TestDistillPromptContract(t *testing.T) {
	for _, want := range []string{`<蒸馏 topic=`, "<挪>", "<留>", "NONE", "≥3 条"} {
		if !strings.Contains(distillPrompt, want) {
			t.Errorf("distill.md 缺少解析契约关键字 %q", want)
		}
	}
	// 示例的 <挪> 行数必须与下限一致：示例只给 2 行时模型会照抄 2 条，
	// 触发「<挪> 条目不足下限」整份丢弃（实机故障）。
	ex, ok := extractMarkedBlock(distillPrompt, "挪")
	if !ok {
		t.Fatal("distill.md 缺少 <挪> 示例块")
	}
	lines := 0
	for _, l := range strings.Split(ex, "\n") {
		if strings.Contains(l, distillSep) {
			lines++
		}
	}
	if lines < memoryDistillMinTopicEntries {
		t.Errorf("distill.md 的 <挪> 示例只有 %d 行，少于下限 %d", lines, memoryDistillMinTopicEntries)
	}
}

// 分册按方案 3.3 落盘：`# 主题` + `> 一句话说明` + 按分区的小节；再次蒸馏同一
// 主题并入同名小节（不重复建小节，不丢已有条目）。
func TestAppendDistillTopicSectionFormat(t *testing.T) {
	root := t.TempDir()
	if err := appendDistillTopic(root, "缓存", sectionPits, []distillMove{
		{Ref: "a", Text: "现象一 ｜ 根因：x ｜ 修法：y"},
	}); err != nil {
		t.Fatal(err)
	}
	p, err := aitools.TopicFileFor(root, "缓存")
	if err != nil {
		t.Fatal(err)
	}
	got := readFile(t, p)
	for _, want := range []string{"# 缓存", "> ", "## " + sectionPits, "- 现象一 ｜ 根因：x ｜ 修法：y"} {
		if !strings.Contains(got, want) {
			t.Errorf("新建分册缺少 %q:/n%s", want, got)
		}
	}
	if err := appendDistillTopic(root, "缓存", sectionPits, []distillMove{
		{Ref: "b", Text: "现象二 ｜ 根因：z ｜ 修法：w"},
	}); err != nil {
		t.Fatal(err)
	}
	got = readFile(t, p)
	if n := strings.Count(got, "## "+sectionPits); n != 1 {
		t.Errorf("同名小节不应重复创建，实际 %d 个:\n%s", n, got)
	}
	if !strings.Contains(got, "现象一") || !strings.Contains(got, "现象二") {
		t.Errorf("并入后两条都应在:\n%s", got)
	}
	// 另一个分区的条目并入同一分册时新建小节，不覆盖已有小节的条目。
	if err := appendDistillTopic(root, "缓存", sectionDecisions, []distillMove{
		{Ref: "c", Text: "缓存策略选 LRU ｜ 理由：命中率更高"},
	}); err != nil {
		t.Fatal(err)
	}
	got = readFile(t, p)
	if !strings.Contains(got, "## "+sectionDecisions) || !strings.Contains(got, "现象一") {
		t.Errorf("新增小节时不应破坏旧小节:\n%s", got)
	}
}
