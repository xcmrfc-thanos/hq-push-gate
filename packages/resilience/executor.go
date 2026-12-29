package resilience

import (
	"context"
	"time"
)

// Executor 韧性执行器装饰器：组合超时控制与熔断保护，替代各服务重复编写的 do(ctx, fn) 包装方法。
type Executor struct {
	timeout time.Duration
	breaker *Breaker
}

// NewExecutor 创建韧性执行器；timeout<=0 表示不追加额外超时，breaker 为 nil 表示仅做超时包装。
func NewExecutor(timeout time.Duration, breaker *Breaker) *Executor {
	return &Executor{
		timeout: timeout,
		breaker: breaker,
	}
}

// Do 在熔断与超时保护下执行 fn；接收者为 nil 时直接执行 fn。
func (e *Executor) Do(ctx context.Context, fn func(context.Context) error) error {
	if fn == nil {
		return nil
	}
	if e == nil {
		return fn(ctx)
	}
	if e.breaker != nil {
		if e.timeout > 0 {
			return e.breaker.Do(ctx, func(cctx context.Context) error {
				return Call(cctx, e.timeout, fn)
			})
		}
		return e.breaker.Do(ctx, fn)
	}
	return Call(ctx, e.timeout, fn)
}

// DoValue 在执行器保护下执行带返回值的 fn；失败时返回类型零值与错误。
func DoValue[T any](ctx context.Context, exec *Executor, fn func(context.Context) (T, error)) (T, error) {
	var zero, val T
	if fn == nil {
		return zero, nil
	}
	err := exec.Do(ctx, func(cctx context.Context) error {
		res, ferr := fn(cctx)
		if ferr != nil {
			return ferr
		}
		val = res
		return nil
	})
	if err != nil {
		return zero, err
	}
	return val, nil
}
