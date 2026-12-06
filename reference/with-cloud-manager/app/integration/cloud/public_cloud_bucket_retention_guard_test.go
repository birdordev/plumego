package cloudtest

import (
	"context"
	"database/sql"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
)

func checkBucketRetentionVersioningGuard(t *testing.T, db *sql.DB, server *httptest.Server, f *bucketFixture, writes *atomic.Int32,
	successful operations.Operation, successEvidence operations.BucketSettingEvidenceReport,
	apply func(string) operations.Operation,
) {
	t.Helper()
	const protected = operations.BucketVersioningRetentionProtected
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
		{"same-name-replacement-during-read", fixtureRetentionDefault, "bucket_versioning_preconditions_unconfirmed"},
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
		if test.name == "same-name-replacement-during-read" {
			f.changeDuringBucketRead(2, func(context.Context) error {
				f.recreated.Store(true)
				return nil
			})
		}
		op := apply(test.name)
		f.recreated.Store(false)
		final := checkBucketVersioningGuardEvent(t, db, op, test.reason)
		if writes.Load() != beforeWrites || f.writeCredentials.Load() != beforeCredentials {
			t.Fatalf("保留复核 %s 触发了厂商写入或写凭据申请", test.name)
		}
		if test.name == "object-lock-default" {
			checkBucketVersioningGuardRelease(t, db, server, f.vendor, successful, successEvidence, op, final)
		}
	}
	f.retentionMode.Store(fixtureRetentionAbsent)
}
