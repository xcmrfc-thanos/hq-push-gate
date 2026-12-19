package main

import (
	"testing"

	"github.com/segmentio/kafka-go"
)

func TestOffsetPendingKeepsMaxOffsetPerPartition(t *testing.T) {
	p := &offsetPending{}
	p.Mark(kafka.Message{Partition: 0, Offset: 10})
	p.Mark(kafka.Message{Partition: 1, Offset: 3})
	p.Mark(kafka.Message{Partition: 0, Offset: 7}) // 低于分区0最高值，忽略
	p.Mark(kafka.Message{Partition: 1, Offset: 20})
	msgs := p.Take()
	if len(msgs) != 2 {
		t.Fatalf("expect 2 partition offsets, got %d: %+v", len(msgs), msgs)
	}
	got := map[int]int64{}
	for _, m := range msgs {
		got[m.Partition] = m.Offset
	}
	if got[0] != 10 || got[1] != 20 {
		t.Fatalf("expect p0=10 p1=20, got %+v", got)
	}
	if len(p.Take()) != 0 {
		t.Fatal("expect empty after Take")
	}
}

func TestOffsetPendingEmptyTake(t *testing.T) {
	p := &offsetPending{}
	if msgs := p.Take(); len(msgs) != 0 {
		t.Fatalf("expect empty on empty pending, got %+v", msgs)
	}
}
