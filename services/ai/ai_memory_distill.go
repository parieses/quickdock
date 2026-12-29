package ai

// 记忆蒸馏（P2-12 阶段 2）：MEMORY.md 的分区条目逼近上限时，把同一主题聚集的
// 条目整组搬进 memory/_distill/ 专题分册，分区留一行结论指路。
//
// 动机：appendEntry 在分区到 memorySectionMaxEntries 时会 trimSectionEntries
// 「真丢」最旧的条目（trimToCap 从最不常青的分区丢起同理）。丢掉的可能是三年
// 踩坑史——蒸馏要在它前面动手：整组搬到分册（索引自动列出，细节可随时翻），
// 分区只留结论，条数降下来，丢轮不到。
//
// 三条硬约束沿用 ai_memory_auto.go 的既有一套（一条都不能破）：
//   - 永不阻塞对话：挂在 writeTaskMemory 的异步 goroutine 里，失败只记日志；
//   - 解析宁严勿宽：只认固定标记块，任何一块结构不完整整份丢弃；
//   - 锁不罩网络调用：memoryAutoFileMu 只罩读-改-写，模型调用在锁外。
//
// 为什么挂在收尾：MEMORY.md 每轮收尾都可能被写过，收尾是唯一既拿得到
// 「分区最新条数」、又已经在异步上下文里的时机。一次收尾最多蒸馏一个分区
// ——超载是低频事件（19 条起步），没必要一次烧多个调用的钱，没蒸完的
// 分区下一轮收尾自然轮到。

import (
	"context"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"quickdock/internal/logger"
	"quickdock/internal/textutil"
	aitools "quickdock/services/ai/tools"
)

const (
	// memoryDistillThreshold 分区条目达到它就蒸馏（上限的 80%）。到 100% 才动
	// 就晚了——trimSectionEntries/trimToCap 会先「真丢」条目，蒸馏必须抢在前面。
	memoryDistillThreshold = memorySectionMaxEntries * 4 / 5 // 19
	// memoryDistillMinTopicEntries 一个主题至少聚集几条才值得搬（宁严勿宽：
	// 一两条零散知识搬进分册反而把索引搅浑，留在原地更好找）。
	memoryDistillMinTopicEntries = 3
	// memoryDistillMaxTokens 输出上限。最多搬 24 条 × 180 字 + 结论，给足 8192：
	// 被截断的输出解析不出闭合标签会被整份丢弃，那次调用就白烧了，宁可给大。
	memoryDistillMaxTokens = 8192
	// memoryDistillTimeout 蒸馏调用超时。输出量比工程笔记大，放宽一倍。
	memoryDistillTimeout = 120 * time.Second
)

// distillPrompt 启动时加载并校验（文件缺失或为空启动就崩，与 aiActions 同一哲学：
// 静默退化成「没有约束」的失败必须在启动时炸掉）。
var distillPrompt = loadActionPrompt("distill")

// distillMove 一条待搬走的条目：Ref 用于在分区里定位原文行，Text 是搬进分册的完整内容。
type distillMove struct {
	Ref  string
	Text string
}

// distillBlock 模型给出的一个主题归并方案。
type distillBlock struct {
	Topic string
	Moves []distillMove
	Leave string // 留在分区里的指路结论行
}

// distillOverflowingMemory 收尾钩子：挑出超载最重的分区做一次蒸馏。
func (a *AIService) distillOverflowingMemory(cfg AIProfile, sc memoryScope, in taskMemoryInput) {
	if sc.root == "" {
		return
	}
	info := pickDistillSection(sc.root)
	if info.Title == "" {
		return
	}
	out := a.callDistillModel(cfg, sc, in, info)
	blocks := parseDistillOutput(out)
	if len(blocks) == 0 {
		return
	}
	if err := applyDistill(sc.root, info.Title, blocks); err != nil {
		logger.W("[ai] 记忆蒸馏落盘失败 root=%s 分区=%s: %v", sc.root, info.Title, err)
		return
	}
	moved := 0
	for _, b := range blocks {
		moved += len(b.Moves)
	}
	logger.I("[ai] 记忆蒸馏完成 root=%s 分区=%s 组=%d 条=%d", sc.root, info.Title, len(blocks), moved)
}

// distillSectionInfo 蒸馏输入：目标分区与素材。
type distillSectionInfo struct {
	Title   string
	Entries []string // 全部条目原文（快照，只喂模型）
	Topics  []string // 现有分册清单（取自分册索引，让模型优先并入已有主题）
}

// pickDistillSection 读 MEMORY.md，挑出条目最多且超过阈值的可蒸馏分区。
// 排除：分册索引（自动生成，蒸馏它是自指）、项目基线（确定性扫描的产物，
// 重扫即恢复）、日期小节（归档链路管）。文件读不出来或都未超载时返回零值。
func pickDistillSection(root string) distillSectionInfo {
	data, err := os.ReadFile(overallMemoryPath(root))
	if err != nil {
		return distillSectionInfo{}
	}
	d := parseMemoryDoc(string(data))
	var best distillSectionInfo
	for _, s := range d.sections {
		if memoryDatedSectionRe.MatchString(s.title) ||
			s.title == sectionIndex || s.title == sectionBaseline {
			continue
		}
		b := s.bullets()
		if len(b) >= memoryDistillThreshold && len(b) > len(best.Entries) {
			best = distillSectionInfo{Title: s.title, Entries: b}
		}
	}
	if best.Title != "" {
		if idx := d.section(sectionIndex); idx != nil {
			best.Topics = idx.bullets()
		}
	}
	return best
}

// callDistillModel 蒸馏调用：与工程笔记同款配置（廉价档 + 显式关思考 + 失败
// 重试一次——同一个「思考吃光输出预算 → 空回复 502」的失败模式，见
// writeTaskMemory 里的注释）。锁外执行。
func (a *AIService) callDistillModel(cfg AIProfile, sc memoryScope, in taskMemoryInput, info distillSectionInfo) string {
	memCfg := withoutThinking(aiCheapProfile(cfg))
	memCfg.MaxTokens = memoryDistillMaxTokens
	memCfg.Temperature = 0.2

	ctx, cancel := context.WithTimeout(context.Background(), memoryDistillTimeout)
	defer cancel()
	ctx = withSessionInfo(ctx, in.SessionTag)

	msgs := []map[string]string{
		{"role": "system", "content": distillPrompt},
		{"role": "user", "content": distillUserPrompt(info)},
	}
	out, usage, err := a.callAIOnce(ctx, memCfg, msgs)
	if err != nil {
		out, usage, err = a.callAIOnce(ctx, memCfg, msgs)
	}
	if err != nil {
		logger.W("[ai] 记忆蒸馏调用失败 root=%s 分区=%s: %v", sc.root, info.Title, err)
		return ""
	}
	// 完整计费的调用，不记就会系统性少算（同工程笔记）。
	a.recordAIUsage(in.ConvID, usageKindMemory, memCfg, usage)
	return out
}

// distillUserPrompt 蒸馏素材：分区名 + 全部条目（带编号，方便模型在 <挪> 里
// 引用）+ 现有分册清单。
func distillUserPrompt(info distillSectionInfo) string {
	var b strings.Builder
	fmt.Fprintf(&b, "【分区】%s\n\n【全部条目】\n", info.Title)
	for i, e := range info.Entries {
		fmt.Fprintf(&b, "%d. %s\n", i+1, e)
	}
	b.WriteString("\n【现有分册清单】\n")
	if len(info.Topics) == 0 {
		b.WriteString("（还没有分册）\n")
	} else {
		for _, t := range info.Topics {
			b.WriteString("- " + t + "\n")
		}
	}
	return b.String()
}

// ---- 解析（宁严勿宽） ----

// parseDistillOutput 把模型输出解析成归并方案。
//
// 任何一块结构不完整（缺 topic、缺闭合标签、挪行缺分隔符、缺 <留>、
// 挪行不足下限）就把**整份输出**丢掉：半套蒸馏等于把一个分区的记忆撕开一半，
// 而且失败的块会让分册与分区各自缺一块——比不蒸馏糟。
func parseDistillOutput(raw string) []distillBlock {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "NONE" {
		return nil
	}
	var blocks []distillBlock
	rest := raw
	for {
		i := strings.Index(rest, distillBlockOpen)
		if i < 0 {
			break
		}
		end := strings.Index(rest[i:], distillBlockClose)
		if end < 0 {
			// 未闭合 = 输出被截断（memoryDistillMaxTokens 不够 / 网关掐断）。
			// 残块的最后一行是被切开的句子，硬解析等于把残句钉进分册。
			logger.W("[ai] 蒸馏输出被截断（</蒸馏> 缺失），整份丢弃：%d 字", utf8.RuneCountInString(raw))
			return nil
		}
		chunk := rest[i+len(distillBlockOpen) : i+end]
		rest = rest[i+end+len(distillBlockClose):]

		bl, reason := parseDistillChunk(chunk)
		if reason != "" {
			logger.W("[ai] 蒸馏输出块解析失败（%s），整份丢弃：%d 字\n%s",
				reason, utf8.RuneCountInString(raw), textutil.TruncateRunes(raw, 1200))
			return nil
		}
		blocks = append(blocks, bl)
	}
	return blocks
}

const (
	distillBlockOpen  = `<蒸馏 topic="`
	distillBlockClose = `</蒸馏>`
	distillSep        = " ｜ "
)

// parseDistillChunk 解析单个主题块。reason 非空表示结构不完整，内容为失败原因。
func parseDistillChunk(chunk string) (distillBlock, string) {
	gt := strings.Index(chunk, `">`)
	if gt < 0 {
		return distillBlock{}, "缺 topic 结束标记"
	}
	topic := strings.TrimSpace(chunk[:gt])
	if utf8.RuneCountInString(topic) < 2 || utf8.RuneCountInString(topic) > 40 {
		return distillBlock{}, "topic 长度越界"
	}
	body := chunk[gt+2:]

	moveBlock, okMove := extractMarkedBlock(body, "挪")
	leaveBlock, okLeave := extractMarkedBlock(body, "留")
	if !okMove || !okLeave {
		return distillBlock{}, "缺 <挪> 或 <留> 块"
	}
	leave := collapseSpaces(strings.TrimSpace(leaveBlock))
	if utf8.RuneCountInString(leave) < 4 || utf8.RuneCountInString(leave) > memoryEntryMaxRune {
		return distillBlock{}, "<留> 长度越界"
	}
	var moves []distillMove
	for _, line := range strings.Split(moveBlock, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		sep := strings.Index(line, distillSep)
		if sep <= 0 {
			return distillBlock{}, "<挪> 行缺「 ｜ 」分隔符" // 任何一行不合式，整块作废
		}
		ref := strings.TrimSpace(line[:sep])
		text := collapseSpaces(strings.TrimSpace(line[sep+len(distillSep):]))
		if utf8.RuneCountInString(ref) < 4 || text == "" {
			return distillBlock{}, "<挪> 行引用过短或正文为空"
		}
		moves = append(moves, distillMove{
			Ref:  ref,
			Text: textutil.TruncateRunes(text, memoryEntryMaxRune),
		})
	}
	if len(moves) < memoryDistillMinTopicEntries {
		return distillBlock{}, "<挪> 条目不足下限" // 模型自己就没凑齐下限，整块作废
	}
	return distillBlock{Topic: topic, Moves: moves, Leave: leave}, ""
}

// ---- 落盘 ----

// applyDistill 把归并方案落盘：锁内「重读 → 按引用搬 → 写」。
//
// 引用匹配对**当前文件**做，不用喂模型的那份快照——快照到落盘之间
// MEMORY.md 可能又被下一次收尾写过（低概率但存在），匹配不上就少搬一条，
// 凑不齐下限整组放弃，绝不硬搬。
//
// 顺序是「先写分册、再改 MEMORY.md」：最终 WriteFile 失败的最坏结果是
// 同一组条目在分册和分区各存一份（重复可读），反过来则会真丢条目。
func applyDistill(root, section string, blocks []distillBlock) error {
	memoryAutoFileMu.Lock()
	defer memoryAutoFileMu.Unlock()

	data, err := os.ReadFile(overallMemoryPath(root))
	if err != nil {
		return err
	}
	d := parseMemoryDoc(string(data))
	sec := d.section(section)
	if sec == nil {
		return fmt.Errorf("分区 %q 已不存在", section)
	}

	changed := 0
	for _, bl := range blocks {
		// 先数后删：引用逐条对当前分区行做匹配（已配走的行不重复配）。
		claim := make(map[int]bool, len(bl.Moves))
		matched := make([]distillMove, 0, len(bl.Moves))
		for _, m := range bl.Moves {
			idx := matchBulletIndex(sec.lines, m.Ref, claim)
			if idx < 0 {
				continue
			}
			claim[idx] = true
			matched = append(matched, m)
		}
		if len(matched) < memoryDistillMinTopicEntries {
			continue
		}
		if err := appendDistillTopic(root, bl.Topic, section, matched); err != nil {
			logger.W("[ai] 分册写入失败 topic=%s: %v", bl.Topic, err)
			continue
		}
		// 从分区摘掉已搬走的行（倒序删，免得后面的索引位移）。
		idxs := make([]int, 0, len(claim))
		for idx := range claim {
			idxs = append(idxs, idx)
		}
		sortIntsDesc(idxs)
		for _, idx := range idxs {
			sec.lines = append(sec.lines[:idx], sec.lines[idx+1:]...)
		}
		sec.lines = append(sec.lines, "- "+textutil.TruncateRunes(collapseSpaces(bl.Leave), memoryEntryMaxRune))
		changed++
	}
	if changed == 0 {
		return nil
	}
	// 分册清单变了（可能新建了册），索引必须立刻跟上；顺手把体积裁回上限。
	d.setDistillIndex(root)
	d.trimToCap(memoryAutoFileCapFor(root))
	return os.WriteFile(overallMemoryPath(root), []byte(d.render()), 0o644)
}

// distillFileMu 分册读-改-写互斥：蒸馏（收尾）与 updateOverallMemory 的并发
// 写入不能互相覆盖。只罩文件 IO（毫秒级），不罩模型调用。
var distillFileMu sync.Mutex

// distillSectionNote 分册首部的一句话说明（方案 3.3：`# 主题名` + `> 一句话说明`）。
func distillSectionNote(section string) string {
	switch section {
	case sectionRules:
		return "收录该主题的硬规则与理由。"
	case sectionPits:
		return "收录该主题踩过的坑：现象、根因与修法。"
	case sectionDecisions:
		return "收录该主题的决策与理由。"
	default:
		return "收录该主题的" + section + "。"
	}
}

// appendDistillTopic 建册（或复用同主题分册）并搬入条目。
//
// 分册格式按记忆优化方案 v1.1：`# 主题名` + `> 一句话说明` + 按分区归类的
// `## 小节`（`## 硬规则` / `## 踩过的坑` / `## 决策` / `## 事实`），条目原文
// 放进对应小节。已有分册（含旧格式：标题下面直接挂条目的）并入同名小节，找不到
// 小节就在文末补一个——不改写别人已经记下的内容，编号与主题名保持稳定。
func appendDistillTopic(root, topic, section string, moves []distillMove) error {
	var bullets []string
	for _, m := range moves {
		bullets = append(bullets, "- "+textutil.TruncateRunes(collapseSpaces(m.Text), memoryEntryMaxRune))
	}
	if len(bullets) == 0 {
		return nil
	}
	block := strings.Join(bullets, "\n")
	p, err := aitools.TopicFileFor(root, topic)
	if err != nil {
		return err
	}
	distillFileMu.Lock()
	defer distillFileMu.Unlock()
	existing := ""
	if data, rerr := os.ReadFile(p); rerr == nil {
		existing = strings.ReplaceAll(string(data), "\r\n", "\n")
	}
	if strings.TrimSpace(existing) == "" {
		// 新建分册：标题 + 一句话说明 + 按分区分类的小节。
		var b strings.Builder
		b.WriteString("# " + topic + "\n")
		b.WriteString("> " + distillSectionNote(section) + "\n\n")
		b.WriteString("## " + section + "\n" + block + "\n")
		return os.WriteFile(p, []byte(b.String()), 0o644)
	}
	return os.WriteFile(p, []byte(appendTopicSection(existing, section, block)), 0o644)
}

// appendTopicSection 把条目块并入分册里 `## section` 小节的末尾；没有该小节
// 就在文末补一个新小节（旧格式分册的条目留在标题下，不动它们）。
func appendTopicSection(content, section, block string) string {
	lines := strings.Split(strings.TrimRight(content, "\n"), "\n")
	start := -1
	for i, l := range lines {
		if strings.TrimSpace(l) == "## "+section {
			start = i
			break
		}
	}
	add := strings.Split(block, "\n")
	if start < 0 {
		out := append(lines, "", "## "+section)
		out = append(out, add...)
		return strings.Join(out, "\n") + "\n"
	}
	end := len(lines)
	for i := start + 1; i < len(lines); i++ {
		if strings.HasPrefix(strings.TrimSpace(lines[i]), "## ") {
			end = i
			break
		}
	}
	insert := end
	for insert > start+1 && strings.TrimSpace(lines[insert-1]) == "" {
		insert--
	}
	out := make([]string, 0, len(lines)+len(add))
	out = append(out, lines[:insert]...)
	out = append(out, add...)
	out = append(out, lines[insert:]...)
	return strings.Join(out, "\n") + "\n"
}

// matchBulletIndex 在分区行里找包含 ref 的条目行（claimed 的行不重复配）。
// 判据与 replaceEntry 一致：normalize 后包含即可，引用至少 4 个字。
func matchBulletIndex(lines []string, ref string, claimed map[int]bool) int {
	needle := normalizeMemoryText(ref)
	if utf8.RuneCountInString(needle) < 4 {
		return -1
	}
	for i, line := range lines {
		if claimed[i] {
			continue
		}
		body := strings.TrimSpace(line)
		if !strings.HasPrefix(body, "- ") {
			continue
		}
		if strings.Contains(normalizeMemoryText(body), needle) {
			return i
		}
	}
	return -1
}

// sortIntsDesc 简单降序排序（元素少，插入排序足够）。
func sortIntsDesc(a []int) {
	for i := 1; i < len(a); i++ {
		for j := i; j > 0 && a[j] > a[j-1]; j-- {
			a[j], a[j-1] = a[j-1], a[j]
		}
	}
}
