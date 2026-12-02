package cloudtest

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

const scaleFixtureBearer = "fixture-limited-workload-writer"

const (
	scaleFixtureReady int32 = iota
	scaleFixtureWrongUID
	scaleFixtureConflict
	scaleFixtureLoseReceipt
	scaleFixtureDrift
	scaleFixtureHPATarget
	scaleFixtureHPADenied
	scaleFixtureThrottled
)

type scaleFixture struct {
	mode, writes, replicas, autoscalerLists atomic.Int32
	expectedReplicas                        atomic.Pointer[int32]
	denyScaleRead                           atomic.Bool
}

func (f *scaleFixture) serve(t *testing.T, w http.ResponseWriter, r *http.Request) bool {
	t.Helper()
	const target = "/apis/apps/v1/namespaces/allowed/deployments/billing/scale"
	auth := r.Header.Get("Authorization")
	if r.URL.Path == target && r.Method == http.MethodGet {
		if auth != "Bearer "+workloadBearer {
			t.Error("scale GET must use the read credential")
			w.WriteHeader(http.StatusForbidden)
			return true
		}
		if f.denyScaleRead.Load() {
			w.WriteHeader(http.StatusForbidden)
			return true
		}
	} else if auth != "Bearer "+scaleFixtureBearer {
		return false
	}
	w.Header().Set("Content-Type", "application/json")
	if r.Method == http.MethodGet && r.URL.Path == "/api/v1/namespaces/anchor" {
		writeWorkloadFixture(t, w, map[string]any{"kind": "Namespace", "apiVersion": "v1",
			"metadata": map[string]string{"name": "anchor", "uid": "anchor-uid"}})
		return true
	}
	if r.URL.Path == "/apis/autoscaling/v1/namespaces/allowed/horizontalpodautoscalers" {
		f.serveAutoscalers(t, w, r)
		return true
	}
	if r.URL.Path != target {
		t.Error("write credential reached an unexpected route")
		w.WriteHeader(http.StatusForbidden)
		return true
	}
	mode := f.mode.Load()
	if mode == scaleFixtureThrottled {
		w.Header().Set("Retry-After", "75")
		w.WriteHeader(http.StatusTooManyRequests)
		return true
	}
	uid := "uid-billing"
	if mode == scaleFixtureWrongUID {
		uid = "uid-replaced"
	}
	replicas := f.replicas.Load()
	if mode == scaleFixtureDrift {
		replicas = 9
	}
	if r.Method == http.MethodPut {
		f.writes.Add(1)
		expected := int32(4)
		if override := f.expectedReplicas.Load(); override != nil {
			expected = *override
		}
		var body struct {
			Kind     string            `json:"kind"`
			Version  string            `json:"apiVersion"`
			Metadata map[string]string `json:"metadata"`
			Spec     map[string]int32  `json:"spec"`
		}
		err := json.NewDecoder(r.Body).Decode(&body)
		if err != nil || body.Kind != "Scale" || body.Version != "autoscaling/v1" ||
			body.Metadata["uid"] != uid || body.Metadata["resourceVersion"] != "100" ||
			body.Metadata["name"] != "billing" || body.Metadata["namespace"] != "allowed" ||
			body.Spec["replicas"] != expected || r.Header.Get("Content-Type") != "application/json" {
			t.Errorf("incorrect scale PUT precondition or spec: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return true
		}
		if mode == scaleFixtureConflict {
			w.WriteHeader(http.StatusConflict)
			return true
		}
		f.replicas.Store(body.Spec["replicas"])
		replicas = body.Spec["replicas"]
		if mode == scaleFixtureLoseReceipt {
			conn, _, err := w.(http.Hijacker).Hijack()
			if err != nil {
				t.Error(err)
			} else if err := conn.Close(); err != nil {
				t.Error(err)
			}
			return true
		}
	} else if r.Method != http.MethodGet {
		t.Error("unsupported scale method")
		w.WriteHeader(http.StatusMethodNotAllowed)
		return true
	}
	writeWorkloadFixture(t, w, map[string]any{"kind": "Scale", "apiVersion": "autoscaling/v1",
		"metadata": map[string]string{"uid": uid, "name": "billing", "namespace": "allowed", "resourceVersion": "100"},
		"spec":     map[string]int32{"replicas": replicas}, "status": map[string]int{"replicas": 0}})
	return true
}

func (f *scaleFixture) serveAutoscalers(t *testing.T, w http.ResponseWriter, r *http.Request) {
	t.Helper()
	f.autoscalerLists.Add(1)
	if f.mode.Load() == scaleFixtureHPADenied {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	query := r.URL.Query()
	if r.Method != http.MethodGet || query.Get("limit") != "100" {
		t.Error("unbounded or non-read-only autoscaler request")
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	var cursor string
	items := make([]map[string]any, 0, 1)
	if f.mode.Load() == scaleFixtureHPATarget {
		name, target := "other-hpa", "other"
		switch query.Get("continue") {
		case "":
			cursor = "fixture-next-hpa"
		case "fixture-next-hpa":
			name, target = "billing-hpa", "billing"
		default:
			t.Error("unexpected autoscaler cursor")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		items = append(items, map[string]any{
			"metadata": map[string]string{"namespace": "allowed", "name": name, "uid": "uid-" + name},
			"spec":     map[string]any{"scaleTargetRef": map[string]string{"apiVersion": "apps/v1", "kind": "Deployment", "name": target}},
		})
	}
	writeWorkloadFixture(t, w, map[string]any{"kind": "HorizontalPodAutoscalerList", "apiVersion": "autoscaling/v1",
		"metadata": map[string]string{"resourceVersion": "99", "continue": cursor}, "items": items})
}

func workloadScaleHTTP(t *testing.T, handler http.Handler, method, path, token, key, revision string, body any, want int) *httptest.ResponseRecorder {
	t.Helper()
	request := httptest.NewRequest(method, path, workloadScaleBody(t, body))
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	request.Header.Set("Authorization", "Bearer "+token)
	if key != "" {
		request.Header.Set("Idempotency-Key", key)
	}
	if revision != "" {
		request.Header.Set("If-Match", revision)
	}
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	if recorder.Code != want {
		t.Fatalf("%s %s got %d want %d: %s", method, path, recorder.Code, want, recorder.Body)
	}
	return recorder
}

func workloadScaleBody(t *testing.T, body any) *bytes.Reader {
	t.Helper()
	if body == nil {
		return bytes.NewReader(nil)
	}
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	return bytes.NewReader(raw)
}
