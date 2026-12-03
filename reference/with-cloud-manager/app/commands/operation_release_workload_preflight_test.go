package commands

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
)

func TestAcceptanceOperationReleaseBindsWorkloadAccessPreflight(t *testing.T) {
	for _, tc := range []struct {
		name, issue string
		site        bool
		edit        func(*operations.WorkloadScalePreflightReport)
	}{
		{name: "approved report"},
		{name: "approved report for self-managed site", site: true},
		{name: "site report without a live version", site: true, issue: "workload_access_preflight_live_version_unverified", edit: func(r *operations.WorkloadScalePreflightReport) {
			r.KubernetesGitVersion = ""
		}},
		{name: "site version upgraded after inventory", site: true, issue: "workload_access_preflight_live_version_unverified", edit: func(r *operations.WorkloadScalePreflightReport) {
			r.KubernetesGitVersion = "v1.31.4+k3s2"
		}},
		{name: "explicit zero"},
		{name: "omitted target is not zero", issue: "workload_access_preflight_target_mismatch"},
		{name: "wrong build", issue: "workload_access_preflight_build_unverified", edit: func(r *operations.WorkloadScalePreflightReport) { r.BuildRevision = strings.Repeat("b", 40) }},
		{name: "wrong project", issue: "workload_access_preflight_target_mismatch", edit: func(r *operations.WorkloadScalePreflightReport) { r.Project = "other" }},
		{name: "wrong workload UID", issue: "workload_access_preflight_target_mismatch", edit: func(r *operations.WorkloadScalePreflightReport) { r.Change.UID = "different-uid" }},
		{name: "missing current replicas", issue: "workload_access_preflight_target_mismatch", edit: func(r *operations.WorkloadScalePreflightReport) { r.Change.Current = nil }},
		{name: "wrong Kubernetes version", issue: "workload_access_preflight_version_unverified", edit: func(r *operations.WorkloadScalePreflightReport) { r.ClusterVersion.Version = "v1.35.0" }},
		{name: "stale cloud inventory", issue: "workload_access_preflight_version_unverified", edit: func(r *operations.WorkloadScalePreflightReport) {
			r.ClusterVersion.ObservedAt = r.CheckedAt.Add(-time.Hour)
		}},
		{name: "post-admission check", issue: "workload_access_preflight_window_unverified", edit: func(r *operations.WorkloadScalePreflightReport) { r.CheckedAt = r.CheckedAt.Add(time.Minute) }},
		{name: "failed check", issue: "workload_access_preflight_report_invalid", edit: func(r *operations.WorkloadScalePreflightReport) { r.Passed = false }},
		{name: "wrong snapshot", issue: "workload_access_preflight_admission_unverified", edit: func(r *operations.WorkloadScalePreflightReport) { r.Snapshot = "bbbbbbbb-0000-4000-8000-000000000002" }},
		{name: "wrong credential revision", issue: "workload_access_preflight_admission_unverified", edit: func(r *operations.WorkloadScalePreflightReport) { r.CredentialRevision++ }},
		{name: "wrong ownership revision", issue: "workload_access_preflight_admission_unverified", edit: func(r *operations.WorkloadScalePreflightReport) { r.OwnershipRevision++ }},
		{name: "legacy operation no admission", issue: "workload_access_preflight_admission_unverified"},
		{name: "tampered report", issue: "workload_access_preflight_artifact_unverified"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, report, binding := workloadAccessReleaseFixture(t)
			if tc.site {
				version := pinSiteWorkloadPreflightFixture(&f)
				report.Provider, report.ClusterVersion.Version, report.KubernetesGitVersion = provider.KubernetesSite, version, version
				binding.KubernetesVersion = version
				writeWorkloadConvergenceArtifact(t, &f, 0, fixtureWorkloadConvergenceReport(f, report, binding))
			}
			if tc.name == "explicit zero" || tc.name == "omitted target is not zero" {
				f.policy.Cases[0].WorkloadScale.CurrentReplicas, f.policy.Cases[0].WorkloadScale.Replicas = new(3), new(0)
				report.Change.Current, report.Change.Desired = new(3), new(0)
				if tc.name == "omitted target is not zero" {
					report.Change.Desired = nil
				}
			}
			if tc.edit != nil {
				tc.edit(&report)
			}
			writeWorkloadAccessReleaseArtifact(t, &f, report)
			if tc.name == "tampered report" {
				writeReleaseFixture(t, f.root, f.records[0].WorkloadAccessPreflight.Path, []byte("{}"))
			}
			server := serveReleaseFixture(t, f, func(_ *http.Request, payload any) (int, any) {
				if op, ok := payload.(operations.Operation); ok {
					approved := f.policy.Cases[0]
					if op.Status == "failed" {
						approved = f.policy.Cases[1]
					}
					change := approved.WorkloadScale.change()
					op.ResourceKind, op.WorkloadScaleIntent = provider.KubernetesCluster, &change
					op.OutcomeReason = "workload_scale_observed"
					if tc.name != "legacy operation no admission" {
						op.WorkloadScaleAdmission = &binding
					}
					payload = op
				}
				return http.StatusOK, payload
			})
			got, err := f.run(t, server, nil, nil)
			passed := tc.issue == ""
			if (err == nil) != passed || got.Passed != passed || len(got.Cases) != 2 ||
				got.Cases[0].WorkloadAccessPreflight == nil || got.Cases[0].WorkloadAccessPreflight.Passed != passed ||
				!got.Cases[1].Passed || (!passed && !slices.Contains(got.Cases[0].Issues, tc.issue)) {
				t.Fatalf("unexpected workload preflight release report: %+v %v", got, err)
			}
			if passed && tc.site && got.Cases[0].WorkloadAccessPreflight.KubernetesGitVersion != report.KubernetesGitVersion {
				t.Fatal("release report did not retain the verified live version")
			}
		})
	}
}

func TestOperationReleaseRequiresScopedWorkloadAccessPreflight(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit func(*releaseGateFixture)
	}{
		{"missing report", func(f *releaseGateFixture) { f.records[0].WorkloadAccessPreflight = nil }},
		{"site missing mandatory report", func(f *releaseGateFixture) {
			pinSiteWorkloadPreflightFixture(f)
			f.records[0].WorkloadAccessPreflight = nil
		}},
		{"site missing mandatory worker revision", func(f *releaseGateFixture) {
			pinSiteWorkloadPreflightFixture(f)
			f.policy.RequireWorkerRevision = false
		}},
		{"report on failed case", func(f *releaseGateFixture) {
			f.records[1].WorkloadAccessPreflight = f.records[0].WorkloadAccessPreflight
		}},
		{"no approved worker revision", func(f *releaseGateFixture) { f.policy.RequireWorkerRevision = false }},
		{"unapproved report", func(f *releaseGateFixture) { f.policy.RequireWorkloadAccessPreflight = false }},
		{"missing target replicas", func(f *releaseGateFixture) { f.policy.Cases[0].WorkloadScale.Replicas = nil }},
		{"report reused as another artifact", func(f *releaseGateFixture) { f.records[0].LoadProfile = *f.records[0].WorkloadAccessPreflight }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, report, _ := workloadAccessReleaseFixture(t)
			writeWorkloadAccessReleaseArtifact(t, &f, report)
			tc.edit(&f)
			got, err := f.run(t, serveReleaseFixture(t, f, nil), nil, nil)
			if err == nil || got.Version != 0 {
				t.Fatalf("invalid workload preflight policy accepted: %+v %v", got, err)
			}
		})
	}
}

func pinSiteWorkloadPreflightFixture(f *releaseGateFixture) string {
	const version = "v1.31.4+k3s1"
	for i := range f.policy.Cases {
		f.policy.Cases[i].Provider = provider.KubernetesSite
		f.policy.Cases[i].ProviderAPIVersion, f.records[i].ProviderAPIVersion = version, version
	}
	f.policy.RequireWorkloadAccessPreflight = false
	return version
}

func workloadAccessReleaseFixture(t *testing.T) (releaseGateFixture, operations.WorkloadScalePreflightReport, operations.WorkloadScaleAdmission) {
	t.Helper()
	f := workloadReleaseFixture(t)
	f.customDispatch = false
	f.policy.RequireAPIRevision, f.policy.RequireWorkerRevision, f.policy.RequireWorkloadAccessPreflight = true, true, true
	f.headers = func(_ *http.Request, header http.Header) { header.Set(models.BuildRevisionHeader, f.policy.Revision) }
	c := f.policy.Cases[0]
	binding := operations.WorkloadScaleAdmission{Snapshot: "aaaaaaaa-0000-4000-8000-000000000001", KubernetesVersion: c.ProviderAPIVersion,
		CredentialRevision: 3, OwnershipRevision: 7}
	report := operations.WorkloadScalePreflightReport{Version: 1, Tenant: f.policy.Tenant, Project: f.policy.Project,
		Provider: c.Provider, Account: c.Account, Region: c.Region, Cluster: c.WorkloadScale.ClusterID,
		Snapshot: binding.Snapshot, CredentialRevision: binding.CredentialRevision, OwnershipRevision: binding.OwnershipRevision,
		ClusterVersion: &inventory.ClusterVersionObservation{Version: c.ProviderAPIVersion, ObservedAt: f.policy.From},
		Change: operations.WorkloadScalePreflightChange{WorkloadScaleTarget: c.WorkloadScale.WorkloadScaleTarget,
			Current: c.WorkloadScale.CurrentReplicas, Desired: c.WorkloadScale.Replicas},
		BuildRevision: f.policy.Revision, CheckedAt: f.policy.From.Add(30 * time.Second), Passed: true, Check: "update_authorization"}
	return f, report, binding
}

func writeWorkloadAccessReleaseArtifact(t *testing.T, f *releaseGateFixture, r operations.WorkloadScalePreflightReport) {
	t.Helper()
	data, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	const name = "workload-access.json"
	writeReleaseFixture(t, f.root, name, data)
	f.records[0].WorkloadAccessPreflight = &releaseArtifact{Path: name, SHA256: releaseSHA256(data)}
}
