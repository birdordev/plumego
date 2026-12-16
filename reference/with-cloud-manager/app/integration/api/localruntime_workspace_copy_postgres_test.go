//go:build linux || darwin

package apitest

import (
	"bytes"
	"crypto/ecdh"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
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

func TestAcceptanceWorkspaceCopy(t *testing.T) {
	t.Parallel()
	testAcceptanceWorkspaceTransfer(t, "copy", false, false)
}

func TestAcceptanceWorkspaceMove(t *testing.T) {
	t.Parallel()
	testAcceptanceWorkspaceTransfer(t, "move", false, false)
}

func TestAcceptanceWorkspaceDelegatedCopy(t *testing.T) {
	t.Parallel()
	testAcceptanceWorkspaceTransfer(t, "copy", true, false)
}

func TestAcceptanceLargeWorkspaceCopy(t *testing.T) {
	t.Parallel()
	testAcceptanceWorkspaceTransfer(t, "copy", false, true)
}

func TestAcceptanceLargeWorkspaceMove(t *testing.T) {
	t.Parallel()
	testAcceptanceWorkspaceTransfer(t, "move", false, true)
}

func testAcceptanceWorkspaceTransfer(t *testing.T, action string, delegated, large bool) {
	t.Helper()
	moving := action == "move"
	db := dbtest.Open(t)
	if err := cloudapp.MigrateCloudManagerSchema(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	tokens := seedWorkspaceEditActors(t, db)
	writer := "admin"
	if delegated {
		writer = "viewer"
		if _, err := db.ExecContext(t.Context(), `UPDATE cmp_memberships SET role='operator'
			WHERE (tenant_id,project_id,principal_id)=('tenant','project','viewer')`); err != nil {
			t.Fatal(err)
		}
	}
	app, err := routers.NewAPI(db, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := app.Prepare(); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewTLSServer(app)
	t.Cleanup(server.Close)
	send := func(method, path, actor, body string, status int, out any) string {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+tokens[actor])
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		app.ServeHTTP(w, req)
		if w.Code != status {
			t.Fatalf("%s %s as %s: got %d want %d: %s", method, path, actor, w.Code, status, w.Body)
		}
		if out != nil {
			testsupport.DecodeProjectData(t, w, out)
		}
		return w.Body.String()
	}
	send("POST", strings.TrimSuffix(editConnector, "/site"), "admin", `{"id":"site","agent":"agent"}`, 201, nil)
	fixture := prepareWorkspaceEditFixture(t, tokens["agent"])
	enableWorkspaceFixture(t, fixture.config, "allow_"+action)
	if delegated {
		updateWorkspaceFixture(t, fixture.config, func(mount map[string]any) {
			mount["read_members"] = map[string][]string{"principals": {writer}}
			mount["write_members"] = map[string][]string{"principals": {writer}}
			mount["review_members"] = map[string][]string{"principals": {"reviewer"}}
		})
	}
	dir := filepath.Dir(fixture.file)
	contents := []byte(editBefore)
	if large {
		contents = make([]byte, delivery.WorkspaceDownloadLimit+127)
		copy(contents, editBefore)
		if err := os.WriteFile(fixture.file, contents, 0600); err != nil {
			t.Fatal(err)
		}
	}
	conflict := filepath.Join(dir, "existing.html")
	if err := os.WriteFile(conflict, []byte("original destination"), 0600); err != nil {
		t.Fatal(err)
	}
	conflictedSource := "html/index.html"
	if moving {
		conflictedSource = "html/conflicted.html"
		if err := os.WriteFile(filepath.Join(dir, "conflicted.html"), []byte(editBefore), 0600); err != nil {
			t.Fatal(err)
		}
	}
	stop := watchWorkspaceEditFixture(t, server, fixture.config)
	if delegated {
		awaitScopedWorkspaceAdvertisement(t, db)
	}
	var catalog struct {
		Items []localruntime.WorkspaceSource
	}
	for until := time.Now().Add(6 * time.Second); time.Now().Before(until); {
		send("GET", editWorkspace, writer, "", 200, &catalog)
		if len(catalog.Items) == 1 && (moving && catalog.Items[0].Move || !moving && catalog.Items[0].Copy) {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if len(catalog.Items) != 1 || (moving && !catalog.Items[0].Move || !moving && !catalog.Items[0].Copy) {
		t.Fatalf("%s capability unavailable", action)
	}
	site := catalog.Items[0]
	firstID, conflictID := "93af282a-bfa4-4043-91ea-6844e876a6c0", "93af282a-bfa4-4043-91ea-6844e876a6c1"
	content := fmt.Sprintf("%x", sha256.Sum256(contents))
	key, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	read := localruntime.WorkspaceReadInput{ID: "93af282a-bfa4-4043-91ea-6844e876a6c2", Workspace: site.Name,
		Generation: site.Generation, Action: "digest", Path: "html/index.html", PublicKey: key.PublicKey().Bytes()}
	digest := awaitWorkspaceReadAs(t, editWorkspace, read, writer, send)
	if digest.Status != "ready" || digest.Sealed == nil {
		t.Fatal("copy-only workspace could not verify the source")
	}
	var payload struct {
		SHA256 string `json:"sha256"`
		Size   int64  `json:"size"`
	}
	decryptWorkspaceRead(t, key, read, digest.Sealed, &payload)
	if payload.SHA256 != content || payload.Size != int64(len(contents)) {
		t.Fatal("copy preflight returned an invalid source digest")
	}
	batch := localruntime.WorkspaceCopyBatch{Workspace: site.Name, Generation: site.Generation, Items: []localruntime.WorkspaceCopyItem{
		{ID: firstID, Source: "html/index.html", Target: "html/copy.html", SHA256: content},
		{ID: conflictID, Source: conflictedSource, Target: "html/existing.html", SHA256: content},
	}}
	if large {
		batch.Items[0].Size = payload.Size
	}
	post := editWorkspace + "/" + action
	operationPath := editConnector + "/operations/"
	var result localruntime.OperationPage
	denied := "viewer"
	if delegated {
		denied = "admin"
	}
	send("POST", post, denied, workspaceJSON(t, batch), 403, nil)
	send("POST", post, writer, workspaceJSON(t, batch), 201, &result)
	if len(result.Items) != 2 || result.Items[0].Plan.Source != batch.Items[0].Source || result.Items[0].Plan.Size != batch.Items[0].Size {
		t.Fatal("copy batch did not bind the source and destination")
	}
	send("POST", post, writer, workspaceJSON(t, batch), 201, nil)
	if large {
		changed := batch
		changed.Items = append([]localruntime.WorkspaceCopyItem{}, batch.Items...)
		changed.Items[0].Size++
		send("POST", post, writer, workspaceJSON(t, changed), 409, nil)
	}
	destination := filepath.Join(dir, "copy.html")
	if _, err := os.Lstat(destination); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("copy appeared before approval: %v", err)
	}
	for _, op := range result.Items {
		path := operationPath + op.ID + "/review"
		body := workspaceJSON(t, localruntime.OperationReview{Action: "approve", SHA256: op.Plan.SHA256})
		send("PUT", path, writer, body, 403, nil)
		send("PUT", path, "reviewer", body, 200, nil)
	}
	completed := "copied"
	if moving {
		completed = "moved"
	}
	for i, want := range []string{completed, "precondition_failed"} {
		var read localruntime.Operation
		for until := time.Now().Add(30 * time.Second); time.Now().Before(until); {
			send("GET", operationPath+batch.Items[i].ID, "admin", "", 200, &read)
			if read.Receipt != nil {
				break
			}
			time.Sleep(80 * time.Millisecond)
		}
		if read.Receipt == nil || read.Receipt.State != want {
			t.Fatalf("missing %s receipt: %+v", want, read)
		}
	}
	if delegated {
		send("GET", editWorkspace+"/operations?workspace=website", writer, "", 200, nil)
	}
	if moving {
		if _, err := os.Lstat(fixture.file); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("moved source is still present: %v", err)
		}
	}
	remainingSource := contents
	if moving {
		remainingSource = []byte(editBefore)
	}
	for path, want := range map[string][]byte{filepath.Join(dir, filepath.Base(conflictedSource)): remainingSource, destination: contents, conflict: []byte("original destination")} {
		if raw, err := os.ReadFile(path); err != nil || !bytes.Equal(raw, want) {
			t.Fatalf("unexpected copy result at %s: got %d bytes want %d: %v", filepath.Base(path), len(raw), len(want), err)
		}
	}
	stop()
	if _, err := db.ExecContext(t.Context(), `UPDATE cmp_local_workspace_catalogs SET observed_at=statement_timestamp()-interval '2 minutes'
		WHERE (tenant_id,project_id,connector_id)=('tenant','project','site')`); err != nil {
		t.Fatal(err)
	}
	var replay localruntime.OperationPage
	send("POST", post, writer, workspaceJSON(t, batch), 201, &replay)
	if len(replay.Items) != 2 || replay.Items[0].ID != firstID || replay.Items[1].ID != conflictID ||
		replay.Items[0].Receipt == nil || replay.Items[0].Receipt.State != completed {
		t.Fatalf("offline retry lost ordered results: %+v", replay.Items)
	}
	reversed := batch
	reversed.Items = []localruntime.WorkspaceCopyItem{batch.Items[1], batch.Items[0]}
	send("POST", post, writer, workspaceJSON(t, reversed), 201, &replay)
	if len(replay.Items) != 2 || replay.Items[0].ID != conflictID || replay.Items[1].ID != firstID {
		t.Fatalf("offline retry did not preserve request order: %+v", replay.Items)
	}
	var writes int
	if err := db.QueryRowContext(t.Context(), `SELECT count(*) FROM cmp_project_audit
		WHERE (tenant_id,project_id,local_connector_id)=('tenant','project','site')
		  AND action='local_operation_requested' AND subject_id IN ($1,$2)`, firstID, conflictID).Scan(&writes); err != nil || writes != 2 {
		t.Fatalf("offline retry wrote additional admission audit entries: count=%d err=%v", writes, err)
	}
	send("POST", post, denied, workspaceJSON(t, batch), 403, nil)
	batch.Items[1].ID = "93af282a-bfa4-4043-91ea-6844e876a6c3"
	send("POST", post, writer, workspaceJSON(t, batch), 409, nil)
	send("GET", operationPath+batch.Items[1].ID, "admin", "", 404, nil)
}
