package cloudtest

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"testing"
	"time"

	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/operations"
)

func checkSignedDispatchScopeBinding(t *testing.T, server *httptest.Server, vendor string, op operations.Operation,
	capacity capacityReleaseFixture, until time.Time, approved, outside []byte,
) {
	t.Helper()
	capacity.RequireInventoryContinuity = true
	capacity.RequireDispatchScopeBinding = true
	dispatchLine := func(t *testing.T, changes map[string]json.RawMessage) []byte {
		t.Helper()
		var event map[string]json.RawMessage
		if err := json.Unmarshal(approved, &event); err != nil {
			t.Fatal(err)
		}
		for field, value := range changes {
			if value == nil {
				delete(event, field)
			} else {
				event[field] = value
			}
		}
		var line bytes.Buffer
		if err := json.NewEncoder(&line).Encode(event); err != nil {
			t.Fatal(err)
		}
		return line.Bytes()
	}
	valid := dispatchLine(t, nil)
	for _, test := range []struct {
		name                 string
		changes              map[string]json.RawMessage
		appendToValid        bool
		unverified, conflict int
		mismatch             bool
	}{
		{name: "current plan binding"},
		{name: "replaced plan", changes: map[string]json.RawMessage{"schedule_id": []byte(`99999`)}, mismatch: true},
		{name: "old credential", changes: map[string]json.RawMessage{"credential_revision": []byte(`99999`)}, mismatch: true},
		{name: "old activation", changes: map[string]json.RawMessage{"schedule_activated_at": []byte(`"2000-01-01T00:00:00Z"`)}, mismatch: true},
		{name: "missing credential", changes: map[string]json.RawMessage{"credential_revision": nil}, appendToValid: true, unverified: 1},
		{name: "mixed plan bindings", changes: map[string]json.RawMessage{"credential_revision": []byte(`99999`)}, appendToValid: true, conflict: 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			if test.appendToValid {
				// 相同计划的两次领取必须能独立归档。
				test.changes["fence"] = []byte(`99999`)
			}
			changed := dispatchLine(t, test.changes)
			if test.appendToValid {
				changed = bytes.Join([][]byte{valid, changed}, nil)
			}
			capacity.DispatchLog = bytes.Join([][]byte{changed, outside}, nil)
			issue := ""
			if test.mismatch || test.unverified != 0 || test.conflict != 0 {
				issue = "inventory_dispatch_binding_unverified"
			}
			args, signed := operationReleaseFixture(t, server.URL, vendor, op, capacity.From, until, operationReleaseFixtureOptions{Capacity: &capacity})
			raw := verifyCapacityRelease(t, server, args, signed, issue)
			var report struct {
				Cohorts []struct {
					Binding struct {
						Expected   string `json:"expected_fingerprint"`
						Observed   string `json:"observed_fingerprint"`
						Unverified int    `json:"unverified_claims"`
						Conflicts  int    `json:"conflicting_scopes"`
						Verified   bool   `json:"verified"`
					} `json:"scope_binding"`
				} `json:"cohorts"`
			}
			if err := json.Unmarshal(raw, &report); err != nil || len(report.Cohorts) != 1 {
				t.Fatalf("invalid dispatch scope binding report: %s %v", raw, err)
			}
			binding := report.Cohorts[0].Binding
			if !inventory.ValidFreshnessScopeBindingFingerprint(binding.Expected) || binding.Verified != (issue == "") ||
				binding.Unverified != test.unverified || binding.Conflicts != test.conflict ||
				(test.mismatch && (!inventory.ValidFreshnessScopeBindingFingerprint(binding.Observed) || binding.Expected == binding.Observed)) {
				t.Fatalf("unexpected dispatch scope binding evidence: %s", raw)
			}
		})
	}
}
