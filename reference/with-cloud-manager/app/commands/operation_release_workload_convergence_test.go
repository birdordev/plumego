package commands

import (
	"bytes"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
)

func TestAcceptanceSiteWorkloadReleaseRequiresConvergence(t *testing.T) {
	f, report, admission := workloadConvergenceReleaseFixture(t, true)
	f.policy.RequireWorkloadConvergence = false
	bindSiteWorkloadConvergence(t, &f, &report, &admission)
	server := serveReleaseFixture(t, f, func(_ *http.Request, payload any) (int, any) {
		if op, ok := payload.(operations.Operation); ok {
			c := f.policy.Cases[0]
			if op.Status == "failed" {
				c = f.policy.Cases[1]
			}
			change := c.WorkloadScale.change()
			op.ResourceKind, op.OutcomeReason = provider.KubernetesCluster, "workload_scale_observed"
			op.WorkloadScaleIntent, op.WorkloadScaleAdmission = &change, &admission
			payload = op
		}
		return http.StatusOK, payload
	})
	const missing = "workload convergence evidence does not match the approved case"
	got, err := f.run(t, server, nil, nil)
	if err == nil || !strings.Contains(err.Error(), missing) || got.Version != 0 {
		t.Errorf("verify-release accepted a signed self-managed scale without convergence: %+v (%v)", got, err)
	}
	_, policyPath, _ := prepareReleaseFixturePolicy(t, instanceLifecycleFixture{releaseGateFixture: f}, server)
	var draft bytes.Buffer
	err = runReleaseSelection(t, server, f.root, policyPath, releaseLifecycleSelection(f.records), &draft)
	if err == nil || !strings.Contains(err.Error(), missing) || draft.Len() != 0 {
		t.Errorf("prepare-release-evidence accepted a self-managed scale without convergence: %v (%d draft bytes)", err, draft.Len())
	}
	draft.Reset()
	f.records = slices.Clone(f.records)
	writeWorkloadConvergenceArtifact(t, &f, 0, report)
	selection := releaseLifecycleSelection(f.records)
	artifact := f.records[0].WorkloadConvergence
	selection.Cases[0].WorkloadConvergence = &releaseArtifact{Path: artifact.Path}
	if err := runReleaseSelection(t, server, f.root, policyPath, selection, &draft); err != nil {
		t.Fatalf("prepare-release-evidence rejected a verified site convergence report: %v", err)
	}
	var prepared signedOperationEvidence
	if err := json.Unmarshal(draft.Bytes(), &prepared); err != nil || len(prepared.Cases) != 2 ||
		prepared.Cases[0].WorkloadConvergence == nil || *prepared.Cases[0].WorkloadConvergence != *artifact ||
		prepared.Cases[1].WorkloadConvergence != nil {
		t.Fatalf("prepared draft did not bind only the successful case to the convergence report: %v", err)
	}
}

func TestAcceptanceOperationReleaseBindsWorkloadConvergence(t *testing.T) {
	for _, tc := range []struct {
		name, issue string
		edit        func(*operations.WorkloadConvergenceReport)
		positive    bool
		site        bool
	}{
		{name: "zero Pods"},
		{name: "positive Ready Pods", positive: true},
		{name: "terminating Pod", issue: "workload_convergence_observation_unverified", edit: func(r *operations.WorkloadConvergenceReport) { r.Observation.Terminating = new(1) }},
		{name: "omitted zero count", issue: "workload_convergence_observation_unverified", edit: func(r *operations.WorkloadConvergenceReport) { r.Observation.Pods = nil }},
		{name: "legacy report", issue: "workload_convergence_observation_unverified", edit: func(r *operations.WorkloadConvergenceReport) { r.Version = 1 }},
		{name: "omitted updated replicas", issue: "workload_convergence_observation_unverified", edit: func(r *operations.WorkloadConvergenceReport) { r.Observation.UpdatedReplicas = nil }},
		{name: "old replicas", issue: "workload_convergence_observation_unverified", positive: true, edit: func(r *operations.WorkloadConvergenceReport) {
			r.Observation.UpdatedReplicas = new(*r.Change.Desired - 1)
		}},
		{name: "unavailable replicas", issue: "workload_convergence_observation_unverified", positive: true, edit: func(r *operations.WorkloadConvergenceReport) {
			r.Observation.AvailableReplicas = new(*r.Change.Desired - 1)
		}},
		{name: "old controller generation", issue: "workload_convergence_observation_unverified", edit: func(r *operations.WorkloadConvergenceReport) { r.Observation.ObservedGeneration-- }},
		{name: "before operation terminal", issue: "workload_convergence_window_unverified", edit: func(r *operations.WorkloadConvergenceReport) { r.StartedAt = r.StartedAt.Add(-time.Minute) }},
		{name: "wrong operation", issue: "workload_convergence_target_mismatch", edit: func(r *operations.WorkloadConvergenceReport) { r.Operation = "op-other" }},
		{name: "wrong build", issue: "workload_convergence_build_unverified", edit: func(r *operations.WorkloadConvergenceReport) { r.BuildRevision = strings.Repeat("c", 40) }},
		{name: "wrong version", issue: "workload_convergence_version_unverified", edit: func(r *operations.WorkloadConvergenceReport) { r.ClusterVersion.Version = "v1.34.0" }},
		{name: "approved site live version", site: true},
		{name: "missing site live version", site: true, issue: "workload_convergence_live_version_unverified", edit: func(r *operations.WorkloadConvergenceReport) {
			r.KubernetesGitVersion = ""
		}},
		{name: "wrong site live version", site: true, issue: "workload_convergence_live_version_unverified", edit: func(r *operations.WorkloadConvergenceReport) {
			r.KubernetesGitVersion = "v1.31.4+k3s2"
		}},
		{name: "changed ownership", issue: "workload_convergence_admission_unverified", edit: func(r *operations.WorkloadConvergenceReport) { r.Admission.OwnershipRevision++ }},
		{name: "tampered evidence", issue: "workload_convergence_artifact_unverified"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, report, admission := workloadConvergenceReleaseFixture(t, !tc.positive)
			if tc.site {
				f.policy.RequireWorkloadConvergence = false
				bindSiteWorkloadConvergence(t, &f, &report, &admission)
			}
			if tc.edit != nil {
				tc.edit(&report)
			}
			writeWorkloadConvergenceArtifact(t, &f, 0, report)
			if tc.name == "tampered evidence" {
				writeReleaseFixture(t, f.root, f.records[0].WorkloadConvergence.Path, []byte(`{}`))
			}
			server := serveReleaseFixture(t, f, func(_ *http.Request, payload any) (int, any) {
				if op, ok := payload.(operations.Operation); ok {
					c := f.policy.Cases[0]
					if op.Status == "failed" {
						c = f.policy.Cases[1]
					}
					change := c.WorkloadScale.change()
					op.ResourceKind, op.OutcomeReason = provider.KubernetesCluster, "workload_scale_observed"
					op.WorkloadScaleIntent, op.WorkloadScaleAdmission = &change, &admission
					payload = op
				}
				return http.StatusOK, payload
			})
			got, err := f.run(t, server, nil, nil)
			passed := tc.issue == ""
			if (err == nil) != passed || got.Passed != passed || len(got.Cases) != 2 || !got.Cases[1].Passed ||
				got.Cases[0].WorkloadConvergence == nil || got.Cases[0].WorkloadConvergence.Passed != passed ||
				got.Cases[0].WorkloadConvergence.Issue != tc.issue {
				t.Fatalf("unexpected signed workload convergence release: %+v %v", got, err)
			}
			if passed && tc.site && got.Cases[0].WorkloadConvergence.KubernetesGitVersion != report.KubernetesGitVersion {
				t.Fatal("release result did not retain the verified live version")
			}
		})
	}
}

func bindSiteWorkloadConvergence(t *testing.T, f *releaseGateFixture, report *operations.WorkloadConvergenceReport, admission *operations.WorkloadScaleAdmission) {
	t.Helper()
	version := pinSiteWorkloadPreflightFixture(f)
	admission.KubernetesVersion = version
	report.Provider, report.ClusterVersion.Version, report.Admission = provider.KubernetesSite, version, *admission
	report.KubernetesGitVersion = version
	writeWorkloadAccessReleaseArtifact(t, f, operations.WorkloadScalePreflightReport{
		Version: 1, Tenant: report.Tenant, Project: report.Project, Provider: report.Provider,
		Account: report.Account, Region: report.Region, Cluster: report.Cluster, Snapshot: admission.Snapshot,
		CredentialRevision: admission.CredentialRevision, OwnershipRevision: admission.OwnershipRevision,
		ClusterVersion: &report.ClusterVersion, KubernetesGitVersion: version, Change: report.Change,
		BuildRevision: report.BuildRevision, CheckedAt: f.policy.From.Add(30 * time.Second), Passed: true,
		Check: "update_authorization",
	})
}

func TestOperationReleaseRequiresWorkloadConvergenceForSuccessOnly(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit func(*releaseGateFixture)
	}{
		{"unsigned observation", func(f *releaseGateFixture) { f.records[0].WorkloadConvergence = nil }},
		{"unapproved observation", func(f *releaseGateFixture) { f.policy.RequireWorkloadConvergence = false }},
		{"failed operation", func(f *releaseGateFixture) { f.records[1].WorkloadConvergence = f.records[0].WorkloadConvergence }},
		{"reused evidence", func(f *releaseGateFixture) { f.records[0].RawResult = *f.records[0].WorkloadConvergence }},
		{"unverified worker build", func(f *releaseGateFixture) { f.policy.RequireWorkerRevision = false }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, report, _ := workloadConvergenceReleaseFixture(t, true)
			writeWorkloadConvergenceArtifact(t, &f, 0, report)
			tc.edit(&f)
			got, err := f.run(t, serveReleaseFixture(t, f, nil), nil, nil)
			if err == nil || got.Version != 0 {
				t.Fatalf("invalid signed workload convergence evidence accepted: %+v %v", got, err)
			}
		})
	}
}

func workloadConvergenceReleaseFixture(t *testing.T, zero bool) (releaseGateFixture, operations.WorkloadConvergenceReport, operations.WorkloadScaleAdmission) {
	t.Helper()
	f, preflight, admission := workloadAccessReleaseFixture(t)
	f.policy.RequireWorkloadAccessPreflight, f.policy.RequireWorkloadConvergence = false, true
	c := f.policy.Cases[0]
	if zero {
		c.WorkloadScale.CurrentReplicas, c.WorkloadScale.Replicas = new(3), new(0)
		preflight.Change.Current, preflight.Change.Desired = c.WorkloadScale.CurrentReplicas, c.WorkloadScale.Replicas
	}
	return f, fixtureWorkloadConvergenceReport(f, preflight, admission), admission
}

func fixtureWorkloadConvergenceReport(f releaseGateFixture, preflight operations.WorkloadScalePreflightReport,
	admission operations.WorkloadScaleAdmission,
) operations.WorkloadConvergenceReport {
	started := f.policy.From.Add(2*time.Minute + time.Second)
	desired := preflight.Change.Desired
	return operations.WorkloadConvergenceReport{Version: operations.WorkloadConvergenceReportVersion, Tenant: f.policy.Tenant, Project: f.policy.Project, Operation: f.records[0].Operation,
		Provider: preflight.Provider, Account: preflight.Account, Region: preflight.Region, Cluster: preflight.Cluster, Admission: admission,
		Change: preflight.Change, ClusterVersion: *preflight.ClusterVersion, BuildRevision: f.policy.Revision,
		KubernetesGitVersion: preflight.KubernetesGitVersion, StartedAt: started, CheckedAt: started.Add(2 * time.Second), Passed: true,
		Observation: &provider.WorkloadConvergence{Generation: 5, ObservedGeneration: 5, Desired: desired,
			Pods: desired, Ready: desired, Terminating: new(0), ControllerReplicas: desired, UpdatedReplicas: desired, AvailableReplicas: desired}}
}

func writeWorkloadConvergenceArtifact(t *testing.T, f *releaseGateFixture, index int, report operations.WorkloadConvergenceReport) {
	t.Helper()
	data, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	name := f.records[index].Name + "-workload-convergence.json"
	writeReleaseFixture(t, f.root, name, data)
	f.records[index].WorkloadConvergence = &releaseArtifact{Path: name, SHA256: releaseSHA256(data)}
}
