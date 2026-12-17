package diag

import "testing"

// TestGetMemorySnapshot 诊断页「内存」读数接口：Go 堆至少能读到非零值，
// 注入的窗口统计函数被调用并原样返回；未注入时窗口数为 0 而不是报错。
func TestGetMemorySnapshot(t *testing.T) {
	s := &DiagService{}
	r := s.GetMemorySnapshot()
	if r == nil || r.Code != 0 {
		t.Fatalf("GetMemorySnapshot 应成功: %+v", r)
	}
	snap, ok := r.Data.(MemorySnapshot)
	if !ok {
		t.Fatalf("Data 类型应为 MemorySnapshot，got %T", r.Data)
	}
	if snap.CollectedAt == "" {
		t.Fatal("CollectedAt 不应为空")
	}
	if snap.Go.Sys == 0 || snap.Go.HeapAlloc == 0 {
		t.Fatalf("Go 运行时读数不应全为 0: %+v", snap.Go)
	}
	if snap.Windows.Visible != 0 || snap.Windows.Created != 0 {
		t.Fatalf("未注入窗口统计时应返回 0: %+v", snap.Windows)
	}

	s.WindowStatsFn = func() WindowStats { return WindowStats{Visible: 2, Created: 5} }
	r = s.GetMemorySnapshot()
	if r == nil || r.Code != 0 {
		t.Fatalf("注入窗口统计后应成功: %+v", r)
	}
	snap = r.Data.(MemorySnapshot)
	if snap.Windows.Visible != 2 || snap.Windows.Created != 5 {
		t.Fatalf("窗口统计应来自注入函数: %+v", snap.Windows)
	}
}
