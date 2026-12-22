package channel

import (
	"context"
	"testing"
	"time"
)

func TestSmsSenderUsesSafeHTTPClientAndBlocksPrivateEndpoint(t *testing.T) {
	s := NewSmsSender(SmsConfig{
		Provider:        "aliyun",
		AccessKeyID:     "ak",
		AccessKeySecret: "sk",
		SignName:        "sign",
		TemplateCode:    "tpl",
		Endpoint:        "http://127.0.0.1:1",
	})
	if s.hc == nil || s.hc.CheckRedirect == nil {
		t.Fatal("SMS sender must use secretx.SafeHTTPClient (redirect/SafeDial protection)")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if _, err := s.Send(ctx, OutboundMessage{Recipient: "13800138000", Body: `{"code":"1234"}`}); err == nil {
		t.Fatal("private loopback SMS endpoint must be rejected by SafeHTTPClient")
	}
}
