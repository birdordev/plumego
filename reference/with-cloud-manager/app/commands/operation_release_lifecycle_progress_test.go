package commands

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"with-cloud-manager/internal/dbschema"
	"with-cloud-manager/internal/operations"
)

func TestAcceptanceInstanceLifecycleProgressUsesApprovedLedgerTargets(t *testing.T) {
	for _, tc := range []struct {
		name, state, command, issue string
		steps                       int
		edit                        func(*instanceLifecycleFixture)
	}{
		{name: "initial-create", state: "ready", command: "create-instance"},
		{name: "attach-established-volume", steps: 1, state: "ready", command: "submit"},
		{name: "detach-demands-guest-confirmation", steps: 2, state: "ready", command: "submit"},
		{name: "receipt-loss-readback-is-marked", steps: 4, state: "ready", command: "submit"},
		{name: "provider-witness-is-marked", steps: 4, state: "ready", command: "submit", edit: func(f *instanceLifecycleFixture) {
			f.policy.Cases[4].ReceiptLossWitnessKey = strings.Repeat("b", 64)
		}},
		{name: "retirement-preview", steps: 7, state: "ready", command: "retire-instance"},
		{name: "complete-readback", steps: 8, state: "complete"},
		{name: "pending-create-without-cloud-id", steps: 1, state: "waiting_for_operation", edit: func(f *instanceLifecycleFixture) {
			f.ledger[0].Status, f.ledger[0].AssetID = "queued", ""
		}},
		{name: "waiting-for-independent-approval", steps: 2, state: "waiting_for_operation", edit: func(f *instanceLifecycleFixture) {
			f.ledger[1].Status = "awaiting_approval"
		}},
		{name: "receipt-outcome-needs-review", steps: 5, state: "blocked", issue: "instance_lifecycle_operation_requires_attention", edit: func(f *instanceLifecycleFixture) {
			f.ledger[4].Status = "needs_review"
		}},
		{name: "unfinished-prefix", steps: 3, state: "blocked", issue: "instance_lifecycle_previous_step_unfinished", edit: func(f *instanceLifecycleFixture) {
			f.ledger[1].Status = "observing"
		}},
		{name: "wrong-instance", steps: 2, state: "blocked", issue: "instance_lifecycle_target_mismatch", edit: func(f *instanceLifecycleFixture) {
			f.ledger[1].AssetID = "wrong-target"
		}},
		{name: "wrong-volume", steps: 2, state: "blocked", issue: "instance_lifecycle_target_mismatch", edit: func(f *instanceLifecycleFixture) {
			f.ledger[1].VolumeID = "wrong-data-volume"
		}},
		{name: "receipt-loss-readback-missing", steps: 5, state: "blocked", issue: "receipt_loss_readback_unverified", edit: func(f *instanceLifecycleFixture) {
			f.pages[4].Events[1].PowerEvidence = nil
		}},
		{name: "frozen-account-writes", steps: 1, state: "blocked", issue: "rollout_recovery_frozen", edit: func(f *instanceLifecycleFixture) {
			f.rollout.Recovery = &dbschema.OperationRecoveryState{Generation: 1, Frozen: true}
		}},
		{name: "next-rule-not-enabled", steps: 1, state: "blocked", issue: "rollout_rule_not_enabled", edit: func(f *instanceLifecycleFixture) {
			f.rollout.Accounts[0].Rules = slices.Delete(f.rollout.Accounts[0].Rules, 1, 2)
		}},
		{name: "credential-generation-changed", steps: 1, state: "blocked", issue: "rollout_revision_unverified", edit: func(f *instanceLifecycleFixture) {
			f.rollout.Accounts[0].CredentialRevision++
		}},
		{name: "outdated-primary-snapshot", state: "blocked", issue: "rollout_snapshot_outside_read_window", edit: func(f *instanceLifecycleFixture) {
			f.rollout.AsOf = f.rollout.AsOf.Add(-time.Minute)
		}},
		{name: "approved-account-not-available", state: "blocked", issue: "instance_lifecycle_account_unverified", edit: func(f *instanceLifecycleFixture) {
			f.rollout.Accounts = f.rollout.Accounts[1:]
		}},
		{name: "rollout-changes-during-read", steps: 1, state: "blocked", issue: "rollout_snapshot_changed", edit: func(f *instanceLifecycleFixture) {
			var calls atomic.Int32
			f.additionalRead = func(*http.Request) any {
				snapshot := *f.rollout
				snapshot.Accounts = slices.Clone(snapshot.Accounts)
				if calls.Add(1) == 2 {
					snapshot.Accounts[0].CredentialRevision++
				}
				return snapshot
			}
		}},
		{name: "approved-window-not-open", state: "waiting_for_window", edit: func(f *instanceLifecycleFixture) {
			f.policy.From = f.rollout.AsOf.Add(time.Hour)
			f.policy.Until = f.policy.From.Add(time.Hour)
		}},
		{name: "approved-window-closed", state: "blocked", issue: "release_plan_window_closed", edit: func(f *instanceLifecycleFixture) {
			f.policy.Until = f.rollout.AsOf.Add(-time.Minute)
		}},
		{name: "window-closed-while-awaiting-approval", steps: 1, state: "blocked", issue: "release_plan_window_closed", edit: func(f *instanceLifecycleFixture) {
			f.policy.Until = f.rollout.AsOf.Add(-time.Minute)
			f.ledger[0].Status = "awaiting_approval"
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newLifecycleProgressFixture(t)
			if tc.edit != nil {
				tc.edit(&f)
			}
			server := f.server(t)
			_, policyPath, digest := prepareReleaseFixturePolicy(t, f, server)
			steps := fixtureLifecycleProgress(f, 0, tc.steps)
			name := f.policy.InstanceLifecycles[0].Name
			input := lifecycleProgressInput{Version: 1, PolicySHA256: digest, Steps: steps}
			if tc.steps == 0 {
				input.PolicySHA256 = ""
			}
			report, err := runLifecycleProgress(t, server, policyPath, name, input)
			if (err != nil) != (tc.issue != "") || report.State != tc.state || report.Issue != tc.issue || report.PolicySHA256 != digest {
				t.Fatalf("wrong progress result: %+v %v", report, err)
			}
			if tc.command == "" {
				if report.Next != nil || (tc.state == "waiting_for_operation" &&
					(report.Current == nil || report.Current.Operation != steps[tc.steps-1].Operation)) {
					t.Fatalf("progress advanced past an unavailable step: %+v", report)
				}
				return
			}
			next, c := report.Next, f.policy.Cases[tc.steps]
			if next == nil || next.Command != tc.command || next.Case != c.Name || next.Account != c.Account || next.Region != c.Region ||
				next.VolumeID != lifecycleCaseVolume(c.Action, report.DataVolumeID) || (tc.steps > 0 && next.InstanceID != f.ledger[0].AssetID) ||
				!validReleaseHex(next.IdempotencyKey, 32) || next.RequireGuestUnmount != (c.Action == "detach-volume") ||
				next.RequireReceiptLossReadback != c.RequireReceiptLossReadback || next.RequireReceiptLossWitness != (c.ReceiptLossWitnessKey != "") ||
				(c.Action == "retire-instance" && next.PreviewCommand != "preview-retire") {
				t.Fatalf("next approved step not bound: %+v", next)
			}
			repeated, err := runLifecycleProgress(t, server, policyPath, name, lifecycleProgressInput{Version: 1, PolicySHA256: digest, Steps: steps})
			if err != nil || repeated.Next == nil || repeated.Next.IdempotencyKey != next.IdempotencyKey {
				t.Fatalf("the approved retry key changed: %+v %v", repeated, err)
			}
		})
	}
}

func TestInstanceLifecycleProgressSelectsApprovedCleanupForEachCloud(t *testing.T) {
	f := newLifecycleProgressFixture(t)
	server := f.server(t)
	_, policyPath, digest := prepareReleaseFixturePolicy(t, f, server)
	for i, plan := range f.policy.InstanceLifecycles {
		steps := fixtureLifecycleProgress(f, i*8, 7)
		report, err := runLifecycleProgress(t, server, policyPath, plan.Name, lifecycleProgressInput{Version: 1, PolicySHA256: digest, Steps: steps})
		preview := "preview-delete"
		if i == 0 {
			preview = "preview-retire"
		}
		if err != nil || report.Next == nil || report.Next.InstanceID != f.ledger[i*8].AssetID ||
			report.Next.PreviewCommand != preview || report.Next.Account != f.policy.Cases[i*8].Account {
			t.Fatalf("cleanup misbound for %s: %+v %v", plan.Name, report, err)
		}
	}
}

func TestInstanceLifecycleProgressRejectsUnboundAndOutOfOrderHistory(t *testing.T) {
	f := newLifecycleProgressFixture(t)
	server := f.server(t)
	_, policyPath, digest := prepareReleaseFixturePolicy(t, f, server)
	steps := fixtureLifecycleProgress(f, 0, 2)
	for _, progress := range []lifecycleProgressInput{
		{Version: 1, Steps: steps},
		{Version: 1, PolicySHA256: strings.Repeat("e", 64), Steps: steps},
		{Version: 1, PolicySHA256: digest, Steps: []lifecycleProgressStep{steps[1]}},
		{Version: 1, PolicySHA256: digest, Steps: []lifecycleProgressStep{steps[0], {Case: steps[1].Case, Operation: steps[0].Operation}}},
	} {
		if report, err := runLifecycleProgress(t, server, policyPath, f.policy.InstanceLifecycles[0].Name, progress); err == nil || report.Version != 0 {
			t.Fatalf("unapproved selection reached online progress checks: %+v %v", report, err)
		}
	}
}

func newLifecycleProgressFixture(t *testing.T) instanceLifecycleFixture {
	t.Helper()
	f := newInstanceLifecycleFixture(t)
	now := time.Now().UTC().Truncate(time.Microsecond)
	shift := now.Add(-30 * time.Minute).Sub(f.policy.From)
	f.policy.From, f.policy.Until = f.policy.From.Add(shift), f.policy.Until.Add(shift)
	f.policy.RequireRolloutCoverage = true
	f.rollout = &operations.ProjectRolloutSnapshot{AsOf: now, Tenant: f.policy.Tenant, Project: f.policy.Project,
		Recovery: &dbschema.OperationRecoveryState{}}
	for i, c := range f.policy.Cases {
		if i%8 == 0 {
			f.rollout.Accounts = append(f.rollout.Accounts, operations.AccountRollout{Account: c.Account, Provider: c.Provider,
				CredentialRevision: 3, RolloutPolicy: operations.RolloutPolicy{Revision: 2}})
		}
		a := &f.rollout.Accounts[len(f.rollout.Accounts)-1]
		rule := operations.RolloutRule{Region: c.Region, Action: c.Action}
		if !slices.Contains(a.Rules, rule) {
			a.Rules = append(a.Rules, rule)
		}
		op := &f.ledger[i]
		op.CreatedAt = op.CreatedAt.Add(shift)
		op.UpdatedAt = new(op.UpdatedAt.Add(shift))
		op.RolloutBinding = &operations.OperationRolloutBinding{Destination: a.Version()}
		for j := range f.pages[i].Events {
			event := &f.pages[i].Events[j]
			event.RecordedAt = event.RecordedAt.Add(shift)
			event.CursorFingerprint = event.CursorFingerprintFor(op.ID)
		}
	}
	return f
}

func fixtureLifecycleProgress(f instanceLifecycleFixture, start, limit int) []lifecycleProgressStep {
	steps := make([]lifecycleProgressStep, 0, limit)
	for _, record := range f.records[start : start+limit] {
		steps = append(steps, lifecycleProgressStep{Case: record.Name, Operation: record.Operation})
	}
	return steps
}

func runLifecycleProgress(t *testing.T, server *httptest.Server, policyPath, name string, input lifecycleProgressInput) (lifecycleProgressReport, error) {
	t.Helper()
	var raw bytes.Buffer
	args := []string{"instance-lifecycle-progress", "lab", "compute", "--policy", policyPath, "--lifecycle", name}
	err := RunOperationsClient(t.Context(), args, server.URL+"/prefix", releaseFixtureToken,
		bytes.NewReader(marshalReleasePreflightFixture(t, input)), &raw, server.Client().Transport)
	var report lifecycleProgressReport
	if raw.Len() > 0 {
		if decodeErr := json.Unmarshal(raw.Bytes(), &report); decodeErr != nil {
			t.Fatal(decodeErr)
		}
	}
	return report, err
}
