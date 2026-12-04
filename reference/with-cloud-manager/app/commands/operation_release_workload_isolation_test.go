package commands

import (
	"bytes"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/controller"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
)

func TestAcceptanceOperationReleaseRecomputesWorkloadIsolation(t *testing.T) {
	for _, tc := range []struct {
		name, issue string
		invalid     bool
	}{
		{name: "signed isolation with timely workload snapshot"},
		{name: "required case lacks approved isolation digest", invalid: true},
		{name: "signed archive omits isolation files", invalid: true},
		{name: "unapproved manifest digest", invalid: true},
		{name: "fault record reused as scale result", invalid: true},
		{name: "tampered controller log", issue: "workload_isolation_dispatch_unverified"},
		{name: "tampered fault record", issue: "workload_isolation_fault_unverified"},
		{name: "isolation for different Kubernetes version", issue: "workload_isolation_scope_mismatch"},
		{name: "version observation bound omitted", issue: "workload_isolation_scope_mismatch"},
		{name: "version observation bound predates release window", issue: "workload_isolation_scope_mismatch"},
		{name: "healthy round ran on an unapproved cluster version", issue: "workload_isolation_cluster_version_unverified"},
		{name: "recovery round has stale cluster version", issue: "workload_isolation_cluster_version_unverified"},
		{name: "recovery round did not record a cluster version", issue: "workload_isolation_cluster_version_unverified"},
		{name: "cluster version was observed in the future", issue: "workload_isolation_dispatch_invalid"},
		{name: "live affected cluster has upgraded", issue: "workload_isolation_threshold_not_met"},
		{name: "manifest omits controller build", issue: "workload_isolation_scope_mismatch"},
		{name: "manifest approves another controller build", issue: "workload_isolation_scope_mismatch"},
		{name: "healthy claim came from an old controller", issue: "workload_isolation_controller_revision_unverified"},
		{name: "failed round has no controller build", issue: "workload_isolation_controller_revision_unverified"},
		{name: "recovery round came from an old controller", issue: "workload_isolation_controller_revision_unverified"},
		{name: "unrelated schedule has an old controller build"},
		{name: "isolation for a replacement UID", issue: "workload_isolation_scope_mismatch"},
		{name: "isolation for another cluster", issue: "workload_isolation_scope_mismatch"},
		{name: "isolation recovery crosses the approved window", issue: "workload_isolation_scope_mismatch"},
		{name: "only wrong snapshot met the deadline", issue: "workload_isolation_threshold_not_met"},
		{name: "watch status served by another build", issue: "workload_isolation_live_unverified"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := workloadReleaseFixture(t)
			f.policy.RequireAPIRevision, f.policy.RequireWorkloadIsolation = true, true
			c := &f.policy.Cases[0]
			watch := releaseIsolationFixture(t, &f, tc.name)
			f.headers = func(r *http.Request, header http.Header) {
				revision := f.policy.Revision
				if tc.name == "watch status served by another build" && strings.HasSuffix(r.URL.Path, "/workloads/status") {
					revision = strings.Repeat("b", 40)
				}
				header.Set(models.BuildRevisionHeader, revision)
			}
			f.additionalRead = func(r *http.Request) any {
				return releaseIsolationFixtureRead(r, watch, f.policy.Until, tc.name)
			}
			server := serveReleaseFixture(t, f, func(r *http.Request, payload any) (int, any) {
				switch value := payload.(type) {
				case operations.Operation:
					change := c.WorkloadScale.change()
					value.ResourceKind, value.WorkloadScaleIntent = provider.KubernetesCluster, &change
					if value.Status == "succeeded" {
						value.OutcomeReason = "workload_scale_observed"
					}
					payload = value
				}
				return http.StatusOK, payload
			})
			report, err := f.run(t, server, nil, nil)
			if tc.invalid {
				if report.Version != 0 || err == nil {
					t.Fatalf("invalid approved evidence reached the release gate: %+v %v", report, err)
				}
				return
			}
			passed := tc.issue == ""
			if (err == nil) != passed || report.Passed != passed || len(report.Cases) != 2 ||
				!report.Cases[1].Passed || report.Cases[0].WorkloadIsolation == nil ||
				report.Cases[0].WorkloadIsolation.Passed != passed ||
				(!passed && !slices.Contains(report.Cases[0].Issues, tc.issue)) {
				t.Fatalf("unexpected isolation release result: %+v %v", report, err)
			}
			result := report.Cases[0].WorkloadIsolation
			if passed && (result.Proof == nil || result.Proof.RecoveredSnapshot == nil || !result.Proof.ThresholdMet ||
				result.Proof.KubernetesVersion != c.ProviderAPIVersion || result.Proof.ControllerRevision != f.policy.Revision ||
				result.Proof.RecoveredSnapshot.ClusterVersion == nil || result.Proof.RecoveredSnapshot.ClusterVersion.Version != c.ProviderAPIVersion ||
				result.Proof.HealthyClusterVersion == nil || result.Proof.AffectedClusterVersion == nil) {
				t.Fatalf("the gate did not return a recomputed isolation proof: %+v", result)
			}
			if tc.name == "only wrong snapshot met the deadline" &&
				(result.Proof == nil || !slices.Contains(result.Proof.Issues, "affected_recovery_snapshot_unverified")) {
				t.Fatalf("the gate did not verify deadline snapshot evidence: %+v", result)
			}
			if tc.name == "live affected cluster has upgraded" &&
				(result.Proof == nil || !slices.Contains(result.Proof.Issues, "affected_cluster_version_unverified")) {
				t.Fatalf("the gate did not detect a mismatched live version: %+v", result)
			}
		})
	}
}

func TestAcceptanceOperationReleaseAcceptsSelfManagedWatchIsolation(t *testing.T) {
	f, convergence, admission := workloadConvergenceReleaseFixture(t, false)
	bindSiteWorkloadConvergence(t, &f, &convergence, &admission)
	writeWorkloadConvergenceArtifact(t, &f, 0, convergence)
	f.policy.RequireWorkloadIsolation = true
	watch := releaseIsolationFixture(t, &f, "")
	f.additionalRead = func(r *http.Request) any {
		data := releaseIsolationFixtureRead(r, watch, f.policy.Until, "")
		if data != nil && strings.Contains(r.URL.Path, "/"+watch.Healthy.Cluster+"/") &&
			r.URL.Query().Get("account") != "healthy-k3s-account" {
			t.Error("signed release read the healthy site through a different account")
		}
		return data
	}
	server := serveReleaseFixture(t, f, func(_ *http.Request, payload any) (int, any) {
		if op, ok := payload.(operations.Operation); ok {
			change := f.policy.Cases[0].WorkloadScale.change()
			op.ResourceKind, op.OutcomeReason = provider.KubernetesCluster, "workload_scale_observed"
			op.WorkloadScaleIntent, op.WorkloadScaleAdmission = &change, &admission
			payload = op
		}
		return http.StatusOK, payload
	})
	got, err := f.run(t, server, nil, nil)
	if err != nil || !got.Passed || len(got.Cases) != 2 {
		t.Fatalf("signed release rejected self-managed watch evidence: %+v (%v)", got, err)
	}
	result := got.Cases[0].WorkloadIsolation
	if result == nil || !result.Passed || result.Proof == nil || result.Proof.HealthyClusterVersion == nil ||
		result.Proof.HealthyClusterVersion.Version != "v1.34.12+k3s1" || result.Proof.HealthyAccount != "healthy-k3s-account" {
		t.Fatalf("signed report did not preserve the approved healthy site: %+v", result)
	}
	_, policyPath, _ := prepareReleaseFixturePolicy(t, instanceLifecycleFixture{releaseGateFixture: f}, server)
	var draft bytes.Buffer
	if err := runReleaseSelection(t, server, f.root, policyPath, releaseLifecycleSelection(f.records), &draft); err != nil {
		t.Fatalf("release preparation rejected self-managed watch evidence: %v", err)
	}
	var prepared signedOperationEvidence
	if err := json.Unmarshal(draft.Bytes(), &prepared); err != nil || len(prepared.Cases) != 2 ||
		prepared.Cases[0].WorkloadIsolation == nil || *prepared.Cases[0].WorkloadIsolation != *f.records[0].WorkloadIsolation {
		t.Fatalf("prepared evidence did not bind the site isolation archive: %v", err)
	}
}

func releaseIsolationFixture(t *testing.T, f *releaseGateFixture, scenario string) watchIsolationPolicy {
	t.Helper()
	c := &f.policy.Cases[0]
	start := f.policy.From.Add(5 * time.Minute)
	versionSince := f.policy.From.Add(time.Minute)
	maxWait := int64(500)
	watch := watchIsolationPolicy{
		watchIsolationCoordinates: watchIsolationCoordinates{
			Tenant: f.policy.Tenant, Project: f.policy.Project, Account: c.Account, Provider: c.Provider,
			APIRevision: f.policy.Revision, ControllerRevision: f.policy.Revision, KubernetesVersion: c.ProviderAPIVersion,
			ClusterVersionObservedSince: &versionSince,
			FaultStartedAt:              start, FaultEndedAt: start.Add(time.Minute), RecoveryDeadline: start.Add(2 * time.Minute),
			Healthy:  watchIsolationSite{Region: c.Region, Cluster: "cls-healthy", ScheduleID: "7"},
			Affected: watchIsolationSite{Region: c.Region, Cluster: c.WorkloadScale.ClusterID, ScheduleID: "9"},
		},
		Version: 1, HealthyMinRounds: 1, HealthyMaxWait: &maxWait, ObservedSince: start,
		Expected: []workloadIdentity{{Namespace: "approved", Kind: "Deployment", Name: "billing", UID: "approved-uid"}},
	}
	if c.Provider == provider.KubernetesSite {
		watch.HealthyAccount = "healthy-k3s-account"
		watch.HealthyKubernetesVersion = "v1.34.12+k3s1"
		watch.Healthy.Region = "healthy-site"
	}
	switch scenario {
	case "isolation for different Kubernetes version":
		watch.KubernetesVersion = "v1.35.0"
	case "version observation bound omitted":
		watch.ClusterVersionObservedSince = nil
	case "version observation bound predates release window":
		versionSince = f.policy.From.Add(-time.Second)
	case "manifest omits controller build":
		watch.ControllerRevision = ""
	case "manifest approves another controller build":
		watch.ControllerRevision = strings.Repeat("b", 40)
	case "isolation for a replacement UID":
		watch.Expected[0].UID = "replacement-uid"
	case "isolation for another cluster":
		watch.Affected.Cluster = "cls-wrong"
	case "isolation recovery crosses the approved window":
		watch.RecoveryDeadline = f.policy.Until.Add(time.Second)
	}
	raw, err := json.Marshal(watch)
	if err != nil {
		t.Fatal(err)
	}
	artifact := func(path string, data []byte) releaseArtifact {
		t.Helper()
		writeReleaseFixture(t, f.root, path, data)
		return releaseArtifact{Path: path, SHA256: releaseSHA256(data)}
	}
	files := releaseWorkloadIsolationArchive{
		Manifest:    artifact("watch-isolation.json", raw),
		DispatchLog: artifact("watch-dispatch.ndjson", releaseIsolationFixtureLog(t, watch, scenario)),
		FaultResult: artifact("fault-trace.json", []byte(`{"trace":"fixture disconnect then restore"}`)),
	}
	c.WorkloadScale.IsolationManifestSHA256 = files.Manifest.SHA256
	f.records[0].WorkloadIsolation = &files
	switch scenario {
	case "required case lacks approved isolation digest":
		c.WorkloadScale.IsolationManifestSHA256 = ""
	case "signed archive omits isolation files":
		f.records[0].WorkloadIsolation = nil
	case "unapproved manifest digest":
		c.WorkloadScale.IsolationManifestSHA256 = strings.Repeat("b", 64)
	case "fault record reused as scale result":
		files.FaultResult = f.records[0].RawResult
	case "tampered controller log":
		writeReleaseFixture(t, f.root, files.DispatchLog.Path, []byte("modified"))
	case "tampered fault record":
		writeReleaseFixture(t, f.root, files.FaultResult.Path, []byte("modified"))
	}
	return watch
}

const releaseIsolationFixtureSnapshot = "c2e86da8-3105-437c-bfd9-3aca61388a1e"

func releaseIsolationFixtureLog(t *testing.T, watch watchIsolationPolicy, scenario string) []byte {
	t.Helper()
	var logs bytes.Buffer
	appendEvent := func(message string, schedule, fence int, fields map[string]any) {
		t.Helper()
		fields["msg"], fields["schema_version"], fields["schedule_id"], fields["fence"] = message, 1, schedule, fence
		account := watch.Account
		if schedule == 7 && watch.HealthyAccount != "" {
			account = watch.HealthyAccount
		}
		fields["tenant"], fields["provider"], fields["account"] = watch.Tenant, watch.Provider, account
		fields["controller_revision"] = watch.ControllerRevision
		switch {
		case scenario == "failed round has no controller build" && message == controller.WorkloadWatchRoundFailedEvent:
			delete(fields, "controller_revision")
		case schedule == 7 && message == controller.WorkloadWatchDispatchEvent && scenario == "healthy claim came from an old controller",
			schedule == 9 && fence == 2 && message == controller.WorkloadWatchRoundEvent && scenario == "recovery round came from an old controller",
			schedule == 11:
			fields["controller_revision"] = strings.Repeat("b", 40)
		}
		if err := json.NewEncoder(&logs).Encode(fields); err != nil {
			t.Fatal(err)
		}
	}
	observed := watch.FaultEndedAt.Add(2 * time.Second)
	digest := releaseSHA256([]byte("approved\nDeployment\nbilling\napproved-uid\n"))
	if scenario == "only wrong snapshot met the deadline" {
		digest = releaseSHA256([]byte("approved\nDeployment\nbilling\nstale-uid\n"))
	}
	for _, round := range []struct {
		id, fence int
		claimed   time.Time
		failed    bool
	}{
		{7, 1, watch.FaultStartedAt.Add(time.Second), false},
		{9, 1, watch.FaultStartedAt.Add(2 * time.Second), true},
		{9, 2, watch.FaultEndedAt.Add(time.Second), false},
	} {
		appendEvent(controller.WorkloadWatchDispatchEvent, round.id, round.fence, map[string]any{
			"kind": controller.WorkloadWatchScheduleKind, "claimed_at": round.claimed, "due_at": round.claimed, "due_wait_ms": 0,
		})
		fields := map[string]any{"finished_at": round.claimed.Add(time.Second), "committed_by": round.claimed.Add(2 * time.Second)}
		if round.failed {
			fields["outcome"] = "failure"
			appendEvent(controller.WorkloadWatchRoundFailedEvent, round.id, round.fence, fields)
		} else {
			fields["snapshot_id"], fields["workload_identities_sha256"] = releaseIsolationFixtureSnapshot, digest
			fields["snapshot_observed_at"] = observed
			version := inventory.ClusterVersionObservation{Version: watch.KubernetesVersion, ObservedAt: watch.FaultStartedAt}
			switch {
			case scenario == "healthy round ran on an unapproved cluster version" && round.id == 7:
				version.Version = "v1.32.0"
			case round.id == 7 && watch.HealthyKubernetesVersion != "":
				version.Version = watch.HealthyKubernetesVersion
			case scenario == "recovery round has stale cluster version" && round.id == 9:
				version.ObservedAt = watch.ClusterVersionObservedSince.Add(-time.Second)
			case scenario == "cluster version was observed in the future" && round.id == 9:
				version.ObservedAt = round.claimed.Add(time.Minute)
			}
			if scenario != "recovery round did not record a cluster version" || round.id != 9 {
				fields["cluster_version"] = version
			}
			if round.id == 7 {
				fields["snapshot_observed_at"] = round.claimed
			}
			appendEvent(controller.WorkloadWatchRoundEvent, round.id, round.fence, fields)
		}
	}
	if scenario == "unrelated schedule has an old controller build" {
		claimed := watch.FaultEndedAt.Add(time.Second)
		appendEvent(controller.WorkloadWatchDispatchEvent, 11, 1, map[string]any{
			"kind": controller.WorkloadWatchScheduleKind, "claimed_at": claimed, "due_at": claimed, "due_wait_ms": 0,
		})
	}
	return logs.Bytes()
}

func releaseIsolationFixtureRead(r *http.Request, watch watchIsolationPolicy, at time.Time, scenario string) any {
	observed := watch.FaultEndedAt.Add(2 * time.Second)
	started := watch.FaultEndedAt.Add(time.Second)
	info := inventory.ClusterSnapshotInfo{Snapshot: releaseIsolationFixtureSnapshot, ObservedAt: observed, Total: 1}
	version := inventory.ClusterVersionObservation{Version: watch.KubernetesVersion, ObservedAt: watch.FaultStartedAt}
	switch {
	case strings.HasSuffix(r.URL.Path, "/"+watch.Affected.Cluster+"/workloads"):
		return inventory.ClusterWorkloadsPage{ClusterSnapshotInfo: info,
			Workloads: []provider.ClusterWorkload{{Namespace: "approved", Kind: "Deployment", Name: "billing", UID: "approved-uid"}}}
	case strings.HasSuffix(r.URL.Path, "/"+watch.Affected.Cluster+"/workloads/status"):
		if scenario == "live affected cluster has upgraded" {
			version.Version = "v1.34.0"
		}
		return inventory.ClusterWorkloadStatus{AsOf: at, State: "observing", ClusterVersion: &version,
			Snapshot: &inventory.ClusterWorkloadStatusSnapshot{ID: info.Snapshot, ObservedAt: observed, Total: 1, WatchRoundStartedAt: &started},
			Watch:    &inventory.ClusterWorkloadStatusPlan{Enabled: true, ScheduleID: watch.Affected.ScheduleID, Provider: watch.Provider}}
	case strings.HasSuffix(r.URL.Path, "/"+watch.Healthy.Cluster+"/workloads/status"):
		if watch.HealthyKubernetesVersion != "" {
			version.Version = watch.HealthyKubernetesVersion
		}
		return inventory.ClusterWorkloadStatus{AsOf: at, State: "observing", ClusterVersion: &version,
			Watch: &inventory.ClusterWorkloadStatusPlan{Enabled: true, ScheduleID: watch.Healthy.ScheduleID, Provider: watch.Provider}}
	}
	return nil
}
