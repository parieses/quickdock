package main

import (
	"testing"

	"github.com/wailsapp/wails/v3/pkg/services/kvstore"
)

// 9 种模板必须恰好无缝铺满 6×6 工作区，且与前端 WindowManager.vue 的几何等价。
func TestWinmgrFluidTemplates(t *testing.T) {
	tpls := winmgrFluidTemplates()
	if len(tpls) != 9 {
		t.Fatalf("模板数 = %d, want 9", len(tpls))
	}
	ids := map[string]bool{}
	for _, tpl := range tpls {
		if tpl.id == "" || ids[tpl.id] {
			t.Fatalf("模板 ID 重复或为空: %q", tpl.id)
		}
		ids[tpl.id] = true
	}
	for _, tpl := range tpls {
		var cover [6][6]int
		for ci, c := range tpl.cells {
			if c.col < 1 || c.row < 1 || c.spanC < 1 || c.spanR < 1 ||
				c.col+c.spanC-1 > 6 || c.row+c.spanR-1 > 6 {
				t.Fatalf("%s cell %d 越界: %+v", tpl.name, ci, c)
			}
			for r := c.row - 1; r < c.row-1+c.spanR; r++ {
				for col := c.col - 1; col < c.col-1+c.spanC; col++ {
					cover[r][col]++
				}
			}
			g := tpl.geometries()[ci]
			if g.X != float64(c.col-1)/6 || g.Y != float64(c.row-1)/6 ||
				g.W != float64(c.spanC)/6 || g.H != float64(c.spanR)/6 {
				t.Fatalf("%s cell %d 几何不一致: %+v", tpl.name, ci, g)
			}
		}
		for r := 0; r < 6; r++ {
			for col := 0; col < 6; col++ {
				if cover[r][col] != 1 {
					t.Fatalf("%s 格子(%d,%d) 覆盖次数 = %d, want 1", tpl.name, r, col, cover[r][col])
				}
			}
		}
	}
}

func TestWinmgrFluidPersistence(t *testing.T) {
	old := winPosKV
	winPosKV = kvstore.New()
	defer func() { winPosKV = old }()

	if got := loadWinmgrFluidAppBindings(); len(got) != 0 {
		t.Fatalf("初始绑定应为空: %+v", got)
	}
	if got := loadWinmgrFluidLastTarget(); got != "" {
		t.Fatalf("初始目标应为空: %q", got)
	}

	b := winmgrFluidAppBindings{
		"C:\\app\\workbuddy.exe": {"split-half": {"0": "WorkBuddy", "1": "Code"}},
		"C:\\app\\trae.exe":      {"split-half": {"1": "RunAPI"}},
	}
	saveWinmgrFluidAppBindings(b)
	saveWinmgrFluidLastTarget("WorkBuddy")
	got := loadWinmgrFluidAppBindings()
	if got["C:\\app\\workbuddy.exe"]["split-half"]["0"] != "WorkBuddy" ||
		got["C:\\app\\workbuddy.exe"]["split-half"]["1"] != "Code" ||
		got["C:\\app\\trae.exe"]["split-half"]["1"] != "RunAPI" {
		t.Fatalf("按应用分组绑定未持久化: %+v", got)
	}
	// 换应用后 TRAE 不应看到 WorkBuddy 的旧绑定，只预填当前目标第 1 格。
	eff := effectiveBindings(got["C:\\app\\trae.exe"], "split-half", "attendanceSwapPreview.go - hnwf - TRAE")
	if eff[0] != "attendanceSwapPreview.go - hnwf - TRAE" || eff[1] != "RunAPI" {
		t.Fatalf("换应用后的绑定串味: %+v", eff)
	}
	if got := loadWinmgrFluidLastTarget(); got != "WorkBuddy" {
		t.Fatalf("目标应用未持久化: %q", got)
	}

	if s := fluidShortTitle("一二三四五六七八九十", 8); s != "一二三四五六七八…" {
		t.Fatalf("短标题截断错误: %q", s)
	}
	if s := fluidShortTitle("WorkBuddy", 9); s != "WorkBuddy" {
		t.Fatalf("短标题不应截断: %q", s)
	}
}

func TestWinmgrFluidEffectiveBindings(t *testing.T) {
	// 无绑定：第 1 格默认当前唤起目标
	got := effectiveBindings(winmgrFluidBindings{}, "split-half", "WorkBuddy")
	if got[0] != "WorkBuddy" || len(got) != 1 {
		t.Fatalf("默认第 1 格错误: %+v", got)
	}
	// 后面格绑定其它窗口：第 1 格仍为唤起目标
	b := winmgrFluidBindings{"split-half": {"1": "Code"}}
	got = effectiveBindings(b, "split-half", "WorkBuddy")
	if got[0] != "WorkBuddy" || got[1] != "Code" {
		t.Fatalf("第 1 格 + 后续绑定错误: %+v", got)
	}
	// 把唤起目标挪到后面：第 1 格自动让出
	b = winmgrFluidBindings{"split-half": {"1": "WorkBuddy"}}
	got = effectiveBindings(b, "split-half", "WorkBuddy")
	if _, has0 := got[0]; has0 || got[1] != "WorkBuddy" {
		t.Fatalf("唤起目标挪到后面时应让出第 1 格: %+v", got)
	}
	// 显式清除第 1 格：不回填
	b = winmgrFluidBindings{"split-half": {"0": winmgrFluidNone, "1": "Code"}}
	got = effectiveBindings(b, "split-half", "WorkBuddy")
	if _, has0 := got[0]; has0 || got[1] != "Code" {
		t.Fatalf("显式清除第 1 格不应回填: %+v", got)
	}
	// 第 1 格显式留空 + 目标挪到第 2 格：只排第 2 格
	b = winmgrFluidBindings{"split-half": {"0": winmgrFluidNone, "1": "WorkBuddy"}}
	got = effectiveBindings(b, "split-half", "WorkBuddy")
	if _, has0 := got[0]; has0 || got[1] != "WorkBuddy" {
		t.Fatalf("第 1 格留空且目标挪后时应只排第 2 格: %+v", got)
	}
}

func TestWinmgrFluidAssignBinding(t *testing.T) {
	m := winmgrFluidAppBindings{}
	const app = "C:\\app\\workbuddy.exe"
	const tpl = "split-half"

	// 同一窗口重复绑定：自动从旧格移走，不会一个窗口占两格
	assignFluidCellBinding(m, app, tpl, 0, "WorkBuddy")
	assignFluidCellBinding(m, app, tpl, 1, "Code")
	assignFluidCellBinding(m, app, tpl, 1, "WorkBuddy")
	if m[app][tpl]["0"] != "" || m[app][tpl]["1"] != "WorkBuddy" {
		t.Fatalf("重复绑定未移动: %+v", m)
	}

	// 第 1 格显式留空 → 恢复默认应清掉 __none__ 哨兵
	assignFluidCellBinding(m, app, tpl, 0, "")
	if m[app][tpl]["0"] != winmgrFluidNone {
		t.Fatalf("第 1 格清除应写入 __none__: %+v", m)
	}
	assignFluidCellBinding(m, app, tpl, 0, winmgrFluidRestoreDefault)
	if _, has0 := m[app][tpl]["0"]; has0 {
		t.Fatalf("恢复默认应删除 __none__: %+v", m)
	}
	if m[app][tpl]["1"] != "WorkBuddy" {
		t.Fatalf("恢复默认不应影响其它格绑定: %+v", m)
	}

	// 清到空应回收整个应用分组，避免空壳残留
	assignFluidCellBinding(m, app, tpl, 1, "")
	if _, ok := m[app]; ok {
		t.Fatalf("空绑定应回收应用分组: %+v", m)
	}
}

func TestWinmgrFluidHasBindings(t *testing.T) {
	// 无绑定或只有第 1 格 __none__ 哨兵时，仍应走原版自动填充
	if winmgrFluidHasBindings(nil) || winmgrFluidHasBindings(map[string]string{}) ||
		winmgrFluidHasBindings(map[string]string{"0": winmgrFluidNone}) {
		t.Fatal("无显式绑定时不应判定为有绑定")
	}
	// 第 1 格显式绑定当前目标也算绑定（只排绑定窗口）
	if !winmgrFluidHasBindings(map[string]string{"0": "WorkBuddy"}) ||
		!winmgrFluidHasBindings(map[string]string{"1": "Code"}) ||
		!winmgrFluidHasBindings(map[string]string{"0": winmgrFluidNone, "1": "Code"}) {
		t.Fatal("存在显式窗口绑定时应判定为有绑定")
	}
}
