package application

import (
	"context"
	"errors"
	"log/slog"
	"reflect"
	"strconv"
	"testing"
	"time"

	"github.com/segmentio/kafka-go"
)

type stubSink[T any] struct {
	fail bool
	rows []T
}

func (s *stubSink[T]) Name() string { return "stub_sink" }
func (s *stubSink[T]) Write(_ context.Context, rows []T) error {
	if s.fail {
		return errors.New("sink down")
	}
	s.rows = append(s.rows, rows...)
	return nil
}

type flakyDLQ struct {
	events   *[]string
	failLeft int
}

func (d *flakyDLQ) DeadLetterWithErr(_ context.Context, _ string, key, _ []byte, _ string) error {
	if d.failLeft > 0 {
		d.failLeft--
		return errors.New("dlq unavailable")
	}
	*d.events = append(*d.events, "dlq:"+string(key))
	return nil
}

func TestNewBatchPipelineGuardsNonPositiveFlushInterval(t *testing.T) {
	p := NewBatchPipeline(BatchPipelineConfig[int]{
		FlushInterval: 0,
		Sink:          &stubSink[int]{},
	})
	if p.cfg.FlushInterval <= 0 {
		t.Fatalf("FlushInterval=%v must default to positive duration", p.cfg.FlushInterval)
	}
	pNeg := NewBatchPipeline(BatchPipelineConfig[int]{
		FlushInterval: -5 * time.Second,
		Sink:          &stubSink[int]{},
	})
	if pNeg.cfg.FlushInterval <= 0 {
		t.Fatalf("negative FlushInterval=%v must default to positive duration", pNeg.cfg.FlushInterval)
	}
}

func TestPoisonMessageFlushesBufferThenCommitsOnlyAfterDLQSucceeds(t *testing.T) {
	var events []string
	commit := func(msgs []kafka.Message) {
		for _, m := range msgs {
			events = append(events, "commit:"+strconv.FormatInt(m.Offset, 10))
		}
	}
	sink := &stubSink[int]{}
	p := NewBatchPipeline(BatchPipelineConfig[int]{
		Topic:     "tick_raw",
		BatchSize: 10,
		Decode: func(raw []byte) (int, string, error) {
			if string(raw) == "bad" {
				return 0, "", errors.New("bad payload")
			}
			return 1, "trace-1", nil
		},
		Sink: sink,
		Log:  slog.Default(),
	})
	batcher := p.newBatcher()
	var poisonMsg kafka.Message

	if err := p.handleMessage(context.Background(), kafka.Message{Partition: 0, Offset: 10, Value: []byte("ok")}, batcher, commit, &poisonMsg); err != nil {
		t.Fatalf("valid message failed: %v", err)
	}
	err := p.handleMessage(context.Background(), kafka.Message{Partition: 0, Offset: 11, Key: []byte("11"), Value: []byte("bad")}, batcher, commit, &poisonMsg)
	if err == nil {
		t.Fatal("poison message must return decode error for ConsumerBuilder DLQ delivery")
	}

	dlq := &poisonCommitDLQ{
		inner:   &flakyDLQ{events: &events, failLeft: 1},
		commit:  commit,
		current: func() kafka.Message { return poisonMsg },
	}
	// 首次 DLQ 失败不得提交毒丸位移。
	if derr := dlq.DeadLetterWithErr(context.Background(), "tick_raw", poisonMsg.Key, poisonMsg.Value, err.Error()); derr == nil {
		t.Fatal("expected first DLQ attempt to fail")
	}
	if !reflect.DeepEqual(events, []string{"commit:10"}) {
		t.Fatalf("events after DLQ failure = %v, want [commit:10]", events)
	}
	// 重试成功后立即提交毒丸位移。
	if derr := dlq.DeadLetterWithErr(context.Background(), "tick_raw", poisonMsg.Key, poisonMsg.Value, err.Error()); derr != nil {
		t.Fatalf("second DLQ attempt should succeed: %v", derr)
	}
	want := []string{"commit:10", "dlq:11", "commit:11"}
	if !reflect.DeepEqual(events, want) {
		t.Fatalf("events = %v, want %v", events, want)
	}
}

func TestPoisonMessageFlushCanceledSkipsCommit(t *testing.T) {
	var events []string
	commit := func(msgs []kafka.Message) {
		for _, m := range msgs {
			events = append(events, "commit:"+strconv.FormatInt(m.Offset, 10))
		}
	}
	sink := &stubSink[int]{fail: true}
	p := NewBatchPipeline(BatchPipelineConfig[int]{
		Topic:     "tick_raw",
		BatchSize: 10,
		Decode: func([]byte) (int, string, error) {
			return 0, "", errors.New("bad payload")
		},
		Sink: sink,
		Log:  slog.Default(),
	})
	batcher := p.newBatcher()
	batcher.Add(1, kafka.Message{Partition: 0, Offset: 10}, "t")

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var poisonMsg kafka.Message
	err := p.handleMessage(ctx, kafka.Message{Partition: 0, Offset: 11, Value: []byte("bad")}, batcher, commit, &poisonMsg)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err=%v want context.Canceled", err)
	}
	if len(events) != 0 {
		t.Fatalf("canceled flush must not commit, got %v", events)
	}
}
