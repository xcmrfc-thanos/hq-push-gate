package engine

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"
)

const (
	maxPrice      = 1_000_000.0
	maxPct        = 100.0
	maxVolume     = 1e12
	maxAmount     = 1e15
	maxGroupDepth = 2
	maxGroupItems = 10
	minWindowSec  = 5
	maxWindowSec  = 3600
)

// ParsedCondition 已校验并编译的规则条件产物（不可变 AST、生命周期策略与规范 JSON 对象）。
type ParsedCondition struct {
	Spec      ConditionSpec
	Lifecycle LifecyclePolicy
	Canonical map[string]any
}

// CanonicalJSON 返回规范化后的 JSON 字符串。
func (p *ParsedCondition) CanonicalJSON() (string, error) {
	b, err := json.Marshal(p.Canonical)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

type parsedNode struct {
	spec      ConditionSpec
	canonical map[string]any
}

// ParseCondition 使用默认 A 股板块策略校验并编译实时规则 JSON 条件。
func ParseCondition(ruleType, rawJSON string) (*ParsedCondition, error) {
	return ParseConditionWithPolicy(ruleType, rawJSON, DefaultBoardLimitPolicy)
}

// ParseConditionWithPolicy 使用自定义板块涨跌停策略校验并编译实时规则 JSON 条件。
func ParseConditionWithPolicy(ruleType, rawJSON string, policy BoardLimitPolicy) (*ParsedCondition, error) {
	if strings.TrimSpace(ruleType) == "" {
		return nil, errors.New("ruleType required")
	}
	obj, err := decodeJSONObject(rawJSON)
	if err != nil {
		return nil, err
	}
	return ParseConditionMap(ruleType, obj, policy)
}

// ParseConditionMap 校验并编译已解码的 JSON 对象条件（等价于 Java ConditionParser.parse）。
func ParseConditionMap(ruleType string, raw map[string]any, policy BoardLimitPolicy) (*ParsedCondition, error) {
	if policy == nil {
		policy = DefaultBoardLimitPolicy
	}
	if strings.TrimSpace(ruleType) == "" {
		return nil, errors.New("ruleType required")
	}
	if raw == nil {
		return nil, errors.New("condition must be a JSON object")
	}
	if _, hasType := raw["type"]; hasType {
		return nil, errors.New("condition must not carry 'type' (RuleMsg.ruleType is authoritative)")
	}
	indStr, _ := raw["indicator"].(string)
	isComposite := ruleType == "INDICATOR" && indStr == "COMPOSITE"
	if !isComposite && (hasKey(raw, "all") || hasKey(raw, "any")) {
		return nil, errors.New("groups ('all'/'any') are only allowed under INDICATOR/COMPOSITE")
	}

	var body parsedNode
	var err error
	switch ruleType {
	case "PRICE_ABOVE":
		body, err = parsePriceAbove(raw)
	case "PRICE_BELOW":
		body, err = parsePriceBelow(raw)
	case "PRICE_RANGE":
		body, err = parsePriceRange(raw)
	case "PCT_CHANGE":
		body, err = parsePctChange(raw, policy)
	case "INDICATOR":
		body, err = parseIndicator(raw, policy)
	default:
		return nil, fmt.Errorf("unknown ruleType: %s", ruleType)
	}
	if err != nil {
		return nil, err
	}

	lifecycle, err := parseOverlay(raw, body.canonical)
	if err != nil {
		return nil, err
	}
	return &ParsedCondition{
		Spec:      body.spec,
		Lifecycle: lifecycle,
		Canonical: body.canonical,
	}, nil
}

func decodeJSONObject(rawJSON string) (map[string]any, error) {
	if strings.TrimSpace(rawJSON) == "" {
		return nil, errors.New("condition required")
	}
	dec := json.NewDecoder(bytes.NewBufferString(rawJSON))
	dec.UseNumber()
	var val any
	if err := dec.Decode(&val); err != nil {
		return nil, errors.New("condition is not valid JSON")
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return nil, errors.New("condition is not valid JSON")
	}
	obj, ok := val.(map[string]any)
	if !ok || obj == nil {
		return nil, errors.New("condition must be a JSON object")
	}
	return obj, nil
}

func parsePriceAbove(c map[string]any) (parsedNode, error) {
	v, err := positiveFloat(c, "threshold", maxPrice)
	if err != nil {
		return parsedNode{}, err
	}
	return parsedNode{
		spec:      &PriceSpec{Mode: PriceModeAbove, Low: v, High: v},
		canonical: map[string]any{"threshold": v},
	}, nil
}

func parsePriceBelow(c map[string]any) (parsedNode, error) {
	v, err := positiveFloat(c, "threshold", maxPrice)
	if err != nil {
		return parsedNode{}, err
	}
	return parsedNode{
		spec:      &PriceSpec{Mode: PriceModeBelow, Low: v, High: v},
		canonical: map[string]any{"threshold": v},
	}, nil
}

func parsePriceRange(c map[string]any) (parsedNode, error) {
	low, okLo := floatField(c, "low")
	high, okHi := floatField(c, "high")
	if !okLo || !okHi || low <= 0 || high > maxPrice || low >= high {
		return parsedNode{}, fmt.Errorf("range must satisfy 0 < low < high <= %.0f", maxPrice)
	}
	return parsedNode{
		spec:      &PriceSpec{Mode: PriceModeRange, Low: low, High: high},
		canonical: map[string]any{"low": low, "high": high},
	}, nil
}

func parsePctChange(c map[string]any, policy BoardLimitPolicy) (parsedNode, error) {
	limitOn := false
	if rawLimit, exists := c["limit"]; exists {
		b, ok := rawLimit.(bool)
		if !ok {
			return parsedNode{}, errors.New("limit must be boolean")
		}
		limitOn = b
	}
	stPresent := false
	stVal := false
	if rawST, exists := c["st"]; exists {
		b, ok := rawST.(bool)
		if !ok {
			return parsedNode{}, errors.New("st must be boolean")
		}
		stPresent = true
		stVal = b
	}

	var threshold *float64
	if rawT, exists := c["threshold"]; !exists {
		if !limitOn {
			return parsedNode{}, fmt.Errorf("threshold must be non-zero with |threshold| <= %.0f", maxPct)
		}
	} else {
		tv, ok := asFloat(rawT)
		if !ok || tv == 0 || math.Abs(tv) > maxPct {
			return parsedNode{}, fmt.Errorf("threshold must be non-zero with |threshold| <= %.0f", maxPct)
		}
		threshold = &tv
	}

	direction, err := allowedStringOrEmpty(c, "direction", "up", "down", "both")
	if err != nil {
		return parsedNode{}, err
	}
	if threshold != nil && *threshold < 0 {
		if direction == "up" {
			return parsedNode{}, errors.New("negative threshold conflicts with direction='up'")
		}
		direction = "down"
		pos := -*threshold
		threshold = &pos
	}
	if limitOn && direction != "up" && direction != "down" {
		return parsedNode{}, errors.New("limit=true requires explicit direction 'up' or 'down'")
	}

	windowSec, hasWindow, err := parseWindowSec(c)
	if err != nil {
		return parsedNode{}, err
	}

	out := map[string]any{}
	if threshold != nil {
		out["threshold"] = *threshold
	}
	if direction != "" {
		out["direction"] = direction
	}
	if limitOn {
		out["limit"] = true
		if stPresent {
			out["st"] = stVal
		}
	}
	if hasWindow {
		out["window_sec"] = windowSec
	}

	effectiveDir := direction
	if effectiveDir == "" {
		effectiveDir = "both"
	}
	return parsedNode{
		spec: &PctChangeSpec{
			Threshold: threshold,
			Direction: effectiveDir,
			Limit:     limitOn,
			ST:        limitOn && stVal,
			WindowSec: windowSec,
			Policy:    policy,
		},
		canonical: out,
	}, nil
}

func parseWindowSec(c map[string]any) (int, bool, error) {
	rawWS, exists := c["window_sec"]
	if !exists {
		return 0, false, nil
	}
	ws, ok := asInt64Exact(rawWS)
	if !ok || ws < minWindowSec || ws > maxWindowSec {
		return 0, false, fmt.Errorf("window_sec must be an integer in %d..%d", minWindowSec, maxWindowSec)
	}
	return int(ws), true, nil
}

func parseIndicator(c map[string]any, policy BoardLimitPolicy) (parsedNode, error) {
	ind, _ := c["indicator"].(string)
	switch ind {
	case "VOLUME":
		return parseVolumeIndicator(c)
	case "AMOUNT":
		return parseAmountIndicator(c)
	case "PCT_RANGE":
		inner, err := parsePctRangeFields(c)
		if err != nil {
			return parsedNode{}, err
		}
		inner.canonical["indicator"] = "PCT_RANGE"
		return inner, nil
	case "AMPLITUDE":
		inner, err := parseAmplitudeFields(c)
		if err != nil {
			return parsedNode{}, err
		}
		inner.canonical["indicator"] = "AMPLITUDE"
		return inner, nil
	case "LIMIT_UP":
		inner, err := parseLimitUpFields(c, policy)
		if err != nil {
			return parsedNode{}, err
		}
		inner.canonical["indicator"] = "LIMIT_UP"
		return inner, nil
	case "COMPOSITE":
		inner, err := parseCompositeGroup(c, 1, policy)
		if err != nil {
			return parsedNode{}, err
		}
		inner.canonical["indicator"] = "COMPOSITE"
		return inner, nil
	default:
		return parsedNode{}, fmt.Errorf("unsupported realtime indicator: %s", ind)
	}
}

func parseVolumeIndicator(c map[string]any) (parsedNode, error) {
	op, _ := c["op"].(string)
	if op != ">" && op != "<" {
		return parsedNode{}, errors.New("VOLUME only supports op '>' or '<'")
	}
	v, err := positiveFloat(c, "value", maxVolume)
	if err != nil {
		return parsedNode{}, err
	}
	return parsedNode{
		spec:      &IndicatorSpec{Kind: IndicatorVolume, Op: op, PrimaryValue: &v, Policy: DefaultBoardLimitPolicy},
		canonical: map[string]any{"indicator": "VOLUME", "op": op, "value": v},
	}, nil
}

func parseAmountIndicator(c map[string]any) (parsedNode, error) {
	op, _ := c["op"].(string)
	if op != ">" {
		return parsedNode{}, errors.New("AMOUNT only supports op '>'")
	}
	v, err := positiveFloat(c, "value", maxAmount)
	if err != nil {
		return parsedNode{}, err
	}
	return parsedNode{
		spec:      &IndicatorSpec{Kind: IndicatorAmount, Op: ">", PrimaryValue: &v, Policy: DefaultBoardLimitPolicy},
		canonical: map[string]any{"indicator": "AMOUNT", "op": ">", "value": v},
	}, nil
}

func parsePctRangeFields(c map[string]any) (parsedNode, error) {
	lo, okLo := floatField(c, "low_pct")
	hi, okHi := floatField(c, "high_pct")
	if !okLo || !okHi || lo < -maxPct || hi > maxPct || lo >= hi {
		return parsedNode{}, errors.New("pct_range must satisfy -100 <= low_pct < high_pct <= 100")
	}
	dir, err := allowedStringOrEmpty(c, "direction", "up", "down", "both")
	if err != nil {
		return parsedNode{}, err
	}
	if dir == "up" && hi <= 0 {
		return parsedNode{}, errors.New("pct_range direction='up' requires high_pct > 0")
	}
	if dir == "down" && lo >= 0 {
		return parsedNode{}, errors.New("pct_range direction='down' requires low_pct < 0")
	}
	out := map[string]any{"low_pct": lo, "high_pct": hi}
	if dir != "" {
		out["direction"] = dir
	}
	effDir := dir
	if effDir == "" {
		effDir = "both"
	}
	return parsedNode{
		spec: &IndicatorSpec{
			Kind:           IndicatorPctRange,
			PrimaryValue:   &lo,
			SecondaryValue: hi,
			Direction:      effDir,
			Policy:         DefaultBoardLimitPolicy,
		},
		canonical: out,
	}, nil
}

func parseAmplitudeFields(c map[string]any) (parsedNode, error) {
	if hasKey(c, "threshold") {
		return parsedNode{}, errors.New("AMPLITUDE uses canonical field 'value', not 'threshold'")
	}
	op, _ := c["op"].(string)
	if op != ">" {
		return parsedNode{}, errors.New("AMPLITUDE only supports op '>'")
	}
	v, err := positiveFloat(c, "value", maxPct)
	if err != nil {
		return parsedNode{}, err
	}
	return parsedNode{
		spec:      &IndicatorSpec{Kind: IndicatorAmplitude, Op: ">", PrimaryValue: &v, Policy: DefaultBoardLimitPolicy},
		canonical: map[string]any{"op": ">", "value": v},
	}, nil
}

func parseLimitUpFields(c map[string]any, policy BoardLimitPolicy) (parsedNode, error) {
	var threshold *float64
	if hasKey(c, "threshold") {
		v, err := positiveFloat(c, "threshold", maxPct)
		if err != nil {
			return parsedNode{}, err
		}
		threshold = &v
	}
	if hasKey(c, "value") {
		vv, err := positiveFloat(c, "value", maxPct)
		if err != nil {
			return parsedNode{}, err
		}
		if threshold != nil && *threshold != vv {
			return parsedNode{}, errors.New("threshold and value must match for LIMIT_UP")
		}
		threshold = &vv
	}
	out := map[string]any{}
	if threshold != nil {
		out["threshold"] = *threshold
	}
	stVal := false
	if rawST, exists := c["st"]; exists {
		b, ok := rawST.(bool)
		if !ok {
			return parsedNode{}, errors.New("st must be boolean")
		}
		stVal = b
		out["st"] = stVal
	}
	return parsedNode{
		spec: &IndicatorSpec{
			Kind:         IndicatorLimitUp,
			PrimaryValue: threshold,
			ST:           stVal,
			Policy:       policy,
		},
		canonical: out,
	}, nil
}

func parseOverlay(c, out map[string]any) (LifecyclePolicy, error) {
	onceVal := false
	if rawOnce, exists := c["once"]; exists {
		b, ok := rawOnce.(bool)
		if !ok {
			return LifecyclePolicy{}, errors.New("once must be boolean")
		}
		if b {
			onceVal = true
			out["once"] = true
		}
	}
	session, err := allowedStringOrEmpty(c, "session", "open", "close", "all")
	if err != nil {
		return LifecyclePolicy{}, err
	}
	if session != "" {
		out["session"] = session
	} else {
		session = "all"
	}
	var expireAt int64
	if rawExp, exists := c["expire_at"]; exists {
		v, ok := asInt64Exact(rawExp)
		if !ok || v < 1 {
			return LifecyclePolicy{}, errors.New("expire_at must be epoch millis >= 1")
		}
		expireAt = v
		out["expire_at"] = expireAt
	}
	return LifecyclePolicy{Once: onceVal, Session: session, ExpireAtMs: expireAt}, nil
}

func hasKey(m map[string]any, k string) bool {
	_, ok := m[k]
	return ok
}

func positiveFloat(c map[string]any, field string, maxVal float64) (float64, error) {
	v, ok := floatField(c, field)
	if !ok || v <= 0 || v > maxVal {
		return 0, fmt.Errorf("%s must be a number in (0, %.0f]", field, maxVal)
	}
	return v, nil
}

func floatField(c map[string]any, field string) (float64, bool) {
	v, exists := c[field]
	if !exists {
		return 0, false
	}
	return asFloat(v)
}

func asFloat(v any) (float64, bool) {
	switch n := v.(type) {
	case json.Number:
		f, err := strconv.ParseFloat(string(n), 64)
		return f, err == nil && isFinite(f)
	case float64:
		return n, isFinite(n)
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	default:
		return 0, false
	}
}

func asInt64Exact(v any) (int64, bool) {
	switch n := v.(type) {
	case json.Number:
		s := string(n)
		if strings.ContainsAny(s, ".eE") {
			return 0, false
		}
		iv, err := strconv.ParseInt(s, 10, 64)
		return iv, err == nil
	case int:
		return int64(n), true
	case int64:
		return n, true
	default:
		return 0, false
	}
}

func allowedStringOrEmpty(c map[string]any, field string, allowed ...string) (string, error) {
	v, exists := c[field]
	if !exists {
		return "", nil
	}
	s, ok := v.(string)
	if !ok {
		return "", fmt.Errorf("%s must be one of: %s", field, strings.Join(allowed, "/"))
	}
	for _, a := range allowed {
		if s == a {
			return s, nil
		}
	}
	return "", fmt.Errorf("%s must be one of: %s", field, strings.Join(allowed, "/"))
}
