//go:build linux || darwin

package apitest

import (
	"bytes"
	"crypto/ecdh"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	cloudapp "with-cloud-manager/app"
	"with-cloud-manager/app/delivery"
	"with-cloud-manager/app/integration/testsupport"
	"with-cloud-manager/app/localruntime"
	"with-cloud-manager/app/routers"
	"with-cloud-manager/internal/dbtest"
)

func enableWorkspaceFixture(t *testing.T, configPath, feature string) {
	t.Helper()
	updateWorkspaceFixture(t, configPath, func(mount map[string]any) { mount[feature] = true })
}

func setWorkspaceFixtureActions(t *testing.T, configPath string, actions ...string) {
	t.Helper()
	updateWorkspaceFixture(t, configPath, func(mount map[string]any) {
		mount["write_actions"] = append([]string{}, actions...)
		if !slices.Contains(actions, "edit") && !slices.Contains(actions, "upload") {
			delete(mount, "edit_key_file")
		}
	})
}

func updateWorkspaceFixture(t *testing.T, configPath string, update func(map[string]any)) {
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
	update(mounts[0])
	config["workspaces"] = json.RawMessage(workspaceJSON(t, mounts))
	if err := os.WriteFile(configPath, []byte(workspaceJSON(t, config)), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestAcceptanceWorkspaceRecycle(t *testing.T) {
	t.Parallel()
	testAcceptanceWorkspaceRecycle(t, false, false)
}

func TestAcceptanceWorkspaceRecycleActionPolicy(t *testing.T) {
	t.Parallel()
	testAcceptanceWorkspaceRecycle(t, true, false)
}

func TestAcceptanceLargeWorkspaceRecycle(t *testing.T) {
	t.Parallel()
	testAcceptanceWorkspaceRecycle(t, true, true)
}

func testAcceptanceWorkspaceRecycle(t *testing.T, explicit, large bool) {
	t.Helper()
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
	send := func(method, path, principal, body string, status int, out any) string {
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
		return w.Body.String()
	}
	sendWithoutBody := func(method, path, actor, body string, status int, out any) {
		send(method, path, actor, body, status, out)
	}
	send("POST", strings.TrimSuffix(editConnector, "/site"), "admin", `{"id":"site","agent":"agent"}`, 201, nil)
	fixture := prepareWorkspaceEditFixture(t, tokens["agent"])
	contents := []byte(editBefore)
	if large {
		contents = make([]byte, delivery.WorkspaceDownloadLimit+127)
		copy(contents, editBefore)
		if err := os.WriteFile(fixture.file, contents, 0600); err != nil {
			t.Fatal(err)
		}
	}
	if explicit {
		setWorkspaceFixtureActions(t, fixture.config, "trash")
	} else {
		enableWorkspaceFixture(t, fixture.config, "allow_recycle")
	}
	changed := filepath.Join(filepath.Dir(fixture.file), "changed.bin")
	if err := os.WriteFile(changed, []byte("newer"), 0600); err != nil {
		t.Fatal(err)
	}
	stop := watchWorkspaceEditFixture(t, server, fixture.config)
	site := awaitWorkspaceWritePolicy(t, sendWithoutBody, explicit, "trash", func(site localruntime.WorkspaceSource) bool { return site.Recycle })
	batch := localruntime.WorkspaceRecycleBatch{Workspace: site.Name, Generation: site.Generation, Action: "trash",
		Items: []localruntime.WorkspaceRecycleItem{
			{ID: "93af282a-bfa4-4043-91ea-6844e876a6a0", Path: "html/index.html", SHA256: fmt.Sprintf("%x", sha256.Sum256(contents))},
			{ID: "93af282a-bfa4-4043-91ea-6844e876a6a1", Path: "html/changed.bin", SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte("older")))},
		}}
	if large {
		key, err := ecdh.P256().GenerateKey(rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		read := localruntime.WorkspaceReadInput{ID: "93af282a-bfa4-4043-91ea-6844e876a6aa", Workspace: site.Name,
			Generation: site.Generation, Action: "digest", Path: batch.Items[0].Path, PublicKey: key.PublicKey().Bytes()}
		state := awaitWorkspaceRead(t, editWorkspace, read, send)
		if state.Status != "ready" || state.Sealed == nil {
			t.Fatal("large recycle digest unavailable")
		}
		var evidence struct {
			SHA256 string `json:"sha256"`
			Size   int64  `json:"size"`
		}
		decryptWorkspaceRead(t, key, read, state.Sealed, &evidence)
		if evidence.Size != int64(len(contents)) || evidence.SHA256 != batch.Items[0].SHA256 {
			t.Fatalf("incorrect size or digest in recycle preflight: %+v", evidence)
		}
		batch.Items[0].Size = evidence.Size
	}
	operationPath := editConnector + "/operations/"
	post := editWorkspace + "/recycle"
	var result localruntime.OperationPage
	send("POST", post, "viewer", workspaceJSON(t, batch), 403, nil)
	send("POST", post, "admin", workspaceJSON(t, batch), 201, &result)
	if len(result.Items) != 2 || result.Items[0].Plan.Size != batch.Items[0].Size {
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
		timeout := 30 * time.Second
		if large {
			timeout = 90 * time.Second
		}
		for until := time.Now().Add(timeout); time.Now().Before(until); {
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
	if explicit {
		send("POST", post, "admin", workspaceJSON(t, batch), 409, nil)
		stop()
		setWorkspaceFixtureActions(t, fixture.config, "restore")
		stop = watchWorkspaceEditFixture(t, server, fixture.config)
		awaitWorkspaceWritePolicy(t, sendWithoutBody, true, "restore", nil)
	}
	if large {
		altered := batch
		altered.Items = append([]localruntime.WorkspaceRecycleItem(nil), batch.Items...)
		altered.Items[0].Size++
		send("POST", post, "admin", workspaceJSON(t, altered), 409, nil)
	}
	send("POST", post, "admin", workspaceJSON(t, batch), 201, &result)
	op := result.Items[0]
	send("PUT", operationPath+op.ID+"/review", "reviewer", workspaceJSON(t,
		localruntime.OperationReview{Action: "approve", SHA256: op.Plan.SHA256}), 200, nil)
	await(op.ID, "succeeded", "restored")
	if raw, err := os.ReadFile(fixture.file); err != nil || !bytes.Equal(raw, contents) {
		t.Fatalf("restore did not restore the verified source: got %d bytes, want %d: %v", len(raw), len(contents), err)
	}
	stop()
	if _, err := db.ExecContext(t.Context(), `UPDATE cmp_local_workspace_catalogs SET observed_at=statement_timestamp()-interval '2 minutes'
		WHERE (tenant_id,project_id,connector_id)=('tenant','project','site')`); err != nil {
		t.Fatal(err)
	}
	var replay localruntime.OperationPage
	send("POST", post, "admin", workspaceJSON(t, batch), 201, &replay)
	if len(replay.Items) != 1 || replay.Items[0].ID != op.ID || replay.Items[0].Receipt == nil || replay.Items[0].Receipt.State != "restored" {
		t.Fatalf("offline restore retry lost original result: %+v", replay.Items)
	}
	batch.Items[0].SHA256 = strings.Repeat("f", 64)
	send("POST", post, "admin", workspaceJSON(t, batch), 409, nil)
}
