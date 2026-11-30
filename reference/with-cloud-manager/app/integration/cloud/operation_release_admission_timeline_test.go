package cloudtest

import (
	"encoding/json"
	"math"
	"net/http/httptest"
	"testing"
	"time"

	"with-cloud-manager/internal/operations"
)

func checkSignedCapacityAdmissionTimeline(t *testing.T, server *httptest.Server, vendor string, op operations.Operation,
	capacity capacityReleaseFixture, until time.Time,
) {
	t.Helper()
	for _, test := range []struct {
		name string
		late bool
	}{
		{name: "report finished before reading response"},
		{name: "response received at capacity window end", late: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			var report map[string]json.RawMessage
			var samples []map[string]json.RawMessage
			if err := json.Unmarshal(capacity.AdmissionReport, &report); err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(report["samples"], &samples); err != nil || len(samples) != 1 {
				t.Fatalf("admission fixture must have one response: %v", err)
			}
			if test.late {
				var rttMS float64
				if err := json.Unmarshal(samples[0]["http_round_trip_ms"], &rttMS); err != nil {
					t.Fatal(err)
				}
				sent := capacity.Until.Add(-time.Duration(math.Round(rttMS * float64(time.Millisecond))))
				samples[0]["sent_at"] = admissionTimelineJSON(t, sent)
				samples[0]["queue_wait_ms"] = admissionTimelineJSON(t, float64(sent.Sub(capacity.From))/float64(time.Millisecond))
				report["samples"] = admissionTimelineJSON(t, samples)
				report["finished_at"] = admissionTimelineJSON(t, capacity.Until.Add(time.Second))
			} else {
				report["finished_at"] = samples[0]["sent_at"]
			}
			changed := capacity
			changed.AdmissionReport = admissionTimelineJSON(t, report)
			args, signed := operationReleaseFixture(t, server.URL, vendor, op, capacity.From, until, operationReleaseFixtureOptions{Capacity: &changed})
			verifyCapacityRelease(t, server, args, signed, "admission_report_mismatch")
		})
	}
}

func admissionTimelineJSON(t *testing.T, value any) json.RawMessage {
	t.Helper()
	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return encoded
}
