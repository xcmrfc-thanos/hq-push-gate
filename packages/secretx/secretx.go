// Package secretx 渠道凭据加密（docs/11 §7.2）：AES-256-GCM，密文格式 v1:<kid>:<base64url(nonce||ct||tag)>。
//
// 主密钥只从环境变量读取（与 ai-query/app/infrastructure/secrets.py 同格式同口径）：
//   - HQ_MASTER_KEYS="k1=<hex64>[,k0=<hex64>...]"：首个为当前加密密钥，其余仅用于解密（轮换并存）
//   - 兼容 HQ_MASTER_KEY=<hex64>，等价 k1=<hex64>
//
// AAD 绑定 kid，防止密文在不同密钥间混淆移植。源码/测试零凭据字面量。
package secretx

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

// Prefix 密文格式版本前缀。
const Prefix = "v1"

const nonceLen = 12

// ErrSecret 密钥未配置 / 密文格式或校验失败 / base_url 不合规。
var ErrSecret = errors.New("secretx: invalid secret")

// NamedKey 具名主密钥。
type NamedKey struct {
	Kid string
	Key []byte
}

// KeyRing 有序主密钥环：首个为当前加密密钥，其余仅用于解密。
type KeyRing struct{ Keys []NamedKey }

// Lookup 按 kid 取钥。
func (r *KeyRing) Lookup(kid string) ([]byte, bool) {
	if r == nil {
		return nil, false
	}
	for _, k := range r.Keys {
		if k.Kid == kid {
			return k.Key, true
		}
	}
	return nil, false
}

// LoadKeys 从进程环境解析主密钥环。
func LoadKeys() (*KeyRing, error) {
	return LoadKeysWithMap(map[string]string{
		"HQ_MASTER_KEYS": os.Getenv("HQ_MASTER_KEYS"),
		"HQ_MASTER_KEY":  os.Getenv("HQ_MASTER_KEY"),
	})
}

// LoadKeysWithMap 同 LoadKeys，键值由调用方提供（测试注入 / 封装环境源）。
func LoadKeysWithMap(env map[string]string) (*KeyRing, error) {
	raw := strings.TrimSpace(env["HQ_MASTER_KEYS"])
	if raw == "" {
		if legacy := strings.TrimSpace(env["HQ_MASTER_KEY"]); legacy != "" {
			raw = "k1=" + legacy
		}
	}
	if raw == "" {
		return nil, fmt.Errorf("%w: HQ_MASTER_KEYS/HQ_MASTER_KEY not configured", ErrSecret)
	}
	ring := &KeyRing{}
	for _, part := range strings.Split(raw, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		kid, hexKey, found := strings.Cut(part, "=")
		if !found {
			kid, hexKey = "k1", part
		}
		kid = strings.TrimSpace(kid)
		key, err := hex.DecodeString(strings.TrimSpace(hexKey))
		if err != nil {
			return nil, fmt.Errorf("%w: master key %s is not hex", ErrSecret, kid)
		}
		if len(key) != 32 {
			return nil, fmt.Errorf("%w: master key %s must be 32-byte hex64", ErrSecret, kid)
		}
		ring.Keys = append(ring.Keys, NamedKey{Kid: kid, Key: key})
	}
	if len(ring.Keys) == 0 {
		return nil, fmt.Errorf("%w: no master key parsed", ErrSecret)
	}
	return ring, nil
}

// Encrypt 用当前密钥（环首）加密，返回 v1:<kid>:<base64url>。
func (r *KeyRing) Encrypt(plaintext string) (string, error) {
	if r == nil || len(r.Keys) == 0 {
		return "", ErrSecret
	}
	k := r.Keys[0]
	gcm, err := newGCM(k.Key)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, nonceLen)
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	ct := gcm.Seal(nil, nonce, []byte(plaintext), []byte(k.Kid))
	b64 := base64.URLEncoding.EncodeToString(append(nonce, ct...))
	return Prefix + ":" + k.Kid + ":" + b64, nil
}

// Decrypt 按 kid 选钥解密；篡改/错钥/未知 kid 一律 ErrSecret。
// 兼容带/不带 `=` 填充的 Base64URL（Go/Python/Java 统一互通，契约 K1）。
func (r *KeyRing) Decrypt(token string) (string, error) {
	parts := strings.SplitN(token, ":", 3)
	if len(parts) != 3 || parts[0] != Prefix {
		return "", ErrSecret
	}
	kid, b64 := parts[1], parts[2]
	key, ok := r.Lookup(kid)
	if !ok {
		return "", ErrSecret
	}
	blob, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(b64, "="))
	if err != nil || len(blob) <= nonceLen {
		return "", ErrSecret
	}
	gcm, err := newGCM(key)
	if err != nil {
		return "", err
	}
	pt, err := gcm.Open(nil, blob[:nonceLen], blob[nonceLen:], []byte(kid))
	if err != nil {
		return "", ErrSecret
	}
	return string(pt), nil
}

// MaskSecret 日志/列表脱敏：abc***last4（docs/11 §7.2）。
func MaskSecret(s string) string {
	if len(s) <= 8 {
		return "***"
	}
	return s[:3] + "***" + s[len(s)-4:]
}

// ValidateBaseURL 结构化 SSRF 防护（写入与读取双侧调用）：仅 http/https；
// 拒绝环回/私有/保留地址与 localhost 变体。只做结构与 IP 字面量校验（不解析 DNS，
// DNS 重绑定层由 SafeDialContext 兜底）。
func ValidateBaseURL(raw string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", fmt.Errorf("%w: base_url must be absolute http/https", ErrSecret)
	}
	if u.User != nil {
		return "", fmt.Errorf("%w: base_url userinfo rejected: %s", ErrSecret, raw)
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	// 任何携带 IPv6 zone-id（如 fe80::1%eth0）的 host 一律拒绝；判定前先剥离 %zone，
	// 既防止 zone 干扰 net.ParseIP，也避免解析器将 zone 地址当作普通主机名放行。
	if strings.IndexByte(host, '%') >= 0 {
		return "", fmt.Errorf("%w: base_url zone-id rejected: %s", ErrSecret, raw)
	}
	if host == "" || host == "localhost" || strings.HasSuffix(host, ".localhost") ||
		strings.HasSuffix(host, ".local") || strings.HasSuffix(host, ".internal") {
		return "", fmt.Errorf("%w: base_url host rejected: %s", ErrSecret, raw)
	}
	if ip := net.ParseIP(host); ip != nil {
		if !IsPublicIP(ip) {
			return "", fmt.Errorf("%w: base_url private/reserved address rejected: %s", ErrSecret, raw)
		}
	} else if isNumericIPVariant(host) {
		return "", fmt.Errorf("%w: base_url numeric/hex/octal host rejected: %s", ErrSecret, raw)
	}
	return strings.TrimRight(u.String(), "/"), nil
}

// isNumericIPVariant 识别 inet_aton 风格数字/十六进制/八进制 IP 变形主机名
// （如 2130706433、0x7f000001、0177.0.0.1、127.1），防止解析器将其还原为内网 IP。
func isNumericIPVariant(host string) bool {
	if host == "" {
		return false
	}
	labels := strings.Split(host, ".")
	for _, label := range labels {
		if label == "" {
			return false
		}
		if strings.HasPrefix(label, "0x") {
			if len(label) <= 2 || !isHexString(label[2:]) {
				return false
			}
			continue
		}
		for i := 0; i < len(label); i++ {
			if label[i] < '0' || label[i] > '9' {
				return false
			}
		}
	}
	return len(labels) > 0
}

func isHexString(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return true
}

// blockedExtraCIDRs 补充 IsPublicIP 拒绝段：CGNAT（含阿里云元数据 100.100.100.200）、
// "本网络"保留段、IETF 协议分配、基准测试网与保留/广播段，
// 以及全部 IPv6 过渡/内嵌 IPv4 地址段（NAT64、6to4、Teredo、IPv4-compatible、SIIT）。
var blockedExtraCIDRs = []*net.IPNet{
	mustCIDR("100.64.0.0/10"),
	mustCIDR("0.0.0.0/8"),
	mustCIDR("192.0.0.0/24"),
	mustCIDR("198.18.0.0/15"),
	mustCIDR("240.0.0.0/4"),
	// IPv6 过渡/内嵌 IPv4 段。
	mustCIDR("64:ff9b::/96"),    // NAT64 well-known prefix
	mustCIDR("64:ff9b:1::/48"),  // NAT64 local-use prefix
	mustCIDR("2002::/16"),       // 6to4
	mustCIDR("2001::/32"),       // Teredo
	mustCIDR("::/96"),           // IPv4-compatible（如 ::127.0.0.1、::169.254.169.254）
	mustCIDR("::ffff:0:0:0/96"), // SIIT IPv4-translatable
}

func mustCIDR(cidr string) *net.IPNet {
	_, network, err := net.ParseCIDR(cidr)
	if err != nil {
		panic("secretx: invalid CIDR " + cidr + ": " + err.Error())
	}
	return network
}

// IsPublicIP 判定目标 IP 是否允许作为出站访问地址：先归一化 IPv4-mapped IPv6，
// 再拒绝环回/私网/链路本地/组播/未指定/CGNAT/保留与基准测试网段。
func IsPublicIP(ip net.IP) bool {
	if ip == nil {
		return false
	}
	if v4 := ip.To4(); v4 != nil {
		ip = v4
	}
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() ||
		ip.IsLinkLocalMulticast() || ip.IsMulticast() || ip.IsUnspecified() {
		return false
	}
	for _, network := range blockedExtraCIDRs {
		if network.Contains(ip) {
			return false
		}
	}
	return true
}

// SafeDialContext 构造带 SSRF 防护与 DNS Rebinding 免疫的 DialContext：
// 先解析全部目标 IP 并逐一校验 IsPublicIP（任一不合规立即 ErrSecret），
// 再仅用已校验的 IP 字面量发起连接，杜绝 TOCTOU 重绑定。
func SafeDialContext(base *net.Dialer) func(ctx context.Context, network, addr string) (net.Conn, error) {
	if base == nil {
		base = &net.Dialer{}
	}
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		if ctx == nil {
			ctx = context.Background()
		}
		host, port, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, fmt.Errorf("%w: invalid dial address %q", ErrSecret, addr)
		}
		addrs, err := net.DefaultResolver.LookupIPAddr(ctx, host)
		if err != nil {
			return nil, fmt.Errorf("%w: resolve %s: %v", ErrSecret, host, err)
		}
		if len(addrs) == 0 {
			return nil, fmt.Errorf("%w: no address resolved for %s", ErrSecret, host)
		}
		for _, ipAddr := range addrs {
			if !IsPublicIP(ipAddr.IP) {
				return nil, fmt.Errorf("%w: non-public dial target %s", ErrSecret, ipAddr.IP.String())
			}
		}
		var lastErr error
		for _, ipAddr := range addrs {
			conn, err := base.DialContext(ctx, network, net.JoinHostPort(ipAddr.IP.String(), port))
			if err == nil {
				return conn, nil
			}
			lastErr = err
		}
		if lastErr == nil {
			lastErr = ErrSecret
		}
		return nil, lastErr
	}
}

// SafeHTTPClient 返回禁用自动重定向且所有出站连接均经 SafeDialContext 校验的 HTTP 客户端。
func SafeHTTPClient(timeout time.Duration) *http.Client {
	dialer := &net.Dialer{
		Timeout:   10 * time.Second,
		KeepAlive: 30 * time.Second,
	}
	transport := &http.Transport{
		DialContext:           SafeDialContext(dialer),
		MaxIdleConns:          100,
		MaxIdleConnsPerHost:   20,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   5 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
	}
	return &http.Client{
		Timeout:   timeout,
		Transport: transport,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

func newGCM(key []byte) (cipher.AEAD, error) {
	blk, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(blk)
}
