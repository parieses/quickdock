package websearch

import "testing"

// Bing 结果页：按 b_algo 分块，标题/摘要都从同一块里取。
func TestParseBingResults(t *testing.T) {
	body := []byte(`<ul>
<li class="b_algo" data-id="1"><h2><a href="https://go.dev/doc/">Go <b>文档</b></a></h2><p>官方 <b>文档</b> 首页</p></li>
<li class="b_algo" data-id="2"><h2><a href="https://www.bing.com/ck/a?u=a1aHR0cHM6Ly9leGFtcGxlLmNvbS9wYWdl">中转链接</a></h2></li>
</ul>`)
	results := parseBingResults(body)
	if len(results) != 2 {
		t.Fatalf("应解析出 2 条，实际 %d", len(results))
	}
	if results[0].URL != "https://go.dev/doc/" || results[0].Title != "Go 文档" || results[0].Snippet != "官方 文档 首页" {
		t.Errorf("第一条错误: %+v", results[0])
	}
	if results[1].URL != "https://example.com/page" {
		t.Errorf("Bing 跳转包装没有解包: %q", results[1].URL)
	}
}

// html 端点的解析：链接解包 + 标题/摘要按位配对。
func TestParseHTMLResults(t *testing.T) {
	body := []byte(`<div class="result">
<a rel="nofollow" class="result__a" href="//duckduckgo.com/l/?uddg=https%3A%2F%2Fgo.dev%2Fdoc%2Farticles%2Fwiki&amp;rut=abc">Go <b>Wiki</b> 教程</a>
<a class="result__snippet" href="#">Go 官方的 <b>wiki</b> 示例教程</a>
</div>
<div class="result">
<a rel="nofollow" class="result__a" href="https://example.com/direct">直链结果</a>
<a class="result__snippet" href="#">直接给出的链接</a>
</div>`)
	results := parseHTMLResults(body)
	if len(results) != 2 {
		t.Fatalf("应解析出 2 条，实际 %d", len(results))
	}
	if results[0].URL != "https://go.dev/doc/articles/wiki" {
		t.Errorf("跳转包装没有解包: %q", results[0].URL)
	}
	if results[0].Title != "Go Wiki 教程" {
		t.Errorf("标题含标签未剥: %q", results[0].Title)
	}
	if results[0].Snippet != "Go 官方的 wiki 示例教程" {
		t.Errorf("摘要错误: %q", results[0].Snippet)
	}
	if results[1].URL != "https://example.com/direct" {
		t.Errorf("直链被错误改写: %q", results[1].URL)
	}
}

// lite 端点的解析。
func TestParseLiteResults(t *testing.T) {
	body := []byte(`<tr><td>1.&nbsp;</td><td><a rel="nofollow" href="https://example.com/a" class='result-link'>结果 A</a></td></tr>
<tr><td class="result-snippet">A 的摘要</td></tr>
<tr><td>2.&nbsp;</td><td><a rel="nofollow" href="https://example.com/b" class='result-link'>结果 B</a></td></tr>`)
	results := parseLiteResults(body)
	if len(results) != 2 {
		t.Fatalf("应解析出 2 条，实际 %d", len(results))
	}
	if results[0].URL != "https://example.com/a" || results[0].Snippet != "A 的摘要" {
		t.Errorf("第一条错误: %+v", results[0])
	}
	if results[1].URL != "https://example.com/b" || results[1].Snippet != "" {
		t.Errorf("第二条错误（缺摘要应留空）: %+v", results[1])
	}
}

// 反爬挑战页识别。
func TestAntiBotNote(t *testing.T) {
	if antiBotNote([]byte(`<html>anomaly detected</html>`)) == "" {
		t.Error("anomaly 页应被识别")
	}
	if antiBotNote([]byte(`<html>normal results</html>`)) != "" {
		t.Error("正常页不应误报")
	}
}

// 跳转包装的边界：非 DDG 域名原样、相对地址丢弃、uddg 缺失丢弃。
func TestDecodeDDGLink(t *testing.T) {
	cases := map[string]string{
		"https://example.com/x":                          "https://example.com/x",
		"//duckduckgo.com/l/?uddg=https%3A%2F%2Fa.b%2Fc": "https://a.b/c",
		"/relative/path":                                 "",
		"https://duckduckgo.com/l/?rut=1":                "",
	}
	for in, want := range cases {
		if got := decodeDDGLink(in); got != want {
			t.Errorf("decodeDDGLink(%q) = %q，期望 %q", in, got, want)
		}
	}
}
