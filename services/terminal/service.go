// Package terminal 本机终端门面：在编辑器侧栏里跑一个本地 PTY shell。
//
// 与 services/sshx 刻意分开：SSH 终端连接远端主机、走连接池与远端回放；本包只
// 拉起本机一个 shell 进程，PTY 能力来自 internal/platform（Windows ConPTY /
// Unix ptmx）。两者前端壳都用 xterm.js，但后端通道不共享代码。
//
// 事件协议（前端按 id 过滤）：
//   - terminal:data → {id, data}，data 为 base64 原始字节（与 SSH 终端同一口径，
//     非 UTF-8 片段不会被 Go 转码成替换符）
//   - terminal:exit → {id, exitCode, error?}
package terminal

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"quickdock/internal/logger"
	"quickdock/internal/platform"
	"quickdock/services"
)

// 事件名。与前端 LocalTerminal.vue 里的常量一一对应。
const (
	EventData = "terminal:data"
	EventExit = "terminal:exit"
)

// 错误码。前端按 code 判断失败类型，不匹配 msg 文本。
const (
	codeInvalidInput = "terminal_invalid_input"
	codeNotFound     = "terminal_not_found"
	codeStartFailed  = "terminal_start_failed"
	codeWriteFailed  = "terminal_write_failed"
	codeInternal     = "terminal_internal"
)

const (
	defaultCols = 80
	defaultRows = 24
	maxCols     = 1000
	maxRows     = 1000
)

// TerminalService 本机终端门面。
type TerminalService struct {
	App *services.AppService

	mu       sync.Mutex
	sessions map[string]*localSession
}

type localSession struct {
	pty platform.LocalPty
}

// DataEvent 终端输出帧。
type DataEvent struct {
	ID   string `json:"id"`
	Data string `json:"data"`
}

// ExitEvent 会话结束通知。
type ExitEvent struct {
	ID       string `json:"id"`
	ExitCode int    `json:"exitCode"`
	Error    string `json:"error,omitempty"`
}

// NewTerminalService 创建本机终端门面。
func NewTerminalService(app *services.AppService) *TerminalService {
	return &TerminalService{
		App:      app,
		sessions: make(map[string]*localSession),
	}
}

func fail(code, msg string) *services.ApiResult {
	r := services.FailMsg(msg)
	r.Data = map[string]interface{}{"errorCode": code}
	return r
}

// StartSession 启动一个本地 shell，返回 {sessionId, cwd}。
//
// cwd 允许为空：缺省落到用户主目录。非空时必须是已存在的目录——传一个不存在的
// 路径给 exec 会得到一条系统错误，用户看不出是工作目录的问题。
// 初始尺寸按 80×24 建，前端挂载后 Fit 完会立刻调 ResizeSession 同步真实尺寸。
func (s *TerminalService) StartSession(cwd string) *services.ApiResult {
	dir, err := resolveCwd(cwd)
	if err != nil {
		return fail(codeInvalidInput, err.Error())
	}
	pty, err := platform.StartLocalPty(dir, defaultCols, defaultRows)
	if err != nil {
		logger.E("[terminal] 启动本地 PTY 失败 dir=%s: %v", dir, err)
		return fail(codeStartFailed, "无法启动本地终端："+err.Error())
	}
	id, err := newSessionID()
	if err != nil {
		_ = pty.Kill()
		_ = pty.Close()
		logger.E("[terminal] 生成会话 id 失败: %v", err)
		return fail(codeInternal, "无法创建终端会话")
	}
	sess := &localSession{pty: pty}
	s.mu.Lock()
	s.sessions[id] = sess
	s.mu.Unlock()
	go s.pump(id, sess)
	return services.Ok(map[string]interface{}{"sessionId": id, "cwd": dir})
}

// WriteSession 向终端写入输入。data 是 base64 编码的原始字节（终端协议按字节）。
func (s *TerminalService) WriteSession(id, data string) *services.ApiResult {
	id = strings.TrimSpace(id)
	if id == "" {
		return fail(codeInvalidInput, "缺少终端会话 id")
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(data))
	if err != nil {
		return fail(codeInvalidInput, "输入数据不是合法的 base64")
	}
	if len(raw) == 0 {
		return services.Ok(nil)
	}
	sess := s.lookup(id)
	if sess == nil {
		return fail(codeNotFound, "终端会话不存在或已结束")
	}
	if _, err := sess.pty.Write(raw); err != nil {
		logger.W("[terminal] 写入会话 %s 失败: %v", id, err)
		return fail(codeWriteFailed, "写入终端失败："+err.Error())
	}
	return services.Ok(nil)
}

// ResizeSession 同步终端行列数（PTY 尺寸变化时子进程会收到 SIGWINCH）。
func (s *TerminalService) ResizeSession(id string, cols, rows int) *services.ApiResult {
	id = strings.TrimSpace(id)
	if id == "" {
		return fail(codeInvalidInput, "缺少终端会话 id")
	}
	if cols <= 0 || rows <= 0 {
		return fail(codeInvalidInput, "终端尺寸无效")
	}
	if cols > maxCols {
		cols = maxCols
	}
	if rows > maxRows {
		rows = maxRows
	}
	sess := s.lookup(id)
	if sess == nil {
		return fail(codeNotFound, "终端会话不存在或已结束")
	}
	if err := sess.pty.Resize(cols, rows); err != nil {
		logger.W("[terminal] 调整会话 %s 尺寸 %dx%d 失败: %v", id, cols, rows, err)
		return fail(codeInternal, "调整终端尺寸失败："+err.Error())
	}
	return services.Ok(nil)
}

// CloseSession 关闭会话（幂等：已经结束的会话返回 {closed:false} 而不是报错，
// 前端卸载清理时不必和「已经被用户 exit 掉的 shell」赛跑）。
func (s *TerminalService) CloseSession(id string) *services.ApiResult {
	id = strings.TrimSpace(id)
	if id == "" {
		return fail(codeInvalidInput, "缺少终端会话 id")
	}
	sess := s.lookup(id)
	if sess == nil {
		return services.Ok(map[string]interface{}{"closed": false})
	}
	if err := sess.pty.Kill(); err != nil {
		logger.W("[terminal] 关闭会话 %s 失败: %v", id, err)
		return fail(codeInternal, "关闭终端失败："+err.Error())
	}
	return services.Ok(map[string]interface{}{"closed": true})
}

// ServiceShutdown 应用退出时收掉全部本地 shell，避免留下孤儿进程。
// Wails 生命周期会自动调用；幂等（会话可能已自行退出）。
func (s *TerminalService) ServiceShutdown() error {
	s.mu.Lock()
	list := make([]*localSession, 0, len(s.sessions))
	for _, sess := range s.sessions {
		list = append(list, sess)
	}
	s.mu.Unlock()
	for _, sess := range list {
		if err := sess.pty.Kill(); err != nil {
			logger.W("[terminal] 退出时关闭终端会话失败: %v", err)
		}
	}
	return nil
}

func (s *TerminalService) lookup(id string) *localSession {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sessions[id]
}

// pump 负责一个会话的生命周期：持续读输出并推送事件，等进程退出后收尾。
//
// 顺序刻意与 internal/env 的 ConPty 用法一致：Wait 返回后先 ClosePty 让仍阻塞
// 在 Read 上的读取端收到 EOF，等它退出后再 Close 释放句柄——在 Windows 上对
// 仍有未完成 I/O 的句柄直接 Close 会损坏堆。
func (s *TerminalService) pump(id string, sess *localSession) {
	readDone := make(chan struct{})
	go func() {
		defer close(readDone)
		buf := make([]byte, 32<<10)
		for {
			n, err := sess.pty.Read(buf)
			if n > 0 {
				chunk := make([]byte, n)
				copy(chunk, buf[:n])
				s.emit(EventData, DataEvent{
					ID:   id,
					Data: base64.StdEncoding.EncodeToString(chunk),
				})
			}
			if err != nil {
				return
			}
		}
	}()

	code, werr := sess.pty.Wait()
	sess.pty.ClosePty()
	select {
	case <-readDone:
	case <-time.After(3 * time.Second):
		logger.W("[terminal] 会话 %s 读取端未在 3s 内结束，继续释放句柄", id)
	}
	if err := sess.pty.Close(); err != nil {
		logger.W("[terminal] 会话 %s 释放句柄失败: %v", id, err)
	}

	s.mu.Lock()
	if cur := s.sessions[id]; cur == sess {
		delete(s.sessions, id)
	}
	s.mu.Unlock()

	ev := ExitEvent{ID: id, ExitCode: code}
	if werr != nil {
		ev.Error = werr.Error()
		logger.W("[terminal] 会话 %s 等待进程退出出错: %v", id, werr)
	}
	s.emit(EventExit, ev)
}

func (s *TerminalService) emit(name string, payload any) {
	if s.App == nil {
		return
	}
	app := s.App.App()
	if app == nil {
		return
	}
	app.Event.Emit(name, payload)
}

func resolveCwd(cwd string) (string, error) {
	raw := strings.TrimSpace(cwd)
	if raw == "" {
		if home, err := os.UserHomeDir(); err == nil {
			raw = home
		}
	}
	if raw == "" {
		return "", nil
	}
	clean := filepath.Clean(raw)
	st, err := os.Stat(clean)
	if err != nil {
		return "", fmt.Errorf("工作目录不存在：%s", clean)
	}
	if !st.IsDir() {
		return "", fmt.Errorf("工作目录不是文件夹：%s", clean)
	}
	return clean, nil
}

func newSessionID() (string, error) {
	var b [12]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", errors.New("生成随机数失败: " + err.Error())
	}
	return "term-" + hex.EncodeToString(b[:]), nil
}
