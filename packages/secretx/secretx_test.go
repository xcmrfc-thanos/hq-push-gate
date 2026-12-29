package secretx

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"
)

func testRing(t *testing.T, kid string) *KeyRing {
	t.Helper()
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		t.Fatal(err)
	}
	r, err := LoadKeysWithMap(map[string]string{"HQ_MASTER_KEYS": kid + "=" + hex.EncodeToString(raw)})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestEncryptDecryptRoundtrip(t *testing.T) {
	r := testRing(t, "k1")
	token, err := r.Encrypt("sk-test-123456")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(token, "v1:k1:") {
		t.Fatalf("bad prefix: %s", token)
	}
	got, err := r.Decrypt(token)
	if err != nil || got != "sk-test-123456" {
		t.Fatalf("roundtrip: %q %v", got, err)
	}
}

func TestRotationTwoKeys(t *testing.T) {
	raw := make([]byte, 32)
	_, _ = rand.Read(raw)
	old, err := LoadKeysWithMap(map[string]string{"HQ_MASTER_KEYS": "k0=" + hex.EncodeToString(raw)})
	if err != nil {
		t.Fatal(err)
	}
	cur := testRing(t, "k1")
	both := &KeyRing{Keys: append(cur.Keys, old.Keys...)} // k1 当前，k0 仅解密

	oldToken, _ := old.Encrypt("legacy")
	if got, err := both.Decrypt(oldToken); err != nil || got != "legacy" {
		t.Fatalf("old key decrypt: %q %v", got, err)
	}
	newToken, _ := both.Encrypt("fresh")
	if !strings.HasPrefix(newToken, "v1:k1:") {
		t.Fatalf("encrypt must use first key: %s", newToken)
	}
}

func TestTamperRejected(t *testing.T) {
	r := testRing(t, "k1")
	token, _ := r.Encrypt("secret")
	bad := token[:len(token)-4] + "AAAA"
	if _, err := r.Decrypt(bad); err == nil {
		t.Fatal("tampered token must fail")
	}
}

func TestWrongKeyRejected(t *testing.T) {
	token, _ := testRing(t, "k1").Encrypt("s")
	if _, err := testRing(t, "k1").Decrypt(token); err == nil {
		t.Fatal("different key must fail")
	}
}

func TestKidBinding(t *testing.T) {
	r := testRing(t, "k1")
	token, _ := r.Encrypt("s")
	forged := strings.Replace(token, ":k1:", ":k2:", 1)
	both := &KeyRing{Keys: append(r.Keys, testRing(t, "k2").Keys...)}
	if _, err := both.Decrypt(forged); err == nil {
		t.Fatal("kid-forged token must fail (AAD binding)")
	}
}

func TestLoadKeysValidation(t *testing.T) {
	raw := make([]byte, 32)
	_, _ = rand.Read(raw)
	hx := hex.EncodeToString(raw)

	// 严格仅认 HQ_MASTER_KEYS，不再回退单数 HQ_MASTER_KEY。
	if _, err := LoadKeysWithMap(map[string]string{"HQ_MASTER_KEY": hx}); !errors.Is(err, ErrSecret) {
		t.Fatalf("singular HQ_MASTER_KEY must be rejected, got err=%v", err)
	}
	r2, err := LoadKeysWithMap(map[string]string{"HQ_MASTER_KEYS": "k2=" + hx})
	if err != nil || r2.Keys[0].Kid != "k2" {
		t.Fatalf("named env: %v %v", r2, err)
	}
	if _, err := LoadKeysWithMap(map[string]string{}); !errors.Is(err, ErrSecret) {
		t.Fatalf("missing env must fail with ErrSecret, got %v", err)
	}
	if _, err := LoadKeysWithMap(map[string]string{"HQ_MASTER_KEYS": "k1=zz"}); !errors.Is(err, ErrSecret) {
		t.Fatalf("non-hex must fail with ErrSecret, got %v", err)
	}
}

func TestMaskSecret(t *testing.T) {
	if got := MaskSecret("sk-1234567890abcdef"); got != "sk-***cdef" {
		t.Fatalf("mask: %q", got)
	}
	if got := MaskSecret("short"); got != "***" {
		t.Fatalf("mask short: %q", got)
	}
}

func TestValidateBaseURL(t *testing.T) {
	ok := "https://ark.cn-beijing.volces.com/api/coding/v3/"
	got, err := ValidateBaseURL(ok)
	if err != nil || got != "https://ark.cn-beijing.volces.com/api/coding/v3" {
		t.Fatalf("validate: %q %v", got, err)
	}
	if _, err := ValidateBaseURL("https://8.8.8.8/v1"); err != nil {
		t.Fatalf("public ip must pass: %v", err)
	}
	for _, bad := range []string{
		"ftp://x.com", "not-a-url", "",
		"http://localhost:8080/v1", "https://box.local/v1",
		"https://127.0.0.1/v1", "https://10.1.2.3", "https://192.168.1.1", "https://169.254.1.1",
	} {
		if _, err := ValidateBaseURL(bad); err == nil {
			t.Fatalf("%q must be rejected", bad)
		}
	}
}

func TestDecryptUnpaddedBase64(t *testing.T) {
	r := testRing(t, "k1")
	plaintext := "sk-" + strings.Repeat("a", 64) // 67 字节
	token, err := r.Encrypt(plaintext)
	if err != nil {
		t.Fatal(err)
	}
	parts := strings.SplitN(token, ":", 3)
	if len(parts) != 3 || !strings.HasSuffix(parts[2], "=") {
		t.Fatalf("expected padded ciphertext from Encrypt, got %q", token)
	}
	unpadded := parts[0] + ":" + parts[1] + ":" + strings.TrimRight(parts[2], "=")
	if strings.HasSuffix(unpadded, "=") {
		t.Fatalf("token must not keep padding: %q", unpadded)
	}
	got, err := r.Decrypt(unpadded)
	if err != nil || got != plaintext {
		t.Fatalf("decrypt unpadded: %q %v", got, err)
	}
	// 带填充仍兼容。
	if got, err := r.Decrypt(token); err != nil || got != plaintext {
		t.Fatalf("decrypt padded: %q %v", got, err)
	}
}

func TestIsPublicIP_BlocksCGNATAndMappedV6(t *testing.T) {
	for _, raw := range []string{
		"100.100.100.200",
		"100.64.0.1",
		"::ffff:127.0.0.1",
		"::ffff:100.100.100.200",
		"169.254.169.254",
		"10.0.0.1",
		"127.0.0.1",
		"192.168.1.1",
		"0.0.0.0",
		"224.0.0.1",
		"240.0.0.1",
	} {
		ip := net.ParseIP(raw)
		if ip == nil {
			t.Fatalf("parse %q failed", raw)
		}
		if IsPublicIP(ip) {
			t.Fatalf("IsPublicIP(%s) must be false", raw)
		}
	}
	if !IsPublicIP(net.ParseIP("8.8.8.8")) {
		t.Fatal("IsPublicIP(8.8.8.8) must be true")
	}
	if IsPublicIP(nil) {
		t.Fatal("IsPublicIP(nil) must be false")
	}
}

func TestIsPublicIP_BlocksIPv6TransitionSegments(t *testing.T) {
	for _, raw := range []string{
		// NAT64
		"64:ff9b::127.0.0.1",
		"64:ff9b::7f00:1",
		"64:ff9b::169.254.169.254",
		"64:ff9b::a9fe:a9fe",
		"64:ff9b:1::127.0.0.1",
		// 6to4
		"2002:7f00:1::",
		"2002:a9fe:a9fe::",
		// Teredo
		"2001:0:4136:e378:8000:63bf:3fff:fdd2",
		// IPv4-compatible
		"::127.0.0.1",
		"::7f00:1",
		"::169.254.169.254",
		"::a9fe:a9fe",
		// SIIT IPv4-translatable
		"::ffff:0:7f00:1",
		"::ffff:0:a9fe:a9fe",
	} {
		ip := net.ParseIP(raw)
		if ip == nil {
			t.Fatalf("parse %q failed", raw)
		}
		if IsPublicIP(ip) {
			t.Fatalf("IsPublicIP(%s) must be false", raw)
		}
	}
	// 正常公网 IPv6 仍应放行。
	if !IsPublicIP(net.ParseIP("2606:4700:4700::1111")) {
		t.Fatal("IsPublicIP(2606:4700:4700::1111) must be true")
	}
}

func TestValidateBaseURL_RejectsIPv6TransitionAndZoneID(t *testing.T) {
	for _, bad := range []string{
		"http://[64:ff9b::7f00:1]/v1",
		"http://[64:ff9b::169.254.169.254]/v1",
		"http://[2002:7f00:1::]/v1",
		"http://[2001:0:4136:e378:8000:63bf:3fff:fdd2]/v1",
		"http://[::127.0.0.1]/v1",
		"http://[::169.254.169.254]/v1",
		"http://[::ffff:0:7f00:1]/v1",
		// IPv6 zone-id 一律拒绝（含 URL 编码形式）。
		"http://[fe80::1%25eth0]/v1",
		"http://[fe80::1%eth0]/v1",
		"http://[::1%25lo]/v1",
	} {
		if _, err := ValidateBaseURL(bad); !errors.Is(err, ErrSecret) {
			t.Fatalf("%q must be rejected with ErrSecret, got %v", bad, err)
		}
	}
}

func TestValidateBaseURL_RejectsNumericIPAndUserinfo(t *testing.T) {
	for _, bad := range []string{
		"https://2130706433",
		"https://0x7f000001",
		"https://0177.0.0.1",
		"https://user:pass@example.com",
		"https://user@example.com",
		"https://svc.internal/v1",
	} {
		if _, err := ValidateBaseURL(bad); !errors.Is(err, ErrSecret) {
			t.Fatalf("%q must be rejected with ErrSecret, got %v", bad, err)
		}
	}
}

func TestSafeDialContext_BlocksLocalhost(t *testing.T) {
	dial := SafeDialContext(&net.Dialer{Timeout: time.Second})
	for _, addr := range []string{"127.0.0.1:443", "localhost:443"} {
		conn, err := dial(context.Background(), "tcp", addr)
		if conn != nil {
			_ = conn.Close()
			t.Fatalf("%s must not dial", addr)
		}
		if !errors.Is(err, ErrSecret) {
			t.Fatalf("%s expected ErrSecret, got %v", addr, err)
		}
	}
}

func TestSafeHTTPClientNoRedirect(t *testing.T) {
	c := SafeHTTPClient(2 * time.Second)
	if c.CheckRedirect == nil {
		t.Fatal("CheckRedirect must be configured")
	}
	if err := c.CheckRedirect(nil, nil); !errors.Is(err, http.ErrUseLastResponse) {
		t.Fatalf("expected ErrUseLastResponse, got %v", err)
	}
}
