//go:build linux || darwin

package apitest

import (
	"bytes"
	"crypto/ecdh"
	"crypto/rand"
	"fmt"
	"net/http"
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

func TestWorkspaceReadPathPolicy(t *testing.T) {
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
	send := func(method, path, actor, body string, status int, out any) string {
		t.Helper()
		req := httptest.NewRequestWithContext(t.Context(), method, path, strings.NewReader(body))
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
	send(http.MethodPost, strings.TrimSuffix(editConnector, "/site"), "admin", `{"id":"site","agent":"agent"}`, 201, nil)
	fixture := prepareWorkspaceEditFixture(t, tokens["agent"])
	root := filepath.Dir(filepath.Dir(fixture.file))
	listDir := filepath.Join(root, "html", "listing")
	for _, dir := range []string{listDir, filepath.Join(root, "html-private")} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	for i := range 120 {
		writeScopedFixtureFile(t, root, fmt.Sprintf("html/listing/hidden-%03d", i), []byte("hidden"))
	}
	writeScopedFixtureFile(t, root, "html/listing/zz-visible.txt", []byte(privateSiteText))
	writeScopedFixtureFile(t, root, "html-private/info.txt", []byte("not visible"))
	writeScopedFixtureFile(t, root, "html/payload.bin", workspaceRangeFixture())

	initial := []string{"html/index.html", "html/listing/zz-visible.txt", "html/payload.bin"}
	updateWorkspaceFixture(t, fixture.config, func(mount map[string]any) {
		mount["read_paths"] = initial
		mount["allow_copy"] = true
	})
	stop := watchWorkspaceEditFixture(t, server, fixture.config)
	binding := awaitWorkspaceReadPaths(t, send, initial)
	var legacyVisible bool
	if err := db.QueryRowContext(t.Context(), `SELECT sources ? 'website' FROM cmp_local_workspace_catalogs
		WHERE (tenant_id,project_id,connector_id)=('tenant','project','site')`).Scan(&legacyVisible); err != nil || legacyVisible {
		t.Fatalf("restricted workspace exposed in legacy catalog: %t %v", legacyVisible, err)
	}
	key, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	request := func(id int, action, path string) localruntime.WorkspaceReadInput {
		return localruntime.WorkspaceReadInput{ID: fmt.Sprintf("2eb094ef-8da2-4a54-b7e6-%012d", id), Workspace: binding.Name,
			Generation: binding.Generation, Action: action, Path: path, PublicKey: key.PublicKey().Bytes()}
	}
	read := func(input localruntime.WorkspaceReadInput, out any) {
		t.Helper()
		result := awaitWorkspaceRead(t, editWorkspace, input, send)
		if result.Status != "ready" || result.Sealed == nil {
			t.Fatalf("workspace read not ready: %+v", result)
		}
		decryptWorkspaceRead(t, key, input, result.Sealed, out)
	}
	type listing struct{ Page delivery.WorkspacePage }
	var top, visible listing
	rootRequest := request(1, "list", ".")
	read(rootRequest, &top)
	if len(top.Page.Items) != 1 || top.Page.Items[0].Name != "html" || !top.Page.Items[0].Directory {
		t.Fatalf("outside workspace entries appeared: %+v", top)
	}
	read(request(2, "list", "html/listing"), &visible)
	if len(visible.Page.Items) != 1 || visible.Page.Items[0].Name != "zz-visible.txt" || visible.Page.Next != "" {
		t.Fatalf("the filter was applied after pagination: %+v", visible)
	}
	for i, action := range []string{"read", "digest", "range", "list"} {
		path := "html-private/info.txt"
		if action == "list" {
			path = "html-private"
		}
		send("POST", editWorkspace+"/requests", "admin", workspaceJSON(t, request(i+10, action, path)), 409, nil)
	}
	digestRequest := request(3, "digest", "html/index.html")
	var digest struct {
		Digest string `json:"sha256"`
	}
	read(digestRequest, &digest)
	if len(digest.Digest) != 64 {
		t.Fatal("allowed digest missing")
	}
	copyBatch := localruntime.WorkspaceCopyBatch{Workspace: binding.Name, Generation: binding.Generation,
		Items: []localruntime.WorkspaceCopyItem{{ID: request(5, "", "").ID, Source: "html-private/info.txt",
			Target: "html/copied.txt", SHA256: digest.Digest}}}
	send("POST", editWorkspace+"/copy", "admin", workspaceJSON(t, copyBatch), 409, nil)

	first := request(4, "range", "html/payload.bin")
	var binary struct{ Range delivery.WorkspaceRange }
	read(first, &binary)
	if binary.Range.Revision == "" || !bytes.Equal(binary.Range.Body, workspaceRangeFixture()[:delivery.WorkspaceRangeBytes]) {
		t.Fatal("the first permitted download range did not match the file")
	}
	stop()
	pending := request(20, "read", "html/index.html")
	send("POST", editWorkspace+"/requests", "admin", workspaceJSON(t, pending), 201, nil)
	var claim struct{ Lease string }
	send("POST", editWorkspace+"/claim", "agent", workspaceJSON(t, map[string]any{"items": []localruntime.WorkspaceSource{binding}}), 200, &claim)
	if claim.Lease == "" {
		t.Fatal("no lease for read under the old scope")
	}
	narrow := []string{"html/listing/zz-visible.txt"}
	updateWorkspaceFixture(t, fixture.config, func(mount map[string]any) { mount["read_paths"] = narrow })
	stopNarrow := watchWorkspaceEditFixture(t, server, fixture.config)
	awaitWorkspaceReadPaths(t, send, narrow)
	for _, old := range []localruntime.WorkspaceReadInput{rootRequest, first, digestRequest, pending} {
		send("GET", editWorkspace+"/requests/"+old.ID, "admin", "", 404, nil)
	}
	send("PUT", editWorkspace+"/receipts/"+pending.ID, "agent",
		workspaceJSON(t, localruntime.WorkspaceReadReceipt{Lease: claim.Lease, Status: "unavailable"}), 409, nil)
	resume := request(21, "range", first.Path)
	resume.Offset, resume.Revision = delivery.WorkspaceRangeBytes, binary.Range.Revision
	send("POST", editWorkspace+"/requests", "admin", workspaceJSON(t, resume), 409, nil)
	read(request(22, "list", "."), &top)
	if len(top.Page.Items) != 1 || top.Page.Items[0].Name != "html" {
		t.Fatal("ancestor of the remaining path is no longer navigable")
	}
	stopNarrow()
	updateWorkspaceFixture(t, fixture.config, func(mount map[string]any) { mount["read_paths"] = initial })
	watchWorkspaceEditFixture(t, server, fixture.config)
	awaitWorkspaceReadPaths(t, send, initial)
	send("GET", editWorkspace+"/requests/"+first.ID, "admin", "", 404, nil)
	read(resume, &binary)
	if !bytes.Equal(binary.Range.Body, workspaceRangeFixture()[delivery.WorkspaceRangeBytes:]) {
		t.Fatal("newly authorized resume did not return the final range")
	}
}

func writeScopedFixtureFile(t *testing.T, root, rel string, body []byte) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(root, filepath.FromSlash(rel)), body, 0600); err != nil {
		t.Fatal(err)
	}
}

func awaitWorkspaceReadPaths(t *testing.T, send func(string, string, string, string, int, any) string, paths []string) localruntime.WorkspaceSource {
	t.Helper()
	var catalog struct {
		Items []localruntime.WorkspaceSource
	}
	for until := time.Now().Add(10 * time.Second); time.Now().Before(until); {
		send("GET", editWorkspace, "admin", "", 200, &catalog)
		if len(catalog.Items) == 1 && catalog.Items[0].ReadPaths != nil && slices.Equal(catalog.Items[0].ReadPaths, paths) {
			return catalog.Items[0]
		}
		time.Sleep(80 * time.Millisecond)
	}
	t.Fatalf("workspace did not publish the expected read paths: %+v", catalog.Items)
	return localruntime.WorkspaceSource{}
}
