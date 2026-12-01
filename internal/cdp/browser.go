package cdp

// 无头浏览器生命周期：找 exe → 起进程（--remote-debugging-port=0）→ 从
// stderr / DevToolsActivePort 里等出端口 → 经 HTTP /json/list 取 page target
// 的 WebSocket 地址 → 连上页面调试端点。
//
// 为什么用系统里现成的 Edge/Chrome 而不是内嵌 WebView2 的 CDP：QuickDock
// 自己的 WebView2 挂在 Wails 生命周期里，把调试器插到用户正在用的应用窗口
// 上，导航一次就把主界面带走了。无头子进程是独立的：不受主窗口影响、可以
// 随手杀掉、也不动用户的浏览器会话（独立的临时 user-data-dir）。
//
// 生命周期归调用方：Close 杀进程并清理临时目录；另有 10 分钟不用的浏览器
// 自动回收（见 services/ai/tools/browser.go 的管理器）。

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"quickdock/internal/logger"
	"quickdock/internal/sysutil"
)

// launchTimeout 等调试端口就绪的上限。冷启动首次展开要用几秒，15s 是余量。
const launchTimeout = 15 * time.Second

// Browser 一个受管的无头浏览器实例。
type Browser struct {
	cmd     *exec.Cmd
	port    int
	wsURL   string
	conn    *Conn
	dataDir string
	mu      sync.Mutex
	closed  bool
	lastUse time.Time
	// stderrTail 最近几行 stderr（排障用）：浏览器起不来时，把浏览器
	// 自己的报错带给用户比一句「提前退出」有用得多。
	stderrTail []string
}

// IdleSince 距上次使用的空闲时长（管理器的自动回收用）。
func (b *Browser) IdleSince() time.Duration {
	b.mu.Lock()
	defer b.mu.Unlock()
	return time.Since(b.lastUse)
}

// IsClosed 是否已被关闭（管理器用它判断要不要重新拉起）。
func (b *Browser) IsClosed() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.closed
}

// Launch 找一个可用的 Chromium 系浏览器并无头启动。
//
// 找 exe 的顺序在平台文件里（_windows 查 Edge/Chrome 的固定安装位与 PATH，
// _unix 试常见的可执行名）。找不到时错误要能引导用户装一个，而不是一句干巴巴的 not found。
func Launch(ctx context.Context) (*Browser, error) {
	exe, err := findBrowserExe()
	if err != nil {
		return nil, err
	}
	dataDir, err := os.MkdirTemp("", "qd-browser-")
	if err != nil {
		return nil, fmt.Errorf("创建浏览器临时目录失败：%w", err)
	}

	b := &Browser{dataDir: dataDir, lastUse: time.Now()}
	// --remote-debugging-port=0：让浏览器自己挑空闲端口。端口有两个已知来源：
	//   1. stderr 的 "DevTools listening on ws://..."（headless 模式总写）；
	//   2. <user-data-dir>/DevToolsActivePort 文件（Chromium 标准产物，
	//      Playwright 同款探测）——某些版本/环境下 stderr 会被吞或不写，
	//      文件是更可靠的兑底。两路同时等，谁先到用谁。
	b.cmd = sysutil.Command(exe,
		// 裸 --headless 而不是 --headless=new：new 在 Chromium 109 才合法，
		// 旧版把 `--headless=new` 当 boolean 赋值，flags parsing 直接退出——
		// 表现就是「进程启动即退出、端口建不起来」。裸写法新旧都认
		// （旧版进老 headless，Chrome 132+ 老版移除后 --headless 即 new）。
		"--headless",
		"--remote-debugging-port=0",
		"--user-data-dir="+dataDir,
		"--no-first-run",
		"--no-default-browser-check",
		"--disable-gpu",
		"--disable-extensions",
		"--window-size=1280,900",
		"about:blank",
	)
	stderr, err := b.cmd.StderrPipe()
	if err != nil {
		_ = os.RemoveAll(dataDir)
		return nil, fmt.Errorf("建立浏览器输出管道失败：%w", err)
	}
	if err := b.cmd.Start(); err != nil {
		_ = os.RemoveAll(dataDir)
		return nil, fmt.Errorf("启动浏览器失败：%w（找不到可用的 Edge/Chrome？）", err)
	}
	u, p, err := waitDevTools(ctx, dataDir, stderr, b)
	if err != nil {
		b.kill()
		_ = os.RemoveAll(dataDir)
		return nil, err
	}
	// stderr/DevToolsActivePort 给的是 browser target（/devtools/browser/<id>），
	// 它只认 Browser/Target 域的命令。Page.navigate 之类必须拨到 page target，
	// 否则浏览器回 "'Page.navigate' wasn't found"。
	pageURL, err := pageWSURL(ctx, p)
	if err != nil {
		b.kill()
		_ = os.RemoveAll(dataDir)
		return nil, fmt.Errorf("取得页面调试端点失败（browser endpoint=%s）：%w", u, err)
	}
	b.wsURL, b.port = pageURL, p
	conn, err := Dial(ctx, pageURL)
	if err != nil {
		b.kill()
		_ = os.RemoveAll(dataDir)
		return nil, err
	}
	b.conn = conn
	// Page 事件域必须先启用，后面的 loadEventFired 等待才收得到。
	// 这一步不能吞错误：连错 target 时最早的征兆就在这里，别等到 navigate 才报。
	if err := conn.Call(ctx, "Page.enable", nil, nil); err != nil {
		b.kill()
		_ = os.RemoveAll(dataDir)
		return nil, fmt.Errorf("启用页面调试域失败：%w", err)
	}
	return b, nil
}

// cdpTarget /json/list 里的一条目标描述。只用 type/url/webSocketDebuggerUrl，
// 其余字段（id、title、devtoolsFrontendUrl…）与本客户端无关。
type cdpTarget struct {
	Type                 string `json:"type"`
	URL                  string `json:"url"`
	WebSocketDebuggerURL string `json:"webSocketDebuggerUrl"`
}

// pageWSURL 从浏览器的 HTTP 调试接口取一个 page target 的 WebSocket 地址。
//
// 为什么不是直接用 stderr 的 ws URL：那是 browser target，Page 域命令发过去
// 会被回 "wasn't found"（CDP -32601）。HTTP /json/list 是 Chromium 的标准
// 端点，返回每个标签页的 webSocketDebuggerUrl，拨号过去才是 Page 域的对手方。
func pageWSURL(ctx context.Context, port int) (string, error) {
	client := &http.Client{
		Timeout:   5 * time.Second,
		Transport: &http.Transport{Proxy: nil}, // 127.0.0.1 不走环境代理
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		fmt.Sprintf("http://127.0.0.1:%d/json/list", port), nil)
	if err != nil {
		return "", err
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("读取调试目标列表失败：%w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("调试目标列表返回 HTTP %d", resp.StatusCode)
	}
	var targets []cdpTarget
	if err := json.NewDecoder(resp.Body).Decode(&targets); err != nil {
		return "", fmt.Errorf("解析调试目标列表失败：%w", err)
	}
	return pickPageTarget(targets)
}

// pickPageTarget 优先挑 about:blank（启动参数里指定的那张空白页），
// 没有就退到任意 page target；browser target / service worker 一律不算。
func pickPageTarget(targets []cdpTarget) (string, error) {
	fallback := ""
	for _, t := range targets {
		if t.Type != "page" || t.WebSocketDebuggerURL == "" {
			continue
		}
		if fallback == "" {
			fallback = t.WebSocketDebuggerURL
		}
		if strings.HasPrefix(t.URL, "about:") || t.URL == "" {
			return t.WebSocketDebuggerURL, nil
		}
	}
	if fallback != "" {
		return fallback, nil
	}
	return "", errors.New("调试端口没有可用的页面目标（type=page）")
}

// waitDevTools 等调试端口就绪：stderr 文本与 DevToolsActivePort 文件两路
// 同时探测，谁先到用谁。
//
// stderr 的 drain 在启动后**不能停**：管道缓冲只有 64KB，没人读的话
// Chromium 多写几行日志就会把自己堵死。所以 reader goroutine 一直跑，
// 只在拿到端口行之后转入「只记尾巴不解析」。
func waitDevTools(ctx context.Context, dataDir string, stderr io.Reader, b *Browser) (string, int, error) {
	dctx, cancel := context.WithTimeout(ctx, launchTimeout)
	defer cancel()

	found := make(chan struct{}, 1)
	sc := bufio.NewReader(stderr)
	go func() {
		for {
			line, err := sc.ReadString('\n')
			if line != "" {
				b.appendStderrTail(line)
				if u, p, ok := parseDevToolsLine(line); ok {
					b.setDevtools(u, p)
					found <- struct{}{}
					// 不 return：继续 drain，防管道堵死（见函数注释）。
				}
			}
			if err != nil {
				return // 进程退出，管道 EOF
			}
		}
	}()

	tick := time.NewTicker(200 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-dctx.Done():
			return "", 0, fmt.Errorf("等待浏览器调试端口超时（%d 秒）。浏览器 stderr 末尾：%s",
				int(launchTimeout.Seconds()), b.stderrTailText())
		case <-found:
			b.mu.Lock()
			u, p := b.wsURL, b.port
			b.mu.Unlock()
			return u, p, nil
		case <-tick.C:
			if u, p, ok := devtoolsPortFromFile(dataDir); ok {
				b.setDevtools(u, p)
				return u, p, nil
			}
		}
	}
}

// devtoolsPortFromFile 读 user-data-dir 里的 DevToolsActivePort：
// 第一行是端口，第二行是浏览器级调试路径（/devtools/browser/<id>）。
func devtoolsPortFromFile(dataDir string) (string, int, bool) {
	data, err := os.ReadFile(filepath.Join(dataDir, "DevToolsActivePort"))
	if err != nil {
		return "", 0, false
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	if len(lines) < 2 {
		return "", 0, false
	}
	port := 0
	for _, c := range strings.TrimSpace(lines[0]) {
		if c < '0' || c > '9' {
			return "", 0, false
		}
		port = port*10 + int(c-'0')
	}
	path := strings.TrimSpace(lines[1])
	if port <= 0 || !strings.HasPrefix(path, "/devtools/") {
		return "", 0, false
	}
	return fmt.Sprintf("ws://127.0.0.1:%d%s", port, path), port, true
}

// setDevtools / appendStderrTail / stderrTailText 都只在 waitDevTools 的两个
// goroutine 与调用方之间竞争，统一走 b.mu。
func (b *Browser) setDevtools(u string, p int) {
	b.mu.Lock()
	b.wsURL, b.port = u, p
	b.mu.Unlock()
}

func (b *Browser) appendStderrTail(line string) {
	line = strings.TrimRight(line, "\r\n")
	if strings.TrimSpace(line) == "" {
		return
	}
	b.mu.Lock()
	// 截单行长度：Chromium 的报错可能带超长 URL/堆栈。
	if len([]rune(line)) > 300 {
		line = string([]rune(line)[:300]) + "…"
	}
	b.stderrTail = append(b.stderrTail, line)
	if len(b.stderrTail) > 5 {
		b.stderrTail = b.stderrTail[len(b.stderrTail)-5:]
	}
	b.mu.Unlock()
}

func (b *Browser) stderrTailText() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.stderrTail) == 0 {
		return "（没有任何输出——进程可能被杀毒软件拦截，或程序刚起就被杀）"
	}
	return strings.Join(b.stderrTail, " | ")
}

// parseDevToolsLine 从 "DevTools listening on ws://127.0.0.1:9222/devtools/browser/..."
// 里取 ws URL 与端口。路径必须保留：/devtools/browser/<id> 才是拨号端点，
// 截成裸 host 会让 Dial 打到错误的目标上。
func parseDevToolsLine(line string) (string, int, bool) {
	const prefix = "DevTools listening on ws://"
	i := strings.Index(line, prefix)
	if i < 0 {
		return "", 0, false
	}
	url := strings.TrimSpace(line[i+len(prefix):])
	if j := strings.IndexAny(url, " \r\n"); j >= 0 {
		url = url[:j]
	}
	// 端口在 host 段末尾：ws://127.0.0.1:<port>/...
	host := url
	if k := strings.Index(url, "/"); k >= 0 {
		host = url[:k]
	}
	port := 0
	if m := strings.LastIndex(host, ":"); m > 0 {
		for _, c := range host[m+1:] {
			if c < '0' || c > '9' {
				return "", 0, false
			}
			port = port*10 + int(c-'0')
		}
	}
	if port <= 0 {
		return "", 0, false
	}
	return "ws://" + url, port, true
}

// Port 调试端口（日志与排障用）。
func (b *Browser) Port() int { return b.port }

// Call 转发一条 CDP 命令，并刷新空闲计时。
func (b *Browser) Call(ctx context.Context, method string, params map[string]any, result any) error {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return errors.New("浏览器已关闭")
	}
	b.lastUse = time.Now()
	conn := b.conn
	b.mu.Unlock()
	if conn == nil {
		return errors.New("浏览器连接未就绪")
	}
	return conn.Call(ctx, method, params, result)
}

// WaitEvent 转发事件等待。
func (b *Browser) WaitEvent(ctx context.Context, method string, timeout time.Duration) (json.RawMessage, bool) {
	return b.conn.WaitEvent(ctx, method, timeout)
}

// Close 杀进程、断连接、清临时目录。幂等。
func (b *Browser) Close() {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return
	}
	b.closed = true
	conn := b.conn
	b.mu.Unlock()
	if conn != nil {
		conn.Close()
	}
	b.kill()
	// 临时目录稍后删：Windows 上进程刚杀，文件句柄可能还没放干净，
	// 立刻 RemoveAll 会失败并留下半截目录。失败也不重试——Temp 目录自会清理。
	go func() {
		time.Sleep(2 * time.Second)
		_ = os.RemoveAll(b.dataDir)
	}()
	logger.I("[browser] 无头浏览器已关闭（临时目录 %s 待清理）", b.dataDir)
}

// lookPath 平台文件共用的 PATH 查找。
func lookPath(name string) (string, error) { return exec.LookPath(name) }

// errNoBrowser 找不到浏览器时的统一说法：错误里必须说清「装什么能解决」。
func errNoBrowser() error {
	return errors.New("没有找到可用的浏览器：本工具使用系统已安装的 Microsoft Edge 或 Chrome（无需额外配置）。" +
		"请确认二者之一已安装且未卸载")
}

// kill 终止浏览器进程。
func (b *Browser) kill() {
	if b.cmd == nil || b.cmd.Process == nil {
		return
	}
	_ = b.cmd.Process.Kill()
	_, _ = b.cmd.Process.Wait()
}
