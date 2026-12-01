package commands

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"with-cloud-manager/app/clients/projecthttp"
	"with-cloud-manager/app/models"
)

const admissionTestToken = "fixture-admission-bearer"

func TestOperationAdmissionTracksReceiptIntegrityAndHTTPFailures(t *testing.T) {
	start := time.Now().UTC().Add(time.Second).Truncate(time.Microsecond)
	revision := strings.Repeat("a", 40)
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/tenants/tenant/projects/project/instance-operations" ||
			r.Header.Get("If-Match") != `"7"` || r.Header.Get("Authorization") != "Bearer "+admissionTestToken {
			t.Error("unexpected submission method, target, or headers")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		created := start.Add(time.Millisecond)
		switch r.Header.Get("Idempotency-Key") {
		case "key-throttled":
			w.Header().Set(models.OperationReceiptAssuranceHeader, models.OperationReceiptStandbyAssurance)
			w.WriteHeader(http.StatusTooManyRequests)
			return
		case "key-unknown":
			w.WriteHeader(http.StatusBadGateway)
			return
		case "key-old":
			created = start.Add(-time.Microsecond)
			w.Header().Set(models.OperationReceiptAssuranceHeader, models.OperationReceiptStandbyAssurance)
			w.Header().Set(models.BuildRevisionHeader, revision)
		case "key-new":
			w.Header().Set(models.OperationReceiptAssuranceHeader, models.OperationReceiptStandbyAssurance)
			w.Header().Set(models.BuildRevisionHeader, revision)
		case "key-duplicate":
			w.Header().Add(models.OperationReceiptAssuranceHeader, models.OperationReceiptStandbyAssurance)
			w.Header().Add(models.OperationReceiptAssuranceHeader, models.OperationReceiptStandbyAssurance)
			w.Header().Set(models.BuildRevisionHeader, "unexpected")
		default:
			t.Error("unexpected idempotency key")
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusAccepted)
		if err := json.NewEncoder(w).Encode(map[string]any{"data": operationAdmissionReceipt{
			ID: "operation-1", CreatedAt: created, operationAdmissionScope: admissionFixtureScope(),
		}}); err != nil {
			t.Error(err)
		}
	}))
	t.Cleanup(server.Close)
	manifest := admissionFixtureManifest(server.URL, start, "new", "duplicate", "old", "throttled", "unknown")
	report, output, err := runAdmissionFixture(t, t.Context(), server, manifest)
	if err == nil || report.ThresholdMet || report.Interrupted || len(report.Samples) != 5 || len(report.Cases) != 1 ||
		!report.From.Equal(start) || report.Cases[0].Accepted != 1 || report.Cases[0].P95MS <= 0 {
		t.Fatalf("unexpected mixed submission evidence: %s %v", output, err)
	}
	for i, state := range []string{"accepted", "duplicate_receipt", "invalid_receipt", "rejected", "unknown"} {
		sample := report.Samples[i]
		if sample.Index != i+1 || sample.State != state || sample.SentAt == nil || sample.SentAt.Before(start) ||
			sample.RTTMS <= 0 || sample.QueueMS < 0 {
			t.Fatalf("submission %d not measured correctly: %+v", i, sample)
		}
		if (sample.APIStandbyReceipt != (i == 0)) || (i == 0 && sample.APIRevision != revision) ||
			(i != 0 && sample.APIRevision != "") {
			t.Fatalf("submission %d did not preserve valid evidence exclusively: %+v", i, sample)
		}
		if i < 2 {
			want := operationAdmissionReceipt{ID: "operation-1", CreatedAt: start.Add(time.Millisecond), operationAdmissionScope: admissionFixtureScope()}
			if len(sample.ReceiptSHA256) != 1 || sample.ReceiptSHA256[0] != want.digest() {
				t.Fatalf("submission %d lost its received receipt: %+v", i, sample)
			}
		} else if len(sample.ReceiptSHA256) != 0 {
			t.Fatalf("submission %d recorded a digest without a valid receipt", i)
		}
	}
	if report.Samples[3].HTTPStatus != 429 || report.Samples[4].HTTPStatus != 502 ||
		strings.Contains(output, admissionTestToken) || strings.Contains(output, "key-throttled") || strings.Contains(output, "asset-private") {
		t.Fatalf("missing HTTP status or unsafe evidence: %s", output)
	}
	decoded, _, err := readClientAdmissionReport(strings.NewReader(output), report.FinishedAt)
	if err != nil {
		t.Fatal(err)
	}
	audit := admissionArchiveAudit{CutoffAt: report.FinishedAt}
	if _, ids, err := audit.collect(decoded); err != nil || len(ids) != 1 || ids[0] != "operation-1" ||
		audit.Counts.Uncertain != 3 || audit.Counts.Rejected != 1 {
		t.Fatalf("archive audit could not use the client report: %+v %v", audit.Counts, err)
	}
}

func TestOperationAdmissionKeepsReceiptsWhenAPIRevisionDoesNotMatch(t *testing.T) {
	start := time.Now().UTC().Add(time.Second).Truncate(time.Microsecond)
	revision := strings.Repeat("a", 40)
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := r.Header.Get("Idempotency-Key")
		switch key {
		case "key-old":
			w.Header().Set(models.BuildRevisionHeader, strings.Repeat("b", 40))
		case "key-duplicate":
			w.Header().Add(models.BuildRevisionHeader, revision)
			w.Header().Add(models.BuildRevisionHeader, revision)
		case "key-candidate":
			w.Header().Set(models.BuildRevisionHeader, revision)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusAccepted)
		if err := json.NewEncoder(w).Encode(map[string]any{"data": operationAdmissionReceipt{
			ID: "op-" + key, CreatedAt: start.Add(time.Millisecond), operationAdmissionScope: admissionFixtureScope(),
		}}); err != nil {
			t.Error(err)
		}
	}))
	t.Cleanup(server.Close)
	manifest := admissionFixtureManifest(server.URL, start, "candidate", "old", "duplicate", "missing")
	manifest.APIRevision = revision
	report, output, err := runAdmissionFixture(t, t.Context(), server, manifest)
	if err == nil || report.ThresholdMet || report.APIRevision != revision || report.UnverifiedAPIResponses != 3 || len(report.Samples) != 4 {
		t.Fatalf("mixed admission builds passed: %s %v", output, err)
	}
	for _, sample := range report.Samples {
		if sample.State != "accepted" || len(sample.OperationIDs) != 1 {
			t.Fatalf("receipt was lost after the API build check: %+v", sample)
		}
	}
}

func TestOperationAdmissionKeepsLateReceiptForReconciliation(t *testing.T) {
	start := time.Now().UTC().Add(time.Second).Truncate(time.Microsecond)
	until := start.Add(time.Second)
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusAccepted)
		if err := http.NewResponseController(w).Flush(); err != nil {
			t.Error(err)
			return
		}
		if err := waitForCapacityTime(r.Context(), until); err != nil {
			t.Error(err)
			return
		}
		if err := json.NewEncoder(w).Encode(map[string]any{"data": operationAdmissionReceipt{
			ID: "operation-late", CreatedAt: start.Add(time.Millisecond), operationAdmissionScope: admissionFixtureScope(),
		}}); err != nil {
			t.Error(err)
		}
	}))
	t.Cleanup(server.Close)
	manifest := admissionFixtureManifest(server.URL, start, "late")
	manifest.Cases[0].MaxP95MS = 3000
	report, output, err := runAdmissionFixture(t, t.Context(), server, manifest)
	if err == nil || report.ThresholdMet || report.Interrupted || len(report.Cases) != 1 || report.Cases[0].Accepted != 1 ||
		report.Cases[0].LateReceipts != 1 || report.Cases[0].Passed {
		t.Fatalf("late receipt qualified for capacity or was discarded: %s %v", output, err)
	}
	if len(report.Samples) != 1 || report.Samples[0].State != "accepted" || strings.Join(report.Samples[0].OperationIDs, ",") != "operation-late" {
		t.Fatalf("late operation ID was lost: %s", output)
	}
	decoded, _, err := readClientAdmissionReport(strings.NewReader(output), until)
	if err != nil {
		t.Fatal(err)
	}
	audit := admissionArchiveAudit{CutoffAt: until}
	if _, _, err := audit.collect(decoded); err != nil || audit.Counts.ConfirmedAfter != 1 || audit.Counts.Uncertain != 0 {
		t.Fatalf("recovery audit misclassified the late receipt: %+v %v", audit.Counts, err)
	}
}

func TestOperationAdmissionFinishCoversRecordedResponses(t *testing.T) {
	from := time.Date(2026, time.November, 29, 4, 10, 0, 0, time.UTC)
	cutoff := from.Add(time.Second)
	firstSend, lastSend := from.Add(time.Millisecond), cutoff.Add(-time.Millisecond)
	lateRTT := 2*time.Millisecond + 173*time.Nanosecond
	report := operationAdmissionReport{Version: 1, APIBase: "https://cloud.example.test", Tenant: "tenant", Project: "project",
		ManifestSHA256: strings.Repeat("a", 64), From: from, Until: cutoff,
		Samples: []operationAdmissionSample{
			{Index: 1, Case: "power", State: "accepted", SentAt: &firstSend, RTTMS: 1, HTTPStatus: http.StatusAccepted,
				OperationIDs: []string{"early"}, rtt: time.Millisecond},
			{Index: 2, Case: "power", State: "accepted", SentAt: &lastSend, RTTMS: durationMS(lateRTT), HTTPStatus: http.StatusAccepted,
				OperationIDs: []string{"late"}, rtt: lateRTT},
			{Index: 3, Case: "power", State: "dropped"},
		}}
	report.summarize([]operationAdmissionCase{{Name: "power", MaxP95MS: 3000}})
	if report.ThresholdMet || report.Cases[0].LateReceipts != 1 {
		t.Fatalf("unexpected workload qualification: %+v", report.Cases)
	}
	latest := lastSend.Add(lateRTT)
	report.FinishedAt = latest.Add(-time.Nanosecond)
	audit := admissionArchiveAudit{CutoffAt: cutoff}
	if _, _, err := audit.collect(report); !errors.Is(err, errInvalidAdmissionAudit) {
		t.Fatalf("reader accepted a response outside the reported range: %v", err)
	}
	report.finish(report.FinishedAt)
	if !report.FinishedAt.Equal(latest) {
		t.Fatalf("report ended at %v, want latest response %v", report.FinishedAt, latest)
	}
	raw, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	decoded, _, err := readClientAdmissionReport(bytes.NewReader(raw), cutoff)
	if err != nil {
		t.Fatal(err)
	}
	audit = admissionArchiveAudit{CutoffAt: cutoff}
	if _, ids, err := audit.collect(decoded); err != nil || len(ids) != 1 || ids[0] != "early" ||
		audit.Counts.ConfirmedBefore != 1 || audit.Counts.ConfirmedAfter != 1 || audit.Counts.NotAttempted != 1 {
		t.Fatalf("replay changed the cutoff classification: ids=%v counts=%+v error=%v", ids, audit.Counts, err)
	}
	wallEnd := latest.Add(time.Second)
	report.finish(wallEnd)
	if !report.FinishedAt.Equal(wallEnd) {
		t.Fatalf("normal report end changed: %v", report.FinishedAt)
	}
}

func TestOperationAdmissionRejectsInvalidPlanBeforeTraffic(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.WriteHeader(500)
	}))
	t.Cleanup(server.Close)
	start := time.Now().UTC().Add(time.Minute).Truncate(time.Microsecond)
	manifest := admissionFixtureManifest(server.URL, start, "one", "two")
	for _, mutate := range []func(*operationAdmissionManifest){
		func(m *operationAdmissionManifest) { m.APIBase = "https://different.example.test" },
		func(m *operationAdmissionManifest) { m.Requests[1].Key = m.Requests[0].Key },
		func(m *operationAdmissionManifest) { m.Requests[1].Command = "approve" },
		func(m *operationAdmissionManifest) { m.Requests[1].Expected[0].Account = "other" },
		func(m *operationAdmissionManifest) { m.Requests[1].Revision = 0 },
		func(m *operationAdmissionManifest) { m.Requests[1].Body = []byte(`{"account":"a","account":"b"}`) },
		func(m *operationAdmissionManifest) { m.StartAt = m.StartAt.Add(-2 * time.Minute) },
	} {
		next := admissionFixtureManifest(server.URL, manifest.StartAt, "one", "two")
		mutate(&next)
		if _, output, err := runAdmissionFixture(t, t.Context(), server, next); err == nil || output != "" || calls.Load() != 0 {
			t.Fatalf("invalid manifest could start writes: %s %v", output, err)
		}
	}
}

func TestOperationAdmissionArchivesInterruptedWork(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var calls atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		cancel()
		w.WriteHeader(http.StatusBadGateway)
	}))
	t.Cleanup(server.Close)
	start := time.Now().UTC().Add(time.Second).Truncate(time.Microsecond)
	manifest := admissionFixtureManifest(server.URL, start, "sent", "unsent")
	manifest.DurationSeconds, manifest.Rate = 2, 1
	report, output, err := runAdmissionFixture(t, ctx, server, manifest)
	if !errors.Is(err, context.Canceled) || !report.Interrupted || report.ThresholdMet || calls.Load() != 1 || len(report.Samples) != 2 ||
		report.Samples[0].State != "unknown" || report.Samples[1].State != "not_sent" {
		t.Fatalf("interruption lost evidence or sent another write: %s %v", output, err)
	}
}

type admissionTestTransport func(*http.Request) (*http.Response, error)

func (f admissionTestTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func TestOperationAdmissionRecordsOnlyTransportAttempts(t *testing.T) {
	for _, scenario := range []struct {
		name    string
		expired bool
		early   bool
		cancel  bool
		want    string
	}{
		{name: "context-canceled-before-transport", cancel: true, want: "not_sent"},
		{name: "window-ended-before-transport", expired: true, want: "not_sent"},
		{name: "before-planned-arrival", early: true, want: "not_sent"},
		{name: "transport-error-after-handoff", want: "unknown"},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if scenario.cancel {
				cancel()
			}
			now := time.Now()
			from, until := now.Add(-time.Minute), now.Add(time.Minute)
			if scenario.expired {
				until = now.Add(-time.Second)
			}
			at := from
			if scenario.early {
				at = now.Add(time.Second)
			}
			plan := projecthttp.Request{Target: &url.URL{Scheme: "https", Host: "fixture.example.test"}, Method: http.MethodPost,
				Body: []byte(`{}`), Status: http.StatusAccepted}
			var calls int
			transport := admissionTestTransport(func(*http.Request) (*http.Response, error) {
				calls++
				return nil, errors.New("fixture transport error")
			})
			sample := operationAdmissionSample{State: "not_sent"}
			measureOperationAdmission(ctx, plan, operationAdmissionRequest{}, from, until, at, admissionTestToken, transport, &sample)
			if sample.State != scenario.want {
				t.Fatalf("unexpected send evidence: %+v, calls=%d", sample, calls)
			}
			if scenario.want == "not_sent" && (calls != 0 || sample.SentAt != nil || sample.QueueMS != 0 || sample.RTTMS != 0) {
				t.Fatalf("a request that never entered transport retained send evidence: %+v, calls=%d", sample, calls)
			}
			if scenario.want == "unknown" && (calls != 1 || sample.SentAt == nil || sample.RTTMS <= 0) {
				t.Fatalf("an attempted request lost send evidence: %+v, calls=%d", sample, calls)
			}
		})
	}
}

func admissionFixtureScope() operationAdmissionScope {
	return operationAdmissionScope{Account: "account", Region: "region", Action: "start", AssetID: "asset-private"}
}

func admissionFixtureManifest(base string, start time.Time, suffixes ...string) operationAdmissionManifest {
	manifest := operationAdmissionManifest{APIBase: base, Tenant: "tenant", Project: "project", StartAt: start, DurationSeconds: 1,
		Rate: len(suffixes), Workers: 2, Cases: []operationAdmissionCase{{Name: "short", MaxP95MS: 500}}}
	for _, suffix := range suffixes {
		manifest.Requests = append(manifest.Requests, operationAdmissionRequest{Case: "short", Command: "submit", Key: "key-" + suffix, Revision: 7,
			Body:     []byte(`{"account":"account","region":"region","action":"start","asset_id":"asset-private"}`),
			Expected: []operationAdmissionScope{admissionFixtureScope()}})
	}
	return manifest
}

func runAdmissionFixture(t *testing.T, ctx context.Context, server *httptest.Server, manifest operationAdmissionManifest) (operationAdmissionReport, string, error) {
	t.Helper()
	data, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	var output bytes.Buffer
	err = RunOperationsClient(ctx, []string{"measure-admission", "tenant", "project"}, server.URL, admissionTestToken,
		bytes.NewReader(data), &output, server.Client().Transport)
	var report operationAdmissionReport
	if output.Len() > 0 {
		if err := json.Unmarshal(output.Bytes(), &report); err != nil {
			t.Fatal(err)
		}
	}
	return report, output.String(), err
}
