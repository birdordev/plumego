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
	testAcceptanceWorkspaceArchive(t, "site.zip", false)
}

func TestAcceptanceWorkspaceArchiveActionPolicy(t *testing.T) {
	t.Parallel()
	testAcceptanceWorkspaceArchive(t, "site.zip", true)
}

func TestAcceptanceWorkspaceArchiveTarGzip(t *testing.T) {
	t.Parallel()
	testAcceptanceWorkspaceArchive(t, "site.tar.gz", true)
}

func testAcceptanceWorkspaceArchive(t *testing.T, archive string, explicit bool) {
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
	if explicit {
		setWorkspaceFixturePaths(t, fixture.config, map[string]fixtureWorkspacePathGrant{
			"archive": {Sources: []string{"html"}, Targets: []string{archive}},
		})
	} else {
		enableWorkspaceFixture(t, fixture.config, "allow_archive")
	}
	stop := watchWorkspaceEditFixture(t, server, fixture.config)
	site := awaitWorkspaceWritePolicy(t, send, explicit, "archive", func(site localruntime.WorkspaceSource) bool { return site.Archive })
	if !site.ArchiveTarGzip {
		t.Fatal("the archive-capable connector did not advertise TAR.GZ")
	}
	root := filepath.Dir(filepath.Dir(fixture.file))
	post := editWorkspace + "/archive"
	operations := editConnector + "/operations/"
	submit := func(id, action, dest string, source delivery.WorkspaceArchiveFile, final string) string {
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
		return body
	}
	const archiveID = "15d0f8e2-3173-4eaf-956e-09cff07f41ac"
	const extractID = "15d0f8e2-3173-4eaf-956e-09cff07f41ad"
	digest := fmt.Sprintf("%x", sha256.Sum256([]byte(editBefore)))
	archiveBody := submit(archiveID, "archive", archive,
		delivery.WorkspaceArchiveFile{Path: "html/index.html", SHA256: digest}, "archived")
	raw, err := os.ReadFile(filepath.Join(root, archive))
	if err != nil {
		t.Fatal(err)
	}
	if explicit {
		denied := workspaceJSON(t, map[string]any{"id": "15d0f8e2-3173-4eaf-956e-09cff07f41ae", "workspace": site.Name,
			"generation": site.Generation, "action": "extract", "target": "denied",
			"files": []delivery.WorkspaceArchiveFile{{Path: archive, SHA256: fmt.Sprintf("%x", sha256.Sum256(raw))}}})
		send("POST", post, "admin", denied, 409, nil)
		stop()
		setWorkspaceFixturePaths(t, fixture.config, map[string]fixtureWorkspacePathGrant{
			"extract": {Sources: []string{archive}, Targets: []string{"restore"}},
		})
		stop = watchWorkspaceEditFixture(t, server, fixture.config)
		awaitWorkspaceWritePolicy(t, send, true, "extract", nil)
	}
	extractBody := submit(extractID, "extract", "restore",
		delivery.WorkspaceArchiveFile{Path: archive, SHA256: fmt.Sprintf("%x", sha256.Sum256(raw))}, "extracted")
	if raw, err := os.ReadFile(filepath.Join(root, "restore", "html", "index.html")); err != nil || string(raw) != editBefore {
		t.Fatalf("restored website content: %q %v", raw, err)
	}
	if delivery.WorkspaceArchiveFormat(archive) == "tar.gz" {
		stop()
		if _, err := db.ExecContext(t.Context(), "UPDATE cmp_local_workspace_catalogs SET tar_gzip_sources='{}'"); err != nil {
			t.Fatal(err)
		}
		body := workspaceJSON(t, map[string]any{"id": "15d0f8e2-3173-4eaf-956e-09cff07f41af", "workspace": site.Name,
			"generation": site.Generation, "action": "extract", "target": "restore",
			"files": []delivery.WorkspaceArchiveFile{{Path: archive, SHA256: fmt.Sprintf("%x", sha256.Sum256(raw))}}})
		send("POST", post, "admin", body, 409, nil)
	}
	stop()
	if _, err := db.ExecContext(t.Context(), `UPDATE cmp_local_workspace_catalogs SET observed_at=statement_timestamp()-interval '2 minutes'
		WHERE (tenant_id,project_id,connector_id)=('tenant','project','site');
		UPDATE cmp_memberships SET role='admin' WHERE (tenant_id,project_id,principal_id)=('tenant','project','reviewer')`); err != nil {
		t.Fatal(err)
	}
	for _, replay := range []struct {
		body, id, state string
	}{{archiveBody, archiveID, "archived"}, {extractBody, extractID, "extracted"}} {
		var op localruntime.Operation
		send("POST", post, "admin", replay.body, 201, &op)
		if op.ID != replay.id || op.Receipt == nil || op.Receipt.State != replay.state {
			t.Fatalf("expected original %s receipt after catalog expiry: %+v", replay.state, op)
		}
		send("POST", post, "viewer", replay.body, 403, nil)
		send("POST", post, "reviewer", replay.body, 409, nil)
		send("POST", post, "admin", strings.Replace(replay.body, replay.id, "15d0f8e2-3173-4eaf-956e-09cff07f41ff", 1), 409, nil)
		var events int
		if err := db.QueryRowContext(t.Context(), `SELECT count(*) FROM cmp_project_audit
			WHERE (tenant_id,project_id,local_connector_id,subject_id,action)=('tenant','project','site',$1,'local_operation_requested')`,
			replay.id).Scan(&events); err != nil {
			t.Fatal(err)
		}
		if events != 1 {
			t.Fatalf("expected one admission audit event for %s, got %d", replay.id, events)
		}
	}
	send("POST", post, "admin", strings.Replace(extractBody, `"target":"restore"`, `"target":"different"`, 1), 409, nil)
}
