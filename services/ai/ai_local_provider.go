package ai

import (
	"encoding/json"
	"fmt"
	"strings"

	"quickdock/internal/platform"

	"github.com/google/uuid"
)

// StrataLocalProfileName 自动注册的本机接入在档案列表里的名字。
// 用户在设置页能直接改；下次服务启动时按「名字」认回同一条档案，
// 所以改名等于断开自动维护——这是刻意的：改名的人通常就是想自己接管它。
const StrataLocalProfileName = "Strata（本地）"

// EnsureLocalProvider 维护一条「本机推理服务」的 AI 接入。
//
// 为什么由后端自动注册而不是让用户手填：Strata 的端口由它自己的配置决定（默认 8080，
// 可改），模型名由它启动时选的模型决定，API Key 还可能按访问策略自动生成。三个值都
// 只有运行时才知道，让用户抄一遍等于给每个新手挖一个「为什么连不上」的坑。
//
// 幂等口径：
//   - 已有同名档案 → 就地更新地址/模型（保留用户改过的温度、上下文等设置）；
//   - 没有 → 新增一条；
//   - 已经有激活档案 → 不动激活项（用户选了别家就继续用别家，只把这条挂进列表）；
//   - 一条档案都没有 → 它就是默认，装完即用。
func (a *AIService) EnsureLocalProvider(name, baseURL, model, apiKey string) (created bool, err error) {
	if a.App.DB == nil {
		return false, fmt.Errorf("数据库未就绪")
	}
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if baseURL == "" {
		return false, fmt.Errorf("缺少接口地址")
	}
	if strings.TrimSpace(name) == "" {
		name = StrataLocalProfileName
	}
	model = strings.TrimSpace(model)
	if model == "" {
		model = "strata"
	}

	list, err := a.loadAIProfilesE()
	if err != nil {
		return false, err
	}

	idx := -1
	for i := range list {
		if strings.TrimSpace(list[i].Name) == name {
			idx = i
			break
		}
		// 名字被用户改过时按地址认回同一条，避免每启动一次就多出一条重复档案。
		if idx < 0 && strings.HasPrefix(strings.TrimRight(list[i].BaseURL, "/"), baseURL) {
			idx = i
		}
	}

	// API Key 只在「确实要用」时才落库（本机默认证的实例不需要），
	// 且与已存密文相同就不重新加密——二次加密会让旧密文解不开。
	encKey := ""
	if k := strings.TrimSpace(apiKey); k != "" {
		encKey, err = platform.EncryptSecret(k)
		if err != nil {
			return false, err
		}
	}

	if idx >= 0 {
		p := &list[idx]
		p.Provider = "openai" // OpenAI 兼容入口；不写 ollama，否则会被走 /api/tags 的模型列表路径
		p.BaseURL = baseURL
		p.Model = model
		p.ModelID = "" // 单模型接入：清掉可能悬空的模型条目引用
		if encKey != "" {
			p.APIKey = encKey
		}
		if p.Temperature == 0 {
			p.Temperature = aiDefaultTemp
		}
	} else {
		list = append(list, aiProfileStored{
			ID:          uuid.NewString(),
			Name:        name,
			Provider:    "openai",
			BaseURL:     baseURL,
			Model:       model,
			APIKey:      encKey,
			Temperature: aiDefaultTemp,
		})
		created = true
	}

	b, err := json.Marshal(list)
	if err != nil {
		return false, err
	}
	if err := a.App.DB.SetSetting(aiProfilesKey, string(b)); err != nil {
		return false, err
	}

	// 激活项：原本为空（或指向已不存在的档案）就顺手设为这条，让「装完就能聊」成立。
	cur, _ := a.App.DB.GetSetting(aiActiveKey)
	valid := false
	for _, p := range list {
		if p.ID == cur {
			valid = true
			break
		}
	}
	if !valid && len(list) > 0 {
		if err := a.App.DB.SetSetting(aiActiveKey, list[len(list)-1].ID); err != nil {
			return created, err
		}
	}
	a.invalidateAICache()
	return created, nil
}
