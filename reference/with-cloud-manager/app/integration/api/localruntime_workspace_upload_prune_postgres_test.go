//go:build linux || darwin

package apitest

import (
	"database/sql"
	"testing"

	"with-cloud-manager/app/localruntime"
)

func assertUploadUsage(t *testing.T, send func(string, string, string, string, int, any), kind string, want, reserved int64) {
	t.Helper()
	var report struct {
		Usage    map[string]int64
		Reserved int64 `json:"reserved_bytes"`
		Active   int64
	}
	send("GET", workspaceUploadQuotaTestRoute+"?details=1", "admin", "", 200, &report)
	u := report.Usage
	if u[kind] != want || report.Reserved != reserved || u["queue_limit"] != 256 || report.Active != u["transferring"]+u["ready"]+u["submitted"] {
		t.Fatalf("上传占用明细不匹配 %s %+v", kind, report)
	}
	if kind == "reclaimable" && u["reclaimable_bytes"] != reserved {
		t.Fatalf("可回收配额不匹配 %+v", report)
	}
}

func assertExpiredUploadPruning(t *testing.T, db *sql.DB, send func(string, string, string, string, int, any), m localruntime.WorkspaceUploadManifest, part localruntime.WorkspaceUploadPart) {
	t.Helper()
	root := editWorkspace + "/uploads"
	prune := workspaceUploadQuotaTestRoute + "/prune"
	send("GET", workspaceUploadQuotaTestRoute+"?details=1", "viewer", "", 403, nil)
	send("GET", workspaceUploadQuotaTestRoute+"?details=1&details=1", "admin", "", 400, nil)
	send("POST", prune+"?all=1", "admin", "", 400, nil)
	send("POST", prune, "admin", "{}", 400, nil)
	send("POST", root, "admin", workspaceJSON(t, m), 201, nil)
	send("PUT", root+"/"+m.ID, "admin", workspaceJSON(t, part), 200, nil)
	diagnosticExec(t, db, `UPDATE cmp_local_workspace_uploads SET expires_at=statement_timestamp()-interval '1 second' WHERE upload_id=$1`, m.ID)
	send("POST", prune, "viewer", "", 403, nil)
	assertUploadUsage(t, send, "expired", 1, m.Size)
	assertUploadUsage(t, send, "reclaimable", 1, m.Size)
	send("POST", root, "admin", workspaceJSON(t, m), 409, nil)
	for _, expected := range []int64{1, 0} {
		var outcome map[string]int64
		send("POST", prune, "admin", "", 200, &outcome)
		if outcome["expired"] != expected || outcome["terminal_parts"] != 0 {
			t.Fatalf("过期回收结果异常 %+v", outcome)
		}
	}
	assertUploadUsage(t, send, "expired", 0, 0)
	var count int
	if err := db.QueryRowContext(t.Context(), `SELECT count(*) FROM cmp_project_audit WHERE action='workspace_upload_pruned' AND actor_id='admin'`).Scan(&count); err != nil || count != 1 {
		t.Fatalf("回收审计不匹配 %d %v", count, err)
	}
}
