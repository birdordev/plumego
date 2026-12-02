package commands

import (
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
)

func TestAcceptanceReleaseVerifiesWorkloadZeroAndRestorePair(t *testing.T) {
	for _, tc := range []struct {
		name, issue string
		vendor      string
		edit        func(*workloadRestoreFixture)
	}{
		{name: "Tencent", vendor: provider.TencentCVM},
		{name: "Alibaba", vendor: provider.AlibabaECS},
		{name: "Huawei", vendor: provider.HuaweiECS},
		{name: "restoration listed first", edit: func(f *workloadRestoreFixture) { f.reverse = true }},
		{name: "case explicitly opts in", edit: func(f *workloadRestoreFixture) { f.gate.policy.RequireWorkloadZeroRestore = false }},
		{name: "restore accepted before stop proof", issue: "workload_restore_order_unverified", edit: func(f *workloadRestoreFixture) {
			f.restoreCreated = f.stop.CheckedAt.Add(-time.Second)
		}},
		{name: "old restore snapshot", issue: "workload_restore_admission_unverified", edit: func(f *workloadRestoreFixture) {
			f.restore.Admission.Snapshot = f.stop.Admission.Snapshot
		}},
		{name: "credential rotation", issue: "workload_restore_admission_unverified", edit: func(f *workloadRestoreFixture) {
			f.restore.Admission.CredentialRevision++
		}},
		{name: "ownership changed", issue: "workload_restore_admission_unverified", edit: func(f *workloadRestoreFixture) {
			f.restore.Admission.OwnershipRevision++
		}},
		{name: "same controller generation", issue: "workload_restore_generation_unverified", edit: func(f *workloadRestoreFixture) {
			f.restore.Observation.Generation = f.stop.Observation.Generation
			f.restore.Observation.ObservedGeneration = f.restore.Observation.Generation
		}},
		{name: "restore Pods are not ready", issue: "workload_restore_cases_unverified", edit: func(f *workloadRestoreFixture) {
			f.restore.Observation.Ready = new(2)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newWorkloadRestoreFixture(t)
			if tc.vendor != "" {
				f.gate.policy.Cases[0].Provider, f.gate.policy.Cases[1].Provider = tc.vendor, tc.vendor
				f.stop.Provider, f.restore.Provider = tc.vendor, tc.vendor
			}
			if tc.edit != nil {
				tc.edit(&f)
			}
			f.write(t)
			server := serveReleaseFixture(t, f.gate, f.serve)
			got, err := f.gate.run(t, server, nil, nil)
			want := tc.issue == ""
			if (err == nil) != want || got.Passed != want || len(got.Cases) != 2 {
				t.Fatalf("unexpected release result: %+v %v", got, err)
			}
			index := 0
			if f.reverse {
				index = 1
			}
			stop, restore := got.Cases[index], got.Cases[1-index]
			if stop.WorkloadRestore == nil || stop.WorkloadRestore.Passed != want || stop.Passed != want ||
				stop.WorkloadRestore.Operation != f.restore.Operation || stop.WorkloadRestore.Case != "restore" ||
				stop.WorkloadRestore.Issue != tc.issue || (!want && !slices.Contains(stop.Issues, tc.issue)) || restore.WorkloadRestore != nil {
				t.Fatalf("unexpected pair result: %+v %+v", stop, restore)
			}
		})
	}
}

func TestReleaseRejectsInvalidWorkloadZeroRestorePoliciesBeforeAPI(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit func(*releaseGateFixture)
	}{
		{"missing restoration", func(f *releaseGateFixture) { f.policy.Cases[0].WorkloadScale.RestoreCase = "" }},
		{"unknown case", func(f *releaseGateFixture) { f.policy.Cases[0].WorkloadScale.RestoreCase = "unknown" }},
		{"self reference", func(f *releaseGateFixture) { f.policy.Cases[0].WorkloadScale.RestoreCase = f.policy.Cases[0].Name }},
		{"without convergence", func(f *releaseGateFixture) { f.policy.RequireWorkloadConvergence = false }},
		{"no zero case", func(f *releaseGateFixture) {
			f.policy.Cases[0].WorkloadScale.RestoreCase = ""
			f.policy.Cases[0].WorkloadScale.Replicas = new(1)
		}},
		{"other workload UID", func(f *releaseGateFixture) { f.policy.Cases[1].WorkloadScale.UID = "other-uid" }},
		{"other cluster", func(f *releaseGateFixture) { f.policy.Cases[1].WorkloadScale.ClusterID = "cls-elsewhere" }},
		{"other account", func(f *releaseGateFixture) { f.policy.Cases[1].Account = "acct-other" }},
		{"other version", func(f *releaseGateFixture) { f.policy.Cases[1].ProviderAPIVersion = "v1.35.0" }},
		{"not from zero", func(f *releaseGateFixture) { f.policy.Cases[1].WorkloadScale.CurrentReplicas = new(1) }},
		{"wrong restore replica count", func(f *releaseGateFixture) { f.policy.Cases[1].WorkloadScale.Replicas = new(4) }},
		{"shared restore", func(f *releaseGateFixture) {
			third := f.policy.Cases[0]
			third.Name = "second-stop"
			f.policy.Cases = append(f.policy.Cases, third)
			// 文档签名校验发生在策略校验之后。
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newWorkloadRestoreFixture(t)
			f.write(t)
			tc.edit(&f.gate)
			server := serveReleaseFixture(t, f.gate, func(_ *http.Request, payload any) (int, any) {
				t.Error("invalid restore policy reached the API")
				return http.StatusConflict, payload
			})
			got, err := f.gate.run(t, server, nil, nil)
			if err == nil || err.Error() != "invalid workload zero restore policy" || got.Version != 0 {
				t.Fatalf("invalid restore policy accepted: %+v %v", got, err)
			}
		})
	}
}

type workloadRestoreFixture struct {
	gate            releaseGateFixture
	stop, restore   operations.WorkloadConvergenceReport
	restoreCreated  time.Time
	restoreTerminal time.Time
	reverse         bool
}

func newWorkloadRestoreFixture(t *testing.T) workloadRestoreFixture {
	t.Helper()
	f, stop, _ := workloadConvergenceReleaseFixture(t, true)
	f.policy.RequireWorkloadZeroRestore = true
	f.policy.Cases[0].WorkloadScale.RestoreCase = "restore"
	c := &f.policy.Cases[1]
	c.Name, c.ExpectedStatus, c.ExpectNoDispatch = "restore", "succeeded", false
	f.records[1].Name, f.records[1].Operation = c.Name, "op-restored"
	restore := stop
	restore.Operation = f.records[1].Operation
	restore.Admission.Snapshot = "bbbbbbbb-0000-4000-8000-000000000002"
	restore.Change.Current, restore.Change.Desired = c.WorkloadScale.CurrentReplicas, c.WorkloadScale.Replicas
	restore.Observation = &provider.WorkloadConvergence{Generation: stop.Observation.Generation + 1,
		ObservedGeneration: stop.Observation.Generation + 1, Desired: restore.Change.Desired, Pods: restore.Change.Desired,
		Ready: restore.Change.Desired, Terminating: new(0), ControllerReplicas: restore.Change.Desired,
		UpdatedReplicas: restore.Change.Desired, AvailableReplicas: restore.Change.Desired}
	terminal := f.policy.From.Add(4 * time.Minute)
	restore.StartedAt = terminal.Add(time.Second)
	restore.CheckedAt = restore.StartedAt.Add(time.Second)
	return workloadRestoreFixture{gate: f, stop: stop, restore: restore, restoreCreated: terminal.Add(-time.Minute), restoreTerminal: terminal}
}

func (f *workloadRestoreFixture) write(t *testing.T) {
	t.Helper()
	writeWorkloadConvergenceArtifact(t, &f.gate, 0, f.stop)
	writeWorkloadConvergenceArtifact(t, &f.gate, 1, f.restore)
	if f.reverse {
		slices.Reverse(f.gate.policy.Cases)
		slices.Reverse(f.gate.records)
	}
}

func (f workloadRestoreFixture) serve(r *http.Request, payload any) (int, any) {
	switch data := payload.(type) {
	case operations.Operation:
		report := f.stop
		if data.ID == f.restore.Operation {
			report = f.restore
			data.CreatedAt, data.UpdatedAt = f.restoreCreated, &f.restoreTerminal
		}
		data.ResourceKind, data.OutcomeReason = provider.KubernetesCluster, "workload_scale_observed"
		data.WorkloadScaleIntent = &provider.WorkloadScaleChange{WorkloadScaleTarget: report.Change.WorkloadScaleTarget,
			Current: *report.Change.Current, Desired: *report.Change.Desired}
		data.WorkloadScaleAdmission = &report.Admission
		return http.StatusOK, data
	case operations.EventPage:
		if strings.HasSuffix(r.URL.Path, "/"+f.restore.Operation+"/events") {
			if data.HasMore {
				data.Events[0].RecordedAt = f.restoreCreated.Add(time.Second)
			} else {
				data.Events[0].RecordedAt = f.restoreTerminal
			}
		}
		return http.StatusOK, data
	}
	return http.StatusOK, payload
}
