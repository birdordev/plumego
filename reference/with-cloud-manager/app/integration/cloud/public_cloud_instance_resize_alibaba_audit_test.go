package cloudtest

import (
	"database/sql"
	"testing"

	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
	"with-cloud-manager/internal/provider/publiccloud"
)

func testAlibabaResizeObservationEvidence(t *testing.T, db *sql.DB, f *instanceResizeFixture, client *publiccloud.Client, done operations.Operation) {
	t.Helper()
	scope := provider.Scope{Provider: f.vendor, RemoteIdentity: f.remoteIdentity(), Region: f.region, Kind: provider.Instance}
	change := provider.InstanceResize{ID: f.id, CurrentType: f.original, TargetType: f.target}
	var evidence provider.InstanceResizeEvidence
	if err := db.QueryRowContext(t.Context(), `SELECT audit_marker,audit_dispatched_at FROM cmp_instance_resize_intents WHERE operation_id=$1`, done.ID).
		Scan(&evidence.AuditMarker, &evidence.DispatchedAt); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name  string
		mode  uint32
		kind  provider.FailureKind
		reads int32
	}{
		{"different client token", fixtureAlibabaAuditForeign, "", 2},
		{"missing audit event", fixtureResizeAuditMissing, "", 1},
		{"unreadable audit trail", fixtureResizeAuditDenied, provider.Unauthorized, 1},
		{"duplicate matches across two pages", fixtureResizeAuditMultiple, provider.InvalidResponse, 2},
		{"repeated cursor", fixtureAlibabaAuditCyclicCursor, provider.InvalidResponse, 2},
		{"page limit", fixtureAlibabaAuditEndlessPages, provider.InvalidResponse, 4},
		{"different audit account", fixtureResizeAuditWrongAccount, provider.InvalidResponse, 2},
		{"different audit target", fixtureResizeAuditWrongTarget, provider.InvalidResponse, 2},
		{"different audit region", fixtureResizeAuditWrongRegion, provider.InvalidResponse, 2},
		{"old audit event", fixtureResizeAuditOldEvent, provider.InvalidResponse, 2},
		{"failed audit write", fixtureAlibabaAuditFailedWrite, provider.InvalidResponse, 2},
		{"asynchronous audit write", fixtureAlibabaAuditAsyncWrite, provider.InvalidResponse, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f.auditMode.Store(tc.mode)
			defer f.auditMode.Store(0)
			before := f.auditReads.Load()
			got, err := client.ObserveInstanceResize(t.Context(), scope, change, evidence)
			if got.Result != provider.ActionPending || got.RequestID != "" ||
				(tc.kind == "" && err != nil) || (tc.kind != "" && !provider.IsFailure(err, tc.kind)) ||
				f.auditReads.Load()-before != tc.reads {
				t.Fatalf("unverified audit evidence yielded %+v, %v after %d reads", got, err, f.auditReads.Load()-before)
			}
		})
	}
	before := f.auditReads.Load()
	got, err := client.ObserveInstanceResize(t.Context(), scope, change, evidence)
	if err != nil || got.Result != provider.ActionSucceeded || got.RequestID != instanceResizeReceipt || f.auditReads.Load()-before != 2 {
		t.Fatalf("matching second page yielded %+v, %v after %d reads", got, err, f.auditReads.Load()-before)
	}
	before = f.auditReads.Load()
	got, err = client.ObserveInstanceResize(t.Context(), scope, change, provider.InstanceResizeEvidence{RequestID: instanceResizeReceipt})
	if err != nil || got.Result != provider.ActionSucceeded || got.RequestID != instanceResizeReceipt || f.auditReads.Load() != before {
		t.Fatalf("known synchronous receipt yielded %+v, %v or queried ActionTrail", got, err)
	}
	got, err = client.ObserveInstanceResize(t.Context(), scope, change, provider.InstanceResizeEvidence{})
	if !provider.IsFailure(err, provider.InvalidResponse) || got != (provider.InstanceResizeObservation{}) || f.auditReads.Load() != before {
		t.Fatalf("legacy operation without a receipt or token yielded %+v, %v", got, err)
	}
	assertResizeAuditSanitized(t, db, done, evidence.AuditMarker)
}
