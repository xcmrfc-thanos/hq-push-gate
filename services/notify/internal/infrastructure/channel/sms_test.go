package channel

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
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
		t.Fatal("SMS sender must use secretx.SafeHTTPClient")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if _, err := s.Send(ctx, OutboundMessage{Recipient: "13800138000", Body: `{"code":"1234"}`}); err == nil {
		t.Fatal("private loopback SMS endpoint must be rejected by SafeHTTPClient")
	}
}

func TestAliyunRFC3986PercentEncoding(t *testing.T) {
	got := rfc3986Encode("a b*c~d+e")
	want := "a%20b%2Ac~d%2Be"
	if got != want {
		t.Fatalf("rfc3986Encode = %q, want %q", got, want)
	}
}

func TestSmsProviderRegistryAndDecodeErrorCheck(t *testing.T) {
	hc := &http.Client{
		Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader("invalid-json")),
			}, nil
		}),
	}
	s := &SmsSender{
		fallback: SmsConfig{
			Provider:        "aliyun",
			AccessKeyID:     "ak",
			AccessKeySecret: "sk",
			SignName:        "sign",
			TemplateCode:    "tpl",
			Endpoint:        "https://dysmsapi.aliyuncs.com",
		},
		hc:        hc,
		providers: NewSmsProviderRegistry(NewAliyunSmsProvider(hc)),
	}
	if _, err := s.Send(context.Background(), OutboundMessage{Recipient: "13800138000", Body: `{}`}); err == nil || !strings.Contains(err.Error(), "decode") {
		t.Fatalf("malformed SMS response must return decode error, got %v", err)
	}

	s.fallback.Provider = "unknown"
	_, err := s.Send(context.Background(), OutboundMessage{Recipient: "13800138000", Body: `{}`})
	if !errors.Is(err, ErrChannelUnavailable) {
		t.Fatalf("unsupported provider must return ErrChannelUnavailable, got %v", err)
	}
}
