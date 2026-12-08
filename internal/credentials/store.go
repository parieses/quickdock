package credentials

import (
	"fmt"
	"strings"

	"quickdock/internal/db"
	"quickdock/internal/logger"
)

// database 取已绑定的库引用（可能为 nil：DB 尚未打开）。
func database() *db.Database {
	mu.Lock()
	defer mu.Unlock()
	return conn
}

// List 返回全部条目（元信息，不含明文）。
func List() ([]db.Credential, error) {
	d := database()
	if d == nil {
		return nil, ErrLocked
	}
	return d.ListCredentials()
}

// Get 取单条元信息。
func Get(id string) (*db.Credential, error) {
	d := database()
	if d == nil {
		return nil, ErrLocked
	}
	return d.GetCredential(id)
}

// Save 新建或更新条目。
//
// 入参 Secret 是**明文**（来自前端表单 / 扩展 / 内部「顺手保存」），
// 本函数负责加密后交给 db 层；其余字段原样透传。
// Secret 留空表示保持原值（与 ssh_hosts 一致的约定），清除请置 ClearSecret。
func Save(in db.Credential) (*db.Credential, error) {
	d := database()
	if d == nil {
		return nil, ErrLocked
	}

	if in.Secret != "" {
		key, err := ensureDEK()
		if err != nil {
			return nil, err
		}
		enc, err := seal(key, in.Secret)
		if err != nil {
			return nil, err
		}
		in.Secret = enc
	}
	return d.SaveCredential(in)
}

// Secret 一次「取用」的结果：账号与明文密码。
type Secret struct {
	ID       string
	Username string
	Secret   string
}

// decrypt 解出单条明文，不记使用、不打审计日志。
//
// 导出备份走这里而不是 Reveal：搬家不是「使用」，不该把每条 use_count
// 刷一遍，也不该在审计日志里留下 N 条假的「查看密码」记录。
func decrypt(id string) (*Secret, error) {
	d := database()
	if d == nil {
		return nil, ErrLocked
	}
	meta, err := d.GetCredential(id)
	if err != nil {
		return nil, err
	}
	out := &Secret{ID: meta.ID, Username: meta.Username}
	if !meta.HasSecret {
		return out, nil // 只存了账号，没有密码：返回空串而不是报错
	}

	cipherText, err := d.GetCredentialSecret(id)
	if err != nil {
		return nil, err
	}
	key, err := ensureDEK()
	if err != nil {
		return nil, err
	}
	plain, err := open(key, cipherText)
	if err != nil {
		return nil, fmt.Errorf("解开「%s」的密码失败: %w", meta.Name, err)
	}
	out.Secret = plain
	return out, nil
}

// Reveal 用户「取用」一条密码的入口：前端显示/复制、HTTP /vault/reveal、
// 内部弹层填充表单都走这里，审计日志与使用统计收敛在这一处。
func Reveal(id string) (*Secret, error) {
	out, err := decrypt(id)
	if err != nil {
		return nil, err
	}
	logger.I("[credentials] reveal id=%s", out.ID)

	// 使用统计失败不影响取用（见 db.TouchCredential 的注释）。
	if d := database(); d != nil {
		if err := d.TouchCredential(id); err != nil {
			logger.W("[credentials] 记录使用次数失败: %v", err)
		}
	}
	return out, nil
}

// Fetch 供内部复用（脚本变量的 {{cred:名称}} 引用）取用明文。
//
// 与 Reveal 的区别只有一处：不写 reveal 审计日志。脚本可能每天跑几十次，
// 每条都记一行「用户查看了密码」既吵又假——用户并没有在看，是脚本在用。
// 使用次数照记（TouchCredential），因为「被谁用过」本身就是有效信息。
func Fetch(id string) (*Secret, error) {
	out, err := decrypt(id)
	if err != nil {
		return nil, err
	}
	if d := database(); d != nil {
		if err := d.TouchCredential(id); err != nil {
			logger.W("[credentials] 记录使用次数失败: %v", err)
		}
	}
	return out, nil
}

// FindByName 按名字（或精确 id）定位唯一一条条目，返回它的 id。
//
// 存在的原因：脚本变量要写成 {{cred:openai}} 这种人类可读的引用，而库里
// 只有 id。名字在 credentials 表里**没有唯一约束**（同一个站点的两个账号是
// 合法场景），所以这里必须显式处理「重名」：报错并让用户改用条目 id，
// 而不是随便挑一条——挑错了就是把 A 账号的密码发给 B 服务。
func FindByName(name string) (string, error) {
	d := database()
	if d == nil {
		return "", ErrLocked
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return "", fmt.Errorf("密码库引用缺少条目名")
	}
	list, err := d.ListCredentials()
	if err != nil {
		return "", err
	}
	var hits []db.Credential
	for _, c := range list {
		// id 精确命中优先于名字：名字允许大小写差异，id 不允许，
		// 两个条件写在一起时会先走到 id 分支（id 是 32 位 hex，不会和名字撞）。
		if c.ID == name || strings.EqualFold(strings.TrimSpace(c.Name), name) {
			hits = append(hits, c)
		}
	}
	switch len(hits) {
	case 0:
		return "", fmt.Errorf("密码库里没有名为「%s」的条目", name)
	case 1:
		return hits[0].ID, nil
	default:
		ids := make([]string, 0, len(hits))
		for _, h := range hits {
			ids = append(ids, h.ID)
		}
		return "", fmt.Errorf("密码库里有 %d 条同名条目「%s」，请改用条目 id 之一：%s",
			len(hits), name, strings.Join(ids, " / "))
	}
}

// Delete 删除条目。
func Delete(id string) error {
	d := database()
	if d == nil {
		return ErrLocked
	}
	return d.DeleteCredential(id)
}

// Touch 只记一次使用（扩展比对到「密码一致」时调用，不需要明文）。
func Touch(id string) error {
	d := database()
	if d == nil {
		return ErrLocked
	}
	return d.TouchCredential(id)
}

// Count 返回条目总数。
func Count() (int, error) {
	d := database()
	if d == nil {
		return 0, ErrLocked
	}
	return d.CountCredentials()
}
