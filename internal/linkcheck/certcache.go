package linkcheck

import (
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"strings"
	"sync"
	"time"
)

// 书签检查的证书验证缓存。
//
// 为什么需要：Go 的 crypto/x509 没有跨连接的验证缓存，每次 TLS 握手都要对
// 证书链重新验签。实测一轮书签检查（556 个站点）的堆分配里，证书链验签
// 占了大头：ecdsa.verifyFIPS 267 万个对象 + bigmod.NewNat 158 万个对象，
// 其中 93% 来自 x509 链验签（只有 7% 是每次握手必做的 CertificateVerify）。
// 同一站点同一张叶子证书在有效期内重复验证结论不变（Go 本身也不查吊销），
// 因此按「主机名 + 叶子证书」缓存验证结论：第二轮起命中缓存，只核对有效期；
// 证书一换、过期或主机名不对就回落到完整 x509 校验。
//
// 注意这不是等价于「关掉校验」：tls.Config 里 InsecureSkipVerify 只是把
// 标准库的校验挪到这里手动做，首次仍需走完整的 x509.Certificate.Verify。

const certCacheMax = 2048

type certCacheKey struct {
	host string
	leaf [sha256.Size]byte
}

type certCacheEntry struct {
	validFrom  time.Time
	validUntil time.Time
}

type certVerifier struct {
	mu      sync.Mutex
	entries map[certCacheKey]certCacheEntry
	roots   *x509.CertPool // nil 时用系统根证书；测试可注入
	now     func() time.Time
}

var bookmarkVerifier = &certVerifier{
	entries: make(map[certCacheKey]certCacheEntry),
	now:     time.Now,
}

func (v *certVerifier) currentTime() time.Time {
	if v.now != nil {
		return v.now()
	}
	return time.Now()
}

// verify 作为 tls.Config.VerifyConnection 使用。
func (v *certVerifier) verify(cs tls.ConnectionState) error {
	serverName := cs.ServerName
	certs := cs.PeerCertificates
	if serverName == "" || len(certs) == 0 {
		return errors.New("linkcheck: 握手缺少主机名或证书")
	}
	host := strings.ToLower(serverName)
	leaf := certs[0]
	now := v.currentTime()
	key := certCacheKey{host: host, leaf: sha256.Sum256(leaf.Raw)}

	v.mu.Lock()
	entry, ok := v.entries[key]
	if ok && !now.Before(entry.validFrom) && !now.After(entry.validUntil) {
		v.mu.Unlock()
		return nil
	}
	v.mu.Unlock()

	inter := x509.NewCertPool()
	for _, c := range certs[1:] {
		inter.AddCert(c)
	}
	chains, err := leaf.Verify(x509.VerifyOptions{
		Roots:         v.roots,
		Intermediates: inter,
		CurrentTime:   now,
		DNSName:       serverName,
		KeyUsages:     []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	})
	if err != nil {
		return err
	}

	// 多张链时取「所有链同时有效的交集」：窗口宁窄勿宽，过界就回完整校验。
	var validFrom, validUntil time.Time
	for i, chain := range chains {
		if len(chain) == 0 {
			continue
		}
		from, until := chain[0].NotBefore, chain[0].NotAfter
		for _, c := range chain[1:] {
			if c.NotBefore.After(from) {
				from = c.NotBefore
			}
			if c.NotAfter.Before(until) {
				until = c.NotAfter
			}
		}
		if i == 0 {
			validFrom, validUntil = from, until
			continue
		}
		if from.After(validFrom) {
			validFrom = from
		}
		if until.Before(validUntil) {
			validUntil = until
		}
	}

	v.mu.Lock()
	if len(v.entries) >= certCacheMax {
		v.entries = make(map[certCacheKey]certCacheEntry)
	}
	v.entries[key] = certCacheEntry{validFrom: validFrom, validUntil: validUntil}
	v.mu.Unlock()
	return nil
}
