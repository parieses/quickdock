package update

import (
	"regexp"
	"strings"

	"quickdock/services"
)

// 版本更新日志（CHANGELOG.md）
//
// 数据源是仓库根目录的 CHANGELOG.md，由 main.go 用 //go:embed 内嵌后经构造器注入——
// 不能在本包直接 embed：//go:embed 无法引用上级目录的文件。
// 双用途链路里的「app 内展示」这一条：设置 → 关于的「版本更新日志」读本方法；
// 另一条「CI 更新说明」由 release.yml 提取当前 tag 段落塞进签名 manifest，两边格式约定一致。
//
// 文件格式约定（解析与 CI 提取共用，改任一侧先对齐）：
//
//	## vX.Y.Z          段标题，必须与 tag 名完全一致
//	YYYY-MM-DD         可选日期行（CI 提取时跳过，仅 app 内展示用）
//	- 要点条目          面向用户的功能描述，不是 commit 主题
//
// 历史版本段落只增不删：app 内展示的是「装的这个包里记录过什么」，删了就看不到了。

// ChangelogEntry 解析后的单个版本条目
type ChangelogEntry struct {
	Version string   `json:"version"`        // 带 v 前缀，如 v0.0.63
	Date    string   `json:"date,omitempty"` // YYYY-MM-DD，段内日期行
	Items   []string `json:"items"`          // `- ` 要点条目
}

var (
	changelogHeadingRe = regexp.MustCompile(`^##\s+(v[0-9][0-9.]*)\s*$`)
	changelogDateRe    = regexp.MustCompile(`^(\d{4}-\d{2}-\d{2})\s*$`)
	changelogItemRe    = regexp.MustCompile(`^[-*]\s+(.*)$`)
)

// parseChangelog 把 CHANGELOG.md 解析成版本条目列表（保持文件顺序，最新在前）。
// 解析宁松勿严：识别不了的行直接跳过，不因个别段落格式漂移而整体报错——
// 这份文件是人手维护的，容错比校验更重要。
func parseChangelog(md string) []ChangelogEntry {
	if strings.TrimSpace(md) == "" {
		return nil
	}
	var out []ChangelogEntry
	var cur *ChangelogEntry
	flush := func() {
		if cur != nil {
			out = append(out, *cur)
			cur = nil
		}
	}
	for _, line := range strings.Split(md, "\n") {
		line = strings.TrimRight(line, " \t\r")
		if m := changelogHeadingRe.FindStringSubmatch(line); m != nil {
			flush()
			cur = &ChangelogEntry{Version: m[1], Items: []string{}}
			continue
		}
		if cur == nil {
			continue // 段落前的说明文字（# 标题、> 引用块）不进结果
		}
		if m := changelogDateRe.FindStringSubmatch(line); m != nil {
			if cur.Date == "" {
				cur.Date = m[1]
			}
			continue
		}
		if m := changelogItemRe.FindStringSubmatch(line); m != nil {
			if item := strings.TrimSpace(m[1]); item != "" {
				cur.Items = append(cur.Items, item)
			}
		}
	}
	flush()
	return out
}

// GetChangelog 返回应用内置的版本更新日志（随 exe 打包，纯内存解析不发网络）。
// lang 以 "en" 开头（en-US）取英文分册，其余（含空串）取中文主文件；
// 英文分册缺失时回退中文——宁可显示中文也不给空白。
func (a *UpdateService) GetChangelog(lang string) *services.ApiResult {
	md := a.changelog
	if strings.HasPrefix(strings.ToLower(lang), "en") && a.changelogEn != "" {
		md = a.changelogEn
	}
	return services.Ok(parseChangelog(md))
}
