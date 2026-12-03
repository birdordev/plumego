package operations

import "with-cloud-manager/internal/provider"

func ValidNodeDrainEvidenceSteps(node provider.NodeDrainTarget, lifecycle OperationEvidenceLifecycle, steps []NodeDrainStep) bool {
	if len(steps) == 0 || len(steps) > maxNodeDrainSteps {
		return false
	}
	seen := make(map[string]struct{}, len(steps))
	for i, step := range steps {
		_, duplicate := seen[step.UID]
		if step.Ordinal != i+1 || !step.target(node).Valid() || duplicate || step.Phase != "absent" ||
			step.Sends < 1 || step.Sends > maxNodeDrainSends || step.ArmedAt.IsZero() || step.AbsentAt.IsZero() ||
			step.ArmedAt.Before(lifecycle.Approval.RecordedAt) || step.AbsentAt.Before(step.ArmedAt) ||
			step.AbsentAt.After(lifecycle.Complete.RecordedAt) || (i > 0 && step.ArmedAt.Before(steps[i-1].AbsentAt)) {
			return false
		}
		seen[step.UID] = struct{}{}
	}
	return true
}
