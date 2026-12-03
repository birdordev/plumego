package commands

import (
	"bytes"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/operations"
)

const releaseFixtureToken = "private-release-fixture-token"

type releaseGateFixture struct {
	policy         operationReleasePolicy
	records        []operationEvidenceRecord
	recovery       []releaseRecoveryArchive
	cloudPreflight []releaseCloudPreflightArchive
	root           string
	headers        func(*http.Request, http.Header)
	additionalRead func(*http.Request) any
	rollout        *operations.ProjectRolloutSnapshot
	customDispatch bool
}

func TestOperationReleaseRequiresExpectedAPIRevisionOnEachRead(t *testing.T) {
	for _, scenario := range []struct {
		name  string
		route string
		issue string
		value []string
	}{
		{name: "all-replicas-on-approved-revision"},
		{name: "latency-revision-absent", route: "/operation-latency", issue: "provider_scope_unverified"},
		{name: "stale-detail-replica", route: "/operations/op-succeeded", issue: "operation_unverified", value: []string{strings.Repeat("c", 40)}},
		{name: "duplicate-header-on-last-page", route: "/events", issue: "terminal_event_unverified", value: []string{"expected", "expected"}},
		{name: "stale-replica-on-last-page", route: "/events", issue: "terminal_event_unverified", value: []string{strings.Repeat("b", 40)}},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			f := newReleaseGateFixture(t)
			f.policy.RequireAPIRevision = true
			f.headers = func(r *http.Request, header http.Header) {
				value := []string{f.policy.Revision}
				if scenario.route != "" && strings.HasSuffix(r.URL.Path, scenario.route) &&
					(scenario.route != "/events" || r.URL.Query().Get("after") == "7") {
					value = scenario.value
				}
				for _, revision := range value {
					if revision == "expected" {
						revision = f.policy.Revision
					}
					header.Add(models.BuildRevisionHeader, revision)
				}
			}
			report, err := f.run(t, serveReleaseFixture(t, f, nil), nil, nil)
			passed := scenario.issue == ""
			if (err == nil) != passed || report.Passed != passed || report.APIRevisionVerified == nil || *report.APIRevisionVerified != passed {
				t.Fatalf("API revision gate: %+v %v", report, err)
			}
			if !passed && !slices.Contains(report.Cases[0].Issues, scenario.issue) {
				t.Fatalf("missing %s: %+v", scenario.issue, report.Cases[0])
			}
		})
	}
}

func TestAcceptanceOperationReleaseEvidence(t *testing.T) {
	t.Run("signed-archive-and-live-evidence", func(t *testing.T) {
		f := newReleaseGateFixture(t)
		var scopeCalls, eventCalls atomic.Int32
		server := serveReleaseFixture(t, f, func(r *http.Request, response any) (int, any) {
			if strings.HasSuffix(r.URL.Path, "/operation-latency") {
				scopeCalls.Add(1)
			}
			if strings.HasSuffix(r.URL.Path, "/events") {
				eventCalls.Add(1)
			}
			return http.StatusOK, response
		})
		report, err := f.run(t, server, nil, nil)
		if err != nil || !report.Passed || len(report.Cases) != 2 || scopeCalls.Load() != 1 || eventCalls.Load() != 4 {
			t.Fatalf("release report=%+v scopes=%d events=%d err=%v", report, scopeCalls.Load(), eventCalls.Load(), err)
		}
		if report.Revision != f.policy.Revision || report.PolicySHA256 == "" || report.EvidenceSHA256 == "" || report.APIRevisionVerified != nil {
			t.Fatalf("report was not bound to release evidence: %+v", report)
		}
	})
	t.Run("approved-version-and-shared-supporting-files", func(t *testing.T) {
		f := newReleaseGateFixture(t)
		pinFixtureProviderVersion(&f)
		f.records[1].LoadProfile = f.records[0].LoadProfile
		f.records[1].Rollback = f.records[0].Rollback
		report, err := f.run(t, serveReleaseFixture(t, f, nil), nil, nil)
		if err != nil || !report.Passed || len(report.Cases) != 2 ||
			report.Cases[0].Case.ProviderAPIVersion != f.records[0].ProviderAPIVersion {
			t.Fatalf("release report did not retain the approved provider version: %+v, %v", report, err)
		}
	})

	for _, scenario := range []struct {
		name string
		edit func(*testing.T, *releaseGateFixture)
		wire func(*http.Request, any) (int, any)
		want string
	}{
		{name: "modified-raw-result", edit: func(t *testing.T, f *releaseGateFixture) {
			writeReleaseFixture(t, f.root, f.records[0].RawResult.Path, []byte("private modification"))
		}, want: "raw_result_unverified"},
		{name: "outside-archive", edit: func(t *testing.T, f *releaseGateFixture) {
			path := f.records[0].RawResult.Path
			original, err := os.ReadFile(filepath.Join(f.root, path))
			if err != nil {
				t.Fatal(err)
			}
			outside := writeReleaseFixture(t, t.TempDir(), "result", original)
			if err := os.Remove(filepath.Join(f.root, path)); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(outside, filepath.Join(f.root, path)); err != nil {
				t.Skipf("symlinks unavailable: %v", err)
			}
		}, want: "raw_result_unverified"},
		{name: "forbidden-outcome", edit: func(_ *testing.T, f *releaseGateFixture) {
			count := uint64(1)
			f.records[0].Failures.DuplicateEffects = &count
		}, want: "duplicate_effects"},
		{name: "wrong-vendor", wire: func(_ *http.Request, data any) (int, any) {
			if snapshot, ok := data.(operations.LatencyReport); ok {
				snapshot.Providers[0].Provider = "alibaba-ecs"
				data = snapshot
			}
			return http.StatusOK, data
		}, want: "provider_scope_unverified"},
		{name: "wrong-provider-version", edit: func(_ *testing.T, f *releaseGateFixture) {
			pinFixtureProviderVersion(f)
			f.records[0].ProviderAPIVersion = "2020-01-01"
		}, want: "provider_api_version_mismatch"},
		{name: "wrong-receipt", wire: func(_ *http.Request, data any) (int, any) {
			if op, ok := data.(operations.Operation); ok {
				op.ProviderRequestID = "unrelated-request"
				data = op
			}
			return http.StatusOK, data
		}, want: "operation_mismatch"},
		{name: "wrong-terminal-event", wire: func(_ *http.Request, data any) (int, any) {
			if page, ok := data.(operations.EventPage); ok && !page.HasMore {
				page.Events[0].Status = "applying"
				data = page
			}
			return http.StatusOK, data
		}, want: "terminal_event_unverified"},
		{name: "operation-forbidden", wire: func(_ *http.Request, data any) (int, any) {
			if _, ok := data.(operations.Operation); ok {
				return http.StatusForbidden, "private fixture error"
			}
			return http.StatusOK, data
		}, want: "operation_unverified"},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			f := newReleaseGateFixture(t)
			if scenario.edit != nil {
				scenario.edit(t, &f)
			}
			server := serveReleaseFixture(t, f, scenario.wire)
			report, err := f.run(t, server, nil, nil)
			if err == nil || report.Passed || len(report.Cases) != 2 || !slices.Equal(report.Cases[0].Issues, []string{scenario.want}) {
				t.Fatalf("release report=%+v err=%v", report, err)
			}
		})
	}
}

func TestOperationReleaseRejectsUnanchoredEventPage(t *testing.T) {
	for _, scenario := range []string{"missing cursor", "missing acknowledgement", "different acknowledgement", "changed cursor"} {
		t.Run(scenario, func(t *testing.T) {
			f := newReleaseGateFixture(t)
			server := serveReleaseFixture(t, f, func(r *http.Request, data any) (int, any) {
				page, ok := data.(operations.EventPage)
				if !ok || !strings.HasSuffix(r.URL.Path, "/op-succeeded/events") {
					return http.StatusOK, data
				}
				if page.HasMore {
					if scenario == "missing cursor" {
						page.Events[0].CursorFingerprint = ""
					}
					return http.StatusOK, page
				}
				switch scenario {
				case "missing acknowledgement":
					page.VerifiedAfterFingerprint = ""
				case "different acknowledgement":
					page.VerifiedAfterFingerprint = strings.Repeat("b", 64)
				case "changed cursor":
					return http.StatusConflict, "event history diverged"
				}
				return http.StatusOK, page
			})
			report, err := f.run(t, server, nil, nil)
			if err == nil || report.Passed || len(report.Cases) != 2 ||
				!slices.Equal(report.Cases[0].Issues, []string{"terminal_event_unverified"}) || !report.Cases[1].Passed {
				t.Fatalf("release accepted an event page without a verified cursor: %+v, error = %v", report, err)
			}
		})
	}
}

func TestOperationReleaseVerifiesDispatchWithoutWorkerRevision(t *testing.T) {
	for _, tc := range []struct {
		name  string
		count int
		issue string
	}{
		{"missing dispatch", 0, "operation_dispatch_missing"},
		{"one dispatch", 1, ""},
		{"duplicate dispatch", 2, "operation_dispatch_repeated"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newReleaseGateFixture(t)
			f.customDispatch = true
			server := serveReleaseFixture(t, f, func(r *http.Request, data any) (int, any) {
				page, ok := data.(operations.EventPage)
				if ok && !page.HasMore && strings.HasSuffix(r.URL.Path, "/op-succeeded/events") {
					terminal := page.Events[len(page.Events)-1]
					page.Events = nil
					for i := range tc.count {
						page.Events = append(page.Events, operations.OperationEvent{Status: "applying",
							Sequence: int64(8 + i), RecordedAt: terminal.RecordedAt})
					}
					terminal.Sequence = int64(8 + tc.count)
					page.Events = append(page.Events, terminal)
					page.NextAfter = terminal.Sequence
					data = page
				}
				return http.StatusOK, data
			})
			report, err := f.run(t, server, nil, nil)
			wantPass := tc.issue == ""
			if (err == nil) != wantPass || report.Passed != wantPass || len(report.Cases) != 2 || !report.Cases[1].Passed {
				t.Fatalf("unexpected dispatch verification: %+v, error = %v", report, err)
			}
			if !wantPass && !slices.Equal(report.Cases[0].Issues, []string{tc.issue}) {
				t.Fatalf("missing %q: %+v", tc.issue, report.Cases[0])
			}
		})
	}
}

func TestOperationReleaseEvidenceRejectsInvalidProvenance(t *testing.T) {
	for _, scenario := range []struct {
		name     string
		edit     func(*testing.T, *releaseGateFixture)
		payload  func([]byte) []byte
		tampered bool
	}{
		{name: "signature", tampered: true},
		{name: "duplicate-json-field", payload: func(data []byte) []byte {
			return append([]byte(`{"VERSION":2,`), data[1:]...)
		}},
		{name: "policy-digest", payload: func(data []byte) []byte {
			return bytes.Replace(data, []byte(`"policy_sha256":"`), []byte(`"policy_sha256":"0`), 1)
		}},
		{name: "missing-case", edit: func(_ *testing.T, f *releaseGateFixture) { f.records = f.records[:1] }},
		{name: "rollout-without-api-revision", edit: func(_ *testing.T, f *releaseGateFixture) {
			f.policy.RequireRolloutCoverage = true
		}},
		{name: "unexpected-image-source", edit: func(_ *testing.T, f *releaseGateFixture) {
			f.policy.Cases[0].SourceAccount = "source-account"
		}},
		{name: "invalid-approved-provider-version", edit: func(_ *testing.T, f *releaseGateFixture) {
			f.policy.Cases[0].ProviderAPIVersion = "v1 / v2"
		}},
		{name: "provider-version-without-successful-case", edit: func(_ *testing.T, f *releaseGateFixture) {
			pinFixtureProviderVersion(f)
			f.policy.Cases[1].ProviderAPIVersion = "2020-01-01"
		}},
		{name: "counter-unknown", edit: func(_ *testing.T, f *releaseGateFixture) {
			f.records[0].Failures.CrossTenantLeaks = nil
		}},
		{name: "reused-operation", edit: func(_ *testing.T, f *releaseGateFixture) {
			f.records[1].Operation = f.records[0].Operation
		}},
		{name: "reused-provider-receipt", edit: func(_ *testing.T, f *releaseGateFixture) {
			f.records[1].ProviderRequestID = f.records[0].ProviderRequestID
		}},
		{name: "raw-result-reused-under-another-path", edit: func(t *testing.T, f *releaseGateFixture) {
			copyReleaseFixtureArtifact(t, f.root, f.records[0].RawResult, &f.records[1].RawResult)
		}},
		{name: "raw-result-reused-as-rollback", edit: func(t *testing.T, f *releaseGateFixture) {
			copyReleaseFixtureArtifact(t, f.root, f.records[0].RawResult, &f.records[1].Rollback)
		}},
		{name: "load-profile-reused-as-rollback", edit: func(t *testing.T, f *releaseGateFixture) {
			copyReleaseFixtureArtifact(t, f.root, f.records[0].LoadProfile, &f.records[0].Rollback)
		}},
		{name: "path-traversal", edit: func(_ *testing.T, f *releaseGateFixture) {
			f.records[0].RawResult.Path = "../raw.json"
		}},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			f := newReleaseGateFixture(t)
			if scenario.edit != nil {
				scenario.edit(t, &f)
			}
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				t.Error("invalid evidence initiated an API request")
				w.WriteHeader(http.StatusForbidden)
			}))
			defer server.Close()
			report, err := f.run(t, server, scenario.payload, func(signature []byte) {
				if scenario.tampered {
					signature[0] ^= 1
				}
			})
			if err == nil || report.Version != 0 {
				t.Fatalf("invalid evidence produced a report: %+v %v", report, err)
			}
		})
	}
}

func pinFixtureProviderVersion(f *releaseGateFixture) {
	for i := range f.policy.Cases {
		f.policy.Cases[i].ProviderAPIVersion = f.records[i].ProviderAPIVersion
	}
}

func copyReleaseFixtureArtifact(t *testing.T, root string, source releaseArtifact, destination *releaseArtifact) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(root, source.Path))
	if err != nil {
		t.Fatal(err)
	}
	writeReleaseFixture(t, root, destination.Path, data)
	destination.SHA256 = source.SHA256
}

func newReleaseGateFixture(t *testing.T) releaseGateFixture {
	t.Helper()
	start := time.Date(2026, 3, 7, 0, 0, 0, 0, time.UTC)
	f := releaseGateFixture{root: t.TempDir(), policy: operationReleasePolicy{Version: 1, Revision: strings.Repeat("a", 40),
		Tenant: "lab", Project: "compute", Environment: "sandbox-tc", From: start, Until: start.Add(time.Hour)}}
	var zero uint64
	for i, status := range []string{"succeeded", "failed"} {
		c := operationReleaseCase{Name: status, Provider: "tencent-cvm", Account: "acct", Region: "ap-guangzhou", Action: "start",
			ExpectedStatus: status, ExpectNoDispatch: status == "failed"}
		record := operationEvidenceRecord{Name: c.Name, Operation: "op-" + status, AssetID: "ins-fixture", ProviderRequestID: "req-" + status,
			ProviderAPIVersion: "2017-03-12", Failures: releaseFailureCounters{&zero, &zero, &zero, &zero, &zero}}
		for _, item := range []struct {
			name string
			file *releaseArtifact
		}{{"load", &record.LoadProfile}, {"raw", &record.RawResult}, {"rollback", &record.Rollback}} {
			payload := []byte(item.name + " " + status)
			name := item.name + "-" + status + ".json"
			writeReleaseFixture(t, f.root, name, payload)
			*item.file = releaseArtifact{Path: name, SHA256: releaseSHA256(payload)}
		}
		if i == 1 {
			record.ProviderRequestID = ""
		}
		f.policy.Cases = append(f.policy.Cases, c)
		f.records = append(f.records, record)
	}
	return f
}

func serveReleaseFixture(t *testing.T, f releaseGateFixture, wire func(*http.Request, any) (int, any)) *httptest.Server {
	t.Helper()
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		const prefix = "/prefix/v1/tenants/lab/projects/compute/"
		billingReplay := r.Method == http.MethodPost && r.URL.Path == prefix+"billing/close-verification"
		if (r.Method != http.MethodGet && !billingReplay) || r.Header.Get("Authorization") != "Bearer "+releaseFixtureToken || !strings.HasPrefix(r.URL.Path, prefix) {
			t.Errorf("unexpected release API request: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		var data any
		created := f.policy.From.Add(time.Minute)
		updated := created.Add(time.Minute)
		route := strings.TrimPrefix(r.URL.Path, prefix)
		if route == "operation-rollout" && f.rollout != nil {
			data = *f.rollout
		}
		if route == "operation-latency" {
			index := slices.IndexFunc(f.policy.Cases, func(c operationReleaseCase) bool {
				target := OperationLatencyGateCase{Account: c.Account, Region: c.Region, Action: c.Action}
				return r.URL.RawQuery == target.Target(&url.URL{}, f.policy.From, f.policy.Until).RawQuery
			})
			if index < 0 {
				t.Error("latency query mismatched the approved scope")
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			c := f.policy.Cases[index]
			total := operations.LatencyTotals{Accepted: 2, Succeeded: 1, Failed: 1}
			data = operations.LatencyReport{From: f.policy.From, Until: f.policy.Until, AsOf: f.policy.Until,
				Scope:   operations.LatencyScope{Tenant: "lab", Project: "compute", Account: c.Account, Region: c.Region, Action: c.Action},
				Summary: total, Providers: []operations.ProviderLatency{{Provider: c.Provider, LatencyTotals: total}}}
		}
		for i, entry := range f.records {
			c := f.policy.Cases[i]
			switch route {
			case "operations/" + entry.Operation:
				data = operations.Operation{ID: entry.Operation, AssetID: entry.AssetID, ProviderRequestID: entry.ProviderRequestID,
					Account: c.Account, Region: c.Region, Action: c.Action, Status: c.ExpectedStatus, CreatedAt: created, UpdatedAt: &updated}
			case "operations/" + entry.Operation + "/events":
				if c.WorkloadScale != nil && c.ExpectedStatus == "succeeded" {
					data = fixtureWorkloadScaleEvents(entry.Operation, f.policy.Revision, created, updated)
					break
				}
				fingerprint := strings.Repeat("a", 64)
				if r.URL.Query().Get("after") == "0" {
					first := operations.OperationEvent{Sequence: 7, Status: "queued", RecordedAt: created, CursorFingerprint: fingerprint}
					if !f.customDispatch && !c.ExpectNoDispatch {
						first.Status, first.DispatchWorkerRevision = "applying", f.policy.Revision
					}
					data = operations.EventPage{Events: []operations.OperationEvent{first}, NextAfter: 7, HasMore: true}
				} else if r.URL.Query().Get("after") == "7" {
					if !slices.Equal(r.URL.Query()["after_fingerprint"], []string{fingerprint}) {
						t.Error("release continued without the previous event fingerprint")
						w.WriteHeader(http.StatusBadRequest)
						return
					}
					data = operations.EventPage{Events: []operations.OperationEvent{{Sequence: 9, Status: c.ExpectedStatus, RecordedAt: updated}},
						NextAfter: 9, VerifiedAfterFingerprint: fingerprint}
				}
			}
		}
		if data == nil && f.additionalRead != nil {
			data = f.additionalRead(r)
		}
		if data == nil {
			t.Errorf("unexpected release API path: %s", r.URL)
			http.NotFound(w, r)
			return
		}
		status := http.StatusOK
		if wire != nil {
			status, data = wire(r, data)
		}
		if f.headers != nil {
			f.headers(r, w.Header())
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		if err := json.NewEncoder(w).Encode(map[string]any{"data": data}); err != nil {
			t.Error(err)
		}
	}))
	t.Cleanup(server.Close)
	return server
}

func (f releaseGateFixture) run(t *testing.T, server *httptest.Server, editPayload func([]byte) []byte,
	editSignature func([]byte)) (operationReleaseReport, error) {
	t.Helper()
	// Simulate an independently delivered policy, evidence signature and raw archive.
	public, private, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	base := server.URL + "/prefix"
	f.policy.APIBase, f.policy.ReviewerPublicKey = base, hex.EncodeToString(public)
	policy, err := json.Marshal(f.policy)
	if err != nil {
		t.Fatal(err)
	}
	payload, err := json.Marshal(signedOperationEvidence{Version: 1, PolicySHA256: releaseSHA256(policy), Cases: f.records,
		Recovery: f.recovery, CloudPreflight: f.cloudPreflight})
	if err != nil {
		t.Fatal(err)
	}
	if editPayload != nil {
		payload = editPayload(payload)
	}
	signature := ed25519.Sign(private, payload)
	if editSignature != nil {
		editSignature(signature)
	}
	files := t.TempDir()
	args := []string{"verify-release", "lab", "compute", "--policy", writeReleaseFixture(t, files, "policy", policy),
		"--signature", writeReleaseFixture(t, files, "signature", signature), "--artifacts", f.root}
	var output bytes.Buffer
	err = RunOperationsClient(t.Context(), args, base, releaseFixtureToken, bytes.NewReader(payload), &output, server.Client().Transport)
	for _, secret := range []string{releaseFixtureToken, "private fixture error", hex.EncodeToString(signature)} {
		if strings.Contains(output.String(), secret) || err != nil && strings.Contains(err.Error(), secret) {
			t.Fatal("release verification output disclosed private inputs")
		}
	}
	var report operationReleaseReport
	if output.Len() > 0 {
		if err := json.Unmarshal(output.Bytes(), &report); err != nil {
			t.Fatal(err)
		}
	}
	return report, err
}

func writeReleaseFixture(t *testing.T, dir, name string, data []byte) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	return path
}
