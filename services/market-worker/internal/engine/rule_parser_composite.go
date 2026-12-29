package engine

import (
	"errors"
	"fmt"
)

func parseCompositeGroup(node map[string]any, depth int, policy BoardLimitPolicy) (parsedNode, error) {
	if depth > maxGroupDepth {
		return parsedNode{}, fmt.Errorf("composite depth exceeds %d", maxGroupDepth)
	}
	hasAll := hasKey(node, "all")
	hasAny := hasKey(node, "any")
	if hasAll == hasAny {
		return parsedNode{}, errors.New("composite group must have exactly one of 'all' or 'any'")
	}
	key := "any"
	if hasAll {
		key = "all"
	}
	items, ok := node[key].([]any)
	if !ok || len(items) == 0 || len(items) > maxGroupItems {
		return parsedNode{}, fmt.Errorf("composite group must have 1..%d items", maxGroupItems)
	}
	arr := make([]any, 0, len(items))
	specs := make([]ConditionSpec, 0, len(items))
	for _, rawChild := range items {
		child, ok := rawChild.(map[string]any)
		if !ok || child == nil {
			return parsedNode{}, errors.New("composite item must be a JSON object")
		}
		var parsed parsedNode
		var err error
		if hasKey(child, "all") || hasKey(child, "any") {
			if hasKey(child, "type") {
				return parsedNode{}, errors.New("composite subgroup must not carry 'type'")
			}
			parsed, err = parseCompositeGroup(child, depth+1, policy)
		} else {
			parsed, err = parseCompositeLeaf(child, policy)
		}
		if err != nil {
			return parsedNode{}, err
		}
		arr = append(arr, parsed.canonical)
		specs = append(specs, parsed.spec)
	}
	return parsedNode{
		spec:      &CompositeSpec{All: hasAll, Children: specs},
		canonical: map[string]any{key: arr},
	}, nil
}

func parseCompositeLeaf(leaf map[string]any, policy BoardLimitPolicy) (parsedNode, error) {
	leafType, _ := leaf["type"].(string)
	var inner parsedNode
	var err error
	switch leafType {
	case "PRICE_ABOVE":
		inner, err = parsePriceAbove(leaf)
	case "PRICE_BELOW":
		inner, err = parsePriceBelow(leaf)
	case "PRICE_RANGE":
		inner, err = parsePriceRange(leaf)
	case "PCT_CHANGE":
		inner, err = parsePctChange(leaf, policy)
	case "VOLUME_ABOVE":
		inner, err = parseVolumeLeaf(leaf, ">")
	case "VOLUME_BELOW":
		inner, err = parseVolumeLeaf(leaf, "<")
	case "AMOUNT_ABOVE":
		inner, err = parseAmountLeaf(leaf)
	case "PCT_RANGE":
		inner, err = parsePctRangeFields(leaf)
	case "AMPLITUDE":
		inner, err = parseAmplitudeFields(leaf)
	case "LIMIT_UP":
		inner, err = parseLimitUpFields(leaf, policy)
	default:
		return parsedNode{}, fmt.Errorf("unsupported composite leaf type: %s", leafType)
	}
	if err != nil {
		return parsedNode{}, err
	}
	inner.canonical["type"] = leafType
	return inner, nil
}

func parseVolumeLeaf(leaf map[string]any, op string) (parsedNode, error) {
	v, err := positiveFloat(leaf, "threshold", maxVolume)
	if err != nil {
		return parsedNode{}, err
	}
	return parsedNode{
		spec:      &IndicatorSpec{Kind: IndicatorVolume, Op: op, PrimaryValue: &v, Policy: DefaultBoardLimitPolicy},
		canonical: map[string]any{"threshold": v},
	}, nil
}

func parseAmountLeaf(leaf map[string]any) (parsedNode, error) {
	v, err := positiveFloat(leaf, "threshold", maxAmount)
	if err != nil {
		return parsedNode{}, err
	}
	return parsedNode{
		spec:      &IndicatorSpec{Kind: IndicatorAmount, Op: ">", PrimaryValue: &v, Policy: DefaultBoardLimitPolicy},
		canonical: map[string]any{"threshold": v},
	}, nil
}
