package commands

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/internal/dbschema"
	"with-cloud-manager/internal/delivery"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
)

func TestOperationReleaseRecoveryBindsSameClientReportAtThaw(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, issue string
		strict      bool
		alter       bool
		omit        bool
		pad         bool
		unverified  bool
	}{
		{name: "same report", strict: true},
		{name: "line ending surrounding report", strict: true, pad: true},
		{name: "same receipts from another client report", strict: true, alter: true, issue: "recovery_thaw_client_report_mismatch"},
		{name: "proof omits the report", strict: true, omit: true, issue: "recovery_thaw_client_report_mismatch"},
		{name: "same report without verified receipts", strict: true, unverified: true, issue: "recovery_thaw_client_report_unverified"},
		{name: "legacy receipt policy", omit: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newReleaseRecoveryAdmissionFixture(t)
			f.requireArchiveTargets()
			f.clientTargets = tc.strict
			f.gate.policy.Recovery[0].RequireLiveThawProof = true
			for i := range f.client.Samples {
				f.bindClientReceipt(i, nil)
			}
			if tc.unverified {
				f.client.Samples[0].ReceiptSHA256 = nil
			}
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
			clientBody, err := json.Marshal(f.client)
			if err != nil {
				t.Fatal(err)
			}
			if tc.pad {
				padded := []byte("\r\n " + string(clientBody) + "\r\n")
				artifact := &f.gate.recovery[0].AdmissionCoverage.ClientReport
				writeReleaseFixture(t, f.gate.root, artifact.Path, padded)
				artifact.SHA256 = releaseSHA256(padded)
			}
			proof := operations.RecoveryProof{Version: operations.RecoveryProofVersion, Generation: 2, FreezeEvidence: "fixture/freeze",
				Evidence: "fixture/readback", CoverageFrom: f.gate.policy.From, CutoffAt: f.timeline.DisruptedAt, RequireArchiveResourceBinding: true}
			for _, receipt := range f.export.Receipts {
				proof.ExpectedOperations = append(proof.ExpectedOperations, operations.RecoveryAdmission{ID: receipt.OperationID,
					Tenant: receipt.Tenant, Project: receipt.Project, Account: receipt.Account, Region: receipt.Region,
					Action: receipt.Action, ResourceKind: receipt.ResourceKind, AcceptedAt: receipt.AcceptedAt,
					Status: "succeeded", AssetID: receipt.AssetID, VolumeID: receipt.VolumeID})
			}
			if tc.alter {
				otherClient := f.client
				otherClient.FinishedAt = otherClient.FinishedAt.Add(time.Microsecond)
				clientBody, err = json.Marshal(otherClient)
				if err != nil {
					t.Fatal(err)
				}
			}
			if !tc.omit {
				proof.ClientReportSHA256 = []string{releaseSHA256(clientBody)}
			}
			proofBody, err := json.Marshal(proof)
			if err != nil {
				t.Fatal(err)
			}
			digest := releaseSHA256(proofBody)
			writeReleaseFixture(t, f.gate.root, "thaw.json", proofBody)
			f.gate.recovery[0].ThawProof = &releaseArtifact{Path: "thaw.json", SHA256: digest}
			rollout = operations.ProjectRolloutSnapshot{Tenant: f.timeline.Tenant, Project: f.timeline.Project, AsOf: f.gate.policy.Until,
				Accounts: []operations.AccountRollout{}, ThawProofSHA256: digest,
				RecoveryFrozenAt: f.timeline.FrozenAt, RecoveryCutoffAt: proof.CutoffAt,
				Recovery: &dbschema.OperationRecoveryState{Generation: proof.Generation, ThawedAt: f.timeline.ThawedAt}}
			close(ready)
			report, err := f.gate.run(t, server, nil, nil)
			passed := tc.issue == ""
			if (err == nil) != passed || report.Passed != passed || len(report.Recovery) != 1 {
				t.Fatalf("expected %q, got release result %+v (%v)", tc.issue, report, err)
			}
			result := report.Recovery[0]
			if result.AdmissionCoverage == nil || result.AdmissionCoverage.Passed != !tc.unverified || result.ThawProofVerified == nil ||
				*result.ThawProofVerified != passed || (!passed && !slices.Contains(result.Issues, tc.issue)) {
				t.Fatalf("unexpected thaw and admission result: %+v", result)
			}
		})
	}
}

func TestOperationReleaseRecoveryAdmissionCoverage(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, issue string
		edit        func(*releaseRecoveryAdmissionFixture)
		finding     string
	}{
		{name: "binds-approved-workload-and-persisted-receipts"},
		{name: "matches actual HTTP receipts", edit: func(f *releaseRecoveryAdmissionFixture) {
			f.requireArchiveTargets()
			f.clientTargets = true
			f.bindClientReceipt(0, nil)
			f.bindClientReceipt(1, nil)
		}},
		{name: "legacy client report under strict policy", issue: "recovery_admission_client_receipt_unverified",
			finding: "recovery_admission_client_receipt_unverified", edit: func(f *releaseRecoveryAdmissionFixture) {
				f.requireArchiveTargets()
				f.clientTargets = true
			}},
		{name: "legacy archive under strict client policy", issue: "recovery_admission_client_receipt_unverified",
			finding: "recovery_admission_client_receipt_unverified", edit: func(f *releaseRecoveryAdmissionFixture) {
				f.clientTargets = true
				f.bindClientReceipt(0, nil)
				f.bindClientReceipt(1, nil)
			}},
		{name: "changed HTTP receipt target", issue: "recovery_admission_client_receipt_mismatch",
			finding: "recovery_admission_client_receipt_mismatch", edit: func(f *releaseRecoveryAdmissionFixture) {
				f.requireArchiveTargets()
				f.bindClientReceipt(0, func(r *operationAdmissionReceipt) { r.AssetID = "wrong-instance" })
				f.bindClientReceipt(1, nil)
			}},
		{name: "changed HTTP receipt acceptance time", issue: "recovery_admission_client_receipt_mismatch",
			finding: "recovery_admission_client_receipt_mismatch", edit: func(f *releaseRecoveryAdmissionFixture) {
				f.requireArchiveTargets()
				f.clientTargets = true
				f.bindClientReceipt(0, func(r *operationAdmissionReceipt) { r.CreatedAt = r.CreatedAt.Add(time.Microsecond) })
				f.bindClientReceipt(1, nil)
			}},
		{name: "invalid client digest encoding", issue: "recovery_admission_unverified", edit: func(f *releaseRecoveryAdmissionFixture) {
			f.client.Samples[0].ReceiptSHA256 = []string{"invalid"}
		}},
		{name: "client digest count differs", issue: "recovery_admission_unverified", edit: func(f *releaseRecoveryAdmissionFixture) {
			f.client.Samples[0].ReceiptSHA256 = []string{strings.Repeat("a", 64), strings.Repeat("b", 64)}
		}},
		{name: "resource binding requires declared kinds", issue: "recovery_admission_unverified", edit: func(f *releaseRecoveryAdmissionFixture) {
			f.resources = true
		}},
		{name: "requires-both-api-and-archive-standby-proof", edit: func(f *releaseRecoveryAdmissionFixture) {
			f.requireStandbyVerification()
			f.requireAPIStandbyReceipt()
		}},
		{name: "api-standby-receipt-missing", issue: "recovery_admission_coverage_failed", finding: "api_standby_receipt_unverified", edit: func(f *releaseRecoveryAdmissionFixture) {
			f.requireStandbyVerification()
			f.requireAPIStandbyReceipt()
			f.client.Samples[0].APIStandbyReceipt = false
		}},
		{name: "api-standby-receipt-from-other-build", issue: "recovery_admission_coverage_failed", finding: "api_standby_receipt_revision_unverified", edit: func(f *releaseRecoveryAdmissionFixture) {
			f.requireAPIStandbyReceipt()
			f.client.Samples[0].APIRevision = strings.Repeat("b", 40)
		}},
		{name: "api-standby-receipt-build-missing", issue: "recovery_admission_coverage_failed", finding: "api_standby_receipt_revision_unverified", edit: func(f *releaseRecoveryAdmissionFixture) {
			f.requireAPIStandbyReceipt()
			f.client.Samples[0].APIRevision = ""
		}},
		{name: "standby-proof-at-cutoff", edit: (*releaseRecoveryAdmissionFixture).requireStandbyVerification},
		{name: "standby-proof-missing", issue: "recovery_admission_coverage_failed", finding: "archive_standby_unverified", edit: func(f *releaseRecoveryAdmissionFixture) {
			f.requireStandbyVerification()
			f.export.Receipts[0].StandbyVerifiedAt = nil
		}},
		{name: "standby-proof-after-cutoff", issue: "recovery_admission_coverage_failed", finding: "archive_standby_after_cutoff", edit: func(f *releaseRecoveryAdmissionFixture) {
			f.requireStandbyVerification()
			late := f.timeline.DisruptedAt.Add(time.Microsecond)
			f.export.Receipts[0].StandbyVerifiedAt = &late
		}},
		{name: "standby-proof-before-confirmation", issue: "recovery_admission_unverified", edit: func(f *releaseRecoveryAdmissionFixture) {
			f.requireStandbyVerification()
			invalid := f.export.Receipts[0].ConfirmedAt.Add(-time.Microsecond)
			f.export.Receipts[0].StandbyVerifiedAt = &invalid
		}},
		{name: "standby-proof-without-confirmation", issue: "recovery_admission_unverified", edit: func(f *releaseRecoveryAdmissionFixture) {
			f.requireStandbyVerification()
			f.export.Receipts[0].ConfirmedAt = nil
		}},
		{name: "late-confirmation", issue: "recovery_admission_coverage_failed", edit: func(f *releaseRecoveryAdmissionFixture) {
			late := f.timeline.DisruptedAt.Add(time.Microsecond)
			f.export.Receipts[0].ConfirmedAt = &late
		}},
		{name: "unconfirmed", issue: "recovery_admission_coverage_failed", edit: func(f *releaseRecoveryAdmissionFixture) {
			f.export.Receipts[0].ConfirmedAt = nil
		}},
		{name: "missing-admission", issue: "recovery_admission_coverage_failed", edit: func(f *releaseRecoveryAdmissionFixture) {
			f.export.Receipts = f.export.Receipts[1:]
		}},
		{name: "unknown-client-result", issue: "recovery_admission_coverage_failed", edit: func(f *releaseRecoveryAdmissionFixture) {
			f.client.Samples[1].State, f.client.Samples[1].OperationIDs, f.client.Samples[1].HTTPStatus = "unknown", nil, 502
		}},
		{name: "approved-effect-omitted", issue: "recovery_admission_operation_set_mismatch", edit: func(f *releaseRecoveryAdmissionFixture) {
			f.client.Samples[1] = operationAdmissionSample{Index: 2, Case: "start", State: "not_sent"}
		}},
		{name: "wrong-account", issue: "recovery_admission_scope_mismatch", edit: func(f *releaseRecoveryAdmissionFixture) {
			f.export.Receipts[1].Account = "other-account"
		}},
		{name: "wrong-accepted-time", issue: "recovery_admission_timestamp_mismatch", edit: func(f *releaseRecoveryAdmissionFixture) {
			f.export.Receipts[1].AcceptedAt = f.export.Receipts[1].AcceptedAt.Add(-time.Microsecond)
		}},
		{name: "wrong-source", issue: "recovery_admission_unverified", edit: func(f *releaseRecoveryAdmissionFixture) {
			f.export.Source = "other-environment"
		}},
		{name: "wrong-archive-tenant", issue: "recovery_admission_unverified", edit: func(f *releaseRecoveryAdmissionFixture) {
			f.export.Receipts[1].Tenant = "other-tenant"
		}},
		{name: "wrong-archive-project", issue: "recovery_admission_unverified", edit: func(f *releaseRecoveryAdmissionFixture) {
			f.export.Receipts[1].Project = "other-project"
		}},
		{name: "wrong-origin", issue: "recovery_admission_unverified", edit: func(f *releaseRecoveryAdmissionFixture) {
			f.client.APIBase = "https://other.example.test"
		}},
		{name: "short-archive-window", issue: "recovery_admission_unverified", edit: func(f *releaseRecoveryAdmissionFixture) {
			f.export.Through = f.export.Through.Add(-time.Microsecond)
		}},
		{name: "receipt-identity-reused", issue: "recovery_admission_unverified", edit: func(f *releaseRecoveryAdmissionFixture) {
			f.export.Receipts[1].DeliveryID = f.export.Receipts[0].DeliveryID
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newReleaseRecoveryAdmissionFixture(t)
			if tc.edit != nil {
				tc.edit(&f)
			}
			f.write(t)
			report, err := f.gate.run(t, f.server, nil, nil)
			passed := tc.issue == ""
			if (err == nil) != passed || report.Passed != passed || len(report.Recovery) != 1 || report.Recovery[0].Passed != passed {
				t.Fatalf("unexpected release result: %+v %v", report, err)
			}
			recovery := report.Recovery[0]
			if passed && (recovery.AdmissionCoverage == nil || !recovery.AdmissionCoverage.Passed ||
				recovery.AdmissionCoverage.Counts.ArchivedBefore != 2 || !recovery.AdmissionCoverage.CutoffAt.Equal(f.timeline.DisruptedAt)) {
				t.Fatalf("coverage did not bind to the recovery incident: %+v", recovery.AdmissionCoverage)
			}
			if passed && f.apiStandby && (!recovery.AdmissionCoverage.APIStandbyReceiptRequired ||
				recovery.AdmissionCoverage.Counts.APIStandbyBefore != 2) {
				t.Fatalf("coverage did not include the API receipts: %+v", recovery.AdmissionCoverage)
			}
			if passed && f.clientTargets && !recovery.AdmissionCoverage.ClientReceiptBindingRequired {
				t.Fatalf("report omitted the client receipt requirement: %+v", recovery.AdmissionCoverage)
			}
			if !passed && (!slices.Contains(recovery.Issues, tc.issue) ||
				(recovery.AdmissionCoverage != nil && recovery.AdmissionCoverage.Passed)) {
				t.Fatalf("expected %s: %+v", tc.issue, recovery)
			}
			if tc.finding != "" && (recovery.AdmissionCoverage == nil ||
				recovery.AdmissionCoverage.StandbyVerificationRequired != f.standby || recovery.AdmissionCoverage.APIStandbyReceiptRequired != f.apiStandby ||
				recovery.AdmissionCoverage.ClientReceiptBindingRequired != f.clientTargets ||
				len(recovery.AdmissionCoverage.Findings) != 1 || recovery.AdmissionCoverage.Findings[0].State != tc.finding) {
				t.Fatalf("expected admission finding %s: %+v", tc.finding, recovery.AdmissionCoverage)
			}
		})
	}
}

func TestOperationReleaseRecoveryBindsBatchClientReceiptOrder(t *testing.T) {
	for _, swap := range []bool{false, true} {
		t.Run(fmt.Sprintf("swap=%t", swap), func(t *testing.T) {
			f := newReleaseRecoveryAdmissionFixture(t)
			f.requireArchiveTargets()
			f.clientTargets = true
			var batch operations.BatchInput
			var targets []operationAdmissionScope
			for i, request := range f.workload.Requests {
				var input operations.Input
				if err := json.Unmarshal(request.Body, &input); err != nil {
					t.Fatal(err)
				}
				batch.Items = append(batch.Items, operations.BatchItem{Input: input, Revision: request.Revision})
				targets = append(targets, request.Expected[0])
				f.bindClientReceipt(i, nil)
			}
			body, err := json.Marshal(batch)
			if err != nil {
				t.Fatal(err)
			}
			request := &f.workload.Requests[0]
			request.Command, request.Revision, request.Body, request.Expected = "submit-batch", 0, body, targets
			sample := &f.client.Samples[0]
			sample.BatchID = "fixture-batch"
			sample.OperationIDs = append(sample.OperationIDs, f.client.Samples[1].OperationIDs...)
			sample.ReceiptSHA256 = append(sample.ReceiptSHA256, f.client.Samples[1].ReceiptSHA256...)
			f.client.Samples[1] = operationAdmissionSample{Index: 2, Case: sample.Case, State: "not_sent"}
			if swap {
				sample.ReceiptSHA256[0], sample.ReceiptSHA256[1] = sample.ReceiptSHA256[1], sample.ReceiptSHA256[0]
			}
			f.write(t)
			report, err := f.gate.run(t, f.server, nil, nil)
			if (err != nil) != swap || report.Passed == swap || len(report.Recovery) != 1 || report.Recovery[0].AdmissionCoverage == nil {
				t.Fatalf("unexpected release decision: %+v %v", report, err)
			}
			findings := report.Recovery[0].AdmissionCoverage.Findings
			if swap && (len(findings) != 1 || findings[0].State != "recovery_admission_client_receipt_mismatch" ||
				findings[0].Index != 1 || findings[0].OperationID != sample.OperationIDs[0]) {
				t.Fatalf("unexpected batch findings: %+v", findings)
			}
		})
	}
}

func TestOperationReleaseRecoverySupplementalAdmission(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, issue string
		edit        func(*releaseRecoveryAdmissionFixture)
		volume      bool
	}{
		{name: "matches archived admission"},
		{name: "reconciliation acceptance differs", issue: "recovery_admission_timestamp_mismatch", edit: func(f *releaseRecoveryAdmissionFixture) {
			changed := f.report.Items[2].SourceAcceptedAt.Add(time.Microsecond)
			f.report.Items[2].SourceAcceptedAt = &changed
		}},
		{name: "archived acceptance differs", issue: "recovery_admission_timestamp_mismatch", edit: func(f *releaseRecoveryAdmissionFixture) {
			f.export.Receipts[2].AcceptedAt = f.export.Receipts[2].AcceptedAt.Add(time.Microsecond)
			f.export.Receipts[2].OccurredAt = f.export.Receipts[2].AcceptedAt
		}},
		{name: "terminal account differs", issue: "recovery_admission_scope_mismatch", edit: func(f *releaseRecoveryAdmissionFixture) {
			f.manifest.Receipts[2].Account = "other-account"
		}},
		{name: "terminal region differs", issue: "recovery_admission_scope_mismatch", edit: func(f *releaseRecoveryAdmissionFixture) {
			f.manifest.Receipts[2].Region = "other-region"
		}},
		{name: "terminal action differs", issue: "recovery_admission_scope_mismatch", edit: func(f *releaseRecoveryAdmissionFixture) {
			f.manifest.Receipts[2].Action = "stop"
		}},
		{name: "terminal resource kind differs", issue: "recovery_admission_scope_mismatch", edit: func(f *releaseRecoveryAdmissionFixture) {
			f.manifest.Receipts[2].Type = "volume.operation.succeeded"
		}},
		{name: "terminal asset differs", issue: "recovery_admission_target_mismatch", edit: func(f *releaseRecoveryAdmissionFixture) {
			f.manifest.Receipts[2].Asset = "other-instance"
		}},
		{name: "matches the approved volume", volume: true, edit: func(f *releaseRecoveryAdmissionFixture) {
			f.resources = true
			for i := range f.workload.Requests {
				f.workload.Requests[i].Expected[0].ResourceKind = provider.Instance
			}
		}},
		{name: "terminal volume differs", volume: true, issue: "recovery_admission_target_mismatch", edit: func(f *releaseRecoveryAdmissionFixture) {
			f.manifest.Receipts[2].Volume = "other-disk"
		}},
		{name: "archived volume differs", volume: true, issue: "recovery_admission_archive_target_mismatch", edit: func(f *releaseRecoveryAdmissionFixture) {
			f.archiveSupplementalTarget("other-disk")
		}},
		{name: "archived instance differs", volume: true, issue: "recovery_admission_archive_target_mismatch", edit: func(f *releaseRecoveryAdmissionFixture) {
			f.archiveSupplementalTarget(f.manifest.Receipts[2].Volume)
			*f.export.Receipts[2].AssetID = "other-instance"
		}},
		{name: "typed archive matches all approved targets", volume: true, edit: func(f *releaseRecoveryAdmissionFixture) {
			f.requireArchiveTargets()
		}},
		{name: "client receipt names another disk", volume: true, issue: "recovery_admission_client_receipt_mismatch", edit: func(f *releaseRecoveryAdmissionFixture) {
			f.requireArchiveTargets()
			f.clientTargets = true
			f.bindClientReceipt(0, nil)
			f.bindClientReceipt(1, nil)
			f.bindClientReceipt(2, func(r *operationAdmissionReceipt) { r.VolumeID = "other-disk" })
		}},
		{name: "strict archive rejects a legacy member", volume: true, issue: "recovery_admission_archive_target_unverified", edit: func(f *releaseRecoveryAdmissionFixture) {
			f.requireArchiveTargets()
			receipt := &f.export.Receipts[2]
			receipt.SchemaVersion, receipt.AssetID, receipt.VolumeID = 1, nil, nil
		}},
		{name: "known approved asset is absent from version two", issue: "recovery_admission_archive_target_mismatch", edit: func(f *releaseRecoveryAdmissionFixture) {
			f.requireArchiveTargets()
			*f.export.Receipts[2].AssetID = ""
		}},
		{name: "archive predates assignment of the created asset", edit: func(f *releaseRecoveryAdmissionFixture) {
			f.requireArchiveTargets()
			request := &f.workload.Requests[2]
			expected := request.Expected[0]
			expected.Action, expected.AssetID = "create", ""
			request.Command, request.Revision, request.Body = "create-instance", 0, json.RawMessage(`{"name":"fixture-created"}`)
			request.Expected = []operationAdmissionScope{expected}
			f.manifest.Receipts[2].Action, f.export.Receipts[2].Action = expected.Action, expected.Action
			*f.export.Receipts[2].AssetID = ""
			f.clientTargets = true
			f.bindClientReceipt(0, nil)
			f.bindClientReceipt(1, nil)
			f.bindClientReceipt(2, func(r *operationAdmissionReceipt) {
				r.AssetID = ""
				r.CreatedAt = r.CreatedAt.In(time.FixedZone("fixture", 8*60*60))
			})
		}},
		{name: "redelivery disagrees on volume", volume: true, issue: "recovery_receipts_unverified", edit: func(f *releaseRecoveryAdmissionFixture) {
			f.addSupplementalRedelivery()
			f.manifest.Receipts[3].Volume = "other-disk"
		}},
		{name: "consistent redelivery", edit: func(f *releaseRecoveryAdmissionFixture) {
			f.addSupplementalRedelivery()
		}},
		{name: "redelivery disagrees on source acceptance", issue: "recovery_receipts_unverified", edit: func(f *releaseRecoveryAdmissionFixture) {
			f.addSupplementalRedelivery()
			changed := f.report.Items[3].SourceAcceptedAt.Add(time.Microsecond)
			f.report.Items[3].SourceAcceptedAt = &changed
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newReleaseRecoveryAdmissionFixture(t)
			f.addSupplementalAdmission()
			if tc.volume {
				f.bindSupplementalVolume(t)
			}
			if tc.edit != nil {
				tc.edit(&f)
			}
			f.write(t)
			report, err := f.gate.run(t, f.server, nil, nil)
			passed := tc.issue == ""
			if (err == nil) != passed || report.Passed != passed || len(report.Recovery) != 1 || report.Recovery[0].Passed != passed {
				t.Fatalf("unexpected release result: %+v %v", report, err)
			}
			recovery := report.Recovery[0]
			if passed && (recovery.AdmissionCoverage == nil || !recovery.AdmissionCoverage.Passed || recovery.AdmissionCoverage.Counts.ArchivedBefore != 3) {
				t.Fatalf("supplemental receipt was not covered: %+v", recovery)
			}
			if f.archiveTargets && (recovery.AdmissionCoverage == nil || !recovery.AdmissionCoverage.ArchiveResourceBindingRequired) {
				t.Fatalf("report omitted the archive target requirement: %+v", recovery)
			}
			if !passed && !slices.Contains(recovery.Issues, tc.issue) {
				t.Fatalf("expected %s: %+v", tc.issue, recovery)
			}
			if tc.issue == "recovery_admission_timestamp_mismatch" || tc.issue == "recovery_admission_scope_mismatch" ||
				tc.issue == "recovery_admission_target_mismatch" || tc.issue == "recovery_admission_archive_target_mismatch" ||
				tc.issue == "recovery_admission_archive_target_unverified" || tc.issue == "recovery_admission_client_receipt_mismatch" {
				coverage := recovery.AdmissionCoverage
				if coverage == nil || coverage.Passed || len(coverage.Findings) != 1 || coverage.Findings[0].Index != 3 ||
					coverage.Findings[0].OperationID != f.export.Receipts[2].OperationID || coverage.Findings[0].State != tc.issue {
					t.Fatalf("missing supplemental admission finding: %+v", coverage)
				}
			}
		})
	}
}

func (f *releaseRecoveryAdmissionFixture) requireArchiveTargets() {
	f.archiveTargets = true
	for i := range f.export.Receipts {
		terminal := f.manifest.Receipts[i]
		asset, volume := terminal.Asset, terminal.Volume
		receipt := &f.export.Receipts[i]
		receipt.SchemaVersion, receipt.AssetID, receipt.VolumeID = 2, &asset, &volume
	}
}

func (f *releaseRecoveryAdmissionFixture) archiveSupplementalTarget(volume string) {
	asset := f.manifest.Receipts[2].Asset
	receipt := &f.export.Receipts[2]
	receipt.SchemaVersion, receipt.AssetID, receipt.VolumeID = 2, &asset, &volume
}

func (f *releaseRecoveryAdmissionFixture) bindSupplementalVolume(t *testing.T) {
	t.Helper()
	request := &f.workload.Requests[2]
	target := request.Expected[0]
	target.Action, target.ResourceKind, target.VolumeID = "attach-volume", provider.Instance, "disk-approved"
	body, err := json.Marshal(operations.Input{Account: target.Account, Region: target.Region, AssetID: target.AssetID,
		Action: target.Action, VolumeID: target.VolumeID, VolumeRevision: 1})
	if err != nil {
		t.Fatal(err)
	}
	request.Body, request.Expected = body, []operationAdmissionScope{target}
	f.export.Receipts[2].Action = target.Action
	f.manifest.Receipts[2].Action, f.manifest.Receipts[2].Volume = target.Action, target.VolumeID
}

func TestOperationReleaseRecoveryRejectsUnapprovedAdmissionArchive(t *testing.T) {
	for _, tc := range []string{"missing-archive", "reused-path", "different-workload", "tampered-export"} {
		t.Run(tc, func(t *testing.T) {
			f := newReleaseRecoveryAdmissionFixture(t)
			f.write(t)
			coverage := f.gate.recovery[0].AdmissionCoverage
			switch tc {
			case "missing-archive":
				f.gate.recovery[0].AdmissionCoverage = nil
			case "reused-path":
				coverage.ArchiveExport = coverage.ClientReport
			case "different-workload":
				f.gate.policy.Recovery[0].AdmissionCoverage.WorkloadSHA256 = strings.Repeat("b", 64)
			case "tampered-export":
				writeReleaseFixture(t, f.gate.root, coverage.ArchiveExport.Path, []byte("{}"))
			}
			report, err := f.gate.run(t, f.server, nil, nil)
			if err == nil || report.Passed {
				t.Fatalf("release accepted unapproved evidence: %+v %v", report, err)
			}
			if tc == "different-workload" || tc == "tampered-export" {
				if len(report.Recovery) != 1 || !slices.Contains(report.Recovery[0].Issues, "recovery_admission_unverified") {
					t.Fatalf("expected an artifact verification issue: %+v", report)
				}
			} else if len(report.Cases) != 0 {
				t.Fatalf("invalid signed archive was used for API evaluation: %+v", report)
			}
		})
	}
}

type releaseRecoveryAdmissionFixture struct {
	releaseRecoveryFixture
	server         *httptest.Server
	workload       operationAdmissionManifest
	client         operationAdmissionReport
	export         delivery.AdmissionExport
	standby        bool
	apiStandby     bool
	resources      bool
	archiveTargets bool
	clientTargets  bool
}

func newReleaseRecoveryAdmissionFixture(t *testing.T) releaseRecoveryAdmissionFixture {
	t.Helper()
	f := releaseRecoveryAdmissionFixture{releaseRecoveryFixture: newReleaseRecoveryFixture(t)}
	f.server = f.serve(t)
	policy := f.gate.policy
	accepted := policy.From.Add(time.Minute)
	start, end := accepted.Add(-time.Second), accepted.Add(time.Second)
	base := f.server.URL + "/prefix"
	f.workload = operationAdmissionManifest{APIBase: base, Tenant: policy.Tenant, Project: policy.Project, StartAt: start,
		DurationSeconds: 2, Rate: 1, Workers: 1, Cases: []operationAdmissionCase{{Name: "start", MaxP95MS: 3000}}}
	f.client = operationAdmissionReport{Version: 1, APIBase: base, Tenant: policy.Tenant, Project: policy.Project,
		From: start, Until: end, FinishedAt: end.Add(time.Second), Rate: 1, Workers: 1, ThresholdMet: true}
	f.export = delivery.AdmissionExport{Version: 1, Source: "approved-archive", From: start, Through: end}
	for i, record := range f.gate.records {
		awaited := policy.Cases[i]
		scope := operationAdmissionScope{Account: awaited.Account, Region: awaited.Region, Action: awaited.Action, AssetID: record.AssetID}
		body, err := json.Marshal(operations.Input{Account: scope.Account, Region: scope.Region, Action: scope.Action, AssetID: scope.AssetID})
		if err != nil {
			t.Fatal(err)
		}
		f.workload.Requests = append(f.workload.Requests, operationAdmissionRequest{Case: "start", Command: "submit",
			Revision: 1, Key: fmt.Sprintf("fixture-key-%d", i), Body: body, Expected: []operationAdmissionScope{scope}})
		sent := start.Add(time.Duration(i) * time.Second)
		f.client.Samples = append(f.client.Samples, operationAdmissionSample{Index: i + 1, Case: "start", State: "accepted",
			HTTPStatus: http.StatusAccepted, SentAt: &sent, RTTMS: durationMS(accepted.Add(10 * time.Millisecond).Sub(sent)),
			OperationIDs: []string{record.Operation}})
		confirmedAt := accepted.Add(20 * time.Millisecond)
		f.export.Receipts = append(f.export.Receipts, delivery.ArchivedAdmission{
			AdmissionEvent: delivery.AdmissionEvent{DeliveryID: fmt.Sprintf("00000000-0000-4000-8000-%012d", i+1),
				Sequence: fmt.Sprint(i + 1), SchemaVersion: 1, Type: delivery.AdmissionTopic, OccurredAt: accepted, AcceptedAt: accepted,
				Tenant: policy.Tenant, Project: policy.Project, OperationID: record.Operation, AdmissionID: "cmp-op-admission-v1:" + record.Operation,
				Account: scope.Account, Region: scope.Region, ResourceKind: "instance", Action: scope.Action, Status: "queued"},
			BodySHA256: releaseSHA256([]byte(record.Operation)), ReceivedAt: accepted.Add(15 * time.Millisecond), ConfirmedAt: &confirmedAt,
		})
	}
	return f
}

func (f *releaseRecoveryAdmissionFixture) requireStandbyVerification() {
	f.standby = true
	for i := range f.export.Receipts {
		f.export.Receipts[i].StandbyVerifiedAt = &f.timeline.DisruptedAt
	}
}

func (f *releaseRecoveryAdmissionFixture) addSupplementalAdmission() {
	f.addSupplementalReceipt("regenerated")
	operationID := f.manifest.Receipts[2].OperationID
	request := f.workload.Requests[1]
	request.Key = "fixture-key-2"
	f.workload.Requests = append(f.workload.Requests, request)
	f.workload.DurationSeconds++
	sent := f.client.Until
	accepted := sent.Add(10 * time.Millisecond)
	f.client.Until = f.client.Until.Add(time.Second)
	f.client.FinishedAt = f.client.FinishedAt.Add(time.Second)
	f.client.Samples = append(f.client.Samples, operationAdmissionSample{Index: 3, Case: request.Case, State: "accepted",
		HTTPStatus: http.StatusAccepted, SentAt: &sent, RTTMS: 20, OperationIDs: []string{operationID}})
	archive := f.export.Receipts[1]
	archive.OperationID, archive.AdmissionID = operationID, "cmp-op-admission-v1:"+operationID
	archive.Sequence, archive.DeliveryID = "3", "00000000-0000-4000-8000-000000000003"
	archive.AcceptedAt, archive.OccurredAt = accepted, accepted
	archive.ReceivedAt = accepted.Add(15 * time.Millisecond)
	confirmed := accepted.Add(20 * time.Millisecond)
	archive.ConfirmedAt, archive.BodySHA256 = &confirmed, releaseSHA256([]byte(operationID))
	f.export.Through = f.client.Until
	f.export.Receipts = append(f.export.Receipts, archive)
	f.report.Items[2].SourceAcceptedAt = &accepted
}

func (f *releaseRecoveryAdmissionFixture) addSupplementalRedelivery() {
	receipt, item := f.manifest.Receipts[2], f.report.Items[2]
	receipt.DeliveryID = "supplemental-redelivery"
	item.DeliveryID = receipt.DeliveryID
	f.manifest.Receipts = append(f.manifest.Receipts, receipt)
	f.report.Items = append(f.report.Items, item)
	f.report.Counts[item.State]++
}

func (f *releaseRecoveryAdmissionFixture) requireAPIStandbyReceipt() {
	f.apiStandby = true
	for i := range f.client.Samples {
		f.client.Samples[i].APIStandbyReceipt = true
		f.client.Samples[i].APIRevision = f.gate.policy.Revision
	}
}

func (f *releaseRecoveryAdmissionFixture) bindClientReceipt(index int, edit func(*operationAdmissionReceipt)) {
	archived := f.export.Receipts[index]
	terminal := f.manifest.Receipts[index]
	receipt := operationAdmissionReceipt{ID: archived.OperationID, CreatedAt: archived.AcceptedAt,
		operationAdmissionScope: operationAdmissionScope{Account: archived.Account, Region: archived.Region, Action: archived.Action,
			ResourceKind: provider.Kind(archived.ResourceKind), AssetID: terminal.Asset, VolumeID: terminal.Volume}}
	if edit != nil {
		edit(&receipt)
	}
	f.client.Samples[index].ReceiptSHA256 = []string{receipt.digest()}
}

func (f *releaseRecoveryAdmissionFixture) write(t *testing.T) {
	t.Helper()
	f.writeArchive(t)
	write := func(name string, data any) releaseArtifact {
		t.Helper()
		serialized, err := json.Marshal(data)
		if err != nil {
			t.Fatal(err)
		}
		writeReleaseFixture(t, f.gate.root, name, serialized)
		return releaseArtifact{Path: name, SHA256: releaseSHA256(serialized)}
	}
	workload := write("recovery-workload.json", f.workload)
	f.client.ManifestSHA256 = workload.SHA256
	f.gate.policy.Recovery[0].AdmissionCoverage = &releaseRecoveryAdmissionPolicy{
		Source: "approved-archive", WorkloadSHA256: workload.SHA256, RequireStandbyVerification: f.standby,
		RequireAPIStandbyReceipt: f.apiStandby, RequireResourceBinding: f.resources, RequireArchiveResourceBinding: f.archiveTargets,
		RequireClientReceiptBinding: f.clientTargets,
	}
	f.gate.recovery[0].AdmissionCoverage = &releaseRecoveryAdmissionArchive{
		Workload: workload, ClientReport: write("recovery-client.json", f.client), ArchiveExport: write("recovery-admissions.json", f.export),
	}
}
