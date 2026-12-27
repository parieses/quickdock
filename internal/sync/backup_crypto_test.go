package sync

import (
	"bytes"
	"context"
	"strings"
	"testing"
)

type memBackend struct {
	files map[string][]byte
}

func (m *memBackend) Type() string                             { return "mem" }
func (m *memBackend) Test(context.Context) error               { return nil }
func (m *memBackend) List(context.Context) ([]FileInfo, error) { return nil, nil }
func (m *memBackend) Delete(_ context.Context, name string) error {
	delete(m.files, name)
	return nil
}
func (m *memBackend) Upload(_ context.Context, data []byte) (string, error) {
	name := "quickdock-backup-test.json"
	if IsEncryptedBackup(data) {
		name = "quickdock-backup-test.qdbak"
	}
	m.files[name] = append([]byte(nil), data...)
	return name, nil
}
func (m *memBackend) Download(_ context.Context, name string) ([]byte, error) {
	return append([]byte(nil), m.files[name]...), nil
}

func TestBackupCryptoRoundTrip(t *testing.T) {
	plain := []byte(`{"notes":[{"name":"私密笔记","content":"中文内容 😀"}]}`)
	secret := backupSecret("alice", "s3cr3t")
	enc, err := EncryptBackup(plain, secret)
	if err != nil {
		t.Fatal(err)
	}
	if !IsEncryptedBackup(enc) {
		t.Fatal("密文应带 QDENC1 魔数")
	}
	if bytes.Contains(enc, []byte("私密笔记")) || bytes.Contains(enc, []byte("中文内容")) {
		t.Fatal("密文不应泄漏明文片段")
	}
	got, err := DecryptBackup(enc, secret)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, plain) {
		t.Fatalf("解密结果不一致: %s", got)
	}
	if _, err := DecryptBackup(enc, backupSecret("alice", "wrong")); err == nil {
		t.Fatal("口令错误应解密失败")
	}
	if _, err := DecryptBackup([]byte("not encrypted"), secret); err == nil {
		t.Fatal("非加密数据应报错")
	}
}

func TestProtectedBackendCompatibility(t *testing.T) {
	mem := &memBackend{files: map[string][]byte{
		"quickdock-backup-legacy.json": []byte(`{"legacy":true}`),
	}}
	p := NewProtectedBackend(mem, backupSecret("alice", "s3cr3t"))
	ctx := context.Background()

	// 旧明文备份仍可恢复。
	got, err := p.Download(ctx, "quickdock-backup-legacy.json")
	if err != nil || string(got) != `{"legacy":true}` {
		t.Fatalf("旧明文备份兼容失败: got=%s err=%v", got, err)
	}

	// 新备份上传后落盘的是密文，后缀为 .qdbak；下载自动还原明文。
	plain := []byte(`{"notes":[{"content":"新备份内容"}]}`)
	name, err := p.Upload(ctx, plain)
	if err != nil || !strings.HasSuffix(name, ".qdbak") {
		t.Fatalf("新备份应上传为 .qdbak: name=%s err=%v", name, err)
	}
	if stored := mem.files[name]; bytes.Contains(stored, []byte("新备份内容")) {
		t.Fatal("后端存储仍是明文")
	}
	got, err = p.Download(ctx, name)
	if err != nil || !bytes.Equal(got, plain) {
		t.Fatalf("新备份恢复失败: got=%s err=%v", got, err)
	}
}
