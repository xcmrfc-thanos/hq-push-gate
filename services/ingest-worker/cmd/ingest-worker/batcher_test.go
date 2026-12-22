package main

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"testing"
	"time"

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

func TestBatcherFlushReleasesLockDuringWrite(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	var committedOffsets []int64
	b := newBatcher[int](10, "test", slog.Default(),
		func(context.Context, []int) error {
			once.Do(func() { close(started); <-release })
			return nil
		}, nil)
	b.Add(1, kafka.Message{Offset: 1}, "t")
	done := make(chan bool, 1)
	go func() {
		done <- b.Flush(context.Background(), func(msgs []kafka.Message) {
			for _, m := range msgs {
				committedOffsets = append(committedOffsets, m.Offset)
			}
		})
	}()
	<-started
	// Add 在 write 阻塞期间不应被 Flush 的锁阻塞
	added := make(chan struct{})
	go func() {
		b.Add(2, kafka.Message{Offset: 2}, "t")
		close(added)
	}()
	select {
	case <-added:
	case <-time.After(time.Second):
		t.Fatal("Add blocked while Flush was writing outside lock")
	}
	close(release)
	if ok := <-done; !ok {
		t.Fatal("flush should succeed")
	}
	if len(committedOffsets) != 1 || committedOffsets[0] != 1 {
		t.Fatalf("first flush should only commit first batch, got %v", committedOffsets)
	}
	if !b.Flush(context.Background(), func(msgs []kafka.Message) {
		for _, m := range msgs {
			committedOffsets = append(committedOffsets, m.Offset)
		}
	}) {
		t.Fatal("second flush should succeed")
	}
	if len(committedOffsets) != 2 || committedOffsets[1] != 2 {
		t.Fatalf("second flush should commit concurrently added message, got %v", committedOffsets)
	}
}

func TestBatcherFailurePreservesConcurrentAddsInOrder(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	attempt := 0
	var got [][]int
	b := newBatcher[int](10, "test", slog.Default(),
		func(_ context.Context, rows []int) error {
			attempt++
			if attempt == 1 {
				close(started)
				<-release
				return errors.New("sink down")
			}
			got = append(got, append([]int(nil), rows...))
			return nil
		}, nil)
	b.Add(1, kafka.Message{Offset: 1}, "t")
	done := make(chan bool, 1)
	go func() {
		done <- b.Flush(context.Background(), func([]kafka.Message) {})
	}()
	<-started
	b.Add(2, kafka.Message{Offset: 2}, "t")
	close(release)
	if ok := <-done; ok {
		t.Fatal("first flush should fail")
	}
	var committed []int64
	if !b.Flush(context.Background(), func(msgs []kafka.Message) {
		for _, m := range msgs {
			committed = append(committed, m.Offset)
		}
	}) {
		t.Fatal("recovery flush should succeed")
	}
	if len(got) != 1 || len(got[0]) != 2 || got[0][0] != 1 || got[0][1] != 2 {
		t.Fatalf("expected failed batch + concurrent add preserved in order, got %v", got)
	}
	if len(committed) != 2 || committed[0] != 1 || committed[1] != 2 {
		t.Fatalf("expected both message offsets committed, got %v", committed)
	}
}
