package editor

import (
	"encoding/json"
	"strings"
)

// 授权列表存在 app_state。键必须落在 qd_ 前缀下：这是 publicSettingPrefixes
// 已登记的唯一开放式前缀，其它键名会被 SetSetting 直接拒绝（白名单在防前端
// 覆盖密钥类设置）。
const (
	grantsKey = "qd_editor_grants"
	// maxGrants 上限。授权是「用户点开过的文件」的流水，长期使用会积累成几千条；
	// 无上限的话每次读文件都要把整个列表反序列化一遍，而真正会再打开的只是最近那些。
	maxGrants = 200
)

// parseGrants 解析并清洗授权列表：去空、去重（按平台口径折叠大小写）、截断。
//
// 坏 JSON 当成空表：宁可让用户重新授权一次，也不要因为一条脏数据让编辑器
// 所有文件都打不开——那会看起来像「编辑器坏了」。
func parseGrants(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	var list []string
	if err := json.Unmarshal([]byte(raw), &list); err != nil {
		return nil
	}
	out := make([]string, 0, len(list))
	seen := make(map[string]bool, len(list))
	for _, p := range list {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		k := pathKey(p)
		if seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, p)
		if len(out) >= maxGrants {
			break
		}
	}
	return out
}

func marshalGrants(list []string) (string, error) {
	if len(list) == 0 {
		return "[]", nil
	}
	b, err := json.Marshal(list)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// pushGrant 把 path 挪到列表最前（最近使用在前），已存在则去重。
//
// 返回 changed=false 表示「本来就是第一条」，调用方可以省掉一次写库：
// 连续打开同一文件是常见路径，每次点开都写一遍 app_state 没有意义。
func pushGrant(grants []string, path string) (next []string, changed bool) {
	if len(grants) > 0 && samePath(grants[0], path) {
		return grants, false
	}
	next = make([]string, 0, len(grants)+1)
	next = append(next, path)
	for _, g := range grants {
		if samePath(g, path) {
			continue
		}
		next = append(next, g)
	}
	if len(next) > maxGrants {
		next = next[:maxGrants]
	}
	return next, true
}
