package commands

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/internal/dbschema"
	"with-cloud-manager/internal/operations"
)

func TestOperationReleaseBindsAdmissionReconciliationToActualThaw(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, issue string
		omit        bool
		otherDigest bool
		otherAPI    bool
		lateCapture bool
		lateArchive bool
		looseTarget bool
		coverage    bool
	}{
		{name: "readback supported by terminal and durable archive evidence"},
		{name: "version four proof without readback artifacts", omit: true, issue: "recovery_admission_reconciliation_required"},
		{name: "another report in thaw proof", otherDigest: true, issue: "recovery_thaw_reconciliation_mismatch"},
		{name: "wrong API build", otherAPI: true, issue: "recovery_admission_reconciliation_unverified"},
		{name: "report captured after thaw", lateCapture: true, issue: "recovery_admission_reconciliation_unverified"},
		{name: "archive confirmation after thaw", lateArchive: true, issue: "recovery_admission_reconciliation_archive_mismatch"},
		{name: "signed proof omits the recovered target", looseTarget: true, issue: "recovery_admission_reconciliation_target_mismatch"},
		{name: "post-incident readback cannot satisfy pre-incident coverage", coverage: true, issue: "recovery_admission_coverage_failed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newReleaseRecoveryAdmissionFixture(t)
			f.requireArchiveTargets()
			f.bindClientReceipt(0, nil)
			lost := &f.client.Samples[1]
			lost.State, lost.HTTPStatus, lost.OperationIDs = "unknown", http.StatusGatewayTimeout, nil
			f.client.ThresholdMet = false
			archived := &f.export.Receipts[1]
			archived.ReceivedAt = f.timeline.APIReadyAt.Add(time.Millisecond)
			confirmed := archived.ReceivedAt.Add(time.Millisecond)
			if tc.lateArchive {
				confirmed = f.timeline.ThawedAt.Add(time.Millisecond)
			}
			archived.ConfirmedAt = &confirmed

			var rollout operations.ProjectRolloutSnapshot
			ready := make(chan struct{})
			f.gate.additionalRead = func(r *http.Request) any {
				if strings.HasSuffix(r.URL.Path, "/operation-rollout") {
					<-ready
					return rollout
				}
				return nil
			}
			server := f.serve(t)
			f.client.APIBase, f.workload.APIBase = server.URL+"/prefix", server.URL+"/prefix"
			f.write(t)
			policy := &f.gate.policy.Recovery[0]
			policy.RequireLiveThawProof = true
			evidence := &f.gate.recovery[0]
			source := evidence.AdmissionCoverage
			if !tc.coverage {
				policy.AdmissionCoverage, evidence.AdmissionCoverage = nil, nil
			}
			started := f.timeline.APIReadyAt
			if tc.lateCapture {
				started = f.timeline.ThawedAt
			}
			receipt := archivedOperationReceipt(archived.AdmissionEvent)
			receipt.Status = "observing"
			readback := admissionReconciliation{Version: 1, Tenant: f.client.Tenant, Project: f.client.Project, APIBase: f.client.APIBase,
				ExpectedRevision: f.gate.policy.Revision, ManifestSHA256: f.client.ManifestSHA256, ClientSHA256: source.ClientReport.SHA256,
				StartedAt: started, FinishedAt: started.Add(time.Millisecond), Findings: []admissionReconciliationRow{
					{Index: 2, Case: lost.Case, Original: "unknown", State: "committed_visible", Operations: []operationAdmissionReceipt{receipt}},
				}}
			if tc.otherAPI {
				readback.ExpectedRevision = strings.Repeat("b", 40)
			}
			resultArtifact := writeRecoveryReadbackFixture(t, f.gate.root, "readback.json", readback)
			if !tc.omit {
				policy.AdmissionReconciliation = &releaseRecoveryReadbackPolicy{Source: f.export.Source, WorkloadSHA256: f.client.ManifestSHA256}
				evidence.AdmissionReconciliation = &releaseRecoveryReadbackArchive{Reconciliation: resultArtifact,
					Workload: source.Workload, ClientReport: source.ClientReport, ArchiveExport: source.ArchiveExport}
				if tc.coverage {
					for _, ref := range []*releaseArtifact{&evidence.AdmissionReconciliation.Workload,
						&evidence.AdmissionReconciliation.ClientReport, &evidence.AdmissionReconciliation.ArchiveExport} {
						raw, err := os.ReadFile(filepath.Join(f.gate.root, ref.Path))
						if err != nil {
							t.Fatal(err)
						}
						ref.Path = "readback-" + ref.Path
						writeReleaseFixture(t, f.gate.root, ref.Path, raw)
					}
				}
			}
			proof := operations.RecoveryProof{Version: operations.RecoveryProofReconciliationVersion, Generation: 2,
				FreezeEvidence: "fixture/freeze", Evidence: "fixture/readback", CoverageFrom: f.gate.policy.From, CutoffAt: f.timeline.DisruptedAt,
				RequireArchiveResourceBinding: true, AdmissionReconciliationSHA256: []string{resultArtifact.SHA256}}
			for _, entry := range f.export.Receipts {
				proof.ExpectedOperations = append(proof.ExpectedOperations, operations.RecoveryAdmission{ID: entry.OperationID,
					Tenant: entry.Tenant, Project: entry.Project, Account: entry.Account, Region: entry.Region, Action: entry.Action,
					ResourceKind: entry.ResourceKind, AcceptedAt: entry.AcceptedAt, Status: "succeeded", AssetID: entry.AssetID, VolumeID: entry.VolumeID})
			}
			if tc.otherDigest {
				proof.AdmissionReconciliationSHA256 = []string{strings.Repeat("0", 64)}
			}
			if tc.looseTarget {
				blank := ""
				proof.ExpectedOperations[1].AssetID = &blank
			}
			thaw := writeRecoveryReadbackFixture(t, f.gate.root, "thaw.json", proof)
			evidence.ThawProof = &thaw
			rollout = operations.ProjectRolloutSnapshot{Tenant: f.timeline.Tenant, Project: f.timeline.Project, AsOf: f.gate.policy.Until,
				Accounts: []operations.AccountRollout{}, ThawProofSHA256: thaw.SHA256,
				RecoveryFrozenAt: f.timeline.FrozenAt, RecoveryCutoffAt: proof.CutoffAt,
				Recovery: &dbschema.OperationRecoveryState{Generation: proof.Generation, ThawedAt: f.timeline.ThawedAt}}
			close(ready)
			report, err := f.gate.run(t, server, nil, nil)
			passed := tc.issue == ""
			if (err == nil) != passed || report.Passed != passed || len(report.Recovery) != 1 {
				t.Fatalf("expected %q, got release result %+v (%v)", tc.issue, report, err)
			}
			result := report.Recovery[0]
			verified := passed || tc.coverage
			if result.AdmissionReconciliationVerified == nil || *result.AdmissionReconciliationVerified != verified ||
				result.ThawProofVerified == nil || *result.ThawProofVerified != verified || (!passed && !slices.Contains(result.Issues, tc.issue)) {
				t.Fatalf("unexpected thaw or readback result: %+v", result)
			}
			if tc.coverage && (result.AdmissionCoverage == nil || result.AdmissionCoverage.Passed || result.AdmissionCoverage.Counts.Uncertain != 1) {
				t.Fatalf("readback obscured the original uncertain response: %+v", result.AdmissionCoverage)
			}
		})
	}
}

func writeRecoveryReadbackFixture(t *testing.T, root, name string, value any) releaseArtifact {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	data = append(data, '\n')
	writeReleaseFixture(t, root, name, data)
	return releaseArtifact{Path: name, SHA256: releaseSHA256(data)}
}
