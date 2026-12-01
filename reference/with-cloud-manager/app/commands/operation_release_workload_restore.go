package commands

import "with-cloud-manager/internal/operations"

func validReleaseWorkloadRestorePolicy(policy operationReleasePolicy) bool {
	if policy.RequireWorkloadZeroRestore && !policy.RequireWorkloadConvergence {
		return false
	}
	byName := make(map[string]operationReleaseCase, len(policy.Cases))
	for _, c := range policy.Cases {
		byName[c.Name] = c
	}
	used := make(map[string]bool)
	for _, c := range policy.Cases {
		scale := c.WorkloadScale
		if scale == nil {
			continue
		}
		zero := c.ExpectedStatus == "succeeded" && *scale.Replicas == 0
		if scale.RestoreCase == "" {
			if zero && policy.RequireWorkloadZeroRestore {
				return false
			}
			continue
		}
		restore := byName[scale.RestoreCase]
		if !zero || !policy.RequireWorkloadConvergence || used[scale.RestoreCase] || !matchesWorkloadRestoreCase(c, restore) {
			return false
		}
		used[scale.RestoreCase] = true
	}
	return !policy.RequireWorkloadZeroRestore || len(used) != 0
}

func matchesWorkloadRestoreCase(stop, restore operationReleaseCase) bool {
	from, to := stop.WorkloadScale, restore.WorkloadScale
	return to != nil && restore.ExpectedStatus == "succeeded" && restore.scope() == stop.scope() &&
		restore.ProviderAPIVersion == stop.ProviderAPIVersion && from.ClusterID == to.ClusterID &&
		from.WorkloadScaleTarget == to.WorkloadScaleTarget && *to.CurrentReplicas == 0 && *to.Replicas == *from.CurrentReplicas &&
		to.RestoreCase == ""
}

type releaseWorkloadRestoreResult struct {
	Case      string `json:"case"`
	Operation string `json:"operation_id"`
	Issue     string `json:"issue,omitempty"`
	Passed    bool   `json:"passed"`
}

func verifyWorkloadRestorations(cases []operationReleaseResult, operationsByCase map[string]releaseVerifiedOperation) bool {
	byName := make(map[string]int, len(cases))
	for i, result := range cases {
		byName[result.Case.Name] = i
	}
	passed := true
	for i := range cases {
		result := &cases[i]
		scale := result.Case.WorkloadScale
		if scale == nil || scale.RestoreCase == "" {
			continue
		}
		restore := cases[byName[scale.RestoreCase]]
		stopOp, restoreOp := operationsByCase[result.Case.Name].operation, operationsByCase[scale.RestoreCase].operation
		issue := workloadRestoreIssue(*result, restore, stopOp, restoreOp)
		result.WorkloadRestore = &releaseWorkloadRestoreResult{Case: scale.RestoreCase, Operation: restore.Operation, Issue: issue, Passed: issue == ""}
		if issue != "" {
			result.Issues = append(result.Issues, issue)
			result.Passed, passed = false, false
		}
	}
	return passed
}

func workloadRestoreIssue(stop, restore operationReleaseResult, stopOp, restoreOp operations.Operation) string {
	before, after := stop.WorkloadConvergence, restore.WorkloadConvergence
	if !stop.Passed || !restore.Passed || before == nil || after == nil || !before.Passed || !after.Passed {
		return "workload_restore_cases_unverified"
	}
	if !restoreOp.CreatedAt.After(*before.CheckedAt) {
		return "workload_restore_order_unverified"
	}
	initial, restored := stopOp.WorkloadScaleAdmission, restoreOp.WorkloadScaleAdmission
	if initial == nil || restored == nil || initial.Snapshot == restored.Snapshot ||
		initial.CredentialRevision != restored.CredentialRevision || initial.OwnershipRevision != restored.OwnershipRevision {
		return "workload_restore_admission_unverified"
	}
	if after.Observation.Generation <= before.Observation.Generation {
		return "workload_restore_generation_unverified"
	}
	return ""
}
