package kubernetes

import (
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"with-cloud-manager/internal/provider"
)

func TestDrainPersistentVolumeReadPolicy(t *testing.T) {
	for _, scenario := range []struct {
		name, pvNamespace, reason string
		fields                    map[string]any
		drivers                   []string
		denyVolume                bool
	}{
		{name: "节点亲和性", fields: map[string]any{"nodeAffinity": map[string]any{"required": map[string]any{}}}, reason: "persistent_volume_node_bound"},
		{name: "本地卷", fields: map[string]any{"local": map[string]any{"path": "/mnt/private"}}, reason: "persistent_volume_node_bound"},
		{name: "反向引用不同命名空间", pvNamespace: "other", reason: "persistent_volume_binding_unverified"},
		{name: "读取角色缺少 PV 权限", denyVolume: true, reason: "persistent_volume_binding_unverified"},
		{name: "共享 NFS", fields: map[string]any{"nfs": map[string]string{"server": "192.0.2.12", "path": "/exports/private"}}},
		{name: "未认可 CSI", fields: drainCSIForTest(), reason: "persistent_volume_portability_unverified"},
		{name: "现场认可的 CSI", fields: drainCSIForTest(), drivers: []string{"storage.example.com"}},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			var requests atomic.Int32
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.Header.Get("Authorization") != "Bearer "+evictionReadBearer {
					t.Error("持久卷证据应由指定读取身份取得")
					w.WriteHeader(http.StatusForbidden)
					return
				}
				requests.Add(1)
				w.Header().Set("Content-Type", "application/json")
				switch r.URL.Path {
				case "/api/v1/namespaces/dev/persistentvolumeclaims/app-data":
					writeNodeFixture(t, w, map[string]any{"apiVersion": "v1", "kind": "PersistentVolumeClaim",
						"metadata": map[string]string{"namespace": "dev", "name": "app-data", "uid": "claim-uid", "resourceVersion": "3"},
						"spec":     map[string]string{"volumeName": "test-pv"}, "status": map[string]string{"phase": "Bound"}})
				case "/api/v1/persistentvolumes/test-pv":
					if scenario.denyVolume {
						w.WriteHeader(http.StatusForbidden)
						return
					}
					ns := scenario.pvNamespace
					if ns == "" {
						ns = "dev"
					}
					spec := map[string]any{"claimRef": map[string]string{"namespace": ns, "name": "app-data", "uid": "claim-uid"}}
					for key, val := range scenario.fields {
						spec[key] = val
					}
					writeNodeFixture(t, w, map[string]any{"apiVersion": "v1", "kind": "PersistentVolume",
						"metadata": map[string]string{"name": "test-pv", "uid": "volume-uid", "resourceVersion": "4"},
						"spec":     spec, "status": map[string]string{"phase": "Bound"}})
				default:
					t.Error("盘点访问了未获批准的资源")
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			t.Cleanup(server.Close)
			ca := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})
			site, err := NewSite(Config{Endpoint: server.URL, CA: string(ca), Token: evictionReadBearer, IdentityNamespace: "anchor",
				IdentityUID: "anchor-uid", Namespaces: []string{"dev"}, DrainPortableCSIDrivers: scenario.drivers}, "development", "")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(site.CloseIdleConnections)
			budget := newObservationBudget()
			key := drainClaimKey{namespace: "dev", name: "app-data"}
			result, err := site.readDrainVolumeBinding(t.Context(), budget, key)
			if err != nil || result.reason != scenario.reason || requests.Load() != 2 {
				t.Fatalf("绑定核对错误: %+v, %v", result, err)
			}
			if scenario.reason == "" && result.binding.ClaimUID != "claim-uid" {
				t.Fatalf("绑定缺少 PVC 身份: %+v", result)
			}
		})
	}
}

func TestDrainStorageOutsideScopeCountDoesNotReadClaims(t *testing.T) {
	node := provider.NodeDrainTarget{UID: "node-uid", Name: "dev-node"}
	var pod drainPod
	pod.Metadata.Name, pod.Metadata.Namespace, pod.Metadata.UID = "other-app", "restricted", "pod-uid"
	pod.Spec.NodeName = node.Name
	pod.Metadata.OwnerReferences = []drainOwnerReference{{Kind: "StatefulSet", APIVersion: "apps/v1", UID: "owner-uid", Name: "owner", Controller: true}}
	pod.Spec.Volumes = []drainPodVolume{{Claim: &drainPodVolumeClaim{Name: "another-project-data"}}}
	pods := []drainPod{pod}
	preview, err := buildDrainPreview(node, true, pods, []string{"dev"})
	if err != nil {
		t.Fatal(err)
	}
	site := &Site{}
	if err := site.checkDrainStorage(t.Context(), newObservationBudget(), &preview, pods); err != nil ||
		len(preview.Pods) != 0 || preview.OutsideScope != 1 {
		t.Fatalf("越界命名空间应只计数: %+v, %v", preview, err)
	}
}

func drainCSIForTest() map[string]any {
	return map[string]any{"csi": map[string]string{"driver": "storage.example.com", "volumeHandle": "fixture-data"}}
}
