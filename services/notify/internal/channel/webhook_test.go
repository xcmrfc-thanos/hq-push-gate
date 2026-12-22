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

func TestSendWebhookProbe_EmptySecretSendsUnsigned(t *testing.T) {
	var gotSign, gotTs, gotNonce, gotEvt string
	origClient := webhookHTTP
	webhookHTTP = &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			gotSign = r.Header.Get("X-Hook-Sign")
			gotTs = r.Header.Get("X-Hook-Timestamp")
			gotNonce = r.Header.Get("X-Hook-Nonce")
			gotEvt = r.Header.Get("X-Event-Type")
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader("ok")),
			}, nil
		}),
	}
	defer func() { webhookHTTP = origClient }()

	body := []byte(`{"eventType":"alarm_event","title":"无密钥端点"}`)
	status, _, err := SendWebhookProbe(context.Background(), WebhookTarget{
		URL: "https://example.com/no-secret",
	}, "alarm_event", body)
	if err != nil || status != http.StatusOK {
		t.Fatalf("empty secret send should succeed, got status=%d err=%v", status, err)
	}
	if gotEvt != "alarm_event" {
		t.Fatalf("X-Event-Type = %q, want alarm_event", gotEvt)
	}
	if gotSign != "" || gotTs != "" || gotNonce != "" {
		t.Fatalf("empty secret must not add signing headers: sign=%q ts=%q nonce=%q", gotSign, gotTs, gotNonce)
	}
}

func TestWebhookSender_EmptySecretSucceeds(t *testing.T) {
	var gotSign string
	origClient := webhookHTTP
	webhookHTTP = &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			gotSign = r.Header.Get("X-Hook-Sign")
			return &http.Response{
				StatusCode: http.StatusNoContent,
				Body:       io.NopCloser(strings.NewReader("")),
			}, nil
		}),
	}
	defer func() { webhookHTTP = origClient }()

	sender := NewWebhookSender(WebhookTarget{URL: "https://example.com/hook"})
	id, err := sender.Send(context.Background(), OutboundMessage{
		UserID: "u-1", EventID: "evt-1", RuleID: "r-1",
		Recipient: "https://example.com/hook", Body: `{"eventType":"alarm_event"}`,
	})
	if err != nil {
		t.Fatalf("WebhookSender with empty secret failed: %v", err)
	}
	if id != "webhook:evt-1" {
		t.Fatalf("provider id = %q, want webhook:evt-1", id)
	}
	if gotSign != "" {
		t.Fatalf("empty secret must not send X-Hook-Sign, got %q", gotSign)
	}
}
