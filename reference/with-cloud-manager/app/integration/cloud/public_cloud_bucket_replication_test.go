package cloudtest

import (
	"context"
	"database/sql"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
)

const (
	fixtureReplicationAbsent = iota
	fixtureReplicationActive
	fixtureReplicationDenied
	fixtureReplicationUnknownBucket
	fixtureReplicationMalformed
	fixtureReplicationTransitioning
	fixtureReplicationInactive
	fixtureReplicationClosing
)

func (f *bucketFixture) serveBucketReplication(t *testing.T, w http.ResponseWriter) {
	t.Helper()
	code := "NoSuchReplicationConfiguration"
	if f.vendor == provider.TencentCVM {
		code = "ReplicationConfigurationNotFoundError"
	}
	statusCode := http.StatusOK
	var body string
	switch f.replicationMode.Load() {
	case fixtureReplicationAbsent:
		statusCode = http.StatusNotFound
		body = "<Error><Code>" + code + "</Code></Error>"
	case fixtureReplicationActive, fixtureReplicationTransitioning, fixtureReplicationClosing, fixtureReplicationInactive:
		status := "Enabled"
		switch f.replicationMode.Load() {
		case fixtureReplicationInactive:
			status = "Disabled"
		case fixtureReplicationTransitioning:
			status = "starting"
		case fixtureReplicationClosing:
			status = "closing"
		case fixtureReplicationActive:
			if f.vendor == provider.AlibabaECS {
				status = "doing"
			}
		}
		body = fmt.Sprintf("<ReplicationConfiguration><Rule><Status>%s</Status><Destination><Bucket>fixture-private-destination</Bucket></Destination></Rule></ReplicationConfiguration>", status)
	case fixtureReplicationDenied:
		statusCode = http.StatusForbidden
		body = "<Error><Code>AccessDenied</Code></Error>"
	case fixtureReplicationUnknownBucket:
		statusCode = http.StatusNotFound
		body = "<Error><Code>NoSuchBucket</Code></Error>"
	case fixtureReplicationMalformed:
		body = "<ReplicationConfiguration><Rule><Status>Disabled</Status><Status>Enabled</Status></Rule></ReplicationConfiguration>"
	default:
		t.Error("unknown bucket replication fixture mode")
		statusCode = http.StatusBadRequest
	}
	w.WriteHeader(statusCode)
	if _, err := io.WriteString(w, body); err != nil {
		t.Error(err)
	}
}

func checkBucketReplicationGuard(t *testing.T, db *sql.DB, server *httptest.Server, f *bucketFixture, writes *atomic.Int32,
	successful operations.Operation, successEvidence operations.BucketSettingEvidenceReport, apply func(string) operations.Operation,
) {
	t.Helper()
	const protected = operations.BucketVersioningReplicationProtected
	type probe struct {
		key    string
		mode   int32
		reason string
	}
	probes := []probe{
		{"replication-active", fixtureReplicationActive, protected},
		{"replication-denied", fixtureReplicationDenied, "bucket_versioning_preflight_unavailable"},
		{"replication-malformed", fixtureReplicationMalformed, "bucket_versioning_preflight_unavailable"},
		{"replication-replaced-bucket", fixtureReplicationActive, "bucket_versioning_preconditions_unconfirmed"},
	}
	if f.vendor == provider.AlibabaECS {
		probes = append(probes, probe{"replication-starting", fixtureReplicationTransitioning, protected},
			probe{"replication-closing", fixtureReplicationClosing, protected})
	}
	signedMode := fixtureReplicationActive
	if f.vendor == provider.HuaweiECS {
		signedMode = fixtureReplicationInactive
		probes = append(probes, probe{"obs-replication-disabled", fixtureReplicationInactive, protected})
	}
	beforeWrites, beforeCredentials := writes.Load(), f.writeCredentials.Load()
	for _, probe := range probes {
		f.replicationMode.Store(probe.mode)
		if probe.key == "replication-replaced-bucket" {
			f.changeDuringBucketRead(2, func(context.Context) error {
				f.recreated.Store(true)
				return nil
			})
		}
		result := apply(probe.key)
		f.recreated.Store(false)
		final := checkBucketVersioningGuardEvent(t, db, result, probe.reason)
		if writes.Load() != beforeWrites || f.writeCredentials.Load() != beforeCredentials {
			t.Fatalf("复制复核 %s 触发了厂商写入或写凭据申请", probe.key)
		}
		if probe.reason == protected && probe.mode == int32(signedMode) {
			checkBucketVersioningGuardRelease(t, db, server, f.vendor, successful, successEvidence, result, final)
		}
	}
	f.replicationMode.Store(fixtureReplicationAbsent)
}
