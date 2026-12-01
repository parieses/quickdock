package docgen

import (
	"bytes"
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/xuri/excelize/v2"
)

// xlsxTable 是 Sheets 与 Blocks 里的 table 块归一化后的内部表示。
type xlsxTable struct {
	name   string
	header []string
	rows   [][]string
	widths []int
	freeze bool
}

// writeXLSX 生成带表头样式与可选冻结行的表格。
// 表格数据同时接受 Sheets[]（多表）与 Blocks 里的 table 块（单表，落到"表 1"）。
func writeXLSX(d *Doc, path string) (int64, error) {
	f := excelize.NewFile()
	defer f.Close()

	tables := make([]xlsxTable, 0, len(d.Sheets)+len(d.Blocks))
	for _, s := range d.Sheets {
		name := strings.TrimSpace(s.Name)
		if name == "" {
			name = fmt.Sprintf("表 %d", len(tables)+1)
		}
		if len(name) > 31 {
			name = name[:31]
		}
		tables = append(tables, xlsxTable{name: name, header: s.Header, rows: s.Rows, widths: s.Widths, freeze: s.Freeze})
	}
	// Sheets 与 Blocks 里的 table 是两种等价表达，Sheets 优先，避免重复出表。
	if len(d.Sheets) == 0 {
		for _, b := range d.Blocks {
			if b.Type != "table" {
				continue
			}
			tables = append(tables, xlsxTable{
				name:   fmt.Sprintf("表 %d", len(tables)+1),
				header: b.Header,
				rows:   b.Rows,
			})
		}
	}
	if len(tables) == 0 {
		tables = append(tables, xlsxTable{name: "表 1"})
	}

	primary := "#305496"
	fontName := ""
	if d.Theme != nil {
		if d.Theme.Primary != "" {
			primary = d.Theme.Primary
		}
		fontName = d.Theme.Font
	}
	headerStyle, err := f.NewStyle(&excelize.Style{
		Font:      &excelize.Font{Bold: true, Size: 11, Color: "#FFFFFF", Family: fontName},
		Fill:      excelize.Fill{Type: "pattern", Color: []string{primary}, Pattern: 1},
		Alignment: &excelize.Alignment{Vertical: "center", WrapText: true},
	})
	if err != nil {
		return 0, fmt.Errorf("创建表头样式失败: %w", err)
	}

	// 默认 Sheet1 重命名给第一张表；后续表新建。
	first := tables[0]
	if err := f.SetSheetName("Sheet1", safeSheetName(first.name)); err != nil {
		return 0, fmt.Errorf("设置工作表名失败: %w", err)
	}
	for i, t := range tables {
		name := safeSheetName(t.name)
		if i > 0 {
			if _, err := f.NewSheet(name); err != nil {
				return 0, fmt.Errorf("新建工作表 %q 失败: %w", name, err)
			}
		}
		if err := fillSheet(f, name, t.header, t.rows, t.widths, t.freeze, headerStyle); err != nil {
			return 0, err
		}
	}
	if err := addCharts(f, tables, d.Charts); err != nil {
		return 0, err
	}
	f.SetActiveSheet(0)

	var buf bytes.Buffer
	if _, err := f.WriteTo(&buf); err != nil {
		return 0, fmt.Errorf("序列化 xlsx 失败: %w", err)
	}
	if int64(buf.Len()) > MaxOutputBytes {
		return 0, fmt.Errorf("生成的 xlsx 超过 %d 字节上限", MaxOutputBytes)
	}
	if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
		return 0, err
	}
	return int64(buf.Len()), nil
}

// addCharts 按 Sheets 数据为 xlsx 加图表。图表只引用已有单元格，不复制数据。
func addCharts(f *excelize.File, tables []xlsxTable, specs []ChartSpec) error {
	if len(specs) == 0 || len(tables) == 0 {
		return nil
	}
	for _, c := range specs {
		sheet := strings.TrimSpace(c.Sheet)
		if sheet == "" {
			sheet = safeSheetName(tables[0].name)
		} else {
			sheet = safeSheetName(sheet)
		}
		var rows [][]string
		found := false
		for _, t := range tables {
			if safeSheetName(t.name) == sheet {
				rows = t.rows
				found = true
				break
			}
		}
		if !found || len(rows) == 0 {
			continue // 无数据的表不画图表，不报错
		}

		rowStart := c.RowStart
		if rowStart < 2 {
			rowStart = 2
		}
		rowEnd := c.RowEnd
		if rowEnd < rowStart {
			rowEnd = rowStart + len(rows) - 1
		}
		anchor := strings.TrimSpace(c.Anchor)
		if anchor == "" {
			anchor = "H2"
		}
		chart := &excelize.Chart{Type: xlsxChartType(c.Type)}
		if strings.TrimSpace(c.Title) != "" {
			chart.Title = excelize.ChartTitle{Paragraph: []excelize.RichTextRun{{Text: c.Title}}}
		}
		values := c.ValueCols
		if len(values) == 0 {
			values = []int{1}
		}
		catName, err := excelize.ColumnNumberToName(c.CategoryCol + 1)
		if err != nil {
			continue
		}
		cats := sheetRange(sheet, catName, rowStart, catName, rowEnd)
		for _, vc := range values {
			valName, err := excelize.ColumnNumberToName(vc + 1)
			if err != nil {
				continue
			}
			series := excelize.ChartSeries{
				Name:       sheetRange(sheet, valName, 1, valName, 1),
				Categories: cats,
				Values:     sheetRange(sheet, valName, rowStart, valName, rowEnd),
			}
			chart.Series = append(chart.Series, series)
		}
		if len(chart.Series) == 0 {
			continue
		}
		if err := f.AddChart(sheet, anchor, chart); err != nil {
			return fmt.Errorf("添加图表失败: %w", err)
		}
	}
	return nil
}

func xlsxChartType(t string) excelize.ChartType {
	switch strings.ToLower(strings.TrimSpace(t)) {
	case "bar":
		return excelize.Bar
	case "line":
		return excelize.Line
	case "pie":
		return excelize.Pie
	default:
		return excelize.Col
	}
}

func sheetRange(sheet, col1 string, row1 int, col2 string, row2 int) string {
	return "'" + strings.ReplaceAll(sheet, "'", "''") + "'!$" + col1 + "$" +
		strconv.Itoa(row1) + ":$" + col2 + "$" + strconv.Itoa(row2)
}

func safeSheetName(name string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		return "表"
	}
	// Excel 工作表名禁用 : \ / ? * [ ]
	r := strings.NewReplacer(":", "_", "\\", "_", "/", "_", "?", "_", "*", "_", "[", "_", "]", "_")
	name = r.Replace(name)
	if len(name) > 31 {
		name = name[:31]
	}
	return name
}

func fillSheet(f *excelize.File, sheet string, header []string, rows [][]string, widths []int, freeze bool, headerStyle int) error {
	for i, w := range widths {
		if w <= 0 || i >= 26 {
			continue
		}
		col, err := excelize.ColumnNumberToName(i + 1)
		if err != nil {
			continue
		}
		if err := f.SetColWidth(sheet, col, col, float64(w)); err != nil {
			continue
		}
	}
	if len(header) > 0 {
		row := make([]interface{}, len(header))
		for i, h := range header {
			row[i] = h
		}
		if err := f.SetSheetRow(sheet, "A1", &row); err != nil {
			return fmt.Errorf("写入表头失败: %w", err)
		}
		end, err := excelize.CoordinatesToCellName(len(header), 1)
		if err != nil {
			return err
		}
		if err := f.SetCellStyle(sheet, "A1", end, headerStyle); err != nil {
			return fmt.Errorf("设置表头样式失败: %w", err)
		}
	}
	for ri, row := range rows {
		n := ri + 2
		for ci, cell := range row {
			axis, err := excelize.CoordinatesToCellName(ci+1, n)
			if err != nil {
				return err
			}
			if err := f.SetCellValue(sheet, axis, cell); err != nil {
				return fmt.Errorf("写入单元格 %s 失败: %w", axis, err)
			}
		}
	}
	if freeze && len(header) > 0 {
		if err := f.SetPanes(sheet, &excelize.Panes{
			Freeze:      true,
			Split:       false,
			TopLeftCell: "A2",
			ActivePane:  "bottomLeft",
			YSplit:      1,
		}); err != nil {
			return fmt.Errorf("冻结首行失败: %w", err)
		}
	}
	return nil
}
