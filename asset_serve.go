package main

import (
	"bytes"
	"compress/gzip"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path"
	"strconv"
	"strings"
	"time"
)

// 生产资源服务：从预压缩的 dist_gz（见 frontend/scripts/gzip-dist.mjs）读取资源。
//
// dist_gz 的布局与 dist 一一对应，只是可压缩文件多了一个 .gz 后缀：
//   - 原样文件：assets/app.js（STORE_EXT 里的已压缩格式）
//   - 压缩文件：assets/app.js.gz，以及无扩展名/目录下的 index.html.gz
//
// 两种输出方式共用同一套路径解析与 Content-Type：
//   - 默认：Go 侧 gunzip 后以普通响应输出（与 Wails 原生字节级一致，
//     WebView 无感知；解压后的数据在 Windows 上本来也会被 Wails 整包缓冲）。
//   - QD_ASSET_RAW_GZIP=1：浏览器接受 gzip 时直出 gz 字节 + Content-Encoding: gzip，
//     省一次 Go 解压并让传输缓冲更小。该行为依赖 WebView 对 WebResourceRequested
//     响应的解码，需真机验证后才考虑设为默认。

type gzipAssetHandler struct {
	fs      fs.FS
	rawGzip bool
}

func newGzipAssetHandler(assets fs.FS) http.Handler {
	return &gzipAssetHandler{
		fs:      assets,
		rawGzip: os.Getenv("QD_ASSET_RAW_GZIP") == "1",
	}
}

type assetEntry struct {
	name string // 逻辑文件名（不含 .gz），用于 MIME 判断
	data []byte // 文件内容（gz 为压缩字节）
	gz   bool   // data 是否为 gzip 压缩流
}

func (h *gzipAssetHandler) ServeHTTP(rw http.ResponseWriter, req *http.Request) {
	rel := path.Clean(strings.TrimPrefix(req.URL.Path, "/"))
	if rel == "." {
		rel = ""
	}
	trailingSlash := strings.HasSuffix(req.URL.Path, "/")

	entry, ok := h.lookup(rel, trailingSlash)
	if !ok {
		http.NotFound(rw, req)
		return
	}
	h.serve(rw, req, entry)
}

// lookup 对齐 Wails 原生资源服务的回退顺序：
//  1. "/" 或目录路径 → 目录下 index.html
//  2. 原路径（含原名+.gz）
//  3. 无扩展名路径 → +".html"（含 +".html.gz"）
func (h *gzipAssetHandler) lookup(rel string, trailingSlash bool) (assetEntry, bool) {
	if rel == "" {
		return h.findFile("index.html")
	}
	if !trailingSlash {
		if entry, ok := h.findFile(rel); ok {
			return entry, true
		}
		if path.Ext(rel) == "" {
			if entry, ok := h.findFile(rel + ".html"); ok {
				return entry, true
			}
		}
		return assetEntry{}, false
	}
	if path.Ext(rel) == "" {
		if entry, ok := h.findFile(path.Join(rel, "index.html")); ok {
			return entry, true
		}
	}
	return assetEntry{}, false
}

// findFile 先找原样文件，再找 <name>.gz；目录不算命中。
func (h *gzipAssetHandler) findFile(name string) (assetEntry, bool) {
	if !fs.ValidPath(name) {
		return assetEntry{}, false
	}
	if data, ok := h.readFile(name); ok {
		return assetEntry{name: name, data: data}, true
	}
	if data, ok := h.readFile(name + ".gz"); ok {
		return assetEntry{name: name, data: data, gz: true}, true
	}
	return assetEntry{}, false
}

func (h *gzipAssetHandler) readFile(name string) ([]byte, bool) {
	f, err := h.fs.Open(name)
	if err != nil {
		return nil, false
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || st.IsDir() {
		return nil, false
	}
	data, err := io.ReadAll(f)
	if err != nil {
		return nil, false
	}
	return data, true
}

func (h *gzipAssetHandler) serve(rw http.ResponseWriter, req *http.Request, entry assetEntry) {
	header := rw.Header()
	contentType := assetContentType(entry.name, entry.data, entry.gz)
	header.Set("Content-Type", contentType)

	if entry.gz {
		// 同一资源有压缩/未压缩两种表示，缓存与代理需按请求头区分。
		header.Add("Vary", "Accept-Encoding")

		if h.rawGzip && acceptsGzip(req.Header.Get("Accept-Encoding")) {
			header.Set("Content-Encoding", "gzip")
			header.Set("Content-Length", strconv.Itoa(len(entry.data)))
			rw.WriteHeader(http.StatusOK)
			if req.Method != http.MethodHead {
				_, _ = rw.Write(entry.data)
			}
			return
		}

		data, err := gunzip(entry.data)
		if err != nil {
			header.Del("Content-Type")
			http.Error(rw, "asset decode error", http.StatusInternalServerError)
			return
		}
		entry.data = data
	}

	// 零 modtime：不发 Last-Modified / ETag，也不响应条件请求返回 304。
	// Windows WebView2 对 304 的处理会挂起后续请求与 IPC（见 Wails
	// assetserver/webview/request_windows.go 注释），Wails 请求侧已剥掉条件头，
	// 响应侧也不能再造出它们。ServeContent 同时补齐 HEAD/Range/Content-Length。
	http.ServeContent(rw, req, entry.name, time.Time{}, bytes.NewReader(entry.data))
}

func gunzip(data []byte) ([]byte, error) {
	zr, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	defer zr.Close()
	return io.ReadAll(zr)
}

// acceptsGzip 判断 Accept-Encoding 是否接受 gzip：支持 q 权重（q=0 拒绝）、
// 显式 gzip/x-gzip 以及通配符 *。
func acceptsGzip(header string) bool {
	if strings.TrimSpace(header) == "" {
		return false
	}
	starQ := -1.0
	for _, part := range strings.Split(header, ",") {
		coding, params, _ := strings.Cut(part, ";")
		coding = strings.ToLower(strings.TrimSpace(coding))
		if coding == "" {
			continue
		}
		q := 1.0
		for _, p := range strings.Split(params, ";") {
			k, v, ok := strings.Cut(strings.TrimSpace(p), "=")
			if ok && strings.EqualFold(strings.TrimSpace(k), "q") {
				if f, err := strconv.ParseFloat(strings.TrimSpace(v), 64); err == nil {
					q = f
				}
			}
		}
		switch coding {
		case "gzip", "x-gzip":
			return q > 0
		case "*":
			starQ = q
		}
	}
	return starQ > 0
}

func assetContentType(name string, data []byte, compressed bool) string {
	if ct, ok := assetContentTypes[strings.ToLower(path.Ext(name))]; ok {
		return ct
	}
	// gz 字节无法嗅探；直出模式下未知扩展名只能回退 octet-stream。
	if !compressed {
		if ct := http.DetectContentType(data); ct != "" {
			return ct
		}
	}
	return "application/octet-stream"
}

// 与 Wails assetserver/mimecache.go 的 mimeTypesByExt 保持一致（本机
// mime.TypeByExtension 对 .ttf/.woff2 等返回空，不能依赖 stdlib），另补
// .pfb / .bcmap（pdf.js 的字体与 CMap 数据）。
var assetContentTypes = map[string]string{
	// HTML
	".htm":  "text/html; charset=utf-8",
	".html": "text/html; charset=utf-8",

	// CSS/JS
	".css": "text/css; charset=utf-8",
	".js":  "text/javascript; charset=utf-8",
	".mjs": "text/javascript; charset=utf-8",
	".ts":  "application/x-typescript; charset=utf-8",
	".tsx": "application/x-typescript; charset=utf-8",
	".jsx": "text/javascript; charset=utf-8",

	// Data formats
	".json": "application/json",
	".xml":  "text/xml; charset=utf-8",
	".yaml": "text/yaml; charset=utf-8",
	".yml":  "text/yaml; charset=utf-8",
	".toml": "text/toml; charset=utf-8",

	// Images
	".png":  "image/png",
	".jpg":  "image/jpeg",
	".jpeg": "image/jpeg",
	".gif":  "image/gif",
	".webp": "image/webp",
	".avif": "image/avif",
	".svg":  "image/svg+xml",
	".ico":  "image/x-icon",
	".bmp":  "image/bmp",
	".tiff": "image/tiff",
	".tif":  "image/tiff",

	// Fonts
	".woff":  "font/woff",
	".woff2": "font/woff2",
	".ttf":   "font/ttf",
	".otf":   "font/otf",
	".eot":   "application/vnd.ms-fontobject",
	".pfb":   "application/octet-stream",

	// pdf.js CMap 数据
	".bcmap": "application/octet-stream",

	// Audio
	".mp3":  "audio/mpeg",
	".wav":  "audio/wav",
	".ogg":  "audio/ogg",
	".m4a":  "audio/mp4",
	".aac":  "audio/aac",
	".flac": "audio/flac",
	".opus": "audio/opus",

	// Video
	".mp4":  "video/mp4",
	".webm": "video/webm",
	".ogv":  "video/ogg",
	".mov":  "video/quicktime",
	".avi":  "video/x-msvideo",
	".mkv":  "video/x-matroska",
	".m4v":  "video/mp4",

	// Documents
	".pdf": "application/pdf",
	".txt": "text/plain; charset=utf-8",
	".md":  "text/markdown; charset=utf-8",

	// Archives
	".zip": "application/zip",
	".gz":  "application/gzip",
	".tar": "application/x-tar",

	// WebAssembly
	".wasm": "application/wasm",

	// Source maps
	".map": "application/json",
}
