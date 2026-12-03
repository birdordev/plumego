package commands

import (
	"slices"

	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
)

type releaseInstanceLifecyclePolicy struct {
	Name         string   `json:"name"`
	DataVolumeID string   `json:"data_volume_id"`
	Cases        []string `json:"cases"`
}

type releaseInstanceLifecycleResult struct {
	Name                string `json:"name"`
	InstanceID          string `json:"instance_id,omitempty"`
	DataVolumeID        string `json:"data_volume_id"`
	CasesVerified       int    `json:"cases_verified"`
	ReceiptLossCase     string `json:"receipt_loss_case,omitempty"`
	ProviderWitnessCase string `json:"provider_witness_case,omitempty"`
	FailedCase          string `json:"failed_case,omitempty"`
	Issue               string `json:"issue,omitempty"`
	Passed              bool   `json:"passed"`
}

func validReleaseInstanceLifecycles(policy operationReleasePolicy) bool {
	if policy.InstanceLifecycles == nil {
		return !policy.RequireInstanceLifecycleProviderWitness
	}
	// 前七步由三云共用，最后一步按厂商选择清理方式。
	steps := [...]string{"create", "attach-volume", "detach-volume", "stop", "start", "reboot", "stop"}
	if !policy.RequireAPIRevision || !policy.RequireWorkerRevision || len(policy.InstanceLifecycles) < 3 ||
		len(policy.InstanceLifecycles) > len(policy.Cases)/(len(steps)+1) {
		return false
	}
	byName := make(map[string]operationReleaseCase, len(policy.Cases))
	for _, c := range policy.Cases {
		byName[c.Name] = c
	}
	names, usedCases, providers := make(map[string]bool), make(map[string]bool), make(map[string]bool)
	for _, plan := range policy.InstanceLifecycles {
		if !releaseIdentifier(plan.Name) || names[plan.Name] || !releaseIdentifier(plan.DataVolumeID) || len(plan.Cases) != len(steps)+1 {
			return false
		}
		names[plan.Name] = true
		origin := byName[plan.Cases[0]]
		switch origin.Provider {
		case provider.TencentCVM, provider.AlibabaECS, provider.HuaweiECS:
		default:
			return false
		}
		var assetID string
		var receiptLoss, providerWitness bool
		for i, name := range plan.Cases {
			c, exists := byName[name]
			if !exists || usedCases[name] || c.ExpectedStatus != "succeeded" || c.ProviderAPIVersion == "" ||
				c.Provider != origin.Provider || c.Account != origin.Account || c.Region != origin.Region {
				return false
			}
			if i < len(steps) && c.Action != steps[i] || i == len(steps) && !validInstanceLifecycleCleanup(c) {
				return false
			}
			usedCases[name] = true
			if c.Target == nil {
				if c.ExpectedResourceKind != provider.Instance {
					return false
				}
			} else {
				if c.Target.ResourceKind != provider.Instance || c.Target.VolumeID != lifecycleCaseVolume(c.Action, plan.DataVolumeID) ||
					(assetID != "" && assetID != c.Target.AssetID) {
					return false
				}
				assetID = c.Target.AssetID
			}
			receiptLoss = receiptLoss || c.RequireReceiptLossReadback
			providerWitness = providerWitness || c.ReceiptLossWitnessKey != ""
		}
		if !receiptLoss || (policy.RequireInstanceLifecycleProviderWitness && !providerWitness) {
			return false
		}
		providers[origin.Provider] = true
	}
	return len(providers) == 3
}

func validInstanceLifecycleCleanup(c operationReleaseCase) bool {
	return c.Action == "retire-instance" || (c.Action == "delete" && c.Provider != provider.TencentCVM)
}

func lifecycleCaseVolume(action, volumeID string) string {
	if action == "attach-volume" || action == "detach-volume" {
		return volumeID
	}
	return ""
}

func instanceLifecycleBindsCase(policy operationReleasePolicy, name string) bool {
	for _, plan := range policy.InstanceLifecycles {
		if slices.Contains(plan.Cases, name) {
			return true
		}
	}
	return false
}

func verifyReleaseInstanceLifecycle(plan releaseInstanceLifecyclePolicy, verified map[string]releaseVerifiedOperation,
	requireProviderWitness bool,
) releaseInstanceLifecycleResult {
	result := releaseInstanceLifecycleResult{Name: plan.Name, DataVolumeID: plan.DataVolumeID}
	var last operations.OperationEvent
	for _, name := range plan.Cases {
		current, ok := verified[name]
		if result.CasesVerified == 0 && ok {
			result.InstanceID = current.operation.AssetID
		}
		if !ok {
			result.Issue = "instance_lifecycle_case_unverified"
		} else {
			result.Issue = instanceLifecycleStepIssue(current, last, result.InstanceID, plan.DataVolumeID)
		}
		if result.Issue != "" {
			result.FailedCase = name
			return result
		}
		if result.ReceiptLossCase == "" && current.receiptLossEvent.Sequence > 0 {
			result.ReceiptLossCase = name
		}
		if result.ProviderWitnessCase == "" && current.receiptLossWitnessVerified {
			result.ProviderWitnessCase = name
		}
		last = current.terminalEvent
		result.CasesVerified++
	}
	switch {
	case result.ReceiptLossCase == "":
		result.Issue = "instance_lifecycle_receipt_loss_unverified"
	case requireProviderWitness && result.ProviderWitnessCase == "":
		result.Issue = "instance_lifecycle_provider_witness_unverified"
	default:
		result.Passed = true
	}
	return result
}

func instanceLifecycleStepIssue(current releaseVerifiedOperation, last operations.OperationEvent, instanceID, dataVolumeID string) string {
	op, dispatch, final := current.operation, current.dispatchEvent, current.terminalEvent
	switch {
	case !releaseIdentifier(op.AssetID) || op.AssetID != instanceID || op.VolumeID != lifecycleCaseVolume(op.Action, dataVolumeID):
		return "instance_lifecycle_target_mismatch"
	case !instanceLifecycleOutcomeVerified(op, dataVolumeID):
		return "instance_lifecycle_readback_unverified"
	case dispatch.Sequence <= last.Sequence || final.Sequence <= dispatch.Sequence || op.CreatedAt.Before(last.RecordedAt) ||
		final.RecordedAt.Before(dispatch.RecordedAt) || dispatch.CursorFingerprint != dispatch.CursorFingerprintFor(op.ID) ||
		final.CursorFingerprint != final.CursorFingerprintFor(op.ID):
		return "instance_lifecycle_order_unverified"
	default:
		return ""
	}
}

func instanceLifecycleOutcomeVerified(op operations.Operation, dataVolumeID string) bool {
	switch op.Action {
	case "create":
		return op.OutcomeReason == "created_instance_observed"
	case "attach-volume", "detach-volume":
		return op.OutcomeReason == "volume_relationship_confirmed"
	case "start", "stop":
		return op.OutcomeReason == "desired_state_observed"
	case "reboot":
		return op.OutcomeReason == "provider_reboot_confirmed"
	case "delete":
		return op.OutcomeReason == "provider_deletion_confirmed"
	case "retire-instance":
		intent := op.InstanceRetirementIntent
		return op.OutcomeReason == "instance_retirement_observed" && intent != nil &&
			releaseIdentifier(intent.SystemDiskID) && intent.SystemDiskID != dataVolumeID && intent.DiskOwnershipRevision > 0
	default:
		return false
	}
}
