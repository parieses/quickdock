package credentials

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"

	"quickdock/internal/db"
)

// 加解密往返：随机 nonce 必须让同一明文的两次密文不同，
// 错误密钥与篡改后的密文都必须解不开。
func TestSealOpenRoundTrip(t *testing.T) {
	key := bytes.Repeat([]byte{7}, dekLen)
	plain := "p@ss:中文"
	c1, err := seal(key, plain)
	if err != nil {
		t.Fatal(err)
	}
	c2, err := seal(key, plain)
	if err != nil {
		t.Fatal(err)
	}
	if c1 == c2 {
		t.Fatal("GCM nonce 复用：同样明文产生了相同密文")
	}
	got, err := open(key, c1)
	if err != nil || got != plain {
		t.Fatalf("往返失败: got=%q err=%v", got, err)
	}
	if _, err := open(bytes.Repeat([]byte{8}, dekLen), c1); err == nil {
		t.Fatal("错误密钥不应解开")
	}
	tampered := c1[:len(c1)-2] + "AA"
	if _, err := open(key, tampered); err == nil {
		t.Fatal("篡改后的密文不应解开")
	}
}

func TestOpenRejectsBadFormat(t *testing.T) {
	key := bytes.Repeat([]byte{7}, dekLen)
	for _, bad := range []string{"", "v2:YWJj", "v1:!!!", "v1:YWJj"} {
		if _, err := open(key, bad); err == nil {
			t.Fatalf("密文 %q 应判为格式错误", bad)
		}
	}
}

func TestSaveRevealAndWipe(t *testing.T) {
	d, err := db.Open(filepath.Join(t.TempDir(), "cred.db"))
	if err != nil {
		t.Fatal(err)
	}
	Init(d)
	t.Cleanup(func() {
		Wipe()
		Init(nil)
		_ = d.Close()
	})

	saved, err := Save(db.Credential{Name: "样例", Secret: "s3cret"})
	if err != nil {
		t.Fatal(err)
	}
	got, err := Reveal(saved.ID)
	if err != nil || got.Secret != "s3cret" {
		t.Fatalf("Reveal 失败: %+v %v", got, err)
	}
	raw, err := d.GetCredentialSecret(saved.ID)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(raw, "s3cret") {
		t.Fatal("明文不应落库")
	}
	if !KeyReadable() {
		t.Fatal("磁盘密钥应可读")
	}
	if !Wipe() {
		t.Fatal("已加载 DEK 时 Wipe 应返回 true")
	}
	if Loaded() {
		t.Fatal("Wipe 后内存中的 DEK 应清零")
	}
	// Wipe 只清内存，磁盘密钥仍由 DPAPI 包裹着，所以 KeyReadable 仍为 true；
	// 下次 Reveal 会按需重新解出 DEK，不需要用户再输一次密码。
	if !KeyReadable() {
		t.Fatal("Wipe 不应改变磁盘密钥的可读性")
	}
	if Wipe() {
		t.Fatal("重复 Wipe 应返回 false")
	}
	again, err := Reveal(saved.ID)
	if err != nil || again.Secret != "s3cret" {
		t.Fatalf("Wipe 后重新解锁失败: %+v %v", again, err)
	}
}

func TestSaveWithoutSecretDoesNotTouchKey(t *testing.T) {
	d, err := db.Open(filepath.Join(t.TempDir(), "meta.db"))
	if err != nil {
		t.Fatal(err)
	}
	Init(d)
	t.Cleanup(func() {
		Wipe()
		Init(nil)
		_ = d.Close()
	})
	if _, err := Save(db.Credential{Name: "仅账号", Username: "u"}); err != nil {
		t.Fatal(err)
	}
	if Loaded() {
		t.Fatal("只存账号不应触发 DEK 加载")
	}
}
