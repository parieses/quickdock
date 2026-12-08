package script

import (
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"

	"quickdock/internal/credentials"
	"quickdock/internal/db"
	"quickdock/internal/env"
	"quickdock/internal/platform"
	"quickdock/internal/scriptrun"
	"quickdock/services"
)

// MaskedValue 是 secret 变量回给前端时的占位。
//
// 为什么用占位而不是空串：空串既表示「没值」也表示「不想给你看」，
// 用户点开编辑框看到空值会以为变量丢了，一保存就把真实值清空了。
const MaskedValue = "••••••••"

// ErrCredRef 标记「变量里的密码库引用解析失败」。
//
// 单独一个哨兵错误是为了让调用方区分严重程度：普通变量组装问题可以记一行
// 日志继续跑（现有行为），但引用解析失败必须中止——否则脚本会拿着字面量
// `{{cred:openai}}` 去发请求，接口返回 401 却看不出是配置问题。
var ErrCredRef = errors.New("密码库引用解析失败")

// credRefRe 匹配 {{cred:条目名}}，允许嵌在值中间（如 `Bearer {{cred:openai}}`）。
var credRefRe = regexp.MustCompile(`\{\{cred:([^}]+)\}\}`)

// resolveEnvValue 把变量值里的密码库引用替换成明文，并返回本次用到的敏感值。
//
// 只有值里出现 {{cred: 才走密码库；普通变量原样返回，零开销。
// 敏感值列表交给调用方做输出脱敏——用户的脚本很可能 `echo $OPENAI_KEY`
// 或把 key 打进报错栈，日志里不该出现明文。
func (s *ScriptService) resolveEnvValue(e db.ScriptEnv) (string, []string, error) {
	v := e.Value
	if !strings.Contains(v, "{{cred:") {
		return v, nil, nil
	}
	var secrets []string
	var firstErr error
	out := credRefRe.ReplaceAllStringFunc(v, func(m string) string {
		name := strings.TrimSpace(credRefRe.FindStringSubmatch(m)[1])
		id, err := credentials.FindByName(name)
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			return m // 占位，反正会因 firstErr 整条失败
		}
		sec, err := credentials.Fetch(id)
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			return m
		}
		if sec.Secret != "" {
			secrets = append(secrets, sec.Secret)
		}
		return sec.Secret
	})
	if firstErr != nil {
		return "", nil, fmt.Errorf("%w（变量 %s）：%v", ErrCredRef, e.Key, firstErr)
	}
	return out, secrets, nil
}

// isCredRef 判断值是不是密码库引用。
//
// 引用值本身不含密钥，所以列表里**不掩码**：让用户一眼看出「这条是引用」
// 比统一打码更有信息量——打码后用户根本分不清「忘了填」和「引用了一条」。
func isCredRef(v string) bool {
	return strings.Contains(v, "{{cred:")
}

// redactValues 把已知敏感值从一段文本里抹掉。
//
// 按**值精确匹配**而不是正则猜形态：密钥可能是任意字符串，正则只能覆盖
// sk- 开头的常见格式，自定义 Cookie / 内网 token 一律漏掉。
// 长度 <4 的值跳过——把 "1" 或 "true" 当敏感值替换会把正常输出打成筛子。
func redactValues(text string, secrets []string) string {
	if text == "" || len(secrets) == 0 {
		return text
	}
	for _, v := range secrets {
		if len(v) < 4 {
			continue
		}
		text = strings.ReplaceAll(text, v, "***")
	}
	return text
}

// locateRuntime 返回 QuickDock 托管运行时的 bin 目录，供解释器解析与 PATH 前置。
//
// 顺序统一是「托管运行时优先，找不到再退系统 PATH」（见 scriptrun.Resolve）：
// 用户在「环境管理」里装了就用那份，没装则用系统里已有的、PATH 里能找到的。
func (s *ScriptService) locateRuntime(lang string) string {
	if s.App.Env == nil {
		return ""
	}
	switch lang {
	case scriptrun.LangPython:
		return s.App.Env.BinDirFor(env.RuntimePython, "")
	case scriptrun.LangJavaScript:
		return s.App.Env.BinDirFor(env.RuntimeNode, "")
	case scriptrun.LangGo:
		return s.App.Env.BinDirFor(env.RuntimeGo, "")
	case scriptrun.LangPHP:
		return s.App.Env.BinDirFor(env.RuntimePHP, "")
	}
	return ""
}

// composerBinDir 返回托管 Composer 的目录（里面是 composer.phar，不是可执行文件）。
func (s *ScriptService) composerBinDir() string {
	if s.App.Env == nil {
		return ""
	}
	return s.App.Env.BinDirFor(env.RuntimeComposer, "")
}

// buildEnv 组装子进程环境：系统环境 → 全局变量 → 脚本变量 → 内置变量。
//
// 是「合并」不是「替换」：cmd.Env 一旦赋值就完全取代继承环境，直接给三五个
// 变量会让脚本连 PATH 都没有，`subprocess.run(["curl"])` 当场失败。
//
// 第二个返回值是本次解析出的敏感值（密码库引用），调用方必须拿它做输出脱敏：
// 这些值只在内存与子进程环境里存在，不应出现在运行日志里。
func (s *ScriptService) buildEnv(sc *db.Script, runID string) ([]string, []string, error) {
	merged := make(map[string]string, 64)
	order := make([]string, 0, 64)
	set := func(k, v string) {
		if _, ok := merged[k]; !ok {
			order = append(order, k)
		}
		merged[k] = v
	}

	for _, kv := range os.Environ() {
		if i := strings.IndexByte(kv, '='); i > 0 {
			set(kv[:i], kv[i+1:])
		}
	}

	list, err := s.App.DB.ListScriptEnvs(sc.ID)
	if err != nil {
		return nil, nil, err
	}
	var secrets []string
	for _, e := range list {
		v, secs, rerr := s.resolveEnvValue(e)
		if rerr != nil {
			return nil, nil, rerr
		}
		set(e.Key, v)
		secrets = append(secrets, secs...)
	}

	// 内置变量最后写，且脚本级同名变量不许覆盖：用户若配了一个 QD_SCRIPT_DIR，
	// 脚本里 os.chdir(QD_SCRIPT_DIR) 就会跑到别的目录去，而这种错查起来极慢。
	dir := s.dir(sc.ID)
	set("QD_SCRIPT_ID", sc.ID)
	set("QD_SCRIPT_NAME", sc.Name)
	set("QD_SCRIPT_LANG", sc.Lang)
	set("QD_SCRIPT_DIR", dir)
	set("QD_RUN_ID", runID)
	set("QD_DATA_DIR", platform.DefaultDataDir())

	// PATH 前置运行时 bin 目录：脚本里直接调 `pip` / `node` / `npx` 才找得到，
	// 否则用户还得自己写全路径。
	if bin := s.locateRuntime(sc.Lang); bin != "" {
		setPath(merged, &order, bin)
	}

	out := make([]string, 0, len(order))
	for _, k := range order {
		out = append(out, k+"="+merged[k])
	}
	return out, secrets, nil
}

// setPath 把 dir 前置到 PATH。
//
// Windows 上 os.Environ() 给的键名通常是 Path 而不是 PATH，直接 set("PATH")
// 会造出两条键；Go 的 exec 在 Windows 会按大小写不敏感去重、保留最后一条，
// 所以必须先把已有的那条改名到最后，而不是新增一条同义键。
func setPath(merged map[string]string, order *[]string, dir string) {
	key := "PATH"
	for k := range merged {
		if strings.EqualFold(k, "PATH") {
			key = k
			break
		}
	}
	old := merged[key]
	if old == "" {
		merged[key] = dir
	} else {
		merged[key] = dir + string(os.PathListSeparator) + old
	}
	if _, ok := merged[key]; ok {
		// 移到末尾：写入顺序就是最终顺序，重复键时后者生效。
		moved := make([]string, 0, len(*order)+1)
		for _, k := range *order {
			if k != key {
				moved = append(moved, k)
			}
		}
		*order = append(moved, key)
	}
}

// ---------- 变量 CRUD ----------

// EnvInput 变量保存入参。
type EnvInput struct {
	ID       string `json:"id"`
	ScriptID string `json:"scriptId"`
	Key      string `json:"key"`
	Value    string `json:"value"`
	Secret   bool   `json:"secret"`
	Remark   string `json:"remark"`
	Sort     int    `json:"sort"`
}

// ListScriptEnvs 列表（secret 值脱敏）。
func (s *ScriptService) ListScriptEnvs(scriptID string) *services.ApiResult {
	list, err := s.App.DB.ListScriptEnvs(scriptID)
	if err != nil {
		return services.Fail(err)
	}
	out := make([]db.ScriptEnv, len(list))
	copy(out, list)
	for i := range out {
		// 引用值不掩码：{{cred:openai}} 不含密钥，展示出来才能看出「这条在引用密码库」。
		if out[i].Secret && !isCredRef(out[i].Value) {
			out[i].Value = MaskedValue
		}
	}
	return services.Ok(out)
}

// SaveScriptEnv 新建/更新变量。
func (s *ScriptService) SaveScriptEnv(in EnvInput) *services.ApiResult {
	if in.ScriptID != "" {
		if _, err := s.App.DB.GetScript(in.ScriptID); err != nil {
			return services.Fail(err)
		}
	}
	// 未修改的 secret 值：前端拿到的是掩码，原样提交回来时必须保留旧值，
	// 否则「点开变量什么都没改、保存一下」就把 Cookie 清了。
	if in.Secret && in.Value == MaskedValue {
		if in.ID != "" {
			if old, err := s.App.DB.GetScriptEnv(in.ID); err == nil {
				in.Value = old.Value
			}
		} else if old, err := s.App.DB.ListScriptEnvs(in.ScriptID); err == nil {
			for _, e := range old {
				if e.Key == in.Key && e.ScriptID == in.ScriptID {
					in.Value = e.Value
					break
				}
			}
		}
	}
	row, err := s.App.DB.UpsertScriptEnv(&db.ScriptEnv{
		ID: in.ID, ScriptID: in.ScriptID, Key: in.Key, Value: in.Value,
		Secret: in.Secret, Remark: in.Remark, Sort: in.Sort,
	})
	if err != nil {
		return services.Fail(err)
	}
	if row.Secret && !isCredRef(row.Value) {
		row.Value = MaskedValue
	}
	s.emit(EventChanged, map[string]any{"scriptId": in.ScriptID, "reason": "env"})
	return services.Ok(row)
}

// RevealScriptEnv 显示一条变量的明文（眼睛按钮）。
//
// 单独一个接口而不是让列表直接给明文：列表会被截图、会被投屏、会进日志。
func (s *ScriptService) RevealScriptEnv(id string) *services.ApiResult {
	e, err := s.App.DB.GetScriptEnv(id)
	if err != nil {
		return services.Fail(err)
	}
	return services.Ok(map[string]any{"id": e.ID, "value": e.Value})
}

// DeleteScriptEnv 删除变量。
func (s *ScriptService) DeleteScriptEnv(id string) *services.ApiResult {
	e, err := s.App.DB.GetScriptEnv(id)
	if err != nil {
		return services.Fail(err)
	}
	if err := s.App.DB.DeleteScriptEnv(id); err != nil {
		return services.Fail(err)
	}
	s.emit(EventChanged, map[string]any{"scriptId": e.ScriptID, "reason": "env"})
	return services.Ok(nil)
}
