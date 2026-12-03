package commands

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"with-cloud-manager/app/models"
)

func TestOperationAdmissionReconciliationReportsOrderedEvidence(t *testing.T) {
	from := time.Now().UTC().Add(-time.Minute).Truncate(time.Second)
	const root = "/v1/tenants/tenant/projects/project"
	const receiptPath = root + "/operations/by-idempotency-key"
	revision := strings.Repeat("a", 40)
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Method != http.MethodGet || r.ContentLength != 0 || r.URL.RawQuery != "" ||
			r.Header.Get("Authorization") != "Bearer "+admissionTestToken || r.Header.Get("If-Match") != "" {
			t.Error("reconciliation request was not authenticated and read only")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set(models.BuildRevisionHeader, revision)
		created := from.Add(100 * time.Millisecond)
		receipt := operationAdmissionReceipt{ID: "recovered-id", CreatedAt: created, Status: "observing", operationAdmissionScope: admissionFixtureScope()}
		var data any = receipt
		switch r.URL.Path {
		case receiptPath:
			switch r.Header.Get("Idempotency-Key") {
			case "key-missing":
				w.WriteHeader(http.StatusNotFound)
				return
			case "key-unavailable":
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			case "key-old-build":
				w.Header().Set(models.BuildRevisionHeader, strings.Repeat("b", 40))
			case "key-match":
			default:
				t.Error("unexpected single admission key")
			}
		case root + "/operations/recovered-id":
			if r.Header.Get("Idempotency-Key") != "" {
				t.Error("operation detail must not carry the original key")
			}
		case root + "/operation-batches/by-idempotency-key":
			if r.Header.Get("Idempotency-Key") != "key-batch" {
				t.Error("unexpected batch admission key")
			}
			second := receipt
			second.ID, second.AssetID = "batch-member", "second-asset"
			data = map[string]any{"id": "original-batch", "operations": []operationAdmissionReceipt{receipt, second}}
		default:
			t.Errorf("unexpected lookup route %s", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		if err := json.NewEncoder(w).Encode(map[string]any{"data": data}); err != nil {
			t.Error(err)
		}
	}))
	t.Cleanup(server.Close)
	m := admissionFixtureManifest(server.URL, from, "match", "missing", "unavailable", "old-build", "batch")
	batch := &m.Requests[4]
	batch.Command, batch.Revision = "submit-batch", 0
	second := admissionFixtureScope()
	second.AssetID = "second-asset"
	batch.Expected = append(batch.Expected, second)
	batch.Body = []byte(`{"items":[{"account":"account","region":"region","action":"start","asset_id":"asset-private","ownership_revision":7},` +
		`{"account":"account","region":"region","action":"start","asset_id":"second-asset","ownership_revision":7}]}`)
	workload, report := admissionReconciliationFixture(t, m)
	report.Samples[4].State, report.Samples[4].HTTPStatus = "invalid_receipt", http.StatusAccepted
	var out bytes.Buffer
	run := func() error {
		out.Reset()
		return RunOperationsClient(t.Context(), []string{"reconcile-admission", "tenant", "project", "--workload", workload, "--api-revision", revision},
			server.URL, admissionTestToken, bytes.NewReader(marshalReconciliationFixture(t, report)), &out, nil)
	}
	if err := run(); err == nil || calls.Load() != 6 {
		t.Fatalf("unexpected validation: calls=%d output=%s err=%v", calls.Load(), &out, err)
	}
	var result admissionReconciliation
	if err := json.Unmarshal(out.Bytes(), &result); err != nil || result.Version != 1 || result.Unresolved != 5 ||
		result.ManifestSHA256 != report.ManifestSHA256 || result.ClientSHA256 != releaseSHA256(marshalReconciliationFixture(t, report)) ||
		result.ExpectedRevision != revision || strings.Contains(out.String(), "key-") || strings.Contains(out.String(), admissionTestToken) {
		t.Fatalf("invalid reconciliation report: %s, error=%v", &out, err)
	}
	var states []string
	for i, finding := range result.Findings {
		if finding.Index != i+1 || len(finding.Operations) != 0 {
			t.Fatalf("unexpected evidence for unresolved request: %+v", finding)
		}
		states = append(states, finding.State)
	}
	if !reflect.DeepEqual(states, []string{"duplicate_identity", "not_visible", "read_unverified", "read_unverified", "duplicate_identity"}) {
		t.Fatalf("unexpected reconciliation states: %v", states)
	}
	report.ManifestSHA256 = strings.Repeat("0", 64)
	if err := run(); err == nil || out.Len() != 0 || calls.Load() != 6 {
		t.Fatalf("mismatched input sent requests or produced output: calls=%d error=%v", calls.Load(), err)
	}
}

func TestOperationAdmissionReconciliationChecksSingleReceiptIdentity(t *testing.T) {
	from := time.Now().UTC().Add(-time.Minute).Truncate(time.Second)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := "recovered-id"
		if r.Header.Get("Idempotency-Key") == "" {
			id = "another-id"
		}
		w.Header().Set("Content-Type", "application/json")
		if err := json.NewEncoder(w).Encode(map[string]any{"data": operationAdmissionReceipt{
			ID: id, CreatedAt: from, Status: "queued", operationAdmissionScope: admissionFixtureScope(),
		}}); err != nil {
			t.Error(err)
		}
	}))
	t.Cleanup(server.Close)
	m := admissionFixtureManifest(server.URL, from, "match")
	workload, report := admissionReconciliationFixture(t, m)
	var out bytes.Buffer
	err := RunOperationsClient(t.Context(), []string{"reconcile-admission", "tenant", "project", "--workload", workload},
		server.URL, admissionTestToken, bytes.NewReader(marshalReconciliationFixture(t, report)), &out, nil)
	if err == nil || !strings.Contains(out.String(), `"state":"receipt_mismatch"`) || strings.Contains(out.String(), "another-id") {
		t.Fatalf("different operation passed readback: %s %v", &out, err)
	}
}

func admissionReconciliationFixture(t *testing.T, m operationAdmissionManifest) (string, operationAdmissionReport) {
	t.Helper()
	bytes := marshalReconciliationFixture(t, m)
	file := filepath.Join(t.TempDir(), "workload.json")
	if err := os.WriteFile(file, bytes, 0600); err != nil {
		t.Fatal(err)
	}
	until := m.StartAt.Add(time.Second)
	report := operationAdmissionReport{Version: 1, Tenant: m.Tenant, Project: m.Project, APIBase: m.APIBase,
		ManifestSHA256: releaseSHA256(bytes), From: m.StartAt, Until: until, FinishedAt: until, Rate: m.Rate, Workers: m.Workers}
	for index, request := range m.Requests {
		sent := m.StartAt.Add(time.Duration(index) * time.Second / time.Duration(m.Rate))
		report.Samples = append(report.Samples, operationAdmissionSample{Index: index + 1, Case: request.Case, State: "unknown", SentAt: &sent, RTTMS: 1})
	}
	return file, report
}

func marshalReconciliationFixture(t *testing.T, value any) []byte {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return data
}
