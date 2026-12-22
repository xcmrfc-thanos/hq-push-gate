package repository

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"io"
	"strings"
	"testing"

	"github.com/hqpush/gate/packages/secretx"
)

// 跨语言固定测试向量（与 packages/secretx/cross_lang_test.go 及 biz-service
// CrossLangSecretBoxTest.java 同一份，仅回归用测试 key，非真实凭据）：
//   - key: 000102...1f (32B), kid k1
//   - plaintext: 67B "sk-" + 64*'a'
//   - ciphertext: Java SecretBox 无填充 base64url（AES-256-GCM，AAD="k1"）
const (
	vipCrossLangTestKeyHex = "000102030405060708090a0b0c0d0e0f101112131415161718191a1b1c1d1e1f"
	vipCrossLangPlaintext  = "sk-aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	vipCrossLangJavaVector = "v1:k1:AAECAwQFBgcICQoLNGn7eqSEo3rsIPbq0IgZDOK35lWRGj4dWQaE5HwIYdNgcc-dzqBz-RXFHozp5klZjzgB7Du3wrte9kt4eYKUj5Fdp9k-cryjtVj1fY4zIviAyg8"
)

type vipTestConnector struct{ row []driver.Value }

func (c vipTestConnector) Connect(context.Context) (driver.Conn, error) {
	return &vipTestConn{row: c.row}, nil
}
func (c vipTestConnector) Driver() driver.Driver { return vipTestDriver{} }

type vipTestDriver struct{}

func (vipTestDriver) Open(string) (driver.Conn, error) { return &vipTestConn{}, nil }

type vipTestConn struct{ row []driver.Value }

func (*vipTestConn) Prepare(string) (driver.Stmt, error) { return nil, driver.ErrSkip }
func (*vipTestConn) Close() error                        { return nil }
func (*vipTestConn) Begin() (driver.Tx, error)           { return nil, driver.ErrSkip }

func (c *vipTestConn) QueryContext(_ context.Context, query string, _ []driver.NamedValue) (driver.Rows, error) {
	if !strings.Contains(query, "FROM user_vip") {
		return &vipTestRows{cols: []string{"col"}}, nil
	}
	cols := []string{"plan_type", "allow_sms", "channel_default", "dingtalk_webhook", "feishu_webhook", "quiet_hours_json", "daily_push_limit"}
	rows := [][]driver.Value{}
	if c.row != nil {
		rows = append(rows, c.row)
	}
	return &vipTestRows{cols: cols, rows: rows}, nil
}

type vipTestRows struct {
	cols []string
	rows [][]driver.Value
	idx  int
}

func (r *vipTestRows) Columns() []string { return r.cols }
func (r *vipTestRows) Close() error      { return nil }
func (r *vipTestRows) Next(dest []driver.Value) error {
	if r.idx >= len(r.rows) {
		return io.EOF
	}
	copy(dest, r.rows[r.idx])
	r.idx++
	return nil
}

func vipTestRing(t *testing.T) *secretx.KeyRing {
	t.Helper()
	r, err := secretx.LoadKeysWithMap(map[string]string{"HQ_MASTER_KEYS": "k1=" + vipCrossLangTestKeyHex})
	if err != nil {
		t.Fatalf("load fixed test key: %v", err)
	}
	return r
}

func vipRow(dingtalk, feishu string) []driver.Value {
	return []driver.Value{"free", int64(0), "dd", dingtalk, feishu, "", int64(0)}
}

func vipTestStore(t *testing.T, row []driver.Value, ring *secretx.KeyRing) *PGStore {
	t.Helper()
	db := sql.OpenDB(vipTestConnector{row: row})
	t.Cleanup(func() { _ = db.Close() })
	s := &PGStore{db: db}
	if ring != nil {
		s.SetRing(ring)
	}
	return s
}

func TestVipByIDDecryptsEncryptedWebhookBindings(t *testing.T) {
	ring := vipTestRing(t)
	dtPlain := "https://oapi.dingtalk.com/robot/send?access_token=tok|sk_dd|kw"
	fsPlain := "https://open.feishu.cn/open-apis/bot/v2/hook/abc|sk_fs"
	dtToken, err := ring.Encrypt(dtPlain)
	if err != nil {
		t.Fatalf("encrypt dingtalk: %v", err)
	}
	fsToken, err := ring.Encrypt(fsPlain)
	if err != nil {
		t.Fatalf("encrypt feishu: %v", err)
	}
	if !strings.HasPrefix(dtToken, "v1:") || !strings.HasPrefix(fsToken, "v1:") {
		t.Fatalf("tokens must be v1 ciphertext: %q %q", dtToken, fsToken)
	}
	s := vipTestStore(t, vipRow(dtToken, fsToken), ring)
	got, err := s.VipByID(context.Background(), "u-1")
	if err != nil {
		t.Fatalf("VipByID error: %v", err)
	}
	if got == nil || got.DingtalkWebhook != dtPlain || got.FeishuWebhook != fsPlain {
		t.Fatalf("VipByID must return decrypted bindings, got %+v", got)
	}
}

func TestVipByIDCrossLangJavaSecretBoxVector(t *testing.T) {
	ring := vipTestRing(t)
	// 直接解密 Java SecretBox 输出的无填充密文向量，确保 notify 侧读取链路与 biz 加密格式一致。
	s := vipTestStore(t, vipRow(vipCrossLangJavaVector, ""), ring)
	got, err := s.VipByID(context.Background(), "u-1")
	if err != nil {
		t.Fatalf("VipByID cross-lang vector error: %v", err)
	}
	if got == nil || got.DingtalkWebhook != vipCrossLangPlaintext || got.FeishuWebhook != "" {
		t.Fatalf("cross-lang vector decrypt mismatch: %+v", got)
	}
	// 反向闭环：notify 侧同密钥环加密后仍可被自身解密（与 Java SecretBox 同格式）。
	token, err := ring.Encrypt(vipCrossLangPlaintext)
	if err != nil {
		t.Fatalf("ring encrypt: %v", err)
	}
	if !strings.HasPrefix(token, "v1:k1:") {
		t.Fatalf("unexpected token format: %q", token)
	}
	s2 := vipTestStore(t, vipRow(token, ""), ring)
	got2, err := s2.VipByID(context.Background(), "u-1")
	if err != nil || got2.DingtalkWebhook != vipCrossLangPlaintext {
		t.Fatalf("roundtrip mismatch: %+v %v", got2, err)
	}
}

func TestVipByIDLegacyPlaintextPassesThroughWithoutRing(t *testing.T) {
	dtPlain := "https://oapi.dingtalk.com/robot/send?access_token=legacy"
	fsPlain := "https://open.feishu.cn/open-apis/bot/v2/hook/legacy"
	s := vipTestStore(t, vipRow(dtPlain, fsPlain), nil)
	got, err := s.VipByID(context.Background(), "u-1")
	if err != nil {
		t.Fatalf("legacy plaintext must not require master keys: %v", err)
	}
	if got == nil || got.DingtalkWebhook != dtPlain || got.FeishuWebhook != fsPlain {
		t.Fatalf("legacy plaintext altered: %+v", got)
	}
}

func TestVipByIDEncryptedWithoutRingFailsClosed(t *testing.T) {
	token, err := vipTestRing(t).Encrypt("https://oapi.dingtalk.com/robot/send?access_token=x")
	if err != nil {
		t.Fatalf("encrypt: %v", err)
	}
	s := vipTestStore(t, vipRow(token, ""), nil)
	got, err := s.VipByID(context.Background(), "u-1")
	if err == nil || got != nil {
		t.Fatalf("encrypted binding without master keys must fail, got row=%+v err=%v", got, err)
	}
	if !strings.Contains(err.Error(), "master keys not configured") {
		t.Fatalf("error must explain missing master keys, got %v", err)
	}
	if strings.Contains(err.Error(), token) {
		t.Fatalf("error must not leak ciphertext: %v", err)
	}
}

func TestVipByIDBadCiphertextReturnsErrorWithoutLeakingCiphertext(t *testing.T) {
	ring := vipTestRing(t)
	valid, err := ring.Encrypt("https://oapi.dingtalk.com/robot/send?access_token=x")
	if err != nil {
		t.Fatalf("encrypt: %v", err)
	}
	bad := valid[:len(valid)-4] + "AAAA"
	s := vipTestStore(t, vipRow("", bad), ring)
	got, err := s.VipByID(context.Background(), "u-1")
	if err == nil || got != nil {
		t.Fatalf("tampered ciphertext must return error, got row=%+v err=%v", got, err)
	}
	if !strings.Contains(err.Error(), "decrypt failed") {
		t.Fatalf("error must clearly indicate decrypt failure, got %v", err)
	}
	if strings.Contains(err.Error(), bad) || strings.Contains(err.Error(), "AAAA") {
		t.Fatalf("error must not leak ciphertext: %v", err)
	}
	// 未知 kid / 畸形 v1: 密文同样报错而非原样当 URL。
	for _, badToken := range []string{"v1:k9:" + strings.TrimPrefix(valid, "v1:k1:"), "v1:not-a-valid-token"} {
		s2 := vipTestStore(t, vipRow(badToken, ""), ring)
		got2, err2 := s2.VipByID(context.Background(), "u-1")
		if err2 == nil || got2 != nil {
			t.Fatalf("malformed token %q must fail, got row=%+v err=%v", badToken, got2, err2)
		}
		if strings.Contains(err2.Error(), badToken) {
			t.Fatalf("error must not leak token %q: %v", badToken, err2)
		}
	}
}

func TestVipByIDNoRowReturnsNil(t *testing.T) {
	s := vipTestStore(t, nil, vipTestRing(t))
	got, err := s.VipByID(context.Background(), "u-none")
	if err != nil || got != nil {
		t.Fatalf("missing user_vip row must return nil,nil, got %+v %v", got, err)
	}
}
