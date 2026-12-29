package engine

import "math"

const (
	// MaxSpikeSamples 脉冲滑动窗口最大样本数上限，与 SpikeSlidingWindow.MAX_SAMPLES 对齐。
	MaxSpikeSamples      = 512
	initialSpikeCapacity = 16
	shrinkSpikeThreshold = 64
)

// SpikeSlidingWindow 有界脉冲滑动时间窗（512 上限环形缓冲区，与 SpikeSlidingWindow.java 等价）。
type SpikeSlidingWindow struct {
	timestamps []int64
	prices     []float64
	head       int
	size       int
}

// IsEmpty 返回窗口是否为空。
func (w *SpikeSlidingWindow) IsEmpty() bool { return w.size == 0 }

// Size 返回当前窗口样本数。
func (w *SpikeSlidingWindow) Size() int { return w.size }

// OldestTimestamp 返回窗口最早样本时间戳；空窗返回 math.MinInt64。
func (w *SpikeSlidingWindow) OldestTimestamp() int64 {
	if w.size == 0 {
		return math.MinInt64
	}
	return w.timestamps[w.head]
}

// LatestTimestamp 返回窗口最新样本时间戳；空窗返回 math.MinInt64。
func (w *SpikeSlidingWindow) LatestTimestamp() int64 {
	if w.size == 0 {
		return math.MinInt64
	}
	return w.timestamps[w.slot(w.size-1)]
}

// EvictOlderThan 驱逐所有严格早于 minTsInclusive 的过期样本。
func (w *SpikeSlidingWindow) EvictOlderThan(minTsInclusive int64) {
	if w.size == 0 {
		return
	}
	capN := len(w.timestamps)
	for w.size > 0 && w.timestamps[w.head] < minTsInclusive {
		w.head = (w.head + 1) % capN
		w.size--
	}
	if w.size == 0 {
		w.head = 0
	}
}

// SelectBaseline 从当前滑动窗口内全部样本中按方向选取精确基准价。
func (w *SpikeSlidingWindow) SelectBaseline(direction string, lastPrice float64) float64 {
	return w.SelectBaselineSince(direction, lastPrice, math.MinInt64)
}

// SelectBaselineSince 仅在事件时间 >= minTsInclusive 的子窗口内按方向选取精确基准价。
func (w *SpikeSlidingWindow) SelectBaselineSince(direction string, lastPrice float64, minTsInclusive int64) float64 {
	if w.size == 0 || !isFinite(lastPrice) || lastPrice <= 0 {
		return math.NaN()
	}
	minPrice := math.Inf(1)
	maxPrice := math.Inf(-1)
	found := false
	for i := w.size - 1; i >= 0; i-- {
		idx := w.slot(i)
		if w.timestamps[idx] < minTsInclusive {
			break
		}
		p := w.prices[idx]
		if p < minPrice {
			minPrice = p
		}
		if p > maxPrice {
			maxPrice = p
		}
		found = true
	}
	if !found || !isFinite(minPrice) || minPrice <= 0 || !isFinite(maxPrice) || maxPrice <= 0 {
		return math.NaN()
	}
	switch direction {
	case "up":
		return minPrice
	case "down":
		return maxPrice
	default:
		upPct := (lastPrice - minPrice) / minPrice * 100.0
		downPct := (lastPrice - maxPrice) / maxPrice * 100.0
		if math.Abs(upPct) >= math.Abs(downPct) {
			return minPrice
		}
		return maxPrice
	}
}

// Add 追加样本并维护事件时间升序与默认上限 MaxSpikeSamples（512）。
func (w *SpikeSlidingWindow) Add(ts int64, price float64) {
	w.AddWithCap(ts, price, MaxSpikeSamples)
}

// AddWithCap 追加样本并维护事件时间升序与显式上限 maxSamples。
func (w *SpikeSlidingWindow) AddWithCap(ts int64, price float64, maxSamples int) {
	if !isFinite(price) || price <= 0 || maxSamples <= 0 {
		return
	}
	if w.size == 0 || ts >= w.LatestTimestamp() {
		w.appendInOrder(ts, price, maxSamples)
		return
	}
	w.insertOutOfOrder(ts, price, maxSamples)
}

// ResetTo 将滑动窗重置为单个触发样本。
func (w *SpikeSlidingWindow) ResetTo(ts int64, price float64) {
	if !isFinite(price) || price <= 0 {
		w.head = 0
		w.size = 0
		return
	}
	if len(w.timestamps) == 0 || len(w.timestamps) > shrinkSpikeThreshold {
		w.timestamps = make([]int64, initialSpikeCapacity)
		w.prices = make([]float64, initialSpikeCapacity)
	}
	w.timestamps[0] = ts
	w.prices[0] = price
	w.head = 0
	w.size = 1
}

func (w *SpikeSlidingWindow) appendInOrder(ts int64, price float64, maxSamples int) {
	w.ensureCapacityForOneMore(maxSamples)
	capN := len(w.timestamps)
	if w.size == capN {
		w.head = (w.head + 1) % capN
		w.size--
	}
	tail := w.slot(w.size)
	w.timestamps[tail] = ts
	w.prices[tail] = price
	w.size++
}

func (w *SpikeSlidingWindow) insertOutOfOrder(ts int64, price float64, maxSamples int) {
	if w.size >= maxSamples && ts <= w.OldestTimestamp() {
		return
	}
	target := len(w.timestamps)
	if w.size >= target {
		target = min(maxSamples, target*2)
	}
	target = min(maxSamples, max(initialSpikeCapacity, target))
	w.linearize(target)
	if w.size == maxSamples {
		copy(w.timestamps, w.timestamps[1:w.size])
		copy(w.prices, w.prices[1:w.size])
		w.size--
	}
	pos := w.size
	for pos > 0 && w.timestamps[pos-1] > ts {
		w.timestamps[pos] = w.timestamps[pos-1]
		w.prices[pos] = w.prices[pos-1]
		pos--
	}
	w.timestamps[pos] = ts
	w.prices[pos] = price
	w.size++
}

func (w *SpikeSlidingWindow) ensureCapacityForOneMore(maxSamples int) {
	if len(w.timestamps) == 0 {
		initCap := min(initialSpikeCapacity, maxSamples)
		w.timestamps = make([]int64, initCap)
		w.prices = make([]float64, initCap)
		w.head = 0
		return
	}
	if w.size == len(w.timestamps) && len(w.timestamps) < maxSamples {
		nextCap := min(maxSamples, max(initialSpikeCapacity, len(w.timestamps)*2))
		w.linearize(nextCap)
	}
}

func (w *SpikeSlidingWindow) linearize(targetCap int) {
	capN := max(targetCap, max(w.size, 1))
	if w.head == 0 && len(w.timestamps) == capN {
		return
	}
	nextTs := make([]int64, capN)
	nextPrices := make([]float64, capN)
	for i := 0; i < w.size; i++ {
		idx := w.slot(i)
		nextTs[i] = w.timestamps[idx]
		nextPrices[i] = w.prices[idx]
	}
	w.timestamps = nextTs
	w.prices = nextPrices
	w.head = 0
}

func (w *SpikeSlidingWindow) slot(offset int) int {
	return (w.head + offset) % len(w.timestamps)
}
