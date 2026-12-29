package transport

import "sync"

const stripeCount = 64

// StripedLocker 64 分片按键条带锁：按 FNV-1a(key) % 64 局部串行化操作，消除全局锁竞争。
type StripedLocker struct {
	stripes [stripeCount]sync.Mutex
}

// StripeIndex 计算键映射到的分片下标（0..63）。
func StripeIndex(key string) int {
	const (
		offset32 = 2166136261
		prime32  = 16777619
	)
	h := uint32(offset32)
	for i := 0; i < len(key); i++ {
		h ^= uint32(key[i])
		h *= prime32
	}
	return int(h & (stripeCount - 1))
}

// Lock 对指定键对应的分片加锁。
func (l *StripedLocker) Lock(key string) {
	l.stripes[StripeIndex(key)].Lock()
}

// Unlock 释放指定键对应的分片锁。
func (l *StripedLocker) Unlock(key string) {
	l.stripes[StripeIndex(key)].Unlock()
}

// ForEachStripe 按分片下标升序将 keys 分组，并逐片加锁执行 fn（同片批处理且杜绝跨片死锁）。
func (l *StripedLocker) ForEachStripe(keys []string, fn func(group []string)) {
	if len(keys) == 0 {
		return
	}
	if len(keys) == 1 {
		idx := StripeIndex(keys[0])
		l.stripes[idx].Lock()
		fn(keys)
		l.stripes[idx].Unlock()
		return
	}
	var buckets [stripeCount][]string
	for _, k := range keys {
		idx := StripeIndex(k)
		buckets[idx] = append(buckets[idx], k)
	}
	for i := 0; i < stripeCount; i++ {
		if len(buckets[i]) == 0 {
			continue
		}
		l.stripes[i].Lock()
		fn(buckets[i])
		l.stripes[i].Unlock()
	}
}
