package netstat

import (
	"os"
	"testing"
)

// TestStateName 锁住 MIB_TCP_STATE 的编号。
//
// 这条测试的由来：枚举曾按「1 = ESTABLISHED」写，整表名称错位一格，
// 面板上真实的 ESTABLISHED 显示成 FIN_WAIT2、LISTEN 显示成 SYN_SENT，
// 行数与 PID 全对，只有名字错——肉眼极难发现，还容易被当成「网络卡」。
// 头文件 mstcpip.h 里 1 是 CLOSED，不是 ESTABLISHED。
func TestStateName(t *testing.T) {
	cases := []struct {
		in   uint32
		want string
	}{
		{1, "CLOSED"},
		{2, "LISTEN"},      // 前端「隐藏监听」按这个字符串过滤
		{3, "SYN_SENT"},    // 曾错成 LISTEN
		{5, "ESTABLISHED"}, // 曾错成 FIN_WAIT2
		{8, "CLOSE_WAIT"},
		{11, "TIME_WAIT"},  // 曾错成 CLOSING
		{12, "DELETE_TCB"}, // 表尾，确认没整体偏移
	}
	for _, c := range cases {
		if got := stateName(c.in); got != c.want {
			t.Errorf("stateName(%d) = %q, want %q", c.in, got, c.want)
		}
	}

	// 未知值不能返回空串：表格里留白比写 STATE_13 更像故障。
	if got := stateName(13); got != "STATE_13" {
		t.Errorf("stateName(13) = %q, want %q", got, "STATE_13")
	}
}

// TestProcNames 确保「全机进程名表」真的能建起来、且认得出自己。
//
// 这是「其他程序全是未知进程」那个故障的正面断言：坏的做法是逐个
// OpenProcess，对 SYSTEM 拥有的进程一律拒绝访问，于是 svchost / wininit
// 全灭。只要这张表非空且包含本进程，就说明取名字没退回到那条路。
func TestProcNames(t *testing.T) {
	names := procNames()
	if len(names) == 0 {
		t.Fatal("procNames 返回空表：进程名会全部显示为「未知进程」")
	}
	self := os.Getpid()
	if n := names[self]; n == "" {
		t.Fatalf("进程名表里没有当前进程 pid=%d，表项数=%d", self, len(names))
	}
}
