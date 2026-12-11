//go:build linux || darwin

package apitest

import (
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

func TestAcceptanceWorkspaceArchive(t *testing.T) {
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
	send := func(method, path, actor, body string, status int, out any) {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+tokens[actor])
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		app.ServeHTTP(w, req)
		if w.Code != status {
			t.Fatalf("%s %s as %s: status %d, want %d: %s", method, path, actor, w.Code, status, w.Body)
		}
		if out != nil {
			testsupport.DecodeProjectData(t, w, out)
		}
	}
	send("POST", strings.TrimSuffix(editConnector, "/site"), "admin", `{"id":"site","agent":"agent"}`, 201, nil)
	fixture := prepareWorkspaceEditFixture(t, tokens["agent"])
	enableWorkspaceFixture(t, fixture.config, "allow_archive")
	watchWorkspaceEditFixture(t, server, fixture.config)
	var catalog struct {
		Items []localruntime.WorkspaceSource
	}
	for until := time.Now().Add(10 * time.Second); time.Now().Before(until); {
		send("GET", editWorkspace, "admin", "", 200, &catalog)
		if len(catalog.Items) == 1 && catalog.Items[0].Archive {
			break
		}
		time.Sleep(80 * time.Millisecond)
	}
	if len(catalog.Items) != 1 || !catalog.Items[0].Archive {
		t.Fatal("site did not advertise its archive capability")
	}
	root := filepath.Dir(filepath.Dir(fixture.file))
	site := catalog.Items[0]
	post := editWorkspace + "/archive"
	operations := editConnector + "/operations/"
	submit := func(id, action, dest string, source delivery.WorkspaceArchiveFile, final string) {
		t.Helper()
		body := workspaceJSON(t, map[string]any{"id": id, "workspace": site.Name, "generation": site.Generation, "action": action,
			"target": dest, "files": []delivery.WorkspaceArchiveFile{source}})
		send("POST", post, "viewer", body, 403, nil)
		var op localruntime.Operation
		send("POST", post, "admin", body, 201, &op)
		send("POST", post, "admin", body, 201, nil)
		if op.Plan.Resource != dest || !strings.Contains(op.Plan.Manifest, source.SHA256) {
			t.Fatalf("archive plan lost its target or source: %+v", op.Plan)
		}
		if _, err := os.Lstat(filepath.Join(root, dest)); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("archive destination appeared before approval")
		}
		review := workspaceJSON(t, localruntime.OperationReview{Action: "approve", SHA256: op.Plan.SHA256})
		send("PUT", operations+id+"/review", "admin", review, 403, nil)
		send("PUT", operations+id+"/review", "reviewer", review, 200, nil)
		for until := time.Now().Add(25 * time.Second); time.Now().Before(until); {
			send("GET", operations+id, "admin", "", 200, &op)
			if op.Receipt != nil {
				break
			}
			time.Sleep(80 * time.Millisecond)
		}
		if op.Receipt == nil || op.Receipt.State != final || op.WriteAuthorizedAt == nil {
			t.Fatalf("expected an authorized %s receipt: %+v", final, op)
		}
	}
	digest := fmt.Sprintf("%x", sha256.Sum256([]byte(editBefore)))
	submit("15d0f8e2-3173-4eaf-956e-09cff07f41ac", "archive", "site.zip",
		delivery.WorkspaceArchiveFile{Path: "html/index.html", SHA256: digest}, "archived")
	raw, err := os.ReadFile(filepath.Join(root, "site.zip"))
	if err != nil {
		t.Fatal(err)
	}
	submit("15d0f8e2-3173-4eaf-956e-09cff07f41ad", "extract", "restore",
		delivery.WorkspaceArchiveFile{Path: "site.zip", SHA256: fmt.Sprintf("%x", sha256.Sum256(raw))}, "extracted")
	if raw, err := os.ReadFile(filepath.Join(root, "restore", "html", "index.html")); err != nil || string(raw) != editBefore {
		t.Fatalf("restored website content: %q %v", raw, err)
	}
}
