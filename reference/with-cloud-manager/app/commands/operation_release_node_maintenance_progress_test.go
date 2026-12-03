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

func TestNodeMaintenanceProgressReturnsOnlyAnApprovedNextStep(t *testing.T) {
	for _, tc := range []struct {
		name, state, command, issue string
		steps                       int
		missingEvidence             int
		edit                        func(*nodeMaintenanceFixture)
	}{
		{name: "cordon", state: "ready", command: nodeSchedulingReleaseAction},
		{name: "drain", state: "ready", command: nodeDrainReleaseAction, steps: 1},
		{name: "uncordon", state: "ready", command: nodeSchedulingReleaseAction, steps: 2},
		{name: "complete", state: "complete", steps: 3},
		{name: "awaiting-approval", state: "waiting_for_operation", steps: 1, missingEvidence: 1, edit: func(f *nodeMaintenanceFixture) {
			f.ledger[0].Status = "awaiting_approval"
		}},
		{name: "awaiting-evidence", state: "waiting_for_evidence", steps: 1, missingEvidence: 1},
		{name: "missing-earlier-evidence", state: "blocked", issue: "node_maintenance_case_unverified", steps: 2, missingEvidence: 1},
		{name: "unfinished-prefix", state: "blocked", issue: "node_maintenance_previous_step_unfinished", steps: 2, missingEvidence: 1, edit: func(f *nodeMaintenanceFixture) {
			f.ledger[0].Status = "observing"
		}},
		{name: "needs-review", state: "blocked", issue: "node_maintenance_operation_requires_attention", steps: 1, missingEvidence: 1, edit: func(f *nodeMaintenanceFixture) {
			f.ledger[0].Status = "needs_review"
		}},
		{name: "frozen", state: "blocked", issue: "rollout_recovery_frozen", edit: func(f *nodeMaintenanceFixture) {
			f.rollout.Recovery = &dbschema.OperationRecoveryState{Generation: 1, Frozen: true}
		}},
		{name: "shared-account", state: "blocked", issue: "node_maintenance_account_unverified", edit: func(f *nodeMaintenanceFixture) {
			f.rollout.Accounts[0].Shared = true
		}},
		{name: "drain-disabled", state: "blocked", steps: 1, issue: "rollout_rule_not_enabled", edit: func(f *nodeMaintenanceFixture) {
			f.rollout.Accounts[0].Rules = f.rollout.Accounts[0].Rules[:1]
		}},
		{name: "stale-receipt", state: "blocked", steps: 1, issue: "rollout_revision_unverified", edit: func(f *nodeMaintenanceFixture) {
			f.rollout.Accounts[0].CredentialRevision++
		}},
		{name: "ownership-changed", state: "blocked", steps: 2, issue: "node_maintenance_generation_mismatch", edit: func(f *nodeMaintenanceFixture) {
			f.ledger[1].NodeDrainIntent.OwnershipRevision++
		}},
		{name: "pending-ownership-changed", state: "blocked", steps: 2, missingEvidence: 2, issue: "node_maintenance_generation_mismatch", edit: func(f *nodeMaintenanceFixture) {
			f.ledger[1].Status = "awaiting_approval"
			f.ledger[1].NodeDrainIntent.OwnershipRevision++
		}},
		{name: "premature-drain", state: "blocked", steps: 2, issue: "node_maintenance_order_unverified", edit: func(f *nodeMaintenanceFixture) {
			f.started[0] = f.ledger[1].CreatedAt
			f.checked[0] = f.started[0].Add(time.Second)
		}},
		{name: "binding-changed-during-read", state: "blocked", steps: 1, issue: "rollout_snapshot_changed", edit: func(f *nodeMaintenanceFixture) {
			var calls atomic.Int32
			f.additionalRead = func(*http.Request) any {
				snapshot := *f.rollout
				snapshot.Accounts = slices.Clone(snapshot.Accounts)
				if calls.Add(1)%2 == 0 {
					snapshot.Accounts[0].BindingFingerprint = "changed-site-binding"
				}
				return snapshot
			}
		}},
		{name: "window-not-open", state: "waiting_for_window", edit: func(f *nodeMaintenanceFixture) {
			f.policy.From = f.rollout.AsOf.Add(time.Hour)
			f.policy.Until = f.policy.From.Add(time.Hour)
		}},
		{name: "window-closed", state: "blocked", issue: "release_plan_window_closed", edit: func(f *nodeMaintenanceFixture) {
			f.policy.Until = f.rollout.AsOf.Add(-time.Minute)
		}},
		{name: "artifact-replaced", state: "blocked", steps: 1, issue: "node_scheduling_artifact_unverified"},
		{name: "api-build-replaced", state: "blocked", issue: "api_revision_unverified"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newNodeMaintenanceProgressFixture(t)
			if tc.edit != nil {
				tc.edit(&f)
			}
			f.writeReports(t)
			if tc.name == "artifact-replaced" {
				writeReleaseFixture(t, f.root, f.records[0].NodeScheduling.Path, []byte(`{"passed":true}`))
			}
			server := f.server(t)
			if tc.name == "api-build-replaced" {
				f.policy.Revision = strings.Repeat("d", 40)
			}
			_, policy, digest := prepareReleaseFixturePolicy(t, f.instanceLifecycleFixture, server)
			input := fixtureNodeMaintenanceProgress(f, digest, tc.steps)
			if tc.missingEvidence != 0 {
				input.Steps[tc.missingEvidence-1].Evidence = nil
			}
			if tc.steps == 0 {
				input.PolicySHA256 = ""
			}
			report, err := runNodeProgressFixture(t, server, f.root, policy, input)
			if (err != nil) != (tc.issue != "") || report.State != tc.state || report.Issue != tc.issue || report.PolicySHA256 != digest {
				t.Fatalf("wrong progress result: %+v %v", report, err)
			}
			if tc.command == "" {
				if report.Next != nil || (tc.state == "complete" && len(report.Completed) != 3) ||
					(strings.HasPrefix(tc.state, "waiting_for_") && tc.steps > 0 &&
						(report.Current == nil || report.Current.Operation != input.Steps[tc.steps-1].Operation)) {
					t.Fatalf("progress advanced beyond the confirmed prefix: %+v", report)
				}
				return
			}
			next, c := report.Next, f.policy.Cases[tc.steps]
			if next == nil || len(report.Completed) != tc.steps || next.Command != tc.command || next.Case != c.Name ||
				next.Account != c.Account || next.Region != c.Region || next.KubernetesVersion != c.ProviderAPIVersion ||
				next.ClusterID != "cluster-anchor" || next.UID != "worker-uid" || !validReleaseHex(next.IdempotencyKey, 32) {
				t.Fatalf("next step lost its approved target: %+v", report)
			}
			if c.NodeDrain != nil {
				if next.PreviewCommand != "preflight-node-drain" || next.PlanFingerprint != c.NodeDrain.PlanFingerprint || next.Unschedulable != nil {
					t.Fatalf("approved drain plan missing: %+v", next)
				}
			} else if next.Unschedulable == nil || *next.Unschedulable != (tc.steps == 0) {
				t.Fatalf("wrong scheduling direction: %+v", next)
			}
			repeated, err := runNodeProgressFixture(t, server, f.root, policy, input)
			if err != nil || repeated.Next == nil || repeated.Next.IdempotencyKey != next.IdempotencyKey {
				t.Fatalf("approved retry key changed: %+v %v", repeated, err)
			}
		})
	}
}

func TestNodeMaintenanceProgressRejectsUnboundHistory(t *testing.T) {
	f := newNodeMaintenanceProgressFixture(t)
	f.writeReports(t)
	server := f.server(t)
	_, policy, digest := prepareReleaseFixturePolicy(t, f.instanceLifecycleFixture, server)
	steps := fixtureNodeMaintenanceProgress(f, digest, 2).Steps
	first, second := steps[0], steps[1]
	duplicateID, duplicateEvidence := second, second
	duplicateID.Operation, duplicateEvidence.Evidence = first.Operation, first.Evidence
	for _, input := range []nodeMaintenanceProgressInput{
		{Version: 1, Steps: []nodeMaintenanceProgressStep{first}},
		{Version: 1, PolicySHA256: strings.Repeat("f", 64), Steps: []nodeMaintenanceProgressStep{first}},
		{Version: 1, PolicySHA256: digest, Steps: []nodeMaintenanceProgressStep{second}},
		{Version: 1, PolicySHA256: digest, Steps: []nodeMaintenanceProgressStep{first, duplicateID}},
		{Version: 1, PolicySHA256: digest, Steps: []nodeMaintenanceProgressStep{first, duplicateEvidence}},
	} {
		if report, err := runNodeProgressFixture(t, server, f.root, policy, input); err == nil || report.Version != 0 {
			t.Fatalf("invalid history reached the online check: %+v %v", report, err)
		}
	}
}

func newNodeMaintenanceProgressFixture(t *testing.T) nodeMaintenanceFixture {
	t.Helper()
	f := newNodeMaintenanceFixture(t)
	now := time.Now().UTC().Truncate(time.Microsecond)
	shift := now.Add(-15 * time.Minute).Sub(f.policy.From)
	f.policy.From, f.policy.Until = f.policy.From.Add(shift), f.policy.Until.Add(shift)
	first := f.policy.Cases[0]
	f.rollout = &operations.ProjectRolloutSnapshot{AsOf: now, Tenant: f.policy.Tenant, Project: f.policy.Project,
		Recovery: &dbschema.OperationRecoveryState{}, Accounts: []operations.AccountRollout{{
			Account: first.Account, Provider: first.Provider, CredentialRevision: 3, BindingFingerprint: "fixture-site-binding",
			RolloutPolicy: operations.RolloutPolicy{Revision: 2, Rules: []operations.RolloutRule{
				{Region: first.Region, Action: nodeSchedulingReleaseAction}, {Region: first.Region, Action: nodeDrainReleaseAction},
			}},
		}}}
	for i := range f.ledger {
		op := &f.ledger[i]
		op.CreatedAt, op.UpdatedAt = op.CreatedAt.Add(shift), new(op.UpdatedAt.Add(shift))
		op.RolloutBinding = &operations.OperationRolloutBinding{Destination: f.rollout.Accounts[0].Version()}
		f.started[i], f.checked[i] = f.started[i].Add(shift), f.checked[i].Add(shift)
		if plan := op.NodeDrainIntent; plan != nil {
			plan.VersionObservedAt = plan.VersionObservedAt.Add(shift)
			for j := range plan.Steps {
				step := &plan.Steps[j]
				step.ArmedAt, step.AbsentAt = step.ArmedAt.Add(shift), step.AbsentAt.Add(shift)
			}
		} else {
			op.NodeSchedulingIntent.VersionObservedAt = op.NodeSchedulingIntent.VersionObservedAt.Add(shift)
		}
		for j := range f.pages[i].Events {
			f.pages[i].Events[j].RecordedAt = f.pages[i].Events[j].RecordedAt.Add(shift)
		}
		f.replaceEventSequences(i, f.pages[i].Events[0].Sequence)
	}
	return f
}

func fixtureNodeMaintenanceProgress(f nodeMaintenanceFixture, digest string, count int) nodeMaintenanceProgressInput {
	input := nodeMaintenanceProgressInput{Version: 1, PolicySHA256: digest, Steps: make([]nodeMaintenanceProgressStep, 0, count)}
	for _, record := range f.records[:count] {
		ref := record.NodeScheduling
		if ref == nil {
			ref = record.NodeDrain
		}
		input.Steps = append(input.Steps, nodeMaintenanceProgressStep{lifecycleProgressStep: lifecycleProgressStep{Case: record.Name, Operation: record.Operation}, Evidence: ref})
	}
	return input
}

func runNodeProgressFixture(t *testing.T, server *httptest.Server, root, policy string, input nodeMaintenanceProgressInput) (nodeMaintenanceProgressReport, error) {
	t.Helper()
	args := []string{"node-maintenance-progress", "lab", "compute", "--policy", policy, "--maintenance", "worker-maintenance", "--artifacts", root}
	var output bytes.Buffer
	err := RunOperationsClient(t.Context(), args, server.URL+"/prefix", releaseFixtureToken,
		bytes.NewReader(marshalReleasePreflightFixture(t, input)), &output, server.Client().Transport)
	var report nodeMaintenanceProgressReport
	if output.Len() > 0 {
		if decodeErr := json.Unmarshal(output.Bytes(), &report); decodeErr != nil {
			t.Fatal(decodeErr)
		}
	}
	return report, err
}
