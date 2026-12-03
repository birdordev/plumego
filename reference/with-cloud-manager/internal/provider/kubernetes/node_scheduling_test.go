package kubernetes

import (
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"with-cloud-manager/internal/provider"
)

const testNodeReadToken = "fixture-node-reader"
const testNodeWriteToken = "fixture-node-writer"

func TestNodeSchedulingConvergenceAfterLostResponse(t *testing.T) {
	fixture := nodeWriteFixture{ready: "True", dropResponse: true}
	config := fixture.config(t)
	client := newNodeSchedulingTestClient(t, config)
	change := provider.NodeSchedulingChange{UID: "node-uid", Name: "dev-node", Unschedulable: true}
	apply, err := client.PrepareNodeScheduling(t.Context(), change, "cordon-operation")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := apply(t.Context()); !provider.IsFailure(err, provider.OutcomeUnknown) {
		t.Fatalf("missing outcome classification: %v", err)
	}
	if _, err := apply(t.Context()); !provider.IsFailure(err, provider.PreconditionFailed) {
		t.Fatalf("duplicate dispatch returned %v", err)
	}
	observer, err := NewNodeSchedulingClient(config, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer observer.CloseIdleConnections()
	if _, err := observer.PrepareNodeScheduling(t.Context(), change, "cordon-operation"); !provider.IsFailure(err, provider.Unsupported) {
		t.Fatalf("observer can prepare a mutation: %v", err)
	}
	assertNodeObservation(t, observer, change, "other-operation", provider.ActionPending)
	assertNodeObservation(t, observer, change, "cordon-operation", provider.ActionSucceeded)

	fixture.mu.Lock()
	fixture.dropResponse = false
	fixture.mu.Unlock()
	change.Unschedulable = false
	apply, err = client.PrepareNodeScheduling(t.Context(), change, "uncordon-operation")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := apply(t.Context()); err != nil {
		t.Fatal(err)
	}
	assertNodeObservation(t, observer, change, "uncordon-operation", provider.ActionSucceeded)
	fixture.mu.Lock()
	fixture.wrongAnchor = true
	fixture.mu.Unlock()
	if _, err := observer.ObserveNodeScheduling(t.Context(), change, "uncordon-operation"); !provider.IsFailure(err, provider.Unauthorized) {
		t.Fatalf("observer accepted a different site: %v", err)
	}
	fixture.mu.Lock()
	defer fixture.mu.Unlock()
	if fixture.writes != 2 {
		t.Fatalf("expected one patch per operation, got %d", fixture.writes)
	}
}

func TestNodeSchedulingChecksTargetAndVersion(t *testing.T) {
	fixture := nodeWriteFixture{ready: "True"}
	config := fixture.config(t)
	client := newNodeSchedulingTestClient(t, config)
	testCases := []struct {
		name string
		uid  string
		kind provider.FailureKind
	}{
		{name: "other-node", uid: "node-uid", kind: provider.Unauthorized},
		{name: "dev-node", uid: "recreated-uid", kind: provider.PreconditionFailed},
		{name: "dev-node/../../pods", uid: "node-uid", kind: provider.Unauthorized},
	}
	for _, test := range testCases {
		t.Run(test.name+"-"+test.uid, func(t *testing.T) {
			_, err := client.PrepareNodeScheduling(t.Context(), provider.NodeSchedulingChange{
				UID: test.uid, Name: test.name, Unschedulable: true,
			}, "operation")
			if !provider.IsFailure(err, test.kind) {
				t.Fatalf("invalid target returned %v", err)
			}
		})
	}
	if _, err := NewNodeSchedulingClient(config, &NodeSchedulingWriter{Token: config.Token, Names: []string{"dev-node"}}); err == nil {
		t.Fatal("the reader token was accepted for writes")
	}
	change := provider.NodeSchedulingChange{UID: "node-uid", Name: "dev-node", Unschedulable: true}
	apply, err := client.PrepareNodeScheduling(t.Context(), change, "stale-operation")
	if err != nil {
		t.Fatal(err)
	}
	fixture.mu.Lock()
	fixture.versionAdvanced = true
	fixture.mu.Unlock()
	if _, err := apply(t.Context()); !provider.IsFailure(err, provider.PreconditionFailed) {
		t.Fatalf("stale version wasn't rejected: %v", err)
	}
	assertNodeObservation(t, client, change, "stale-operation", provider.ActionPending)

	fixture.mu.Lock()
	fixture.ready, fixture.cordoned = "False", true
	fixture.mu.Unlock()
	change.Unschedulable = false
	if _, err := client.PrepareNodeScheduling(t.Context(), change, "unsafe-operation"); !provider.IsFailure(err, provider.PreconditionFailed) {
		t.Fatalf("unready node reopened for scheduling: %v", err)
	}
	fixture.mu.Lock()
	defer fixture.mu.Unlock()
	if fixture.writes != 1 || !fixture.cordoned {
		t.Fatalf("unexpected node mutations: %d", fixture.writes)
	}
}

func assertNodeObservation(t *testing.T, client *NodeSchedulingClient, change provider.NodeSchedulingChange, id string, want provider.ActionResult) {
	t.Helper()
	if result, err := client.ObserveNodeScheduling(t.Context(), change, id); err != nil || result != want {
		t.Fatalf("observation = %q, %v; want %q", result, err, want)
	}
}

func newNodeSchedulingTestClient(t *testing.T, config Config) *NodeSchedulingClient {
	t.Helper()
	client, err := NewNodeSchedulingClient(config, &NodeSchedulingWriter{Token: testNodeWriteToken, Names: []string{"dev-node"}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(client.CloseIdleConnections)
	return client
}

type nodeWriteFixture struct {
	mu               sync.Mutex
	ready, operation string
	cordoned         bool
	dropResponse     bool
	versionAdvanced  bool
	wrongAnchor      bool
	writes           int
}

func (f *nodeWriteFixture) config(t *testing.T) Config {
	t.Helper()
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.serve(t, w, r)
	}))
	t.Cleanup(server.Close)
	ca := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})
	return Config{Endpoint: server.URL, CA: string(ca), Token: testNodeReadToken,
		IdentityNamespace: "anchor", IdentityUID: "anchor-uid", Namespaces: []string{"dev"}}
}

func (f *nodeWriteFixture) serve(t *testing.T, w http.ResponseWriter, r *http.Request) {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	auth := r.Header.Get("Authorization")
	if r.Method == http.MethodGet && r.URL.Path == "/api/v1/namespaces/anchor" {
		if auth != "Bearer "+testNodeReadToken && auth != "Bearer "+testNodeWriteToken {
			t.Error("unexpected anchor credential")
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		uid := "anchor-uid"
		if f.wrongAnchor {
			uid = "foreign-uid"
		}
		writeNodeFixture(t, w, map[string]any{"apiVersion": "v1", "kind": "Namespace",
			"metadata": map[string]string{"name": "anchor", "uid": uid}})
		return
	}
	if r.URL.Path != "/api/v1/nodes/dev-node" {
		t.Error("request escaped the approved node")
		w.WriteHeader(http.StatusNotFound)
		return
	}
	switch {
	case r.Method == http.MethodGet && auth == "Bearer "+testNodeReadToken:
	case r.Method == http.MethodPatch && auth == "Bearer "+testNodeWriteToken:
		if !f.apply(t, w, r) {
			return
		}
	default:
		t.Error("unexpected node method or credential")
		w.WriteHeader(http.StatusForbidden)
		return
	}
	writeNodeFixture(t, w, map[string]any{"apiVersion": "v1", "kind": "Node",
		"metadata": nodePatchMetadata{UID: "node-uid", Name: "dev-node", ResourceVersion: f.version(),
			Annotations: map[string]string{nodeSchedulingAnnotation: f.operation}},
		"spec":   map[string]bool{"unschedulable": f.cordoned},
		"status": map[string]any{"conditions": []map[string]string{{"type": "Ready", "status": f.ready}}},
	})
}

type nodePatchMetadata struct {
	UID             string            `json:"uid"`
	Name            string            `json:"name,omitempty"`
	ResourceVersion string            `json:"resourceVersion"`
	Annotations     map[string]string `json:"annotations"`
}

func (f *nodeWriteFixture) apply(t *testing.T, w http.ResponseWriter, r *http.Request) bool {
	t.Helper()
	var patch struct {
		Metadata nodePatchMetadata `json:"metadata"`
		Spec     map[string]bool   `json:"spec"`
	}
	f.writes++
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if r.Header.Get("Content-Type") != mergePatchJSON || decoder.Decode(&patch) != nil || patch.Metadata.UID != "node-uid" ||
		len(patch.Spec) != 1 || len(patch.Metadata.Annotations) != 1 || patch.Metadata.Annotations[nodeSchedulingAnnotation] == "" {
		t.Error("invalid conditional scheduling patch")
		w.WriteHeader(http.StatusBadRequest)
		return false
	}
	if patch.Metadata.ResourceVersion != f.version() {
		w.WriteHeader(http.StatusConflict)
		return false
	}
	f.cordoned = patch.Spec["unschedulable"]
	f.operation = patch.Metadata.Annotations[nodeSchedulingAnnotation]
	f.versionAdvanced = true
	if f.dropResponse {
		conn, _, err := http.NewResponseController(w).Hijack()
		if err != nil {
			t.Error(err)
			return false
		}
		if err := conn.Close(); err != nil {
			t.Error(err)
		}
		return false
	}
	return true
}

func (f *nodeWriteFixture) version() string {
	if f.operation == "uncordon-operation" {
		return "202"
	}
	if f.versionAdvanced {
		return "201"
	}
	return "200"
}

func writeNodeFixture(t *testing.T, w http.ResponseWriter, body any) {
	t.Helper()
	if err := json.NewEncoder(w).Encode(body); err != nil {
		t.Error(err)
	}
}
