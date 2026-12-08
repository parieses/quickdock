package linkcheck

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// 状态判定是死链功能唯一会出错的地方：判宽了满屏假死链，判严了真死链看不见。
// 这里把每一档都钉死。
func TestCheckStatusMapping(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ok":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("<html><title>t</title>body</html>"))
		case "/gone":
			w.WriteHeader(http.StatusNotFound)
		case "/forbidden":
			w.WriteHeader(http.StatusForbidden)
		case "/boom":
			w.WriteHeader(http.StatusInternalServerError)
		case "/moved":
			http.Redirect(w, r, "/ok", http.StatusFound)
		default:
			w.WriteHeader(http.StatusOK)
		}
	}))
	defer srv.Close()

	cases := []struct {
		path string
		want Status
		code int
	}{
		{"/ok", StatusOK, 200},
		{"/gone", StatusBroken, 404},
		{"/forbidden", StatusBlocked, 403},
		{"/boom", StatusError, 500},
		// 跳转到同一主机的不同路径 → 视为地址已变（收藏的地址确实指错了地方）
		{"/moved", StatusMoved, 200},
	}
	for _, c := range cases {
		res := Check(context.Background(), srv.URL+c.path, false)
		if res.Status != c.want {
			t.Errorf("%s: status = %s，期望 %s（code=%d）", c.path, res.Status, c.want, res.Code)
		}
		if res.Code != c.code {
			t.Errorf("%s: code = %d，期望 %d", c.path, res.Code, c.code)
		}
	}
}

// 非法地址不该发请求，直接归到 error。
func TestCheckRejectsNonHTTP(t *testing.T) {
	for _, u := range []string{"javascript:void(0)", "file:///c:/x", "", "not a url"} {
		if res := Check(context.Background(), u, false); res.Status != StatusError {
			t.Errorf("%q 应判为 error，实际 %s", u, res.Status)
		}
	}
}

// 深度检查要给出稳定的内容摘要：同内容两次结果必须一致，否则「内容已变」全是误报。
func TestCheckContentHashStable(t *testing.T) {
	body := `<html><body><h1>Hello QuickDock</h1><p>这是正文内容，用于验证摘要口径。</p></body></html>`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(body))
	}))
	defer srv.Close()

	a := Check(context.Background(), srv.URL, true)
	b := Check(context.Background(), srv.URL, true)
	if a.ContentHash == "" {
		t.Fatal("深度检查未产出摘要")
	}
	if a.ContentHash != b.ContentHash {
		t.Errorf("同内容摘要不一致: %s vs %s", a.ContentHash, b.ContentHash)
	}
	// 非深度检查不抓正文
	if c := Check(context.Background(), srv.URL, false); c.ContentHash != "" {
		t.Errorf("非深度检查不该有摘要")
	}
}

// 摘要只认正文文本：脚本、注释、随机 class/token 每次请求都不同，
// 把它们算进摘要会让「内容已变化」每轮都命中——这正是通知刷屏的根因。
func TestTextDigestIgnoresNonContentNoise(t *testing.T) {
	base := `<html><head><meta name="csrf-token" content="TOKEN"><script>var t="TOKEN";</script>` +
		`<style>.c-TOKEN{color:red}</style></head>` +
		`<body><div class="c-TOKEN">正文第一段</div><!-- build:TOKEN --><p>正文第二段，长度够做摘要。</p></body></html>`

	a := textDigest([]byte(strings.ReplaceAll(base, "TOKEN", "aaaa1111")))
	b := textDigest([]byte(strings.ReplaceAll(base, "TOKEN", "bbbb2222")))
	if a == "" {
		t.Fatal("正文摘要为空")
	}
	if a != b {
		t.Errorf("token/class/注释变化不该影响摘要: %s vs %s", a, b)
	}

	// 正文真的改了一个字就必须命中，否则功能等于失效
	c := textDigest([]byte(strings.ReplaceAll(base, "正文第一段", "正文第一段落")))
	if c == a {
		t.Error("正文变化未反映到摘要")
	}

	// 剥完几乎没有文本的页面（纯 JS 骨架）不给基线，避免每轮都算「变了」
	if d := textDigest([]byte(`<html><body><div id="app"></div><script>render()</script></body></html>`)); d != "" {
		t.Errorf("无正文页面应返回空摘要，实际 %s", d)
	}
}
