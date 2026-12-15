package delivery

import (
	"encoding/json"
	"reflect"
	"slices"
)

// GatewayRouteDiff 描述审批可见的路由结构变化。
type GatewayRouteDiff struct {
	Backend bool               `json:"backend,omitempty"`
	Routing bool               `json:"routing,omitempty"`
	Access  *GatewayAccessDiff `json:"access,omitempty"`
}

type GatewayAccessDiff struct {
	Before    int  `json:"before"`
	After     int  `json:"after"`
	Added     int  `json:"added"`
	Removed   int  `json:"removed"`
	Reordered bool `json:"reordered,omitempty"`
}

func (d GatewayRouteDiff) valid(action string) bool {
	if d.Access == nil {
		return d.Backend || d.Routing
	}
	a := d.Access
	const maxRules = 2 * (3 + maxGatewayRequestRules)
	return a.Before >= 0 && a.Before <= maxRules && a.After >= 0 && a.After <= maxRules &&
		a.Added >= 0 && a.Added <= a.After && a.Removed >= 0 && a.Removed <= a.Before &&
		a.Before-a.Removed == a.After-a.Added && (!a.Reordered || a.Before-a.Removed >= 2) &&
		(a.Added != 0 || a.Removed != 0 || a.Reordered) && (action != "add" || a.Before == 0)
}

func describeGatewayRouteDiff(previous, next gatewayRoute, exists bool) (GatewayRouteDiff, error) {
	before, beforeKnown, err := inspectGatewayHandlers(previous.Handle)
	if err != nil {
		return GatewayRouteDiff{}, err
	}
	after, afterKnown, err := inspectGatewayHandlers(next.Handle)
	if err != nil {
		return GatewayRouteDiff{}, err
	}
	if !afterKnown || exists && !beforeKnown {
		// 受管理路由中的自定义处理器统一计入路由结构变化。
		return GatewayRouteDiff{Routing: true}, nil
	}
	diff := GatewayRouteDiff{
		Backend: !exists || !reflect.DeepEqual(before.proxy, after.proxy),
		Routing: exists && (previous.ID != next.ID || previous.Terminal != next.Terminal || !reflect.DeepEqual(previous.Match, next.Match)),
	}
	if !slices.Equal(before.rules, after.rules) {
		diff.Access = compareGatewayRules(before.rules, after.rules)
	}
	return diff, nil
}

type gatewayHandlers struct {
	proxy map[string]any
	rules []string
}

func inspectGatewayHandlers(handles []map[string]any) (gatewayHandlers, bool, error) {
	n := len(handles)
	if n == 0 || n > 2 || handles[n-1]["handler"] != "reverse_proxy" {
		return gatewayHandlers{}, false, nil
	}
	result := gatewayHandlers{proxy: handles[n-1]}
	if n == 1 {
		return result, true, nil
	}
	if !gatewayGuardHasNoOrigin(handles[0]) {
		return gatewayHandlers{}, false, nil
	}
	// 路由已解码为普通 JSON 值，逐规则比较规范序列，预览不携带规则原文。
	raw, err := json.Marshal(handles[0]["routes"])
	if err != nil {
		return gatewayHandlers{}, false, err
	}
	var rules []json.RawMessage
	if err := json.Unmarshal(raw, &rules); err != nil {
		return gatewayHandlers{}, false, err
	}
	result.rules = make([]string, len(rules))
	for index, rule := range rules {
		result.rules[index] = string(rule)
	}
	return result, true, nil
}

func compareGatewayRules(before, after []string) *GatewayAccessDiff {
	countBefore, countAfter := make(map[string]int, len(before)), make(map[string]int, len(after))
	for _, rule := range before {
		countBefore[rule]++
	}
	for _, rule := range after {
		countAfter[rule]++
	}
	beforeRetained := retainedGatewayRules(before, countAfter)
	afterRetained := retainedGatewayRules(after, countBefore)
	return &GatewayAccessDiff{
		Before: len(before), After: len(after), Added: len(after) - len(afterRetained), Removed: len(before) - len(beforeRetained),
		Reordered: !slices.Equal(beforeRetained, afterRetained),
	}
}

func retainedGatewayRules(rules []string, otherCounts map[string]int) []string {
	retained := make([]string, 0, len(rules))
	for _, rule := range rules {
		if otherCounts[rule] > 0 {
			retained = append(retained, rule)
			otherCounts[rule]--
		}
	}
	return retained
}
