package commands

import (
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
)

func TestAcceptanceOperationReleaseVerifiesDatabaseRename(t *testing.T) {
	for _, tc := range []struct {
		name, issue  string
		noReceipt    bool
		editPolicy   func(*operationReleaseCase)
		editEvidence func(*operations.DatabaseRenameEvidenceReport)
	}{
		{name: "native-receipt"},
		{name: "without-receipt", noReceipt: true},
		{name: "missing-approved-intent", issue: "policy", editPolicy: func(c *operationReleaseCase) { c.DatabaseRename = nil }},
		{name: "wrong-provider-version", issue: "policy", editPolicy: func(c *operationReleaseCase) { c.ProviderAPIVersion = "v2" }},
		{name: "stale-approval", issue: "database_rename_intent_mismatch", editPolicy: func(c *operationReleaseCase) { c.DatabaseRename.CredentialRevision++ }},
		{name: "wrong-target", issue: "database_rename_evidence_target_mismatch", editEvidence: func(e *operations.DatabaseRenameEvidenceReport) { e.Region = "other-region" }},
		{name: "earlier-observation", issue: "database_rename_evidence_window_unverified", editEvidence: func(e *operations.DatabaseRenameEvidenceReport) { e.StartedAt = e.Lifecycle.Dispatch.RecordedAt }},
		{name: "old-build", issue: "database_rename_version_unverified", editEvidence: func(e *operations.DatabaseRenameEvidenceReport) { e.BuildRevision = strings.Repeat("b", 40) }},
		{name: "invalid-receipt", issue: "database_rename_receipt_unverified", editEvidence: func(e *operations.DatabaseRenameEvidenceReport) { e.ReceiptSHA256 = "" }},
		{name: "wrong-name", issue: "database_rename_readback_unverified", editEvidence: func(e *operations.DatabaseRenameEvidenceReport) { e.ObservedName = e.Intent.CurrentName }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newReleaseGateFixture(t)
			f.policy.Cases, f.records = f.policy.Cases[:1], f.records[:1]
			f.policy.RequireAPIRevision, f.policy.RequireWorkerRevision = true, true
			f.headers = func(_ *http.Request, header http.Header) { header.Set(models.BuildRevisionHeader, f.policy.Revision) }
			c, entry := &f.policy.Cases[0], &f.records[0]
			const asset = "cdb-release"
			intent := operations.DatabaseRenameView{Product: provider.TencentCDB, CurrentName: "Original_db", Name: "Approved_db", OwnershipRevision: 3, CredentialRevision: 2}
			c.Action, c.ProviderAPIVersion = databaseRenameReleaseAction, intent.Change(asset).APIVersion()
			c.Target = &releaseOperationTarget{AssetID: asset, ResourceKind: provider.DatabaseInstance}
			c.DatabaseRename = &releaseDatabaseRenameCase{DatabaseRenameView: intent, Receipt: "native"}
			entry.AssetID, entry.ProviderAPIVersion = asset, c.ProviderAPIVersion
			receipt := releaseSHA256([]byte(entry.ProviderRequestID))
			if tc.noReceipt {
				c.DatabaseRename.Receipt, entry.ProviderRequestID, receipt = "absent", "", ""
			}
			created, completed := f.policy.From.Add(time.Minute), f.policy.From.Add(2*time.Minute)
			events := []operations.OperationEvent{
				{Sequence: 1, Status: "awaiting_approval", RecordedAt: created},
				{Sequence: 2, Status: "queued", RecordedAt: created.Add(time.Second)},
				{Sequence: 3, Status: "applying", RecordedAt: created.Add(2 * time.Second), DispatchWorkerRevision: f.policy.Revision},
				{Sequence: 4, Status: "observing", RecordedAt: created.Add(3 * time.Second)},
				{Sequence: 5, Status: "succeeded", RecordedAt: completed},
			}
			for i := range events {
				events[i].CursorFingerprint = events[i].CursorFingerprintFor(entry.Operation)
			}
			report := operations.DatabaseRenameEvidenceReport{Version: operations.DatabaseRenameEvidenceVersion, Tenant: f.policy.Tenant, Project: f.policy.Project,
				Operation: entry.Operation, Provider: c.Provider, ProviderAPIVersion: c.ProviderAPIVersion, Account: c.Account, Region: c.Region, AssetID: asset,
				Intent: intent, ReceiptSHA256: receipt, Lifecycle: operations.OperationEvidenceLifecycle{Approval: events[1], Dispatch: events[2], Complete: events[4]},
				BuildRevision: f.policy.Revision, StartedAt: completed.Add(time.Second), CheckedAt: completed.Add(2 * time.Second), ObservedName: intent.Name, Passed: true}
			if tc.editPolicy != nil {
				tc.editPolicy(c)
			}
			if tc.editEvidence != nil {
				tc.editEvidence(&report)
			}
			raw := marshalReleasePreflightFixture(t, report)
			entry.RawResult.SHA256 = releaseSHA256(raw)
			writeReleaseFixture(t, f.root, entry.RawResult.Path, raw)
			server := serveReleaseFixture(t, f, func(_ *http.Request, data any) (int, any) {
				switch response := data.(type) {
				case operations.Operation:
					response.ResourceKind, response.OutcomeReason, response.DatabaseRenameIntent = provider.DatabaseInstance, operations.DatabaseRenameObserved, &intent
					return http.StatusOK, response
				case operations.EventPage:
					return http.StatusOK, operations.EventPage{Events: events, NextAfter: events[4].Sequence}
				default:
					return http.StatusOK, data
				}
			})
			verified, err := f.run(t, server, nil, nil)
			if tc.issue == "policy" {
				if err == nil || verified.Version != 0 {
					t.Fatalf("接受了不完整的改名发布策略：%+v %v", verified, err)
				}
				return
			}
			if (err == nil) != (tc.issue == "") || verified.Passed != (tc.issue == "") || len(verified.Cases) != 1 ||
				(tc.issue != "" && !slices.Contains(verified.Cases[0].Issues, tc.issue)) {
				t.Fatalf("改名签验期望 %q，报告=%+v，错误=%v", tc.issue, verified, err)
			}
		})
	}
}
