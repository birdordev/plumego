package commands

import "with-cloud-manager/internal/operations"

type releaseNodeMaintenancePolicy struct {
	Name         string `json:"name"`
	CordonCase   string `json:"cordon_case"`
	DrainCase    string `json:"drain_case"`
	UncordonCase string `json:"uncordon_case"`
}

func (p releaseNodeMaintenancePolicy) cases() [3]string {
	return [3]string{p.CordonCase, p.DrainCase, p.UncordonCase}
}

type releaseNodeMaintenanceResult struct {
	releaseNodeMaintenancePolicy
	CasesVerified int    `json:"cases_verified"`
	FailedCase    string `json:"failed_case,omitempty"`
	Issue         string `json:"issue,omitempty"`
	Passed        bool   `json:"passed"`
}

func validReleaseNodeMaintenance(policy operationReleasePolicy) bool {
	if len(policy.NodeMaintenance) == 0 {
		return true
	}
	if len(policy.NodeMaintenance) > len(policy.Cases)/3 {
		return false
	}
	byName := make(map[string]operationReleaseCase, len(policy.Cases))
	for _, c := range policy.Cases {
		byName[c.Name] = c
	}
	names := make(map[string]bool, len(policy.NodeMaintenance))
	used := make(map[string]bool, len(policy.Cases))
	for _, plan := range policy.NodeMaintenance {
		if !releaseIdentifier(plan.Name) || names[plan.Name] || !validNodeMaintenanceCases(byName, plan) {
			return false
		}
		names[plan.Name] = true
		for _, name := range plan.cases() {
			if used[name] {
				return false
			}
			used[name] = true
		}
	}
	return true
}

func validNodeMaintenanceCases(byName map[string]operationReleaseCase, plan releaseNodeMaintenancePolicy) bool {
	cordon, drain, uncordon := byName[plan.CordonCase], byName[plan.DrainCase], byName[plan.UncordonCase]
	if !requiresNodeSchedulingEvidence(cordon) || !requiresNodeDrainEvidence(drain) || !requiresNodeSchedulingEvidence(uncordon) {
		return false
	}
	left, middle, right := cordon.NodeScheduling, drain.NodeDrain, uncordon.NodeScheduling
	return left.Unschedulable != nil && *left.Unschedulable && right.Unschedulable != nil && !*right.Unschedulable &&
		left.ClusterID == middle.ClusterID && left.ClusterID == right.ClusterID &&
		left.UID == middle.UID && left.UID == right.UID && left.Name == middle.Name && left.Name == right.Name &&
		sameNodeMaintenanceScope(cordon, drain) && sameNodeMaintenanceScope(cordon, uncordon)
}

func sameNodeMaintenanceScope(a, b operationReleaseCase) bool {
	return a.Provider == b.Provider && a.Account == b.Account && a.Region == b.Region && a.ProviderAPIVersion == b.ProviderAPIVersion
}

func verifyReleaseNodeMaintenance(plan releaseNodeMaintenancePolicy, verified map[string]releaseVerifiedOperation) releaseNodeMaintenanceResult {
	result := releaseNodeMaintenanceResult{releaseNodeMaintenancePolicy: plan}
	var previous releaseVerifiedOperation
	for i, name := range plan.cases() {
		current, ok := verified[name]
		if !ok || current.nodeEvidenceCheckedAt.IsZero() {
			result.Issue = "node_maintenance_case_unverified"
		} else {
			result.Issue = nodeMaintenanceStepIssue(i, previous, current)
		}
		if result.Issue != "" {
			result.FailedCase = name
			return result
		}
		result.CasesVerified++
		previous = current
	}
	result.Passed = true
	return result
}

func nodeMaintenanceStepIssue(i int, previous, current releaseVerifiedOperation) string {
	switch {
	case i > 0 && (current.approvalEvent.Sequence <= previous.terminalEvent.Sequence ||
		current.operation.CreatedAt.Before(previous.nodeEvidenceCheckedAt)):
		return "node_maintenance_order_unverified"
	case !nodeMaintenanceGenerationsMatch(i, previous.operation, current.operation):
		return "node_maintenance_generation_mismatch"
	default:
		return ""
	}
}

func nodeMaintenanceGenerationsMatch(i int, previous, current operations.Operation) bool {
	if i == 0 {
		return true
	}
	node, plan := previous.NodeSchedulingIntent, current.NodeDrainIntent
	if i == 2 {
		node, plan = current.NodeSchedulingIntent, previous.NodeDrainIntent
	}
	return node != nil && plan != nil && node.OwnershipRevision == plan.OwnershipRevision &&
		node.CredentialRevision == plan.CredentialRevision
}
