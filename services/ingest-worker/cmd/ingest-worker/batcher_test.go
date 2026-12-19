package main

import (
	"context"
	"errors"
	"log/slog"
	"testing"

	"github.com/segmentio/kafka-go"
)

func TestBatcherKeepsRowsAndSkipsCommitOnFailure(t *testing.T) {
	fail := true
	writes := 0
	committed := 0
	var seen []int
	b := newBatcher[int](2, "test", slog.Default(),
		func(context.Context, []int) error {
			writes++
			if fail {
				return errors.New("sink down")
			}
			return nil
		}, nil)
	b.Add(1, kafka.Message{Partition: 0, Offset: 1}, "t")
	b.Add(2, kafka.Message{Partition: 1, Offset: 2}, "t")
	commit := func(msgs []kafka.Message) {
		committed += len(msgs)
		for _, m := range msgs {
			seen = append(seen, int(m.Offset))
		}
	}
	if b.Flush(context.Background(), commit) {
		t.Fatal("flush should fail")
	}
	if committed != 0 {
		t.Fatalf("failed flush must not commit offsets, got %d", committed)
	}
	fail = false
	if !b.Flush(context.Background(), commit) {
		t.Fatal("flush should succeed after recovery")
	}
	if committed != 2 || len(seen) != 2 {
		t.Fatalf("expected both offsets committed, got %v", seen)
	}
	if !b.Flush(context.Background(), commit) {
		t.Fatal("empty flush should succeed")
	}
}
