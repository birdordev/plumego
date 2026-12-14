//go:build linux || darwin

package apitest

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"database/sql"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	cloudapp "with-cloud-manager/app"
	"with-cloud-manager/app/delivery"
	"with-cloud-manager/app/integration/testsupport"
	"with-cloud-manager/app/localruntime"
	"with-cloud-manager/app/routers"
	"with-cloud-manager/internal/dbtest"
)

const editConnector = "/v1/tenants/tenant/projects/project/local-connectors/site"
const editWorkspace = editConnector + "/file-workspaces"
const editBefore = "private baseline"
const editAfter = "private replacement\n網頁\n"

func TestAcceptanceWorkspaceEdit(t *testing.T) {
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
	send := func(method, path, principal, body string, status int, out any) string {
		t.Helper()
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+tokens[principal])
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		app.ServeHTTP(w, r)
		if w.Code != status {
			t.Fatalf("%s %s as %s: got %d want %d: %s", method, path, principal, w.Code, status, w.Body)
		}
		if out != nil {
			testsupport.DecodeProjectData(t, w, out)
		}
		return w.Body.String()
	}
	send(http.MethodPost, strings.TrimSuffix(editConnector, "/site"), "admin", `{"id":"site","agent":"agent"}`, 201, nil)
	fixture := prepareWorkspaceEditFixture(t, tokens["agent"])
	stop := watchWorkspaceEditFixture(t, server, fixture.config)
	var catalog struct {
		Items []localruntime.WorkspaceSource
	}
	for until := time.Now().Add(6 * time.Second); time.Now().Before(until); {
		send("GET", editWorkspace, "admin", "", 200, &catalog)
		if len(catalog.Items) == 1 && len(catalog.Items[0].WritePublicKey) == 65 {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if len(catalog.Items) != 1 || len(catalog.Items[0].WritePublicKey) != 65 {
		t.Fatalf("missing workspace encryption key: %+v", catalog)
	}
	site := catalog.Items[0]
	stop()

	request := newWorkspaceEdit(t, site, "d82b38c9-0074-417a-b499-382e1b27b77e", editBefore, editAfter)
	body := workspaceJSON(t, request)
	send("POST", editWorkspace+"/edits", "viewer", body, 403, nil)
	var op localruntime.Operation
	admission := send("POST", editWorkspace+"/edits", "admin", body, 201, &op)
	if op.Status != "requested" || strings.Contains(admission, "private replacement") || strings.Contains(admission, "sealed") {
		t.Fatal("unexpected approval record")
	}
	if replay := send("POST", editWorkspace+"/edits", "admin", body, 201, nil); replay != admission {
		t.Fatal("retry changed the admitted operation")
	}
	changed := request
	changed.Path = "page.html"
	send("POST", editWorkspace+"/edits", "admin", workspaceJSON(t, changed), 409, nil)
	target := editConnector + "/operations/" + op.ID
	send("POST", editConnector+"/operations", "admin", workspaceJSON(t, op.OperationInput), 400, nil)
	var work localruntime.OperationWork
	send("POST", editConnector+"/operation-claim?mode=target", "agent", "", 200, &work)
	if work.Mode != "idle" {
		t.Fatal("unapproved edit was dispatched")
	}
	artifact := workspaceJSON(t, map[string]string{"sha256": op.Plan.SHA256, "lease": strings.Repeat("x", 26)})
	send("POST", target+"/workspace-payload", "agent", artifact, 409, nil)
	send("POST", target+"/workspace-payload", "viewer", artifact, 403, nil)
	assertWorkspaceEditFile(t, fixture.file, editBefore)
	approval := workspaceJSON(t, localruntime.OperationReview{Action: "approve", SHA256: op.Plan.SHA256})
	send("PUT", target+"/review", "admin", approval, 403, nil)
	send("PUT", target+"/review", "reviewer", approval, 200, nil)
	send("POST", editConnector+"/operation-claim", "agent", "", 200, &work)
	if work.Mode != "idle" {
		t.Fatal("legacy worker claimed a leased workspace edit")
	}
	stop = watchWorkspaceEditFixture(t, server, fixture.config)
	for until := time.Now().Add(8 * time.Second); time.Now().Before(until); {
		send("GET", target, "admin", "", 200, &op)
		if op.Receipt != nil {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	stop()
	if op.Receipt == nil || op.Receipt.Status != "succeeded" || op.Receipt.State != "edited" || op.WriteAuthorizedAt == nil {
		t.Fatalf("edit lacks verified write receipt: %+v", op)
	}
	assertWorkspaceEditFile(t, fixture.file, editAfter)
	versions, err := filepath.Glob(filepath.Join(filepath.Dir(fixture.file), ".version-*"))
	if err != nil || len(versions) != 1 {
		t.Fatalf("expected one preserved version, got %v: %v", versions, err)
	}
	assertWorkspaceEditFile(t, versions[0], editBefore)
	assertWorkspaceEditRejectedAfterDrift(t, server, fixture, site, send)
}

func assertWorkspaceEditRejectedAfterDrift(t *testing.T, server *httptest.Server, fixture workspaceEditFixture, site localruntime.WorkspaceSource,
	send func(string, string, string, string, int, any) string,
) {
	t.Helper()
	request := newWorkspaceEdit(t, site, "d82b38c9-0074-417a-b499-382e1b27b77f", editAfter, "")
	var op localruntime.Operation
	send("POST", editWorkspace+"/edits", "admin", workspaceJSON(t, request), 201, &op)
	target := editConnector + "/operations/" + op.ID
	send("PUT", target+"/review", "reviewer", workspaceJSON(t, localruntime.OperationReview{Action: "approve", SHA256: op.Plan.SHA256}), 200, nil)
	const outOfBand = "changed outside the control plane"
	if err := os.WriteFile(fixture.file, []byte(outOfBand), 0600); err != nil {
		t.Fatal(err)
	}
	stop := watchWorkspaceEditFixture(t, server, fixture.config)
	defer stop()
	for until := time.Now().Add(8 * time.Second); time.Now().Before(until); {
		send("GET", target, "admin", "", 200, &op)
		if op.Receipt != nil {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if op.Receipt == nil || op.Receipt.Status != "rejected" || op.WriteAuthorizedAt != nil {
		t.Fatalf("stale revision was not rejected before authorizing the write: %+v", op)
	}
	assertWorkspaceEditFile(t, fixture.file, outOfBand)
}

func seedWorkspaceEditActors(t *testing.T, db *sql.DB) map[string]string {
	t.Helper()
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(t.Context(), query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO cmp_tenants VALUES ('tenant');
		INSERT INTO cmp_projects VALUES ('tenant','project');
		INSERT INTO cmp_principals (tenant_id,principal_id,kind,issuer,subject) VALUES
		 ('tenant','admin','service','test','admin'),('tenant','agent','service','test','agent'),
		 ('tenant','viewer','service','test','viewer'),('tenant','reviewer','service','test','reviewer');
		INSERT INTO cmp_memberships (tenant_id,project_id,principal_id,role) VALUES
		 ('tenant','project','admin','admin'),('tenant','project','agent','viewer'),
		 ('tenant','project','viewer','viewer'),('tenant','project','reviewer','approver');
		INSERT INTO cmp_project_service_accounts (tenant_id,project_id,principal_id) VALUES ('tenant','project','agent')`)
	tokens := make(map[string]string)
	for _, actor := range []string{"admin", "agent", "viewer", "reviewer"} {
		token := strings.Repeat("test-file-edit-", 3) + actor
		tokens[actor] = token
		digest := sha256.Sum256([]byte(token))
		exec(`INSERT INTO cmp_service_tokens(token_hash,tenant_id,principal_id,expires_at)
			VALUES ($1,'tenant',$2,statement_timestamp()+interval '1 hour')`, digest[:], actor)
	}
	return tokens
}

func awaitScopedWorkspaceAdvertisement(t *testing.T, db *sql.DB) {
	t.Helper()
	for deadline := time.Now().Add(6 * time.Second); time.Now().Before(deadline); {
		var ready bool
		err := db.QueryRowContext(t.Context(), `SELECT EXISTS(SELECT FROM cmp_local_workspace_catalogs
			WHERE (tenant_id,project_id,connector_id)=('tenant','project','site') AND managed_scopes ? 'website')`).Scan(&ready)
		if err != nil {
			t.Fatal(err)
		}
		if ready {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("connector did not advertise the workspace member policy")
}

type workspaceEditFixture struct {
	file   string
	config string
}

func prepareWorkspaceEditFixture(t *testing.T, token string) workspaceEditFixture {
	t.Helper()
	dir := t.TempDir()
	root, journal := filepath.Join(dir, "site"), filepath.Join(dir, "journal")
	for _, path := range []string{root, journal, filepath.Join(root, "html")} {
		if err := os.Mkdir(path, 0700); err != nil {
			t.Fatal(err)
		}
	}
	key, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	private, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	tokenFile, profile, keyFile := filepath.Join(dir, "token"), filepath.Join(dir, "profile.json"), filepath.Join(dir, "edit.pem")
	fixture := workspaceEditFixture{file: filepath.Join(root, "html", "index.html"), config: filepath.Join(dir, "agent.json")}
	payload := map[string]string{
		tokenFile: token, profile: workspaceJSON(t, delivery.FileWorkspace{Root: root}), fixture.file: editBefore,
		keyFile: string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: private})),
		fixture.config: workspaceJSON(t, map[string]any{"token_file": tokenFile, "operation_workers": 1,
			"operation_journal": journal, "workspaces": []map[string]string{{"name": "website", "profile": profile, "edit_key_file": keyFile}}}),
	}
	for path, content := range payload {
		if err := os.WriteFile(path, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	return fixture
}

func watchWorkspaceEditFixture(t *testing.T, server *httptest.Server, config string) func() {
	t.Helper()
	return watchLocalRuntimeFixture(t, server, config, io.Discard)
}

func watchLocalRuntimeFixture(t *testing.T, server *httptest.Server, config string, output io.Writer) func() {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		done <- localruntime.Run(ctx, []string{"watch", "tenant", "project", "site", config}, server.URL, "", nil, output, server.Client().Transport)
	}()
	stop := sync.OnceFunc(func() {
		cancel()
		select {
		case err := <-done:
			if err != nil && !errors.Is(err, context.Canceled) {
				t.Errorf("local runtime agent exited: %v", err)
			}
		case <-time.After(5 * time.Second):
			t.Error("local runtime agent did not stop")
		}
	})
	t.Cleanup(stop)
	return stop
}

func newWorkspaceEdit(t *testing.T, site localruntime.WorkspaceSource, id, baseline, next string) localruntime.WorkspaceEditInput {
	t.Helper()
	input := localruntime.WorkspaceEditInput{ID: id, Workspace: site.Name, Generation: site.Generation, Path: "html/index.html",
		Baseline: fmt.Sprintf("%x", sha256.Sum256([]byte(baseline))), Replacement: fmt.Sprintf("%x", sha256.Sum256([]byte(next))),
		KeySHA256: fmt.Sprintf("%x", sha256.Sum256(site.WritePublicKey))}
	info := strings.Join([]string{"plumego.workspace.edit.v1", "tenant", "project", "site", input.ID, input.Workspace,
		input.Generation, input.Path, input.Baseline, input.Replacement, input.KeySHA256}, "\x00")
	peer, err := ecdh.P256().NewPublicKey(site.WritePublicKey)
	if err != nil {
		t.Fatal(err)
	}
	sender, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	secret, err := sender.ECDH(peer)
	if err != nil {
		t.Fatal(err)
	}
	key, err := hkdf.Key(sha256.New, secret, nil, info, 32)
	if err != nil {
		t.Fatal(err)
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		t.Fatal(err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		t.Fatal(err)
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		t.Fatal(err)
	}
	input.Sealed = localruntime.WorkspaceEnvelope{PublicKey: sender.PublicKey().Bytes(), Nonce: nonce, Data: gcm.Seal(nil, nonce, []byte(next), []byte(info))}
	return input
}

func assertWorkspaceEditFile(t *testing.T, path, body string) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil || string(data) != body {
		t.Fatalf("unexpected workspace file state: %v", err)
	}
}
