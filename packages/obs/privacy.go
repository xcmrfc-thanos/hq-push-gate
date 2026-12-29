// 隐私脱敏工具（规范见 docs/ops/security/compliance-privacy.md）：日志/回调中的邮箱与手机号掩码。
package obs

import "strings"

// MaskEmail 邮箱脱敏：保留本地部分首字符与域名，例如 alice@example.com -> a***@example.com。
// 非法/空值返回 "***"。
func MaskEmail(email string) string {
	s := strings.TrimSpace(email)
	at := strings.LastIndexByte(s, '@')
	if at <= 0 || at == len(s)-1 || strings.ContainsAny(s, " \t\r\n") {
		return "***"
	}
	local, domain := s[:at], s[at+1:]
	if len(local) <= 1 {
		return "*@" + domain
	}
	return local[:1] + "***@" + domain
}

// MaskPhone 手机号脱敏：保留前 3 位与后 4 位，例如 13812345678 -> 138****5678。
// 长度不足 7 位返回 "***"。
func MaskPhone(phone string) string {
	s := strings.TrimSpace(phone)
	if len(s) < 7 {
		return "***"
	}
	return s[:3] + "****" + s[len(s)-4:]
}

// MaskRecipient 按收件地址形态自动脱敏（含 @ 视为邮箱，否则按手机号处理）。
func MaskRecipient(recipient string) string {
	if strings.Contains(recipient, "@") {
		return MaskEmail(recipient)
	}
	return MaskPhone(recipient)
}
