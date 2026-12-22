//go:build production

package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// 生产 embed 的路径带 frontend/dist_gz/ 前缀；这个测试直接打真实的
// assetHandler()，防止再出现未 fs.Sub 导致 "/" 404、白屏 index.html not found。
func TestProductionAssetHandlerServesIndex(t *testing.T) {
	h := assetHandler()
	for _, target := range []string{"/", "/index.html"} {
		req := httptest.NewRequest(http.MethodGet, target, nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: status = %d, want 200", target, rec.Code)
		}
		if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
			t.Errorf("%s: Content-Type = %q, want text/html", target, ct)
		}
		body, _ := io.ReadAll(rec.Result().Body)
		if !strings.Contains(strings.ToLower(string(body)), "<!doctype html") {
			t.Errorf("%s: body does not look like index.html (len=%d)", target, len(body))
		}
	}

	req := httptest.NewRequest(http.MethodGet, "/no-such-file.js", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Errorf("missing file: status = %d, want 404", rec.Code)
	}
}
