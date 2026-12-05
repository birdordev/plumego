package cloudtest

import (
	"database/sql"
	"testing"

	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
	"with-cloud-manager/internal/provider/publiccloud"
)

func assertHuaweiResizeTraceReceipt(t *testing.T, db *sql.DB, operationID string) provider.InstanceResizeEvidence {
	t.Helper()
	var evidence provider.InstanceResizeEvidence
	err := db.QueryRowContext(t.Context(), `SELECT huawei_trace_request_id,huawei_trace_accepted_at
		FROM cmp_instance_resize_intents WHERE operation_id=$1`, operationID).Scan(&evidence.TraceRequestID, &evidence.TraceAcceptedAt)
	if err != nil || evidence.TraceRequestID != fixtureHuaweiResizeRequestID || evidence.TraceAcceptedAt.IsZero() {
		t.Fatalf("202 response header was not recorded as CTS evidence: %v", err)
	}
	return evidence
}

func testHuaweiResizeObservationEvidence(t *testing.T, db *sql.DB, f *instanceResizeFixture, client *publiccloud.Client, done operations.Operation) {
	t.Helper()
	scope := provider.Scope{Provider: f.vendor, RemoteIdentity: f.remoteIdentity(), Region: f.region, Kind: provider.Instance}
	change := provider.InstanceResize{ID: f.id, CurrentType: f.original, TargetType: f.target}
	evidence := assertHuaweiResizeTraceReceipt(t, db, done.ID)
	for _, tc := range []struct {
		name  string
		mode  uint32
		kind  provider.FailureKind
		reads int32
	}{
		{"different gateway request", fixtureHuaweiTraceForeign, "", 2},
		{"missing trace", fixtureResizeAuditMissing, "", 1},
		{"unreadable trace", fixtureResizeAuditDenied, provider.Unauthorized, 1},
		{"repeated trace cursor", fixtureHuaweiTraceCycle, provider.InvalidResponse, 2},
		{"duplicate matching traces", fixtureResizeAuditMultiple, provider.InvalidResponse, 2},
		{"different trace account", fixtureResizeAuditWrongAccount, provider.InvalidResponse, 2},
		{"different trace target", fixtureResizeAuditWrongTarget, provider.InvalidResponse, 2},
		{"different trace instance", fixtureHuaweiTraceWrongResource, provider.InvalidResponse, 2},
		{"old trace", fixtureResizeAuditOldEvent, provider.InvalidResponse, 2},
		{"unexpected order receipt", fixtureHuaweiTraceOrder, provider.InvalidResponse, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f.auditMode.Store(tc.mode)
			defer f.auditMode.Store(0)
			reads, jobs := f.auditReads.Load(), f.jobReads.Load()
			got, err := client.ObserveInstanceResize(t.Context(), scope, change, evidence)
			if got.Result != provider.ActionPending || got.RequestID != "" ||
				(tc.kind == "" && err != nil) || (tc.kind != "" && !provider.IsFailure(err, tc.kind)) ||
				f.auditReads.Load()-reads != tc.reads || f.jobReads.Load() != jobs {
				t.Fatalf("unverified trace yielded %+v, %v after %d trace reads", got, err, f.auditReads.Load()-reads)
			}
		})
	}
	t.Run("valid trace but unrelated job", func(t *testing.T) {
		jobType := "deleteVMs"
		f.huaweiDirectJobType.Store(&jobType)
		defer f.huaweiDirectJobType.Store(nil)
		got, err := client.ObserveInstanceResize(t.Context(), scope, change, evidence)
		if got.RequestID != "" || !provider.IsFailure(err, provider.InvalidResponse) {
			t.Fatalf("unrelated job yielded %+v, %v", got, err)
		}
	})
	assertResizeAuditSanitized(t, db, done, evidence.TraceRequestID)
}
