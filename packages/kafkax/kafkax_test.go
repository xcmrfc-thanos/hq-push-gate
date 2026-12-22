package kafkax

import (
	"testing"

	"github.com/segmentio/kafka-go"

	"github.com/hqpush/gate/packages/contract"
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
