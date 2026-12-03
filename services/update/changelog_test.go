package update

import (
	"reflect"
	"testing"
)

// 守卫 parseChangelog：格式约定是「人手维护的文件 + CI 提取」两方共用，
// 解析宁松勿严——识别不了的行跳过，绝不整体报错（见 changelog.go 顶部注释）。
func TestParseChangelog(t *testing.T) {
	md := `# Changelog

> 引用块与段落前说明不进结果。

## v0.0.63

2026-12-03

- 条目 A
- 条目 B

## v0.0.62

2026-12-02

- 条目 C
`
	got := parseChangelog(md)
	want := []ChangelogEntry{
		{Version: "v0.0.63", Date: "2026-12-03", Items: []string{"条目 A", "条目 B"}},
		{Version: "v0.0.62", Date: "2026-12-02", Items: []string{"条目 C"}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("parseChangelog 结果不符\n got: %#v\nwant: %#v", got, want)
	}
}

// 无日期行、空段落、无段落的裸文本都不能炸，逐项验证容错路径。
func TestParseChangelogTolerant(t *testing.T) {
	if got := parseChangelog(""); got != nil {
		t.Fatalf("空输入应返回 nil，实际 %#v", got)
	}
	if got := parseChangelog("随便写的说明文档，没有段落"); got != nil {
		t.Fatalf("无段落输入应返回 nil，实际 %#v", got)
	}
	got := parseChangelog("## v0.1.0\n\n- 只有条目\n\n## v0.0.9\n\n2026-01-02\n\n没有要点的段落文字\n")
	want := []ChangelogEntry{
		{Version: "v0.1.0", Items: []string{"只有条目"}},
		{Version: "v0.0.9", Date: "2026-01-02", Items: []string{}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("容错解析结果不符\n got: %#v\nwant: %#v", got, want)
	}
}
