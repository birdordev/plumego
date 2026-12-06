package cloudtest

import (
	"slices"
	"testing"

	"with-cloud-manager/internal/provider"
)

type drainBudgetScenario struct {
	policy                    string
	allowed, current, desired int
	pods                      map[string]map[string]any
}

func checkDrainPodBudgetPolicy(t *testing.T, fixture *nodeDrainFixture, baseline provider.NodeDrainPreview, run func() (string, error)) {
	t.Helper()
	defer fixture.budget.Store(nil)
	ready := func(value string) map[string]any {
		return map[string]any{"phase": "Running", "conditions": []map[string]string{{"type": "Ready", "status": value}}}
	}
	for _, tc := range []struct {
		name             string
		scenario         drainBudgetScenario
		aReason, bReason string
		budgetReads      int32
	}{
		{name: "default-keeps-healthy-quota", scenario: drainBudgetScenario{allowed: 1, current: 2, desired: 1,
			pods: map[string]map[string]any{"app-a": ready("False"), "app-b": ready("True")}},
			aReason: "unhealthy_eviction_healthy_budget", budgetReads: 1},
		{name: "explicit-unready-only", scenario: drainBudgetScenario{policy: provider.DisruptionAlwaysAllow, desired: 1,
			pods: map[string]map[string]any{"app-a": ready("True"), "app-b": ready("False")}},
			aReason: "disruption_budget_exhausted", bReason: "unhealthy_eviction_always_allow", budgetReads: 1},
		{name: "phases-do-not-need-budget", scenario: drainBudgetScenario{pods: map[string]map[string]any{
			"app-a": {"phase": "Pending"}, "app-b": {"phase": "Succeeded"}, "stateful-local": {"phase": "Failed"},
		}}, aReason: "pod_phase_no_disruption_budget", bReason: "pod_phase_no_disruption_budget"},
	} {
		fixture.budget.Store(&tc.scenario)
		before := fixture.budgetReads.Load()
		output, err := run()
		if err != nil {
			t.Fatal(err)
		}
		preview := decodeDrainReport(t, output)
		if preview.Fingerprint == baseline.Fingerprint || preview.AfterCordonFingerprint == baseline.AfterCordonFingerprint ||
			fixture.budgetReads.Load()-before != tc.budgetReads {
			t.Fatalf("驱逐策略未绑定审批指纹或发出了多余的预算请求，场景=%s", tc.name)
		}
		for name, reason := range map[string]string{"app-a": tc.aReason, "app-b": tc.bReason, "stateful-local": "local_pod_data"} {
			state := provider.DrainEligible
			if reason == "disruption_budget_exhausted" || reason == "local_pod_data" {
				state = provider.DrainBlocked
			}
			index := slices.IndexFunc(preview.Pods, func(pod provider.NodeDrainPod) bool { return pod.Name == name })
			if index < 0 || preview.Pods[index].Reason != reason || preview.Pods[index].Disposition != state {
				t.Fatalf("Pod 未得到预期判定，场景=%s，Pod=%s，报告=%+v", tc.name, name, preview.Pods)
			}
		}
	}
}
