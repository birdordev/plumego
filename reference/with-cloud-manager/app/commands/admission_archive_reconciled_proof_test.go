package commands

import (
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/internal/delivery"
	"with-cloud-manager/internal/provider"
)

func TestReviewedReconciliationRequiresOriginalEvidenceAndCompleteCutoff(t *testing.T) {
	from := time.Now().UTC().Add(-time.Minute).Truncate(time.Second)
	cutoff := from.Add(2 * time.Second)
	m := admissionFixtureManifest("https://example.test", from, "lost")
	file, client := admissionReconciliationFixture(t, m)
	workload, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	clientRaw := append(marshalReconciliationFixture(t, client), '\n')
	op := operationAdmissionReceipt{operationAdmissionScope: admissionFixtureScope(), ID: "recovered", Status: "queued", CreatedAt: from}
	op.ResourceKind = provider.Instance
	outcomes := map[string]reviewedOutcome{op.ID: {OperationID: op.ID, Tenant: m.Tenant, Project: m.Project, Status: "failed"}}
	fixture := admissionReconciliation{Version: 1, Tenant: m.Tenant, Project: m.Project, APIBase: m.APIBase,
		StartedAt: cutoff.Add(time.Second), FinishedAt: cutoff.Add(2 * time.Second), ManifestSHA256: releaseSHA256(workload),
		ClientSHA256: releaseSHA256(clientRaw), Findings: []admissionReconciliationRow{
			{Index: 1, Case: "short", Original: "unknown", State: "committed_visible", Operations: []operationAdmissionReceipt{op}},
		}}
	for _, tc := range []struct {
		name string
		edit func(*admissionReconciliation, *admissionReviewReadback)
	}{
		{name: "complete with exact bytes"},
		{name: "rewritten client report", edit: func(_ *admissionReconciliation, row *admissionReviewReadback) {
			row.ClientReport += " "
		}},
		{name: "rewritten workload", edit: func(_ *admissionReconciliation, row *admissionReviewReadback) {
			row.Workload = strings.Replace(row.Workload, `"api_base":`, `"api_base" :`, 1)
		}},
		{name: "missing request", edit: func(r *admissionReconciliation, _ *admissionReviewReadback) { r.Findings = nil }},
		{name: "wrong target", edit: func(r *admissionReconciliation, _ *admissionReviewReadback) {
			r.Findings[0].Operations[0].AssetID = "other-instance"
		}},
		{name: "lookup before incident", edit: func(r *admissionReconciliation, _ *admissionReviewReadback) {
			r.StartedAt = cutoff.Add(-time.Millisecond)
		}},
		{name: "receipt remains absent", edit: func(r *admissionReconciliation, _ *admissionReviewReadback) {
			r.Findings[0].State, r.Findings[0].Operations, r.Unresolved = "not_visible", nil, 1
		}},
		{name: "projects do not match", edit: func(r *admissionReconciliation, _ *admissionReviewReadback) { r.Project = "elsewhere" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var result admissionReconciliation
			if err := json.Unmarshal(marshalReconciliationFixture(t, fixture), &result); err != nil {
				t.Fatal(err)
			}
			item := admissionReviewReadback{Workload: string(workload), ClientReport: string(clientRaw)}
			if tc.edit != nil {
				tc.edit(&result, &item)
			}
			item.Reconciliation = string(append(marshalReconciliationFixture(t, result), '\n'))
			receipts, hashes, err := readReviewedReconciliations([]admissionReviewReadback{item}, cutoff, outcomes)
			if tc.edit != nil {
				if !errors.Is(err, errReviewReconciliation) || receipts != nil || hashes != nil {
					t.Fatalf("incomplete readback accepted: %v %v %v", receipts, hashes, err)
				}
				return
			}
			recovered := receipts[op.ID]
			if err != nil || len(hashes) != 1 || hashes[0] != releaseSHA256([]byte(item.Reconciliation)) ||
				recovered.digest != op.digest() || recovered.readBackAsset == nil || *recovered.readBackAsset != op.AssetID {
				t.Fatalf("readback evidence was not preserved: %v %v %v", receipts, hashes, err)
			}
		})
	}
}

func TestReviewedReconciliationMatchesOriginalBatchOrder(t *testing.T) {
	scope := admissionFixtureScope()
	scope.AssetID, scope.ResourceKind = "", provider.Instance
	request := operationAdmissionRequest{Command: "submit-batch",
		Body: []byte(`{"items":[{"account":"account","region":"region","action":"start","asset_id":"first"},` +
			`{"account":"account","region":"region","action":"start","asset_id":"second"}]}`)}
	first, second := operationAdmissionReceipt{operationAdmissionScope: scope}, operationAdmissionReceipt{operationAdmissionScope: scope}
	first.AssetID, second.AssetID = "first", "second"
	if !recoveryReadbackMatchesInput(request, []operationAdmissionReceipt{first, second}) {
		t.Fatal("original batch order was rejected")
	}
	if recoveryReadbackMatchesInput(request, []operationAdmissionReceipt{second, first}) {
		t.Fatal("reordered batch passed checks with unspecific admission scope")
	}
}

func TestReviewedReconciliationMatchesIndependentArchiveAndAssignedTarget(t *testing.T) {
	start := time.Now().UTC().Truncate(time.Microsecond)
	blank, disk, assigned := "", "", "assigned-instance"
	event := delivery.AdmissionEvent{OperationID: "instance-create", Account: "account", Region: "region", ResourceKind: "instance",
		Action: "create", AcceptedAt: start, AssetID: &blank, VolumeID: &disk}
	archive := delivery.ArchivedAdmission{AdmissionEvent: event, ConfirmedAt: &start}
	receipt := archivedOperationReceipt(event)
	receipt.AssetID = assigned
	review := reviewedClientReceipt{from: start, until: start.Add(time.Second), digest: receipt.digest(), readBackAsset: &assigned}
	if !review.matches(archive) {
		t.Fatal("matching admission with an assigned instance was rejected")
	}
	archive.ConfirmedAt = nil
	if review.matches(archive) {
		t.Fatal("readback alone supplied durable archive confirmation")
	}
	archive.ConfirmedAt = &start
	other := "other-instance"
	archive.AssetID = &other
	if review.matches(archive) {
		t.Fatal("readback overwrote a different archived target")
	}
}
