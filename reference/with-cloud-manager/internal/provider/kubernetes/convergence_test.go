package kubernetes

import (
	"net/http"
	"sync/atomic"
	"testing"

	"with-cloud-manager/internal/provider"
)

func TestStatefulSetConvergenceChecksOwnerUIDAndFreshSnapshot(t *testing.T) {
	for _, tc := range []struct {
		name          string
		failure       provider.FailureKind
		podController string
	}{
		{name: "owned ready Pod", podController: "uid-fixture"},
		{name: "other workload Pod", podController: "unrelated"},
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
					writeWatchFixture(t, w, map[string]any{"apiVersion": "apps/v1", "kind": "StatefulSet",
						"metadata": map[string]any{"name": "queue", "namespace": "work", "uid": uid, "generation": 7, "resourceVersion": rv},
						"spec":     map[string]int{"replicas": 1}, "status": map[string]int{"observedGeneration": 7}})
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
			if err != nil || got.Matches(1) != (tc.podController == "uid-fixture") {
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
	items := []map[string]any{{"metadata": map[string]any{"uid": "pod-uid", "name": "queue-0", "namespace": "work",
		"ownerReferences": []map[string]any{{"apiVersion": "apps/v1", "kind": "StatefulSet", "name": "queue", "uid": owner, "controller": true}}},
		"status": map[string]any{"phase": "Running", "conditions": []map[string]string{{"type": "Ready", "status": "True"}}}}}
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
