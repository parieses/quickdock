package speech

import "testing"

func TestGenerateSecMSGecV2(t *testing.T) {
	// 参考向量来自 edge-tts-go drm_test.go，固定 5 分钟窗口。
	if got, want := generateSecMSGecV2(1760000000.0), "6D50DDDB91812C33-DD68EFB01898B0750C9797D51A5FF93471DFDAE6888A1039D532CBDCCE54545D"; got != want {
		t.Fatalf("v2 令牌不匹配: got %s want %s", got, want)
	}
	if got, want := generateSecMSGecV2(1760000123.5), "BAF4076F572BFE4E-2D6FBE5C0E24F56622EB94F37395F2D153C6C0C451DAAE2249A459BB3AFAD62C"; got != want {
		t.Fatalf("v2 令牌窗口内不匹配: got %s want %s", got, want)
	}
}
