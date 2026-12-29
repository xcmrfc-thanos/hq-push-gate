package resilience

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// CallSync 在当前 goroutine 内使用 context.WithTimeout 执行 fn，不派生额外 goroutine 与缓冲通道；
// 适用于原生尊重 ctx 截止时间的下游调用（如 HTTP、SQL、Redis、Kafka）。
// timeout<=0 时直接执行 fn（仍捕获 panic 转为错误）。
// 超时返回 ErrTimeout；父 context 取消返回父错误。
func CallSync(ctx context.Context, timeout time.Duration, fn func(context.Context) error) (err error) {
	if fn == nil {
		return nil
	}
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("resilience panic: %v", r)
		}
	}()
	if timeout <= 0 {
		return fn(ctx)
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	err = fn(cctx)
	if err == nil {
		if cctx.Err() == context.DeadlineExceeded && ctx.Err() == nil {
			return ErrTimeout
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return nil
	}
	if ctx.Err() != nil && errors.Is(err, ctx.Err()) {
		return err
	}
	if errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil {
		return fmt.Errorf("%w: %v", ErrTimeout, err)
	}
	return err
}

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

// Do 在熔断与异步 goroutine 隔离超时保护下执行 fn；接收者为 nil 时直接执行 fn。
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

// DoSync 在熔断与同步 context.WithTimeout 快速路径下执行 fn，不派生额外 goroutine 与缓冲通道；
// 适用于原生尊重 ctx 截止时间的下游调用。接收者为 nil 时直接执行 fn。
func (e *Executor) DoSync(ctx context.Context, fn func(context.Context) error) error {
	if fn == nil {
		return nil
	}
	if e == nil {
		return fn(ctx)
	}
	if e.breaker != nil {
		if e.timeout > 0 {
			return e.breaker.DoSync(ctx, func(cctx context.Context) error {
				return CallSync(cctx, e.timeout, fn)
			})
		}
		return e.breaker.DoSync(ctx, fn)
	}
	return CallSync(ctx, e.timeout, fn)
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

// DoValueSync 在同步快速路径下执行带返回值的 fn，不派生额外 goroutine；失败时返回类型零值与错误。
func DoValueSync[T any](ctx context.Context, exec *Executor, fn func(context.Context) (T, error)) (T, error) {
	var zero, val T
	if fn == nil {
		return zero, nil
	}
	err := exec.DoSync(ctx, func(cctx context.Context) error {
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
