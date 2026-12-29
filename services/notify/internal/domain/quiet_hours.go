package domain

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"
)

var tzLocationCache sync.Map // map[string]*time.Location

func loadLocationCached(tz string) *time.Location {
	if tz == "" || tz == "UTC" {
		return time.UTC
	}
	if v, ok := tzLocationCache.Load(tz); ok {
		return v.(*time.Location)
	}
	loc, err := time.LoadLocation(tz)
	if err != nil || loc == nil {
		return time.UTC
	}
	tzLocationCache.Store(tz, loc)
	return loc
}

// QuietHours 静默时段值对象（JSON 契约见 docs/architecture/03-data-and-contracts.md）：
//
//	{"start":"22:00","end":"08:00","tz":"Asia/Shanghai"}
//
// 支持跨午夜窗口（start > end）；空串或 null 表示关闭。
type QuietHours struct {
	Start  string `json:"start"`
	End    string `json:"end"`
	TZ     string `json:"tz"`
	startM int
	endM   int
}

// ParseQuietHours 解析 quiet_hours_json；空串或 null 返回 (nil, nil)，格式错误返回 error。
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

// Active 判断给定时刻是否落在静默窗口内（start 闭区间、end 开区间，支持跨午夜）。
func (q *QuietHours) Active(now time.Time) bool {
	if q == nil {
		return false
	}
	loc := loadLocationCached(q.TZ)
	t := now.In(loc)
	mins := t.Hour()*60 + t.Minute()
	if q.startM == q.endM {
		return false
	}
	if q.startM < q.endM {
		return mins >= q.startM && mins < q.endM
	}
	return mins >= q.startM || mins < q.endM
}

// InQuietHours 判定 quiet_hours_json 在 now 时刻是否处于静默期；空值或非法 JSON 保守视为不静默。
func InQuietHours(raw string, now time.Time) bool {
	q, err := ParseQuietHours(raw)
	if err != nil || q == nil {
		return false
	}
	return q.Active(now)
}
