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

func TestIMSenderStructuredTargetKeepsPipeInSecretOutOfGroupBody(t *testing.T) {
	const secret = "sec|ret-part" // 含 "|"：旧拼接解析会把后段误当关键词前置进群消息
	var gotBody map[string]any
	sender := NewIMSender("feishu")
	sender.inner.client = &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			raw, _ := io.ReadAll(r.Body)
			if err := json.Unmarshal(raw, &gotBody); err != nil {
				t.Fatalf("unmarshal body: %v", err)
			}
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"code":0}`))}, nil
		}),
	}
	_, err := sender.Send(context.Background(), OutboundMessage{
		IMTarget: &IMTarget{URL: "https://open.feishu.cn/open-apis/bot/v2/hook/abc", Secret: secret},
		Body:     "告警内容",
	})
	if err != nil {
		t.Fatalf("structured feishu send failed: %v", err)
	}
	content := gotBody["content"].(map[string]any)["text"].(string)
	if content != "告警内容" {
		t.Fatalf("group message body polluted by secret fragment: %q", content)
	}
	if strings.Contains(content, "ret-part") || strings.Contains(content, secret) {
		t.Fatalf("secret leaked into group body: %q", content)
	}
	tsStr, _ := gotBody["timestamp"].(string)
	ts, err := strconv.ParseInt(tsStr, 10, 64)
	if err != nil {
		t.Fatalf("timestamp invalid: %v", gotBody["timestamp"])
	}
	if gotBody["sign"] != signFeishu(secret, ts) {
		t.Fatalf("sign must use full secret including '|': got %v", gotBody["sign"])
	}
}

func TestIMSenderStructuredDingtalkSignUsesFullSecretWithPipe(t *testing.T) {
	const secret = "dd|sec|ret"
	var gotURL *url.URL
	var gotBody map[string]any
	sender := NewIMSender("dd")
	sender.inner.client = &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			gotURL = r.URL
			raw, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(raw, &gotBody)
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"errcode":0}`))}, nil
		}),
	}
	_, err := sender.Send(context.Background(), OutboundMessage{
		IMTarget: &IMTarget{URL: "https://oapi.dingtalk.com/robot/send?access_token=x", Secret: secret},
		Body:     "告警内容",
	})
	if err != nil {
		t.Fatalf("structured dingtalk send failed: %v", err)
	}
	q := gotURL.Query()
	tsMs, _ := strconv.ParseInt(q.Get("timestamp"), 10, 64)
	if q.Get("sign") != signDingtalk(secret, tsMs) {
		t.Fatalf("dingtalk sign must use full secret: got %q", q.Get("sign"))
	}
	text := gotBody["text"].(map[string]any)["content"].(string)
	if text != "告警内容" {
		t.Fatalf("dingtalk body polluted: %q", text)
	}
}

func TestParseIMBindingBackwardCompatible(t *testing.T) {
	target, err := ParseIMBinding("https://open.feishu.cn/hook/a|sk|kw")
	if err != nil {
		t.Fatalf("ParseIMBinding: %v", err)
	}
	if target.URL != "https://open.feishu.cn/hook/a" || target.Secret != "sk" || target.Keyword != "kw" {
		t.Fatalf("unexpected parsed target: %+v", target)
	}
	// 保留旧式 Recipient 调用兼容
	sender := NewIMSender("feishu")
	sender.inner.client = &http.Client{
		Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"code":0}`))}, nil
		}),
	}
	if _, err := sender.Send(context.Background(), OutboundMessage{
		Recipient: "https://open.feishu.cn/hook/a|sk",
		Body:      "x",
	}); err != nil {
		t.Fatalf("legacy recipient send failed: %v", err)
	}
	_ = time.Second
}
