package transport

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/gorilla/websocket"
)

// Authenticator Upgrade 阶段业务鉴权端口（见 docs/architecture/05-security-and-api.md）。
type Authenticator interface {
	VerifyToken(token string) (userID string, err error)
}

// TicketStore 开发者一次性 WS 票据存储端口（Redis 键 open:ws:{ticket} -> uid，60s TTL）。
// Peek 非破坏性读取用于前置校验与名额预占，Take 原子取后即焚。
type TicketStore interface {
	Peek(ctx context.Context, ticket string) (uid string, ok bool)
	Take(ctx context.Context, ticket string) (uid string, ok bool)
}

// TicketAuth 开发者 WS 票据鉴权装饰器：tk_ 前缀令牌走一次性票据存储，其余令牌回落内层 JWT 鉴权
// （见 docs/architecture/05-security-and-api.md）。
type TicketAuth struct {
	inner Authenticator
	store TicketStore
}

// NewTicketAuth 创建组合 JWT 与开发者票据的鉴权器。
func NewTicketAuth(inner Authenticator, store TicketStore) *TicketAuth {
	return &TicketAuth{inner: inner, store: store}
}

// VerifyToken 校验令牌；tk_ 票据以 2s 超时执行原子消耗，其余令牌委托内层鉴权器。
func (a *TicketAuth) VerifyToken(token string) (string, error) {
	if isTicketToken(token) {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		return a.TakeTicket(ctx, token)
	}
	return a.inner.VerifyToken(token)
}

// VerifyTokenRequest 带 HTTP 请求上下文的令牌校验：消耗票据前确认确为 WebSocket Upgrade 请求。
func (a *TicketAuth) VerifyTokenRequest(r *http.Request, token string) (string, error) {
	if isTicketToken(token) {
		if !websocket.IsWebSocketUpgrade(r) {
			return "", errors.New("ticket auth requires websocket upgrade")
		}
		return a.TakeTicket(r.Context(), token)
	}
	return a.inner.VerifyToken(token)
}

// PeekTicket 非破坏性解析票据对应的 uid（不消耗票据）；非票据令牌回落内层 JWT 鉴权。
func (a *TicketAuth) PeekTicket(ctx context.Context, token string) (string, error) {
	if !isTicketToken(token) {
		return a.inner.VerifyToken(token)
	}
	if a.store == nil {
		return "", errors.New("ticket auth unavailable")
	}
	uid, ok := a.store.Peek(ctx, token)
	if !ok {
		return "", errors.New("invalid or expired ticket")
	}
	return uid, nil
}

// TakeTicket 原子消耗一次性票据（GETDEL）；非票据令牌回落内层 JWT 鉴权。
func (a *TicketAuth) TakeTicket(ctx context.Context, token string) (string, error) {
	if !isTicketToken(token) {
		return a.inner.VerifyToken(token)
	}
	if a.store == nil {
		return "", errors.New("ticket auth unavailable")
	}
	uid, ok := a.store.Take(ctx, token)
	if !ok {
		return "", errors.New("invalid or expired ticket")
	}
	return uid, nil
}

func isTicketToken(token string) bool {
	return len(token) > 3 && token[:3] == "tk_"
}

// JWTAuth HS256 访问令牌校验器（要求 typ="access" 且 uid 非空，见 docs/architecture/05-security-and-api.md）。
type JWTAuth struct{ secret []byte }

// NewJWTAuth 创建 HS256 JWT 鉴权器。
func NewJWTAuth(secret string) *JWTAuth { return &JWTAuth{secret: []byte(secret)} }

// VerifyToken 校验 HS256 access JWT 并返回 uid。
func (a *JWTAuth) VerifyToken(token string) (string, error) {
	t, err := jwt.Parse(token, func(t *jwt.Token) (any, error) {
		if _, ok := t.Method.(*jwt.SigningMethodHMAC); !ok {
			return nil, errors.New("unexpected signing method")
		}
		return a.secret, nil
	}, jwt.WithValidMethods([]string{"HS256"}), jwt.WithExpirationRequired())
	if err != nil || !t.Valid {
		return "", errors.New("invalid token")
	}
	claims, ok := t.Claims.(jwt.MapClaims)
	if !ok {
		return "", errors.New("invalid claims")
	}
	if typ, _ := claims["typ"].(string); typ != "access" {
		return "", errors.New("token type must be access")
	}
	uid, ok := claims["uid"].(string)
	if !ok || uid == "" {
		return "", errors.New("missing uid")
	}
	return uid, nil
}

func defaultOriginCheck(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true
	}
	u, err := url.Parse(origin)
	if err != nil {
		return false
	}
	return strings.EqualFold(u.Host, r.Host)
}

func (s *WSServer) authenticateAndReserve(w http.ResponseWriter, r *http.Request, token string) (string, bool) {
	if isTicketToken(token) {
		if !websocket.IsWebSocketUpgrade(r) {
			http.Error(w, "ticket auth requires websocket upgrade", http.StatusUnauthorized)
			return "", false
		}
		if ta, ok := s.auth.(interface {
			PeekTicket(ctx context.Context, token string) (string, error)
			TakeTicket(ctx context.Context, token string) (string, error)
		}); ok {
			peeked, err := ta.PeekTicket(r.Context(), token)
			if err != nil {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return "", false
			}
			if !s.reserveUser(peeked) {
				s.rejectStatus(w, http.StatusTooManyRequests, "user connection limit reached")
				return "", false
			}
			taken, err := ta.TakeTicket(r.Context(), token)
			if err != nil || taken != peeked {
				s.releaseUser(peeked)
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return "", false
			}
			return taken, true
		}
	}
	userID, err := s.verifyToken(r, token)
	if err != nil {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return "", false
	}
	if !s.reserveUser(userID) {
		s.rejectStatus(w, http.StatusTooManyRequests, "user connection limit reached")
		return "", false
	}
	return userID, true
}

func (s *WSServer) verifyToken(r *http.Request, token string) (string, error) {
	if ra, ok := s.auth.(interface {
		VerifyTokenRequest(r *http.Request, token string) (string, error)
	}); ok {
		return ra.VerifyTokenRequest(r, token)
	}
	return s.auth.VerifyToken(token)
}
