package config

import "testing"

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
