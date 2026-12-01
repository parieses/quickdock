package credentials

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// TestAcceptExtWSConnAllowsExtensionOrigin 守住协作模式握手那道坑：
// coder/websocket 默认会校验 Origin host == Host 头，而扩展的 Origin 是
// chrome-extension://<id>（host 是扩展 ID），会回 403。这里用
// InsecureSkipVerify 关掉库校验，Origin 白名单由 extWS 自己做。
func TestAcceptExtWSConnAllowsExtensionOrigin(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := acceptExtWSConn(w, r)
		if err != nil {
			t.Errorf("扩展 Origin 握手被拒: %v", err)
			return
		}
		_ = conn.Close(websocket.StatusNormalClosure, "done")
	}))
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
	for _, origin := range []string{
		"chrome-extension://abcdefghijklmnop",
		"moz-extension://abcdefghijklmnop",
		"null",
		"",
	} {
		h := http.Header{}
		if origin != "" {
			h.Set("Origin", origin)
		}
		ctx, cancel := context.WithTimeout(context.Background(), testWSDialTimeout)
		conn, resp, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{HTTPHeader: h})
		cancel()
		if err != nil {
			code := 0
			if resp != nil {
				code = resp.StatusCode
			}
			t.Errorf("origin=%q 握手失败 (http=%d): %v", origin, code, err)
			continue
		}
		_ = conn.Close(websocket.StatusNormalClosure, "done")
	}
}

const testWSDialTimeout = 3 * time.Second
