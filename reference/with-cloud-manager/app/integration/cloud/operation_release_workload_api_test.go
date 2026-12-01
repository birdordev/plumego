package cloudtest

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/internal/operations"
)

func checkSignedWorkloadAPIRevision(t *testing.T, server *httptest.Server, vendor string, op operations.Operation,
	capacity capacityReleaseFixture, until time.Time, revision string,
) {
	t.Helper()
	capacity.RequireWorkloadAPIRevision = true
	old := strings.Repeat("b", 40)
	verify := func(t *testing.T, fixture capacityReleaseFixture, issue string) {
		t.Helper()
		args, signed := operationReleaseFixture(t, server.URL, vendor, op, fixture.From, until, operationReleaseFixtureOptions{Capacity: &fixture})
		verifyCapacityRelease(t, server, args, signed, issue)
	}
	verify(t, capacity, "")
	t.Run("signed export pressure requires a planned workload", func(t *testing.T) {
		required := capacity
		required.RequireExportPressure = true
		verify(t, required, "asset_workload_mismatch")
	})
	for _, test := range []struct {
		name, issue string
		alter       func(*testing.T, capacityReleaseFixture) capacityReleaseFixture
	}{
		{"wrong approved workload build", "capacity_workload_api_revision_mismatch", func(_ *testing.T, f capacityReleaseFixture) capacityReleaseFixture {
			f.AssetWorkload = bytes.Replace(f.AssetWorkload, []byte(revision), []byte(old), 1)
			return f
		}},
		{"missing asset verification", "asset_report_mismatch", func(t *testing.T, f capacityReleaseFixture) capacityReleaseFixture {
			var report map[string]json.RawMessage
			if err := json.Unmarshal(f.AssetReport, &report); err != nil {
				t.Fatal(err)
			}
			delete(report, "api_revision_evidence")
			var err error
			f.AssetReport, err = json.Marshal(report)
			if err != nil {
				t.Fatal(err)
			}
			return f
		}},
		{"changed admission receipt build", "admission_report_mismatch", func(t *testing.T, f capacityReleaseFixture) capacityReleaseFixture {
			marker := []byte(`"api_revision":"` + revision + `"`)
			first, receipt, ok := bytes.Cut(f.AdmissionReport, marker)
			if !ok || !bytes.Contains(receipt, marker) {
				t.Fatal("admission report omitted the approved revision or accepted receipt revision")
			}
			f.AdmissionReport = bytes.Join([][]byte{first, marker, bytes.Replace(receipt, marker, []byte(`"api_revision":"`+old+`"`), 1)}, nil)
			return f
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			verify(t, test.alter(t, capacity), test.issue)
		})
	}
}
