package main

import (
	"bytes"
	"compress/gzip"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"
)

func gzBytes(t *testing.T, s string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	if _, err := zw.Write([]byte(s)); err != nil {
		t.Fatalf("gzip write: %v", err)
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("gzip close: %v", err)
	}
	return buf.Bytes()
}

func testDistGz(t *testing.T) fstest.MapFS {
	t.Helper()
	gz := func(s string) *fstest.MapFile {
		return &fstest.MapFile{Data: gzBytes(t, s)}
	}
	return fstest.MapFS{
		"index.html.gz":          gz("<html>root</html>"),
		"about.html.gz":          gz("<html>about</html>"),
		"assets/app.js.gz":       gz("console.log(1)"),
		"assets/style.css.gz":    gz("body{}"),
		"img/logo.png":           &fstest.MapFile{Data: []byte("\x89PNG\r\n\x1a\nrawbytes")},
		"fonts/a.ttf.gz":         gz("ttf-bytes"),
		"fonts/a.woff2":          &fstest.MapFile{Data: []byte("woff2-bytes")},
		"pdfjs/a.bcmap.gz":       gz("cmap"),
		"pdfjs/a.pfb.gz":         gz("pfb"),
		"pdfjs/wasm/a.wasm.gz":   gz("wasm"),
		"docs/index.html.gz":     gz("<html>docs</html>"),
		"LICENSE":                &fstest.MapFile{Data: []byte("MIT")},
		"data/blob.gz":           gz("blob"),
		"assets/corrupt.js.gz":   &fstest.MapFile{Data: []byte("not-gzip")},
		"secret/outside.font.gz": gz("x"),
	}
}

func doReq(h http.Handler, method, target string, headers map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, target, nil)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestGzipAssetHandlerDecodedMode(t *testing.T) {
	h := &gzipAssetHandler{fs: testDistGz(t), rawGzip: false}

	cases := []struct {
		path        string
		wantBody    string
		wantType    string
		wantVary    bool
		wantRawBody []byte
	}{
		{path: "/", wantBody: "<html>root</html>", wantType: "text/html; charset=utf-8", wantVary: true},
		{path: "/assets/app.js", wantBody: "console.log(1)", wantType: "text/javascript; charset=utf-8", wantVary: true},
		{path: "/assets/app.js?v=1", wantBody: "console.log(1)", wantType: "text/javascript; charset=utf-8", wantVary: true},
		{path: "/assets/style.css", wantBody: "body{}", wantType: "text/css; charset=utf-8", wantVary: true},
		{path: "/about", wantBody: "<html>about</html>", wantType: "text/html; charset=utf-8", wantVary: true},
		{path: "/docs/", wantBody: "<html>docs</html>", wantType: "text/html; charset=utf-8", wantVary: true},
		{path: "/fonts/a.ttf", wantBody: "ttf-bytes", wantType: "font/ttf", wantVary: true},
		{path: "/pdfjs/a.bcmap", wantBody: "cmap", wantType: "application/octet-stream", wantVary: true},
		{path: "/pdfjs/a.pfb", wantBody: "pfb", wantType: "application/octet-stream", wantVary: true},
		{path: "/pdfjs/wasm/a.wasm", wantBody: "wasm", wantType: "application/wasm", wantVary: true},
		{path: "/img/logo.png", wantRawBody: []byte("\x89PNG\r\n\x1a\nrawbytes"), wantType: "image/png"},
		{path: "/fonts/a.woff2", wantRawBody: []byte("woff2-bytes"), wantType: "font/woff2"},
	}

	for _, tc := range cases {
		rec := doReq(h, http.MethodGet, tc.path, map[string]string{"Accept-Encoding": "gzip, deflate"})
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: status = %d, want 200", tc.path, rec.Code)
		}
		if got := rec.Header().Get("Content-Type"); got != tc.wantType {
			t.Errorf("%s: Content-Type = %q, want %q", tc.path, got, tc.wantType)
		}
		if got := rec.Header().Get("Content-Encoding"); got != "" {
			t.Errorf("%s: Content-Encoding = %q, want empty in decoded mode", tc.path, got)
		}
		if got := strings.Contains(rec.Header().Get("Vary"), "Accept-Encoding"); got != tc.wantVary {
			t.Errorf("%s: Vary = %q, wantVary=%v", tc.path, rec.Header().Get("Vary"), tc.wantVary)
		}
		if tc.wantRawBody != nil {
			if !bytes.Equal(rec.Body.Bytes(), tc.wantRawBody) {
				t.Errorf("%s: body = %q, want raw %q", tc.path, rec.Body.Bytes(), tc.wantRawBody)
			}
		} else {
			if got := rec.Body.String(); got != tc.wantBody {
				t.Errorf("%s: body = %q, want %q", tc.path, got, tc.wantBody)
			}
		}
		if got := rec.Header().Get("Content-Length"); got != strconv.Itoa(rec.Body.Len()) && got != "" {
			t.Errorf("%s: Content-Length = %q, body len = %d", tc.path, got, rec.Body.Len())
		}
		if rec.Header().Get("ETag") != "" || rec.Header().Get("Last-Modified") != "" {
			t.Errorf("%s: must not emit ETag/Last-Modified, got %v", tc.path, rec.Header())
		}
	}
}

func TestGzipAssetHandlerDecodedModeSniffFallback(t *testing.T) {
	h := &gzipAssetHandler{fs: testDistGz(t), rawGzip: false}
	rec := doReq(h, http.MethodGet, "/LICENSE", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if got := rec.Body.String(); got != "MIT" {
		t.Fatalf("body = %q, want MIT", got)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/plain") {
		t.Errorf("Content-Type = %q, want text/plain*", ct)
	}
}

func TestGzipAssetHandlerRawMode(t *testing.T) {
	fsys := testDistGz(t)
	h := &gzipAssetHandler{fs: fsys, rawGzip: true}
	gzApp := fsys["assets/app.js.gz"].Data

	cases := []struct {
		name     string
		path     string
		encoding string
		wantGzip bool
		wantBody string
		wantCT   string
	}{
		{name: "gzip accepted", path: "/assets/app.js", encoding: "gzip, deflate, br", wantGzip: true, wantCT: "text/javascript; charset=utf-8"},
		{name: "no accept-encoding", path: "/assets/app.js", encoding: "", wantGzip: false, wantBody: "console.log(1)", wantCT: "text/javascript; charset=utf-8"},
		{name: "q=0 rejected", path: "/assets/app.js", encoding: "gzip;q=0, deflate", wantGzip: false, wantBody: "console.log(1)", wantCT: "text/javascript; charset=utf-8"},
		{name: "wildcard accepted", path: "/assets/app.js", encoding: "*", wantGzip: true, wantCT: "text/javascript; charset=utf-8"},
		{name: "weighted gzip", path: "/assets/app.js", encoding: "br, gzip;q=0.5", wantGzip: true, wantCT: "text/javascript; charset=utf-8"},
		{name: "unknown ext raw gzip", path: "/data/blob", encoding: "gzip", wantGzip: true, wantCT: "application/octet-stream"},
	}

	for _, tc := range cases {
		rec := doReq(h, http.MethodGet, tc.path, map[string]string{"Accept-Encoding": tc.encoding})
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: status = %d, want 200", tc.name, rec.Code)
		}
		if got := rec.Header().Get("Content-Type"); got != tc.wantCT {
			t.Errorf("%s: Content-Type = %q, want %q", tc.name, got, tc.wantCT)
		}
		if !strings.Contains(rec.Header().Get("Vary"), "Accept-Encoding") {
			t.Errorf("%s: missing Vary: Accept-Encoding", tc.name)
		}
		if tc.wantGzip {
			if got := rec.Header().Get("Content-Encoding"); got != "gzip" {
				t.Errorf("%s: Content-Encoding = %q, want gzip", tc.name, got)
			}
			if tc.path == "/assets/app.js" {
				if !bytes.Equal(rec.Body.Bytes(), gzApp) {
					t.Errorf("%s: body is not raw gz bytes", tc.name)
				}
				if got := rec.Header().Get("Content-Length"); got != strconv.Itoa(len(gzApp)) {
					t.Errorf("%s: Content-Length = %q, want %d", tc.name, got, len(gzApp))
				}
			}
		} else {
			if got := rec.Header().Get("Content-Encoding"); got != "" {
				t.Errorf("%s: Content-Encoding = %q, want empty", tc.name, got)
			}
			if got := rec.Body.String(); got != tc.wantBody {
				t.Errorf("%s: body = %q, want %q", tc.name, got, tc.wantBody)
			}
		}
	}

	// HEAD 直出模式：有头无体
	rec := doReq(h, http.MethodHead, "/assets/app.js", map[string]string{"Accept-Encoding": "gzip"})
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Encoding") != "gzip" {
		t.Fatalf("HEAD: status=%d CE=%q", rec.Code, rec.Header().Get("Content-Encoding"))
	}
	if rec.Header().Get("Content-Length") != strconv.Itoa(len(gzApp)) {
		t.Errorf("HEAD Content-Length = %q, want %d", rec.Header().Get("Content-Length"), len(gzApp))
	}
	if rec.Body.Len() != 0 {
		t.Errorf("HEAD body len = %d, want 0", rec.Body.Len())
	}

	// 原样文件（png）即使客户端支持 gzip 也不应带 Content-Encoding/Vary
	rec = doReq(h, http.MethodGet, "/img/logo.png", map[string]string{"Accept-Encoding": "gzip"})
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Encoding") != "" || rec.Header().Get("Vary") != "" {
		t.Errorf("raw png: status=%d CE=%q Vary=%q", rec.Code, rec.Header().Get("Content-Encoding"), rec.Header().Get("Vary"))
	}
}

func TestGzipAssetHandlerNotFoundAndErrors(t *testing.T) {
	h := &gzipAssetHandler{fs: testDistGz(t), rawGzip: false}
	for _, p := range []string{"/missing.js", "/assets", "/../secret", "/img/logo.png/extra"} {
		rec := doReq(h, http.MethodGet, p, nil)
		if rec.Code != http.StatusNotFound {
			t.Errorf("%s: status = %d, want 404", p, rec.Code)
		}
	}

	rec := doReq(h, http.MethodGet, "/assets/corrupt.js", nil)
	if rec.Code != http.StatusInternalServerError {
		t.Errorf("corrupt gz: status = %d, want 500", rec.Code)
	}

	// 解压分支走 http.ServeContent：HEAD 无体、Range 返回 206 片段
	rec = doReq(h, http.MethodHead, "/assets/app.js", nil)
	if rec.Code != http.StatusOK || rec.Body.Len() != 0 {
		t.Errorf("HEAD decoded: status=%d bodyLen=%d", rec.Code, rec.Body.Len())
	}
	rec = doReq(h, http.MethodGet, "/assets/app.js", map[string]string{"Range": "bytes=0-2"})
	if rec.Code != http.StatusPartialContent || rec.Body.String() != "con" {
		t.Errorf("Range decoded: status=%d body=%q", rec.Code, rec.Body.String())
	}
}

func TestAcceptsGzip(t *testing.T) {
	cases := []struct {
		header string
		want   bool
	}{
		{"", false},
		{"gzip", true},
		{"gzip, deflate, br", true},
		{"GZIP", true},
		{"x-gzip", true},
		{"gzip;q=0", false},
		{"gzip; q=0.000", false},
		{"gzip;q=0.5", true},
		{"deflate, br", false},
		{"*", true},
		{"*;q=0", false},
		{"gzip;q=0, *", false},
		{"deflate, *;q=0.1", true},
		{"identity", false},
	}
	for _, tc := range cases {
		if got := acceptsGzip(tc.header); got != tc.want {
			t.Errorf("acceptsGzip(%q) = %v, want %v", tc.header, got, tc.want)
		}
	}
}
