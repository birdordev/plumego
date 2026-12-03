package kubernetes

import (
	"encoding/json"
	"net/http"
	"sync/atomic"
	"testing"

	"with-cloud-manager/internal/provider"
)

func TestConvergenceSpecPreservesRestartConditions(t *testing.T) {
	const data = `{"replicas":2,"paused":true,"updateStrategy":{"type":"RollingUpdate","rollingUpdate":{"partition":1}},
		"template":{"metadata":{"annotations":{"cloud-manager.plumego.io/restart-operation":"fixture-restart"}}}}`
	var spec convergenceSpec
	if err := json.Unmarshal([]byte(data), &spec); err != nil {
		t.Fatal(err)
	}
	if spec.Replicas == nil || *spec.Replicas != 2 || spec.restartAllowed("Deployment") || spec.restartAllowed("StatefulSet") ||
		spec.Template.Metadata.Annotations.RestartOperation != "fixture-restart" {
		t.Fatalf("controller spec lost restart preconditions: %+v", spec)
	}
	var empty convergenceSpec
	if err := json.Unmarshal([]byte(`{}`), &empty); err != nil || empty.Replicas != nil {
		t.Fatalf("controller spec defaulted a missing replica count: %+v (%v)", empty, err)
	}
}

func TestStatefulSetConvergenceChecksOwnerUIDAndFreshSnapshot(t *testing.T) {
	for _, tc := range []struct {
		name          string
		failure       provider.FailureKind
		podController string
		converged     bool
		replicas      int
	}{
		{name: "owned ready Pod", podController: "uid-fixture", converged: true, replicas: 1},
		{name: "zero replicas with omitted zero counters", converged: true},
		{name: "other workload Pod", podController: "unrelated", replicas: 1},
		{name: "ready Pod from old revision", podController: "uid-fixture", replicas: 1},
		{name: "controller revisions differ", podController: "uid-fixture", replicas: 1},
		{name: "controller reports negative replicas", failure: provider.InvalidResponse, podController: "uid-fixture"},
		{name: "parent is terminating", failure: provider.PreconditionFailed, podController: "uid-fixture"},
		{name: "replacement parent", failure: provider.PreconditionFailed, podController: "uid-fixture"},
		{name: "changed parent", failure: provider.PreconditionFailed, podController: "uid-fixture"},
		{name: "expired Pod list", failure: provider.ExpiredCursor, podController: "uid-fixture"},
		{name: "inconsistent Pod list", failure: provider.InvalidResponse, podController: "uid-fixture"},
		{name: "unavailable Pod RBAC", failure: provider.Unauthorized, podController: "uid-fixture"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var parentReads atomic.Int32
			cfg := fixtureConfig(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet {
					t.Error("Pod convergence made a write request")
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				switch r.URL.Path {
				case "/api/v1/namespaces/anchor":
					writeWatchFixture(t, w, map[string]any{"apiVersion": "v1", "kind": "Namespace",
						"metadata": map[string]string{"name": "anchor", "uid": "anchor-fixture-uid"}})
				case "/apis/apps/v1/namespaces/work/statefulsets/queue":
					calls := parentReads.Add(1)
					uid, rv := "uid-fixture", "12"
					if tc.name == "replacement parent" {
						uid = "uid-replacement"
					} else if calls > 1 && tc.name == "changed parent" {
						rv = "13"
					}
					meta := map[string]any{"name": "queue", "namespace": "work", "uid": uid, "generation": 7, "resourceVersion": rv}
					status := map[string]any{"observedGeneration": 7, "replicas": tc.replicas, "updatedReplicas": tc.replicas, "availableReplicas": tc.replicas,
						"currentRevision": "queue-new", "updateRevision": "queue-new"}
					switch tc.name {
					case "parent is terminating":
						meta["deletionTimestamp"] = "2026-01-01T00:00:00Z"
					case "controller revisions differ":
						status["currentRevision"] = "queue-old"
					case "controller reports negative replicas":
						status["updatedReplicas"] = -1
					case "zero replicas with omitted zero counters":
						status = map[string]any{"observedGeneration": 7, "currentRevision": "queue-old", "updateRevision": "queue-new"}
					}
					writeWatchFixture(t, w, map[string]any{"apiVersion": "apps/v1", "kind": "StatefulSet", "metadata": meta,
						"spec": map[string]int{"replicas": tc.replicas}, "status": status})
				case "/api/v1/namespaces/work/pods":
					serveConvergenceTestPods(t, w, r, tc.name, tc.podController)
				default:
					t.Errorf("unexpected StatefulSet read: %s", r.URL.Path)
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			client, err := NewClient(cfg)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(client.CloseIdleConnections)
			got, err := client.ReadWorkloadConvergence(t.Context(), provider.WorkloadScaleTarget{UID: "uid-fixture", Kind: "StatefulSet", Namespace: "work", Name: "queue"})
			if tc.failure != "" {
				if !provider.IsFailure(err, tc.failure) || got.Pods != nil {
					t.Fatalf("unsafe snapshot returned success: %+v %v", got, err)
				}
				return
			}
			if err != nil || got.Matches("StatefulSet", tc.replicas) != tc.converged {
				t.Fatalf("StatefulSet Pod ownership not verified: %+v %v", got, err)
			}
		})
	}
}

func serveConvergenceTestPods(t *testing.T, w http.ResponseWriter, r *http.Request, mode, owner string) {
	t.Helper()
	if r.URL.Query().Get("limit") != "100" {
		t.Error("missing Pod list limit")
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	if mode == "unavailable Pod RBAC" {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	meta := map[string]string{"resourceVersion": "11"}
	revision := "queue-new"
	if mode == "ready Pod from old revision" {
		revision = "queue-old"
	}
	items := []map[string]any{{"metadata": map[string]any{"uid": "pod-uid", "name": "queue-0", "namespace": "work",
		"labels":          map[string]string{"controller-revision-hash": revision},
		"ownerReferences": []map[string]any{{"apiVersion": "apps/v1", "kind": "StatefulSet", "name": "queue", "uid": owner, "controller": true}}},
		"status": map[string]any{"phase": "Running", "conditions": []map[string]string{{"type": "Ready", "status": "True"}}}}}
	if owner == "" {
		items = items[:0]
	}
	if mode == "expired Pod list" || mode == "inconsistent Pod list" {
		if r.URL.Query().Get("continue") == "next" {
			if mode == "expired Pod list" {
				w.WriteHeader(http.StatusGone)
				return
			}
			meta["resourceVersion"] = "14"
		} else {
			meta["continue"] = "next"
		}
	}
	writeWatchFixture(t, w, map[string]any{"apiVersion": "v1", "kind": "PodList", "metadata": meta, "items": items})
}
