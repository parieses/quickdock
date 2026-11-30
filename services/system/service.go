// Package system 系统级服务
// 承载原 AppService 的系统命令/日志目录领域方法。
package system

import (
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"quickdock/internal/platform"
	"quickdock/services"
)

// SystemService 承载系统命令领域方法。
// 本域不依赖宿主 DB，仅调 platform 能力；App 回指宿主以保持统一门面形态。
type SystemService struct {
	App *services.AppService
}

// NewSystemService 创建系统门面服务，App 为宿主服务引用。
func NewSystemService(app *services.AppService) *SystemService {
	return &SystemService{App: app}
}

// LogsInfo 全局日志卡片数据：目录、当前日志文件与最近行
type LogsInfo struct {
	Dir         string   `json:"dir"`
	CurrentFile string   `json:"currentFile"`
	RecentLines []string `json:"recentLines"`
}

// ===== System commands =====

// ExecuteSystemCommand executes a system command (lock/shutdown/restart/sleep/emptytrash)
func (s *SystemService) ExecuteSystemCommand(cmd string) *services.ApiResult {
	if err := platform.RunSystemCommand(cmd); err != nil {
		return services.Fail(fmt.Errorf("ExecuteSystemCommand: %v", err))
	}
	return services.Ok(nil)
}

// CreateDirectory 递归创建本地目录（bound），供建站向导等"先建目录再配置"的流程用。
// 已存在的目录视为成功（幂等），避免向导重跑时报错。
func (s *SystemService) CreateDirectory(path string) *services.ApiResult {
	path = strings.TrimSpace(path)
	if path == "" {
		return services.FailMsg("目录路径不能为空")
	}
	if err := os.MkdirAll(path, 0755); err != nil {
		return services.Fail(fmt.Errorf("CreateDirectory: %v", err))
	}
	return services.Ok(path)
}

// RevealInExplorer 在文件资源管理器中定位目标路径（目录直接打开，文件高亮选中）
func (s *SystemService) RevealInExplorer(path string) *services.ApiResult {
	if err := platform.RevealInExplorer(path); err != nil {
		return services.Fail(fmt.Errorf("RevealInExplorer: %v", err))
	}
	return services.Ok(nil)
}

// GetLogsInfo 返回日志目录、当前日志文件路径与最近 N 行（默认 50）。
// 设置页「日志」卡片用：用户自诊断或一键打开目录给 AI 深度分析。
func (s *SystemService) GetLogsInfo(maxLines int) *services.ApiResult {
	dir := filepath.Join(platform.DefaultDataDir(), "logs")
	day := time.Now().Format("2006-01-02")
	current := filepath.Join(dir, "quickdock-"+day+".log")
	if maxLines <= 0 {
		maxLines = 50
	}
	var lines []string
	if data, err := os.ReadFile(current); err == nil {
		all := strings.Split(string(data), "\n")
		// 去掉尾部空行
		for len(all) > 0 && all[len(all)-1] == "" {
			all = all[:len(all)-1]
		}
		if start := len(all) - maxLines; start > 0 {
			all = all[start:]
		}
		// 倒序（最新在前）
		for i, j := 0, len(all)-1; i < j; i, j = i+1, j-1 {
			all[i], all[j] = all[j], all[i]
		}
		lines = all
	}
	return services.Ok(&LogsInfo{Dir: dir, CurrentFile: current, RecentLines: lines})
}

// OpenLogsDir 在文件资源管理器中打开日志目录
func (s *SystemService) OpenLogsDir() *services.ApiResult {
	dir := filepath.Join(platform.DefaultDataDir(), "logs")
	if err := platform.RevealInExplorer(dir); err != nil {
		return services.Fail(fmt.Errorf("OpenLogsDir: %v", err))
	}
	return services.Ok(nil)
}

// maxFaviconsPerBatch 一次回答的来源数没有上限，但图标抓取要走外网：按 host 去重后
// 再限额，避免模型给出几十个来源时同时发出几十个请求。
const maxFaviconsPerBatch = 24

// FetchSiteFavicons 批量抓 AI 回答里引用的站点图标，返回「原始 URL → base64 data URL」。
// 抓不到的站点不进结果，前端回退默认地球图标。
// 同一 host 只抓一次（FetchFavicon 本身按 host 落盘缓存），并限制并发，防止一次请求
// 占满连接；URL 来自模型输出，非 http(s)  scheme 直接跳过。
func (s *SystemService) FetchSiteFavicons(urls []string) *services.ApiResult {
	iconOf := make(map[string]string, len(urls))
	seen := make(map[string]bool, len(urls))
	var wg sync.WaitGroup
	sem := make(chan struct{}, 4) // 并发上限：与 FetchFavicon 的 2.5s 超时配套
	var mu sync.Mutex
	for _, raw := range urls {
		u, err := url.Parse(raw)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			continue
		}
		host := u.Host
		if seen[host] {
			continue
		}
		seen[host] = true
		if len(seen) > maxFaviconsPerBatch {
			break
		}
		wg.Add(1)
		go func(url, host string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			icon := platform.FetchFavicon(url)
			if icon == "" {
				return
			}
			mu.Lock()
			iconOf[host] = icon
			mu.Unlock()
		}(raw, host)
	}
	wg.Wait()

	// 按 host 回写：同一站点的不同页面共用一份图标
	out := make(map[string]string, len(urls))
	for _, raw := range urls {
		u, err := url.Parse(raw)
		if err != nil {
			continue
		}
		if icon := iconOf[u.Host]; icon != "" {
			out[raw] = icon
		}
	}
	return services.Ok(out)
}
