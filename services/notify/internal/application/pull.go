package application

import (
	"context"
	"time"

	"github.com/hqpush/gate/services/notify/internal/domain"
)

// PullStore 告警补拉与 ACK 持久化接口。
type PullStore interface {
	PullPending(ctx context.Context, userID string, cursor int64, limit int, now time.Time, window time.Duration) ([]*domain.AlertRecord, error)
	Ack(ctx context.Context, userID, deliveryID string) (bool, error)
}

// PullService 告警补拉与客户端 ACK 用例服务。
type PullService struct {
	store  PullStore
	window time.Duration
}

// NewPullService 创建补拉与 ACK 用例服务。
func NewPullService(store PullStore, window time.Duration) *PullService {
	return &PullService{store: store, window: window}
}

// Pull 返回补拉窗口内尚未 ACK 且未过期的告警记录（按 cursor_id 升序）。
func (s *PullService) Pull(ctx context.Context, userID string, cursor int64, limit int) ([]*domain.AlertRecord, error) {
	return s.store.PullPending(ctx, userID, cursor, limit, time.Now(), s.window)
}

// Ack 幂等确认指定告警记录（强制归属 user_id 防止跨用户越权）。
func (s *PullService) Ack(ctx context.Context, userID, deliveryID string) (bool, error) {
	return s.store.Ack(ctx, userID, deliveryID)
}
