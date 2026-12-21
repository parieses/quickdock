package sshx

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
)

// 一次性命令执行（非交互）。
//
// 与 PTY 会话的区别：这里不需要终端，服务器直接跑命令、把 stdout/stderr 交回来。
// 用途是「连上机器看一眼」这类场景（查 nginx 日志、看负载、部署脚本），
// 也是在没有前端终端的情况下验证整条凭据链路的唯一手段。
var (
	// ErrExecTimeout 命令在超时/取消前没有结束，连接已被清理。
	ErrExecTimeout = errors.New("sshx: 命令执行超时")
	// ErrExecAborted 服务器在命令结束前关闭了通道，拿不到退出码。
	ErrExecAborted = errors.New("sshx: 命令被中断，服务器未返回退出状态")
	// ErrEmptyCommand 空命令。
	ErrEmptyCommand = errors.New("sshx: 命令不能为空")
)

// maxExecOutput 单条流（stdout / stderr 各自）保留的最大字节数。
//
// 必须有上限：`cat 大文件`、`yes`、误操作跑个死循环，都能瞬间把内存吃干净。
// 超出部分继续读但丢弃（不能让管道堵住，否则远端命令会卡在写阻塞上）。
const maxExecOutput = 1 << 20 // 1 MiB

// execCancelGrace 取消/超时后，等远端确认关闭会话的时间。
//
// 正常取消只是发一个 CHANNEL_CLOSE，sshd 立刻回 close，Wait 随即返回。
// 但脚本若忽略 SIGHUP、或后台子进程还占着输出通道，sshd 会迟迟不回——
// 这时死等下去，批量执行的「停止」就会永远停在执行中。超过这个窗口就
// 直接掐断整条连接强制收敛（Exec 的调用方都是一次性专用连接，见各调用点）。
const execCancelGrace = time.Second

// ExecResult 一次命令执行的结果。
//
// 注意 ExitCode 与 error 的分工：命令以非零码退出是正常结果（`grep` 没匹配返回 1），
// 不当作 error；error 只表示「命令根本没跑完」——超时、断连、会话建立失败。
type ExecResult struct {
	Stdout    string
	Stderr    string
	ExitCode  int
	Duration  time.Duration
	Truncated bool // 输出超过上限被截断
}

// Combined 把 stdout 与 stderr 合并，便于直接展示在单块文本框里。
func (r ExecResult) Combined() string {
	if r.Stderr == "" {
		return r.Stdout
	}
	if r.Stdout == "" {
		return r.Stderr
	}
	return r.Stdout + r.Stderr
}

// Exec 在远程执行一条命令并等待结束。
//
// ctx 取消或超时会关闭会话（远端命令随之被终止），返回带 ErrExecTimeout 的错误，
// 同时带回已经收到的部分输出，便于用户看清它卡在哪一步。
func (c *Client) Exec(ctx context.Context, cmd string) (ExecResult, error) {
	return c.exec(ctx, cmd, nil)
}

// ExecStream 与 Exec 相同，但每收到一段输出就实时回调 onOutput(stream, chunk)，
// stream 为 "stdout" 或 "stderr"。
//
// 回调可能被 stdout / stderr 两条读取 goroutine 并发调用，调用方需自行加锁；
// chunk 是拷贝出来的独立切片，回调返回后仍可持有。用于批量执行这类「命令可能跑
// 几分钟、用户要边跑边看输出」的场景，不需要实时性的调用方继续用 Exec。
func (c *Client) ExecStream(ctx context.Context, cmd string, onOutput func(stream string, chunk []byte)) (ExecResult, error) {
	return c.exec(ctx, cmd, onOutput)
}

// exec 是 Exec / ExecStream 的共同主体；onOutput 为 nil 时不产生流式回调。
func (c *Client) exec(ctx context.Context, cmd string, onOutput func(stream string, chunk []byte)) (ExecResult, error) {
	if strings.TrimSpace(cmd) == "" {
		return ExecResult{}, ErrEmptyCommand
	}
	if !c.Alive() {
		return ExecResult{}, ErrClosed
	}
	if err := ctx.Err(); err != nil {
		return ExecResult{}, fmt.Errorf("%w: %v", ErrExecTimeout, err)
	}

	sess, err := c.conn.NewSession()
	if err != nil {
		return ExecResult{}, fmt.Errorf("%w: 创建会话失败: %v", ErrClosed, err)
	}
	defer sess.Close()

	var stdout, stderr limitedBuffer
	stdout.limit, stderr.limit = maxExecOutput, maxExecOutput
	var outSwitch *outputSwitch
	if onOutput == nil {
		sess.Stdout = &stdout
		sess.Stderr = &stderr
	} else {
		outSwitch = &outputSwitch{fn: onOutput}
		sess.Stdout = io.MultiWriter(&stdout, &streamWriter{stream: "stdout", onOutput: outSwitch.write})
		sess.Stderr = io.MultiWriter(&stderr, &streamWriter{stream: "stderr", onOutput: outSwitch.write})
	}

	start := time.Now()
	// 用 Start + Wait 而不是 Run：Run 是阻塞的，中途没法响应 ctx 取消。
	if err := sess.Start(cmd); err != nil {
		return ExecResult{}, fmt.Errorf("sshx: 启动命令失败: %w", err)
	}

	done := make(chan error, 1)
	go func() { done <- sess.Wait() }()

	finish := func(waitErr error) (ExecResult, error) {
		// 先关回调闸门：取消时若没等到远端收敛，ssh 的拷贝 goroutine 可能
		// 还在跑，不能让它在 Exec 返回后继续往调用方回调里写。
		if outSwitch != nil {
			outSwitch.close()
		}
		res := ExecResult{
			Stdout:    stdout.String(),
			Stderr:    stderr.String(),
			Duration:  time.Since(start),
			Truncated: stdout.Truncated() || stderr.Truncated(),
		}
		var exitErr *ssh.ExitError
		switch {
		case waitErr == nil:
			res.ExitCode = 0
			return res, nil
		case errors.As(waitErr, &exitErr):
			res.ExitCode = exitErr.ExitStatus()
			return res, nil
		case errors.Is(waitErr, io.EOF):
			res.ExitCode = -1
			return res, fmt.Errorf("%w: 连接在命令结束前断开", ErrClosed)
		default:
			var missing *ssh.ExitMissingError
			if errors.As(waitErr, &missing) {
				res.ExitCode = -1
				return res, ErrExecAborted
			}
			res.ExitCode = -1
			return res, fmt.Errorf("sshx: 执行命令失败: %w", waitErr)
		}
	}

	select {
	case waitErr := <-done:
		return finish(waitErr)
	case <-ctx.Done():
		// 关闭通道，远端进程收到 HUP；不发 Signal：未分配 PTY 的会话上
		// 多数 sshd 会直接拒绝 signal 请求，白等一轮。
		_ = sess.Close()
		// 等 Wait 返回再读 buffer，避免和仍在写的拷贝 goroutine 抢数据；
		// 但不能无限等——远端不确认关闭时（脚本忽略 HUP / 后台子进程占着
		// 输出通道），必须掐断整条连接强制结束，否则「停止」永远不会生效。
		waitDone := func() bool {
			select {
			case <-done:
				return true
			case <-time.After(execCancelGrace):
				return false
			}
		}
		if !waitDone() {
			_ = c.Close()
			waitDone()
		}
		res, _ := finish(nil)
		res.ExitCode = -1
		return res, fmt.Errorf("%w: %v", ErrExecTimeout, ctx.Err())
	}
}

// limitedBuffer 带容量上限的写入缓冲。
//
// 关键在「超限后仍然返回 len(p)」：ssh 的拷贝循环把短写当成错误处理，
// 返回少了会中断整条流，连后续的正常输出也收不到了。
type limitedBuffer struct {
	// mu 保护 buf/truncated：正常路径会等 ssh 拷贝 goroutine 结束再读，
	// 但取消时若 turn 到强制关连接，可能仍有最后一次写入在途。
	mu        sync.Mutex
	buf       bytes.Buffer
	limit     int
	truncated bool
}

func (l *limitedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.limit <= 0 {
		return len(p), nil
	}
	remain := l.limit - l.buf.Len()
	if remain <= 0 {
		l.truncated = true
		return len(p), nil
	}
	if len(p) > remain {
		l.buf.Write(p[:remain])
		l.truncated = true
		return len(p), nil
	}
	return l.buf.Write(p)
}

func (l *limitedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.String()
}

// Truncated 报告输出是否超过上限（并发安全）。
func (l *limitedBuffer) Truncated() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.truncated
}

// outputSwitch 串行化并封口流式回调：取消时若没等到远端收敛，拷贝 goroutine
// 可能晚一步才调回调；封口后迟到的那次直接丢弃，保证 Exec 返回后不再回调。
type outputSwitch struct {
	mu     sync.Mutex
	closed bool
	fn     func(stream string, chunk []byte)
}

func (o *outputSwitch) write(stream string, chunk []byte) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.closed {
		return
	}
	o.fn(stream, chunk)
}

func (o *outputSwitch) close() {
	o.mu.Lock()
	o.closed = true
	o.mu.Unlock()
}

// streamWriter 把每条输出立刻转交给回调（不缓冲，缓冲与限流由调用方决定）。
// 关键：先把 chunk 拷一份再回调——ssh 的内部读取循环会复用传入切片，
// 直接传 p 会让调用方拿到的数据被后续读取覆盖。
type streamWriter struct {
	stream   string
	onOutput func(stream string, chunk []byte)
}

func (w *streamWriter) Write(p []byte) (int, error) {
	if w.onOutput != nil && len(p) > 0 {
		chunk := make([]byte, len(p))
		copy(chunk, p)
		w.onOutput(w.stream, chunk)
	}
	return len(p), nil
}
