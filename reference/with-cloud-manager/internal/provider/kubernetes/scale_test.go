package kubernetes

import (
	"encoding/json"
	"net/http"
	"sync/atomic"
	"testing"

	"with-cloud-manager/internal/provider"
)

func TestScaleStatefulSetChecksNamespaceAndLimits(t *testing.T) {
	var calls, replicas atomic.Int32
	var writerUsesReaderIdentity atomic.Bool
	readerBinding := ServiceAccountBinding{Namespace: "work", Name: "reader", UID: "reader-object-uid"}
	writerBinding := ServiceAccountBinding{Namespace: "work", Name: "writer", UID: "writer-object-uid"}
	const writerToken = "fixture-scale-write-token"
	replicas.Store(2)
	cfg := fixtureConfig(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == selfSubjectReviewPath {
			account := readerBinding
			if r.Header.Get("Authorization") == "Bearer "+writerToken && !writerUsesReaderIdentity.Load() {
				account = writerBinding
			}
			writeWatchFixture(t, w, map[string]any{"kind": "SelfSubjectReview", "apiVersion": selfSubjectReviewVersion,
				"status": map[string]any{"userInfo": map[string]string{"username": account.username(), "uid": account.UID}}})
			return
		}
		if r.URL.Path == "/api/v1/namespaces/anchor" {
			writeWatchFixture(t, w, map[string]any{"kind": "Namespace", "apiVersion": "v1",
				"metadata": map[string]string{"name": "anchor", "uid": "anchor-fixture-uid"}})
			return
		}
		if r.URL.Path == "/apis/autoscaling/v1/namespaces/work/horizontalpodautoscalers" && r.Method == http.MethodGet && r.URL.Query().Get("limit") == "100" {
			writeWatchFixture(t, w, makeAutoscalerPage("51", ""))
			return
		}
		if r.URL.Path != "/apis/apps/v1/namespaces/work/statefulsets/queue/scale" {
			t.Error("unexpected StatefulSet scale request")
			w.WriteHeader(http.StatusForbidden)
			return
		}
		if r.Method == http.MethodPut {
			var body scaleObject
			if json.NewDecoder(r.Body).Decode(&body) != nil || body.Metadata.ResourceVersion != "52" ||
				body.Metadata.UID != "uid-fixture" || body.Spec == nil || body.Spec.Replicas == nil || *body.Spec.Replicas != 3 {
				t.Error("StatefulSet scale preconditions were lost")
				w.WriteHeader(http.StatusConflict)
				return
			}
			replicas.Store(3)
		} else if r.Method != http.MethodGet {
			t.Error("unexpected StatefulSet scale method")
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		writeWatchFixture(t, w, map[string]any{"kind": "Scale", "apiVersion": "autoscaling/v1",
			"metadata": map[string]string{"name": "queue", "namespace": "work", "uid": "uid-fixture", "resourceVersion": "52"},
			"spec":     map[string]int32{"replicas": replicas.Load()}})
	}))
	cfg.ServiceAccount = &readerBinding
	writer := cfg
	writer.Token, writer.ServiceAccount = writerToken, &writerBinding
	client, err := NewScaleClient(cfg, &ScaleWriterConfig{Config: writer, MaxReplicas: 4})
	if err != nil {
		t.Fatal(err)
	}
	defer client.CloseIdleConnections()
	change := provider.WorkloadScaleChange{Current: 2, Desired: 3, WorkloadScaleTarget: provider.WorkloadScaleTarget{
		Namespace: "foreign", Kind: "StatefulSet", Name: "queue", UID: "uid-fixture",
	}}
	if _, err := client.PrepareWorkloadScale(t.Context(), change, provider.WorkloadDispatch{}); !provider.IsFailure(err, provider.Unauthorized) || calls.Load() != 0 {
		t.Fatalf("cross-namespace scale preflight made a request: %v", err)
	}
	change.Namespace, change.Desired = "work", 5
	if _, err := client.PrepareWorkloadScale(t.Context(), change, provider.WorkloadDispatch{}); !provider.IsFailure(err, provider.PreconditionFailed) || calls.Load() != 0 {
		t.Fatalf("scale limit failed: %v", err)
	}
	change.Desired = 3
	writerUsesReaderIdentity.Store(true)
	if send, err := client.PrepareWorkloadScale(t.Context(), change, provider.WorkloadDispatch{}); !provider.IsFailure(err, provider.Unauthorized) || send != nil || replicas.Load() != 2 {
		t.Fatalf("writer with the reader identity was allowed to prepare a write: %v", err)
	}
	writerUsesReaderIdentity.Store(false)
	calls.Store(0)
	send, err := client.PrepareWorkloadScale(t.Context(), change, provider.WorkloadDispatch{})
	if err != nil || send == nil || calls.Load() != 6 {
		t.Fatalf("valid StatefulSet scale preflight failed: %v", err)
	}
	if _, err := send(t.Context()); err != nil || replicas.Load() != 3 {
		t.Fatalf("StatefulSet scale was not applied: %v", err)
	}
	readOnly, err := NewScaleClient(cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer readOnly.CloseIdleConnections()
	if send, err := readOnly.PrepareWorkloadScale(t.Context(), change, provider.WorkloadDispatch{}); !provider.IsFailure(err, provider.Unsupported) || send != nil || calls.Load() != 7 {
		t.Fatalf("read-only client attempted to prepare a write: %v", err)
	}
	if observed, err := readOnly.ObserveWorkloadScale(t.Context(), change); err != nil || observed != provider.ActionSucceeded || calls.Load() != 10 {
		t.Fatalf("StatefulSet scale was not observed: %s %v", observed, err)
	}
}

func TestScaleObservationAcceptsKubernetesZeroOnlyFromValidSpec(t *testing.T) {
	for _, tc := range []struct {
		name, spec string
		valid      bool
	}{
		{name: "omitted zero", spec: `,"spec":{}`, valid: true},
		{name: "explicit zero", spec: `,"spec":{"replicas":0}`, valid: true},
		{name: "missing spec"},
		{name: "null spec", spec: `,"spec":null`},
		{name: "null replicas", spec: `,"spec":{"replicas":null}`},
		{name: "negative replicas", spec: `,"spec":{"replicas":-1}`},
		{name: "string replicas", spec: `,"spec":{"replicas":"0"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := fixtureConfig(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch r.URL.Path {
				case "/api/v1/namespaces/anchor":
					writeWatchFixture(t, w, map[string]any{"kind": "Namespace", "apiVersion": "v1",
						"metadata": map[string]string{"name": "anchor", "uid": "anchor-fixture-uid"}})
				case "/apis/apps/v1/namespaces/work/deployments/queue/scale":
					const base = `{"kind":"Scale","apiVersion":"autoscaling/v1","metadata":{"name":"queue","namespace":"work","uid":"uid-fixture","resourceVersion":"52"}`
					writeWatchFixture(t, w, json.RawMessage(base+tc.spec+`,"status":{"replicas":0}}`))
				default:
					t.Errorf("unexpected Kubernetes path: %s", r.URL.Path)
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			client, err := NewScaleClient(cfg, nil)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(client.CloseIdleConnections)
			change := provider.WorkloadScaleChange{Current: 2, Desired: 0, WorkloadScaleTarget: provider.WorkloadScaleTarget{
				Namespace: "work", Kind: "Deployment", Name: "queue", UID: "uid-fixture",
			}}
			observed, err := client.ObserveWorkloadScale(t.Context(), change)
			if tc.valid {
				if err != nil || observed != provider.ActionSucceeded {
					t.Fatalf("expected zero desired replicas, got %q (%v)", observed, err)
				}
			} else if observed != "" || !provider.IsFailure(err, provider.InvalidResponse) {
				t.Fatalf("invalid Scale response was misread as zero desired replicas: %q (%v)", observed, err)
			}
		})
	}
}
