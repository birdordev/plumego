package kubernetes

import (
	"encoding/json"
	"net/http"
	"sync/atomic"
	"testing"

	"with-cloud-manager/internal/provider"
)

func TestScaleStatefulSetToZeroChecksVolumePolicyAndVersion(t *testing.T) {
	for _, tc := range []struct {
		name, policy, version string
		enable                bool
		failure               provider.FailureKind
	}{
		{name: "default disabled", version: "52", failure: provider.WorkloadScaleZeroDisabled},
		{name: "default retain", version: "52", enable: true},
		{name: "explicit retain", policy: "Retain", version: "52", enable: true},
		{name: "deletes claims", policy: "Delete", version: "52", enable: true, failure: provider.WorkloadScaleVolumeRetentionUnsafe},
		{name: "unknown policy", policy: "FuturePolicy", version: "52", enable: true, failure: provider.WorkloadScaleVolumeRetentionUnsafe},
		{name: "changed revision", policy: "Retain", version: "53", enable: true, failure: provider.PreconditionFailed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls, writes, replicas atomic.Int32
			replicas.Store(2)
			const target = "/apis/apps/v1/namespaces/work/statefulsets/queue"
			cfg := fixtureConfig(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				w.Header().Set("Content-Type", "application/json")
				meta := map[string]string{"name": "queue", "namespace": "work", "uid": "uid-fixture", "resourceVersion": "52"}
				switch r.URL.Path {
				case "/api/v1/namespaces/anchor":
					writeWatchFixture(t, w, map[string]any{"kind": "Namespace", "apiVersion": "v1",
						"metadata": map[string]string{"name": "anchor", "uid": "anchor-fixture-uid"}})
				case "/apis/autoscaling/v1/namespaces/work/horizontalpodautoscalers":
					writeWatchFixture(t, w, makeAutoscalerPage("51", ""))
				case target:
					if r.Method != http.MethodGet {
						t.Error("volume policy must be read-only")
					}
					meta["resourceVersion"] = tc.version
					spec := map[string]any{}
					if tc.policy != "" {
						spec["persistentVolumeClaimRetentionPolicy"] = map[string]string{"whenScaled": tc.policy, "whenDeleted": "Delete"}
					}
					writeWatchFixture(t, w, map[string]any{"kind": "StatefulSet", "apiVersion": "apps/v1", "metadata": meta, "spec": spec})
				case target + "/scale":
					if r.Method == http.MethodPut {
						var scale struct {
							Metadata objectMeta      `json:"metadata"`
							Spec     map[string]*int `json:"spec"`
						}
						if json.NewDecoder(r.Body).Decode(&scale) != nil || scale.Spec["replicas"] == nil || *scale.Spec["replicas"] != 0 ||
							scale.Metadata.UID != meta["uid"] || scale.Metadata.ResourceVersion != meta["resourceVersion"] {
							t.Error("zero replica count or optimistic preconditions missing")
							w.WriteHeader(http.StatusConflict)
							return
						}
						writes.Add(1)
						replicas.Store(0)
					}
					spec := map[string]int32{}
					if count := replicas.Load(); count != 0 {
						spec["replicas"] = count
					}
					writeWatchFixture(t, w, map[string]any{"kind": "Scale", "apiVersion": "autoscaling/v1", "metadata": meta, "spec": spec})
				default:
					t.Error("unexpected Kubernetes target")
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			writer := cfg
			writer.Token = "fixture-scale-write-token"
			client, err := NewScaleClient(cfg, &ScaleWriterConfig{Config: writer, MaxReplicas: 4, AllowScaleToZero: tc.enable})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(client.CloseIdleConnections)
			change := provider.WorkloadScaleChange{Current: 2, Desired: 0, WorkloadScaleTarget: provider.WorkloadScaleTarget{
				Namespace: "work", Kind: "StatefulSet", Name: "queue", UID: "uid-fixture",
			}}
			send, err := client.PrepareWorkloadScale(t.Context(), change, provider.WorkloadDispatch{})
			if tc.failure != "" {
				if !provider.IsFailure(err, tc.failure) || send != nil || writes.Load() != 0 || (!tc.enable && calls.Load() != 0) {
					t.Fatalf("unexpected rejected scale attempt: %v calls=%d writes=%d", err, calls.Load(), writes.Load())
				}
				return
			}
			if err != nil || send == nil {
				t.Fatalf("zero scale rejected: %v", err)
			}
			if _, err := send(t.Context()); err != nil {
				t.Fatal(err)
			}
			result, err := client.ObserveWorkloadScale(t.Context(), change)
			if err != nil || result != provider.ActionSucceeded || writes.Load() != 1 {
				t.Fatalf("zero replicas not observed after one write: %q %v writes=%d", result, err, writes.Load())
			}
		})
	}
}
