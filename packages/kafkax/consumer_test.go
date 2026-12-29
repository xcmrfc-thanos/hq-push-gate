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

type fakeMessageReader struct {
	fetchFn  func(context.Context) (kafka.Message, error)
	commitFn func(context.Context, ...kafka.Message) error
}

func (r *fakeMessageReader) FetchMessage(ctx context.Context) (kafka.Message, error) {
	return r.fetchFn(ctx)
}

func (r *fakeMessageReader) CommitMessages(ctx context.Context, msgs ...kafka.Message) error {
	if r.commitFn == nil {
		return nil
	}
	return r.commitFn(ctx, msgs...)
}

type fakeDLQ struct {
	failFirst int
	calls     int
	topics    []string
	reasons   []string
	payloads  []string
}

func (f *fakeDLQ) DeadLetterWithErr(_ context.Context, srcTopic string, _, payload []byte, reason string) error {
	f.calls++
	if f.calls <= f.failFirst {
		return errors.New("dlq broker busy")
	}
	f.topics = append(f.topics, srcTopic)
	f.reasons = append(f.reasons, reason)
	f.payloads = append(f.payloads, string(payload))
	return nil
}

func TestConsumerBuilderRetriesAndDeliversDLQ(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var fetched atomic.Int32
	var committed []int64
	dlq := &fakeDLQ{failFirst: 1}

	reader := &fakeMessageReader{
		fetchFn: func(ctx context.Context) (kafka.Message, error) {
			switch fetched.Add(1) {
			case 1:
				return kafka.Message{
					Topic:   contract.TopicAlertEvent,
					Offset:  10,
					Key:     []byte("k1"),
					Value:   []byte("transient"),
					Headers: []kafka.Header{{Key: obs.TraceparentHeader, Value: []byte("00-fedcba9876543210fedcba9876543210-0123456789abcdef-01")}},
				}, nil
			case 2:
				return kafka.Message{
					Topic:  contract.TopicAlertEvent,
					Offset: 11,
					Key:    []byte("k2"),
					Value:  []byte("poison"),
				}, nil
			default:
				cancel()
				return kafka.Message{}, ctx.Err()
			}
		},
		commitFn: func(_ context.Context, msgs ...kafka.Message) error {
			for _, m := range msgs {
				committed = append(committed, m.Offset)
			}
			return nil
		},
	}

	b := NewConsumerBuilder(nil, nil).
		WithMessageReader(reader).
		WithBackoff(time.Millisecond, 4*time.Millisecond).
		WithDLQ(dlq).
		WithMaxRetries(2).
		WithAutoCommit()

	attempts := map[string]int{}
	var transientTrace string
	b.Run(ctx, func(msgCtx context.Context, m kafka.Message) error {
		val := string(m.Value)
		attempts[val]++
		if val == "transient" {
			transientTrace = obs.TraceFromCtx(msgCtx)
			if attempts[val] < 2 {
				return errors.New("temporary failure")
			}
			return nil
		}
		return errors.New("bad protobuf")
	})

	if attempts["transient"] != 2 || transientTrace != "fedcba9876543210fedcba9876543210" {
		t.Fatalf("transient attempts=%d trace=%q, want 2/fedcba9876543210fedcba9876543210", attempts["transient"], transientTrace)
	}
	if attempts["poison"] != 3 {
		t.Fatalf("poison attempts=%d, want 3 (1 initial + 2 retries)", attempts["poison"])
	}
	if dlq.calls != 2 || len(dlq.payloads) != 1 || dlq.payloads[0] != "poison" || dlq.reasons[0] != "bad protobuf" {
		t.Fatalf("unexpected dlq state: %+v", dlq)
	}
	if len(committed) != 2 || committed[0] != 10 || committed[1] != 11 {
		t.Fatalf("committed offsets=%v, want [10 11]", committed)
	}
}

func TestConsumerBuilderStopsWhenDLQBlockedAndCtxCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	committed := false
	dlq := &fakeDLQ{failFirst: 100}

	var fetched atomic.Int32
	reader := &fakeMessageReader{
		fetchFn: func(ctx context.Context) (kafka.Message, error) {
			if fetched.Add(1) == 1 {
				return kafka.Message{Topic: contract.TopicAlertEvent, Offset: 99, Value: []byte("poison")}, nil
			}
			return kafka.Message{}, ctx.Err()
		},
		commitFn: func(_ context.Context, _ ...kafka.Message) error {
			committed = true
			return nil
		},
	}
	b := NewConsumerBuilder(nil, nil).
		WithMessageReader(reader).
		WithBackoff(time.Millisecond, 2*time.Millisecond).
		WithDLQ(dlq).
		WithMaxRetries(0).
		WithAutoCommit()

	go func() {
		time.Sleep(15 * time.Millisecond)
		cancel()
	}()

	b.Run(ctx, func(context.Context, kafka.Message) error {
		return errors.New("poison")
	})

	if committed {
		t.Fatal("offset must not be committed when DLQ delivery did not succeed")
	}
	if dlq.calls == 0 {
		t.Fatal("expected at least one DLQ attempt")
	}
}

func TestConsumerBuilderNilTypedWriterSafety(t *testing.T) {
	var nilWriter *Writer
	b := NewConsumerBuilder(nil, nil).WithDLQ(nilWriter)
	if b.dlq != nil {
		t.Fatal("typed nil *Writer must not be stored as non-nil DLQWriter")
	}
}

func TestConsumerBuilderWithMessageReaderNilSafety(t *testing.T) {
	var nilKafkaReader *kafka.Reader
	b := NewConsumerBuilder(nil, nil).WithMessageReader(nilKafkaReader)
	if b.reader != nil {
		t.Fatal("typed nil *kafka.Reader must not be stored as non-nil MessageReader")
	}
	// Run with nil reader must return cleanly without panicking.
	b.Run(context.Background(), func(context.Context, kafka.Message) error {
		t.Error("handler must not be invoked when reader is nil")
		return nil
	})
}
