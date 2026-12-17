//go:build linux || darwin

package apitest

import (
	"crypto/sha256"
	"fmt"
	"net/url"
	"testing"
	"time"

	"with-cloud-manager/app/localruntime"
)

func assertWorkspaceQueuedFiles(t *testing.T, send func(string, string, string, string, int, any), sample localruntime.WorkspaceUploadManifest) {
	t.Helper()
	root := editWorkspace + "/uploads"
	items := make([]localruntime.WorkspaceUploadManifest, 33)
	for i := range items {
		m := sample
		m.ID = fmt.Sprintf("00000000-0000-4000-8000-%012d", i+1)
		m.Path = fmt.Sprintf("html/pending-%d.bin", i)
		m.Size = 0
		m.SHA256 = fmt.Sprintf("%x", sha256.Sum256(nil))
		items[i] = m
	}
	register := func(entries []localruntime.WorkspaceUploadManifest, status int) {
		t.Helper()
		send("POST", editWorkspace+"/upload-queue", "admin", workspaceJSON(t, map[string]any{"items": entries}), status, nil)
	}
	register(items[:21], 400)
	register(items[:20], 200)
	register(items[20:], 409)
	send("GET", root+"/"+items[20].ID, "admin", "", 404, nil)
	register(items[20:32], 200)
	register(items[:20], 200)
	send("POST", root+"/"+items[0].ID+"/submit", "admin", "", 409, nil)
	var quota map[string]int64
	send("GET", workspaceUploadQuotaTestRoute, "admin", "", 200, &quota)
	if quota["active"] != 0 || quota["reserved_bytes"] != 0 {
		t.Fatalf("待传空文件占用配额 %+v", quota)
	}
	for _, m := range items[:32] {
		var draft localruntime.WorkspaceUploadState
		path := root + "/" + m.ID
		send("GET", path, "admin", "", 200, &draft)
		if !draft.Queued || draft.Submitted || draft.NextOffset != 0 {
			t.Fatal("排队空文件被视为已传完")
		}
		send("DELETE", path+"?checkpoint="+url.QueryEscape("0@"+draft.ExpiresAt.Format(time.RFC3339Nano)), "admin", "", 200, nil)
		send("GET", path, "admin", "", 404, nil)
	}
}
