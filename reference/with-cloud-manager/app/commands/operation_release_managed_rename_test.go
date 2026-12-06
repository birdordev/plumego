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

func TestAcceptanceOperationReleaseVerifiesManagedRename(t *testing.T) {
	for _, tc := range []struct {
		name, issue  string
		noReceipt    bool
		cache        bool
		editPolicy   func(*operationReleaseCase)
		editEvidence func(*operations.ManagedRenameEvidenceReport)
	}{
		{name: "native-receipt"},
		{name: "without-receipt", noReceipt: true},
		{name: "missing-approved-intent", issue: "policy", editPolicy: func(c *operationReleaseCase) { c.DatabaseRename = nil }},
		{name: "wrong-provider-version", issue: "policy", editPolicy: func(c *operationReleaseCase) { c.ProviderAPIVersion = "v2" }},
		{name: "stale-approval", issue: "database_rename_intent_mismatch", editPolicy: func(c *operationReleaseCase) { c.DatabaseRename.CredentialRevision++ }},
		{name: "wrong-target", issue: "database_rename_evidence_target_mismatch", editEvidence: func(e *operations.ManagedRenameEvidenceReport) { e.Region = "other-region" }},
		{name: "earlier-observation", issue: "database_rename_evidence_window_unverified", editEvidence: func(e *operations.ManagedRenameEvidenceReport) { e.StartedAt = e.Lifecycle.Dispatch.RecordedAt }},
		{name: "old-build", issue: "database_rename_version_unverified", editEvidence: func(e *operations.ManagedRenameEvidenceReport) { e.BuildRevision = strings.Repeat("b", 40) }},
		{name: "invalid-receipt", issue: "database_rename_receipt_unverified", editEvidence: func(e *operations.ManagedRenameEvidenceReport) { e.ReceiptSHA256 = "" }},
		{name: "wrong-name", issue: "database_rename_readback_unverified", editEvidence: func(e *operations.ManagedRenameEvidenceReport) { e.ObservedName = e.DatabaseRename.CurrentName }},
		{name: "cache-native", cache: true},
		{name: "cache-absent", cache: true, noReceipt: true},
		{name: "cache-missing-intent", cache: true, issue: "policy", editPolicy: func(c *operationReleaseCase) { c.CacheRename = nil }},
		{name: "cache-wrong-intent", cache: true, issue: "policy", editPolicy: func(c *operationReleaseCase) { c.DatabaseRename, c.CacheRename = c.CacheRename, nil }},
		{name: "cache-mixed-report", cache: true, issue: "cache_rename_evidence_target_mismatch", editEvidence: func(e *operations.ManagedRenameEvidenceReport) { e.DatabaseRename = e.CacheRename }},
		{name: "cache-wrong-name", cache: true, issue: "cache_rename_readback_unverified", editEvidence: func(e *operations.ManagedRenameEvidenceReport) { e.ObservedName = e.CacheRename.CurrentName }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newReleaseGateFixture(t)
			f.policy.Cases, f.records = f.policy.Cases[:1], f.records[:1]
			f.policy.RequireAPIRevision, f.policy.RequireWorkerRevision = true, true
			f.headers = func(_ *http.Request, header http.Header) { header.Set(models.BuildRevisionHeader, f.policy.Revision) }
			c, entry := &f.policy.Cases[0], &f.records[0]
			asset, kind := "cdb-release", provider.DatabaseInstance
			product, action, reason := provider.TencentCDB, databaseRenameReleaseAction, operations.DatabaseRenameObserved
			if tc.cache {
				asset, kind = "crs-release", provider.CacheInstance
				product, action, reason = provider.TencentRedis, cacheRenameReleaseAction, operations.CacheRenameObserved
			}
			intent := operations.ManagedRenameView{Product: product, CurrentName: "Original_name", Name: "Approved_name", OwnershipRevision: 3, CredentialRevision: 2}
			c.Action, c.ProviderAPIVersion = action, intent.ValidatedAPIVersion(kind, c.Provider, asset)
			c.Target = &releaseOperationTarget{AssetID: asset, ResourceKind: kind}
			approved := &releaseManagedRenameCase{ManagedRenameView: intent, Receipt: "native"}
			if tc.cache {
				c.CacheRename = approved
			} else {
				c.DatabaseRename = approved
			}
			entry.AssetID, entry.ProviderAPIVersion = asset, c.ProviderAPIVersion
			receipt := releaseSHA256([]byte(entry.ProviderRequestID))
			if tc.noReceipt {
				approved.Receipt, entry.ProviderRequestID, receipt = "absent", "", ""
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
			report := operations.ManagedRenameEvidenceReport{Version: operations.ManagedRenameEvidenceVersion, Tenant: f.policy.Tenant, Project: f.policy.Project,
				Operation: entry.Operation, Provider: c.Provider, ProviderAPIVersion: c.ProviderAPIVersion, Account: c.Account, Region: c.Region, AssetID: asset,
				ReceiptSHA256: receipt, Lifecycle: operations.OperationEvidenceLifecycle{Approval: events[1], Dispatch: events[2], Complete: events[4]},
				BuildRevision: f.policy.Revision, StartedAt: completed.Add(time.Second), CheckedAt: completed.Add(2 * time.Second), ObservedName: intent.Name, Passed: true}
			if tc.cache {
				report.CacheRename = &intent
			} else {
				report.DatabaseRename = &intent
			}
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
					response.ResourceKind, response.OutcomeReason = kind, reason
					if tc.cache {
						response.CacheRenameIntent = &intent
					} else {
						response.DatabaseRenameIntent = &intent
					}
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
