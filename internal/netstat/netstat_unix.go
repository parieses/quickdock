//go:build !windows

package netstat

// Snapshot 非 Windows 平台返回不支持。
//
// 不实现 /proc 解析：QuickDock 是 Windows 桌面应用，Linux/macOS 上的
// 「谁在联网」要靠 lsof 或 nettop，语义与 Windows 的连接表差别很大
// （进程树、容器命名空间、权限模型）。为了一个不发布的平台写一套半吊子
// 实现，比明确说「不支持」更糟——调用方会拿到看起来能用、实际缺一半的数据。
func Snapshot() ([]Conn, error) {
	return nil, ErrUnsupported
}
