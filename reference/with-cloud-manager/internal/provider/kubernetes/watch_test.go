package kubernetes

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"with-cloud-manager/internal/provider"
)

const absentWorkloadFixture = "partial-expired-event"

type subscriptionFixture struct {
	phase atomic.Int32
	lists atomic.Int32
}

func (f *subscriptionFixture) serve(t *testing.T, w http.ResponseWriter, r *http.Request) {
	t.Helper()
	w.Header().Set("Content-Type", "application/json")
	if r.Method != http.MethodGet || r.Header.Get("Authorization") != "Bearer "+testToken {
		t.Error("unexpected Kubernetes subscription request")
		w.WriteHeader(http.StatusForbidden)
		return
	}
	if r.URL.Path == "/api/v1/namespaces/anchor" {
		writeWatchFixture(t, w, map[string]any{"kind": "Namespace", "apiVersion": "v1",
			"metadata": map[string]string{"name": "anchor", "uid": "anchor-fixture-uid"}})
		return
	}
	for _, source := range workloadCollections {
		if r.URL.Path != (workloadSource{"work", source}).path() {
			continue
		}
		if r.URL.Query().Get("watch") == "true" {
			f.serveWatch(t, w, r, source)
			return
		}
		f.lists.Add(1)
		items := []any{}
		version := "1"
		if source.kind == "Deployment" {
			phase := f.phase.Load()
			version = strconv.Itoa(int(phase)*10 + 1)
			items = append(items, watchFixtureObject("fixture-"+version, "uid-"+version, version, "work"))
		}
		writeWatchFixture(t, w, map[string]any{"kind": source.kind + "List", "apiVersion": source.version,
			"metadata": map[string]string{"resourceVersion": version}, "items": items})
		return
	}
	t.Error("subscription escaped its namespace")
	w.WriteHeader(http.StatusForbidden)
}

func (f *subscriptionFixture) serveWatch(t *testing.T, w http.ResponseWriter, r *http.Request, source collection) {
	t.Helper()
	query := r.URL.Query()
	if query.Get("allowWatchBookmarks") != "true" || query.Get("timeoutSeconds") != "5" {
		t.Error("watch protocol options missing")
	}
	version := query.Get("resourceVersion")
	if source.kind != "Deployment" {
		if version != "1" {
			t.Errorf("other collection cursor changed: %q", version)
		}
		return
	}
	send := func(event string, body any) { writeWatchFixture(t, w, map[string]any{"type": event, "object": body}) }
	switch f.phase.Load() {
	case 0:
		if version != "1" {
			t.Errorf("initial watch version %q", version)
		}
		send("MODIFIED", watchFixtureObject("fixture-1", "uid-1", "2", "work"))
		send("ADDED", watchFixtureObject("ephemeral", "ephemeral-uid", "3", "work"))
		send("DELETED", watchFixtureObject("ephemeral", "ephemeral-uid", "4", "work"))
		send("BOOKMARK", map[string]any{"metadata": map[string]string{"resourceVersion": "opaque+next/5"}})
		// After the complete events have been delivered, simulate the connection dropping midway through the next message.
		_, _ = fmt.Fprint(w, `{"type":"ADDED","object":`)
	case 1:
		switch version {
		case "opaque+next/5":
			w.WriteHeader(http.StatusGone)
		case "11":
			send("BOOKMARK", map[string]any{"metadata": map[string]string{"resourceVersion": "12"}})
		default:
			t.Errorf("HTTP 410 was not recovered from %q", version)
		}
	case 2:
		switch version {
		case "12":
			send("ADDED", watchFixtureObject(absentWorkloadFixture, "expired-uid", "13", "work"))
			send("ERROR", map[string]any{"kind": "Status", "code": 410, "reason": "Expired", "message": testToken})
		case "21":
			send("BOOKMARK", map[string]any{"metadata": map[string]string{"resourceVersion": "22"}})
		default:
			t.Errorf("in-stream 410 was not recovered from %q", version)
		}
	case 3:
		if version != "22" {
			t.Errorf("429 cursor = %q", version)
		}
		send("ERROR", map[string]any{"kind": "Status", "code": 429, "message": testToken,
			"details": map[string]int{"retryAfterSeconds": 27}})
	case 4:
		send("MODIFIED", watchFixtureObject("fixture-21", "uid-21", "23", "foreign"))
	}
}

func writeWatchFixture(t *testing.T, w http.ResponseWriter, value any) {
	t.Helper()
	if err := json.NewEncoder(w).Encode(value); err != nil {
		t.Error(err)
	}
}

func watchFixtureObject(name, uid, version, ns string) map[string]any {
	return map[string]any{"kind": "Deployment", "apiVersion": "apps/v1",
		"metadata": map[string]any{"name": name, "uid": uid, "namespace": ns, "resourceVersion": version,
			"annotations": map[string]string{"secret": testToken}}, "status": map[string]int{"readyReplicas": 0}}
}

func TestWatchResumesAndRelistsExpiredCollections(t *testing.T) {
	f := &subscriptionFixture{}
	cfg := fixtureConfig(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { f.serve(t, w, r) }))
	client, err := NewClient(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer client.CloseIdleConnections()
	base := provider.WorkloadObservation{}
	for phase, want := range []struct{ item, rv string }{{"fixture-1", "opaque+next/5"}, {"fixture-11", "12"}, {"fixture-21", "22"}} {
		f.phase.Store(int32(phase))
		got, err := client.ObserveWorkloads(t.Context(), base)
		if err != nil || len(got.Items) != 1 || len(got.Versions) != 5 ||
			got.Items[0].Name != want.item || got.Versions[0].Version != want.rv {
			t.Fatalf("phase %d got %+v error=%v", phase, got, err)
		}
		base = got
	}
	if f.lists.Load() != 7 {
		t.Fatalf("unaffected collections were re-listed: %d", f.lists.Load())
	}
	f.phase.Store(3)
	got, err := client.ObserveWorkloads(t.Context(), base)
	var failure *provider.Failure
	if got.Items != nil || !errors.As(err, &failure) || failure.Kind != provider.Throttled ||
		failure.RetryAfter != 27*time.Second || strings.Contains(err.Error(), testToken) {
		t.Fatalf("incorrect watch status mapping: %+v, error=%v", got, err)
	}
	f.phase.Store(4)
	if got, err := client.ObserveWorkloads(t.Context(), base); got.Items != nil || !provider.IsFailure(err, provider.InvalidResponse) {
		t.Fatalf("cross-namespace watch event accepted: %+v, error=%v", got, err)
	}
}

func TestWatchRelistsAfterInStreamInternalError(t *testing.T) {
	for _, tc := range []struct {
		name        string
		httpOnly    bool
		repeat      bool
		wantLists   int32
		wantWatches int32
	}{
		{name: "compaction-boundary", wantLists: 1, wantWatches: 2},
		{name: "one-relist", repeat: true, wantLists: 1, wantWatches: 2},
		{name: "http-500", httpOnly: true, wantWatches: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var lists, watches atomic.Int32
			source := workloadSource{"work", workloadCollections[0]}
			cfg := fixtureConfig(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				if r.URL.Query().Get("watch") != "true" {
					lists.Add(1)
					writeWatchFixture(t, w, map[string]any{"kind": "DeploymentList", "apiVersion": "apps/v1",
						"metadata": map[string]string{"resourceVersion": "5"},
						"items":    []any{watchFixtureObject("from-list", "fresh-uid", "5", "work")}})
					return
				}
				watches.Add(1)
				if tc.httpOnly {
					w.WriteHeader(http.StatusInternalServerError)
					return
				}
				if r.URL.Query().Get("resourceVersion") == "1" || tc.repeat {
					writeWatchFixture(t, w, map[string]any{"type": "ADDED",
						"object": watchFixtureObject("discarded-update", "partial-uid", "2", "work")})
					writeWatchFixture(t, w, map[string]any{"type": "ERROR", "object": map[string]any{"kind": "Status",
						"apiVersion": "v1", "code": 500, "reason": "InternalError", "message": testToken}})
				}
			}))
			client, err := NewClient(cfg)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(client.CloseIdleConnections)
			got, err := client.observeSource(t.Context(), source, collectionSnapshot{version: "1"}, newObservationBudget())
			if tc.httpOnly || tc.repeat {
				if !provider.IsFailure(err, provider.Transient) || got.version != "" || strings.Contains(err.Error(), testToken) {
					t.Fatalf("unrecoverable watch returned %+v, %v", got, err)
				}
			} else if err != nil || got.version != "5" || len(got.items) != 1 || got.items[0].Name != "from-list" {
				t.Fatalf("watch did not recover from the new list: %+v, %v", got, err)
			}
			if list, watch := lists.Load(), watches.Load(); list != tc.wantLists || watch != tc.wantWatches {
				t.Fatalf("list=%d watch=%d, want %d and %d", list, watch, tc.wantLists, tc.wantWatches)
			}
		})
	}
}

func TestWatchResumesAfterHTTP2StreamReset(t *testing.T) {
	for _, tc := range []struct {
		name     string
		progress bool
	}{{name: "after-complete-event", progress: true}, {name: "before-first-event"}} {
		t.Run(tc.name, func(t *testing.T) {
			source := workloadSource{"work", workloadCollections[0]}
			server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.ProtoMajor != 2 || r.URL.Path != source.path() {
					t.Errorf("unexpected watch protocol or path: %s %s", r.Proto, r.URL.Path)
				}
				w.Header().Set("Content-Type", "application/json")
				switch rv := r.URL.Query().Get("resourceVersion"); rv {
				case "1":
					if tc.progress {
						writeWatchFixture(t, w, map[string]any{"type": "ADDED",
							"object": watchFixtureObject("committed", "uid-committed", "2", "work")})
					}
					if err := http.NewResponseController(w).Flush(); err != nil {
						t.Error(err)
					}
					panic(http.ErrAbortHandler)
				case "2":
					writeWatchFixture(t, w, map[string]any{"type": "BOOKMARK",
						"object": map[string]any{"metadata": map[string]string{"resourceVersion": "3"}}})
				default:
					t.Errorf("unexpected resource version: %q", rv)
				}
			}))
			server.EnableHTTP2 = true
			server.StartTLS()
			t.Cleanup(server.Close)
			cert := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})
			client, err := NewClient(Config{Endpoint: server.URL, CA: string(cert), Token: testToken,
				IdentityNamespace: "anchor", IdentityUID: "anchor-fixture-uid", Namespaces: []string{"work"}})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(client.CloseIdleConnections)

			result, err := client.watch(t.Context(), source, collectionSnapshot{version: "1"}, nil)
			if !tc.progress {
				if !provider.IsFailure(err, provider.Transient) || result.version != "" {
					t.Fatalf("reset before a complete event returned version %q and error %v", result.version, err)
				}
				return
			}
			if err != nil || result.version != "2" || len(result.items) != 1 || result.items[0].Name != "committed" {
				t.Fatalf("reset discarded completed event: %+v %v", result, err)
			}
			resumed, err := client.watch(t.Context(), source, result, nil)
			if err != nil || resumed.version != "3" || len(resumed.items) != 1 || resumed.items[0].Name != result.items[0].Name {
				t.Fatalf("could not resume from checkpoint: %+v %v", resumed, err)
			}
		})
	}
}

func TestWatchRejectsMalformedOrOverBudgetSuffix(t *testing.T) {
	for _, tc := range []struct {
		name, suffix string
		bytes        int64
	}{
		{name: "malformed", suffix: "{bad}"},
		{name: "per-stream-limit", suffix: `{"type":"` + strings.Repeat("x", maxPageBytes)},
		{name: "shared-byte-limit", suffix: `{"type":"` + strings.Repeat("x", 500), bytes: 256},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := fixtureConfig(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				writeWatchFixture(t, w, map[string]any{"type": "BOOKMARK",
					"object": map[string]any{"metadata": map[string]string{"resourceVersion": "2"}}})
				_, _ = fmt.Fprint(w, tc.suffix)
			}))
			client, err := NewClient(cfg)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(client.CloseIdleConnections)
			budget := newObservationBudget()
			if tc.bytes != 0 {
				budget.bytes.Store(tc.bytes)
			}
			result, err := client.watch(t.Context(), workloadSource{"work", workloadCollections[0]}, collectionSnapshot{version: "1"}, budget)
			if !provider.IsFailure(err, provider.InvalidResponse) || result.version != "" {
				t.Fatalf("invalid suffix advanced checkpoint to %q: %v", result.version, err)
			}
		})
	}
}

func TestWatchVerifiesCompressedBodyBeforeAdvancing(t *testing.T) {
	for _, tc := range []struct {
		name        string
		messages    int
		truncate    bool
		badChecksum bool
		excessBytes bool
		want        string
	}{
		{name: "complete", messages: 1, want: "2"},
		{name: "truncated-footer", messages: 1, truncate: true},
		{name: "bad-checksum", messages: 1, badChecksum: true},
		{name: "complete-at-cap", messages: maxWatchEvents + 1, want: strconv.Itoa(maxWatchEvents + 1)},
		{name: "truncated-after-cap", messages: maxWatchEvents + 1, truncate: true},
		{name: "bad-checksum-after-cap", messages: maxWatchEvents + 1, badChecksum: true},
		{name: "over-budget-after-cap", messages: maxWatchEvents + 1, excessBytes: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var compressed bytes.Buffer
			writer := gzip.NewWriter(&compressed)
			for i := range tc.messages {
				if err := json.NewEncoder(writer).Encode(map[string]any{"type": "BOOKMARK",
					"object": map[string]any{"metadata": map[string]string{"resourceVersion": strconv.Itoa(i + 2)}}}); err != nil {
					t.Fatal(err)
				}
			}
			if tc.excessBytes {
				if _, err := writer.Write([]byte(strings.Repeat(" ", maxPageBytes))); err != nil {
					t.Fatal(err)
				}
			}
			if err := writer.Close(); err != nil {
				t.Fatal(err)
			}
			body := compressed.Bytes()
			if tc.truncate {
				body = body[:len(body)-1]
			}
			if tc.badChecksum {
				body[len(body)-8] ^= 1
			}
			cfg := fixtureConfig(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Accept-Encoding") != "gzip" {
					t.Error("watch did not negotiate gzip")
				}
				w.Header().Set("Content-Type", "application/json")
				w.Header().Set("Content-Encoding", "gzip")
				if _, err := w.Write(body); err != nil {
					t.Error(err)
				}
			}))
			client, err := NewClient(cfg)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(client.CloseIdleConnections)
			result, err := client.watch(t.Context(), workloadSource{"work", workloadCollections[0]},
				collectionSnapshot{version: "1"}, newObservationBudget())
			if tc.want == "" {
				if !provider.IsFailure(err, provider.InvalidResponse) || result.version != "" {
					t.Fatalf("unverified gzip body advanced checkpoint to %q: %v", result.version, err)
				}
			} else if err != nil || result.version != tc.want {
				t.Fatalf("verified gzip body advanced checkpoint to %q, want %q: %v", result.version, tc.want, err)
			}
		})
	}
}

func TestWatchBindingDetectsCredentialAndScopeChanges(t *testing.T) {
	cfg := fixtureConfig(t, http.NotFoundHandler())
	cfg.Namespaces = []string{"work", "shared"}
	first, err := NewClient(cfg)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Namespaces = []string{"shared", "work"}
	sameScope, err := NewClient(cfg)
	if err != nil || first.ObservationBinding() != sameScope.ObservationBinding() {
		t.Fatal("the same collection set and credential lost their checkpoint")
	}
	cfg.Token = "rotated-fixture-token"
	second, err := NewClient(cfg)
	if err != nil || first.ObservationBinding() == second.ObservationBinding() {
		t.Fatal("a different collector credential reused a checkpoint")
	}
	cfg.Token = testToken
	cfg.Namespaces = []string{"different"}
	third, err := NewClient(cfg)
	if err != nil || first.ObservationBinding() == third.ObservationBinding() {
		t.Fatal("scope change reused a checkpoint")
	}
}
