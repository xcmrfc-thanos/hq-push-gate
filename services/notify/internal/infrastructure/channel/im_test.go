package channel

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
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
	sender.client = &http.Client{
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
		IMTarget: &IMTarget{URL: "https://open.feishu.cn/open-apis/bot/v2/hook/abc", Secret: secret},
		Body:     "告警内容",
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
	if err != nil || ts < before || ts > after || len(tsStr) != 10 {
		t.Fatalf("unexpected timestamp: %q [%d,%d] err=%v", tsStr, before, after, err)
	}
	if gotBody["sign"] != signFeishu(secret, ts) {
		t.Fatalf("sign mismatch: got %v", gotBody["sign"])
	}
	if gotBody["msg_type"] != "text" {
		t.Fatalf("unexpected msg_type: %#v", gotBody["msg_type"])
	}
}

func TestIMSenderStructuredTargetKeepsPipeInSecret(t *testing.T) {
	const secret = "sec|ret-part"
	var gotBody map[string]any
	sender := NewIMSender("feishu")
	sender.client = &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			raw, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(raw, &gotBody)
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"code":0}`))}, nil
		}),
	}
	if _, err := sender.Send(context.Background(), OutboundMessage{
		IMTarget: &IMTarget{URL: "https://open.feishu.cn/open-apis/bot/v2/hook/abc", Secret: secret},
		Body:     "告警内容",
	}); err != nil {
		t.Fatalf("structured feishu send failed: %v", err)
	}
	content := gotBody["content"].(map[string]any)["text"].(string)
	if content != "告警内容" {
		t.Fatalf("group message body polluted by secret fragment: %q", content)
	}
	tsStr, _ := gotBody["timestamp"].(string)
	ts, _ := strconv.ParseInt(tsStr, 10, 64)
	if gotBody["sign"] != signFeishu(secret, ts) {
		t.Fatalf("sign must use full secret including '|'")
	}
}

func TestIMSenderStructuredDingtalkSignUsesFullSecret(t *testing.T) {
	const secret = "dd|sec|ret"
	var gotURL *url.URL
	var gotBody map[string]any
	sender := NewIMSender("dd")
	if sender.Name() != "dingtalk" {
		t.Fatalf("dd should normalize to dingtalk, got %q", sender.Name())
	}
	sender.client = &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			gotURL = r.URL
			raw, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(raw, &gotBody)
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"errcode":0}`))}, nil
		}),
	}
	if _, err := sender.Send(context.Background(), OutboundMessage{
		IMTarget: &IMTarget{URL: "https://oapi.dingtalk.com/robot/send?access_token=x", Secret: secret},
		Body:     "告警内容",
	}); err != nil {
		t.Fatalf("structured dingtalk send failed: %v", err)
	}
	q := gotURL.Query()
	tsMs, _ := strconv.ParseInt(q.Get("timestamp"), 10, 64)
	if q.Get("sign") != signDingtalk(secret, tsMs) {
		t.Fatalf("dingtalk sign mismatch: got %q", q.Get("sign"))
	}
	text := gotBody["text"].(map[string]any)["content"].(string)
	if text != "告警内容" {
		t.Fatalf("dingtalk body polluted: %q", text)
	}
}

func TestIMSenderRejectsPrivateUrlsAndInvalidJSONResponse(t *testing.T) {
	sender := NewIMSender("feishu")
	sender.client = &http.Client{
		Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			t.Fatal("SSRF targets must be rejected before any HTTP call")
			return nil, nil
		}),
	}
	for _, target := range []string{
		"https://127.0.0.1/hook",
		"https://10.0.0.5/hook",
		"https://100.100.100.200/hook",
		"https://169.254.169.254/hook",
		"https://[::1]/hook",
		"https://user:pass@open.feishu.cn/hook",
		"http://open.feishu.cn/hook",
	} {
		if _, err := sender.Send(context.Background(), OutboundMessage{
			IMTarget: &IMTarget{URL: target, Secret: "sk"},
			Body:     "x",
		}); err == nil {
			t.Fatalf("target %q must be rejected", target)
		}
	}

	// 上游返回畸形 JSON 时必须报错（不再静默忽略 decode 错误）。
	sender.client = &http.Client{
		Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader("not-json")),
			}, nil
		}),
	}
	if _, err := sender.Send(context.Background(), OutboundMessage{
		IMTarget: &IMTarget{URL: "https://open.feishu.cn/open-apis/bot/v2/hook/abc"},
		Body:     "x",
	}); err == nil || !strings.Contains(err.Error(), "decode") {
		t.Fatalf("malformed JSON response must fail, got err=%v", err)
	}
}
