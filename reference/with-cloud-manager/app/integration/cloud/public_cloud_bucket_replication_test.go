package cloudtest

import (
	"fmt"
	"io"
	"net/http"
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
	case fixtureReplicationActive, fixtureReplicationTransitioning:
		status := "Enabled"
		if f.vendor == provider.AlibabaECS {
			status = "doing"
			if f.replicationMode.Load() == fixtureReplicationTransitioning {
				status = "starting"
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

func checkBucketReplicationGuard(t *testing.T, f *bucketFixture, writes *atomic.Int32, apply func(string) operations.Operation) {
	t.Helper()
	type probe struct {
		key    string
		mode   int32
		reason string
	}
	probes := []probe{
		{"replication-active", fixtureReplicationActive, "bucket_versioning_preconditions_unconfirmed"},
		{"replication-denied", fixtureReplicationDenied, "bucket_versioning_preflight_unavailable"},
		{"replication-malformed", fixtureReplicationMalformed, "bucket_versioning_preflight_unavailable"},
	}
	if f.vendor == provider.AlibabaECS {
		probes = append(probes, probe{"replication-starting", fixtureReplicationTransitioning, "bucket_versioning_preconditions_unconfirmed"})
	}
	for _, probe := range probes {
		f.replicationMode.Store(probe.mode)
		result := apply(probe.key)
		if result.OutcomeReason != probe.reason || writes.Load() != 1 {
			t.Fatalf("replication guard %s: reason=%s writes=%d", probe.key, result.OutcomeReason, writes.Load())
		}
	}
	f.replicationMode.Store(fixtureReplicationAbsent)
}
