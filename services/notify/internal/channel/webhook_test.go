package channel

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"strings"
	"testing"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestSendWebhookProbe_SignedAndNoRedirect(t *testing.T) {
	secret := "sk_test_secret"
	var gotSign, gotTs, gotNonce, gotVer, gotEvt string
	var gotBody []byte
	redirectFollowed := false

	origClient := webhookHTTP
	webhookHTTP = &http.Client{
		CheckRedirect: origClient.CheckRedirect,
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if r.URL.Path == "/redirect" {
				return &http.Response{
					StatusCode: http.StatusFound,
					Header:     http.Header{"Location": []string{"https://example.com/internal"}},
					Body:       io.NopCloser(strings.NewReader("")),
				}, nil
			}
			if r.URL.Path == "/internal" {
				redirectFollowed = true
				return &http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(strings.NewReader("ok")),
				}, nil
			}
			gotSign = r.Header.Get("X-Hook-Sign")
			gotTs = r.Header.Get("X-Hook-Timestamp")
			gotNonce = r.Header.Get("X-Hook-Nonce")
			gotVer = r.Header.Get("X-Hook-Version")
			gotEvt = r.Header.Get("X-Event-Type")
			gotBody, _ = io.ReadAll(r.Body)
			return &http.Response{
				StatusCode: http.StatusNoContent,
				Body:       io.NopCloser(strings.NewReader("")),
			}, nil
		}),
	}
	defer func() { webhookHTTP = origClient }()

	body := []byte(`{"eventType":"hook_ping","userId":42}`)
	status, _, err := SendWebhookProbe(context.Background(), WebhookTarget{
		URL: "https://example.com/ok", AppSecret: secret,
	}, "hook_ping", body)
	if err != nil || status != http.StatusNoContent {
		t.Fatalf("expected 204 ok, got status=%d err=%v", status, err)
	}
	if gotVer != "2" || gotEvt != "hook_ping" {
		t.Fatalf("unexpected headers ver=%q evt=%q", gotVer, gotEvt)
	}
	sum := sha256.Sum256(gotBody)
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(gotTs + "." + gotNonce + "." + hex.EncodeToString(sum[:])))
	want := "sha256=" + hex.EncodeToString(mac.Sum(nil))
	if gotSign != want {
		t.Fatalf("signature mismatch: got %q want %q", gotSign, want)
	}

	// 302 重定向不得被跟随，直接作为非 2xx 失败返回 302
	status, _, err = SendWebhookProbe(context.Background(), WebhookTarget{
		URL: "https://example.com/redirect", AppSecret: secret,
	}, "hook_ping", body)
	if err == nil || status != http.StatusFound || !strings.Contains(err.Error(), "302") {
		t.Fatalf("expected 302 error without following redirect, got status=%d err=%v", status, err)
	}
	if redirectFollowed {
		t.Fatal("redirect must not be followed")
	}
}
