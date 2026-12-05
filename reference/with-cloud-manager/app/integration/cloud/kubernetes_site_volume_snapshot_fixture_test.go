package cloudtest

import (
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
)

const volumeSnapshotBearer = "fixture-k8s-volume-snapshot-reader"
const volumeSnapshotPrivate = "fixture-csi-private-handle-error"
const volumeSnapshotAPI = "/apis/snapshot.storage.k8s.io/v1"
const volumeSnapshotAPIVersion = "snapshot.storage.k8s.io/v1"

type volumeSnapshotFixture struct{ mode atomic.Pointer[string] }

func (f *volumeSnapshotFixture) serve(t *testing.T, w http.ResponseWriter, r *http.Request) {
	t.Helper()
	if r.Header.Get("Authorization") != "Bearer "+volumeSnapshotBearer {
		nodes := siteNodeFixture{}
		nodes.serve(t, w, r)
		return
	}
	if r.Method != http.MethodGet {
		t.Error("卷快照采集发送了非只读请求")
		w.WriteHeader(http.StatusForbidden)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	if r.URL.Path == "/api/v1/namespaces/anchor" {
		writeWorkloadFixture(t, w, map[string]any{
			"apiVersion": "v1", "kind": "Namespace", "metadata": map[string]string{"uid": "anchor-uid", "name": "anchor"},
		})
		return
	}
	mode := ""
	if current := f.mode.Load(); current != nil {
		mode = *current
	}
	if r.URL.Path == volumeSnapshotAPI+"/namespaces/allowed/volumesnapshots" && r.URL.Query().Get("limit") != "" {
		serveFixtureVolumeSnapshotList(t, w, r, mode)
		return
	}
	if content, ok := strings.CutPrefix(r.URL.Path, volumeSnapshotAPI+"/volumesnapshotcontents/"); ok {
		serveFixtureVolumeSnapshotContent(t, w, content, mode)
		return
	}
	t.Error("卷快照采集查询了非法资源范围")
	w.WriteHeader(http.StatusNotFound)
}

func serveFixtureVolumeSnapshotList(t *testing.T, w http.ResponseWriter, r *http.Request, mode string) {
	t.Helper()
	if mode == "absent-crd" {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	version, next := "90", "snapshot+page"
	var items []any
	switch r.URL.Query().Get("continue") {
	case "":
		items = []any{
			fixtureVolumeSnapshot("b-mismatch", "wrong-content", "source", true),
			fixtureVolumeSnapshot("z-imported", "imported-content", "", true),
		}
	case "snapshot+page":
		next = ""
		ready := fixtureVolumeSnapshot("a-ready", "ready-content", "source", true)
		failed := fixtureVolumeSnapshot("c-error", "", "source", false)
		failed["status"] = map[string]any{"readyToUse": false, "error": map[string]any{"message": volumeSnapshotPrivate}}
		deleting := fixtureVolumeSnapshot("d-deleting", "deleted-content", "source", true)
		deleting["metadata"].(map[string]any)["deletionTimestamp"] = "2026-01-01T00:00:00Z"
		items = []any{ready, failed, deleting, fixtureVolumeSnapshot("e-pending", "", "source", false)}
		if mode == "revision-drift" {
			version = "91"
		}
	default:
		t.Error("卷快照采集未原样传递分页令牌")
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	if mode == "empty" {
		items, next = []any{}, ""
	}
	writeWorkloadFixture(t, w, map[string]any{
		"apiVersion": volumeSnapshotAPIVersion, "kind": "VolumeSnapshotList", "metadata": map[string]string{"resourceVersion": version, "continue": next},
		"items": items,
	})
}

func fixtureVolumeSnapshot(name, content, claim string, ready bool) map[string]any {
	source := map[string]string{"persistentVolumeClaimName": claim}
	if claim == "" {
		source = map[string]string{"volumeSnapshotContentName": content}
	}
	status := map[string]any{"readyToUse": ready}
	if content != "" {
		status["boundVolumeSnapshotContentName"] = content
		status["restoreSize"] = "4Gi"
	}
	return map[string]any{
		"metadata": map[string]any{"name": name, "namespace": "allowed", "uid": name + "-uid", "resourceVersion": "89"},
		"spec":     map[string]any{"volumeSnapshotClassName": "retained-class", "source": source},
		"status":   status,
	}
}

func serveFixtureVolumeSnapshotContent(t *testing.T, w http.ResponseWriter, content, mode string) {
	t.Helper()
	namespace, snapshot, policy := "allowed", "", "Retain"
	ready := true
	source := map[string]string{"volumeHandle": volumeSnapshotPrivate}
	status := map[string]any{"snapshotHandle": volumeSnapshotPrivate}
	switch content {
	case "wrong-content":
		namespace, snapshot = "foreign", "b-mismatch"
	case "imported-content":
		snapshot = "z-imported"
		source = map[string]string{"snapshotHandle": volumeSnapshotPrivate}
		if mode == "content-changed" {
			status["snapshotHandle"] = "unexpected-handle-private"
		}
	case "ready-content":
		snapshot, policy = "a-ready", "Delete"
		switch mode {
		case "forbidden-content":
			w.WriteHeader(http.StatusForbidden)
			return
		case "missing-content":
			w.WriteHeader(http.StatusNotFound)
			return
		case "content-changed":
			ready = false
		case "missing-handle":
			delete(status, "snapshotHandle")
		}
	default:
		t.Error("卷快照采集读取了未绑定的快照内容")
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	status["readyToUse"] = ready
	uid := snapshot + "-uid"
	if mode == "stale-uid" && content == "ready-content" {
		uid = "old-snapshot-uid"
	}
	writeWorkloadFixture(t, w, map[string]any{
		"apiVersion": volumeSnapshotAPIVersion, "kind": "VolumeSnapshotContent",
		"metadata": map[string]string{"name": content, "uid": content + "-uid", "resourceVersion": "88"},
		"spec": map[string]any{"driver": "driver.csi.example", "deletionPolicy": policy, "source": source,
			"volumeSnapshotRef": map[string]string{"name": snapshot, "namespace": namespace, "uid": uid}},
		"status": status,
	})
}
