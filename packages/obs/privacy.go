// 隐私脱敏工具（规范见 docs/ops/security/compliance-privacy.md）：日志/回调中的邮箱掩码。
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
