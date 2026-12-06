package kubernetes

import (
	"encoding/json"
	"testing"

	"with-cloud-manager/internal/provider"
)

func TestDrainSelectorSemantics(t *testing.T) {
	tests := []struct {
		name     string
		selector *drainSelector
		labels   map[string]string
		want     bool
	}{
		{name: "nil"},
		{name: "empty", selector: &drainSelector{}, want: true},
		{name: "missing empty label", selector: &drainSelector{MatchLabels: map[string]string{"zone": ""}}},
		{name: "present empty label", selector: &drainSelector{MatchLabels: map[string]string{"zone": ""}},
			labels: map[string]string{"zone": ""}, want: true},
		{name: "in matches", selector: &drainSelector{MatchExpressions: []drainExpression{{Key: "zone", Operator: "In", Values: []string{"dev"}}}},
			labels: map[string]string{"zone": "dev"}, want: true},
		{name: "not in accepts absence", selector: &drainSelector{MatchExpressions: []drainExpression{{Key: "zone", Operator: "NotIn", Values: []string{"dev"}}}}, want: true},
		{name: "not in rejects value", selector: &drainSelector{MatchExpressions: []drainExpression{{Key: "zone", Operator: "NotIn", Values: []string{"dev"}}}},
			labels: map[string]string{"zone": "dev"}},
		{name: "exists rejects absence", selector: &drainSelector{MatchExpressions: []drainExpression{{Key: "zone", Operator: "Exists"}}}},
		{name: "does not exist accepts absence", selector: &drainSelector{MatchExpressions: []drainExpression{{Key: "zone", Operator: "DoesNotExist"}}}, want: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if !tc.selector.valid() || tc.selector.matches(tc.labels) != tc.want {
				t.Fatalf("unexpected selector result, want %t", tc.want)
			}
		})
	}
	for _, invalid := range []drainExpression{
		{Key: "zone", Operator: "Unknown"},
		{Key: "zone", Operator: "In"},
		{Key: "zone", Operator: "Exists", Values: []string{"dev"}},
	} {
		if (&drainSelector{MatchExpressions: []drainExpression{invalid}}).valid() {
			t.Errorf("accepted malformed expression: %+v", invalid)
		}
	}
}

func TestDrainBudgetOverlapAndStalenessPreserveAllowance(t *testing.T) {
	var first drainBudget
	first.Metadata.Generation = 4
	first.Status.ObservedGeneration = 3
	first.Status.DisruptionsAllowed = 1
	first.Spec.Selector = &drainSelector{}
	policies := []drainBudget{first, first}
	var pod drainPod
	if pass, got := reserveDrainBudget(policies, &pod); pass || got != "overlapping_disruption_budgets" {
		t.Fatalf("overlap result: %s", got)
	}
	policies = policies[:1]
	if pass, got := reserveDrainBudget(policies, &pod); pass || got != "disruption_budget_stale" {
		t.Fatalf("stale status result: %s", got)
	}
	policies[0].Status.ObservedGeneration = 4
	if pass, got := reserveDrainBudget(policies, &pod); !pass || got != "" {
		t.Fatalf("fresh budget did not allow one pod: %s", got)
	}
	if pass, got := reserveDrainBudget(policies, &pod); pass || got != "disruption_budget_exhausted" {
		t.Fatalf("second pod was not held: %s", got)
	}
}

func TestDrainBudgetUnhealthyEvictionPolicy(t *testing.T) {
	const (
		ready       = `{"phase":"Running","conditions":[{"type":"Ready","status":"True"}]}`
		unready     = `{"phase":"Running","conditions":[{"type":"Ready","status":"False"}]}`
		unknown     = `{"phase":"Unknown","conditions":[{"type":"Ready","status":"False"}]}`
		duplicate   = `{"phase":"Running","conditions":[{"type":"Ready","status":"False"},{"type":"Ready","status":"False"}]}`
		always      = "unhealthy_eviction_always_allow"
		healthy     = "unhealthy_eviction_healthy_budget"
		exhausted   = "disruption_budget_exhausted"
		stale       = "disruption_budget_stale"
		unspecified = `{"phase":"Running"}`
	)
	for _, tc := range []struct {
		name, status, policy, reason string
		current, desired             *int32
		stale, overlap, allowed      bool
	}{
		{name: "always unready", status: unready, policy: provider.DisruptionAlwaysAllow, allowed: true, reason: always},
		{name: "always ready", status: ready, policy: provider.DisruptionAlwaysAllow, reason: exhausted},
		{name: "always spec independent of counters", status: unready, policy: provider.DisruptionAlwaysAllow, stale: true, allowed: true, reason: always},
		{name: "always missing ready", status: unspecified, policy: provider.DisruptionAlwaysAllow, allowed: true, reason: always},
		{name: "always malformed ready", status: duplicate, policy: provider.DisruptionAlwaysAllow, reason: exhausted},
		{name: "always unknown phase", status: unknown, policy: provider.DisruptionAlwaysAllow, reason: exhausted},
		{name: "always overlapping", status: unready, policy: provider.DisruptionAlwaysAllow, overlap: true, reason: "overlapping_disruption_budgets"},
		{name: "default target satisfied", status: unready, current: new(int32(1)), desired: new(int32(1)), allowed: true, reason: healthy},
		{name: "default target unmet", status: unready, current: new(int32(0)), desired: new(int32(1)), reason: exhausted},
		{name: "default target zero", status: unready, current: new(int32(1)), desired: new(int32(0)), reason: exhausted},
		{name: "default missing counters", status: unready, desired: new(int32(1)), reason: exhausted},
		{name: "default stale counters", status: unready, current: new(int32(1)), desired: new(int32(1)), stale: true, reason: stale},
		{name: "unknown policy", status: unready, policy: "Unknown", current: new(int32(3)), desired: new(int32(1)), reason: "disruption_budget_policy_unverified"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var budget drainBudget
			budget.Metadata.Generation, budget.Status.ObservedGeneration = 2, 2
			budget.Spec.Selector, budget.Spec.UnhealthyEvictionPolicy = &drainSelector{}, tc.policy
			budget.Status.CurrentHealthy, budget.Status.DesiredHealthy = tc.current, tc.desired
			if tc.stale {
				budget.Status.ObservedGeneration--
			}
			policies := []drainBudget{budget}
			if tc.overlap {
				policies = append(policies, budget)
			}
			var pod drainPod
			if err := json.Unmarshal([]byte(tc.status), &pod.Status); err != nil {
				t.Fatal(err)
			}
			if allowed, reason := reserveDrainBudget(policies, &pod); allowed != tc.allowed || reason != tc.reason || policies[0].Status.DisruptionsAllowed != 0 {
				t.Fatalf("驱逐判定错误，允许=%t，原因=%s，余额=%d", allowed, reason, policies[0].Status.DisruptionsAllowed)
			}
		})
	}
}

func TestDrainBudgetUnhealthyReservationDoesNotConsumeAllowance(t *testing.T) {
	var budget drainBudget
	budget.Metadata.Generation, budget.Status.ObservedGeneration = 1, 1
	budget.Spec.Selector = &drainSelector{}
	budget.Status.CurrentHealthy, budget.Status.DesiredHealthy = new(int32(2)), new(int32(1))
	budget.Status.DisruptionsAllowed = 1
	policies := []drainBudget{budget}
	var unready, ready drainPod
	unready.Status.Phase = "Running"
	if allowed, reason := reserveDrainBudget(policies, &unready); !allowed || reason != "unhealthy_eviction_healthy_budget" ||
		policies[0].Status.DisruptionsAllowed != 1 {
		t.Fatal("未就绪 Pod 消耗了健康 Pod 的额度")
	}
	if allowed, reason := reserveDrainBudget(policies, &ready); !allowed || reason != "" || policies[0].Status.DisruptionsAllowed != 0 {
		t.Fatal("健康 Pod 未消耗可用额度")
	}
	if allowed, reason := reserveDrainBudget(policies, &unready); !allowed || reason != "unhealthy_eviction_healthy_budget" {
		t.Fatal("扣除已预留额度后仍满足健康门槛的未就绪 Pod 被阻止")
	}
	*policies[0].Status.DesiredHealthy = 2
	if allowed, reason := reserveDrainBudget(policies, &unready); allowed || reason != "disruption_budget_exhausted" {
		t.Fatal("预检忽略健康 Pod 的前序预留，错误判定健康门槛已满足")
	}
}
