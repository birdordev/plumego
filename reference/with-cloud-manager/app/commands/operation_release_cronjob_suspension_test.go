package commands

import (
	"net/http"
	"net/http/httptest"

	"slices"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
)

func TestOperationReleaseVerifiesCronJobSuspension(t *testing.T) {
	for _, tc := range []struct {
		name, issue string
		suspended   bool
		editReport  func(*operations.CronJobSuspensionEvidenceReport)
		edit        func(*releaseGateFixture)
	}{
		{name: "pause", suspended: true},
		{name: "resume"},
		{name: "wrong-marker", issue: "cronjob_suspension_observation_unverified", editReport: func(r *operations.CronJobSuspensionEvidenceReport) {
			r.Observation.Marker = "different-operation"
		}},
		{name: "wrong-generation", issue: "cronjob_suspension_observation_unverified", editReport: func(r *operations.CronJobSuspensionEvidenceReport) {
			r.Observation.Generation++
		}},
		{name: "implicit-resume", issue: "cronjob_suspension_observation_unverified", editReport: func(r *operations.CronJobSuspensionEvidenceReport) {
			r.Observation.Suspended = nil
		}},
		{name: "wrong-target", issue: "cronjob_suspension_target_mismatch", editReport: func(r *operations.CronJobSuspensionEvidenceReport) {
			r.Project = "other"
		}},
		{name: "wrong-build", issue: "cronjob_suspension_build_unverified", editReport: func(r *operations.CronJobSuspensionEvidenceReport) {
			r.BuildRevision = strings.Repeat("d", 40)
		}},
		{name: "wrong-version", issue: "cronjob_suspension_version_unverified", editReport: func(r *operations.CronJobSuspensionEvidenceReport) {
			r.KubernetesGitVersion = "v1.31.4+k3s2"
		}},
		{name: "wrong-approval", issue: "cronjob_suspension_lifecycle_unverified", editReport: func(r *operations.CronJobSuspensionEvidenceReport) {
			r.Lifecycle.Approval.RecordedAt = r.Lifecycle.Approval.RecordedAt.Add(time.Millisecond)
			r.Lifecycle.Approval.CursorFingerprint = r.Lifecycle.Approval.CursorFingerprintFor(r.Operation)
		}},
		{name: "wrong-credential", issue: "cronjob_suspension_intent_unverified", editReport: func(r *operations.CronJobSuspensionEvidenceReport) {
			r.Intent.CredentialRevision++
		}},
		{name: "premature-observation", issue: "cronjob_suspension_window_unverified", editReport: func(r *operations.CronJobSuspensionEvidenceReport) {
			r.StartedAt = r.Lifecycle.Complete.RecordedAt.Add(-time.Second)
		}},
		{name: "wrong-artifact-hash", edit: func(f *releaseGateFixture) {
			f.records[0].CronJobSuspension.SHA256 = strings.Repeat("d", 64)
		}},
		{name: "missing-artifact", edit: func(f *releaseGateFixture) { f.records[0].CronJobSuspension = nil }},
		{name: "shared-artifact", edit: func(f *releaseGateFixture) { f.records[0].RawResult = *f.records[0].CronJobSuspension }},
		{name: "missing-policy-selector", edit: func(f *releaseGateFixture) { f.policy.Cases[0].CronJobSuspension = nil }},
		{name: "implicit-policy-resume", edit: func(f *releaseGateFixture) { f.policy.Cases[0].CronJobSuspension.Suspended = nil }},
		{name: "unverified-worker", edit: func(f *releaseGateFixture) { f.policy.RequireWorkerRevision = false }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, evidence := cronJobSuspensionReleaseFixture(t, tc.suspended)
			server := serveCronJobSuspensionReleaseFixture(t, f, evidence)
			if tc.editReport != nil {
				tc.editReport(&evidence)
			}
			data := marshalReleasePreflightFixture(t, evidence)
			const path = "cronjob-suspension.json"
			writeReleaseFixture(t, f.root, path, data)
			f.records[0].CronJobSuspension = &releaseArtifact{Path: path, SHA256: releaseSHA256(data)}
			if tc.edit != nil {
				tc.edit(&f)
			}
			report, err := f.run(t, server, nil, nil)
			switch {
			case tc.issue != "":
				if err == nil || report.Passed || len(report.Cases) != 1 || !slices.Contains(report.Cases[0].Issues, tc.issue) {
					t.Fatalf("expected rejection %q: %+v %v", tc.issue, report, err)
				}
			case tc.edit != nil:
				if err == nil || report.Passed {
					t.Fatalf("invalid signed evidence passed: %+v %v", report, err)
				}
			default:
				if err != nil || !report.Passed || len(report.Cases) != 1 ||
					report.Cases[0].CronJobSuspension == nil || !report.Cases[0].CronJobSuspension.Passed {
					t.Fatalf("cronjob suspension proof did not pass: %+v %v", report, err)
				}
			}
		})
	}
}

func cronJobSuspensionReleaseFixture(t *testing.T, suspended bool) (releaseGateFixture, operations.CronJobSuspensionEvidenceReport) {
	t.Helper()
	f := newReleaseGateFixture(t)
	f.policy.RequireAPIRevision, f.policy.RequireWorkerRevision = true, true
	f.headers = func(_ *http.Request, header http.Header) { header.Set(models.BuildRevisionHeader, f.policy.Revision) }
	f.policy.Cases, f.records = f.policy.Cases[:1], f.records[:1]
	c := &f.policy.Cases[0]
	const version, cluster, operation = "v1.31.4+k3s1", "cluster-fixture", "op-succeeded"
	change := provider.CronJobSuspensionChange{UID: "cronjob-uid", Namespace: "development", Name: "nightly", Generation: 5, Suspended: suspended}
	c.Provider, c.Action, c.ProviderAPIVersion = provider.KubernetesSite, cronJobSuspensionReleaseAction, version
	c.CronJobSuspension = &releaseCronJobSuspensionCase{ClusterID: cluster, UID: change.UID, Namespace: change.Namespace, Name: change.Name, Suspended: &suspended}
	f.records[0].AssetID, f.records[0].ProviderAPIVersion, f.records[0].ProviderRequestID = cluster, version, ""
	created, completed := f.policy.From.Add(time.Minute), f.policy.From.Add(2*time.Minute)
	lifecycle := operations.OperationEvidenceLifecycle{
		Approval: operations.OperationEvent{Sequence: 11, Status: "queued", RecordedAt: created.Add(time.Second)},
		Dispatch: operations.OperationEvent{Sequence: 12, Status: "applying", RecordedAt: created.Add(2 * time.Second), DispatchWorkerRevision: f.policy.Revision},
		Complete: operations.OperationEvent{Sequence: 13, Status: "succeeded", RecordedAt: completed},
	}
	for _, e := range []*operations.OperationEvent{&lifecycle.Approval, &lifecycle.Dispatch, &lifecycle.Complete} {
		e.CursorFingerprint = e.CursorFingerprintFor(operation)
	}
	return f, operations.CronJobSuspensionEvidenceReport{
		Version: operations.CronJobSuspensionEvidenceVersion, Tenant: f.policy.Tenant, Project: f.policy.Project,
		Operation: operation, Provider: c.Provider, Account: c.Account, Region: c.Region, Cluster: cluster,
		Intent: operations.CronJobSuspensionIntent{CronJobSuspensionChange: change, Snapshot: "snapshot-fixture", OwnershipRevision: 1,
			CredentialRevision: 3, KubernetesVersion: version, VersionObservedAt: f.policy.From.Add(15 * time.Second)},
		Lifecycle:            lifecycle,
		InventoryVersion:     inventory.ClusterVersionObservation{Version: version, ObservedAt: f.policy.From.Add(30 * time.Second)},
		KubernetesGitVersion: version, BuildRevision: f.policy.Revision, StartedAt: completed.Add(time.Second), CheckedAt: completed.Add(2 * time.Second),
		Observation: &provider.CronJobSuspensionObservation{UID: change.UID, Generation: change.Generation + 1, Suspended: &suspended, Marker: operation},
		Passed:      true,
	}
}

func serveCronJobSuspensionReleaseFixture(t *testing.T, f releaseGateFixture, evidence operations.CronJobSuspensionEvidenceReport) *httptest.Server {
	t.Helper()
	return serveReleaseFixture(t, f, func(r *http.Request, data any) (int, any) {
		if op, ok := data.(operations.Operation); ok {
			op.ResourceKind, op.CronJobSuspensionIntent = provider.KubernetesCluster, &evidence.Intent
			op.OutcomeReason = operations.CronJobSuspensionObserved
			return http.StatusOK, op
		}
		if strings.HasSuffix(r.URL.Path, "/op-succeeded/events") {
			lifecycle := evidence.Lifecycle
			created := operations.OperationEvent{Sequence: 10, Status: "awaiting_approval", RecordedAt: f.policy.From.Add(time.Minute)}
			created.CursorFingerprint = created.CursorFingerprintFor(evidence.Operation)
			return http.StatusOK, operations.EventPage{
				Events:    []operations.OperationEvent{created, lifecycle.Approval, lifecycle.Dispatch, lifecycle.Complete},
				NextAfter: lifecycle.Complete.Sequence,
			}
		}
		return http.StatusOK, data
	})
}
