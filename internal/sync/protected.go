package sync

import "context"

// ProtectedBackend 给任意同步后端套一层「gzip + AES-256-GCM」透明加密。
//
// 放在后端抽象层而不是 services/sync.go：上传/下载之外的 List/Delete/Test
// 由嵌入的 Backend 原样处理，业务门面调用签名一个字都不用改。
// 下载时按内容魔数识别：旧版明文 .json 备份仍可正常恢复，新备份走解密。
type ProtectedBackend struct {
	Backend
	secret string
}

// NewProtectedBackend 用给定口令包装后端；secret 通常来自 WebDAV 凭据。
func NewProtectedBackend(base Backend, secret string) *ProtectedBackend {
	return &ProtectedBackend{Backend: base, secret: secret}
}

func (p *ProtectedBackend) Upload(ctx context.Context, data []byte) (string, error) {
	enc, err := EncryptBackup(data, p.secret)
	if err != nil {
		return "", err
	}
	return p.Backend.Upload(ctx, enc)
}

func (p *ProtectedBackend) Download(ctx context.Context, name string) ([]byte, error) {
	data, err := p.Backend.Download(ctx, name)
	if err != nil {
		return nil, err
	}
	if !IsEncryptedBackup(data) {
		return data, nil // 兼容历史明文备份
	}
	return DecryptBackup(data, p.secret)
}
