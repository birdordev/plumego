package cloudtest

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/app/commands"
	"with-cloud-manager/app/handlers/admissionarchive"
	"with-cloud-manager/internal/dbtest"
	"with-cloud-manager/internal/delivery"
)

const signedCapacityAdmissionSource = "capacity-admission-fixture"

type signedCapacityReceiptArchive struct {
	store    delivery.AdmissionArchive
	receiver pitrEventReceiver
}

func startSignedCapacityReceiptArchive(t *testing.T, source *sql.DB) *signedCapacityReceiptArchive {
	t.Helper()
	return startSignedCapacityReceiptArchiveWithDB(t, source, dbtest.Open(t))
}

func startSignedCapacityReceiptArchiveWithDB(t *testing.T, source, db *sql.DB) *signedCapacityReceiptArchive {
	t.Helper()
	store := delivery.NewAdmissionArchive(db)
	if err := store.Migrate(t.Context()); err != nil {
		t.Fatal(err)
	}
	binding := delivery.ArchiveBinding{Source: signedCapacityAdmissionSource, Sink: "pitr-fixture", Tenant: "tenant", Project: "project",
		Secret: "fixture-capacity-admission-signing-key"}
	handler, err := admissionarchive.New(store, []delivery.ArchiveBinding{binding})
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewTLSServer(handler)
	t.Cleanup(server.Close)
	destination, err := delivery.NewDestination(delivery.Config{ID: binding.Sink, Tenant: binding.Tenant, Project: binding.Project,
		Endpoint: server.URL + "/events", Secret: binding.Secret, IncludeAdmissions: true, AdmissionSchemaVersion: 2})
	if err != nil {
		t.Fatal(err)
	}
	if err := delivery.NewStore(source).Register(t.Context(), destination); err != nil {
		t.Fatal(err)
	}
	return &signedCapacityReceiptArchive{store: store, receiver: pitrEventReceiver{db: db, server: server, destination: destination}}
}

func (a signedCapacityReceiptArchive) export(t *testing.T, source *sql.DB, from, until time.Time, want int) []byte {
	t.Helper()
	a.receiver.publish(t, source)
	exported, err := a.store.Export(t.Context(), signedCapacityAdmissionSource, from, until)
	if err != nil || len(exported.Receipts) != want {
		t.Fatalf("应从独立归档读到 %d 条发件箱回执，实际 %d: %v", want, len(exported.Receipts), err)
	}
	for _, receipt := range exported.Receipts {
		if receipt.SchemaVersion != 2 || receipt.ConfirmedAt == nil {
			t.Fatalf("受理归档缺少目标或持久确认: %s", receipt.OperationID)
		}
	}
	return marshalReclaimReleaseJSON(t, exported)
}

func assertSignedCapacityReceiptSubstitutionRejected(t *testing.T, server *httptest.Server, capacity capacityReleaseFixture,
	ops []releaseOperationFixture, until time.Time,
) {
	t.Helper()
	var report map[string]json.RawMessage
	var samples []map[string]json.RawMessage
	var digests []string
	if err := json.Unmarshal(capacity.AdmissionReport, &report); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(report["samples"], &samples); err != nil || len(samples) != 1 {
		t.Fatalf("受理报告应记录恰好一次批量请求: %v", err)
	}
	if err := json.Unmarshal(samples[0]["receipt_sha256"], &digests); err != nil || len(digests) != len(ops) {
		t.Fatalf("每个批次成员都应有客户端回执摘要: %v", err)
	}
	digests[len(digests)-1] = strings.Repeat("0", 64)
	samples[0]["receipt_sha256"] = marshalReclaimReleaseJSON(t, digests)
	report["samples"] = marshalReclaimReleaseJSON(t, samples)
	capacity.AdmissionReport = marshalReclaimReleaseJSON(t, report)
	args, evidence := operationReleaseFixture(t, server.URL, ops[0].Provider, ops[0].Operation, capacity.From, until,
		operationReleaseFixtureOptions{Capacity: &capacity, AdditionalOperations: ops[1:]})
	selection, _ := signedOverlapCapacitySelection(t, evidence)
	prepare := append([]string{"prepare-release-evidence"}, args[1:7]...)
	var draft bytes.Buffer
	err := commands.RunOperationsClient(t.Context(), prepare, server.URL, pitrServiceToken, bytes.NewReader(selection), &draft, server.Client().Transport)
	if err == nil || draft.Len() != 0 || !strings.Contains(err.Error(), "capacity_admission_archive_failed") {
		t.Fatalf("批次中替换一项客户端回执后，待签命令应拒绝: %v", err)
	}
	assertSignedCapacityAdmissionArchiveReport(t, server, args, evidence, len(ops)-1, ops[len(ops)-1].Operation.ID)
}

func assertSignedCapacityAdmissionArchiveReport(t *testing.T, server *httptest.Server, args []string, evidence []byte,
	matched int, rejectedOperation string,
) {
	t.Helper()
	var output bytes.Buffer
	err := commands.RunOperationsClient(t.Context(), args, server.URL, pitrServiceToken, bytes.NewReader(evidence), &output, server.Client().Transport)
	var report struct {
		Passed   bool `json:"passed"`
		Capacity struct {
			Issues           []string `json:"issues"`
			AdmissionArchive *struct {
				Passed bool `json:"passed"`
				Counts struct {
					Matched int `json:"client_receipts_matched"`
				} `json:"counts"`
				Findings []struct {
					Index     int    `json:"index"`
					Operation string `json:"operation_id"`
					State     string `json:"state"`
				} `json:"findings"`
			} `json:"admission_archive"`
		} `json:"capacity"`
	}
	wantPass := rejectedOperation == ""
	if decodeErr := json.Unmarshal(output.Bytes(), &report); decodeErr != nil || report.Passed != wantPass || (err == nil) != wantPass ||
		report.Capacity.AdmissionArchive == nil || report.Capacity.AdmissionArchive.Passed != wantPass || report.Capacity.AdmissionArchive.Counts.Matched != matched {
		t.Fatalf("未得到预期的独立受理归档核验结果: %s (%v)", &output, err)
	}
	if !wantPass {
		findings := report.Capacity.AdmissionArchive.Findings
		if strings.Join(report.Capacity.Issues, ",") != "capacity_admission_archive_failed" || len(findings) != 1 ||
			findings[0].Index != 1 || findings[0].Operation != rejectedOperation || findings[0].State != "archive_client_receipt_mismatch" {
			t.Fatalf("未定位到被替换的批次回执: %+v", findings)
		}
	}
}
