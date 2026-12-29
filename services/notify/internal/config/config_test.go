package config

import (
	"testing"
	"time"
)

func TestSafeNonZeroAntiAbuseDefaults(t *testing.T) {
	for _, k := range []string{
		"NOTIFY_MAIL_DAILY_LIMIT", "NOTIFY_SMS_DAILY_LIMIT",
		"NOTIFY_SMS_USER_DAILY_LIMIT", "NOTIFY_MAIL_USER_DAILY_LIMIT",
	} {
		t.Setenv(k, "")
	}
	cfg := Load()
	if cfg.MailDailyLimit != 5000 || cfg.SmsDailyLimit != 500 ||
		cfg.SmsUserDailyLimit != 20 || cfg.MailUserDailyLimit != 50 {
		t.Fatalf("unexpected defaults: mail=%d sms=%d smsUser=%d mailUser=%d",
			cfg.MailDailyLimit, cfg.SmsDailyLimit, cfg.SmsUserDailyLimit, cfg.MailUserDailyLimit)
	}
	t.Setenv("NOTIFY_SMS_DAILY_LIMIT", "123")
	if got := Load().SmsDailyLimit; got != 123 {
		t.Fatalf("override sms limit=%d, want 123", got)
	}
}

func TestOutboxConfigDefaultsAndOverrides(t *testing.T) {
	for _, k := range []string{
		"NOTIFY_OUTBOX_ENABLED", "NOTIFY_OUTBOX_POLL_INTERVAL",
		"NOTIFY_OUTBOX_BATCH_SIZE", "NOTIFY_OUTBOX_RETENTION",
		"NOTIFY_OUTBOX_CLEANUP_INTERVAL", "NOTIFY_OUTBOX_CLEANUP_BATCH",
	} {
		t.Setenv(k, "")
	}
	cfg := Load()
	if !cfg.OutboxEnabled || cfg.OutboxPollInterval != 500*time.Millisecond ||
		cfg.OutboxBatchSize != 100 || cfg.OutboxRetention != 7*24*time.Hour ||
		cfg.OutboxCleanupInterval != time.Hour || cfg.OutboxCleanupBatch != 1000 {
		t.Fatalf("unexpected outbox defaults: %+v", cfg)
	}
	t.Setenv("NOTIFY_OUTBOX_ENABLED", "false")
	t.Setenv("NOTIFY_OUTBOX_BATCH_SIZE", "250")
	cfg = Load()
	if cfg.OutboxEnabled || cfg.OutboxBatchSize != 250 {
		t.Fatalf("override failed: enabled=%v batch=%d", cfg.OutboxEnabled, cfg.OutboxBatchSize)
	}
}
