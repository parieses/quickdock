package recycle

import (
	"path/filepath"
	"testing"
	"time"

	"quickdock/internal/db"
	"quickdock/services"
)

// newTestService 用临时库构造回收站服务；只需 DB 字段，其余宿主依赖（通知、检测循环）都为空。
func newTestService(t *testing.T) (*RecycleService, *db.Database) {
	t.Helper()
	d, err := db.Open(filepath.Join(t.TempDir(), "recycle.db"))
	if err != nil {
		t.Fatalf("打开测试库失败: %v", err)
	}
	t.Cleanup(func() { _ = d.Close() })
	return NewRecycleService(&services.AppService{DB: d}), d
}

// 造一个项目并删掉（写入墓碑），返回项目 ID。
func seedDeletedItem(t *testing.T, d *db.Database) string {
	t.Helper()
	sc, err := d.CreateScene("场景一", "通用", "")
	if err != nil {
		t.Fatalf("建 scene 失败: %v", err)
	}
	col, err := d.CreateCollection(sc.ID, "集合一", "目录集合", "single", "")
	if err != nil {
		t.Fatalf("建 collection 失败: %v", err)
	}
	it, err := d.CreateItem(col.ID, "项目甲", "网页", "https://example.com")
	if err != nil {
		t.Fatalf("建 item 失败: %v", err)
	}
	if err := d.DeleteItem(it.ID); err != nil {
		t.Fatalf("删除项目失败: %v", err)
	}
	return it.ID
}

func seedDeletedMonitor(t *testing.T, d *db.Database, name string) *db.Monitor {
	t.Helper()
	mon, err := d.CreateMonitor(&db.Monitor{Name: name, Kind: db.MonitorKindHTTP, URL: "https://example.com"})
	if err != nil {
		t.Fatalf("建 monitor 失败: %v", err)
	}
	if err := d.SoftDeleteMonitor(mon.ID); err != nil {
		t.Fatalf("软删 monitor 失败: %v", err)
	}
	return mon
}

func entriesOf(t *testing.T, r *services.ApiResult) []RecycleEntry {
	t.Helper()
	if r == nil || r.Code != 0 {
		t.Fatalf("期望 Code=0，实际 %+v", r)
	}
	entries, ok := r.Data.([]RecycleEntry)
	if !ok {
		t.Fatalf("期望 []RecycleEntry，实际 %T", r.Data)
	}
	return entries
}

// ListRecycle 要把「墓碑条目」和「监控软删」合并成同一个列表：
// 监控不写墓碑（它保留日志），在这层映射成 collection=monitors，并按删除时间倒序合并。
func TestListRecycleMergesSoftDeletedMonitors(t *testing.T) {
	svc, d := newTestService(t)

	itemID := seedDeletedItem(t, d)
	// 墓碑与软删的时间精度都是秒，隔一秒再删才能断言「后删的排前」。
	time.Sleep(1100 * time.Millisecond)
	mon := seedDeletedMonitor(t, d, "站点甲")

	entries := entriesOf(t, svc.ListRecycle())
	if len(entries) != 2 {
		t.Fatalf("期望 2 条回收站条目，实际 %d: %+v", len(entries), entries)
	}
	if entries[0].Collection != db.RecycleMonitor || entries[0].ID != mon.ID || entries[0].Label != "站点甲" {
		t.Fatalf("期望监控排在最前并映射为 %s，实际 %+v", db.RecycleMonitor, entries[0])
	}
	if entries[1].Collection != db.RecycleItem || entries[1].ID != itemID {
		t.Fatalf("期望第二条是项目墓碑，实际 %+v", entries[1])
	}
}

// RestoreRecycle 对监控走「清软删标记」而不是写回墓碑：恢复后不在回收站、也不在已删列表里。
func TestRestoreRecycleMonitorClearsSoftDelete(t *testing.T) {
	svc, d := newTestService(t)
	itemID := seedDeletedItem(t, d)
	mon := seedDeletedMonitor(t, d, "站点甲")

	if r := svc.RestoreRecycle(db.RecycleMonitor, mon.ID); r.Code != 0 {
		t.Fatalf("恢复监控失败: %+v", r)
	}
	gone, err := d.ListDeletedMonitors()
	if err != nil {
		t.Fatalf("列已删监控失败: %v", err)
	}
	if len(gone) != 0 {
		t.Fatalf("恢复后仍有已删监控: %+v", gone)
	}
	entries := entriesOf(t, svc.ListRecycle())
	if len(entries) != 1 || entries[0].ID != itemID {
		t.Fatalf("恢复后回收站应只剩项目墓碑，实际 %+v", entries)
	}
}

// ClearRecycle 要连软删监控一起硬删——它们不占墓碑行，「只清墓碑」会让清空名不副实。
func TestClearRecyclePurgesSoftDeletedMonitors(t *testing.T) {
	svc, d := newTestService(t)
	seedDeletedItem(t, d)
	seedDeletedMonitor(t, d, "站点甲")

	if r := svc.ClearRecycle(); r.Code != 0 {
		t.Fatalf("清空回收站失败: %+v", r)
	}
	if entries := entriesOf(t, svc.ListRecycle()); len(entries) != 0 {
		t.Fatalf("清空后回收站应为空，实际 %+v", entries)
	}
	if gone, err := d.ListDeletedMonitors(); err != nil || len(gone) != 0 {
		t.Fatalf("清空后软删监控应被硬删，实际 %+v err=%v", gone, err)
	}
}
