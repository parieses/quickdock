//go:build windows

// Package netstat 提供「本机此刻谁连着谁」的快照。
//
// 能力边界（这是 Windows API 决定的，不是实现偷懒）：
//   - 只有 TCP 能拿到对端地址。UDP 表里没有远端字段（UDP 无连接），
//     所以走 QUIC 的应用只能看到「有 socket」，看不到目标。
//   - 短连接容易漏：一次 HTTP 请求几毫秒就关，轮询快照抓不到，
//     这与任务管理器「网络」列经常空着是同一个原因。
//   - 只能看连接，看不到内容：HTTPS 的路径与正文一律不可见。
//
// 刻意不做：常驻采集、历史曲线、流量告警。那是安全软件的职责，
// 一旦常驻就要把全机流量写进库里，隐私责任与「本地效率工具」的定位不匹配。
// 这里只在用户打开面板时扫一次。
package netstat

import (
	"net"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// 与 internal/env/process_proxy_windows.go 里那几个同名 Win32 声明暂不合并。
// 那边只为「查某个端口被谁监听」服务，稳定且被环境管理依赖；每次采样都去
// 改它，收益只是少两行声明，风险却是动到一个已在用的模块。
var (
	modIphlpapi                    = windows.NewLazySystemDLL("iphlpapi.dll")
	procGetExtendedTCPTable        = modIphlpapi.NewProc("GetExtendedTcpTable")
	procGetExtendedUDPTable        = modIphlpapi.NewProc("GetExtendedUdpTable")
	modKernel32                    = windows.NewLazySystemDLL("kernel32.dll")
	procQueryFullProcessImageNameW = modKernel32.NewProc("QueryFullProcessImageNameW")
)

const (
	// TCP_TABLE_OWNER_PID_ALL：只要带 PID 的全状态行（LISTEN + 各种已连接）。
	tcpTableOwnerPidAll = 5
	// UDP_TABLE_OWNER_PID：UDP 只有这一种 owner-pid 表。
	udpTableOwnerPid = 1
)

// MIB_TCPROW_OWNER_PID：6 个 DWORD。
type mibTCPRowOwnerPid struct {
	State      uint32
	LocalAddr  uint32
	LocalPort  uint32
	RemoteAddr uint32
	RemotePort uint32
	OwningPid  uint32
}

// MIB_TCP6ROW_OWNER_PID：16+4+4+16+4+4+4+4 = 56 字节。
type mibTCP6RowOwnerPid struct {
	LocalAddr     [16]byte
	LocalScopeID  uint32
	LocalPort     uint32
	RemoteAddr    [16]byte
	RemoteScopeID uint32
	RemotePort    uint32
	State         uint32
	OwningPid     uint32
}

// MIB_UDPROW_OWNER_PID：注意没有远端地址。
type mibUDPRowOwnerPid struct {
	LocalAddr uint32
	LocalPort uint32
	OwningPid uint32
}

type mibUDP6RowOwnerPid struct {
	LocalAddr    [16]byte
	LocalScopeID uint32
	LocalPort    uint32
	OwningPid    uint32
}

// tcpStates MIB_TCP_STATE 枚举（mstcpip.h）。
//
// 注意这个枚举**不是**从 ESTABLISHED 开始的，而是 1 = CLOSED。早期版本按
// 「1=ESTABLISHED」写，结果整张表的名称集体错位一格：真实的 ESTABLISHED(5)
// 被显示成 FIN_WAIT2，TIME_WAIT(11) 显示成 CLOSING，LISTEN(2) 显示成 SYN_SENT。
// 行数、PID 全对，只有名字是错的——所以很容易被当成「网络卡」而不是笔误。
// 想验证时对照 `netstat -ano` 的状态列，别凭印象。
var tcpStates = map[uint32]string{
	1: "CLOSED", 2: "LISTEN", 3: "SYN_SENT", 4: "SYN_RCVD",
	5: "ESTABLISHED", 6: "FIN_WAIT1", 7: "FIN_WAIT2", 8: "CLOSE_WAIT",
	9: "CLOSING", 10: "LAST_ACK", 11: "TIME_WAIT", 12: "DELETE_TCB",
}

// stateName 未知枚举值不要返回空串——表格里留一格空白比写「STATE_13」更像故障。
func stateName(v uint32) string {
	if s, ok := tcpStates[v]; ok {
		return s
	}
	return "STATE_" + itoa(int(v))
}

// procNames 一次 Toolhelp 快照拿到全机 PID → 进程名。
//
// 为什么不用 OpenProcess + QueryFullProcessImageNameW：那条路对 SYSTEM 拥有的
// 进程（svchost / wininit / services）和受保护进程（MsMpEng 之类 PPL）会返回
// 「拒绝访问」，面板上于是出现一整片「未知进程」——PID 都是真的，是取名字的
// 路子选错了。CreateToolhelp32Snapshot 不打开目标进程，名字由内核直接给出，
// 普通权限就能拿到全部。Task Manager 在没有提权时也能显示进程名，同理。
//
// 顺带也更快：一张表一次 syscall，而不是每个 PID 一次 OpenProcess（几百条连接
// 往往只有几十个 PID，但每帧都要重来一遍）。
func procNames() map[int]string {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil
	}
	defer windows.CloseHandle(snap)
	names := make(map[int]string, 256)
	var e windows.ProcessEntry32
	e.Size = uint32(unsafe.Sizeof(e))
	for err = windows.Process32First(snap, &e); err == nil; err = windows.Process32Next(snap, &e) {
		names[int(e.ProcessID)] = windows.UTF16ToString(e.ExeFile[:])
	}
	return names
}

// procNameOf 先查快照表，查不到才回落到 OpenProcess。
//
// 不做 PID → 名字的常驻缓存：PID 会被回收复用，缓存里留着上一轮的名字就等于
// 把别人的名字挂到新进程头上；而快照表本身每次都是一次 syscall，省不了多少。
func procNameOf(pid int, names map[int]string) string {
	if pid <= 0 {
		return ""
	}
	if n, ok := names[pid]; ok && n != "" {
		return n
	}
	return procNameByHandle(pid)
}

// procNameByHandle 兜底：Toolhelp 被 EDR 之类拦住时，至少还能认出普通进程。
// 拿不到（跨会话、提权、受保护进程）就返回空串，前端显示「未知进程」并靠 PID 指认。
func procNameByHandle(pid int) string {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return ""
	}
	defer windows.CloseHandle(h)
	buf := make([]uint16, windows.MAX_PATH)
	size := uint32(len(buf))
	r, _, _ := procQueryFullProcessImageNameW.Call(uintptr(h), 0,
		uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size)))
	if r == 0 {
		return ""
	}
	return filepath.Base(windows.UTF16ToString(buf[:size]))
}

// readTable 通用的「先问大小、再取值」两段调用。
// GetExtendedTcpTable / GetExtendedUdpTable 的参数形状一致（最后一个是 Reserved），
// 所以同一个函数能服务两种表。
func readTable(proc *windows.LazyProc, family, class uintptr) ([]byte, error) {
	var size uint32
	r, _, _ := proc.Call(0, uintptr(unsafe.Pointer(&size)), 0, family, class, 0)
	if r != 0 && r != uintptr(windows.ERROR_INSUFFICIENT_BUFFER) {
		return nil, syscall.Errno(r)
	}
	if size < 4 {
		return nil, nil
	}
	buf := make([]byte, size)
	r, _, _ = proc.Call(uintptr(unsafe.Pointer(&buf[0])),
		uintptr(unsafe.Pointer(&size)), 0, family, class, 0)
	if r != 0 {
		return nil, syscall.Errno(r)
	}
	return buf, nil
}

// rows 把字节缓冲切成行。首 4 字节是行数，其后是连续结构体。
func rows[T any](buf []byte) []T {
	if len(buf) < 4 {
		return nil
	}
	count := int(*(*uint32)(unsafe.Pointer(&buf[0])))
	rowSize := int(unsafe.Sizeof(*new(T)))
	if rowSize == 0 {
		return nil
	}
	max := (len(buf) - 4) / rowSize
	if count > max {
		count = max
	}
	if count <= 0 {
		return nil
	}
	return unsafe.Slice((*T)(unsafe.Pointer(&buf[4])), count)
}

// portOf dwXxxPort 把端口按网络字节序存在 DWORD 的低 16 位，需按字节翻转。
func portOf(p uint32) int {
	return int(uint16(p>>8) | uint16(p<<8))
}

// ipv4Of DWORD 在内存里就是网络序的 4 个字节，直接按字节读即可。
func ipv4Of(a uint32) net.IP {
	b := (*[4]byte)(unsafe.Pointer(&a))
	return net.IPv4(b[0], b[1], b[2], b[3])
}

func joinAddr(ip net.IP, port int) string {
	if port <= 0 {
		return ip.String()
	}
	return net.JoinHostPort(ip.String(), itoa(port))
}

// itoa 避免为几十次拼接去 import strconv 之外的东西；这里只需非负整数。
func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b [5]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}

// Snapshot 扫描一次全机 TCP/UDP 连接表。
//
// 同时抓 IPv4 与 IPv6：只抓 v4 会漏掉现代应用的大半流量（Chrome 访问双栈站点
// 优先走 v6，localhost 也常常是 ::1）。
func Snapshot() ([]Conn, error) {
	var out []Conn
	// 进程名表先建：一张表服务四种协议的全部行。
	names := procNames()

	// ---- TCP v4 ----
	if buf, err := readTable(procGetExtendedTCPTable, windows.AF_INET, tcpTableOwnerPidAll); err == nil {
		for _, r := range rows[mibTCPRowOwnerPid](buf) {
			out = append(out, Conn{
				Proto:   "tcp",
				Local:   joinAddr(ipv4Of(r.LocalAddr), portOf(r.LocalPort)),
				Remote:  joinAddr(ipv4Of(r.RemoteAddr), portOf(r.RemotePort)),
				State:   stateName(r.State),
				PID:     int(r.OwningPid),
				Process: procNameOf(int(r.OwningPid), names),
			})
		}
	}

	// ---- TCP v6 ----
	if buf, err := readTable(procGetExtendedTCPTable, windows.AF_INET6, tcpTableOwnerPidAll); err == nil {
		for _, r := range rows[mibTCP6RowOwnerPid](buf) {
			out = append(out, Conn{
				Proto:   "tcp6",
				Local:   joinAddr(net.IP(r.LocalAddr[:]), portOf(r.LocalPort)),
				Remote:  joinAddr(net.IP(r.RemoteAddr[:]), portOf(r.RemotePort)),
				State:   stateName(r.State),
				PID:     int(r.OwningPid),
				Process: procNameOf(int(r.OwningPid), names),
			})
		}
	}

	// ---- UDP v4 / v6 ----
	// 这两种表没有远端字段，Remote 留空。前端会明说「UDP 无对端」，
	// 而不是让用户以为「没连出去」。
	if buf, err := readTable(procGetExtendedUDPTable, windows.AF_INET, udpTableOwnerPid); err == nil {
		for _, r := range rows[mibUDPRowOwnerPid](buf) {
			out = append(out, Conn{
				Proto:   "udp",
				Local:   joinAddr(ipv4Of(r.LocalAddr), portOf(r.LocalPort)),
				State:   "UDP",
				PID:     int(r.OwningPid),
				Process: procNameOf(int(r.OwningPid), names),
			})
		}
	}
	if buf, err := readTable(procGetExtendedUDPTable, windows.AF_INET6, udpTableOwnerPid); err == nil {
		for _, r := range rows[mibUDP6RowOwnerPid](buf) {
			out = append(out, Conn{
				Proto:   "udp6",
				Local:   joinAddr(net.IP(r.LocalAddr[:]), portOf(r.LocalPort)),
				State:   "UDP",
				PID:     int(r.OwningPid),
				Process: procNameOf(int(r.OwningPid), names),
			})
		}
	}

	// 稳定排序：同一进程的连接挨在一起，表格每次刷新不会乱跳。
	sort.SliceStable(out, func(i, j int) bool {
		if !strings.EqualFold(out[i].Process, out[j].Process) {
			return strings.ToLower(out[i].Process) < strings.ToLower(out[j].Process)
		}
		if out[i].PID != out[j].PID {
			return out[i].PID < out[j].PID
		}
		if out[i].Remote != out[j].Remote {
			return out[i].Remote < out[j].Remote
		}
		return out[i].Local < out[j].Local
	})
	return out, nil
}
