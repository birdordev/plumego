package cloud

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"

	plumelog "github.com/birdordev/plumego/log"

	"with-cloud-manager/internal/controller"
)

func TestInventoryDispatchLogger(t *testing.T) {
	var output bytes.Buffer
	due := time.Date(2026, 10, 5, 10, 0, 0, 0, time.UTC)
	claimed := due.Add(18250 * time.Millisecond)
	inventoryDispatchLogger(newControllerLogger(&output, ""))(controller.DispatchObservation{
		Tenant: "tenant-a", Account: "shared", Provider: "tencent-cvm", Region: "ap-test", Kind: "instance",
		ScheduleID: 42, Fence: 3, DueAt: due, ClaimedAt: claimed,
		CredentialRevision: 7, ScheduleActivatedAt: due.Add(-time.Minute),
	})
	var record map[string]json.RawMessage
	if err := json.Unmarshal(output.Bytes(), &record); err != nil || bytes.Count(output.Bytes(), []byte{'\n'}) != 1 {
		t.Fatal("expected one complete NDJSON record")
	}
	expected := map[string]string{
		"level": `"INFO"`, "msg": `"inventory_dispatch_claimed"`, "schema_version": "1",
		"tenant": `"tenant-a"`, "account": `"shared"`, "provider": `"tencent-cvm"`, "region": `"ap-test"`, "kind": `"instance"`,
		"schedule_id": "42", "fence": "3", "due_at": `"2026-10-05T10:00:00Z"`,
		"claimed_at": `"2026-10-05T10:00:18.25Z"`, "due_wait_ms": "18250",
		"credential_revision": "7", "schedule_activated_at": `"2026-10-05T09:59:00Z"`,
	}
	var loggedAt time.Time
	if len(record) != len(expected)+1 || json.Unmarshal(record["time"], &loggedAt) != nil || loggedAt.IsZero() {
		t.Fatal("expected only approved log fields and the logger timestamp")
	}
	for key, want := range expected {
		if got := string(record[key]); got != want {
			t.Errorf("field %s = %s, want %s", key, got, want)
		}
	}
}

func TestWorkloadWatchRoundLoggerDistinguishesUnconfirmedCommit(t *testing.T) {
	var output bytes.Buffer
	logger := plumelog.NewLogger(plumelog.LoggerConfig{Format: plumelog.LoggerFormatJSON, Output: &output})
	observe := workloadWatchRoundLogger(logger)
	finished := time.Date(2026, 10, 5, 10, 0, 0, 0, time.UTC)
	event := controller.WorkloadWatchRoundObservation{Tenant: "tenant-a", Account: "shared", Provider: "tencent-cvm",
		ScheduleID: 42, Fence: 3, FinishedAt: finished}
	observe(event)
	event.CommittedBy = finished.Add(time.Millisecond)
	observe(event)

	decoder := json.NewDecoder(&output)
	var warning, confirmed struct {
		Message     string     `json:"msg"`
		CommittedBy *time.Time `json:"committed_by"`
	}
	if err := decoder.Decode(&warning); err != nil || warning.Message != controller.WorkloadWatchRoundUnconfirmedEvent ||
		warning.CommittedBy != nil {
		t.Fatalf("unconfirmed round emitted invalid evidence: %+v %v", warning, err)
	}
	if err := decoder.Decode(&confirmed); err != nil || confirmed.Message != controller.WorkloadWatchRoundEvent ||
		confirmed.CommittedBy == nil || !confirmed.CommittedBy.Equal(event.CommittedBy) {
		t.Fatalf("confirmed round did not emit its commit bound: %+v %v", confirmed, err)
	}
}

func TestControllerLoggerUsesOneBuildForClaimsAndWatchRounds(t *testing.T) {
	commit := strings.Repeat("a", 40)
	for _, revision := range []string{commit, "", "dirty"} {
		var output bytes.Buffer
		logger := newControllerLogger(&output, revision)
		at := time.Date(2026, 10, 5, 10, 0, 0, 0, time.UTC)
		inventoryDispatchLogger(logger)(controller.DispatchObservation{Kind: "instance", DueAt: at, ClaimedAt: at})
		inventoryDispatchLogger(logger)(controller.DispatchObservation{Kind: controller.WorkloadWatchScheduleKind, DueAt: at, ClaimedAt: at})
		round := workloadWatchRoundLogger(logger)
		round(controller.WorkloadWatchRoundObservation{FinishedAt: at, CommittedBy: at})
		round(controller.WorkloadWatchRoundObservation{FinishedAt: at, CommittedBy: at, Outcome: "failure"})
		round(controller.WorkloadWatchRoundObservation{FinishedAt: at})
		decoder := json.NewDecoder(&output)
		for _, event := range []string{controller.InventoryDispatchEvent, controller.WorkloadWatchDispatchEvent, controller.WorkloadWatchRoundEvent,
			controller.WorkloadWatchRoundFailedEvent, controller.WorkloadWatchRoundUnconfirmedEvent} {
			var record struct {
				Message  string  `json:"msg"`
				Revision *string `json:"controller_revision"`
			}
			if err := decoder.Decode(&record); err != nil || record.Message != event {
				t.Fatalf("did not capture %s: %v", event, err)
			}
			if revision == commit {
				if record.Revision == nil || *record.Revision != commit {
					t.Fatalf("%s did not record candidate revision", event)
				}
			} else if record.Revision != nil {
				t.Fatalf("%s reported an unverified revision", event)
			}
		}
	}
}
