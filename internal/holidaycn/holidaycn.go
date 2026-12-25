// Package holidaycn 总览「下一个假期」卡的数据源：holiday-cn（国务院公告的
// 每年放假安排，开源维护）。
//
//   - https://cdn.jsdelivr.net/gh/NateScarlet/holiday-cn@master/{year}.json
//   - https://fastly.jsdelivr.net/gh/NateScarlet/holiday-cn@master/{year}.json
//   - https://raw.githubusercontent.com/NateScarlet/holiday-cn/master/{year}.json
//
// 三个源按顺序兜底：cdn.jsdelivr 与 raw.githubusercontent 在国内网络下常见
// TLS 握手失败（2026-12-25 实测），fastly.jsdelivr 的国内直连最稳，但谁也说不准
// 哪个 CDN 哪天抽风，三源轮换比钉死一个可靠。
//
// 缓存策略：每年一份文件只在国务院发布新安排时才会变，内存缓存 30 天
// （月更一次足够）；跨年边界同时取当年与下一年两份——12 月下旬时「下一个假期」
// 已经是元旦，只看当年文件会空手而归。下一年文件通常 11 月前后才发布，
// 取不到不报错，用当年能拿到的部分算。
//
// 文件结构：{year, days: [{name, date, isOffDay}]}，isOffDay=false 的是调休上班日。
package holidaycn

import (
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"quickdock/internal/publicapi"
)

// urls 按兜底顺序排列的三个 CDN 地址。
var urls = []string{
	"https://cdn.jsdelivr.net/gh/NateScarlet/holiday-cn@master/%d.json",
	"https://fastly.jsdelivr.net/gh/NateScarlet/holiday-cn@master/%d.json",
	"https://raw.githubusercontent.com/NateScarlet/holiday-cn/master/%d.json",
}

// Holiday 一个假期区间（按「同名 + 连续日期」聚合 holiday-cn 的零散天）。
type Holiday struct {
	// Name 假期名（国务院口径，如「元旦」「春节」「国庆节」）。
	Name string `json:"name"`
	// Start / End 区间首日与末日，YYYY-MM-DD。
	Start string `json:"start"`
	End   string `json:"end"`
	// Days 放假天数（含首尾）。
	Days int `json:"days"`
}

// Info 「下一个假期」卡片要显示的全部内容。
type Info struct {
	// Current 当前正处在假期中时的那个假期（InProgress=true 才有值）；
	// 不在假期里时与 Next 相同。
	Current Holiday `json:"current"`
	// Next 下一个开始的假期。
	Next Holiday `json:"next"`
	// InProgress 今天正在放假中。
	InProgress bool `json:"inProgress"`
	// DaysLeft 距下一个假期开始还有几天（InProgress 时为 0）。
	DaysLeft int `json:"daysLeft"`
	// Later 之后的假期（最多 4 个，供卡片的「更多」列表用）。
	Later []Holiday `json:"later"`
	// TodayOff 今天是否休息（假期中或调休得到的休息日）。
	TodayOff bool `json:"todayOff"`
	// TodayWorkday 今天是调休上班日（isOffDay=false 的周末）。
	TodayWorkday bool `json:"todayWorkday"`
}

const cacheTTL = 30 * 24 * time.Hour

type yearData struct {
	days []dayEntry
	at   time.Time
}

type dayEntry struct {
	Name     string `json:"name"`
	Date     string `json:"date"`
	IsOffDay bool   `json:"isOffDay"`
}

var (
	yearMu  sync.Mutex
	yearCab = map[int]*yearData{}
)

const dateLayout = "2006-01-02"

// Fetch 计算当前「下一个假期」视图。now 由调用方传入，便于测试。
func Fetch(now time.Time) (Info, error) {
	// 跨年边界取两年；下一年的文件没发布时 loadYear 返回错误，跳过即可。
	days := make([]dayEntry, 0, 64)
	var errs []string
	for _, y := range []int{now.Year(), now.Year() + 1} {
		d, err := loadYear(y)
		if err != nil {
			errs = append(errs, fmt.Sprintf("%d: %v", y, err))
			continue
		}
		days = append(days, d...)
	}
	if len(days) == 0 {
		return Info{}, fmt.Errorf("假期数据不可用（%s）", strings.Join(errs, "；"))
	}
	return compute(days, now)
}

// compute 把已排序的零散天折成卡片视图；与网络解耦，便于单测。
func compute(days []dayEntry, now time.Time) (Info, error) {
	sort.Slice(days, func(i, j int) bool { return days[i].Date < days[j].Date })

	today := now.Format(dateLayout)
	holidays := groupHolidays(days)

	info := Info{}
	todayOff, todayWork := false, false
	for _, d := range days {
		if d.Date != today {
			continue
		}
		if d.IsOffDay {
			todayOff = true
		} else {
			// holiday-cn 只在周末上班（调休）时才记 isOffDay=false 的条目。
			todayWork = true
		}
	}
	info.TodayOff = todayOff
	info.TodayWorkday = todayWork

	for _, h := range holidays {
		switch {
		case today >= h.Start && today <= h.End:
			// 正在假期中：Current=这个假期，Next 也算它（进度条用）。
			info.InProgress = true
			info.Current = h
			info.Next = h
		case h.Start > today:
			if info.Next.Name == "" {
				info.Next = h
				info.Current = h
				d0, _ := time.ParseInLocation(dateLayout, h.Start, time.Local)
				info.DaysLeft = int(time.Date(d0.Year(), d0.Month(), d0.Day(), 0, 0, 0, 0, time.Local).
					Sub(time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.Local)).Hours() / 24)
			} else if len(info.Later) < 4 {
				info.Later = append(info.Later, h)
			}
		}
	}
	if info.Next.Name == "" {
		return Info{}, fmt.Errorf("已发布的假期安排里没有未来的假期")
	}
	return info, nil
}

// groupHolidays 把零散天聚成「同名连续」的假期区间；再把「首尾相接」的区间
// 合并成一个（如国庆与中秋连休，官方口径就是一个连休段）。跨年同名（如元旦
// 横跨 2027-01-01~03，文件分在两份里）按日期排序后自然会连上。
func groupHolidays(days []dayEntry) []Holiday {
	var out []Holiday
	var cur *Holiday
	for _, d := range days {
		if !d.IsOffDay {
			continue
		}
		if cur != nil && cur.Name == d.Name && nextDay(cur.End) == d.Date {
			cur.End = d.Date
			cur.Days++
			continue
		}
		out = append(out, Holiday{Name: d.Name, Start: d.Date, End: d.Date, Days: 1})
		cur = &out[len(out)-1]
	}
	// 相邻区间合并：连休段在文件里是两段同名不同名的条目（中秋节 3 天 +
	// 国庆节 7 天背靠背），对「下一个假期还有几天」来说是一段。
	merged := out[:0]
	for _, h := range out {
		if n := len(merged); n > 0 && nextDay(merged[n-1].End) == h.Start {
			if merged[n-1].Name != h.Name {
				merged[n-1].Name += "、" + h.Name
			}
			merged[n-1].End = h.End
			merged[n-1].Days += h.Days
			continue
		}
		merged = append(merged, h)
	}
	return merged
}

// nextDay 给 YYYY-MM-DD 加一天，同格式返回。解析失败返回空串（用于比较，
// 空串永不相等，等于当作「不连续」处理）。
func nextDay(date string) string {
	t, err := time.ParseInLocation(dateLayout, date, time.Local)
	if err != nil {
		return ""
	}
	return t.AddDate(0, 0, 1).Format(dateLayout)
}

// loadYear 取某年的 holiday-cn 数据：内存缓存（30 天）→ 三个 CDN 依次兜底。
func loadYear(year int) ([]dayEntry, error) {
	yearMu.Lock()
	if c, ok := yearCab[year]; ok && c != nil && time.Since(c.at) < cacheTTL {
		days := c.days
		yearMu.Unlock()
		return days, nil
	}
	yearMu.Unlock()

	var days []dayEntry
	var lastErr error
	for _, tpl := range urls {
		var resp struct {
			Days []dayEntry `json:"days"`
		}
		if err := publicapi.GetJSON(fmt.Sprintf(tpl, year), &resp, "", nil); err != nil {
			lastErr = err
			continue
		}
		if len(resp.Days) == 0 {
			lastErr = fmt.Errorf("%d.json 返回为空", year)
			continue
		}
		days = resp.Days
		break
	}
	if len(days) == 0 {
		if lastErr != nil {
			return nil, fmt.Errorf("年份 %d: %w", year, lastErr)
		}
		return nil, fmt.Errorf("年份 %d: 所有源都不可用", year)
	}

	yearMu.Lock()
	yearCab[year] = &yearData{days: days, at: time.Now()}
	yearMu.Unlock()
	return days, nil
}
