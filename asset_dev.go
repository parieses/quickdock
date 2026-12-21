//go:build !production

package main

import (
	"embed"
	"net/http"

	"github.com/wailsapp/wails/v3/pkg/application"
)

// 开发构建（wails3 dev / DEV=true）必须走 Wails 原生资源服务：它会读取
// FRONTEND_DEVSERVER_URL 把请求代理给 vite dev server（HMR 必需），且请求侧
// 已处理条件请求头等 WebView 兼容细节。换成自定义 handler 会让 dev 模式拿不到
// 热更新页面。
//
//go:embed all:frontend/dist
var distAssets embed.FS

func assetHandler() http.Handler {
	return application.AssetFileServerFS(distAssets)
}
