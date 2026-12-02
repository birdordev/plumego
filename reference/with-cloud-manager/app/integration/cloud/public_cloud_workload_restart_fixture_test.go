package cloudtest

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

const restartWriterBearer = "fixture-restart-only-kubernetes-writer"
const restartMarkerKey = "cloud-manager.plumego.io/restart-operation"
const restartEvidenceGitVersion = "v1.30.4-fixture.1"

type restartFixture struct {
	kind, resource string
	nextRead       atomic.Pointer[func()]
	mu             sync.Mutex
	generation     int
	marker         string
	ready          bool
	paused         bool
	conflict       bool
	throttlePatch  bool
	patchCalls     int
	versionChanged atomic.Bool
	versionReads   atomic.Int32
}

func (f *restartFixture) serve(t *testing.T, w http.ResponseWriter, r *http.Request) bool {
	t.Helper()
	const root = "/apis/apps/v1/namespaces/allowed/"
	path := r.URL.Path
	switch path {
	case root + "deployments", root + "statefulsets", root + f.resource + "/billing", root + "replicasets", "/api/v1/namespaces/allowed/pods", "/version":
	default:
		return false
	}
	w.Header().Set("Content-Type", "application/json")
	writer := r.Method == http.MethodPatch && path == root+f.resource+"/billing"
	if (writer && r.Header.Get("Authorization") != "Bearer "+restartWriterBearer) ||
		(!writer && (r.Method != http.MethodGet || r.Header.Get("Authorization") != "Bearer "+workloadBearer)) {
		t.Error("restart used a credential or method outside its permission")
		w.WriteHeader(http.StatusForbidden)
		return true
	}
	if !writer && path == root+f.resource+"/billing" {
		if hook := f.nextRead.Swap(nil); hook != nil {
			(*hook)()
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	switch path {
	case "/version":
		version := restartEvidenceGitVersion
		if f.versionReads.Add(1)%2 == 0 && f.versionChanged.Load() {
			version = "v1.30.5-fixture.1"
		}
		writeWorkloadFixture(t, w, map[string]string{"gitVersion": version})
	case root + f.resource + "/billing":
		if writer {
			f.patch(t, w, r)
		} else {
			writeWorkloadFixture(t, w, f.object())
		}
	case root + "deployments", root + "statefulsets":
		version, kind, _ := workloadListType(path)
		items := make([]map[string]any, 0, 1)
		if f.kind == kind {
			items = append(items, f.object())
		}
		writeConvergenceFixtureList(t, w, r, version, kind+"List", "", items)
	case root + "replicasets":
		item := convergenceFixtureObject("billing-set", "Deployment", "billing")
		writeConvergenceFixtureList(t, w, r, "apps/v1", "ReplicaSetList", "", []map[string]any{item})
	default:
		kind, owner := "ReplicaSet", "billing-set"
		if f.kind == "StatefulSet" {
			kind, owner = "StatefulSet", "billing"
		}
		pod := convergenceFixtureObject("billing-0", kind, owner)
		pod["metadata"].(map[string]any)["labels"] = map[string]string{"controller-revision-hash": f.currentRevision()}
		pod["status"] = map[string]any{"phase": "Running", "conditions": []map[string]string{{"type": "Ready", "status": "True"}}}
		writeConvergenceFixtureList(t, w, r, "v1", "PodList", "", []map[string]any{pod})
	}
	return true
}

func (f *restartFixture) object() map[string]any {
	spec := map[string]any{"replicas": 1, "paused": f.paused, "template": map[string]any{
		"metadata": map[string]any{"annotations": map[string]string{"preserved.example.com/annotation": workloadValue, restartMarkerKey: f.marker}},
	}}
	if f.paused && f.kind == "StatefulSet" {
		spec["updateStrategy"] = map[string]string{"type": "OnDelete"}
	}
	updated := 0
	if f.ready {
		updated = 1
	}
	return map[string]any{"kind": f.kind, "apiVersion": "apps/v1", "spec": spec,
		"metadata": map[string]any{"namespace": "allowed", "name": "billing", "uid": "uid-billing",
			"generation": f.generation, "resourceVersion": strconv.Itoa(f.generation + 20)},
		"status": map[string]any{"observedGeneration": f.generation, "replicas": 1, "readyReplicas": 1, "availableReplicas": 1,
			"updatedReplicas": updated, "currentRevision": f.currentRevision(), "updateRevision": "billing-current"},
	}
}

func (f *restartFixture) currentRevision() string {
	if !f.ready {
		return "billing-previous"
	}
	return "billing-current"
}

func (f *restartFixture) patch(t *testing.T, w http.ResponseWriter, r *http.Request) {
	t.Helper()
	f.patchCalls++
	var body struct {
		Metadata map[string]string `json:"metadata"`
		Spec     struct {
			Template struct {
				Metadata struct {
					Annotations map[string]string `json:"annotations"`
				} `json:"metadata"`
			} `json:"template"`
		} `json:"spec"`
	}
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	err := decoder.Decode(&body)
	marker := body.Spec.Template.Metadata.Annotations[restartMarkerKey]
	if err != nil || r.Header.Get("Content-Type") != "application/merge-patch+json" ||
		body.Metadata["uid"] != "uid-billing" || body.Metadata["resourceVersion"] != strconv.Itoa(f.generation+20) ||
		len(body.Metadata) != 2 || len(body.Spec.Template.Metadata.Annotations) != 1 || strings.TrimSpace(marker) == "" {
		t.Errorf("restart did not send a conditional annotation-only patch: %v", err)
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	if f.conflict {
		w.WriteHeader(http.StatusConflict)
		return
	}
	f.marker, f.generation, f.ready = marker, f.generation+1, false
	if f.throttlePatch {
		w.Header().Set("Retry-After", "75")
		w.WriteHeader(http.StatusTooManyRequests)
		return
	}
	conn, _, err := w.(http.Hijacker).Hijack()
	if err != nil {
		t.Error(err)
		return
	}
	if err := conn.Close(); err != nil {
		t.Error(err)
	}
}
