package sync

import (
	"bytes"
	"compress/gzip"
	"crypto/aes"
	"crypto/cipher"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
)

// 远端备份的加密封装：QDENC1 + salt(16) + nonce(12) + AES-256-GCM(gzip(json))。
//
// 为什么加密：WebDAV 上存的是全量快照（笔记、待办、剪贴板、知识库切片等），
// 以往直接上传明文 JSON，服务器管理员或链路中间人可直接读到个人数据。
// 密钥由 WebDAV 账号+密码经 PBKDF2 派生，不额外要求用户记第二个口令；
// 代价是改 WebDAV 密码后旧备份将无法解开（在同步设置页提示）。
const (
	backupMagic         = "QDENC1"
	backupSaltLen       = 16
	backupKeyIterations = 200000
	backupKeyLen        = 32
	backupMaxPlain      = 200 << 20 // 与 webdav 的下载上限对齐，防解压炸弹
)

// backupSecret 由 WebDAV 凭据派生加密口令。
func backupSecret(username, password string) string {
	return username + "\x00" + password
}

// EncryptBackup 压缩并加密备份内容；输出以 backupMagic 开头，便于识别与兼容判断。
func EncryptBackup(plaintext []byte, secret string) ([]byte, error) {
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	if _, err := gz.Write(plaintext); err != nil {
		return nil, err
	}
	if err := gz.Close(); err != nil {
		return nil, err
	}

	salt := make([]byte, backupSaltLen)
	if _, err := io.ReadFull(rand.Reader, salt); err != nil {
		return nil, err
	}
	key, err := pbkdf2.Key(sha256.New, secret, salt, backupKeyIterations, backupKeyLen)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return nil, err
	}

	out := make([]byte, 0, len(backupMagic)+len(salt)+len(nonce)+buf.Len()+gcm.Overhead())
	out = append(out, backupMagic...)
	out = append(out, salt...)
	out = append(out, nonce...)
	out = gcm.Seal(out, nonce, buf.Bytes(), nil)
	return out, nil
}

// DecryptBackup 解密并解压由 EncryptBackup 生成的内容。
func DecryptBackup(data []byte, secret string) ([]byte, error) {
	prefixLen := len(backupMagic) + backupSaltLen + 12
	if len(data) < prefixLen || string(data[:len(backupMagic)]) != backupMagic {
		return nil, errors.New("不是加密备份文件")
	}
	salt := data[len(backupMagic) : len(backupMagic)+backupSaltLen]
	nonce := data[len(backupMagic)+backupSaltLen : prefixLen]
	key, err := pbkdf2.Key(sha256.New, secret, salt, backupKeyIterations, backupKeyLen)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	compressed, err := gcm.Open(nil, nonce, data[prefixLen:], nil)
	if err != nil {
		return nil, fmt.Errorf("解密失败（WebDAV 账号/密码可能与备份时不同）: %w", err)
	}
	gz, err := gzip.NewReader(bytes.NewReader(compressed))
	if err != nil {
		return nil, err
	}
	defer gz.Close()
	return io.ReadAll(io.LimitReader(gz, backupMaxPlain))
}

// IsEncryptedBackup 判断内容是否为新格式加密备份。
func IsEncryptedBackup(data []byte) bool {
	return bytes.HasPrefix(data, []byte(backupMagic))
}
