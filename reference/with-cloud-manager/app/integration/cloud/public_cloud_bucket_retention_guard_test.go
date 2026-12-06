package cloudtest

import (
	"context"
	"database/sql"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"with-cloud-manager/internal/identity"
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
		scope := identity.Scope{Tenant: "tenant", Project: "project"}
		page, err := operations.NewStore(db).Events(t.Context(), bucketVersionActor, scope, op.ID, operations.EventCursor{}, 10)
		if err != nil {
			t.Fatal(err)
		}
		if op.OutcomeReason != test.reason || op.ProviderRequestID != "" || page.HasMore || len(page.Events) != 3 ||
			page.Events[0].Status != "awaiting_approval" || page.Events[1].Status != "queued" || page.Events[2].Status != "failed" ||
			writes.Load() != beforeWrites || f.writeCredentials.Load() != beforeCredentials {
			t.Fatalf("保留复核 %s 未在派发前拒绝，原因=%s，事件=%+v", test.name, op.OutcomeReason, page.Events)
		}
		final := page.Events[2]
		if test.reason == protected {
			want := operations.OperationEventPreflightEvidence{OutcomeReason: protected, WorkerRevision: bucketMutationFixtureRevision}
			if final.PreflightEvidence == nil || *final.PreflightEvidence != want || final.CursorFingerprint != final.CursorFingerprintFor(op.ID) {
				t.Fatalf("合规保留终态缺少构建证据：%+v", final)
			}
		} else if final.PreflightEvidence != nil {
			t.Fatalf("未核验的保留状态生成了签名证据：%+v", final)
		}
		if test.name == "object-lock-default" {
			checkBucketRetentionRelease(t, db, server, f.vendor, successful, successEvidence, op, final)
		}
	}
	f.retentionMode.Store(fixtureRetentionAbsent)
}
