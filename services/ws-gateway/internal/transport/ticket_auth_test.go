package transport

import (
	"context"
	"errors"
	"sync"
	"testing"
)

// fakeTicketStore 票据存取桩（实现 Peek + Take 两阶段）。
type fakeTicketStore struct {
	mu   sync.Mutex
	data map[string]string
}

func (f *fakeTicketStore) Take(_ context.Context, ticket string) (string, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	uid, ok := f.data[ticket]
	if ok {
		delete(f.data, ticket) // 一次性：取后即焚
	}
	return uid, ok
}

func (f *fakeTicketStore) Peek(_ context.Context, ticket string) (string, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	uid, ok := f.data[ticket]
	return uid, ok
}

func (f *fakeTicketStore) has(ticket string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	_, ok := f.data[ticket]
	return ok
}

// fakeInner 用户 JWT 鉴权桩。
type fakeInner struct{ uid string }

func (f *fakeInner) VerifyToken(string) (string, error) {
	if f.uid == "" {
		return "", errors.New("invalid jwt")
	}
	return f.uid, nil
}

func TestTicketAuthRoutesTicket(t *testing.T) {
	a := NewTicketAuth(&fakeInner{uid: "01900000-0000-7000-8000-000000000001"}, &fakeTicketStore{data: map[string]string{"tk_abc": "01900000-0000-7000-8000-000000000042"}})
	uid, err := a.VerifyToken("tk_abc")
	if err != nil || uid != "01900000-0000-7000-8000-000000000042" {
		t.Fatalf("ticket: uid=%s err=%v", uid, err)
	}
	// 一次性：二次取应失败
	if _, err := a.VerifyToken("tk_abc"); err == nil {
		t.Fatal("ticket must be single-use")
	}
}

func TestTicketAuthFallbackToJWT(t *testing.T) {
	a := NewTicketAuth(&fakeInner{uid: "01900000-0000-7000-8000-000000000007"}, &fakeTicketStore{data: map[string]string{}})
	uid, err := a.VerifyToken("eyJhbGciOiJIUzI1NiJ9.xxx")
	if err != nil || uid != "01900000-0000-7000-8000-000000000007" {
		t.Fatalf("jwt fallback: uid=%s err=%v", uid, err)
	}
	// 未知票据 → 不回落 JWT，直接失败
	if _, err := a.VerifyToken("tk_unknown"); err == nil {
		t.Fatal("unknown ticket must fail")
	}
}

func TestTicketAuthNilStore(t *testing.T) {
	a := NewTicketAuth(&fakeInner{uid: "01900000-0000-7000-8000-000000000001"}, nil)
	if _, err := a.VerifyToken("tk_x"); err == nil {
		t.Fatal("nil store must fail ticket path")
	}
	if uid, err := a.VerifyToken("jwt"); err != nil || uid != "01900000-0000-7000-8000-000000000001" {
		t.Fatal("nil store must not block jwt path")
	}
}
