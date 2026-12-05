package kubernetes

import (
	"context"
	"encoding/json"
	"encoding/pem"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"testing"

	"with-cloud-manager/internal/provider"
)

const (
	suspensionTestVersion = "v1.34.11+k3s1"
	suspensionReadToken   = "fixture-cronjob-reader"
	suspensionWriteToken  = "fixture-cronjob-writer"
	suspensionTestPath    = "/apis/batch/v1/namespaces/dev/cronjobs/report"
)

func TestAcceptanceCronJobSuspensionConvergence(t *testing.T) {
	fixture := &cronSuspensionFixture{version: suspensionTestVersion, generation: 4, revision: 20, drop: true}
	cfg := fixture.config(t)
	client := suspensionTestClient(t, cfg, suspensionWriteToken)
	observer, err := NewCronJobSuspensionClient(cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(observer.CloseIdleConnections)
	ctx := t.Context()
	change := provider.CronJobSuspensionChange{UID: "cron-uid", Namespace: "dev", Name: "report", Generation: 4, Suspended: true}
	dispatch := provider.WorkloadDispatch{KubernetesVersion: suspensionTestVersion, BeforeWrite: func(context.Context) error { return nil }}
	if state, err := observer.ObserveCronJobSuspension(ctx, change, "pause-1"); state != provider.ActionPending || err != nil {
		t.Fatalf("initial observation: %q, %v", state, err)
	}
	if _, err := observer.PrepareCronJobSuspension(ctx, change, "pause-1", dispatch); !provider.IsFailure(err, provider.Unsupported) {
		t.Fatalf("read-only client can prepare writes: %v", err)
	}
	apply, err := client.PrepareCronJobSuspension(ctx, change, "pause-1", dispatch)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := apply(ctx); !provider.IsFailure(err, provider.OutcomeUnknown) {
		t.Fatalf("lost receipt should require observation: %v", err)
	}
	if _, err := apply(ctx); !provider.IsFailure(err, provider.PreconditionFailed) {
		t.Fatalf("a dispatched patch could be replayed: %v", err)
	}
	if state, err := observer.ObserveCronJobSuspension(ctx, change, "pause-1"); state != provider.ActionSucceeded || err != nil {
		t.Fatalf("could not reconcile pause: %q, %v", state, err)
	}
	if _, err := observer.ObserveCronJobSuspension(ctx, change, "foreign-operation"); !provider.IsFailure(err, provider.PreconditionFailed) {
		t.Fatalf("accepted another writer's operation marker: %v", err)
	}
	fixture.mu.Lock()
	fixture.drop = false
	fixture.mu.Unlock()
	change.Generation, change.Suspended = 5, false
	apply, err = client.PrepareCronJobSuspension(ctx, change, "resume-1", dispatch)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := apply(ctx); err != nil {
		t.Fatal(err)
	}
	if state, err := observer.ObserveCronJobSuspension(ctx, change, "resume-1"); state != provider.ActionSucceeded || err != nil {
		t.Fatalf("could not reconcile resume: %q, %v", state, err)
	}
	fixture.mu.Lock()
	defer fixture.mu.Unlock()
	if fixture.patches != 2 || fixture.suspended || fixture.generation != 6 {
		t.Fatalf("unexpected final state: patches=%d, suspended=%t, generation=%d", fixture.patches, fixture.suspended, fixture.generation)
	}
}

func TestAcceptanceCronJobSuspensionDispatchFences(t *testing.T) {
	fixture := &cronSuspensionFixture{version: suspensionTestVersion, generation: 4, revision: 20}
	cfg := fixture.config(t)
	if _, err := NewCronJobSuspensionClient(cfg, &CronJobSuspensionWriter{Token: suspensionReadToken, Namespaces: []string{"dev"}}); !provider.IsFailure(err, provider.Unauthorized) {
		t.Fatalf("shared credentials accepted: %v", err)
	}
	if _, err := NewCronJobSuspensionClient(cfg, &CronJobSuspensionWriter{Token: suspensionWriteToken, Namespaces: []string{"outside"}}); !provider.IsFailure(err, provider.Unauthorized) {
		t.Fatalf("writer widened namespace permissions: %v", err)
	}
	client := suspensionTestClient(t, cfg, suspensionWriteToken)
	ctx := t.Context()
	change := provider.CronJobSuspensionChange{UID: "cron-uid", Namespace: "dev", Name: "report", Generation: 4, Suspended: true}
	denied := errors.New("fixture revoked approval")
	guardCalls := 0
	dispatch := provider.WorkloadDispatch{KubernetesVersion: suspensionTestVersion, BeforeWrite: func(context.Context) error {
		guardCalls++
		return denied
	}}
	replaced, stale := change, change
	replaced.UID, stale.Generation = "another-uid", 3
	for _, invalid := range []provider.CronJobSuspensionChange{replaced, stale} {
		if _, err := client.PrepareCronJobSuspension(ctx, invalid, "pause-1", dispatch); !provider.IsFailure(err, provider.PreconditionFailed) {
			t.Fatalf("stale or replaced CronJob accepted: %v", err)
		}
	}
	prepare := func() func(context.Context) (string, error) {
		t.Helper()
		apply, err := client.PrepareCronJobSuspension(ctx, change, "pause-1", dispatch)
		if err != nil {
			t.Fatal(err)
		}
		return apply
	}
	apply := prepare()
	fixture.mu.Lock()
	fixture.version = "v1.34.12+k3s1"
	fixture.mu.Unlock()
	if _, err := apply(ctx); !provider.IsFailure(err, provider.PreconditionFailed) || guardCalls != 0 {
		t.Fatalf("version drift reached authorization or write: %v, calls %d", err, guardCalls)
	}
	fixture.mu.Lock()
	fixture.version = suspensionTestVersion
	fixture.mu.Unlock()
	if _, err := prepare()(ctx); !errors.Is(err, denied) || guardCalls != 1 {
		t.Fatalf("revoked approval reached write: %v, calls %d", err, guardCalls)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := prepare()(cancelled); !errors.Is(err, context.Canceled) || guardCalls != 1 {
		t.Fatalf("cancelled dispatch proceeded: %v, calls %d", err, guardCalls)
	}
	dispatch.BeforeWrite = func(context.Context) error { return nil }
	apply = prepare()
	fixture.mu.Lock()
	fixture.revision++
	fixture.mu.Unlock()
	if _, err := apply(ctx); !provider.IsFailure(err, provider.PreconditionFailed) {
		t.Fatalf("resourceVersion race was not rejected: %v", err)
	}
	fixture.mu.Lock()
	defer fixture.mu.Unlock()
	if fixture.patches != 1 || fixture.suspended || fixture.generation != 4 {
		t.Fatal("an unauthorized or stale patch changed the CronJob")
	}
}

func suspensionTestClient(t *testing.T, cfg Config, token string) *CronJobSuspensionClient {
	t.Helper()
	client, err := NewCronJobSuspensionClient(cfg, &CronJobSuspensionWriter{Token: token, Namespaces: []string{"dev"}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(client.CloseIdleConnections)
	return client
}

type cronSuspensionFixture struct {
	mu                            sync.Mutex
	generation, revision, patches int
	version, operation            string
	suspended, drop               bool
}

func (f *cronSuspensionFixture) config(t *testing.T) Config {
	t.Helper()
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { f.serve(t, w, r) }))
	t.Cleanup(server.Close)
	ca := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})
	return Config{Endpoint: server.URL, CA: string(ca), Token: suspensionReadToken, IdentityNamespace: "anchor",
		IdentityUID: "anchor-uid", Namespaces: []string{"dev"}}
}

func (f *cronSuspensionFixture) serve(t *testing.T, w http.ResponseWriter, r *http.Request) {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	auth := r.Header.Get("Authorization")
	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/version" && auth == "Bearer "+suspensionReadToken:
		writeNodeFixture(t, w, map[string]string{"gitVersion": f.version})
		return
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/namespaces/anchor" &&
		(auth == "Bearer "+suspensionReadToken || auth == "Bearer "+suspensionWriteToken):
		writeNodeFixture(t, w, map[string]any{"apiVersion": "v1", "kind": "Namespace",
			"metadata": map[string]string{"name": "anchor", "uid": "anchor-uid"}})
		return
	case r.Method == http.MethodPatch && r.URL.Path == suspensionTestPath && auth == "Bearer "+suspensionWriteToken:
		f.patches++
		var patch struct {
			Metadata nodePatchMetadata `json:"metadata"`
			Spec     struct {
				Suspend *bool `json:"suspend"`
			} `json:"spec"`
		}
		decoder := json.NewDecoder(r.Body)
		decoder.DisallowUnknownFields()
		if r.Header.Get("Content-Type") != mergePatchJSON || decoder.Decode(&patch) != nil ||
			patch.Metadata.UID != "cron-uid" || patch.Metadata.Annotations[cronJobSuspensionAnnotation] == "" || patch.Spec.Suspend == nil {
			t.Error("unexpected suspension patch")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if patch.Metadata.ResourceVersion != strconv.Itoa(f.revision) {
			w.WriteHeader(http.StatusConflict)
			return
		}
		f.suspended, f.operation = *patch.Spec.Suspend, patch.Metadata.Annotations[cronJobSuspensionAnnotation]
		f.generation++
		f.revision++
		if f.drop {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
	case r.Method == http.MethodGet && r.URL.Path == suspensionTestPath && auth == "Bearer "+suspensionReadToken:
	default:
		t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
		w.WriteHeader(http.StatusForbidden)
		return
	}
	writeNodeFixture(t, w, map[string]any{"apiVersion": "batch/v1", "kind": "CronJob",
		"metadata": map[string]any{"uid": "cron-uid", "namespace": "dev", "name": "report",
			"resourceVersion": strconv.Itoa(f.revision), "generation": f.generation,
			"annotations": map[string]string{cronJobSuspensionAnnotation: f.operation}},
		"spec": map[string]bool{"suspend": f.suspended}})
}
