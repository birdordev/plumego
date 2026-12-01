package cloudtest

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"net/http/httptest"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"with-cloud-manager/internal/operations"
)

func checkSignedCapacityTargetBinding(t *testing.T, server *httptest.Server, vendor string, op operations.Operation,
	capacity capacityReleaseFixture, until time.Time, omitTargetEvidence *atomic.Bool,
) {
	t.Helper()
	verify := func(fixture capacityReleaseFixture, issue string) {
		t.Helper()
		args, signed := operationReleaseFixture(t, server.URL, vendor, op, fixture.From, until, operationReleaseFixtureOptions{Capacity: &fixture})
		verifyCapacityRelease(t, server, args, signed, issue)
	}
	capacity.RequireOperationTargetBinding = true
	verify(capacity, "")
	omitTargetEvidence.Store(true)
	verify(capacity, "capacity_operation_target_unverified")
	omitTargetEvidence.Store(false)

	changed := capacity
	asset := []byte(strconv.Quote(op.AssetID))
	if bytes.Count(capacity.AdmissionWorkload, asset) != 2 {
		t.Fatal("expected the admitted asset in both the request and expected operation")
	}
	changed.AdmissionWorkload = bytes.ReplaceAll(capacity.AdmissionWorkload, asset, []byte(`"different-approved-asset"`))
	changed.AdmissionReport = reportForChangedAdmissionWorkload(t, capacity, changed.AdmissionWorkload)
	verify(changed, "capacity_operation_target_mismatch")

	marker := []byte(`"expected_operations":`)
	request, expected, ok := bytes.Cut(capacity.AdmissionWorkload, marker)
	if !ok || bytes.Count(expected, asset) != 1 {
		t.Fatal("expected an explicit receipt target in the fixture")
	}
	missing := capacity
	missing.AdmissionWorkload = bytes.Join([][]byte{request, marker, bytes.Replace(expected, asset, []byte(`""`), 1)}, nil)
	missing.AdmissionReport = reportForChangedAdmissionWorkload(t, capacity, missing.AdmissionWorkload)
	verify(missing, "admission_workload_mismatch")
}

func reportForChangedAdmissionWorkload(t *testing.T, original capacityReleaseFixture, workload []byte) []byte {
	t.Helper()
	previous := []byte(fmt.Sprintf("%x", sha256.Sum256(bytes.TrimSpace(original.AdmissionWorkload))))
	if bytes.Count(original.AdmissionReport, previous) != 1 {
		t.Fatal("admission report does not bind the fixture workload")
	}
	next := []byte(fmt.Sprintf("%x", sha256.Sum256(bytes.TrimSpace(workload))))
	return bytes.Replace(original.AdmissionReport, previous, next, 1)
}

func checkSignedCapacityResourceBinding(t *testing.T, server *httptest.Server, vendor string, op operations.Operation,
	capacity capacityReleaseFixture, until time.Time, omitResourceEvidence *atomic.Bool,
) {
	t.Helper()
	capacity.RequireOperationResourceBinding = true
	verify := func(fixture capacityReleaseFixture, issue string) {
		t.Helper()
		args, signed := operationReleaseFixture(t, server.URL, vendor, op, fixture.From, until, operationReleaseFixtureOptions{Capacity: &fixture})
		verifyCapacityRelease(t, server, args, signed, issue)
	}
	verify(capacity, "")
	omitResourceEvidence.Store(true)
	verify(capacity, "capacity_operation_resource_unverified")
	omitResourceEvidence.Store(false)
	disk := []byte(strconv.Quote(op.VolumeID))
	request, expected, ok := bytes.Cut(capacity.AdmissionWorkload, []byte(`"expected_operations":`))
	if !ok || bytes.Count(request, disk) != 1 || bytes.Count(expected, disk) != 1 {
		t.Fatal("fixture must bind the same disk in the request and expected operation")
	}
	changed := capacity
	changed.AdmissionWorkload = bytes.ReplaceAll(capacity.AdmissionWorkload, disk, []byte(`"different-approved-disk"`))
	changed.AdmissionReport = reportForChangedAdmissionWorkload(t, capacity, changed.AdmissionWorkload)
	verify(changed, "capacity_operation_resource_mismatch")
	for _, replacement := range []string{`""`, `"different-approved-disk"`} {
		changed.AdmissionWorkload = bytes.Join([][]byte{request, []byte(`"expected_operations":`), bytes.Replace(expected, disk, []byte(replacement), 1)}, nil)
		changed.AdmissionReport = reportForChangedAdmissionWorkload(t, capacity, changed.AdmissionWorkload)
		verify(changed, "admission_workload_mismatch")
	}
}
