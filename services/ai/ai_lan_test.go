package ai

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestLanPasswordAndCookie(t *testing.T) {
	sessionSalt := lanRandomHex(16)
	cfg := &lanConfig{
		Port:         9231,
		SessionSalt:  sessionSalt,
		PasswordHash: lanMakePasswordHash("secret123"),
	}
	if !lanPasswordOK(cfg, "secret123") || lanPasswordOK(cfg, "wrong") {
		t.Fatal("密码校验失败")
	}
	req := httptest.NewRequest(http.MethodGet, "/lan/me", nil)
	req.AddCookie(&http.Cookie{Name: lanCookieName, Value: lanCookieValue(sessionSalt)})
	if !lanAuthed(req, cfg) {
		t.Fatal("正确 Cookie 应通过鉴权")
	}
	// 改密码轮换会话盐 → 旧 Cookie 立即失效
	cfg.SessionSalt = lanRandomHex(16)
	if lanAuthed(req, cfg) {
		t.Fatal("改密码后旧 Cookie 必须失效")
	}
	noPwd := &lanConfig{Port: 9231}
	if lanPasswordOK(noPwd, "") || lanAuthed(req, noPwd) {
		t.Fatal("未设密码时禁止登录与鉴权通过")
	}
}

func TestLanLoginHandler(t *testing.T) {
	sessionSalt := lanRandomHex(16)
	svc := &AIService{lanCfg: &lanConfig{
		Port:         9231,
		SessionSalt:  sessionSalt,
		PasswordHash: lanMakePasswordHash("secret123"),
	}}
	s := &lanServer{svc: svc, fails: map[string]*lanLoginFail{}}

	w := httptest.NewRecorder()
	s.handleMe(w, httptest.NewRequest(http.MethodGet, "/lan/me", nil))
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("未登录 /lan/me = %d，期望 401", w.Code)
	}

	bad := httptest.NewRequest(http.MethodPost, "/lan/login", strings.NewReader(`{"password":"bad"}`))
	w = httptest.NewRecorder()
	s.handleLogin(w, bad)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("错误密码 = %d，期望 401", w.Code)
	}

	ok := httptest.NewRequest(http.MethodPost, "/lan/login", strings.NewReader(`{"password":"secret123"}`))
	w = httptest.NewRecorder()
	s.handleLogin(w, ok)
	if w.Code != http.StatusOK || len(w.Result().Cookies()) == 0 {
		t.Fatalf("正确密码应下发 Cookie，code=%d", w.Code)
	}
	me := httptest.NewRequest(http.MethodGet, "/lan/me", nil)
	me.AddCookie(w.Result().Cookies()[0])
	w = httptest.NewRecorder()
	s.handleMe(w, me)
	if w.Code != http.StatusOK {
		t.Fatalf("带 Cookie 的 /lan/me = %d，期望 200", w.Code)
	}
}

func TestLanEmbeddedAssets(t *testing.T) {
	page, err := lanPageFS.ReadFile("lan/index.html")
	if err != nil {
		t.Fatal(err)
	}
	for _, ref := range []string{"/favicon.ico", "/apple-touch-icon.png", "/lan/theme.css", "/lan/vendor/marked.umd.js", "/lan/vendor/purify.min.js", "/lan/spaces", "/lan/running", "/lan/fork", "ai-sources", "ai-msg-stat", "本轮用量", "朗读这条回复", "显示更多（还有 "} {
		if !strings.Contains(string(page), ref) {
			t.Errorf("手机页缺少引用 %q", ref)
		}
	}
	for _, asset := range []string{"lan/favicon.ico", "lan/apple-touch-icon.png", "lan/theme.css", "lan/vendor/marked.umd.js", "lan/vendor/purify.min.js"} {
		if b, err := lanPageFS.ReadFile(asset); err != nil || len(b) == 0 {
			t.Errorf("embed 资源 %s 缺失或为空: %v", asset, err)
		}
	}
	w := httptest.NewRecorder()
	(&lanServer{}).handleThemeCSS(w, httptest.NewRequest(http.MethodGet, "/lan/theme.css", nil))
	if w.Code != http.StatusOK || !strings.HasPrefix(w.Header().Get("Content-Type"), "text/css") || !strings.Contains(w.Body.String(), "--color-bg-primary") {
		t.Fatalf("/lan/theme.css 响应异常: code=%d ctype=%q len=%d", w.Code, w.Header().Get("Content-Type"), w.Body.Len())
	}
	for _, tc := range []struct{ path, ctype string }{{"/favicon.ico", "image/x-icon"}, {"/apple-touch-icon.png", "image/png"}} {
		w := httptest.NewRecorder()
		s := &lanServer{}
		if tc.path == "/favicon.ico" {
			s.handleFavicon(w, httptest.NewRequest(http.MethodGet, tc.path, nil))
		} else {
			s.handleAppleTouchIcon(w, httptest.NewRequest(http.MethodGet, tc.path, nil))
		}
		if w.Code != http.StatusOK || w.Header().Get("Content-Type") != tc.ctype || w.Body.Len() == 0 {
			t.Errorf("%s 响应异常: code=%d ctype=%q len=%d", tc.path, w.Code, w.Header().Get("Content-Type"), w.Body.Len())
		}
	}
}

func TestLanRunningHandler(t *testing.T) {
	sessionSalt := lanRandomHex(16)
	svc := &AIService{lanCfg: &lanConfig{
		Port:         9231,
		SessionSalt:  sessionSalt,
		PasswordHash: lanMakePasswordHash("secret123"),
	}}
	s := &lanServer{svc: svc, fails: map[string]*lanLoginFail{}}

	w := httptest.NewRecorder()
	s.handleRunning(w, httptest.NewRequest(http.MethodGet, "/lan/running", nil))
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("未登录 /lan/running = %d，期望 401", w.Code)
	}
	svc.runningConvs.Store("conv-running", struct{}{})
	defer svc.runningConvs.Delete("conv-running")
	req := httptest.NewRequest(http.MethodGet, "/lan/running", nil)
	req.AddCookie(&http.Cookie{Name: lanCookieName, Value: lanCookieValue(sessionSalt)})
	w = httptest.NewRecorder()
	s.handleRunning(w, req)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "conv-running") {
		t.Fatalf("运行中会话列表 = %d %s，期望包含 conv-running", w.Code, w.Body.String())
	}
}
