package commands

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/internal/dbtest"
	"with-cloud-manager/internal/delivery"
)

func TestAcceptanceAdmissionArchiveAudit(t *testing.T) {
	ctx, db := t.Context(), dbtest.Open(t)
	if err := delivery.MigrateAdmissionArchive(ctx, db); err != nil {
		t.Fatal(err)
	}
	archive := delivery.NewAdmissionArchive(db)
	from := time.Date(2026, 11, 29, 4, 10, 0, 0, time.UTC)
	cutoff, until := from.Add(5*time.Second), from.Add(10*time.Second)
	binding := delivery.ArchiveBinding{Source: "source", Sink: "sink", Tenant: "tenant", Project: "project", Secret: strings.Repeat("x", 32)}
	save := func(id, project string, n int, confirmed time.Time) {
		t.Helper()
		scope := binding
		scope.Project = project
		event := delivery.AdmissionEvent{DeliveryID: fmt.Sprintf("00000000-0000-4000-8000-%012x", n), Sequence: fmt.Sprint(n),
			Type: delivery.AdmissionTopic, SchemaVersion: 1, OccurredAt: from, AcceptedAt: from,
			Tenant: scope.Tenant, Project: scope.Project, OperationID: id, AdmissionID: "cmp-op-admission-v1:" + id,
			Account: "sample", Region: "region", ResourceKind: "instance", Action: "start", Status: "queued"}
		raw, err := json.Marshal(event)
		if err != nil {
			t.Fatal(err)
		}
		if err := archive.Record(ctx, scope, event, raw); err != nil {
			t.Fatal(err)
		}
		if _, err := db.ExecContext(ctx, "UPDATE cmp_archived_admissions SET received_at=$2 WHERE operation_id=$1", id, cutoff.Add(-time.Second)); err != nil {
			t.Fatal(err)
		}
		if _, err := db.ExecContext(ctx, "UPDATE cmp_archived_admission_confirmations SET confirmed_at=$2 WHERE operation_id=$1", id, confirmed); err != nil {
			t.Fatal(err)
		}
	}
	save("ontime", binding.Project, 1, cutoff)
	save("late", binding.Project, 2, cutoff.Add(time.Microsecond))
	save("other-scope", "foreign-private-project", 3, cutoff.Add(-time.Second))
	save("unconfirmed", binding.Project, 5, cutoff)
	if _, err := db.ExecContext(ctx, "UPDATE cmp_archived_admission_confirmations SET confirmed_at=NULL WHERE operation_id='unconfirmed'"); err != nil {
		t.Fatal(err)
	}
	early, near := from.Add(time.Second), cutoff.Add(-time.Millisecond)
	report := operationAdmissionReport{Version: 1, APIBase: "https://cloud.example.test", Tenant: binding.Tenant, Project: binding.Project,
		ManifestSHA256: strings.Repeat("a", 64), From: from, Until: until, FinishedAt: until.Add(time.Second),
		Samples: []operationAdmissionSample{
			{Index: 1, Case: "batch", State: "accepted", SentAt: &early, RTTMS: 2, HTTPStatus: http.StatusAccepted,
				BatchID: "batch-1", OperationIDs: []string{"ontime", "late", "missing", "other-scope", "unconfirmed"}},
			{Index: 2, Case: "power", State: "accepted", SentAt: &near, RTTMS: 2, HTTPStatus: http.StatusAccepted, OperationIDs: []string{"after"}},
			{Index: 3, Case: "power", State: "unknown", SentAt: &early, RTTMS: 2, HTTPStatus: http.StatusBadGateway},
			{Index: 4, Case: "power", State: "invalid_receipt", SentAt: &early, RTTMS: 2, HTTPStatus: http.StatusAccepted},
			{Index: 5, Case: "power", State: "duplicate_receipt", SentAt: &early, RTTMS: 2, HTTPStatus: http.StatusAccepted, OperationIDs: []string{"ontime"}},
			{Index: 6, Case: "power", State: "rejected", SentAt: &early, RTTMS: 2, HTTPStatus: http.StatusTooManyRequests},
			{Index: 7, Case: "power", State: "dropped"},
		}}
	run := func(r operationAdmissionReport) (admissionArchiveAudit, string, error) {
		t.Helper()
		raw, err := json.Marshal(r)
		if err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		err = RunAdmissionArchiveAudit(ctx, archive, binding.Source, cutoff, bytes.NewReader(raw), &out)
		var result admissionArchiveAudit
		if out.Len() != 0 {
			if err := json.Unmarshal(out.Bytes(), &result); err != nil {
				t.Fatal(err)
			}
			if result.ReportSHA256 != releaseSHA256(raw) || result.WorkloadSHA256 != r.ManifestSHA256 {
				t.Fatal("audit lost the independent client artifact identity")
			}
		}
		return result, out.String(), err
	}
	result, raw, err := run(report)
	want := admissionAuditCounts{ConfirmedBefore: 5, ArchivedBefore: 1, ArchivedLate: 1, Missing: 1, Conflicts: 1, Unconfirmed: 1,
		ConfirmedAfter: 1, Uncertain: 3, Rejected: 1, NotAttempted: 1}
	if !errors.Is(err, ErrAdmissionAuditIncomplete) || result.Passed || result.Counts != want || len(result.Findings) != 7 ||
		strings.Contains(raw, "foreign-private-project") {
		t.Fatalf("coverage mismatch: %s %v", raw, err)
	}
	if result.Findings[3].State != "archived_after_cutoff" || result.Findings[3].ReceivedAt == nil || result.Findings[3].ConfirmedAt == nil ||
		!result.Findings[3].ReceivedAt.Before(cutoff) || !result.Findings[3].ConfirmedAt.After(cutoff) ||
		result.Findings[4].State != "archive_missing" || result.Findings[5].State != "archive_conflict" ||
		result.Findings[5].ReceivedAt != nil || result.Findings[5].ConfirmedAt != nil ||
		result.Findings[6].State != "archive_unconfirmed" || result.Findings[6].ConfirmedAt != nil {
		t.Fatalf("unexpected finding evidence: %+v", result.Findings)
	}
	save("missing", binding.Project, 4, cutoff.Add(time.Second))
	result, _, err = run(report)
	if !errors.Is(err, ErrAdmissionAuditIncomplete) || result.Counts.Missing != 0 || result.Counts.ArchivedLate != 2 {
		t.Fatalf("a replay erased the historical coverage gap: %+v %v", result, err)
	}

	report.Samples = []operationAdmissionSample{report.Samples[0]}
	report.Samples[0].OperationIDs = []string{"ontime"}
	result, _, err = run(report)
	if err != nil || !result.Passed || result.Counts.ArchivedBefore != 1 {
		t.Fatalf("fully covered client receipt did not pass: %+v %v", result, err)
	}
	report.Interrupted = true
	result, _, err = run(report)
	if !errors.Is(err, ErrAdmissionAuditIncomplete) || result.Passed {
		t.Fatalf("interrupted evidence passed: %+v %v", result, err)
	}
	report.Samples[0].SentAt = nil
	if _, raw, err := run(report); !errors.Is(err, errInvalidAdmissionAudit) || raw != "" {
		t.Fatalf("invalid evidence produced a report: %s %v", raw, err)
	}
}
