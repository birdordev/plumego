package commands

import (
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
)

func validReleaseReceiptLossCase(policy operationReleasePolicy, c operationReleaseCase) bool {
	if !c.RequireReceiptLossReadback {
		return true
	}
	bound := c.Target != nil && c.Target.ResourceKind == provider.Instance
	if c.Target == nil {
		bound = c.ExpectedResourceKind == provider.Instance && instanceLifecycleBindsCase(policy, c.Name)
	}
	return policy.RequireAPIRevision && policy.RequireWorkerRevision && c.ExpectedStatus == "succeeded" &&
		(c.Action == "start" || c.Action == "stop") && bound &&
		(c.Provider == provider.TencentCVM || c.Provider == provider.AlibabaECS || c.Provider == provider.HuaweiECS)
}

type releaseReceiptLossReadback struct {
	observing    operations.OperationEvent
	observations int
}

func (r releaseReceiptLossReadback) verified(op operations.Operation, dispatch, finished operations.OperationEvent) bool {
	return op.ProviderRequestID == "" && !op.DispatchReplayed && op.ReplayWorkerRevision == "" && op.OutcomeReason == "desired_state_observed" &&
		r.observations == 1 && dispatch.Sequence < r.observing.Sequence && r.observing.Sequence < finished.Sequence &&
		!r.observing.RecordedAt.Before(dispatch.RecordedAt) && !finished.RecordedAt.Before(r.observing.RecordedAt) &&
		receiptFreePowerEvidence(dispatch, "dispatch_recorded") &&
		receiptFreePowerEvidence(r.observing, "submission_outcome_unknown") &&
		receiptFreePowerEvidence(finished, "desired_state_observed")
}

func receiptFreePowerEvidence(event operations.OperationEvent, reason string) bool {
	evidence := event.PowerEvidence
	return evidence != nil && evidence.OutcomeReason == reason &&
		evidence.ProviderReceiptPresent != nil && !*evidence.ProviderReceiptPresent
}
