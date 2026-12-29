// Package repository 提供 notify 基础设施持久化与路由适配器：
// PostgreSQL 18 告警收件箱/用户渠道仓储、Redis 在线路由索引与 Kafka 主题发布适配。
package repository

import (
	"context"
	"database/sql"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"

	"github.com/hqpush/gate/packages/resilience"
	"github.com/hqpush/gate/packages/secretx"
)

// PGStore 基于 PostgreSQL 18 的 notify 持久化仓储；通过 resilience.Executor 施加熔断保护，
// 并严格使用 secretx.KeyRing 对加密凭据执行 v1: 密文 fail-closed 解密
// （规范见 docs/architecture/05-security-and-api.md）。
type PGStore struct {
	db   *sql.DB
	ring *secretx.KeyRing
	exec *resilience.Executor
}

// NewPGStore 打开 PostgreSQL 连接池并设置默认连接参数。
func NewPGStore(dsn string) (*PGStore, error) {
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(20)
	db.SetMaxIdleConns(10)
	db.SetConnMaxLifetime(5 * time.Minute)
	return &PGStore{db: db}, nil
}

// WithBreaker 注入 PostgreSQL 调用熔断器，内部封装为 resilience.Executor。
func (s *PGStore) WithBreaker(b *resilience.Breaker) *PGStore {
	if b != nil {
		s.exec = resilience.NewExecutor(0, b)
	}
	return s
}

// WithExecutor 直接注入自定义韧性执行器。
func (s *PGStore) WithExecutor(exec *resilience.Executor) *PGStore {
	s.exec = exec
	return s
}

// SetRing 注入主密钥环用于解密 api_developer_config.app_secret 与 user_webhook_endpoint.secret。
func (s *PGStore) SetRing(r *secretx.KeyRing) { s.ring = r }

// DB 暴露底层数据库连接池供渠道配置热加载与管理端点复用。
func (s *PGStore) DB() *sql.DB { return s.db }

// Close 关闭底层数据库连接池。
func (s *PGStore) Close() error { return s.db.Close() }

// Ping 探测 PostgreSQL 连通性（供 /readyz 就绪探针调用）。
func (s *PGStore) Ping(ctx context.Context) error { return s.db.PingContext(ctx) }

func (s *PGStore) do(ctx context.Context, fn func(context.Context) error) error {
	return s.exec.DoSync(ctx, fn)
}
