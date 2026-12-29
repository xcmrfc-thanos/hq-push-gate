// Package featureflags 提供环境变量驱动的百分比/用户哈希灰度开关（规范见 docs/ops/deploy/feature-flags.md）。
//
// 配置约定：
//   - 环境变量名 = <PREFIX>_<FLAG_NAME 大写，'-'/' .' 转为 '_'>，例如 FF_NOTIFY_IM_DISPATCH；
//   - 取值：on/true/all/enabled => 100%；off/false/none/disabled => 0%；
//     0..100 的整数或 "N%" => 按百分比灰度；非法值回退到代码默认值并记录错误；
//   - 灰度分桶：FNV-1a 64(name + "\x00" + subject) % 10000，同 subject 稳定命中；
//     subject 通常为用户 ID（按用户一致性灰度），空 subject 使用固定桶。
//
// 开关集合创建后不可变（进程内无锁读取），环境变更按重启/滚动发布生效（与配置中心热更新区分）。
package featureflags

import (
	"fmt"
	"hash/fnv"
	"os"
	"strconv"
	"strings"
)

// Rule 解析后的开关规则。
type Rule struct {
	Percent int    // 生效百分比 0..100
	Raw     string // 原始环境变量值（空表示未设置）
}

// Set 一组灰度开关。
type Set struct {
	prefix   string
	defaults map[string]int
	rules    map[string]Rule
	errors   []error
}

// New 从进程环境读取前缀下的开关配置；defaults 为未配置环境变量时的默认百分比（缺省 0）。
func New(prefix string, defaults map[string]int) *Set {
	return NewWithLookup(prefix, defaults, os.LookupEnv)
}

// NewWithLookup 同 New，但由调用方提供环境查询函数（测试/配置注入）。
func NewWithLookup(prefix string, defaults map[string]int, lookup func(string) (string, bool)) *Set {
	s := &Set{
		prefix:   strings.ToUpper(strings.TrimSpace(prefix)),
		defaults: make(map[string]int, len(defaults)),
		rules:    make(map[string]Rule, len(defaults)),
	}
	for name, pct := range defaults {
		name = canonicalName(name)
		if pct < 0 {
			pct = 0
		}
		if pct > 100 {
			pct = 100
		}
		s.defaults[name] = pct
		s.rules[name] = Rule{Percent: pct}
	}
	if lookup == nil {
		return s
	}
	for name := range s.defaults {
		envKey := s.envKey(name)
		raw, ok := lookup(envKey)
		if !ok || strings.TrimSpace(raw) == "" {
			continue
		}
		pct, err := ParsePercentage(raw)
		if err != nil {
			s.errors = append(s.errors, fmt.Errorf("%s: %w", envKey, err))
			continue
		}
		s.rules[name] = Rule{Percent: pct, Raw: strings.TrimSpace(raw)}
	}
	return s
}

func canonicalName(name string) string {
	return strings.ToLower(strings.TrimSpace(name))
}

func (s *Set) envKey(name string) string {
	replacer := strings.NewReplacer("-", "_", ".", "_", " ", "_")
	key := strings.ToUpper(replacer.Replace(name))
	if s.prefix == "" {
		return key
	}
	return s.prefix + "_" + key
}

// ParsePercentage 解析开关取值。
func ParsePercentage(raw string) (int, error) {
	v := strings.ToLower(strings.TrimSpace(raw))
	switch v {
	case "on", "true", "all", "enabled":
		return 100, nil
	case "off", "false", "none", "disabled":
		return 0, nil
	}
	hadPct := strings.HasSuffix(v, "%")
	if hadPct {
		v = strings.TrimSpace(strings.TrimSuffix(v, "%"))
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return 0, fmt.Errorf("invalid flag value %q (want on/off/0-100 or N%%)", raw)
	}
	if n < 0 || n > 100 {
		return 0, fmt.Errorf("flag percentage %d out of range [0,100]", n)
	}
	return n, nil
}

// Errors 返回加载期间非法配置（已回退默认值，不阻塞启动）。
func (s *Set) Errors() []error {
	if s == nil {
		return nil
	}
	out := make([]error, len(s.errors))
	copy(out, s.errors)
	return out
}

// Rule 查询指定开关当前规则；未知开关返回 0%。
func (s *Set) Rule(name string) Rule {
	if s == nil {
		return Rule{}
	}
	return s.rules[canonicalName(name)]
}

// Percent 返回指定开关生效百分比（未知开关 0）。
func (s *Set) Percent(name string) int {
	return s.Rule(name).Percent
}

// Enabled 判断开关对 subject 是否开启（百分比灰度按 subject 稳定哈希）。
func (s *Set) Enabled(name, subject string) bool {
	if s == nil {
		return false
	}
	pct := s.Percent(name)
	if pct >= 100 {
		return true
	}
	if pct <= 0 {
		return false
	}
	return Bucket(name, subject) < pct*100
}

// Bucket 计算稳定分桶（0..9999）：flag 名 + subject 的 FNV-1a 64。
func Bucket(name, subject string) int {
	h := fnv.New64a()
	_, _ = h.Write([]byte(canonicalName(name)))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(subject))
	return int(h.Sum64() % 10000)
}
