package db

import (
	"fmt"
	"reflect"
	"strings"
	"time"

	"github.com/google/uuid"
)

func now() string {
	return time.Now().Format(time.RFC3339)
}

func newID() string {
	return uuid.New().String()
}

// knownAcronyms 已识别的全大写缩写（值 = 蛇形后缀，不含前导下划线）：
// 转换时视为一个整体（如 WorkspaceID → workspace_id，而非 workspace_i_d）。
// 仅在无 json tag 的 structToMap fallback 路径生效（当前实体都带 tag，
// 此为防御性修正，避免未来新增无 tag 结构体时静默得到错列名）。
var knownAcronyms = map[string]string{
	"ID":   "id",
	"URL":  "url",
	"API":  "api",
	"IP":   "ip",
	"HTTP": "http",
	"JSON": "json",
	"UUID": "uuid",
	"OS":   "os",
	"URI":  "uri",
	"SQL":  "sql",
	"CPU":  "cpu",
	"IO":   "io",
}

// camelToSnake 驼峰 → 蛇形：createdAt → created_at, workspaceId → workspace_id,
// WorkspaceID → workspace_id（缩写整体处理）。带 json tag 的字段走 tag 转换，无需此函数。
func camelToSnake(s string) string {
	// 若整体就是已知缩写（如 "ID" 本身），直接返回蛇形小写
	if mapped, ok := knownAcronyms[s]; ok {
		return mapped
	}
	var result strings.Builder
	for i := 0; i < len(s); {
		r := s[i]
		if r >= 'A' && r <= 'Z' {
			// 命中已知缩写则整体消费（否则按单字符处理）。
			// 缩写后的边界：结尾 / 非大写 / 或「大写开头但接下来是小写」（如 APIKey → API + Key）。
			consumed := false
			for acro, snake := range knownAcronyms {
				if strings.HasPrefix(s[i:], acro) {
					next := i + len(acro)
					if next >= len(s) ||
						s[next] < 'A' || s[next] > 'Z' ||
						(next+1 >= len(s) || (s[next+1] >= 'a' && s[next+1] <= 'z')) {
						if i > 0 {
							result.WriteByte('_')
						}
						result.WriteString(snake)
						i = next
						consumed = true
						break
					}
				}
			}
			if consumed {
				continue
			}
			if i > 0 {
				result.WriteByte('_')
			}
			result.WriteByte(r + 32)
			i++
		} else {
			result.WriteByte(r)
			i++
		}
	}
	return result.String()
}

// structToMap 将结构体转为 map（供 BulkInsert 使用）
// 使用 reflect 按 json tag 取 key，再转为蛇形 → 匹配数据库列名。
//
// ⚠️ 零值字段约束（P12）：本函数会把每一个导出字段都转成列，包括零值字段
// （0 / "" / false / nil）。BulkInsert 在写入前会对每个列做 validColumns 白名单校验
// （见 db.go）。因此：
//  1. 给结构体新增字段时，必须同步在 validColumns 里补上对应列名，否则该表所有
//     插入都会报「非法列名」——即便这个字段是零值、你本不打算写它；
//  2. 只在「确实需要落库」的结构体上挂 json tag，无关字段不要暴露成导出字段；
//  3. 不要指望零值会被跳过：这里没有 omitempty 语义，零值照样生成列。
//
// 守则是「只填必要字段 + 同步补白名单」，而不是一次大 INSERT 把所有字段都塞进去。
func structToMap(v interface{}) map[string]interface{} {
	result := make(map[string]interface{})
	rv := reflect.ValueOf(v)
	for rv.Kind() == reflect.Ptr {
		// nil 指针必须在这里停住：Elem() 得到的是 Invalid，NumField() 会 panic，
		// 而旧写法会返回空 map，让 BulkInsert 拼出 `INSERT INTO t () VALUES ()`
		// ——一句语法错误，报错信息完全指不到「你传了个 nil」。
		if rv.IsNil() {
			return result
		}
		rv = rv.Elem()
	}
	if rv.Kind() != reflect.Struct {
		return result
	}
	t := rv.Type()
	for i := 0; i < rv.NumField(); i++ {
		field := t.Field(i)
		if !field.IsExported() {
			continue
		}
		// 匿名字段与 `json:"-"` 一律跳过。
		//
		// 匿名字段被当成一列时，它的值是**整个结构体**，落库出来是一坨 %v；
		// `json:"-"` 表示「不进 JSON」，它同样不该进 SQL——`kb.go` 的 RowID
		// 就是这种字段，只是目前没走这条路。两者都是「看起来能用、写进去就坏」。
		if field.Anonymous {
			continue
		}
		if strings.TrimSpace(field.Tag.Get("json")) == "-" {
			continue
		}
		// db:"-"：只读 / 计算字段，不落库。
		//
		// 这类字段必须留在结构体上——它们要随 ApiResult 回到前端（如 AISpace.TaskGone
		// 只由 ListAISpaces 计算），但表里没有对应列，写进去就是「非法列名」，
		// 整条 INSERT 回滚。没有这个标记时，唯一的解法是给字段改名或去 validColumns
		// 里登记一个永远不存在的列，前者伤 JSON 契约、后者伤白名单语义。
		if field.Tag.Get("db") == "-" {
			continue
		}
		key := field.Tag.Get("json")
		if key != "" {
			// json tag 是 camelCase，但数据库列是 snake_case，需要转换
			if idx := strings.Index(key, ","); idx > 0 {
				key = key[:idx] // 去掉 ",omitempty" 等选项
			}
			key = camelToSnake(key)
		} else {
			key = camelToSnake(field.Name)
		}
		result[key] = rv.Field(i).Interface()
	}
	return result
}

func mapToWorkspace(m map[string]interface{}) Workspace {
	return Workspace{
		ID:        str(m["id"]),
		Name:      str(m["name"]),
		Storage:   str(m["storage"]),
		Remark:    str(m["remark"]),
		NoSearch:  integer(m["no_search"]),
		CreatedAt: str(m["created_at"]),
		UpdatedAt: str(m["updated_at"]),
	}
}

func mapToScene(m map[string]interface{}) Scene {
	return Scene{
		ID:          str(m["id"]),
		WorkspaceID: str(m["workspace_id"]),
		Name:        str(m["name"]),
		Type:        str(m["type"]),
		Description: str(m["description"]),
		GroupName:   str(m["group_name"]),
		Icon:        str(m["icon"]),
		Color:       str(m["color"]),
		Favorite:    integer(m["favorite"]),
		Recent:      integer(m["recent"]),
		RecentAt:    str(m["recent_at"]),
		Unbound:     integer(m["unbound"]),
		NoSearch:    integer(m["no_search"]),
		UsageCount:  integer(m["usage_count"]),
		Sort:        integer(m["sort"]),
		Env:         str(m["env"]),
		CreatedAt:   str(m["created_at"]),
		UpdatedAt:   str(m["updated_at"]),
	}
}

func mapToCollection(m map[string]interface{}) Collection {
	return Collection{
		ID:            str(m["id"]),
		WorkspaceID:   str(m["workspace_id"]),
		SceneID:       str(m["scene_id"]),
		Name:          str(m["name"]),
		Type:          str(m["type"]),
		Description:   str(m["description"]),
		GroupName:     str(m["group_name"]),
		DefaultToolID: str(m["default_tool_id"]),
		Tool:          str(m["tool"]),
		Icon:          str(m["icon"]),
		Color:         str(m["color"]),
		OpenStrategy:  str(m["open_strategy"]),
		Favorite:      integer(m["favorite"]),
		Recent:        integer(m["recent"]),
		RecentAt:      str(m["recent_at"]),
		Unbound:       integer(m["unbound"]),
		NoSearch:      integer(m["no_search"]),
		PluginID:      str(m["plugin_id"]),
		UsageCount:    integer(m["usage_count"]),
		Sort:          integer(m["sort"]),
		CreatedAt:     str(m["created_at"]),
		UpdatedAt:     str(m["updated_at"]),
	}
}

func mapToItem(m map[string]interface{}) CollectionItem {
	item := CollectionItem{
		ID:               str(m["id"]),
		WorkspaceID:      str(m["workspace_id"]),
		CollectionID:     str(m["collection_id"]),
		Name:             str(m["name"]),
		Type:             str(m["type"]),
		Value:            str(m["value"]),
		WorkingDirectory: str(m["working_directory"]),
		ToolID:           str(m["tool_id"]),
		Tool:             str(m["tool"]),
		Args:             str(m["args"]),
		Icon:             str(m["icon"]),
		Color:            str(m["color"]),
		Remark:           str(m["remark"]),
		PluginData:       str(m["plugin_data"]),
		NoSearch:         integer(m["no_search"]),
		UsageCount:       integer(m["usage_count"]),
		Sort:             integer(m["sort"]),
		CreatedAt:        str(m["created_at"]),
		UpdatedAt:        str(m["updated_at"]),
		Env:              str(m["env"]),
	}
	enrichItemIcon(&item)
	return item
}

func mapToOpenTool(m map[string]interface{}) OpenTool {
	return OpenTool{
		ID:        str(m["id"]),
		Name:      str(m["name"]),
		Type:      str(m["type"]),
		Path:      str(m["path"]),
		Args:      str(m["args"]),
		IsDefault: integer(m["is_default"]),
	}
}

func mapToSnapshot(m map[string]interface{}) Snapshot {
	return Snapshot{
		ID:        str(m["id"]),
		Kind:      str(m["kind"]),
		Label:     str(m["label"]),
		Note:      str(m["note"]),
		Payload:   str(m["payload"]),
		Size:      int64(integer(m["size"])),
		CreatedAt: str(m["created_at"]),
	}
}

func str(v interface{}) string {
	if v == nil {
		return ""
	}
	s, ok := v.(string)
	if !ok {
		return fmt.Sprintf("%v", v)
	}
	return s
}

func integer(v interface{}) int {
	if v == nil {
		return 0
	}
	switch val := v.(type) {
	case int:
		return val
	case int64:
		return int(val)
	case float64:
		return int(val)
	case string:
		var n int
		fmt.Sscanf(val, "%d", &n)
		return n
	}
	return 0
}

func mapSlice[T any](rows []map[string]interface{}, mapper func(map[string]interface{}) T) []T {
	result := make([]T, len(rows))
	for i, row := range rows {
		result[i] = mapper(row)
	}
	return result
}

// nameExists 检查表中是否存在匹配条件的记录
func (d *Database) nameExists(table, where string, params ...interface{}) (bool, error) {
	count, err := d.CountWhere(table, where, params...)
	if err != nil {
		return false, err
	}
	return count > 0, nil
}

// validateName 校验并清理用户输入的名称：去除首尾空白，检查空值
func validateName(name string) string {
	name = strings.TrimSpace(name)
	var b strings.Builder
	b.Grow(len(name))
	for _, r := range name {
		if r >= 0x20 && r != 0x7F {
			b.WriteRune(r)
		}
	}
	return b.String()
}
