package commands

import (
	"context"
	"net/http"
	"net/url"
	"slices"

	"with-cloud-manager/internal/operations"
)

func checkNodeMaintenanceProgress(ctx context.Context, base *url.URL, policy operationReleasePolicy, plan releaseNodeMaintenancePolicy,
	digest string, steps []nodeMaintenanceProgressStep, archive releaseArchive, token string, transport http.RoundTripper,
) nodeMaintenanceProgressReport {
	report := nodeMaintenanceProgressReport{Version: 1, Tenant: policy.Tenant, Project: policy.Project, Maintenance: plan.Name,
		PolicySHA256: digest, Completed: make([]lifecycleProgressStep, 0, len(steps))}
	blocked := func(issue string) nodeMaintenanceProgressReport {
		report.State, report.Issue = "blocked", issue
		return report
	}
	if transport == nil {
		transport = http.DefaultTransport
	}
	revision := &releaseRevisionTransport{next: transport, expected: policy.Revision}
	project := operationReleaseProject(base, policy)
	snapshot, issue := readLifecycleProgressSnapshot(ctx, project, policy, token, revision)
	if issue != "" {
		return blocked(issue)
	}
	report.AsOf = &snapshot.AsOf
	cases := make(map[string]operationReleaseCase, len(policy.Cases))
	for _, c := range policy.Cases {
		cases[c.Name] = c
	}
	first := cases[plan.CordonCase]
	account := lifecycleProgressAccount(snapshot, first)
	if account == nil || account.Shared || account.BindingFingerprint == "" {
		return blocked("node_maintenance_account_unverified")
	}
	if len(steps) == 0 {
		if lifecycleProgressWindowClosed(snapshot, policy) {
			return blocked("release_plan_window_closed")
		}
		if snapshot.AsOf.Before(policy.From) {
			report.State = "waiting_for_window"
			return report
		}
	}
	var previous releaseVerifiedOperation
	for i, step := range steps {
		c := cases[step.Case]
		report.Current = &lifecycleCurrentStep{lifecycleProgressStep: step.lifecycleProgressStep}
		target := project.JoinPath("operations", url.PathEscape(step.Operation))
		var op operations.Operation
		if !readReleaseAPI(ctx, target, token, revision, &op) {
			if revision.hasRejected() {
				return blocked("api_revision_unverified")
			}
			return blocked("operation_unverified")
		}
		if issue := nodeMaintenanceProgressOperationIssue(policy, c, step, op, *account, previous); issue != "" {
			return blocked(issue)
		}
		switch op.Status {
		case "succeeded":
			report.Current.Status = op.Status
		case "awaiting_approval", "queued", "applying", "observing":
			report.Current.Status = op.Status
			if !nodeMaintenanceGenerationsMatch(i, previous.operation, op) {
				return blocked("node_maintenance_generation_mismatch")
			}
			if i != len(steps)-1 || step.Evidence != nil {
				return blocked("node_maintenance_previous_step_unfinished")
			}
			if lifecycleProgressWindowClosed(snapshot, policy) {
				return blocked("release_plan_window_closed")
			}
			report.State = "waiting_for_operation"
			return report
		case "failed", "needs_review":
			report.Current.Status = op.Status
			return blocked("node_maintenance_operation_requires_attention")
		default:
			return blocked("operation_mismatch")
		}
		entry := operationEvidenceRecord{Operation: step.Operation, AssetID: op.AssetID}
		verified, issue := verifyReadReleaseOperation(ctx, target, policy, c, entry, op, token, revision)
		if revision.hasRejected() {
			return blocked("api_revision_unverified")
		}
		if issue != "" {
			return blocked(issue)
		}
		if !snapshot.Recovery.ThawedAt.IsZero() && !verified.dispatchEvent.RecordedAt.After(snapshot.Recovery.ThawedAt) {
			return blocked("rollout_revision_unverified")
		}
		if issue := nodeMaintenanceStepIssue(i, previous, verified); issue != "" {
			return blocked(issue)
		}
		if step.Evidence == nil {
			if i != len(steps)-1 {
				return blocked("node_maintenance_case_unverified")
			}
			if lifecycleProgressWindowClosed(snapshot, policy) {
				return blocked("release_plan_window_closed")
			}
			report.State = "waiting_for_evidence"
			return report
		}
		if issue := checkNodeMaintenanceProgressEvidence(archive, policy, c, *step.Evidence, &verified); issue != "" {
			return blocked(issue)
		}
		report.Completed = append(report.Completed, step.lifecycleProgressStep)
		report.Current = nil
		previous = verified
	}
	if len(steps) > 0 {
		latest, issue := readLifecycleProgressSnapshot(ctx, project, policy, token, revision)
		if issue != "" {
			return blocked(issue)
		}
		current := lifecycleProgressAccount(latest, first)
		if current == nil || current.Shared || current.Version() != account.Version() ||
			current.BindingFingerprint != account.BindingFingerprint || !latest.Recovery.Equal(*snapshot.Recovery) ||
			latest.AsOf.Before(snapshot.AsOf) || latest.AsOf.Before(previous.nodeEvidenceCheckedAt) {
			return blocked("rollout_snapshot_changed")
		}
		snapshot, account, report.AsOf = latest, current, &latest.AsOf
	}
	names := plan.cases()
	if len(report.Completed) == len(names) {
		report.State = "complete"
		return report
	}
	if lifecycleProgressWindowClosed(snapshot, policy) {
		return blocked("release_plan_window_closed")
	}
	next := cases[names[len(report.Completed)]]
	if !slices.Contains(account.Rules, operations.RolloutRule{Region: next.Region, Action: next.Action}) {
		return blocked("rollout_rule_not_enabled")
	}
	report.Next, report.State = nextNodeMaintenanceStep(next, digest), "ready"
	return report
}

func nodeMaintenanceProgressOperationIssue(policy operationReleasePolicy, c operationReleaseCase, step nodeMaintenanceProgressStep,
	op operations.Operation, account operations.AccountRollout, previous releaseVerifiedOperation,
) string {
	if op.ID != step.Operation || op.Account != c.Account || op.Region != c.Region || op.Action != c.Action ||
		op.CreatedAt.Before(policy.From) || !op.CreatedAt.Before(policy.Until) {
		return "operation_mismatch"
	}
	if op.CreatedAt.Before(previous.nodeEvidenceCheckedAt) {
		return "node_maintenance_order_unverified"
	}
	if op.RolloutBinding == nil || op.RolloutBinding.Destination != account.Version() {
		return "rollout_revision_unverified"
	}
	c.ExpectedStatus = op.Status
	if c.NodeDrain != nil {
		return releaseNodeDrainIntentIssue(policy, c, op)
	}
	return releaseNodeSchedulingIntentIssue(policy, c, op)
}

func checkNodeMaintenanceProgressEvidence(archive releaseArchive, policy operationReleasePolicy, c operationReleaseCase,
	ref releaseArtifact, verified *releaseVerifiedOperation,
) string {
	if c.NodeDrain != nil {
		result := verifyReleaseNodeDrainEvidence(archive, policy, c, ref, *verified)
		if result.Passed {
			verified.nodeEvidenceCheckedAt = *result.CheckedAt
		}
		return result.Issue
	}
	result := verifyReleaseNodeSchedulingEvidence(archive, policy, c, ref, *verified)
	if result.Passed {
		verified.nodeEvidenceCheckedAt = *result.CheckedAt
	}
	return result.Issue
}

func nextNodeMaintenanceStep(c operationReleaseCase, digest string) *nodeMaintenanceNext {
	next := &nodeMaintenanceNext{Case: c.Name, Command: c.Action, Account: c.Account, Region: c.Region,
		KubernetesVersion: c.ProviderAPIVersion, IdempotencyKey: releaseSHA256([]byte("node-maintenance-v1\x00" + digest + "\x00" + c.Name))}
	if node := c.NodeDrain; node != nil {
		next.ClusterID, next.UID, next.Name = node.ClusterID, node.UID, node.Name
		next.PreviewCommand, next.PlanFingerprint = "preflight-node-drain", node.PlanFingerprint
	} else {
		node := c.NodeScheduling
		next.ClusterID, next.UID, next.Name, next.Unschedulable = node.ClusterID, node.UID, node.Name, node.Unschedulable
		next.RecoveryWorkloads = node.RecoveryWorkloads
	}
	return next
}
