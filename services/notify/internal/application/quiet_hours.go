package application

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// QuietHours 静默时段配置（冻结契约）：
//
//	{"start":"22:00","end":"08:00","tz":"Asia/Shanghai"}
//
// 支持跨午夜（start > end）；空串/null 表示关闭。
type QuietHours struct {
	Start  string `json:"start"`
	End    string `json:"end"`
	TZ     string `json:"tz"`
	startM int
	endM   int
}

// ParseQuietHours 解析 quiet_hours_json；空/null 返回 (nil, nil)，畸形 JSON 返回错误。
func ParseQuietHours(raw string) (*QuietHours, error) {
	s := strings.TrimSpace(raw)
	if s == "" || strings.EqualFold(s, "null") {
		return nil, nil
	}
	var q QuietHours
	if err := json.Unmarshal([]byte(s), &q); err != nil {
		return nil, fmt.Errorf("parse quiet_hours_json: %w", err)
	}
	if strings.TrimSpace(q.Start) == "" || strings.TrimSpace(q.End) == "" {
		return nil, nil
	}
	startM, err := parseClockMinutes(q.Start)
	if err != nil {
		return nil, fmt.Errorf("quiet_hours start: %w", err)
	}
	endM, err := parseClockMinutes(q.End)
	if err != nil {
		return nil, fmt.Errorf("quiet_hours end: %w", err)
	}
	q.startM, q.endM = startM, endM
	if strings.TrimSpace(q.TZ) == "" {
		q.TZ = "UTC"
	}
	return &q, nil
}

func parseClockMinutes(v string) (int, error) {
	parts := strings.Split(strings.TrimSpace(v), ":")
	if len(parts) < 2 || len(parts) > 3 {
		return 0, fmt.Errorf("invalid HH:MM %q", v)
	}
	h, err := strconv.Atoi(parts[0])
	if err != nil {
		return 0, fmt.Errorf("invalid hour %q", v)
	}
	m, err := strconv.Atoi(parts[1])
	if err != nil {
		return 0, fmt.Errorf("invalid minute %q", v)
	}
	if len(parts) == 3 {
		if sec, serr := strconv.Atoi(parts[2]); serr != nil || sec < 0 || sec > 59 {
			return 0, fmt.Errorf("invalid second %q", v)
		}
	}
	if h == 24 && m == 0 {
		return 24 * 60, nil
	}
	if h < 0 || h > 23 || m < 0 || m > 59 {
		return 0, fmt.Errorf("invalid time %q", v)
	}
	return h*60 + m, nil
}

// Active 判断 now 是否处于静默窗口内（start 含、end 不含；支持跨午夜如 22:00-08:00）。
func (q *QuietHours) Active(now time.Time) bool {
	if q == nil {
		return false
	}
	loc, err := time.LoadLocation(q.TZ)
	if err != nil || loc == nil {
		loc = time.UTC
	}
	t := now.In(loc)
	mins := t.Hour()*60 + t.Minute()
	if q.startM == q.endM {
		return false // 起止相同视为未配置有效窗口
	}
	if q.startM < q.endM {
		return mins >= q.startM && mins < q.endM
	}
	// 跨午夜：例如 22:00-08:00 → [22:00,24:00) ∪ [00:00,08:00)
	return mins >= q.startM || mins < q.endM
}

// InQuietHours 判定给定 quiet_hours_json 在 now 时是否静默；空/畸形配置保守视为不静默。
func InQuietHours(raw string, now time.Time) bool {
	q, err := ParseQuietHours(raw)
	if err != nil || q == nil {
		return false
	}
	return q.Active(now)
}
