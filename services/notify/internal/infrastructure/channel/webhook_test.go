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

type trackingReadCloser struct {
	r       io.Reader
	drained bool
	closed  bool
}

func (t *trackingReadCloser) Read(p []byte) (int, error) {
	n, err := t.r.Read(p)
	if err == io.EOF {
		t.drained = true
	}
	return n, err
}

func (t *trackingReadCloser) Close() error {
	t.closed = true
	return nil
}

func TestSendWebhookProbe_SignedNoRedirectAndDrainsBody(t *testing.T) {
	secret := "sk_test_secret"
	var gotSign, gotTs, gotNonce, gotVer, gotEvt string
	var gotBody []byte
	redirectFollowed := false
	respBody := &trackingReadCloser{r: strings.NewReader("ok-body")}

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
			return &http.Response{StatusCode: http.StatusNoContent, Body: respBody}, nil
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
	if !respBody.drained || !respBody.closed {
		t.Fatalf("response body must be drained and closed for keep-alive: drained=%v closed=%v", respBody.drained, respBody.closed)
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

func TestWebhookSender_EmptySecretAndDynamicTarget(t *testing.T) {
	var gotSign, gotURL string
	origClient := webhookHTTP
	webhookHTTP = &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			gotSign = r.Header.Get("X-Hook-Sign")
			gotURL = r.URL.String()
			return &http.Response{
				StatusCode: http.StatusNoContent,
				Body:       io.NopCloser(strings.NewReader("")),
			}, nil
		}),
	}
	defer func() { webhookHTTP = origClient }()

	sender := NewWebhookSender(WebhookTarget{})
	id, err := sender.Send(context.Background(), OutboundMessage{
		UserID: "u-1", EventID: "evt-1", RuleID: "r-1",
		WebhookTarget: &WebhookTarget{URL: "https://example.com/hook"},
		Body:          `{"eventType":"alarm_event"}`,
	})
	if err != nil {
		t.Fatalf("WebhookSender failed: %v", err)
	}
	if id != "webhook:evt-1" || gotURL != "https://example.com/hook" || gotSign != "" {
		t.Fatalf("unexpected send result: id=%q url=%q sign=%q", id, gotURL, gotSign)
	}
}
