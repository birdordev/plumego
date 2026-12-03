package commands

import (
	"context"
	"net/http"
	"net/url"
	"slices"
	"time"

	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
)

func checkInstanceLifecycleProgress(ctx context.Context, base *url.URL, policy operationReleasePolicy, plan releaseInstanceLifecyclePolicy,
	digest string, steps []lifecycleProgressStep, token string, transport http.RoundTripper,
) lifecycleProgressReport {
	report := lifecycleProgressReport{Version: 1, Tenant: policy.Tenant, Project: policy.Project, Lifecycle: plan.Name,
		PolicySHA256: digest, DataVolumeID: plan.DataVolumeID, Completed: make([]lifecycleProgressStep, 0, len(steps))}
	blocked := func(issue string) lifecycleProgressReport {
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
	first := cases[plan.Cases[0]]
	account := lifecycleProgressAccount(snapshot, first)
	if account == nil {
		return blocked("instance_lifecycle_account_unverified")
	}
	if snapshot.AsOf.Before(policy.From) && len(steps) == 0 {
		report.State = "waiting_for_window"
		return report
	}
	var last operations.OperationEvent
	for i, step := range steps {
		c := cases[step.Case]
		report.Current = &lifecycleCurrentStep{lifecycleProgressStep: step}
		target := project.JoinPath("operations", url.PathEscape(step.Operation))
		var op operations.Operation
		if !readReleaseAPI(ctx, target, token, revision, &op) {
			if revision.hasRejected() {
				return blocked("api_revision_unverified")
			}
			return blocked("operation_unverified")
		}
		if issue := lifecycleProgressOperationIssue(step, c, op, last, report.InstanceID, plan.DataVolumeID, policy); issue != "" {
			return blocked(issue)
		}
		switch op.Status {
		case "awaiting_approval", "queued", "applying", "observing", "succeeded", "failed", "needs_review":
			report.Current.Status = op.Status
		default:
			return blocked("operation_mismatch")
		}
		if op.Status != "succeeded" {
			if i != len(steps)-1 {
				return blocked("instance_lifecycle_previous_step_unfinished")
			}
			if lifecycleProgressWindowClosed(snapshot, policy) {
				return blocked("release_plan_window_closed")
			}
			switch op.Status {
			case "awaiting_approval", "queued", "applying", "observing":
				report.State = "waiting_for_operation"
				return report
			default:
				return blocked("instance_lifecycle_operation_requires_attention")
			}
		}
		instanceID := report.InstanceID
		if i == 0 {
			instanceID = op.AssetID
		}
		entry := operationEvidenceRecord{Operation: step.Operation, AssetID: op.AssetID, ProviderRequestID: op.ProviderRequestID}
		verified, issue := verifyReadReleaseOperation(ctx, target, policy, c, entry, op, token, revision)
		if revision.hasRejected() {
			return blocked("api_revision_unverified")
		}
		if issue != "" {
			return blocked(issue)
		}
		if issue := instanceLifecycleStepIssue(verified, last, instanceID, plan.DataVolumeID); issue != "" {
			return blocked(issue)
		}
		if policy.RequireRolloutCoverage && (verified.binding == nil || verified.binding.Destination != account.Version() ||
			(!snapshot.Recovery.ThawedAt.IsZero() && !verified.dispatchEvent.RecordedAt.After(snapshot.Recovery.ThawedAt))) {
			return blocked("rollout_revision_unverified")
		}
		last = verified.terminalEvent
		report.InstanceID = instanceID
		report.Completed = append(report.Completed, step)
		report.Current = nil
	}
	if len(steps) > 0 {
		latest, issue := readLifecycleProgressSnapshot(ctx, project, policy, token, revision)
		if issue != "" {
			return blocked(issue)
		}
		current := lifecycleProgressAccount(latest, first)
		if current == nil || current.Version() != account.Version() || current.BindingFingerprint != account.BindingFingerprint ||
			!latest.Recovery.Equal(*snapshot.Recovery) || latest.AsOf.Before(snapshot.AsOf) || latest.AsOf.Before(last.RecordedAt) {
			return blocked("rollout_snapshot_changed")
		}
		snapshot, account, report.AsOf = latest, current, &latest.AsOf
	}
	if len(report.Completed) == len(plan.Cases) {
		report.State = "complete"
		return report
	}
	if lifecycleProgressWindowClosed(snapshot, policy) {
		return blocked("release_plan_window_closed")
	}
	remaining := plan.Cases[len(report.Completed):]
	for _, name := range remaining {
		if c := cases[name]; report.InstanceID != "" && c.Target != nil && c.Target.AssetID != report.InstanceID {
			return blocked("instance_lifecycle_target_mismatch")
		}
	}
	next := cases[remaining[0]]
	if (account.Revision > 0 || policy.RequireRolloutCoverage) &&
		!slices.Contains(account.Rules, operations.RolloutRule{Region: next.Region, Action: next.Action}) {
		return blocked("rollout_rule_not_enabled")
	}
	report.Next = nextLifecycleStep(next, report.InstanceID, plan.DataVolumeID, digest)
	report.State = "ready"
	return report
}

func lifecycleProgressWindowClosed(snapshot *operations.ProjectRolloutSnapshot, policy operationReleasePolicy) bool {
	return !snapshot.AsOf.Before(policy.Until) || !time.Now().Before(policy.Until)
}

func readLifecycleProgressSnapshot(ctx context.Context, project *url.URL, policy operationReleasePolicy, token string,
	revision *releaseRevisionTransport,
) (*operations.ProjectRolloutSnapshot, string) {
	started := time.Now().UTC()
	snapshot := readBoundReleaseRollout(ctx, project, policy, token, revision)
	switch {
	case revision.hasRejected():
		return nil, "api_revision_unverified"
	case snapshot == nil:
		return nil, "rollout_snapshot_unverified"
	case snapshot.AsOf.Before(started.Add(-releasePlanMaxClockSkew)) || snapshot.AsOf.After(time.Now().UTC().Add(releasePlanMaxClockSkew)):
		return nil, "rollout_snapshot_outside_read_window"
	case snapshot.Recovery.Frozen:
		return nil, "rollout_recovery_frozen"
	default:
		return snapshot, ""
	}
}

func lifecycleProgressAccount(snapshot *operations.ProjectRolloutSnapshot, c operationReleaseCase) *operations.AccountRollout {
	index := slices.IndexFunc(snapshot.Accounts, func(a operations.AccountRollout) bool {
		return a.Account == c.Account && a.Provider == c.Provider
	})
	if index >= 0 {
		return &snapshot.Accounts[index]
	}
	return nil
}

func lifecycleProgressOperationIssue(step lifecycleProgressStep, c operationReleaseCase, op operations.Operation, last operations.OperationEvent,
	instanceID, dataVolumeID string, policy operationReleasePolicy,
) string {
	if op.ID != step.Operation || op.Account != c.Account || op.Region != c.Region || op.Action != c.Action || op.ResourceKind != provider.Instance ||
		op.CreatedAt.Before(policy.From) || !op.CreatedAt.Before(policy.Until) || op.CreatedAt.Before(last.RecordedAt) {
		return "operation_mismatch"
	}
	missingCreateTarget := c.Action == "create" && op.AssetID == "" && op.Status != "succeeded"
	if (!missingCreateTarget && (!releaseIdentifier(op.AssetID) || (c.Target != nil && op.AssetID != c.Target.AssetID))) ||
		(instanceID != "" && op.AssetID != instanceID) || op.VolumeID != lifecycleCaseVolume(c.Action, dataVolumeID) {
		return "instance_lifecycle_target_mismatch"
	}
	return ""
}

func nextLifecycleStep(c operationReleaseCase, instanceID, dataVolumeID, digest string) *lifecycleNextStep {
	step := &lifecycleNextStep{Case: c.Name, Provider: c.Provider, ProviderAPIVersion: c.ProviderAPIVersion,
		Account: c.Account, Region: c.Region, Action: c.Action, Command: "submit", InstanceID: instanceID,
		VolumeID: lifecycleCaseVolume(c.Action, dataVolumeID), RequireGuestUnmount: c.Action == "detach-volume",
		RequireReceiptLossReadback: c.RequireReceiptLossReadback, RequireReceiptLossWitness: c.ReceiptLossWitnessKey != "",
		IdempotencyKey: releaseSHA256([]byte("instance-lifecycle-v1\x00" + digest + "\x00" + c.Name))}
	switch c.Action {
	case "create":
		step.Command = "create-instance"
	case "delete":
		step.PreviewCommand = "preview-delete"
	case "retire-instance":
		step.Command, step.PreviewCommand = "retire-instance", "preview-retire"
	}
	return step
}
