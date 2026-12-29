package kafkax

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/segmentio/kafka-go"

	"github.com/hqpush/gate/packages/contract"
	"github.com/hqpush/gate/packages/obs"
)

func TestNewSlotReaderAppliesStartOffset(t *testing.T) {
	r, err := NewSlotReader(ReaderConfig{
		Brokers: []string{"127.0.0.1:9092"},
		Topic:   contract.TopicWsPush,
		Slot:    3,
	}, 42)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Close() }()
	if got := r.Offset(); got != 42 {
		t.Fatalf("offset = %d, want 42", got)
	}
	if got := r.Config().Partition; got != 3 {
		t.Fatalf("partition = %d, want 3", got)
	}
}

func TestNewSlotReaderNegativeOffsets(t *testing.T) {
	for _, offset := range []int64{kafka.FirstOffset, kafka.LastOffset} {
		r, err := NewSlotReader(ReaderConfig{
			Brokers: []string{"127.0.0.1:9092"},
			Topic:   contract.TopicWsPush,
		}, offset)
		if err != nil {
			t.Fatal(err)
		}
		if got := r.Offset(); got != offset {
			_ = r.Close()
			t.Fatalf("offset = %d, want %d", got, offset)
		}
		_ = r.Close()
	}
}

func TestRunConsumerLoopBackoffAndCleanStop(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var fetchCalls atomic.Int32
	var handled []string
	var seenTraces []string

	fetch := func(ctx context.Context) (kafka.Message, error) {
		n := fetchCalls.Add(1)
		switch n {
		case 1, 2:
			return kafka.Message{}, errors.New("broker unavailable")
		case 3:
			return kafka.Message{
				Topic:   contract.TopicTickRaw,
				Value:   []byte("m1"),
				Headers: []kafka.Header{{Key: obs.TraceparentHeader, Value: []byte("00-0123456789abcdef0123456789abcdef-0123456789abcdef-01")}},
			}, nil
		case 4:
			return kafka.Message{
				Topic: contract.TopicTickRaw,
				Value: []byte("m2"),
			}, nil
		default:
			cancel()
			return kafka.Message{}, ctx.Err()
		}
	}

	b := NewConsumerBuilder(nil, nil).
		WithMessageReader(&fakeMessageReader{fetchFn: fetch}).
		WithBackoff(time.Millisecond, 4*time.Millisecond)
	b.Run(ctx, func(msgCtx context.Context, m kafka.Message) error {
		handled = append(handled, string(m.Value))
		seenTraces = append(seenTraces, obs.TraceFromCtx(msgCtx))
		if string(m.Value) == "m1" {
			return errors.New("transient handler error")
		}
		return nil
	})

	if len(handled) != 2 || handled[0] != "m1" || handled[1] != "m2" {
		t.Fatalf("handled=%v, want [m1 m2]", handled)
	}
	if seenTraces[0] != "0123456789abcdef0123456789abcdef" || seenTraces[1] != "" {
		t.Fatalf("seenTraces=%v, want [0123456789abcdef0123456789abcdef \"\"]", seenTraces)
	}
}

func TestConsumerBuilderStopsOnCanceledContext(t *testing.T) {
	r := NewReader(ReaderConfig{
		Brokers: []string{"127.0.0.1:1"},
		Group:   "test-group",
		Topic:   contract.TopicTickRaw,
	})
	defer func() { _ = r.Close() }()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	done := make(chan struct{})
	go func() {
		defer close(done)
		NewConsumerBuilder(r, nil).Run(ctx, func(context.Context, kafka.Message) error {
			t.Error("handler must not be invoked on canceled context")
			return nil
		})
	}()

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("ConsumerBuilder.Run did not stop on canceled context")
	}
}
