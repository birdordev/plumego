//go:build linux || darwin

package apitest

import (
	"fmt"
	"testing"

	"with-cloud-manager/app/delivery"
	"with-cloud-manager/app/localruntime"
)

const workspaceUploadQuotaTestRoute = "/v1/tenants/tenant/projects/project/file-workspace-upload-quota"

func assertWorkspaceUploadQuotaManagement(t *testing.T, send func(string, string, string, string, int, any), size int64) {
	t.Helper()
	var quota map[string]int64
	send("GET", workspaceUploadQuotaTestRoute, "admin", "", 200, &quota)
	if quota["revision"] != 0 || quota["session_limit"] != 4 || quota["byte_limit"] != delivery.WorkspaceUploadLimit {
		t.Fatalf("unexpected initial quota: %v", quota)
	}
	change := fmt.Sprintf(`{"revision":0,"session_limit":1,"byte_limit":%d}`, size)
	send("GET", workspaceUploadQuotaTestRoute, "viewer", "", 403, nil)
	send("PUT", workspaceUploadQuotaTestRoute, "viewer", change, 403, nil)
	send("GET", "/v1/tenants/tenant/projects/foreign/file-workspace-upload-quota", "admin", "", 403, nil)
	send("PUT", workspaceUploadQuotaTestRoute, "admin", `{"revision":0,"session_limit":1}`, 400, nil)
	send("PUT", workspaceUploadQuotaTestRoute, "admin", `{"revision":0,"session_limit":5,"byte_limit":0}`, 400, nil)
	send("PUT", workspaceUploadQuotaTestRoute, "admin", change, 200, &quota)
	if quota["revision"] != 1 || quota["session_limit"] != 1 || quota["byte_limit"] != size {
		t.Fatalf("unexpected configured quota: %v", quota)
	}
	send("PUT", workspaceUploadQuotaTestRoute, "admin", change, 409, nil)
}

func pauseWorkspaceUploadQuota(t *testing.T, send func(string, string, string, string, int, any), manifest localruntime.WorkspaceUploadManifest) {
	t.Helper()
	var quota map[string]int64
	send("PUT", workspaceUploadQuotaTestRoute, "admin", `{"revision":1,"session_limit":0,"byte_limit":0}`, 200, &quota)
	if quota["revision"] != 2 || quota["active"] != 1 || quota["reserved_bytes"] != manifest.Size {
		t.Fatalf("pausing lost an existing reservation: %v", quota)
	}
	manifest.ID = "93af282a-bfa4-4043-91ea-6844e876a6b5"
	manifest.Size = 0
	send("POST", editWorkspace+"/uploads", "admin", workspaceJSON(t, manifest), 409, nil)
}
