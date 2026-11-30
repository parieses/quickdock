package system

import "testing"

// FetchSiteFavicons 只接受公网 http(s) 来源：非 http(s) 与私网地址必须被过滤掉，
// 且不能因此发出外网请求（测试里全是会被拒绝的地址）。
func TestFetchSiteFaviconsFiltersUnsafeURLs(t *testing.T) {
	urls := []string{
		"javascript:alert(1)",
		"ftp://example.com/icon.png",
		"http://127.0.0.1:8080/a",
		"not a url",
		"",
	}

	got := NewSystemService(nil).FetchSiteFavicons(urls)
	if got.Code != 0 {
		t.Fatalf("expected success, got code=%d msg=%s", got.Code, got.Msg)
	}
	icons, ok := got.Data.(map[string]string)
	if !ok {
		t.Fatalf("expected map[string]string, got %T", got.Data)
	}
	if len(icons) != 0 {
		t.Fatalf("expected no icons for unsafe URLs, got %v", icons)
	}
}
