//go:build production

package main

import (
	"embed"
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
	return newGzipAssetHandler(distGzAssets)
}
