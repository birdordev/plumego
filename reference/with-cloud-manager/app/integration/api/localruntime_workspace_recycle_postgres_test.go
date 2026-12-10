//go:build linux || darwin

package apitest

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	cloudapp "with-cloud-manager/app"
	"with-cloud-manager/app/integration/testsupport"
	"with-cloud-manager/app/localruntime"
	"with-cloud-manager/app/routers"
	"with-cloud-manager/internal/dbtest"
)

func prepareWorkspaceRecycleFixture(t *testing.T, token string) workspaceEditFixture {
	t.Helper()
	fixture := prepareWorkspaceEditFixture(t, token)
	enableWorkspaceFixture(t, fixture.config, "allow_recycle")
	return fixture
}

func enableWorkspaceFixture(t *testing.T, configPath, feature string) {
	t.Helper()
	raw, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatal(err)
	}
	var config map[string]json.RawMessage
	if err := json.Unmarshal(raw, &config); err != nil {
		t.Fatal(err)
	}
	var mounts []map[string]any
	if err := json.Unmarshal(config["workspaces"], &mounts); err != nil {
		t.Fatal(err)
	}
	mounts[0][feature] = true
	config["workspaces"] = json.RawMessage(workspaceJSON(t, mounts))
	if err := os.WriteFile(configPath, []byte(workspaceJSON(t, config)), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestAcceptanceWorkspaceRecycle(t *testing.T) {
	t.Parallel()
	db := dbtest.Open(t)
	if err := cloudapp.MigrateCloudManagerSchema(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	tokens := seedWorkspaceEditActors(t, db)
	app, err := routers.NewAPI(db, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := app.Prepare(); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewTLSServer(app)
	t.Cleanup(server.Close)
	send := func(method, path, principal, body string, status int, out any) {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+tokens[principal])
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		app.ServeHTTP(w, req)
		if w.Code != status {
			t.Fatalf("%s %s as %s: got %d want %d: %s", method, path, principal, w.Code, status, w.Body)
		}
		if out != nil {
			testsupport.DecodeProjectData(t, w, out)
		}
	}
	send("POST", strings.TrimSuffix(editConnector, "/site"), "admin", `{"id":"site","agent":"agent"}`, 201, nil)
	fixture := prepareWorkspaceRecycleFixture(t, tokens["agent"])
	changed := filepath.Join(filepath.Dir(fixture.file), "changed.bin")
	if err := os.WriteFile(changed, []byte("newer"), 0600); err != nil {
		t.Fatal(err)
	}
	watchWorkspaceEditFixture(t, server, fixture.config)
	var catalog struct {
		Items []localruntime.WorkspaceSource
	}
	for until := time.Now().Add(6 * time.Second); time.Now().Before(until); {
		send("GET", editWorkspace, "admin", "", 200, &catalog)
		if len(catalog.Items) == 1 && catalog.Items[0].Recycle {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if len(catalog.Items) != 1 || !catalog.Items[0].Recycle {
		t.Fatal("recycle capability unavailable")
	}
	site := catalog.Items[0]
	batch := localruntime.WorkspaceRecycleBatch{Workspace: site.Name, Generation: site.Generation, Action: "trash",
		Items: []localruntime.WorkspaceRecycleItem{
			{ID: "93af282a-bfa4-4043-91ea-6844e876a6a0", Path: "html/index.html", SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(editBefore)))},
			{ID: "93af282a-bfa4-4043-91ea-6844e876a6a1", Path: "html/changed.bin", SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte("older")))},
		}}
	operationPath := editConnector + "/operations/"
	post := editWorkspace + "/recycle"
	var result localruntime.OperationPage
	send("POST", post, "viewer", workspaceJSON(t, batch), 403, nil)
	send("POST", post, "admin", workspaceJSON(t, batch), 201, &result)
	if len(result.Items) != 2 {
		t.Fatal("batch did not atomically admit both requests")
	}
	send("POST", post, "admin", workspaceJSON(t, batch), 201, nil)
	altered := batch
	altered.Items = append([]localruntime.WorkspaceRecycleItem(nil), batch.Items...)
	altered.Items[0].ID = "93af282a-bfa4-4043-91ea-6844e876a6a2"
	altered.Items[1].SHA256 = strings.Repeat("a", 64)
	send("POST", post, "admin", workspaceJSON(t, altered), 409, nil)
	send("GET", operationPath+altered.Items[0].ID, "admin", "", 404, nil)
	for _, op := range result.Items {
		path := operationPath + op.ID + "/review"
		body := workspaceJSON(t, localruntime.OperationReview{Action: "approve", SHA256: op.Plan.SHA256})
		send("PUT", path, "admin", body, 403, nil)
		send("PUT", path, "reviewer", body, 200, nil)
	}
	await := func(id, status, state string) {
		t.Helper()
		var op localruntime.Operation
		for until := time.Now().Add(30 * time.Second); time.Now().Before(until); {
			send("GET", operationPath+id, "admin", "", 200, &op)
			if op.Status == status && op.Receipt != nil && op.Receipt.State == state {
				return
			}
			time.Sleep(80 * time.Millisecond)
		}
		t.Fatalf("missing %s receipt: %+v", state, op)
	}
	await(batch.Items[0].ID, "succeeded", "trashed")
	await(batch.Items[1].ID, "rejected", "precondition_failed")
	if _, err := os.Lstat(fixture.file); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("approved recycle did not move the file: %v", err)
	}
	if raw, err := os.ReadFile(changed); err != nil || string(raw) != "newer" {
		t.Fatalf("stale approval modified a newer file: %q %v", raw, err)
	}

	batch.Action = "restore"
	batch.Items = batch.Items[:1]
	batch.Items[0].Origin = batch.Items[0].ID
	batch.Items[0].ID = "93af282a-bfa4-4043-91ea-6844e876a6a3"
	send("POST", post, "admin", workspaceJSON(t, batch), 201, &result)
	op := result.Items[0]
	send("PUT", operationPath+op.ID+"/review", "reviewer", workspaceJSON(t,
		localruntime.OperationReview{Action: "approve", SHA256: op.Plan.SHA256}), 200, nil)
	await(op.ID, "succeeded", "restored")
	if raw, err := os.ReadFile(fixture.file); err != nil || string(raw) != editBefore {
		t.Fatalf("restore did not restore the verified source: %q %v", raw, err)
	}
}
