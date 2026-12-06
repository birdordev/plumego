package cloudtest

import (
	"database/sql"
	"sync/atomic"
	"testing"

	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
)

func checkBucketRetentionVersioningGuard(t *testing.T, db *sql.DB, f *bucketFixture, writes *atomic.Int32,
	apply func(string) operations.Operation,
) {
	t.Helper()
	const protected = "bucket_versioning_retention_protected"
	const unavailable = "bucket_versioning_preflight_unavailable"
	type probe struct {
		name   string
		mode   int32
		reason string
	}
	probes := []probe{
		{"object-lock-no-default", fixtureRetentionNoDefault, protected},
		{"object-lock-default", fixtureRetentionDefault, protected},
		{"object-lock-read-denied", fixtureRetentionDenied, unavailable},
		{"object-lock-malformed", fixtureRetentionMalformed, unavailable},
	}
	if f.vendor == provider.AlibabaECS {
		probes = append(probes,
			probe{"bucket-worm-in-progress", fixtureRetentionBucketPending, protected},
			probe{"bucket-worm-locked", fixtureRetentionBucketLocked, protected},
			probe{"bucket-worm-read-denied", fixtureRetentionBucketDenied, unavailable},
		)
	}
	beforeWrites, beforeCredentials := writes.Load(), f.writeCredentials.Load()
	for _, test := range probes {
		f.retentionMode.Store(test.mode)
		op := apply(test.name)
		var dispatches int
		if err := db.QueryRowContext(t.Context(), `SELECT count(*) FROM cmp_instance_operation_events
			WHERE operation_id=$1 AND status='applying'`, op.ID).Scan(&dispatches); err != nil {
			t.Fatal(err)
		}
		if op.OutcomeReason != test.reason || op.ProviderRequestID != "" || dispatches != 0 ||
			writes.Load() != beforeWrites || f.writeCredentials.Load() != beforeCredentials {
			t.Fatalf("保留复核 %s 未在派发前拒绝，原因=%s，派发=%d", test.name, op.OutcomeReason, dispatches)
		}
	}
	f.retentionMode.Store(fixtureRetentionAbsent)
}
