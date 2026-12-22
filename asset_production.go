//go:build production

package main

import (
	"embed"
	"fmt"
	"io/fs"
	"net/http"
)

// 生产构建只嵌入构建期预压缩的 frontend/dist_gz（由 frontend/scripts/gzip-dist.mjs
// 在 vite 生产构建末尾生成），不再把未压缩的 dist 打进二进制：本仓 dist 约 30MB，
// 预压缩后约 9.3MB，exe 体积减少约 20MB。
//
// 单独执行 `go build -tags production` 前必须先完成前端构建，否则 embed 匹配不到
// 文件会直接报错。
//
//go:embed all:frontend/dist_gz
var distGzAssets embed.FS

func assetHandler() http.Handler {
	// embed.FS 里的路径带着 frontend/dist_gz/ 前缀，必须先 Sub 到该目录。
	// Wails 原生 AssetFileServerFS 会自动定位 index.html 所在目录并 Sub，自定义
	// handler 不会——漏掉这步时 "/" 查 index.html.gz 失败返回 404，Wails 兜底成
	// "index.html not found"，生产包启动即白屏（v0.0.72 实测踩过）。
	sub, err := fs.Sub(distGzAssets, "frontend/dist_gz")
	if err != nil {
		panic(fmt.Sprintf("embed frontend/dist_gz: %v", err))
	}
	return newGzipAssetHandler(sub)
}
