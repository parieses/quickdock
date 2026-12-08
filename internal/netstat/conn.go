package netstat

import "errors"

// ErrUnsupported 平台不支持连接快照。
//
// 放在平台无关文件里：定义在 _unix.go 里的话，Windows 构建看不到这个符号，
// 调用方 `errors.Is(err, netstat.ErrUnsupported)` 在 Windows 上直接编译失败。
var ErrUnsupported = errors.New("本平台不支持本机连接快照")

// Conn 一条连接。
//
// Remote 为空是**正常情况**，不是解析失败：UDP 表在 Windows 上根本没有远端
// 字段（无连接协议）。前端必须把这种情况说清楚，否则用户会以为「它没连出去」。
type Conn struct {
	Proto string `json:"proto"` // tcp / tcp6 / udp / udp6
	// Local / Remote 都是 host:port 形式。
	Local  string `json:"local"`
	Remote string `json:"remote"`
	// State TCP 状态名（LISTEN / ESTABLISHED / …）；UDP 固定为 "UDP"。
	State string `json:"state"`
	PID   int    `json:"pid"`
	// Process 进程名（不含目录）。读不到时为空——跨用户会话或提权进程
	// 会被 ACCESS_DENIED，这时只能靠 PID 指认，不是 bug。
	Process string `json:"process"`
}
