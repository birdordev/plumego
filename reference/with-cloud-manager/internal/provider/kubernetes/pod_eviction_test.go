package kubernetes

import (
	"context"
	"encoding/json"
	"encoding/pem"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"with-cloud-manager/internal/provider"
)

const evictionReadBearer = "fixture-drain-reader"
const evictionWriteBearer = "fixture-eviction-writer"

func TestPodEvictionReconcilesLostResponseByOriginalUID(t *testing.T) {
	fixture := &podEvictionFixture{cordoned: true, dropReceipt: true}
	config := fixture.config(t)
	writer := newPodEvictionTestClient(t, config)
	target := podEvictionTestTarget()
	send, err := writer.PreparePodEviction(t.Context(), target, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := send(t.Context()); !provider.IsFailure(err, provider.OutcomeUnknown) || errors.Is(err, provider.ErrPodEvictionNotSent) {
		t.Fatalf("lost eviction receipt = %v", err)
	}
	if err := send(t.Context()); !provider.IsFailure(err, provider.PreconditionFailed) || errors.Is(err, provider.ErrPodEvictionNotSent) {
		t.Fatalf("duplicate callback result = %v", err)
	}
	observer, err := NewPodEvictionClient(config, "development", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer observer.CloseIdleConnections()
	if _, err := observer.PreparePodEviction(t.Context(), target, nil); !provider.IsFailure(err, provider.Unsupported) {
		t.Fatalf("observer can prepare a write: %v", err)
	}
	assertPodEvictionState(t, observer, target, provider.EvictionPodTerminating)
	fixture.update(func(f *podEvictionFixture) {
		f.podUID, f.terminating = "replacement-uid", false
	})
	assertPodEvictionState(t, observer, target, provider.EvictionPodAbsent)
	if _, err := writer.PreparePodEviction(t.Context(), target, nil); !provider.IsFailure(err, provider.PreconditionFailed) {
		t.Fatalf("recreated Pod was targeted: %v", err)
	}
	fixture.assertWrites(t, 1)
}

func TestPodEvictionPreservesAPIOutcome(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		want   provider.FailureKind
	}{
		{name: "Status success", status: http.StatusOK},
		{name: "Eviction created", status: http.StatusCreated},
		{name: "PodDisruptionBudget wait", status: http.StatusTooManyRequests, want: provider.Throttled},
		{name: "resource version rejected", status: http.StatusConflict, want: provider.PreconditionFailed},
		{name: "authorization revoked", status: http.StatusForbidden, want: provider.Unauthorized},
		{name: "server error", status: http.StatusInternalServerError, want: provider.OutcomeUnknown},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fixture := &podEvictionFixture{cordoned: true, status: tc.status}
			client := newPodEvictionTestClient(t, fixture.config(t))
			target := podEvictionTestTarget()
			send, err := client.PreparePodEviction(t.Context(), target, nil)
			if err != nil {
				t.Fatal(err)
			}
			err = send(t.Context())
			if errors.Is(err, provider.ErrPodEvictionNotSent) {
				t.Fatalf("API response was classified as unsent: %v", err)
			}
			if tc.want == "" {
				if err != nil {
					t.Fatal(err)
				}
				fixture.update(func(f *podEvictionFixture) { f.absent = true })
				assertPodEvictionState(t, client, target, provider.EvictionPodAbsent)
			} else if !provider.IsFailure(err, tc.want) {
				t.Fatalf("eviction result = %v, want %s", err, tc.want)
			}
			if tc.status == http.StatusTooManyRequests {
				var failure *provider.Failure
				if !errors.As(err, &failure) || failure.RetryAfter != 13*time.Second {
					t.Fatalf("retry budget was lost: %+v", failure)
				}
				assertPodEvictionState(t, client, target, provider.EvictionPodPresent)
			}
			fixture.assertWrites(t, 1)
		})
	}
}

func TestPodEvictionChecksOwnersScopesAndNodeState(t *testing.T) {
	fixture := &podEvictionFixture{cordoned: true}
	config := fixture.config(t)
	client := newPodEvictionTestClient(t, config)
	target := podEvictionTestTarget()
	foreign := target
	foreign.Namespace = "foreign"
	if _, err := client.PreparePodEviction(t.Context(), foreign, nil); !provider.IsFailure(err, provider.Unauthorized) {
		t.Fatalf("out-of-scope namespace accepted: %v", err)
	}
	foreign = target
	foreign.Node.Name = "other-node"
	if _, err := client.PreparePodEviction(t.Context(), foreign, nil); !provider.IsFailure(err, provider.Unauthorized) {
		t.Fatalf("out-of-scope node accepted: %v", err)
	}
	if _, err := NewPodEvictionClient(config, "development", &PodEvictionWriter{
		Token: evictionReadBearer, Namespaces: []string{"dev"}, Nodes: []string{"dev-node"},
	}); !provider.IsFailure(err, provider.Unauthorized) {
		t.Fatalf("reader credential accepted for write: %v", err)
	}
	fixture.update(func(f *podEvictionFixture) { f.ownerUID = "copied-owner" })
	if _, err := client.PreparePodEviction(t.Context(), target, nil); !provider.IsFailure(err, provider.PreconditionFailed) {
		t.Fatalf("different owner UID accepted: %v", err)
	}
	fixture.update(func(f *podEvictionFixture) { f.ownerUID = "" })
	fixture.update(func(f *podEvictionFixture) { f.ephemeral = true })
	if _, err := client.PreparePodEviction(t.Context(), target, nil); !provider.IsFailure(err, provider.PreconditionFailed) {
		t.Fatalf("Pod-scoped ephemeral storage was not protected: %v", err)
	}
	fixture.update(func(f *podEvictionFixture) { f.ephemeral = false })
	canceledSend, err := client.PreparePodEviction(t.Context(), target, nil)
	if err != nil {
		t.Fatal(err)
	}
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	if err := canceledSend(canceled); !errors.Is(err, context.Canceled) || !errors.Is(err, provider.ErrPodEvictionNotSent) {
		t.Fatalf("canceled eviction = %v", err)
	}
	send, err := client.PreparePodEviction(t.Context(), target, nil)
	if err != nil {
		t.Fatal(err)
	}
	fixture.update(func(f *podEvictionFixture) { f.cordoned = false })
	if err := send(t.Context()); !provider.IsFailure(err, provider.PreconditionFailed) || !errors.Is(err, provider.ErrPodEvictionNotSent) {
		t.Fatalf("uncordoned node allowed eviction: %v", err)
	}
	fixture.assertWrites(t, 0)
}

func TestPodEvictionChecksAcceptedVersionBeforeWrite(t *testing.T) {
	const accepted = "v1.31.4+k3s1"
	fixture := &podEvictionFixture{cordoned: true, gitVersion: accepted}
	client := newPodEvictionTestClient(t, fixture.config(t))
	target := podEvictionTestTarget()
	target.KubernetesVersion = accepted
	send, err := client.PreparePodEviction(t.Context(), target, nil)
	if err != nil {
		t.Fatal(err)
	}
	fixture.update(func(f *podEvictionFixture) { f.gitVersion = "v1.32.0+k3s1" })
	if err := send(t.Context()); !provider.IsFailure(err, provider.PreconditionFailed) || !errors.Is(err, provider.ErrPodEvictionNotSent) {
		t.Fatalf("eviction accepted an unapproved cluster version: %v", err)
	}
	fixture.assertWrites(t, 0)
}

func podEvictionTestTarget() provider.PodEvictionTarget {
	return provider.PodEvictionTarget{Node: provider.NodeDrainTarget{UID: "node-uid", Name: "dev-node"},
		Namespace: "dev", Name: "app-a", UID: "selected-uid"}
}

func assertPodEvictionState(t *testing.T, client *PodEvictionClient, target provider.PodEvictionTarget, want provider.PodEvictionObservation) {
	t.Helper()
	got, err := client.ObservePodEviction(t.Context(), target)
	if err != nil || got != want {
		t.Fatalf("eviction observation = %q, %v; want %q", got, err, want)
	}
}

func newPodEvictionTestClient(t *testing.T, config Config) *PodEvictionClient {
	t.Helper()
	client, err := NewPodEvictionClient(config, "development", &PodEvictionWriter{
		Token: evictionWriteBearer, Namespaces: []string{"dev"}, Nodes: []string{"dev-node"},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(client.CloseIdleConnections)
	return client
}

type podEvictionFixture struct {
	mu                    sync.Mutex
	cordoned, dropReceipt bool
	terminating, absent   bool
	ephemeral             bool
	podUID, ownerUID      string
	gitVersion            string
	writes, status        int
}

func (f *podEvictionFixture) update(apply func(*podEvictionFixture)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	apply(f)
}

func (f *podEvictionFixture) assertWrites(t *testing.T, want int) {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.writes != want {
		t.Fatalf("eviction POST count = %d, want %d", f.writes, want)
	}
}

func (f *podEvictionFixture) config(t *testing.T) Config {
	t.Helper()
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.serve(t, w, r)
	}))
	t.Cleanup(server.Close)
	ca := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})
	return Config{Endpoint: server.URL, CA: string(ca), Token: evictionReadBearer,
		IdentityNamespace: "anchor", IdentityUID: "anchor-uid", Namespaces: []string{"dev"}}
}

func (f *podEvictionFixture) serve(t *testing.T, w http.ResponseWriter, r *http.Request) {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	reader := r.Header.Get("Authorization") == "Bearer "+evictionReadBearer
	writer := r.Header.Get("Authorization") == "Bearer "+evictionWriteBearer
	switch {
	case r.Method == http.MethodGet && reader && r.URL.Path == "/version":
		writeNodeFixture(t, w, map[string]string{"gitVersion": f.gitVersion})
	case r.Method == http.MethodGet && (reader || writer) && r.URL.Path == "/api/v1/namespaces/anchor":
		writeNodeFixture(t, w, map[string]any{"kind": "Namespace", "apiVersion": "v1",
			"metadata": map[string]string{"name": "anchor", "uid": "anchor-uid"}})
	case r.Method == http.MethodGet && reader && r.URL.Path == "/api/v1/nodes/dev-node":
		writeNodeFixture(t, w, map[string]any{"kind": "Node", "apiVersion": "v1",
			"metadata": map[string]string{"name": "dev-node", "uid": "node-uid", "resourceVersion": "10"},
			"spec":     map[string]bool{"unschedulable": f.cordoned}})
	case r.Method == http.MethodGet && reader && r.URL.Path == "/api/v1/namespaces/dev/pods/app-a":
		if f.absent {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		writeNodeFixture(t, w, f.pod())
	case r.Method == http.MethodGet && reader && r.URL.Path == "/apis/apps/v1/namespaces/dev/replicasets/app":
		uid := f.ownerUID
		if uid == "" {
			uid = "owner-uid"
		}
		writeNodeFixture(t, w, map[string]any{"kind": "ReplicaSet", "apiVersion": "apps/v1",
			"metadata": map[string]string{"namespace": "dev", "name": "app", "uid": uid}})
	case r.Method == http.MethodPost && writer && r.URL.Path == "/api/v1/namespaces/dev/pods/app-a/eviction":
		f.evict(t, w, r)
	default:
		t.Error("unexpected eviction test endpoint, method, or credential")
		w.WriteHeader(http.StatusForbidden)
	}
}

func (f *podEvictionFixture) pod() map[string]any {
	uid := f.podUID
	if uid == "" {
		uid = "selected-uid"
	}
	meta := map[string]any{"namespace": "dev", "name": "app-a", "uid": uid, "resourceVersion": "65",
		"ownerReferences": []drainOwnerReference{{UID: "owner-uid", Name: "app", Kind: "ReplicaSet", APIVersion: "apps/v1", Controller: true}}}
	if f.terminating {
		meta["deletionTimestamp"] = "2026-01-01T00:00:00Z"
	}
	spec := map[string]any{"nodeName": "dev-node"}
	if f.ephemeral {
		spec["volumes"] = []map[string]any{{"name": "ephemeral-data", "ephemeral": map[string]any{}}}
	}
	return map[string]any{"kind": "Pod", "apiVersion": "v1", "metadata": meta, "spec": spec}
}

func (f *podEvictionFixture) evict(t *testing.T, w http.ResponseWriter, r *http.Request) {
	t.Helper()
	f.writes++
	var body struct {
		typeMeta
		Metadata struct {
			Namespace string `json:"namespace"`
			Name      string `json:"name"`
		} `json:"metadata"`
		DeleteOptions struct {
			Preconditions map[string]string `json:"preconditions"`
		} `json:"deleteOptions"`
	}
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if r.URL.RawQuery != "" || decoder.Decode(&body) != nil || body.Kind != "Eviction" || body.Version != "policy/v1" ||
		body.Metadata.Namespace != "dev" || body.Metadata.Name != "app-a" || len(body.DeleteOptions.Preconditions) != 2 ||
		body.DeleteOptions.Preconditions["uid"] != "selected-uid" || body.DeleteOptions.Preconditions["resourceVersion"] != "65" {
		t.Error("unsafe or unbound eviction request")
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	if f.dropReceipt {
		f.terminating = true
		conn, _, err := http.NewResponseController(w).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		if err := conn.Close(); err != nil {
			t.Error(err)
		}
		return
	}
	switch f.status {
	case http.StatusOK:
		f.terminating = true
		writeNodeFixture(t, w, map[string]string{"kind": "Status", "apiVersion": "v1", "status": "Success"})
	case http.StatusCreated:
		f.terminating = true
		w.WriteHeader(f.status)
		writeNodeFixture(t, w, map[string]any{"kind": "Eviction", "apiVersion": "policy/v1",
			"metadata": map[string]string{"namespace": "dev", "name": "app-a"}})
	case http.StatusTooManyRequests:
		w.Header().Set("Retry-After", "13")
		w.WriteHeader(f.status)
	default:
		w.WriteHeader(f.status)
	}
}
