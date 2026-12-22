package channel

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestFeishuSignUsesSecondsAndBodyFields(t *testing.T) {
	const secret = "fs_test_secret"
	var gotURL string
	var gotBody map[string]any

	sender := NewIMSender("feishu")
	sender.inner.client = &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			gotURL = r.URL.String()
			raw, _ := io.ReadAll(r.Body)
			if err := json.Unmarshal(raw, &gotBody); err != nil {
				t.Fatalf("unmarshal request body: %v", err)
			}
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(`{"code":0}`)),
			}, nil
		}),
	}

	before := time.Now().Unix()
	_, err := sender.Send(context.Background(), OutboundMessage{
		Recipient: "https://open.feishu.cn/open-apis/bot/v2/hook/abc|" + secret,
		Body:      "告警内容",
	})
	after := time.Now().Unix()
	if err != nil {
		t.Fatalf("feishu send failed: %v", err)
	}
	if strings.Contains(gotURL, "sign=") || strings.Contains(gotURL, "timestamp=") {
		t.Fatalf("feishu sign must be in body, not URL query: %s", gotURL)
	}
	tsStr, _ := gotBody["timestamp"].(string)
	ts, err := strconv.ParseInt(tsStr, 10, 64)
	if err != nil {
		t.Fatalf("timestamp must be string seconds: %#v err=%v", gotBody["timestamp"], err)
	}
	if ts < before || ts > after {
		t.Fatalf("timestamp %d not in seconds window [%d,%d]", ts, before, after)
	}
	if len(tsStr) != 10 {
		t.Fatalf("timestamp must be 10-digit seconds, got %q", tsStr)
	}
	wantSign := signFeishu(secret, ts)
	if gotBody["sign"] != wantSign {
		t.Fatalf("sign mismatch: got %v want %s", gotBody["sign"], wantSign)
	}
	if gotBody["msg_type"] != "text" {
		t.Fatalf("unexpected msg_type: %#v", gotBody["msg_type"])
	}
}

func TestIMSenderRejectsPrivateAndCGNATUrls(t *testing.T) {
	sender := NewIMSender("feishu")
	sender.inner.client = &http.Client{
		Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			t.Fatal("SSRF targets must be rejected before any HTTP call")
			return nil, nil
		}),
	}
	for _, target := range []string{
		"https://127.0.0.1/hook|secret",
		"https://10.0.0.5/hook|secret",
		"https://172.16.0.1/hook|secret",
		"https://192.168.1.10/hook|secret",
		"https://100.100.100.200/hook|secret",
		"https://100.64.0.1/hook|secret",
		"https://169.254.169.254/hook|secret",
		"https://[::1]/hook|secret",
		"https://user:pass@open.feishu.cn/hook|secret",
		"http://open.feishu.cn/hook|secret",
	} {
		if _, err := sender.Send(context.Background(), OutboundMessage{Recipient: target, Body: "x"}); err == nil {
			t.Fatalf("target %q must be rejected", target)
		}
	}
}
