package secretx

import (
	"errors"
	"strings"
	"testing"
)

// 固定测试向量（仅用于跨语言回归，测试专用 key，非真实凭据）：
//   - key: 000102...1f (32B)
//   - kid: k1
//   - nonce: 000102...0b (12B)
//   - plaintext: 67B "sk-" + 64*'a'
//   - ciphertext: Java SecretBox 风格无填充 base64url（AES-256-GCM，AAD="k1"）
const (
	crossLangTestKeyHex = "000102030405060708090a0b0c0d0e0f101112131415161718191a1b1c1d1e1f"
	crossLangPlaintext  = "sk-aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	crossLangJavaVector = "v1:k1:AAECAwQFBgcICQoLNGn7eqSEo3rsIPbq0IgZDOK35lWRGj4dWQaE5HwIYdNgcc-dzqBz-RXFHozp5klZjzgB7Du3wrte9kt4eYKUj5Fdp9k-cryjtVj1fY4zIviAyg8"
)

func crossLangRing(t *testing.T) *KeyRing {
	t.Helper()
	r, err := LoadKeysWithMap(map[string]string{"HQ_MASTER_KEYS": "k1=" + crossLangTestKeyHex})
	if err != nil {
		t.Fatalf("load fixed test key: %v", err)
	}
	return r
}

func TestCrossLangDecryptJavaUnpaddedVector(t *testing.T) {
	if len(crossLangPlaintext) != 67 {
		t.Fatalf("test plaintext must be 67 bytes, got %d", len(crossLangPlaintext))
	}
	r := crossLangRing(t)

	// Go 解密 Java 无填充密文向量（契约 K1）。
	got, err := r.Decrypt(crossLangJavaVector)
	if err != nil {
		t.Fatalf("Go decrypt Java unpadded vector failed: %v", err)
	}
	if got != crossLangPlaintext {
		t.Fatalf("decrypted plaintext mismatch: len=%d", len(got))
	}

	// Java 带填充/Go 默认 Encrypt 输出格式也应兼容解密。
	padded := crossLangJavaVector + "="
	gotPadded, err := r.Decrypt(padded)
	if err != nil || gotPadded != crossLangPlaintext {
		t.Fatalf("Go decrypt padded vector failed: %q %v", gotPadded, err)
	}

	// Go 加密输出（带填充）去填充后仍应可由 Go 解密，反之 Java 侧已能解带填充向量。
	token, err := r.Encrypt(crossLangPlaintext)
	if err != nil {
		t.Fatalf("Go encrypt: %v", err)
	}
	if !strings.HasPrefix(token, "v1:k1:") {
		t.Fatalf("unexpected Go token prefix: %q", token)
	}
	parts := strings.SplitN(token, ":", 3)
	if len(parts) != 3 {
		t.Fatalf("unexpected token format: %q", token)
	}
	unpaddedToken := parts[0] + ":" + parts[1] + ":" + strings.TrimRight(parts[2], "=")
	gotRoundtrip, err := r.Decrypt(unpaddedToken)
	if err != nil || gotRoundtrip != crossLangPlaintext {
		t.Fatalf("Go roundtrip via unpadded token failed: %q %v", gotRoundtrip, err)
	}
}

func TestCrossLangVectorRejectsWrongKidAndTamper(t *testing.T) {
	r := crossLangRing(t)
	// AAD 绑定 kid：把向量 kid 改成未知 k2 必须拒绝。
	forged := strings.Replace(crossLangJavaVector, ":k1:", ":k2:", 1)
	if _, err := r.Decrypt(forged); !errors.Is(err, ErrSecret) {
		t.Fatalf("forged kid must return ErrSecret, got %v", err)
	}
	// 篡改末尾密文字节必须拒绝。
	tampered := crossLangJavaVector[:len(crossLangJavaVector)-4] + "AAAA"
	if _, err := r.Decrypt(tampered); !errors.Is(err, ErrSecret) {
		t.Fatalf("tampered vector must return ErrSecret, got %v", err)
	}
}
