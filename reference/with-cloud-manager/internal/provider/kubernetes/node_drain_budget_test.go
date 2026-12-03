package kubernetes

import "testing"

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
	if got := reserveDrainBudget(policies, nil); got != "overlapping_disruption_budgets" {
		t.Fatalf("overlap result: %s", got)
	}
	policies = policies[:1]
	if got := reserveDrainBudget(policies, nil); got != "disruption_budget_stale" {
		t.Fatalf("stale status result: %s", got)
	}
	policies[0].Status.ObservedGeneration = 4
	if got := reserveDrainBudget(policies, nil); got != "" {
		t.Fatalf("fresh budget did not allow one pod: %s", got)
	}
	if got := reserveDrainBudget(policies, nil); got != "disruption_budget_exhausted" {
		t.Fatalf("second pod was not held: %s", got)
	}
}
