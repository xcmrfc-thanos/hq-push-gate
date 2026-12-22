package repository

import (
	"strings"
	"testing"
	"time"
)

func TestBuildAlertEventInsertMultiValues(t *testing.T) {
	rows := []AlertEventRow{
		{EventID: "e1", RuleID: "r1", Version: 2, Market: "A_SHARE", Symbol: "600519",
			Title: "t1", DetailJSON: "{}", TriggerTS: time.UnixMilli(1700000000000).UnixMilli()},
		{EventID: "e2", RuleID: "r2", Version: 3, Market: "A_SHARE", Symbol: "000001",
			Title: "t2", DetailJSON: "{\"a\":1}", TriggerTS: 1700000001000},
	}
	sqlText, args := buildAlertEventInsert(rows)
	if strings.Count(sqlText, "(?, ?, ?, ?, ?, ?, ?, ?)") != 2 {
		t.Fatalf("expected 2 value groups in one multi-value insert, got %s", sqlText)
	}
	if !strings.Contains(sqlText, "INSERT INTO alert_event_detail") {
		t.Fatalf("unexpected sql: %s", sqlText)
	}
	if len(args) != 16 {
		t.Fatalf("expected 16 args, got %d", len(args))
	}
	if args[0] != "e1" || args[8] != "e2" {
		t.Fatalf("unexpected arg order: %v", args)
	}
	// trigger_at 格式化为 time.DateTime 字符串（第 7、15 个参数）
	if _, err := time.Parse(time.DateTime, args[6].(string)); err != nil {
		t.Fatalf("trigger_at not formatted: %v", err)
	}
	if _, err := time.Parse(time.DateTime, args[14].(string)); err != nil {
		t.Fatalf("trigger_at not formatted: %v", err)
	}
}

func TestBuildAlertEventInsertChunkBoundary(t *testing.T) {
	rows := make([]AlertEventRow, alertEventInsertChunkSize)
	for i := range rows {
		rows[i] = AlertEventRow{EventID: "e", RuleID: "r", TriggerTS: int64(i)}
	}
	sqlText, args := buildAlertEventInsert(rows)
	if strings.Count(sqlText, "(?, ?, ?, ?, ?, ?, ?, ?)") != alertEventInsertChunkSize {
		t.Fatalf("expected %d value groups", alertEventInsertChunkSize)
	}
	if len(args) != alertEventInsertChunkSize*8 {
		t.Fatalf("expected %d args, got %d", alertEventInsertChunkSize*8, len(args))
	}
}
