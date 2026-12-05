package services

import (
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
)

// staleConnRT 模拟第一次请求拿到「连接被对端关掉」、第二次成功。
type staleConnRT struct {
	calls       int
	err         error
	secondClose bool
}

func (rt *staleConnRT) RoundTrip(req *http.Request) (*http.Response, error) {
	rt.calls++
	if rt.calls == 1 && rt.err != nil {
		return nil, rt.err
	}
	if rt.calls == 2 {
		rt.secondClose = req.Close
	}
	return &http.Response{
		StatusCode: http.StatusOK,
		Body:       io.NopCloser(strings.NewReader("ok")),
		Header:     make(http.Header),
		Request:    req,
	}, nil
}

const staleConnErr = `Get "http://example.com/": read tcp 192.168.0.96:52217->39.100.105.18:8888: wsarecv: An existing connection was forcibly closed by the remote host.`

func TestDoMonitorRequestRetryStaleConn(t *testing.T) {
	rt := &staleConnRT{err: errors.New(staleConnErr)}
	client := &http.Client{Transport: rt}
	req, _ := http.NewRequest(http.MethodGet, "http://example.com/", nil)

	resp, err := doMonitorRequest(client, req)
	if err != nil {
		t.Fatalf("重试后应成功，实际 %v", err)
	}
	defer resp.Body.Close()
	if rt.calls != 2 {
		t.Fatalf("应重试 1 次，实际调用 %d 次", rt.calls)
	}
	if !rt.secondClose {
		t.Fatal("重试必须 Close=true 强制新连接，否则还会复用同一条死连接")
	}
}

func TestDoMonitorRequestNoRetry(t *testing.T) {
	cases := []struct {
		name   string
		method string
		err    error
	}{
		{"非幂等方法不重试", http.MethodPost, errors.New(staleConnErr)},
		{"非瞬时错误不重试", http.MethodGet, errors.New("dial tcp: connect: connection refused")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rt := &staleConnRT{err: tc.err}
			client := &http.Client{Transport: rt}
			req, _ := http.NewRequest(tc.method, "http://example.com/", strings.NewReader("x"))
			if _, err := doMonitorRequest(client, req); err == nil {
				t.Fatal("首次失败应原样返回错误")
			}
			if rt.calls != 1 {
				t.Fatalf("不应重试，实际调用 %d 次", rt.calls)
			}
		})
	}
}

func TestIsStaleConnError(t *testing.T) {
	cases := []struct {
		err  string
		want bool
	}{
		{staleConnErr, true},
		{`Get "http://x": read tcp 1.2.3.4:80->5.6.7.8:80: connection reset by peer`, true},
		{"write tcp: broken pipe", true},
		{"EOF", true},
		{"context deadline exceeded", false},
		{"", false},
	}
	for _, tc := range cases {
		got := isStaleConnError(errors.New(tc.err))
		if got != tc.want {
			t.Errorf("isStaleConnError(%q) = %v, want %v", tc.err, got, tc.want)
		}
	}
	if isStaleConnError(nil) {
		t.Error("nil 不应算瞬时错误")
	}
}

func TestFriendlyMonitorNetError(t *testing.T) {
	cases := []struct {
		err  string
		want string
	}{
		// 截图里的真实案例：Windows wsarecv 强制断开
		{staleConnErr, "服务器断开了连接"},
		{`Get "http://x/": read tcp 1.2.3.4:80->5.6.7.8:80: connection reset by peer`, "服务器断开了连接"},
		{"dial tcp 1.2.3.4:80: connect: connection refused", "服务器拒绝连接"},
		{"dial tcp: lookup example.com: no such host", "域名无法解析"},
		{`Get "http://x/": context deadline exceeded (Client.Timeout exceeded while awaiting headers)`, "请求超时"},
		{"net/http: TLS handshake timeout", "HTTPS 证书或握手失败"},
		{"x509: certificate has expired or is not yet valid", "HTTPS 证书已过期"},
		{"x509: certificate is valid for a.com, not b.com", "HTTPS 证书域名不匹配"},
		{"dial tcp 1.2.3.4:80: connectex: no route to host", "网络不可达"},
		{"EOF", "服务器未返回响应就关闭了连接"},
		// 没命中的未知错误应原样保留，不能翻译错
		{"some totally unknown failure", "some totally unknown failure"},
	}
	for _, tc := range cases {
		got := friendlyMonitorNetError(errors.New(tc.err))
		if !strings.HasPrefix(got, tc.want) {
			t.Errorf("friendlyMonitorNetError(%q) = %q, 期望以 %q 开头", tc.err, got, tc.want)
		}
	}
}
