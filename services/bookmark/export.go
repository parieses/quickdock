// 书签导出：把库里的网页条目写成浏览器认的 Netscape Bookmark File Format。
//
// 为什么必须做这一半：导入只进不出等于把用户的收藏锁在应用里，换回浏览器 / 换工具
// 时只能一条条手抄。格式与 parse.go 是同一套（DT / H3 / A / DL），导出的文件
// 直接拖回 Chrome / Edge / Firefox 都能识别，也能被本应用再导入。
//
// 三样东西不能丢：文件夹层级（collection + group_name）、收藏时间（ADD_DATE）、
// 站点图标（ICON，data URI）。后者只有 Chrome / Edge 认，Firefox 导入时会忽略，
// 属于「多给不报错」。
package bookmark

import (
	"encoding/json"
	"fmt"
	"html"
	"strings"
	"time"

	ibk "quickdock/internal/bookmark"
	"quickdock/internal/logger"
	"quickdock/services"
)

// bookmarkExportRow 导出需要的一行（items + 它的集合 / 场景）。
type bookmarkExportRow struct {
	name       string
	url        string
	remark     string
	icon       string
	createdAt  string
	scene      string
	group      string // collections.group_name，"前端 / 框架" 这种层级路径
	collection string
}

// exportFolder 导出用的文件夹树节点（按名字有序，子节点另存）。
type exportFolder struct {
	name     string
	order    []string
	children map[string]*exportFolder
	items    []bookmarkExportRow
}

func newExportFolder(name string) *exportFolder {
	return &exportFolder{name: name, children: map[string]*exportFolder{}}
}

func (f *exportFolder) child(name string) *exportFolder {
	if c, ok := f.children[name]; ok {
		return c
	}
	c := newExportFolder(name)
	f.children[name] = c
	f.order = append(f.order, name)
	return c
}

// ExportBookmarks 导出全部书签。
//
// format：html（Netscape，可直接拖回浏览器导入）/ json（含层级与时间的完整字段，
// 给脚本与迁移用）/ md（按文件夹分节的清单，给人看与贴进笔记）。
// 默认 html：这是本方法多年唯一的行为，不能因为多一个参数就让老调用方拿到别的格式。
//
// 返回 content（全文）、name（建议文件名）、count（条目数）：由前端落盘，
// 后端不弹保存对话框、也不写临时文件——与笔记导出保持同一分工。
func (s *BookmarkService) ExportBookmarks(format string) *services.ApiResult {
	if r := s.dbOK(); r != nil {
		return r
	}
	format = strings.ToLower(strings.TrimSpace(format))
	if format == "" {
		format = "html"
	}
	if format != "html" && format != "json" && format != "md" {
		return services.FailMsg("不支持的导出格式: " + format)
	}
	rows, err := s.App.DB.Query(
		// 列名全部起别名：scanRows 按 rows.Columns() 建 map，两个裸 name 会互相覆盖。
		`SELECT i.name AS title, i.value AS url, i.remark AS remark, i.icon AS icon,
		        i.created_at AS created_at, s.name AS scene_name,
		        c.group_name AS group_name, c.name AS collection_name
		 FROM items i
		 LEFT JOIN collections c ON c.id = i.collection_id
		 LEFT JOIN scenes s ON s.id = c.scene_id
		 WHERE i.type = '网页'
		 ORDER BY s.name, c.group_name, c.name, i.sort, i.name`)
	if err != nil {
		logger.E("QuickDock: 书签导出读取失败: %v", err)
		return services.Fail(err)
	}

	all := make([]bookmarkExportRow, 0, len(rows))
	scenes := map[string]bool{}
	for _, r := range rows {
		row := bookmarkExportRow{
			name:       str(r["title"]),
			url:        str(r["url"]),
			remark:     str(r["remark"]),
			icon:       str(r["icon"]),
			createdAt:  str(r["created_at"]),
			scene:      str(r["scene_name"]),
			group:      str(r["group_name"]),
			collection: str(r["collection_name"]),
		}
		if row.url == "" {
			continue
		}
		all = append(all, row)
		scenes[row.scene] = true
	}
	if len(all) == 0 {
		return services.FailMsg("还没有书签可导出")
	}

	// 多个场景（= 从多个浏览器导入过）时才把场景名做成一级文件夹：
	// 单场景再包一层「Chrome」等于给所有条目平白多一级，往返一次结构就变。
	withScene := len(scenes) > 1
	stamp := time.Now().Format("20060102")

	switch format {
	case "json":
		return s.exportJSON(all, withScene, stamp)
	case "md":
		return s.exportMarkdown(all, withScene, stamp)
	}

	root := newExportFolder("")
	for _, row := range all {
		f := root
		if withScene {
			f = f.child(defaultSceneLabel(row.scene))
		}
		// group_name 是「前端 / 框架」这种用 " / " 连接的上级路径
		for _, seg := range strings.Split(row.group, "/") {
			if seg = strings.TrimSpace(seg); seg != "" {
				f = f.child(seg)
			}
		}
		if col := strings.TrimSpace(row.collection); col != "" {
			f = f.child(col)
		}
		f.items = append(f.items, row)
	}

	var b strings.Builder
	b.WriteString("<!DOCTYPE NETSCAPE-Bookmark-file-1>\n")
	b.WriteString("<!-- This is an automatically generated file.\n")
	b.WriteString("     It will be read and overwritten.\n")
	b.WriteString("     DO NOT EDIT! -->\n")
	b.WriteString("<META HTTP-EQUIV=\"Content-Type\" CONTENT=\"text/html; charset=UTF-8\">\n")
	b.WriteString("<TITLE>Bookmarks</TITLE>\n")
	b.WriteString("<H1>Bookmarks</H1>\n")
	b.WriteString("<DL><p>\n")
	writeExportFolder(&b, root, 1)
	b.WriteString("</DL><p>\n")

	logger.I("QuickDock: 书签导出完成 格式=html 条数=%d 场景数=%d", len(all), len(scenes))
	return services.Ok(map[string]interface{}{
		"format":  "html",
		"content": b.String(),
		// 老字段名保留：html 格式的历史调用方只认它。
		"html":  b.String(),
		"name":  fmt.Sprintf("quickdock-bookmarks-%s.html", stamp),
		"count": len(all),
	})
}

// exportJSONRow 是 JSON 导出的单条形状。
//
// 字段名直接用英文短名（而不是照搬 items 表列名）：导出文件是给外部脚本与
// 另一个工具读的，表结构随时可改，文件格式不该跟着漂。层级拍平成三个字符串
// （scene / group / collection），重建时按顺序恢复即可，比嵌套树好处理。
type exportJSONRow struct {
	Name       string `json:"name"`
	URL        string `json:"url"`
	Remark     string `json:"remark,omitempty"`
	Icon       string `json:"icon,omitempty"`
	Scene      string `json:"scene,omitempty"`
	Group      string `json:"group,omitempty"`
	Collection string `json:"collection,omitempty"`
	CreatedAt  string `json:"createdAt,omitempty"`
}

func (s *BookmarkService) exportJSON(rows []bookmarkExportRow, withScene bool, stamp string) *services.ApiResult {
	out := make([]exportJSONRow, 0, len(rows))
	for _, r := range rows {
		row := exportJSONRow{
			Name:       displayTitleOf(r),
			URL:        r.url,
			Remark:     strings.TrimSpace(r.remark),
			Icon:       r.icon,
			Group:      strings.TrimSpace(r.group),
			Collection: strings.TrimSpace(r.collection),
			CreatedAt:  strings.TrimSpace(r.createdAt),
		}
		if withScene {
			row.Scene = defaultSceneLabel(r.scene)
		}
		out = append(out, row)
	}
	body, err := json.MarshalIndent(out, "", "  ")
	if err != nil {
		return services.Fail(err)
	}
	logger.I("QuickDock: 书签导出完成 格式=json 条数=%d", len(out))
	return services.Ok(map[string]interface{}{
		"format":  "json",
		"content": string(body),
		"name":    fmt.Sprintf("quickdock-bookmarks-%s.json", stamp),
		"count":   len(out),
	})
}

// exportMarkdown 按「场景 / 上级分组 / 集合」分节输出清单。
//
// 不写死成一张大表：文件夹层级正是书签里最有信息量的部分，抹平之后这份导出
// 就只能用来搜 URL 了。条目用 [标题](URL)，看起来也顺手能贴进笔记。
func (s *BookmarkService) exportMarkdown(rows []bookmarkExportRow, withScene bool, stamp string) *services.ApiResult {
	var b strings.Builder
	b.WriteString("# Bookmarks\n\n")
	fmt.Fprintf(&b, "_Exported %s · %d entries_\n\n", time.Now().Format("2006-01-02"), len(rows))

	lastSection := ""
	for _, r := range rows {
		parts := make([]string, 0, 3)
		if withScene {
			parts = append(parts, defaultSceneLabel(r.scene))
		}
		for _, seg := range strings.Split(r.group, "/") {
			if seg = strings.TrimSpace(seg); seg != "" {
				parts = append(parts, seg)
			}
		}
		if col := strings.TrimSpace(r.collection); col != "" {
			parts = append(parts, col)
		}
		section := strings.Join(parts, " / ")
		if section != lastSection {
			if section == "" {
				b.WriteString("## Uncategorized\n\n")
			} else {
				fmt.Fprintf(&b, "## %s\n\n", section)
			}
			lastSection = section
		}
		title := strings.ReplaceAll(strings.ReplaceAll(displayTitleOf(r), "[", "\\["), "]", "\\]")
		fmt.Fprintf(&b, "- [%s](%s)", title, r.url)
		if remark := strings.TrimSpace(r.remark); remark != "" {
			// 备注压成一行：多行备注会把列表项拆散
			fmt.Fprintf(&b, " — %s", strings.Join(strings.Fields(remark), " "))
		}
		b.WriteString("\n")
	}

	logger.I("QuickDock: 书签导出完成 格式=md 条数=%d", len(rows))
	return services.Ok(map[string]interface{}{
		"format":  "md",
		"content": b.String(),
		"name":    fmt.Sprintf("quickdock-bookmarks-%s.md", stamp),
		"count":   len(rows),
	})
}

// defaultSceneLabel 场景名为空时给一个可辨识的文件夹名。
func defaultSceneLabel(scene string) string {
	if s := strings.TrimSpace(scene); s != "" {
		return s
	}
	return "其他书签"
}

// writeExportFolder 递归输出一个文件夹（子文件夹按插入顺序，条目按排序输出）。
func writeExportFolder(b *strings.Builder, f *exportFolder, depth int) {
	pad := strings.Repeat("    ", depth)
	for _, row := range f.items {
		b.WriteString(pad)
		b.WriteString("<DT><A HREF=\"")
		b.WriteString(html.EscapeString(row.url))
		b.WriteString("\"")
		if ts := addDateOf(row.createdAt); ts > 0 {
			fmt.Fprintf(b, " ADD_DATE=\"%d\"", ts)
		}
		if row.icon != "" {
			b.WriteString(" ICON=\"")
			b.WriteString(html.EscapeString(row.icon))
			b.WriteString("\"")
		}
		b.WriteString(">")
		b.WriteString(html.EscapeString(displayTitleOf(row)))
		b.WriteString("</A>\n")
		if remark := strings.TrimSpace(row.remark); remark != "" {
			b.WriteString(pad)
			b.WriteString("<DD>")
			b.WriteString(html.EscapeString(remark))
			b.WriteString("\n")
		}
	}
	for _, name := range f.order {
		child := f.children[name]
		b.WriteString(pad)
		b.WriteString("<DT><H3>")
		b.WriteString(html.EscapeString(child.name))
		b.WriteString("</H3>\n")
		b.WriteString(pad)
		b.WriteString("<DL><p>\n")
		writeExportFolder(b, child, depth+1)
		b.WriteString(pad)
		b.WriteString("</DL><p>\n")
	}
}

// addDateOf 把 created_at（RFC3339）转成 Netscape 的 Unix 秒。
// 解析失败就不写 ADD_DATE：宁可少一个属性，也别把当前时间当成收藏时间。
func addDateOf(createdAt string) int64 {
	createdAt = strings.TrimSpace(createdAt)
	if createdAt == "" {
		return 0
	}
	if t, err := time.Parse(time.RFC3339, createdAt); err == nil {
		return t.Unix()
	}
	return 0
}

// displayTitleOf 标题为空时用域名兜底，与导入落库的口径一致。
func displayTitleOf(row bookmarkExportRow) string {
	if t := strings.TrimSpace(row.name); t != "" {
		return t
	}
	if h := ibk.HostOf(row.url); h != "" {
		return h
	}
	return row.url
}
