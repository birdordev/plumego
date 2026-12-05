package commands

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"slices"
	"testing"
	"time"

	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/delivery"
	"with-cloud-manager/internal/provider"
)

func TestAcceptanceReleaseCapacityAdmissionArchivePolicy(t *testing.T) {
	raw := []byte(`{
		"from":"2026-12-02T10:00:00Z","until":"2026-12-02T10:00:15Z",
		"asset_workload_sha256":"1111111111111111111111111111111111111111111111111111111111111111",
		"admission_workload_sha256":"2222222222222222222222222222222222222222222222222222222222222222",
		"require_workload_api_revision":true,
		"admission_archive":{"source":"remote-archive","require_standby_verification":true}
	}`)
	var policy releaseCapacityPolicy
	if !models.DecodeUniqueJSONObject(raw, &policy, true) || !policy.valid(policy.From, policy.Until.Add(time.Minute)) {
		t.Fatal("应允许在批准的容量策略中绑定独立受理归档")
	}
	ref := releaseArtifact{Path: "archive.json"}
	files := releaseCapacityArchive{AssetWorkload: releaseArtifact{Path: "a.json"}, AssetReport: releaseArtifact{Path: "a-report.json"},
		AdmissionWorkload: releaseArtifact{Path: "b.json"}, AdmissionReport: releaseArtifact{Path: "b-report.json"}, AdmissionArchive: &ref}
	if !files.matches(&policy, true) || files.matches(&policy, false) {
		t.Fatal("只允许待签选择省略归档摘要")
	}
	files.AdmissionArchive = nil
	if files.matches(&policy, true) {
		t.Fatal("批准策略要求的归档引用不得省略")
	}
	policy.RequireWorkloadAPIRevision = false
	if policy.valid(policy.From, policy.Until.Add(time.Minute)) {
		t.Fatal("回执归档验收须绑定批准的 API 版本")
	}
}

func TestAcceptanceReleaseCapacityBindsIndependentAdmissionReceipts(t *testing.T) {
	for _, test := range []struct {
		name, issue, finding string
		edit                 func(*capacityArchiveTestFixture)
	}{
		{name: "all batch members match"},
		{name: "batch member missing", issue: "capacity_admission_archive_failed", finding: "archive_missing",
			edit: func(f *capacityArchiveTestFixture) { f.export.Receipts = f.export.Receipts[:1] }},
		{name: "client digest replaced", issue: "capacity_admission_archive_failed", finding: "archive_client_receipt_mismatch",
			edit: func(f *capacityArchiveTestFixture) {
				f.report.Samples[0].ReceiptSHA256[1] = releaseSHA256([]byte("different"))
			}},
		{name: "client digests omitted", issue: "capacity_admission_archive_failed", finding: "archive_client_receipt_unverified",
			edit: func(f *capacityArchiveTestFixture) { f.report.Samples[0].ReceiptSHA256 = nil }},
		{name: "old archive schema lacks targets", issue: "capacity_admission_archive_failed", finding: "archive_client_receipt_unverified",
			edit: func(f *capacityArchiveTestFixture) {
				r := &f.export.Receipts[1]
				r.SchemaVersion, r.AssetID, r.VolumeID = 1, nil, nil
			}},
		{name: "standby proof missing", issue: "capacity_admission_archive_failed", finding: "archive_standby_unverified",
			edit: func(f *capacityArchiveTestFixture) { f.export.Receipts[1].StandbyVerifiedAt = nil }},
		{name: "standby proof optional", edit: func(f *capacityArchiveTestFixture) {
			f.policy.Capacity.AdmissionArchive.RequireStandbyVerification = false
			f.export.Receipts[1].StandbyVerifiedAt = nil
		}},
		{name: "standby proof arrived after cutoff", issue: "capacity_admission_archive_failed", finding: "archive_standby_after_cutoff",
			edit: func(f *capacityArchiveTestFixture) {
				f.export.Receipts[1].StandbyVerifiedAt = new(f.policy.Until.Add(time.Second))
			}},
		{name: "source substitution", issue: "capacity_admission_archive_unverified",
			edit: func(f *capacityArchiveTestFixture) { f.export.Source = "other-archive" }},
		{name: "range truncated before load ends", issue: "capacity_admission_archive_unverified",
			edit: func(f *capacityArchiveTestFixture) { f.export.Through = f.report.Until.Add(-time.Microsecond) }},
		{name: "digest agrees but planned scope differs", issue: "capacity_admission_archive_failed", finding: "capacity_admission_archive_scope_mismatch",
			edit: func(f *capacityArchiveTestFixture) { f.manifest.Requests[0].Expected[1].AssetID = "wrong-instance" }},
		{name: "digest agrees but database admission follows client response", issue: "capacity_admission_archive_failed",
			finding: "capacity_admission_archive_timestamp_mismatch", edit: func(f *capacityArchiveTestFixture) {
				r := &f.export.Receipts[1]
				r.AcceptedAt = f.report.Samples[0].observedAt().Add(time.Microsecond)
				r.OccurredAt = r.AcceptedAt
				f.report.Samples[0].ReceiptSHA256[1] = archivedOperationReceipt(r.AdmissionEvent).digest()
			}},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := newCapacityArchiveTestFixture()
			if test.edit != nil {
				test.edit(&f)
			}
			data, err := json.Marshal(f.export)
			if err != nil {
				t.Fatal(err)
			}
			dir := t.TempDir()
			writeReleaseFixture(t, dir, "archive.json", data)
			root, err := os.OpenRoot(dir)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := root.Close(); err != nil {
					t.Error(err)
				}
			})
			files := releaseCapacityArchive{AdmissionArchive: &releaseArtifact{Path: "archive.json", SHA256: releaseSHA256(data)}}
			result, issue := verifyCapacityAdmissionArchive(releaseArchive{root: root}, f.policy, files, f.manifest, f.report)
			if issue != test.issue || (result != nil && result.Passed) != (test.issue == "") {
				t.Fatalf("归档核验结果不符: %s %+v", issue, result)
			}
			if test.finding != "" && (result == nil || !slices.ContainsFunc(result.Findings, func(entry admissionAuditEntry) bool { return entry.State == test.finding })) {
				t.Fatalf("缺少归档诊断 %s: %+v", test.finding, result)
			}
			if test.issue == "" && result.Counts.ClientReceiptsMatched != 2 {
				t.Fatalf("应核对完整批次的两笔回执: %+v", result)
			}
		})
	}
}

type capacityArchiveTestFixture struct {
	policy   operationReleasePolicy
	manifest operationAdmissionManifest
	report   operationAdmissionReport
	export   delivery.AdmissionExport
}

func newCapacityArchiveTestFixture() capacityArchiveTestFixture {
	from := time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)
	until := from.Add(time.Second)
	const source = "remote-archive"
	f := capacityArchiveTestFixture{
		policy: operationReleasePolicy{Until: until.Add(time.Second), Capacity: &releaseCapacityPolicy{
			AdmissionArchive: &releaseCapacityAdmissionArchivePolicy{Source: source, RequireStandbyVerification: true},
		}},
		manifest: operationAdmissionManifest{Requests: []operationAdmissionRequest{{Case: "start", Command: "submit-batch"}}},
		report:   operationAdmissionReport{Tenant: "tenant", Project: "project", From: from, Until: until, FinishedAt: until.Add(25 * time.Millisecond)},
		export:   delivery.AdmissionExport{Version: 1, Source: source, From: from, Through: until},
	}
	sample := operationAdmissionSample{Index: 1, Case: "start", State: "accepted", BatchID: "one-batch",
		HTTPStatus: http.StatusAccepted, SentAt: new(from.Add(10 * time.Millisecond)), RTTMS: 200}
	for i := 1; i <= 2; i++ {
		asset, id := fmt.Sprintf("instance-%d", i), fmt.Sprintf("operation-%d", i)
		accepted := from.Add(35 * time.Millisecond)
		receipt := delivery.ArchivedAdmission{
			AdmissionEvent: delivery.AdmissionEvent{DeliveryID: fmt.Sprintf("00000000-0000-4000-8000-%012d", i), Sequence: fmt.Sprint(i),
				SchemaVersion: 2, Type: delivery.AdmissionTopic, OccurredAt: accepted, AcceptedAt: accepted, Tenant: "tenant", Project: "project",
				OperationID: id, AdmissionID: "cmp-op-admission-v1:" + id, Account: "cloud-account", Region: "ap-guangzhou",
				ResourceKind: string(provider.Instance), Action: "start", Status: "queued", AssetID: &asset, VolumeID: new("")},
			BodySHA256: releaseSHA256([]byte(id)), ReceivedAt: from.Add(300 * time.Millisecond),
			ConfirmedAt: new(from.Add(310 * time.Millisecond)), StandbyVerifiedAt: new(from.Add(320 * time.Millisecond)),
		}
		f.export.Receipts = append(f.export.Receipts, receipt)
		client := archivedOperationReceipt(receipt.AdmissionEvent)
		sample.OperationIDs = append(sample.OperationIDs, id)
		sample.ReceiptSHA256 = append(sample.ReceiptSHA256, client.digest())
		f.manifest.Requests[0].Expected = append(f.manifest.Requests[0].Expected, client.operationAdmissionScope)
	}
	f.report.Samples = []operationAdmissionSample{sample}
	return f
}
