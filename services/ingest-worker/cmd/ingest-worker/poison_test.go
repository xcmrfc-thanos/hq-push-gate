package main

import (
	"context"
	"errors"
	"log/slog"
	"reflect"
	"strconv"
	"testing"

	"github.com/segmentio/kafka-go"
)

type recordingDLQ struct {
	events *[]string
	err    error
}

func (d recordingDLQ) DeadLetterWithErr(_ context.Context, _ string, key, _ []byte, _ string) error {
	if d.err != nil {
		return d.err
	}
	*d.events = append(*d.events, "dlq:"+string(key))
	return nil
}

func recordCommits(events *[]string) func([]kafka.Message) {
	return func(msgs []kafka.Message) {
		for _, m := range msgs {
			*events = append(*events, "commit:"+strconv.FormatInt(m.Offset, 10))
		}
	}
}

func TestHandlePoisonMessageFlushesBufferedBeforeDeadLetterAndCommit(t *testing.T) {
	b := newBatcher[int](10, "test", slog.Default(),
		func(context.Context, []int) error { return nil }, nil)
	var events []string
	commit := recordCommits(&events)
	b.Add(1, kafka.Message{Partition: 0, Offset: 10}, "t")

	ok := handlePoisonMessage(context.Background(), "tick_raw",
		kafka.Message{Partition: 0, Offset: 11, Key: []byte("11")}, errors.New("bad payload"),
		func(ctx context.Context) bool { return b.FlushWithRetry(ctx, commit) },
		recordingDLQ{events: &events}, commit)
	if !ok {
		t.Fatal("poison handling should succeed after flush")
	}
	want := []string{"commit:10", "dlq:11", "commit:11"}
	if !reflect.DeepEqual(events, want) {
		t.Fatalf("event order = %v, want %v", events, want)
	}
}

func TestHandlePoisonMessageFlushFailureSkipsDeadLetterAndCommit(t *testing.T) {
	b := newBatcher[int](10, "test", slog.Default(),
		func(context.Context, []int) error { return errors.New("sink down") }, nil)
	var events []string
	commit := recordCommits(&events)
	b.Add(1, kafka.Message{Partition: 0, Offset: 10}, "t")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	ok := handlePoisonMessage(ctx, "tick_raw",
		kafka.Message{Partition: 0, Offset: 11, Key: []byte("11")}, errors.New("bad payload"),
		func(fctx context.Context) bool { return b.FlushWithRetry(fctx, commit) },
		recordingDLQ{events: &events}, commit)
	if ok {
		t.Fatal("poison handling must fail when buffered flush fails")
	}
	if len(events) != 0 {
		t.Fatalf("flush failure must not dead-letter or commit offsets, got %v", events)
	}
}

func TestHandlePoisonMessageDeadLetterFailureSkipsSourceOffsetCommit(t *testing.T) {
	b := newBatcher[int](10, "test", slog.Default(),
		func(context.Context, []int) error { return nil }, nil)
	var events []string
	commit := recordCommits(&events)
	b.Add(1, kafka.Message{Partition: 0, Offset: 10}, "t")

	ok := handlePoisonMessage(context.Background(), "tick_raw",
		kafka.Message{Partition: 0, Offset: 11, Key: []byte("11")}, errors.New("bad payload"),
		func(ctx context.Context) bool { return b.FlushWithRetry(ctx, commit) },
		recordingDLQ{events: &events, err: errors.New("dlq down")}, commit)
	if ok {
		t.Fatal("poison handling must fail when DLQ publish fails")
	}
	want := []string{"commit:10"}
	if !reflect.DeepEqual(events, want) {
		t.Fatalf("DLQ failure must keep poison offset uncommitted, got events %v, want %v", events, want)
	}
}
