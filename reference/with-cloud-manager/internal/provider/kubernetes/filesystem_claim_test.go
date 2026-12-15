package kubernetes

import (
	"errors"
	"net/http"
	"testing"

	"with-cloud-manager/internal/provider"
)

func TestFilesystemClaimMountRejectsUnavailableResources(t *testing.T) {
	for _, tc := range []struct {
		name, podPhase   string
		terminatingClaim bool
		terminatingPod   bool
		wantRejected     bool
	}{
		{name: "运行中的传输 Pod", podPhase: "Running"},
		{name: "待调度的传输 Pod", podPhase: "Pending", wantRejected: true},
		{name: "终止中的传输 Pod", podPhase: "Running", terminatingPod: true, wantRejected: true},
		{name: "终止中的 PVC", podPhase: "Running", terminatingClaim: true, wantRejected: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			metadata := func(name, uid string, terminating bool) map[string]string {
				meta := map[string]string{"namespace": "work", "name": name, "uid": uid}
				if terminating {
					meta["deletionTimestamp"] = "2026-12-16T00:00:00Z"
				}
				return meta
			}
			cfg := fixtureConfig(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch r.URL.Path {
				case "/api/v1/namespaces/anchor":
					writeNodeFixture(t, w, map[string]any{"apiVersion": "v1", "kind": "Namespace",
						"metadata": map[string]string{"name": "anchor", "uid": "anchor-fixture-uid"}})
				case "/api/v1/namespaces/work/persistentvolumeclaims/data":
					writeNodeFixture(t, w, map[string]any{"apiVersion": "v1", "kind": "PersistentVolumeClaim",
						"metadata": metadata("data", "claim-uid", tc.terminatingClaim), "spec": map[string]string{"volumeName": "pv-data"},
						"status": map[string]string{"phase": "Bound"}})
				case "/api/v1/namespaces/work/pods/transfer":
					writeNodeFixture(t, w, map[string]any{"apiVersion": "v1", "kind": "Pod", "metadata": metadata("transfer", "pod-uid", tc.terminatingPod),
						"status": map[string]string{"phase": tc.podPhase}, "spec": map[string]any{
							"containers": []map[string]any{{"name": "site-delivery", "volumeMounts": []map[string]string{{"name": "data", "mountPath": "/transfer"}}}},
							"volumes":    []map[string]any{{"name": "data", "persistentVolumeClaim": map[string]string{"claimName": "data"}}},
						}})
				default:
					t.Errorf("unexpected path %s", r.URL.Path)
					http.NotFound(w, r)
				}
			}))
			client, err := NewClient(cfg)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(client.CloseIdleConnections)
			err = client.VerifyFilesystemClaimMount(t.Context(), FilesystemClaimMount{Namespace: "work", Claim: "data", ClaimUID: "claim-uid",
				Pod: "transfer", PodUID: "pod-uid", Container: "site-delivery", Path: "/transfer"})
			var failure *provider.Failure
			if tc.wantRejected {
				if !errors.As(err, &failure) || failure.Kind != provider.PreconditionFailed {
					t.Fatalf("unavailable target: %v", err)
				}
			} else if err != nil {
				t.Fatal(err)
			}
		})
	}
}
