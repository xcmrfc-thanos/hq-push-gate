package application

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/segmentio/kafka-go"
)

func TestBatcherCommitsOnlyHighestOffsetPerPartition(t *testing.T) {
	b := NewBatcher[int](100, "test", slog.Default(),
		func(context.Context, []int) error { return nil }, nil)
	for i := int64(1); i <= 50; i++ {
		b.Add(int(i), kafka.Message{Partition: 0, Offset: i}, "t")
		b.Add(int(i), kafka.Message{Partition: 1, Offset: i * 10}, "t")
	}
	var committed []kafka.Message
	if !b.Flush(context.Background(), func(msgs []kafka.Message) {
		committed = append(committed, msgs...)
	}) {
		t.Fatal("flush should succeed")
	}
	if len(committed) != 2 {
		t.Fatalf("expect 2 partition high-water offsets, got %d: %+v", len(committed), committed)
	}
	byPart := map[int]int64{}
	for _, m := range committed {
		byPart[m.Partition] = m.Offset
	}
	if byPart[0] != 50 || byPart[1] != 500 {
		t.Fatalf("unexpected committed offsets: %+v", byPart)
	}
}

func TestBatcherKeepsRowsAndSkipsCommitOnFailure(t *testing.T) {
	fail := true
	committed := map[int]int64{}
	b := NewBatcher[int](2, "test", slog.Default(),
		func(context.Context, []int) error {
			if fail {
				return errors.New("sink down")
			}
			return nil
		}, nil)
	b.Add(1, kafka.Message{Partition: 0, Offset: 1}, "t")
	b.Add(2, kafka.Message{Partition: 1, Offset: 2}, "t")
	commit := func(msgs []kafka.Message) {
		for _, m := range msgs {
			committed[m.Partition] = m.Offset
		}
	}
	if b.Flush(context.Background(), commit) {
		t.Fatal("flush should fail")
	}
	if len(committed) != 0 {
		t.Fatalf("failed flush must not commit offsets, got %+v", committed)
	}
	fail = false
	if !b.Flush(context.Background(), commit) {
		t.Fatal("flush should succeed after recovery")
	}
	if committed[0] != 1 || committed[1] != 2 {
		t.Fatalf("expected both partition offsets committed, got %+v", committed)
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
	b := NewBatcher[int](10, "test", slog.Default(),
		func(context.Context, []int) error {
			once.Do(func() { close(started); <-release })
			return nil
		}, nil)
	b.Add(1, kafka.Message{Partition: 0, Offset: 1}, "t")
	done := make(chan bool, 1)
	go func() {
		done <- b.Flush(context.Background(), func(msgs []kafka.Message) {
			for _, m := range msgs {
				committedOffsets = append(committedOffsets, m.Offset)
			}
		})
	}()
	<-started
	added := make(chan struct{})
	go func() {
		b.Add(2, kafka.Message{Partition: 0, Offset: 2}, "t")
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
	b := NewBatcher[int](10, "test", slog.Default(),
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
	b.Add(1, kafka.Message{Partition: 0, Offset: 1}, "t")
	done := make(chan bool, 1)
	go func() {
		done <- b.Flush(context.Background(), func([]kafka.Message) {})
	}()
	<-started
	b.Add(2, kafka.Message{Partition: 0, Offset: 2}, "t")
	close(release)
	if ok := <-done; ok {
		t.Fatal("first flush should fail")
	}
	var committed []kafka.Message
	if !b.Flush(context.Background(), func(msgs []kafka.Message) {
		committed = append(committed, msgs...)
	}) {
		t.Fatal("recovery flush should succeed")
	}
	if len(got) != 1 || len(got[0]) != 2 || got[0][0] != 1 || got[0][1] != 2 {
		t.Fatalf("expected failed batch + concurrent add preserved in order, got %v", got)
	}
	if len(committed) != 1 || committed[0].Partition != 0 || committed[0].Offset != 2 {
		t.Fatalf("expected highest partition offset 2 committed, got %+v", committed)
	}
}
