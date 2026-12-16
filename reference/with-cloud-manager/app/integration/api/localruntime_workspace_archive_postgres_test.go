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

func TestAcceptanceWorkspaceArchive(t *testing.T) {
	t.Parallel()
	testAcceptanceWorkspaceArchive(t, "site.zip", false, false)
}

func TestAcceptanceWorkspaceArchiveActionPolicy(t *testing.T) {
	t.Parallel()
	testAcceptanceWorkspaceArchive(t, "site.zip", true, false)
}

func TestAcceptanceWorkspaceArchiveTarGzip(t *testing.T) {
	t.Parallel()
	testAcceptanceWorkspaceArchive(t, "site.tar.gz", true, false)
}

func TestAcceptanceLargeWorkspaceArchiveZip(t *testing.T) {
	t.Parallel()
	testAcceptanceWorkspaceArchive(t, "site.zip", false, true)
}

func TestAcceptanceLargeWorkspaceArchiveTarGzip(t *testing.T) {
	t.Parallel()
	testAcceptanceWorkspaceArchive(t, "site.tar.gz", true, true)
}

func testAcceptanceWorkspaceArchive(t *testing.T, archive string, explicit, large bool) {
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
	send := func(method, path, actor, body string, status int, out any) string {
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
		if _, err := rand.Read(contents); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(fixture.file, contents, 0600); err != nil {
			t.Fatal(err)
		}
	}
	if explicit {
		setWorkspaceFixturePaths(t, fixture.config, map[string]fixtureWorkspacePathGrant{
			"archive": {Sources: []string{"html"}, Targets: []string{archive}},
		})
	} else {
		enableWorkspaceFixture(t, fixture.config, "allow_archive")
	}
	stop := watchWorkspaceEditFixture(t, server, fixture.config)
	site := awaitWorkspaceWritePolicy(t, sendWithoutBody, explicit, "archive", func(site localruntime.WorkspaceSource) bool { return site.Archive })
	if !site.ArchiveTarGzip {
		t.Fatal("the archive-capable connector did not advertise TAR.GZ")
	}
	root := filepath.Dir(filepath.Dir(fixture.file))
	post := editWorkspace + "/archive"
	operations := editConnector + "/operations/"
	sourceFile := func(id, path string, data []byte) delivery.WorkspaceArchiveFile {
		t.Helper()
		source := delivery.WorkspaceArchiveFile{Path: path, SHA256: fmt.Sprintf("%x", sha256.Sum256(data))}
		if !large {
			return source
		}
		key, err := ecdh.P256().GenerateKey(rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		read := localruntime.WorkspaceReadInput{ID: id, Workspace: site.Name, Generation: site.Generation,
			Action: "digest", Path: path, PublicKey: key.PublicKey().Bytes()}
		result := awaitWorkspaceRead(t, editWorkspace, read, send)
		if result.Status != "ready" || result.Sealed == nil {
			t.Fatalf("archive source digest unavailable: %+v", result)
		}
		var payload struct {
			SHA256 string `json:"sha256"`
			Size   *int64 `json:"size"`
		}
		decryptWorkspaceRead(t, key, read, result.Sealed, &payload)
		if payload.SHA256 != source.SHA256 || payload.Size == nil || *payload.Size != int64(len(data)) {
			t.Fatalf("archive digest and size did not match source: %+v", payload)
		}
		source.Size = payload.Size
		return source
	}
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
		if large && (op.Plan.Size != *source.Size || !strings.Contains(op.Plan.Manifest, fmt.Sprintf(`"size":%d`, *source.Size))) {
			t.Fatalf("archive plan lost the approved input size: %+v", op.Plan)
		}
		if _, err := os.Lstat(filepath.Join(root, dest)); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("archive destination appeared before approval")
		}
		review := workspaceJSON(t, localruntime.OperationReview{Action: "approve", SHA256: op.Plan.SHA256})
		send("PUT", operations+id+"/review", "admin", review, 403, nil)
		send("PUT", operations+id+"/review", "reviewer", review, 200, nil)
		settleTimeout := 25 * time.Second
		if large {
			settleTimeout = 90 * time.Second
		}
		for until := time.Now().Add(settleTimeout); time.Now().Before(until); {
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
	archiveBody := submit(archiveID, "archive", archive,
		sourceFile("15d0f8e2-3173-4eaf-956e-09cff07f41ba", "html/index.html", contents), "archived")
	raw, err := os.ReadFile(filepath.Join(root, archive))
	if err != nil {
		t.Fatal(err)
	}
	if large && len(raw) <= delivery.WorkspaceDownloadLimit {
		t.Fatalf("archive fixture did not exceed the legacy limit: %d", len(raw))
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
		awaitWorkspaceWritePolicy(t, sendWithoutBody, true, "extract", nil)
	}
	extractBody := submit(extractID, "extract", "restore",
		sourceFile("15d0f8e2-3173-4eaf-956e-09cff07f41bb", archive, raw), "extracted")
	if raw, err := os.ReadFile(filepath.Join(root, "restore", "html", "index.html")); err != nil || !bytes.Equal(raw, contents) {
		t.Fatalf("restored website content: got %d bytes, want %d: %v", len(raw), len(contents), err)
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
