package cloudtest

import (
	"net/http"
	"sync/atomic"
	"testing"
)

const storageClassBearer = "fixture-k8s-storage-class-reader"
const storageClassPrivate = "fixture-storage-class-private"

type storageClassFixture struct{ mode atomic.Pointer[string] }

func (f *storageClassFixture) serve(t *testing.T, w http.ResponseWriter, r *http.Request) {
	t.Helper()
	if r.Header.Get("Authorization") != "Bearer "+storageClassBearer {
		nodes := siteNodeFixture{}
		nodes.serve(t, w, r)
		return
	}
	if r.Method != http.MethodGet {
		t.Error("存储类采集发送了非只读请求")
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
	if r.URL.Path != "/apis/storage.k8s.io/v1/storageclasses" || r.URL.Query().Get("limit") == "" {
		t.Error("存储类采集偏离集群级分页接口")
		w.WriteHeader(http.StatusNotFound)
		return
	}
	mode := ""
	if current := f.mode.Load(); current != nil {
		mode = *current
	}
	if mode == "forbidden" {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	version, next := "90", "cursor+storage"
	name, uid := "z-retained", "storage-class-z"
	item := map[string]any{
		"provisioner": "kubernetes.io/no-provisioner", "reclaimPolicy": "Retain",
		"allowVolumeExpansion": true, "volumeBindingMode": "WaitForFirstConsumer",
		"parameters":        map[string]string{"driver-token-looking-field": storageClassPrivate},
		"mountOptions":      []string{storageClassPrivate},
		"allowedTopologies": []any{map[string]any{"matchLabelExpressions": []any{map[string]any{"key": "topology.example.test/zone", "values": []string{storageClassPrivate}}}}},
	}
	metadata := map[string]any{"annotations": map[string]string{"storageclass.beta.kubernetes.io/is-default-class": "true", "private": storageClassPrivate}}
	switch r.URL.Query().Get("continue") {
	case "":
		if mode == "updated" {
			item["allowVolumeExpansion"] = false
		}
	case "cursor+storage":
		name, uid, next = "a-immediate", "storage-class-a", ""
		item = map[string]any{"provisioner": "driver.example.test"}
		metadata["annotations"] = map[string]string{"storageclass.kubernetes.io/is-default-class": "true"}
		switch mode {
		case "namespaced":
			metadata["namespace"] = "invalid"
		case "revision-drift":
			version = "91"
		case "duplicate":
			uid = "storage-class-z"
		case "invalid-policy":
			item["reclaimPolicy"] = "Unexpected"
		}
	default:
		t.Error("存储类采集改变了分页令牌")
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	metadata["name"], metadata["uid"], metadata["resourceVersion"] = name, uid, "89"
	item["metadata"] = metadata
	items := []any{item}
	if mode == "empty" {
		next, items = "", []any{}
	}
	writeWorkloadFixture(t, w, map[string]any{
		"apiVersion": "storage.k8s.io/v1", "kind": "StorageClassList", "metadata": map[string]string{"resourceVersion": version, "continue": next},
		"items": items,
	})
}
