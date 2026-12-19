package linkcheck

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

type testCert struct {
	leaf    *x509.Certificate
	leafKey *ecdsa.PrivateKey
	roots   *x509.CertPool
}

func issueTestCert(t *testing.T, notBefore, notAfter time.Time, dnsName string, ip net.IP) testCert {
	t.Helper()
	rootKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	rootTmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "QuickDock Test Root"},
		NotBefore:             notBefore.Add(-time.Hour),
		NotAfter:              notAfter.Add(time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign,
	}
	rootDER, err := x509.CreateCertificate(rand.Reader, rootTmpl, rootTmpl, &rootKey.PublicKey, rootKey)
	if err != nil {
		t.Fatal(err)
	}
	rootCert, err := x509.ParseCertificate(rootDER)
	if err != nil {
		t.Fatal(err)
	}

	leafKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	leafTmpl := &x509.Certificate{
		SerialNumber: big.NewInt(2),
		Subject:      pkix.Name{CommonName: dnsName},
		NotBefore:    notBefore,
		NotAfter:     notAfter,
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	if dnsName != "" {
		leafTmpl.DNSNames = []string{dnsName}
	}
	if ip != nil {
		leafTmpl.IPAddresses = []net.IP{ip}
	}
	leafDER, err := x509.CreateCertificate(rand.Reader, leafTmpl, rootCert, &leafKey.PublicKey, rootKey)
	if err != nil {
		t.Fatal(err)
	}
	leaf, err := x509.ParseCertificate(leafDER)
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	roots.AddCert(rootCert)
	return testCert{leaf: leaf, leafKey: leafKey, roots: roots}
}

func TestCertVerifierCachesVerifiedLeaf(t *testing.T) {
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	tc := issueTestCert(t, now.Add(-time.Hour), now.Add(24*time.Hour), "example.test", nil)
	v := &certVerifier{
		entries: make(map[certCacheKey]certCacheEntry),
		roots:   tc.roots,
		now:     func() time.Time { return now },
	}
	cs := tls.ConnectionState{ServerName: "example.test", PeerCertificates: []*x509.Certificate{tc.leaf}}

	if err := v.verify(cs); err != nil {
		t.Fatalf("首次验证应通过: %v", err)
	}

	// 清空根池：第二次要是真走了完整校验会报 unknown authority；
	// 能通过就证明命中了缓存
	v.roots = x509.NewCertPool()
	if err := v.verify(cs); err != nil {
		t.Fatalf("第二次应命中缓存: %v", err)
	}

	// 同主机换了另一张叶子证书（未缓存）：必须回到完整校验并按预期失败
	other := issueTestCert(t, now.Add(-time.Hour), now.Add(24*time.Hour), "example.test", nil)
	csOther := tls.ConnectionState{ServerName: "example.test", PeerCertificates: []*x509.Certificate{other.leaf}}
	if err := v.verify(csOther); err == nil {
		t.Fatal("新叶子证书不应命中旧缓存")
	}
}

func TestCertVerifierRejectsMismatchAndExpiry(t *testing.T) {
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	tc := issueTestCert(t, now.Add(-time.Hour), now.Add(24*time.Hour), "example.test", nil)
	v := &certVerifier{
		entries: make(map[certCacheKey]certCacheEntry),
		roots:   tc.roots,
		now:     func() time.Time { return now },
	}

	// 主机名对不上必须拒绝
	mismatch := tls.ConnectionState{ServerName: "other.test", PeerCertificates: []*x509.Certificate{tc.leaf}}
	if err := v.verify(mismatch); err == nil {
		t.Fatal("主机名不匹配不应通过")
	}

	// 没有证书的握手（例如被中间人伪造的空证书链）必须拒绝
	if err := v.verify(tls.ConnectionState{ServerName: "example.test"}); err == nil {
		t.Fatal("缺少证书不应通过")
	}

	ok := tls.ConnectionState{ServerName: "example.test", PeerCertificates: []*x509.Certificate{tc.leaf}}
	if err := v.verify(ok); err != nil {
		t.Fatalf("合法证书应通过: %v", err)
	}

	// 时间走过有效期：缓存窗口失效，回到完整校验并因过期被拒
	now = now.Add(48 * time.Hour)
	if err := v.verify(ok); err == nil {
		t.Fatal("证书过期后不应通过缓存放行")
	}
}

// 走一遍真实 TLS 握手确认 transport 接线正确（InsecureSkipVerify + VerifyConnection 组合可用）。
func TestCheckTransportUsesCertCache(t *testing.T) {
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	tc := issueTestCert(t, now.Add(-time.Hour), now.Add(24*time.Hour), "example.test", nil)
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: tc.leaf.Raw})
	keyDER, err := x509.MarshalECPrivateKey(tc.leafKey)
	if err != nil {
		t.Fatal(err)
	}
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
	pair, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		t.Fatal(err)
	}
	srv.TLS = &tls.Config{Certificates: []tls.Certificate{pair}}
	srv.StartTLS()
	defer srv.Close()

	oldRoots, oldNow := bookmarkVerifier.roots, bookmarkVerifier.now
	bookmarkVerifier.roots = tc.roots
	bookmarkVerifier.now = func() time.Time { return now }
	defer func() {
		bookmarkVerifier.roots = oldRoots
		bookmarkVerifier.now = oldNow
	}()

	tr := newCheckTransport()
	tr.Proxy = nil
	// example.test 不解析：直接把所有拨号重定向到本地测试服务器
	tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, srv.Listener.Addr().String())
	}
	client := &http.Client{Transport: tr}
	for i := 0; i < 2; i++ {
		resp, err := client.Get("https://example.test/")
		if err != nil {
			t.Fatalf("第 %d 次 HTTPS 请求失败: %v", i+1, err)
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		tr.CloseIdleConnections() // 逼第二次重新握手，验证缓存路径
	}
}
