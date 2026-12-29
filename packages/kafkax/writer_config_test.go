package kafkax

import (
	"testing"
	"time"

	"github.com/segmentio/kafka-go"
)

func TestNewWriterProductionDefaults(t *testing.T) {
	w := NewWriter([]string{"localhost:9092"}, nil)
	if w.w.RequiredAcks != kafka.RequireAll {
		t.Fatalf("RequiredAcks=%v, want RequireAll", w.w.RequiredAcks)
	}
	if w.w.Compression != kafka.Snappy {
		t.Fatalf("Compression=%v, want Snappy", w.w.Compression)
	}
	if w.w.BatchSize != 256 || w.w.BatchBytes != 1<<20 {
		t.Fatalf("batch config unexpected: size=%d bytes=%d", w.w.BatchSize, w.w.BatchBytes)
	}
	if w.w.BatchTimeout != time.Millisecond {
		t.Fatalf("BatchTimeout=%v, want 1ms", w.w.BatchTimeout)
	}
}
