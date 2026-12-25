package holidaycn

import (
	"testing"
	"time"
)

// daysOf 构造零散天表：name date isOffDay。
func daysOf(rows ...[3]any) []dayEntry {
	out := make([]dayEntry, 0, len(rows))
	for _, r := range rows {
		off, _ := r[2].(bool)
		out = append(out, dayEntry{Name: r[0].(string), Date: r[1].(string), IsOffDay: off})
	}
	return out
}

// TestComputeSpringFestival 2026 春节：调休上班日(02-14)不能把假期切段，
// 02-15~02-23 应聚成一段 9 天。
func TestComputeSpringFestival(t *testing.T) {
	days := daysOf(
		[3]any{"春节", "2026-02-14", false},
		[3]any{"春节", "2026-02-15", true},
		[3]any{"春节", "2026-02-16", true},
		[3]any{"春节", "2026-02-17", true},
		[3]any{"春节", "2026-02-18", true},
		[3]any{"春节", "2026-02-19", true},
		[3]any{"春节", "2026-02-20", true},
		[3]any{"春节", "2026-02-21", true},
		[3]any{"春节", "2026-02-22", true},
		[3]any{"春节", "2026-02-23", true},
		[3]any{"春节", "2026-02-28", false},
	)
	hs := groupHolidays(days)
	if len(hs) != 1 {
		t.Fatalf("春节应聚成 1 段，得到 %d 段: %+v", len(hs), hs)
	}
	if hs[0].Start != "2026-02-15" || hs[0].End != "2026-02-23" || hs[0].Days != 9 {
		t.Fatalf("春节区间不对: %+v", hs[0])
	}
}

// TestComputeAdjacentMerge 中秋(09-25~27)与国庆(10-01~07)中间若隔着
// 连续日期（此处构造为 09-28 罩不到、09-27 与 10-01 不相邻则不合并），
// 真正首尾相接（如 09-30 也要休）才合成一段。
func TestComputeAdjacentMerge(t *testing.T) {
	days := daysOf(
		[3]any{"中秋节", "2026-09-25", true},
		[3]any{"中秋节", "2026-09-26", true},
		[3]any{"中秋节", "2026-09-27", true},
		[3]any{"中秋节", "2026-09-28", true},
		[3]any{"中秋节", "2026-09-29", true},
		[3]any{"中秋节", "2026-09-30", true},
		[3]any{"国庆节", "2026-10-01", true},
		[3]any{"国庆节", "2026-10-02", true},
	)
	hs := groupHolidays(days)
	if len(hs) != 1 {
		t.Fatalf("首尾相接的连休应合并成 1 段，得到 %d 段: %+v", len(hs), hs)
	}
	if hs[0].Name != "中秋节、国庆节" || hs[0].Days != 8 {
		t.Fatalf("连休段名称/天数不对: %+v", hs[0])
	}
}

// TestComputeNextAndProgress 距离天数与「假期中」的判定。
func TestComputeNextAndProgress(t *testing.T) {
	days := daysOf(
		[3]any{"元旦", "2026-01-01", true},
		[3]any{"元旦", "2026-01-02", true},
		[3]any{"元旦", "2026-01-03", true},
		[3]any{"春节", "2026-02-15", true},
		[3]any{"春节", "2026-02-16", true},
	)
	// 12-28 视角：元旦 4 天后开始。
	now := time.Date(2025, 12, 28, 10, 0, 0, 0, time.Local)
	info, err := compute(days, now)
	if err != nil {
		t.Fatalf("compute: %v", err)
	}
	if info.InProgress || info.Next.Name != "元旦" || info.DaysLeft != 4 {
		t.Fatalf("next 视角不对: %+v", info)
	}
	// 假期中：01-02 视角，还剩 2 天（01-02、01-03）。
	now = time.Date(2026, 1, 2, 10, 0, 0, 0, time.Local)
	info, err = compute(days, now)
	if err != nil {
		t.Fatalf("compute: %v", err)
	}
	if !info.InProgress || info.Current.Name != "元旦" || info.Next.Name != "元旦" || info.Current.End != "2026-01-03" {
		t.Fatalf("in-progress 视角不对: %+v", info)
	}
	if info.TodayOff != true {
		t.Fatalf("今天应标记为休息日")
	}
}
